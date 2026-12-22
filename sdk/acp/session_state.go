package acp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

const (
	defaultMaxSessions = 256
	defaultMaxDepth    = 32
	defaultMaxPlans    = 256
	defaultMaxMessages = 4096
	defaultMaxBytes    = 8 << 20
)

type RegistryLimits struct {
	MaxSessions int
	MaxDepth    int
	MaxPlans    int
	MaxMessages int
	MaxBytes    int
}

type registryLimits struct {
	maxSessions int
	maxDepth    int
	maxPlans    int
	maxMessages int
	maxBytes    int
}

// SessionMessageSnapshot 是保留可空参与方字段的消息快照。
type SessionMessageSnapshot struct {
	MessageID          string          `json:"messageId"`
	SenderSessionID    *string         `json:"senderSessionId,omitempty"`
	RecipientSessionID *string         `json:"recipientSessionId,omitempty"`
	SenderMessageID    *string         `json:"senderMessageId,omitempty"`
	RecipientMessageID *string         `json:"recipientMessageId,omitempty"`
	Content            *[]ContentBlock `json:"content,omitempty"`
	Meta               json.RawMessage `json:"_meta,omitempty"`
}

type SessionSnapshot struct {
	SessionID             string                       `json:"sessionId"`
	ParentID              string                       `json:"parentId,omitempty"`
	CWD                   string                       `json:"cwd"`
	Revision              uint64                       `json:"revision"`
	Title                 *string                      `json:"title,omitempty"`
	Description           *string                      `json:"description,omitempty"`
	UpdatedAt             *string                      `json:"updatedAt,omitempty"`
	AdditionalDirectories []string                     `json:"additionalDirectories,omitempty"`
	Capabilities          *SubagentSessionCapabilities `json:"capabilities,omitempty"`
	State                 *StateUpdate                 `json:"state,omitempty"`
	Plans                 []Plan                       `json:"plans,omitempty"`
	LegacyPlan            []PlanEntry                  `json:"legacyPlan,omitempty"`
	Messages              []SessionMessageSnapshot     `json:"messages,omitempty"`
	ConfigOptions          []ConfigOption               `json:"configOptions,omitempty"`
	AvailableCommands      []AvailableCommand           `json:"availableCommands,omitempty"`
	AvailableCommandsKnown bool                         `json:"availableCommandsKnown,omitempty"`
	Usage                  *UsageUpdate                 `json:"usage,omitempty"`
	Meta                  json.RawMessage              `json:"_meta,omitempty"`
	Connected             bool                         `json:"connected"`
}

type registrySession struct {
	SessionSnapshot
	active   bool
	children map[string]struct{}
	plans    map[string]Plan
	messages map[string]SessionMessageSnapshot
}

type sessionReplay struct {
	messages map[string]struct{}
}

type SessionRegistry struct {
	mu       sync.RWMutex
	limits   registryLimits
	sessions map[string]*registrySession
	replay   map[string]*sessionReplay
}

func NewSessionRegistry(limits RegistryLimits) *SessionRegistry {
	return &SessionRegistry{
		limits: registryLimits{
			maxSessions: positiveOr(limits.MaxSessions, defaultMaxSessions),
			maxDepth:    positiveOr(limits.MaxDepth, defaultMaxDepth),
			maxPlans:    positiveOr(limits.MaxPlans, defaultMaxPlans),
			maxMessages: positiveOr(limits.MaxMessages, defaultMaxMessages),
			maxBytes:    positiveOr(limits.MaxBytes, defaultMaxBytes),
		},
		sessions: make(map[string]*registrySession),
		replay:   make(map[string]*sessionReplay),
	}
}

func positiveOr(value, fallback int) int {
	if value > 0 {
		return value
	}
	return fallback
}

