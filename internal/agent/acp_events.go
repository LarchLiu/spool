package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"

	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

const acpTurnOutputLimit = 8 << 20

type acpTurn struct {
	ctx          context.Context
	cancel       context.CancelFunc
	pending      sync.WaitGroup
	mu           sync.Mutex
	request      AgentRequest
	emit         func(AgentEvent) error
	seed         string
	result       AgentResult
	tools        map[string]acp.ToolCall
	outputBytes  int
	textStream   *acpTextStream
	textSequence uint64
	protected    []string
	err          error
}

func newACPTurn(ctx context.Context, cancel context.CancelFunc, request AgentRequest, emit func(AgentEvent) error, p *acpProcess) *acpTurn {
	t := &acpTurn{ctx: ctx, cancel: cancel, request: request, emit: emit,
		seed: newUUID(), tools: make(map[string]acp.ToolCall), protected: protectedACPValues(p.profile, requestMCP(request))}
	p.mu.Lock()
	t.result.SessionID = p.session.SessionID
	t.result.ACPState = p.state.sanitize(t.protected)
	t.readConfig(p.session.ConfigOptions)
	p.mu.Unlock()
	return t
}

func decodeACP(body json.RawMessage, result any) error {
	if err := json.Unmarshal(body, result); err != nil {
		return errors.New("invalid ACP parameters")
	}
	return nil
}

func (t *acpTurn) id(kind, native string) string {
	digest := sha256.Sum256([]byte(t.seed + "\x00" + kind + "\x00" + native))
	return "acp-" + hex.EncodeToString(digest[:16])
}

func (t *acpTurn) clean(text string) string {
	for _, value := range t.protected {
		text = strings.ReplaceAll(text, value, "[redacted]")
	}
	return text
}

func (t *acpTurn) snapshot() AgentResult {
	t.mu.Lock()
	defer t.mu.Unlock()
	result := t.result
	result.Parts, result.Activities = slices.Clone(result.Parts), slices.Clone(result.Activities)
	result.ACPState = cloneACPState(result.ACPState)
	// 再检查合并后的字段，覆盖被多个 chunk 拆开的已知凭据。
	result.Text = t.clean(result.Text)
	for i := range result.Parts {
		result.Parts[i].Text = t.clean(result.Parts[i].Text)
	}
	return result
}

func (t *acpTurn) failure() error { t.mu.Lock(); defer t.mu.Unlock(); return t.err }
func (t *acpTurn) setFailure(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err == nil {
		t.err = err
	}
}

func (t *acpTurn) readConfig(options []json.RawMessage) {
	// configOptions 是完整快照，缺失类别不能继承上一模型的配置。
	t.result.Model, t.result.ReasoningEffort = "", ""
	for _, raw := range options {
		var option struct {
			ID           string `json:"id"`
			Category     string `json:"category"`
			CurrentValue string `json:"currentValue"`
		}
		if json.Unmarshal(raw, &option) != nil {
			continue
		}
		switch acpConfigCategory(t.request.Backend, option.ID, option.Category) {
		case "model":
			t.result.Model = t.clean(option.CurrentValue)
		case "thought_level":
			t.result.ReasoningEffort = t.clean(option.CurrentValue)
		}
	}
}

func (t *acpTurn) publishConfig() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.emit(AgentEvent{Type: "model", Model: t.result.Model, ReasoningEffort: t.result.ReasoningEffort})
}

func (t *acpTurn) updateACPState(state *ACPStateSnapshot, size int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.accountOutput(size); err != nil {
		return err
	}
	// metadata 不构成正文边界，保留跨 chunk 凭据的未决前缀。
	t.result.ACPState = state.sanitize(t.protected)
	return t.emit(AgentEvent{Type: "acp_state", SessionID: t.result.SessionID, ACPState: cloneACPState(t.result.ACPState)})
}

// observer 模式的 metadata 不构成正文边界，保留同一 message 的脱敏 pending。
func (t *acpTurn) observeACPState(state *ACPStateSnapshot) error {
	t.mu.Lock()
	t.result.ACPState = state.sanitize(t.protected)
	event := AgentEvent{Type: "acp_state", SessionID: t.result.SessionID, ACPState: cloneACPState(t.result.ACPState)}
	t.mu.Unlock()
	return t.emit(event)
}

