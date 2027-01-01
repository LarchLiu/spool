package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

const workCommandVerifier = "isolated_project_command"
const workCommandEnvironment = "docker_local_v1:readonly_source:readonly_root:no_network:no_persistent_logs:no_caps:uid65534:512MiB:64pids:120s"
const agentWorkCommandSchema = `
CREATE TABLE IF NOT EXISTS agent_work_command_runs(
 host_check_id TEXT PRIMARY KEY, directory TEXT NOT NULL, binary TEXT NOT NULL, socket TEXT NOT NULL,
 FOREIGN KEY(host_check_id) REFERENCES agent_work_host_checks(host_check_id) ON DELETE CASCADE
);
`

// 只接受本机已安装的不可变镜像 ID；不解析标签、不拉取镜像、不隐式执行 shell。
type workCommandSpec struct {
	Image string   `json:"image"`
	Argv  []string `json:"argv"`
}

var workImageID = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

func workCommandSchema() map[string]any {
	return codeModeSchema(map[string]any{"image": workText(71), "argv": map[string]any{"type": "array", "minItems": 1, "maxItems": 16, "items": workText(256)}}, "image", "argv")
}
func (s *workCommandSpec) valid() bool {
	if s == nil || !workImageID.MatchString(s.Image) || len(s.Argv) < 1 || len(s.Argv) > 16 {
		return false
	}
	for _, arg := range s.Argv {
		if !validWorkText(256, arg) || strings.IndexByte(arg, 0) >= 0 {
			return false
		}
	}
	return strings.HasPrefix(s.Argv[0], "/") && !strings.Contains(s.Argv[0], "..") && strings.TrimSpace(s.Argv[0]) == s.Argv[0]
}

type workCommandSnapshot struct {
	Digest string `json:"snapshot_digest"`
	Files  int    `json:"file_count"`
	Bytes  int    `json:"bytes"`
}
type workCommandReceipt struct {
	Spec           workCommandSpec `json:"spec"`
	ApprovalID     string          `json:"approval_id"`
	ContractDigest string          `json:"contract_digest"`
	RuntimeDigest  string          `json:"runtime_digest"`
	workCommandSnapshot
	ExitCode         *int   `json:"exit_code,omitempty"`
	OutputDigest     string `json:"output_digest,omitempty"`
	ProgressDigest   string `json:"progress_output_digest,omitempty"`
	OutputBytes      int    `json:"output_bytes"`
	OutputComplete   bool   `json:"output_complete"`
	CleanupConfirmed bool   `json:"cleanup_confirmed"`
	LaunchAttempted  bool   `json:"launch_attempted"`
	ContainerID      string `json:"container_id,omitempty"`
}
type workCommandRun struct {
	target                    workHostCheckTarget
	boundaries                string
	check                     agentWorkHostCheck
	directory, binary, socket string
	release                   func()
}