func (r *SessionRegistry) RegisterRoot(id, cwd string, options []ConfigOption) error {
	if !ValidSessionID(id) {
		return errors.New("invalid ACP session id")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.sessions[id]; exists {
		return errors.New("ACP session is already registered")
	}
	candidate := cloneRegistrySessions(r.sessions)
	candidate[id] = newRegistrySession(id, "", cwd, options)
	if err := r.validate(candidate); err != nil {
		return err
	}
	r.sessions = candidate
	return nil
}

func newRegistrySession(id, parentID, cwd string, options []ConfigOption) *registrySession {
	return &registrySession{
		SessionSnapshot: SessionSnapshot{
			SessionID:     id,
			ParentID:      parentID,
			CWD:           cwd,
			ConfigOptions: cloneConfigOptions(options),
			Connected:     true,
		},
		active:   true,
		children: make(map[string]struct{}),
		plans:    make(map[string]Plan),
		messages: make(map[string]SessionMessageSnapshot),
	}
}

// Apply 接收一个 wire session update；subagent_update 的外层 session 是直接父会话。
func (r *SessionRegistry) Apply(update SessionUpdate) (SessionSnapshot, error) {
	if !ValidSessionID(update.SessionID) {
		return SessionSnapshot{}, errors.New("invalid ACP session id")
	}
	if len(update.Update) == 0 || len(update.Update) > r.limits.maxBytes {
		return SessionSnapshot{}, errors.New("ACP session update exceeds registry limit")
	}
	decoded, err := decodeRegistryUpdate(update.Update)
	if err != nil {
		return SessionSnapshot{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	parent, exists := r.sessions[update.SessionID]
	if !exists {
		return SessionSnapshot{}, errors.New("ACP session is unknown")
	}
	_, metadata := decoded.(*SessionInfoUpdate)
	_, unknown := decoded.(UnknownUpdate)
	if !parent.Connected {
		return SessionSnapshot{}, errors.New("ACP session is disconnected")
	}
	if err := r.checkUpdateLocked(update.SessionID, true); err != nil && !metadata && !unknown {
		return SessionSnapshot{}, err
	}
	if unknown {
		return cloneSnapshot(parent), nil
	}
	candidate := cloneRegistrySessions(r.sessions)
	replay := r.replay[update.SessionID]
	messageID := ""
	if replay != nil {
		switch message := decoded.(type) {
		case *SessionMessage:
			messageID = message.MessageID
		case *SessionMessageChunk:
			messageID = message.MessageID
		}
		if messageID != "" {
			if _, rebuilt := replay.messages[messageID]; !rebuilt {
				// 首次重放独立重建正文，未重放的消息与省略的 metadata 保留。
				message := candidate[update.SessionID].messages[messageID]
				message.Content = nil
				candidate[update.SessionID].messages[messageID] = message
			}
		}
	}
	targetID := update.SessionID
	if subagent, ok := decoded.(*SubagentUpdate); ok {
		if replay != nil {
			// 回放可重建描述与历史，但历史通知不得恢复子会话控制权。
			subagent.Capabilities = Cleared[SubagentSessionCapabilities]()
			subagent.State = Cleared[StateUpdate]()
		}
		targetID, err = applySubagentUpdate(candidate, update.SessionID, *subagent, r.limits)
	} else {
		err = applySessionUpdate(candidate, update.SessionID, decoded, update.Update)
	}
	if err == nil {
		err = validateToolSessionReferences(candidate, decoded, update.Update)
	}
	if err == nil {
		err = r.validate(candidate)
	}
	if err != nil {
		return SessionSnapshot{}, err
	}
	r.sessions = candidate
	if replay != nil {
		if messageID != "" {
			replay.messages[messageID] = struct{}{}
		}
		if targetID != update.SessionID && r.replay[targetID] == nil {
			r.markReplayLocked(targetID)
		}
	}
	return cloneSnapshot(candidate[targetID]), nil
}

func decodeRegistryUpdate(raw json.RawMessage) (any, error) {
	return DecodeUpdate(raw)
}

func applySubagentUpdate(sessions map[string]*registrySession, parentID string, update SubagentUpdate, limits registryLimits) (string, error) {
	if !ValidSessionID(update.SessionID) {
		return "", errors.New("invalid ACP child session id")
	}
	parent := sessions[parentID]
	if parent == nil || !parent.Connected {
		return "", errors.New("ACP subagent parent is unknown or disconnected")
	}
	if update.SessionID == parentID {
		return "", errors.New("ACP subagent cannot be its own parent")
	}
	child, exists := sessions[update.SessionID]
	if !exists {
		if len(sessions) >= limits.maxSessions {
			return "", errors.New("ACP session limit exceeded")
		}
		depth, err := sessionDepth(sessions, parentID)
		if err != nil {
			return "", err
		}
		if depth+1 > limits.maxDepth {
			return "", errors.New("ACP session depth limit exceeded")
		}
		cwd := ""
		if update.CWD.Set && !update.CWD.Null {
			cwd = update.CWD.Value
		}
		child = newRegistrySession(update.SessionID, parentID, cwd, nil)
		sessions[update.SessionID] = child
		parent.children[update.SessionID] = struct{}{}
	} else {
		if child.ParentID == "" {
			return "", errors.New("ACP root session cannot become a child")
		}
		if child.ParentID != parentID {
			return "", errors.New("ACP session cannot be reparented")
		}
	}
	if err := applySubagentFields(child, update); err != nil {
		return "", err
	}
	child.Revision++
	return child.SessionID, nil
}

func applySubagentFields(session *registrySession, update SubagentUpdate) error {
	if update.Title.Set {
		session.Title = stringField(update.Title)
	}
	if update.Description.Set {
		session.Description = stringField(update.Description)
	}
	if update.Capabilities.Set {
		if update.Capabilities.Null {
			session.Capabilities = nil
		} else {
			session.Capabilities = cloneCapabilities(&update.Capabilities.Value)
		}
	}
	if update.State.Set {
		if update.State.Null {
			session.State = nil
		} else {
			session.State = cloneState(&update.State.Value)
		}
	}
	if update.CWD.Set {
		if update.CWD.Null {
			session.CWD = ""
		} else {
			session.CWD = update.CWD.Value
		}
	}
	if update.AdditionalDirectories.Set {
		if update.AdditionalDirectories.Null {
			session.AdditionalDirectories = nil
		} else {
			session.AdditionalDirectories = cloneStrings(update.AdditionalDirectories.Value)
		}
	}
	if update.Meta.Set {
		if update.Meta.Null {
			session.Meta = nil
		} else {
			session.Meta = bytes.Clone(update.Meta.Value)
		}
	}
	return nil
}

func stringField(field Field[string]) *string {
	if field.Null {
		return nil
	}
	value := field.Value
	return &value
}

func applySessionUpdate(sessions map[string]*registrySession, id string, decoded any, raw json.RawMessage) error {
	session := sessions[id]
	if session == nil || !session.Connected {
		return errors.New("ACP session is unknown or disconnected")
	}
	switch update := decoded.(type) {
	case *MessageChunk:
		// 普通 agent/thought/user 文本流不是 session_message 历史，不建消息索引。
		return nil
	case *SessionMessageChunk:
		if err := appendSessionMessageChunk(session, update.MessageID, update.Content, raw); err != nil {
			return err
		}
	case *SessionMessage:
		if err := applySessionMessage(session, *update); err != nil {
			return err
		}
	case *SessionInfoUpdate:
		if update.Title.Set {
			session.Title = stringField(update.Title)
		}
		if update.UpdatedAt.Set {
			session.UpdatedAt = stringField(update.UpdatedAt)
		}
		if update.Meta.Set {
			if update.Meta.Null {
				session.Meta = nil
			} else {
				session.Meta = bytes.Clone(update.Meta.Value)
			}
		}
	case *PlanUpdate:
		session.plans[update.Plan.PlanID] = clonePlan(update.Plan)
	case *PlanRemoved:
		delete(session.plans, update.PlanID)
	case *LegacyPlanUpdate:
		session.LegacyPlan = clonePlanEntries(update.Entries)
	case *UsageUpdate:
		session.Usage = cloneUsage(update)
	case *ConfigOptionUpdate:
		session.ConfigOptions = cloneConfigOptions(update.ConfigOptions)
	case *AvailableCommandsUpdate:
		session.AvailableCommands = cloneAvailableCommands(update.AvailableCommands)
		session.AvailableCommandsKnown = true
	case *ToolCall:
		// 工具事件不授予控制权，也不投影到快照。
	default:
		return errors.New("unsupported ACP session update")
	}
	session.Revision++
	return nil
}

func applySessionMessage(session *registrySession, update SessionMessage) error {
	if update.MessageID == "" {
		return errors.New("ACP message id is empty")
	}
	message := session.messages[update.MessageID]
	message.MessageID = update.MessageID
	if update.SenderSessionID.Set {
		message.SenderSessionID = stringField(update.SenderSessionID)
	}
	if update.RecipientSessionID.Set {
		message.RecipientSessionID = stringField(update.RecipientSessionID)
	}
	if update.SenderMessageID.Set {
		message.SenderMessageID = stringField(update.SenderMessageID)
	}
	if update.RecipientMessageID.Set {
		message.RecipientMessageID = stringField(update.RecipientMessageID)
	}
	if update.Content.Set {
		if update.Content.Null {
			message.Content = nil
		} else {
			value := cloneContentBlocks(update.Content.Value)
			message.Content = &value
		}
	}
	if update.Meta.Set {
		if update.Meta.Null {
			message.Meta = nil
		} else {
			message.Meta = bytes.Clone(update.Meta.Value)
		}
	}
	session.messages[update.MessageID] = message
	return nil
}

func appendSessionMessageChunk(session *registrySession, messageID string, content ContentBlock, raw json.RawMessage) error {
	if messageID == "" {
		return errors.New("ACP message id is empty")
	}
	message := session.messages[messageID]
	message.MessageID = messageID
	if message.Content == nil {
		value := make([]ContentBlock, 0, 1)
		message.Content = &value
	}
	*message.Content = append(*message.Content, content)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err == nil {
		if meta, present := fields["_meta"]; present {
			message.Meta = bytes.Clone(meta)
		}
	}
	session.messages[messageID] = message
	return nil
}

func appendMessageContent(session *registrySession, messageID string, raw json.RawMessage) error {
	if messageID == "" {
		return errors.New("ACP message id is empty")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return errors.New("invalid ACP message chunk")
	}
	content, present := fields["content"]
	if !present {
		return errors.New("ACP message chunk has no content")
	}
	message := session.messages[messageID]
	message.MessageID = messageID
	var block ContentBlock
	if err := json.Unmarshal(content, &block); err != nil {
		return errors.New("invalid ACP message chunk content")
	}
	if message.Content == nil {
		value := make([]ContentBlock, 0, 1)
		message.Content = &value
	}
	*message.Content = append(*message.Content, block)
	if meta, present := fields["_meta"]; present {
		if bytes.Equal(bytes.TrimSpace(meta), []byte("null")) {
			message.Meta = nil
		} else {
			message.Meta = bytes.Clone(meta)
		}
	}
	session.messages[messageID] = message
	return nil
}

func validateToolSessionReferences(sessions map[string]*registrySession, decoded any, raw json.RawMessage) error {
	toolCall, ok := decoded.(*ToolCall)
	if !ok || toolCall.Content == nil {
		return nil
	}
	for _, content := range *toolCall.Content {
		if content.Type == "session" && sessions[content.SessionID] == nil {
			return errors.New("ACP tool references an unknown session")
		}
	}
	return nil
}

func (r *SessionRegistry) Snapshot(id string) (SessionSnapshot, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	session := r.sessions[id]
	if session == nil {
		return SessionSnapshot{}, errors.New("ACP session is unknown")
	}
	return cloneSnapshot(session), nil
}

// Subtree 深复制 root 优先、同父 children 按 ID 排序的连接私有树；不启动或恢复会话。
func (r *SessionRegistry) Subtree(id string) ([]SessionSnapshot, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	root := r.sessions[id]
	if root == nil || root.ParentID != "" {
		return nil, errors.New("ACP root session is unknown")
	}
	var snapshots []SessionSnapshot
	var visit func(string)
	visit = func(id string) {
		s := r.sessions[id]
		snapshots = append(snapshots, cloneSnapshot(s))
		ids := make([]string, 0, len(s.children))
		for child := range s.children {
			ids = append(ids, child)
		}
		sort.Strings(ids)
		for _, child := range ids {
			visit(child)
		}
	}
	visit(id)
	return snapshots, nil
}

// ResetSession 保留历史与拓扑，但清除子会话当前控制权；不推断成功或终态。
func (r *SessionRegistry) ResetSession(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sessions[id] == nil {
		return errors.New("ACP session is unknown")
	}
	candidate := cloneRegistrySessions(r.sessions)
	clearSelf := candidate[id].ParentID != ""
	clearDescendantControl(candidate, id, clearSelf)
	if err := r.validate(candidate); err != nil {
		return err
	}
	r.sessions = candidate
	r.markReplayLocked(id)
	return nil
}

// BeginReplay 清除当前子会话控制权；历史通知可重建描述与消息，不能恢复能力或状态。
func (r *SessionRegistry) BeginReplay(id string) error {
	return r.ResetSession(id)
}

// EndReplay 允许后续实时子会话更新重新声明当前控制权。
func (r *SessionRegistry) EndReplay(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	session := r.sessions[id]
	if session == nil || !session.Connected {
		return errors.New("ACP session is unknown or disconnected")
	}
	if session.ParentID != "" {
		if err := r.checkUpdateLocked(session.ParentID, false); err != nil {
			return err
		}
	}
	r.unmarkReplayLocked(id, true)
	return nil
}

// AbortReplay 结束失败或取消的重放；不重新激活已经关闭的 subtree。
func (r *SessionRegistry) AbortReplay(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sessions[id] == nil {
		return errors.New("ACP session is unknown")
	}
	r.unmarkReplayLocked(id, false)
	return nil
}

func (r *SessionRegistry) markReplayLocked(id string) {
	r.replay[id] = &sessionReplay{messages: make(map[string]struct{})}
	for childID := range r.sessions[id].children {
		r.markReplayLocked(childID)
	}
}

func (r *SessionRegistry) unmarkReplayLocked(id string, activate bool) {
	delete(r.replay, id)
	session := r.sessions[id]
	if activate && !session.active {
		session.active = true
		session.Revision++
	}
	for childID := range session.children {
		r.unmarkReplayLocked(childID, activate)
	}
}

func clearDescendantControl(sessions map[string]*registrySession, id string, clearSelf bool) {
	current := sessions[id]
	if current == nil {
		return
	}
	if clearSelf && (current.Capabilities != nil || current.State != nil) {
		current.Capabilities = nil
		current.State = nil
		current.Revision++
	}
	for childID := range current.children {
		child := sessions[childID]
		if child == nil {
			continue
		}
		if child.Capabilities != nil || child.State != nil {
			child.Capabilities = nil
			child.State = nil
			child.Revision++
		}
		clearDescendantControl(sessions, childID, false)
	}
}

func (r *SessionRegistry) RemoveMessages(id string, ids []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	session := r.sessions[id]
	if session == nil {
		return errors.New("ACP session is unknown")
	}
	candidate := cloneRegistrySessions(r.sessions)
	for _, messageID := range ids {
		delete(candidate[id].messages, messageID)
	}
	candidate[id].Revision++
	if err := r.validate(candidate); err != nil {
		return err
	}
	r.sessions = candidate
	if replay := r.replay[id]; replay != nil {
		for _, messageID := range ids {
			delete(replay.messages, messageID)
		}
	}
	return nil
}

func (r *SessionRegistry) Disconnect() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, session := range r.sessions {
		if session.Connected {
			session.Connected = false
			session.Revision++
		}
	}
}

// MarkClosed 撤销成功关闭或删除的 root 及 descendants 当前控制权，保留历史与拓扑。
// root load／resume 可通过 EndReplay 重新激活，但能力需由实时更新重新声明。
func (r *SessionRegistry) MarkClosed(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	session := r.sessions[id]
	if session == nil || session.ParentID != "" {
		return errors.New("ACP root session is unknown")
	}
	r.closeSubtreeLocked(id)
	return nil
}

func (r *SessionRegistry) closeSubtreeLocked(id string) {
	session := r.sessions[id]
	session.active = false
	session.Capabilities = nil
	session.State = nil
	session.Revision++
	delete(r.replay, id)
	for childID := range session.children {
		r.closeSubtreeLocked(childID)
	}
}

// CheckUpdate 原子检查会话及祖先连接／活动状态，并返回是否仅允许历史重放。
func (r *SessionRegistry) CheckUpdate(id string) (replaying bool, err error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.replay[id] != nil, r.checkUpdateLocked(id, true)
}

func (r *SessionRegistry) checkUpdateLocked(id string, allowReplay bool) error {
	if r.sessions[id] == nil {
		return errors.New("ACP session is unknown")
	}
	replaying := allowReplay && r.replay[id] != nil
	for id != "" {
		session := r.sessions[id]
		if session == nil || !session.Connected {
			return errors.New("ACP session is unknown or disconnected")
		}
		if !session.active && !replaying {
			return errors.New("ACP session or ancestor is inactive")
		}
		id = session.ParentID
	}
	return nil
}

func (r *SessionRegistry) CheckMutation(id, method string) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	session := r.sessions[id]
	if session == nil || !session.Connected {
		return errors.New("ACP session is unknown or disconnected")
	}
	if session.ParentID != "" {
		if err := r.checkUpdateLocked(id, false); err != nil {
			return err
		}
		if method == "session/cancel" && session.Capabilities != nil && session.Capabilities.Cancel != nil {
			return nil
		}
		return fmt.Errorf("ACP child session cannot perform mutation %q", method)
	}
	if !session.active {
		switch method {
		case "session/load", "session/resume", "session/delete", "session/set_title":
			return nil
		default:
			return fmt.Errorf("ACP inactive session cannot perform mutation %q", method)
		}
	}
	return nil
}

func (r *SessionRegistry) SetConfig(id string, options []ConfigOption) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	session := r.sessions[id]
	if session == nil || !session.Connected {
		return errors.New("ACP session is unknown or disconnected")
	}
	candidate := cloneRegistrySessions(r.sessions)
	candidate[id].ConfigOptions = cloneConfigOptions(options)
	candidate[id].Revision++
	if err := r.validate(candidate); err != nil {
		return err
	}
	r.sessions = candidate
	return nil
}

