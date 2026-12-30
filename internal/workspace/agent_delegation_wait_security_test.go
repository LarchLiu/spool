package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestAgentDelegationWaitJoinsParallelChildren(t *testing.T) {
	t.Parallel()
	f := newDelegationWaitFixture(t, chatmodel.BackendCodex, false)
	f.runner.children = 2
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.start(t, ctx)
	for range 2 {
		waitDelegationSignal(t, f.runner.childStarted)
	}
	waitDelegationSignal(t, f.runner.parentReturned)
	close(f.runner.childRelease)
	seen := map[string]bool{}
	for len(seen) < len(f.runner.tasks) {
		next := waitDelegationSignal(t, f.runner.continued)
		for _, task := range f.runner.tasks {
			if strings.Contains(next.Prompt, task.ID) {
				if seen[task.ID] {
					t.Fatalf("parallel result repeated: %s", next.Prompt)
				}
				seen[task.ID] = true
			}
		}
	}
	if err := waitDelegationSignal(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestAgentDelegationWaitRechecksLogin(t *testing.T) {
	t.Parallel()
	f := newDelegationWaitFixture(t, chatmodel.BackendCodex, false)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.start(t, ctx)
	waitDelegationSignal(t, f.runner.childStarted)
	waitDelegationSignal(t, f.runner.parentReturned)
	if _, err := f.a.store.db.Exec(`DELETE FROM auth_sessions WHERE token_hash=?`, f.identity.TokenHash); err != nil {
		t.Fatal(err)
	}
	if err := waitDelegationSignal(t, done); err == nil {
		t.Fatal("revoked login kept waiting with captured authority")
	}
	close(f.runner.childRelease)
	select {
	case next := <-f.runner.continued:
		t.Fatalf("parent resumed after login revocation: %+v", next)
	default:
	}
}

func TestAgentDelegationWaitConfirmedTerminalNeedsNoRenewedGrant(t *testing.T) {
	t.Parallel()
	f := newDelegationWaitFixture(t, chatmodel.BackendCodex, false)
	f.runner.continuationGate = make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.start(t, ctx)
	child := waitDelegationSignal(t, f.runner.childStarted)
	waitDelegationSignal(t, f.runner.parentReturned)
	close(f.runner.childRelease)
	waitDelegationSignal(t, f.runner.continued)
	if f.a.turnRunning(child.ChatID) {
		t.Fatal("continuation started before the child terminal callback")
	}
	// 终态已经通过生产查询交付；注销后不能为了清理已结束的任务延长旧授权。
	if _, err := f.a.store.db.Exec(`DELETE FROM auth_sessions WHERE token_hash=?`, f.identity.TokenHash); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := waitDelegationSignal(t, done); !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "cleanup is unconfirmed") {
		t.Fatalf("confirmed terminal task required renewed cleanup authority: %v", err)
	}
}

func TestAgentDelegationWaitRechecksCompletedTargetsBeforeDelivery(t *testing.T) {
	t.Parallel()
	for _, revoke := range []string{"target access", "remote route"} {
		t.Run(revoke, func(t *testing.T) {
			f := remoteFixtureForTest(t, &fakeRunner{text: "private completed result"})
			m := newFederationCodeModeFixture(t, f)
			m.direct = true
			var tasks []remoteAgentTask
			for range 2 {
				body := m.execute(t, "delegate", map[string]any{"server": f.peer, "project": f.project, "agent": "codex", "message": "review", "request_id": chatmodel.NewID()}, allowFederationCodeMode).data(t)
				var task remoteAgentTask
				if err := json.Unmarshal(body, &task); err != nil {
					t.Fatal(err)
				}
				body = m.execute(t, "task", map[string]any{"server": f.peer, "task_id": task.ID, "wait_seconds": 25}, nil).data(t)
				if err := json.Unmarshal(body, &task); err != nil || delegationTaskPending(task.Status) {
					t.Fatalf("task did not finish: %s, %v", body, err)
				}
				tasks = append(tasks, task)
			}
			tasks[1].Status = "awaiting_approval"
			setTask := func(task remoteAgentTask) {
				t.Helper()
				body, _ := json.Marshal(task)
				if _, err := f.b.store.db.Exec(`UPDATE federation_agent_tasks SET state=?,body=? WHERE id=?`, task.Status, string(body), task.ID); err != nil {
					t.Error(err)
				}
			}
			setTask(tasks[1])
			f.a.agentMCP.mu.Lock()
			grant := *f.a.agentMCP.grants[tokenHash(m.config.Token)]
			f.a.agentMCP.mu.Unlock()
			state := &agentDelegationWait{pending: map[agentTaskPeerRef]agentMCPGrant{
				{Server: f.peer, TaskID: tasks[0].ID}: grant,
				{Server: f.peer, TaskID: tasks[1].ID}: grant,
			}}
			firstRead := make(chan struct{})
			var firstOnce sync.Once
			dial := f.a.federationDial
			f.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var request federationMessage
				if json.Unmarshal(body, &request) != nil || request.Agent == nil || request.Agent.Operation != "task" {
					return dial(ctx, peer, body)
				}
				if request.Agent.TaskID == tasks[0].ID {
					answer, err := dial(ctx, peer, body)
					firstOnce.Do(func() {
						// 首项结果即交付：在初读之后、交付前复核之前撤权。
						if revoke == "target access" {
							if _, err := f.b.store.db.Exec(`DELETE FROM project_members WHERE project_id=?`, f.project); err != nil {
								t.Error(err)
							}
						} else {
							peer.Transport, peer.Address = "", ""
							if err := f.a.store.UpdateFederationPeer(peer); err != nil {
								t.Error(err)
							}
						}
						close(firstRead)
					})
					return answer, err
				}
				select {
				case <-firstRead:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				return dial(ctx, peer, body)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			seen := false
			for !seen {
				items, err := f.a.awaitAgentDelegations(ctx, state)
				if err != nil || len(items) == 0 || len(state.snapshot()) != 2 {
					t.Fatalf("unverified results lost their pending obligation: items=%+v err=%v", items, err)
				}
				for _, item := range items {
					if item.Task.ID != "" || item.Health == nil {
						t.Fatalf("revoked cached result was delivered: %+v", item)
					}
					seen = seen || item.Health.TaskID == tasks[0].ID
				}
			}
		})
	}
}

func TestAgentDelegationWaitFailureDoesNotLeakAcrossTurns(t *testing.T) {
	t.Parallel()
	f := newDelegationWaitFixture(t, chatmodel.BackendCodex, false)
	ctx, cancel := context.WithCancel(t.Context())
	done := f.start(t, ctx)
	waitDelegationSignal(t, f.runner.childStarted)
	waitDelegationSignal(t, f.runner.parentReturned)
	cancel()
	waitDelegationSignal(t, done)
	close(f.runner.childRelease)
	nextContext, nextCancel := context.WithTimeout(context.WithValue(t.Context(), agentIdentityKey{}, f.identity), 3*time.Second)
	defer nextCancel()
	if _, err := f.a.runTurn(nextContext, f.chat.ID, "new unrelated turn", nil); err != nil {
		t.Fatal(err)
	}
	request := waitDelegationSignal(t, f.runner.continued)
	if request.Prompt != "new unrelated turn" {
		t.Fatalf("old delegation leaked into new turn: %s", request.Prompt)
	}
	select {
	case extra := <-f.runner.continued:
		t.Fatalf("finished child activated a new turn: %+v", extra)
	default:
	}
}