// 从原 commit 的 raw 对象完整导出，不运行 checkout、过滤器或仓库 hook。
// 私有副本没有其他工作执行者；容器只获得此副本的只读挂载，不能写回活动目录。
func (a *App) workCommandSnapshot(ctx context.Context, target workCandidateTarget, candidate agentWorkCandidate, destination string) (workCommandSnapshot, string, error) {
	var snapshot workCommandSnapshot
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	reader, allowed, boundaries, err := a.workCheckObjectReader(ctx, target, candidate)
	if err != nil {
		return snapshot, "", err
	}
	trees := workReviewTrees{reader: reader, cache: map[string][]workGitObject{}, remaining: 4 << 20}
	if err := trees.verifyScope(ctx, candidate); err != nil {
		return snapshot, "", err
	}
	pending := []workGitObject{{Kind: "tree", ID: candidate.Tree}}
	h := sha256.New()
	seen := map[string]bool{}
	visited := 0
	total := 0
	for len(pending) > 0 {
		object := pending[0]
		pending = pending[1:]
		visited++
		if seen[object.Path] {
			return snapshot, "", errWorkCandidateUnavailable
		}
		seen[object.Path] = true
		if visited > 8192 || len(pending) > 8192 || total >= 64<<20 || object.Symlink || object.Path != "" && !allowed(object.Path) {
			return snapshot, "", errWorkCandidateUnavailable
		}
		body, err := reader(ctx, (64<<20)-total, "--no-lazy-fetch", "--no-replace-objects", "cat-file", object.Kind, object.ID)
		if err != nil || workGitObjectHash(object.Kind, body, object.ID) != object.ID {
			return snapshot, "", errWorkCandidateUnavailable
		}
		total += len(body)
		if object.Kind == "tree" {
			if err := writeWorkReviewFact(h, "directory", struct{ Path, Object string }{object.Path, object.ID}); err != nil {
				return snapshot, "", err
			}
			if destination != "" {
				path := filepath.Join(destination, object.Path)
				// 每个 raw tree 只创建一次；不能把不同大小写/Unicode 名称合并为同一目录。
				if object.Path != "" {
					if err := os.Mkdir(path, 0755); err != nil {
						return snapshot, "", err
					}
				}
				if err := os.Chmod(path, 0755); err != nil {
					return snapshot, "", err
				}
			}
			entries, err := workGitTreeObjects(body, len(object.ID)/2)
			if err != nil {
				return snapshot, "", err
			}
			for i := range entries {
				entries[i].Path = filepath.Join(object.Path, entries[i].Path)
			}
			pending = append(pending, entries...)
			continue
		}
		snapshot.Files++
		snapshot.Bytes += len(body)
		if snapshot.Files > 4096 {
			return snapshot, "", errWorkCandidateUnavailable
		}
		mode := os.FileMode(0444)
		if object.Executable {
			mode = 0555
		}
		if err := writeWorkReviewFact(h, "file", struct {
			Path, Object string
			Mode         uint32
			Bytes        int
		}{object.Path, object.ID, uint32(mode), len(body)}); err != nil {
			return snapshot, "", err
		}
		if destination != "" {
			path := filepath.Join(destination, object.Path)
			file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
			if err != nil {
				return snapshot, "", err
			}
			_, writeErr := file.Write(body)
			modeErr := file.Chmod(mode) // umask 不得移除容器 UID 所需的读取/执行权限。
			closeErr := file.Close()
			if err := errors.Join(writeErr, modeErr, closeErr); err != nil {
				return snapshot, "", err
			}
		}
	}
	snapshot.Digest = hex.EncodeToString(h.Sum(nil))
	return snapshot, boundaries, nil
}