func (r *SessionRegistry) SetTitle(id, title string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	session := r.sessions[id]
	if session == nil || !session.Connected {
		return errors.New("ACP session is unknown or disconnected")
	}
	candidate := cloneRegistrySessions(r.sessions)
	value := title
	candidate[id].Title = &value
	candidate[id].Revision++
	if err := r.validate(candidate); err != nil {
		return err
	}
	r.sessions = candidate
	return nil
}

func (r *SessionRegistry) validate(sessions map[string]*registrySession) error {
	if len(sessions) > r.limits.maxSessions {
		return errors.New("ACP session limit exceeded")
	}
	plans, messages := 0, 0
	for id, session := range sessions {
		if !ValidSessionID(id) || session.SessionID != id {
			return errors.New("invalid ACP session graph key")
		}
		if session.ParentID != "" {
			parent := sessions[session.ParentID]
			if parent == nil {
				return errors.New("ACP session parent is unknown")
			}
			if _, linked := parent.children[id]; !linked {
				return errors.New("ACP session parent link is invalid")
			}
		}
		for childID := range session.children {
			child := sessions[childID]
			if child == nil || child.ParentID != id {
				return errors.New("ACP session child link is invalid")
			}
		}
		depth, err := sessionDepth(sessions, id)
		if err != nil || depth > r.limits.maxDepth {
			return errors.New("ACP session depth limit exceeded")
		}
		plans += len(session.plans)
		messages += len(session.messages)
	}
	if plans > r.limits.maxPlans {
		return errors.New("ACP plan limit exceeded")
	}
	if messages > r.limits.maxMessages {
		return errors.New("ACP message limit exceeded")
	}
	size, err := registryBytes(sessions)
	if err != nil {
		return err
	}
	if size > r.limits.maxBytes {
		return errors.New("ACP registry byte limit exceeded")
	}
	return nil
}

