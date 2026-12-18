package workspace

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type workspaceGoalRunner struct {
	*workspaceDSHCommandRunner
	goalMu  sync.Mutex
	calls   int
	started chan struct{}
	finish  chan struct{}
}

func (r *workspaceGoalRunner) DSHCommands(ctx context.Context, q agent.AgentRequest) ([]chatmodel.SlashCommand, bool, error) {
	commands, _, err := r.workspaceDSHCommandRunner.DSHCommands(ctx, q)
	return append(commands, chatmodel.SlashCommand{Name: "native-goal", DisplayName: "Goal", Description: "Set or view the goal for a long-running task", Kind: "control", Scope: "native", Builtin: true, ArgumentPolicy: "goal_control", ExecutionMode: "operation"}), true, err
}
func (r *workspaceGoalRunner) DSHGoal(ctx context.Context, q agent.AgentRequest, line string, started func()) (agent.DSHCommandResult, error) {
	if err := q.BeforeTranscript(ctx); err != nil {
		return agent.DSHCommandResult{Status: "failed"}, err
	}
	r.goalMu.Lock()
	r.calls++
	r.goalMu.Unlock()
	if started != nil {
		started()
	}
	close(r.started)
	select {
	case <-r.finish:
		return agent.DSHCommandResult{Status: "completed", HistoryStatus: "confirmed", Text: "Goal paused."}, nil
	case <-ctx.Done():
		return agent.DSHCommandResult{Status: "unknown", HistoryStatus: "unverified", Text: "Goal control outcome is unknown. Reload this chat before trying again."}, ctx.Err()
	}
}
func goalWorkspaceHarness(t *testing.T) (*Store, *App, chatmodel.Session, *workspaceGoalRunner, func(string, string, string) *httptest.ResponseRecorder) {
	t.Helper()
	s, a, chat, base, request := dshCommandsHarness(t)
	r := &workspaceGoalRunner{workspaceDSHCommandRunner: base, started: make(chan struct{}), finish: make(chan struct{})}
	s.dshMu.Lock()
	s.dshHost = r
	s.dshMu.Unlock()
	a.runner = r
	return s, a, chat, r, request
}

func TestDSHGoalIndependentClientNegotiation(t *testing.T) {
	_, _, chat, runner, request := goalWorkspaceHarness(t)
	path := "/api/permissions?project_id=" + chat.ProjectID + "&backend=deepseek-harness&chat_id=" + chat.ID
	for _, query := range []string{"", "&dsh_compact=1", "&dsh_goal=1"} {
		response := request("GET", path+query, "")
		var catalog struct {
			Commands []chatmodel.SlashCommand `json:"commands"`
		}
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &catalog) != nil {
			t.Fatal(response.Code, response.Body.String())
		}
		_, found := chatmodel.FindSlashCommand(catalog.Commands, "native-goal")
		if found != (query == "&dsh_goal=1") {
			t.Fatal("goal borrowed compact capability", response.Body.String())
		}
	}
	for _, item := range []struct{ query, body string }{
		{"", `{"command":"/native-goal pause","execution_mode":"operation"}`},
		{"?dsh_compact=1", `{"command":"/native-goal pause","execution_mode":"operation"}`},
		{"?dsh_goal=1", `{"command":"/native-goal resume","execution_mode":"operation"}`},
		{"?dsh_goal=1", `{"command":"/native-goal edit objective","execution_mode":"operation"}`},
		{"?dsh_goal=1", `{"command":"/native-goal objective","execution_mode":"operation"}`},
		{"?dsh_goal=1", `{"command":"/native-goal","execution_mode":"future"}`},
		{"?dsh_goal=1", `{"command":"/native-goal","execution_mode":"operation","budget":1}`},
	} {
		response := request("POST", "/api/chats/"+chat.ID+"/commands"+item.query, item.body)
		if response.Code != 400 {
			t.Fatal(response.Code, response.Body.String())
		}
	}
	if runner.calls != 0 {
		t.Fatal("rejected request executed goal")
	}
}

