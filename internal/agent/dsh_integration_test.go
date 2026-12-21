package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	chatmodel "spool/internal/model"
)

type dshFixtureStream struct {
	socket      *websocket.Conn
	id, session string
}
type dshFixtureOpen struct {
	Endpoint string
	Args     map[string]json.RawMessage
}
type dshFixture struct {
	t              *testing.T
	server         *httptest.Server
	mu             sync.Mutex
	writes         sync.Mutex
	streams        map[string]dshFixtureStream
	records        map[string][]dshRecord
	cwd            string
	requests       []string
	args           []map[string]json.RawMessage
	promptMode     string
	uploads        map[string]dshFixtureUpload
	uploadFailure  bool
	uploadStarted  chan struct{}
	selectedModels map[string]string
	promptRecords  func(string, int64, string) []dshRecord
	pending        map[string]bool
	sockets        []*websocket.Conn
	eventResults   chan map[string]json.RawMessage
	opens          []dshFixtureOpen
	metadata       *dshSessionFixture
	followSnapshot func(string, map[string]any)
}

func newDSHFixture(t *testing.T) *dshFixture {
	t.Helper()
	f := &dshFixture{t: t, streams: map[string]dshFixtureStream{}, records: map[string][]dshRecord{}, cwd: t.TempDir(), pending: map[string]bool{}, eventResults: make(chan map[string]json.RawMessage, 512)}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(func() {
		f.mu.Lock()
		sockets := append([]*websocket.Conn{}, f.sockets...)
		f.mu.Unlock()
		for _, s := range sockets {
			_ = s.CloseNow()
		}
		f.server.Close()
	})
	return f
}
func (f *dshFixture) send(s dshFixtureStream, value any) {
	f.writes.Lock()
	defer f.writes.Unlock()
	body, _ := json.Marshal(map[string]any{"type": "item", "streamId": s.id, "value": value})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.socket.Write(ctx, websocket.MessageText, body)
}
func (f *dshFixture) publish(id string, records []dshRecord) {
	f.mu.Lock()
	f.records[id] = append(f.records[id], records...)
	targets := []dshFixtureStream{}
	for _, s := range f.streams {
		if s.session == id {
			targets = append(targets, s)
		}
	}
	f.mu.Unlock()
	for _, record := range records {
		for _, s := range targets {
			f.send(s, record)
		}
	}
}

// 同一个 follow 同时承载临时模型块和持久工具记录，结果之后的日志不应重发旧正文。
func (f *dshFixture) publishToolTurn(id string, seq int64) {
	f.mu.Lock()
	var target dshFixtureStream
	for _, stream := range f.streams {
		if stream.session == id {
			target = stream
			break
		}
	}
	f.mu.Unlock()
	revision := int64(0)
	frame := func(kind, attempt string, index int64, chunk string) {
		value := map[string]any{"type": kind, "attemptId": attempt, "revision": revision, "index": index}
		if chunk != "" {
			value["chunk"] = json.RawMessage(chunk)
		}
		f.send(target, map[string]any{"type": "assistant-stream", "frame": value})
		revision++
	}
	persist := func(kind, body string) {
		f.publish(id, []dshRecord{dshTestRecord(seq, kind, body)})
		seq++
	}
	frame("start", "tool-attempt", 0, "")
	frame("chunk", "tool-attempt", 0, `{"type":"tool-call-delta","index":0,"id":"call-a","name":"read_file","argumentsDelta":"{\"path\":\"a\"}"}`)
	frame("chunk", "tool-attempt", 1, `{"type":"tool-call-delta","index":1,"id":"call-b","name":"read_file","argumentsDelta":"{\"path\":\"b\"}"}`)
	frame("chunk", "tool-attempt", 2, `{"type":"usage"}`)
	persist("assistant/message", `{"turn":0,"step":0,"message":{"id":"calls","role":"assistant","content":[{"type":"tool-call","id":"call-a","name":"read_file","arguments":"{\"path\":\"a\"}"},{"type":"tool-call","id":"call-b","name":"read_file","arguments":"{\"path\":\"b\"}"}]}}`)
	persist("tool/call", `{"turn":0,"step":0,"callId":"call-a","name":"read_file","arguments":"{\"path\":\"a\"}"}`)
	persist("tool/call", `{"turn":0,"step":0,"callId":"call-b","name":"read_file","arguments":"{\"path\":\"b\"}"}`)
	// 持久化之后仍到达的 usage 不能重新引入已提交调用的临时身份。
	frame("chunk", "tool-attempt", 3, `{"type":"usage"}`)
	frame("end", "tool-attempt", 4, "")
	persist("tool/result", `{"turn":0,"step":0,"message":{"id":"result-a","role":"tool","toolCallId":"call-a","content":[{"type":"text","text":"a contents"}]}}`)
	persist("tool/result", `{"turn":0,"step":0,"message":{"id":"result-b","role":"tool","toolCallId":"call-b","isError":true,"content":[{"type":"text","text":"b missing"}]}}`)
	for range 12 {
		persist("step/end", `{"turn":0,"step":0}`)
	}
	frame("start", "discarded-answer", 0, "")
	frame("chunk", "discarded-answer", 0, `{"type":"text-delta","index":0,"text":"draft"}`)
	frame("end", "discarded-answer", 1, "")
	// 撤回后相同块再次出现时，必须重新发送给客户端。
	frame("start", "discarded-answer", 0, "")
	frame("chunk", "discarded-answer", 0, `{"type":"text-delta","index":0,"text":"draft"}`)
	frame("end", "discarded-answer", 1, "")
	frame("start", "final-answer", 0, "")
	frame("chunk", "final-answer", 0, `{"type":"text-delta","index":0,"text":"do"}`)
	frame("chunk", "final-answer", 1, `{"type":"text-delta","index":0,"text":"ne"}`)
	frame("chunk", "final-answer", 2, `{"type":"usage"}`)
	persist("assistant/message", `{"turn":0,"step":1,"message":{"id":"answer","role":"assistant","content":[{"type":"text","text":"done"}]}}`)
	frame("end", "final-answer", 3, "")
	persist("turn/end", `{"turn":0,"reason":{"kind":"completed"}}`)
	f.mu.Lock()
	f.pending[id] = false
	f.mu.Unlock()
}

