package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

func independentContentRequirement() agentWorkCheckRequirement {
	return agentWorkCheckRequirement{ID: "content", Description: "Review the contents of both artifacts", Sources: []string{"independent_review"}, Verifier: workContentReviewer, ReviewPaths: []string{"artifact.txt", "nested/code.txt"}}
}

const reviewPass = `{"status":"passed","basis":"Both artifacts contain the required information.","paths":["nested/code.txt","artifact.txt"]}`

type workReviewRunner struct {
	agent.AgentRunner
	native    bool
	nativeErr error
	response  string
	requests  []agent.AgentRequest
	afterSend func(context.Context, agent.AgentResult)
}

func (r *workReviewRunner) Run(ctx context.Context, req agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	r.requests = append(r.requests, req)
	if r.native {
		result, err := r.AgentRunner.Run(ctx, req, emit)
		r.nativeErr = err
		return result, err
	}
	result := agent.AgentResult{SessionID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Text: r.response, Model: "fixture-model"}
	if err := emit(agent.AgentEvent{Type: "session", SessionID: result.SessionID}); err != nil {
		return result, err
	}
	if err := req.BeforeTranscript(ctx); err != nil {
		return result, err
	}
	if err := emit(agent.AgentEvent{Type: "turn", TurnID: result.TurnID}); err != nil {
		return result, err
	}
	if r.afterSend != nil {
		r.afterSend(ctx, result)
	}
	return result, ctx.Err()
}

func workReviewForTest(t *testing.T, m federationCodeModeFixture, in agentWorkHostCheckInput, decide func(chatmodel.ApprovalRequest) bool) agentWorkIndependentReview {
	t.Helper()
	var result agentWorkIndependentReview
	if err := json.Unmarshal(m.executeCapability(t, "work.review_check", in, decide).data(t), &result); err != nil {
		t.Fatal(err)
	}
	if result.Request != in || !chatmodel.ValidID(result.ID) {
		t.Fatalf("收据归属错误: %+v", result)
	}
	return result
}

func approveContentReview(chatmodel.ApprovalRequest) bool { return true }

