package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type workDelegationFixture struct {
	workHumanFixture
	item   agentWorkItem
	runner *agentTaskMessageTestRunner
}

func newWorkDelegationFixture(t *testing.T) workDelegationFixture {
	t.Helper()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 8), advance: make(chan struct{}, 8)}
	m := newLocalDelegationCapabilityFixture(t, runner)
	var spec agentWorkSpec
	var item agentWorkItem
	if err := json.Unmarshal(callWorkTest(t, m, m.config, "save_spec", map[string]any{"goal": "Review status", "scope": "Source only", "acceptance": "Explain changes", "input_excerpt": "Review the remote project", "required_checks": []agentWorkCheckRequirement{{ID: "smoke", Description: "Review pinned input", Sources: []string{"human_confirmed"}}}}).data(t), &spec); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(callWorkTest(t, m, m.config, "save_item", map[string]any{"work_id": spec.WorkID, "spec_revision": 1, "agent": "codex", "required": true, "deliverable": "Inspect the latest state"}).data(t), &item); err != nil {
		t.Fatal(err)
	}
	// 第二个登录模拟在另一设备上查看和撤销，不能接管原 MCP grant。
	token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	m.identity = identity
	return workDelegationFixture{workHumanFixture{m: m, token: token}, item, runner}
}

func (f workDelegationFixture) args() map[string]any {
	return map[string]any{"server": "local", "project": f.m.project, "agent": "codex", "message": "Inspect and correct outstanding issues", "context": "Approved reference", "work": f.item.agentWorkAssignmentRef, "request_id": chatmodel.NewID()}
}
func (f workDelegationFixture) page(t *testing.T) workDelegationPage {
	t.Helper()
	return humanWorkResult[workDelegationPage](t, f.workHumanFixture, agentWorkHumanRequest{Operation: "delegations", OriginChat: f.m.origin})
}
func (f workDelegationFixture) authorize(t *testing.T) (string, remoteAgentMCPTask) {
	t.Helper()
	var id string
	result := f.m.executeDecision(t, "federation.delegate", f.args(), func(request chatmodel.ApprovalRequest) chatmodel.ApprovalResponse {
		id = request.ID
		if len(request.Decisions) != 3 || request.Decisions[1].ID != "allow" || request.Decisions[2].ID != allowWorkTurn || request.ReviewState == "parent" {
			t.Fatalf("unsafe choices: %+v", request.Decisions)
		}
		for _, part := range []string{f.item.ItemID, f.item.WorkID, f.m.turn, "Review pinned input", "Approved reference", f.item.Deliverable, "Inspect and correct"} {
			if !strings.Contains(request.Detail, part) {
				t.Fatalf("missing %q: %s", part, request.Detail)
			}
		}
		return chatmodel.ApprovalResponse{Decision: allowWorkTurn}
	}).data(t)
	var task remoteAgentMCPTask
	if err := json.Unmarshal(result, &task); err != nil {
		t.Fatal(err)
	}
	return id, task
}

func (f workDelegationFixture) worker(t *testing.T) agent.AgentRequest {
	t.Helper()
	select {
	case request := <-f.runner.started:
		return request
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not start")
		return agent.AgentRequest{}
	}
}

