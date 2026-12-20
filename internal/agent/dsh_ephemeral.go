package agent

import (
	"bufio"
	"context"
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
	"time"

	chatmodel "spool/internal/model"
)

//go:embed dshmemory/bootstrap.mjs dshmemory/kernel.mjs
var dshMemoryAssets embed.FS

// 出现此哨兵错误时，调用方必须保留本次操作的清理门控。
// 该错误不表示需要停止共享的产品 Host。
var errDSHEphemeralCleanupUnverified = errors.New("DSH ephemeral cleanup_unverified")

// 仅解析已核实的安装启动器格式，不执行启动器来发现模块。
// 无法公开解析依赖图的打包或私有安装必须拒绝执行。
var dshMemoryLauncher = regexp.MustCompile(`(?m)^exec "([^"\r\n]+)" "([^"\r\n]+)" "\$@"\s*$`)

type dshMemorySelection struct {
	Provider        string `json:"provider"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	SystemPrompt    string `json:"systemPrompt,omitempty"`
}

type dshMemoryFrame struct {
	Type            string `json:"type"`
	Text            string `json:"text"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoningEffort"`
	Message         string `json:"message"`
	Preflight       bool   `json:"preflight"`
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
	selection := dshMemorySelection{Provider: "deepseek-official", SystemPrompt: q.SystemPrompt}
	if !q.SummaryOnly && !(q.NotesOnly && q.ephemeralMeetingSession()) {
		return selection, errors.New("DSH memory execution requires an ephemeral summary or meeting request")
	}
	if err := validateMeetingNotesRequest(q); err != nil {
		return selection, err
	}
	if q.NativeSessionID != "" || q.NativeSessionPath != "" || q.ForkThroughTurn != "" || q.MCP != nil ||
		libraryRuntimeKey(AgentRequest{Library: q.Library}) != "" || len(q.WritableDirectories) != 0 || len(q.Attachments) != 0 || len(q.Files) != 0 || q.MeetingReceiver != "" {
		return selection, errors.New("DSH ephemeral execution cannot inherit history, tools, attachments, or host grants")
	}
	settings := effectiveAgentConfigOptions(q)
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
	if selection.Provider != "deepseek-official" {
		return selection, errors.New("DSH ephemeral execution supports only the environment-key DeepSeek API route; dynamic or account credentials are unavailable")
	}
	key := strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY"))
	if key == "" || strings.ContainsAny(key, "\r\n\x00") {
		return selection, errors.New("DSH ephemeral execution requires an authorized DEEPSEEK_API_KEY in the launch environment; native credential stores are not accessed")
	}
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
		"DEEPSEEK_API_KEY=" + os.Getenv("DEEPSEEK_API_KEY"),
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

func (r *DSHRunner) executeDSHMemory(ctx context.Context, q AgentRequest, emit func(AgentEvent) error, preflight bool) (result AgentResult, err error) {
	selection, err := dshMemoryRequest(q)
	if err != nil {
		return result, err
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	r.mu.Lock()
	binary, closed := r.binary, r.closed
	r.mu.Unlock()
	if closed {
		return result, errors.New("DSH runner is closed")
	}
	if q.Binary != "" {
		binary = q.Binary
	}
	binary, err = dshBinary(binary)
	if err != nil {
		return result, err
	}
	node, anchor, err := dshMemoryInstallation(binary)
	if err != nil {
		return result, err
	}
	// 生产调用方使用自有临时根目录；检查命令由 tools/run.sh 提供 TMPDIR。
	// 子进程使用独立的 home、缓存和数据路径，不使用 runner 的产品 home。
	base, err := dshBridgeTempBase()
	if err != nil {
		return result, err
	}
	root, err := os.MkdirTemp(base, "spool-dsh-ephemeral-")
	if err != nil {
		return result, err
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
		return result, err
	}
	for _, name := range []string{"tmp", "assets"} {
		if err = os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			return result, err
		}
	}
	for _, name := range []string{"bootstrap.mjs", "kernel.mjs"} {
		body, readErr := dshMemoryAssets.ReadFile("dshmemory/" + name)
		if readErr != nil {
			return result, readErr
		}
		if err = os.WriteFile(filepath.Join(root, "assets", name), body, 0600); err != nil {
			return result, err
		}
	}
	cmd := exec.CommandContext(context.Background(), node, filepath.Join(root, "assets", "bootstrap.mjs"), anchor, filepath.Join(root, "kernel.yml"))
	cmd.Dir, cmd.Env, cmd.WaitDelay = root, dshMemoryEnvironment(root), 2*time.Second
	control, err := configureDSHCommand(cmd)
	if err != nil {
		return result, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return result, errors.Join(err, control.stop())
	}
	defer stdin.Close()
	stdout, stdoutWriter, err := os.Pipe()
	if err != nil {
		return result, errors.Join(err, control.stop())
	}
	defer stdout.Close()
	defer stdoutWriter.Close()
	cmd.Stdout = stdoutWriter
	// 原生启动诊断可能包含凭据或转录正文。
	cmd.Stderr = io.Discard
	if err = cmd.Start(); err != nil {
		return result, errors.Join(err, control.stop())
	}
	// 显式管道避免在没有进程组启动器的平台上，cmd.Wait 提前关闭
	// StdoutPipe，导致最终帧尚未读取完毕。
	_ = stdoutWriter.Close()
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	defer func() {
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
			// 只有自有后代进程的清理也已确认，稍后根进程退出才足以删除目录。
			// 否则保留本次运行，并维持清理门控。
			if stopErr == nil {
				go func() { <-done; _ = os.RemoveAll(root) }()
			}
		}
	}()
	if err = control.started(); err != nil {
		return result, err
	}
	frames := make(chan dshMemoryFrame)
	readDone := make(chan error, 1)
	readCtx, readCancel := context.WithCancel(context.Background())
	defer readCancel()
	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 4096), dshMaxMessage)
		for scanner.Scan() {
			var frame dshMemoryFrame
			if json.Unmarshal(scanner.Bytes(), &frame) != nil {
				readDone <- errors.New("DSH ephemeral returned an invalid frame")
				return
			}
			select {
			case frames <- frame:
			case <-readCtx.Done():
				readDone <- readCtx.Err()
				return
			}
		}
		readDone <- errors.Join(errors.New("DSH ephemeral ended without a final result"), scanner.Err())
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
		return result, err
	}
	ready, submitted := false, false
	for {
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case readErr := <-readDone:
			return result, readErr
		case frame := <-frames:
			switch frame.Type {
			case "ready":
				if ready {
					return result, errors.New("DSH ephemeral repeated initialization")
				}
				ready = true
				result.Model, result.ReasoningEffort = frame.Model, frame.ReasoningEffort
				if preflight {
					err = write(map[string]any{"type": "preflight"})
				} else {
					q.restrictHostWrites()
					if err = q.checkBeforeTranscript(ctx); err != nil {
						return result, err
					}
					err = write(map[string]any{"type": "prompt", "prompt": q.Prompt})
					submitted = err == nil
				}
				if err != nil {
					return result, err
				}
			case "assistant":
				if !submitted || preflight {
					return result, errors.New("DSH ephemeral output preceded transcript authorization")
				}
				result.Text += frame.Text
				if emit != nil {
					if err = emit(AgentEvent{Type: "delta", Text: frame.Text}); err != nil {
						return result, err
					}
				}
			case "result":
				if !ready || frame.Preflight != preflight || !preflight && (!submitted || frame.Text == "" || frame.Text != result.Text) {
					return result, errors.New("DSH ephemeral final output did not match its native assistant messages")
				}
				// 刻意不返回 SessionID、历史绑定或原生回合定位信息。
				if !preflight {
					result.Parts = []chatmodel.Part{{Role: "assistant", Kind: "text", Text: result.Text, Model: result.Model}}
					result.PartsFinal = true
				}
				return result, nil
			case "error":
				return result, fmt.Errorf("DSH ephemeral: %s", frame.Message)
			default:
				return result, errors.New("DSH ephemeral returned an unknown frame")
			}
		}
	}
}
