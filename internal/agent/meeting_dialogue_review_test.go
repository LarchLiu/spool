package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestEphemeralMeetingCodexChecksBeforeSending(t *testing.T) {
	for _, tc := range []struct {
		name, mcp, required string
		allowed, notes      bool
	}{
		{"dialogue review", `{"data":[],"nextCursor":null}`, `"required":["corrections"]`, true, false},
		{"notes section", `{"data":[],"nextCursor":null}`, `"required":["notes","task_suggestions"]`, true, true},
		{"MCP remains enabled", `{"data":[{"name":"fixture"}],"nextCursor":null}`, "", false, false},
		{"MCP cannot be verified", `{}`, "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			writer := &approvalWriter{}
			p := &agentProcess{initialized: true, ctx: ctx, stdin: writer, messages: make(chan map[string]any, 6)}
			for _, raw := range []string{`{"id":1,"result":{"config":{}}}`, `{"id":2,"result":{"approvalPolicy":"never","sandbox":{"type":"readOnly"},"thread":{"id":"thread-1"}}}`,
				`{"id":3,"result":` + tc.mcp + `}`, `{"id":4,"result":{"turn":{"id":"review-turn"}}}`,
				`{"method":"item/completed","params":{"threadId":"thread-1","turnId":"review-turn","item":{"id":"answer","type":"agentMessage","text":"{\"corrections\":[]}"}}}`,
				`{"method":"turn/completed","params":{"threadId":"thread-1","turn":{"id":"review-turn","status":"completed"}}}`} {
				p.messages <- elicitationParams(t, raw)
			}
			authorized := false
			req := AgentRequest{Backend: chatmodel.BackendCodex, NotesOnly: true, StageReadOnly: true, DialogueReview: !tc.notes, EphemeralNotes: tc.notes, Prompt: `{"segments":["fixture data"]}`,
				BeforeTranscript: func(context.Context) error {
					authorized = true
					if !strings.Contains(writer.String(), `"method":"mcpServerStatus/list"`) || strings.Contains(writer.String(), "fixture data") {
						t.Fatal("checked after sending or before policy")
					}
					return nil
				}}
			_, err, _ := p.runCodex(ctx, req, func(AgentEvent) error { return nil })
			wire := writer.String()
			if authorized != tc.allowed || (err == nil) != tc.allowed || strings.Contains(wire, "fixture data") != tc.allowed {
				t.Fatalf("authorization=%t, error=%v, wire=%s", authorized, err, wire)
			}
			if tc.allowed && (!strings.Contains(wire, `"ephemeral":true`) || !strings.Contains(wire, tc.required) || !strings.Contains(wire, `"tools.experimental_request_user_input.enabled":false`) || !strings.Contains(wire, `"allowProviderModelFallback":false`)) {
				t.Fatalf("native isolation or schema not applied: %s", wire)
			}
		})
	}
}

func TestMeetingDialogueReviewClaudeChecksBeforeSending(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		name := "allowed"
		if !allowed {
			name = "revoked"
		}
		t.Run(name, func(t *testing.T) {
			req := meetingNotesRequest(t, chatmodel.BackendClaude)
			req.DialogueReview = true
			denied := errors.New("permission revoked")
			req.BeforeTranscript = func(context.Context) error {
				if fixtureCount(t, req, "control_request") == 0 || fixtureCount(t, req, "user") != 0 {
					t.Fatal("not checked between policy and sending")
				}
				if !allowed {
					return denied
				}
				return nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			_, err := newTestRunner(t).Run(ctx, req, nil)
			if allowed && err != nil || !allowed && !errors.Is(err, denied) {
				t.Fatalf("authorization error: %v", err)
			}
			if (fixtureCount(t, req, "user") == 1) != allowed {
				t.Fatal("unexpected number of transcripts sent")
			}
			for _, entry := range fixtureLog(t, req) {
				if entry["method"] != "spawn" {
					continue
				}
				args := entry["args"].([]any)
				if !slices.Contains(args, any("--no-session-persistence")) {
					t.Fatal("review did not disable native history")
				}
			}
		})
	}
}
