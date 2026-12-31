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
	"time"

	chatmodel "spool/internal/model"
)

func workJSTestRequirement() agentWorkCheckRequirement {
	return agentWorkCheckRequirement{ID: "prices", Description: "Calculate prices using committed rates", Sources: []string{"host_verified"}, Verifier: workJSTestVerifier,
		Test: &workJSTestSpec{Path: "tests/prices.js", Files: []string{"rates.json"}, Cases: []workJSTestCase{{"2", "6"}, {"5", "15"}}}}
}

const priceTest = `if (globalThis.used || typeof process !== "undefined" || typeof fetch !== "undefined" || typeof expected !== "undefined" || Object.keys(files).join() !== "rates.json") throw Error("bad environment");
globalThis.used = true;
return String(Number(input) * JSON.parse(files["rates.json"]).rate);`

func workJSTestFixture(t *testing.T, script, format string) (federationCodeModeFixture, agentWorkCandidate, string) {
	t.Helper()
	m, base, dir := workGitCheckFixture(t, &fakeRunner{}, format, workJSTestRequirement())
	writeSessionFile(t, dir, "tests/prices.js", script)
	writeSessionFile(t, dir, "rates.json", `{"rate":3,"private":"do not copy this"}`)
	sessionFileGit(t, dir, "add", ".")
	sessionFileGit(t, dir, "commit", "-m", "price test")
	in := base.Request
	in.Commit, in.RequestID = sessionFileGit(t, dir, "rev-parse", "HEAD"), chatmodel.NewID()
	return m, captureCandidateForTest(t, m, in), dir
}

func workJSVerify(t *testing.T, m federationCodeModeFixture, in agentWorkHostCheckInput, decide func(chatmodel.ApprovalRequest) bool) agentWorkHostCheck {
	t.Helper()
	var receipt agentWorkHostCheck
	if err := json.Unmarshal(m.executeCapability(t, "work.verify_check", in, decide).data(t), &receipt); err != nil || receipt.Request != in || receipt.Test == nil {
		t.Fatalf("宿主测试收据错误: %+v %v", receipt, err)
	}
	return receipt
}