func (f *dshFixture) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/connect" {
		if r.URL.Query().Get("token") != "fixture-token" || r.URL.Query().Get("interactions") != "answer" {
			http.Error(w, "auth", 403)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "dsh-fixture", Value: "owner", Path: "/"})
		w.Header().Set("Location", "/")
		w.WriteHeader(302)
		return
	}
	if _, err := r.Cookie("dsh-fixture"); err != nil {
		http.Error(w, "cookie", 403)
		return
	}
	if r.URL.Path == "/api/session/uploadFileBinary" {
		f.serveAttachmentUpload(w, r)
		return
	}
	if r.URL.Path == "/api/remote.mux" {
		socket, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.sockets = append(f.sockets, socket)
		f.mu.Unlock()
		defer socket.CloseNow()
		for {
			_, body, err := socket.Read(r.Context())
			if err != nil {
				return
			}
			var frame struct {
				Type, StreamID, Endpoint string
				Payload                  struct {
					Args map[string]json.RawMessage `json:"args"`
				} `json:"payload"`
			}
			if json.Unmarshal(body, &frame) != nil {
				return
			}
			key := fmt.Sprintf("%p:%s", socket, frame.StreamID)
			if frame.Type == "cancel" {
				f.mu.Lock()
				delete(f.streams, key)
				f.mu.Unlock()
				continue
			}
			if frame.Type != "open" {
				continue
			}
			f.mu.Lock()
			f.opens = append(f.opens, dshFixtureOpen{Endpoint: frame.Endpoint, Args: frame.Payload.Args})
			f.mu.Unlock()
			s := dshFixtureStream{socket: socket, id: frame.StreamID}
			if frame.Endpoint == "workspace/follow" {
				if f.metadata != nil {
					f.send(s, f.metadata.workspaceBaseline())
				} else {
					f.send(s, map[string]any{"type": "baseline", "value": map[string]any{"archivedSessionIds": []string{}}})
				}
				continue
			}
			if frame.Endpoint == "$events" {
				// ready 帧表示 stream 已可寻址；先登记，避免测试收到 ready 后仍查不到 stream。
				f.mu.Lock()
				f.streams[key] = s
				f.mu.Unlock()
				f.send(s, map[string]any{"type": "ready", "clientId": "generation-1", "host": map[string]any{"home": f.cwd}})
				continue
			}
			if frame.Endpoint != "session/follow" {
				continue
			}
			var request struct {
				Address struct {
					SessionID      string `json:"sessionId"`
					ChildSessionID string `json:"childSessionId"`
				} `json:"address"`
			}
			_ = json.Unmarshal(frame.Payload.Args["request"], &request)
			s.session = request.Address.SessionID
			if request.Address.ChildSessionID != "" {
				s.session = request.Address.ChildSessionID
			}
			f.mu.Lock()
			records := append([]dshRecord{}, f.records[s.session]...)
			f.streams[key] = s
			f.mu.Unlock()
			cursor := int64(-1)
			if len(records) > 0 {
				cursor = records[len(records)-1].Event.Seq
			}
			opening := map[string]any{"type": "snapshot", "header": map[string]any{"id": s.session, "version": 4, "cwd": f.cwd}, "cursor": cursor, "records": records, "hasMore": false}
			if f.metadata != nil {
				opening = f.metadata.follow(s.session, opening)
			}
			if f.followSnapshot != nil {
				f.followSnapshot(s.session, opening)
			}
			f.send(s, opening)
		}
	}
	var envelope struct {
		Type    string `json:"type"`
		RPCID   string `json:"rpcId"`
		Method  string `json:"method"`
		Payload struct {
			Args map[string]json.RawMessage `json:"args"`
		} `json:"payload"`
	}
	if json.NewDecoder(r.Body).Decode(&envelope) != nil || envelope.Type != "client-request" || r.URL.Path != "/api/"+envelope.Method {
		http.Error(w, "envelope", 400)
		return
	}
	f.mu.Lock()
	f.requests = append(f.requests, envelope.Method)
	f.args = append(f.args, envelope.Payload.Args)
	f.mu.Unlock()
	request := map[string]json.RawMessage{}
	_ = json.Unmarshal(envelope.Payload.Args["request"], &request)
	text := func(key string) string { var v string; _ = json.Unmarshal(request[key], &v); return v }
	id := text("sessionId")
	var value any = map[string]any{}
	var failure any
	switch envelope.Method {
	case "session/list", "session/fork", "session/events", "workspace/archiveSession", "workspace/unarchiveSession":
		if f.metadata == nil {
			failure = map[string]any{"code": "unknown", "message": "metadata fixture is not configured"}
		} else {
			value, failure = f.metadata.rpc(envelope.Method, envelope.Payload.Args)
		}
	case "models/catalog":
		value = map[string]any{"default": map[string]any{"provider": "fixture", "model": "first"}, "groups": []any{map[string]any{"id": "fixture", "name": "Fixture", "models": []any{map[string]any{"id": "first", "name": "First", "reasoning": map[string]any{"defaultEffort": "medium", "efforts": []any{map[string]any{"id": "medium", "name": "Medium"}, map[string]any{"id": "high", "name": "High"}}}}, map[string]any{"id": "second", "name": "Second"}}}}}
	case "session/attachment":
		value = f.fixtureImageRead(id, request["attachment"])
		if value == nil {
			failure = map[string]any{"code": "not-found", "message": "image missing"}
		}
	case "permissionPresets/catalog":
		value = map[string]any{"options": []any{map[string]any{"value": "read-only", "name": "Read only"}, map[string]any{"value": "workspace-write", "name": "Workspace write"}, map[string]any{"value": "auto", "name": "Auto"}}, "defaultPreset": "workspace-write"}
	case "session/projections":
		value = map[string]any{"kind": "sequenced", "asOfSeq": 0, "values": map[string]any{"workingDirectory": f.cwd, "permissions": map[string]any{"currentValue": "workspace-write"}, "modelSelection": map[string]any{"lastUsed": nil, "next": nil}}}
		if f.metadata != nil {
			value = f.metadata.projections(id, value)
		}
	case "session/create":
		f.mu.Lock()
		id = fmt.Sprintf("session-%d", len(f.records))
		f.records[id] = []dshRecord{}
		f.mu.Unlock()
		value = map[string]any{"sessionId": id}
	case "session/state":
		f.mu.Lock()
		records := f.records[id]
		running := f.pending[id]
		f.mu.Unlock()
		value = map[string]any{"cursor": len(records) - 1, "active": true, "running": running, "queue": []any{}, "pendingInput": []any{}}
		if f.metadata != nil {
			value = f.metadata.state(id, value)
		}
	case "session/selectModel":
		f.mu.Lock()
		if f.selectedModels == nil {
			f.selectedModels = make(map[string]string)
		}
		f.selectedModels[id] = text("model")
		f.mu.Unlock()
		value = map[string]any{"selected": map[string]any{"provider": text("provider"), "model": text("model"), "reasoningEffort": text("reasoningEffort")}}
	case "permissionPresets/set":
		value = map[string]any{"currentValue": text("preset")}
	case "session/rename":
		value = map[string]any{"title": text("title"), "seq": 0}
	case "session/prompt":
		f.mu.Lock()
		start := int64(len(f.records[id]))
		mode := f.promptMode
		f.pending[id] = mode == "pending" || mode == "tools"
		f.mu.Unlock()
		rpc, _ := json.Marshal(map[string]any{"id": "input-" + id, "role": "user", "source": map[string]any{"kind": "user", "rpcId": text("requestId")}, "content": []any{map[string]any{"type": "text", "text": "hello"}}})
		if content := f.nativeUploadedContent(id, request["content"]); len(content) > 0 {
			f.mu.Lock()
			textOnly := f.selectedModels[id] == "second"
			f.mu.Unlock()
			if textOnly {
				for _, block := range content {
					if item, ok := block.(map[string]any); ok && item["type"] == "image" {
						failure = map[string]any{"code": "session/attachment-invalid", "message": "Model does not support image input", "details": map[string]any{"reason": "MODEL_DOES_NOT_SUPPORT_IMAGES"}}
					}
				}
				if failure != nil {
					break
				}
			}
			rpc, _ = json.Marshal(map[string]any{"id": "input-" + id, "role": "user", "source": map[string]any{"kind": "user", "rpcId": text("requestId")}, "content": content})
		}
		records := []dshRecord{dshTestRecord(start, "turn/start", `{"turn":0}`), dshTestRecord(start+1, "user/message", string(rpc))}
		if mode == "context" {
			records = append(records, dshTestRecord(start+2, "user/message", `{"id":"injected","role":"user","source":{"kind":"context"},"content":[{"type":"text","text":"<system-reminder>session, skills and time</system-reminder>"}]}`))
		}
		if mode != "pending" && mode != "tools" {
			next := start + int64(len(records))
			records = append(records, dshTestRecord(next, "assistant/message", `{"turn":0,"step":0,"message":{"id":"answer","role":"assistant","source":{"kind":"model","model":"first"},"content":[{"type":"reasoning","text":"think"},{"type":"text","text":"hello back"}]},"stream":[]}`), dshTestRecord(next+1, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`))
		}
		if f.promptRecords != nil {
			records = f.promptRecords(id, start, text("requestId"))
		}
		f.publish(id, records)
		if mode == "tools" {
			f.publishToolTurn(id, start+int64(len(records)))
		}
		value = map[string]any{"accepted": true}
	case "session/cancel":
		f.mu.Lock()
		f.pending[id] = false
		f.mu.Unlock()
		value = map[string]any{"accepted": true}
	case "session/updateQueue":
		value = map[string]any{"accepted": true}
	case "$events/result":
		f.eventResults <- envelope.Payload.Args
	case "fixture/failure":
		failure = map[string]any{"code": "fixture/rejected", "message": "rejected"}
	default:
		failure = map[string]any{"code": "unknown", "message": "unknown method"}
	}
	result := map[string]any{"ok": failure == nil}
	if failure == nil {
		result["value"] = value
	} else {
		result["error"] = failure
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": envelope.RPCID, "result": result})
}
func (f *dshFixture) client(t *testing.T) *dshClient {
	t.Helper()
	u, _ := url.Parse(f.server.URL + "/connect?token=fixture-token")
	client, err := connectDSH(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client
}
func (f *dshFixture) runner(t *testing.T) *DSHRunner {
	t.Helper()
	client := f.client(t)
	r := NewDSHRunner()
	binary, _ := os.Executable()
	r.ConfigureDSH(binary, "")
	done := make(chan struct{})
	r.host = &dshHost{client: client, clientID: "generation-1", home: f.cwd, done: done, control: agentProcessControl{stop: func() error { close(done); return nil }}}
	r.hostBinary = binary
	r.connection = client.ctx
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r
}

func TestDSHApprovalUsesExactToolArguments(t *testing.T) {
	f := newDSHFixture(t)
	c := f.client(t)
	r := NewDSHRunner()
	f.publish("session-tool", []dshRecord{dshTestRecord(0, "turn/start", `{"turn":0}`), dshTestRecord(1, "tool/call", `{"turn":0,"step":0,"callId":"call-test","name":"shell","arguments":"{\"command\":\"pwd\"}"}`)})
	event := dshRemoteEvent{Event: "approval/request", EventID: "approval-1", AgentID: "session-tool", Request: json.RawMessage(`{"toolName":"shell","callId":"call-test","reason":"run command"}`)}
	value, err := r.answerDSHEvent(context.Background(), c, event, func(ctx context.Context, form chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		if !strings.Contains(form.Detail, `"command":"pwd"`) {
			t.Errorf("missing exact tool arguments: %s", form.Detail)
		}
		return chatmodel.ApprovalResponse{Decision: "allow"}, nil
	})
	if err != nil || value != "allowed-once" {
		t.Fatalf("value=%v err=%v", value, err)
	}
}
func TestDSHEventsRouteOnlyCurrentSessionAndReleaseCompleted(t *testing.T) {
	f := newDSHFixture(t)
	c := f.client(t)
	r := NewDSHRunner()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, Approve: func(context.Context, chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		return chatmodel.ApprovalResponse{Decision: "allow"}, nil
	}}
	chat, _, release, err := r.reserve(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err = r.bind(q, chat, "session-owned"); err != nil {
		t.Fatal(err)
	}
	stream, err := c.open(ctx, "$events", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	var opening map[string]any
	if err = stream.next(ctx, &opening); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { r.events(nil, stream, "generation-1"); close(done) }()
	defer func() { c.Close(); <-done }()
	// Sequential replies deliberately exceed the pending limit; finished events must release their slot.
	for i := 0; i < 270; i++ {
		f.mu.Lock()
		var target dshFixtureStream
		for _, s := range f.streams {
			if s.session == "" {
				target = s
			}
		}
		f.mu.Unlock()
		agentID := "session-owned"
		if i == 269 {
			agentID = "session-other"
		}
		f.send(target, map[string]any{"type": "waterfall", "event": "approval/request", "eventId": fmt.Sprintf("event-%d", i), "agentId": agentID, "request": map[string]any{"toolName": "shell"}})
		select {
		case result := <-f.eventResults:
			var outcome struct {
				Kind  string `json:"kind"`
				Value string `json:"value"`
			}
			_ = json.Unmarshal(result["outcome"], &outcome)
			if i == 269 {
				if outcome.Kind != "next" {
					t.Fatalf("foreign session=%+v", outcome)
				}
			} else if outcome.Kind != "result" || outcome.Value != "allowed-once" {
				t.Fatalf("owned session=%+v", outcome)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("event %d not answered: %v", i, c.ctx.Err())
		}
	}
}
func TestDSHStructuredQuestionsPreserveLabels(t *testing.T) {
	f := newDSHFixture(t)
	c := f.client(t)
	event := dshRemoteEvent{EventID: "q1", AgentID: "session-owned", Request: json.RawMessage(`{"questions":[{"id":"a","question":"Choose","options":[{"label":"One"},{"label":"Two"}],"multiSelect":true},{"id":"b","question":"Detail"}]}`)}
	value, err := dshAnswerQuestions(context.Background(), c, event, func(_ context.Context, form chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		return chatmodel.ApprovalResponse{Decision: "submit", Content: map[string]any{"0": []any{"Two"}, "1": "custom reply"}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(value)
	if string(body) != `{"answers":[{"id":"a","selected":["Two"]},{"custom":"custom reply","id":"b","selected":[]}]}` {
		t.Fatalf("answer=%s", body)
	}
}
func TestDSHTransportEnvelopeAndFailure(t *testing.T) {
	f := newDSHFixture(t)
	c := f.client(t)
	var value dshCatalog
	if err := c.call(context.Background(), "models/catalog", map[string]any{}, &value); err != nil || len(value.Groups) != 1 {
		t.Fatalf("catalog=%+v err=%v", value, err)
	}
	err := c.call(context.Background(), "fixture/failure", map[string]any{}, nil)
	var remote *dshRemoteError
	if !errors.As(err, &remote) || remote.Code != "fixture/rejected" {
		t.Fatalf("HTTP 200 failure hidden: %v", err)
	}
}
func TestDSHConfigUsesNativeValuesAndOmitsDefaultWrites(t *testing.T) {
	f := newDSHFixture(t)
	r := f.runner(t)
	q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd}
	state, err := r.Prepare(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if state.NativeSessionID == "" || state.ConfigOptions[2].Options[0].Value != "read-only" {
		t.Fatalf("state=%+v", state)
	}
	f.mu.Lock()
	methods := append([]string{}, f.requests...)
	f.mu.Unlock()
	for _, m := range methods {
		if m == "session/selectModel" || m == "permissionPresets/set" {
			t.Fatalf("default prepare changed config: %v", methods)
		}
	}
	q.NativeSessionID = state.NativeSessionID
	q.ConfigOptions = chatmodel.AgentConfigSettings{"permission": json.RawMessage(`"read-only"`), "reasoning_effort": json.RawMessage(`"high"`)}
	if _, err = r.Prepare(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	q.ConfigOptions = chatmodel.AgentConfigSettings{"permission": json.RawMessage(`"auto"`)}
	if _, err = r.Prepare(context.Background(), q); err == nil {
		t.Fatal("auto without integration accepted")
	}
}
func TestDSHRunnerCompletesNativeTurnAndHistory(t *testing.T) {
	f := newDSHFixture(t)
	f.promptMode = "context"
	r := f.runner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	q := AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, Prompt: "hello"}
	var events []AgentEvent
	result, err := r.Run(ctx, q, func(e AgentEvent) error { events = append(events, e); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if result.Text != "hello back" || !result.PartsFinal || len(result.Parts) != 2 || result.TurnID == "" {
		t.Fatalf("result=%+v", result)
	}
	for _, p := range result.Parts {
		if p.Role == "user" {
			t.Fatal("output contains user body")
		}
	}
	history, err := r.History(ctx, result.SessionID)
	if err != nil || history.Status != "available" || len(history.Turns) != 1 || len(history.Parts) != 3 {
		t.Fatalf("history=%+v err=%v", history, err)
	}
	if history.Turns[0].Prompt != "hello" || strings.Contains(history.Turns[0].Prompt, "system-reminder") || history.Version != "4:4:projection:"+dshHistoryProjectionVersion {
		t.Fatalf("history includes context or has a stale projection version: %+v", history)
	}
	if len(events) < 3 || events[0].Type != "session" {
		t.Fatalf("events=%+v", events)
	}
	for _, event := range events {
		if event.Part != nil && strings.Contains(event.Part.Text, "system-reminder") {
			t.Fatal("live output exposed native context")
		}
	}
}
func TestDSHRunnerStreamsOnlyChangedToolParts(t *testing.T) {
	f := newDSHFixture(t)
	f.promptMode = "tools"
	r := f.runner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	counts := map[[3]string]int{}
	drafts := 0
	var textUpdates []string
	result, err := r.Run(ctx, AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, Prompt: "hello"}, func(event AgentEvent) error {
		if event.Type == "retract" {
			for _, id := range event.RetractedIDs {
				if id == "call-a" || id == "call-b" {
					t.Errorf("committed tool call was retracted: %s", id)
				}
			}
		}
		if part := event.Part; part != nil {
			if !part.Replace {
				t.Errorf("live body is not a complete replacement: %+v", part)
			}
			if part.Text == "draft" {
				drafts++
			}
			if part.ID == dshIdentity("final-answer", "block", 0) {
				textUpdates = append(textUpdates, part.Text)
			}
			if part.Kind == "tool_use" || part.Kind == "tool_result" {
				counts[[3]string{part.ID, part.Kind, part.Text}]++
			}
		}
		return nil
	})
	if err != nil || result.Text != "done" || len(result.Parts) != 5 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if len(counts) != 4 {
		t.Fatalf("call/result identities were lost: %v", counts)
	}
	for identity, count := range counts {
		// 临时调用提交后补充时间和原生归属，调用可以更新一次；结果仅发送一次。
		want := 1
		if identity[1] == "tool_use" {
			want = 2
		}
		if count != want {
			t.Errorf("unchanged part was resent: %v appeared %d times, want %d", identity, count, want)
		}
	}
	if drafts != 2 {
		t.Fatalf("retracted body was suppressed on reappearance: %d", drafts)
	}
	if !reflect.DeepEqual(textUpdates, []string{"do", "done"}) {
		t.Fatalf("text changes were lost or unchanged chunks were resent: %v", textUpdates)
	}
}

func TestDSHStopKeepsOtherChatAndHost(t *testing.T) {
	f := newDSHFixture(t)
	f.promptMode = "pending"
	r := f.runner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	ids := []string{chatmodel.NewID(), chatmodel.NewID()}
	done := make(chan error, 2)
	for _, id := range ids {
		go func(id string) {
			_, err := r.Run(ctx, AgentRequest{ChatID: id, TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, Prompt: "hello"}, nil)
			done <- err
		}(id)
	}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		f.mu.Lock()
		count := 0
		for _, running := range f.pending {
			if running {
				count++
			}
		}
		f.mu.Unlock()
		if count == 2 {
			break
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatal("two chats did not start")
		}
	}
	r.Stop(ids[0])
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("stop=%v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if r.host.client.ctx.Err() != nil {
		t.Fatal("Stop killed shared host")
	}
	other := r.Snapshot(ids[1])
	if other == nil || other.Status != "running" {
		t.Fatalf("other chat=%+v", other)
	}
	r.Stop(ids[1])
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
func TestDSHNativeSessionExecutionIsExclusive(t *testing.T) {
	r := NewDSHRunner()
	q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH}
	first, _, release, err := r.reserve(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err = r.bind(q, first, "session-shared"); err != nil {
		t.Fatal(err)
	}
	secondQ := q
	secondQ.ChatID = chatmodel.NewID()
	second, _, releaseSecond, err := r.reserve(context.Background(), secondQ)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseSecond()
	if err = r.bind(secondQ, second, "session-shared"); err == nil {
		t.Fatal("same native session admitted twice")
	}
}
func TestDSHStartupPreservesUserConfiguration(t *testing.T) {
	t.Setenv("DSH_HOME", filepath.Join(t.TempDir(), "user-config"))
	cmd := dshCommand(context.Background(), "dsh", "", dshHostArgs...)
	want := append([]string{"dsh"}, dshHostArgs...)
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("args=%v", cmd.Args)
	}
	for _, arg := range cmd.Args {
		if strings.Contains(arg, "patch") || strings.Contains(arg, "telemetry") || strings.Contains(arg, "preset") {
			t.Fatalf("extra setting: %s", arg)
		}
	}
	for _, entry := range cmd.Environ() {
		if strings.HasPrefix(entry, "DSH_HOME=") && entry != "DSH_HOME="+os.Getenv("DSH_HOME") {
			t.Fatalf("home overridden: %q", entry)
		}
	}
}

func TestDSHInstalledCLI(t *testing.T) {
	binary := os.Getenv("SPOOL_DSH_TEST_BIN")
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for an isolated installed CLI check")
	}
	root := t.TempDir()
	for _, name := range []string{"home", "dsh", "xdg", "workspace"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("USERPROFILE", filepath.Join(root, "home"))
	t.Setenv("DSH_HOME", filepath.Join(root, "dsh"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "xdg"))
	for _, key := range []string{"DEEPSEEK_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY"} {
		t.Setenv(key, "")
	}
	// 使用 loopback Messages 服务，验证真实 CLI 的完整原生事件，不读取真实 provider。
	var modelCalls int
	var modelMu sync.Mutex
	var askQuestion bool
	var modelUserInputs []string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		request.Body.Close()
		var payload struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &payload)
		modelMu.Lock()
		questionInput := false
		for _, message := range payload.Messages {
			if message.Role != "user" {
				continue
			}
			modelUserInputs = append(modelUserInputs, string(message.Content))
			var blocks []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			if json.Unmarshal(message.Content, &blocks) == nil {
				for _, block := range blocks {
					if block.Type == "text" && block.Text == "Ask the test question" {
						questionInput = true
					}
				}
			}
		}
		modelCalls++
		question := askQuestion && questionInput
		if question {
			askQuestion = false
		}
		modelMu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if question {
			messages := []struct {
				event string
				value any
			}{
				{"message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": "fixture-question", "type": "message", "role": "assistant", "model": "deepseek-flash", "content": []any{}, "usage": map[string]any{"input_tokens": 1, "output_tokens": 0}}}},
				{"content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "tool_use", "id": "question-call", "name": "ask_user_question", "input": map[string]any{}}}},
				{"content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": `{"questions":[{"id":"q","question":"Choose test value","options":[{"label":"One"},{"label":"Two"}]}]}`}}},
				{"content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}},
				{"message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "tool_use"}, "usage": map[string]any{"output_tokens": 10}}},
				{"message_stop", map[string]any{"type": "message_stop"}},
			}
			for _, message := range messages {
				body, _ := json.Marshal(message.value)
				_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", message.event, body)
			}
			return
		}
		_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"fixture-message\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"deepseek-flash\",\"content\":[],\"stop_reason\":null,\"stop_sequence\":null,\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\nevent: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"local fixture reply\"}}\n\nevent: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\",\"stop_sequence\":null},\"usage\":{\"output_tokens\":3}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer provider.Close()
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")
	r := NewDSHRunner()
	r.ConfigureDSH(binary, "")
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	catalog, err := r.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	state, err := r.Prepare(ctx, AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: filepath.Join(root, "workspace")})
	if err != nil {
		t.Fatal(err)
	}
	if state.NativeSessionID == "" || !state.Connected {
		t.Fatalf("state=%+v", state)
	}
	history, err := r.History(ctx, state.NativeSessionID)
	if err != nil || history.Status != "available" {
		t.Fatalf("history status=%s err=%v", history.Status, err)
	}
	if len(history.Parts) != 0 {
		t.Fatalf("empty session has %d parts", len(history.Parts))
	}
	result, err := r.Run(ctx, AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: filepath.Join(root, "workspace"), NativeSessionID: state.NativeSessionID, Prompt: "Return the test reply"}, nil)
	if err != nil {
		t.Fatalf("native turn: %v", err)
	}
	if result.Text != "local fixture reply" || len(result.Parts) == 0 {
		t.Fatalf("native result=%+v", result)
	}
	history, err = r.History(ctx, result.SessionID)
	if err != nil || len(history.Turns) != 1 || history.Turns[0].Prompt != "Return the test reply" || len(history.Parts) != 2 || history.Parts[0].Role != "user" || history.Parts[1].Role != "assistant" {
		t.Fatalf("native context leaked into visible history: turns=%d parts=%d err=%v", len(history.Turns), len(history.Parts), err)
	}
	modelMu.Lock()
	calls := modelCalls
	modelMu.Unlock()
	if calls == 0 {
		t.Fatal("local provider was not called")
	}
	modelMu.Lock()
	askQuestion = true
	modelMu.Unlock()
	answered := false
	result, err = r.Run(ctx, AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: filepath.Join(root, "workspace"), Prompt: "Ask the test question", Approve: func(_ context.Context, form chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		answered = true
		if len(form.Fields) != 1 {
			return chatmodel.ApprovalResponse{}, fmt.Errorf("unexpected question form")
		}
		return chatmodel.ApprovalResponse{Decision: "submit", Content: map[string]any{"0": "Two"}}, nil
	}}, nil)
	if err != nil {
		t.Fatalf("native tool/question turn: %v", err)
	}
	if !answered || result.Text != "local fixture reply" {
		t.Fatalf("question answered=%v text=%q", answered, result.Text)
	}
	var nativeAttachments []struct{ sessionID, partID, kind string }
	for _, prompt := range []string{"Inspect the synthetic attachments", ""} {
		t.Run(fmt.Sprintf("attachments-text=%t", prompt != ""), func(t *testing.T) {
			image := dshTestAttachment(t, "photo.png", "image/png", dshTestPNG(t))
			file := dshTestAttachment(t, "notes.txt", "text/plain", []byte("synthetic notes"))
			file.Name = "notes?.txt" // 通过上传元数据测试规范化，不创建 Windows 非法磁盘文件名。
			files := []chatmodel.AgentAttachment{image, file}
			modelMu.Lock()
			before := len(modelUserInputs)
			modelMu.Unlock()
			result, err := r.Run(ctx, AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: filepath.Join(root, "workspace"), Prompt: prompt, Files: files, Attachments: files}, nil)
			if err != nil {
				t.Fatal("installed native attachment turn", err)
			}
			history, err := r.History(ctx, result.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			var attachments []chatmodel.Part
			for _, part := range history.Parts {
				if part.Role == "user" && part.NativeAttachment != nil {
					attachments = append(attachments, part)
				}
			}
			if len(attachments) != 2 || attachments[0].Kind != "image" || attachments[1].Kind != "file" {
				t.Fatalf("native attachment order %+v", attachments)
			}
			for _, part := range attachments {
				nativeAttachments = append(nativeAttachments, struct{ sessionID, partID, kind string }{result.SessionID, part.ID, part.Kind})
				loaded, data, err := r.Attachment(ctx, result.SessionID, part.ID, filepath.Join(root, "workspace"))
				if err != nil || loaded.ID != part.ID || len(data) == 0 {
					t.Fatalf("installed attachment read: %v", err)
				}
				if part.Kind == "file" && string(data) != "synthetic notes" {
					t.Fatal("native file bytes changed")
				}
			}
			modelMu.Lock()
			inputs := append([]string(nil), modelUserInputs[before:]...)
			modelMu.Unlock()
			visible := strings.Join(inputs, "\n")
			if !strings.Contains(visible, `"image"`) || !strings.Contains(visible, "notes_.txt") {
				t.Fatal("native model request did not receive image and file handle")
			}
		})
	}
	t.Run("text-only-model", func(t *testing.T) {
		file := dshTestAttachment(t, "photo.png", "image/png", dshTestPNG(t))
		modelID := ""
		for _, entry := range catalog.Models {
			var selection []string
			if json.Unmarshal([]byte(entry.Model), &selection) == nil && len(selection) == 2 && selection[1] == "deepseek-v4-pro" {
				modelID = entry.Model
				break
			}
		}
		if modelID == "" {
			t.Skip("installed catalog does not expose the built-in text-only model")
		}
		model, _ := json.Marshal(modelID)
		result, err := r.Run(ctx, AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: filepath.Join(root, "workspace"), Files: []chatmodel.AgentAttachment{file}, ConfigOptions: chatmodel.AgentConfigSettings{"model": model}}, nil)
		if err == nil || !strings.Contains(err.Error(), "does not support image input") {
			t.Fatalf("native text-only admission: %v", err)
		}
		history, err := r.History(ctx, result.SessionID)
		if err != nil || len(history.Parts) != 0 || len(history.Turns) != 0 {
			t.Fatalf("rejected image persisted: parts=%d turns=%d err=%v", len(history.Parts), len(history.Turns), err)
		}
	})
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := NewDSHRunner()
	restarted.ConfigureDSH(binary, "")
	defer restarted.Close()
	for _, ref := range nativeAttachments {
		_, data, err := restarted.Attachment(ctx, ref.sessionID, ref.partID, filepath.Join(root, "workspace"))
		if err != nil || len(data) == 0 {
			t.Fatalf("attachment after Host restart: %v", err)
		}
		if ref.kind == "file" && string(data) != "synthetic notes" {
			t.Fatal("file changed after Host restart")
		}
	}
}
