package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func planningTestGrant(m federationCodeModeFixture) agentMCPGrant {
	m.a.agentMCP.mu.Lock()
	defer m.a.agentMCP.mu.Unlock()
	return *m.a.agentMCP.grants[tokenHash(m.config.Token)]
}

func requirePlanningDelegateDiscovery(t *testing.T, m federationCodeModeFixture, grant agentMCPGrant, want int) {
	t.Helper()
	result, err := m.a.searchCodeMode(grant, json.RawMessage(`{"query":"federation.delegate"}`))
	if err != nil || result.Total != want {
		t.Fatalf("delegate discovery total=%d want=%d err=%v", result.Total, want, err)
	}
}

func TestCodeModeNativePlanExitRestoresSameTurnDelegation(t *testing.T) {
	t.Parallel()
	runner := &fakeRunner{text: "Delegated fixture completed"}
	m := newLocalDelegationCapabilityFixture(t, runner)
	setPlanning := m.a.agentMCPPlanningCallback(m.config, m.turn)
	before := planningTestGrant(m)
	requirePlanningDelegateDiscovery(t, m, before, 1)
	setPlanning(true)
	inPlan := planningTestGrant(m)
	requirePlanningDelegateDiscovery(t, m, before, 0)
	args := map[string]string{"server": localAgentServer, "project": m.project, "agent": "codex", "message": "Fixture", "request_id": "after-plan"}
	if result := m.execute(t, "delegate", args, nil); !result.Result.IsError {
		t.Fatal("delegation was allowed during Plan Mode")
	}
	setPlanning(false)
	// 同一回合的旧发现快照也应看到实时状态；新的调用重新取得写授权。
	requirePlanningDelegateDiscovery(t, m, inPlan, 1)
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &task); err != nil || task.ID == "" {
		t.Fatalf("delegation did not start after Plan Mode: task=%+v err=%v", task, err)
	}
	m.a.turns.Wait()
	m.execute(t, "task", map[string]string{"server": localAgentServer, "task_id": task.ID}, nil).data(t)
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if len(runner.requests) != 1 {
		t.Fatalf("started %d delegated tasks, want 1", len(runner.requests))
	}
}

func TestCodeModePlanEpochRejectsOldWritesAfterExit(t *testing.T) {
	t.Parallel()
	m := newLocalDelegationCapabilityFixture(t, &fakeRunner{})
	setPlanning := m.a.agentMCPPlanningCallback(m.config, m.turn)
	old := planningTestGrant(m)
	setPlanning(true)
	setPlanning(false)
	commits := 0
	commit := func() error { commits++; return nil }
	if m.a.agentMCP.writesAllowed(old) {
		t.Fatal("old write authorization revived after exiting Plan Mode")
	}
	if err := m.a.agentMCP.commitWrite(t.Context(), old, commit); !errors.Is(err, errAgentMCPWriteRestricted) || commits != 0 {
		t.Fatalf("old write commit err=%v commits=%d", err, commits)
	}
	fresh := planningTestGrant(m)
	if err := m.a.agentMCP.commitWrite(t.Context(), fresh, commit); err != nil || commits != 1 {
		t.Fatalf("new write commit err=%v commits=%d", err, commits)
	}
	setPlanning(false)
	if err := m.a.agentMCP.commitWrite(t.Context(), fresh, commit); err != nil || commits != 2 {
		t.Fatalf("duplicate mode notification invalidated current grant: err=%v commits=%d", err, commits)
	}
	m.a.restrictAgentMCPWrites(m.config, m.turn)
	setPlanning(true)
	setPlanning(false)
	requirePlanningDelegateDiscovery(t, m, fresh, 0)
	if m.a.agentMCP.writesAllowed(planningTestGrant(m)) {
		t.Fatal("Plan exit removed the fixed read-only restriction")
	}
}

func TestCodeModeInitialPlanIsDynamicButReviewIsFixed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, prompt, mode string
		wantAfterExit      int
	}{
		{"selected plan", "Inspect fixture", "plan", 1},
		{"plan command", "/plan Inspect fixture", "ask", 1},
		{"review command", "/review main", "ask", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newLocalDelegationCapabilityFixture(t, &fakeRunner{})
			m.a.liveMu.Lock()
			turn := m.a.live[m.origin]
			turn.Prompt, turn.PermissionMode = tc.prompt, tc.mode
			m.a.live[m.origin] = turn
			m.a.liveMu.Unlock()
			config, release, err := m.a.agentMCPGrant(t.Context(), m.identity, m.origin, m.turn)
			if err != nil || config == nil {
				t.Fatalf("new grant: %v", err)
			}
			t.Cleanup(release)
			m.config = config
			grant := planningTestGrant(m)
			requirePlanningDelegateDiscovery(t, m, grant, 0)
			m.a.agentMCPPlanningCallback(config, m.turn)(false)
			requirePlanningDelegateDiscovery(t, m, grant, tc.wantAfterExit)
		})
	}
}