func TestWorkIndependentReviewNativeCodexAndMCP(t *testing.T) {
	localSessionHomes(t)
	for _, key := range []string{"OPENAI_BASE_URL", "CODEX_OPENAI_BASE_URL", "CHATGPT_BASE_URL", "CODEX_CHATGPT_BASE_URL"} {
		t.Setenv(key, "")
	}
	fixture := agentfixture.New(t)
	// 子进程从私有夹具目录读取配置，审核工作目录保持为空。
	writeSessionFile(t, fixture.Directory, "fixture-config.json", `{"model_provider":"openai","openai_base_url":"https://api.openai.com/v1","model_providers":{}}`)
	writeSessionFile(t, fixture.Directory, "fixture-applied-permissions.json", `{"modelProvider":"openai","thread":{"id":"native-session-123","modelProvider":"openai","ephemeral":true,"turns":[]}}`)
	writeSessionFile(t, fixture.Directory, "fixture-structured-response.json", reviewPass)
	cli := newTestRunner(t)
	cli.ConfigureBinaries(map[chatmodel.Backend]string{chatmodel.BackendCodex: fixture.Binary})
	runner := &workReviewRunner{AgentRunner: cli, native: true, response: reviewPass}
	m, candidate, directory := workGitCheckFixture(t, runner, "sha1", independentContentRequirement())
	m.direct = false
	writeSessionFile(t, directory, "artifact.txt", "NOT THE CANDIDATE")
	sessionFileGit(t, directory, "add", "artifact.txt")
	replacement := sessionFileGit(t, directory, "commit-tree", sessionFileGit(t, directory, "write-tree"), "-m", "replacement")
	sessionFileGit(t, directory, "replace", candidate.Head, replacement)
	in := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "content"}
	receipt := workReviewForTest(t, m, in, func(approval chatmodel.ApprovalRequest) bool {
		if approval.Kind != "permission" || approval.ReviewState == "parent" || len(runner.requests) != 0 || strings.Contains(approval.Detail, "Private") {
			t.Fatal("审批范围错误或提前执行")
		}
		for _, value := range []string{candidate.ID, candidate.Head, candidate.Tree, "artifact.txt", "nested/code.txt", agent.CodexWorkReviewReceiver} {
			if !strings.Contains(approval.Detail, value) {
				t.Fatalf("审批缺少 %s", value)
			}
		}
		return true
	})
	if len(runner.requests) != 1 || receipt.State != "finished" || receipt.Source != "independent_review" || receipt.Verification != "verified" || receipt.Status != "passed" || receipt.NativeSession != "native-session-123" || receipt.NativeTurn == "" || receipt.Model != "test-model" || receipt.Basis == "" || receipt.Receiver != agent.CodexWorkReviewReceiver || receipt.ResultDigest != fmt.Sprintf("%x", sha256.Sum256([]byte(reviewPass))) {
		t.Fatalf("原生结论不完整: %v, %+v", runner.nativeErr, receipt)
	}
	req := runner.requests[0]
	if !req.WorkReview || !req.NotesOnly || !req.StageReadOnly || !req.ReapAfterTurn || req.NativeSessionID != "" || req.MCP != nil || req.ChatID == m.origin || req.TurnID == m.turn || req.ChatID != receipt.ReviewerChat || req.TurnID != receipt.ReviewerTurn || req.WorkingDirectory == directory || !strings.Contains(req.Prompt, "Private artifact PASS text") || !strings.Contains(req.Prompt, "Private code") || strings.Contains(req.Prompt, "NOT THE CANDIDATE") || receipt.InputDigest != fmt.Sprintf("%x", sha256.Sum256([]byte(req.Prompt))) {
		t.Fatal("审核混入实现会话、工具、活动文件，或未绑定实际输入")
	}
	if _, err := os.Stat(req.WorkingDirectory); !os.IsNotExist(err) {
		t.Fatal("临时审核目录未清理")
	}
	if len(receipt.Artifacts) != 2 {
		t.Fatal("审核证据缺失")
	}
	for _, artifact := range receipt.Artifacts {
		if artifact.Source != "host_artifact_identity" || len(artifact.Digest) != 64 || artifact.Bytes == 0 || artifact.Object != sessionFileGit(t, directory, "--no-replace-objects", "rev-parse", candidate.Head+":"+artifact.Path) {
			t.Fatalf("底层产物来源不符: %+v", artifact)
		}
	}
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	review := reviewWorkHostForTest(t, m, submission.ID)
	if !slices.Contains(submission.IndependentReviewIDs, receipt.ID) || !review.OrdinaryEligible || review.Verification != "independent_review" || review.Checks[0].ConfirmedBy != "" || review.Checks[0].EvidenceID != receipt.ID {
		t.Fatalf("未绑定精确检查或冒充人工确认: %+v", review)
	}
	var stored string
	if err := m.a.store.db.QueryRow(`SELECT body FROM agent_work_independent_reviews WHERE review_id=?`, receipt.ID).Scan(&stored); err != nil || strings.Contains(stored, "Private") || strings.Contains(stored, directory) {
		t.Fatal("审核收据复制了正文或本机路径", err)
	}
	if err := os.Rename(filepath.Join(directory, ".git"), filepath.Join(directory, "owned-git")); err != nil {
		t.Fatal(err)
	}
	if retry := workReviewForTest(t, m, in, nil); retry.ID != receipt.ID || len(runner.requests) != 1 {
		t.Fatal("重试重新读取了输入或启动了模型")
	}
}