func localWorkDocker() (string, string, error) {
	binary, err := exec.LookPath("docker")
	if err != nil {
		return "", "", errors.New("Local Docker is unavailable; project commands are not run on the host")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	for _, socket := range []string{"/var/run/docker.sock", filepath.Join(home, ".docker", "run", "docker.sock")} {
		if info, err := os.Stat(socket); err == nil && info.Mode()&os.ModeSocket != 0 {
			return binary, socket, nil
		}
	}
	return "", "", errors.New("No supported local Docker socket; remote contexts and host execution are unavailable")
}
func workDockerCommand(ctx context.Context, binary, socket, directory string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, binary, append([]string{"--host", "unix://" + socket}, args...)...)
	cmd.Dir = directory
	cmd.WaitDelay = time.Second
	configureWorkspaceGitCommand(cmd)
	// 不继承 Docker context、远端地址、代理、凭据或 provider home。CLI 不能从候选目录加载配置。
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + directory, "DOCKER_CONFIG=" + filepath.Join(directory, "docker"), "LANG=C", "LC_ALL=C"}
	return cmd
}
func workDockerRead(ctx context.Context, run *workCommandRun, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	directory := run.directory
	if _, err := os.Stat(directory); os.IsNotExist(err) {
		var err error
		directory, err = os.MkdirTemp("", "spool-work-query-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(directory)
	}
	cmd := workDockerCommand(ctx, run.binary, run.socket, directory, args...)
	out := &gitOutput{limit: 64 << 10}
	cmd.Stdout = out
	err := cmd.Run()
	if out.exceeded {
		return nil, errGitOutputLimit
	}
	return out.Bytes(), err
}
func workDockerRuntime(ctx context.Context, run *workCommandRun, requireLimits bool) (string, error) {
	body, err := workDockerRead(ctx, run, "info", "--format", "{{json .}}")
	var info struct {
		ID, ServerVersion, OSType         string
		MemoryLimit, SwapLimit, PidsLimit bool
		CPUCfsQuota                       bool `json:"CpuCfsQuota"`
		CPUCfsPeriod                      bool `json:"CpuCfsPeriod"`
	}
	if err != nil || json.Unmarshal(body, &info) != nil || info.ID == "" || info.ServerVersion == "" || info.OSType != "linux" {
		return "", errors.New("Local Linux container runtime cannot be verified")
	}
	if requireLimits && (!info.MemoryLimit || !info.SwapLimit || !info.PidsLimit || !info.CPUCfsQuota || !info.CPUCfsPeriod) {
		return "", errors.New("Local container runtime cannot enforce the approved resource limits")
	}
	return workTestDigest([]string{info.ID, info.ServerVersion, info.OSType}), nil
}
func workDockerIdentity(ctx context.Context, run *workCommandRun) (string, error) {
	return workDockerRuntime(ctx, run, true)
}
func workCommandName(id string) string { return "spool-work-check-" + id }
func workCommandArgs(run *workCommandRun) []string {
	spec := run.check.Command.Spec
	args := []string{"run", "--name", workCommandName(run.check.ID), "--cidfile", filepath.Join(run.directory, "container.cid"), "--label", workCommandOwnerLabel + "=" + run.check.ID, "--log-driver=none", "--pull=never", "--network=none", "--no-healthcheck", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=64", "--memory=512m", "--memory-swap=512m", "--cpus=1", "--user=65534:65534", "--tmpfs=/tmp:rw,nosuid,nodev,size=128m,mode=1777", "--tmpfs=/work:rw,nosuid,nodev,size=256m,mode=1777", "--mount", "type=bind,src=" + filepath.Join(run.directory, "source") + ",dst=/source,readonly", "--workdir=/source", "--env=HOME=/work", "--env=TMPDIR=/tmp", "--entrypoint", spec.Argv[0], spec.Image}
	return append(args, spec.Argv[1:]...)
}
func (run *workCommandRun) authorize(ctx context.Context, a *App, tx *sql.Tx, grant agentMCPGrant) error {
	current, err := a.workHostCheckTarget(ctx, tx, grant, run.check.Request)
	if err != nil {
		return err
	}
	if current.Authority != run.target.Authority || current.Target.Project.Path != run.target.Target.Project.Path || current.Target.Project.Name != run.target.Target.Project.Name || current.Target.Item.Workspace != run.target.Target.Item.Workspace || current.Candidate.Head != run.check.Head || current.Candidate.Tree != run.check.Tree || workTestDigest(current.Requirement) != run.check.Command.ContractDigest {
		return errAgentWorkRevision
	}
	boundaries, _, err := workHostProjectBoundaries(ctx, tx)
	if err != nil {
		return err
	}
	if boundaries != run.boundaries {
		return errAgentWorkRevision
	}
	return nil
}
func (a *App) reserveWorkCommand(ctx context.Context, grant agentMCPGrant, in agentWorkHostCheckInput, target workHostCheckTarget) (*workCommandRun, error) {
	binary, socket, err := localWorkDocker()
	if err != nil {
		return nil, err
	}
	directory, err := os.MkdirTemp("", "spool-work-command-")
	if err != nil {
		return nil, err
	}
	retained := false
	defer func() {
		if !retained {
			_ = os.RemoveAll(directory)
		}
	}()
	if strings.ContainsAny(directory, ",\n\r") {
		return nil, errWorkCandidateUnavailable
	}
	if err := os.Mkdir(filepath.Join(directory, "source"), 0755); err != nil {
		return nil, err
	}
	snapshot, boundaries, err := a.workCommandSnapshot(ctx, target.Target, target.Candidate, filepath.Join(directory, "source"))
	if err != nil {
		return nil, err
	}
	candidate := target.Candidate
	check := agentWorkHostCheck{RemoteInputs: remoteInputProof(ctx, candidate), ID: chatmodel.NewID(), Request: in, WorkID: candidate.WorkID, SpecRevision: candidate.SpecRevision, agentWorkAssignmentRef: candidate.agentWorkAssignmentRef, Execution: candidate.Request.Execution, Verifier: workCommandVerifier, Head: candidate.Head, Tree: candidate.Tree, Environment: workCommandEnvironment, Source: "host_observed", Verification: "unverified", Status: "unverified", State: "running", Calls: []workGitCheckCall{}, CheckedBy: grant.identity.User.ID, CheckedTurn: grant.turn, CreatedAt: time.Now().UnixMilli(), Command: &workCommandReceipt{Spec: *target.Requirement.Command, ContractDigest: workTestDigest(target.Requirement), workCommandSnapshot: snapshot}}
	run := &workCommandRun{target: target, boundaries: boundaries, check: check, directory: directory, binary: binary, socket: socket}
	runtime, err := workDockerIdentity(ctx, run)
	if err != nil {
		return nil, err
	}
	run.check.Command.RuntimeDigest = runtime
	image, err := workDockerRead(ctx, run, "image", "inspect", "--format", "{{.Id}}|{{.Os}}|{{len .Config.Volumes}}", target.Requirement.Command.Image)
	if err != nil || strings.TrimSpace(string(image)) != target.Requirement.Command.Image+"|linux|0" {
		return nil, errors.New("Exact local Linux image is unavailable; no pull or fallback is allowed")
	}
	contract, _ := json.Marshal(target.Requirement)
	approval := chatmodel.ApprovalRequest{ID: chatmodel.NewID(), Kind: "permission", Title: "Run isolated project command", Detail: fmt.Sprintf("Run the frozen argv once in a local Linux container with only this verified commit mounted READ ONLY. No network, image pull, host project writes, credentials, Spool tools or acceptance. Outputs and caches are disposable; cleanup of this exact container is included.\nProject: %q (%s)\nCandidate: %s\nCommit: %s\nTree: %s\nSnapshot: %s (%d files, %d bytes)\nRuntime: %s\nPolicy: %s\nFrozen check: %s", target.Target.Project.Name, target.Target.Project.ID, candidate.ID, candidate.Head, candidate.Tree, snapshot.Digest, snapshot.Files, snapshot.Bytes, runtime, workCommandEnvironment, contract)}
	answer, err := a.awaitScopedApproval(ctx, grant.chat, grant.turn, grant.identity.User.ID, approval, nil)
	if err != nil {
		return nil, err
	}
	if !answer.Allow {
		return nil, errors.New("The user declined the project command")
	}
	run.check.Command.ApprovalID = approval.ID
	run.release, err = a.agentMCP.reserveCodeModeGuest("work-command\n" + grant.chat)
	if err != nil {
		return nil, err
	}
	if err := a.refreshWorkVerifiedInputs(ctx, grant, candidate); err != nil {
		run.release()
		return nil, err
	}
	_, err = a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		if err := run.authorize(ctx, a, tx, grant); err != nil {
			return nil, err
		}
		if err := checkWorkHostCheckBudget(ctx, tx, grant, in.CandidateID); err != nil {
			return nil, err
		}
		body, err := json.Marshal(run.check)
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO agent_work_host_checks(host_check_id,user_id,origin_chat,candidate_id,request_id,body) VALUES(?,?,?,?,?,?)`, check.ID, grant.identity.User.ID, grant.chat, in.CandidateID, in.RequestID, string(body)); err != nil {
			return nil, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_command_runs(host_check_id,directory,binary,socket) VALUES(?,?,?,?)`, check.ID, directory, binary, socket)
		return nil, err
	})
	if err != nil {
		run.release()
		return nil, err
	}
	retained = true
	return run, nil
}