func TestWorkJSTestExactCommitAndMCP(t *testing.T) {
	t.Parallel()
	m, candidate, dir := workJSTestFixture(t, priceTest, "sha1")
	writeSessionFile(t, dir, "tests/prices.js", `throw Error("not the candidate")`)
	writeSessionFile(t, dir, "rates.json", `{"rate":123}`)
	sessionFileGit(t, dir, "add", ".")
	replacement := sessionFileGit(t, dir, "commit-tree", sessionFileGit(t, dir, "write-tree"), "-m", "replacement")
	sessionFileGit(t, dir, "replace", candidate.Head, replacement)
	in := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "prices"}
	m.direct = false
	var approvalID string
	receipt := workJSVerify(t, m, in, func(request chatmodel.ApprovalRequest) bool {
		approvalID = request.ID
		if request.Kind != "permission" || request.ReviewState == "parent" || strings.Contains(request.Detail, "do not copy") {
			t.Fatal("未使用限域人工确认")
		}
		for _, text := range []string{candidate.ID, candidate.Head, candidate.Tree, "tests/prices.js", "rates.json", `"expected":"15"`, fmt.Sprintf("%x", sha256.Sum256([]byte(priceTest)))} {
			if !strings.Contains(request.Detail, text) {
				t.Fatal("审批缺少确切范围", text)
			}
		}
		return true
	})
	m.direct = true
	if receipt.Status != "passed" || receipt.Source != "host_verified" || receipt.Verification != "verified" || receipt.Test.ApprovalID != approvalID || !receipt.completeJSTest(workJSTestRequirement()) || receipt.CheckedTurn != m.turn || receipt.Head != candidate.Head || receipt.Tree != candidate.Tree {
		t.Fatalf("沙箱没有按冻结合同完成: %+v %+v", receipt, receipt.Test)
	}
	for i, text := range []string{`"6"`, `"15"`} {
		if receipt.Test.Cases[i].OutputDigest != fmt.Sprintf("%x", sha256.Sum256([]byte(text))) {
			t.Fatal("未保留真实输出摘要")
		}
	}
	var stored string
	if err := m.a.store.db.QueryRow(`SELECT body FROM agent_work_host_checks WHERE host_check_id=?`, receipt.ID).Scan(&stored); err != nil || strings.Contains(stored, "do not copy") || strings.Contains(stored, "globalThis") || strings.Contains(stored, dir) {
		t.Fatal("收据泄露脚本或文件内容", err)
	}
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	review := reviewWorkHostForTest(t, m, submission.ID)
	if !slices.Contains(submission.HostCheckIDs, receipt.ID) || !review.OrdinaryEligible || review.Checks[0].ConfirmedBy != "" || review.Checks[0].EvidenceID != receipt.ID {
		t.Fatalf("批准被冒充为人工检查或未满足检查: %+v", review)
	}
	decision := agentWorkDecisionInput{submission.ID, chatmodel.NewID(), review.Version, "accept", "Exact prices tested"}
	token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	f := workHumanFixture{m, token, candidate, submission, dir}
	f.m.identity = identity
	// commit 和 tree 仍在，后续数据对象损坏时，两个接受入口均不可只凭旧收据通过。
	blob := receipt.Test.Artifacts[1].Object
	writeWorkLooseObject(t, dir, blob, "blob", `{"rate":123}`)
	if !remoteWorkCall(t, m.a, m.config, "decide_candidate", decision).Result.IsError {
		t.Fatal("对象内容变化后仍采信旧测试")
	}
	requireHumanWorkDenied(t, f, f.decision(review, "accept"))
	requireHumanWorkDenied(t, f, f.decision(review, "accept_unverified"))
	writeWorkLooseObject(t, dir, blob, "blob", `{"rate":3,"private":"do not copy this"}`)
	remoteWorkCall(t, m.a, m.config, "decide_candidate", decision).data(t)
	// 同一提交的同一审阅版本只能决定一次。用新的显式提交验证人工接受。
	f.submission = submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	humanWorkResult[agentWorkAcceptance](t, f, f.decision(f.review(t).Review, "accept"))
	if err := os.Rename(filepath.Join(dir, ".git"), filepath.Join(dir, "owned-git")); err != nil {
		t.Fatal(err)
	}
	if retry := workJSVerify(t, m, in, nil); retry.ID != receipt.ID || retry.ResultRef != receipt.ResultRef {
		t.Fatal("重复执行了已结算请求")
	}
}

func TestWorkJSTestFailureSurvivesRecapture(t *testing.T) {
	t.Parallel()
	m, candidate, _ := workJSTestFixture(t, `if(input==="2") return "6"; return "PASS";`, "sha256")
	in := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "prices"}
	failed := workJSVerify(t, m, in, func(chatmodel.ApprovalRequest) bool { return true })
	if failed.Status != "failed" || failed.Source != "host_verified" || failed.Reason != "test_output_mismatch" || len(failed.Test.Cases) != 2 || failed.Test.Cases[0].Status != "passed" || failed.Test.Cases[1].Exit != "returned" {
		t.Fatalf("自述 PASS 掩盖了不符: %+v", failed)
	}
	capture := candidate.Request
	capture.RequestID = chatmodel.NewID()
	other := captureCandidateForTest(t, m, capture)
	for _, c := range []agentWorkCandidate{candidate, other} {
		submission := submitCandidateForTest(t, m, c, readyCandidateReport(t, m, c), chatmodel.NewID())
		review := reviewWorkHostForTest(t, m, submission.ID)
		if review.OrdinaryEligible || review.HumanEligible || review.Checks[0].EvidenceID != failed.ID || !slices.Contains(review.Reasons, "failed_host_check") {
			t.Fatalf("重采集丢失已知失败: %+v", review)
		}
	}
}

