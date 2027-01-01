package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"reflect"
	"strings"
	"sync"
	"time"

	"spool/internal/builtinskills"
	chatmodel "spool/internal/model"
)

// DSHRunner 共享原生 Host，每个聊天保留独立 session、审批和取消上下文。
type DSHRunner struct {
	gate                 sync.Mutex
	mu                   sync.Mutex
	binary, home         string
	mcpBridgeEnabled     bool
	hostBinary, hostHome string
	hostMCPBridge        bool
	host                 *dshHost
	refs                 int
	idle                 time.Duration
	timer                *time.Timer
	closed               bool
	chats                map[string]*dshChat
	sessions             map[string]string
	children             map[string]dshChildOwnership
	bridgeBusy           map[string]int
	bridgeCleanupErr     map[string]error
	wg                   sync.WaitGroup
	operations           sync.WaitGroup
	connection           context.Context
	cleanupErr           error
	// ephemeralCleanupErr 独立保留内存进程未确认清理，不由共享 Host 退出清除。
	ephemeralCleanupErr error
	ephemeralCancels    map[chan struct{}]context.CancelFunc
	retainedLibrary     []func()
	commandCatalog      map[string]dshCommandCache
	commandClock        uint64
	historyCache        dshHistoryCache
}
type dshChat struct {
	run           *dshActiveRun
	state         chatmodel.AgentState
	session       string
	policyAttempt *dshPolicyAttempt // 只记录本次 reservation 的 prepare 身份，不沿用旧 session。
	busy          bool
	mcpMounted    bool
	cancel        context.CancelFunc
	done          chan struct{}
	approve       chatmodel.ApprovalHandler
	turnCtx       context.Context
	cleanupErr    error
	library       *agentLibrary
	request       AgentRequest
}

func NewDSHRunner() *DSHRunner {
	return &DSHRunner{
		idle:             defaultAgentIdleTimeout,
		chats:            map[string]*dshChat{},
		sessions:         map[string]string{},
		children:         map[string]dshChildOwnership{},
		bridgeBusy:       map[string]int{},
		bridgeCleanupErr: map[string]error{},
	}
}
func (r *DSHRunner) ConfigureDSH(binary, home string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.binary != strings.TrimSpace(binary) || r.home != home {
		r.commandCatalog = nil
		r.historyCache.clear()
	}
	r.binary, r.home = strings.TrimSpace(binary), home
}
func (r *DSHRunner) SetHistoryCacheBytes(limit int) {
	r.historyCache.setMaxBytes(limit)
}
func (r *DSHRunner) Binary() (string, error) {
	r.mu.Lock()
	binary := r.binary
	r.mu.Unlock()
	return dshBinary(binary)
}
func (r *DSHRunner) Version(ctx context.Context) (string, error) {
	r.mu.Lock()
	binary, home := r.binary, r.home
	r.mu.Unlock()
	resolved, err := dshBinary(binary)
	if err != nil {
		return "", err
	}
	return dshVersion(ctx, resolved, home)
}
func dshVersion(ctx context.Context, binary, home string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := dshCommand(ctx, binary, home, "--version")
	body, err := cmd.Output()
	if err != nil {
		return "", errors.New("DSH version is unavailable")
	}
	version := strings.TrimSpace(string(body))
	if !dshVersionPattern.MatchString(version) {
		return "", errors.New("DSH version is unknown")
	}
	return version, nil
}
func (r *DSHRunner) SetIdleTimeout(idle time.Duration) {
	if idle <= 0 {
		idle = defaultAgentIdleTimeout
	}
	r.mu.Lock()
	r.idle = idle
	r.mu.Unlock()
}

var errDSHBridgeDraining = errors.New("DSH MCP bridge is waiting for active sessions to finish")

// 仅由原生输入前的 MCP 同步产生，不依据回调或提交错误的文本重试。
type dshDisposedBridgeError struct {
	error
	home   string
	binary string
}

func (e *dshDisposedBridgeError) Unwrap() error { return e.error }

// 其他回合仍在使用失效的 Host 时等待释放，不中断它们，也不占用准入锁。
func (r *DSHRunner) acquireTurnHost(ctx context.Context) (*dshHost, func(), error) {
	h, release, err := r.acquireHost(ctx, true)
	if !errors.Is(err, errDSHBridgeDraining) {
		return h, release, err
	}
	waitCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for errors.Is(err, errDSHBridgeDraining) {
		select {
		case <-waitCtx.Done():
			return nil, nil, waitCtx.Err()
		case <-ticker.C:
			h, release, err = r.acquireHost(waitCtx, true)
		}
	}
	return h, release, err
}

func (r *DSHRunner) acquire(ctx context.Context) (*dshHost, func(), error) {
	return r.acquireHost(ctx, false)
}

