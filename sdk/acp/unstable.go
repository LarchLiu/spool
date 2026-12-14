package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"
)

// UnstableQuotaStatus 对应 schema.unstable.json，不自动打开 URL 或触发登录／购买。
type UnstableQuotaStatus struct {
	Pools []UnstableQuotaPool `json:"pools"`
	Meta  json.RawMessage     `json:"_meta,omitempty"`
}
type UnstableQuotaPool struct {
	PoolID      string               `json:"poolId"`
	Label       *string              `json:"label,omitempty"`
	Description *string              `json:"description,omitempty"`
	URL         *string              `json:"url,omitempty"`
	State       *string              `json:"state,omitempty"`
	Meters      []UnstableQuotaMeter `json:"meters"`
	Meta        json.RawMessage      `json:"_meta,omitempty"`
}
type UnstableQuotaMeter struct {
	MeterID     string          `json:"meterId"`
	Label       *string         `json:"label,omitempty"`
	UsedPercent *json.Number    `json:"usedPercent,omitempty"`
	Used        *json.Number    `json:"used,omitempty"`
	Limit       *json.Number    `json:"limit,omitempty"`
	Remaining   *json.Number    `json:"remaining,omitempty"`
	Unit        *string         `json:"unit,omitempty"`
	Window      *string         `json:"window,omitempty"`
	ResetsAt    *string         `json:"resetsAt,omitempty"`
	Status      *string         `json:"status,omitempty"`
	Meta        json.RawMessage `json:"_meta,omitempty"`
}
type UnstableSessionOptionsParams struct {
	CWD                   string   `json:"cwd"`
	SessionID             string   `json:"sessionId,omitempty"`
	AdditionalDirectories []string `json:"additionalDirectories,omitempty"`
}
type UnstableForkParams struct {
	SessionID  string          `json:"sessionId"`
	CWD        string          `json:"cwd"`
	CursorID   string          `json:"cursorId,omitempty"`
	MCPServers []MCPServer     `json:"mcpServers,omitempty"`
	Meta       json.RawMessage `json:"_meta,omitempty"`
}
type UnstableCursorCapabilities struct {
	Fork   *Capability     `json:"fork,omitempty"`
	Rewind *Capability     `json:"rewind,omitempty"`
	Meta   json.RawMessage `json:"_meta,omitempty"`
}
type UnstableCursorAnchor struct {
	Type         string          `json:"type"`
	MessageID    string          `json:"messageId,omitempty"`
	ToolCallID   string          `json:"toolCallId,omitempty"`
	CompactionID string          `json:"compactionId,omitempty"`
	Position     string          `json:"position"`
	Raw          json.RawMessage `json:"-"`
}

func (a *UnstableCursorAnchor) UnmarshalJSON(b []byte) error {
	type plain UnstableCursorAnchor
	var p plain
	if json.Unmarshal(b, &p) != nil || p.Type == "" {
		return errors.New("invalid ACP cursor anchor")
	}
	switch p.Type {
	case "user_message", "agent_message", "agent_thought", "session_message":
		if p.MessageID == "" || p.Position != "before" && p.Position != "after" {
			return errors.New("invalid ACP cursor anchor")
		}
	case "tool_call":
		if p.ToolCallID == "" || p.Position != "before" && p.Position != "after" {
			return errors.New("invalid ACP cursor anchor")
		}
	case "compaction":
		if p.CompactionID == "" || p.Position != "before" && p.Position != "after" {
			return errors.New("invalid ACP cursor anchor")
		}
	}
	*a = UnstableCursorAnchor(p)
	a.Raw = bytes.Clone(b)
	return nil
}
func (a UnstableCursorAnchor) MarshalJSON() ([]byte, error) {
	if len(a.Raw) != 0 {
		return bytes.Clone(a.Raw), nil
	}
	type plain UnstableCursorAnchor
	return json.Marshal(plain(a))
}

type UnstableCursorUpdate struct {
	SessionUpdate string                            `json:"sessionUpdate"`
	CursorID      string                            `json:"cursorId"`
	Capabilities  Field[UnstableCursorCapabilities] `json:"capabilities,omitzero"`
	Anchor        Field[UnstableCursorAnchor]       `json:"anchor,omitzero"`
	Meta          Field[json.RawMessage]            `json:"_meta,omitzero"`
}
type UnstableCursor struct {
	CursorID     string
	Capabilities *UnstableCursorCapabilities
	Anchor       *UnstableCursorAnchor
	Meta         json.RawMessage
}
type UnstableRewindParams struct {
	SessionID string `json:"sessionId"`
	CursorID  string `json:"cursorId"`
}

