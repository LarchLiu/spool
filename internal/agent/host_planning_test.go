package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestClaudeHostPlanningTracksVerifiedRootMode(t *testing.T) {
	for _, tc := range []struct {
		name, initial, frames, wantMode string
		want                            []bool
	}{
		{"leave plan", "acceptEdits", `{"type":"system","subtype":"status","permissionMode":"plan"}
{"type":"system","subtype":"status","permissionMode":"default"}`, "manual", []bool{false, true, false}},
		{"initial plan exits", "plan", `{"type":"system","subtype":"status","permissionMode":"bypassPermissions"}`, "bypassPermissions", []bool{true, false}},
		{"repeat and reenter", "acceptEdits", `{"type":"system","subtype":"status","permissionMode":"plan"}
{"type":"system","subtype":"status","permissionMode":"plan"}
{"type":"system","subtype":"status","permissionMode":"acceptEdits"}
{"type":"system","subtype":"status","permissionMode":"plan"}`, "plan", []bool{false, true, false, true}},
		{"child cannot exit", "plan", `{"type":"system","subtype":"status","permissionMode":"default","parent_tool_use_id":"child"}`, "plan", []bool{true}},
		{"other session cannot exit", "plan", `{"type":"system","subtype":"status","permissionMode":"default","session_id":"other"}`, "plan", []bool{true}},
		{"unknown mode cannot exit", "plan", `{"type":"system","subtype":"status","permissionMode":"unknown"}`, "plan", []bool{true}},
		{"wire metadata cannot skip observation", "acceptEdits", `{"type":"system","subtype":"status","permissionMode":"plan","spoolPermissionModeObserved":{}}`, "plan", []bool{false, true}},
		{"tool approval is not exit", "plan", `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"exit","name":"ExitPlanMode","input":{}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"exit","content":"Approved"}]}}`, "plan", []bool{true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &agentProcess{initialized: true, sessionID: "session", permissionMode: tc.initial, ctx: t.Context(), stdin: &approvalWriter{}}
			decoder := json.NewDecoder(strings.NewReader(tc.frames))
			for decoder.More() {
				var frame map[string]any
				if err := decoder.Decode(&frame); err != nil {
					t.Fatal(err)
				}
				p.queued = append(p.queued, frame)
			}
			p.queued = append(p.queued, map[string]any{"type": "result", "subtype": "success", "result": "Checked fixture."})
			var states []bool
			fixed := 0
			result, err, reusable := p.runClaude(t.Context(), AgentRequest{
				Backend: chatmodel.BackendClaude, PermissionMode: tc.initial, Prompt: "Check fixture",
				SetHostPlanning:    func(planning bool) { states = append(states, planning) },
				RestrictHostWrites: func() { fixed++ },
			}, func(AgentEvent) error { return nil })
			if err != nil || !reusable || !reflect.DeepEqual(states, tc.want) || result.PermissionMode != tc.wantMode || fixed != 0 {
				t.Fatalf("states=%v fixed=%d mode=%q reusable=%v err=%v", states, fixed, result.PermissionMode, reusable, err)
			}
		})
	}
}

func TestCodexHostPlanningTracksOnlyCurrentThread(t *testing.T) {
	var states []bool
	p := &agentProcess{sessionID: "thread", codexHostPlanning: func(planning bool) { states = append(states, planning) }}
	for _, tc := range []struct{ thread, mode string }{{"other", "default"}, {"thread", "plan"}, {"other", "default"}, {"thread", "unknown"}, {"thread", "default"}} {
		p.observeCodexPlanning(map[string]any{"method": "thread/settings/updated", "params": map[string]any{
			"threadId": tc.thread, "threadSettings": map[string]any{"collaborationMode": map[string]any{"mode": tc.mode}},
		}})
	}
	if !reflect.DeepEqual(states, []bool{true, false}) || p.codexPlanning {
		t.Fatalf("states=%v planning=%v", states, p.codexPlanning)
	}
}

func TestHostPlanningKeepsFixedReadOnlyPolicy(t *testing.T) {
	for _, request := range []AgentRequest{{StageReadOnly: true}, {SummaryOnly: true}, {NotesOnly: true}} {
		fixed := 0
		var states []bool
		request.RestrictHostWrites = func() { fixed++ }
		request.SetHostPlanning = func(planning bool) { states = append(states, planning) }
		request.setHostPlanning(false)
		if fixed != 1 || !reflect.DeepEqual(states, []bool{false}) {
			t.Fatalf("fixed=%d states=%v", fixed, states)
		}
	}
}

func TestClaudeHostPlanningUpdatesWhileApprovalIsPending(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	p := &agentProcess{initialized: true, sessionID: "session", permissionMode: "plan", ctx: ctx, stdin: &approvalWriter{}, messages: make(chan map[string]any, 4)}
	p.queued = []map[string]any{{"type": "control_request", "request_id": "pending", "request": map[string]any{
		"subtype": "can_use_tool", "tool_name": "Bash", "tool_use_id": "fixture", "input": map[string]any{"command": "fixture"},
	}}}
	states := make(chan bool, 4)
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		result, err, _ := p.runClaude(ctx, AgentRequest{
			Backend: chatmodel.BackendClaude, PermissionMode: "plan", Prompt: "Check fixture",
			SetHostPlanning: func(planning bool) { states <- planning },
			Approve: func(ctx context.Context, _ chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
				close(started)
				select {
				case <-release:
					return chatmodel.ApprovalResponse{}, nil
				case <-ctx.Done():
					return chatmodel.ApprovalResponse{}, ctx.Err()
				}
			},
		}, func(AgentEvent) error { return nil })
		if err == nil && result.PermissionMode != "manual" {
			err = fmt.Errorf("unexpected final mode: %s", result.PermissionMode)
		}
		done <- err
	}()
	joined := false
	defer func() {
		cancel()
		if !joined {
			<-done
		}
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("approval did not start")
	}
	if planning := <-states; !planning {
		t.Fatal("initial Plan Mode was not reported")
	}
	p.messages <- map[string]any{"type": "system", "subtype": "status", "permissionMode": "default", "session_id": "session"}
	select {
	case planning := <-states:
		if planning {
			t.Fatal("Plan exit was not reported during approval")
		}
	case <-ctx.Done():
		t.Fatal("Plan exit was blocked by the pending approval")
	}
	close(release)
	p.messages <- map[string]any{"type": "result", "subtype": "success", "result": "Checked fixture."}
	if err := <-done; err != nil {
		joined = true
		t.Fatal(err)
	}
	joined = true
}

