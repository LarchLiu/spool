package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func remoteWorkGrantFixture(t *testing.T, backend chatmodel.Backend, checks ...agentWorkCheckRequirement) (federationCodeModeFixture, agentWorkItem, map[string]any) {
	t.Helper()
	var runner agent.AgentRunner = &fakeRunner{}
	if backend == chatmodel.BackendDSH {
		runner = &federationDSHTestRunner{nativeDefault: "read"}
	}
	if backend == chatmodel.BackendAntigravity {
		runner = &federationACPRunner{}
	}
	m, _, _ := remoteWorkSetup(t, runner)
	settings := map[string]any{}
	switch backend {
	case chatmodel.BackendClaude:
		if err := m.b.store.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true}); err != nil {
			t.Fatal(err)
		}
	case chatmodel.BackendDSH:
		enableFederationDSH(t, m.b)
		m.b.settings.DSHMCPBridgeEnabled = true
		if err := m.b.store.saveProjectPermissionMode(m.project, backend, "read"); err != nil {
			t.Fatal(err)
		}
		settings = map[string]any{"model": "alpha", "reasoning_effort": "alpha-high"}
	case chatmodel.BackendAntigravity:
		enableFederationACP(t, m.b.store)
		var user string
		if err := m.b.store.db.QueryRow(`SELECT user_id FROM federation_users LIMIT 1`).Scan(&user); err != nil {
			t.Fatal(err)
		}
		seedACPDelegationCatalog(t, m.b.store, user, m.project)
		settings = map[string]any{"model": "acp-model-a", "thought_level": "high", "speed": false}
	}
	var spec agentWorkSpec
	input := map[string]any{"goal": "Review", "scope": "Source", "acceptance": "Explain result", "input_excerpt": "Review the remote project"}
	if len(checks) != 0 {
		input["required_checks"] = checks
	}
	json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_spec", input).data(t), &spec)
	var item agentWorkItem
	json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_item", map[string]any{"work_id": spec.WorkID, "spec_revision": spec.Revision, "server": m.peer, "project_id": m.project, "agent": backend, "required": true, "deliverable": "Inspect"}).data(t), &item)
	return m, item, settings
}

func remoteGrantArgs(m federationCodeModeFixture, item agentWorkItem, settings map[string]any) map[string]any {
	args := map[string]any{"server": m.peer, "project": item.Project, "agent": item.Backend, "message": "Inspect the exact shared work", "context": "Approved reference", "work": item.agentWorkAssignmentRef, "request_id": chatmodel.NewID()}
	if len(settings) != 0 {
		args["config_options"] = settings
	}
	return args
}

