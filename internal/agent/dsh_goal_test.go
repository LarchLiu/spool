package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func goalViewFixture() *dshGoalView {
	rounds, created, updated := int64(2), int64(100), int64(200)
	return &dshGoalView{ID: "goal-fixture", Revision: 3, Objective: "fixture objective", Phase: "active", Activation: "disarmed", MaxGoalRounds: 256, RoundsStarted: &rounds, CreatedAt: &created, UpdatedAt: &updated}
}

func newGoalProtocolFixture(t *testing.T) (*dshCommandsFixture, *DSHRunner, map[string]*dshGoalView) {
	t.Helper()
	f, _ := newDSHCommandsFixture(t)
	f.descriptors = append(f.descriptors, dshCommandDescriptor{DefinitionID: dshGoalDefinition, Name: "goal", Description: "Set or view the goal for a long-running task"})
	goals := map[string]*dshGoalView{"source-session": goalViewFixture()}
	f.commandResult = func(id, line string, input *chatmodel.SlashCommandInput) (string, string, bool) {
		goal := goals[id]
		switch strings.ToLower(input.Arguments) {
		case "clear":
			delete(goals, id)
			return "Goal cleared.", "success", true
		case "pause":
			if goal == nil || goal.Phase != "active" {
				return "No active goal.", "error", true
			}
			goal.Phase, goal.Activation = "paused", "disarmed"
			goal.Revision++
			updated := *goal.UpdatedAt + 1
			goal.UpdatedAt = &updated
			return "Goal paused", "success", true
		default:
			return "Goal fixture objective", "success", true
		}
	}
	f.f.server.Close()
	f.f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/goals/get" {
			f.serve(w, req)
			return
		}
		var envelope struct {
			RPCID   string `json:"rpcId"`
			Payload struct {
				Args struct {
					AgentID string `json:"agentId"`
				} `json:"args"`
			} `json:"payload"`
		}
		if json.NewDecoder(req.Body).Decode(&envelope) != nil || envelope.Payload.Args.AgentID == "" {
			http.Error(w, "invalid goal wire", 400)
			return
		}
		f.f.mu.Lock()
		defer f.f.mu.Unlock()
		f.f.requests = append(f.f.requests, "goals/get")
		result := map[string]any{"ok": true}
		if goal := goals[envelope.Payload.Args.AgentID]; goal != nil {
			result["value"] = goal
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": envelope.RPCID, "result": result})
	}))
	return f, f.f.runner(t), goals
}

func TestDSHGoalControlGrammar(t *testing.T) {
	for _, line := range []string{"/goal", "/goal clear", "/goal PaUsE", "/native-goal\tpause"} {
		if err := ValidateDSHGoalControl(line); err != nil {
			t.Fatal(line, err)
		}
	}
	for _, line := range []string{"/goal objective", "/goal resume", "/goal edit objective", "/goal edit", "/goal stop", "/goal off", "/goal clear extra", "/goal\npause", "/goal \nclear", "/goal \npause", "/goal \r\nclear", "/goal　clear", "/goal clear\x00", "/goal " + strings.Repeat("a", 8200), "/goal \xff"} {
		if !errors.Is(ValidateDSHGoalControl(line), ErrDSHCommandRejected) {
			t.Fatal("unsafe grammar admitted", line)
		}
	}
}

