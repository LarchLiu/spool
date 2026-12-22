package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"sync"
	"time"

	"spool/sdk/acp"
)

type acpProcess struct {
	cmd                *exec.Cmd
	ctx                context.Context
	cancel             context.CancelFunc
	connection         *acp.Connection
	client             acp.Client
	stderr             synchronizedBuffer
	done               chan struct{}
	waitErr            error
	cleanupErr         error
	mu                 sync.Mutex
	session            acp.NewSessionResult
	active             *acpTurn
	profile            ACPProfile
	protected          []string
	state              *ACPStateSnapshot
	initialized        bool
	library            *agentLibrary
	libraryCleanup     func()
	observer           *acpObserver
	creatingSession    bool
	replaying          bool
	pendingConfig      []acpPendingConfig
	pendingConfigBytes int
	commandsReady      chan struct{}
	commandsOnce       sync.Once
}

type acpPendingConfig struct {
	sessionID string
	options   []json.RawMessage
}

func startACPProcess(profile ACPProfile, binary, directory string, env []string, observers ...*acpObserver) (*acpProcess, error) {
	return startACPProcessProtected(profile, binary, directory, env, nil, observers...)
}

// 凭据集在连接开始读取之前固定，覆盖 initialize／恢复阶段的通知和诊断。
func startACPProcessProtected(profile ACPProfile, binary, directory string, env []string, protected []string, observers ...*acpObserver) (*acpProcess, error) {
	return startACPProcessWithLibrary(profile, binary, directory, env, protected, nil, nil, observers...)
}

func startACPProcessWithLibrary(profile ACPProfile, binary, directory string, env []string, protected []string, value *agentLibrary, cleanup func(), observers ...*acpObserver) (*acpProcess, error) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &acpProcess{ctx: ctx, cancel: cancel, done: make(chan struct{}), commandsReady: make(chan struct{}), profile: profile, protected: protected, library: value, libraryCleanup: cleanup}
	if len(observers) != 0 && observers[0] != nil {
		p.observer = observers[0]
		p.observer.p = p
	}
	cmd := exec.CommandContext(ctx, binary, profile.Args...)
	cmd.Dir, cmd.Env = directory, env
	control, err := configureACPProfileCommand(cmd, profile)
	if err != nil {
		cancel()
		return nil, err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		cancel()
		cleanupErr := control.stop()
		return nil, errors.Join(err, cleanupErr)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		cleanupErr := control.stop()
		_ = reader.Close()
		_ = writer.Close()
		return nil, errors.Join(err, cleanupErr)
	}
	p.stderr.buffer.limit = maxStderrBytes
	cmd.Stdout, cmd.Stderr = writer, &p.stderr
	cmd.WaitDelay = agentExitGracePeriod
	if err := cmd.Start(); err != nil {
		cancel()
		cleanupErr := control.stop()
		_ = stdin.Close()
		_ = reader.Close()
		_ = writer.Close()
		return nil, errors.Join(err, cleanupErr)
	}
	_ = writer.Close()
	if err := control.started(); err != nil {
		cancel()
		cleanupErr := control.stop()
		_ = stdin.Close()
		_ = reader.Close()
		_ = cmd.Wait()
		return nil, errors.Join(err, cleanupErr)
	}
	p.cmd = cmd
	p.profile.Env = cmd.Environ()
	p.client = acp.Client{
		ClientInfo: acp.Implementation{Name: "spool", Version: "acp-v1"},
		Capabilities: acp.ClientCapabilities{
			Plan:    &acp.Capability{},
			Session: &acp.ClientSessionCapabilities{ConfigOptions: &acp.ConfigOptionsCapabilities{Boolean: &acp.Capability{}}},
		},
		Registry: acp.NewSessionRegistry(acp.RegistryLimits{}),
	}
	if p.observer != nil {
		p.client.Capabilities.Subagents = &acp.Capability{}
	}
	p.connection = acp.NewConnection(reader, stdin, p.client.NotificationHandler(acp.Handler{Notification: p.notification, PrepareRequest: p.prepareRequest}), acp.Limits{OutgoingMessageBytes: 32 << 20, WriteTimeout: 30 * time.Second})
	p.client.Connection = p.connection
	stopDone := make(chan struct{})
	var stopErr error
	go func() {
		// 正常退出先排空 stdout，再让有序 EOF 结算；不能主动 Close 抢过末尾 response。
		waitErr := cmd.Wait()
		cleanupErr := control.stop()
		<-p.connection.Done()
		_ = p.connection.Close()
		_ = reader.Close()
		p.client.Disconnect()
		if p.observer != nil {
			p.observer.disconnected()
		}
		<-stopDone
		cancel()
		p.waitErr = waitErr
		p.cleanupErr = errors.Join(cleanupErr, stopErr)
		if p.libraryCleanup != nil && p.cleanupErr == nil {
			p.libraryCleanup()
		}
		close(p.done)
	}()
	// reader／writer 故障同样必须停止 owned 进程，不能只关闭协议留下子进程。
	go func() {
		defer close(stopDone)
		<-p.connection.Done()
		stopErr = control.stop()
	}()
	return p, nil
}

func (p *acpProcess) sessionID() string { p.mu.Lock(); defer p.mu.Unlock(); return p.session.SessionID }

func (p *acpProcess) markCommandsReady() {
	if p.commandsReady != nil {
		p.commandsOnce.Do(func() { close(p.commandsReady) })
	}
}

func (p *acpProcess) commandsKnown() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state != nil && p.state.AvailableCommandsKnown
}

