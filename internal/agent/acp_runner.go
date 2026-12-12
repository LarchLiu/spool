package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	chatmodel "spool/internal/model"
	"spool/internal/netproxy"
	"spool/sdk/acp"
)

// ACPProfile 只由可信宿主 Go 代码配置，不是 HTTP 请求／已注册的公共 Agent。
type ACPProfile struct {
	Backend    chatmodel.Backend
	Executable string
	Args       []string
	Env        []string
	RemoveEnv  []string
	Revision   string
	// SessionConfig 仅由可信 Go 宿主配置，不接收公共请求中的任意配置。
	SessionConfig []acp.ConfigSetting
}

type ACPRunner struct {
	mu          sync.Mutex
	profiles    map[chatmodel.Backend]ACPProfile
	chats       map[string]*acpChat
	hooks       map[string]ACPChatHooks
	closed      bool
	runs        sync.WaitGroup
	processes   sync.WaitGroup
	cleanupErr  error
	idle        time.Duration
	cancelGrace time.Duration
}

type acpChat struct {
	profile           ACPProfile
	binary, directory string
	env               []string
	mcp               MCPServer
	process           *acpProcess
	busy              bool
	cancelTurn        context.CancelFunc
	timer             *time.Timer
	idleSince         time.Time
}

var _ AgentRunner = (*ACPRunner)(nil)

func NewACPRunner(profiles ...ACPProfile) (*ACPRunner, error) {
	r := &ACPRunner{chats: make(map[string]*acpChat), idle: defaultAgentIdleTimeout, cancelGrace: agentExitGracePeriod}
	if err := r.ConfigureProfiles(profiles); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *ACPRunner) ConfigureProfiles(profiles []ACPProfile) error {
	configured := make(map[chatmodel.Backend]ACPProfile, len(profiles))
	for _, profile := range profiles {
		id, ok := strings.CutPrefix(string(profile.Backend), "acp:")
		if !ok || id == "" || len(id) > 128 || profile.Executable == "" || strings.ContainsRune(profile.Executable, 0) {
			return errors.New("invalid internal ACP profile")
		}
		for _, c := range id {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
				return errors.New("invalid internal ACP profile identity")
			}
		}
		if _, exists := configured[profile.Backend]; exists {
			return errors.New("duplicate internal ACP profile")
		}
		for _, arg := range profile.Args {
			if strings.ContainsRune(arg, 0) {
				return errors.New("invalid ACP argument")
			}
		}
		for _, entry := range profile.Env {
			key, _, ok := strings.Cut(entry, "=")
			if !ok || key == "" || strings.ContainsRune(entry, 0) {
				return errors.New("invalid ACP environment entry")
			}
		}
		for _, key := range profile.RemoveEnv {
			if key == "" || strings.ContainsAny(key, "=\x00") {
				return errors.New("invalid ACP environment removal")
			}
		}
		seenConfig := make(map[string]bool)
		profile.SessionConfig = slices.Clone(profile.SessionConfig)
		for i, setting := range profile.SessionConfig {
			if !acp.ValidSessionID(setting.ConfigID) || seenConfig[setting.ConfigID] || setting.Value.Type != "select" && setting.Value.Type != "boolean" {
				return errors.New("invalid ACP session configuration")
			}
			seenConfig[setting.ConfigID] = true
			profile.SessionConfig[i].Value.Raw = slices.Clone(setting.Value.Raw)
		}
		profile.Args, profile.Env, profile.RemoveEnv = slices.Clone(profile.Args), slices.Clone(profile.Env), slices.Clone(profile.RemoveEnv)
		configured[profile.Backend] = profile
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return errors.New("ACP runner is closed")
	}
	r.profiles = configured
	return nil
}

func (r *ACPRunner) profile(backend chatmodel.Backend) (ACPProfile, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return ACPProfile{}, errors.New("ACP runner is closed")
	}
	profile, ok := r.profiles[backend]
	if !ok {
		return ACPProfile{}, errors.New("internal ACP profile is not configured")
	}
	return profile, nil
}

