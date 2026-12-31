package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestRemoteAttentionCompletionWithoutPendingWait(t *testing.T) {
	for _, scenario := range []string{"unused", "nonblocking", "ack", "returned"} {
		t.Run(scenario, func(t *testing.T) {
			m, worker, request, runner := startAttentionExecution(t, true)
			grant := delegationTestGrant(worker, request.MCP)
			if scenario != "unused" {
				ask := agentAttentionAsk{RequestID: chatmodel.NewID(), Question: "Which path?", Recipient: attentionUser, Wait: scenario != "nonblocking"}
				v, err := worker.callCodeModeCapability(t.Context(), grant, "attention.ask", mustJSON(t, ask))
				if err != nil {
					t.Fatal(err)
				}
				target := agentAttentionTarget{ID: v.(agentAttention).ID, TaskID: grant.messageTask.task, TurnID: grant.turn}
				if !ask.Wait {
					// 同一请求改成 wait=true 被明确拒绝，不能留下假等待。
					ask.Wait = true
					if _, err := worker.callCodeModeCapability(t.Context(), grant, "attention.ask", mustJSON(t, ask)); err == nil {
						t.Fatal("conflicting request was accepted")
					}
				} else {
					if _, err := m.a.respondAgentAttention(t.Context(), m.identity, m.origin, nil, agentAttentionRespond{Server: m.peer, agentAttentionTarget: target, Text: "First path"}); err != nil {
						t.Fatal(err)
					}
					codeModeResultData(t, testCodeModeCapability(t.Context(), worker, request.MCP, "attention.wait", mustJSON(t, target)))
					codeModeResultData(t, testCodeModeCapability(t.Context(), worker, request.MCP, "attention.ack", mustJSON(t, agentAttentionAckInput{agentAttentionTarget: target, AnswerRevision: 1, Return: scenario == "returned"})))
					codeModeResultData(t, testCodeModeCapability(t.Context(), worker, request.MCP, "attention.ask", mustJSON(t, ask)))
				}
			}
			dial := worker.federationDial
			var attempts atomic.Int32
			worker.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var msg federationMessage
				if json.Unmarshal(body, &msg) == nil && msg.Agent != nil && msg.Agent.Attention != nil {
					attempts.Add(1)
					return nil, errors.New("parent offline")
				}
				return dial(ctx, peer, body)
			}
			runner.advance <- struct{}{}
			waitAttentionExecutions(t, worker)
			var result remoteAgentMCPTask
			if err := json.Unmarshal(m.execute(t, "task", map[string]any{"server": m.peer, "task_id": grant.messageTask.task}, nil).data(t), &result); err != nil || attempts.Load() != 0 || result.Status != "completed" || result.Text != "Result independent of messages" {
				t.Fatalf("successful task depended on parent availability: %+v calls=%d %v", result, attempts.Load(), err)
			}
		})
	}
}

func TestRemoteAttentionLostAskReceiptRecoversExactWait(t *testing.T) {
	m, worker, request, runner := startAttentionExecution(t, true)
	grant := delegationTestGrant(worker, request.MCP)
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), agentTaskMessagesKey{}, *grant.messageTask), 5*time.Second)
	defer cancel()
	dial := worker.federationDial
	worker.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		_, err := dial(ctx, peer, body)
		if err == nil {
			err = errors.New("lost ask receipt after commit")
		}
		return nil, err
	}
	ask := agentAttentionAsk{RequestID: chatmodel.NewID(), Question: "Recover this decision?", Recipient: attentionUser, Wait: true}
	if _, err := worker.callCodeModeCapability(ctx, grant, "attention.ask", mustJSON(t, ask)); err == nil {
		t.Fatal("expected lost receipt")
	}
	worker.federationDial = dial
	target := agentAttentionTarget{TaskID: grant.messageTask.task, TurnID: grant.turn}
	if err := m.a.store.db.QueryRow(`SELECT id FROM agent_attentions WHERE request_id=?`, ask.RequestID).Scan(&target.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.a.respondAgentAttention(ctx, m.identity, m.origin, nil, agentAttentionRespond{Server: m.peer, agentAttentionTarget: target, Text: "First path"}); err != nil {
		t.Fatal(err)
	}
	item, err := worker.awaitWorkerAttention(ctx, grant.chat, grant.turn)
	if err != nil || item == nil || item.ID != target.ID || item.Answer == nil || item.Answer.ReadAt != 0 {
		t.Fatalf("lost ask did not recover the waiting answer: %+v %v", item, err)
	}
	clear, err := worker.beginAttentionResume(grant.chat, grant.turn, item)
	if err != nil {
		t.Fatal(err)
	}
	defer clear()
	codeModeResultData(t, testCodeModeCapability(ctx, worker, request.MCP, "attention.ack", mustJSON(t, agentAttentionAckInput{agentAttentionTarget: target, AnswerRevision: 1})))
	clear()
	worker.federationDial = func(context.Context, FederationPeer, []byte) ([]byte, error) {
		return nil, errors.New("parent offline after ack")
	}
	if err := worker.markAttentionResume(ctx, grant.chat, grant.turn, *item); err != nil {
		t.Fatal(err)
	}
	if next, err := worker.awaitWorkerAttention(ctx, grant.chat, grant.turn); err != nil || next != nil {
		t.Fatalf("acknowledged wait was not cleared: %+v %v", next, err)
	}
	if stored := storedAttention(t, m.a, item.ID); stored.State != attentionAcked || stored.SystemResumes != 1 || stored.Answer.ReadAt == 0 {
		t.Fatalf("wrong recovery receipts: %+v", stored)
	}
	runner.advance <- struct{}{}
	waitAttentionExecutions(t, worker)
}

