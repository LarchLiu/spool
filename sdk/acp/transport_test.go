package acp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

type testWire struct {
	connection *Connection
	decoder    *json.Decoder
	output     *io.PipeWriter
	input      *io.PipeReader
}

func newWire(t *testing.T, handler Handler, limits Limits) *testWire {
	t.Helper()
	clientRead, serverWrite := io.Pipe()
	serverRead, clientWrite := io.Pipe()
	wire := &testWire{connection: NewConnection(clientRead, clientWrite, handler, limits), decoder: json.NewDecoder(serverRead), output: serverWrite, input: serverRead}
	t.Cleanup(func() { _ = wire.connection.Close(); _ = serverWrite.Close(); _ = serverRead.Close() })
	return wire
}

func (w *testWire) read() (envelope, error) {
	var message envelope
	err := w.decoder.Decode(&message)
	return message, err
}

func (w *testWire) readWithin(t *testing.T) (envelope, error) {
	t.Helper()
	messages := make(chan received, 1)
	go func() {
		message, err := w.read()
		messages <- received{message: message, terminal: err}
	}()
	select {
	case value := <-messages:
		return value.message, value.terminal
	case <-time.After(2 * time.Second):
		t.Fatal("peer did not receive a response or disconnect")
		return envelope{}, nil
	}
}

func (w *testWire) send(message envelope) error { return json.NewEncoder(w.output).Encode(message) }
func rpcResult(id json.RawMessage, value any) envelope {
	body, _ := json.Marshal(value)
	return envelope{JSONRPC: "2.0", ID: id, Result: body}
}
func notification(method string, value any) envelope {
	body, _ := json.Marshal(value)
	return envelope{JSONRPC: "2.0", Method: method, Params: body}
}

func waitDone(t *testing.T, c *Connection) {
	t.Helper()
	select {
	case <-c.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("connection did not close")
	}
}

func TestACPResponseWaitsForEarlierUpdates(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	wire := newWire(t, Handler{Notification: func(ctx context.Context, request Request) error {
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}, Limits{})
	server := make(chan error, 1)
	go func() {
		message, err := wire.read()
		if err == nil {
			err = wire.send(notification("session/update", map[string]any{"update": "tail"}))
		}
		if err == nil {
			err = wire.send(rpcResult(message.ID, map[string]any{"stopReason": "end_turn"}))
		}
		server <- err
	}()
	finished := make(chan error, 1)
	go func() {
		var result PromptResult
		finished <- wire.connection.Call(t.Context(), "session/prompt", PromptParams{}, &result)
	}()
	<-entered
	if err := <-server; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		t.Fatal("response overtook update", err)
	default:
	}
	select {
	case <-wire.connection.Done():
		t.Fatal("reader blocked on consumer")
	default:
	}
	close(release)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
}

func TestACPReverseRequestDoesNotBlockReader(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	wire := newWire(t, Handler{Request: func(ctx context.Context, request Request) (any, *RPCError) {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return CancelledPermission(), nil
		}
		return PermissionResult{Outcome: PermissionOutcome{Outcome: "selected", OptionID: "once"}}, nil
	}}, Limits{})
	server := make(chan error, 1)
	go func() {
		message, err := wire.read()
		request := notification("session/request_permission", PermissionParams{})
		request.ID = json.RawMessage(`"1"`)
		if err == nil {
			err = wire.send(request)
		}
		if err == nil {
			err = wire.send(rpcResult(json.RawMessage(`"1"`), map[string]any{"wrong": true}))
		}
		if err == nil {
			err = wire.send(rpcResult(message.ID, map[string]any{"stopReason": "end_turn"}))
		}
		server <- err
	}()
	var result PromptResult
	if err := wire.connection.Call(t.Context(), "session/prompt", PromptParams{}, &result); err != nil {
		t.Fatal(err)
	}
	if err := <-server; err != nil {
		t.Fatal(err)
	}
	<-entered
	if result.StopReason != EndTurn {
		t.Fatal("numeric and string IDs collided", result)
	}
	close(release)
	answer, err := wire.read()
	if err != nil {
		t.Fatal(err)
	}
	if string(answer.ID) != `"1"` || !strings.Contains(string(answer.Result), `"optionId":"once"`) {
		t.Fatalf("wrong reverse response: %#v", answer)
	}
}