func sessionDepth(sessions map[string]*registrySession, id string) (int, error) {
	seen := make(map[string]struct{})
	depth := 0
	for id != "" {
		if _, exists := seen[id]; exists {
			return 0, errors.New("ACP session graph contains a cycle")
		}
		seen[id] = struct{}{}
		session := sessions[id]
		if session == nil {
			return 0, errors.New("ACP session graph has an unknown parent")
		}
		id = session.ParentID
		if id != "" {
			depth++
		}
	}
	return depth, nil
}

func registryBytes(sessions map[string]*registrySession) (int, error) {
	ids := make([]string, 0, len(sessions))
	for id := range sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	views := make([]SessionSnapshot, 0, len(ids))
	for _, id := range ids {
		views = append(views, cloneSnapshot(sessions[id]))
	}
	encoded, err := json.Marshal(views)
	if err != nil {
		return 0, errors.New("cannot size ACP registry state")
	}
	return len(encoded), nil
}

func cloneRegistrySessions(input map[string]*registrySession) map[string]*registrySession {
	output := make(map[string]*registrySession, len(input))
	for id, source := range input {
		clone := &registrySession{
			SessionSnapshot: cloneSnapshot(source),
			active:          source.active,
			children:        make(map[string]struct{}, len(source.children)),
			plans:           make(map[string]Plan, len(source.plans)),
			messages:        make(map[string]SessionMessageSnapshot, len(source.messages)),
		}
		for childID := range source.children {
			clone.children[childID] = struct{}{}
		}
		for planID, plan := range source.plans {
			clone.plans[planID] = clonePlan(plan)
		}
		for messageID, message := range source.messages {
			clone.messages[messageID] = cloneMessage(message)
		}
		output[id] = clone
	}
	return output
}