func TestWorkParentSummaryForOrdinaryDelegation(t *testing.T) {
	f := newWorkDelegationFixture(t)
	args := f.args()
	delete(args, "work")
	var task remoteAgentMCPTask
	if err := json.Unmarshal(f.m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	f.worker(t)
	ref := agentWorkExecutionRef{Server: localAgentServer, TaskID: task.ID, TurnID: task.TurnID}
	parentCandidateReport(t, f.m, ref, agentWorkReportContent{Status: "progress", Completed: "Observed ordinary worker"})
}

func TestWorkMandateDelegationManagement(t *testing.T) {
	for _, limit := range []string{"", "confirm_each", "paused"} {
		t.Run("prior_limit="+limit, func(t *testing.T) {
			f, item := newWorkMandateHTTPFixture(t)
			runner := recoveryRunnerForTest(t, f)
			if limit != "" {
				humanWorkResult[workDelegationPage](t, f, agentWorkHumanRequest{Operation: "limit_delegation", OriginChat: f.m.origin, OriginTurn: f.m.turn, Decision: limit})
			}
			d := recoveryDetailsForTest(t, f, item.WorkID, 1)
			m := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, d)).Mandate
			finishWorkMandatePredecessorForTest(t, f, true)
			if err := f.m.a.processWorkMandateEvent(t.Context(), workMandateEventForTest(t, f, m.ID)); err != nil {
				t.Fatal(err)
			}
			run := waitRecoveryRun(t, runner)
			f.m.config, f.m.turn, f.m.direct = run.request.MCP, run.request.TurnID, true
			args := map[string]any{"server": "local", "project": item.Project, "agent": "codex", "message": "Inspect this item", "request_id": chatmodel.NewID(), "work": item.agentWorkAssignmentRef}
			page := humanWorkResult[workDelegationPage](t, f, agentWorkHumanRequest{Operation: "delegations", OriginChat: f.m.origin})
			if page.Turn != f.m.turn {
				t.Fatal("missing recovery turn", page)
			}
			if limit != "" {
				if page.Mode != "confirm_each" {
					t.Fatal("lost prior limit", page)
				}
				asked := false
				result := f.m.executeDecision(t, "federation.delegate", args, func(req chatmodel.ApprovalRequest) chatmodel.ApprovalResponse {
					asked = true
					for _, choice := range req.Decisions {
						if choice.ID == allowWorkTurn {
							t.Error("offered reusable approval")
						}
					}
					return chatmodel.ApprovalResponse{Decision: "deny"}
				})
				if !asked || !result.Result.IsError {
					t.Fatal("did not require individual approval")
				}
				return
			}
			f.m.executeDecision(t, "federation.delegate", args, func(chatmodel.ApprovalRequest) chatmodel.ApprovalResponse {
				return chatmodel.ApprovalResponse{Decision: allowWorkTurn}
			}).data(t)
			waitRecoveryRun(t, runner)
			page = humanWorkResult[workDelegationPage](t, f, agentWorkHumanRequest{Operation: "delegations", OriginChat: f.m.origin})
			if len(page.Items) != 1 || !page.Items[0].Active || page.Items[0].Turn != page.Turn {
				t.Fatal("live approval shown expired", page)
			}
			page = humanWorkResult[workDelegationPage](t, f, agentWorkHumanRequest{Operation: "revoke_delegation", OriginChat: f.m.origin, ApprovalID: page.Items[0].ID})
			if page.Items[0].Active || page.Items[0].Revoked == 0 {
				t.Fatal("approval still live after revocation")
			}
			args["request_id"] = chatmodel.NewID()
			if !f.m.execute(t, "delegate", args, func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
				t.Fatal("reused revoked approval")
			}
			page = humanWorkResult[workDelegationPage](t, f, agentWorkHumanRequest{Operation: "limit_delegation", OriginChat: f.m.origin, OriginTurn: f.m.turn, Decision: "paused"})
			if page.Mode != "paused" {
				t.Fatal("could not pause new delegations", page)
			}
			workMandateHTTPResultForTest(t, f, workMandateRevokeInputForTest(f, item.WorkID, m))
		})
	}
}

