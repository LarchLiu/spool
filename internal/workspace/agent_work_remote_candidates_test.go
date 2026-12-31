package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func remoteCandidateFixture(t *testing.T) (federationCodeModeFixture, agentWorkCandidateInput, agent.AgentRequest, string) {
	t.Helper()
	return remoteCandidateCheckFixture(t, []agentWorkCheckRequirement{{ID: "smoke", Description: "Compare the exact remote candidate", Sources: []string{"human_confirmed"}}}, nil)
}

func remoteCandidateCheckFixture(t *testing.T, checks []agentWorkCheckRequirement, files map[string]string) (federationCodeModeFixture, agentWorkCandidateInput, agent.AgentRequest, string) {
	t.Helper()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	m, _, item := remoteWorkSetup(t, runner, checks...)
	project, err := m.b.store.Project(m.project)
	if err != nil {
		t.Fatal(err)
	}
	sessionFileGit(t, project.Path, "init", "-b", "remote-candidate")
	writeSessionFile(t, project.Path, "artifact.txt", "original remote artifact")
	writeSessionFile(t, project.Path, "nested/code.txt", "original nested object")
	for path, body := range files {
		writeSessionFile(t, project.Path, path, body)
	}
	sessionFileGit(t, project.Path, "add", ".")
	sessionFileGit(t, project.Path, "commit", "-m", "remote candidate fixture")
	commit := sessionFileGit(t, project.Path, "rev-parse", "HEAD")
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", remoteWorkArgs(m, item), allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	var request agent.AgentRequest
	select {
	case request = <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("远端 Worker 未启动")
	}
	remoteWorkCall(t, m.b, request.MCP, "submit_report", agentWorkReportContent{Status: "ready", Completed: "Prepared the original commit", Candidate: commit, Checks: "Compared original artifact", Evidence: "Original commit claim"}).data(t)
	runner.advance <- struct{}{}
	deadline := time.Now().Add(3 * time.Second)
	for {
		var observed remoteAgentMCPTask
		if err := json.Unmarshal(m.execute(t, "task", map[string]any{"server": m.peer, "task_id": task.ID}, nil).data(t), &observed); err != nil {
			t.Fatal(err)
		}
		if observed.Status == "completed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("远端执行未结束", observed)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return m, agentWorkCandidateInput{Execution: agentWorkExecutionRef{Server: m.peer, TaskID: task.ID, TurnID: task.TurnID}, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: commit}, request, project.Path
}
func TestRemoteWorkCandidateEvidenceAndHumanAcceptance(t *testing.T) {
	t.Parallel()
	m, in, _, directory := remoteCandidateFixture(t)
	writeSessionFile(t, directory, "artifact.txt", "changed active file")
	// 一个代表路径经过真实 HTTP MCP/JS，其余矩阵直接使用生产 dispatcher。
	m.direct = false
	var candidate agentWorkCandidate
	if err := json.Unmarshal(m.executeCapability(t, "work.capture_candidate", in, nil).data(t), &candidate); err != nil || candidate.Remote == nil || candidate.IdentityVerified || !candidate.Immutable || candidate.Verification != "unverified" || candidate.Head != in.Commit {
		t.Fatalf("远端候选冒充本机核验: %+v %v", candidate, err)
	}
	m.direct = true
	for _, capability := range []string{"verify_check", "review_check"} {
		if !remoteWorkCall(t, m.a, m.config, capability, map[string]any{"candidate_id": candidate.ID, "request_id": chatmodel.NewID(), "check_id": "smoke"}).Result.IsError {
			t.Fatal("未协商远端检查被执行", capability)
		}
	}
	var body string
	if err := m.a.store.db.QueryRow(`SELECT body FROM agent_work_candidates WHERE candidate_id=?`, candidate.ID).Scan(&body); err != nil || strings.Contains(body, directory) || strings.Contains(body, "original remote artifact") || strings.Contains(body, "nested/code.txt") {
		t.Fatal("源端收据包含路径或正文", err)
	}
	var retry agentWorkCandidate
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "capture_candidate", in).data(t), &retry); err != nil || retry.ID != candidate.ID {
		t.Fatal("远端重试改写身份", err)
	}
	var reports struct{ Items []agentWorkReport }
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "reports", map[string]any{"server": m.peer, "task_id": in.Execution.TaskID, "turn_id": in.Execution.TurnID}).data(t), &reports); err != nil || len(reports.Items) != 1 {
		t.Fatal("缺少真实远端报告", err)
	}
	var evidence agentWorkEvidence
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "record_evidence", agentWorkEvidenceInput{candidate.ID, chatmodel.NewID(), reports.Items[0].ID, "smoke"}).data(t), &evidence); err != nil || evidence.Source != "worker_claim" || evidence.Verification != "unverified" {
		t.Fatal("远端报告被升级", evidence, err)
	}
	submission := submitCandidateForTest(t, m, candidate, reports.Items[0], chatmodel.NewID())
	review := reviewWorkHostForTest(t, m, submission.ID)
	if review.OrdinaryEligible || review.HumanEligible || review.Checks[0].Status != "missing" {
		t.Fatal("缺失检查仍可接受", review)
	}
	token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	human := m
	human.identity = identity
	f := workHumanFixture{human, token, candidate, submission, directory}
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(review.Version, "passed"))
	review = f.review(t).Review
	if !review.HumanEligible || review.OrdinaryEligible || review.Verification != "unverified" {
		t.Fatal("远端人工确认绕过风险边界", review)
	}
	if !remoteWorkCall(t, m.a, m.config, "decide_candidate", agentWorkDecisionInput{submission.ID, chatmodel.NewID(), review.Version, "accept", "Claim verified remote work"}).Result.IsError {
		t.Fatal("Agent 接受远端未核验身份")
	}
	requireHumanWorkDenied(t, f, f.decision(review, "accept"))
	// 完整原对象重验涵盖未用于报告的文件，不能从活动目录补齐。
	blob := sessionFileGit(t, directory, "rev-parse", in.Commit+":nested/code.txt")
	writeWorkLooseObject(t, directory, blob, "blob", "corrupt nested object")
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "capture_candidate", in).data(t), &retry); err != nil || retry.ID != candidate.ID {
		t.Fatal("重试重放了原对象读取", err)
	}
	requireHumanWorkDenied(t, f, f.decision(review, "accept_unverified"))
	writeWorkLooseObject(t, directory, blob, "blob", "original nested object")
	accepted := humanWorkResult[agentWorkAcceptance](t, f, f.decision(review, "accept_unverified"))
	if accepted.Source != "human_confirmed" || accepted.Review.Verification != "unverified" {
		t.Fatal("风险接受丢失真实来源", accepted)
	}
	remoteWorkCall(t, m.a, m.config, "parent_summary", map[string]any{"server": m.peer, "task_id": in.Execution.TaskID, "turn_id": in.Execution.TurnID, "status": "failed", "reason": "Late failed result"}).data(t)
	if next := f.review(t); next.AcceptanceState == "accepted_unverified" || next.Review.HumanEligible || next.Review.UnresolvedReports == 0 {
		t.Fatal("迟到失败未使旧结论失效", next)
	}
}
func TestRemoteWorkCandidateProtocolScopeAndRevocation(t *testing.T) {
	t.Parallel()
	m, in, _, directory := remoteCandidateFixture(t)
	var candidate agentWorkCandidate
	json.Unmarshal(remoteWorkCall(t, m.a, m.config, "capture_candidate", in).data(t), &candidate)
	if candidate.Remote == nil {
		t.Fatal("缺少远端来源")
	}
	changed := in
	changed.Commit = strings.Repeat("a", 40)
	if !remoteWorkCall(t, m.a, m.config, "capture_candidate", changed).Result.IsError {
		t.Fatal("同请求更换 commit")
	}
	mutable := in
	mutable.RequestID = chatmodel.NewID()
	mutable.Kind = "files"
	mutable.Commit = ""
	mutable.Paths = []string{"artifact.txt"}
	if !remoteWorkCall(t, m.a, m.config, "capture_candidate", mutable).Result.IsError {
		t.Fatal("未协商可变候选")
	}
	if !remoteWorkCall(t, m.a, m.config, "capture_candidate", map[string]any{"execution": in.Execution, "request_id": chatmodel.NewID(), "kind": "git_commit", "commit": in.Commit, "project_id": m.project}).Result.IsError {
		t.Fatal("调用者覆盖目标")
	}
	// 范围变化后可读旧收据，但不能把旧观察写入当前工作。
	project, err := m.b.store.SaveProject(Project{Name: "new private boundary", Path: directory + "/nested"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.b.store.db.Exec(`DELETE FROM project_members WHERE project_id=?`, project.ID); err != nil {
		t.Fatal(err)
	}
	var reports struct{ Items []agentWorkReport }
	json.Unmarshal(remoteWorkCall(t, m.a, m.config, "reports", map[string]any{"server": m.peer, "task_id": in.Execution.TaskID, "turn_id": in.Execution.TurnID}).data(t), &reports)
	if !remoteWorkCall(t, m.a, m.config, "record_evidence", agentWorkEvidenceInput{candidate.ID, chatmodel.NewID(), reports.Items[0].ID, "smoke"}).Result.IsError {
		t.Fatal("新私有边界沿用旧候选")
	}
	// 当前读取权撤销后，不暴露缓存收据；旧授权或重新登录不替代目标成员权限。
	if _, err := m.b.store.db.Exec(`DELETE FROM project_members WHERE project_id=?`, m.project); err != nil {
		t.Fatal(err)
	}
	if !remoteWorkCall(t, m.a, m.config, "evidence", map[string]any{"candidate_id": candidate.ID}).Result.IsError {
		t.Fatal("撤权后仍读取缓存候选")
	}
}
func TestRemoteWorkCandidateUnsupportedProtocolNeverReadsArtifacts(t *testing.T) {
	t.Parallel()
	m, in, _, _ := remoteCandidateFixture(t)
	dial := m.a.federationDial
	key, err := m.b.store.federationKey()
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		var request federationMessage
		if json.Unmarshal(body, &request) != nil {
			t.Fatal("无效签名请求")
		}
		if request.Agent != nil && request.Agent.Operation == federationWorkCandidates {
			if request.Agent.Context != "" || request.Agent.TaskID != "" || request.Agent.WorkShare != nil {
				t.Fatal("探测泄露新字段")
			}
			return (federationMessage{Version: request.Version, From: request.To, To: request.From, Action: request.Action, Nonce: request.Nonce, SentAt: time.Now().UnixMilli(), Active: true, Response: true, Agent: &federationAgentPayload{Operation: request.Agent.Operation, Error: federationUnknownOperation}}).encode(key)
		}
		if request.Agent != nil && request.Agent.Operation == federationWorkCandidate {
			reads++
		}
		return dial(ctx, peer, body)
	}
	if !remoteWorkCall(t, m.a, m.config, "capture_candidate", in).Result.IsError || reads != 0 {
		t.Fatal("未协商端仍读取候选", reads)
	}
	var count int
	if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_candidates`).Scan(&count); err != nil || count != 0 {
		t.Fatal("不支持协议却保存部分候选", count, err)
	}
}

func TestRemoteWorkCandidateResponseAndAuthorityFences(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"malformed", "wrong_item", "source_steering", "source_logout", "peer_generation", "target_membership"} {
		t.Run(scenario, func(t *testing.T) {
			m, in, _, _ := remoteCandidateFixture(t)
			dial := m.a.federationDial
			key, err := m.b.store.federationKey()
			if err != nil {
				t.Fatal(err)
			}
			reached := false
			m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var wire federationMessage
				var input workRemoteCandidateRequest
				if json.Unmarshal(body, &wire) != nil || wire.Agent == nil || wire.Agent.Operation != federationWorkCandidate || json.Unmarshal([]byte(wire.Agent.Context), &input) != nil || input.Operation != "capture" {
					return dial(ctx, peer, body)
				}
				reached = true
				if scenario == "target_membership" {
					if _, err := m.b.store.db.Exec(`DELETE FROM project_members WHERE project_id=?`, m.project); err != nil {
						t.Fatal(err)
					}
				}
				answer, err := dial(ctx, peer, body)
				if err != nil {
					return nil, err
				}
				switch scenario {
				case "source_steering":
					m.a.restrictAgentMCPWrites(m.config, m.turn)
				case "source_logout":
					if err := m.a.store.logout(m.identity.TokenHash); err != nil {
						t.Fatal(err)
					}
				case "peer_generation":
					if err := m.a.store.UpdateFederationPeer(peer); err != nil {
						t.Fatal(err)
					}
				case "malformed", "wrong_item":
					var response federationMessage
					if json.Unmarshal(answer, &response) != nil || response.Agent == nil {
						t.Fatal("缺少签名响应")
					}
					if scenario == "malformed" {
						response.Agent.Result = json.RawMessage(`{"unexpected":true}`)
					} else {
						var receipt workRemoteCandidateReceipt
						if json.Unmarshal(response.Agent.Result, &receipt) != nil {
							t.Fatal("无效原收据")
						}
						receipt.Item.ItemID = chatmodel.NewID()
						response.Agent.Result, _ = json.Marshal(receipt)
					}
					return response.encode(key)
				}
				return answer, nil
			}
			if !remoteWorkCall(t, m.a, m.config, "capture_candidate", in).Result.IsError || !reached {
				t.Fatal("响应或撤权边界未拒绝候选", scenario)
			}
			var count int
			if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_candidates`).Scan(&count); err != nil || count != 0 {
				t.Fatal("失败落下源端部分候选", count, err)
			}
		})
	}
}