func cloneSnapshot(source *registrySession) SessionSnapshot {
	if source == nil {
		return SessionSnapshot{}
	}
	snapshot := source.SessionSnapshot
	snapshot.Title = cloneString(source.Title)
	snapshot.Description = cloneString(source.Description)
	snapshot.UpdatedAt = cloneString(source.UpdatedAt)
	snapshot.AdditionalDirectories = cloneStrings(source.AdditionalDirectories)
	snapshot.Capabilities = cloneCapabilities(source.Capabilities)
	snapshot.State = cloneState(source.State)
	snapshot.ConfigOptions = cloneConfigOptions(source.ConfigOptions)
	snapshot.AvailableCommands = cloneAvailableCommands(source.AvailableCommands)
	snapshot.LegacyPlan = clonePlanEntries(source.LegacyPlan)
	snapshot.Usage = cloneUsage(source.Usage)
	snapshot.Meta = bytes.Clone(source.Meta)
	planIDs := make([]string, 0, len(source.plans))
	for id := range source.plans {
		planIDs = append(planIDs, id)
	}
	sort.Strings(planIDs)
	snapshot.Plans = make([]Plan, 0, len(planIDs))
	for _, id := range planIDs {
		snapshot.Plans = append(snapshot.Plans, clonePlan(source.plans[id]))
	}
	messageIDs := make([]string, 0, len(source.messages))
	for id := range source.messages {
		messageIDs = append(messageIDs, id)
	}
	sort.Strings(messageIDs)
	snapshot.Messages = make([]SessionMessageSnapshot, 0, len(messageIDs))
	for _, id := range messageIDs {
		snapshot.Messages = append(snapshot.Messages, cloneMessage(source.messages[id]))
	}
	return snapshot
}