func TestWorkJSTestSandboxExits(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ script, expected, exit, status string }{
		{`return input;`, "<\n>&中\u2028", "returned", "passed"},
		{`return 6;`, "6", "returned", "failed"},
		{`return "\uD800";`, "�", "returned", "failed"},
		{`throw Error("JavaScript execution time limit exceeded");`, "PASS", "exception", "failed"},
		{`try {await api.call("work.save_spec");} catch {} return "PASS";`, "PASS", "forbidden_call", "failed"},
		{`return new Promise(()=>{});`, "PASS", "unverified", "unverified"},
		{`for(;;){}`, "PASS", "timeout", "unverified"},
	} {
		result := executeWorkJSCase(t.Context(), []workReviewFile{{Content: tc.script}}, 1, workJSTestCase{tc.expected, tc.expected})
		if result.Exit != tc.exit || result.Status != tc.status {
			t.Errorf("%q: %+v", tc.script, result)
		}
	}
}

func TestWorkJSTestAuthorizationAndBounds(t *testing.T) {
	t.Parallel()
	m, candidate, dir := workJSTestFixture(t, priceTest, "sha1")
	if err := m.a.store.SaveDelegationPreferences(m.identity.User.ID, DelegationPreferences{AutoDelegate: true, ParentReview: true}); err != nil {
		t.Fatal(err)
	}
	in := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "prices"}
	if !m.executeCapability(t, "work.verify_check", in, func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
		t.Fatal("用户拒绝后仍执行")
	}
	for _, key := range []string{"path", "cases", "command", "approval_id", "test"} {
		if !m.executeCapability(t, "work.verify_check", map[string]any{"candidate_id": candidate.ID, "request_id": in.RequestID, "check_id": "prices", key: "override"}, nil).Result.IsError {
			t.Fatal("接受了临时覆盖", key)
		}
	}
	mutable := captureCandidateForTest(t, m, agentWorkCandidateInput{RequestID: chatmodel.NewID(), Execution: candidate.Request.Execution, Kind: "files", Paths: []string{"tests/prices.js"}})
	if !m.executeCapability(t, "work.verify_check", agentWorkHostCheckInput{mutable.ID, chatmodel.NewID(), "prices"}, nil).Result.IsError {
		t.Fatal("可变目录冒充不可变产物")
	}
	for _, change := range []func(*agentWorkCheckRequirement){
		func(c *agentWorkCheckRequirement) { c.Verifier = workGitTreeVerifier },
		func(c *agentWorkCheckRequirement) { c.Test = nil },
		func(c *agentWorkCheckRequirement) { c.Test.Path = "../test.js" },
		func(c *agentWorkCheckRequirement) { c.Test.Files = []string{c.Test.Path} },
		func(c *agentWorkCheckRequirement) { c.Test.Files = []string{".git/config"} },
		func(c *agentWorkCheckRequirement) { c.Test.Cases = nil },
		func(c *agentWorkCheckRequirement) { c.Test.Cases[1] = c.Test.Cases[0] },
		func(c *agentWorkCheckRequirement) { c.Test.Cases[0].Expected = strings.Repeat("中", 200) },
		func(c *agentWorkCheckRequirement) { c.Sources = []string{"human_confirmed"} },
	} {
		c := workJSTestRequirement()
		change(&c)
		if validateWorkChecks([]agentWorkCheckRequirement{c}) == nil {
			t.Fatalf("接受非法合同: %+v", c)
		}
	}
	if !m.executeCapability(t, "work.verify_check", in, func(chatmodel.ApprovalRequest) bool {
		if _, err := m.a.store.db.Exec(`UPDATE users SET disabled=1 WHERE id=?`, m.identity.User.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := m.a.store.db.Exec(`UPDATE users SET disabled=0 WHERE id=?`, m.identity.User.ID); err != nil {
			t.Fatal(err)
		}
		return true
	}).Result.IsError {
		t.Fatal("迟到的批准绕过撤权")
	}
	blob := sessionFileGit(t, dir, "rev-parse", candidate.Head+":rates.json")
	writeWorkLooseObject(t, dir, blob, "blob", `{"rate":3}`)
	if !m.executeCapability(t, "work.verify_check", in, nil).Result.IsError {
		t.Fatal("未经核对的数据进入运行器")
	}
	var n int
	if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_host_checks`).Scan(&n); err != nil || n != 0 {
		t.Fatal("准入失败却生成收据", n, err)
	}
}

func TestWorkJSTestRunningInterruptionAndLease(t *testing.T) {
	t.Parallel()
	m, candidate, _ := workJSTestFixture(t, priceTest, "sha1")
	in := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "prices"}
	workJSVerify(t, m, in, func(chatmodel.ApprovalRequest) bool { return true })
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	prior := reviewWorkHostForTest(t, m, submission.ID)
	if !prior.OrdinaryEligible {
		t.Fatal("缺少先前通过证据")
	}
	// 停在真实审批和持久准入之后，确定性验证并发重试与撤权，不依赖脚本运行速度。
	in.RequestID = chatmodel.NewID()
	m.a.agentMCP.mu.Lock()
	grant := *m.a.agentMCP.grants[tokenHash(m.config.Token)]
	m.a.agentMCP.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan struct{})
	var value any
	var err error
	go func() {
		defer close(done)
		_, value, err = m.a.prepareWorkHostCheck(context.WithValue(ctx, codeModeApprovalGrantKey{}, grant), grant, in)
	}()
	defer func() { cancel(); <-done }()
	f := adminCodeModeFixture{app: m.a, grant: grant, user: m.identity.User}
	answerAdminApproval(t, f, waitAdminApproval(t, f))
	<-done
	if err != nil {
		t.Fatal(err)
	}
	run := value.(*workJSTestRun)
	running := workJSVerify(t, m, in, nil)
	before := reviewWorkHostForTest(t, m, submission.ID)
	if running.ID != run.check.ID || running.State != "running" || before.Version == prior.Version || before.HumanEligible || before.OrdinaryEligible || !slices.Contains(before.Reasons, "host_check_running") {
		t.Fatalf("重复准入或沿用了旧通过: %+v", before)
	}
	if !remoteWorkCall(t, m.a, m.config, "decide_candidate", agentWorkDecisionInput{submission.ID, chatmodel.NewID(), prior.Version, "accept", "Old approval"}).Result.IsError {
		t.Fatal("旧版本绕过运行中检查")
	}
	m.a.restrictAgentMCPWrites(m.config, m.turn)
	if _, err := m.a.runWorkJSTest(ctx, grant, run); err == nil {
		t.Fatal("撤权后仍结算")
	}
	var stored string
	var interrupted agentWorkHostCheck
	if err := m.a.store.db.QueryRow(`SELECT body FROM agent_work_host_checks WHERE host_check_id=?`, running.ID).Scan(&stored); err != nil || json.Unmarshal([]byte(stored), &interrupted) != nil || interrupted.State != "interrupted" || interrupted.Status != "unverified" || interrupted.ResultRef != "" {
		t.Fatal("中断后保留了通过", stored, err)
	}
	if after := reviewWorkHostForTest(t, m, submission.ID); after.HumanEligible || after.Checks[0].Status == "passed" {
		t.Fatal("恢复了被中断检查取代的旧通过")
	}
	body, _ := json.Marshal(running)
	if _, err := m.a.store.db.Exec(`UPDATE agent_work_host_checks SET body=? WHERE host_check_id=?`, string(body), running.ID); err != nil {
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
	if err := store.db.QueryRow(`SELECT body FROM agent_work_host_checks WHERE host_check_id=?`, running.ID).Scan(&stored); err != nil || stored != string(body) {
		t.Fatal("未获得租约就修改了收据", err)
	}
	service, err := openServiceWithStore(store, serviceAdministration)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	app := NewApp(store, nil, "", "")
	t.Cleanup(func() { _ = app.Close() })
	history, err := app.agentWorkHuman(t.Context(), m.identity, agentWorkHumanRequest{OriginChat: m.origin, Operation: "host_checks", SubmissionID: submission.ID})
	data, _ := json.Marshal(history)
	var page struct{ Items []agentWorkHostCheck }
	if err != nil || json.Unmarshal(data, &page) != nil || len(page.Items) != 2 || page.Items[0].Status != "passed" || page.Items[1].ID != running.ID || page.Items[1].State != "interrupted" || page.Items[1].Reason != "host_restarted" || page.Items[1].Source != "host_observed" {
		t.Fatalf("恢复历史错误: %s %v", data, err)
	}
}