func TestWorkDelegationExplicitGrantReworkAndAudit(t *testing.T) {
	t.Parallel()
	f := newWorkDelegationFixture(t)
	m := f.m
	list := humanWorkResult[struct {
		Supported bool                  `json:"work_delegations"`
		Items     []agentWorkSubmission `json:"items"`
	}](t, f.workHumanFixture, agentWorkHumanRequest{Operation: "list", OriginChat: m.origin})
	if !list.Supported || len(list.Items) != 0 {
		t.Fatal("cannot manage authorizations before submission")
	}
	// 旧客户端不发 decision，仅允许此次。
	m.execute(t, "delegate", f.args(), allowFederationCodeMode).data(t)
	f.worker(t)
	if p := f.page(t); len(p.Items) != 0 || p.Turn != m.turn {
		t.Fatalf("legacy allow created grant: %+v", p)
	}
	f.m.direct = false
	id, _ := f.authorize(t)
	first := f.worker(t)
	if p := f.page(t); len(p.Items) != 1 || !p.Items[0].Active || p.Items[0].ID != id || p.Items[0].Uses != 1 || p.AutoDelegate || len(p.Items[0].InputDigest) != 64 {
		t.Fatalf("missing active grant: %+v", p)
	}
	args := f.args()
	var task remoteAgentMCPTask
	if err := json.Unmarshal(f.m.execute(t, "delegate", args, nil).data(t), &task); err != nil {
		t.Fatal(err)
	}
	second := f.worker(t)
	if first.Prompt != second.Prompt || first.ChatID == second.ChatID || first.TurnID == second.TurnID || second.TurnID != task.TurnID {
		t.Fatal("rework did not create a fresh execution with the approved input")
	}
	m.execute(t, "delegate", args, nil).data(t)
	if p := f.page(t); p.Items[0].Uses != 2 {
		t.Fatalf("retry repeated admission: %+v", p)
	}
	var count int
	if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM turn_actions a JOIN agent_work_delegation_uses u ON a.approval_id=u.action_approval_id WHERE a.session_id=? AND a.turn_id=? AND u.approval_id=? AND u.task_id=? AND a.source='work_turn'`, m.origin, m.turn, id, task.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("automatic audit count %d: %v", count, err)
	}
	if p, err := m.a.store.DelegationPreferences(m.identity.User.ID); err != nil || p != (DelegationPreferences{}) {
		t.Fatalf("grant altered settings: %+v %v", p, err)
	}
	if !m.execute(t, "delegate", map[string]any{"approval_id": id}, nil).Result.IsError {
		t.Fatal("model supplied a grant")
	}
	for field, value := range map[string]string{"message": "New instructions for " + f.item.WorkID, "context": "New reference for " + f.item.WorkID, "model": "other-model", "reasoning_effort": "low"} {
		changed := f.args()
		changed[field] = value
		if !m.execute(t, "delegate", changed, func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
			t.Fatal("new input was accepted")
		}
	}
	if err := m.a.store.saveProjectPermissionMode(m.project, chatmodel.BackendCodex, "fullAccess"); err != nil {
		t.Fatal(err)
	}
	if !m.execute(t, "delegate", f.args(), func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
		t.Fatal("new native mode was accepted")
	}
}

func TestWorkDelegationObservedDirectoryCannotRevive(t *testing.T) {
	t.Parallel()
	f := newWorkDelegationFixture(t)
	m := f.m
	id, first := f.authorize(t)
	f.worker(t)
	f.runner.advance <- struct{}{}
	var completed remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "task", map[string]any{"server": "local", "task_id": first.ID, "wait_seconds": 3}, nil).data(t), &completed); err != nil || completed.Status != "completed" {
		t.Fatalf("worker did not finish before directory replacement: %+v (%v)", completed, err)
	}
	m.a.turns.Wait()
	project, err := m.a.store.Project(m.project)
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "original")
	swapped := false
	restore := func() {
		if !swapped {
			return
		}
		if err := os.Remove(project.Path); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.Rename(backup, project.Path); err != nil {
			t.Fatal(err)
		}
		swapped = false
	}
	t.Cleanup(func() {
		// 即使回归意外准入了新任务，也先停止并等待夹具拥有的执行。
		_ = m.a.Close()
		restore()
	})
	if err := os.Rename(project.Path, backup); err != nil {
		t.Fatal(err)
	}
	swapped = true
	if err := os.Mkdir(project.Path, 0700); err != nil {
		t.Fatal(err)
	}
	deny := func(chatmodel.ApprovalRequest) bool { return false }
	if !m.execute(t, "delegate", f.args(), deny).Result.IsError {
		t.Fatal("replacement directory reused the old authorization")
	}
	m.a.turns.Wait()
	restore()
	if !m.execute(t, "delegate", f.args(), deny).Result.IsError {
		t.Fatal("restoring the directory revived the old authorization")
	}
	if p := f.page(t); len(p.Items) != 1 || p.Items[0].ID != id || p.Items[0].Active || p.Items[0].Uses != 1 {
		t.Fatalf("directory invalidation changed history or restored the binding: %+v", p)
	}
	// 历史请求仍只恢复原任务，既不重新询问，也不发布旧运行资格。
	args := f.args()
	args["request_id"] = first.RequestID
	var replay remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", args, nil).data(t), &replay); err != nil || replay.ID != first.ID || replay.TurnID != first.TurnID {
		t.Fatalf("original request no longer recovers its exact execution: %+v (%v)", replay, err)
	}
	if p := f.page(t); p.Items[0].Active || p.Items[0].Uses != 1 {
		t.Fatalf("replay restored authorization or admitted another execution: %+v", p)
	}
}

func TestWorkDelegationOneTimeApprovalRejectsRestoredAuthority(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"constraints", "confirm_each"} {
		for _, change := range []string{"membership", "agent"} {
			t.Run(mode+"/"+change, func(t *testing.T) {
				f := newWorkDelegationFixture(t)
				m := f.m
				if mode == "constraints" {
					var spec agentWorkSpec
					if err := json.Unmarshal(callWorkTest(t, m, m.config, "save_spec", map[string]any{"goal": "Review", "scope": "Source", "acceptance": "Explain result", "input_excerpt": "Review the remote project", "constraints": "Confirm every assignment"}).data(t), &spec); err != nil {
						t.Fatal(err)
					}
					if err := json.Unmarshal(callWorkTest(t, m, m.config, "save_item", map[string]any{"work_id": spec.WorkID, "spec_revision": spec.Revision, "agent": "codex", "required": true, "deliverable": "Inspect"}).data(t), &f.item); err != nil {
						t.Fatal(err)
					}
				} else {
					humanWorkResult[workDelegationPage](t, f.workHumanFixture, agentWorkHumanRequest{Operation: "limit_delegation", OriginChat: m.origin, OriginTurn: m.turn, Decision: "confirm_each"})
				}
				out := m.executeDecision(t, "federation.delegate", f.args(), func(request chatmodel.ApprovalRequest) chatmodel.ApprovalResponse {
					if len(request.Decisions) != 0 {
						t.Fatal("single-use approval offered reusable authorization")
					}
					if change == "membership" {
						if _, err := m.a.store.db.Exec(`DELETE FROM project_members WHERE user_id=? AND project_id=?`, m.identity.User.ID, m.project); err != nil {
							t.Fatal(err)
						}
						if _, err := m.a.store.db.Exec(`INSERT INTO project_members(project_id,user_id) VALUES(?,?)`, m.project, m.identity.User.ID); err != nil {
							t.Fatal(err)
						}
					} else {
						for _, enabled := range []bool{false, true} {
							if err := m.a.store.ConfigureAgent(chatmodel.BackendCodex, enabled, ""); err != nil {
								t.Fatal(err)
							}
						}
					}
					return chatmodel.ApprovalResponse{Decision: "allow"}
				})
				if !out.Result.IsError {
					t.Fatal("late single-use approval survived revoked and restored authority")
				}
				var tasks int
				if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_tasks`).Scan(&tasks); err != nil || tasks != 0 {
					t.Fatalf("late approval admitted a task: %d (%v)", tasks, err)
				}
				var fresh remoteAgentMCPTask
				if err := json.Unmarshal(m.execute(t, "delegate", f.args(), allowFederationCodeMode).data(t), &fresh); err != nil {
					t.Fatal(err)
				}
				f.worker(t)
				f.runner.advance <- struct{}{}
				m.execute(t, "task", map[string]any{"server": "local", "task_id": fresh.ID, "wait_seconds": 3}, nil).data(t)
				m.a.turns.Wait()
				if p := f.page(t); len(p.Items) != 0 {
					t.Fatalf("single-use approval created a reusable binding: %+v", p)
				}
			})
		}
	}
}