func (r *ACPRunner) Binary(backend chatmodel.Backend) (string, error) {
	profile, err := r.profile(backend)
	if err != nil {
		return "", err
	}
	env, err := acpEnvironment(profile, profile.Executable, "")
	if err != nil {
		return "", err
	}
	return resolveACPExecutable(profile.Executable, env)
}

// 相对 executable 和 PATH 项以宿主 cwd 为基准固定，不能在切换到项目后重新解析。
func resolveACPExecutable(name string, env []string) (string, error) {
	lookup := func(key string) string {
		for i := len(env) - 1; i >= 0; i-- {
			k, value, _ := strings.Cut(env[i], "=")
			if k == key || runtime.GOOS == "windows" && strings.EqualFold(k, key) {
				return value
			}
		}
		return ""
	}
	check := func(path string) (string, error) {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		if runtime.GOOS != "windows" {
			return exec.LookPath(absolute)
		}
		candidates := []string{absolute}
		if filepath.Ext(absolute) == "" {
			extensions := lookup("PATHEXT")
			if extensions == "" {
				extensions = ".COM;.EXE;.BAT;.CMD"
			}
			candidates = nil
			for _, ext := range strings.Split(extensions, ";") {
				if strings.HasPrefix(ext, ".") && !strings.ContainsAny(ext, `/\\`) {
					candidates = append(candidates, absolute+ext)
				}
			}
		}
		for _, candidate := range candidates {
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate, nil
			}
		}
		return "", exec.ErrNotFound
	}
	if filepath.IsAbs(name) || strings.ContainsRune(name, '/') || runtime.GOOS == "windows" && strings.ContainsAny(name, `\\:`) {
		if binary, err := check(name); err == nil {
			return binary, nil
		}
	} else {
		for _, directory := range filepath.SplitList(lookup("PATH")) {
			if directory == "" {
				continue
			}
			if binary, err := check(filepath.Join(directory, name)); err == nil {
				return binary, nil
			}
		}
	}
	return "", errors.New("configured ACP executable is unavailable")
}

func acpEnvironment(profile ACPProfile, binary, directory string) ([]string, error) {
	keyOf := func(key string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(key)
		}
		return key
	}
	remove := map[string]bool{"SPOOL_AGENT_MCP_AUTHORIZATION": true}
	for _, key := range profile.RemoveEnv {
		remove[keyOf(key)] = true
	}
	for _, entry := range profile.Env {
		key, _, _ := strings.Cut(entry, "=")
		remove[keyOf(key)] = true
	}
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool { key, _, _ := strings.Cut(entry, "="); return remove[keyOf(key)] })
	for _, entry := range profile.Env {
		key, _, _ := strings.Cut(entry, "=")
		if keyOf(key) != "SPOOL_AGENT_MCP_AUTHORIZATION" {
			env = append(env, entry)
		}
	}
	cmd := exec.Command(binary)
	cmd.Dir, cmd.Env = directory, env
	configureAgentEnvironment(cmd)
	return netproxy.Environment(cmd.Environ())
}

func validateACPRequest(request AgentRequest) error {
	if !chatmodel.ValidID(request.ChatID) {
		return errors.New("invalid ACP chat ID")
	}
	if request.Prompt == "" || len(request.Prompt) > chatmodel.MaxMessageBytes {
		return errors.New("ACP message must be nonempty and at most 128 KB")
	}
	if request.NativeSessionID != "" && !acp.ValidSessionID(request.NativeSessionID) {
		return errors.New("invalid ACP session ID")
	}
	if request.Model != "" || request.ReasoningEffort != "" || request.PermissionMode != "" {
		return errors.New("ACP config selection is not implemented yet; no message was sent")
	}
	if request.StageReadOnly || request.NotesOnly || request.SummaryOnly || request.DialogueReview || request.EphemeralNotes || request.MeetingReceiver != "" {
		return errors.New("unsupported_bot_policy: ACP has no verified isolated workflow; no message was sent")
	}
	if request.SystemPrompt != "" || len(request.WritableDirectories) != 0 || request.ForkThroughTurn != "" || request.NativeSessionPath != "" || len(request.Attachments) != 0 || len(request.Files) != 0 || len(request.Library.MCPs) != 0 || len(request.Library.Skills) != 0 {
		return errors.New("ACP request contains unsupported context or input; no message was sent")
	}
	if chatmodel.ParseSlashCommand(request.Prompt) != nil {
		return errors.New("ACP agent commands are not implemented; no message was sent")
	}
	return validateMCP(requestMCP(request))
}