func TestACPReverseResponseFallback(t *testing.T) {
	for _, test := range []struct {
		name   string
		result any
		err    *RPCError
	}{
		{name: "unencodable-result", result: make(chan int)},
		{name: "oversized-result", result: strings.Repeat("x", 512)},
		{name: "invalid-error-data", err: &RPCError{Code: InvalidParams, Message: "invalid", Data: json.RawMessage(`{`)}},
		{name: "oversized-error-message", err: &RPCError{Code: InvalidParams, Message: strings.Repeat("x", 512)}},
		{name: "oversized-error-data", err: &RPCError{Code: InvalidParams, Message: "invalid", Data: json.RawMessage(`"` + strings.Repeat("x", 512) + `"`)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			settled := make(chan struct{})
			wire := newWire(t, Handler{PrepareRequest: func(context.Context, Request) PreparedRequest {
				return PreparedRequest{
					Run:  func() (any, *RPCError) { return test.result, test.err },
					Done: func() { close(settled) },
				}
			}}, Limits{MessageBytes: 256})
			request := notification("reverse", nil)
			request.ID = json.RawMessage(`"opaque:response"`)
			if err := wire.send(request); err != nil {
				t.Fatal(err)
			}
			answer, err := wire.readWithin(t)
			if err != nil {
				t.Fatal("recoverable response failure disconnected the peer", err)
			}
			if string(answer.ID) != string(request.ID) || answer.Error == nil || answer.Error.Code != InternalError || answer.Result != nil || len(answer.Error.Data) != 0 {
				t.Fatalf("expected an ID-preserving bounded RPC error: %#v", answer)
			}
			encoded, err := json.Marshal(answer)
			if err != nil || len(encoded)+1 > 256 {
				t.Fatal("fallback exceeded the wire limit", len(encoded), err)
			}
			select {
			case <-settled:
			case <-time.After(2 * time.Second):
				t.Fatal("reverse request resources were not settled")
			}
			select {
			case <-wire.connection.Done():
				t.Fatal("fallback closed a usable connection", wire.connection.Err())
			default:
			}
			server := make(chan error, 1)
			go func() {
				message, err := wire.read()
				if err == nil {
					err = wire.send(rpcResult(message.ID, "ok"))
				}
				server <- err
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			var result string
			if err := wire.connection.Call(ctx, "probe", nil, &result); err != nil || result != "ok" {
				t.Fatal("connection was not usable after the fallback", result, err)
			}
			if err := <-server; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestACPReverseResponseFailureClosesPeer(t *testing.T) {
	for _, test := range []struct {
		name   string
		id     json.RawMessage
		limits Limits
	}{
		{"small-limit", json.RawMessage(`1`), Limits{MessageBytes: 64}},
		{"large-id", json.RawMessage(`"` + strings.Repeat("i", 180) + `"`), Limits{MessageBytes: 256}},
		{"blocked-fallback-write", json.RawMessage(`1`), Limits{MessageBytes: 256, WriteTimeout: 20 * time.Millisecond}},
	} {
		t.Run(test.name, func(t *testing.T) {
			settled := make(chan struct{})
			wire := newWire(t, Handler{PrepareRequest: func(context.Context, Request) PreparedRequest {
				return PreparedRequest{
					Run:  func() (any, *RPCError) { return strings.Repeat("x", 512), nil },
					Done: func() { close(settled) },
				}
			}}, test.limits)
			finished := make(chan error, 1)
			go func() { finished <- wire.connection.Call(t.Context(), "p", nil, nil) }()
			if _, err := wire.readWithin(t); err != nil {
				t.Fatal(err)
			}
			if err := wire.send(envelope{JSONRPC: "2.0", ID: test.id, Method: "m"}); err != nil {
				t.Fatal(err)
			}
			// Do not read until failure: an unwritable fallback must time out.
			waitDone(t, wire.connection)
			if wire.connection.Err() == nil {
				t.Fatal("unwritable response did not record a connection error")
			}
			if _, err := wire.readWithin(t); !errors.Is(err, io.EOF) {
				t.Fatal("peer was not explicitly disconnected", err)
			}
			select {
			case err := <-finished:
				if !errors.Is(err, wire.connection.Err()) {
					t.Fatal("pending caller did not receive the connection failure", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("pending caller was left waiting")
			}
			select {
			case <-settled:
			case <-time.After(2 * time.Second):
				t.Fatal("failed reverse request resources were not settled")
			}
		})
	}
}

func TestACPNumericResponseIDs(t *testing.T) {
	for _, test := range []struct {
		name     string
		nextID   uint64
		response string
		wrong    string
	}{
		{"decimal", 0, "1.0", "1.0000000000000000001"},
		{"exponent", 0, "1e0", "1.0000000000000000001"},
		{"uppercase-exponent", 0, "1E+000", "1.0000000000000000001"},
		{"fractional-coefficient", 0, "0.1e1", "1.0000000000000000001"},
		{"large-integer", 9007199254740992, "90071992547409930e-1", "9007199254740992"},
		{"uint64-boundary", ^uint64(0) - 1, "1.8446744073709551615e19", "18446744073709551614"},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire := newWire(t, Handler{}, Limits{})
			wire.connection.nextID = test.nextID
			server := make(chan error, 1)
			go func() {
				request, err := wire.read()
				if err == nil {
					err = wire.send(rpcResult(json.RawMessage(`"`+string(request.ID)+`"`), "string-id"))
				}
				if err == nil {
					err = wire.send(rpcResult(json.RawMessage(test.wrong), "different-number"))
				}
				if err == nil {
					err = wire.send(rpcResult(json.RawMessage(test.response), "correct"))
				}
				server <- err
			}()
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			var result string
			if err := wire.connection.Call(ctx, "probe", nil, &result); err != nil || result != "correct" {
				t.Fatal("response ID was not matched by its exact numeric value", result, err)
			}
			if err := <-server; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestACPReverseRequestIDIdentity(t *testing.T) {
	for _, test := range []struct {
		name      string
		first     string
		second    string
		duplicate bool
	}{
		{"decimal", "1", "1.0", true},
		{"exponent", "1", "1e0", true},
		{"signed-zero", "0", "-0.000e123", true},
		{"fraction", "-12.3400e+005", "-1234e3", true},
		{"large-integer", "9007199254740993", "9007199254740993.0", true},
		{"precise-fraction", "1.0000000000000000001", "10000000000000000001e-19", true},
		{"huge-positive-exponent", "1e" + strings.Repeat("9", 64), "10e" + strings.Repeat("9", 63) + "8", true},
		{"huge-negative-exponent", "1e-" + strings.Repeat("9", 64), "0.1e-" + strings.Repeat("9", 63) + "8", true},
		{"duplicate-string", `"one"`, `"one"`, true},
		{"number-and-string", "1.0", `"1"`, false},
		{"different-large-integers", "9007199254740992", "9007199254740993", false},
		{"different-precise-fractions", "0.100000000000000000000000000001", "0.100000000000000000000000000002", false},
		{"different-huge-exponents", "1e10000000000", "1e10000000001", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			entered, release := make(chan json.RawMessage, 2), make(chan struct{})
			wire := newWire(t, Handler{Request: func(ctx context.Context, request Request) (any, *RPCError) {
				entered <- request.ID
				select {
				case <-release:
				case <-ctx.Done():
				}
				return "ok", nil
			}}, Limits{})
			first := envelope{JSONRPC: "2.0", ID: json.RawMessage(test.first), Method: "reverse"}
			if err := wire.send(first); err != nil {
				t.Fatal(err)
			}
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("first reverse request was not dispatched")
			}
			second := envelope{JSONRPC: "2.0", ID: json.RawMessage(test.second), Method: "reverse"}
			if err := wire.send(second); err != nil {
				t.Fatal(err)
			}
			if test.duplicate {
				waitDone(t, wire.connection)
				_ = wire.connection.Close()
				select {
				case id := <-entered:
					t.Fatal("equivalent ID started a second reverse request", string(id))
				default:
				}
				if _, err := wire.readWithin(t); !errors.Is(err, io.EOF) {
					t.Fatal("duplicate reverse request did not disconnect the peer", err)
				}
				return
			}
			select {
			case <-entered:
			case <-wire.connection.Done():
				t.Fatal("distinct IDs collided", wire.connection.Err())
			case <-time.After(2 * time.Second):
				t.Fatal("second reverse request was not dispatched")
			}
			close(release)
			answers := make(map[string]bool)
			for range 2 {
				answer, err := wire.readWithin(t)
				if err != nil || answer.Error != nil || string(answer.Result) != `"ok"` {
					t.Fatal("distinct reverse request did not receive its result", answer, err)
				}
				answers[string(answer.ID)] = true
			}
			if len(answers) != 2 || !answers[test.first] || !answers[test.second] {
				t.Fatal("reverse responses did not preserve their original IDs", answers)
			}
		})
	}
}

// Done is first observed while send waits for its queued write to settle.
// The preceding partially-read pipe write keeps the writer occupied throughout.
type observedSubmissionContext struct {
	context.Context
	observed chan struct{}
	once     sync.Once
}

func (c *observedSubmissionContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.observed) })
	return c.Context.Done()
}

func TestACPPromptSubmissionCancelledWhileQueued(t *testing.T) {
	wire := newWire(t, Handler{}, Limits{})
	client := &Client{Connection: wire.connection}
	holding := make(chan error, 1)
	go func() { holding <- wire.connection.Notify(t.Context(), "hold", nil) }()
	prefix, started := make([]byte, 1), make(chan error, 1)
	go func() { _, err := io.ReadFull(wire.input, prefix); started <- err }()
	select {
	case err := <-started:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("preceding write did not start")
	}
	wire.decoder = json.NewDecoder(io.MultiReader(strings.NewReader(string(prefix)), wire.input))
	submitCtx, cancelSubmit := context.WithCancel(t.Context())
	defer cancelSubmit()
	observed := &observedSubmissionContext{Context: submitCtx, observed: make(chan struct{})}
	submitted, finished := make(chan error, 2), make(chan error, 1)
	go func() {
		_, err := client.PromptWithSubmission(t.Context(), observed, "session", "queued", func(err error) { submitted <- err })
		finished <- err
	}()
	select {
	case <-observed.observed:
	case <-time.After(2 * time.Second):
		t.Fatal("prompt did not reach the submission queue")
	}
	cancelSubmit()
	select {
	case err := <-submitted:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("queued submission was not cancelled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued cancellation did not settle submission")
	}
	if err := <-finished; !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled submission kept waiting for a response", err)
	}
	select {
	case <-wire.connection.Done():
		t.Fatal("cancelling an unwritten queued prompt closed the connection", wire.connection.Err())
	default:
	}
	message, err := wire.readWithin(t)
	if err != nil || message.Method != "hold" {
		t.Fatal("preceding write was corrupted", message, err)
	}
	if err := <-holding; err != nil {
		t.Fatal(err)
	}
	server := make(chan error, 1)
	go func() {
		message, err := wire.read()
		if err == nil && message.Method != "probe" {
			err = errors.New("cancelled queued prompt was written before the next ordinary call")
		}
		if err == nil {
			err = wire.send(rpcResult(message.ID, "ok"))
		}
		server <- err
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	var result string
	if err := wire.connection.Call(ctx, "probe", nil, &result); err != nil || result != "ok" {
		t.Fatal("connection did not skip the cancelled queued prompt", result, err)
	}
	if err := <-server; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-submitted:
		t.Fatal("submission callback ran more than once", err)
	default:
	}
}

func TestACPPromptSubmissionBeforeCancelIgnoresDispatcher(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	wire := newWire(t, Handler{Notification: func(ctx context.Context, _ Request) error {
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}, Limits{})
	if err := wire.send(notification("blocked-update", nil)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("notification did not block the dispatcher")
	}
	client := &Client{Connection: wire.connection}
	submitCtx, cancelSubmit := context.WithCancel(t.Context())
	defer cancelSubmit()
	submitted, finished := make(chan error, 2), make(chan error, 1)
	go func() {
		result, err := client.PromptWithSubmission(t.Context(), submitCtx, "session", "written", func(err error) { submitted <- err })
		if err == nil && result.StopReason != EndTurn {
			err = errors.New("prompt lost its response after submission cancellation")
		}
		finished <- err
	}()
	prompt, err := wire.readWithin(t)
	if err != nil || prompt.Method != "session/prompt" {
		t.Fatal("prompt was not written", prompt, err)
	}
	select {
	case err := <-submitted:
		if err != nil {
			t.Fatal("written submission failed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("submission callback waited for the dispatcher")
	}
	cancelSubmit()
	cancelled := make(chan error, 1)
	go func() { cancelled <- client.Cancel(t.Context(), "session") }()
	cancellation, err := wire.readWithin(t)
	if err != nil || cancellation.Method != "session/cancel" || len(cancellation.ID) != 0 {
		t.Fatal("cancel did not follow the submitted prompt", cancellation, err)
	}
	if err := <-cancelled; err != nil {
		t.Fatal(err)
	}
	if err := wire.send(rpcResult(prompt.ID, PromptResult{StopReason: EndTurn})); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		t.Fatal("submission cancellation ended response waiting or bypassed an earlier update", err)
	default:
	}
	close(release)
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("prompt did not receive its response")
	}
	select {
	case err := <-submitted:
		t.Fatal("submission callback ran more than once", err)
	default:
	}
	select {
	case <-wire.connection.Done():
		t.Fatal("cancelling an already-written submission closed the connection", wire.connection.Err())
	default:
	}
}

// 对端已消费完整帧，但 Write 尚未返回，因此 writer 不能发布提交确认。
type writeAcknowledgementGate struct {
	io.WriteCloser
	written chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *writeAcknowledgementGate) Write(data []byte) (int, error) {
	n, err := w.WriteCloser.Write(data)
	w.once.Do(func() {
		close(w.written)
		<-w.release
	})
	return n, err
}

func TestACPPromptCancellationBeforeWriteAcknowledgementClosesConnection(t *testing.T) {
	clientRead, serverWrite := io.Pipe()
	serverRead, clientWrite := io.Pipe()
	writer := &writeAcknowledgementGate{WriteCloser: clientWrite, written: make(chan struct{}), release: make(chan struct{})}
	connection := NewConnection(clientRead, writer, Handler{}, Limits{})
	wire := &testWire{connection: connection, decoder: json.NewDecoder(serverRead), output: serverWrite, input: serverRead}
	var releaseOnce sync.Once
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(writer.release) })
		_ = connection.Close()
		_ = serverWrite.Close()
		_ = serverRead.Close()
	})
	client := &Client{Connection: connection}
	submitCtx, cancelSubmit := context.WithCancel(t.Context())
	defer cancelSubmit()
	submitted, finished := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := client.PromptWithSubmission(t.Context(), submitCtx, "session", "written", func(err error) { submitted <- err })
		finished <- err
	}()
	prompt, err := wire.readWithin(t)
	if err != nil || prompt.Method != "session/prompt" {
		t.Fatal("peer did not consume the prompt", prompt, err)
	}
	select {
	case <-writer.written:
	case <-time.After(2 * time.Second):
		t.Fatal("writer did not reach the acknowledgement gate")
	}
	cancelSubmit()
	for _, result := range []<-chan error{submitted, finished} {
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Fatal("unacknowledged submission did not fail closed", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("unacknowledged submission did not settle")
		}
	}
	waitDone(t, connection)
	if !errors.Is(connection.Err(), context.Canceled) {
		t.Fatal("unacknowledged cancellation kept the connection reusable", connection.Err())
	}
}