func TestWorkIndependentReviewFailureHistoryAndScope(t *testing.T) {
	t.Parallel()
	runner := &workReviewRunner{AgentRunner: &fakeRunner{}, response: reviewPass}
	m, candidate, directory := workGitCheckFixture(t, runner, "sha256", independentContentRequirement(), agentWorkCheckRequirement{ID: "tests", Description: "Actual test evidence", Sources: []string{"host_verified"}})
	if err := m.a.store.SaveDelegationPreferences(m.identity.User.ID, DelegationPreferences{AutoDelegate: true, ParentReview: true}); err != nil {
		t.Fatal(err)
	}
	in := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "content"}
	if !m.executeCapability(t, "work.review_check", in, func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError || len(runner.requests) != 0 {
		t.Fatal("用户拒绝后仍启动了执行")
	}
	for _, bad := range []any{map[string]any{"candidate_id": candidate.ID, "request_id": in.RequestID, "check_id": "content", "review_paths": []string{"artifact.txt"}}, agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "tests"}} {
		if !m.executeCapability(t, "work.review_check", bad, nil).Result.IsError {
			t.Fatal("临时缩小范围或更换检查方法")
		}
	}
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	prior := reviewWorkHostForTest(t, m, submission.ID)
	pass := workReviewForTest(t, m, in, approveContentReview)
	review := reviewWorkHostForTest(t, m, submission.ID)
	if pass.Status != "passed" || review.Version == prior.Version || review.OrdinaryEligible || review.Checks[1].Status != "missing" || review.Checks[0].Status != "passed" {
		t.Fatalf("审核错误地替代了其他检查: %+v", review)
	}
	runner.response = strings.Replace(reviewPass, "passed", "failed", 1)
	in.RequestID = chatmodel.NewID()
	failed := workReviewForTest(t, m, in, approveContentReview)
	runner.response = reviewPass
	in.RequestID = chatmodel.NewID()
	workReviewForTest(t, m, in, approveContentReview)
	capture := candidate.Request
	capture.RequestID = chatmodel.NewID()
	other := captureCandidateForTest(t, m, capture)
	next := submitCandidateForTest(t, m, other, readyCandidateReport(t, m, other), chatmodel.NewID())
	for _, id := range []string{submission.ID, next.ID} {
		blocked := reviewWorkHostForTest(t, m, id)
		if blocked.Checks[0].Status != "failed" || blocked.Checks[0].EvidenceID != failed.ID || !slices.Contains(blocked.Reasons, "failed_independent_review") {
			t.Fatalf("重试或重采集抹掉了失败: %+v", blocked)
		}
	}
	type page struct {
		Items []agentWorkIndependentReview
		Next  int64
	}
	var first page
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "independent_reviews", map[string]any{"candidate_id": candidate.ID}).data(t), &first); err != nil || len(first.Items) != 2 || first.Next == 0 || first.Items[1].ID != failed.ID {
		t.Fatal("分页丢失审核历史", err)
	}
	token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	m.identity = identity
	f := workHumanFixture{m, token, candidate, submission, directory}
	m.release()
	last := humanWorkResult[page](t, f, agentWorkHumanRequest{OriginChat: m.origin, Operation: "independent_reviews", SubmissionID: submission.ID, After: first.Next})
	if len(last.Items) != 1 || last.Next != 0 || last.Items[0].Request != in || f.review(t).IndependentReviews == nil || !remoteWorkCall(t, m.a, m.config, "review_check", in).Result.IsError || len(runner.requests) != 3 {
		t.Fatal("人工历史读取恢复了 grant 或重复执行")
	}
	requireHumanWorkDenied(t, f, map[string]any{"origin_chat": m.origin, "operation": "independent_reviews", "submission_id": submission.ID, "status": "passed"})
}

