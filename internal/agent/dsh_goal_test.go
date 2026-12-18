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
	for _, line := range []string{"/goal objective", "/goal resume", "/goal edit objective", "/goal edit", "/goal stop", "/goal off", "/goal clear extra", "/goal\npause", "/goal　clear"} {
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
