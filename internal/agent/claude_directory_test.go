package agent

import (
	"context"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestClaudeSessionReportsWorkingDirectory(t *testing.T) {
	for _, tc := range []struct {
		name, directory string
		valid           bool
	}{
		{"worktree", t.TempDir(), true},
		{"missing", "", false},
		{"relative", "worktree", false},
		{"invalid", "/worktree\nother", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			id := NewSteerID()
			p := &agentProcess{initialized: true, sessionID: id, permissionMode: chatmodel.DefaultPermissionMode("claude"), ctx: ctx, stdin: &approvalWriter{}, messages: make(chan map[string]any, 1)}
			p.queued = []map[string]any{
				{"type": "system", "subtype": "init", "session_id": id, "cwd": tc.directory},
				{"type": "result", "subtype": "success", "session_id": id, "result": "done"},
			}
			var sessions []AgentEvent
			_, err, _ := p.runClaude(ctx, AgentRequest{Backend: "claude", Prompt: "continue"}, func(event AgentEvent) error {
				if event.Type == "session" {
					sessions = append(sessions, event)
				}
				return nil
			})
			want := ""
			if tc.valid {
				want = tc.directory
			}
			if err != nil || len(sessions) != 2 || sessions[0].SessionID != id || sessions[0].WorkingDirectory != want || sessions[1].WorkingDirectory != "" {
				t.Fatalf("session events: %+v, error=%v", sessions, err)
			}
		})
	}
}