func sameACPProfile(a, b ACPProfile) bool {
	left, _ := json.Marshal(a.SessionConfig)
	right, _ := json.Marshal(b.SessionConfig)
	return a.Backend == b.Backend && a.Executable == b.Executable && a.Revision == b.Revision && slices.Equal(a.Args, b.Args) && slices.Equal(a.Env, b.Env) && slices.Equal(a.RemoveEnv, b.RemoveEnv) && string(left) == string(right)
}

func (r *ACPRunner) reserve(request AgentRequest, profile ACPProfile, binary string, env []string, cancel context.CancelFunc) (*acpChat, *acpProcess, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, nil, errors.New("ACP runner is closed")
	}
	chat := r.chats[request.ChatID]
	if chat != nil && chat.busy {
		return nil, nil, errors.New("chat already has a running ACP turn")
	}
	var previous *acpProcess
	if chat != nil {
		p := chat.process
		alive := p != nil && p.ctx.Err() == nil
		if alive {
			select {
			case <-p.connection.Done():
				alive = false
			default:
			}
		}
		matches := alive && sameACPProfile(chat.profile, profile) && chat.binary == binary && chat.directory == request.WorkingDirectory && slices.Equal(chat.env, env) && chat.mcp == requestMCP(request)
		if request.NativeSessionID != "" && (!matches || request.NativeSessionID != p.sessionID()) {
			return nil, nil, errors.New("ACP session cannot be restored by this first-stage runner; no message was sent")
		}
		if chat.timer != nil {
			chat.timer.Stop()
		}
		if !matches {
			previous = p
			chat.process = nil
		}
	} else {
		if request.NativeSessionID != "" {
			return nil, nil, errors.New("ACP session cannot be restored by this first-stage runner; no message was sent")
		}
		chat = &acpChat{}
		r.chats[request.ChatID] = chat
	}
	chat.profile, chat.binary, chat.directory, chat.env, chat.mcp = profile, binary, request.WorkingDirectory, env, requestMCP(request)
	chat.busy, chat.cancelTurn = true, cancel
	r.runs.Add(1)
	return chat, previous, nil
}

func (r *ACPRunner) scheduleIdleLocked(id string, chat *acpChat) {
	if chat.timer != nil {
		chat.timer.Stop()
	}
	deadline := chat.idleSince.Add(r.idle)
	chat.timer = time.AfterFunc(time.Until(deadline), func() {
		r.mu.Lock()
		if r.chats[id] != chat || chat.busy || time.Now().Before(chat.idleSince.Add(r.idle)) {
			r.mu.Unlock()
			return
		}
		// 在 reservation 锁内标记进程失效，防止新回合复用后被旧计时器取消。
		// 回收完成前保留 reservation；新回合会等待旧 owned 进程退出。
		if p := chat.process; p != nil {
			p.mu.Lock()
			if p.observer == nil || !p.observer.busy() {
				p.cancel()
			}
			p.mu.Unlock()
		}
		r.mu.Unlock()
	})
}

