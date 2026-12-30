package workspace

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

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
