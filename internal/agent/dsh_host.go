package agent

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// 仅将连接参数传给 DSH；生产环境继承用户的 home、provider 和 profile 配置。
var dshHostArgs = []string{"--profile", "web", "--no-open", "--host", "127.0.0.1", "--port", "0"}
var dshStartupURL = regexp.MustCompile(`http://127\.0\.0\.1:[0-9]+/[^\s\x1b]*`)
var dshVersionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[a-zA-Z0-9.-]+)?(?:\+[a-zA-Z0-9.-]+)?$`)

type dshHost struct {
	cmd           *exec.Cmd
	control       agentProcessControl
	done          chan struct{}
	startup       *url.URL // 含 token，只留在服务端内存，不写诊断。
	client        *dshClient
	clientID      string
	home          string // 同一 Host 的启动环境与 OS home 解析出的 DSH 存储根，仅供服务端使用。
	binary        string // 原始 DSH 可执行文件；进程所有权包装器可能改写 cmd.Path。
	bridgeMu      sync.RWMutex
	bridgeEnabled bool
	bridgeDir     string
	bridgeSecret  string
	bridgeInfo    DSHMCPBridgeInfo
	policyEnabled bool
	policyDir     string
	policySecret  string
	once          sync.Once
	closeErr      error
	eventsDone    chan struct{}
	outputDone    chan struct{}

	// 由 DSHRunner.mu 保护；已失效的桥接禁止新输入，保留已有连接的读取和清理控制。
	bridgeDisposed bool
}

func stripEnvVar(env []string, name string) []string {
	filtered := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(key, name) {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func dshCommand(ctx context.Context, binary, home string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, binary, args...)
	if home != "" {
		cmd.Env = append(os.Environ(), "DSH_HOME="+home)
	}
	configureAgentEnvironment(cmd)
	return cmd
}

func dshBinary(override string) (string, error) {
	if override == "" {
		override = strings.TrimSpace(os.Getenv("SPOOL_DSH_BIN"))
	}
	if override != "" {
		p, err := exec.LookPath(override)
		if err != nil {
			return "", errors.New("configured DSH executable is unavailable")
		}
		return p, nil
	}
	if p, err := exec.LookPath("dsh"); err == nil {
		return p, nil
	}
	for _, p := range commonAgentPaths("dsh") {
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Mode()&0111 != 0 {
			return p, nil
		}
	}
	return "", errors.New("DSH CLI is not installed or is not available on PATH")
}

// startDSHHost 在启动失败且无法确认清理完成时同时返回 Host 和错误。
// 调用者必须保留该 Host，并在清理失败解决前阻止使用同一 home 再次启动。
func startDSHHost(ctx context.Context, binary, home string, enableMCPBridge bool) (*dshHost, error) {
	args := append([]string(nil), dshHostArgs...)
	var bridgeAssets *dshBridgeAssets
	if enableMCPBridge {
		var err error
		bridgeAssets, err = prepareDSHBridgeAssets()
		if err != nil {
			return nil, err
		}
		// --patch 是 DSH launcher 选项，必须位于 web app 参数（--no-open 等）之前。
		if len(args) >= 2 && args[0] == "--profile" {
			args = append([]string{args[0], args[1], "--patch", bridgeAssets.patchPath}, args[2:]...)
		} else {
			args = append([]string{"--patch", bridgeAssets.patchPath}, args...)
		}
	}
	// companion 从 Host 启动起固定存在；仅在 prepare 时安装会话级策略。
	// 工作流预检不能改变共享配置或重启仍被普通回合引用的 Host。
	policyAssets, err := prepareDSHPolicyAssets()
	if err != nil {
		if bridgeAssets != nil {
			_ = os.RemoveAll(bridgeAssets.dir)
		}
		return nil, err
	}
	args = append([]string{args[0], args[1], "--patch", policyAssets.patchPath}, args[2:]...)
	cleanupAssets := func() {
		if bridgeAssets != nil {
			_ = os.RemoveAll(bridgeAssets.dir)
		}
		if policyAssets != nil {
			_ = os.RemoveAll(policyAssets.dir)
		}
	}
	// 进程寿命由共享 Host 管理，启动请求结束不能终止其他聊天。
	cmd := dshCommand(context.Background(), binary, home, args...)
	// 固定启动目录与实际继承环境，后续相对 DSH_HOME 解析不受进程状态变化影响。
	cmd.Dir, err = os.Getwd()
	if err != nil {
		cleanupAssets()
		return nil, errors.New("DSH host working directory is unavailable")
	}
	cmd.Env = stripEnvVar(stripEnvVar(cmd.Environ(), dshBridgeSecretEnv), dshBridgeLifecycleEnv)
	if bridgeAssets != nil {
		cmd.Env = append(cmd.Env, dshBridgeSecretEnv+"="+bridgeAssets.secret,
			dshBridgeLifecycleEnv+"="+filepath.Join(bridgeAssets.dir, dshBridgeLifecycleFile))
	}
	cmd.Env = stripEnvVar(cmd.Env, dshPolicySecretEnv)
	if policyAssets != nil {
		cmd.Env = append(cmd.Env, dshPolicySecretEnv+"="+policyAssets.secret)
	}
	cmd.WaitDelay = 2 * time.Second
	control, err := configureDSHCommand(cmd)
	if err != nil {
		cleanupAssets()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cleanupAssets()
		return nil, errors.Join(err, control.stop())
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdout.Close()
		cleanupAssets()
		return nil, errors.Join(err, control.stop())
	}
	h := &dshHost{
		cmd:           cmd,
		binary:        binary,
		control:       control,
		done:          make(chan struct{}),
		outputDone:    make(chan struct{}),
		bridgeEnabled: enableMCPBridge,
	}
	if bridgeAssets != nil {
		h.bridgeDir = bridgeAssets.dir
		h.bridgeSecret = bridgeAssets.secret
	}
	if policyAssets != nil {
		h.policyEnabled, h.policyDir, h.policySecret = true, policyAssets.dir, policyAssets.secret
	}
	if err = cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		cleanupAssets()
		return nil, errors.Join(errors.New("DSH host failed to start"), control.stop())
	}
	ready := make(chan *url.URL, 1)
	var scans sync.WaitGroup
	scan := func(reader io.Reader) {
		defer scans.Done()
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 4096), 1<<20)
		for scanner.Scan() {
			for _, text := range dshStartupURL.FindAllString(scanner.Text(), -1) {
				u, e := url.Parse(strings.TrimRight(text, "\"'<>"))
				if e == nil && u.Query().Get("token") != "" {
					select {
					case ready <- u:
					default:
					}
				}
			}
		}
	}
	scans.Add(2)
	go scan(stdout)
	go scan(stderr)
	go func() { scans.Wait(); close(h.outputDone) }()
	go func() { _ = cmd.Wait(); <-h.outputDone; close(h.done) }()
	if err = control.started(); err != nil {
		return h.startupFailed(errors.New("DSH host process ownership could not be verified"))
	}
	return h.awaitReadiness(ctx, ready, 30*time.Second)
}

func (h *dshHost) startupFailed(err error) (*dshHost, error) {
	if cleanupErr := h.Close(); cleanupErr != nil {
		return h, errors.Join(err, cleanupErr)
	}
	return nil, err
}

func (h *dshHost) awaitReadiness(ctx context.Context, ready <-chan *url.URL, timeout time.Duration) (*dshHost, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case h.startup = <-ready:
		return h, nil
	case <-h.done:
		return h.startupFailed(errors.New("DSH host exited before API readiness"))
	case <-h.outputDone:
		return h.startupFailed(errors.New("DSH host output ended before API readiness"))
	case <-ctx.Done():
		return h.startupFailed(ctx.Err())
	case <-timer.C:
		return h.startupFailed(errors.New("DSH host API startup timed out"))
	}
}

func (h *dshHost) connect(ctx context.Context) (*dshStream, error) {
	if h.client != nil {
		h.client.Close()
		if h.eventsDone != nil {
			<-h.eventsDone
			h.eventsDone = nil
		}
		h.client = nil
	}
	client, err := connectDSH(ctx, h.startup)
	if err != nil {
		return nil, err
	}
	events, err := client.open(ctx, "$events", map[string]any{})
	if err != nil {
		client.Close()
		return nil, err
	}
	var ready struct {
		Type     string `json:"type"`
		ClientID string `json:"clientId"`
		Host     struct {
			Home string `json:"home"`
		} `json:"host"`
	}
	if err = events.next(ctx, &ready); err != nil || ready.Type != "ready" || !validDSHID(ready.ClientID) {
		events.close()
		client.Close()
		return nil, errors.New("DSH event generation is not ready")
	}
	h.client, h.clientID = client, ready.ClientID
	h.home = dshAttachmentHome(h.cmd, ready.Host.Home)
	if h.bridgeEnabled {
		if err = h.handshakeBridge(ctx); err != nil {
			events.close()
			client.Close()
			h.client, h.clientID = nil, ""
			return nil, err
		}
	}
	return events, nil
}

// rc.3 的 ready.host.home 是 OS home，不是 DSH_HOME；原生存储另按启动环境解析。
func dshAttachmentHome(cmd *exec.Cmd, userHome string) string {
	if cmd == nil || !filepath.IsAbs(userHome) {
		return ""
	}
	home := ""
	for _, entry := range cmd.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok && (key == "DSH_HOME" || runtime.GOOS == "windows" && strings.EqualFold(key, "DSH_HOME")) {
			home = value
		}
	}
	home = strings.TrimSpace(home)
	if home == "" {
		home = filepath.Join(userHome, ".dsh")
	}
	if home == "~" {
		home = userHome
	} else if strings.HasPrefix(home, "~/") || strings.HasPrefix(home, "~\\") {
		home = filepath.Join(userHome, home[2:])
	}
	if !filepath.IsAbs(home) {
		if !filepath.IsAbs(cmd.Dir) {
			return ""
		}
		home = filepath.Join(cmd.Dir, home)
	}
	home, err := filepath.Abs(home)
	if err != nil || strings.ContainsAny(home, "\x00\r\n") {
		return ""
	}
	return home
}

func (h *dshHost) Close() error {
	h.once.Do(func() {
		if h.client != nil {
			h.client.Close()
		}
		if h.eventsDone != nil {
			<-h.eventsDone
		}
		// 先让 DSH 正常退出，再验证并回收仍属于本次启动的后代。
		select {
		case <-h.done:
		default:
			if h.cmd == nil {
				break
			}
			if h.control.interrupt != nil {
				_ = h.control.interrupt()
			} else {
				_ = h.cmd.Process.Signal(os.Interrupt)
			}
			timer := time.NewTimer(3 * time.Second)
			select {
			case <-h.done:
			case <-h.outputDone:
			case <-timer.C:
			}
			timer.Stop()
		}
		h.closeErr = h.control.stop()
		confirmedExit := false
		select {
		case <-h.done:
			confirmedExit = true
		case <-time.After(5 * time.Second):
			h.closeErr = errors.Join(h.closeErr, errors.New("DSH host cleanup is unverified"))
		}
		h.bridgeMu.Lock()
		bridgeDir := h.bridgeDir
		h.bridgeDir = ""
		h.bridgeSecret = ""
		h.bridgeMu.Unlock()
		policyDir := h.policyDir
		h.policyDir, h.policySecret = "", ""
		for _, dir := range []string{bridgeDir, policyDir} {
			if dir == "" {
				continue
			}
			if confirmedExit {
				_ = os.RemoveAll(dir)
			} else {
				done := h.done
				go func() {
					<-done
					_ = os.RemoveAll(dir)
				}()
			}
		}
	})
	return h.closeErr
}