func TestWorkDelegationOneTimeFallback(t *testing.T) {
	t.Parallel()
	m := newLocalDelegationCapabilityFixture(t, &federationDSHTestRunner{})
	enableFederationDSH(t, m.a)
	m.a.settings.DSHMCPBridgeEnabled = true
	if err := m.a.store.saveProjectPermissionMode(m.project, chatmodel.BackendDSH, "read"); err != nil {
		t.Fatal(err)
	}
	if err := m.a.store.SaveDelegationPreferences(m.identity.User.ID, DelegationPreferences{AutoDelegate: true}); err != nil {
		t.Fatal(err)
	}
	for _, backend := range []chatmodel.Backend{chatmodel.BackendDSH, chatmodel.BackendCodex} {
		args := map[string]any{"goal": "Review", "scope": "Artifacts", "acceptance": "Check result", "input_excerpt": "Review the remote project"}
		if backend == chatmodel.BackendCodex {
			args["constraints"] = "Consult me about every change"
		}
		var spec agentWorkSpec
		if err := json.Unmarshal(callWorkTest(t, m, m.config, "save_spec", args).data(t), &spec); err != nil {
			t.Fatal(err)
		}
		var item agentWorkItem
		if err := json.Unmarshal(callWorkTest(t, m, m.config, "save_item", map[string]any{"work_id": spec.WorkID, "spec_revision": 1, "agent": backend, "required": true, "deliverable": "Inspect the latest state"}).data(t), &item); err != nil {
			t.Fatal(err)
		}
		input := map[string]any{"server": "local", "project": m.project, "agent": backend, "message": "Inspect", "work": item.agentWorkAssignmentRef, "request_id": chatmodel.NewID()}
		if !m.execute(t, "delegate", input, func(request chatmodel.ApprovalRequest) bool {
			if len(request.Decisions) != 0 || !strings.Contains(request.Detail, item.ItemID) {
				t.Fatalf("%s: expected single-use approval for exact work", backend)
			}
			return false
		}).Result.IsError {
			t.Fatal("delegated without verifiable turn scope")
		}
	}
}

