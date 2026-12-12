package acp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"spool/sdk/acp"
)

// regressionPeer 使用真实 Connection，由测试控制响应时机。
type regressionPeer struct {
	client *acp.Client
	frames chan clientMessage
	write  *json.Encoder
	mu     sync.Mutex
}

func newRegressionPeer(t *testing.T, client *acp.Client, next acp.Handler, limits acp.Limits) *regressionPeer {
	t.Helper()
	clientRead, peerWrite := io.Pipe()
	peerRead, clientWrite := io.Pipe()
	p := &regressionPeer{client: client, frames: make(chan clientMessage, 32), write: json.NewEncoder(peerWrite)}
	client.Connection = acp.NewConnection(clientRead, clientWrite, client.NotificationHandler(next), limits)
	done := make(chan struct{})
	go func() {
		defer close(done)
		decoder := json.NewDecoder(peerRead)
		for {
			var frame clientMessage
			if decoder.Decode(&frame) != nil {
				return
			}
			select {
			case p.frames <- frame:
			case <-client.Connection.Done():
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = client.Connection.Close()
		_ = peerRead.Close()
		_ = peerWrite.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("regression peer did not stop")
		}
	})
	return p
}

func (p *regressionPeer) send(t *testing.T, frame any) {
	t.Helper()
	p.mu.Lock()
	err := p.write.Encode(frame)
	p.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
}

func (p *regressionPeer) notify(t *testing.T, method string, params any) {
	t.Helper()
	p.send(t, map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (p *regressionPeer) reply(t *testing.T, request clientMessage, result any, rpcErr *acp.RPCError) {
	t.Helper()
	frame := map[string]any{"jsonrpc": "2.0", "id": request.ID}
	if rpcErr != nil {
		frame["error"] = rpcErr
	} else {
		frame["result"] = result
	}
	p.send(t, frame)
}

func (p *regressionPeer) next(t *testing.T, method string) clientMessage {
	t.Helper()
	frame := regressionReceive(t, p.frames)
	if frame.Method != method {
		t.Fatalf("got method %q, want %q", frame.Method, method)
	}
	return frame
}

func regressionReceive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for regression event")
		var zero T
		return zero
	}
}

func TestLifecycleFailureEndsReplay(t *testing.T) {
	for _, method := range []string{"session/load", "session/resume"} {
		for _, failure := range []string{"rpc", "invalid-result", "invalid-config", "cancel", "timeout"} {
			t.Run(method+"/"+failure, func(t *testing.T) {
				client := &acp.Client{Registry: acp.NewSessionRegistry(acp.RegistryLimits{})}
				client.InitializeResult.AgentCapabilities.LoadSession = true
				client.InitializeResult.AgentCapabilities.SessionCapabilities.Resume = &acp.Capability{}
				if err := client.Registry.RegisterRoot("root", "/fixture", nil); err != nil {
					t.Fatal(err)
				}
				updates := make(chan struct{}, 4)
				limits := acp.Limits{}
				if failure == "timeout" {
					limits.RPCTimeout = time.Second
				}
				p := newRegressionPeer(t, client, acp.Handler{Notification: func(context.Context, acp.Request) error {
					updates <- struct{}{}
					return nil
				}}, limits)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				returned := make(chan error, 1)
				go func() {
					var err error
					if method == "session/load" {
						_, err = client.LoadSession(ctx, acp.LoadSessionParams{SessionID: "root", CWD: "/fixture"})
					} else {
						_, err = client.ResumeSession(ctx, acp.ResumeSessionParams{SessionID: "root", CWD: "/fixture"})
					}
					returned <- err
				}()
				request := p.next(t, method)
				update := acp.SessionUpdate{SessionID: "root", Update: json.RawMessage(`{"sessionUpdate":"subagent_update","sessionId":"child","capabilities":{"cancel":{}},"state":{"state":"running"}}`)}
				p.notify(t, "session/update", update)
				regressionReceive(t, updates)
				history, err := client.Registry.Snapshot("child")
				if err != nil || history.Capabilities != nil || history.State != nil {
					t.Fatalf("historical update restored control: %+v, %v", history, err)
				}
				switch failure {
				case "rpc":
					p.reply(t, request, nil, &acp.RPCError{Code: acp.InternalError, Message: "fixture failure"})
				case "invalid-result":
					p.reply(t, request, []any{}, nil)
				case "invalid-config":
					p.reply(t, request, json.RawMessage(`{"configOptions":[{"id":"bad","name":"Bad","type":"boolean"}]}`), nil)
				case "cancel":
					cancel()
				}
				err = regressionReceive(t, returned)
				if err == nil {
					t.Fatal("failed lifecycle returned success")
				}
				if failure == "cancel" && !errors.Is(err, context.Canceled) || failure == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("unexpected lifecycle error: %v", err)
				}
				if failure == "rpc" {
					var rpcErr *acp.RPCError
					if !errors.As(err, &rpcErr) || rpcErr.Code != acp.InternalError {
						t.Fatalf("RPC error was not preserved: %v", err)
					}
				}
				p.notify(t, "session/update", update)
				regressionReceive(t, updates)
				live, err := client.Registry.Snapshot("child")
				if err != nil || live.Capabilities == nil || live.Capabilities.Cancel == nil || live.State == nil || live.State.State != "running" {
					t.Fatalf("live update remained in replay after %s: %+v, %v", failure, live, err)
				}
			})
		}
	}
}