func TestRemoteWorkCandidatePendingAndListPages(t *testing.T) {
	t.Parallel()
	m, in, _, _ := remoteCandidateFixture(t)
	runner := m.b.runner.(*agentTaskMessageTestRunner)
	var first agentWorkCandidate
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "capture_candidate", in).data(t), &first); err != nil {
		t.Fatal(err)
	}
	firstSubmission := submitCandidateForTest(t, m, first, readyCandidateReport(t, m, first), chatmodel.NewID())
	for range 33 {
		var item agentWorkItem
		if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_item", map[string]any{"work_id": first.WorkID, "spec_revision": first.SpecRevision, "deliverable": "Review another remote artifact", "required": true, "server": m.peer, "project_id": m.project, "agent": "codex"}).data(t), &item); err != nil {
			t.Fatal(err)
		}
		var task remoteAgentMCPTask
		if err := json.Unmarshal(m.execute(t, "delegate", remoteWorkArgs(m, item), allowFederationCodeMode).data(t), &task); err != nil {
			t.Fatal(err)
		}
		select {
		case <-runner.started:
		case <-time.After(3 * time.Second):
			t.Fatal("远端 Worker 未启动")
		}
		runner.advance <- struct{}{}
		input := in
		input.Execution.TaskID, input.Execution.TurnID, input.RequestID = task.ID, task.TurnID, chatmodel.NewID()
		var candidate agentWorkCandidate
		if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "capture_candidate", input).data(t), &candidate); err != nil {
			t.Fatal(err)
		}
		submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	}
	batch, err := m.a.pendingWorkAcceptance(t.Context(), delegationTestGrant(m.a, m.config), true)
	if err != nil || batch.Count != 34 || len(batch.Items) != 8 || !batch.Remind {
		t.Fatalf("完整远端集合遗漏或提醒越界: %+v %v", batch, err)
	}
	var count int
	if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_acceptance_handoff_candidates WHERE origin_chat=?`, m.origin).Scan(&count); err != nil || count != 34 {
		t.Fatal("交回记录遗漏后页", count, err)
	}
	token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	human := m
	human.identity = identity
	f := workHumanFixture{human, token, first, firstSubmission, ""}
	var after int64
	seen := map[string]bool{}
	for {
		page := humanWorkResult[struct {
			Items []agentWorkSubmission `json:"items"`
			Next  int64                 `json:"next"`
		}](t, f, agentWorkHumanRequest{OriginChat: m.origin, Operation: "list", After: after})
		for _, submission := range page.Items {
			if seen[submission.ID] {
				t.Fatal("分页重复提交")
			}
			seen[submission.ID] = true
		}
		if page.Next == 0 {
			break
		}
		if page.Next <= after {
			t.Fatal("分页游标未前进")
		}
		after = page.Next
	}
	if len(seen) != 34 {
		t.Fatal("人工列表遗漏后页", len(seen))
	}
}

func TestRemoteWorkCandidateLostReceiptRetryKeepsOriginalObjects(t *testing.T) {
	t.Parallel()
	m, in, _, directory := remoteCandidateFixture(t)
	dial := m.a.federationDial
	m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		var wire federationMessage
		var input workRemoteCandidateRequest
		if json.Unmarshal(body, &wire) == nil && wire.Agent != nil && wire.Agent.Operation == federationWorkCandidate && json.Unmarshal([]byte(wire.Agent.Context), &input) == nil && input.Operation == "capture" {
			if _, err := dial(ctx, peer, body); err != nil {
				return nil, err
			}
			return nil, errors.New("Candidate response unavailable")
		}
		return dial(ctx, peer, body)
	}
	if !remoteWorkCall(t, m.a, m.config, "capture_candidate", in).Result.IsError {
		t.Fatal("丢失响应被当作成功")
	}
	var targetID string
	if err := m.b.store.db.QueryRow(`SELECT candidate_id FROM agent_work_remote_candidates`).Scan(&targetID); err != nil {
		t.Fatal(err)
	}
	blob := sessionFileGit(t, directory, "rev-parse", in.Commit+":nested/code.txt")
	writeWorkLooseObject(t, directory, blob, "blob", "corrupt after original capture")
	m.a.federationDial = dial
	var candidate agentWorkCandidate
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "capture_candidate", in).data(t), &candidate); err != nil || candidate.ID != targetID || candidate.IdentityVerified {
		t.Fatal("重试重新采集或升级原事实", candidate, err)
	}
	var count int
	if err := m.b.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_remote_candidates`).Scan(&count); err != nil || count != 1 {
		t.Fatal("重试生成新候选", count, err)
	}
}