func TestRemoteWorkDelegationReworkAndVerifiedAcceptance(t *testing.T) {
	t.Parallel()
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude, chatmodel.BackendDSH, chatmodel.BackendAntigravity} {
		t.Run(string(backend), func(t *testing.T) {
			check := agentWorkCheckRequirement{ID: "objects", Description: "Check the exact immutable candidate", Sources: []string{"host_verified"}, Verifier: workGitTreeVerifier}
			m, item, settings := remoteWorkGrantFixture(t, backend, check)
			project, err := m.b.store.Project(item.Project)
			if err != nil {
				t.Fatal(err)
			}
			sessionFileGit(t, project.Path, "init", "-b", "rework")
			writeSessionFile(t, project.Path, "artifact.txt", "original")
			sessionFileGit(t, project.Path, "add", ".")
			sessionFileGit(t, project.Path, "commit", "-m", "original")
			originalCommit := sessionFileGit(t, project.Path, "rev-parse", "HEAD")
			args := remoteGrantArgs(m, item, settings)
			var first remoteAgentMCPTask
			json.Unmarshal(m.executeDecision(t, "federation.delegate", args, func(chatmodel.ApprovalRequest) chatmodel.ApprovalResponse {
				return chatmodel.ApprovalResponse{Decision: allowWorkTurn}
			}).data(t), &first)
			m.execute(t, "task", map[string]any{"server": m.peer, "task_id": first.ID, "wait_seconds": 3}, nil).data(t)
			original := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: agentWorkExecutionRef{Server: m.peer, TaskID: first.ID, TurnID: first.TurnID}, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: originalCommit})
			submission := submitCandidateForTest(t, m, original, readyCandidateReport(t, m, original), chatmodel.NewID())
			parentCandidateReport(t, m, original.Request.Execution, agentWorkReportContent{Status: "failed", Reason: "Correction required"})
			review := reviewWorkHostForTest(t, m, submission.ID)
			var rejection agentWorkAcceptance
			json.Unmarshal(m.executeCapability(t, "work.decide_candidate", agentWorkDecisionInput{submission.ID, chatmodel.NewID(), review.Version, "reject", "Correct the artifact"}, nil).data(t), &rejection)
			rework := reworkArgs(rejection)
			rework.Message, rework.Context = args["message"].(string), args["context"].(string)
			encoded, _ := json.Marshal(settings)
			json.Unmarshal(encoded, &rework.ConfigOptions)
			// 即使执行者、Message 和 Context 完全相同，新增拒绝依据也不能借普通授权外发。
			if !m.executeCapability(t, "work.delegate_rework", rework, func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
				t.Fatal("新增返修依据沿用普通授权")
			}
			writeSessionFile(t, project.Path, "artifact.txt", "corrected")
			sessionFileGit(t, project.Path, "add", ".")
			sessionFileGit(t, project.Path, "commit", "-m", "correction")
			commit := sessionFileGit(t, project.Path, "rev-parse", "HEAD")
			m.direct = false
			var next remoteAgentMCPTask
			json.Unmarshal(m.executeDecision(t, "work.delegate_rework", rework, func(request chatmodel.ApprovalRequest) chatmodel.ApprovalResponse {
				if len(request.Decisions) != 3 || !strings.Contains(request.Detail, rejection.ID) {
					t.Fatal("返修没有精确独立确认", request)
				}
				return chatmodel.ApprovalResponse{Decision: allowWorkTurn}
			}).data(t), &next)
			m.direct = true
			m.execute(t, "task", map[string]any{"server": m.peer, "task_id": next.ID, "wait_seconds": 3}, nil).data(t)
			fresh := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: agentWorkExecutionRef{Server: m.peer, TaskID: next.ID, TurnID: next.TurnID}, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: commit})
			submission = submitCandidateForTest(t, m, fresh, readyCandidateReport(t, m, fresh), chatmodel.NewID())
			review = reviewWorkHostForTest(t, m, submission.ID)
			if review.OrdinaryEligible || review.Checks[0].Status != "missing" {
				t.Fatal("新候选继承通过或清除旧失败", review)
			}
			m.direct = false
			m.executeCapability(t, "work.verify_check", agentWorkHostCheckInput{fresh.ID, chatmodel.NewID(), check.ID}, allowFederationCodeMode).data(t)
			m.direct = true
			if reviewWorkHostForTest(t, m, submission.ID).OrdinaryEligible {
				t.Fatal("通过检查清除了原执行失败")
			}
			m.executeCapability(t, "work.replace_execution", agentWorkReplaceInput{Source: original.Request.Execution, Target: fresh.Request.Execution, Reason: "Corrected the rejected artifact"}, nil).data(t)
			review = reviewWorkHostForTest(t, m, submission.ID)
			if !review.OrdinaryEligible {
				t.Fatal("同候选核验和显式替代未形成普通资格", review)
			}
			m.executeCapability(t, "work.decide_candidate", agentWorkDecisionInput{submission.ID, chatmodel.NewID(), review.Version, "accept", "Verified the exact replacement"}, nil).data(t)
			page := remoteReworkPage(t, m, submission.ID, 0)
			if len(page.Items) != 1 || !page.Items[0].Resolved {
				t.Fatal("返修未按普通接受闭合", page)
			}
			parentCandidateReport(t, m, original.Request.Execution, agentWorkReportContent{Status: "failed", Reason: "Late failure"})
			if reviewWorkHostForTest(t, m, submission.ID).OrdinaryEligible || remoteReworkPage(t, m, submission.ID, 0).Items[0].Resolved {
				t.Fatal("迟到失败未使旧接受失效")
			}
		})
	}
}

