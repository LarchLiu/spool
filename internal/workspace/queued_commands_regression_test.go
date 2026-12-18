package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// 控制命令返回独立结果；普通消息仍使用生产回合调度和 fakeRunner 的事件。
type nativeCommandResultRunner struct {
	*queuedSkillCatalogRunner
	goalBlocked chan struct{}
}

func (r *nativeCommandResultRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if request.TurnID != "" {
		return r.fakeRunner.Run(ctx, request, emit)
	}
	r.mu.Lock()
	r.requests = append(r.requests, request)
	r.mu.Unlock()
	if strings.HasPrefix(request.Prompt, "/goal") && r.goalBlocked != nil {
		close(r.goalBlocked)
		<-ctx.Done()
		return agent.AgentResult{}, ctx.Err()
	}
	permission := request.PermissionMode
	if request.Prompt == "/plan" {
		permission = "plan"
	}
	model := request.Model
	if strings.HasPrefix(request.Prompt, "/model ") {
		model = strings.TrimSpace(strings.TrimPrefix(request.Prompt, "/model "))
	}
	return agent.AgentResult{
		SessionID: "native-session-123", Text: "result: " + request.Prompt,
		Model: model, ReasoningEffort: request.ReasoningEffort, PermissionMode: permission,
	}, nil
}

func (r *nativeCommandResultRunner) RenameSession(context.Context, agent.AgentRequest, string) error {
	return nil
}

func nativeCommandFixture(t *testing.T, backend chatmodel.Backend) (*App, *Store, User, Project, chatmodel.Session, *nativeCommandResultRunner) {
	t.Helper()
	s := testStore(t)
	u := testUser(t, s, "alice")
	p := testProject(t, s, u)
	testAgent(t, s)
	if backend == chatmodel.BackendClaude {
		if err := s.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true}); err != nil {
			t.Fatal(err)
		}
	}
	chat, err := s.CreateChat(u.ID, p.ID, backend)
	if err != nil {
		t.Fatal(err)
	}
	runner := &nativeCommandResultRunner{queuedSkillCatalogRunner: &queuedSkillCatalogRunner{
		fakeRunner: &fakeRunner{text: "ordinary reply"},
		commands:   []chatmodel.SlashCommand{{Name: "plan", Kind: "control"}, {Name: "goal", Kind: "control"}},
	}}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	return a, s, u, p, chat, runner
}

