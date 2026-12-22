package workspace

import (
	"context"
	"errors"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type acpMCPLease struct {
	a      *App
	grant  *agentMCPGrant
	ctx    context.Context
	cancel context.CancelFunc
	config *agent.MCPServer
}

// 每轮独立凭据；准备和恢复只开放协议握手，旧 bearer 永远不能重新激活。
func (a *App) prepareACPMCP(ctx context.Context, identity authIdentity, chat, turn string) (*acpMCPLease, error) {
	if identity.TokenHash == "" {
		return nil, nil
	}
	id, err := a.store.authenticateHash(identity.TokenHash)
	if err != nil || id.User.ID != identity.User.ID || id.User.SourceServerID != "" || !a.store.CanControlChat(identity.User.ID, chat) {
		return nil, errors.New("Source login is no longer active")
	}
	r := &a.agentMCP
	r.mu.Lock()
	defer r.mu.Unlock()
	if err = a.ensureAgentMCPServerLocked(); err != nil {
		return nil, err
	}
	token, hash := r.newTokenLocked()
	grantCtx, cancel := context.WithCancel(ctx)
	grant := &agentMCPGrant{identity: identity, chat: chat, turn: turn, token: token, key: agentMCPGrantKey(identity, chat), handshake: true, expired: time.Now()}
	r.grants[hash] = grant
	return &acpMCPLease{a: a, grant: grant, ctx: grantCtx, cancel: cancel, config: &agent.MCPServer{URL: r.url, Token: token}}, nil
}
func (l *acpMCPLease) activate() error {
	if l == nil {
		return nil
	}
	if err := l.ctx.Err(); err != nil {
		return err
	}
	if !l.a.store.CanControlChat(l.grant.identity.User.ID, l.grant.chat) {
		return errors.New("Conversation access denied")
	}
	id, err := l.a.store.authenticateHash(l.grant.identity.TokenHash)
	if err != nil || id.User.ID != l.grant.identity.User.ID {
		return errors.New("Source login is no longer active")
	}
	l.a.liveMu.Lock()
	current, ok := l.a.live[l.grant.chat]
	l.a.liveMu.Unlock()
	if !ok || current.ID != l.grant.turn || current.UserID != l.grant.identity.User.ID {
		return errors.New("The originating turn has ended")
	}
	// 默认／恢复的模式未必触发配置应用 callback；激活前读取当前权威快照。
	chat, ok := l.a.store.getSession(l.grant.chat)
	if !ok {
		return errors.New("Conversation access denied")
	}
	var state *chatmodel.AgentState
	if host, ok := l.a.runner.(interface {
		SessionSnapshot(string) (*agent.ACPStateSnapshot, error)
	}); ok {
		snapshot, err := host.SessionSnapshot(l.grant.chat)
		if err != nil {
			return err
		}
		state = agent.PublicAgentState(snapshot)
	} else {
		state = chat.AgentState
	}
	r := &l.a.agentMCP
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.grants[tokenHash(l.config.Token)] != l.grant || l.ctx.Err() != nil {
		return context.Canceled
	}
	l.grant.plan = l.grant.plan || acpReadOnlyConfig(chat.Backend, state)
	l.grant.ctx, l.grant.cancel, l.grant.handshake = l.ctx, l.cancel, false
	return nil
}
func (l *acpMCPLease) restrict() {
	if l == nil {
		return
	}
	l.a.agentMCP.mu.Lock()
	l.grant.plan = true
	l.a.agentMCP.mu.Unlock()
}
func (l *acpMCPLease) close() {
	if l == nil {
		return
	}
	r := &l.a.agentMCP
	r.mu.Lock()
	defer r.mu.Unlock()
	l.cancel()
	delete(r.grants, tokenHash(l.config.Token))
	l.grant.ctx, l.grant.cancel, l.grant.handshake = nil, nil, false
}