func TestRemoteWorkDelegationExactGrantAndRevocation(t *testing.T) {
	t.Parallel()
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude, chatmodel.BackendDSH, chatmodel.BackendAntigravity} {
		t.Run(string(backend), func(t *testing.T) {
			m, item, settings := remoteWorkGrantFixture(t, backend)
			var id string
			args := remoteGrantArgs(m, item, settings)
			var first remoteAgentMCPTask
			json.Unmarshal(m.executeDecision(t, "federation.delegate", args, func(request chatmodel.ApprovalRequest) chatmodel.ApprovalResponse {
				if len(request.Decisions) != 3 || request.Decisions[2].ID != allowWorkTurn || !strings.Contains(request.Detail, item.ItemID) || !strings.Contains(request.Detail, "Approved reference") {
					t.Fatalf("分享与执行范围未合并确认: %+v", request)
				}
				id = request.ID
				return chatmodel.ApprovalResponse{Decision: allowWorkTurn}
			}).data(t), &first)
			m.execute(t, "task", map[string]any{"server": m.peer, "task_id": first.ID, "wait_seconds": 3}, nil).data(t)
			var second remoteAgentMCPTask
			json.Unmarshal(m.execute(t, "delegate", remoteGrantArgs(m, item, settings), nil).data(t), &second)
			if first.ID == second.ID || first.TurnID == second.TurnID {
				t.Fatal("授权复用冒充旧执行")
			}
			m.execute(t, "task", map[string]any{"server": m.peer, "task_id": second.ID, "wait_seconds": 3}, nil).data(t)
			m.execute(t, "delegate", args, nil).data(t)
			page, err := m.a.agentWorkHuman(t.Context(), m.identity, agentWorkHumanRequest{Operation: "delegations", OriginChat: m.origin})
			if err != nil {
				t.Fatal(err)
			}
			p := page.(workDelegationPage)
			if len(p.Items) != 1 || p.Items[0].ID != id || p.Items[0].Uses != 2 || !p.Items[0].Active || p.Items[0].Server != m.peer || len(p.Items[0].Configuration) != 64 {
				t.Fatalf("远端授权投影不完整: %+v", p)
			}
			changed := remoteGrantArgs(m, item, settings)
			changed["context"] = "New external input"
			if !m.execute(t, "delegate", changed, func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
				t.Fatal("新外发输入沿用旧授权")
			}
			if _, err = m.a.agentWorkHuman(t.Context(), m.identity, agentWorkHumanRequest{Operation: "revoke_delegation", OriginChat: m.origin, ApprovalID: id}); err != nil {
				t.Fatal(err)
			}
			if !m.execute(t, "delegate", remoteGrantArgs(m, item, settings), func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
				t.Fatal("撤销后仍授权新派工")
			}
		})
	}
}

func TestRemoteWorkDelegationLostReceiptRestoresAuditOnly(t *testing.T) {
	t.Parallel()
	m, item, settings := remoteWorkGrantFixture(t, chatmodel.BackendCodex)
	args := remoteGrantArgs(m, item, settings)
	dial := m.a.federationDial
	lost := false
	m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		answer, err := dial(ctx, peer, body)
		var request federationMessage
		if err == nil && json.Unmarshal(body, &request) == nil && request.Agent != nil && request.Agent.WorkShare != nil && request.Agent.Message != "" {
			lost = true
			return nil, errors.New("lost accepted work receipt")
		}
		return answer, err
	}
	var id string
	if !m.executeDecision(t, "federation.delegate", args, func(request chatmodel.ApprovalRequest) chatmodel.ApprovalResponse {
		id = request.ID
		return chatmodel.ApprovalResponse{Decision: allowWorkTurn}
	}).Result.IsError || !lost {
		t.Fatal("未模拟目标已准入后的回执丢失")
	}
	m.a.federationDial = dial
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", args, nil).data(t), &task); err != nil || task.TurnID == "" {
		t.Fatal("未恢复真实目标执行", err)
	}
	m.execute(t, "delegate", args, nil).data(t)
	page, err := m.a.agentWorkHuman(t.Context(), m.identity, agentWorkHumanRequest{Operation: "delegations", OriginChat: m.origin})
	if err != nil {
		t.Fatal(err)
	}
	p := page.(workDelegationPage)
	if len(p.Items) != 1 || p.Items[0].ID != id || p.Items[0].Uses != 1 || p.Items[0].Active {
		t.Fatalf("恢复遗漏审计、重复计数或复活授权: %+v", p)
	}
	if !m.execute(t, "delegate", remoteGrantArgs(m, item, settings), func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
		t.Fatal("恢复审计后免确认启动新执行")
	}
}