func TestInitialNotificationsFollowRegistryCommit(t *testing.T) {
	for _, method := range []string{"session/new", "session/fork"} {
		t.Run(method, func(t *testing.T) {
			client := &acp.Client{Registry: acp.NewSessionRegistry(acp.RegistryLimits{})}
			if method == "session/fork" {
				if err := client.Registry.RegisterRoot("source", "/fixture", nil); err != nil {
					t.Fatal(err)
				}
				acp.NewUnstableClient(client, nil)
				client.InitializeResult.AgentCapabilities.SessionCapabilities.UnstableFork = &acp.Capability{}
			}
			type observation struct {
				params   json.RawMessage
				snapshot acp.SessionSnapshot
				err      error
			}
			observed := make(chan observation, 8)
			barrier := make(chan struct{}, 1)
			p := newRegressionPeer(t, client, acp.Handler{Notification: func(_ context.Context, r acp.Request) error {
				if r.Method == "fixture/barrier" {
					barrier <- struct{}{}
					return nil
				}
				var update acp.SessionUpdate
				if err := json.Unmarshal(r.Params, &update); err != nil {
					return err
				}
				snapshot, err := client.Registry.Snapshot(update.SessionID)
				observed <- observation{params: bytes.Clone(r.Params), snapshot: snapshot, err: err}
				return nil
			}}, acp.Limits{})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			returned := make(chan error, 1)
			go func() {
				var err error
				if method == "session/new" {
					_, err = client.NewSession(ctx, "/fixture", nil)
				} else {
					_, err = client.Unstable.Fork(ctx, acp.UnstableForkParams{SessionID: "source", CWD: "/fixture"})
				}
				returned <- err
			}()
			request := p.next(t, method)
			initial := []json.RawMessage{
				json.RawMessage(`{"sessionId":"created","update":{"sessionUpdate":"session_info_update","title":"first"},"future":7}`),
				json.RawMessage(`{"sessionId":"created","update":{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"running"}}}`),
				json.RawMessage(`{"sessionId":"child","update":{"sessionUpdate":"session_message_chunk","messageId":"m","content":{"type":"text","text":"early"}}}`),
				json.RawMessage(`{"sessionId":"created","update":{"sessionUpdate":"session_info_update","title":"second"}}`),
			}
			for _, params := range initial {
				p.notify(t, "session/update", params)
			}
			p.notify(t, "fixture/barrier", struct{}{})
			regressionReceive(t, barrier)
			select {
			case got := <-observed:
				t.Fatalf("initial callback ran before registration: %+v", got)
			default:
			}
			p.reply(t, request, acp.NewSessionResult{SessionID: "created"}, nil)
			live := json.RawMessage(`{"sessionId":"created","update":{"sessionUpdate":"session_info_update","title":"live"}}`)
			p.notify(t, "session/update", live)
			for i, params := range append(initial, live) {
				got := regressionReceive(t, observed)
				if got.err != nil || !bytes.Equal(got.params, params) {
					t.Fatalf("callback %d lost committed state or original notification: %+v", i, got)
				}
				if i == 2 {
					if got.snapshot.ParentID != "created" || len(got.snapshot.Messages) != 1 {
						t.Fatalf("child callback preceded its update: %+v", got.snapshot)
					}
				} else {
					want := []string{"first", "first", "", "second", "live"}[i]
					if got.snapshot.Title == nil || *got.snapshot.Title != want {
						t.Fatalf("callback %d reordered state: %+v", i, got.snapshot)
					}
				}
			}
			if err := regressionReceive(t, returned); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-observed:
				t.Fatalf("notification delivered twice: %+v", got)
			default:
			}
		})
	}
}

