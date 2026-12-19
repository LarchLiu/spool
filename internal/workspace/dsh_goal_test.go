package workspace

import (
	"context"
	"encoding/json"
	"fmt"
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
	return append(commands, chatmodel.SlashCommand{Name: "native-goal", DisplayName: "Goal", Description: "Set or view the goal for a long-running task", Kind: "control", Scope: "native", Builtin: true, ArgumentPolicy: "goal", ArgumentHint: "[<objective>|clear|edit <objective>|pause|resume]", ExecutionMode: "operation"}), true, err
}

func (r *workspaceGoalRunner) DSHValidateSkill(ctx context.Context, q agent.AgentRequest, message string, hasAttachments ...bool) error {
	if len(hasAttachments) > 0 && hasAttachments[0] {
		return fmt.Errorf("%w: %s", agent.ErrDSHCommandRejected, agent.DSHPlanAttachmentsUnsupported)
	}
	slash := chatmodel.ParseSlashCommand(message)
	if slash != nil && slash.Name == "native-goal" {
		return agent.ValidateDSHGoalWork(message)
	}
	return r.workspaceDSHCommandRunner.DSHValidateSkill(ctx, q, message, hasAttachments...)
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
	for _, tc := range []struct {
		query  string
		found  bool
		policy string
		hint   string
	}{
		{"", false, "", ""},
		{"&dsh_compact=1", false, "", ""},
		{"&dsh_goal=1", true, "goal_control", "[clear|pause]"},
		{"&dsh_goal=1&dsh_goal_work=1", true, "goal", "[<objective>|clear|edit <objective>|pause|resume]"},
	} {
		response := request("GET", path+tc.query, "")
		var catalog struct {
			Commands []chatmodel.SlashCommand `json:"commands"`
		}
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &catalog) != nil {
			t.Fatal(response.Code, response.Body.String())
		}
		def, found := chatmodel.FindSlashCommand(catalog.Commands, "native-goal")
		if found != tc.found {
			t.Fatalf("query=%q found=%t want=%t body=%s", tc.query, found, tc.found, response.Body.String())
		}
		if found && (def.ArgumentPolicy != tc.policy || def.ArgumentHint != tc.hint) {
			t.Fatalf("query=%q got policy=%q hint=%q want policy=%q hint=%q", tc.query, def.ArgumentPolicy, def.ArgumentHint, tc.policy, tc.hint)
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

type workspaceGoalWorkRunner struct {
	*workspaceGoalRunner
	run func(context.Context, agent.AgentRequest) (agent.AgentResult, error)
}

func (r *workspaceGoalWorkRunner) Run(ctx context.Context, q agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if r.run != nil {
		return r.run(ctx, q)
	}
	return r.workspaceGoalRunner.Run(ctx, q, emit)
}

func TestDSHGoalWorkTurnAndNoNativeTurnReceipt(t *testing.T) {
	s, a, chat, base, request := goalWorkspaceHarness(t)
	var prompts []string
	var mu sync.Mutex
	done := make(chan struct{}, 2)
	r := &workspaceGoalWorkRunner{
		workspaceGoalRunner: base,
		run: func(_ context.Context, q agent.AgentRequest) (agent.AgentResult, error) {
			mu.Lock()
			prompts = append(prompts, q.Prompt)
			mu.Unlock()
			defer func() { done <- struct{}{} }()
			return agent.AgentResult{
				SessionID:  q.NativeSessionID,
				PartsFinal: true,
				CommandResult: &agent.DSHCommandResult{
					Status:        "completed",
					HistoryStatus: "confirmed",
					Text:          "Goal updated.",
				},
			}, nil
		},
	}
	s.dshMu.Lock()
	s.dshHost = r
	s.dshMu.Unlock()
	a.runner = r

	badEdit := request("POST", "/api/chats/"+chat.ID+"/messages?dsh_goal=1&dsh_goal_work=1", `{"message":"/native-goal edit"}`)
	if badEdit.Code != 400 {
		t.Fatalf("expected 400 for bare edit, got %d %s", badEdit.Code, badEdit.Body.String())
	}
	shortOnMessages := request("POST", "/api/chats/"+chat.ID+"/messages?dsh_goal=1&dsh_goal_work=1", `{"message":"/native-goal pause"}`)
	if shortOnMessages.Code != 400 {
		t.Fatalf("expected 400 for short control on /messages, got %d %s", shortOnMessages.Code, shortOnMessages.Body.String())
	}

	res := request("POST", "/api/chats/"+chat.ID+"/messages?dsh_goal=1&dsh_goal_work=1", `{"message":"/native-goal edit Revised paused objective"}`)
	if res.Code != 202 {
		t.Fatalf("expected 202 for goal work message, got %d %s", res.Code, res.Body.String())
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("goal work turn did not finish")
	}
	var snapshot chatmodel.Session
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		get := request("GET", "/api/chats/"+chat.ID+"?dsh_goal=1&dsh_goal_work=1", "")
		if get.Code != 200 || json.Unmarshal(get.Body.Bytes(), &snapshot) != nil {
			t.Fatal(get.Code, get.Body.String())
		}
		if snapshot.Status != chatmodel.StatusRunning && len(snapshot.CommandResults) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(snapshot.CommandResults) != 1 || snapshot.CommandResults[0].Kind != "goal" || snapshot.CommandResults[0].Message != "Goal updated." || snapshot.CommandResults[0].Status != "completed" {
		t.Fatalf("missing goal command receipt: %+v", snapshot.CommandResults)
	}
	a.liveMu.Lock()
	_, hasBridge := a.completed[chat.ID]
	a.liveMu.Unlock()
	if hasBridge {
		t.Fatal("no-native-turn goal edit should not create a fake completedTurn bridge")
	}

	resStop := request("POST", "/api/chats/"+chat.ID+"/messages?dsh_goal=1&dsh_goal_work=1", `{"message":"/native-goal stop"}`)
	if resStop.Code != 202 {
		t.Fatalf("expected 202 for /native-goal stop create, got %d %s", resStop.Code, resStop.Body.String())
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("second goal work turn did not finish")
	}
	mu.Lock()
	gotPrompts := append([]string(nil), prompts...)
	mu.Unlock()
	if len(gotPrompts) != 2 || gotPrompts[1] != "/native-goal stop" {
		t.Fatalf("unexpected prompts sent to runner: %+v", gotPrompts)
	}
}
