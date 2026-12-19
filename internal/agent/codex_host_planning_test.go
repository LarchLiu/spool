package agent

import (
	"context"
	"reflect"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func codexPlanningFrame(thread, mode string) map[string]any {
	return map[string]any{"method": "thread/settings/updated", "params": map[string]any{
		"threadId": thread, "threadSettings": map[string]any{"collaborationMode": map[string]any{"mode": mode}},
	}}
}

func TestCodexResumeHostPlanningUsesLatestNotification(t *testing.T) {
	for _, tc := range []struct {
		name, snapshot string
		frames         []map[string]any
		want           bool
		retry          bool
		invalidThread  bool
	}{
		{name: "enter before response", snapshot: "default", frames: []map[string]any{codexPlanningFrame("thread-1", "plan")}, want: true},
		{name: "exit before response", snapshot: "plan", frames: []map[string]any{codexPlanningFrame("thread-1", "default")}},
		{name: "latest notification wins", snapshot: "default", frames: []map[string]any{codexPlanningFrame("thread-1", "plan"), codexPlanningFrame("thread-1", "default"), codexPlanningFrame("thread-1", "plan")}, want: true},
		{name: "ignore other thread and unknown mode", snapshot: "default", frames: []map[string]any{codexPlanningFrame("thread-1", "plan"), codexPlanningFrame("other", "default"), codexPlanningFrame("thread-1", "unknown")}, want: true},
		{name: "snapshot without notification", snapshot: "plan", want: true},
		{name: "unrelated notification cannot change snapshot", snapshot: "plan", frames: []map[string]any{codexPlanningFrame("other", "default"), codexPlanningFrame("thread-1", "unknown")}, want: true},
		{name: "retry uses successful handshake notification", snapshot: "default", frames: []map[string]any{codexPlanningFrame("thread-1", "plan")}, retry: true, want: true},
		{name: "failed attempt cannot override retry snapshot", snapshot: "default", retry: true},
		{name: "reject mismatched resume identity", snapshot: "default", frames: []map[string]any{codexPlanningFrame("thread-1", "plan")}, invalidThread: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			p := &agentProcess{initialized: true, ctx: ctx, stdin: &approvalWriter{}, messages: make(chan map[string]any, 16)}
			resumeID := float64(1)
			if tc.retry {
				p.messages <- codexPlanningFrame("thread-1", "plan")
				p.messages <- map[string]any{"id": resumeID, "error": map[string]any{"message": "This chat uses model provider “”, which is no longer configured. Restore this provider’s configuration to continue."}}
				p.messages <- map[string]any{"id": float64(2), "result": map[string]any{"config": map[string]any{"model_provider": "fixture-provider"}}}
				resumeID = 3
			}
			for _, frame := range tc.frames {
				p.messages <- frame
			}
			thread := "thread-1"
			if tc.invalidThread {
				thread = "other"
			}
			p.messages <- map[string]any{"id": resumeID, "result": map[string]any{
				"thread": map[string]any{"id": thread, "collaborationMode": map[string]any{"mode": tc.snapshot}},
				"model":  "fixture-model",
			}}
			p.messages <- map[string]any{"id": resumeID + 1, "result": map[string]any{"turn": map[string]any{"id": "turn-001"}}}
			p.messages <- map[string]any{"method": "item/completed", "params": map[string]any{
				"threadId": "thread-1", "turnId": "turn-001", "item": map[string]any{"id": "reply", "type": "agentMessage", "text": "Checked fixture."},
			}}
			p.messages <- map[string]any{"method": "turn/completed", "params": map[string]any{
				"threadId": "thread-1", "turn": map[string]any{"id": "turn-001", "status": "completed"},
			}}
			var states []bool
			result, err, reusable := p.runCodex(ctx, AgentRequest{
				Backend: chatmodel.BackendCodex, NativeSessionID: "thread-1", Prompt: "Check fixture", WorkingDirectory: t.TempDir(),
				SetHostPlanning: func(planning bool) { states = append(states, planning) },
			}, func(AgentEvent) error { return nil })
			if tc.invalidThread {
				if err == nil || reusable || p.sessionID != "" || len(states) != 0 {
					t.Fatalf("unverified thread changed host state: states=%v session=%q reusable=%v err=%v", states, p.sessionID, reusable, err)
				}
				return
			}
			if err != nil || !reusable || result.SessionID != "thread-1" || p.codexPlanning != tc.want || !reflect.DeepEqual(states, []bool{tc.want}) {
				t.Fatalf("states=%v planning=%v session=%q reusable=%v err=%v", states, p.codexPlanning, result.SessionID, reusable, err)
			}
		})
	}
}

func TestCodexPlanConfirmationPreservesNewerNotification(t *testing.T) {
	for _, tc := range []struct {
		name    string
		frames  []map[string]any
		want    bool
		states  []bool
		failure bool
	}{
		{name: "confirmation without notification", want: true, states: []bool{true}},
		{name: "latest exit beats confirmation", frames: []map[string]any{codexPlanningFrame("thread-1", "plan"), codexPlanningFrame("thread-1", "default")}, states: []bool{true, false}},
		{name: "unchanged default is still newer", frames: []map[string]any{codexPlanningFrame("thread-1", "default")}, states: []bool{false}},
		{name: "plan notification is not reapplied", frames: []map[string]any{codexPlanningFrame("thread-1", "plan")}, want: true, states: []bool{true}},
		{name: "other thread and unknown mode are not confirmation", frames: []map[string]any{codexPlanningFrame("other", "default"), codexPlanningFrame("thread-1", "unknown")}, want: true, states: []bool{true}},
		{name: "failed request cannot enable plan", failure: true},
		{name: "failed request preserves notifications", frames: []map[string]any{codexPlanningFrame("thread-1", "plan"), codexPlanningFrame("thread-1", "default")}, failure: true, states: []bool{true, false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			p := &agentProcess{sessionID: "thread-1", ctx: ctx, stdin: &approvalWriter{}, messages: make(chan map[string]any, len(tc.frames)+1)}
			var states []bool
			request := AgentRequest{SetHostPlanning: func(planning bool) { states = append(states, planning) }}
			p.codexHostPlanning = request.setHostPlanning
			for _, frame := range tc.frames {
				p.messages <- frame
			}
			response := map[string]any{"id": float64(1), "result": map[string]any{}}
			if tc.failure {
				response = map[string]any{"id": float64(1), "error": map[string]any{"message": "fixture rejection"}}
			}
			p.messages <- response
			err := p.codexPlan(ctx, request)
			if (err != nil) != tc.failure || p.codexPlanning != tc.want || !reflect.DeepEqual(states, tc.states) {
				t.Fatalf("states=%v planning=%v err=%v", states, p.codexPlanning, err)
			}
		})
	}
}
