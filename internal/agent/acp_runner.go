package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"spool/internal/builtinskills"
	"spool/internal/library"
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
	// 恢复是可信 profile 的策略，仍须通过当前 Agent 的能力门控。
	AllowResume         bool
	AllowLoad           bool
	AllowCommands       bool
	trustedProcessGroup bool
	// SessionConfig 仅由可信 Go 宿主配置，不接收公共请求中的任意配置。
	SessionConfig []acp.ConfigSetting
}

type ACPRunner struct {
	mu             sync.Mutex
	profiles       map[chatmodel.Backend]ACPProfile
	chats          map[string]*acpChat
	hooks          map[string]ACPChatHooks
	closed         bool
	runs           sync.WaitGroup
	processes      sync.WaitGroup
	cleanupErr     error
	cleanupBlocked map[string]error
	// 仅保留有界的已知私有值用于恢复 replay 脱敏，不保存或重新激活 grant。
	protectedChats map[string][]string
	idle           time.Duration
	cancelGrace    time.Duration
}

type acpChat struct {
	profile           ACPProfile
	binary, directory string
	env               []string
	mcp               MCPServer
	libraryKey        string
	protected         []string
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
	previousProfiles := r.profiles
	r.profiles = configured
	var stopping []*acpProcess
	for _, chat := range r.chats {
		profile, exists := configured[chat.profile.Backend]
		previousProfile := previousProfiles[chat.profile.Backend]
		if !chat.busy && chat.process != nil && (!exists || !sameACPProfile(previousProfile, profile)) {
			if chat.process.observer != nil {
				chat.process.observer.stopRequests()
			}
			chat.process.cancel()
			stopping = append(stopping, chat.process)
		}
	}
	// 等待不持 reservation 锁；已取消的实例不能被新回合复用。
	r.mu.Unlock()
	var cleanupErr error
	for _, p := range stopping {
		<-p.done
		cleanupErr = errors.Join(cleanupErr, p.cleanupErr)
	}
	r.mu.Lock()
	return cleanupErr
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
	if !request.prepareOnly && request.Prompt == "" && len(request.Files) == 0 || len(request.Prompt) > chatmodel.MaxMessageBytes {
		return errors.New("ACP message must be nonempty and at most 128 KB")
	}
	if request.NativeSessionID != "" && !acp.ValidSessionID(request.NativeSessionID) {
		return errors.New("invalid ACP session ID")
	}
	if request.PermissionMode != "" {
		return errors.New("ACP permission modes are unavailable; no message was sent")
	}
	if err := chatmodel.ValidateAgentConfigOptions(chatmodel.CodexOptions{Model: request.Model, ReasoningEffort: request.ReasoningEffort, ConfigOptions: effectiveAgentConfigOptions(request)}); err != nil {
		return err
	}
	if request.StageReadOnly || request.NotesOnly || request.SummaryOnly || request.DialogueReview || request.EphemeralNotes || request.WorkReview || request.MeetingReceiver != "" {
		return errors.New("unsupported_bot_policy: ACP has no verified isolated workflow; no message was sent")
	}
	if request.SystemPrompt != "" || len(request.WritableDirectories) != 0 || request.ForkThroughTurn != "" || request.NativeSessionPath != "" {
		return errors.New("ACP request contains unsupported context or input; no message was sent")
	}
	if err := validateACPAttachments(request); err != nil {
		return err
	}
	if command := chatmodel.ParseSlashCommand(request.Prompt); command != nil {
		id, err := chatmodel.ParseLibrarySkillCommand(request.Prompt)
		if err != nil {
			return errors.New("ACP agent command is unavailable; no message was sent")
		}
		if id == "" {
			if strings.EqualFold(command.Name, "wiki") {
				if request.ACPNativeCommand != "" {
					return errors.New("ACP agent command is unavailable; no message was sent")
				}
				if _, err := builtinskills.Expand(request.Prompt); err != nil {
					return err
				}
			} else if request.ACPNativeCommand == "" || !strings.EqualFold(request.ACPNativeCommand, command.Name) || IsReservedACPSlashCommand(command.Name) {
				return errors.New("ACP agent command is unavailable; no message was sent")
			}
		} else if request.ACPNativeCommand != "" {
			return errors.New("ACP agent command is unavailable; no message was sent")
		}
	} else if request.ACPNativeCommand != "" {
		return errors.New("ACP agent command is unavailable; no message was sent")
	}
	if err := ValidateACPLibrary(request.Library); err != nil {
		return err
	}
	if err := validateLibrarySkillRequest(request); err != nil {
		return err
	}
	if len(request.Library.Skills) != 0 && requestMCP(request) == (MCPServer{}) {
		return errors.New("ACP Library Skills require Spool HTTP MCP; no message was sent")
	}
	return validateMCP(requestMCP(request))
}

