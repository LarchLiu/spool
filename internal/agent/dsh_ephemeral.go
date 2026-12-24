package agent

import (
	"bufio"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	chatmodel "spool/internal/model"
)

//go:embed dshmemory/bootstrap.mjs dshmemory/kernel.mjs dshmemory/provider.mjs
var dshMemoryAssets embed.FS

// 出现此哨兵错误时，调用方必须保留本次操作的清理门控。
// 该错误不表示需要停止共享的产品 Host。
var errDSHEphemeralCleanupUnverified = errors.New("DSH ephemeral cleanup_unverified")

// ErrDSHEphemeralCleanupUnverified 是可安全跨越脱敏边界的纯哨兵，不携带提供方错误。
var ErrDSHEphemeralCleanupUnverified = errDSHEphemeralCleanupUnverified

// 仅解析已核实的安装启动器格式，不执行启动器来发现模块。
// 无法公开解析依赖图的打包或私有安装必须拒绝执行。
var dshMemoryLauncher = regexp.MustCompile(`(?m)^exec "([^"\r\n]+)" "([^"\r\n]+)" "\$@"\s*$`)

// DSHWorkflowCatalog 将候选目录与当前完整选择的可执行状态分开表达。
// 来源和代际均为不含凭据的稳定身份，不绑定随机进程或 scratch。
type DSHWorkflowCatalog struct {
	Source            string                        `json:"source"`
	Scope             string                        `json:"scope"`
	SourceFingerprint string                        `json:"source_fingerprint"` // 配置来源代际，不随本次模型／思考选择变化。
	ConfigOptions     []chatmodel.AgentConfigOption `json:"config_options"`
	Resolved          chatmodel.AgentConfigSettings `json:"resolved"`
	Fingerprint       string                        `json:"fingerprint"`
	Ready             bool                          `json:"ready"`
	Reason            string                        `json:"reason"`
}

// DSHCleanupUnverified 必须在调用方脱敏错误之前检查，以保留清理门控。
func DSHCleanupUnverified(err error) bool {
	return errors.Is(err, errDSHEphemeralCleanupUnverified)
}

func (r *DSHRunner) DSHWorkflowConfigCatalog(ctx context.Context, request AgentRequest) (catalog DSHWorkflowCatalog, err error) {
	if request.Backend != chatmodel.BackendDSH {
		return catalog, errors.New("invalid DSH workflow backend")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	r.mu.Lock()
	if r.closed || r.ephemeralCleanupErr != nil {
		err = r.ephemeralCleanupErr
		if err == nil {
			err = errors.New("DSH runner is closed")
		}
		r.mu.Unlock()
		return catalog, err
	}
	r.operations.Add(1)
	r.mu.Unlock()
	defer r.operations.Done()
	_, catalog, err = r.executeDSHMemoryOperation(ctx, request, nil, "catalog")
	if DSHCleanupUnverified(err) {
		r.mu.Lock()
		r.ephemeralCleanupErr = errors.Join(r.ephemeralCleanupErr, err)
		r.mu.Unlock()
	}
	return catalog, err
}

type dshMemorySelection struct {
	Provider        string                        `json:"provider,omitempty"`
	Model           string                        `json:"model,omitempty"`
	ReasoningEffort string                        `json:"reasoningEffort,omitempty"`
	Settings        chatmodel.AgentConfigSettings `json:"settings"`
	SystemPrompt    string                        `json:"systemPrompt,omitempty"`
	Mode            string                        `json:"mode"`
	Home            string                        `json:"home"`
	CWD             string                        `json:"cwd"`
	Source          string                        `json:"source"`
	Scope           string                        `json:"scope"`
	Expected        string                        `json:"expected,omitempty"`
}

type dshMemoryFrame struct {
	Type              string             `json:"type"`
	Text              string             `json:"text"`
	Model             string             `json:"model"`
	ReasoningEffort   string             `json:"reasoningEffort"`
	Message           string             `json:"message"`
	Preflight         bool               `json:"preflight"`
	Names             []string           `json:"names"`
	Catalog           DSHWorkflowCatalog `json:"catalog"`
	CleanupUnverified bool               `json:"cleanupUnverified"`
}

type dshMemoryRead struct {
	frame dshMemoryFrame
	err   error
}

// 帧和读取错误使用同一有序通道；缓冲的最终帧必须先于 EOF 被消费。
func readDSHMemoryFrames(ctx context.Context, input io.Reader, events chan<- dshMemoryRead, cleanupObserved *atomic.Bool) (eof bool) {
	defer close(events)
	send := func(event dshMemoryRead) {
		select {
		case events <- event:
		case <-ctx.Done():
			// 调用方已取消，仍读取 cleanup 帧直到自有进程结束。
		}
	}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), dshMaxMessage)
	for scanner.Scan() {
		var frame dshMemoryFrame
		if json.Unmarshal(scanner.Bytes(), &frame) != nil {
			send(dshMemoryRead{err: errors.New("DSH ephemeral returned an invalid frame")})
			return false
		}
		if frame.CleanupUnverified {
			cleanupObserved.Store(true)
		}
		send(dshMemoryRead{frame: frame})
	}
	if err := scanner.Err(); err != nil {
		send(dshMemoryRead{err: err})
		return false
	}
	return true
}

