package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
)

type AuthAccount struct {
	Label        string          `json:"label"`
	Active       *bool           `json:"active,omitempty"`
	Name         *string         `json:"name,omitempty"`
	Email        *string         `json:"email,omitempty"`
	Organization *string         `json:"organization,omitempty"`
	Meta         json.RawMessage `json:"_meta,omitempty"`
}

func (a *AuthAccount) UnmarshalJSON(b []byte) error {
	type plain AuthAccount
	var p plain
	if json.Unmarshal(b, &p) != nil || p.Label == "" {
		return errors.New("invalid ACP auth account")
	}
	*a = AuthAccount(p)
	return nil
}

type AuthStatusResult struct {
	State    string          `json:"state"`
	Accounts []AuthAccount   `json:"accounts,omitempty"`
	Meta     json.RawMessage `json:"_meta,omitempty"`
}
type SetSessionTitleParams struct {
	SessionID string `json:"sessionId"`
	Title     string `json:"title"`
}
type SetSessionTitleResult struct {
	Title string          `json:"title"`
	Meta  json.RawMessage `json:"_meta,omitempty"`
}
type SessionInfo struct {
	SessionID             string          `json:"sessionId"`
	CWD                   string          `json:"cwd"`
	AdditionalDirectories []string        `json:"additionalDirectories,omitempty"`
	Title                 *string         `json:"title,omitempty"`
	UpdatedAt             *string         `json:"updatedAt,omitempty"`
	Meta                  json.RawMessage `json:"_meta,omitempty"`
}
type ListSessionsParams struct {
	CWD    string `json:"cwd,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}
type ListSessionsResult struct {
	Sessions   []SessionInfo   `json:"sessions"`
	NextCursor *string         `json:"nextCursor,omitempty"`
	Meta       json.RawMessage `json:"_meta,omitempty"`
}
type LoadSessionParams struct {
	SessionID  string          `json:"sessionId"`
	CWD        string          `json:"cwd"`
	MCPServers []HTTPMCPServer `json:"mcpServers"`
}
type ResumeSessionParams struct {
	SessionID  string          `json:"sessionId"`
	CWD        string          `json:"cwd"`
	MCPServers []HTTPMCPServer `json:"mcpServers,omitempty"`
}
type SessionLifecycleResult struct {
	ConfigOptions []json.RawMessage `json:"configOptions,omitempty"`
	Modes         json.RawMessage   `json:"modes,omitempty"`
	Meta          json.RawMessage   `json:"_meta,omitempty"`
}

func featureGate(ok bool, method string) error {
	if !ok {
		return errors.New("ACP agent does not support " + method)
	}
	return nil
}
func (c *Client) checkMutation(session, method string) error {
	if !ValidSessionID(session) {
		return errors.New("invalid ACP session ID")
	}
	if c.Connection != nil {
		select {
		case <-c.Connection.Done():
			return errors.New("ACP connection is closed")
		default:
		}
	}
	if c.Registry != nil {
		return c.Registry.CheckMutation(session, method)
	}
	return nil
}
func (c *Client) AuthStatus(ctx context.Context) (AuthStatusResult, error) {
	var r AuthStatusResult
	if err := featureGate(c.InitializeResult.AgentCapabilities.Auth.Status != nil, "auth/status"); err != nil {
		return r, err
	}
	target := &orderedResult{target: &r, apply: func(raw json.RawMessage) error {
		var stored AuthStatusResult
		if json.Unmarshal(raw, &stored) != nil || stored.State == "" {
			return errors.New("invalid ACP auth status")
		}
		c.storeAuth(stored)
		return nil
	}}
	if err := c.Connection.Call(ctx, "auth/status", struct{}{}, target); err != nil {
		return r, err
	}
	if r.State == "" {
		return r, errors.New("ACP auth status is missing state")
	}
	return r, nil
}
func (c *Client) Logout(ctx context.Context) error {
	if err := featureGate(c.InitializeResult.AgentCapabilities.Auth.Logout != nil, "auth/logout"); err != nil {
		return err
	}
	return c.Connection.Call(ctx, "auth/logout", struct{}{}, &orderedResult{target: &struct{}{}, apply: func(json.RawMessage) error {
		c.stateMu.Lock()
		c.auth = nil
		c.stateMu.Unlock()
		return nil
	}})
}
func (c *Client) SetSessionTitle(ctx context.Context, session, title string) (SetSessionTitleResult, error) {
	var r SetSessionTitleResult
	if err := c.checkMutation(session, "session/set_title"); err != nil {
		return r, err
	}
	if err := featureGate(c.InitializeResult.AgentCapabilities.SessionCapabilities.Title != nil, "session/set_title"); err != nil {
		return r, err
	}
	if strings.TrimSpace(title) == "" {
		return r, errors.New("ACP title is empty")
	}
	target := any(&r)
	if c.Registry != nil {
		target = &orderedResult{target: &r, apply: func(raw json.RawMessage) error {
			var stored SetSessionTitleResult
			if json.Unmarshal(raw, &stored) != nil || strings.TrimSpace(stored.Title) == "" {
				return errors.New("invalid ACP title response")
			}
			return c.Registry.SetTitle(session, stored.Title)
		}}
	}
	if err := c.Connection.Call(ctx, "session/set_title", SetSessionTitleParams{session, title}, target); err != nil {
		return r, err
	}
	if strings.TrimSpace(r.Title) == "" {
		return r, errors.New("ACP title response is empty")
	}
	return r, nil
}
func (c *Client) SetSessionConfigOption(ctx context.Context, session, configID string, value ConfigValue) (SetSessionConfigOptionResult, error) {
	var r SetSessionConfigOptionResult
	if err := c.checkMutation(session, "session/set_config_option"); err != nil {
		return r, err
	}
	if configID == "" || (value.Type != "select" && value.Type != "boolean") {
		return r, errors.New("invalid ACP config setting")
	}
	if value.Type == "boolean" && !c.Capabilities.supportsBoolean() {
		return r, errors.New("ACP client has not enabled boolean config")
	}
	if c.Registry != nil {
		s, err := c.Registry.Snapshot(session)
		if err != nil {
			return r, err
		}
		found := false
		for _, o := range s.ConfigOptions {
			if o.ID == configID && o.Accepts(value) {
				found = true
			}
		}
		if !found {
			return r, errors.New("ACP config setting is not currently available")
		}
	}
	target := any(&r)
	if c.Registry != nil {
		target = &orderedResult{target: &r, apply: func(raw json.RawMessage) error {
			var stored SetSessionConfigOptionResult
			if json.Unmarshal(raw, &stored) != nil || stored.ConfigOptions == nil {
				return errors.New("invalid ACP config response")
			}
			return c.Registry.SetConfig(session, stored.ConfigOptions)
		}}
	}
	if err := c.Connection.Call(ctx, "session/set_config_option", SetSessionConfigOptionParams{session, configID, value}, target); err != nil {
		return r, err
	}
	if r.ConfigOptions == nil {
		return r, errors.New("ACP config response has no options")
	}
	return r, nil
}
func (c *Client) ListSessions(ctx context.Context, p ListSessionsParams) (ListSessionsResult, error) {
	var r ListSessionsResult
	if err := featureGate(c.InitializeResult.AgentCapabilities.SessionCapabilities.List != nil, "session/list"); err != nil {
		return r, err
	}
	if err := c.Connection.Call(ctx, "session/list", p, &r); err != nil {
		return r, err
	}
	if r.Sessions == nil {
		return r, errors.New("ACP session list is missing")
	}
	return r, nil
}
func (c *Client) LoadSession(ctx context.Context, p LoadSessionParams) (SessionLifecycleResult, error) {
	var r SessionLifecycleResult
	if err := c.checkMutation(p.SessionID, "session/load"); err != nil {
		return r, err
	}
	if err := featureGate(c.InitializeResult.AgentCapabilities.LoadSession, "session/load"); err != nil {
		return r, err
	}
	if len(p.MCPServers) != 0 && !c.InitializeResult.AgentCapabilities.MCPCapabilities.HTTP {
		return r, errors.New("ACP agent does not support HTTP MCP")
	}
	if p.MCPServers == nil {
		p.MCPServers = []HTTPMCPServer{}
	}
	if err := c.beginReplay(p.SessionID); err != nil {
		return r, err
	}
	defer c.abortReplay(p.SessionID)
	err := c.Connection.Call(ctx, "session/load", p, c.lifecycleTarget(p.SessionID, &r))
	return r, err
}
func (c *Client) ResumeSession(ctx context.Context, p ResumeSessionParams) (SessionLifecycleResult, error) {
	var r SessionLifecycleResult
	if err := c.checkMutation(p.SessionID, "session/resume"); err != nil {
		return r, err
	}
	if err := featureGate(c.InitializeResult.AgentCapabilities.SessionCapabilities.Resume != nil, "session/resume"); err != nil {
		return r, err
	}
	if len(p.MCPServers) != 0 && !c.InitializeResult.AgentCapabilities.MCPCapabilities.HTTP {
		return r, errors.New("ACP agent does not support HTTP MCP")
	}
	if err := c.beginReplay(p.SessionID); err != nil {
		return r, err
	}
	defer c.abortReplay(p.SessionID)
	err := c.Connection.Call(ctx, "session/resume", p, c.lifecycleTarget(p.SessionID, &r))
	return r, err
}

// 回放切换与游标、会话通知共用更新锁，避免调用 goroutine 与有序分发交错。
func (c *Client) beginReplay(id string) error {
	c.updateMu.Lock()
	defer c.updateMu.Unlock()
	if c.Registry != nil {
		if err := c.Registry.ResetSession(id); err != nil {
			return err
		}
	}
	if c.Unstable != nil {
		c.Unstable.ResetSession(id)
	}
	return nil
}

func (c *Client) abortReplay(id string) error {
	c.updateMu.Lock()
	defer c.updateMu.Unlock()
	if c.Registry != nil {
		return c.Registry.AbortReplay(id)
	}
	return nil
}

func (c *Client) lifecycleTarget(id string, result *SessionLifecycleResult) any {
	if c.Registry == nil {
		return result
	}
	return &orderedResult{target: result, apply: func(raw json.RawMessage) error {
		c.updateMu.Lock()
		defer c.updateMu.Unlock()
		var r SessionLifecycleResult
		if json.Unmarshal(raw, &r) != nil {
			return errors.New("invalid ACP lifecycle response")
		}
		if err := c.applyLifecycle(id, r); err != nil {
			return err
		}
		return c.Registry.EndReplay(id)
	}}
}

func (c *Client) applyLifecycle(id string, r SessionLifecycleResult) error {
	if c.Registry == nil || r.ConfigOptions == nil {
		return nil
	}
	o, err := DecodeConfigOptions(r.ConfigOptions)
	if err != nil {
		return err
	}
	return c.Registry.SetConfig(id, o)
}
func (c *Client) CloseSession(ctx context.Context, session string) error {
	if err := c.checkMutation(session, "session/close"); err != nil {
		return err
	}
	if err := featureGate(c.InitializeResult.AgentCapabilities.SessionCapabilities.Close != nil, "session/close"); err != nil {
		return err
	}
	return c.Connection.Call(ctx, "session/close", CancelParams{session}, c.closedTarget(session))
}
func (c *Client) DeleteSession(ctx context.Context, session string) error {
	if err := c.checkMutation(session, "session/delete"); err != nil {
		return err
	}
	if err := featureGate(c.InitializeResult.AgentCapabilities.SessionCapabilities.Delete != nil, "session/delete"); err != nil {
		return err
	}
	return c.Connection.Call(ctx, "session/delete", CancelParams{session}, c.closedTarget(session))
}

func (c *Client) closedTarget(id string) any {
	if c.Registry == nil {
		return &struct{}{}
	}
	return &orderedResult{target: &struct{}{}, apply: func(json.RawMessage) error {
		if c.Unstable != nil {
			c.Unstable.ResetSession(id)
		}
		return c.Registry.MarkClosed(id)
	}}
}

// NotificationHandler 显式装配状态处理，保留调用方的其他回调，不额外启动 RPC。
func (c *Client) NotificationHandler(next Handler) Handler {
	c.notificationSetup = true
	notify := next.Notification
	next.Notification = func(ctx context.Context, r Request) error {
		buffered, err := c.handleNotification(ctx, r, notify)
		if err != nil || buffered {
			return err
		}
		if notify != nil {
			return notify(ctx, r)
		}
		return nil
	}
	return next
}
func (c *Client) HandleNotification(ctx context.Context, r Request) error {
	_, err := c.handleNotification(ctx, r, nil)
	return err
}

func (c *Client) handleNotification(ctx context.Context, r Request, notify func(context.Context, Request) error) (bool, error) {
	if len(r.Params) > 2<<20 {
		return false, errors.New("ACP notification exceeds size limit")
	}
	switch r.Method {
	case "auth/status_update":
		var s AuthStatusResult
		if json.Unmarshal(r.Params, &s) != nil || s.State == "" {
			return false, errors.New("invalid ACP auth status update")
		}
		c.storeAuth(s)
	case "session/update":
		c.updateMu.Lock()
		defer c.updateMu.Unlock()
		var u SessionUpdate
		if json.Unmarshal(r.Params, &u) != nil {
			return false, errors.New("invalid ACP session update")
		}
		if c.Registry != nil {
			c.stateMu.Lock()
			_, knownErr := c.Registry.Snapshot(u.SessionID)
			if c.creatingSession && knownErr != nil {
				if len(c.pendingUpdates) >= 64 || len(r.Params) > 2<<20-c.pendingBytes {
					c.stateMu.Unlock()
					return false, errors.New("ACP initial updates exceed size limit")
				}
				u.Update = bytes.Clone(u.Update)
				r.Params = bytes.Clone(r.Params)
				c.pendingUpdates = append(c.pendingUpdates, pendingSessionUpdate{update: u, ctx: ctx, request: r, notify: notify})
				c.pendingBytes += len(r.Params)
				c.stateMu.Unlock()
				return true, nil
			}
			c.stateMu.Unlock()
			return false, c.applySessionUpdate(ctx, u)
		}
		if c.Unstable != nil {
			_, err := c.Unstable.handleUpdate(ctx, u)
			return false, err
		}
	case "quota/status_update":
		if c.Unstable != nil {
			return false, c.Unstable.handleQuota(r.Params)
		}
	}
	return false, nil
}
func (c *Client) applySessionUpdate(ctx context.Context, u SessionUpdate) error {
	if c.Unstable != nil {
		handled, err := c.Unstable.handleUpdate(ctx, u)
		if handled || err != nil {
			return err
		}
	}
	_, err := c.Registry.Apply(u)
	return err
}

// Disconnect 清除当前连接控制状态；不将未完成工作猜成成功／失败。
func (c *Client) Disconnect() {
	c.updateMu.Lock()
	defer c.updateMu.Unlock()
	if c.Registry != nil {
		c.Registry.Disconnect()
	}
	if c.Unstable != nil {
		c.Unstable.Disconnect()
	}
	c.stateMu.Lock()
	c.auth = nil
	c.pendingUpdates = nil
	c.pendingBytes = 0
	c.creatingSession = false
	c.stateMu.Unlock()
}

func (c *Client) storeAuth(s AuthStatusResult) {
	b, _ := json.Marshal(s)
	var copy AuthStatusResult
	_ = json.Unmarshal(b, &copy)
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.auth = &copy
}
func (c *Client) AuthenticationSnapshot() *AuthStatusResult {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.auth == nil {
		return nil
	}
	b, _ := json.Marshal(c.auth)
	var s AuthStatusResult
	_ = json.Unmarshal(b, &s)
	return &s
}
func (c *Client) beginNewSession() error {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.creatingSession {
		return errors.New("ACP session creation is already pending")
	}
	c.creatingSession = true
	c.pendingUpdates = nil
	c.pendingBytes = 0
	return nil
}
func (c *Client) clearNewSession() {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.creatingSession = false
	c.pendingUpdates = nil
	c.pendingBytes = 0
}

func (c *Client) finishNewSession(result NewSessionResult, cwd string, callErr error) error {
	pending, err := c.commitNewSession(result, cwd, callErr)
	if err != nil {
		return err
	}
	for _, p := range pending {
		c.updateMu.Lock()
		err = c.applySessionUpdate(p.ctx, p.update)
		c.updateMu.Unlock()
		// 先提交对应更新，再在 SDK 锁外调用宿主回调。
		if err == nil && p.notify != nil {
			err = p.notify(p.ctx, p.request)
		}
		if err != nil {
			// 缓冲通知与实时通知一样，处理失败时必须断开连接。
			c.Connection.fail(err)
			return err
		}
	}
	return nil
}

func (c *Client) commitNewSession(result NewSessionResult, cwd string, callErr error) ([]pendingSessionUpdate, error) {
	c.updateMu.Lock()
	defer c.updateMu.Unlock()
	c.stateMu.Lock()
	pending := c.pendingUpdates
	c.creatingSession = false
	c.pendingUpdates = nil
	c.pendingBytes = 0
	c.stateMu.Unlock()
	if callErr != nil || c.Registry == nil {
		return nil, callErr
	}
	o, err := DecodeConfigOptions(result.ConfigOptions)
	if err != nil {
		return nil, err
	}
	if err = c.Registry.RegisterRoot(result.SessionID, cwd, o); err != nil {
		return nil, err
	}
	return pending, nil
}