func TestRemoteWorkCandidateConflictingTaskStatusIsDurable(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"failed", "running"} {
		t.Run(status, func(t *testing.T) {
			m, in, _, _ := remoteCandidateFixture(t)
			var candidate agentWorkCandidate
			if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "capture_candidate", in).data(t), &candidate); err != nil {
				t.Fatal(err)
			}
			submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
			dial := m.a.federationDial
			key, err := m.b.store.federationKey()
			if err != nil {
				t.Fatal(err)
			}
			m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				answer, err := dial(ctx, peer, body)
				if err != nil {
					return nil, err
				}
				var wire, response federationMessage
				if json.Unmarshal(body, &wire) == nil && wire.Agent != nil && wire.Agent.Operation == "task" && wire.Agent.TaskID == in.Execution.TaskID {
					if json.Unmarshal(answer, &response) != nil || response.Agent == nil {
						t.Fatal("缺少任务签名响应")
					}
					var task remoteAgentTask
					if json.Unmarshal(response.Agent.Result, &task) != nil {
						t.Fatal("无效任务响应")
					}
					task.Status = status
					response.Agent.Result, _ = json.Marshal(task)
					return response.encode(key)
				}
				return answer, nil
			}
			if !remoteWorkCall(t, m.a, m.config, "review_candidate", map[string]any{"submission_id": submission.ID}).Result.IsError {
				t.Fatal("冲突事实沿用 completed")
			}
			var original, issue string
			if err := m.a.store.db.QueryRow(`SELECT last_status,query_issue FROM agent_delegation_executions WHERE task_id=? AND turn_id=?`, in.Execution.TaskID, in.Execution.TurnID).Scan(&original, &issue); err != nil || original != "completed" || issue != "remote_execution_status_conflict" {
				t.Fatal("原终态被改写或冲突未持久保存", original, issue, err)
			}
		})
	}
}