func TestDSHGoalControlsUseNativeProducerAndState(t *testing.T) {
	for _, line := range []string{"/goal", "/goal clear", "/goal PAUSE"} {
		t.Run(line, func(t *testing.T) {
			f, r, goals := newGoalProtocolFixture(t)
			q := dshMetadataRequest(f.f)
			started := false
			result, err := r.Goal(t.Context(), q, line, func() { started = true })
			if err != nil || !started || result.Status != "completed" || result.HistoryStatus != "confirmed" {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			if dshCountRPC(f.f, "commands/execute") != 1 || dshCountRPC(f.f, "session/prompt") != 0 || len(dshConfigRegressionWrites(f.f)) != 0 {
				t.Fatal("control replayed config or created a prompt")
			}
			if strings.HasSuffix(line, "clear") && goals[q.NativeSessionID] != nil {
				t.Fatal("clear did not clear native goal")
			}
			if strings.HasSuffix(line, "PAUSE") && goals[q.NativeSessionID].Phase != "paused" {
				t.Fatal("pause did not change native state")
			}
		})
	}
}

func TestDSHGoalRejectsLongWorkAndShortPath(t *testing.T) {
	f, r, _ := newGoalProtocolFixture(t)
	q := dshMetadataRequest(f.f)
	for _, line := range []string{"/goal objective", "/goal resume", "/goal edit replacement", "/goal stop", "/goal off"} {
		result, err := r.Goal(t.Context(), q, line, nil)
		if !errors.Is(err, ErrDSHCommandRejected) || result.Status != "failed" {
			t.Fatalf("%s result=%+v err=%v", line, result, err)
		}
	}
	if _, err := r.Command(t.Context(), q, "/goal"); !errors.Is(err, ErrDSHCommandRejected) {
		t.Fatal("short path bypassed operation", err)
	}
	if dshCountRPC(f.f, "commands/execute") != 0 {
		t.Fatal("rejected command reached native producer")
	}
}

func TestDSHGoalProducerReplacementAndScopedName(t *testing.T) {
	for _, scenario := range []string{"replaced", "skill conflict", "rename"} {
		t.Run(scenario, func(t *testing.T) {
			f, r, _ := newGoalProtocolFixture(t)
			q := dshMetadataRequest(f.f)
			line := "/goal pause"
			switch scenario {
			case "replaced":
				f.descriptors[len(f.descriptors)-1].DefinitionID = "unverified-goal"
			case "skill conflict":
				invocable := true
				f.skills = append(f.skills, dshSkillDescriptor{Name: "goal", ModelInvocable: &invocable})
			case "rename":
				f.descriptors[len(f.descriptors)-1].Name = "native-goal"
				line = "/native-goal pause"
			}
			result, err := r.Goal(t.Context(), q, line, nil)
			if scenario == "rename" {
				if err != nil || result.Status != "completed" {
					t.Fatal(result, err)
				}
			} else if !errors.Is(err, ErrDSHCommandRejected) || dshCountRPC(f.f, "commands/execute") != 0 {
				t.Fatal("producer gate bypassed", err)
			}
		})
	}
}

func TestDSHGoalCancelledByStartedNeverSubmits(t *testing.T) {
	f, r, _ := newGoalProtocolFixture(t)
	q := dshMetadataRequest(f.f)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := false
	result, err := r.Goal(ctx, q, "/goal pause", func() {
		started = true
		cancel()
	})
	if !started || !errors.Is(err, context.Canceled) || result.Status != "stopped" || result.AgentState == nil || result.AgentState.Cleanup != "" {
		t.Fatalf("pre-submit cancellation became an unknown write: result=%+v state=%+v err=%v", result, result.AgentState, err)
	}
	if dshCountRPC(f.f, "commands/execute") != 0 || dshCountRPC(f.f, "session/cancel") != 0 {
		t.Fatal("pre-submit cancellation sent a native write")
	}
	commands, ready, err := r.Commands(t.Context(), q)
	if _, found := chatmodel.FindSlashCommand(commands, "goal"); err != nil || !ready || !found {
		t.Fatalf("stopped chat cannot read its native directory: ready=%t commands=%+v err=%v", ready, commands, err)
	}
	result, err = r.Goal(t.Context(), q, "/goal pause", nil)
	if err != nil || result.Status != "completed" || result.HistoryStatus != "confirmed" || result.AgentState == nil || result.AgentState.Cleanup != "" || dshCountRPC(f.f, "commands/execute") != 1 {
		t.Fatalf("stopped chat cannot execute a later explicit command: result=%+v state=%+v err=%v", result, result.AgentState, err)
	}
}

func TestDSHGoalStartedRechecksAuthorization(t *testing.T) {
	f, r, _ := newGoalProtocolFixture(t)
	q := dshMetadataRequest(f.f)
	revoked := false
	denied := errors.New("goal control authorization revoked")
	q.BeforeTranscript = func(context.Context) error {
		if revoked {
			return denied
		}
		return nil
	}
	result, err := r.Goal(t.Context(), q, "/goal pause", func() { revoked = true })
	if !errors.Is(err, denied) || result.Status != "failed" || result.AgentState == nil || result.AgentState.Cleanup != "" || dshCountRPC(f.f, "commands/execute") != 0 {
		t.Fatalf("revoked control crossed the submit boundary: result=%+v state=%+v err=%v", result, result.AgentState, err)
	}
}

type dshGoalRoundTrip func(*http.Request) (*http.Response, error)

func (f dshGoalRoundTrip) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestDSHGoalExecuteFailureRemainsUnknown(t *testing.T) {
	for _, scenario := range []string{"HTTP error", "lost response"} {
		t.Run(scenario, func(t *testing.T) {
			f, r, _ := newGoalProtocolFixture(t)
			q := dshMetadataRequest(f.f)
			if scenario == "HTTP error" {
				f.httpFailure = true
			} else {
				transport := r.host.client.http.Transport
				r.host.client.http.Transport = dshGoalRoundTrip(func(request *http.Request) (*http.Response, error) {
					response, err := transport.RoundTrip(request)
					if request.URL.Path == "/api/commands/execute" && err == nil {
						response.Body.Close()
						return nil, errors.New("fixture connection lost after native execution")
					}
					return response, err
				})
			}
			result, err := r.Goal(t.Context(), q, "/goal pause", nil)
			if err == nil || result.Status != "unknown" || result.AgentState == nil || result.AgentState.Cleanup != "cleanup_unverified" {
				t.Fatalf("submitted execute failure was treated as unsent: result=%+v state=%+v err=%v", result, result.AgentState, err)
			}
			if _, err := r.Goal(t.Context(), q, "/goal pause", nil); err == nil {
				t.Fatal("uncertain execute failure accepted another write")
			}
			if dshCountRPC(f.f, "commands/execute") != 1 || dshCountRPC(f.f, "session/cancel") != 0 {
				t.Fatal("uncertain execute failure replayed or cancelled unowned work")
			}
		})
	}
}

func TestDSHGoalUnknownDoesNotReplayOrStopUnownedWork(t *testing.T) {
	f, r, _ := newGoalProtocolFixture(t)
	q := dshMetadataRequest(f.f)
	f.stall = true
	f.started = make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan DSHCommandResult, 1)
	go func() { result, _ := r.Goal(ctx, q, "/goal pause", nil); done <- result }()
	select {
	case <-f.started:
	case <-time.After(5 * time.Second):
		t.Fatal("goal not submitted")
	}
	cancel()
	select {
	case result := <-done:
		if result.Status != "unknown" || result.AgentState == nil || result.AgentState.Cleanup != "cleanup_unverified" {
			t.Fatal("uncertain result was released", result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("goal stop did not return")
	}
	if _, err := r.Goal(t.Context(), q, "/goal", nil); err == nil {
		t.Fatal("unknown result accepted another write")
	}
	if dshCountRPC(f.f, "commands/execute") != 1 || dshCountRPC(f.f, "session/cancel") != 0 {
		t.Fatal("unknown command replayed or cancelled unrelated native work")
	}
	f.metadata.add("other-session", 2, nil)
	other := q
	other.ChatID, other.NativeSessionID = "other-chat", "other-session"
	if _, _, err := r.Commands(t.Context(), other); err != nil {
		t.Fatal("unknown blocked another chat", err)
	}
}

func TestDSHGoalBusinessErrorIsConfirmedControlFailure(t *testing.T) {
	f, r, goals := newGoalProtocolFixture(t)
	q := dshMetadataRequest(f.f)
	delete(goals, q.NativeSessionID)
	result, err := r.Goal(t.Context(), q, "/goal pause", nil)
	if err == nil || result.Status != "failed" || result.HistoryStatus != "confirmed" || result.AgentState.Cleanup != "" {
		t.Fatal(result, err)
	}
}

func TestDSHGoalWorkGrammarAndSkillValidation(t *testing.T) {
	for _, line := range []string{
		"/goal ship feature",
		"/goal edit replacement objective",
		"/goal EDIT\nmultiline objective",
		"/goal resume",
		"/goal RESUME",
		"/goal stop",
		"/goal off",
		"/goal\nmultiline objective",
	} {
		if err := ValidateDSHGoalWork(line); err != nil {
			t.Fatalf("expected valid goal work %q: %v", line, err)
		}
	}
	for _, line := range []string{
		"/goal",
		"/goal clear",
		"/goal pause",
		"/goal edit",
		"/goal EDIT",
		"/goal\npause",
		"/goal \npause",
		"/goal \nclear",
		"/goal\nresume",
		"/goal \nresume",
		"/goal　objective",
		"/goal " + strings.Repeat("a", 8200),
		"/goal bad\x00null",
		"/goal invalid\xffutf8",
	} {
		if err := ValidateDSHGoalWork(line); !errors.Is(err, ErrDSHCommandRejected) {
			t.Fatalf("expected rejected goal work %q, got %v", line, err)
		}
	}
	if err := ValidateDSHGoalWork("/goal edit"); !strings.Contains(err.Error(), DSHGoalEditRequiresObjective) {
		t.Fatalf("expected explicit edit error, got %v", err)
	}
	if err := ValidateDSHGoalWork("/goal pause"); !strings.Contains(err.Error(), DSHGoalControlUseEndpoint) {
		t.Fatalf("expected short-control guidance, got %v", err)
	}

	f, r, _ := newGoalProtocolFixture(t)
	f.descriptors[len(f.descriptors)-1].Name = "native-goal"
	q := dshMetadataRequest(f.f)
	// Cold cache (before Prepare or after restart): ordinary native skills stay passive,
	// while /goal work commands refresh the command catalog on demand instead of failing.
	if err := r.ValidateSkill(t.Context(), q, "/review-code inspect"); err != nil {
		t.Fatalf("cold cache native skill failed: %v", err)
	}
	if dshCountRPC(f.f, "commands/list") != 0 {
		t.Fatalf("ordinary native skill unexpectedly called commands/list")
	}
	for _, line := range []string{"/native-goal build feature", "/native-goal edit next step", "/native-goal resume", "/native-goal stop"} {
		r.forgetCommands(q.ChatID)
		if err := r.ValidateSkill(t.Context(), q, line); err != nil {
			t.Fatalf("expected ValidateSkill with cold cache to accept %q: %v", line, err)
		}
	}
	r.forgetCommands(q.ChatID)
	if err := r.ValidateSkill(t.Context(), q, "/native-goal edit"); !errors.Is(err, ErrDSHCommandRejected) || !strings.Contains(err.Error(), DSHGoalEditRequiresObjective) {
		t.Fatalf("expected bare edit error with cold cache, got %v", err)
	}
	r.forgetCommands(q.ChatID)
	if err := r.ValidateSkill(t.Context(), q, "/native-goal pause"); !errors.Is(err, ErrDSHCommandRejected) || !strings.Contains(err.Error(), DSHGoalControlUseEndpoint) {
		t.Fatalf("expected short-control rejection with cold cache, got %v", err)
	}
	if err := r.ValidateSkill(t.Context(), q, "/goal build feature"); err == nil {
		t.Fatalf("renamed producer should reject /goal")
	}
	commands, ready, err := r.Commands(t.Context(), q)
	if err != nil || !ready {
		t.Fatal(ready, err)
	}
	def, found := chatmodel.FindSlashCommand(commands, "native-goal")
	if !found || def.ArgumentPolicy != dshArgPolicyGoal || def.ExecutionMode != "operation" || def.ArgumentHint != "[<objective>|clear|edit <objective>|pause|resume]" {
		t.Fatalf("unexpected goal catalog definition: %+v", def)
	}
}

func TestDSHGoalTerminalNoticeRedactsNativeSessionID(t *testing.T) {
	if got := dshGoalTerminalNotice(nil, "sess-123"); got != "Goal cleared." {
		t.Fatal(got)
	}
	if got := dshGoalTerminalNotice(&dshGoalView{Phase: "complete", Activation: "disarmed"}, "sess-123"); got != "Goal completed." {
		t.Fatal(got)
	}
	if got := dshGoalTerminalNotice(&dshGoalView{Phase: "paused", Activation: "disarmed"}, "sess-123"); got != "Goal paused." {
		t.Fatal(got)
	}
	blockedMsgLeak := &dshGoalView{
		Phase:      "blocked",
		Activation: "disarmed",
		BlockedReason: &struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}{Code: "round-limit", Message: "session sess-123 hit limit"},
	}
	if got := dshGoalTerminalNotice(blockedMsgLeak, "sess-123"); got != "Goal is blocked.\nround-limit" {
		t.Fatalf("unexpected message-redacted notice: %q", got)
	}
	blockedCodeLeak := &dshGoalView{
		Phase:      "blocked",
		Activation: "disarmed",
		BlockedReason: &struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}{Code: "err-sess-123", Message: "max rounds reached"},
	}
	if got := dshGoalTerminalNotice(blockedCodeLeak, "sess-123"); got != "Goal is blocked.\nmax rounds reached" {
		t.Fatalf("unexpected code-redacted notice: %q", got)
	}
	blockedBothLeak := &dshGoalView{
		Phase:      "blocked",
		Activation: "disarmed",
		BlockedReason: &struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}{Code: "err-sess-123", Message: "session sess-123"},
	}
	if got := dshGoalTerminalNotice(blockedBothLeak, "sess-123"); got != "Goal is blocked." {
		t.Fatalf("unexpected fully-redacted notice: %q", got)
	}
	blockedClean := &dshGoalView{
		Phase:      "blocked",
		Activation: "disarmed",
		BlockedReason: &struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}{Code: "round-limit", Message: "max rounds reached"},
	}
	if got := dshGoalTerminalNotice(blockedClean, "sess-123"); got != "Goal is blocked.\nround-limit: max rounds reached" {
		t.Fatalf("unexpected clean blocked notice: %q", got)
	}
}

