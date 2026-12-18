package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type workspaceCompactRunner struct {
	*workspaceDSHCommandRunner
	compactMu sync.Mutex
	started   chan struct{}
	finish    chan struct{}
	cleanup   chan struct{}
	calls     int
	failed    bool
}

func (r *workspaceCompactRunner) DSHHistory(ctx context.Context, id string) (agent.DSHHistory, error) {
	history, err := r.workspaceDSHCommandRunner.DSHHistory(ctx, id)
	if err == nil && history.Parts == nil {
		history.Parts = []chatmodel.Part{}
	}
	return history, err
}

func (r *workspaceCompactRunner) DSHCommands(ctx context.Context, q agent.AgentRequest) ([]chatmodel.SlashCommand, bool, error) {
	commands, _, err := r.workspaceDSHCommandRunner.DSHCommands(ctx, q)
	return append(commands, chatmodel.SlashCommand{Name: "compact", DisplayName: "Compact context", Description: "Compact older conversation history", Kind: "control", Builtin: true, Scope: "native", ArgumentPolicy: "none", ExecutionMode: "operation"}), true, err
}
func (r *workspaceCompactRunner) DSHCompact(ctx context.Context, q agent.AgentRequest, command string, started func()) (agent.DSHCommandResult, error) {
	if err := q.BeforeTranscript(ctx); err != nil {
		return agent.DSHCommandResult{Status: "failed"}, err
	}
	r.compactMu.Lock()
	r.calls++
	begin, finish, cleanup, failed := r.started, r.finish, r.cleanup, r.failed
	r.compactMu.Unlock()
	if started != nil {
		started()
	}
	close(begin)
	status := "completed"
	var err error
	select {
	case <-finish:
	case <-ctx.Done():
		status, err = "unknown", ctx.Err()
	}
	if cleanup != nil {
		<-cleanup
	}
	if failed {
		status, err = "failed", errors.New("native save failed")
	}
	r.mu.Lock()
	r.histories[q.NativeSessionID] = agent.DSHHistory{SessionID: q.NativeSessionID, WorkingDirectory: q.WorkingDirectory, Version: "compact:2", Status: "available", Parts: []chatmodel.Part{}, Turns: []chatmodel.Turn{}}
	r.mu.Unlock()
	return agent.DSHCommandResult{Status: status, HistoryStatus: "confirmed", Text: "Context compaction " + status + "."}, err
}
func compactWorkspaceHarness(t *testing.T) (*Store, *App, chatmodel.Session, *workspaceCompactRunner, func(string, string, string) *httptest.ResponseRecorder) {
	t.Helper()
	s, a, chat, base, request := dshCommandsHarness(t)
	r := &workspaceCompactRunner{workspaceDSHCommandRunner: base, started: make(chan struct{}), finish: make(chan struct{})}
	s.dshMu.Lock()
	s.dshHost = r
	s.dshMu.Unlock()
	a.runner = r
	return s, a, chat, r, request
}
func waitCompactState(t *testing.T, a *App, s *Store, chat chatmodel.Session) chatmodel.Session {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		latest, _ := s.Get(chat.ID)
		a.setCommandSnapshot(&latest)
		if latest.CommandOperation == nil && len(latest.CommandResults) > 0 {
			return latest
		}
		select {
		case <-deadline:
			t.Fatal("compact did not publish terminal state")
			return latest
		case <-time.After(10 * time.Millisecond):
		}
	}
}
func TestDSHCompactClientCapabilityAndValidation(t *testing.T) {
	_, _, chat, runner, request := compactWorkspaceHarness(t)
	path := "/api/permissions?project_id=" + chat.ProjectID + "&backend=deepseek-harness&chat_id=" + chat.ID
	for _, capable := range []bool{false, true} {
		url := path
		if capable {
			url += "&dsh_compact=1"
		}
		w := request("GET", url, "")
		var catalog struct {
			Commands []chatmodel.SlashCommand `json:"commands"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &catalog) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		want := 2
		if capable {
			want = 3
		}
		if len(catalog.Commands) != want {
			t.Fatal("legacy directory lost supported commands", w.Body.String())
		}
		if w.Header().Get("Vary") == "" {
			t.Fatal("missing capability Vary")
		}
	}
	for _, item := range []struct{ query, body string }{
		{"", `{"command":"/compact","execution_mode":"operation"}`},
		{"?dsh_compact=1", `{"command":"/compact","execution_mode":"unknown"}`},
		{"?dsh_compact=1", `{"command":"/plan","execution_mode":"operation"}`},
		{"?dsh_compact=1", `{"command":"/compact off","execution_mode":"operation"}`},
		{"?dsh_compact=1", `{"command":"/compact","execution_mode":"operation","unexpected":true}`},
	} {
		w := request("POST", "/api/chats/"+chat.ID+"/commands"+item.query, item.body)
		if w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if runner.calls != 0 {
		t.Fatal("invalid request started native compact")
	}
}
func TestDSHCompactOperationPublishesAndReplacesZeroTurnHistory(t *testing.T) {
	s, a, chat, runner, request := compactWorkspaceHarness(t)
	w := request("POST", "/api/chats/"+chat.ID+"/commands?dsh_compact=1", `{"command":"/compact","execution_mode":"operation"}`)
	var accepted struct {
		Operation chatmodel.CommandOperation `json:"operation"`
	}
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &accepted) != nil || !chatmodel.ValidID(accepted.Operation.ID) || accepted.Operation.Status != "preparing" {
		t.Fatal(w.Code, w.Body.String())
	}
	select {
	case <-runner.started:
	case <-time.After(5 * time.Second):
		t.Fatal("operation not started")
	}
	w = request("GET", "/api/chats/"+chat.ID+"?dsh_compact=1", "")
	var running chatmodel.Session
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &running) != nil || running.CommandOperation == nil || running.CommandOperation.ID != accepted.Operation.ID || running.CommandOperation.Status != "running" {
		t.Fatal(w.Code, w.Body.String())
	}
	stored, _ := s.getSession(chat.ID)
	if len(stored.Turns) != 0 || stored.Status == chatmodel.StatusRunning {
		t.Fatal("compact created persisted model turn")
	}
	// HTTP 已返回，操作继续由 worker 持有；再次提交不得覆盖身份。
	w = request("POST", "/api/chats/"+chat.ID+"/commands?dsh_compact=1", `{"command":"/compact","execution_mode":"operation"}`)
	if w.Code != 409 {
		t.Fatal("duplicate operation admitted", w.Code, w.Body.String())
	}
	close(runner.finish)
	latest := waitCompactState(t, a, s, chat)
	if len(latest.CommandResults) != 1 || latest.CommandResults[0].ID != accepted.Operation.ID || latest.CommandResults[0].Status != "completed" || latest.CommandResults[0].HistoryStatus != "confirmed" {
		t.Fatalf("terminal=%+v", latest.CommandResults)
	}
	w = request("GET", "/api/chats/"+chat.ID+"?dsh_compact=1", "")
	var completed chatmodel.Session
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &completed) != nil || completed.CommandOperation != nil || len(completed.Turns) != 0 || len(completed.Transcript.Parts) != 0 || completed.NativeHistory == nil || completed.NativeHistory.Version != "compact:2" {
		t.Fatal("zero-turn compact history not refreshed", w.Code, w.Body.String())
	}
}
func TestDSHCompactStreamPublishesWhenTouchFails(t *testing.T) {
	for _, failFromStart := range []bool{false, true} {
		t.Run(map[bool]string{false: "terminal", true: "all-transitions"}[failFromStart], func(t *testing.T) {
			s, a, chat, runner, request := compactWorkspaceHarness(t)
			cookie, _ := loginRequest(t, a, "dsh-owner")
			ctx, cancel := context.WithCancel(t.Context())
			streamRequest := localRequest("GET", "/api/chats/"+chat.ID+"/events?dsh_compact=1", nil).WithContext(ctx)
			streamRequest.AddCookie(cookie)
			streamRequest.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1, dsh-compact-v1")
			stream := newStreamRecorder()
			done := make(chan struct{})
			go func() { defer close(done); a.ServeHTTP(stream, streamRequest) }()
			defer func() { cancel(); <-done }()
			if event, value := readChatStreamFrame(t, stream); event != "snapshot" || value.CommandOperation != nil {
				t.Fatalf("initial stream state: %s %+v", event, value)
			}
			failTouch := func() int64 {
				t.Helper()
				stored, _ := s.getSession(chat.ID)
				if _, err := s.db.Exec(`CREATE TRIGGER reject_compact_touch BEFORE UPDATE OF updated_at ON sessions BEGIN SELECT RAISE(ABORT,'temporary revision failure'); END`); err != nil {
					t.Fatal(err)
				}
				return stored.UpdatedAt
			}
			var revision int64
			if failFromStart {
				revision = failTouch()
			}
			w := request("POST", "/api/chats/"+chat.ID+"/commands?dsh_compact=1", `{"command":"/compact","execution_mode":"operation"}`)
			var accepted struct {
				Operation chatmodel.CommandOperation `json:"operation"`
			}
			if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &accepted) != nil {
				t.Fatal(w.Code, w.Body.String())
			}
			for {
				_, value := readChatStreamFrame(t, stream)
				if value.CommandOperation != nil && value.CommandOperation.ID == accepted.Operation.ID && value.CommandOperation.Status == "running" {
					break
				}
			}
			if !failFromStart {
				revision = failTouch()
			}
			close(runner.finish)
			a.turns.Wait()
			for {
				event, value := readChatStreamFrame(t, stream)
				if len(value.CommandResults) == 0 {
					continue
				}
				if value.CommandOperation != nil || value.CommandResults[0].ID != accepted.Operation.ID || value.CommandResults[0].Status != "completed" || value.CommandResults[0].HistoryStatus != "confirmed" {
					t.Fatalf("terminal stream state: %s %+v", event, value)
				}
				if event != "snapshot" || value.NativeHistory == nil || value.NativeHistory.Version != "compact:2" || len(value.Turns) != 0 || len(value.Transcript.Parts) != 0 {
					t.Fatalf("replacement history not refreshed: %s %+v", event, value)
				}
				break
			}
			stored, _ := s.getSession(chat.ID)
			if stored.UpdatedAt != revision {
				t.Fatal("fixture did not preserve the failed database revision")
			}
			// 恢复时只需重新读取快照，不能重新执行 compact。
			if _, err := s.db.Exec(`DROP TRIGGER reject_compact_touch`); err != nil {
				t.Fatal(err)
			}
			w = request("GET", "/api/chats/"+chat.ID+"?dsh_compact=1", "")
			var recovered chatmodel.Session
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &recovered) != nil || recovered.CommandOperation != nil || len(recovered.CommandResults) != 1 || recovered.NativeHistory == nil || recovered.NativeHistory.Version != "compact:2" {
				t.Fatal("read-only recovery lost compact state", w.Code, w.Body.String())
			}
			runner.compactMu.Lock()
			calls := runner.calls
			runner.compactMu.Unlock()
			if calls != 1 {
				t.Fatal("database failure replayed compact", calls)
			}
		})
	}
}

func TestDSHCompactStopIdentityAndTerminalIdempotence(t *testing.T) {
	s, a, chat, runner, request := compactWorkspaceHarness(t)
	runner.cleanup = make(chan struct{})
	cleanup := runner.cleanup
	defer func() {
		select {
		case <-cleanup:
		default:
			close(cleanup)
		}
	}()
	w := request("POST", "/api/chats/"+chat.ID+"/commands?dsh_compact=1", `{"command":"/compact","execution_mode":"operation"}`)
	var accepted struct {
		Operation chatmodel.CommandOperation `json:"operation"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &accepted)
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	<-runner.started
	path := "/api/chats/" + chat.ID + "/stop?dsh_compact=1"
	stale := chatmodel.NewID()
	for _, body := range []string{`{"operation_id":"` + stale + `"}`, `{"operation_id":"` + accepted.Operation.ID + `","turn_id":"` + stale + `"}`} {
		w = request("POST", path, body)
		if w.Code != 409 && w.Code != 400 {
			t.Fatal("invalid Stop admitted", w.Code, w.Body.String())
		}
	}
	body := `{"operation_id":"` + accepted.Operation.ID + `"}`
	w = request("POST", path, body)
	var stopping chatmodel.Session
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &stopping) != nil || stopping.CommandOperation == nil || stopping.CommandOperation.Status != "cancelling" {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("POST", path, body)
	if w.Code != 202 {
		t.Fatal("repeat active stop not idempotent", w.Code, w.Body.String())
	}
	// cleanup 在测试结束前放行，验证真实收尾后重复 Stop 不触发新执行。
	close(runner.cleanup)
	runner.cleanup = nil
	latest := waitCompactState(t, a, s, chat)
	if latest.CommandResults[0].Status != "unknown" || latest.CommandResults[0].HistoryStatus != "confirmed" {
		t.Fatal("stop falsely promised unchanged history", latest.CommandResults)
	}
	w = request("POST", path, body)
	if w.Code != 200 {
		t.Fatal("terminal stop not idempotent", w.Code, w.Body.String())
	}
}
func TestDSHCompactFailureStillRefreshesHistory(t *testing.T) {
	s, a, chat, runner, request := compactWorkspaceHarness(t)
	runner.failed = true
	close(runner.finish)
	w := request("POST", "/api/chats/"+chat.ID+"/commands?dsh_compact=1", `{"command":"/compact","execution_mode":"operation"}`)
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	_ = waitCompactState(t, a, s, chat)
	w = request("GET", "/api/chats/"+chat.ID+"?dsh_compact=1", "")
	var latest chatmodel.Session
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &latest) != nil || latest.CommandResults[0].Status != "failed" || latest.NativeHistory == nil || latest.NativeHistory.Version != "compact:2" || len(latest.Turns) != 0 {
		t.Fatal("failure did not refresh replacement", w.Code, w.Body.String())
	}
}