func TestWorkDelegationReworkRequiresNewAcceptance(t *testing.T) {
	t.Parallel()
	f := newWorkDelegationFixture(t)
	m := f.m
	// 授权仅替代委派确认。两次执行分别完成，测试夹具在同一工作区写入不同的固定候选。
	project, err := m.a.store.Project(m.project)
	if err != nil {
		t.Fatal(err)
	}
	sessionFileGit(t, project.Path, "init", "-b", "rework-fixture")
	submit := func(task remoteAgentMCPTask, content string) agentWorkExecutionRef {
		t.Helper()
		worker := f.worker(t)
		if worker.TurnID != task.TurnID {
			t.Fatal("wrong worker turn")
		}
		dir := worker.WorkingDirectory
		writeSessionFile(t, dir, "artifact.txt", content)
		sessionFileGit(t, dir, "add", "artifact.txt")
		sessionFileGit(t, dir, "commit", "-m", content)
		f.runner.advance <- struct{}{}
		var done remoteAgentMCPTask
		if err := json.Unmarshal(m.execute(t, "task", map[string]any{"server": "local", "task_id": task.ID, "wait_seconds": 3}, nil).data(t), &done); err != nil || done.Status != "completed" || done.TurnID != task.TurnID {
			t.Fatalf("worker completion: %+v (%v)", done, err)
		}
		ref := agentWorkExecutionRef{Server: "local", TaskID: task.ID, TurnID: task.TurnID}
		f.candidate = captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: sessionFileGit(t, dir, "rev-parse", "HEAD")})
		f.submission = submitCandidateForTest(t, m, f.candidate, readyCandidateReport(t, m, f.candidate), chatmodel.NewID())
		return ref
	}
	if err := m.a.store.SaveDelegationPreferences(m.identity.User.ID, DelegationPreferences{AutoDelegate: true}); err != nil {
		t.Fatal(err)
	}
	_, first := f.authorize(t)
	// 关闭普通委派开关不应撤销刚授予的临时权限，代审则始终关闭。
	if err := m.a.store.SaveDelegationPreferences(m.identity.User.ID, DelegationPreferences{}); err != nil {
		t.Fatal(err)
	}
	old := submit(first, "original")
	humanWorkResult[agentWorkHumanChecks](t, f.workHumanFixture, f.confirmation(f.review(t).Review.Version, "failed"))
	failed := parentCandidateReport(t, m, old, agentWorkReportContent{Status: "failed", Reason: "Missing correction"})
	humanWorkResult[agentWorkAcceptance](t, f.workHumanFixture, f.decision(f.review(t).Review, "reject"))
	if f.review(t).AcceptanceState != "rework" || f.page(t).Items[0].Uses != 1 {
		t.Fatal("rejection did not wait for an explicit rework request")
	}
	var next remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", f.args(), nil).data(t), &next); err != nil {
		t.Fatal(err)
	}
	fresh := submit(next, "corrected")
	current := f.review(t)
	if current.AcceptanceState != "pending_acceptance" || current.Review.Checks[0].Status != "missing" || f.page(t).Items[0].Uses != 2 {
		t.Fatalf("rework inherited an old decision or check: %+v", current)
	}
	humanWorkResult[agentWorkHumanChecks](t, f.workHumanFixture, f.confirmation(current.Review.Version, "passed"))
	blocked := f.review(t).Review
	if blocked.OrdinaryEligible || len(blocked.UnresolvedReportIDs) != 1 || blocked.UnresolvedReportIDs[0] != failed.ID {
		t.Fatalf("new execution hid the old failure: %+v", blocked)
	}
	requireHumanWorkDenied(t, f.workHumanFixture, f.decision(blocked, "accept"))
	callWorkTest(t, m, m.config, "replace_execution", agentWorkReplaceInput{Source: old, Target: fresh, Reason: "Corrected the missing change"}).data(t)
	qualified := f.review(t)
	if !qualified.Review.OrdinaryEligible || qualified.AcceptanceState != "pending_acceptance" {
		t.Fatalf("explicit replacement should qualify, not accept: %+v", qualified)
	}
	humanWorkResult[agentWorkAcceptance](t, f.workHumanFixture, f.decision(qualified.Review, "accept"))
	if f.review(t).AcceptanceState != "accepted" {
		t.Fatal("new reviewed candidate not accepted")
	}
}