// 原生读取和停止控制仍可使用其他回合持有的健康连接；只有新输入或 MCP 挂载等待失效桥接排空。
func (r *DSHRunner) acquireHost(ctx context.Context, requireBridge bool) (*dshHost, func(), error) {
	// 总期限也覆盖共享 Host 的准入等待，不能在其他准备操作后才开始计时。
	if !r.gate.TryLock() {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for locked := false; !locked; {
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-ticker.C:
				locked = r.gate.TryLock()
			}
		}
	}
	defer r.gate.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	r.mu.Lock()
	if r.closed || r.cleanupErr != nil {
		err := r.cleanupErr
		if err == nil {
			err = errors.New("DSH runner is closed")
		}
		r.mu.Unlock()
		return nil, nil, err
	}
	r.operations.Add(1)
	admitted := false
	defer func() {
		if !admitted {
			r.operations.Done()
		}
	}()
	binary, home, mcpBridge := r.binary, r.home, r.mcpBridgeEnabled
	h := r.host
	refs := r.refs
	if requireBridge && h != nil && h.bridgeDisposed && refs != 0 {
		r.mu.Unlock()
		return nil, nil, errDSHBridgeDraining
	}
	disposedBridge := h != nil && h.bridgeDisposed
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	r.mu.Unlock()
	resolved, err := dshBinary(binary)
	if err != nil {
		return nil, nil, err
	}
	if h != nil && (disposedBridge && refs == 0 || resolved != r.hostBinary || home != r.hostHome || mcpBridge != r.hostMCPBridge) {
		if refs != 0 {
			return nil, nil, errors.New("DSH configuration changed while the host is in use")
		}
		if err = h.Close(); err != nil {
			return nil, nil, err
		}
		h = nil
		r.mu.Lock()
		r.host = nil
		r.clearBridgeCleanupStateLocked()
		r.mu.Unlock()
	}
	if h != nil {
		select {
		case <-h.done:
			if refs != 0 {
				return nil, nil, errors.New("DSH host exited with active sessions")
			}
			if err = h.Close(); err != nil {
				return nil, nil, err
			}
			h = nil
			r.mu.Lock()
			r.host = nil
			r.clearBridgeCleanupStateLocked()
			r.mu.Unlock()
		default:
		}
	}
	if h == nil {
		version, e := dshVersion(ctx, resolved, home)
		if e != nil {
			return nil, nil, e
		}
		if version != "0.3.0-rc.3" {
			return nil, nil, fmt.Errorf("DSH version %s has not been verified for native integration", version)
		}
		h, err = startDSHHost(ctx, resolved, home, mcpBridge)
		if err != nil {
			if h != nil {
				cleanupErr := h.Close()
				r.mu.Lock()
				r.host, r.hostBinary, r.hostHome, r.hostMCPBridge = h, resolved, home, mcpBridge
				r.cleanupErr = errors.Join(err, cleanupErr)
				r.mu.Unlock()
			}
			return nil, nil, err
		}
	}
	if h.client == nil || h.client.ctx.Err() != nil {
		if refs != 0 {
			return nil, nil, errors.New("DSH connection ended while sessions were active")
		}
		connectCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		events, e := h.connect(connectCtx)
		cancel()
		if e != nil {
			cleanupErr := h.Close()
			r.mu.Lock()
			r.host = nil
			r.cleanupErr = cleanupErr
			r.mu.Unlock()
			return nil, nil, errors.Join(e, cleanupErr)
		}
		h.eventsDone = make(chan struct{})
		eventsDone := h.eventsDone
		go func() { defer close(eventsDone); r.events(h, events, h.clientID) }()
	}
	r.mu.Lock()
	if requireBridge && h.bridgeDisposed {
		r.mu.Unlock()
		return nil, nil, errDSHBridgeDraining
	}
	r.host = h
	if r.connection != h.client.ctx {
		r.commandCatalog = nil
		r.historyCache.clear()
		r.clearStaleChildrenLocked(h.client.ctx)
	}
	r.connection = h.client.ctx
	r.hostBinary, r.hostHome, r.hostMCPBridge = resolved, home, mcpBridge
	r.refs++
	r.mu.Unlock()
	var once sync.Once
	release := func() {
		once.Do(func() {
			r.mu.Lock()
			r.refs--
			if r.refs == 0 && !r.closed {
				idle := r.idle
				r.timer = time.AfterFunc(idle, func() { r.retire(h) })
			}
			r.mu.Unlock()
			r.operations.Done()
		})
	}
	admitted = true
	return h, release, nil
}
func (r *DSHRunner) retire(h *dshHost) {
	r.gate.Lock()
	defer r.gate.Unlock()
	r.mu.Lock()
	if r.host != h || r.refs != 0 {
		r.mu.Unlock()
		return
	}
	r.host = nil
	r.commandCatalog = nil
	r.historyCache.clear()
	r.clearStaleChildrenLocked(nil)
	for _, chat := range r.chats {
		chat.state.Connected = false
		chat.state.Status = "disconnected"
	}
	r.mu.Unlock()
	if err := h.Close(); err != nil {
		r.mu.Lock()
		r.cleanupErr = err
		r.mu.Unlock()
	} else {
		r.mu.Lock()
		r.clearBridgeCleanupStateLocked()
		r.mu.Unlock()
	}
}
func (r *DSHRunner) Close() error {
	r.mu.Lock()
	r.closed = true
	for _, cancel := range r.ephemeralCancels {
		cancel()
	}
	if r.timer != nil {
		r.timer.Stop()
	}
	for _, chat := range r.chats {
		if chat.cancel != nil {
			if chat.run != nil {
				chat.run.closed = true
			}
			chat.cancel()
		}
	}
	r.mu.Unlock()
	r.wg.Wait()
	r.operations.Wait()
	r.gate.Lock()
	defer r.gate.Unlock()
	r.mu.Lock()
	h := r.host
	r.host = nil
	r.commandCatalog = nil
	r.historyCache.clear()
	r.clearStaleChildrenLocked(nil)
	cleanupErr := errors.Join(r.cleanupErr, r.ephemeralCleanupErr)
	for _, chat := range r.chats {
		if errors.Is(chat.cleanupErr, errDSHEphemeralCleanupUnverified) {
			// 独立内存进程不是共享 Host 的子 scope；其未确认清理必须保留。
			cleanupErr = errors.Join(cleanupErr, chat.cleanupErr)
		}
	}
	r.mu.Unlock()
	if h != nil {
		hostErr := h.Close()
		if hostErr == nil {
			r.mu.Lock()
			for _, cleanup := range r.retainedLibrary {
				cleanup()
			}
			r.retainedLibrary = nil
			r.mu.Unlock()
		}
		return errors.Join(cleanupErr, hostErr)
	}
	return cleanupErr
}
func dshOutputParts(parts []chatmodel.Part) []chatmodel.Part {
	result := []chatmodel.Part{}
	for _, part := range parts {
		if part.Role != "user" {
			result = append(result, part)
		}
	}
	return result
}
func cloneDSHState(s chatmodel.AgentState) *chatmodel.AgentState {
	data, _ := json.Marshal(s)
	var result chatmodel.AgentState
	_ = json.Unmarshal(data, &result)
	result.NativeSessionID = s.NativeSessionID
	return &result
}
func (r *DSHRunner) Snapshot(id string) *chatmodel.AgentState {
	r.mu.Lock()
	defer r.mu.Unlock()
	chat := r.chats[id]
	if chat == nil {
		return nil
	}
	state := cloneDSHState(chat.state)
	state.Capabilities = r.capabilitiesLocked()
	if r.connection == nil || r.connection.Err() != nil {
		state.Connected = false
	}
	return state
}
func dshCapabilities() chatmodel.AgentCapabilities {
	return chatmodel.AgentCapabilities{Steering: true, Config: true, ConfigCatalog: true, Resume: true, Rename: true, Media: true, Fork: true, ForkFromReply: true, HistoryBind: true, Archive: true, Commands: true, NativeSkills: true, CommandCatalogWhileBusy: true}
}
func (r *DSHRunner) capabilitiesLocked() chatmodel.AgentCapabilities {
	caps := dshCapabilities()
	if r.mcpBridgeEnabled {
		caps.MCP = true
		caps.LibraryMCP = true
		caps.LibraryStdio = true
		caps.LibrarySSE = false
		caps.LibrarySkills = true
	}
	return caps
}
func validateDSHRequest(q AgentRequest) error {
	if q.Backend != chatmodel.BackendDSH || !chatmodel.ValidID(q.ChatID) {
		return errors.New("invalid DSH chat")
	}
	if err := validateDSHPolicy(q); err != nil {
		return err
	}
	if q.MCP != nil {
		if _, err := buildDSHCodeModeMCPSpec(q.MCP); err != nil {
			return err
		}
	}
	if len(q.Library.MCPs) > 0 || len(q.Library.Skills) > 0 {
		if err := ValidateDSHLibraryRuntime(q.Library); err != nil {
			return err
		}
		if err := validateLibrarySkillRequest(q); err != nil {
			return err
		}
	} else if id, err := chatmodel.ParseLibrarySkillCommand(q.Prompt); err != nil || id != "" {
		if err != nil {
			return err
		}
		return errors.New("Library Skill is unavailable or not user-invocable (no prompt fallback)")
	}
	if err := validateDSHAttachments(q); err != nil {
		return err
	}
	if q.Model != "" || q.ReasoningEffort != "" || q.PermissionMode != "" {
		return errors.New("DSH requires dynamic configuration options")
	}
	return chatmodel.ValidateAgentConfigOptions(chatmodel.CodexOptions{ConfigOptions: q.ConfigOptions})
}
func (r *DSHRunner) reserve(ctx context.Context, q AgentRequest) (*dshChat, context.Context, func(), error) {
	if err := validateDSHRequest(q); err != nil {
		return nil, nil, nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, nil, nil, errors.New("DSH runner is closed")
	}
	chat := r.chats[q.ChatID]
	if chat == nil {
		chat = &dshChat{state: chatmodel.AgentState{Status: "not_prepared", Capabilities: r.capabilitiesLocked(), ConfigOptions: []chatmodel.AgentConfigOption{}}}
		r.chats[q.ChatID] = chat
	}
	if chat.busy {
		return nil, nil, nil, errors.New("DSH chat is busy")
	}
	if chat.cleanupErr != nil {
		return nil, nil, nil, chat.cleanupErr
	}
	for _, sid := range []string{q.NativeSessionID, chat.session} {
		if sid == "" {
			continue
		}
		if err := r.bridgeCleanupErr[sid]; err != nil {
			return nil, nil, nil, err
		}
		if r.bridgeBusy[sid] > 0 {
			return nil, nil, nil, errors.New("DSH session MCP bridge operation is in progress")
		}
	}
	chat.policyAttempt = nil
	callCtx, cancel := context.WithCancel(ctx)
	chat.busy = true
	chat.cancel = cancel
	chat.done = make(chan struct{})
	chat.turnCtx = callCtx
	chat.approve = q.Approve
	chat.request = q
	r.wg.Add(1)
	release := func() {
		cancel()
		r.mu.Lock()
		if chat.session != "" && r.sessions[chat.session] == q.ChatID {
			delete(r.sessions, chat.session)
		}
		chat.busy = false
		chat.cancel = nil
		for id, owner := range r.children {
			if owner.chatID == q.ChatID && owner.turnCtx == chat.turnCtx {
				delete(r.children, id)
			}
		}
		chat.approve = nil
		chat.request = AgentRequest{}
		chat.policyAttempt = nil
		chat.turnCtx = nil
		chat.run = nil
		close(chat.done)
		r.mu.Unlock()
		r.wg.Done()
	}
	return chat, callCtx, release, nil
}
func (r *DSHRunner) bind(q AgentRequest, chat *dshChat, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.bridgeCleanupErr[id]; err != nil {
		return err
	}
	if r.bridgeBusy[id] > 0 {
		return errors.New("DSH session MCP bridge operation is in progress")
	}
	if owner := r.sessions[id]; owner != "" && owner != q.ChatID {
		return errors.New("DSH session is active in another chat")
	}
	if chat.session != "" && chat.session != id {
		chat.state = chatmodel.AgentState{ConfigOptions: []chatmodel.AgentConfigOption{}}
		chat.mcpMounted = false
	}
	chat.session = id
	chat.state.NativeSessionID = id
	r.sessions[id] = q.ChatID
	return nil
}