func TestDSHGoalObservePreservesGoalUnknownWrite(t *testing.T) {
	run := newDSHGoalRun(AgentRequest{TurnID: "turn-1"}, nil, t.Context(), "sess-1")
	run.goalUnknownWrite = true
	run.unknownWrite = true
	if err := run.observe("sess-1", dshEvent{Type: "turn/start", Data: json.RawMessage(`{"turn":1}`)}); err != nil {
		t.Fatal(err)
	}
	if !run.unknownWrite || !run.goalUnknownWrite {
		t.Fatalf("observe cleared goal unknownWrite: unknownWrite=%t goalUnknownWrite=%t", run.unknownWrite, run.goalUnknownWrite)
	}
	if run.ready() {
		t.Fatal("run with goalUnknownWrite must not report ready")
	}
}

func TestDSHGoalCancelHandlesUnconfirmedExecuteAndPauseRetries(t *testing.T) {
	t.Run("unconfirmed execute pauses newly armed goal and cleans goal queue item", func(t *testing.T) {
		f, _ := newDSHCommandsFixture(t)
		f.descriptors = append(f.descriptors, dshCommandDescriptor{DefinitionID: dshGoalDefinition, Name: "goal", Description: "Goal"})
		rounds, created, updated := int64(0), int64(100), int64(100)
		armedGoal := &dshGoalView{ID: "goal-new", Revision: 1, Objective: "ship it", Phase: "active", Activation: "armed", MaxGoalRounds: 16, RoundsStarted: &rounds, CreatedAt: &created, UpdatedAt: &updated}
		var currentGoal *dshGoalView
		pauseCalls := 0
		cancelCalls := 0
		removedItems := []string{}

		f.f.server.Close()
		f.f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			switch req.URL.Path {
			case "/api/goals/get":
				var env struct{ RPCID string `json:"rpcId"` }
				_ = json.NewDecoder(req.Body).Decode(&env)
				f.f.mu.Lock()
				res := map[string]any{"ok": true}
				if currentGoal != nil {
					res["value"] = currentGoal
				}
				f.f.mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": res})
			case "/api/goals/pause":
				var env struct{ RPCID string `json:"rpcId"` }
				_ = json.NewDecoder(req.Body).Decode(&env)
				f.f.mu.Lock()
				pauseCalls++
				if currentGoal != nil {
					currentGoal.Phase = "paused"
					currentGoal.Activation = "disarmed"
					currentGoal.Revision++
				}
				val := currentGoal
				f.f.mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": true, "value": val}})
			case "/api/commands/execute":
				// Host actually armed the goal, logged goal/change + spliced goal item, then dropped connection.
				f.f.mu.Lock()
				id := "source-session"
				copyGoal := *armedGoal
				currentGoal = &copyGoal
				start := int64(len(f.f.records[id]))
				changeJSON, _ := json.Marshal(map[string]any{
					"kind": "goal/change", "version": 1, "operation": "create",
					"goal":          map[string]any{"id": "goal-new", "revision": 1, "objective": "ship it", "phase": "active", "maxGoalRounds": 16},
					"roundsStarted": 0, "createdAt": 100, "updatedAt": 100,
				})
				spliceJSON, _ := json.Marshal(map[string]any{
					"target": "next-turn", "start": 0, "removedCount": 0,
					"inserted": []map[string]any{{"id": "goal-msg-1", "source": map[string]any{"kind": "goal", "goalId": "goal-new", "round": 1}}},
				})
				f.f.records[id] = append(f.f.records[id],
					dshTestRecord(start, "goal/change", string(changeJSON)),
					dshTestRecord(start+1, "agent/inbox/spliced", string(spliceJSON)),
				)
				queueJSON, _ := json.Marshal([]map[string]any{{"id": "goal-msg-1", "rpcId": "", "placement": "next-turn", "content": []any{}}})
				f.queueOverride = queueJSON
				f.f.mu.Unlock()
				http.Error(w, "lost connection after arming", http.StatusInternalServerError)
			case "/api/session/cancel":
				var env struct{ RPCID string `json:"rpcId"` }
				_ = json.NewDecoder(req.Body).Decode(&env)
				f.f.mu.Lock()
				cancelCalls++
				f.f.mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": true}})
			case "/api/session/updateQueue":
				var env struct {
					RPCID   string `json:"rpcId"`
					Payload struct {
						Args struct {
							Request struct {
								ItemID string `json:"itemId"`
							} `json:"request"`
						} `json:"args"`
					} `json:"payload"`
				}
				_ = json.NewDecoder(req.Body).Decode(&env)
				f.f.mu.Lock()
				removedItems = append(removedItems, env.Payload.Args.Request.ItemID)
				f.queueOverride = json.RawMessage(`[]`)
				f.f.mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": true, "value": map[string]any{"accepted": true}}})
			default:
				f.serve(w, req)
			}
		}))
		r := f.f.runner(t)
		q := dshMetadataRequest(f.f)
		q.Prompt = "/goal ship it"
		_, err := r.Run(t.Context(), q, nil)
		if err == nil {
			t.Fatal("expected execute failure")
		}
		f.f.mu.Lock()
		gotPause, gotCancel, gotRemoved := pauseCalls, cancelCalls, append([]string(nil), removedItems...)
		gotGoal := currentGoal
		f.f.mu.Unlock()
		if gotPause == 0 || gotCancel == 0 || len(gotRemoved) != 1 || gotRemoved[0] != "goal-msg-1" {
			t.Fatalf("cancelRunSession did not pause/clean unconfirmed goal: pause=%d cancel=%d removed=%v err=%v", gotPause, gotCancel, gotRemoved, err)
		}
		if gotGoal == nil || gotGoal.Phase != "paused" || gotGoal.Activation != "disarmed" {
			t.Fatalf("goal remained armed after unconfirmed execute cleanup: %+v", gotGoal)
		}
		if snap := r.Snapshot(q.ChatID); snap == nil || snap.Cleanup != "cleanup_unverified" {
			t.Fatalf("cleanup_unverified gate was lost after observe: %+v", snap)
		}
	})

	t.Run("pause remote errors during running turn do not starve session/cancel and retry in loop", func(t *testing.T) {
		f, _ := newDSHCommandsFixture(t)
		rounds, created, updated := int64(1), int64(100), int64(100)
		goal := &dshGoalView{ID: "goal-retry", Revision: 1, Objective: "keep going", Phase: "active", Activation: "armed", MaxGoalRounds: 16, RoundsStarted: &rounds, CreatedAt: &created, UpdatedAt: &updated}
		running := true
		pauseAttempts := 0
		cancelCalls := 0
		f.f.server.Close()
		f.f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			var env struct{ RPCID string `json:"rpcId"` }
			_ = json.NewDecoder(req.Body).Decode(&env)
			switch req.URL.Path {
			case "/api/goals/get":
				f.f.mu.Lock()
				val := *goal
				f.f.mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": true, "value": &val}})
			case "/api/goals/pause":
				f.f.mu.Lock()
				pauseAttempts++
				// Fail initial pause with remote error while running; succeed once cancel has been sent and retried.
				if cancelCalls == 0 || pauseAttempts < 2 {
					f.f.mu.Unlock()
					_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": false, "error": map[string]any{"code": "conflict", "message": "busy"}}})
					return
				}
				goal.Phase = "paused"
				goal.Activation = "disarmed"
				goal.Revision++
				val := *goal
				f.f.mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": true, "value": &val}})
			case "/api/session/cancel":
				f.f.mu.Lock()
				cancelCalls++
				// Simulate driver starting a second round on first cancel when goal is still armed; second cancel stops it once paused.
				if goal.Phase == "paused" {
					running = false
				}
				f.f.mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": true}})
			case "/api/session/state":
				f.f.mu.Lock()
				isRunning := running
				f.f.mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": true, "value": map[string]any{"cursor": 1, "active": true, "running": isRunning, "queue": []any{}, "pendingInput": []any{}}}})
			default:
				f.serve(w, req)
			}
		}))
		r := f.f.runner(t)
		run := newDSHGoalRun(AgentRequest{TurnID: "turn-retry"}, r.host.client, t.Context(), "source-session")
		run.goalID = "goal-retry"
		start := time.Now()
		if err := r.cancelRunSession(r.host.client, "source-session", run); err != nil {
			t.Fatalf("cancelRunSession failed: %v", err)
		}
		if elapsed := time.Since(start); elapsed > 3*time.Second {
			t.Fatalf("cancelRunSession took too long: %v", elapsed)
		}
		f.f.mu.Lock()
		gotPauses, gotCancels, gotPhase := pauseAttempts, cancelCalls, goal.Phase
		f.f.mu.Unlock()
		if gotPauses < 2 || gotCancels < 2 || gotPhase != "paused" {
			t.Fatalf("expected pause retry and second cancel after pause: pauses=%d cancels=%d phase=%s", gotPauses, gotCancels, gotPhase)
		}
	})
}

