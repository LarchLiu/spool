package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func workCommandRequirement() agentWorkCheckRequirement {
	return agentWorkCheckRequirement{ID: "build", Description: "Test the exact committed project", Sources: []string{"host_verified"}, Verifier: workCommandVerifier, Command: &workCommandSpec{Image: "sha256:" + strings.Repeat("a", 64), Argv: []string{"/bin/sh", "/source/test.sh"}}}
}

// 使用真实 subprocess 和生产 dispatcher，但不连接真实 Docker 或外部服务。
// 此夹具不验证真实内核挂载，不能把受控 CLI 结果宣称为真实容器集成验收。
func workCommandDockerFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(filepath.Join(home, ".docker", "run"), 0700); err != nil {
		t.Fatal(err)
	}
	// Unix socket 的 bind 地址有独立长度限制；在当前 owned run root 绑定后移动，夹具 CLI 不连接它。
	short, err := os.MkdirTemp(os.Getenv("SPOOL_RUN_ROOT"), "d-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(short) })
	socket := filepath.Join(short, "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := os.Rename(socket, filepath.Join(home, ".docker", "run", "docker.sock")); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf(`#!/bin/sh
set -eu
root=%q
shift 2
printf '%%s\n' "$*" >> "$root/calls"
case "$1" in
 info)
  engine=fixture-engine; [ ! -f "$root/runtime" ] || engine=other-engine
  limits=true; [ ! -f "$root/no-limits" ] || limits=false
  printf '{"ID":"%%s","ServerVersion":"1","OSType":"linux","MemoryLimit":%%s,"SwapLimit":%%s,"PidsLimit":%%s,"CpuCfsQuota":%%s,"CpuCfsPeriod":%%s}\n' "$engine" "$limits" "$limits" "$limits" "$limits" "$limits";;
 image) volumes=0; [ ! -f "$root/bad-image" ] || volumes=1; printf 'sha256:%s|linux|%%s\n' "$volumes";;
 run)
  next=''; cid=''; name=''
  for arg in "$@"; do
   case "$next" in cid) cid=$arg;; name) name=$arg;; esac; next=''
   case "$arg" in --cidfile) next=cid;; --name) next=name;; type=bind,src=*) source=${arg#type=bind,src=}; source=${source%%,dst=/source,readonly};; esac
  done
  if [ -f "$root/creation-pending" ]; then : > "$cid"; exit 125; fi
  id=${name#spool-work-check-}; printf '%%s%%s' "$id" "$id" > "$cid"
  body=''; IFS= read -r body < "$source/artifact.txt" || true
  [ "$body" = 'Private artifact PASS text' ] || exit 88
  printf 'started' > "$root/started"
  while [ -f "$root/hold" ]; do sleep 0.05; done
  if [ -f "$root/overflow" ]; then dd if=/dev/zero bs=1024 count=1025 2>/dev/null; fi
  if [ -f "$root/repeat-output" ]; then printf 'private command output\nprivate command output\n'; else printf 'private command output'; fi
  [ ! -f "$root/fail" ] || exit 1;;
 container)
  case "$2" in
   inspect)
    [ ! -f "$root/creation-pending" ] || exit 1
    case "$*" in
     *'{{json .State}}'*) code=0; [ ! -f "$root/fail" ] || code=1; printf '{"Running":false,"Status":"exited","ExitCode":%%s,"Error":""}' "$code";;
     *) for arg in "$@"; do ref=$arg; done
        case "$ref" in spool-work-check-*) id=${ref#spool-work-check-};; *) id=${ref%%????????????????????????????????};; esac
        owner=$id; [ ! -f "$root/foreign-container" ] || owner=unrelated
        printf '%%s%%s|/spool-work-check-%%s|%%s' "$id" "$id" "$id" "$owner";;
    esac;;
   rm) [ ! -f "$root/uncertain" ] || exit 1;;
   ls) [ ! -f "$root/uncertain" ] || printf 'still-running\n';;
  esac;;
 *) exit 125;;