func TestRemoteWorkDelegationFilteredHistoryKeepsCursor(t *testing.T) {
	t.Parallel()
	m, item, _ := remoteWorkGrantFixture(t, chatmodel.BackendCodex)
	for i := range 10 {
		server := m.peer
		if i >= 2 {
			server = "unavailable-peer"
		}
		scope := workDelegationScope{agentWorkAssignmentRef: item.agentWorkAssignmentRef, WorkID: item.WorkID, SpecRevision: item.SpecRevision, Server: server, Project: item.Project}
		body, _ := json.Marshal(scope)
		if _, err := m.a.store.db.Exec(`INSERT INTO agent_work_delegations(approval_id,user_id,origin_chat,origin_turn,request_id,scope_key,body,created_at) VALUES(?,?,?,?,?,?,?,?)`, chatmodel.NewID(), m.identity.User.ID, m.origin, m.turn, chatmodel.NewID(), "history", string(body), time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	value, err := m.a.agentWorkHuman(t.Context(), m.identity, agentWorkHumanRequest{Operation: "delegations", OriginChat: m.origin})
	if err != nil {
		t.Fatal(err)
	}
	first := value.(workDelegationPage)
	if len(first.Items) != 0 || first.Next == 0 {
		t.Fatal("过滤后丢失后续授权", first)
	}
	value, err = m.a.agentWorkHuman(t.Context(), m.identity, agentWorkHumanRequest{Operation: "delegations", OriginChat: m.origin, After: first.Next})
	if err != nil {
		t.Fatal(err)
	}
	last := value.(workDelegationPage)
	if len(last.Items) != 2 || last.Next != 0 {
		t.Fatal("游标跳过有效授权", last)
	}
}

// 目录标签变化代表外部配置变化，不触碰数据库权限代次。
type remoteWorkCatalogRunner struct {
	*federationDSHTestRunner
	label string
}

func (r *remoteWorkCatalogRunner) DSHConfigCatalogWithDefaults(ctx context.Context, directory string, settings ...chatmodel.AgentConfigSettings) ([]chatmodel.AgentConfigOption, string, error) {
	options, permission, err := r.federationDSHTestRunner.DSHConfigCatalogWithDefaults(ctx, directory, settings...)
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(options) != 0 {
		options[0].Name += r.label
	}
	return options, permission, err
}

func TestRemoteWorkDelegationObservedConfigurationCannotRevive(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"catalog", "directory"} {
		t.Run(scenario, func(t *testing.T) {
			backend := chatmodel.BackendCodex
			if scenario == "catalog" {
				backend = chatmodel.BackendDSH
			}
			m, item, settings := remoteWorkGrantFixture(t, backend)
			var catalog *remoteWorkCatalogRunner
			if scenario == "catalog" {
				catalog = &remoteWorkCatalogRunner{federationDSHTestRunner: m.b.runner.(*federationDSHTestRunner)}
				m.b.runner = catalog
				m.b.store.dshHost = catalog
			}
			var first remoteAgentMCPTask
			json.Unmarshal(m.executeDecision(t, "federation.delegate", remoteGrantArgs(m, item, settings), func(chatmodel.ApprovalRequest) chatmodel.ApprovalResponse {
				return chatmodel.ApprovalResponse{Decision: allowWorkTurn}
			}).data(t), &first)
			m.execute(t, "task", map[string]any{"server": m.peer, "task_id": first.ID, "wait_seconds": 3}, nil).data(t)
			var restore func()
			if catalog != nil {
				catalog.mu.Lock()
				catalog.label = " changed"
				catalog.mu.Unlock()
				restore = func() { catalog.mu.Lock(); catalog.label = ""; catalog.mu.Unlock() }
			} else {
				project, err := m.b.store.Project(item.Project)
				if err != nil {
					t.Fatal(err)
				}
				backup := filepath.Join(t.TempDir(), "original")
				if err := os.Rename(project.Path, backup); err != nil {
					t.Fatal(err)
				}
				restore = func() {
					if err := os.Remove(project.Path); err != nil && !os.IsNotExist(err) {
						t.Fatal(err)
					}
					if err := os.Rename(backup, project.Path); err != nil {
						t.Fatal(err)
					}
				}
				// 即使中途断言失败，也恢复本次夹具拥有的原目录。
				t.Cleanup(func() {
					if _, err := os.Stat(backup); err == nil {
						restore()
					}
				})
				if err := os.Mkdir(project.Path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if !m.execute(t, "delegate", remoteGrantArgs(m, item, settings), func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
				t.Fatal("配置变化沿用旧授权")
			}
			restore()
			if !m.execute(t, "delegate", remoteGrantArgs(m, item, settings), func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
				t.Fatal("恢复配置复活了已移除的授权")
			}
		})
	}
}

func TestRemoteWorkDelegationDispatchRefusalCannotRevive(t *testing.T) {
	t.Parallel()
	m, item, settings := remoteWorkGrantFixture(t, chatmodel.BackendDSH)
	catalog := &remoteWorkCatalogRunner{federationDSHTestRunner: m.b.runner.(*federationDSHTestRunner)}
	m.b.runner, m.b.store.dshHost = catalog, catalog
	var first remoteAgentMCPTask
	json.Unmarshal(m.executeDecision(t, "federation.delegate", remoteGrantArgs(m, item, settings), func(chatmodel.ApprovalRequest) chatmodel.ApprovalResponse {
		return chatmodel.ApprovalResponse{Decision: allowWorkTurn}
	}).data(t), &first)
	m.execute(t, "task", map[string]any{"server": m.peer, "task_id": first.ID, "wait_seconds": 3}, nil).data(t)
	dial := m.a.federationDial
	changed := false
	m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		var request federationMessage
		if json.Unmarshal(body, &request) != nil {
			t.Fatal("无效请求")
		}
		if !changed && request.Agent != nil && request.Agent.WorkDelegationScope != "" && request.Agent.Message != "" {
			changed = true
			catalog.mu.Lock()
			catalog.label = " changed at dispatch"
			catalog.mu.Unlock()
		}
		return dial(ctx, peer, body)
	}
	if !m.execute(t, "delegate", remoteGrantArgs(m, item, settings), nil).Result.IsError || !changed {
		t.Fatal("目标准入未拒绝迟到的配置变化")
	}
	catalog.mu.Lock()
	catalog.label = ""
	catalog.mu.Unlock()
	m.a.federationDial = dial
	if !m.execute(t, "delegate", remoteGrantArgs(m, item, settings), func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
		t.Fatal("目标拒绝后恢复配置复活旧授权")
	}
}

func TestRemoteWorkDelegationSingleApprovalRejectsRestoredAuthority(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"constraints", "confirm_each"} {
		for _, change := range []string{"source_membership", "target_membership", "target_agent"} {
			t.Run(mode+"/"+change, func(t *testing.T) {
				m, item, settings := remoteWorkGrantFixture(t, chatmodel.BackendCodex)
				if mode == "constraints" {
					var spec agentWorkSpec
					if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_spec", map[string]any{"goal": "Review", "scope": "Source", "acceptance": "Explain result", "input_excerpt": "Review the remote project", "constraints": "Confirm every assignment"}).data(t), &spec); err != nil {
						t.Fatal(err)
					}
					if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_item", map[string]any{"work_id": spec.WorkID, "spec_revision": spec.Revision, "server": m.peer, "project_id": m.project, "agent": "codex", "required": true, "deliverable": "Inspect"}).data(t), &item); err != nil {
						t.Fatal(err)
					}
				} else if _, err := m.a.agentWorkHuman(t.Context(), m.identity, agentWorkHumanRequest{Operation: "limit_delegation", OriginChat: m.origin, OriginTurn: m.turn, Decision: "confirm_each"}); err != nil {
					t.Fatal(err)
				}
				out := m.executeDecision(t, "federation.delegate", remoteGrantArgs(m, item, settings), func(request chatmodel.ApprovalRequest) chatmodel.ApprovalResponse {
					if len(request.Decisions) != 0 || !strings.Contains(request.Detail, "Target configuration digest:") {
						t.Fatal("single-use approval omitted target scope or offered reusable authorization")
					}
					store, project, user := m.b.store, m.project, ""
					if change == "source_membership" {
						store, user = m.a.store, m.identity.User.ID
						if err := store.db.QueryRow(`SELECT project_id FROM sessions WHERE id=?`, m.origin).Scan(&project); err != nil {
							t.Fatal(err)
						}
					} else if err := store.db.QueryRow(`SELECT user_id FROM federation_users LIMIT 1`).Scan(&user); err != nil {
						t.Fatal(err)
					}
					if change == "target_agent" {
						for _, enabled := range []bool{false, true} {
							if err := store.ConfigureAgent(chatmodel.BackendCodex, enabled, ""); err != nil {
								t.Fatal(err)
							}
						}
					} else {
						if _, err := store.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, project, user); err != nil {
							t.Fatal(err)
						}
						if _, err := store.db.Exec(`INSERT INTO project_members(project_id,user_id) VALUES(?,?)`, project, user); err != nil {
							t.Fatal(err)
						}
					}
					return chatmodel.ApprovalResponse{Decision: "allow"}
				})
				if !out.Result.IsError {
					t.Fatal("late single-use approval survived revoked and restored authority")
				}
				var tasks int
				if err := m.b.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_tasks`).Scan(&tasks); err != nil || tasks != 0 {
					t.Fatalf("late approval admitted a remote task: %d (%v)", tasks, err)
				}
				var fresh remoteAgentMCPTask
				args := remoteGrantArgs(m, item, settings)
				if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &fresh); err != nil {
					t.Fatal(err)
				}
				m.execute(t, "task", map[string]any{"server": m.peer, "task_id": fresh.ID, "wait_seconds": 3}, nil).data(t)
				if !m.execute(t, "delegate", remoteGrantArgs(m, item, settings), func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
					t.Fatal("fresh single-use approval waived the next confirmation")
				}
				var replay remoteAgentMCPTask
				if err := json.Unmarshal(m.execute(t, "delegate", args, nil).data(t), &replay); err != nil || replay.ID != fresh.ID || replay.TurnID != fresh.TurnID {
					t.Fatalf("retry did not recover the original execution: %+v (%v)", replay, err)
				}
				m.a.agentMCP.mu.Lock()
				bindings := len(m.a.agentMCP.grants[tokenHash(m.config.Token)].workDelegations)
				m.a.agentMCP.mu.Unlock()
				if bindings != 0 {
					t.Fatal("single-use approval published a reusable runtime binding")
				}
			})
		}
	}
}

func TestRemoteWorkDelegationLifetimeAndLateApproval(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"target_membership", "target_permission", "target_agent", "source_grant", "source_limit", "late_permission", "legacy"} {
		t.Run(scenario, func(t *testing.T) {
			m, item, settings := remoteWorkGrantFixture(t, chatmodel.BackendCodex)
			if scenario == "legacy" {
				dial := m.a.federationDial
				key, err := m.b.store.federationKey()
				if err != nil {
					t.Fatal(err)
				}
				m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
					var request federationMessage
					if json.Unmarshal(body, &request) != nil {
						t.Fatal("bad request")
					}
					if request.Agent != nil && request.Agent.Operation == federationWorkDelegation {
						return (federationMessage{Version: request.Version, From: request.To, To: request.From, Action: request.Action, Nonce: request.Nonce, SentAt: time.Now().UnixMilli(), Active: true, Response: true, Agent: &federationAgentPayload{Operation: request.Agent.Operation, Error: federationUnknownOperation}}).encode(key)
					}
					if request.Agent != nil && request.Agent.WorkDelegationScope != "" {
						t.Fatal("旧端收到新字段")
					}
					return dial(ctx, peer, body)
				}
				out := m.execute(t, "delegate", remoteGrantArgs(m, item, settings), func(request chatmodel.ApprovalRequest) bool {
					if len(request.Decisions) != 0 {
						t.Fatal("旧端被提供临时授权")
					}
					var sourceProject string
					if err := m.a.store.db.QueryRow(`SELECT project_id FROM sessions WHERE id=?`, m.origin).Scan(&sourceProject); err != nil {
						t.Fatal(err)
					}
					if _, err := m.a.store.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, sourceProject, m.identity.User.ID); err != nil {
						t.Fatal(err)
					}
					if _, err := m.a.store.db.Exec(`INSERT INTO project_members(project_id,user_id) VALUES(?,?)`, sourceProject, m.identity.User.ID); err != nil {
						t.Fatal(err)
					}
					return true
				})
				if !out.Result.IsError {
					t.Fatal("旧协议的单次批准忽略源端撤权后恢复")
				}
				m.execute(t, "delegate", remoteGrantArgs(m, item, settings), allowFederationCodeMode).data(t)
				return
			}
			if scenario == "late_permission" {
				out := m.executeDecision(t, "federation.delegate", remoteGrantArgs(m, item, settings), func(request chatmodel.ApprovalRequest) chatmodel.ApprovalResponse {
					for _, mode := range []string{"fullAccess", "ask"} {
						if err := m.b.store.saveProjectPermissionMode(m.project, chatmodel.BackendCodex, mode); err != nil {
							t.Fatal(err)
						}
					}
					return chatmodel.ApprovalResponse{Decision: allowWorkTurn}
				})
				if !out.Result.IsError {
					t.Fatal("迟到批准忽略目标配置变更")
				}
				var count int
				m.b.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_tasks`).Scan(&count)
				if count != 0 {
					t.Fatal("拒绝仍创建任务")
				}
				return
			}
			m.executeDecision(t, "federation.delegate", remoteGrantArgs(m, item, settings), func(chatmodel.ApprovalRequest) chatmodel.ApprovalResponse {
				return chatmodel.ApprovalResponse{Decision: allowWorkTurn}
			}).data(t)
			switch scenario {
			case "target_membership":
				var user string
				m.b.store.db.QueryRow(`SELECT user_id FROM federation_users LIMIT 1`).Scan(&user)
				if _, err := m.b.store.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, m.project, user); err != nil {
					t.Fatal(err)
				}
				if _, err := m.b.store.db.Exec(`INSERT INTO project_members(project_id,user_id) VALUES(?,?)`, m.project, user); err != nil {
					t.Fatal(err)
				}
			case "target_permission":
				for _, mode := range []string{"fullAccess", "ask"} {
					if err := m.b.store.saveProjectPermissionMode(m.project, chatmodel.BackendCodex, mode); err != nil {
						t.Fatal(err)
					}
				}
			case "target_agent":
				for _, enabled := range []bool{false, true} {
					if err := m.b.store.ConfigureAgent(chatmodel.BackendCodex, enabled, ""); err != nil {
						t.Fatal(err)
					}
				}
			case "source_grant":
				m.release()
				config, release, err := m.a.agentMCPGrant(t.Context(), m.identity, m.origin, m.turn)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(release)
				m.config = config
			case "source_limit":
				if _, err := m.a.agentWorkHuman(t.Context(), m.identity, agentWorkHumanRequest{Operation: "limit_delegation", OriginChat: m.origin, OriginTurn: m.turn, Decision: "confirm_each"}); err != nil {
					t.Fatal(err)
				}
			}
			if !m.execute(t, "delegate", remoteGrantArgs(m, item, settings), func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
				t.Fatal("历史或恢复后的配置复活运行授权", scenario)
			}
		})
	}
}