func TestRemoteAttentionWaitRechecksBothHosts(t *testing.T) {
	for _, action := range []string{"source login", "source expiry", "source generation", "target generation", "target project", "parent grant", "source close", "target close"} {
		t.Run(action, func(t *testing.T) {
			runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
			f := remoteFixtureForTest(t, runner)
			m := newFederationCodeModeFixture(t, f)
			m.direct = true
			m.execute(t, "delegate", map[string]any{"server": f.peer, "project": f.project, "agent": "codex", "message": "Wait within the original authority", "request_id": chatmodel.NewID()}, allowFederationCodeMode).data(t)
			request := waitDelegationSignal(t, runner.started)
			grant := delegationTestGrant(f.b, request.MCP)
			value, err := f.b.callCodeModeCapability(t.Context(), grant, "attention.ask", mustJSON(t, agentAttentionAsk{RequestID: chatmodel.NewID(), Question: "Which existing result should remain?", Recipient: attentionUser, Wait: true}))
			if err != nil {
				t.Fatal(err)
			}
			item := value.(agentAttention)
			dial := f.b.federationDial
			waiting := make(chan struct{}, 1)
			f.b.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var message federationMessage
				if json.Unmarshal(body, &message) == nil && message.Agent != nil && message.Agent.Operation == federationAttentionOperation && message.Agent.Wait > 0 {
					select {
					case waiting <- struct{}{}:
					default:
					}
				}
				return dial(ctx, peer, body)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := f.b.awaitRemoteWorkerAttention(ctx, grant); done <- err }()
			waitDelegationSignal(t, waiting)
			switch action {
			case "source login":
				f.a.store.logout(f.identity.TokenHash)
			case "source expiry":
				_, err = f.a.store.db.Exec(`UPDATE auth_sessions SET expires_at=0 WHERE token_hash=?`, f.identity.TokenHash)
			case "source generation":
				_, err = f.a.store.db.Exec(`UPDATE federation_peers SET generation=? WHERE id=?`, chatmodel.NewID(), f.peer)
			case "target generation":
				_, err = f.b.store.db.Exec(`UPDATE federation_peers SET generation=? WHERE id=?`, chatmodel.NewID(), grant.messageTask.peer)
			case "target project":
				_, err = f.b.store.db.Exec(`UPDATE projects SET archived=1 WHERE id=?`, f.project)
			case "parent grant":
				m.release()
			case "source close":
				err = f.a.Close()
			case "target close":
				err = f.b.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := waitDelegationSignal(t, done); err == nil {
				t.Fatal("wait survived authorization or host loss")
			}
			if _, err := f.a.respondAgentAttention(t.Context(), f.identity, f.origin, nil, agentAttentionRespond{Server: f.peer, agentAttentionTarget: agentAttentionTarget{ID: item.ID, TaskID: item.TaskID, TurnID: item.TurnID}, Text: "late answer"}); err == nil {
				t.Fatal("invalid execution accepted a late answer")
			}
			if storedAttention(t, f.a, item.ID).Answer != nil {
				t.Fatal("revocation forged delivery")
			}
			runner.advance <- struct{}{}
			waitAttentionExecutions(t, f.b)
			if action == "source close" || action == "target close" {
				// 新 App 只能读旧事实；没有任何可重建的父/Worker grant。
				restarted := NewApp(f.a.store, &fakeRunner{}, "", "")
				t.Cleanup(func() { _ = restarted.Close() })
				if _, err := restarted.respondAgentAttention(t.Context(), f.identity, f.origin, nil, agentAttentionRespond{Server: f.peer, agentAttentionTarget: agentAttentionTarget{ID: item.ID, TaskID: item.TaskID, TurnID: item.TurnID}, Text: "answer after restart"}); err == nil {
					t.Fatal("restart reconstructed a waiting bridge")
				}
			}
		})
	}
}