const workCommandOwnerLabel = "com.cloudgeek.spool.work-check"

// CID 由 Docker 在创建后写入私有目录；名字只用于找回尚未送达 CID 的拥有实例，不能作为删除目标。
func workCommandContainer(ctx context.Context, run *workCommandRun) (string, error) {
	id := run.check.Command.ContainerID
	if id == "" {
		body, err := os.ReadFile(filepath.Join(run.directory, "container.cid"))
		if err != nil && !os.IsNotExist(err) {
			return "", err
		}
		if err == nil {
			id = strings.TrimSpace(string(body))
			if id != "" && !workImageID.MatchString("sha256:"+id) {
				return "", errors.New("Check container ID cannot be verified")
			}
		}
	}
	if id == "" && !run.check.Command.LaunchAttempted {
		return "", nil
	}
	ref := id
	if ref == "" {
		ref = workCommandName(run.check.ID)
	}
	body, err := workDockerRead(ctx, run, "container", "inspect", "--format", `{{.Id}}|{{.Name}}|{{index .Config.Labels "`+workCommandOwnerLabel+`"}}`, ref)
	if err != nil {
		filter := "id=" + id
		if id == "" {
			filter = "name=^/" + workCommandName(run.check.ID) + "$"
		}
		body, listErr := workDockerRead(ctx, run, "container", "ls", "--all", "--no-trunc", "--filter", filter, "--format", "{{.ID}}")
		// 已知 CID 缺席才证明它已停止；未知创建可能在查询后完成。
		if listErr == nil && id != "" && strings.TrimSpace(string(body)) == "" {
			run.check.Command.ContainerID = id
			return "", nil
		}
		return "", errors.New("Check container creation or ownership remains unconfirmed")
	}
	parts := strings.Split(strings.TrimSpace(string(body)), "|")
	if len(parts) != 3 || !workImageID.MatchString("sha256:"+parts[0]) || id != "" && parts[0] != id || id == "" && parts[1] != "/"+workCommandName(run.check.ID) || parts[2] != run.check.ID {
		return "", errors.New("Container does not belong to this check")
	}
	run.check.Command.ContainerID = parts[0]
	return parts[0], nil
}

