package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestAgentDelegationWaitRechecksAfterJoiningWorkers(t *testing.T) {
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
				if err := json.Unmarshal(body, &task); err != nil || task.Status != "completed" {
					t.Fatalf("task did not finish: %s, %v", body, err)
				}
				tasks = append(tasks, task)
			}
			f.a.agentMCP.mu.Lock()
			grant := *f.a.agentMCP.grants[tokenHash(m.config.Token)]
			f.a.agentMCP.mu.Unlock()
			state := &agentDelegationWait{store: f.a.store}
			for _, task := range tasks {
				state.observe(grant, f.peer, task, true)
			}
			siblingStarted := make(chan struct{})
			var once sync.Once
			dial := f.a.federationDial
			f.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var request federationMessage
				if json.Unmarshal(body, &request) != nil || request.Agent == nil || request.Agent.Operation != "task" {
					return dial(ctx, peer, body)
				}
				if request.Agent.TaskID == tasks[1].ID {
					once.Do(func() { close(siblingStarted) })
					<-ctx.Done()
					// 第一项已通过 worker 内的最后读取，批次收齐前才撤销权限。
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
					return nil, ctx.Err()
				}
				select {
				case <-siblingStarted:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				return dial(ctx, peer, body)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			items, err := f.a.awaitAgentDelegations(ctx, state)
			if err != nil || len(items) == 0 || len(state.snapshot()) != 2 {
				t.Fatalf("lost pending verification obligation: items=%+v err=%v", items, err)
			}
			for _, item := range items {
				if item.Task.ID != "" || item.Health == nil {
					t.Fatalf("delivered revoked private result after joining workers: %+v", item)
				}
			}
		})
	}
}

func TestAgentDelegationObservationRecoversBeforeBatchCancellation(t *testing.T) {
	t.Parallel()
	state := &agentDelegationWait{}
	grant := agentMCPGrant{turn: chatmodel.NewID()}
	ref := agentTaskPeerRef{Server: localAgentServer, TaskID: chatmodel.NewID()}
	task := remoteAgentTask{ID: ref.TaskID, TurnID: chatmodel.NewID(), Status: "running"}
	state.observe(grant, ref.Server, task, true)
	for range 3 {
		state.queryHealth(ref, errors.New("temporary query failure"))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// 取消只抑制本批交付，成功查询得到的精确 observation 仍必须恢复健康状态。
	if err := state.recordTask(ref, task); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil || state.health[ref].deferred() || state.health[ref].notice == nil || state.health[ref].notice.State != "recovered" {
		t.Fatalf("verified recovery retained a deferred failure: %+v", state.health[ref])
	}
	items := state.collectDelegationResults([]agentTaskPeerRef{ref}, nil)
	if len(items) != 1 || items[0].Health.State != "recovered" || len(state.snapshot()) != 1 {
		t.Fatalf("recovery lost pending execution: %+v", items)
	}
}

func TestAgentDelegationIdempotentAdmissionClearsDurableWarning(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{text: "completed"})
	m := newFederationCodeModeFixture(t, f)
	m.direct = true
	args := map[string]any{"server": f.peer, "project": f.project, "agent": "codex", "message": "review", "request_id": chatmodel.NewID()}
	var task remoteAgentTask
	if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	f.a.agentMCP.mu.Lock()
	grant := *f.a.agentMCP.grants[tokenHash(m.config.Token)]
	f.a.agentMCP.mu.Unlock()
	state := &agentDelegationWait{store: f.a.store}
	state.observe(grant, f.peer, task, true)
	ref := agentTaskPeerRef{Server: f.peer, TaskID: task.ID}
	state.queryHealth(ref, errors.New("temporary query failure"))
	if err := json.Unmarshal(m.execute(t, "task", map[string]any{"server": f.peer, "task_id": task.ID, "wait_seconds": 25}, nil).data(t), &task); err != nil || task.Status != "completed" {
		t.Fatalf("task did not complete: %+v %v", task, err)
	}
	var recovered remoteAgentTask
	if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &recovered); err != nil || recovered.TurnID != task.TurnID || recovered.Status != "completed" {
		t.Fatalf("idempotent recovery changed execution: %+v %v", recovered, err)
	}
	state.observe(grant, f.peer, recovered, true)
	var issue, status string
	if err := f.a.store.db.QueryRow(`SELECT query_issue,last_status FROM agent_delegation_executions WHERE user_id=? AND origin_chat=? AND peer_id=? AND task_id=? AND turn_id=?`, grant.identity.User.ID, grant.chat, f.peer, task.ID, task.TurnID).Scan(&issue, &status); err != nil {
		t.Fatal(err)
	}
	if issue != "" || status != "completed" || state.health[ref].failures != 0 {
		t.Fatalf("idempotent admission left stale warning: issue=%q status=%q health=%+v", issue, status, state.health[ref])
	}
}

func TestAgentDelegationAdmissionRetryReplacesUnstartedOwner(t *testing.T) {
	t.Parallel()
	app, ref, owner, running := newDelegationJournalRegressionFixture(t)
	state := &agentDelegationWait{store: app.store}
	failed := running
	failed.TurnID, failed.Status = "", "failed"
	state.observe(owner.grant, ref.Server, failed, true)
	delivery := &agentDelegationDelivery{}
	op := remoteAgentOperation{Server: ref.Server, federationAgentPayload: federationAgentPayload{Operation: "delegate"}}
	oldReceipt := mustJSON(t, remoteAgentTaskContext(failed, 1024, 512))
	delivery.observe(state, op, oldReceipt)
	state.collectDelegationResults([]agentTaskPeerRef{ref}, map[agentTaskPeerRef]remoteAgentTask{ref: failed})
	if len(state.snapshot()) != 0 {
		t.Fatal("failed admission was not delivered")
	}
	state.queryHealth(ref, errors.New("unstarted admission"))
	state.observe(owner.grant, ref.Server, running, true)
	delivery.delivered(oldReceipt)
	if len(state.snapshot()) != 1 || state.owned[ref].terminal || state.owned[ref].turn != running.TurnID || state.owned[ref].status != "running" || state.health[ref].failures != 0 {
		t.Fatalf("real retry escaped waiting or cleanup: owner=%+v health=%+v", state.owned[ref], state.health[ref])
	}
	replacement := running
	replacement.TurnID = chatmodel.NewID()
	state.observe(owner.grant, ref.Server, replacement, true)
	if state.owned[ref].turn != running.TurnID {
		t.Fatal("admitted retry adopted a replacement execution")
	}
}