func TestDSHGoalPausedEditVerifySurvivesCallerCancel(t *testing.T) {
	f, _ := newDSHCommandsFixture(t)
	f.descriptors = append(f.descriptors, dshCommandDescriptor{DefinitionID: dshGoalDefinition, Name: "goal", Description: "Goal"})
	rounds, created, updated := int64(1), int64(100), int64(200)
	goal := &dshGoalView{ID: "goal-paused", Revision: 2, Objective: "old", Phase: "paused", Activation: "disarmed", MaxGoalRounds: 16, RoundsStarted: &rounds, CreatedAt: &created, UpdatedAt: &updated}
	runCtx, runCancel := context.WithCancel(t.Context())
	defer runCancel()
	f.commandResult = func(id, line string, input *chatmodel.SlashCommandInput) (string, string, bool) {
		goal.Revision++
		goal.Objective = "new objective"
		// Append durable goal/change strictly between command/run and command/done.
		start := int64(len(f.f.records[id]))
		changeJSON, _ := json.Marshal(map[string]any{
			"kind": "goal/change", "version": 1, "operation": "edit",
			"goal":          map[string]any{"id": goal.ID, "revision": goal.Revision, "objective": goal.Objective, "phase": "paused", "maxGoalRounds": 16},
			"roundsStarted": 1, "createdAt": 100, "updatedAt": 201,
		})
		// Emit command/run, goal/change, command/done via custom execute handler below.
		_ = start
		_ = changeJSON
		return "Goal updated.", "success", true
	}
	f.f.server.Close()
	f.f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/goals/get":
			var env struct{ RPCID string `json:"rpcId"` }
			_ = json.NewDecoder(req.Body).Decode(&env)
			f.f.mu.Lock()
			val := *goal
			f.f.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": true, "value": &val}})
		case "/api/commands/execute":
			var env struct {
				RPCID   string `json:"rpcId"`
				Payload struct {
					Args struct {
						AgentID string `json:"agentId"`
						Line    string `json:"line"`
					} `json:"args"`
				} `json:"payload"`
			}
			_ = json.NewDecoder(req.Body).Decode(&env)
			id := env.Payload.Args.AgentID
			f.f.mu.Lock()
			goal.Revision++
			goal.Objective = "new objective"
			start := int64(len(f.f.records[id]))
			cmdID := "cmd-paused-edit"
			runJSON, _ := json.Marshal(map[string]any{"commandId": cmdID, "name": "goal", "args": " edit new objective", "source": map[string]any{"kind": "user"}})
			changeJSON, _ := json.Marshal(map[string]any{
				"kind": "goal/change", "version": 1, "operation": "edit",
				"goal":          map[string]any{"id": goal.ID, "revision": goal.Revision, "objective": goal.Objective, "phase": "paused", "maxGoalRounds": 16},
				"roundsStarted": 1, "createdAt": 100, "updatedAt": 201,
			})
			doneJSON, _ := json.Marshal(map[string]any{"commandId": cmdID, "kind": "success", "text": "Goal updated."})
			f.f.records[id] = append(f.f.records[id],
				dshTestRecord(start, "command/run", string(runJSON)),
				dshTestRecord(start+1, "goal/change", string(changeJSON)),
				dshTestRecord(start+2, "command/done", string(doneJSON)),
			)
			f.f.mu.Unlock()
			// Cancel caller ctx right as execute completes; read-only verification must still succeed.
			runCancel()
			text := "Goal updated."
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{
				"ok":    true,
				"value": map[string]any{"commandId": cmdID, "result": dshNativeCommandResult{Kind: "success", Text: &text}},
			}})
		default:
			f.serve(w, req)
		}
	}))
	r := f.f.runner(t)
	q := dshMetadataRequest(f.f)
	q.Prompt = "/goal edit new objective"
	res, err := r.Run(runCtx, q, nil)
	if err != nil {
		t.Fatalf("paused edit verification failed on caller cancel: %v", err)
	}
	if res.CommandResult == nil || res.CommandResult.Status != "completed" || res.CommandResult.HistoryStatus != "confirmed" {
		t.Fatalf("missing confirmed receipt: %+v", res.CommandResult)
	}
	if snap := r.Snapshot(q.ChatID); snap == nil || snap.Cleanup != "" {
		t.Fatalf("paused edit incorrectly marked cleanup_unverified: %+v", snap)
	}
}