func waitNativeCommandDrain(t *testing.T, a *App, runner *nativeCommandResultRunner, chatID string, requests, failed int) chatmodel.Session {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		runner.mu.Lock()
		started := len(runner.requests)
		runner.mu.Unlock()
		if started == requests && !a.turnRunning(chatID) && len(a.queuedMessages(chatID)) == failed {
			chat, _ := a.store.Get(chatID)
			return a.snapshot(chat)
		}
		if time.Now().After(deadline) {
			t.Fatalf("queue did not drain: requests=%d queued=%+v", started, a.queuedMessages(chatID))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestQueuedPlanInheritsPermissionButKeepsExplicitOverride(t *testing.T) {
	t.Parallel()
	for _, override := range []bool{false, true} {
		t.Run(map[bool]string{false: "inherited", true: "explicit-override"}[override], func(t *testing.T) {
			a, s, u, _, chat, runner := nativeCommandFixture(t, chatmodel.BackendClaude)
			if _, err := s.db.Exec(`UPDATE sessions SET permission_mode='acceptEdits' WHERE id=?`, chat.ID); err != nil {
				t.Fatal(err)
			}
			chat, _ = s.Get(chat.ID)
			a.turnMu.Lock()
			_, initial := a.registerTurn(t.Context(), chat.ID, "initial")
			a.turnMu.Unlock()
			defer func() {
				if initial != nil {
					a.releaseTurn(chat.ID, initial)
				}
			}()
			cookie, csrf := loginRequest(t, a, "alice")
			permission := "acceptEdits"
			if override {
				permission = "bypassPermissions"
			}
			for _, input := range []messageInput{
				{Message: "/plan", Delivery: "queue", PermissionMode: "acceptEdits"},
				{Message: "do the task", Delivery: "queue", PermissionMode: permission},
			} {
				body, _ := json.Marshal(input)
				if w := apiRequest(a, http.MethodPost, "/api/chats/"+chat.ID+"/messages", string(body), cookie, csrf); w.Code != 202 {
					t.Fatalf("enqueue: %d %s", w.Code, w.Body.String())
				}
			}
			a.releaseTurn(chat.ID, initial)
			initial = nil
			if err := a.startQueued(chat.ID); err != nil {
				t.Fatal(err)
			}
			done := waitNativeCommandDrain(t, a, runner, chat.ID, 2, 0)
			runner.mu.Lock()
			requests := slices.Clone(runner.requests)
			runner.mu.Unlock()
			want := "plan"
			if override {
				want = permission
			}
			if requests[0].TurnID != "" || requests[1].TurnID == "" || requests[1].PermissionMode != want || done.PermissionMode != want {
				t.Fatalf("control/task permission: requests=%+v saved=%q want=%q user=%s", requests, done.PermissionMode, want, u.ID)
			}
		})
	}
}

func TestQueuedNativeCommandUsesSubmittedDefaultSettings(t *testing.T) {
	t.Parallel()
	for _, options := range []chatmodel.CodexOptions{{}, {Model: "new-model"}} {
		t.Run(map[bool]string{false: "cli-defaults", true: "new-model-default-effort"}[options.Model != ""], func(t *testing.T) {
			a, s, u, _, chat, runner := nativeCommandFixture(t, chatmodel.BackendClaude)
			if _, err := s.db.Exec(`UPDATE sessions SET model='old-model',reasoning_effort='high',permission_mode='acceptEdits' WHERE id=?`, chat.ID); err != nil {
				t.Fatal(err)
			}
			chat, _ = s.Get(chat.ID)
			entry := &queuedMessage{id: "control", input: messageInput{Message: "/plan", Delivery: "queue", userID: u.ID}, options: options}
			a.restoreQueued(chat.ID, entry)
			if err := a.startQueued(chat.ID); err != nil {
				t.Fatal(err)
			}
			done := waitNativeCommandDrain(t, a, runner, chat.ID, 1, 0)
			runner.mu.Lock()
			request := runner.requests[0]
			runner.mu.Unlock()
			if request.Model != options.Model || request.ReasoningEffort != "" || done.Model != options.Model || done.ReasoningEffort != "" {
				t.Fatalf("old settings leaked into native command: request=%+v saved=%s/%s", request, done.Model, done.ReasoningEffort)
			}
		})
	}
}

func TestQueuedNativeCommandAdmissionFailureSkipsOnlyInvalidEntry(t *testing.T) {
	t.Parallel()
	for _, invalid := range []string{"revoked-sender", "invalid-model", "invalid-permission"} {
		t.Run(invalid, func(t *testing.T) {
			a, s, u, p, chat, runner := nativeCommandFixture(t, chatmodel.BackendCodex)
			bad := &queuedMessage{id: "bad", input: messageInput{Message: "/plan", Delivery: "queue", userID: u.ID}}
			if invalid == "revoked-sender" {
				other := testUser(t, s, "bob")
				p.Members = append(p.Members, other.ID)
				if _, err := s.SaveProject(p); err != nil {
					t.Fatal(err)
				}
				bad.input.userID = other.ID
				p.Members = []string{u.ID}
				if _, err := s.SaveProject(p); err != nil {
					t.Fatal(err)
				}
			}
			if invalid == "invalid-model" {
				bad.options.Model = "invalid model"
			}
			if invalid == "invalid-permission" {
				bad.input.PermissionMode = "invalid-mode"
			}
			a.restoreQueued(chat.ID, bad, &queuedMessage{id: "valid", input: messageInput{Message: "valid task", userID: u.ID}})
			if err := a.startQueued(chat.ID); err != nil {
				t.Fatal(err)
			}
			done := waitNativeCommandDrain(t, a, runner, chat.ID, 1, 1)
			if done.Queued[0].ID != "bad" || done.Queued[0].SendError == "" {
				t.Fatalf("invalid command was not retained as failed: %+v", done.Queued)
			}
			runner.mu.Lock()
			request := runner.requests[0]
			runner.mu.Unlock()
			if request.Prompt != "valid task" || request.TurnID == "" {
				t.Fatalf("invalid admission blocked or executed instead of later task: %+v", request)
			}
		})
	}
}

func TestQueuedNativeCommandBusyAndShutdownRemainRetryable(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"busy", "closing", "updating"} {
		t.Run(state, func(t *testing.T) {
			a, _, u, _, chat, runner := nativeCommandFixture(t, chatmodel.BackendCodex)
			entry := &queuedMessage{id: "retry", input: messageInput{Message: "/plan", Delivery: "queue", userID: u.ID}}
			a.restoreQueued(chat.ID, entry)
			a.turnMu.Lock()
			var control *turnControl
			if state == "busy" {
				_, control = a.registerTurn(t.Context(), chat.ID, "busy")
			}
			a.closing, a.updating = state == "closing", state == "updating"
			a.turnMu.Unlock()
			defer func() {
				a.turnMu.Lock()
				a.closing, a.updating = false, false
				a.turnMu.Unlock()
				if control != nil {
					a.releaseTurn(chat.ID, control)
				}
			}()
			if err := a.startQueued(chat.ID); err == nil {
				t.Fatal("temporary admission unexpectedly succeeded")
			}
			queued := a.queuedMessages(chat.ID)
			if len(queued) != 1 || queued[0].SendError != "" || len(runner.requests) != 0 {
				t.Fatalf("temporary failure was marked permanent: %+v", queued)
			}
		})
	}
}

func TestQueuedGoalTimeoutReleasesSlotAndDrainsNextMessage(t *testing.T) {
	t.Parallel()
	a, s, u, _, chat, runner := nativeCommandFixture(t, chatmodel.BackendCodex)
	if err := s.SetNativeSession(chat.ID, "native-session-123"); err != nil {
		t.Fatal(err)
	}
	chat, _ = s.Get(chat.ID)
	runner.goalBlocked = make(chan struct{})
	entry := &queuedMessage{id: "goal-query", input: messageInput{Message: "/goal", Delivery: "queue", userID: u.ID}}
	a.restoreQueued(chat.ID, &queuedMessage{id: "later", input: messageInput{Message: "later", userID: u.ID}})
	// 更短的父期限模拟同一生产超时分支，不修改全局时钟或超时常量。
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := a.startQueuedNativeCommandContext(ctx, chat, entry.input, entry.options, entry); err != nil {
		t.Fatal(err)
	}
	select {
	case <-runner.goalBlocked:
	case <-time.After(time.Second):
		t.Fatal("goal RPC did not start")
	}
	done := waitNativeCommandDrain(t, a, runner, chat.ID, 2, 1)
	if done.Queued[0].ID != entry.id || done.Queued[0].SendError != context.DeadlineExceeded.Error() || len(done.CommandResults) != 0 {
		t.Fatalf("timeout did not retain failed goal: %+v", done)
	}
	runner.mu.Lock()
	requests := slices.Clone(runner.requests)
	runner.mu.Unlock()
	if requests[0].TurnID != "" || requests[1].Prompt != "later" || requests[1].TurnID == "" {
		t.Fatalf("timeout blocked later input or invented a control turn: %+v", requests)
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatal("native controls have no bounded execution deadline")
	}
}

func TestQueuedNativeCommandFeedbackIsIndependentAndReconnectable(t *testing.T) {
	t.Parallel()
	for _, prompt := range []string{"/plan", "/goal", "/goal clear"} {
		for _, native := range []bool{false, true} {
			t.Run(prompt+map[bool]string{false: "-new", true: "-resumed"}[native], func(t *testing.T) {
				a, s, _, _, chat, runner := nativeCommandFixture(t, chatmodel.BackendClaude)
				if native {
					if err := s.SetNativeSession(chat.ID, "native-session-123"); err != nil {
						t.Fatal(err)
					}
				}
				cookie, csrf := loginRequest(t, a, "alice")
				body, _ := json.Marshal(map[string]string{"message": prompt, "delivery": "queue", "client_message_id": "correlation"})
				if w := apiRequest(a, http.MethodPost, "/api/chats/"+chat.ID+"/messages", string(body), cookie, csrf); w.Code != 202 {
					t.Fatalf("control submission: %d %s", w.Code, w.Body.String())
				}
				calls := 1
				want := "result: " + prompt
				if strings.HasPrefix(prompt, "/goal") && !native {
					calls, want = 0, "No goal set."
				}
				deadline := time.Now().Add(5 * time.Second)
				for len(a.chatCommandResults(chat.ID)) != 1 || a.turnRunning(chat.ID) {
					if time.Now().After(deadline) {
						t.Fatal("control feedback never published")
					}
					time.Sleep(5 * time.Millisecond)
				}
				for range 2 {
					w := apiRequest(a, http.MethodGet, "/api/chats/"+chat.ID, "", cookie, csrf)
					var snapshot chatmodel.Session
					if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &snapshot) != nil || len(snapshot.CommandResults) != 1 {
						t.Fatalf("feedback missing from HTTP snapshot: %d %s", w.Code, w.Body.String())
					}
					result := snapshot.CommandResults[0]
					if result.Command != prompt || result.Message != want || result.ClientMessageID != "correlation" || result.ID == "" || result.CreatedAt == 0 || len(snapshot.Turns) != 0 || len(snapshot.Transcript.Parts) != 0 || len(snapshot.Queued) != 0 {
						t.Fatalf("control feedback invented history or lost data: %+v", snapshot)
					}
				}
				runner.mu.Lock()
				gotCalls := len(runner.requests)
				runner.mu.Unlock()
				if gotCalls != calls {
					t.Fatalf("wrong native calls: %d want %d", gotCalls, calls)
				}
			})
		}
	}
}

