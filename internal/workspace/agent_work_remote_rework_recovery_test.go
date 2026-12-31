package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestRemoteWorkReworkRecoveryWithoutCreatePermission(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"read_only", "read_revoked", "missing"} {
		t.Run(scenario, func(t *testing.T) {
			m, _, rejection := rejectedRemoteReworkFixture(t)
			in := reworkArgs(rejection)
			dial := m.a.federationDial
			m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var wire federationMessage
				if err := json.Unmarshal(body, &wire); err != nil {
					t.Fatal(err)
				}
				if wire.Agent != nil && wire.Agent.WorkRework != nil {
					if scenario != "missing" {
						if _, err := dial(ctx, peer, body); err != nil {
							return nil, err
						}
					}
					return nil, errors.New("Lost remote rework receipt")
				}
				return dial(ctx, peer, body)
			}
			if !m.executeCapability(t, "work.delegate_rework", in, allowFederationCodeMode).Result.IsError {
				t.Fatal("未留下回执未知的返修分享")
			}
			var original remoteAgentTask
			if scenario != "missing" {
				worker := remoteReworkWorker(t, m)
				var body string
				if err := m.b.store.db.QueryRow(`SELECT body FROM federation_agent_tasks WHERE request_id=?`, in.RequestID).Scan(&body); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal([]byte(body), &original); err != nil || original.TurnID != worker.TurnID || original.Conversation != worker.ChatID {
					t.Fatal("缺少真实返修执行", original, err)
				}
			}
			var user string
			if err := m.b.store.db.QueryRow(`SELECT user_id FROM federation_users WHERE subject=?`, m.identity.User.ID).Scan(&user); err != nil {
				t.Fatal(err)
			}
			if _, err := m.b.store.db.Exec(`INSERT INTO project_member_own_access VALUES(?,?,'read-only') ON CONFLICT(project_id,user_id) DO UPDATE SET access='read-only'`, m.project, user); err != nil {
				t.Fatal(err)
			}
			if m.b.store.CanCreateChat(user, m.project) || !m.b.store.CanAccessProject(user, m.project) || scenario != "missing" && !m.b.store.CanAccessChat(user, original.Conversation) {
				t.Fatal("目标夹具未保留读取权并撤销创建权")
			}
			var before int
			if err := m.b.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_tasks`).Scan(&before); err != nil {
				t.Fatal(err)
			}
			recoveries := 0
			m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var wire federationMessage
				if err := json.Unmarshal(body, &wire); err != nil {
					t.Fatal(err)
				}
				if wire.Agent != nil && wire.Agent.WorkRework != nil {
					if !isFederationRecovery(wire.Agent.Operation) || wire.Agent.RequestID != in.RequestID {
						t.Fatal("恢复重新派发或改变了请求身份", wire.Agent.Operation)
					}
					recoveries++
					if scenario == "read_revoked" {
						// 在原候选预检之后撤权，确保恢复旧任务本身仍检查当前读取权。
						if _, err := m.b.store.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, m.project, user); err != nil {
							t.Fatal(err)
						}
					}
				}
				return dial(ctx, peer, body)
			}
			out := m.executeCapability(t, "work.delegate_rework", in, nil)
			if scenario == "read_only" {
				var recovered remoteAgentMCPTask
				if err := json.Unmarshal(out.data(t), &recovered); err != nil || recovered.ID != original.ID || recovered.TurnID != original.TurnID || recovered.Conversation != original.Conversation {
					t.Fatal("未恢复精确已有返修执行", recovered, err)
				}
			} else {
				want := errRemoteTaskAccess.Error()
				if scenario == "missing" {
					want = errRemoteAgentPriorNotFound.Error()
				}
				if !out.Result.IsError || !strings.Contains(out.Result.Content[0].Text, want) {
					t.Fatal("恢复未按当前读取权或旧任务存在性拒绝", out.Result.Content)
				}
			}
			var after int
			if err := m.b.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_tasks`).Scan(&after); err != nil || after != before || recoveries != 1 {
				t.Fatal("恢复新增任务或未走精确恢复路径", before, after, recoveries, err)
			}
			select {
			case <-m.b.runner.(*agentTaskMessageTestRunner).started:
				t.Fatal("恢复启动了新的 Worker")
			default:
			}
		})
	}
}