// 停止和等待当前拥有的容器后才删除私有副本；失联或未知创建不等于已停止。
func stopWorkCommand(ctx context.Context, run *workCommandRun) bool {
	identity, err := workDockerRuntime(ctx, run, false)
	if err != nil || identity != run.check.Command.RuntimeDigest {
		return false
	}
	id, err := workCommandContainer(ctx, run)
	if err != nil {
		return false
	}
	if id != "" {
		_, _ = workDockerRead(ctx, run, "container", "rm", "--force", "--volumes", id)
		body, err := workDockerRead(ctx, run, "container", "ls", "--all", "--no-trunc", "--filter", "id="+id, "--format", "{{.ID}}")
		if err != nil || strings.TrimSpace(string(body)) != "" {
			return false
		}
	}
	return os.RemoveAll(run.directory) == nil
}

type workCommandOutput struct {
	gitOutput
	cancel context.CancelFunc
}

func (o *workCommandOutput) Write(body []byte) (int, error) {
	n, err := o.gitOutput.Write(body)
	if err != nil {
		o.cancel()
	}
	return n, err
}

// 保留输出限额和取消回调，不使用嵌入 Buffer 的无界 ReadFrom。
func (o *workCommandOutput) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(struct{ io.Writer }{o}, r)
}

func (a *App) runWorkCommand(ctx context.Context, grant agentMCPGrant, run *workCommandRun) (any, error) {
	defer run.release()
	check := run.check
	settled := false
	cleaned := false
	defer func() {
		if !cleaned {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			cleaned = stopWorkCommand(cleanup, run)
			cancel()
		}
		if !settled {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			state := "cleanup_unconfirmed"
			if cleaned {
				state = "interrupted"
			}
			_, _ = a.store.db.ExecContext(cleanup, `UPDATE agent_work_host_checks SET body=json_set(body,'$.state',?,'$.reason','command_interrupted','$.command.cleanup_confirmed',json(?)) WHERE host_check_id=? AND json_extract(body,'$.state')='running'`, state, fmt.Sprint(cleaned), check.ID)
		}
	}()
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	stop := context.AfterFunc(grant.ctx, cancel)
	defer stop()
	authorize := func() error {
		if err := a.refreshWorkVerifiedInputs(runCtx, grant, run.target.Candidate); err != nil {
			return err
		}
		_, err := a.parentWorkOperation(runCtx, grant, true, func(tx *sql.Tx) (any, error) { return nil, run.authorize(runCtx, a, tx, grant) })
		return err
	}
	if err := authorize(); err != nil {
		return nil, err
	}
	runtime, err := workDockerIdentity(runCtx, run)
	if err != nil || runtime != check.Command.RuntimeDigest {
		return nil, errors.New("Approved local container runtime changed or is unavailable")
	}
	_, err = a.parentWorkOperation(runCtx, grant, true, func(tx *sql.Tx) (any, error) {
		if err := run.authorize(runCtx, a, tx, grant); err != nil {
			return nil, err
		}
		result, err := tx.ExecContext(runCtx, `UPDATE agent_work_host_checks SET body=json_set(body,'$.command.launch_attempted',json('true')) WHERE host_check_id=? AND json_extract(body,'$.state')='running'`, check.ID)
		if err != nil {
			return nil, err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return nil, errAgentWorkRevision
		}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	run.check.Command.LaunchAttempted = true
	watchCtx, stopWatch := context.WithCancel(runCtx)
	defer stopWatch()
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		ticks := 0
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
				_, err := a.parentWorkOperation(watchCtx, grant, true, func(tx *sql.Tx) (any, error) { return nil, run.authorize(watchCtx, a, tx, grant) })
				ticks++
				// 本机撤权每秒检查；远端完整读取最多每 30 秒，启动与结算另行强复验。
				if err != nil || ticks%30 == 0 && a.refreshWorkVerifiedInputs(watchCtx, grant, run.target.Candidate) != nil {
					if watchCtx.Err() == nil {
						cancel()
					}
					return
				}
			}
		}
	}()
	cmd := workDockerCommand(runCtx, run.binary, run.socket, run.directory, workCommandArgs(run)...)
	output := &workCommandOutput{gitOutput: gitOutput{limit: 1 << 20}, cancel: cancel}
	cmd.Stdout = output
	cmd.Stderr = output
	runErr := cmd.Run()
	stopWatch()
	<-watchDone
	check.Command.OutputBytes = output.Len()
	check.Command.OutputDigest = fmt.Sprintf("%x", sha256.Sum256(output.Bytes()))
	check.Command.ProgressDigest = workTestDigest(workProgressEvidenceOutput(string(output.Bytes())))
	cliExit := -1
	var exit *exec.ExitError
	if runErr == nil {
		cliExit = 0
	} else if errors.As(runErr, &exit) {
		cliExit = exit.ExitCode()
	}
	check.Command.OutputComplete = !output.exceeded && !errors.Is(runErr, exec.ErrWaitDelay) && runCtx.Err() == nil && cliExit >= 0
	cleanup, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	container, inspectErr := workCommandContainer(cleanup, run)
	var body []byte
	if inspectErr == nil && container != "" {
		body, inspectErr = workDockerRead(cleanup, run, "container", "inspect", "--format", "{{json .State}}", container)
	}
	var state struct {
		Running  bool
		Status   string
		ExitCode *int
		Error    string
	}
	if inspectErr == nil && json.Unmarshal(body, &state) == nil && !state.Running && state.Status == "exited" && state.ExitCode != nil && *state.ExitCode >= 0 && *state.ExitCode <= 255 && state.Error == "" && cliExit == *state.ExitCode && check.Command.OutputComplete && runCtx.Err() == nil {
		check.Command.ExitCode = state.ExitCode
		check.Status = "failed"
		if *state.ExitCode == 0 && runErr == nil {
			check.Status = "passed"
		}
		check.Source, check.Verification = "host_verified", "verified"
	}
	cleaned = stopWorkCommand(cleanup, run)
	cleanupCancel()
	check.Command.CleanupConfirmed = cleaned
	check.State = "finished"
	if !cleaned {
		check.State = "cleanup_unconfirmed"
		if check.Status != "failed" {
			check.Status, check.Source, check.Verification = "unverified", "host_observed", "unverified"
		}
		check.Reason = "command_stop_unconfirmed"
	} else if check.Status == "unverified" {
		check.Reason = "command_execution_unverified"
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err := a.refreshWorkVerifiedInputs(ctx, grant, run.target.Candidate); err != nil {
		return nil, err
	}
	check.ResultRef = workTestDigest(check)
	value, err := a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		if err := run.authorize(ctx, a, tx, grant); err != nil {
			return nil, err
		}
		body, err := json.Marshal(check)
		if err != nil {
			return nil, err
		}
		result, err := tx.ExecContext(ctx, `UPDATE agent_work_host_checks SET body=? WHERE host_check_id=? AND json_extract(body,'$.state')='running'`, string(body), check.ID)
		if err != nil {
			return nil, err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return nil, errAgentWorkRevision
		}
		return check, nil
	})
	settled = err == nil
	return value, err
}
func (check agentWorkHostCheck) completeCommand(requirement agentWorkCheckRequirement) bool {
	command := check.Command
	if command == nil || !requirement.Command.valid() || !command.LaunchAttempted || !workImageID.MatchString("sha256:"+command.ContainerID) || check.Environment != workCommandEnvironment || check.State != "finished" || command.ContractDigest != workTestDigest(requirement) || workTestDigest(command.Spec) != workTestDigest(requirement.Command) || !chatmodel.ValidID(command.ApprovalID) || len(command.RuntimeDigest) != 64 || len(command.Digest) != 64 || command.Files < 0 || command.Files > 4096 || command.Bytes < 0 || command.Bytes > 64<<20 || !command.CleanupConfirmed || !command.OutputComplete || command.ExitCode == nil || *command.ExitCode != 0 || len(command.OutputDigest) != 64 {
		return false
	}
	ref := check.ResultRef
	check.ResultRef = ""
	return ref == workTestDigest(check)
}