func TestQueuedNativeCommandFeedbackStreamsWithoutModelTurns(t *testing.T) {
	t.Parallel()
	a, _, _, _, chat, _ := nativeCommandFixture(t, chatmodel.BackendClaude)
	cookie, csrf := loginRequest(t, a, "alice")
	ctx, cancel := context.WithCancel(t.Context())
	request := localRequest(http.MethodGet, "/api/chats/"+chat.ID+"/events", nil).WithContext(ctx)
	request.AddCookie(cookie)
	stream := newStreamRecorder()
	done := make(chan struct{})
	go func() { defer close(done); a.ServeHTTP(stream, request) }()
	defer func() { cancel(); <-done }()
	if event, value := readChatStreamFrame(t, stream); event != "snapshot" || len(value.CommandResults) != 0 {
		t.Fatalf("initial command feedback: %s %+v", event, value.CommandResults)
	}
	if w := apiRequest(a, http.MethodPost, "/api/chats/"+chat.ID+"/messages", `{"message":"/goal","delivery":"queue","client_message_id":"stream-command"}`, cookie, csrf); w.Code != 202 {
		t.Fatalf("goal submission: %d %s", w.Code, w.Body.String())
	}
	for range 5 {
		event, value := readChatStreamFrame(t, stream)
		if event != "metadata" || len(value.CommandResults) != 1 {
			continue
		}
		result := value.CommandResults[0]
		if result.Command != "/goal" || result.Message != "No goal set." || result.ClientMessageID != "stream-command" || len(value.Transcript.Parts) != 0 || len(value.Turns) != 0 {
			t.Fatalf("metadata feedback corrupted native history: %+v", value)
		}
		return
	}
	t.Fatal("idle native feedback never reached the SSE stream")
}