func TestDSHGoalOperationUsesPublicIdentityAndStop(t *testing.T) {
	s, a, chat, runner, request := goalWorkspaceHarness(t)
	before, _ := s.Get(chat.ID)
	response := request("POST", "/api/chats/"+chat.ID+"/commands?dsh_goal=1", `{"command":"/native-goal pause","execution_mode":"operation"}`)
	var accepted struct {
		Operation chatmodel.CommandOperation `json:"operation"`
	}
	if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &accepted) != nil || !chatmodel.ValidID(accepted.Operation.ID) || accepted.Operation.Kind != "goal" {
		t.Fatal(response.Code, response.Body.String())
	}
	select {
	case <-runner.started:
	case <-time.After(5 * time.Second):
		t.Fatal("goal operation not started")
	}
	snapshot, _ := s.Get(chat.ID)
	a.setCommandSnapshot(&snapshot)
	if snapshot.CommandOperation == nil || snapshot.CommandOperation.Kind != "goal" || snapshot.CommandOperation.Status != "running" || len(snapshot.Turns) != len(before.Turns) {
		t.Fatal("goal fabricated a model turn", snapshot)
	}
	// Capability checks use the operation kind, including a renamed producer.
	stopped := request("POST", "/api/chats/"+chat.ID+"/stop?dsh_compact=1", `{"operation_id":"`+accepted.Operation.ID+`"}`)
	if stopped.Code != 400 {
		t.Fatal("compact capability stopped goal", stopped.Code, stopped.Body.String())
	}
	stopped = request("POST", "/api/chats/"+chat.ID+"/stop?dsh_goal=1", `{"operation_id":"`+accepted.Operation.ID+`"}`)
	if stopped.Code != 202 {
		t.Fatal(stopped.Code, stopped.Body.String())
	}
	finished := waitCompactState(t, a, s, chat)
	if len(finished.CommandResults) != 1 || finished.CommandResults[0].ID != accepted.Operation.ID || finished.CommandResults[0].Kind != "goal" || finished.CommandResults[0].Status != "unknown" || len(finished.Turns) != len(before.Turns) {
		t.Fatal(finished)
	}
}

func TestDSHGoalCompletesWithoutLocalTurnOrQueue(t *testing.T) {
	s, a, chat, runner, request := goalWorkspaceHarness(t)
	before, _ := s.Get(chat.ID)
	response := request("POST", "/api/chats/"+chat.ID+"/commands?dsh_goal=1", `{"command":"/native-goal","execution_mode":"operation"}`)
	if response.Code != 202 {
		t.Fatal(response.Code, response.Body.String())
	}
	<-runner.started
	close(runner.finish)
	snapshot := waitCompactState(t, a, s, chat)
	if len(snapshot.Turns) != len(before.Turns) || len(a.queuedMessages(chat.ID)) != 0 || snapshot.CommandResults[0].Kind != "goal" || snapshot.CommandResults[0].Status != "completed" {
		t.Fatal(snapshot)
	}
}

func TestDSHGoalStateNegotiatesGETAndStream(t *testing.T) {
	for _, capable := range []bool{false, true} {
		t.Run(map[bool]string{false: "compact-only", true: "goal"}[capable], func(t *testing.T) {
			s, a, chat, runner, request := goalWorkspaceHarness(t)
			response := request("POST", "/api/chats/"+chat.ID+"/commands?dsh_goal=1", `{"command":"/native-goal pause","execution_mode":"operation"}`)
			if response.Code != 202 {
				t.Fatal(response.Code, response.Body.String())
			}
			<-runner.started
			cookie, _ := loginRequest(t, a, "dsh-owner")
			ctx, cancel := context.WithCancel(t.Context())
			streamRequest := localRequest("GET", "/api/chats/"+chat.ID+"/events?dsh_compact=1", nil).WithContext(ctx)
			if capable {
				streamRequest.URL.RawQuery += "&dsh_goal=1"
			}
			streamRequest.AddCookie(cookie)
			streamRequest.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1, dsh-compact-v1")
			stream := newStreamRecorder()
			done := make(chan struct{})
			go func() { defer close(done); a.ServeHTTP(stream, streamRequest) }()
			defer func() { cancel(); <-done }()
			event, value := readChatStreamFrame(t, stream)
			if event != "snapshot" || (value.CommandOperation != nil) != capable {
				t.Fatal(event, value.CommandOperation)
			}
			close(runner.finish)
			waitCompactState(t, a, s, chat)
			for {
				event, value = readChatStreamFrame(t, stream)
				if event == "metadata" {
					break
				}
			}
			if value.CommandOperation != nil || (len(value.CommandResults) > 0) != capable {
				t.Fatal("goal state leaked or vanished", event, value.CommandOperation, value.CommandResults)
			}
			path := "/api/chats/" + chat.ID + "?dsh_compact=1"
			if capable {
				path += "&dsh_goal=1"
			}
			response = request("GET", path, "")
			var snapshot chatmodel.Session
			if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &snapshot) != nil || (len(snapshot.CommandResults) > 0) != capable {
				t.Fatal("GET negotiation mismatch", response.Code, response.Body.String())
			}
		})
	}
}