esac
`, root, strings.Repeat("a", 64))
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return root
}
func commandReceipt(t *testing.T, m federationCodeModeFixture, in agentWorkHostCheckInput, approve func(chatmodel.ApprovalRequest) bool) agentWorkHostCheck {
	t.Helper()
	var receipt agentWorkHostCheck
	if err := json.Unmarshal(m.executeCapability(t, "work.verify_check", in, approve).data(t), &receipt); err != nil || receipt.Command == nil {
		t.Fatalf("项目检查收据: %+v %v", receipt, err)
	}
	return receipt
}
func cleanupCommandFixture(t *testing.T, m federationCodeModeFixture) {
	t.Helper()
	t.Cleanup(func() {
		rows, err := m.a.store.db.Query(`SELECT directory FROM agent_work_command_runs`)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			var directory string
			if rows.Scan(&directory) == nil && strings.HasPrefix(filepath.Base(directory), "spool-work-command-") {
				_ = os.RemoveAll(directory)
			}
		}
	})
}
func TestWorkCommandRepeatedLogsDoNotManufactureProgress(t *testing.T) {
	root := workCommandDockerFixture(t)
	m, candidate, _ := workGitCheckFixture(t, &fakeRunner{}, "sha1", workCommandRequirement())
	cleanupCommandFixture(t, m)
	first := commandReceipt(t, m, agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "build"}, allowFederationCodeMode)
	if first.Status != "passed" || first.Command.ProgressDigest == "" {
		t.Fatalf("missing command progress receipt: %+v", first)
	}
	workProgressForTest(t, m, "native-parent")
	baseline := workProgressStateForTest(t, m, candidate.ItemID)
	if err := os.WriteFile(filepath.Join(root, "repeat-output"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 2; n++ {
		receipt := commandReceipt(t, m, agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "build"}, allowFederationCodeMode)
		if receipt.Status != "passed" || receipt.Command.OutputDigest == first.Command.OutputDigest || receipt.Command.OutputBytes <= first.Command.OutputBytes || receipt.Command.ProgressDigest != first.Command.ProgressDigest {
			t.Fatalf("normalization rewrote exact output identity or retained duplicate lines: %+v", receipt)
		}
		batch := workProgressForTest(t, m, "native-parent")
		want := ""
		if n == 2 {
			want = "replan"
		}
		state := workProgressStateForTest(t, m, candidate.ItemID)
		if batch.State != want || state.Fingerprint != baseline.Fingerprint || state.UnchangedRoundTrips != n {
			t.Fatalf("repeated command output manufactured progress at %d: %+v %+v", n, batch, state)
		}
	}
}

func TestWorkCommandExactSnapshotAndAcceptance(t *testing.T) {
	root := workCommandDockerFixture(t)
	m, candidate, directory := workGitCheckFixture(t, &fakeRunner{}, "sha1", workCommandRequirement())
	cleanupCommandFixture(t, m)
	writeSessionFile(t, directory, "artifact.txt", "changed active input")
	in := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "build"}
	m.direct = false
	receipt := commandReceipt(t, m, in, func(request chatmodel.ApprovalRequest) bool {
		for _, text := range []string{candidate.ID, candidate.Head, candidate.Tree, workCommandRequirement().Command.Image, "/source/test.sh", "READ ONLY", workCommandEnvironment} {
			if !strings.Contains(request.Detail, text) {
				t.Fatal("审批缺少冻结范围", text)
			}
		}
		if strings.Contains(request.Detail, "Private artifact") {
			t.Fatal("审批复制候选正文")
		}
		return true
	})
	m.direct = true
	if receipt.Status != "passed" || !receipt.completeCommand(workCommandRequirement()) || !receipt.Command.CleanupConfirmed || receipt.Command.ExitCode == nil || *receipt.Command.ExitCode != 0 {
		t.Fatalf("未完成精确检查: %+v", receipt)
	}
	calls, err := os.ReadFile(filepath.Join(root, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--cidfile", "--label " + workCommandOwnerLabel + "=", "--log-driver=none", "--pull=never", "--network=none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--user=65534:65534", "--memory=512m", "--pids-limit=64", "dst=/source,readonly", "--entrypoint /bin/sh", "container inspect", "container rm --force"} {
		if !strings.Contains(string(calls), flag) {
			t.Fatal("缺少执行或清理边界", flag)
		}
	}
	var body string
	if err := m.a.store.db.QueryRow(`SELECT body FROM agent_work_host_checks WHERE host_check_id=?`, receipt.ID).Scan(&body); err != nil || strings.Contains(body, "private command output") || strings.Contains(body, directory) || strings.Contains(body, root) {
		t.Fatal("收据泄露内容或路径", err)
	}
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	review := reviewWorkHostForTest(t, m, submission.ID)
	if !review.OrdinaryEligible || review.Checks[0].ConfirmedBy != "" || !slices.Contains(submission.HostCheckIDs, receipt.ID) {
		t.Fatal("检查未绑定候选或冒充人工", review)
	}
	decision := agentWorkDecisionInput{submission.ID, chatmodel.NewID(), review.Version, "accept", "Verified the exact project command"}
	token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	f := workHumanFixture{m, token, candidate, submission, directory}
	f.m.identity = identity
	blob := sessionFileGit(t, directory, "rev-parse", candidate.Head+":artifact.txt")
	writeWorkLooseObject(t, directory, blob, "blob", "corrupted")
	if !m.executeCapability(t, "work.decide_candidate", decision, nil).Result.IsError {
		t.Fatal("对象损坏仍接受旧检查")
	}
	requireHumanWorkDenied(t, f, f.decision(review, "accept"))
	requireHumanWorkDenied(t, f, f.decision(review, "accept_unverified"))
	writeWorkLooseObject(t, directory, blob, "blob", "Private artifact PASS text")
	m.executeCapability(t, "work.decide_candidate", decision, nil).data(t)
	f.submission = submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	humanWorkResult[agentWorkAcceptance](t, f, f.decision(f.review(t).Review, "accept"))
	if retry := commandReceipt(t, m, in, nil); retry.ID != receipt.ID {
		t.Fatal("重试重跑项目命令")
	}
}
func TestWorkCommandFailureCleanupAndBounds(t *testing.T) {
	root := workCommandDockerFixture(t)
	m, candidate, directory := workGitCheckFixture(t, &fakeRunner{}, "sha1", workCommandRequirement())
	cleanupCommandFixture(t, m)
	in := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "build"}
	if !m.executeCapability(t, "work.verify_check", in, func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
		t.Fatal("未批准仍执行")
	}
	if _, err := os.Stat(filepath.Join(root, "started")); !os.IsNotExist(err) {
		t.Fatal("拒绝后启动检查")
	}
	writeSessionFile(t, root, "fail", "")
	writeSessionFile(t, root, "uncertain", "")
	failed := commandReceipt(t, m, in, func(chatmodel.ApprovalRequest) bool { return true })
	if failed.Status != "failed" || failed.Command.CleanupConfirmed || failed.State != "cleanup_unconfirmed" {
		t.Fatal("未确认停止掩盖已知失败", failed)
	}
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	review := reviewWorkHostForTest(t, m, submission.ID)
	if review.HumanEligible || !slices.Contains(review.Reasons, "host_check_stop_unconfirmed") {
		t.Fatal("丢失停止责任", review)
	}
	if err := os.Remove(filepath.Join(root, "uncertain")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "fail")); err != nil {
		t.Fatal(err)
	}
	// 不同 commit 的新检查通过也不能遮住旧候选未确认的停止。
	writeSessionFile(t, directory, "nested/code.txt", "new committed code")
	sessionFileGit(t, directory, "add", ".")
	sessionFileGit(t, directory, "commit", "-m", "new command candidate")
	capture := candidate.Request
	capture.RequestID, capture.Commit = chatmodel.NewID(), sessionFileGit(t, directory, "rev-parse", "HEAD")
	next := captureCandidateForTest(t, m, capture)
	commandReceipt(t, m, agentWorkHostCheckInput{next.ID, chatmodel.NewID(), "build"}, func(chatmodel.ApprovalRequest) bool { return true })
	nextSubmission := submitCandidateForTest(t, m, next, readyCandidateReport(t, m, next), chatmodel.NewID())
	if nextReview := reviewWorkHostForTest(t, m, nextSubmission.ID); nextReview.HumanEligible || !slices.Contains(nextReview.Reasons, "host_check_stop_unconfirmed") {
		t.Fatal("新候选清除了旧停止责任", nextReview)
	}
	calls, err := os.ReadFile(filepath.Join(root, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	stopInput := map[string]any{"host_check_id": failed.ID}
	if !m.executeCapability(t, "work.stop_check", stopInput, func(chatmodel.ApprovalRequest) bool { return false }).Result.IsError {
		t.Fatal("未批准仍停止检查")
	}
	after, err := os.ReadFile(filepath.Join(root, "calls"))
	if err != nil || string(after) != string(calls) {
		t.Fatal("拒绝后仍执行清理", err)
	}
	m.executeCapability(t, "work.stop_check", stopInput, func(chatmodel.ApprovalRequest) bool { return true }).data(t)
	if !reviewWorkHostForTest(t, m, nextSubmission.ID).OrdinaryEligible {
		t.Fatal("明确清理后仍阻断不同产物")
	}
	in.RequestID = chatmodel.NewID()
	commandReceipt(t, m, in, func(chatmodel.ApprovalRequest) bool { return true })
	if reviewWorkHostForTest(t, m, submission.ID).Checks[0].Status != "failed" {
		t.Fatal("新通过清除旧失败")
	}
	for _, spec := range []*workCommandSpec{{Image: "alpine:latest", Argv: []string{"/bin/true"}}, {Image: workCommandRequirement().Command.Image, Argv: []string{"sh"}}, {Image: workCommandRequirement().Command.Image, Argv: []string{"/bin/sh", "bad\x00arg"}}} {
		check := workCommandRequirement()
		check.Command = spec
		if validateWorkChecks([]agentWorkCheckRequirement{check}) == nil {
			t.Fatal("接受未冻结或无效命令", spec)
		}
	}
	if !m.executeCapability(t, "work.verify_check", map[string]any{"candidate_id": candidate.ID, "request_id": chatmodel.NewID(), "check_id": "build", "argv": []string{"/bin/true"}}, nil).Result.IsError {
		t.Fatal("调用者替换命令")
	}
}
func TestWorkCommandRunningRetryAndRevocation(t *testing.T) {
	root := workCommandDockerFixture(t)
	m, candidate, directory := workGitCheckFixture(t, &fakeRunner{}, "sha1", workCommandRequirement())
	cleanupCommandFixture(t, m)
	in := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "build"}
	commandReceipt(t, m, in, func(chatmodel.ApprovalRequest) bool { return true })
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	prior := reviewWorkHostForTest(t, m, submission.ID)
	if !prior.OrdinaryEligible {
		t.Fatal("缺少初始通过", prior)
	}
	in.RequestID = chatmodel.NewID()
	writeSessionFile(t, root, "hold", "")
	if err := os.Remove(filepath.Join(root, "started")); err != nil {
		t.Fatal(err)
	}
	m.a.agentMCP.mu.Lock()
	grant := *m.a.agentMCP.grants[tokenHash(m.config.Token)]
	m.a.agentMCP.mu.Unlock()
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), codeModeApprovalGrantKey{}, grant))
	defer cancel()
	var value any
	var err error
	prepared := make(chan struct{})
	go func() { defer close(prepared); _, value, err = m.a.prepareWorkHostCheck(ctx, grant, in) }()
	f := adminCodeModeFixture{app: m.a, grant: grant, user: m.identity.User}
	answerAdminApproval(t, f, waitAdminApproval(t, f))
	<-prepared
	if err != nil {
		t.Fatal(err)
	}
	run, ok := value.(*workCommandRun)
	if !ok {
		t.Fatalf("未占位: %T", value)
	}
	done := make(chan error, 1)
	finished := make(chan struct{})
	t.Cleanup(func() { cancel(); <-finished })
	go func() { defer close(finished); _, err := m.a.runWorkCommand(ctx, grant, run); done <- err }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(root, "started")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatal("检查未启动")
		}
		time.Sleep(10 * time.Millisecond)
	}
	retry := commandReceipt(t, m, in, nil)
	if retry.State != "running" || retry.ID != run.check.ID {
		t.Fatal("运行中重试重跑", retry)
	}
	if review := reviewWorkHostForTest(t, m, submission.ID); review.HumanEligible || review.Version == prior.Version || review.Checks[0].Status == "passed" {
		t.Fatal("运行中检查允许沿用旧通过", review)
	}
	writeSessionFile(t, directory, "nested/code.txt", "another committed candidate")
	sessionFileGit(t, directory, "add", ".")
	sessionFileGit(t, directory, "commit", "-m", "candidate during command")
	capture := candidate.Request
	capture.RequestID, capture.Commit = chatmodel.NewID(), sessionFileGit(t, directory, "rev-parse", "HEAD")
	next := captureCandidateForTest(t, m, capture)
	nextSubmission := submitCandidateForTest(t, m, next, readyCandidateReport(t, m, next), chatmodel.NewID())
	if review := reviewWorkHostForTest(t, m, nextSubmission.ID); !slices.Contains(review.Reasons, "host_check_running") {
		t.Fatal("新候选隐藏旧运行中检查", review)
	}
	m.a.restrictAgentMCPWrites(m.config, m.turn)
	cancel()
	if err := <-done; err == nil {
		t.Fatal("取消仍发布通过")
	}
	if !m.executeCapability(t, "work.verify_check", in, nil).Result.IsError {
		t.Fatal("撤权后仍可调用写能力")
	}
	var page struct {
		Items []agentWorkHostCheck `json:"items"`
	}
	if err := json.Unmarshal(m.executeCapability(t, "work.host_checks", map[string]any{"candidate_id": candidate.ID}, nil).data(t), &page); err != nil || len(page.Items) != 2 {
		t.Fatalf("撤权后的只读检查历史: %+v %v", page, err)
	}
	retry = page.Items[1]
	if retry.ID != run.check.ID || retry.State != "interrupted" || retry.Status == "passed" || !retry.Command.CleanupConfirmed {
		t.Fatal("未结算取消及清理", retry)
	}
	if review := reviewWorkHostForTest(t, m, submission.ID); review.Checks[0].Status == "passed" {
		t.Fatal("中断后恢复旧通过", review)
	}
	// 在受控夹具中模拟进程来不及结算的持久记录；打开数据库本身不能恢复或清理。
	crashed := run.check
	command := *crashed.Command
	command.CleanupConfirmed = false
	crashed.Command, crashed.State, crashed.ResultRef = &command, "running", ""
	body, _ := json.Marshal(crashed)
	if _, err := m.a.store.db.Exec(`UPDATE agent_work_host_checks SET body=? WHERE host_check_id=?`, string(body), crashed.ID); err != nil {
		t.Fatal(err)
	}
	calls, err := os.ReadFile(filepath.Join(root, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	storeRoot := m.a.store.Root()
	m.release()
	if err := m.a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := m.a.store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(storeRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	var stored string
	if err := store.db.QueryRow(`SELECT body FROM agent_work_host_checks WHERE host_check_id=?`, crashed.ID).Scan(&stored); err != nil || stored != string(body) {
		t.Fatal("未取得租约就修改了记录", err)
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
	if err != nil || json.Unmarshal(data, &page) != nil || len(page.Items) != 2 || page.Items[1].State != "interrupted" || page.Items[1].Command.CleanupConfirmed || page.Items[1].Status == "passed" {
		t.Fatalf("重启丢失检查责任: %s %v", data, err)
	}
	after, err := os.ReadFile(filepath.Join(root, "calls"))
	if err != nil || string(after) != string(calls) {
		t.Fatal("重启自动执行或清理旧容器", err)
	}
}

func TestWorkCommandOutputCopyIsBounded(t *testing.T) {
	for _, name := range []string{"git", "command"} {
		t.Run(name, func(t *testing.T) {
			buffer := &gitOutput{limit: 8}
			var writer io.Writer = buffer
			cancelled := false
			if name == "command" {
				output := &workCommandOutput{gitOutput: *buffer, cancel: func() { cancelled = true }}
				writer, buffer = output, &output.gitOutput
			}
			// 隐去源的 WriterTo，覆盖 io.Copy 的目标 ReadFrom 快捷路径。
			_, err := io.Copy(writer, struct{ io.Reader }{strings.NewReader("123456789")})
			if err != errGitOutputLimit || !buffer.exceeded || buffer.Len() != 8 || name == "command" && !cancelled {
				t.Fatal("复制绕过输出限额或取消", err, buffer.Len(), cancelled)
			}
		})
	}
}

func TestWorkCommandSnapshotDirectoriesAndPermissions(t *testing.T) {
	m, candidate, directory := workGitCheckFixture(t, &fakeRunner{}, "sha1", workCommandRequirement())
	empty := sessionFileGit(t, directory, "mktree")
	blob := sessionFileGit(t, directory, "rev-parse", candidate.Head+":artifact.txt")
	makeTree := func(entries string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", "mktree")
		cmd.Dir, cmd.Stdin = directory, strings.NewReader(entries)
		body, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(body))
	}
	target := workCandidateTarget{Project: Project{ID: m.project, Path: directory}}
	t.Run("complete directories and explicit modes", func(t *testing.T) {
		input := candidate
		input.Tree = makeTree(sessionFileGit(t, directory, "ls-tree", candidate.Head) + "\n040000 tree " + empty + "\tempty\n100755 blob " + blob + "\texecutable\n")
		input.Head = sessionFileGit(t, directory, "commit-tree", input.Tree, "-m", "snapshot directories")
		destination := t.TempDir()
		snapshot, _, err := m.a.workCommandSnapshot(t.Context(), target, input, destination)
		if err != nil {
			t.Fatal(err)
		}
		for path, mode := range map[string]os.FileMode{".": 0755, "empty": 0755, "nested": 0755, "artifact.txt": 0444, "executable": 0555} {
			info, err := os.Stat(filepath.Join(destination, path))
			if err != nil || info.Mode().Perm() != mode {
				t.Fatalf("snapshot mode %s: %v %v", path, info, err)
			}
		}
		observed, _, err := m.a.workCommandSnapshot(t.Context(), target, input, "")
		if err != nil || observed != snapshot {
			t.Fatal("export and acceptance facts differ", observed, snapshot, err)
		}
	})
	t.Run("filesystem aliases fail closed", func(t *testing.T) {
		probe := t.TempDir()
		if err := os.Mkdir(filepath.Join(probe, "Foo"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(probe, "foo"), 0755); !os.IsExist(err) {
			if err != nil {
				t.Fatal(err)
			}
			t.Skip("Filesystem distinguishes case aliases")
		}
		input := candidate
		input.Tree = makeTree("040000 tree " + empty + "\tFoo\n040000 tree " + empty + "\tfoo\n")
		input.Head = sessionFileGit(t, directory, "commit-tree", input.Tree, "-m", "snapshot aliases")
		if _, _, err := m.a.workCommandSnapshot(t.Context(), target, input, t.TempDir()); err == nil {
			t.Fatal("distinct raw tree directories merged in the export")
		}
	})
}

func TestWorkCommandAuthorityRuntimeAndOutputBounds(t *testing.T) {
	for _, scenario := range []string{"bad_image", "active_symlink", "scope_changed", "runtime_changed", "output_limit", "stop_revoked", "resource_limits", "foreign_container", "creation_pending"} {
		t.Run(scenario, func(t *testing.T) {
			root := workCommandDockerFixture(t)
			m, candidate, directory := workGitCheckFixture(t, &fakeRunner{}, "sha1", workCommandRequirement())
			cleanupCommandFixture(t, m)
			in := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "build"}
			if scenario == "stop_revoked" {
				writeSessionFile(t, root, "fail", "")
				writeSessionFile(t, root, "uncertain", "")
				failed := commandReceipt(t, m, in, func(chatmodel.ApprovalRequest) bool { return true })
				calls, err := os.ReadFile(filepath.Join(root, "calls"))
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				done := make(chan struct{})
				t.Cleanup(func() { cancel(); <-done })
				arguments, _ := json.Marshal(map[string]any{"host_check_id": failed.ID})
				go func() {
					defer close(done)
					testCodeModeCapability(ctx, m.a, m.config, "work.stop_check", arguments)
				}()
				m.a.agentMCP.mu.Lock()
				grant := *m.a.agentMCP.grants[tokenHash(m.config.Token)]
				m.a.agentMCP.mu.Unlock()
				approval := waitAdminApproval(t, adminCodeModeFixture{app: m.a, grant: grant, user: m.identity.User})
				m.a.restrictAgentMCPWrites(m.config, m.turn)
				chat, ok := m.a.store.getSession(m.origin)
				if !ok {
					t.Fatal("缺少父聊天")
				}
				status, err := m.a.resolveChatApproval(chat, m.identity.User.ID, approvalInput{ID: approval.ID, TurnID: m.turn, Allow: true})
				if status != http.StatusConflict || err == nil {
					t.Fatal("迟到批准绕过停止操作撤权", status, err)
				}
				cancel()
				<-done
				after, err := os.ReadFile(filepath.Join(root, "calls"))
				if err != nil || string(after) != string(calls) {
					t.Fatal("撤权后仍执行显式清理", err)
				}
				return
			}
			if scenario == "resource_limits" {
				writeSessionFile(t, root, "no-limits", "")
			}
			if scenario == "foreign_container" || scenario == "creation_pending" {
				marker := strings.ReplaceAll(scenario, "_", "-")
				writeSessionFile(t, root, marker, "")
				receipt := commandReceipt(t, m, in, func(chatmodel.ApprovalRequest) bool { return true })
				if receipt.Status != "unverified" || receipt.State != "cleanup_unconfirmed" || receipt.Command.CleanupConfirmed {
					t.Fatal("未确认创建或外来容器被当成已清理", receipt)
				}
				calls, err := os.ReadFile(filepath.Join(root, "calls"))
				if err != nil || strings.Contains(string(calls), "container rm") {
					t.Fatal("未取得拥有容器 ID 就尝试删除", err)
				}
				if scenario == "creation_pending" {
					if err := os.Remove(filepath.Join(root, marker)); err != nil {
						t.Fatal(err)
					}
					// 只有迟到创建的拥有实例实际出现后，明确批准才能解除停止责任。
					m.executeCapability(t, "work.stop_check", map[string]any{"host_check_id": receipt.ID}, func(chatmodel.ApprovalRequest) bool { return true }).data(t)
				} else if !m.executeCapability(t, "work.stop_check", map[string]any{"host_check_id": receipt.ID}, func(chatmodel.ApprovalRequest) bool { return true }).Result.IsError {
					t.Fatal("显式停止删除了非拥有实例")
				}
				return
			}
			if scenario == "bad_image" {
				writeSessionFile(t, root, "bad-image", "")
			}
			if scenario == "active_symlink" {
				if err := os.Remove(filepath.Join(directory, "artifact.txt")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("nested/code.txt", filepath.Join(directory, "artifact.txt")); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "output_limit" {
				writeSessionFile(t, root, "overflow", "")
			}
			approved := false
			decide := func(chatmodel.ApprovalRequest) bool {
				approved = true
				if scenario == "scope_changed" {
					if _, err := m.a.store.db.Exec(`UPDATE projects SET name=? WHERE id=?`, "changed during approval", m.project); err != nil {
						t.Fatal(err)
					}
				}
				if scenario == "runtime_changed" {
					writeSessionFile(t, root, "runtime", "")
				}
				return true
			}
			if scenario == "bad_image" || scenario == "active_symlink" || scenario == "resource_limits" {
				decide = nil
			}
			out := m.executeCapability(t, "work.verify_check", in, decide)
			if scenario == "output_limit" {
				var receipt agentWorkHostCheck
				if err := json.Unmarshal(out.data(t), &receipt); err != nil || receipt.Status == "passed" || receipt.Command.OutputComplete || receipt.Command.OutputBytes > 1<<20 || !receipt.Command.CleanupConfirmed {
					t.Fatalf("超量输出冒充通过: %+v %v", receipt, err)
				}
				return
			}
			if !out.Result.IsError {
				t.Fatal("未经核实的输入或迟到批准启动检查")
			}
			if (scenario == "bad_image" || scenario == "active_symlink" || scenario == "resource_limits") && approved {
				t.Fatal("无效运行环境或越界输入仍请求执行批准")
			}
			if _, err := os.Stat(filepath.Join(root, "started")); !os.IsNotExist(err) {
				t.Fatal("准入失败后仍执行命令")
			}
		})
	}
}