func TestCodeModePlanningCallbackCannotChangeReplacementGrant(t *testing.T) {
	t.Parallel()
	m := newLocalDelegationCapabilityFixture(t, &fakeRunner{})
	oldCallback := m.a.agentMCPPlanningCallback(m.config, m.turn)
	oldCallback(true)
	old := planningTestGrant(m)
	config, release, err := m.a.agentMCPGrant(t.Context(), m.identity, m.origin, m.turn)
	if err != nil || config == nil {
		t.Fatalf("replacement grant: %v", err)
	}
	t.Cleanup(release)
	m.config = config
	setPlanning := m.a.agentMCPPlanningCallback(config, m.turn)
	setPlanning(true)
	oldCallback(false)
	requirePlanningDelegateDiscovery(t, m, planningTestGrant(m), 0)
	if _, err := m.a.agentMCP.currentGrant(old); err == nil {
		t.Fatal("replaced grant remained valid")
	}
	setPlanning(false)
	requirePlanningDelegateDiscovery(t, m, planningTestGrant(m), 1)
	m.a.suspendAgentMCPForSteer(m.origin, m.turn, "pending", nil, nil)
	setPlanning(true)
	setPlanning(false)
	if m.a.agentMCP.writesAllowed(planningTestGrant(m)) {
		t.Fatal("Plan exit removed a steering restriction")
	}
	m.a.settleAgentMCPForSteer(m.origin, m.turn, "pending", false)
	if !m.a.agentMCP.writesAllowed(planningTestGrant(m)) {
		t.Fatal("rejected steering did not restore the current grant")
	}
	release()
	setPlanning(true)
	setPlanning(false)
	if m.a.agentMCP.writesAllowed(planningTestGrant(m)) {
		t.Fatal("Plan exit revived a cancelled grant")
	}
}

func TestCodeModePendingDelegationApprovalCannotReviveAfterPlanExit(t *testing.T) {
	t.Parallel()
	runner := &fakeRunner{}
	m := newLocalDelegationCapabilityFixture(t, runner)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	result := make(chan *httptest.ResponseRecorder, 1)
	done := make(chan struct{})
	args, err := json.Marshal(map[string]string{"server": localAgentServer, "project": m.project, "agent": "codex", "message": "Fixture", "request_id": "stale-plan-approval"})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		defer close(done)
		result <- testCodeModeCapability(ctx, m.a, m.config, "federation.delegate", args)
	}()
	defer func() { cancel(); <-done }()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	answered := false
	for {
		select {
		case response := <-result:
			var output federationCodeModeResponse
			if !answered || response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &output) != nil || !output.Result.IsError {
				t.Fatalf("stale approval unexpectedly completed: %d %s", response.Code, response.Body.String())
			}
			runner.mu.Lock()
			defer runner.mu.Unlock()
			if len(runner.requests) != 0 {
				t.Fatal("stale approval launched a delegated task")
			}
			return
		case <-ticker.C:
			if answered {
				continue
			}
			m.a.liveMu.Lock()
			pending := m.a.live[m.origin].PendingApproval
			m.a.liveMu.Unlock()
			if pending == nil {
				continue
			}
			setPlanning := m.a.agentMCPPlanningCallback(m.config, m.turn)
			setPlanning(true)
			setPlanning(false)
			chat, _ := m.a.store.getSession(m.origin)
			input := approvalInput{ID: pending.ID, TurnID: m.turn, Allow: true}
			if status, err := m.a.resolveChatApproval(chat, m.identity.User.ID, input); status != http.StatusConflict || err == nil {
				t.Fatalf("stale approval accepted: status=%d err=%v", status, err)
			}
			// 旧请求仍可被明确拒绝，使调用方结束；允许必须发起新的业务调用。
			input.Allow = false
			if status, err := m.a.resolveChatApproval(chat, m.identity.User.ID, input); status != http.StatusOK || err != nil {
				t.Fatalf("stale approval could not be declined: status=%d err=%v", status, err)
			}
			answered = true
		case <-ctx.Done():
			t.Fatalf("delegation approval timed out: %v", ctx.Err())
		}
	}
}
