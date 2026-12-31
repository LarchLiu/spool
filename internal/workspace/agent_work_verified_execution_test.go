package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

func remoteSubmissionWithChecks(t *testing.T, m federationCodeModeFixture, candidate agentWorkCandidate) agentWorkSubmission {
	t.Helper()
	var reports struct{ Items []agentWorkReport }
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "reports", map[string]any{"server": m.peer, "task_id": candidate.Request.Execution.TaskID, "turn_id": candidate.Request.Execution.TurnID}).data(t), &reports); err != nil || len(reports.Items) == 0 {
		t.Fatal("缺少真实执行报告", err)
	}
	return submitCandidateForTest(t, m, candidate, reports.Items[0], chatmodel.NewID())
}

func TestRemoteWorkVerifiedProjectCommand(t *testing.T) {
	root := workCommandDockerFixture(t)
	check := workCommandRequirement()
	m, in, _, directory := remoteCandidateCheckFixture(t, []agentWorkCheckRequirement{check}, map[string]string{"artifact.txt": "Private artifact PASS text", "test.sh": "exit 0"})
	var candidate agentWorkCandidate
	json.Unmarshal(m.executeCapability(t, "work.capture_candidate", in, nil).data(t), &candidate)
	cleanupCommandFixture(t, m)
	writeSessionFile(t, directory, "artifact.txt", "wrong active file")
	m.direct = false
	receipt := commandReceipt(t, m, agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), check.ID}, allowFederationCodeMode)
	m.direct = true
	if receipt.Status != "passed" || !receipt.completeCommand(check) || !validWorkInputProof(receipt.RemoteInputs, candidate) || receipt.Command.ExitCode == nil || *receipt.Command.ExitCode != 0 {
		t.Fatalf("远端候选未使用源宿主固定快照: %+v", receipt)
	}
	submission := remoteSubmissionWithChecks(t, m, candidate)
	review := reviewWorkHostForTest(t, m, submission.ID)
	if !review.OrdinaryEligible || review.Verification != "host_verified" {
		t.Fatal("项目检查未赋予同候选普通资格", review)
	}
	m.executeCapability(t, "work.decide_candidate", agentWorkDecisionInput{submission.ID, chatmodel.NewID(), review.Version, "accept", "Reviewed exact command evidence"}, nil).data(t)
	var body string
	if err := m.a.store.db.QueryRow(`SELECT body FROM agent_work_host_checks WHERE host_check_id=?`, receipt.ID).Scan(&body); err != nil || strings.Contains(body, root) || strings.Contains(body, directory) || strings.Contains(body, "Private artifact") {
		t.Fatal("远端命令收据泄露输入", err)
	}
}

func TestRemoteWorkVerifiedProjectCommandCleanup(t *testing.T) {
	root := workCommandDockerFixture(t)
	check := workCommandRequirement()
	m, in, _, _ := remoteCandidateCheckFixture(t, []agentWorkCheckRequirement{check}, map[string]string{"artifact.txt": "Private artifact PASS text", "test.sh": "exit 0"})
	candidate := captureCandidateForTest(t, m, in)
	cleanupCommandFixture(t, m)
	writeSessionFile(t, root, "uncertain", "")
	receipt := commandReceipt(t, m, agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), check.ID}, allowFederationCodeMode)
	if receipt.State != "cleanup_unconfirmed" || receipt.Command.CleanupConfirmed {
		t.Fatal("未留下待确认清理", receipt)
	}
	if err := os.Remove(filepath.Join(root, "uncertain")); err != nil {
		t.Fatal(err)
	}
	var stopped agentWorkHostCheck
	if err := json.Unmarshal(m.executeCapability(t, "work.stop_check", map[string]string{"host_check_id": receipt.ID}, allowFederationCodeMode).data(t), &stopped); err != nil {
		t.Fatal(err)
	}
	if stopped.ID != receipt.ID || !stopped.Command.CleanupConfirmed {
		t.Fatal("远端候选的源宿主检查未清理", stopped)
	}
}

func TestRemoteWorkVerifiedIndependentNativeReview(t *testing.T) {
	localSessionHomes(t)
	for _, key := range []string{"OPENAI_BASE_URL", "CODEX_OPENAI_BASE_URL", "CHATGPT_BASE_URL", "CODEX_CHATGPT_BASE_URL"} {
		t.Setenv(key, "")
	}
	fixture := agentfixture.New(t)
	writeSessionFile(t, fixture.Directory, "fixture-config.json", `{"model_provider":"openai","openai_base_url":"https://api.openai.com/v1","model_providers":{}}`)
	writeSessionFile(t, fixture.Directory, "fixture-applied-permissions.json", `{"modelProvider":"openai","thread":{"id":"native-session-123","modelProvider":"openai","ephemeral":true,"turns":[]}}`)
	writeSessionFile(t, fixture.Directory, "fixture-structured-response.json", reviewPass)
	cli := newTestRunner(t)
	cli.ConfigureBinaries(map[chatmodel.Backend]string{chatmodel.BackendCodex: fixture.Binary})
	runner := &workReviewRunner{AgentRunner: cli, native: true, response: reviewPass}
	check := independentContentRequirement()
	m, in, _, directory := remoteCandidateCheckFixture(t, []agentWorkCheckRequirement{check}, nil)
	var candidate agentWorkCandidate
	json.Unmarshal(m.executeCapability(t, "work.capture_candidate", in, nil).data(t), &candidate)
	m.a.runner = runner
	if err := m.a.store.saveAgent(AgentInfo{Backend: chatmodel.BackendCodex, Enabled: true, Installed: true}); err != nil {
		t.Fatal(err)
	}
	writeSessionFile(t, directory, "artifact.txt", "NOT THE CANDIDATE")
	m.direct = false
	request := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), check.ID}
	receipt := workReviewForTest(t, m, request, allowFederationCodeMode)
	m.direct = true
	if receipt.Status != "passed" || receipt.Source != "independent_review" || receipt.NativeSession != "native-session-123" || receipt.NativeTurn == "" || !validWorkInputProof(receipt.RemoteInputs, candidate) || len(runner.requests) != 1 {
		t.Fatalf("独立审核没有真实原生执行和源宿主输入证明: %+v (%v)", receipt, runner.nativeErr)
	}
	if strings.Contains(runner.requests[0].Prompt, "NOT THE CANDIDATE") || !strings.Contains(runner.requests[0].Prompt, "original remote artifact") {
		t.Fatal("审核使用活动文件或遗漏冻结输入")
	}
	submission := remoteSubmissionWithChecks(t, m, candidate)
	review := reviewWorkHostForTest(t, m, submission.ID)
	if !review.OrdinaryEligible || review.Verification != "independent_review" {
		t.Fatal("独立审核未绑定普通资格", review)
	}
	m.executeCapability(t, "work.decide_candidate", agentWorkDecisionInput{submission.ID, chatmodel.NewID(), review.Version, "accept", "Reviewed exact independent evidence"}, nil).data(t)
	if retry := workReviewForTest(t, m, request, nil); retry.ID != receipt.ID || len(runner.requests) != 1 {
		t.Fatal("重试重新外发或运行审核")
	}
}
