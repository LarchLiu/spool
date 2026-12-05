package workspace

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestCodeModeFederationMemberCanSubmitAssignedTaskReport(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "assigned-member")
	project := testProject(t, s, owner)
	if _, err := s.db.Exec(`INSERT INTO federation_users VALUES(?,?,?)`, "fixture-peer", "fixture-remote-owner", owner.ID); err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &federatedTaskReportRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	task, run, bind := prepareRunningProjectTask(t, a, owner, project)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := (projectTaskHost{a}).Execute(ctx, task, run, bind); err != nil {
		t.Fatal(err)
	}
	runs, err := a.taskStore().Runs(owner.ID, project.ID, task.ID)
	if err != nil || len(runs) != 1 || runs[0].Report == nil || runs[0].Report.Summary != "Report from assigned member" {
		t.Fatalf("assigned Task Run did not retain its report: %+v, %v", runs, err)
	}
}

type federatedTaskReportRunner struct{ fakeRunner }

func (*federatedTaskReportRunner) Run(ctx context.Context, request agent.AgentRequest, _ func(agent.AgentEvent) error) (agent.AgentResult, error) {
	var accepted bool
	if err := callProjectTaskCodeMode(ctx, request, "execute", map[string]string{"code": `return (await api.call("task_run.report", {report_id:"assigned-report", summary:"Report from assigned member"})).accepted;`}, &accepted); err != nil || !accepted {
		return agent.AgentResult{}, fmt.Errorf("could not submit assigned Run report: %v", err)
	}
	return agent.AgentResult{Text: "Report ready"}, nil
}

func TestCodeModeCommitRequiresCurrentWriteGrant(t *testing.T) {
	f := remoteFixtureForTest(t, &fakeRunner{})
	m := newFederationCodeModeFixture(t, f)
	runtime := &f.a.agentMCP
	runtime.mu.Lock()
	grant := *runtime.grants[tokenHash(m.config.Token)]
	runtime.mu.Unlock()
	commits := 0
	commit := func() error { commits++; return nil }
	if err := runtime.commitWrite(t.Context(), grant, commit); err != nil || commits != 1 {
		t.Fatalf("valid commit = %v (commits %d)", err, commits)
	}
	f.a.suspendAgentMCPForSteer(f.origin, m.turn, "pending", nil, nil)
	if err := runtime.commitWrite(t.Context(), grant, commit); !errors.Is(err, errAgentMCPWriteRestricted) || commits != 1 {
		t.Fatalf("commit during steering = %v (commits %d)", err, commits)
	}
	f.a.settleAgentMCPForSteer(f.origin, m.turn, "pending", false)
	f.a.restrictAgentMCPWrites(m.config, m.turn)
	if err := runtime.commitWrite(t.Context(), grant, commit); !errors.Is(err, errAgentMCPWriteRestricted) || commits != 1 {
		t.Fatalf("commit after plan transition = %v (commits %d)", err, commits)
	}
}

func TestCodeModeNewGrantInheritsPendingSteering(t *testing.T) {
	f := remoteFixtureForTest(t, &fakeRunner{})
	turn, err := f.a.store.beginTurnBy(f.origin, "Original message", chatmodel.BackendCodex, "ask", nil, f.identity.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.a.liveMu.Lock()
	f.a.live[f.origin] = turn
	f.a.steering = map[string]*turnSteering{f.origin: {
		turn: turn.ID, pending: []*steeringMessage{{id: "pending", entry: &queuedMessage{}}},
	}}
	f.a.liveMu.Unlock()
	config, release, err := f.a.agentMCPGrant(t.Context(), f.identity, f.origin, turn.ID)
	if err != nil || config == nil {
		t.Fatalf("failed to create turn grant: %v", err)
	}
	defer release()
	m := federationCodeModeFixture{remoteFixture: f}
	if got := m.rpc(t.Context(), config.Token, "tools/list", nil).Code; got != http.StatusUnauthorized {
		t.Fatalf("grant ignored previously registered steering: %d", got)
	}
	f.a.settleAgentMCPForSteer(f.origin, turn.ID, "pending", false)
	if got := m.rpc(t.Context(), config.Token, "tools/list", nil).Code; got != http.StatusOK {
		t.Fatalf("grant did not recover after pending steering failed: %d", got)
	}
}

func TestCodeModeClaudeRejectedSteeringRestoresGrant(t *testing.T) {
	f := newQueueFixture(t, chatmodel.BackendClaude)
	f.run(t, "steer-wait steer-cancelled steer-ack-gate steer-finish-gate")
	identity, err := f.store.authenticate(f.cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := f.store.login(identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	runtime := &f.app.agentMCP
	runtime.mu.Lock()
	grant := runtime.chats[agentMCPGrantKey(identity, f.chat.ID)]
	var token string
	if grant != nil {
		token = grant.token
	}
	runtime.mu.Unlock()
	if token == "" {
		t.Fatal("missing original turn grant")
	}
	entry := &queuedMessage{id: chatmodel.NewID(), input: messageInput{Message: "another input", userID: other.User.ID, agentIdentity: &other}}
	if err := f.app.steerTurn(t.Context(), f.chat, entry, &other); err != nil {
		t.Fatal(err)
	}
	m := federationCodeModeFixture{remoteFixture: remoteFixture{a: f.app}}
	if got := m.rpc(t.Context(), token, "tools/list", nil).Code; got != http.StatusUnauthorized {
		t.Fatalf("grant not suspended while awaiting Claude: %d", got)
	}
	f.releaseSteer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for m.rpc(ctx, token, "tools/list", nil).Code != http.StatusOK {
		select {
		case <-ctx.Done():
			t.Fatal("Claude rejected the steer, but the original grant was not restored")
		case <-ticker.C:
		}
	}
	if err := os.WriteFile(filepath.Join(f.request.WorkingDirectory, "fixture-steer-finish"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	f.settled(t, 2)
}
