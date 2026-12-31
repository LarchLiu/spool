package workspace

import (
	"encoding/json"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestWorkDelegationFrozenDynamicConfiguration(t *testing.T) {
	t.Parallel()
	for _, backend := range []chatmodel.Backend{chatmodel.BackendDSH, chatmodel.BackendAntigravity} {
		t.Run(string(backend), func(t *testing.T) {
			var runner agent.AgentRunner
			if backend == chatmodel.BackendDSH {
				runner = &federationDSHTestRunner{nativeDefault: "read"}
			} else {
				runner = &federationACPRunner{}
			}
			m := newLocalDelegationCapabilityFixture(t, runner)
			if backend == chatmodel.BackendDSH {
				enableFederationDSH(t, m.a)
				m.a.settings.DSHMCPBridgeEnabled = true
				if err := m.a.store.saveProjectPermissionMode(m.project, backend, "read"); err != nil {
					t.Fatal(err)
				}
			} else {
				enableFederationACP(t, m.a.store)
				seedACPDelegationCatalog(t, m.a.store, m.identity.User.ID, m.project)
			}
			var spec agentWorkSpec
			json.Unmarshal(callWorkTest(t, m, m.config, "save_spec", map[string]any{"goal": "Review", "scope": "Source", "acceptance": "Explain result", "input_excerpt": "Review the remote project"}).data(t), &spec)
			var item agentWorkItem
			json.Unmarshal(callWorkTest(t, m, m.config, "save_item", map[string]any{"work_id": spec.WorkID, "spec_revision": spec.Revision, "agent": backend, "required": true, "deliverable": "Inspect"}).data(t), &item)
			settings := map[string]any{"model": "alpha", "reasoning_effort": "alpha-high"}
			if backend == chatmodel.BackendAntigravity {
				settings = map[string]any{"model": "acp-model-a", "thought_level": "high", "speed": false}
			}
			args := func() map[string]any {
				return map[string]any{"server": "local", "project": m.project, "agent": backend, "message": "Inspect", "work": item.agentWorkAssignmentRef, "request_id": chatmodel.NewID(), "config_options": settings}
			}
			var id string
			var first remoteAgentMCPTask
			json.Unmarshal(m.executeDecision(t, "federation.delegate", args(), func(request chatmodel.ApprovalRequest) chatmodel.ApprovalResponse {
				if len(request.Decisions) != 3 || request.Decisions[2].ID != allowWorkTurn {
					t.Fatalf("没有明确冻结配置的授权选项: %+v", request)
				}
				id = request.ID
				return chatmodel.ApprovalResponse{Decision: allowWorkTurn}
			}).data(t), &first)
			m.execute(t, "task", map[string]any{"server": "local", "task_id": first.ID, "wait_seconds": 3}, nil).data(t)
			var second remoteAgentMCPTask
			json.Unmarshal(m.execute(t, "delegate", args(), nil).data(t), &second)
			if second.ID == first.ID || second.TurnID == first.TurnID {
				t.Fatal("授权复用没有创建独立的新执行")
			}
			m.execute(t, "task", map[string]any{"server": "local", "task_id": second.ID, "wait_seconds": 3}, nil).data(t)
			page, err := m.a.agentWorkHuman(t.Context(), m.identity, agentWorkHumanRequest{OriginChat: m.origin, Operation: "delegations"})
			if err != nil {
				t.Fatal(err)
			}
			p := page.(workDelegationPage)
			if len(p.Items) != 1 || p.Items[0].ID != id || !p.Items[0].Active || p.Items[0].Uses != 2 || len(p.Items[0].Configuration) != 64 {
				t.Fatalf("动态授权历史不完整: %+v", p)
			}
			changed := args()
			if backend == chatmodel.BackendDSH {
				changed["config_options"] = map[string]any{"model": "beta", "reasoning_effort": "beta-high"}
			} else {
				changed["config_options"] = map[string]any{"model": "acp-model-b", "thought_level": "high", "speed": false}
			}
			if !m.execute(t, "delegate", changed, func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
				t.Fatal("新配置绕过确认")
			}
			if _, err = m.a.agentWorkHuman(t.Context(), m.identity, agentWorkHumanRequest{OriginChat: m.origin, Operation: "revoke_delegation", ApprovalID: id}); err != nil {
				t.Fatal(err)
			}
			if !m.execute(t, "delegate", args(), func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
				t.Fatal("撤销后仍复用动态授权")
			}
		})
	}
}