// preflightDSHEphemeral 组装并释放与 Run 相同的全新原生内核，
// 不提交转录数据，也不发出推理请求。
func (r *DSHRunner) preflightDSHEphemeral(ctx context.Context, q AgentRequest) error {
	_, err := r.executeDSHMemory(ctx, q, nil, true)
	return err
}

// runDSHEphemeral 独占一个新进程和仅驻留内存的原生 Agent 句柄。
// 调用方负责准入、Stop 注册和 runner 操作计数。
func (r *DSHRunner) runDSHEphemeral(ctx context.Context, q AgentRequest, emit func(AgentEvent) error) (AgentResult, error) {
	return r.executeDSHMemory(ctx, q, emit, false)
}

func dshMemoryRequest(q AgentRequest) (dshMemorySelection, error) {
	return dshMemoryRequestMode(q, "run")
}

func dshMemoryRequestMode(q AgentRequest, mode string) (dshMemorySelection, error) {
	selection := dshMemorySelection{SystemPrompt: q.SystemPrompt, Mode: mode, Expected: q.DSHWorkflowExpectedFingerprint}
	if mode != "catalog" && !q.SummaryOnly && !(q.NotesOnly && q.ephemeralMeetingSession()) {
		return selection, errors.New("DSH memory execution requires an ephemeral summary or meeting request")
	}
	if mode != "catalog" {
		if err := validateMeetingNotesRequest(q); err != nil {
			return selection, err
		}
	}
	if q.NativeSessionID != "" || q.NativeSessionPath != "" || q.ForkThroughTurn != "" || q.MCP != nil ||
		libraryRuntimeKey(AgentRequest{Library: q.Library}) != "" || len(q.WritableDirectories) != 0 || len(q.Attachments) != 0 || len(q.Files) != 0 || q.MeetingReceiver != "" {
		return selection, errors.New("DSH ephemeral execution cannot inherit history, tools, attachments, or host grants")
	}
	if q.PermissionMode != "" {
		return selection, errors.New("DSH workflow permission overrides are unavailable")
	}
	if err := chatmodel.ValidateAgentConfigOptions(chatmodel.CodexOptions{Model: q.Model, ReasoningEffort: q.ReasoningEffort, ConfigOptions: q.ConfigOptions}); err != nil {
		return selection, err
	}
	settings := effectiveAgentConfigOptions(q)
	for key, raw := range settings {
		if key != "model" && key != "reasoning_effort" {
			return selection, errors.New("DSH workflow configuration option is unavailable")
		}
		if _, err := dshConfigString(raw); err != nil {
			return selection, err
		}
	}
	model := q.Model
	if raw, ok := settings["model"]; ok {
		var err error
		model, err = dshConfigString(raw)
		if err != nil {
			return selection, err
		}
	}
	if model != "" {
		var pair []string
		if json.Unmarshal([]byte(model), &pair) != nil || len(pair) != 2 || pair[0] == "" || pair[1] == "" {
			return selection, errors.New("DSH ephemeral model requires a native provider/model identity")
		}
		selection.Provider, selection.Model = pair[0], pair[1]
	}
	selection.ReasoningEffort = q.ReasoningEffort
	if raw, ok := settings["reasoning_effort"]; ok {
		var err error
		selection.ReasoningEffort, err = dshConfigString(raw)
		if err != nil {
			return selection, err
		}
	}
	if _, ok := settings["model"]; !ok && model != "" {
		settings["model"], _ = json.Marshal(model)
	}
	if _, ok := settings["reasoning_effort"]; !ok && q.ReasoningEffort != "" {
		settings["reasoning_effort"], _ = json.Marshal(q.ReasoningEffort)
	}
	selection.Settings = settings
	return selection, nil
}