func (p *acpProcess) waitCommandsReady(ctx context.Context, timeout time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if timeout > 0 && !p.commandsKnown() && p.commandsReady != nil {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-p.commandsReady:
		case <-ctx.Done():
		case <-p.connection.Done():
		case <-timer.C:
		}
	}
	// 广告、超时与取消可以同时就绪；不能将 select 选中的非取消分支当作成功。
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-p.connection.Done():
		if err := p.connection.Err(); err != nil {
			return err
		}
		return errors.New("ACP connection closed")
	default:
	}
	if p.ctx != nil {
		return p.ctx.Err()
	}
	return nil
}

func (p *acpProcess) bindSession(session acp.NewSessionResult) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, update := range p.pendingConfig {
		if update.sessionID != session.SessionID {
			return errors.New("ACP update belongs to an unknown session")
		}
		session.ConfigOptions = update.options
	}
	p.session = session
	p.creatingSession = p.observer != nil
	if p.observer == nil {
		p.replaying = false
	}
	p.pendingConfig, p.pendingConfigBytes = nil, 0
	if p.client.Registry != nil {
		snapshot, err := p.client.Registry.Snapshot(session.SessionID)
		if err != nil {
			return err
		}
		p.state = acpStateFromSnapshot(snapshot, p.protectedValues())
		p.decorateACPState(p.state)
		if snapshot.AvailableCommandsKnown {
			p.markCommandsReady()
		}
		if raw, err := rawACPConfigOptions(snapshot.ConfigOptions); err != nil {
			return err
		} else if raw != nil {
			p.session.ConfigOptions = raw
		}
	}
	return nil
}

func (p *acpProcess) notification(ctx context.Context, request acp.Request) error {
	if request.Method != "session/update" {
		return nil
	}
	var update acp.SessionUpdate
	if err := decodeACP(request.Params, &update); err != nil {
		return err
	}
	if p.observer != nil {
		return p.observer.notification(ctx, update, len(request.Params))
	}
	var kind struct {
		Kind    string            `json:"sessionUpdate"`
		Options []json.RawMessage `json:"configOptions"`
	}
	if err := decodeACP(update.Update, &kind); err != nil {
		return err
	}
	metadata := false
	switch kind.Kind {
	case "plan", "plan_update", "plan_removed", "usage_update", "session_info_update", "available_commands_update":
		metadata = true
	case "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update", "config_option_update":
	case "":
		return errors.New("ACP update has no kind")
	default:
		return nil
	}
	p.mu.Lock()
	turn, session := p.active, p.session.SessionID
	if metadata && session == "" && p.creatingSession {
		p.mu.Unlock()
		return nil
	}
	if kind.Kind == "config_option_update" && session == "" && p.creatingSession {
		if !acp.ValidSessionID(update.SessionID) || len(p.pendingConfig) >= 64 || len(request.Params) > acpTurnOutputLimit-p.pendingConfigBytes {
			p.mu.Unlock()
			return errors.New("ACP session configuration exceeds size limit")
		}
		p.pendingConfig = append(p.pendingConfig, acpPendingConfig{update.SessionID, kind.Options})
		p.pendingConfigBytes += len(request.Params)
		p.mu.Unlock()
		return nil
	}
	if kind.Kind == "config_option_update" && session != "" && session == update.SessionID {
		p.session.ConfigOptions = kind.Options
	}
	if (metadata || kind.Kind == "config_option_update") && session != "" && session == update.SessionID {
		if err := p.refreshStateLocked(); err != nil {
			p.mu.Unlock()
			return err
		}
	}
	state := cloneACPState(p.state)
	p.mu.Unlock()
	if session == "" || update.SessionID != session {
		return errors.New("ACP update belongs to an unknown session")
	}
	if metadata || kind.Kind == "config_option_update" {
		if turn == nil {
			return nil
		}
		if kind.Kind == "config_option_update" {
			if err := turn.update(update.Update); err != nil {
				return err
			}
			return turn.updateACPState(state, 0)
		}
		return turn.updateACPState(state, len(update.Update))
	}
	if turn == nil {
		// 首版不支持后台输出；不能把闲置时的文本归给下一回合。
		return errors.New("ACP session update arrived outside an active prompt")
	}
	return turn.update(update.Update)
}

func (p *acpProcess) prepareRequest(ctx context.Context, request acp.Request) acp.PreparedRequest {
	if request.Method != "session/request_permission" {
		return acp.PreparedRequest{}
	}
	var params acp.PermissionParams
	if err := decodeACP(request.Params, &params); err != nil {
		return acp.PreparedRequest{Run: func() (any, *acp.RPCError) {
			return nil, &acp.RPCError{Code: acp.InvalidParams, Message: "Invalid ACP permission request"}
		}}
	}
	if p.observer != nil {
		return p.observer.preparePermission(ctx, params, len(request.Params))
	}
	p.mu.Lock()
	turn := p.active
	if turn == nil || turn.ctx.Err() != nil || params.SessionID != p.session.SessionID {
		p.mu.Unlock()
		return acp.PreparedRequest{Run: func() (any, *acp.RPCError) { return acp.CancelledPermission(), nil }}
	}
	// 此处在有序 dispatcher 中增加计数；Run 结束先移除 active，再 Wait，
	// 因而不存在上一回合 future 被下一回合 callback 接管的窗口。
	turn.pending.Add(1)
	p.mu.Unlock()
	// 合并和审批快照在有序阶段完成；异步 Run 不再写入旧工具状态。
	approval, rpcErr := turn.preparePermission(params, len(request.Params))
	return acp.PreparedRequest{Run: func() (any, *acp.RPCError) {
		if rpcErr != nil {
			return nil, rpcErr
		}
		return turn.permission(approval)
	}, Done: turn.pending.Done}
}