func TestInitialNotificationCallbackErrorFailsConnection(t *testing.T) {
	client := &acp.Client{Registry: acp.NewSessionRegistry(acp.RegistryLimits{})}
	callbackErr := errors.New("fixture callback failure")
	callback := make(chan error, 2)
	barrier := make(chan struct{}, 1)
	p := newRegressionPeer(t, client, acp.Handler{Notification: func(ctx context.Context, r acp.Request) error {
		if r.Method == "fixture/barrier" {
			barrier <- struct{}{}
			return nil
		}
		// 宿主可能重入状态处理，交付回调时必须释放 SDK 锁。
		err := client.HandleNotification(ctx, acp.Request{Method: "session/update", Params: json.RawMessage(`{"sessionId":"created","update":{"sessionUpdate":"future"}}`)})
		callback <- err
		return callbackErr
	}}, acp.Limits{})
	returned := make(chan error, 1)
	go func() {
		_, err := client.NewSession(t.Context(), "/fixture", nil)
		returned <- err
	}()
	request := p.next(t, "session/new")
	for _, title := range []string{"first", "not-delivered"} {
		p.notify(t, "session/update", map[string]any{"sessionId": "created", "update": map[string]any{"sessionUpdate": "session_info_update", "title": title}})
	}
	p.notify(t, "fixture/barrier", struct{}{})
	regressionReceive(t, barrier)
	p.reply(t, request, acp.NewSessionResult{SessionID: "created"}, nil)
	if err := regressionReceive(t, callback); err != nil {
		t.Fatalf("callback ran before commit: %v", err)
	}
	if err := regressionReceive(t, returned); !errors.Is(err, callbackErr) {
		t.Fatalf("callback error did not reach caller: %v", err)
	}
	select {
	case <-client.Connection.Done():
	default:
		t.Fatal("buffered notification error did not fail connection")
	}
	select {
	case err := <-callback:
		t.Fatalf("delivered callback after failure: %v", err)
	default:
	}
}

func TestFailedLifecycleDoesNotReactivateClosedSession(t *testing.T) {
	for _, method := range []string{"session/load", "session/resume"} {
		for _, failure := range []string{"rpc", "cancel"} {
			t.Run(method+"/"+failure, func(t *testing.T) {
				client := &acp.Client{Registry: acp.NewSessionRegistry(acp.RegistryLimits{})}
				client.InitializeResult.AgentCapabilities.LoadSession = true
				client.InitializeResult.AgentCapabilities.SessionCapabilities.Resume = &acp.Capability{}
				if err := client.Registry.RegisterRoot("root", "/fixture", nil); err != nil {
					t.Fatal(err)
				}
				if err := client.Registry.MarkClosed("root"); err != nil {
					t.Fatal(err)
				}
				p := newRegressionPeer(t, client, acp.Handler{}, acp.Limits{})
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				returned := make(chan error, 1)
				go func() {
					var err error
					if method == "session/load" {
						_, err = client.LoadSession(ctx, acp.LoadSessionParams{SessionID: "root", CWD: "/fixture"})
					} else {
						_, err = client.ResumeSession(ctx, acp.ResumeSessionParams{SessionID: "root", CWD: "/fixture"})
					}
					returned <- err
				}()
				request := p.next(t, method)
				if failure == "cancel" {
					cancel()
				} else {
					p.reply(t, request, nil, &acp.RPCError{Code: acp.InternalError, Message: "fixture failure"})
				}
				if err := regressionReceive(t, returned); err == nil {
					t.Fatal("failed lifecycle returned success")
				}
				promptCtx, stop := context.WithTimeout(t.Context(), time.Second)
				defer stop()
				if _, err := client.Prompt(promptCtx, "root", "must remain closed"); err == nil {
					t.Fatal("failed lifecycle reopened a closed session")
				}
				select {
				case frame := <-p.frames:
					t.Fatalf("failed lifecycle allowed closed-session mutation: %s", frame.Method)
				default:
				}
			})
		}
	}
}