func (t *acpTurn) publishACPState() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.result.ACPState == nil {
		return nil
	}
	return t.emit(AgentEvent{Type: "acp_state", SessionID: t.result.SessionID, ACPState: cloneACPState(t.result.ACPState)})
}

func (t *acpTurn) accountOutput(size int) error {
	if size < 0 || size > acpTurnOutputLimit-t.outputBytes {
		return errors.New("ACP turn output exceeds size limit")
	}
	t.outputBytes += size
	return nil
}

func (t *acpTurn) update(body json.RawMessage) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.accountOutput(len(body)); err != nil {
		return err
	}
	var kind struct {
		Kind string `json:"sessionUpdate"`
	}
	if err := decodeACP(body, &kind); err != nil {
		return err
	}
	if kind.Kind != "agent_message_chunk" && kind.Kind != "agent_thought_chunk" && kind.Kind != "config_option_update" && kind.Kind != "available_commands_update" {
		if err := t.flushText(); err != nil {
			return err
		}
	}
	switch kind.Kind {
	case "agent_message_chunk", "agent_thought_chunk":
		var chunk acp.MessageChunk
		if err := decodeACP(body, &chunk); err != nil {
			return err
		}
		if chunk.Content.Type != "text" {
			return errors.New("ACP non-text output is not implemented")
		}
		partKind := "text"
		if kind.Kind == "agent_thought_chunk" {
			partKind = "thinking"
		}
		return t.streamText(partKind, chunk.MessageID, chunk.Content.Text)
	case "tool_call", "tool_call_update":
		var call acp.ToolCall
		if err := decodeACP(body, &call); err != nil {
			return err
		}
		if kind.Kind == "tool_call" && call.Title == nil {
			return errors.New("ACP tool call has no title")
		}
		if kind.Kind == "tool_call_update" {
			if _, ok := t.tools[call.ToolCallID]; !ok {
				return errors.New("ACP tool update has no preceding call")
			}
		}
		return t.mergeTool(call)
	case "config_option_update":
		var update struct {
			Options []json.RawMessage `json:"configOptions"`
		}
		if err := decodeACP(body, &update); err != nil {
			return err
		}
		t.readConfig(update.Options)
		return t.emit(AgentEvent{Type: "model", Model: t.result.Model, ReasoningEffort: t.result.ReasoningEffort})
	case "":
		return errors.New("ACP update has no kind")
	default:
		return nil // 未声明的扩展不执行，也不把其内容误归为普通回答。
	}
}

func acpRawProvided(raw json.RawMessage) bool { return len(raw) != 0 && string(raw) != "null" }

func (t *acpTurn) mergedTool(update acp.ToolCall) (acp.ToolCall, error) {
	return mergeACPTool(t.tools, update)
}

func (t *acpTurn) mergeTool(update acp.ToolCall) error {
	call, err := t.mergedTool(update)
	if err != nil {
		return err
	}
	if t.ctx.Err() != nil && (call.Status == nil || *call.Status == "pending" || *call.Status == "in_progress") {
		failed := "failed"
		call.Status = &failed
	}
	parts, err := projectACPTool(call, t.id("tool", call.ToolCallID), t.result.Model, t.protected)
	if err != nil {
		return err
	}
	t.tools[call.ToolCallID] = call
	var events []AgentEvent
	for _, part := range parts {
		event, err := t.storeToolPart(part)
		if err != nil {
			return err
		}
		events = append(events, event)
	}
	// Cancellation may reject publication but must not prevent the final snapshot.
	var emitErr error
	for _, event := range events {
		if err := t.emit(event); err != nil && emitErr == nil {
			emitErr = err
		}
	}
	return emitErr
}

func (t *acpTurn) storeToolPart(part chatmodel.Part) (AgentEvent, error) {
	return storeACPToolPart(&t.result.Parts, part)
}

func (t *acpTurn) finish() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.flushText(); err != nil && t.err == nil {
		t.err = err
	}
	failed := "failed"
	for id, call := range t.tools {
		if call.Status != nil && (*call.Status == "completed" || *call.Status == "failed") {
			continue
		}
		if err := t.mergeTool(acp.ToolCall{ToolCallID: id, Status: &failed}); err != nil && t.err == nil {
			t.err = err
		}
	}
	t.result.PartsFinal = true
}
