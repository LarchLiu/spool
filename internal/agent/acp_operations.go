package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

var ErrACPOperationConflict = errors.New("ACP operation requires the current idle connection")

// RenameACP shares Prepare's admission and restoration, but never submits input.
func (r *ACPRunner) RenameACP(ctx context.Context, request AgentRequest, title string) (*ACPStateSnapshot, error) {
	title = strings.TrimSpace(title)
	if title == "" || len(title) > 240 || !utf8.ValidString(title) || strings.ContainsRune(title, 0) || request.TurnID != "" {
		return nil, errors.New("invalid ACP rename request")
	}
	request.acpOperation = func(ctx context.Context, p *acpProcess) error {
		p.mu.Lock()
		busy := p.active != nil || p.replaying || p.observer != nil && p.observer.busy()
		p.mu.Unlock()
		if busy {
			return ErrACPOperationConflict
		}
		if _, err := p.client.SetSessionTitle(ctx, p.sessionID(), title); err != nil {
			return err
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.refreshStateLocked()
	}
	return r.Prepare(ctx, request)
}

// ForkACP forks native history on a short-lived owned connection. Admission
// requires the caller to StopAndWait(parent), never replacing a live connection.
func (r *ACPRunner) ForkACP(ctx context.Context, request AgentRequest) (fork ForkedSession, runErr error) {
	if request.TurnID != "" || request.Prompt != "" || !acp.ValidSessionID(request.NativeSessionID) {
		return fork, errors.New("ACP fork requires a native session without input")
	}
	message := request.ForkThroughTurn
	request.ForkThroughTurn = ""
	var meta []byte
	if message != "" {
		if request.Backend != chatmodel.BackendAntigravity {
			return fork, ErrACPReplyForkUnavailable
		}
		var err error
		meta, err = antigravityForkMeta(message)
		if err != nil {
			return fork, err
		}
	}
	request.prepareOnly = true
	if err := validateACPRequest(request); err != nil {
		return fork, err
	}
	profile, err := r.profile(request.Backend)
	if err != nil {
		return fork, err
	}
	if !profile.AllowLoad {
		return fork, errors.New("ACP full fork requires session/load")
	}
	request.WorkingDirectory, err = WorkingDirectory(request.WorkingDirectory)
	if err != nil {
		return fork, err
	}
	env, err := acpEnvironment(profile, profile.Executable, request.WorkingDirectory)
	if err != nil {
		return fork, err
	}
	binary, err := resolveACPExecutable(profile.Executable, env)
	if err != nil {
		return fork, err
	}
	if request.Binary != "" && request.Binary != binary {
		return fork, errors.New("ACP executable does not match the trusted profile")
	}
	profile.Env = slices.Clone(env)
	operationCtx, cancel := context.WithCancel(ctx)
	r.mu.Lock()
	if r.closed || r.cleanupBlocked[request.ChatID] != nil || r.chats[request.ChatID] != nil {
		r.mu.Unlock()
		cancel()
		return fork, ErrACPOperationConflict
	}
	protected, err := mergeACPProtection(r.protectedChats[request.ChatID], protectedACPValues(profile, requestMCP(request), request.Library))
	if err != nil {
		r.mu.Unlock()
		cancel()
		return fork, err
	}
	chat := &acpChat{profile: profile, busy: true, cancelTurn: cancel}
	r.chats[request.ChatID] = chat
	r.runs.Add(1)
	r.mu.Unlock()
	var p *acpProcess
	defer func() {
		cancel()
		if p != nil {
			p.cancel()
			<-p.done
			runErr = errors.Join(runErr, p.cleanupErr)
		}
		r.mu.Lock()
		if p != nil && p.cleanupErr != nil {
			r.cleanupErr = errors.Join(r.cleanupErr, p.cleanupErr)
			if r.cleanupBlocked == nil {
				r.cleanupBlocked = make(map[string]error)
			}
			r.cleanupBlocked[request.ChatID] = p.cleanupErr
		}
		if r.chats[request.ChatID] == chat {
			delete(r.chats, request.ChatID)
		}
		r.mu.Unlock()
		r.runs.Done()
		if runErr != nil {
			runErr = sanitizeACPError(runErr, profile, requestMCP(request), p, request.Library)
		}
	}()
	if err := request.checkBeforeTranscript(operationCtx); err != nil {
		return fork, err
	}
	// A private observer consumes load replay, never the parent's business hooks,
	// grant, approval handler, or persisted canonical event sink.
	observer := newACPObserver(nil, request.ChatID, ACPChatHooks{OnEvent: func(context.Context, ACPChatEvent) error { return nil }})
	p, err = startACPProcessProtected(profile, binary, request.WorkingDirectory, env, protected, observer)
	if err != nil {
		return fork, err
	}
	r.mu.Lock()
	chat.process = p
	r.mu.Unlock()
	stop := context.AfterFunc(operationCtx, p.cancel)
	defer stop()
	if err = p.client.Initialize(operationCtx); err != nil {
		return fork, err
	}
	if message != "" && !AntigravityReplyForkSupported(p.client.InitializeResult.AgentInfo.Version) {
		return fork, ErrACPReplyForkUnavailable
	}
	if p.client.Unstable == nil {
		acp.NewUnstableClient(&p.client, nil)
	}
	if err = p.client.Registry.RegisterRoot(request.NativeSessionID, request.WorkingDirectory, nil); err != nil {
		return fork, err
	}
	p.mu.Lock()
	p.creatingSession, p.replaying = true, true
	p.mu.Unlock()
	loaded, err := p.client.LoadSession(operationCtx, acp.LoadSessionParams{SessionID: request.NativeSessionID, CWD: request.WorkingDirectory, MCPServers: []acp.MCPServer{}})
	if err != nil {
		return fork, err
	}
	if err = p.bindSession(acp.NewSessionResult{SessionID: request.NativeSessionID, ConfigOptions: loaded.ConfigOptions, Modes: loaded.Modes, Meta: loaded.Meta}); err != nil {
		return fork, err
	}
	if err = observer.bind(operationCtx); err != nil {
		return fork, err
	}
	if err = request.checkBeforeTranscript(operationCtx); err != nil {
		return fork, err
	}
	created, err := p.client.Unstable.Fork(operationCtx, acp.UnstableForkParams{SessionID: request.NativeSessionID, CWD: request.WorkingDirectory, Meta: meta})
	if err != nil {
		return fork, err
	}
	if cleanACPVisible(created.SessionID, protected) != created.SessionID {
		return fork, errors.New("ACP fork identity contains a protected value")
	}
	fork.ID = created.SessionID
	return fork, nil
}