func TestQueuedNativeCommandFeedbackSurvivesRenameAndStopResponses(t *testing.T) {
	t.Parallel()
	a, s, _, _, chat, _ := nativeCommandFixture(t, chatmodel.BackendClaude)
	if err := s.SetNativeSession(chat.ID, "native-session-123"); err != nil {
		t.Fatal(err)
	}
	a.publishCommandResult(chat.ID, &queuedMessage{id: "control", input: messageInput{Message: "/goal"}}, "No goal set.")
	cookie, csrf := loginRequest(t, a, "alice")
	check := func(action, body string) {
		t.Helper()
		w := apiRequest(a, http.MethodPost, "/api/chats/"+chat.ID+"/"+action, body, cookie, csrf)
		var value chatmodel.Session
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &value) != nil || len(value.CommandResults) != 1 || value.CommandResults[0].ID != "control" {
			t.Fatalf("%s response cleared command feedback: %d %s", action, w.Code, w.Body.String())
		}
	}
	check("rename", `{"title":"Renamed chat"}`)
	turn, err := s.BeginTurn(chat.ID, "interrupted task")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"turn_id": turn.ID})
	check("stop", string(body))
}

func TestQueuedNativeCommandFeedbackKeepsBoundedWindowAndDeletesWithChat(t *testing.T) {
	t.Parallel()
	a, _, _, _, chat, _ := nativeCommandFixture(t, chatmodel.BackendClaude)
	for i := range maxQueuedMessages + 1 {
		a.publishCommandResult(chat.ID, &queuedMessage{id: string(rune('a' + i)), input: messageInput{Message: "/goal"}}, "No goal set.")
	}
	results := a.chatCommandResults(chat.ID)
	if len(results) != maxQueuedMessages || results[0].ID != "b" || results[len(results)-1].ID != "u" {
		t.Fatalf("unbounded feedback or wrong order: %+v", results)
	}
	results[0].Message = "mutated client snapshot"
	if a.chatCommandResults(chat.ID)[0].Message != "No goal set." {
		t.Fatal("feedback snapshots share mutable storage")
	}
	a.clearDeletedChatResult(chat.ID)
	if len(a.chatCommandResults(chat.ID)) != 0 {
		t.Fatal("deleted chat kept command feedback")
	}
}