// 重启后不自动清理或恢复旧授权。当前父回合必须再次明确批准这个确切执行的停止。
func (a *App) stopWorkCommandCapability(grant agentMCPGrant) codeModeCapability {
	return workCapability("stop_check", "write", "Explicitly stop only an owned isolated project check and confirm its local container is absent. Requires fresh user approval and current candidate read permission, including after restart. Does not rerun the check, clear its failure or accept work.", codeModeSchema(map[string]any{"host_check_id": workText(128)}, "host_check_id"), func(ctx context.Context, in struct {
		ID string `json:"host_check_id"`
	}) (any, error) {
		if !chatmodel.ValidID(in.ID) {
			return nil, errAgentWorkAccess
		}
		value, err := a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
			check, err := readWorkJSON[agentWorkHostCheck](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_host_checks WHERE user_id=? AND origin_chat=? AND host_check_id=?`, grant.identity.User.ID, grant.chat, in.ID))
			if err != nil {
				return nil, err
			}
			if check.Command == nil || check.State == "running" {
				return nil, errors.New("Only an interrupted or settled isolated project check can be reconciled")
			}
			if _, err := a.readWorkEvidenceCandidate(ctx, tx, grant, check.Request.CandidateID, false); err != nil {
				return nil, err
			}
			run := &workCommandRun{check: check}
			err = tx.QueryRowContext(ctx, `SELECT directory,binary,socket FROM agent_work_command_runs WHERE host_check_id=?`, check.ID).Scan(&run.directory, &run.binary, &run.socket)
			return run, err
		})
		if err != nil {
			return nil, err
		}
		run := value.(*workCommandRun)
		if run.check.Command.CleanupConfirmed {
			return run.check, nil
		}
		answer, err := a.requestScopedApproval(ctx, grant.chat, grant.turn, grant.identity.User.ID, chatmodel.ApprovalRequest{Kind: "permission", Title: "Stop isolated project check", Detail: fmt.Sprintf("Stop and remove only container %s and its private verified snapshot. No rerun or acceptance. Candidate: %s; commit: %s; runtime: %s", workCommandName(run.check.ID), run.check.Request.CandidateID, run.check.Head, run.check.Command.RuntimeDigest)})
		if err != nil {
			return nil, err
		}
		if !answer.Allow {
			return nil, errors.New("The user declined check cleanup")
		}
		// 审批期间可能撤权；停止前重新核对当前父回合及原候选读取范围。
		_, err = a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
			_, err := a.readWorkEvidenceCandidate(ctx, tx, grant, run.check.Request.CandidateID, false)
			return nil, err
		})
		if err != nil {
			return nil, err
		}
		stopCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		stop := context.AfterFunc(grant.ctx, cancel)
		defer stop()
		if !stopWorkCommand(stopCtx, run) {
			return nil, errors.New("Check stop remains unconfirmed")
		}
		return a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
			if _, err := a.readWorkEvidenceCandidate(ctx, tx, grant, run.check.Request.CandidateID, false); err != nil {
				return nil, err
			}
			_, err := tx.ExecContext(ctx, `UPDATE agent_work_host_checks SET body=json_set(body,'$.command.cleanup_confirmed',json('true')) WHERE host_check_id=? AND user_id=? AND origin_chat=? AND json_extract(body,'$.state')<>'running'`, run.check.ID, grant.identity.User.ID, grant.chat)
			if err != nil {
				return nil, err
			}
			return readWorkJSON[agentWorkHostCheck](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_host_checks WHERE host_check_id=?`, run.check.ID))
		})
	})
}

var _ io.Writer = (*workCommandOutput)(nil)