func TestWorkIndependentReviewRunningRetryRevocationAndRestart(t *testing.T) {
	t.Parallel()
	runner := &workReviewRunner{AgentRunner: &fakeRunner{}, response: reviewPass}
	m, candidate, _ := workGitCheckFixture(t, runner, "sha1", independentContentRequirement())
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	in := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "content"}
	workReviewForTest(t, m, in, approveContentReview)
	prior := reviewWorkHostForTest(t, m, submission.ID)
	if !prior.OrdinaryEligible {
		t.Fatal("独立内容审核未满足唯一的必需检查")
	}
	in.RequestID = chatmodel.NewID()
	var running agentWorkIndependentReview
	var reserved string
	runner.afterSend = func(ctx context.Context, native agent.AgentResult) {
		// 首次调用还在等待模型时，同一请求已可直接读取，且不能产生第二次审批或执行。
		body, _ := json.Marshal(in)
		var response federationCodeModeResponse
		retry := testCodeModeCapability(ctx, m.a, m.config, "work.review_check", body)
		if json.Unmarshal(retry.Body.Bytes(), &response) != nil || json.Unmarshal(response.Result.Structured.Result, &running) != nil || running.State != "running" || running.NativeSession != native.SessionID || running.NativeTurn != native.TurnID {
			t.Errorf("运行中重试未命中占位: %s", retry.Body)
		}
		if err := m.a.store.db.QueryRow(`SELECT body FROM agent_work_independent_reviews WHERE request_id=?`, in.RequestID).Scan(&reserved); err != nil {
			t.Error(err)
		}
		args, _ := json.Marshal(map[string]string{"submission_id": submission.ID})
		check := testCodeModeCapability(ctx, m.a, m.config, "work.review_candidate", args)
		var review agentWorkReview
		if json.Unmarshal(check.Body.Bytes(), &response) != nil || json.Unmarshal(response.Result.Structured.Result, &review) != nil || review.Version == prior.Version || review.OrdinaryEligible || review.HumanEligible || !slices.Contains(review.Reasons, "independent_review_running") {
			t.Errorf("已有通过结论不能绕过运行中的审核: %s", check.Body)
		}
		m.a.restrictAgentMCPWrites(m.config, m.turn)
		<-ctx.Done()
	}
	if !m.executeCapability(t, "work.review_check", in, approveContentReview).Result.IsError || len(runner.requests) != 2 {
		t.Fatal("撤权未取消当前审核")
	}
	var interrupted agentWorkIndependentReview
	var body string
	retained := func(receipt agentWorkIndependentReview) bool {
		return receipt.ID == running.ID && receipt.NativeSession == running.NativeSession && receipt.NativeTurn == running.NativeTurn &&
			receipt.State == "interrupted" && receipt.Status == "unverified" && receipt.Verification == "unverified" && receipt.Source == "host_observed" && receipt.Basis == "" && receipt.ResultDigest == ""
	}
	if err := m.a.store.db.QueryRow(`SELECT body FROM agent_work_independent_reviews WHERE request_id=?`, in.RequestID).Scan(&body); err != nil || json.Unmarshal([]byte(body), &interrupted) != nil || !retained(interrupted) {
		t.Fatalf("撤权后仍采信结论: %s %v", body, err)
	}
	if after := reviewWorkHostForTest(t, m, submission.ID); after.HumanEligible || after.OrdinaryEligible || after.Checks[0].Status == "passed" {
		t.Fatal("中断审核恢复了旧通过结论")
	}
	// 恢复为崩溃时真实的占位快照，再通过正常入口打开数据库。
	if _, err := m.a.store.db.Exec(`UPDATE agent_work_independent_reviews SET state='running',body=? WHERE review_id=?`, reserved, running.ID); err != nil {
		t.Fatal(err)
	}
	root := m.a.store.Root()
	m.release()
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
	var state string
	if err := store.db.QueryRow(`SELECT state FROM agent_work_independent_reviews WHERE review_id=?`, running.ID).Scan(&state); err != nil || state != "running" {
		t.Fatal("未获得运行租约就修改了审核", state, err)
	}
	service, err := openServiceWithStore(store, serviceAdministration)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	app := NewApp(store, nil, "", "")
	t.Cleanup(func() { _ = app.Close() })
	history, err := app.agentWorkHuman(t.Context(), m.identity, agentWorkHumanRequest{OriginChat: m.origin, Operation: "independent_reviews", SubmissionID: submission.ID})
	data, _ := json.Marshal(history)
	var page struct{ Items []agentWorkIndependentReview }
	if err != nil || json.Unmarshal(data, &page) != nil || len(page.Items) != 2 || page.Items[0].Status != "passed" || !retained(page.Items[1]) || page.Items[1].Reason != "host_restarted" {
		t.Fatalf("重启后历史错误: %s %v", data, err)
	}
	if !remoteWorkCall(t, app, m.config, "review_check", in).Result.IsError {
		t.Fatal("历史复活了旧授权")
	}
}

func TestWorkIndependentReviewRechecksScopeBeforeSendingAndSettling(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"approval", "result"} {
		t.Run(phase, func(t *testing.T) {
			runner := &workReviewRunner{AgentRunner: &fakeRunner{}, response: reviewPass}
			m, candidate, _ := workGitCheckFixture(t, runner, "sha1", independentContentRequirement())
			revoke := func() {
				if _, err := m.a.store.db.Exec(`UPDATE agents SET body=json_set(body,'$.enabled',json('false')) WHERE backend='codex'`); err != nil {
					t.Error(err)
				}
			}
			if phase == "result" {
				runner.afterSend = func(context.Context, agent.AgentResult) { revoke() }
			}
			in := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "content"}
			response := m.executeCapability(t, "work.review_check", in, func(chatmodel.ApprovalRequest) bool {
				if phase == "approval" {
					revoke()
				}
				return true
			})
			if !response.Result.IsError || phase == "approval" && len(runner.requests) != 0 || phase == "result" && len(runner.requests) != 1 {
				t.Fatal("撤销后仍执行或采信审核")
			}
			if phase == "result" {
				prior := workReviewForTest(t, m, in, nil)
				if prior.State != "interrupted" || prior.Basis != "" || prior.Verification != "unverified" || len(runner.requests) != 1 {
					t.Fatal("重试复活了中断执行")
				}
			}
		})
	}
}