// activateSession 只激活并核验会话，不重放模型或权限配置。
func (r *DSHRunner) activateSession(ctx context.Context, q AgentRequest, chat *dshChat, c *dshClient) (*dshStream, dshFollowFrame, error) {
	var empty dshFollowFrame
	cwd, err := WorkingDirectory(q.WorkingDirectory)
	if err != nil {
		return nil, empty, err
	}
	if err = q.checkBeforeTranscript(ctx); err != nil {
		return nil, empty, err
	}
	id := q.NativeSessionID
	if id == "" && !q.FreshSession {
		r.mu.Lock()
		id = chat.session
		r.mu.Unlock()
	}
	if dshNeedsPolicy(q) {
		r.mu.Lock()
		host := r.host
		r.mu.Unlock()
		if host == nil || host.client != c {
			return nil, empty, errors.New("DSH workflow Host generation is unavailable")
		}
		id, err = host.preparePolicy(ctx, q, id, cwd)
		if id != "" {
			r.mu.Lock()
			chat.policyAttempt = &dshPolicyAttempt{sessionID: id, lease: dshPolicyLease(q)}
			r.mu.Unlock()
		}
		if err != nil {
			// 响应丢失也按尝试身份确认释放，不绑定未确认的会话；
			// Prepare/Configure 等非 Run 调用也必须保留失败清理的门控。
			return nil, empty, errors.Join(err, r.releasePolicyAttempt(host, q, chat))
		}
	} else if id == "" {
		var created struct {
			SessionID string `json:"sessionId"`
		}
		if err = c.call(ctx, "session/create", dshArgs(map[string]any{"cwd": cwd}), &created); err != nil {
			return nil, empty, err
		}
		id = created.SessionID
	}
	if !validDSHID(id) {
		return nil, empty, errors.New("DSH session identity is invalid")
	}
	if err = r.bind(q, chat, id); err != nil {
		return nil, empty, err
	}
	stream, err := c.open(ctx, "session/follow", dshArgs(map[string]any{"address": map[string]any{"kind": "session", "sessionId": id}, "activate": true, "assistantStream": true, "maxMessages": 1}))
	if err != nil {
		return nil, empty, err
	}
	var opening dshFollowFrame
	if err = stream.next(ctx, &opening); err != nil {
		stream.close()
		return nil, empty, err
	}
	resolved, e := WorkingDirectory(opening.Header.CWD)
	if opening.Type != "snapshot" || opening.Header.ID != id || e != nil || resolved != cwd {
		stream.close()
		return nil, empty, errors.New("DSH session belongs to a different working directory")
	}
	var state dshSessionState
	if err = c.call(ctx, "session/state", dshArgs(map[string]any{"sessionId": id}), &state); err != nil {
		stream.close()
		return nil, empty, err
	}
	if state.Running || dshQueueHasWork(state.Queue) || len(state.PendingInput) != 0 {
		stream.close()
		return nil, empty, errors.New("DSH session already has pending work")
	}
	return stream, opening, nil
}

func (r *DSHRunner) prepare(ctx context.Context, q AgentRequest, chat *dshChat, c *dshClient) (*dshStream, dshFollowFrame, error) {
	stream, opening, err := r.activateSession(ctx, q, chat, c)
	if err != nil {
		return nil, dshFollowFrame{}, err
	}
	id := opening.Header.ID
	options, err := dshConfigureSession(ctx, c, id, q)
	if err != nil {
		stream.close()
		return nil, dshFollowFrame{}, err
	}
	r.mu.Lock()
	chat.state = chatmodel.AgentState{NativeSessionID: id, Status: "ready", Connected: true, Capabilities: r.capabilitiesLocked(), ConfigOptions: options}
	r.mu.Unlock()
	return stream, opening, nil
}
func (r *DSHRunner) Prepare(ctx context.Context, q AgentRequest) (*chatmodel.AgentState, error) {
	return r.prepareState(ctx, q, true)
}

// Configure retains preparation checks without rediscovering the command directory.
func (r *DSHRunner) Configure(ctx context.Context, q AgentRequest) (*chatmodel.AgentState, error) {
	return r.prepareState(ctx, q, false)
}

func (r *DSHRunner) prepareState(ctx context.Context, q AgentRequest, discoverCommands bool) (*chatmodel.AgentState, error) {
	q.prepareOnly = true
	chat, ctx, release, err := r.reserve(ctx, q)
	if err != nil {
		return nil, err
	}
	defer release()
	h, unref, err := r.acquireHost(ctx, true)
	if err != nil {
		return nil, err
	}
	defer unref()
	stream, _, err := r.prepare(ctx, q, chat, h.client)
	if err != nil {
		return r.Snapshot(q.ChatID), err
	}
	stream.close()
	if discoverCommands {
		q.NativeSessionID = chat.session
		if _, err := r.refreshCommands(ctx, q, h); err != nil {
			// Prepare 已完成，包括工作目录复核在内的可选发现失败只影响目录。
			// GET 不恢复 Agent；后续显式准备或命令执行才重新发现控制目录。
			log.Printf("event=dsh_command_discovery_failed stage=prepare_commands_list reason=%q", dshCommandDiscoveryReason(err))
		}
	}
	return r.Snapshot(q.ChatID), nil
}
func (r *DSHRunner) Stop(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if chat := r.chats[id]; chat != nil && chat.cancel != nil {
		if chat.run != nil {
			chat.run.closed = true
		}
		chat.cancel()
	}
}
func (r *DSHRunner) StopAndWait(ctx context.Context, id string) error {
	r.mu.Lock()
	chat := r.chats[id]
	var done chan struct{}
	if chat != nil && chat.busy {
		if chat.run != nil {
			chat.run.closed = true
		}
		chat.cancel()
		done = chat.done
	}
	r.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if chat != nil {
		return chat.cleanupErr
	}
	return nil
}
func (r *DSHRunner) Rename(ctx context.Context, q AgentRequest, title string) error {
	chat, ctx, release, err := r.reserve(ctx, q)
	if err != nil {
		return err
	}
	defer release()
	h, unref, err := r.acquire(ctx)
	if err != nil {
		return err
	}
	defer unref()
	stream, _, err := r.prepare(ctx, q, chat, h.client)
	if err != nil {
		return err
	}
	stream.close()
	return h.client.call(ctx, "session/rename", dshArgs(map[string]any{"sessionId": chat.session, "title": title}), nil)
}

type dshQueuedItem struct {
	ID        string            `json:"id"`
	RPCID     string            `json:"rpcId"`
	Placement string            `json:"placement"`
	Content   []json.RawMessage `json:"content"`
}

// context 是原生 inject 产生的非唤醒通知，留给下一次用户输入消费。
// 用户 queued／steering 或未知条目仍视为待执行工作，不能跳过。
func dshQueueHasWork(queue []dshQueuedItem) bool {
	for _, item := range queue {
		if item.Placement != "context" || !validDSHID(item.ID) || item.Content == nil || item.RPCID != "" {
			return true
		}
	}
	return false
}

type dshSessionState struct {
	Cursor       int64           `json:"cursor"`
	Active       bool            `json:"active"`
	Running      bool            `json:"running"`
	Queue        []dshQueuedItem `json:"queue"`
	PendingInput []string        `json:"pendingInput"`
}

func (r *DSHRunner) cancelSession(c *dshClient, id string) error {
	return r.cancelRunSession(c, id, nil)
}

