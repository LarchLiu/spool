package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	chatmodel "spool/internal/model"
)

func TestDSHHostReadinessRetainsUnverifiedHost(t *testing.T) {
	for _, reason := range []string{"exited", "output ended", "cancelled", "timed out", "ownership"} {
		for _, cleanupFails := range []bool{false, true} {
			name := reason + "/clean"
			if cleanupFails {
				name = reason + "/cleanup-error"
			}
			t.Run(name, func(t *testing.T) {
				cleanupErr := errors.New("fixture cleanup failed")
				h := &dshHost{done: make(chan struct{}), outputDone: make(chan struct{})}
				stops := 0
				h.control.stop = func() error {
					stops++
					if reason != "exited" {
						close(h.done)
					}
					if cleanupFails {
						return cleanupErr
					}
					return nil
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				switch reason {
				case "exited":
					close(h.done)
				case "output ended":
					close(h.outputDone)
				case "cancelled":
					cancel()
				}
				var host *dshHost
				var err error
				if reason == "ownership" {
					host, err = h.startupFailed(errors.New("DSH host process ownership could not be verified"))
				} else {
					timeout := time.Minute
					if reason == "timed out" {
						timeout = time.Millisecond
					}
					host, err = h.awaitReadiness(ctx, make(chan *url.URL), timeout)
				}
				if err == nil {
					t.Fatal("startup failure was lost")
				}
				if reason == "cancelled" && !errors.Is(err, context.Canceled) {
					t.Fatalf("request cancellation was lost: %v", err)
				}
				if reason != "cancelled" && !strings.Contains(err.Error(), reason) {
					t.Fatalf("startup reason was lost: %v", err)
				}
				if cleanupFails {
					if host != h || !errors.Is(err, cleanupErr) || !errors.Is(host.Close(), cleanupErr) {
						t.Fatalf("cleanup failure or Host was lost: host=%p err=%v", host, err)
					}
				} else if host != nil {
					t.Fatal("successfully cleaned Host was retained")
				}
				if stops != 1 {
					t.Fatalf("cleanup called %d times", stops)
				}
			})
		}
	}
}

func TestDSHHostReadinessRequiresConfirmedTermination(t *testing.T) {
	h := &dshHost{done: make(chan struct{}), control: agentProcessControl{stop: func() error { return nil }}}
	defer close(h.done)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	host, err := h.awaitReadiness(ctx, make(chan *url.URL), time.Minute)
	if host != h || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "cleanup is unverified") {
		t.Fatalf("unconfirmed termination was lost: host=%p err=%v", host, err)
	}
}

func TestDSHHostReadinessReturnsReadyHost(t *testing.T) {
	u, err := url.Parse("http://127.0.0.1:1234/connect?token=fixture")
	if err != nil {
		t.Fatal(err)
	}
	h := &dshHost{done: make(chan struct{}), outputDone: make(chan struct{})}
	ready := make(chan *url.URL, 1)
	ready <- u
	host, err := h.awaitReadiness(t.Context(), ready, time.Second)
	if host != h || err != nil || h.startup != u {
		t.Fatalf("ready Host was not returned: host=%p err=%v", host, err)
	}
}

type dshQuestionTestStream struct {
	socket   *websocket.Conn
	id       string
	endpoint string
}

type dshQuestionTestHost struct {
	opened    chan dshQuestionTestStream
	cancelled chan string
	results   chan json.RawMessage
	writes    sync.Mutex
	socketsMu sync.Mutex
	sockets   []*websocket.Conn
}

func newDSHQuestionTestHost(t *testing.T) (*dshQuestionTestHost, *dshClient) {
	t.Helper()
	f := &dshQuestionTestHost{opened: make(chan dshQuestionTestStream, 8), cancelled: make(chan string, 8), results: make(chan json.RawMessage, 8)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/connect":
			http.SetCookie(w, &http.Cookie{Name: "fixture", Value: "owner", Path: "/"})
			w.Header().Set("Location", "/")
			w.WriteHeader(http.StatusFound)
		case "/api/remote.mux":
			socket, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer socket.CloseNow()
			f.socketsMu.Lock()
			f.sockets = append(f.sockets, socket)
			f.socketsMu.Unlock()
			for {
				_, body, err := socket.Read(r.Context())
				if err != nil {
					return
				}
				var frame struct{ Type, StreamID, Endpoint string }
				if json.Unmarshal(body, &frame) != nil {
					return
				}
				switch frame.Type {
				case "open":
					f.opened <- dshQuestionTestStream{socket: socket, id: frame.StreamID, endpoint: frame.Endpoint}
				case "cancel":
					f.cancelled <- frame.StreamID
				}
			}
		case "/api/$events/result":
			var request struct {
				RPCID   string `json:"rpcId"`
				Payload struct {
					Args json.RawMessage `json:"args"`
				} `json:"payload"`
			}
			if json.NewDecoder(r.Body).Decode(&request) != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.results <- request.Payload.Args
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": request.RPCID, "result": map[string]any{"ok": true}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(func() {
		f.socketsMu.Lock()
		defer f.socketsMu.Unlock()
		for _, socket := range f.sockets {
			_ = socket.CloseNow()
		}
		server.Close()
	})
	u, _ := url.Parse(server.URL + "/connect?token=fixture")
	c, err := connectDSH(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return f, c
}