func TestQueuedAutomationGoalUsesControlBeforeIssueFollowup(t *testing.T) {
	t.Parallel()
	for _, delivery := range []string{"queue", "steer"} {
		for _, prompt := range []string{"/goal", "/goal clear"} {
			t.Run(delivery+prompt, func(t *testing.T) {
				a, s, u, _, chat, runner := nativeCommandFixture(t, chatmodel.BackendCodex)
				if _, err := s.db.Exec(`INSERT INTO automation_chats(session_id,project_id) VALUES(?,?)`, chat.ID, chat.ProjectID); err != nil {
					t.Fatal(err)
				}
				if _, err := s.db.Exec(`INSERT INTO chat_collaborators(session_id,user_id) VALUES(?,?)`, chat.ID, u.ID); err != nil {
					t.Fatal(err)
				}
				if err := s.SetNativeSession(chat.ID, "native-session-123"); err != nil {
					t.Fatal(err)
				}
				cookie, csrf := loginRequest(t, a, "alice")
				body, _ := json.Marshal(map[string]string{"message": prompt, "delivery": delivery})
				w := apiRequest(a, http.MethodPost, "/api/chats/"+chat.ID+"/messages", string(body), cookie, csrf)
				if w.Code != 202 {
					t.Fatalf("automation native control: %d %s", w.Code, w.Body.String())
				}
				waitNativeCommandDrain(t, a, runner, chat.ID, 1, 0)
				runner.mu.Lock()
				request := runner.requests[0]
				runner.mu.Unlock()
				if request.Prompt != prompt || request.TurnID != "" {
					t.Fatalf("goal became an issue followup: %+v user=%s", request, u.ID)
				}
			})
		}
	}
}