func dshMemoryInstallation(binary string) (node, anchor string, err error) {
	resolved, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return "", "", errors.New("DSH ephemeral installation is unavailable")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return "", "", errors.New("DSH ephemeral installation has no supported public Node launcher")
	}
	body, err := os.ReadFile(resolved)
	if err != nil {
		return "", "", errors.New("DSH ephemeral installation has no supported public Node launcher")
	}
	match := dshMemoryLauncher.FindSubmatch(body)
	if len(match) == 3 && strings.HasPrefix(string(body), "#!/bin/sh\n") {
		node, anchor = string(match[1]), string(match[2])
	} else if strings.HasPrefix(string(body), "#!/usr/bin/env node\n") || strings.HasPrefix(string(body), "#!/usr/bin/node\n") {
		node, err = exec.LookPath("node")
		anchor = resolved
	} else {
		return "", "", errors.New("DSH ephemeral installation has no supported public Node launcher")
	}
	if err != nil || !filepath.IsAbs(node) || !filepath.IsAbs(anchor) {
		return "", "", errors.New("DSH ephemeral installation requires absolute Node and package anchors")
	}
	for _, path := range []string{node, anchor} {
		info, statErr := os.Stat(path)
		if statErr != nil || info.IsDir() || path == node && info.Mode()&0111 == 0 {
			return "", "", errors.New("DSH ephemeral installation anchor is unavailable")
		}
	}
	return node, anchor, nil
}

var dshMemoryEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func dshMemoryCredentialEnvironmentName(name string) bool {
	if !dshMemoryEnvName.MatchString(name) {
		return false
	}
	upper := strings.ToUpper(name)
	for _, prefix := range []string{"DSH_", "XDG_", "NODE_", "DYLD_", "LD_", "BASH_", "GIT_", "PYTHON", "PERL", "RUBY", "JAVA", "SPOOL_"} {
		if strings.HasPrefix(upper, prefix) {
			return false
		}
	}
	switch upper {
	case "HOME", "USERPROFILE", "PATH", "SYSTEMROOT", "TMPDIR", "TMP", "TEMP", "ENV", "SHELL", "SHELLOPTS", "BASHOPTS", "BROWSER", "EDITOR", "VISUAL", "PAGER", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR", "DEEPSEEK_BASE_URL", "DEEPSEEK_SEARCH_BASE_URL":
		return false
	}
	return true
}

func dshMemoryRequestedEnvironment(names []string) (map[string]string, error) {
	if len(names) > 64 {
		return nil, errors.New("DSH ephemeral returned an invalid environment request")
	}
	values := make(map[string]string)
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if seen[name] || !dshMemoryCredentialEnvironmentName(name) {
			return nil, errors.New("DSH workflow credential reference is unavailable")
		}
		seen[name] = true
		if value, ok := os.LookupEnv(name); ok {
			values[name] = value
		}
	}
	return values, nil
}