func (f *dshQuestionTestHost) stream(t *testing.T, endpoint string) dshQuestionTestStream {
	t.Helper()
	select {
	case stream := <-f.opened:
		if stream.endpoint != endpoint {
			t.Fatalf("opened %q, want %q", stream.endpoint, endpoint)
		}
		return stream
	case <-time.After(3 * time.Second):
		t.Fatalf("stream %q was not opened", endpoint)
		return dshQuestionTestStream{}
	}
}

func (f *dshQuestionTestHost) send(t *testing.T, stream dshQuestionTestStream, kind string, value any) {
	t.Helper()
	f.writes.Lock()
	defer f.writes.Unlock()
	body, err := json.Marshal(map[string]any{"type": kind, "streamId": stream.id, "value": value})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := stream.socket.Write(ctx, websocket.MessageText, body); err != nil {
		t.Fatal(err)
	}
}

func TestDSHQuestionTimeoutUpdatesKeepApprovalSubmittable(t *testing.T) {
	for _, mode := range []string{"held", "extended", "watch-ended", "native-cancel"} {
		t.Run(mode, func(t *testing.T) {
			f, c := newDSHQuestionTestHost(t)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			shown := make(chan context.Context, 1)
			submit := make(chan struct{})
			r := NewDSHRunner()
			r.sessions["session-question"] = "chat-question"
			r.chats["chat-question"] = &dshChat{busy: true, session: "session-question", turnCtx: ctx, approve: func(ctx context.Context, form chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
				shown <- ctx
				select {
				case <-ctx.Done():
					return chatmodel.ApprovalResponse{}, ctx.Err()
				case <-submit:
					return chatmodel.ApprovalResponse{Decision: "submit", Content: map[string]any{"0": "Yes"}}, nil
				}
			}}
			events, err := c.open(ctx, "$events", map[string]any{})
			if err != nil {
				t.Fatal(err)
			}
			eventStream := f.stream(t, "$events")
			done := make(chan struct{})
			go func() { defer close(done); r.events(nil, events, "client-question") }()
			defer func() { c.Close(); <-done }()
			f.send(t, eventStream, "item", map[string]any{"type": "waterfall", "event": "user-questions/request", "eventId": "event-question", "agentId": "session-question", "request": json.RawMessage(`{"questions":[{"id":"q1","question":"Continue?","options":[{"label":"Yes"}]}],"timeout":{"id":"timeout-question"}}`)})
			watch := f.stream(t, "userQuestions/watchTimeout")
			f.send(t, watch, "item", map[string]any{"held": mode == "native-cancel", "remainingMs": 20})
			var formCtx context.Context
			select {
			case formCtx = <-shown:
			case <-ctx.Done():
				t.Fatal("approval was not shown")
			}
			if mode == "watch-ended" {
				f.send(t, watch, "end", nil)
				select {
				case <-formCtx.Done():
					t.Fatalf("watch completion prematurely cancelled approval: %v", formCtx.Err())
				case <-time.After(60 * time.Millisecond):
				}
			} else {
				remaining := 10000
				if mode == "native-cancel" {
					remaining = 0
				}
				// More than a transport buffer of updates verifies continued consumption.
				ticker := time.NewTicker(time.Millisecond)
				defer ticker.Stop()
				for range 140 {
					f.send(t, watch, "item", map[string]any{"held": mode == "held", "remainingMs": remaining})
					select {
					case <-formCtx.Done():
						t.Fatalf("native timeout update prematurely cancelled approval: %v", formCtx.Err())
					case <-ticker.C:
					}
				}
			}
			if mode == "native-cancel" {
				f.send(t, eventStream, "item", map[string]any{"type": "cancel", "eventId": "event-question"})
				select {
				case <-formCtx.Done():
				case <-ctx.Done():
					t.Fatal("native cancellation did not revoke approval")
				}
				c.Close()
				<-done
				select {
				case result := <-f.results:
					t.Fatalf("cancelled question submitted a result: %s", result)
				default:
				}
				return
			}
			close(submit)
			select {
			case result := <-f.results:
				var submitted struct {
					ClientID string `json:"clientId"`
					EventID  string `json:"eventId"`
					Outcome  struct {
						Kind  string          `json:"kind"`
						Value json.RawMessage `json:"value"`
					} `json:"outcome"`
				}
				if err := json.Unmarshal(result, &submitted); err != nil || submitted.ClientID != "client-question" || submitted.EventID != "event-question" || submitted.Outcome.Kind != "result" || string(submitted.Outcome.Value) != `{"answers":[{"id":"q1","selected":["Yes"]}]}` {
					t.Fatalf("approval result was not submitted: %s (%v)", result, err)
				}
			case <-ctx.Done():
				t.Fatalf("approval result was not submitted: %v", formCtx.Err())
			}
		})
	}
}