type cancelledAfterWriteContext struct {
	context.Context
	ackReady <-chan struct{}
	cancel   context.CancelFunc
}

func (c *cancelledAfterWriteContext) Done() <-chan struct{} {
	<-c.ackReady
	c.cancel()
	return c.Context.Done()
}

func TestACPPromptSubmissionAckWinsConcurrentCancellation(t *testing.T) {
	// The second observed frame proves the writer has already acknowledged the
	// first. Hold send's select until then, and make cancellation ready as well.
	for range 32 {
		wire := newWire(t, Handler{}, Limits{})
		client := &Client{Connection: wire.connection}
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		ackReady := make(chan struct{})
		var release sync.Once
		t.Cleanup(func() { release.Do(func() { close(ackReady) }) })
		submitCtx := &cancelledAfterWriteContext{Context: ctx, ackReady: ackReady, cancel: cancel}
		submitted, finished := make(chan error, 1), make(chan error, 1)
		go func() {
			_, err := client.PromptWithSubmission(t.Context(), submitCtx, "session", "written", func(err error) { submitted <- err })
			finished <- err
		}()
		prompt, err := wire.readWithin(t)
		if err != nil || prompt.Method != "session/prompt" {
			t.Fatal("prompt was not fully written", prompt, err)
		}
		barrier := make(chan error, 1)
		go func() { barrier <- wire.connection.Notify(t.Context(), "write-barrier", nil) }()
		message, err := wire.readWithin(t)
		if err != nil || message.Method != "write-barrier" {
			t.Fatal("writer did not finish the prompt before its next frame", message, err)
		}
		if err := <-barrier; err != nil {
			t.Fatal(err)
		}
		release.Do(func() { close(ackReady) })
		select {
		case err := <-submitted:
			if err != nil {
				t.Fatal("ready write acknowledgement was lost to cancellation", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("acknowledged submission did not settle")
		}
		if err := wire.send(rpcResult(prompt.ID, PromptResult{StopReason: EndTurn})); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-finished:
			if err != nil {
				t.Fatal("acknowledged prompt stopped waiting for its response", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("acknowledged prompt did not receive its response")
		}
		_ = wire.connection.Close()
	}
}

func TestACPSubmissionErrorsSettleOnce(t *testing.T) {
	for _, test := range []struct {
		name   string
		params any
		limits Limits
	}{
		{name: "response-context-cancelled"},
		{name: "submission-context-cancelled"},
		{name: "unencodable-params", params: make(chan int)},
		{name: "oversized-request", params: strings.Repeat("x", 512), limits: Limits{MessageBytes: 256}},
		{name: "closed-connection"},
		{name: "write-timeout", limits: Limits{WriteTimeout: 20 * time.Millisecond}},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire := newWire(t, Handler{}, test.limits)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			submitCtx, cancelSubmit := context.WithCancel(t.Context())
			defer cancelSubmit()
			switch test.name {
			case "response-context-cancelled":
				cancel()
			case "submission-context-cancelled":
				cancelSubmit()
			case "closed-connection":
				_ = wire.connection.Close()
			}
			count := 0
			var submissionErr error
			err := wire.connection.call(ctx, submitCtx, "session/prompt", test.params, nil, func(err error) {
				count++
				submissionErr = err
			})
			if err == nil || count != 1 || !errors.Is(submissionErr, err) {
				t.Fatal("submission error was not reported exactly once", err, count, submissionErr)
			}
		})
	}
}

func TestACPResultBeforeEOFIsDelivered(t *testing.T) {
	for range 20 {
		wire := newWire(t, Handler{}, Limits{})
		go func() {
			message, err := wire.read()
			if err == nil {
				_ = wire.send(rpcResult(message.ID, map[string]any{"stopReason": "end_turn"}))
			}
			_ = wire.output.Close()
		}()
		var result PromptResult
		if err := wire.connection.Call(t.Context(), "session/prompt", PromptParams{}, &result); err != nil {
			t.Fatal("EOF lost preceding response", err)
		}
		if result.StopReason != EndTurn {
			t.Fatal(result)
		}
		waitDone(t, wire.connection)
	}
}

func TestACPProtocolFailuresCloseWaiters(t *testing.T) {
	for _, input := range []string{"not json\n", `{"jsonrpc":"1.0","method":"update"}` + "\n", `{"jsonrpc":"2.0","id":true,"result":{}}` + "\n", strings.Repeat("x", 257)} {
		t.Run(input[:min(len(input), 20)], func(t *testing.T) {
			wire := newWire(t, Handler{}, Limits{MessageBytes: 256})
			go func() { _, _ = io.WriteString(wire.output, input) }()
			waitDone(t, wire.connection)
			if wire.connection.Err() == nil {
				t.Fatal("missing protocol error")
			}
			if err := wire.connection.Call(t.Context(), "initialize", nil, nil); err == nil {
				t.Fatal("closed call succeeded")
			}
		})
	}
}

func TestACPPartialLinesAndUnknownRequests(t *testing.T) {
	wire := newWire(t, Handler{}, Limits{})
	go func() {
		_, _ = io.WriteString(wire.output, `{"jsonrpc":"2.0","id":"opaque:`)
		_, _ = io.WriteString(wire.output, `request","method":"terminal/create","params":{}}`+"\n")
	}()
	message, err := wire.read()
	if err != nil {
		t.Fatal(err)
	}
	if message.Error == nil || message.Error.Code != MethodNotFound || string(message.ID) != `"opaque:request"` {
		t.Fatal(message)
	}
}

func TestACPRPCTimeoutIgnoresLateResponse(t *testing.T) {
	wire := newWire(t, Handler{}, Limits{RPCTimeout: 30 * time.Millisecond})
	server := make(chan error, 1)
	go func() {
		first, err := wire.read()
		if err != nil {
			server <- err
			return
		}
		second, err := wire.read()
		if err == nil {
			err = wire.send(rpcResult(first.ID, map[string]any{"value": "late"}))
		}
		if err == nil {
			err = wire.send(rpcResult(second.ID, map[string]any{"value": "current"}))
		}
		server <- err
	}()
	if err := wire.connection.Call(t.Context(), "first", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	var result struct{ Value string }
	if err := wire.connection.Call(t.Context(), "second", nil, &result); err != nil {
		t.Fatal(err)
	}
	if err := <-server; err != nil {
		t.Fatal(err)
	}
	if result.Value != "current" {
		t.Fatal(result)
	}
}

func TestACPBlockedWriteClosesOwnedPipes(t *testing.T) {
	wire := newWire(t, Handler{}, Limits{WriteTimeout: 20 * time.Millisecond})
	if err := wire.connection.Call(t.Context(), "initialize", nil, nil); err == nil {
		t.Fatal("blocked write succeeded")
	}
	waitDone(t, wire.connection)
	if !strings.Contains(wire.connection.Err().Error(), "write timed out") {
		t.Fatal(wire.connection.Err())
	}
}

func TestACPOverflowAndDuplicateRequests(t *testing.T) {
	for _, duplicate := range []bool{false, true} {
		t.Run(map[bool]string{false: "queue", true: "duplicate"}[duplicate], func(t *testing.T) {
			entered := make(chan struct{}, 1)
			block := func(ctx context.Context) {
				select {
				case entered <- struct{}{}:
				default:
				}
				<-ctx.Done()
			}
			wire := newWire(t, Handler{
				Notification: func(ctx context.Context, _ Request) error { block(ctx); return ctx.Err() },
				Request:      func(ctx context.Context, _ Request) (any, *RPCError) { block(ctx); return nil, nil },
			}, Limits{QueueSize: 1})
			go func() {
				message := notification("blocked", nil)
				if duplicate {
					message.ID = json.RawMessage(`7`)
				}
				_ = wire.send(message)
				<-entered
				for range 3 {
					if err := wire.send(message); err != nil {
						return
					}
				}
			}()
			waitDone(t, wire.connection)
		})
	}
}