func TestWorkIndependentReviewRejectsRestoredAuthority(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"approval", "result"} {
		for _, change := range []string{"user", "parent_membership", "target_membership", "reviewer", "unrelated"} {
			t.Run(phase+"/"+change, func(t *testing.T) {
				runner := &workReviewRunner{AgentRunner: &fakeRunner{}, response: reviewPass}
				m, candidate, _ := workGitCheckFixture(t, runner, "sha1", independentContentRequirement())
				// 分离父项目与候选项目，分别验证两者的单调撤权代次。
				parent := testProject(t, m.a.store, m.identity.User)
				if _, err := m.a.store.db.Exec(`UPDATE sessions SET project_id=? WHERE id=?`, parent.ID, m.origin); err != nil {
					t.Fatal(err)
				}
				exec := func(query string, args ...any) {
					t.Helper()
					if _, err := m.a.store.db.Exec(query, args...); err != nil {
						t.Error(err)
					}
				}
				restore := func() {
					switch change {
					case "user":
						exec(`UPDATE users SET disabled=1 WHERE id=?`, m.identity.User.ID)
						exec(`UPDATE users SET disabled=0 WHERE id=?`, m.identity.User.ID)
					case "parent_membership", "target_membership":
						project := m.project
						if change == "parent_membership" {
							project = parent.ID
						}
						exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, project, m.identity.User.ID)
						exec(`INSERT INTO project_members(project_id,user_id) VALUES(?,?)`, project, m.identity.User.ID)
					case "reviewer":
						exec(`UPDATE agents SET body=json_set(body,'$.enabled',json('false')) WHERE backend='codex'`)
						exec(`UPDATE agents SET body=json_set(body,'$.enabled',json('true')) WHERE backend='codex'`)
					case "unrelated":
						// 无工具审核不依赖其他审核者或项目的原生权限模式。
						exec(`UPDATE agents SET body=json_set(body,'$.enabled',json('false')) WHERE backend='claude'`)
						exec(`UPDATE agents SET body=json_set(body,'$.enabled',json('true')) WHERE backend='claude'`)
						for _, mode := range []string{"fullAccess", "ask"} {
							if err := m.a.store.saveProjectPermissionMode(m.project, chatmodel.BackendCodex, mode); err != nil {
								t.Error(err)
							}
						}
					}
				}
				var native agent.AgentResult
				if phase == "result" {
					runner.afterSend = func(_ context.Context, result agent.AgentResult) {
						native = result
						restore()
					}
				}
				in := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "content"}
				response := m.executeCapability(t, "work.review_check", in, func(chatmodel.ApprovalRequest) bool {
					if phase == "approval" {
						restore()
					}
					return true
				})
				if change == "unrelated" {
					var receipt agentWorkIndependentReview
					if err := json.Unmarshal(response.data(t), &receipt); err != nil || receipt.State != "finished" || receipt.Status != "passed" || receipt.Verification != "verified" || len(runner.requests) != 1 {
						t.Fatal("无关授权变化阻止了独立审核", err)
					}
					return
				}
				if !response.Result.IsError {
					t.Fatal("撤权再恢复后沿用了旧批准或采信了迟到结论")
				}
				if phase == "approval" {
					var count int
					if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_independent_reviews WHERE request_id=?`, in.RequestID).Scan(&count); err != nil || count != 0 || len(runner.requests) != 0 {
						t.Fatal("准入失败仍生成收据或调用审核者", count, err)
					}
				} else {
					prior := workReviewForTest(t, m, in, nil)
					if prior.State != "interrupted" || prior.Status != "unverified" || prior.Verification != "unverified" || prior.Source != "host_observed" || prior.Basis != "" || prior.ResultDigest != "" || prior.NativeSession != native.SessionID || prior.NativeTurn != native.TurnID || len(runner.requests) != 1 {
						t.Fatalf("撤权后仍采信结论、丢失原生事实或重试重新执行: %+v", prior)
					}
				}
				// 恢复后的新请求仍可重新确认；旧快照不能跨请求造成永久拒绝。
				runner.afterSend = nil
				in.RequestID = chatmodel.NewID()
				fresh := workReviewForTest(t, m, in, approveContentReview)
				expected := 1
				if phase == "result" {
					expected = 2
				}
				if fresh.State != "finished" || fresh.Status != "passed" || fresh.Verification != "verified" || len(runner.requests) != expected {
					t.Fatal("恢复授权后未重新确认并执行新审核")
				}
			})
		}
	}
}

func TestWorkIndependentReviewRejectsIncompleteOutput(t *testing.T) {
	requirement := independentContentRequirement()
	for _, output := range []string{"PASS", reviewPass + " {}", strings.Replace(reviewPass, `"status":`, `"status":"failed","status":`, 1), strings.Replace(reviewPass, `"basis":`, `"extra":1,"basis":`, 1), strings.Replace(reviewPass, `"nested/code.txt",`, "", 1), strings.Replace(reviewPass, `nested/code.txt`, `artifact.txt`, 1), strings.Replace(reviewPass, "Both", strings.Repeat("界", 200), 1)} {
		r := agentWorkIndependentReview{NativeSession: "review-session", NativeTurn: "review-turn"}
		settleWorkContentReview(&r, requirement, agent.AgentResult{SessionID: r.NativeSession, TurnID: r.NativeTurn, Text: output})
		if r.Source != "" || r.Verification == "verified" {
			t.Fatal("不完整输出被当成结论")
		}
	}
	for _, result := range []agent.AgentResult{{Text: reviewPass}, {Text: reviewPass, SessionID: "review-session", TurnID: "different-turn"}, {Text: reviewPass, SessionID: "review-session", TurnID: "review-turn", Parts: []chatmodel.Part{{Cut: 1}}}, {Text: reviewPass, SessionID: "review-session", TurnID: "review-turn", Parts: []chatmodel.Part{{Kind: "tool_use"}}}} {
		r := agentWorkIndependentReview{NativeSession: "review-session", NativeTurn: "review-turn"}
		settleWorkContentReview(&r, requirement, result)
		if r.Source != "" {
			t.Fatal("缺失原生事实或不完整输入被升级为审核")
		}
	}
}

func TestWorkIndependentReviewInputBoundaries(t *testing.T) {
	t.Parallel()
	for _, paths := range [][]string{nil, {"../a"}, {".env"}, {"nested/.git/HEAD"}, {"a//b"}, {"a", "a"}, {"/outside"}, {"a\\b"}} {
		requirement := independentContentRequirement()
		requirement.ReviewPaths = paths
		if validateWorkChecks([]agentWorkCheckRequirement{requirement}) == nil {
			t.Fatalf("非法路径被接纳: %v", paths)
		}
	}
	for _, scenario := range []string{"binary", "oversize", "private", "git_symlink", "mutable", "stale"} {
		t.Run(scenario, func(t *testing.T) {
			runner := &workReviewRunner{AgentRunner: &fakeRunner{}, response: reviewPass}
			m, candidate, directory := workGitCheckFixture(t, runner, "sha1", independentContentRequirement())
			input := candidate.Request
			input.RequestID = chatmodel.NewID()
			switch scenario {
			case "private":
				if _, err := m.a.store.SaveProject(Project{Name: "Private nested", Path: filepath.Join(directory, "nested")}); err != nil {
					t.Fatal(err)
				}
			case "mutable":
				input.Kind, input.Commit, input.Paths = "files", "", []string{"artifact.txt"}
				candidate = captureCandidateForTest(t, m, input)
			case "stale":
				remoteWorkCall(t, m.a, m.config, "save_spec", map[string]any{"work_id": candidate.WorkID, "revision": candidate.SpecRevision, "goal": "New goal", "scope": "Project artifacts", "acceptance": "New requirements"}).data(t)
			default:
				if scenario == "git_symlink" {
					blob := sessionFileGit(t, directory, "rev-parse", candidate.Head+":nested/code.txt")
					sessionFileGit(t, directory, "update-index", "--add", "--cacheinfo", "120000,"+blob+",artifact.txt")
				} else {
					body := "a\x00b"
					if scenario == "oversize" {
						body = strings.Repeat("a", 32<<10)
					}
					writeSessionFile(t, directory, "artifact.txt", body)
					sessionFileGit(t, directory, "add", "artifact.txt")
				}
				sessionFileGit(t, directory, "commit", "-m", "invalid review candidate")
				input.Commit = sessionFileGit(t, directory, "rev-parse", "HEAD")
				candidate = captureCandidateForTest(t, m, input)
			}
			if !m.executeCapability(t, "work.review_check", agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "content"}, nil).Result.IsError || len(runner.requests) != 0 {
				t.Fatal("不完整、受保护或过期的候选被发送")
			}
		})
	}
}