func cloneMessage(source SessionMessageSnapshot) SessionMessageSnapshot {
	clone := source
	clone.SenderSessionID = cloneString(source.SenderSessionID)
	clone.RecipientSessionID = cloneString(source.RecipientSessionID)
	clone.SenderMessageID = cloneString(source.SenderMessageID)
	clone.RecipientMessageID = cloneString(source.RecipientMessageID)
	if source.Content != nil {
		content := cloneContentBlocks(*source.Content)
		clone.Content = &content
	}
	clone.Meta = bytes.Clone(source.Meta)
	return clone
}

func cloneString(value *string) *string {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

func cloneStrings(value []string) []string {
	if value == nil {
		return nil
	}
	return append([]string(nil), value...)
}

func cloneContentBlocks(value []ContentBlock) []ContentBlock {
	if value == nil {
		return nil
	}
	clone := make([]ContentBlock, len(value))
	for i, block := range value {
		clone[i] = block
		if block.Size != nil {
			size := *block.Size
			clone[i].Size = &size
		}
		if block.Resource != nil {
			resource := *block.Resource
			clone[i].Resource = &resource
		}
		clone[i].Raw = bytes.Clone(block.Raw)
	}
	return clone
}

func cloneCapabilities(value *SubagentSessionCapabilities) *SubagentSessionCapabilities {
	if value == nil {
		return nil
	}
	clone := *value
	if value.Cancel != nil {
		cancel := *value.Cancel
		cancel.Meta = bytes.Clone(value.Cancel.Meta)
		clone.Cancel = &cancel
	}
	clone.Meta = bytes.Clone(value.Meta)
	return &clone
}

func cloneState(value *StateUpdate) *StateUpdate {
	if value == nil {
		return nil
	}
	clone := *value
	if value.StopReason != nil {
		reason := *value.StopReason
		clone.StopReason = &reason
	}
	clone.Raw = bytes.Clone(value.Raw)
	return &clone
}

func clonePlanEntries(value []PlanEntry) []PlanEntry {
	if value == nil {
		return nil
	}
	clone := make([]PlanEntry, len(value))
	for i, entry := range value {
		clone[i] = entry
		clone[i].Meta = bytes.Clone(entry.Meta)
	}
	return clone
}

func clonePlan(value Plan) Plan {
	clone := value
	clone.Entries = clonePlanEntries(value.Entries)
	clone.Path = cloneString(value.Path)
	clone.Meta = bytes.Clone(value.Meta)
	return clone
}

func cloneConfigOptions(value []ConfigOption) []ConfigOption {
	if value == nil {
		return nil
	}
	clone := make([]ConfigOption, len(value))
	for i, option := range value {
		clone[i] = option
		clone[i].Meta = bytes.Clone(option.Meta)
		clone[i].CurrentValue.Raw = bytes.Clone(option.CurrentValue.Raw)
		if option.Options != nil {
			selectOptions := &SelectOptions{}
			if option.Options.Values != nil {
				selectOptions.Values = make([]SelectOption, len(option.Options.Values))
			}
			if option.Options.Groups != nil {
				selectOptions.Groups = make([]SelectGroup, len(option.Options.Groups))
			}
			for j, item := range option.Options.Values {
				selectOptions.Values[j] = item
				selectOptions.Values[j].Meta = bytes.Clone(item.Meta)
			}
			for j, group := range option.Options.Groups {
				selectOptions.Groups[j] = group
				selectOptions.Groups[j].Meta = bytes.Clone(group.Meta)
				selectOptions.Groups[j].Options = make([]SelectOption, len(group.Options))
				for k, item := range group.Options {
					selectOptions.Groups[j].Options[k] = item
					selectOptions.Groups[j].Options[k].Meta = bytes.Clone(item.Meta)
				}
			}
			clone[i].Options = selectOptions
		}
	}
	return clone
}

func cloneUsage(value *UsageUpdate) *UsageUpdate {
	if value == nil {
		return nil
	}
	clone := *value
	clone.Meta = bytes.Clone(value.Meta)
	if value.Cost != nil {
		cost := *value.Cost
		cost.Meta = bytes.Clone(value.Cost.Meta)
		clone.Cost = &cost
	}
	return &clone
}

func cloneAvailableCommands(value []AvailableCommand) []AvailableCommand {
	if value == nil {
		return nil
	}
	clone := make([]AvailableCommand, len(value))
	for i, command := range value {
		clone[i] = command
		clone[i].Meta = bytes.Clone(command.Meta)
		if command.Input != nil {
			input := *command.Input
			input.Meta = bytes.Clone(command.Input.Meta)
			clone[i].Input = &input
		}
	}
	return clone
}