func TestWorkDelegationRevocationDuringAdmission(t *testing.T) {
	t.Parallel()
	f := newWorkDelegationFixture(t)
	m := f.m
	id, _ := f.authorize(t)
	first := f.worker(t)
	prefs := DelegationPreferences{AutoDelegate: true}
	if err := m.a.store.SaveDelegationPreferences(m.identity.User.ID, prefs); err != nil {
		t.Fatal(err)
	}
	revoke := agentWorkHumanRequest{OriginChat: m.origin, Operation: "revoke_delegation", ApprovalID: id}
	if w := f.request(revoke, false); w.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF: %d", w.Code)
	}
	other := revoke
	other.ApprovalID = chatmodel.NewID()
	requireHumanWorkDenied(t, f.workHumanFixture, other)
	// 在选中免确认来源之后、进入预留事务之前撤销。
	locks := &m.a.federationAgentLocks
	key := localDelegationParentLock(m.origin)
	release := locks.lock(key)
	args, _ := json.Marshal(f.args())
	result := make(chan *httptest.ResponseRecorder, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	go func() { result <- testCodeModeCapability(ctx, m.a, m.config, "federation.delegate", args) }()
	defer func() {
		cancel()
		if release != nil {
			release()
			<-result
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		locks.mu.Lock()
		queued := locks.locks[key].holders > 1
		locks.mu.Unlock()
		if queued {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("rework did not reach admission")
		}
		time.Sleep(time.Millisecond)
	}
	page := humanWorkResult[workDelegationPage](t, f.workHumanFixture, revoke)
	if len(page.Items) != 1 || page.Items[0].Revoked == 0 || page.Items[0].Active || !page.AutoDelegate {
		t.Fatalf("revocation: %+v", page)
	}
	release()
	release = nil
	var out federationCodeModeResponse
	if w := <-result; json.Unmarshal(w.Body.Bytes(), &out) != nil || !out.Result.IsError {
		t.Fatalf("revoked admission: %s", w.Body)
	}
	if again := humanWorkResult[workDelegationPage](t, f.workHumanFixture, revoke); again.Items[0].Revoked != page.Items[0].Revoked || again.Items[0].Uses != 1 {
		t.Fatalf("non-idempotent revocation: %+v", again)
	}
	if !m.execute(t, "delegate", f.args(), func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
		t.Fatal("account preference waived new data sharing")
	}
	callWorkTest(t, m, first.MCP, "get_item", map[string]any{}).data(t)
}

func TestWorkDelegationLimitsAndLateApproval(t *testing.T) {
	t.Parallel()
	f := newWorkDelegationFixture(t)
	m := f.m
	f.authorize(t)
	if err := m.a.store.SaveDelegationPreferences(m.identity.User.ID, DelegationPreferences{AutoDelegate: true, IncludeRemote: true}); err != nil {
		t.Fatal(err)
	}
	limit := agentWorkHumanRequest{OriginChat: m.origin, OriginTurn: chatmodel.NewID(), Operation: "limit_delegation", Decision: "confirm_each"}
	requireHumanWorkDenied(t, f.workHumanFixture, limit)
	limit.OriginTurn = m.turn
	changed := f.args()
	changed["context"] = "New reference"
	late := m.executeDecision(t, "federation.delegate", changed, func(request chatmodel.ApprovalRequest) chatmodel.ApprovalResponse {
		page := humanWorkResult[workDelegationPage](t, f.workHumanFixture, limit)
		if page.Mode != "confirm_each" || page.Items[0].Active {
			t.Fatalf("limit: %+v", page)
		}
		return chatmodel.ApprovalResponse{Decision: allowWorkTurn}
	})
	if !late.Result.IsError || len(f.page(t).Items) != 1 {
		t.Fatal("late approval bypassed restriction")
	}
	ordinary := f.args()
	delete(ordinary, "work")
	for _, input := range []map[string]any{ordinary, f.args()} {
		if !m.execute(t, "delegate", input, func(request chatmodel.ApprovalRequest) bool {
			if len(request.Decisions) != 0 {
				t.Fatal("offered turn authorization despite confirm_each")
			}
			return false
		}).Result.IsError {
			t.Fatal("confirmed without user")
		}
	}
	limit.Decision = "paused"
	humanWorkResult[workDelegationPage](t, f.workHumanFixture, limit)
	limit.Decision = "confirm_each"
	if p := humanWorkResult[workDelegationPage](t, f.workHumanFixture, limit); p.Mode != "paused" {
		t.Fatal("late request weakened pause")
	}
	for _, input := range []map[string]any{ordinary, f.args()} {
		if !m.execute(t, "delegate", input, nil).Result.IsError {
			t.Fatal("delegated during pause")
		}
	}
}

func TestWorkDelegationTurnLimitCoversRemotePolicy(t *testing.T) {
	t.Parallel()
	m, _, item := remoteWorkSetup(t, &fakeRunner{})
	limit := agentWorkHumanRequest{OriginChat: m.origin, OriginTurn: m.turn, Operation: "limit_delegation", Decision: "confirm_each"}
	if _, err := m.a.agentWorkHuman(t.Context(), m.identity, limit); err != nil {
		t.Fatal(err)
	}
	args := remoteWorkArgs(m, item)
	delete(args, "work")
	out := m.execute(t, "delegate", args, func(request chatmodel.ApprovalRequest) bool {
		if len(request.Decisions) != 0 {
			t.Fatal("remote offered temporary local permission")
		}
		limit.Decision = "paused"
		if _, err := m.a.agentWorkHuman(t.Context(), m.identity, limit); err != nil {
			t.Fatal(err)
		}
		return true
	})
	if !out.Result.IsError || !m.execute(t, "delegate", remoteWorkArgs(m, item), nil).Result.IsError {
		t.Fatal("late remote approval or structured work bypassed pause")
	}
	var count int
	if err := m.b.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_tasks`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("remote tasks: %d %v", count, err)
	}
}

func TestWorkDelegationRevisionAndLifetime(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"revision", "grant", "plan", "turn", "restart", "membership", "mode", "agent", "catalog"} {
		t.Run(change, func(t *testing.T) {
			f := newWorkDelegationFixture(t)
			m := f.m
			f.authorize(t)
			f.worker(t)
			switch change {
			case "revision":
				args := map[string]any{"work_id": f.item.WorkID, "spec_revision": 1, "item_id": f.item.ItemID, "item_revision": 1, "agent": "codex", "required": true, "deliverable": "Different input"}
				callWorkTest(t, m, m.config, "save_item", args).data(t)
				if !m.execute(t, "delegate", f.args(), nil).Result.IsError {
					t.Fatal("stale item admitted")
				}
				f.item.ItemRevision++
			case "membership":
				if _, err := m.a.store.db.Exec(`DELETE FROM project_members WHERE user_id=? AND project_id=?`, m.identity.User.ID, m.project); err != nil {
					t.Fatal(err)
				}
				if _, err := m.a.store.db.Exec(`INSERT INTO project_members(project_id,user_id) VALUES(?,?)`, m.project, m.identity.User.ID); err != nil {
					t.Fatal(err)
				}
			case "mode":
				for _, mode := range []string{"fullAccess", "ask"} {
					if err := m.a.store.saveProjectPermissionMode(m.project, chatmodel.BackendCodex, mode); err != nil {
						t.Fatal(err)
					}
				}
			case "catalog":
				catalog := fixtureCatalog()
				catalog.DefaultModel = "other-model"
				if err := m.a.store.saveAgent(AgentInfo{Backend: chatmodel.BackendCodex, Enabled: true, Installed: true, Catalog: catalog}); err != nil {
					t.Fatal(err)
				}
				testAgent(t, m.a.store)
			case "agent":
				for _, enabled := range []bool{false, true} {
					if err := m.a.store.ConfigureAgent(chatmodel.BackendCodex, enabled, ""); err != nil {
						t.Fatal(err)
					}
				}
			case "grant":
				m.release()
				config, release, err := m.a.agentMCPGrant(t.Context(), m.identity, m.origin, m.turn)
				if err != nil || config == nil {
					t.Fatal(err)
				}
				t.Cleanup(release)
				m.config = config
			case "plan":
				planning := m.a.agentMCPPlanningCallback(m.config, m.turn)
				planning(true)
				planning(false)
			case "turn":
				m.release()
				if err := m.a.store.FinishTurn(m.origin, m.turn, agent.AgentResult{}, nil, chatmodel.StatusStopped); err != nil {
					t.Fatal(err)
				}
				m = newFederationCodeModeFixture(t, m.remoteFixture)
				m.direct = true
			case "restart":
				m.release()
				root := m.a.store.Root()
				if err := m.a.Close(); err != nil {
					t.Fatal(err)
				}
				if err := m.a.store.Close(); err != nil {
					t.Fatal(err)
				}
				store, err := OpenStore(root)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = store.Close() })
				app := NewApp(store, nil, "", "")
				t.Cleanup(func() { _ = app.Close() })
				f.m.a = app
			}
			if p := f.page(t); len(p.Items) != 1 || p.Items[0].Active || p.Items[0].Uses != 1 {
				t.Fatalf("grant restored: %+v", p)
			}
			if change != "restart" && !m.execute(t, "delegate", f.args(), func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
				t.Fatal("old grant waived confirmation")
			}
		})
	}
}