// ValidateACPHTTPMCP 保留原 Go 调用入口；校验全部已接线的资源，不静默丢弃。
func ValidateACPHTTPMCP(value library.Runtime) error { return ValidateACPLibrary(value) }

func ValidateACPLibrary(value library.Runtime) error {
	if _, err := acpLibraryHTTPServers(value); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, entry := range value.MCPs {
		seen[entry.ID] = true
	}
	for _, entry := range value.Skills {
		if !chatmodel.ValidID(entry.ID) || entry.Kind != library.KindSkill || !entry.Enabled || entry.Skill == nil || seen[entry.ID] {
			return errors.New("Invalid ACP Library Skill resource; no message was sent")
		}
		seen[entry.ID] = true
		if _, err := library.NormalizeEntry(entry); err != nil {
			return err
		}
	}
	return nil
}

func acpLibraryHTTPServers(value library.Runtime) ([]acp.HTTPMCPServer, error) {
	if err := library.ValidateRuntimeSize(value); err != nil {
		return nil, err
	}
	servers := make([]acp.HTTPMCPServer, 0, len(value.MCPs))
	seen := make(map[string]bool, len(value.MCPs))
	for _, entry := range value.MCPs {
		if !chatmodel.ValidID(entry.ID) || entry.Kind != library.KindMCP || !entry.Enabled || entry.MCP == nil || seen[entry.ID] {
			return nil, errors.New("Invalid ACP Library MCP resource; no message was sent")
		}
		seen[entry.ID] = true
		if err := library.ValidateMCP(*entry.MCP); err != nil {
			return nil, err
		}
		identity := sha256.Sum256([]byte(entry.ID))
		server := acp.MCPServer{Name: fmt.Sprintf("spool_library_%x", identity[:16])}
		if entry.MCP.Transport == "stdio" {
			server.Command = entry.MCP.Command
			server.Args = slices.Clone(entry.MCP.Args)
			server.Env = []acp.EnvVariable{}
			keys := make([]string, 0, len(entry.MCP.Env))
			for key := range entry.MCP.Env {
				keys = append(keys, key)
			}
			slices.Sort(keys)
			for _, key := range keys {
				server.Env = append(server.Env, acp.EnvVariable{Name: key, Value: entry.MCP.Env[key]})
			}
		} else {
			server.Type, server.URL, server.Headers = entry.MCP.Transport, entry.MCP.URL, []acp.HTTPHeader{}
			keys := make([]string, 0, len(entry.MCP.Headers))
			for key := range entry.MCP.Headers {
				keys = append(keys, key)
			}
			slices.Sort(keys)
			for _, key := range keys {
				server.Headers = append(server.Headers, acp.HTTPHeader{Name: key, Value: entry.MCP.Headers[key]})
			}
		}
		servers = append(servers, server)
	}
	// 留出 cwd、session ID 和协议封装空间，不到提交时才撞上 SDK 的 2 MiB 帧限制。
	body, err := json.Marshal(servers)
	if err != nil || len(body) > 1<<20 {
		return nil, errors.New("ACP Library MCP configuration exceeds the 1 MiB limit; no message was sent")
	}
	return servers, nil
}

func acpLibraryRuntimeKey(value library.Runtime) (string, error) {
	servers, err := acpLibraryHTTPServers(value)
	if err != nil {
		return "", err
	}
	if value.Revision == "" && len(servers) == 0 && len(value.Skills) == 0 {
		return "", nil
	}
	skills := make([]library.Summary, 0, len(value.Skills))
	for _, entry := range value.Skills {
		normalized, err := library.NormalizeEntry(entry)
		if err != nil {
			return "", err
		}
		skills = append(skills, normalized.Summary())
	}
	body, _ := json.Marshal(struct {
		Revision string
		Servers  []acp.MCPServer
		Skills   []library.Summary
		Adapter  string
	}{value.Revision, servers, skills, "mcp-backed-skills-v1"})
	return fmt.Sprintf("%x", sha256.Sum256(body)), nil
}