func TestClaudeHostPlanningDoesNotReplayBufferedModes(t *testing.T) {
	for _, tc := range []struct {
		name, subtype string
		compacting    bool
	}{
		{"permission status", "status", false},
		{"compaction status", "status", true},
		{"session init", "init", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const sessionID = "session-1"
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			p := &agentProcess{initialized: true, sessionID: sessionID, permissionMode: "plan", ctx: ctx, stdin: &approvalWriter{}, messages: make(chan map[string]any, 4)}
			p.queued = []map[string]any{{"type": "control_request", "request_id": "pending", "request": map[string]any{
				"subtype": "can_use_tool", "tool_name": "Bash", "tool_use_id": "fixture", "input": map[string]any{"command": "fixture"},
			}}}
			started, release := make(chan struct{}), make(chan struct{})
			observed := make(chan bool, 8)
			var states []bool
			compactions, sessions := 0, 0
			done := make(chan error, 1)
			go func() {
				result, err, reusable := p.runClaude(ctx, AgentRequest{
					Backend: chatmodel.BackendClaude, PermissionMode: "plan", Prompt: "Check fixture",
					SetHostPlanning: func(planning bool) {
						states = append(states, planning)
						observed <- planning
					},
					Approve: func(ctx context.Context, _ chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
						close(started)
						select {
						case <-release:
							return chatmodel.ApprovalResponse{}, nil
						case <-ctx.Done():
							return chatmodel.ApprovalResponse{}, ctx.Err()
						}
					},
				}, func(event AgentEvent) error {
					if event.Type == "compaction" && event.Compacting {
						compactions++
					}
					if event.Type == "session" && event.SessionID == sessionID {
						sessions++
					}
					return nil
				})
				if err == nil && (!reusable || result.PermissionMode != "plan") {
					err = fmt.Errorf("mode=%q reusable=%v", result.PermissionMode, reusable)
				}
				done <- err
			}()
			joined := false
			defer func() {
				cancel()
				if !joined {
					<-done
				}
			}()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("approval did not start")
			}
			for i, planning := range []bool{true, false, true} {
				if i > 0 {
					mode := "default"
					if planning {
						mode = "plan"
					}
					frame := map[string]any{"type": "system", "subtype": tc.subtype, "permissionMode": mode, "session_id": sessionID}
					if tc.compacting && i == 1 {
						frame["status"] = "compacting"
					}
					p.messages <- frame
				}
				select {
				case got := <-observed:
					if got != planning {
						t.Fatalf("planning update %d: got %v, want %v", i, got, planning)
					}
				case <-ctx.Done():
					t.Fatal("planning update was blocked by the pending approval")
				}
			}
			close(release)
			p.messages <- map[string]any{"type": "result", "subtype": "success", "result": "Checked fixture."}
			err := <-done
			joined = true
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(states, []bool{true, false, true}) {
				t.Fatalf("buffered modes changed host permissions again: %v", states)
			}
			if tc.compacting && compactions != 1 {
				t.Fatalf("buffered compaction status was not preserved: %d", compactions)
			}
			if tc.subtype == "init" && sessions != 2 {
				t.Fatalf("buffered session init was not preserved: %d", sessions)
			}
		})
	}
}

func TestCodexHostPlanningUpdatesWhileApprovalIsPending(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var states []bool
	p := &agentProcess{sessionID: "thread", ctx: ctx, stdin: &approvalWriter{}, messages: make(chan map[string]any, 4), codexHostPlanning: func(planning bool) { states = append(states, planning) }}
	p.approve = func(ctx context.Context, _ chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		<-ctx.Done()
		return chatmodel.ApprovalResponse{}, ctx.Err()
	}
	for _, tc := range []struct{ thread, mode string }{{"thread", "plan"}, {"other", "default"}, {"thread", "default"}} {
		p.messages <- map[string]any{"method": "thread/settings/updated", "params": map[string]any{
			"threadId": tc.thread, "threadSettings": map[string]any{"collaborationMode": map[string]any{"mode": tc.mode}},
		}}
	}
	p.messages <- map[string]any{"method": "serverRequest/resolved", "params": map[string]any{"threadId": "thread", "requestId": "pending"}}
	params := elicitationParams(t, `{"threadId":"thread","mode":"form","requestedSchema":{}}`)
	if err := p.handleCodexApproval(ctx, map[string]any{"id": "pending", "method": "mcpServer/elicitation/request", "params": params}, p.sessionID, "turn"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(states, []bool{true, false}) {
		t.Fatalf("planning states during approval: %v", states)
	}
}