func (r *ACPRunner) SetIdleTimeout(idle time.Duration) {
	if idle <= 0 {
		idle = defaultAgentIdleTimeout
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.idle = idle
	for id, chat := range r.chats {
		if !chat.busy {
			r.scheduleIdleLocked(id, chat)
		}
	}
}

func (r *ACPRunner) Stop(chatID string) {
	r.mu.Lock()
	chat := r.chats[chatID]
	if chat == nil {
		r.mu.Unlock()
		return
	}
	cancel := chat.cancelTurn
	if chat.process != nil && chat.process.observer != nil {
		chat.process.observer.stopRequests()
	}
	if cancel == nil && chat.process != nil {
		// 空闲停止与后续 reserve 原子排序，不取消刚复用同一进程的新回合。
		chat.process.cancel()
	}
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (r *ACPRunner) Close() error {
	r.mu.Lock()
	r.closed = true
	for _, chat := range r.chats {
		if chat.process != nil && chat.process.observer != nil {
			chat.process.observer.stopRequests()
		}
		if chat.timer != nil {
			chat.timer.Stop()
		}
		if chat.cancelTurn != nil {
			chat.cancelTurn()
		} else if chat.process != nil {
			chat.process.cancel()
		}
	}
	r.mu.Unlock()
	r.runs.Wait()
	r.processes.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cleanupErr
}

func (r *ACPRunner) Run(ctx context.Context, request AgentRequest, emit func(AgentEvent) error) (result AgentResult, runErr error) {
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := validateACPRequest(request); err != nil {
		return result, err
	}
	profile, err := r.profile(request.Backend)
	if err != nil {
		return result, err
	}
	request.WorkingDirectory, err = WorkingDirectory(request.WorkingDirectory)
	if err != nil {
		return result, err
	}
	env, err := acpEnvironment(profile, profile.Executable, request.WorkingDirectory)
	if err != nil {
		return result, err
	}
	binary, err := resolveACPExecutable(profile.Executable, env)
	if err != nil {
		return result, err
	}
	if request.Binary != "" && request.Binary != binary {
		return result, errors.New("ACP executable does not match the trusted profile")
	}
	// 输出、RPC 错误和 stderr 均使用实际继承的凭据，而不只使用 profile 覆盖项。
	profile.Env = slices.Clone(env)
	turnCtx, cancel := context.WithCancel(ctx)
	chat, previous, err := r.reserve(request, profile, binary, env, cancel)
	if err != nil {
		cancel()
		return result, err
	}
	if emit == nil {
		emit = func(AgentEvent) error { return nil }
	}
	reusable := false
	defer func() {
		cancel()
		r.mu.Lock()
		p := chat.process
		keep := reusable && !request.ReapAfterTurn && !r.closed && p != nil && p.ctx.Err() == nil
		if keep {
			select {
			case <-p.connection.Done():
				keep = false
			default:
			}
		}
		if keep {
			chat.busy, chat.cancelTurn = false, nil
			chat.idleSince = time.Now()
			r.scheduleIdleLocked(request.ChatID, chat)
		}
		r.mu.Unlock()
		if !keep {
			if p != nil {
				p.cancel()
				<-p.done
				runErr = errors.Join(runErr, p.cleanupErr)
			}
			r.mu.Lock()
			if r.chats[request.ChatID] == chat {
				delete(r.chats, request.ChatID)
			}
			chat.busy, chat.cancelTurn = false, nil
			r.mu.Unlock()
		}
		if runErr != nil {
			runErr = sanitizeACPError(runErr, profile, requestMCP(request), p)
		}
		r.runs.Done()
	}()
	if previous != nil {
		previous.cancel()
		<-previous.done
		if previous.cleanupErr != nil {
			return result, previous.cleanupErr
		}
	}
	if err := turnCtx.Err(); err != nil {
		return result, err
	}
	p := chat.process
	if p == nil {
		r.mu.Lock()
		hooks, observed := r.hooks[request.ChatID]
		r.mu.Unlock()
		var observer *acpObserver
		if observed {
			observer = newACPObserver(r, request.ChatID, hooks)
		}
		p, err = startACPProcess(profile, binary, request.WorkingDirectory, env, observer)
		if err != nil {
			return result, err
		}
		r.mu.Lock()
		chat.process = p
		r.processes.Add(1)
		r.mu.Unlock()
		go func() {
			defer r.processes.Done()
			<-p.done
			r.mu.Lock()
			r.cleanupErr = errors.Join(r.cleanupErr, p.cleanupErr)
			if r.chats[request.ChatID] == chat && chat.process == p && !chat.busy {
				if chat.timer != nil {
					chat.timer.Stop()
				}
				delete(r.chats, request.ChatID)
			}
			r.mu.Unlock()
		}()
		p.mu.Lock()
		p.protected = protectedACPValues(p.profile, chat.mcp)
		p.mu.Unlock()
		if err := p.client.Initialize(turnCtx); err != nil {
			return result, err
		}
		p.mu.Lock()
		p.initialized = true
		p.mu.Unlock()
		servers := []acp.HTTPMCPServer{}
		if chat.mcp != (MCPServer{}) {
			servers = append(servers, acp.HTTPMCPServer{Type: "http", Name: applicationMCPName + "_code_mode_" + strings.ReplaceAll(newUUID(), "-", ""), URL: chat.mcp.URL,
				Headers: []acp.HTTPHeader{{Name: "Authorization", Value: "Bearer " + chat.mcp.Token}}})
		}
		p.mu.Lock()
		p.creatingSession = true
		p.mu.Unlock()
		session, err := p.client.NewSession(turnCtx, request.WorkingDirectory, servers)
		if err != nil {
			return result, err
		}
		if sanitizeACPText(session.SessionID, p.profile, chat.mcp) != session.SessionID {
			return result, errors.New("ACP session ID contains a protected value")
		}
		if err := p.bindSession(session); err != nil {
			return result, err
		}
		if p.observer != nil {
			if err := p.observer.bind(turnCtx); err != nil {
				return result, err
			}
		}
	}
	result.SessionID = p.sessionID()
	if err := emit(AgentEvent{Type: "session", SessionID: result.SessionID, WorkingDirectory: request.WorkingDirectory}); err != nil {
		return result, err
	}
	if err := p.applySessionConfig(turnCtx, profile.SessionConfig, request); err != nil {
		return result, err
	}
	if err := request.checkBeforeTranscript(turnCtx); err != nil {
		return result, err
	}
	turn := newACPTurn(turnCtx, cancel, request, emit, p)
	p.mu.Lock()
	// 将构造期间到达的完整配置与 active 绑定原子排序。
	turn.readConfig(p.session.ConfigOptions)
	turn.result.ACPState = p.state.sanitize(turn.protected)
	p.active = turn
	p.mu.Unlock()
	defer func() {
		var events []acpObservedEvent
		var finishErr error
		p.mu.Lock()
		if p.observer != nil {
			p.observer.mu.Lock()
			events, finishErr = p.observer.finishRootLocked(turn)
			p.observer.detachLocked(turn)
			p.observer.mu.Unlock()
		} else {
			p.active = nil
		}
		turn.cancel()
		p.mu.Unlock()
		turn.pending.Wait()
		if p.observer != nil {
			finishErr = errors.Join(finishErr, p.observer.publish(p.ctx, events))
			if finishErr != nil {
				runErr = errors.Join(runErr, finishErr)
				reusable = false
			}
		}
		// 所有终态（包括 Agent 自行取消、拒绝和限制）均结算残留输出和工具。
		turn.finish()
		result = turn.snapshot()
		if runErr == nil {
			if err := turn.failure(); err != nil {
				runErr = err
				reusable = false
			}
		}
	}()
	if p.observer != nil {
		if err := p.observer.frontTasks(turn); err != nil {
			return result, err
		}
	}
	if err := turn.publishConfig(); err != nil {
		return result, err
	}
	if err := turn.publishACPState(); err != nil {
		return result, err
	}
	finished := make(chan acpPromptResponse, 1)
	submitted := make(chan error, 1)
	go func() {
		response, err := p.client.PromptWithSubmission(p.ctx, turnCtx, result.SessionID, request.Prompt, func(err error) { submitted <- err })
		finished <- acpPromptResponse{response, err}
	}()
	var answer acpPromptResponse
	cancelSent := false
	select {
	case answer = <-finished:
	case <-turnCtx.Done():
		// writer 提交确认不依赖输出 dispatcher，取消不能抢过排队中的 prompt。
		grace, stopGrace := context.WithTimeout(context.Background(), r.cancelGrace)
		if p.observer != nil {
			p.observer.stopRequests()
		}
		select {
		case err := <-submitted:
			if err == nil {
				cancelSent = true
				if err := p.client.Cancel(grace, result.SessionID); err != nil {
					p.cancel()
				}
				if p.observer != nil {
					p.observer.cancelChildren(grace)
				}
			}
		case <-grace.Done():
			p.cancel()
		}
		select {
		case answer = <-finished:
		case <-grace.Done():
			p.cancel()
			answer = <-finished
		}
		stopGrace()
	}
	if answer.err != nil {
		if turnCtx.Err() != nil {
			return result, turnCtx.Err()
		}
		return result, answer.err
	}
	switch answer.result.StopReason {
	case acp.EndTurn, acp.MaxTokens, acp.MaxTurnRequests, acp.Refusal, acp.Cancelled:
		reusable = true
	default:
		return result, &acp.StopError{Reason: acp.StopReason(chatmodel.Clip(string(answer.result.StopReason), 128))}
	}
	if p.observer != nil {
		if err := p.observer.wait(turnCtx, turn); err != nil {
			reusable = false
			if turnCtx.Err() != nil {
				p.observer.stopRequests()
				grace, stop := context.WithTimeout(context.Background(), r.cancelGrace)
				if !cancelSent {
					_ = p.client.Cancel(grace, result.SessionID)
					p.observer.cancelChildren(grace)
				}
				// 未确认或不可取消的后台工作不宣称可安全复用，grace 后回收 owned 进程。
				_ = p.observer.wait(grace, turn)
				stop()
				p.cancel()
			}
			return result, err
		}
	}
	if err := turn.failure(); err != nil {
		reusable = false
		return result, err
	}
	if turnCtx.Err() != nil {
		return result, turnCtx.Err()
	}
	if answer.result.StopReason == acp.Cancelled {
		return result, fmt.Errorf("ACP prompt stopped (cancelled): %w", context.Canceled)
	}
	if answer.result.StopReason != acp.EndTurn {
		return result, &acp.StopError{Reason: answer.result.StopReason}
	}
	return result, nil
}

type acpPromptResponse struct {
	result acp.PromptResult
	err    error
}

type acpRunError struct {
	cause   error
	message string
}

func (e *acpRunError) Error() string { return e.message }
func (e *acpRunError) Unwrap() error { return e.cause }

func protectedACPValues(profile ACPProfile, mcp MCPServer) []string {
	values := []string{}
	if mcp.Token != "" {
		values = append(values, mcp.Token)
	}
	for _, entry := range profile.Env {
		key, value, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if value != "" && (strings.Contains(key, "TOKEN") || strings.Contains(key, "PASSWORD") || strings.Contains(key, "SECRET") || strings.Contains(key, "KEY") || strings.Contains(key, "AUTH")) {
			values = append(values, value)
		}
	}
	slices.SortFunc(values, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	return slices.Compact(values)
}

func sanitizeACPText(text string, profile ACPProfile, mcp MCPServer) string {
	for _, value := range protectedACPValues(profile, mcp) {
		text = strings.ReplaceAll(text, value, "[redacted]")
	}
	return text
}

func sanitizeACPError(err error, profile ACPProfile, mcp MCPServer, p *acpProcess) error {
	if p != nil {
		profile = p.profile
	}
	protected := protectedACPValues(profile, mcp)
	text := redactACPDiagnostic(err.Error(), protected)
	if p != nil {
		if stderr := p.stderr.String(); stderr != "" {
			text += "; stderr: " + redactACPDiagnostic(stderr, protected)
		}
	}
	return &acpRunError{cause: err, message: chatmodel.Clip(text, maxStderrBytes)}
}