func (r *DSHRunner) cancelRunSession(c *dshClient, id string, run *dshActiveRun) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	goalMode := false
	goalID := ""
	var goalBefore *dshGoalView
	var goalStartSeq int64
	planMode := false
	planName := ""
	planRootRequest := ""
	planRootID := ""
	var planStartSeq int64
	if run != nil {
		r.mu.Lock()
		goalMode = run.goalMode
		goalID = run.goalID
		goalBefore = run.goalBefore
		goalStartSeq = run.goalStartSeq
		planMode = run.planMode
		planName = run.planName
		planRootRequest = run.planRootRequest
		planRootID = run.planRootID
		planStartSeq = run.planStartSeq
		r.mu.Unlock()
	}
	discoverGoalID := func(goal *dshGoalView) {
		if !goalMode || goalID != "" || goal == nil {
			return
		}
		if goalBefore == nil || goal.ID != goalBefore.ID || goal.Revision > goalBefore.Revision {
			goalID = goal.ID
			r.mu.Lock()
			if run.goalID == "" {
				run.goalID = goal.ID
			}
			r.mu.Unlock()
		}
	}
	tryPauseGoal := func() (disarmed bool, paused bool) {
		if !goalMode {
			return true, false
		}
		pauseCtx, pauseCancel := context.WithTimeout(ctx, 2*time.Second)
		defer pauseCancel()
		goal, err := dshReadGoal(pauseCtx, c, id)
		if err != nil {
			return false, false
		}
		discoverGoalID(goal)
		if goal == nil || goal.Phase != "active" || goal.Activation != "armed" {
			return true, false
		}
		if goalID == "" || goal.ID != goalID {
			return false, false
		}
		var after dshGoalView
		if err := c.call(pauseCtx, "goals/pause", map[string]any{
			"agentId": id,
			"ref":     map[string]any{"id": goal.ID, "revision": goal.Revision},
		}, &after); err != nil {
			return false, false
		}
		return true, true
	}
	goalDisarmed := !goalMode
	if goalMode {
		goalDisarmed, _ = tryPauseGoal()
	}
	// cancel 本身不清空 inbox；逐项移除后重复检查，避免已接受输入在 Stop 后运行。
	if err := c.call(ctx, "session/cancel", dshArgs(map[string]any{"sessionId": id}), nil); err != nil {
		return errors.New("DSH cancellation is unconfirmed")
	}
	lastCancelCursor := int64(-2)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		var state dshSessionState
		if err := c.call(ctx, "session/state", dshArgs(map[string]any{"sessionId": id}), &state); err != nil {
			return errors.New("DSH cancellation is unconfirmed")
		}
		planRecordsRead := false
		for _, item := range state.Queue {
			if item.Placement == "context" && item.RPCID == "" {
				continue
			}
			if !validDSHID(item.ID) {
				return errors.New("DSH cancellation is unconfirmed")
			}
			isGoalItem := false
			isPlanRoot := false
			if run != nil {
				r.mu.Lock()
				owned := item.RPCID != "" && run.inputs[item.RPCID] != nil
				if !owned && item.RPCID == "" && goalMode {
					isGoalItem = run.goalItems[item.ID]
					owned = isGoalItem
				}
				if !owned && item.RPCID == "" && planMode && planRootID != "" {
					isPlanRoot = item.ID == planRootID
					owned = isPlanRoot
				}
				r.mu.Unlock()
				if !owned && item.RPCID == "" && planMode && planRootID == "" {
					if !planRecordsRead {
						planRecordsRead = true
						if records, readErr := dshReadRunRecords(ctx, c, id); readErr == nil {
							if recoveredID, ok := dshRecoverPlanRootID(records, planStartSeq, planName); ok {
								planRootID = recoveredID
								r.mu.Lock()
								if run.planRootID == "" {
									run.planRootID = recoveredID
								}
								if input := run.inputs[planRootRequest]; input != nil && input.native == "" {
									input.native = recoveredID
								}
								r.mu.Unlock()
							}
						}
					}
					if planRootID != "" {
						isPlanRoot = item.ID == planRootID
						owned = isPlanRoot
					} else {
						// Persistent command/run and splice records may not have flushed yet
						// or a single log read failed; retry on the next poll until ctx expires.
						continue
					}
				}
				if !owned && item.RPCID == "" && goalMode {
					// A goal continuation may have been enqueued after live follow exited
					// or during an unconfirmed commands/execute. Confirm ownership strictly
					// from durable goal/change and inbox splice records.
					if records, readErr := dshReadRunRecords(ctx, c, id); readErr == nil {
						if goalID == "" {
							for _, record := range records {
								if record.Event.Seq <= goalStartSeq || record.Event.Type != "goal/change" {
									continue
								}
								change, parseErr := parseDSHGoalChange(record.Event.Data)
								if parseErr != nil || change.Goal == nil {
									continue
								}
								if goalBefore == nil || change.Goal.ID != goalBefore.ID || change.Goal.Revision > goalBefore.Revision {
									goalID = change.Goal.ID
									r.mu.Lock()
									if run.goalID == "" {
										run.goalID = goalID
									}
									r.mu.Unlock()
									break
								}
							}
						}
						if goalID != "" {
							r.mu.Lock()
							for _, record := range records {
								if record.Event.Type != "agent/inbox/spliced" {
									continue
								}
								var data struct {
									Inserted []dshMessage `json:"inserted"`
								}
								if json.Unmarshal(record.Event.Data, &data) != nil {
									continue
								}
								for _, msg := range data.Inserted {
									if msg.Source.Kind == "goal" && msg.Source.GoalID == goalID && validDSHID(msg.ID) {
										run.goalItems[msg.ID] = true
									}
								}
							}
							isGoalItem = run.goalItems[item.ID]
							owned = isGoalItem
							r.mu.Unlock()
						}
					}
				}
				if !owned {
					return errors.New("DSH cancellation found unowned input")
				}
			}
			var receipt struct {
				Accepted bool `json:"accepted"`
			}
			err := c.call(ctx, "session/updateQueue", dshArgs(map[string]any{"sessionId": id, "itemId": item.ID, "action": map[string]any{"kind": "remove"}}), &receipt)
			if err == nil && receipt.Accepted && run != nil && !isGoalItem {
				r.mu.Lock()
				input := run.inputs[item.RPCID]
				if isPlanRoot {
					input = run.inputs[planRootRequest]
				}
				if input != nil && input.state != "consumed" {
					input.native, input.state = item.ID, "removed"
				}
				r.mu.Unlock()
			}
		}
		if state.Running && goalMode && !goalDisarmed {
			disarmed, justPaused := tryPauseGoal()
			goalDisarmed = disarmed
			if justPaused || state.Cursor != lastCancelCursor {
				if err := c.call(ctx, "session/cancel", dshArgs(map[string]any{"sessionId": id}), nil); err != nil && ctx.Err() != nil {
					return errors.New("DSH cancellation is unconfirmed")
				}
				lastCancelCursor = state.Cursor
			}
		}
		if !state.Running && !dshQueueHasWork(state.Queue) && len(state.PendingInput) == 0 {
			if !goalMode {
				return nil
			}
			goal, err := dshReadGoal(ctx, c, id)
			if err != nil {
				return errors.New("DSH goal cancellation is unconfirmed")
			}
			discoverGoalID(goal)
			if goal == nil || goal.Phase != "active" || goal.Activation != "armed" {
				return nil
			}
			if goalID == "" || goal.ID != goalID {
				return errors.New("DSH goal cancellation is unconfirmed")
			}
			goalDisarmed = false
			pauseCtx, pauseCancel := context.WithTimeout(ctx, 2*time.Second)
			_ = dshPauseGoal(pauseCtx, c, id, goalID)
			pauseCancel()
		}
		select {
		case <-ctx.Done():
			return errors.New("DSH cancellation is unconfirmed")
		case <-ticker.C:
		}
	}
}

type dshFollowIncoming struct {
	frame dshFollowFrame
	err   error
}

const dshMaxBufferedFollowFrames = 65536

