package workspace

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"sync"
	"time"
)

type privateDesktopIngressKey struct{}

// The private entry and externally supplied listeners can share an http.Server.
// A request's Host, forwarding headers and peer address cannot prove which entry
// accepted the connection.
func privateDesktopBaseContext(private net.Listener) func(net.Listener) context.Context {
	return func(listener net.Listener) context.Context {
		ctx := context.Background()
		if listener == private {
			return context.WithValue(ctx, privateDesktopIngressKey{}, true)
		}
		return ctx
	}
}

// DesktopCodeModeChange 包含经过校验且将在提交时重新核对的变更；界面自行翻译标签。
type DesktopCodeModeChange struct {
	RepairMeetingTranscription bool
	Before, After              DesktopCodeModeSettings
}

type desktopCodeModeHost struct {
	mu         sync.Mutex
	tokenHash  string
	confirm    func(ctx context.Context, tokenHash string, change DesktopCodeModeChange) bool
	applied    func()
	version    string
	confirming bool
	binding    uint64
}

// ConfigureDesktopCodeMode 仅由本机 Desktop 进程注册，不经过 WebView 桥或 HTTP。
func (s *Service) ConfigureDesktopCodeMode(version string, confirm func(context.Context, string, DesktopCodeModeChange) bool, applied func()) {
	host := &s.desktopCodeModeHost
	host.mu.Lock()
	defer host.mu.Unlock()
	host.version, host.confirm, host.applied, host.tokenHash = version, confirm, applied, ""
	host.binding++
}

// SetDesktopCodeModeSession accepts the current HttpOnly cookie read from
// Desktop's native WebView cookie store, never a user ID or a frontend hint.
// Desktop Settings authority belongs to the person operating the native app;
// the member administrator flag does not replace this native session binding.
func (s *Service) SetDesktopCodeModeSession(token string) {
	hash := ""
	if token != "" && len(token) <= 128 {
		hash = tokenHash(token)
	}
	host := &s.desktopCodeModeHost
	host.mu.Lock()
	defer host.mu.Unlock()
	if host.tokenHash != hash {
		host.tokenHash = hash
		host.binding++
	}
}

func (h *desktopCodeModeHost) matchesLocked(identity authIdentity) bool {
	return h.confirm != nil && identity.privateDesktopIngress && identity.User.SourceServerID == "" &&
		identity.TokenHash != "" && identity.TokenHash == h.tokenHash
}

func (a *App) canUseDesktopCodeMode(identity authIdentity) bool {
	host := a.desktopCodeMode
	if host == nil {
		return false
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	return host.matchesLocked(identity)
}

var errDesktopCodeModeDenied = errors.New("Local settings are only available to the host owner in the native Desktop session")

func (a *App) authorizeDesktopCodeMode(ctx context.Context, grant agentMCPGrant) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if grant.ctx == nil || grant.ctx.Err() != nil || !a.canUseDesktopCodeMode(grant.identity) {
		return errDesktopCodeModeDenied
	}
	chat, err := a.codeModeSession(grant)
	if err != nil || chat.UserID != grant.identity.User.ID {
		return errDesktopCodeModeDenied
	}
	return ctx.Err()
}

// Keep the local login valid across the final write. The store's one connection
// stays reserved to this transaction until the commit or installer reservation.
func authorizeDesktopCodeModeWrite(ctx context.Context, tx *sql.Tx, identity authIdentity) error {
	var active bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM auth_sessions a JOIN users u ON u.id=a.user_id
		WHERE a.token_hash=? AND a.expires_at>? AND u.id=? AND u.disabled=0
		AND NOT EXISTS(SELECT 1 FROM federation_users fu WHERE fu.user_id=u.id))`, identity.TokenHash, time.Now().UnixMilli(), identity.User.ID).Scan(&active)
	if err != nil || !active {
		return errDesktopCodeModeDenied
	}
	return nil
}

// desktopCodeModeCommit guards only the final persistence or reservation step.
// Resolve service/store locks and prepare the write before calling it.
type desktopCodeModeCommit func(func() error) error

// confirmDesktopChange serializes native prompts and rechecks the binding and
// grant at the actual write, without holding either lock while preparing it.
func (a *App) confirmDesktopChange(ctx context.Context, grant agentMCPGrant, change DesktopCodeModeChange, prepare func(context.Context, desktopCodeModeCommit) error) error {
	if !a.agentMCP.writesAllowed(grant) {
		return errDesktopCodeModeDenied
	}
	if err := a.authorizeDesktopCodeMode(ctx, grant); err != nil {
		return err
	}
	host := a.desktopCodeMode
	host.mu.Lock()
	if !host.matchesLocked(grant.identity) {
		host.mu.Unlock()
		return errDesktopCodeModeDenied
	}
	if host.confirming {
		host.mu.Unlock()
		return errors.New("A Desktop settings confirmation is already pending")
	}
	host.confirming = true
	confirm, applied, binding := host.confirm, host.applied, host.binding
	host.mu.Unlock()
	defer func() {
		host.mu.Lock()
		host.confirming = false
		host.mu.Unlock()
	}()
	approvalCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if !confirm(approvalCtx, grant.identity.TokenHash, change) || approvalCtx.Err() != nil {
		return errors.New("The change was not approved in Desktop")
	}
	if err := a.authorizeDesktopCodeMode(approvalCtx, grant); err != nil {
		return err
	}
	err := prepare(approvalCtx, func(commit func() error) error {
		host.mu.Lock()
		defer host.mu.Unlock()
		if host.binding != binding || !host.matchesLocked(grant.identity) {
			return errDesktopCodeModeDenied
		}
		err := a.agentMCP.commitWrite(approvalCtx, grant, commit)
		if errors.Is(err, errAgentMCPWriteRestricted) {
			return errDesktopCodeModeDenied
		}
		return err
	})
	if err == nil && applied != nil && !change.RepairMeetingTranscription {
		applied()
	}
	return err
}
