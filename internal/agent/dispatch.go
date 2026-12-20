package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

// Runner 显式分发协议，并在两类适配器之外保留共同的聊天准入。
type Runner struct {
	// IdleTimeout 保留宿主设置的只读兼容视图；修改须使用 SetIdleTimeout。
	IdleTimeout time.Duration
	Native      *CLIRunner
	ACP         *ACPRunner
	DSH         *DSHRunner
	mu          sync.Mutex
	closed      bool
	chats       map[string]*runnerChat
}
type runnerChat struct {
	backend chatmodel.Backend
	busy    bool
	stops   int
	done    chan struct{}
	cancel  context.CancelFunc
}

func NewRunner(native *CLIRunner, acp *ACPRunner) *Runner {
	if native == nil {
		native = NewCLIRunner()
	}
	native.mu.Lock()
	idle := native.IdleTimeout
	native.mu.Unlock()
	return &Runner{IdleTimeout: idle, Native: native, ACP: acp, DSH: NewDSHRunner(), chats: make(map[string]*runnerChat)}
}
func (r *Runner) Binary(backend chatmodel.Backend) (string, error) {
	if backend.Native() {
		return r.Native.Binary(backend)
	}
	if backend == chatmodel.BackendDSH && r.DSH != nil {
		return r.DSH.Binary()
	}
	if backend.IsACP() && r.ACP != nil {
		return r.ACP.Binary(backend)
	}
	return "", fmt.Errorf("unsupported agent backend")
}
func (r *Runner) CodexModels(ctx context.Context) (chatmodel.CodexCatalog, error) {
	return r.Native.CodexModels(ctx)
}
func (r *Runner) CodexModelProvider(ctx context.Context, directory string) (string, error) {
	return r.Native.CodexModelProvider(ctx, directory)
}
func (r *Runner) ConfigureBinaries(binaries map[chatmodel.Backend]string) {
	r.Native.ConfigureBinaries(binaries)
}
func (r *Runner) ConfigureProfiles(profiles []ACPProfile) error {
	if r.ACP == nil {
		return errors.New("ACP adapter is unavailable")
	}
	return r.ACP.ConfigureProfiles(profiles)
}
func (r *Runner) SetIdleTimeout(idle time.Duration) {
	if idle <= 0 {
		idle = defaultAgentIdleTimeout
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.IdleTimeout = idle
	r.Native.SetIdleTimeout(idle)
	if r.DSH != nil {
		r.DSH.SetIdleTimeout(idle)
	}
	if r.ACP != nil {
		r.ACP.SetIdleTimeout(idle)
	}
}
func (r *Runner) admit(ctx context.Context, request AgentRequest) (context.Context, func(), error) {
	if !chatmodel.ValidID(request.ChatID) {
		return nil, nil, errors.New("invalid chat ID")
	}
	if _, err := r.Binary(request.Backend); err != nil {
		return nil, nil, err
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, nil, errors.New("agent runner is closed")
	}
	if r.ACP != nil {
		r.ACP.mu.Lock()
		blocked := r.ACP.cleanupBlocked[request.ChatID] != nil
		r.ACP.mu.Unlock()
		if blocked {
			r.mu.Unlock()
			return nil, nil, errors.New("ACP cleanup_unverified prevents rebuilding this chat")
		}
	}
	previous := r.chats[request.ChatID]
	if previous != nil && (previous.busy || previous.stops != 0) {
		r.mu.Unlock()
		return nil, nil, errors.New("chat already has a running turn")
	}
	callCtx, cancel := context.WithCancel(ctx)
	current := &runnerChat{backend: request.Backend, busy: true, done: make(chan struct{}), cancel: cancel}
	r.chats[request.ChatID] = current
	r.mu.Unlock()
	release := func() {
		cancel()
		r.mu.Lock()
		if r.chats[request.ChatID] == current {
			current.busy = false
			current.cancel = nil
			close(current.done)
		}
		r.mu.Unlock()
	}
	if previous != nil && previous.backend != request.Backend {
		if err := r.stopAndWait(callCtx, request.ChatID, previous.backend); err != nil {
			release()
			return nil, nil, err
		}
	}
	return callCtx, release, nil
}
func (r *Runner) stopAndWait(ctx context.Context, id string, backend chatmodel.Backend) error {
	if backend == chatmodel.BackendDSH && r.DSH != nil {
		return r.DSH.StopAndWait(ctx, id)
	}
	var done <-chan struct{}
	var acpProcess *acpProcess
	if backend.Native() {
		r.Native.mu.Lock()
		c := r.Native.chats[id]
		if c != nil {
			c.cancel()
			if c.process != nil {
				done = c.process.done
			}
		}
		r.Native.mu.Unlock()
	} else if r.ACP != nil {
		r.ACP.mu.Lock()
		c := r.ACP.chats[id]
		if c != nil && c.process != nil {
			acpProcess = c.process
			if c.process.observer != nil {
				c.process.observer.stopRequests()
			}
			c.process.cancel()
			done = c.process.done
		}
		r.ACP.mu.Unlock()
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if acpProcess != nil {
		return acpProcess.cleanupErr
	}
	if backend.IsACP() && r.ACP != nil {
		r.ACP.mu.Lock()
		defer r.ACP.mu.Unlock()
		return r.ACP.cleanupBlocked[id]
	}
	return nil
}
func (r *Runner) Run(ctx context.Context, request AgentRequest, emit func(AgentEvent) error) (AgentResult, error) {
	ctx, release, err := r.admit(ctx, request)
	if err != nil {
		return AgentResult{}, err
	}
	defer release()
	if request.Backend.Native() {
		return r.Native.Run(ctx, request, emit)
	}
	if request.Backend == chatmodel.BackendDSH && r.DSH != nil {
		return r.DSH.Run(ctx, request, emit)
	}
	if request.Backend.IsACP() && r.ACP != nil {
		return r.ACP.Run(ctx, request, emit)
	}
	return AgentResult{}, errors.New("agent adapter is unavailable")
}
func (r *Runner) Prepare(ctx context.Context, request AgentRequest) (*ACPStateSnapshot, error) {
	if !request.Backend.IsACP() || r.ACP == nil {
		return nil, errors.New("ACP preparation is unavailable")
	}
	ctx, release, err := r.admit(ctx, request)
	if err != nil {
		return nil, err
	}
	defer release()
	return r.ACP.Prepare(ctx, request)
}
func (r *Runner) SetChatHooks(id string, hooks ACPChatHooks) error {
	if r.ACP == nil {
		return errors.New("ACP adapter is unavailable")
	}
	return r.ACP.SetChatHooks(id, hooks)
}
func (r *Runner) SessionSnapshot(id string) (*ACPStateSnapshot, error) {
	if r.ACP == nil {
		return nil, errors.New("ACP adapter is unavailable")
	}
	return r.ACP.SessionSnapshot(id)
}

// Stop 只取消当前回合，不等待回调、协议 grace 或进程清理。
// 需要确认清理结果的删除路径须调用 StopAndWait。
func (r *Runner) Stop(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.chats[id]; c != nil && c.cancel != nil {
		c.cancel()
	}
	// 与新准入原子排序，也覆盖适配器尚未建立 reservation 的启动窗口。
	r.Native.Stop(id)
	if r.DSH != nil {
		r.DSH.Stop(id)
	}
	if r.ACP != nil {
		r.ACP.Stop(id)
	}
}

// StopAndWait 阻止新准入，等待启动窗口和旧连接完全退出，显式返回清理未确认。
func (r *Runner) StopAndWait(ctx context.Context, id string) error {
	r.mu.Lock()
	c := r.chats[id]
	if c == nil {
		c = &runnerChat{}
		r.chats[id] = c
	}
	c.stops++
	var callDone <-chan struct{}
	if c.busy {
		callDone = c.done
	}
	if c.cancel != nil {
		c.cancel()
	}
	var nativeDone <-chan struct{}
	r.Native.mu.Lock()
	if chat := r.Native.chats[id]; chat != nil {
		chat.cancel()
		if chat.process != nil {
			nativeDone = chat.process.done
		}
	}
	r.Native.mu.Unlock()
	var process *acpProcess
	if r.ACP != nil {
		r.ACP.mu.Lock()
		if chat := r.ACP.chats[id]; chat != nil {
			process = chat.process
			if process != nil && process.observer != nil {
				process.observer.stopRequests()
			}
			if chat.cancelTurn != nil {
				chat.cancelTurn()
			} else if process != nil {
				process.cancel()
			}
		}
		r.ACP.mu.Unlock()
	}
	r.mu.Unlock()
	defer func() { r.mu.Lock(); c.stops--; r.mu.Unlock() }()
	for _, done := range []<-chan struct{}{callDone, nativeDone} {
		if done == nil {
			continue
		}
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if process != nil {
		// 前台取消可保留 ACP 连接；宿主 Stop／删除必须进一步回收整个连接。
		process.cancel()
		select {
		case <-process.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if r.DSH != nil {
		if err := r.DSH.StopAndWait(ctx, id); err != nil {
			return err
		}
	}
	if r.ACP != nil {
		r.ACP.mu.Lock()
		defer r.ACP.mu.Unlock()
		if process != nil {
			if process.cleanupErr != nil {
				if r.ACP.cleanupBlocked == nil {
					r.ACP.cleanupBlocked = make(map[string]error)
				}
				r.ACP.cleanupBlocked[id] = process.cleanupErr
			}
			if chat := r.ACP.chats[id]; chat != nil && chat.process == process && !chat.busy {
				if chat.timer != nil {
					chat.timer.Stop()
				}
				delete(r.ACP.chats, id)
			}
		}
		return r.ACP.cleanupBlocked[id]
	}
	return nil
}
func (r *Runner) Close() error {
	r.mu.Lock()
	r.closed = true
	for _, c := range r.chats {
		if c.cancel != nil {
			c.cancel()
		}
	}
	r.mu.Unlock()
	nativeErr := r.Native.Close()
	if r.DSH != nil {
		nativeErr = errors.Join(nativeErr, r.DSH.Close())
	}
	if r.ACP != nil {
		return errors.Join(nativeErr, r.ACP.Close())
	}
	return nativeErr
}
func (r *Runner) PermissionModes(ctx context.Context, b chatmodel.Backend, d string) (chatmodel.PermissionCatalog, error) {
	return r.PermissionModesWithLibrary(ctx, b, d, "", library.Runtime{})
}
func (r *Runner) PermissionModesWithLibrary(ctx context.Context, b chatmodel.Backend, d, p string, l library.Runtime) (chatmodel.PermissionCatalog, error) {
	if b.Native() {
		return r.Native.PermissionModesWithLibrary(ctx, b, d, p, l)
	}
	if b == chatmodel.BackendDSH {
		return chatmodel.PermissionCatalog{Backend: b, Modes: []chatmodel.PermissionMode{}, Commands: []chatmodel.SlashCommand{}}, nil
	}
	if _, err := r.Binary(b); err != nil {
		return chatmodel.PermissionCatalog{}, err
	}
	if err := ValidateACPLibrary(l); err != nil {
		return chatmodel.PermissionCatalog{}, err
	}
	commands := []chatmodel.SlashCommand{}
	for _, entry := range l.Skills {
		if library.UserInvocable(*entry.Skill) {
			commands = append(commands, chatmodel.SlashCommand{Name: libraryToken(entry.ID), DisplayName: entry.Name, Description: entry.Description, Kind: "skill", Scope: "library", PluginID: entry.ID})
		}
	}
	return chatmodel.PermissionCatalog{Backend: b, Modes: []chatmodel.PermissionMode{}, Commands: commands}, nil
}

// DSHWorkflowConfigCatalog 通过独占内存进程解析工作流配置，不获取普通持久 Host。
func (r *Runner) DSHWorkflowConfigCatalog(ctx context.Context, request AgentRequest) (DSHWorkflowCatalog, error) {
	if r.DSH == nil {
		return DSHWorkflowCatalog{}, errors.New("DSH adapter is unavailable")
	}
	return r.DSH.DSHWorkflowConfigCatalog(ctx, request)
}

// DSHPreflight 验证实际执行能力，不创建会话或发送输入。
func (r *Runner) DSHPreflight(ctx context.Context, q AgentRequest) error {
	if r.DSH == nil {
		return errors.New("DSH adapter is unavailable")
	}
	return r.DSH.Preflight(ctx, q)
}

func (r *Runner) ForkNativeSession(ctx context.Context, q AgentRequest) (ForkedSession, error) {
	if q.Backend == chatmodel.BackendDSH {
		if r.DSH == nil {
			return ForkedSession{}, errors.New("DSH adapter is unavailable")
		}
		ctx, release, err := r.admit(ctx, q)
		if err != nil {
			return ForkedSession{}, err
		}
		defer release()
		return r.DSH.ForkNativeSession(ctx, q)
	}
	if !q.Backend.Native() {
		return ForkedSession{}, errors.New("ACP forking is unavailable")
	}
	return r.Native.ForkNativeSession(ctx, q)
}
func (r *Runner) Steer(ctx context.Context, q SteerRequest) error {
	r.mu.Lock()
	c := r.chats[q.ChatID]
	acp := c != nil && !c.backend.Native()
	dsh := c != nil && c.backend == chatmodel.BackendDSH
	r.mu.Unlock()
	if dsh {
		if r.DSH == nil {
			return ErrNoActiveTurn
		}
		return r.DSH.Steer(ctx, q)
	}
	if acp {
		return ErrNoActiveTurn
	}
	return r.Native.Steer(ctx, q)
}
func (r *Runner) DeleteSession(ctx context.Context, q AgentRequest) error {
	if !q.Backend.Native() {
		return errors.New("ACP provider deletion is unavailable")
	}
	return r.Native.DeleteSession(ctx, q)
}
func (r *Runner) ArchiveSession(ctx context.Context, q AgentRequest) error {
	if q.Backend == chatmodel.BackendDSH {
		if r.DSH == nil {
			return errors.New("DSH adapter is unavailable")
		}
		ctx, release, err := r.admit(ctx, q)
		if err != nil {
			return err
		}
		defer release()
		return r.DSH.ArchiveSession(ctx, q)
	}
	if !q.Backend.Native() {
		return errors.New("ACP archiving is unavailable")
	}
	return r.Native.ArchiveSession(ctx, q)
}
func (r *Runner) UnarchiveSession(ctx context.Context, q AgentRequest) error {
	if q.Backend != chatmodel.BackendDSH || r.DSH == nil {
		return errors.New("DSH unarchiving is unavailable")
	}
	ctx, release, err := r.admit(ctx, q)
	if err != nil {
		return err
	}
	defer release()
	return r.DSH.UnarchiveSession(ctx, q)
}
func (r *Runner) RenameSession(ctx context.Context, q AgentRequest, title string) error {
	if q.Backend.Native() {
		return r.Native.RenameSession(ctx, q, title)
	}
	if q.Backend == chatmodel.BackendDSH && r.DSH != nil {
		return r.DSH.Rename(ctx, q, title)
	}
	if r.ACP == nil {
		return errors.New("ACP renaming is unavailable")
	}
	snapshot, err := r.ACP.SessionSnapshot(q.ChatID)
	if err != nil {
		return err
	}
	if snapshot.SessionID != q.NativeSessionID {
		return errors.New("ACP session identity changed")
	}
	_, err = r.ACP.SetSessionTitle(ctx, q.ChatID, title)
	return err
}
func (r *Runner) LibrarySkillDirectory(chat, id, revision string) (string, error) {
	if r == nil {
		return "", errors.New("Library Skill runtime is unavailable")
	}
	r.mu.Lock()
	active := r.chats[chat]
	var backend chatmodel.Backend
	if active != nil && active.busy {
		backend = active.backend
	}
	r.mu.Unlock()
	if backend == chatmodel.BackendDSH && r.DSH != nil {
		return r.DSH.LibrarySkillDirectory(chat, id, revision)
	}
	if backend.IsACP() && r.ACP != nil {
		return r.ACP.LibrarySkillDirectory(chat, id, revision)
	}
	// 直接调用适配器的内部调用者按活跃物化资源分派，历史聊天记录不能抢占。
	if backend == "" && r.DSH != nil && r.DSH.hasActiveLibrary(chat) {
		return r.DSH.LibrarySkillDirectory(chat, id, revision)
	}
	if backend == "" && r.ACP != nil {
		return r.ACP.LibrarySkillDirectory(chat, id, revision)
	}
	if backend == "" && r.DSH != nil {
		return r.DSH.LibrarySkillDirectory(chat, id, revision)
	}
	return "", errors.New("Library Skill runtime is unavailable")
}
func (r *Runner) RenameACP(ctx context.Context, request AgentRequest, title string) (*ACPStateSnapshot, error) {
	if r.ACP == nil || !request.Backend.IsACP() {
		return nil, errors.New("ACP rename is unavailable")
	}
	ctx, release, err := r.admit(ctx, request)
	if err != nil {
		return nil, err
	}
	defer release()
	return r.ACP.RenameACP(ctx, request, title)
}
func (r *Runner) ForkACP(ctx context.Context, request AgentRequest) (ForkedSession, error) {
	if r.ACP == nil || !request.Backend.IsACP() {
		return ForkedSession{}, errors.New("ACP fork is unavailable")
	}
	ctx, release, err := r.admit(ctx, request)
	if err != nil {
		return ForkedSession{}, err
	}
	defer release()
	return r.ACP.ForkACP(ctx, request)
}