// startDSHFollowReader drains stream.next immediately into a bounded in-memory
// queue so fast assistant-stream bursts during synchronous commands/execute or
// confirmation polling cannot fill dshStream.frames and tear down the shared mux.
func startDSHFollowReader(stream *dshStream, observers ...func(dshFollowIncoming)) (<-chan dshFollowIncoming, func()) {
	frames := make(chan dshFollowIncoming, 1)
	readCtx, stopRead := context.WithCancel(context.Background())
	var (
		mu     sync.Mutex
		cond   = sync.NewCond(&mu)
		queue  []dshFollowIncoming
		closed bool
	)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer func() {
			mu.Lock()
			closed = true
			cond.Broadcast()
			mu.Unlock()
		}()
		for {
			var f dshFollowFrame
			e := stream.next(readCtx, &f)
			if readCtx.Err() == nil {
				for _, observe := range observers {
					observe(dshFollowIncoming{frame: f, err: e})
				}
			}
			mu.Lock()
			if e == nil && len(queue) >= dshMaxBufferedFollowFrames {
				queue = append(queue, dshFollowIncoming{err: errors.New("DSH live follow buffer exceeded")})
				mu.Unlock()
				return
			}
			queue = append(queue, dshFollowIncoming{f, e})
			cond.Signal()
			mu.Unlock()
			if e != nil {
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for {
			mu.Lock()
			for len(queue) == 0 && !closed && readCtx.Err() == nil {
				cond.Wait()
			}
			if readCtx.Err() != nil {
				mu.Unlock()
				return
			}
			if len(queue) == 0 {
				mu.Unlock()
				return
			}
			item := queue[0]
			queue[0] = dshFollowIncoming{}
			queue = queue[1:]
			if len(queue) == 0 {
				queue = nil
			}
			mu.Unlock()
			select {
			case frames <- item:
			case <-readCtx.Done():
				return
			}
			if item.err != nil {
				return
			}
		}
	}()
	stop := func() {
		stream.close()
		stopRead()
		mu.Lock()
		cond.Broadcast()
		mu.Unlock()
		wg.Wait()
	}
	return frames, stop
}

func (r *DSHRunner) Run(ctx context.Context, q AgentRequest, emit func(AgentEvent) error) (result AgentResult, runErr error) {
	ephemeral := dshNeedsMemory(q)
	if !ephemeral {
		result.DSHInputNotSubmitted = true
	}
	wikiPrompt, err := builtinskills.Expand(q.Prompt)
	if err != nil {
		return result, err
	}
	if dshNeedsPolicy(q) && dshPolicyLease(q) == "" {
		q.InputID = chatmodel.NewID()
	}
	chat, ctx, release, err := r.reserve(ctx, q)
	if err != nil {
		return result, err
	}
	defer release()
	if ephemeral {
		result, runErr = r.runDSHEphemeral(ctx, q, emit)
		if errors.Is(runErr, errDSHEphemeralCleanupUnverified) {
			r.markPolicyCleanup(chat, runErr)
		}
		return result, runErr
	}
	uploads, err := readDSHAttachments(q)
	if err != nil {
		return result, err
	}
	result, runErr = r.runNativeAttempt(ctx, q, chat, wikiPrompt, uploads, emit, nil)
	var disposed *dshDisposedBridgeError
	if !errors.As(runErr, &disposed) || !result.DSHInputNotSubmitted || result.SessionID == "" || dshNeedsPolicy(q) || ctx.Err() != nil {
		return result, runErr
	}
	// 第一次准备的流、工具和 Host 引用已释放。沿用原会话与输入，只重新准备一次。
	q.NativeSessionID = result.SessionID
	return r.runNativeAttempt(ctx, q, chat, wikiPrompt, uploads, emit, disposed)
}

func (r *DSHRunner) runNativeAttempt(ctx context.Context, q AgentRequest, chat *dshChat, wikiPrompt string, uploads []dshUpload, emit func(AgentEvent) error, recovery *dshDisposedBridgeError) (result AgentResult, runErr error) {
	attempted := false
	defer func() { result.DSHInputNotSubmitted = runErr != nil && !attempted }()
	isWiki := wikiPrompt != q.Prompt
	if recovery != nil {
		result.SessionID = q.NativeSessionID
	}
	h, unref, err := r.acquireTurnHost(ctx)
	if err != nil {
		return result, err
	}
	defer unref()
	if recovery != nil {
		r.mu.Lock()
		cleanupErr := chat.cleanupErr
		r.mu.Unlock()
		if cleanupErr != nil {
			return result, cleanupErr
		}
		if !h.bridgeEnabled || h.home != recovery.home || h.binary != recovery.binary {
			return result, errors.New("DSH MCP bridge or native source changed during recovery")
		}
	}
	c := h.client
	if dshNeedsPolicy(q) {
		defer func() {
			runErr = errors.Join(runErr, r.releasePolicyAttempt(h, q, chat))
			result.AgentState = r.Snapshot(q.ChatID)
		}()
	}
	stream, opening, err := r.prepare(ctx, q, chat, c)
	if err != nil {
		result.AgentState = r.Snapshot(q.ChatID)
		if result.AgentState != nil {
			result.SessionID = result.AgentState.NativeSessionID
		}
		return result, err
	}
	defer stream.close()
	id := chat.session
	result.SessionID = id
	result.AgentState = r.Snapshot(q.ChatID)
	if emit == nil {
		emit = func(AgentEvent) error { return nil }
	}
	if err = emit(AgentEvent{Type: "session", SessionID: id, WorkingDirectory: opening.Header.CWD, AgentState: result.AgentState}); err != nil {
		return result, err
	}
	// 替换端点引用当前 surface 的任意旧位置，续聊必须从同一游标的完整日志开始。
	records, err := dshHistoryRecords(ctx, c, id, opening)
	if err != nil {
		return result, err
	}
	if _, _, err = projectDSHHistory(id, records); err != nil {
		return result, err
	}
	q.NativeSessionID = id
	var goalWork *dshLiveGoalWork
	var planWork *dshLivePlanWork
	libSkillID, libSkillErr := chatmodel.ParseLibrarySkillCommand(q.Prompt)
	if libSkillErr != nil {
		return result, libSkillErr
	}
	if !isWiki && libSkillID == "" && chatmodel.ParseSlashCommand(q.Prompt) != nil {
		goalWork, planWork, err = r.resolveLiveSlash(ctx, q, h, len(uploads) != 0)
		if err != nil {
			return result, err
		}
	}
	if goalWork == nil {
		// Goal work can continue without another user input. This ordinary Run
		// does not own a goal tree, so never wake an already armed native goal.
		// Goal state is durable; a session with no goal/change has no goal to read.
		for _, record := range records {
			if record.Event.Type != "goal/change" {
				continue
			}
			goal, goalErr := dshReadGoal(ctx, c, id)
			if goalErr != nil {
				return result, goalErr
			}
			if goal != nil && goal.Phase == "active" && goal.Activation == "armed" {
				return result, errors.New("DSH armed goal work requires an owned native operation")
			}
			break
		}
	}
	if err = q.checkBeforeTranscript(ctx); err != nil {
		return result, err
	}
	libraryMCPs, err := dshLibraryMCPSpecs(q)
	if err != nil {
		return result, err
	}
	desiredMCPs, err := dshDesiredMCPSpecs(q, libraryMCPs)
	if err != nil {
		return result, err
	}
	hasLibrarySkills := len(requestLibrary(q).Skills) > 0
	if (len(desiredMCPs) > 0 || hasLibrarySkills) && !h.bridgeEnabled {
		return result, &DSHMCPBridgeError{
			Code:    "bridge_disabled",
			Message: "DSH MCP bridge is disabled",
		}
	}
	promptText := wikiPrompt
	if goalWork == nil && planWork == nil && hasLibrarySkills {
		libraryRequest := q
		libraryRequest.Prompt = wikiPrompt
		promptText, err = dshLibraryPrompt(libraryRequest)
		if err != nil {
			return result, err
		}
	}
	libSkills, cleanupLibSkills, err := prepareDSHLibrarySkills(ctx, q)
	if err != nil {
		return result, err
	}
	r.setDSHChatLibrary(q.ChatID, libSkills)
	defer func() {
		r.clearDSHChatLibrary(q.ChatID, libSkills)
		r.mu.Lock()
		retain := chat.cleanupErr != nil
		if retain {
			r.retainedLibrary = append(r.retainedLibrary, cleanupLibSkills)
		}
		r.mu.Unlock()
		if !retain {
			cleanupLibSkills()
		}
	}()
	preparedOptions := []chatmodel.AgentConfigOption(nil)
	if result.AgentState != nil {
		preparedOptions = result.AgentState.ConfigOptions
	}
	permPlan := dshPermissionIsPlan(preparedOptions, effectiveAgentConfigOptions(q))
	nativePlanMode := dshRecordsPlanModeActive(records) || planWork != nil
	hostPlanning := newDSHHostPlanning(q, opening.Cursor, permPlan, nativePlanMode)
	defer hostPlanning.close()

	inputID := q.InputID
	if inputID == "" {
		inputID = q.TurnID
	}
	if inputID == "" {
		inputID = chatmodel.NewID()
	}
	requestID := "spool-" + inputID
	var run *dshActiveRun
	if goalWork != nil {
		run = newDSHGoalRun(q, c, ctx, id)
	} else if planWork != nil {
		run = newDSHPlanRun(q, c, ctx, id, requestID, planWork.name, opening.Cursor)
	} else {
		run = newDSHActiveRun(q, c, ctx, id, requestID)
	}
	run.closed = true // no mid-turn admission before the root prompt/goal is accepted
	runCursor := opening.Cursor
	for _, record := range records {
		if err = run.observe(id, record.Event); err != nil {
			return result, err
		}
	}
	r.mu.Lock()
	chat.run = run
	wasMCPMounted := chat.mcpMounted
	r.mu.Unlock()
	var emitMu sync.Mutex
	rawEmit := emit
	emit = func(ev AgentEvent) error {
		emitMu.Lock()
		defer emitMu.Unlock()
		if rawEmit == nil {
			return nil
		}
		return rawEmit(ev)
	}
	subagents := newDSHSubagentTracker(r, c, q.ChatID, id, emit)
	if err = subagents.seedBeforePrompt(ctx); err != nil {
		subagents.close()
		return result, err
	}
	completed := false
	mountedInRun := false
	defer func() {
		r.mu.Lock()
		run.closed = true
		r.mu.Unlock()
		run.deliveries.Wait()
		var turnCleanupErr error
		if attempted && !completed {
			// root 与子树同时发出停止信号，避免 root 等待仍在审批/执行的 child。
			childCleanup := make(chan error, 1)
			go func() {
				childCtx, cancel := context.WithTimeout(context.Background(), dshSubagentStopTimeout)
				defer cancel()
				childCleanup <- subagents.interruptOwnedChildren(childCtx)
			}()
			cleanupErr := r.cancelRunSession(c, id, run)
			<-childCleanup
			// 最终扫描覆盖相同 owned 集合与晚发布的后代；已恢复的首次临时错误不再门控。
			childCtx, childCancel := context.WithTimeout(context.Background(), dshSubagentStopTimeout)
			if childErr := subagents.interruptOwnedChildren(childCtx); childErr != nil {
				cleanupErr = errors.Join(cleanupErr, &dshSubagentCleanupError{err: childErr})
			}
			childCancel()
			// Re-read the durable suffix after cancellation; queued/claimed work
			// may have been consumed while Stop was closing admission.
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			historyRecords, historyErr := dshReadRunRecords(cleanupCtx, c, id)
			cancel()
			if historyErr == nil {
				r.mu.Lock()
				if run.planMode && run.planRootID == "" {
					if recoveredID, ok := dshRecoverPlanRootID(historyRecords, run.planStartSeq, run.planName); ok {
						run.planRootID = recoveredID
						if input := run.inputs[run.planRootRequest]; input != nil && input.native == "" {
							input.native = recoveredID
						}
					}
				}
				for _, record := range historyRecords {
					if record.Event.Seq > runCursor {
						if e := run.observe(id, record.Event); e != nil {
							historyErr = e
							break
						}
						runCursor = record.Event.Seq
					}
				}
				r.mu.Unlock()
				if turns, _, historyState, projectionErr := projectDSHHistoryState(id, historyRecords); projectionErr != nil {
					historyErr = projectionErr
				} else {
					r.mu.Lock()
					if len(run.ownedTurns()) > 0 {
						result, _ = run.result(turns)
						result.DSHHistoryState = historyState
					}
					r.mu.Unlock()
				}
			}
			cleanupErr = errors.Join(cleanupErr, historyErr)
			r.mu.Lock()
			if run.unknownWrite {
				cleanupErr = errors.Join(cleanupErr, errors.New("DSH delivery outcome is unknown"))
			}
			for _, input := range run.inputs {
				if input.state != "consumed" && input.state != "removed" && input.state != "rejected" {
					cleanupErr = errors.Join(cleanupErr, errors.New("DSH input cleanup has no identity evidence"))
					break
				}
			}
			settlements := run.settlements()
			r.mu.Unlock()
			for _, event := range settlements {
				_ = emit(event)
			}
			if cleanupErr == nil {
				r.mu.Lock()
				chat.state.Status = "ready"
				r.mu.Unlock()
			}
			if cleanupErr != nil {
				turnCleanupErr = cleanupErr
				r.mu.Lock()
				chat.cleanupErr = cleanupErr
				chat.state.Cleanup = "cleanup_unverified"
				chat.state.Status = "unavailable"
				r.mu.Unlock()
				runErr = errors.Join(runErr, cleanupErr)
			}
		}
		// 先结束子 Agent 追踪并撤回本回合的 child -> root 审批所有权，再卸载 MCP 与释放资源。
		subagents.close()
		runErr = errors.Join(runErr, subagents.callbackError())
		if taskParts := subagents.taskParts(); len(taskParts) > 0 {
			existing := make(map[string]int, len(result.Parts))
			for i, part := range result.Parts {
				if part.ID != "" {
					existing[part.ID] = i
				}
			}
			for _, part := range taskParts {
				if i, ok := existing[part.ID]; ok {
					part.NativeTurnID = result.Parts[i].NativeTurnID
					result.Parts[i] = part
				} else {
					existing[part.ID] = len(result.Parts)
					result.Parts = append(result.Parts, part)
				}
			}
		}
		if mountedInRun {
			if turnCleanupErr != nil {
				r.mu.Lock()
				if r.bridgeCleanupErr == nil {
					r.bridgeCleanupErr = map[string]error{}
				}
				r.bridgeCleanupErr[id] = errors.Join(r.bridgeCleanupErr[id], turnCleanupErr)
				r.mu.Unlock()
			} else {
				unmountCtx, unmountCancel := context.WithTimeout(context.Background(), dshBridgeCleanupTimeout(desiredMCPs))
				_, unmountErr := h.bridgeUnmount(unmountCtx, id, false)
				unmountCancel()
				if unmountErr == nil {
					r.mu.Lock()
					chat.mcpMounted = false
					r.mu.Unlock()
				} else {
					r.mu.Lock()
					chat.cleanupErr = errors.Join(chat.cleanupErr, unmountErr)
					if r.bridgeCleanupErr == nil {
						r.bridgeCleanupErr = map[string]error{}
					}
					r.bridgeCleanupErr[id] = errors.Join(r.bridgeCleanupErr[id], unmountErr)
					chat.state.Cleanup = "cleanup_unverified"
					chat.state.Status = "unavailable"
					r.mu.Unlock()
					runErr = errors.Join(runErr, unmountErr)
				}
			}
		}
		result.AgentState = r.Snapshot(q.ChatID)
		r.mu.Lock()
		result.SteeringEvents = run.inputSettlements(true)
		r.mu.Unlock()
	}()
	if h.bridgeEnabled && (len(desiredMCPs) > 0 || wasMCPMounted) {
		if err = q.checkBeforeTranscript(ctx); err != nil {
			return result, err
		}
		if _, err = h.bridgeSync(ctx, id, desiredMCPs); err != nil {
			var bridgeErr *DSHMCPBridgeError
			errors.As(err, &bridgeErr)
			disposed := bridgeErr != nil && len(bridgeErr.CleanupUnverified) == 0 &&
				(bridgeErr.Code == "bridge_disposed" ||
					(bridgeErr.Code == "http_404" || bridgeErr.Code == "invalid_response") && h.bridgeDisposalConfirmed())
			if disposed {
				r.mu.Lock()
				h.bridgeDisposed = true
				r.mu.Unlock()
			}
			if bridgeErr != nil && (bridgeErr.Code == "cleanup_unverified" || len(bridgeErr.CleanupUnverified) != 0) {
				r.mu.Lock()
				chat.mcpMounted = true
				chat.cleanupErr = errors.Join(chat.cleanupErr, err)
				if r.bridgeCleanupErr == nil {
					r.bridgeCleanupErr = map[string]error{}
				}
				r.bridgeCleanupErr[id] = errors.Join(r.bridgeCleanupErr[id], err)
				chat.state.Cleanup = "cleanup_unverified"
				chat.state.Status = "unavailable"
				r.mu.Unlock()
			} else {
				// 部分挂载、超时或取消后仍须清理。路由关闭可由旧 Host 退出兜底，
				// 但桥接明确报告清理未确认时，不能自动恢复本回合。
				unmountCtx, unmountCancel := context.WithTimeout(context.Background(), dshBridgeCleanupTimeout(desiredMCPs))
				unmounted, unmountErr := h.bridgeUnmount(unmountCtx, id, false)
				unmountCancel()
				if unmountErr == nil && (!unmounted.CloseConfirmed || len(unmounted.CleanupUnverified) != 0) {
					unmountErr = &DSHMCPBridgeError{Code: "cleanup_unverified", Message: "DSH MCP bridge did not confirm cleanup"}
				}
				var cleanup *DSHMCPBridgeError
				if errors.As(unmountErr, &cleanup) && (cleanup.Code == "cleanup_unverified" || len(cleanup.CleanupUnverified) > 0) {
					disposed = false
				}
				if unmountErr == nil {
					r.mu.Lock()
					chat.mcpMounted = false
					r.mu.Unlock()
				} else {
					r.mu.Lock()
					chat.mcpMounted = true
					chat.cleanupErr = errors.Join(chat.cleanupErr, unmountErr)
					if r.bridgeCleanupErr == nil {
						r.bridgeCleanupErr = map[string]error{}
					}
					r.bridgeCleanupErr[id] = errors.Join(r.bridgeCleanupErr[id], unmountErr)
					chat.state.Cleanup = "cleanup_unverified"
					chat.state.Status = "unavailable"
					r.mu.Unlock()
					err = errors.Join(err, unmountErr)
				}
			}
			if disposed {
				err = &dshDisposedBridgeError{error: err, home: h.home, binary: h.binary}
			}
			return result, err
		}
		mountedInRun = len(desiredMCPs) > 0
		r.mu.Lock()
		chat.mcpMounted = mountedInRun
		r.mu.Unlock()
	}
	frames, stopFollow := startDSHFollowReader(stream, hostPlanning.observe)
	defer stopFollow()
	goalCommandID := ""
	if goalWork != nil {
		goalBefore, goalErr := dshReadGoal(ctx, c, id)
		if goalErr != nil {
			return result, goalErr
		}
		if err = q.checkBeforeTranscript(ctx); err != nil {
			return result, err
		}
		r.mu.Lock()
		run.goalBefore = goalBefore
		run.goalStartSeq = opening.Cursor
		r.mu.Unlock()
		attempted = true
		var execReceipt struct {
			CommandID string                 `json:"commandId"`
			Result    dshNativeCommandResult `json:"result"`
		}
		execCtx, execCancel := context.WithTimeout(context.Background(), 30*time.Second)
		err = c.call(execCtx, "commands/execute", map[string]any{"agentId": id, "line": goalWork.line, "submittedAttachments": []any{}}, &execReceipt)
		if err != nil {
			execCancel()
			r.mu.Lock()
			var remote *dshRemoteError
			var localErr dshLocalRequestError
			if !errors.As(err, &remote) && !errors.As(err, &localErr) {
				run.goalUnknownWrite = true
				run.unknownWrite = true
			}
			r.mu.Unlock()
			return result, err
		}
		if !validDSHID(execReceipt.CommandID) || execReceipt.Result.Kind != "success" && execReceipt.Result.Kind != "error" || execReceipt.Result.Kind == "error" && execReceipt.Result.Text == nil || execReceipt.Result.SourceEventSeq != nil && (*execReceipt.Result.SourceEventSeq < 0 || *execReceipt.Result.SourceEventSeq > dshMaxSafeInteger) {
			execCancel()
			r.mu.Lock()
			run.goalUnknownWrite = true
			run.unknownWrite = true
			r.mu.Unlock()
			return result, errors.New("DSH goal command result is unconfirmed; command was not retried")
		}
		runSeq, doneSeq, confirmRecords, confirmErr := dshConfirmCommandRecords(execCtx, c, id, opening.Cursor, goalWork.name, goalWork.line, execReceipt.CommandID, goalWork.spec.recordInput, execReceipt.Result)
		execCancel()
		if confirmErr != nil {
			r.mu.Lock()
			run.goalUnknownWrite = true
			run.unknownWrite = true
			r.mu.Unlock()
			return result, confirmErr
		}
		change, willArm, confirmErr := dshConfirmGoalWork(confirmRecords, runSeq, doneSeq, goalWork.cmd, goalBefore, execReceipt.Result)
		if confirmErr != nil {
			r.mu.Lock()
			run.goalUnknownWrite = true
			run.unknownWrite = true
			r.mu.Unlock()
			return result, confirmErr
		}
		publicText := dshPublicCommandText(goalWork.spec, id, execReceipt.Result)
		if execReceipt.Result.Kind == "error" {
			completed = true
			r.mu.Lock()
			chat.state.Status = "ready"
			r.mu.Unlock()
			if publicText == "" {
				publicText = "Goal command failed."
			}
			return result, errors.New(publicText)
		}
		goalCommandID = execReceipt.CommandID
		r.mu.Lock()
		run.goalID = change.Goal.ID
		run.goalStartSeq = runSeq
		r.mu.Unlock()
		if !willArm {
			verifyCtx, verifyCancel := context.WithTimeout(context.Background(), 5*time.Second)
			afterGoal, afterErr := dshReadGoal(verifyCtx, c, id)
			if afterErr != nil || afterGoal == nil || afterGoal.ID != change.Goal.ID || afterGoal.Activation != "disarmed" {
				verifyCancel()
				r.mu.Lock()
				run.goalUnknownWrite = true
				run.unknownWrite = true
				r.mu.Unlock()
				return result, errors.New("DSH goal edit state is unconfirmed; command was not retried")
			}
			idleErr := dshCommandIdle(verifyCtx, c, id, true)
			verifyCancel()
			if idleErr != nil {
				r.mu.Lock()
				run.goalUnknownWrite = true
				run.unknownWrite = true
				r.mu.Unlock()
				return result, idleErr
			}
			completed = true
			r.mu.Lock()
			chat.state.Status = "ready"
			r.mu.Unlock()
			result.PartsFinal = true
			result.CommandResult = &DSHCommandResult{
				Status:        "completed",
				HistoryStatus: "confirmed",
				CommandID:     goalCommandID,
				Text:          publicText,
				AgentState:    r.Snapshot(q.ChatID),
			}
			return result, nil
		}
		r.mu.Lock()
		run.closed = ctx.Err() != nil
		chat.state.Status = "running"
		r.mu.Unlock()
	} else if planWork != nil {
		submitted, err := dshCommandAttachments(ctx, c, id, uploads)
		if err != nil {
			return result, err
		}
		if err = q.checkBeforeTranscript(ctx); err != nil {
			return result, err
		}
		attempted = true
		var execReceipt struct {
			CommandID string                 `json:"commandId"`
			Result    dshNativeCommandResult `json:"result"`
		}
		execCtx, execCancel := context.WithTimeout(context.Background(), 30*time.Second)
		err = c.call(execCtx, "commands/execute", map[string]any{"agentId": id, "line": planWork.line, "submittedAttachments": submitted}, &execReceipt)
		if err != nil {
			execCancel()
			r.mu.Lock()
			var remote *dshRemoteError
			var localErr dshLocalRequestError
			if !errors.As(err, &remote) && !errors.As(err, &localErr) {
				run.planUnknownWrite = true
				run.unknownWrite = true
				run.inputs[requestID].uncertain = true
			} else {
				run.inputs[requestID].state = "rejected"
			}
			r.mu.Unlock()
			return result, err
		}
		if !validDSHID(execReceipt.CommandID) || execReceipt.Result.Kind != "success" && execReceipt.Result.Kind != "error" || execReceipt.Result.Kind == "error" && execReceipt.Result.Text == nil || execReceipt.Result.SourceEventSeq != nil && (*execReceipt.Result.SourceEventSeq < 0 || *execReceipt.Result.SourceEventSeq > dshMaxSafeInteger) {
			execCancel()
			r.mu.Lock()
			run.planUnknownWrite = true
			run.unknownWrite = true
			run.inputs[requestID].uncertain = true
			r.mu.Unlock()
			return result, errors.New("DSH plan command result is unconfirmed; command was not retried")
		}
		runSeq, doneSeq, confirmRecords, confirmErr := dshConfirmCommandRecords(execCtx, c, id, opening.Cursor, planWork.name, planWork.line, execReceipt.CommandID, planWork.spec.recordInput, execReceipt.Result)
		execCancel()
		if confirmErr != nil {
			r.mu.Lock()
			run.planUnknownWrite = true
			run.unknownWrite = true
			run.inputs[requestID].uncertain = true
			r.mu.Unlock()
			return result, confirmErr
		}
		nativeMsgID, confirmErr := dshConfirmPlanWork(confirmRecords, runSeq, doneSeq, execReceipt.Result)
		if confirmErr != nil {
			r.mu.Lock()
			run.planUnknownWrite = true
			run.unknownWrite = true
			run.inputs[requestID].uncertain = true
			r.mu.Unlock()
			return result, confirmErr
		}
		if execReceipt.Result.Kind == "error" {
			completed = true
			r.mu.Lock()
			run.inputs[requestID].state = "rejected"
			chat.state.Status = "ready"
			r.mu.Unlock()
			publicText := dshPublicCommandText(planWork.spec, id, execReceipt.Result)
			if publicText == "" {
				publicText = "Plan command failed."
			}
			return result, errors.New(publicText)
		}
		r.mu.Lock()
		run.planRootID = nativeMsgID
		item := run.inputs[requestID]
		item.native = nativeMsgID
		if item.state == "submitting" {
			item.state = "accepted"
		}
		run.closed = ctx.Err() != nil
		chat.state.Status = "running"
		r.mu.Unlock()
	} else {
		content, err := dshPromptContent(ctx, c, id, promptText, uploads)
		if err != nil {
			return result, err
		}
		if err = q.checkBeforeTranscript(ctx); err != nil {
			return result, err
		}
		// 普通输入不发现命令目录；可选发现不能阻塞 prompt，目录由显式准备或原生调用刷新。
		// rc.3 的图片模型能力由原生 prompt 准入按实际生效模型校验；拒绝时不重发。
		attempted = true
		var receipt struct {
			Accepted bool `json:"accepted"`
		}
		// Once submitted, this Run owns admission even if its caller cancels. The
		// native endpoint only observes caller cancellation before admission begins.
		promptCtx, promptCancel := context.WithTimeout(context.Background(), 30*time.Second)
		err = c.call(promptCtx, "session/prompt", dshArgs(map[string]any{"requestId": requestID, "sessionId": id, "mode": "queue", "content": content}), &receipt)
		promptCancel()
		if err != nil {
			r.mu.Lock()
			var remote *dshRemoteError
			var localErr dshLocalRequestError
			if !errors.As(err, &remote) && !errors.As(err, &localErr) {
				run.unknownWrite = true
				run.inputs[requestID].uncertain = true
			} else {
				run.inputs[requestID].state = "rejected"
			}
			r.mu.Unlock()
			return result, err
		}
		if !receipt.Accepted {
			r.mu.Lock()
			run.inputs[requestID].state = "rejected"
			r.mu.Unlock()
			return result, errors.New("DSH did not accept the prompt")
		}
		r.mu.Lock()
		if run.inputs[requestID].state == "submitting" {
			run.inputs[requestID].state = "accepted"
		}
		run.closed = ctx.Err() != nil || chatmodel.ParseSlashCommand(q.Prompt) != nil
		chat.state.Status = "running"
		r.mu.Unlock()
	}
	// 一个读取者维护持久事件顺序；状态采样只用于确认队列与运行都已结束。
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	cursor := opening.Cursor
	var streamAttempt string
	var streamProjection *dshStreamProjection
	streamIDs := map[string]bool{}
	committedStreamIDs := map[string]bool{}
	nextIndex := int64(0)
	revision := int64(-1)
	// 投影返回完整快照；后续日志和流式 usage 不应重复发布未变化的正文。
	emittedParts := map[[3]string]chatmodel.Part{}
	emitParts := func(parts []chatmodel.Part) error {
		for _, part := range parts {
			if part.Role == "user" {
				continue
			}
			part.Replace = true
			key := [3]string{part.ID, part.Role, part.Kind}
			if previous, ok := emittedParts[key]; ok && reflect.DeepEqual(previous, part) {
				continue
			}
			typ := "part"
			if part.Kind == "tool_result" {
				typ = "tool"
			}
			if e := emit(AgentEvent{Type: typ, Part: &part}); e != nil {
				return e
			}
			emittedParts[key] = part
		}
		return nil
	}
	streamTicker := time.NewTicker(50 * time.Millisecond)
	defer streamTicker.Stop()
	streamDirty := false
	lastStreamEmit := time.Time{}
	flushStream := func() error {
		if !streamDirty || streamProjection == nil {
			return nil
		}
		r.mu.Lock()
		ownedStream := run.ownedTurns()[run.current]
		r.mu.Unlock()
		if !ownedStream {
			streamDirty = false
			return nil
		}
		parts := streamProjection.parts()
		pending := parts[:0]
		for _, part := range parts {
			if committedStreamIDs[part.ID] {
				continue
			}
			streamIDs[part.ID] = true
			pending = append(pending, part)
		}
		if err := emitParts(pending); err != nil {
			return err
		}
		streamDirty = false
		lastStreamEmit = time.Now()
		return nil
	}
	for {
		select {
		case <-streamTicker.C:
			if err := flushStream(); err != nil {
				return result, err
			}
		case <-ctx.Done():
			return result, ctx.Err()
		case <-c.ctx.Done():
			return result, c.failure()
		case item := <-frames:
			if item.err != nil {
				return result, item.err
			}
			f := item.frame
			switch f.Type {
			case "event":
				if e := flushStream(); e != nil {
					return result, e
				}
				if f.Event.Seq <= cursor {
					return result, errors.New("DSH live event cursor did not advance")
				}
				cursor = f.Event.Seq
				subagents.observeRootEvent(f.Event)
				records = append(records, dshRecord{Type: "event", Event: f.Event})
				if len(records) > 100000 {
					return result, errors.New("DSH live history limit exceeded")
				}
				r.mu.Lock()
				err = run.observe(id, f.Event)
				runCursor = f.Event.Seq
				// 渲染只更新显示配置，授权已由独立 follow 读取器按原生顺序同步。
				if preset, ok := dshEventPermissionPreset(f.Event); ok {
					dshUpdatePermissionOptionLocked(chat.state.ConfigOptions, preset)
				}
				owned := run.ownedTurns()
				observed := false
				if goalWork != nil {
					observed = len(owned) > 0
				} else {
					observed = run.inputs[requestID].state == "consumed"
				}
				goalFirstTurn := run.goalFirstTurn
				planRootTurn := ""
				if planWork != nil {
					planRootTurn = run.inputs[requestID].turn
				}
				settlements := run.settlements()
				r.mu.Unlock()
				if err != nil {
					return result, err
				}
				for _, event := range settlements {
					if err = emit(event); err != nil {
						return result, err
					}
				}
				var surfaceOp struct {
					Op string `json:"op"`
				}
				replaced := json.Unmarshal(f.Event.SurfaceOp, &surfaceOp) == nil && surfaceOp.Op == "replace"
				if observed || replaced {
					turns, parts, historyState, e := projectDSHHistoryState(id, records)
					if e != nil {
						return result, e
					}
					if observed && result.TurnID == "" {
						if goalWork != nil {
							result.TurnID = goalFirstTurn
						} else if planWork != nil {
							result.TurnID = planRootTurn
						} else {
							for _, part := range parts {
								if part.ClientMessageID == requestID {
									result.TurnID = part.NativeTurnID
									break
								}
							}
						}
						if result.TurnID != "" {
							if e = emit(AgentEvent{Type: "turn", TurnID: result.TurnID}); e != nil {
								return result, e
							}
						}
					}
					if replaced {
						history := DSHHistory{SessionID: id, WorkingDirectory: opening.Header.CWD, Status: "available", Version: fmt.Sprintf("%d:%d:projection:%s", opening.Header.Version, cursor, dshHistoryProjectionVersion), Turns: turns, Parts: parts, State: historyState}
						if e = emit(AgentEvent{Type: "history", TurnID: result.TurnID, History: &history}); e != nil {
							return result, e
						}
						emittedParts = map[[3]string]chatmodel.Part{}
					}
					if observed {
						result.DSHHistoryState = historyState
						result.Parts, result.Text = []chatmodel.Part{}, ""
						result.PartsFinal = true
						for _, turn := range turns {
							if !owned[turn.NativeTurnID] {
								continue
							}
							for _, part := range turn.Parts {
								if streamIDs[part.ID] {
									committedStreamIDs[part.ID] = true
								}
								delete(streamIDs, part.ID)
							}
							if e = emitParts(turn.Parts); e != nil {
								return result, e
							}
							r.mu.Lock()
							result.Parts = append(result.Parts, run.outputParts(turn.Parts)...)
							r.mu.Unlock()
							result.Text += turn.Reply
							if turn.Model != "" {
								result.Model = turn.Model
							}
						}
					}
				}
			case "assistant-stream":
				var frame struct {
					Type      string          `json:"type"`
					AttemptID string          `json:"attemptId"`
					Revision  int64           `json:"revision"`
					Index     int64           `json:"index"`
					Chunk     json.RawMessage `json:"chunk"`
				}
				if json.Unmarshal(f.Frame, &frame) != nil {
					return result, errors.New("DSH invalid assistant frame")
				}
				if frame.Revision <= revision {
					return result, errors.New("DSH assistant revision did not advance")
				}
				revision = frame.Revision
				switch frame.Type {
				case "start":
					streamAttempt = frame.AttemptID
					committedStreamIDs = map[string]bool{}
					streamProjection = &dshStreamProjection{attemptID: streamAttempt, blocks: make(map[int64]*dshStreamBlock)}
					streamDirty = false
					lastStreamEmit = time.Time{}
					nextIndex = 0
				case "chunk":
					if frame.AttemptID != streamAttempt || frame.Index != nextIndex {
						return result, errors.New("DSH assistant stream is incomplete")
					}
					nextIndex++
					if streamProjection == nil {
						return result, errors.New("DSH assistant stream has not started")
					}
					if e := streamProjection.pushRecord(frame.Chunk); e != nil {
						return result, fmt.Errorf("%w: %v", errDSHPartialStream, e)
					}
					streamDirty = true
					// 合并密集 chunk 的完整快照，消费速度不再随 chunk 数量下降。
					if time.Since(lastStreamEmit) >= 50*time.Millisecond {
						if e := flushStream(); e != nil {
							return result, e
						}
					}
				case "end":
					if e := flushStream(); e != nil {
						return result, e
					}
					if frame.AttemptID != streamAttempt || frame.Index != nextIndex {
						return result, errors.New("DSH assistant stream ended with a gap")
					}
					ids := []string{}
					for id := range streamIDs {
						ids = append(ids, id)
					}
					if len(ids) > 0 {
						if e := emit(AgentEvent{Type: "retract", RetractedIDs: ids}); e != nil {
							return result, e
						}
						for key := range emittedParts {
							if key[1] == "assistant" && streamIDs[key[0]] {
								delete(emittedParts, key)
							}
						}
					}
					streamIDs = map[string]bool{}
					streamAttempt = ""
					streamProjection = nil
					streamDirty = false
				default:
					return result, errors.New("DSH assistant frame is unsupported")
				}
			default:
				return result, errors.New("DSH follow frame is unsupported")
			}
		case <-ticker.C:
			r.mu.Lock()
			settlements := run.settlements()
			ready, unknown := run.ready(), run.unknownWrite
			mayBeIdle := ready
			if goalWork == nil {
				root := run.inputs[requestID]
				_, claimEnded := run.ended[root.claimTurn]
				_, rootEnded := run.ended[root.turn]
				mayBeIdle = ready || claimEnded || rootEnded || root.state == "removed" || root.state == "rejected"
			} else {
				mayBeIdle = ready || (run.sending == 0 && run.current == "")
			}
			r.mu.Unlock()
			for _, event := range settlements {
				if err = emit(event); err != nil {
					return result, err
				}
			}
			if unknown {
				return result, errors.New("DSH delivery outcome is unknown")
			}
			if !mayBeIdle {
				continue
			}
			var state dshSessionState
			if err = c.call(ctx, "session/state", dshArgs(map[string]any{"sessionId": id}), &state); err != nil {
				return result, err
			}
			if state.Running || dshQueueHasWork(state.Queue) || len(state.PendingInput) != 0 || state.Cursor > cursor {
				continue
			}
			hasRunningChildren, childErr := subagents.hasRunningOwnedChildren(ctx)
			if childErr != nil {
				return result, childErr
			}
			if hasRunningChildren {
				continue
			}
			// Re-sample root state after confirming owned children are quiescent so a
			// waking child notification cannot race with root completion.
			if err = c.call(ctx, "session/state", dshArgs(map[string]any{"sessionId": id}), &state); err != nil {
				return result, err
			}
			if state.Running || dshQueueHasWork(state.Queue) || len(state.PendingInput) != 0 || state.Cursor > cursor {
				continue
			}
			var finalGoal *dshGoalView
			if goalWork != nil {
				finalGoal, err = dshReadGoal(ctx, c, id)
				if err != nil {
					return result, err
				}
				if finalGoal != nil && finalGoal.Phase == "active" && finalGoal.Activation == "armed" {
					// goal-round-driver is flushing, waiting for descendants, or about to enqueue the next round.
					continue
				}
				// Re-sample state after reading goal to ensure no round started during the check.
				if err = c.call(ctx, "session/state", dshArgs(map[string]any{"sessionId": id}), &state); err != nil {
					return result, err
				}
				if state.Running || dshQueueHasWork(state.Queue) || len(state.PendingInput) != 0 || state.Cursor > cursor {
					continue
				}
			}
			// A state sample cannot see a delivery still uploading. Recheck after
			// the RPC as admission may also race with the sample itself.
			r.mu.Lock()
			sending := run.sending
			ready = run.ready()
			r.mu.Unlock()
			if sending != 0 {
				continue
			}
			if !ready {
				return result, errors.New("DSH accepted input has no confirmed consumption")
			}
			history, e := dshHistory(ctx, c, id)
			if e != nil {
				return result, e
			}
			r.mu.Lock()
			if !run.ready() {
				r.mu.Unlock()
				continue
			}
			run.closed = true
			result, err = run.result(history.Turns)
			result.DSHHistoryState = history.State
			r.mu.Unlock()
			if goalWork != nil {
				notice := dshGoalTerminalNotice(finalGoal, id)
				blocked := finalGoal != nil && finalGoal.Phase == "blocked"
				if len(result.NativeTurnIDs) == 0 && blocked && err == nil {
					err = errors.New(notice)
				} else if notice != "" {
					cmdStatus := "completed"
					switch {
					case errors.Is(err, context.Canceled):
						cmdStatus = "stopped"
					case err != nil || blocked:
						cmdStatus = "failed"
					}
					result.CommandResult = &DSHCommandResult{
						Status:        cmdStatus,
						HistoryStatus: "confirmed",
						CommandID:     goalCommandID,
						Text:          notice,
					}
				}
			}
			completed = true
			r.mu.Lock()
			chat.state.Status = "ready"
			r.mu.Unlock()
			return result, err
		}
	}
}