func TestReplayCursorRequiresLiveCapabilities(t *testing.T) {
	for _, method := range []string{"session/load", "session/resume"} {
		t.Run(method, func(t *testing.T) {
			client := &acp.Client{Registry: acp.NewSessionRegistry(acp.RegistryLimits{})}
			client.InitializeResult.AgentCapabilities.LoadSession = true
			client.InitializeResult.AgentCapabilities.SessionCapabilities.Resume = &acp.Capability{}
			client.InitializeResult.AgentCapabilities.SessionCapabilities.UnstableFork = &acp.Capability{}
			client.Capabilities.Session = &acp.ClientSessionCapabilities{UnstableCursors: &acp.Capability{}, UnstableRewind: &acp.Capability{}}
			history := &historyFixture{}
			unstable := acp.NewUnstableClient(client, history)
			if err := client.Registry.RegisterRoot("root", "/fixture", nil); err != nil {
				t.Fatal(err)
			}
			updates := make(chan struct{}, 8)
			p := newRegressionPeer(t, client, acp.Handler{Notification: func(context.Context, acp.Request) error {
				updates <- struct{}{}
				return nil
			}}, acp.Limits{})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			returned := make(chan error, 1)
			go func() {
				var err error
				if method == "session/load" {
					_, err = client.LoadSession(ctx, acp.LoadSessionParams{SessionID: "root", CWD: "/fixture"})
				} else {
					_, err = client.ResumeSession(ctx, acp.ResumeSessionParams{SessionID: "root", CWD: "/fixture"})
				}
				returned <- err
			}()
			request := p.next(t, method)
			grant := acp.SessionUpdate{SessionID: "root", Update: json.RawMessage(`{"sessionUpdate":"cursor_update","cursorId":"cursor","capabilities":{"fork":{},"rewind":{}},"anchor":{"type":"agent_message","messageId":"kept","position":"after"},"_meta":{"fixture":7}}`)}
			p.notify(t, "session/update", grant)
			regressionReceive(t, updates)
			assertUnavailable := func() {
				t.Helper()
				cursors := unstable.CursorSnapshot("root")
				if len(cursors) != 1 || cursors[0].Capabilities != nil || cursors[0].Anchor == nil || cursors[0].Anchor.MessageID != "kept" || string(cursors[0].Meta) != `{"fixture":7}` {
					t.Fatalf("replay did not retain descriptor without control: %+v", cursors)
				}
				gateCtx, stop := context.WithTimeout(ctx, time.Second)
				defer stop()
				if err := unstable.Rewind(gateCtx, "root", "cursor"); err == nil {
					t.Fatal("historical cursor enabled rewind")
				}
				if _, err := unstable.Fork(gateCtx, acp.UnstableForkParams{SessionID: "root", CWD: "/fixture", CursorID: "cursor"}); err == nil {
					t.Fatal("historical cursor enabled fork")
				}
				select {
				case frame := <-p.frames:
					t.Fatalf("unavailable cursor sent mutation: %s", frame.Method)
				default:
				}
			}
			assertUnavailable()
			p.reply(t, request, acp.SessionLifecycleResult{}, nil)
			if err := regressionReceive(t, returned); err != nil {
				t.Fatal(err)
			}
			assertUnavailable()
			p.notify(t, "session/update", acp.SessionUpdate{SessionID: "root", Update: json.RawMessage(`{"sessionUpdate":"cursor_update","cursorId":"cursor","_meta":{"fixture":7}}`)})
			regressionReceive(t, updates)
			assertUnavailable()
			p.notify(t, "session/update", grant)
			regressionReceive(t, updates)
			cursors := unstable.CursorSnapshot("root")
			if len(cursors) != 1 || cursors[0].Capabilities == nil || cursors[0].Capabilities.Fork == nil || cursors[0].Capabilities.Rewind == nil {
				t.Fatalf("live cursor did not restore explicitly declared control: %+v", cursors)
			}
			go func() {
				_, err := unstable.Fork(ctx, acp.UnstableForkParams{SessionID: "root", CWD: "/fixture", CursorID: "cursor"})
				returned <- err
			}()
			fork := p.next(t, "session/fork")
			p.reply(t, fork, acp.NewSessionResult{SessionID: "forked"}, nil)
			if err := regressionReceive(t, returned); err != nil {
				t.Fatal(err)
			}
			if _, err := client.Registry.Snapshot("forked"); err != nil {
				t.Fatalf("live cursor fork was not registered: %v", err)
			}
			go func() { returned <- unstable.Rewind(ctx, "root", "cursor") }()
			rewind := p.next(t, "session/rewind")
			p.notify(t, "session/update", acp.SessionUpdate{SessionID: "root", Update: json.RawMessage(`{"sessionUpdate":"session_rewound","cursorId":"cursor"}`)})
			p.reply(t, rewind, struct{}{}, nil)
			if err := regressionReceive(t, returned); err != nil {
				t.Fatal(err)
			}
			history.mu.Lock()
			called := append([]string(nil), history.called...)
			history.mu.Unlock()
			if len(called) != 1 || called[0] != "root:cursor" {
				t.Fatalf("live rewind was not applied: %v", called)
			}
		})
	}
}