// HistoryCoordinator 必须删除本地 entities／未上报 prompts，并返回被删除的 anchors。
// ApplyRewind 在有序通知中执行，不能同步等待同连接 RPC；错误使回退显式失败。
type HistoryCoordinator interface {
	ApplyRewind(context.Context, string, UnstableCursor) ([]UnstableCursorAnchor, error)
}

// UnstableClient 需由调用方显式装配，同连接状态不可跨连接复用。
type unstableRewindKey struct{ session, cursor string }

type UnstableClient struct {
	Client  *Client
	History HistoryCoordinator
	mu      sync.Mutex
	cursors map[string]map[string]UnstableCursor
	quota   *UnstableQuotaStatus
	rewinds map[unstableRewindKey]bool
}

func NewUnstableClient(c *Client, h HistoryCoordinator) *UnstableClient {
	u := &UnstableClient{Client: c, History: h, cursors: make(map[string]map[string]UnstableCursor), rewinds: make(map[unstableRewindKey]bool)}
	c.Unstable = u
	return u
}
func (u *UnstableClient) QuotaStatus(ctx context.Context) (UnstableQuotaStatus, error) {
	var r UnstableQuotaStatus
	if err := featureGate(u.Client.InitializeResult.AgentCapabilities.UnstableQuota != nil, "quota/status"); err != nil {
		return r, err
	}
	err := u.Client.Connection.Call(ctx, "quota/status", struct{}{}, &orderedResult{target: &r, apply: u.handleQuota})
	return r, err
}
func (u *UnstableClient) handleQuota(b json.RawMessage) error {
	if len(b) > 2<<20 {
		return errors.New("ACP quota exceeds size limit")
	}
	var r UnstableQuotaStatus
	if json.Unmarshal(b, &r) != nil || r.Pools == nil {
		return errors.New("invalid ACP quota snapshot")
	}
	for _, p := range r.Pools {
		if p.PoolID == "" || p.Meters == nil {
			return errors.New("invalid ACP quota pool")
		}
		for _, m := range p.Meters {
			if m.MeterID == "" {
				return errors.New("invalid ACP quota meter")
			}
		}
	}
	u.mu.Lock()
	u.quota = &r
	u.mu.Unlock()
	return nil
}
func (u *UnstableClient) QuotaSnapshot() *UnstableQuotaStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.quota == nil {
		return nil
	}
	b, _ := json.Marshal(u.quota)
	var r UnstableQuotaStatus
	_ = json.Unmarshal(b, &r)
	return &r
}
func (u *UnstableClient) SessionOptions(ctx context.Context, p UnstableSessionOptionsParams) (SessionLifecycleResult, error) {
	var r SessionLifecycleResult
	if err := featureGate(u.Client.InitializeResult.AgentCapabilities.SessionCapabilities.UnstableOptions != nil, "session/options"); err != nil {
		return r, err
	}
	if p.SessionID != "" && u.Client.Registry != nil {
		if _, err := u.Client.Registry.Snapshot(p.SessionID); err != nil {
			return r, err
		}
	}
	err := u.Client.Connection.Call(ctx, "session/options", p, &r)
	return r, err
}
func (u *UnstableClient) Fork(ctx context.Context, p UnstableForkParams) (r NewSessionResult, err error) {
	if err := u.Client.checkMutation(p.SessionID, "session/fork"); err != nil {
		return r, err
	}
	if err := featureGate(u.Client.InitializeResult.AgentCapabilities.SessionCapabilities.UnstableFork != nil, "session/fork"); err != nil {
		return r, err
	}
	if p.CursorID != "" {
		if _, err := u.checkCursor(p.SessionID, p.CursorID, "fork"); err != nil {
			return r, err
		}
	}
	if err := u.Client.validateMCPServers(p.MCPServers); err != nil {
		return r, err
	}
	if u.Client.Registry != nil {
		if err = u.Client.beginNewSession(); err != nil {
			return r, err
		}
		defer u.Client.clearNewSession()
	}
	target := any(&r)
	if u.Client.Registry != nil {
		target = &orderedResult{target: &r, apply: func(raw json.RawMessage) error {
			var received NewSessionResult
			if json.Unmarshal(raw, &received) != nil || !ValidSessionID(received.SessionID) || received.SessionID == p.SessionID {
				return errors.New("invalid ACP fork result")
			}
			return u.Client.finishNewSession(received, p.CWD, nil)
		}}
	}
	if err := u.Client.Connection.Call(ctx, "session/fork", p, target); err != nil {
		return r, err
	}
	if !ValidSessionID(r.SessionID) || r.SessionID == p.SessionID {
		return r, errors.New("ACP fork returned an invalid session")
	}
	return r, nil
}
func (u *UnstableClient) checkCursor(session, id, method string) (UnstableCursor, error) {
	s := u.Client.Capabilities.Session
	if s == nil || s.UnstableCursors == nil {
		return UnstableCursor{}, errors.New("ACP cursors are not enabled")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	c, ok := u.cursors[session][id]
	if !ok || c.Capabilities == nil {
		return c, errors.New("ACP cursor is not currently available")
	}
	if method == "rewind" && c.Capabilities.Rewind == nil || method == "fork" && c.Capabilities.Fork == nil {
		return c, errors.New("ACP cursor does not permit this operation")
	}
	return cloneCursor(c), nil
}
func (u *UnstableClient) Rewind(ctx context.Context, session, id string) error {
	if err := u.Client.checkMutation(session, "session/rewind"); err != nil {
		return err
	}
	if u.History == nil || u.Client.Capabilities.Session == nil || u.Client.Capabilities.Session.UnstableRewind == nil {
		return errors.New("ACP rewind requires a history coordinator")
	}
	if _, err := u.checkCursor(session, id, "rewind"); err != nil {
		return err
	}
	key := unstableRewindKey{session, id}
	u.mu.Lock()
	for k := range u.rewinds {
		if k.session == session {
			u.mu.Unlock()
			return errors.New("ACP rewind is already pending")
		}
	}
	u.rewinds[key] = false
	u.mu.Unlock()
	defer func() { u.mu.Lock(); delete(u.rewinds, key); u.mu.Unlock() }()
	if err := u.Client.Connection.Call(ctx, "session/rewind", UnstableRewindParams{session, id}, &struct{}{}); err != nil {
		return err
	}
	u.mu.Lock()
	applied := u.rewinds[key]
	u.mu.Unlock()
	if !applied {
		return errors.New("ACP rewind response preceded its update")
	}
	return nil
}
func (u *UnstableClient) handleUpdate(ctx context.Context, v SessionUpdate) (bool, error) {
	var h struct {
		Kind string `json:"sessionUpdate"`
	}
	if json.Unmarshal(v.Update, &h) != nil {
		return false, errors.New("invalid ACP update")
	}
	if h.Kind != "cursor_update" && h.Kind != "session_rewound" {
		return false, nil
	}
	if u.Client.Registry == nil {
		return true, errors.New("ACP cursors require a session registry")
	}
	replaying, err := u.Client.Registry.CheckUpdate(v.SessionID)
	if err != nil {
		return true, err
	}
	s := u.Client.Capabilities.Session
	if s == nil || s.UnstableCursors == nil {
		return true, errors.New("ACP cursors are not enabled")
	}
	if h.Kind == "cursor_update" {
		var p UnstableCursorUpdate
		if json.Unmarshal(v.Update, &p) != nil || !ValidSessionID(p.CursorID) {
			return true, errors.New("invalid ACP cursor update")
		}
		u.mu.Lock()
		defer u.mu.Unlock()
		m := u.cursors[v.SessionID]
		if m == nil {
			m = make(map[string]UnstableCursor)
		}
		c := m[p.CursorID]
		c.CursorID = p.CursorID
		if replaying {
			// 历史通知可重建游标描述，但不能恢复当前控制权。
			c.Capabilities = nil
		} else if p.Capabilities.Set {
			c.Capabilities = nil
			if !p.Capabilities.Null {
				cp := p.Capabilities.Value
				c.Capabilities = &cp
			}
		}
		if p.Anchor.Set {
			c.Anchor = nil
			if !p.Anchor.Null {
				a := p.Anchor.Value
				c.Anchor = &a
			}
		}
		if p.Meta.Set {
			c.Meta = nil
			if !p.Meta.Null {
				c.Meta = bytes.Clone(p.Meta.Value)
			}
		}
		if _, exists := m[p.CursorID]; !exists && len(m) >= 1024 {
			return true, errors.New("ACP cursor count exceeds limit")
		}
		copy := cloneCursor(c)
		candidate := make(map[string]UnstableCursor, len(m)+1)
		for k, x := range m {
			candidate[k] = x
		}
		candidate[p.CursorID] = copy
		total := 0
		all := make(map[string]map[string]UnstableCursor, len(u.cursors)+1)
		for session, entries := range u.cursors {
			all[session] = entries
			if session != v.SessionID {
				total += len(entries)
			}
		}
		all[v.SessionID] = candidate
		total += len(candidate)
		b, err := json.Marshal(all)
		if total > 1024 || err != nil || len(b) > 2<<20 {
			return true, errors.New("ACP cursor state exceeds size limit")
		}
		u.cursors[v.SessionID] = candidate
		return true, nil
	}
	if s.UnstableRewind == nil || u.History == nil {
		return true, errors.New("ACP rewind has no history coordinator")
	}
	if replaying {
		return true, errors.New("ACP replay cannot apply rewind")
	}
	var p struct {
		CursorID string `json:"cursorId"`
	}
	if json.Unmarshal(v.Update, &p) != nil || !ValidSessionID(p.CursorID) {
		return true, errors.New("invalid ACP rewind update")
	}
	key := unstableRewindKey{v.SessionID, p.CursorID}
	u.mu.Lock()
	applied, pending := u.rewinds[key]
	c, ok := u.cursors[v.SessionID][p.CursorID]
	c = cloneCursor(c)
	u.mu.Unlock()
	if !pending || applied {
		return true, errors.New("ACP rewind update has no pending request")
	}
	if !ok || c.Anchor == nil {
		return true, errors.New("ACP rewind names an unknown cursor")
	}
	if c.Capabilities == nil || c.Capabilities.Rewind == nil {
		return true, errors.New("ACP cursor does not permit rewind")
	}
	removed, err := u.History.ApplyRewind(ctx, v.SessionID, c)
	if err != nil {
		return true, errors.New("ACP local history rewind failed")
	}
	messageIDs := []string{}
	for _, a := range removed {
		if a.Type == "session_message" {
			messageIDs = append(messageIDs, a.MessageID)
		}
	}
	if len(messageIDs) != 0 {
		if err := u.Client.Registry.RemoveMessages(v.SessionID, messageIDs); err != nil {
			return true, err
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.cursors[v.SessionID], p.CursorID)
	for id, cur := range u.cursors[v.SessionID] {
		for _, a := range removed {
			if sameAnchorEntity(cur.Anchor, a) {
				delete(u.cursors[v.SessionID], id)
				break
			}
		}
	}
	if _, pending := u.rewinds[key]; pending {
		u.rewinds[key] = true
	}
	return true, nil
}
func sameAnchorEntity(a *UnstableCursorAnchor, b UnstableCursorAnchor) bool {
	if a == nil || a.Type != b.Type {
		return false
	}
	switch a.Type {
	case "user_message", "agent_message", "agent_thought", "session_message":
		return a.MessageID != "" && a.MessageID == b.MessageID
	case "tool_call":
		return a.ToolCallID != "" && a.ToolCallID == b.ToolCallID
	case "compaction":
		return a.CompactionID != "" && a.CompactionID == b.CompactionID
	}
	return false
}
func cloneCursor(c UnstableCursor) UnstableCursor {
	b, _ := json.Marshal(c)
	var r UnstableCursor
	_ = json.Unmarshal(b, &r)
	return r
}
func (u *UnstableClient) CursorSnapshot(session string) []UnstableCursor {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]UnstableCursor, 0, len(u.cursors[session]))
	for _, c := range u.cursors[session] {
		out = append(out, cloneCursor(c))
	}
	return out
}

// ResetSession 在 load／resume 前使所有当前游标失效，不能继承历史控制权。
func (u *UnstableClient) ResetSession(id string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.cursors, id)
	for k := range u.rewinds {
		if k.session == id {
			delete(u.rewinds, k)
		}
	}
}
func (u *UnstableClient) Disconnect() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.cursors = make(map[string]map[string]UnstableCursor)
	u.rewinds = make(map[unstableRewindKey]bool)
}
