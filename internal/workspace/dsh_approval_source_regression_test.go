package workspace

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type dshApprovalSourceRegressionRunner struct {
	workspaceDSHRunner
	work func(context.Context, agent.AgentRequest) (agent.AgentResult, error)
}

func (r *dshApprovalSourceRegressionRunner) Run(ctx context.Context, request agent.AgentRequest, _ func(agent.AgentEvent) error) (agent.AgentResult, error) {
	return r.work(ctx, request)
}

// Pair the event-dispatcher's context regression with the actual executeTurn
// callback and storage authorization, rather than recreating token/ACL rules.
func TestDSHApprovalSourceRechecksOriginalIdentity(t *testing.T) {
	for _, change := range []string{"logout", "expired-auth", "read-only", "removed-member"} {
		t.Run(change, func(t *testing.T) {
			t.Setenv("DSH_HOME", t.TempDir())
			s := testStore(t)
			chat := dshWorkspaceChat(t, s)
			runner := &dshApprovalSourceRegressionRunner{}
			app := NewApp(s, runner, "", "")
			t.Cleanup(func() { _ = app.Close() })
			cookie, csrf := loginRequest(t, app, "dsh-owner")
			original, err := s.authenticate(cookie.Value)
			if err != nil {
				t.Fatal(err)
			}
			var checked bool
			var gateErr error
			runner.work = func(ctx context.Context, request agent.AgentRequest) (agent.AgentResult, error) {
				identity, ok := ctx.Value(agentIdentityKey{}).(authIdentity)
				if !ok || identity.TokenHash != original.TokenHash || identity.User.ID != original.User.ID {
					return agent.AgentResult{}, errors.New("turn lost the originating authenticated identity")
				}
				if request.BeforeTranscript == nil {
					return agent.AgentResult{}, errors.New("DSH source guard is missing")
				}
				if err := request.BeforeTranscript(ctx); err != nil {
					return agent.AgentResult{}, err
				}
				var err error
				switch change {
				case "logout":
					err = s.logout(original.TokenHash)
					if err == nil {
						// A new valid login must not rescue this turn's original token.
						_, _, err = s.login(original.User.Username, "test-password-2026")
					}
				case "expired-auth":
					_, err = s.db.Exec(`UPDATE auth_sessions SET expires_at=0 WHERE token_hash=?`, original.TokenHash)
				case "read-only":
					_, err = s.db.Exec(`UPDATE project_member_own_access SET access='read-only' WHERE project_id=? AND user_id=?`, chat.ProjectID, original.User.ID)
				case "removed-member":
					_, err = s.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, chat.ProjectID, original.User.ID)
				}
				if err != nil {
					return agent.AgentResult{}, err
				}
				// This is the same derivation required for a resolved child approval.
				// The guard must use the original token, not a fresh login by the user.
				approvalCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				gateErr = request.BeforeTranscript(approvalCtx)
				checked = true
				if gateErr == nil {
					return agent.AgentResult{}, errors.New("revoked source passed the approval authorization check")
				}
				return agent.AgentResult{}, gateErr
			}
			request := localRequest(http.MethodPost, "/api/chats/"+chat.ID+"/messages", strings.NewReader(`{"message":"inspect children"}`))
			request.AddCookie(cookie)
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("X-CSRF-Token", csrf)
			request.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
			response := httptest.NewRecorder()
			app.ServeHTTP(response, request)
			if response.Code != http.StatusAccepted {
				t.Fatalf("message admission=%d body=%s", response.Code, response.Body.String())
			}
			app.turns.Wait()
			if !checked || gateErr == nil {
				t.Fatalf("approval source check reached=%v error=%v", checked, gateErr)
			}
			latest, ok := s.Get(chat.ID)
			if !ok || len(latest.Turns) != 1 || latest.Turns[0].Status != chatmodel.StatusFailed {
				t.Fatalf("revoked source did not fail the turn: %+v", latest.Turns)
			}
		})
	}
}