func sameACPProfile(a, b ACPProfile) bool {
	left, _ := json.Marshal(a.SessionConfig)
	right, _ := json.Marshal(b.SessionConfig)
	return a.Backend == b.Backend && a.Executable == b.Executable && a.Revision == b.Revision && a.AllowResume == b.AllowResume && a.AllowLoad == b.AllowLoad && a.AllowCommands == b.AllowCommands && a.trustedProcessGroup == b.trustedProcessGroup && slices.Equal(a.Args, b.Args) && slices.Equal(a.Env, b.Env) && slices.Equal(a.RemoveEnv, b.RemoveEnv) && string(left) == string(right)
}

func (r *ACPRunner) reserve(request AgentRequest, profile ACPProfile, binary string, env []string, cancel context.CancelFunc) (*acpChat, *acpProcess, error) {
	libraryKey, err := acpLibraryRuntimeKey(request.Library)
	if err != nil {
		return nil, nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, nil, errors.New("ACP runner is closed")
	}
	if r.cleanupBlocked[request.ChatID] != nil {
		return nil, nil, errors.New("ACP cleanup_unverified prevents rebuilding this chat")
	}
	chat := r.chats[request.ChatID]
	if chat != nil && chat.busy {
		return nil, nil, errors.New("chat already has a running ACP turn")
	}
	protected, err := mergeACPProtection(r.protectedChats[request.ChatID], protectedACPValues(profile, requestMCP(request), request.Library))
	if err != nil {
		return nil, nil, err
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
		reuseIdle := request.prepareOnly && request.ReuseIdleProcess && request.MCP == nil && libraryKey == ""
		matches := alive && sameACPProfile(chat.profile, profile) && chat.binary == binary && chat.directory == request.WorkingDirectory && slices.Equal(chat.env, env) && (reuseIdle || chat.mcp == requestMCP(request) && chat.libraryKey == libraryKey)
		if request.NativeSessionID != "" && (matches && request.NativeSessionID != p.sessionID() || !matches && !profile.AllowResume && !profile.AllowLoad) {
			return nil, nil, errors.New("ACP session cannot be restored by this profile; no message was sent")
		}
		if chat.timer != nil {
			chat.timer.Stop()
		}
		if !matches {
			previous = p
			chat.process = nil
		} else if reuseIdle {
			// 复用已有空闲进程修改配置时保留原进程的 MCP／Library 绑定，下一次显式 Prepare 或新回合仍按实际差异决定是否重建。
			chat.profile, chat.binary, chat.directory, chat.env, chat.protected = profile, binary, request.WorkingDirectory, env, protected
			if r.protectedChats == nil {
				r.protectedChats = make(map[string][]string)
			}
			r.protectedChats[request.ChatID] = protected
			chat.busy, chat.cancelTurn = true, cancel
			r.runs.Add(1)
			return chat, nil, nil
		}
	} else {
		if request.NativeSessionID != "" && !profile.AllowResume && !profile.AllowLoad {
			return nil, nil, errors.New("ACP session cannot be restored by this profile; no message was sent")
		}
		chat = &acpChat{}
		r.chats[request.ChatID] = chat
	}
	if r.protectedChats == nil {
		r.protectedChats = make(map[string][]string)
	}
	r.protectedChats[request.ChatID] = protected
	chat.profile, chat.binary, chat.directory, chat.env, chat.mcp, chat.libraryKey, chat.protected = profile, binary, request.WorkingDirectory, env, requestMCP(request), libraryKey, protected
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
	r.protectedChats = nil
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
			if p != nil && p.cleanupErr != nil {
				if r.cleanupBlocked == nil {
					r.cleanupBlocked = make(map[string]error)
				}
				r.cleanupBlocked[request.ChatID] = p.cleanupErr
			}
			if r.chats[request.ChatID] == chat {
				delete(r.chats, request.ChatID)
			}
			chat.busy, chat.cancelTurn = false, nil
			r.mu.Unlock()
		}
		if runErr != nil {
			runErr = sanitizeACPError(runErr, profile, requestMCP(request), p, request.Library)
		}
		r.runs.Done()
	}()
	if previous != nil {
		previous.cancel()
		<-previous.done
		if previous.cleanupErr != nil {
			r.mu.Lock()
			if r.cleanupBlocked == nil {
				r.cleanupBlocked = make(map[string]error)
			}
			r.cleanupBlocked[request.ChatID] = previous.cleanupErr
			r.mu.Unlock()
			return result, previous.cleanupErr
		}
	}
	if err := turnCtx.Err(); err != nil {
		return result, err
	}
	p := chat.process
	reusedProcess := p != nil
	var blocks []acp.ContentBlock
	if p == nil {
		r.mu.Lock()
		hooks, observed := r.hooks[request.ChatID]
		r.mu.Unlock()
		var observer *acpObserver
		if observed {
			observer = newACPObserver(r, request.ChatID, hooks)
		}
		value, cleanup, err := prepareAgentLibrary(turnCtx, AgentRequest{Backend: request.Backend, Library: library.Runtime{Skills: request.Library.Skills}})
		if err != nil {
			return result, err
		}
		p, err = startACPProcessWithLibrary(profile, binary, request.WorkingDirectory, env, chat.protected, value, cleanup, observer)
		if err != nil {
			cleanup()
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
			if p.cleanupErr != nil {
				if r.cleanupBlocked == nil {
					r.cleanupBlocked = make(map[string]error)
				}
				r.cleanupBlocked[request.ChatID] = p.cleanupErr
			}
			if r.chats[request.ChatID] == chat && chat.process == p && !chat.busy {
				if chat.timer != nil {
					chat.timer.Stop()
				}
				delete(r.chats, request.ChatID)
			}
			r.mu.Unlock()
		}()
		if err := p.client.Initialize(turnCtx); err != nil {
			return result, err
		}
		p.mu.Lock()
		p.initialized = true
		p.mu.Unlock()
		if !request.prepareOnly {
			blocks, err = acpPromptBlocks(request, p.client.InitializeResult.AgentCapabilities.PromptCapabilities)
			if err != nil {
				return result, err
			}
		}
		libraryServers, err := acpLibraryHTTPServers(request.Library)
		if err != nil {
			return result, err
		}
		servers := make([]acp.HTTPMCPServer, 0, len(libraryServers)+1)
		if chat.mcp != (MCPServer{}) {
			servers = append(servers, acp.HTTPMCPServer{Type: "http", Name: applicationMCPName + "_code_mode_" + strings.ReplaceAll(newUUID(), "-", ""), URL: chat.mcp.URL,
				Headers: []acp.HTTPHeader{{Name: "Authorization", Value: "Bearer " + chat.mcp.Token}}})
		}
		servers = append(servers, libraryServers...)
		p.mu.Lock()
		p.creatingSession = true
		p.mu.Unlock()
		// idle／Stop 后没有旧 process 可供检查；空配置恢复仍必须显式清除宿主注入。
		clearMCP := request.prepareOnly || request.NativeSessionID != "" && len(servers) == 0
		session, err := p.openSession(turnCtx, request.NativeSessionID, request.WorkingDirectory, servers, clearMCP)
		if err != nil {
			return result, err
		}
		if sanitizeACPText(session.SessionID, p.profile, chat.mcp, request.Library) != session.SessionID {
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
	} else if !request.prepareOnly {
		blocks, err = acpPromptBlocks(request, p.client.InitializeResult.AgentCapabilities.PromptCapabilities)
		if err != nil {
			reusable = true
			return result, err
		}
	}
	result.SessionID = p.sessionID()
	if err := emit(AgentEvent{Type: "session", SessionID: result.SessionID, WorkingDirectory: request.WorkingDirectory}); err != nil {
		return result, err
	}
	if err := p.applySessionConfig(turnCtx, profile.SessionConfig, request); err != nil {
		return result, err
	}
	invalidSaved, err := p.applyRequestConfig(turnCtx, request)
	if err != nil {
		return result, err
	}
	if err := request.checkBeforeTranscript(turnCtx); err != nil {
		return result, err
	}
	if request.prepareOnly && request.acpOperation != nil {
		if err := request.acpOperation(turnCtx, p); err != nil {
			return result, err
		}
	}
	if request.ReconcileConfig != nil {
		if err := request.ReconcileConfig(turnCtx, invalidSaved); err != nil {
			return result, err
		}
	}
	if err := turnCtx.Err(); err != nil {
		return result, err
	}
	if request.prepareOnly {
		if profile.AllowCommands && request.acpOperation == nil && !(request.ReuseIdleProcess && reusedProcess) {
			if err := p.waitCommandsReady(turnCtx, acpInitialCommandsWait); err != nil {
				return result, err
			}
		}
		p.mu.Lock()
		_ = p.refreshStateLocked()
		result.ACPState = cloneACPState(p.state)
		p.mu.Unlock()
		reusable = true
		return result, nil
	}
	if request.ACPNativeCommand != "" {
		if !profile.AllowCommands {
			reusable = true
			return result, errors.New("ACP agent command is unavailable; no message was sent")
		}
		if err := p.waitCommandsReady(turnCtx, acpInitialCommandsWait); err != nil {
			return result, err
		}
		snapshot, err := p.client.Registry.Snapshot(p.sessionID())
		if err != nil {
			return result, err
		}
		if !snapshot.AvailableCommandsKnown {
			reusable = true
			return result, errors.New("ACP agent command is unavailable; no message was sent")
		}
		if _, ok := FindACPAvailableCommand(snapshot.AvailableCommands, request.ACPNativeCommand); !ok {
			reusable = true
			return result, errors.New("ACP agent command is unavailable; no message was sent")
		}
	}
	turn := newACPTurn(turnCtx, cancel, request, emit, p)
	var boundary []acpObservedEvent
	var boundaryDelivery *acpFrontDelivery
	var boundaryErr error
	p.mu.Lock()
	// 将构造期间到达的完整配置与 active 绑定原子排序；前台使用连接完整凭据集。
	turn.protected = slices.Clone(p.protectedValues())
	turn.readConfig(p.session.ConfigOptions)
	turn.result.ACPState = p.state.sanitize(turn.protected)
	if p.observer != nil {
		boundary, boundaryDelivery, boundaryErr = p.observer.beginFrontLocked(turn)
	}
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
	if boundaryErr != nil {
		return result, boundaryErr
	}
	if p.observer != nil {
		if boundaryDelivery != nil {
			err := func() error {
				defer p.observer.delivered(boundaryDelivery)
				<-boundaryDelivery.previous
				return p.observer.publish(p.ctx, boundary)
			}()
			if err != nil {
				return result, err
			}
		}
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
		response, err := p.client.PromptBlocksWithSubmission(p.ctx, turnCtx, result.SessionID, blocks, func(err error) { submitted <- err })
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

// 不淘汰旧值后继续恢复，否则原生 replay 可能重新暴露旧凭据。超限需明确停止准入。
func mergeACPProtection(previous, current []string) ([]string, error) {
	values := append(slices.Clone(previous), current...)
	slices.SortFunc(values, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	values = slices.Compact(values)
	bytes := 0
	for _, value := range values {
		bytes += len(value)
	}
	if len(values) > 4096 || bytes > 2<<20 {
		return nil, errors.New("ACP private redaction history exceeds its bound; no message was sent")
	}
	return values, nil
}

func protectedACPValues(profile ACPProfile, mcp MCPServer, resources ...library.Runtime) []string {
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
	for _, resource := range resources {
		for _, entry := range resource.MCPs {
			if entry.MCP == nil {
				continue
			}
			// 私有 HTTP headers 无论名称都保护；标准认证还保护不带 scheme 的凭据。
			for _, value := range entry.MCP.Headers {
				if value != "" {
					values = append(values, value)
				}
				if scheme, credential, ok := strings.Cut(value, " "); ok && (strings.EqualFold(scheme, "Bearer") || strings.EqualFold(scheme, "Basic")) && credential != "" {
					values = append(values, credential)
				}
			}
			for _, value := range entry.MCP.Env {
				if value != "" {
					values = append(values, value)
				}
			}
			if target, err := url.Parse(entry.MCP.URL); err == nil && target.RawQuery != "" {
				values = append(values, target.String(), target.RawQuery)
				for _, entries := range target.Query() {
					for _, value := range entries {
						if value != "" {
							values = append(values, value, url.QueryEscape(value))
						}
					}
				}
			}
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

func sanitizeACPText(text string, profile ACPProfile, mcp MCPServer, resources ...library.Runtime) string {
	for _, value := range protectedACPValues(profile, mcp, resources...) {
		text = strings.ReplaceAll(text, value, "[redacted]")
	}
	return text
}

func sanitizeACPError(err error, profile ACPProfile, mcp MCPServer, p *acpProcess, resources ...library.Runtime) error {
	protected := protectedACPValues(profile, mcp, resources...)
	if p != nil {
		p.mu.Lock()
		protected = slices.Clone(p.protectedValues())
		p.mu.Unlock()
	}
	text := redactACPDiagnostic(err.Error(), protected)
	if p != nil {
		if stderr := p.stderr.String(); stderr != "" {
			text += "; stderr: " + redactACPDiagnostic(stderr, protected)
		}
	}
	return &acpRunError{cause: err, message: chatmodel.Clip(text, maxStderrBytes)}
}