func TestDSHGoalRunUnconsumedSteerAndBlockedStatus(t *testing.T) {
	runScenario := func(t *testing.T, unconsumedSteer bool, blockedAfterTurn bool) (AgentResult, error) {
		t.Helper()
		f, _ := newDSHCommandsFixture(t)
		f.descriptors = append(f.descriptors, dshCommandDescriptor{DefinitionID: dshGoalDefinition, Name: "goal", Description: "Goal"})
		rounds, created, updated := int64(1), int64(100), int64(200)
		var currentGoal *dshGoalView
		steerAccepted := make(chan struct{})
		f.f.server.Close()
		f.f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			switch req.URL.Path {
			case "/api/goals/get":
				var env struct{ RPCID string `json:"rpcId"` }
				_ = json.NewDecoder(req.Body).Decode(&env)
				f.f.mu.Lock()
				res := map[string]any{"ok": true}
				if currentGoal != nil {
					val := *currentGoal
					res["value"] = &val
				}
				f.f.mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": res})
			case "/api/commands/execute":
				var env struct {
					RPCID   string `json:"rpcId"`
					Payload struct {
						Args struct {
							AgentID string `json:"agentId"`
						} `json:"args"`
					} `json:"payload"`
				}
				_ = json.NewDecoder(req.Body).Decode(&env)
				id := env.Payload.Args.AgentID
				f.f.mu.Lock()
				start := int64(len(f.f.records[id]))
				cmdID := "cmd-goal-run"
				runJSON, _ := json.Marshal(map[string]any{"commandId": cmdID, "name": "goal", "args": " run task", "source": map[string]any{"kind": "user"}})
				changeJSON, _ := json.Marshal(map[string]any{
					"kind": "goal/change", "version": 1, "operation": "create",
					"goal":          map[string]any{"id": "goal-1", "revision": 1, "objective": "run task", "phase": "active", "maxGoalRounds": 2},
					"roundsStarted": 0, "createdAt": 100, "updatedAt": 100,
				})
				doneJSON, _ := json.Marshal(map[string]any{"commandId": cmdID, "kind": "success", "text": "Goal created."})
				turnStart := dshTestRecord(start+3, "turn/start", `{"turn":1}`)
				userMsg := dshTestRecord(start+4, "user/message", `{"id":"goal-msg-1","role":"user","content":[{"type":"text","text":"round 1"}],"source":{"kind":"goal","goalId":"goal-1","round":1}}`)
				assistantMsg := dshTestRecord(start+5, "assistant/message", `{"turn":1,"step":0,"message":{"id":"asst-1","role":"assistant","source":{"kind":"model","model":"deepseek"},"content":[{"type":"text","text":"Round 1 output."}]},"stream":[]}`)
				turnEnd := dshTestRecord(start+6, "turn/end", `{"turn":1,"reason":{"kind":"completed"}}`)
				events := []dshRecord{
					dshTestRecord(start, "command/run", string(runJSON)),
					dshTestRecord(start+1, "goal/change", string(changeJSON)),
					dshTestRecord(start+2, "command/done", string(doneJSON)),
					turnStart, userMsg, assistantMsg, turnEnd,
				}
				if blockedAfterTurn {
					currentGoal = &dshGoalView{
						ID: "goal-1", Revision: 2, Objective: "run task", Phase: "blocked", Activation: "disarmed",
						MaxGoalRounds: 2, RoundsStarted: &rounds, CreatedAt: &created, UpdatedAt: &updated,
						BlockedReason: &struct {
							Code    string `json:"code"`
							Message string `json:"message"`
						}{Code: "round-limit", Message: "hit round limit"},
					}
				} else {
					currentGoal = &dshGoalView{
						ID: "goal-1", Revision: 2, Objective: "run task", Phase: "complete", Activation: "disarmed",
						MaxGoalRounds: 2, RoundsStarted: &rounds, CreatedAt: &created, UpdatedAt: &updated,
					}
				}
				if unconsumedSteer {
					f.f.pending[id] = true
				}
				f.f.mu.Unlock()
				f.f.publish(id, events)
				text := "Goal created."
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{
					"ok":    true,
					"value": map[string]any{"commandId": cmdID, "result": dshNativeCommandResult{Kind: "success", Text: &text}},
				}})
			case "/api/session/prompt":
				var env struct{ RPCID string `json:"rpcId"` }
				_ = json.NewDecoder(req.Body).Decode(&env)
				f.f.mu.Lock()
				// Accept the steer without emitting user/message consumption, then go idle.
				f.f.pending["source-session"] = false
				f.f.mu.Unlock()
				select {
				case <-steerAccepted:
				default:
					close(steerAccepted)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": true, "value": map[string]any{"accepted": true}}})
			default:
				f.serve(w, req)
			}
		}))
		r := f.f.runner(t)
		q := dshMetadataRequest(f.f)
		q.TurnID = chatmodel.NewID()
		q.Prompt = "/goal run task"
		if unconsumedSteer {
			go func() {
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					err := r.Steer(t.Context(), SteerRequest{ID: NewSteerID(), ChatID: q.ChatID, TurnID: q.TurnID, Prompt: "dropped steer"})
					if errors.Is(err, ErrSteerPending) {
						return
					}
					time.Sleep(15 * time.Millisecond)
				}
			}()
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		return r.Run(ctx, q, nil)
	}

	t.Run("blocked after native turn publishes failed status", func(t *testing.T) {
		res, err := runScenario(t, false, true)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(res.NativeTurnIDs) != 1 {
			t.Fatalf("expected 1 owned turn, got %+v", res.NativeTurnIDs)
		}
		if res.CommandResult == nil || res.CommandResult.Status != "failed" || res.CommandResult.Text != "Goal is blocked.\nround-limit: hit round limit" {
			t.Fatalf("expected failed blocked receipt, got %+v", res.CommandResult)
		}
	})

	t.Run("unconsumed steer converges with error instead of hanging", func(t *testing.T) {
		_, err := runScenario(t, true, false)
		if err == nil || !strings.Contains(err.Error(), "no confirmed consumption") {
			t.Fatalf("expected unconsumed steer convergence error, got %v", err)
		}
	})
}