func dshMemoryEnvironment(root string) []string {
	// 不继承 NODE_OPTIONS/NODE_PATH、提供方 home、其他密钥或 .env 文件。
	// 使用普通文件作为父路径，使所有持久化位置都无法建立；即使服务以 root
	// 身份运行也有效，不能只依赖目录 chmod。
	// 仅保留明确支持且已授权的提供方进程路由。
	storage := filepath.Join(root, "no-storage")
	env := []string{
		"HOME=" + filepath.Join(storage, "home"), "USERPROFILE=" + filepath.Join(storage, "home"),
		"DSH_HOME=" + filepath.Join(storage, "dsh"), "XDG_CONFIG_HOME=" + filepath.Join(storage, "xdg"),
		"XDG_CACHE_HOME=" + filepath.Join(storage, "cache"), "XDG_DATA_HOME=" + filepath.Join(storage, "data"),
		"TMPDIR=" + filepath.Join(root, "tmp"), "TMP=" + filepath.Join(root, "tmp"), "TEMP=" + filepath.Join(root, "tmp"),
		// 安装中的原生加载器支持直接加载随包提供的二进制。
		// 禁止复制 native-cache 产物或构建原生扩展。
		"NARB_DISABLE_NATIVE_CACHE=1", "NARB_DISABLE_LOCAL_BUILD=1",
	}
	for _, key := range []string{"PATH", "SystemRoot", "DEEPSEEK_BASE_URL"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}

func (r *DSHRunner) executeDSHMemory(ctx context.Context, q AgentRequest, emit func(AgentEvent) error, preflight bool) (AgentResult, error) {
	mode := "run"
	if preflight {
		mode = "preflight"
	}
	result, _, err := r.executeDSHMemoryOperation(ctx, q, emit, mode)
	return result, err
}

func (r *DSHRunner) executeDSHMemoryOperation(ctx context.Context, q AgentRequest, emit func(AgentEvent) error, mode string) (result AgentResult, catalog DSHWorkflowCatalog, err error) {
	var operation chan struct{}
	var operationCancel context.CancelFunc
	defer func() {
		r.mu.Lock()
		if DSHCleanupUnverified(err) {
			r.ephemeralCleanupErr = errors.Join(r.ephemeralCleanupErr, err)
		}
		if operation != nil {
			delete(r.ephemeralCancels, operation)
		}
		r.mu.Unlock()
		if operationCancel != nil {
			operationCancel()
			r.operations.Done()
		}
	}()
	preflight := mode != "run"
	selection, err := dshMemoryRequestMode(q, mode)
	if err != nil {
		return result, catalog, err
	}
	if err = ctx.Err(); err != nil {
		return result, catalog, err
	}
	r.mu.Lock()
	binary, home, closed, cleanupErr := r.binary, r.home, r.closed, r.ephemeralCleanupErr
	if !closed && cleanupErr == nil {
		ctx, operationCancel = context.WithCancel(ctx)
		operation = make(chan struct{})
		if r.ephemeralCancels == nil {
			r.ephemeralCancels = make(map[chan struct{}]context.CancelFunc)
		}
		r.ephemeralCancels[operation] = operationCancel
		r.operations.Add(1)
	}
	r.mu.Unlock()
	if cleanupErr != nil {
		return result, catalog, cleanupErr
	}
	if closed {
		return result, catalog, errors.New("DSH runner is closed")
	}
	if q.Binary != "" {
		binary = q.Binary
	}
	binary, err = dshBinary(binary)
	if err != nil {
		return result, catalog, err
	}
	node, anchor, err := dshMemoryInstallation(binary)
	if err != nil {
		return result, catalog, err
	}
	selection.CWD, err = WorkingDirectory(q.WorkingDirectory)
	if err != nil {
		return result, catalog, err
	}
	// 按普通 Host 的启动来源解析，仅私有协议可见；不改变子进程的 HOME 屏障。
	userHome, homeErr := os.UserHomeDir()
	if homeErr != nil {
		return result, catalog, errors.New("DSH workflow source is unavailable")
	}
	selection.Home = dshAttachmentHome(&exec.Cmd{Dir: selection.CWD, Env: append(os.Environ(), "DSH_HOME="+home)}, userHome)
	if home == "" {
		selection.Home = dshAttachmentHome(&exec.Cmd{Dir: selection.CWD, Env: os.Environ()}, userHome)
	}
	if selection.Home == "" {
		return result, catalog, errors.New("DSH workflow source is unavailable")
	}
	identity := fmt.Sprintf("%s\x00%s\x00web\x00%s\x00workflow-v1", anchor, selection.Home, selection.CWD)
	selection.Source = fmt.Sprintf("dsh:rc.3:%x", sha256.Sum256([]byte(anchor+"\x00"+selection.Home)))
	selection.Scope = fmt.Sprintf("%x", sha256.Sum256([]byte(identity)))
	// 生产调用方使用自有临时根目录；检查命令由 tools/run.sh 提供 TMPDIR。
	// 子进程使用独立的 home、缓存和数据路径，不使用 runner 的产品 home。
	base, err := dshBridgeTempBase()
	if err != nil {
		return result, catalog, err
	}
	root, err := os.MkdirTemp(base, "spool-dsh-ephemeral-")
	if err != nil {
		return result, catalog, err
	}
	remove := true
	defer func() {
		if remove {
			err = errors.Join(err, os.RemoveAll(root))
		}
	}()
	// rc.3 的请求归因允许 home 不可写，并将随机标识保留在内存中。
	// 文件屏障也阻止这一附带的持久化行为。
	if err = os.WriteFile(filepath.Join(root, "no-storage"), nil, 0400); err != nil {
		return result, catalog, err
	}
	for _, name := range []string{"tmp", "assets"} {
		if err = os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			return result, catalog, err
		}
	}
	for _, name := range []string{"bootstrap.mjs", "kernel.mjs", "provider.mjs"} {
		body, readErr := dshMemoryAssets.ReadFile("dshmemory/" + name)
		if readErr != nil {
			return result, catalog, readErr
		}
		if err = os.WriteFile(filepath.Join(root, "assets", name), body, 0600); err != nil {
			return result, catalog, err
		}
	}
	cmd := exec.CommandContext(context.Background(), node, "--experimental-import-meta-resolve", filepath.Join(root, "assets", "bootstrap.mjs"), anchor, filepath.Join(root, "kernel.yml"))
	cmd.Dir, cmd.Env, cmd.WaitDelay = root, dshMemoryEnvironment(root), 2*time.Second
	control, err := configureDSHCommand(cmd)
	if err != nil {
		return result, catalog, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return result, catalog, errors.Join(err, control.stop())
	}
	defer stdin.Close()
	stdout, stdoutWriter, err := os.Pipe()
	if err != nil {
		return result, catalog, errors.Join(err, control.stop())
	}
	defer stdout.Close()
	defer stdoutWriter.Close()
	cmd.Stdout = stdoutWriter
	// 原生启动诊断可能包含凭据或转录正文。
	cmd.Stderr = io.Discard
	if err = cmd.Start(); err != nil {
		return result, catalog, errors.Join(err, control.stop())
	}
	// 显式管道避免在没有进程组启动器的平台上，cmd.Wait 提前关闭
	// StdoutPipe，导致最终帧尚未读取完毕。
	_ = stdoutWriter.Close()
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	var cleanupObserved atomic.Bool
	var readerExited, nativeExited chan struct{}
	defer func() {
		// 私有取消先让原生消费者和锁内凭据刷新完成；不立即杀死刷新持有者。
		select {
		case <-done:
		default:
			written := make(chan struct{})
			go func() { _, _ = stdin.Write([]byte("{\"type\":\"cancel\"}\n")); close(written) }()
			select {
			case <-written:
			case <-time.After(time.Second):
				_ = stdin.Close()
				<-written
			}
			if nativeExited != nil {
				select {
				case <-done:
				case <-nativeExited:
					// macOS 的存活进程组 anchor 在 native 子进程退出并关闭 stdout 后
					// 仍等待 control.stop；不能把 anchor 的存活误判为原生清理超时。
				case <-time.After(45 * time.Second):
					remove = false
					err = errors.Join(err, fmt.Errorf("%w: owned run %s", errDSHEphemeralCleanupUnverified, root))
				}
			}
		}
		stopErr := control.stop()
		select {
		case <-done:
			if stopErr != nil {
				remove = false
				err = errors.Join(err, fmt.Errorf("%w: owned run %s", errDSHEphemeralCleanupUnverified, root), stopErr)
			}
		case <-time.After(5 * time.Second):
			err = errors.Join(err, fmt.Errorf("%w: owned run %s", errDSHEphemeralCleanupUnverified, root), stopErr)
			remove = false
			// 未确认停止的运行保留自有目录，不能由稍后根进程退出隐式清除门控。
		}
		_ = stdout.Close()
		if readerExited != nil {
			<-readerExited
		}
		if cleanupObserved.Load() {
			remove = false
			err = errors.Join(err, fmt.Errorf("%w: owned run %s", errDSHEphemeralCleanupUnverified, root))
		}
	}()
	if err = control.started(); err != nil {
		return result, catalog, err
	}
	frames := make(chan dshMemoryRead, 16)
	readerExited = make(chan struct{})
	nativeExited = make(chan struct{})
	readCtx, readCancel := context.WithCancel(context.Background())
	defer readCancel()
	go func() {
		defer close(readerExited)
		if readDSHMemoryFrames(readCtx, stdout, frames, &cleanupObserved) {
			close(nativeExited)
		}
	}()
	write := func(value any) error {
		body, marshalErr := json.Marshal(value)
		if marshalErr != nil || len(body) >= dshMaxMessage {
			return errors.New("DSH ephemeral input is unavailable or too large")
		}
		written := make(chan error, 1)
		go func() {
			_, writeErr := stdin.Write(append(body, '\n'))
			written <- writeErr
		}()
		select {
		case writeErr := <-written:
			return writeErr
		case <-ctx.Done():
			_ = stdin.Close() // 清理进程前解除自有写入任务的阻塞。
			<-written
			return ctx.Err()
		}
	}
	if err = write(selection); err != nil {
		return result, catalog, err
	}
	ready, submitted, environmentSent := false, false, false
	for {
		select {
		case <-ctx.Done():
			return result, catalog, ctx.Err()
		case event, open := <-frames:
			if !open || event.err != nil {
				return result, catalog, errors.Join(errors.New("DSH ephemeral ended without a final result"), event.err)
			}
			frame := event.frame
			switch frame.Type {
			case "environment":
				if ready || environmentSent {
					return result, catalog, errors.New("DSH ephemeral returned an invalid environment request")
				}
				environmentSent = true
				values, envErr := dshMemoryRequestedEnvironment(frame.Names)
				if envErr != nil {
					return result, catalog, envErr
				}
				if err = write(map[string]any{"type": "environment", "values": values}); err != nil {
					return result, catalog, err
				}
			case "catalog":
				if mode != "catalog" || !environmentSent {
					return result, catalog, errors.New("DSH ephemeral returned an unexpected catalog")
				}
				catalog = frame.Catalog
				if catalog.Source != selection.Source || catalog.Scope != selection.Scope || catalog.Fingerprint == "" || catalog.SourceFingerprint == "" {
					return result, catalog, errors.New("DSH workflow catalog identity is unavailable")
				}
				return result, catalog, nil
			case "ready":
				if ready {
					return result, catalog, errors.New("DSH ephemeral repeated initialization")
				}
				ready = true
				result.Model, result.ReasoningEffort = frame.Model, frame.ReasoningEffort
				if preflight {
					err = write(map[string]any{"type": "preflight"})
				} else {
					q.restrictHostWrites()
					if err = q.checkBeforeTranscript(ctx); err != nil {
						return result, catalog, err
					}
					err = write(map[string]any{"type": "prompt", "prompt": q.Prompt})
					submitted = err == nil
				}
				if err != nil {
					return result, catalog, err
				}
			case "assistant":
				if !submitted || preflight {
					return result, catalog, errors.New("DSH ephemeral output preceded transcript authorization")
				}
				result.Text += frame.Text
				if emit != nil {
					part := chatmodel.Part{Role: "assistant", Kind: "text", TextOrigin: chatmodel.TextOriginModel, Text: frame.Text}
					if err = emit(AgentEvent{Type: "delta", Text: frame.Text, Part: &part}); err != nil {
						return result, catalog, err
					}
				}
			case "result":
				if !ready || frame.Preflight != preflight || !preflight && (!submitted || frame.Text == "" || frame.Text != result.Text) {
					return result, catalog, errors.New("DSH ephemeral final output did not match its native assistant messages")
				}
				// 刻意不返回 SessionID、历史绑定或原生回合定位信息。
				if !preflight {
					result.Parts = []chatmodel.Part{{Role: "assistant", Kind: "text", TextOrigin: chatmodel.TextOriginModel, Text: result.Text, Model: result.Model}}
					result.PartsFinal = true
				}
				return result, catalog, nil
			case "error":
				if frame.CleanupUnverified {
					remove = false
					return result, catalog, fmt.Errorf("%w: owned run %s", errDSHEphemeralCleanupUnverified, root)
				}
				return result, catalog, fmt.Errorf("DSH ephemeral: %s", frame.Message)
			default:
				return result, catalog, errors.New("DSH ephemeral returned an unknown frame")
			}
		}
	}
}
