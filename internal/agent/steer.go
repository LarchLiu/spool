package agent

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

// ErrNoActiveTurn reports that the provider has no running turn that can take
// a steering message. The message was not delivered and may start a new turn.
var ErrNoActiveTurn = errors.New("no active turn to steer")

// ErrSteerPending means the request was written, but its provider has not
// answered yet. The runner still owns the request and will report consumption
// or rejection through the running turn. Callers must keep the message.
var ErrSteerPending = errors.New("steering acknowledgement pending")

// SteerRequest adds a user message to the turn a chat is already running.
type SteerRequest struct {
	// ID names the message in the steered event sent once the model is about
	// to see it. It must be a UUID; one is made when it is empty.
	ID          string
	ChatID      string
	TurnID      string // expected application turn, checked at provider delivery
	Prompt      string
	Attachments []chatmodel.AgentAttachment
	Files       []chatmodel.AgentAttachment
	// BeforeSend 由宿主在真实投递前重验私有作用域，不由公共请求提供。
	BeforeSend func(context.Context) error `json:"-"`
	// DSHWikiSnapshot 仅由宿主的已授权 Wiki 操作设置，使用单独的有界载荷预算。
	DSHWikiSnapshot bool `json:"-"`
}

// 包含 64 KiB 快照和最多 16000 个 UTF-16 单元的问题，留出 JSON 转义空间。
const MaxDSHWikiSteerBytes = 256 << 10

// A steering message the provider accepted but has not yet shown the model.
type pendingSteer struct{ id, text string }

// A turn/steer request Codex has yet to answer.
type steerWaiter struct {
	reply    chan map[string]any
	steer    pendingSteer
	detached bool
}

// NewSteerID returns an identifier fit for SteerRequest.ID.
func NewSteerID() string { return newUUID() }

// Steer hands a message to the provider's own mid-turn input: Codex
// turn/steer, or a Claude Code user message with priority "next". Accepting
// it is not yet showing it to the model; the turn reports that as a steered
// event.
func (r *CLIRunner) Steer(ctx context.Context, request SteerRequest) error {
	if err := ctx.Err(); err != nil {
		return contextError(ctx)
	}
	if chatmodel.ParseSlashCommand(request.Prompt) != nil {
		return fmt.Errorf("Wait for the running response before using agent commands")
	}
	if (strings.TrimSpace(request.Prompt) == "" && len(request.Attachments) == 0) || len(request.Prompt) > chatmodel.MaxMessageBytes {
		return fmt.Errorf("message must be nonempty and at most 128 KB")
	}
	if request.ID == "" {
		request.ID = newUUID()
	}
	r.mu.Lock()
	chat := r.chats[request.ChatID]
	var process *agentProcess
	var backend chatmodel.Backend
	if chat != nil && chat.busy && chat.ctx.Err() == nil && !chat.notesOnly {
		process, backend = chat.process, chat.backend
	}
	r.mu.Unlock()
	if process == nil {
		return ErrNoActiveTurn
	}
	input := AgentRequest{TurnID: request.TurnID, Prompt: request.Prompt, Attachments: request.Attachments, Files: request.Files}
	if backend == chatmodel.BackendClaude {
		if err := process.steerClaude(request.ID, input); err != nil {
			return err
		}
		// A successful pipe write does not mean Claude accepted the message.
		// The turn reader settles it on the CLI lifecycle or input echo.
		return ErrSteerPending
	}
	return process.steerCodex(ctx, request.ID, input)
}

func codexUserInput(request AgentRequest) []any {
	input := []any{map[string]any{"type": "text", "text": agentTextInput(request), "text_elements": []any{}}}
	for _, file := range request.Attachments {
		if file.Image() {
			input = append(input, map[string]any{"type": "localImage", "path": file.Path})
		}
	}
	return input
}

func claudeUserContent(request AgentRequest) (any, error) {
	if len(request.Attachments) == 0 {
		return agentTextInput(request), nil
	}
	parts := []any{map[string]any{"type": "text", "text": agentTextInput(request)}}
	for _, file := range request.Attachments {
		if !file.Image() {
			continue
		}
		data, err := os.ReadFile(file.Path)
		if err != nil {
			return nil, err
		}
		parts = append(parts, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": file.MediaType, "data": base64.StdEncoding.EncodeToString(data)}})
	}
	return parts, nil
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// beginSteering opens the window in which the running turn takes messages.
func (p *agentProcess) beginSteering(appTurnID, nativeTurnID string) {
	p.steerMu.Lock()
	p.steerActive, p.steerAppTurn, p.steerTurn, p.steerThread = true, appTurnID, nativeTurnID, p.sessionID
	p.steerPending, p.steerRejected = nil, nil
	p.steerMu.Unlock()
}

func (p *agentProcess) endSteering() {
	p.steerMu.Lock()
	p.steerActive, p.steerAppTurn, p.steerTurn, p.steerPending = false, "", "", nil
	for id, waiter := range p.steerWaiters {
		select {
		case waiter.reply <- map[string]any{"error": map[string]any{"message": ErrNoActiveTurn.Error()}}:
		default:
		}
		delete(p.steerWaiters, id)
	}
	p.steerMu.Unlock()
}

func (p *agentProcess) steerCodex(ctx context.Context, steerID string, request AgentRequest) error {
	p.steerMu.Lock()
	if !p.steerActive || p.steerTurn == "" || p.steerAppTurn != request.TurnID {
		p.steerMu.Unlock()
		return ErrNoActiveTurn
	}
	p.steerSeq++
	id := fmt.Sprintf("spool-steer-%d", p.steerSeq)
	waiter := steerWaiter{reply: make(chan map[string]any, 1), steer: pendingSteer{id: steerID, text: agentTextInput(request)}}
	if p.steerWaiters == nil {
		p.steerWaiters = make(map[string]steerWaiter)
	}
	p.steerWaiters[id] = waiter
	params := map[string]any{"threadId": p.steerThread, "expectedTurnId": p.steerTurn, "clientUserMessageId": steerID, "input": codexUserInput(request)}
	p.steerMu.Unlock()
	forget := func() {
		p.steerMu.Lock()
		delete(p.steerWaiters, id)
		p.steerMu.Unlock()
	}
	if err := p.write(map[string]any{"id": id, "method": "turn/steer", "params": params}); err != nil {
		forget()
		return err
	}
	// Once written, HTTP cancellation or a slow acknowledgement cannot undo
	// delivery. Leave correlation with the turn's reader, which still handles
	// a late success or rejection. Resolve an already-arrived reply under the
	// same lock so a timeout cannot overtake a definitive answer.
	detach := func() (map[string]any, error) {
		p.steerMu.Lock()
		defer p.steerMu.Unlock()
		if current, waiting := p.steerWaiters[id]; waiting {
			current.detached = true
			p.steerWaiters[id] = current
			return nil, ErrSteerPending
		}
		return <-waiter.reply, nil
	}
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	var value map[string]any
	select {
	case value = <-waiter.reply:
	case <-ctx.Done():
		var err error
		if value, err = detach(); err != nil {
			return err
		}
	case <-p.done:
		forget()
		return ErrNoActiveTurn
	case <-timer.C:
		var err error
		if value, err = detach(); err != nil {
			return err
		}
	}
	rpcError, failed := value["error"].(map[string]any)
	if !failed {
		return nil
	}
	message := stringValue(rpcError["message"])
	if strings.Contains(message, "no active turn") {
		return ErrNoActiveTurn
	}
	return fmt.Errorf("Codex turn/steer: %s", chatmodel.Clip(message, maxStderrBytes))
}

// steerResponse routes a turn/steer reply to its caller. The turn's own
// reader calls it, so a reply is never mistaken for a turn event, and a
// message is known as accepted before the item that carries it arrives.
func (p *agentProcess) steerResponse(value map[string]any) bool {
	id, ok := value["id"].(string)
	if !ok || value["method"] != nil || !strings.HasPrefix(id, "spool-steer-") {
		return false
	}
	p.steerMu.Lock()
	if waiter, waiting := p.steerWaiters[id]; waiting {
		_, failed := value["error"].(map[string]any)
		if !failed && p.steerActive {
			p.steerPending = append(p.steerPending, waiter.steer)
		}
		if failed && waiter.detached {
			p.steerRejected = append(p.steerRejected, waiter.steer.id)
		}
		waiter.reply <- value
		delete(p.steerWaiters, id)
	}
	p.steerMu.Unlock()
	return true
}

// Rejections whose HTTP caller has already returned belong to the turn's
// event stream, including responses read while an approval is open.
func (p *agentProcess) rejectedSteers() []string {
	p.steerMu.Lock()
	defer p.steerMu.Unlock()
	ids := p.steerRejected
	p.steerRejected = nil
	return ids
}

// codexSteerTaken matches a user message item to the inputs it carries, in
// provider order. Only an individual item can alias one steering input.
func (p *agentProcess) codexSteerTaken(item map[string]any) (taken []string, nativeID string) {
	client := stringValue(item["clientId"])
	var texts []string
	content, _ := item["content"].([]any)
	for _, value := range content {
		if block, _ := value.(map[string]any); block["type"] == "text" {
			texts = append(texts, stringValue(block["text"]))
		}
	}
	p.steerMu.Lock()
	defer p.steerMu.Unlock()
	take := func(match func(pendingSteer) bool) {
		if i := slices.IndexFunc(p.steerPending, match); i >= 0 {
			taken = append(taken, p.steerPending[i].id)
			p.steerPending = slices.Delete(p.steerPending, i, i+1)
		}
	}
	if client != "" {
		// A named input belongs only to that request, even if another pending
		// message has identical text. Text is a fallback for unnamed items.
		take(func(pending pendingSteer) bool { return pending.id == client })
	} else {
		for _, text := range texts {
			take(func(pending pendingSteer) bool { return pending.text == text })
		}
	}
	// Several text blocks can carry other input even if only one block matched.
	if len(taken) == 1 && len(texts) <= 1 {
		nativeID = stringValue(item["id"])
	}
	return taken, nativeID
}

func (p *agentProcess) steerClaude(steerID string, request AgentRequest) error {
	content, err := claudeUserContent(request)
	if err != nil {
		return err
	}
	// Writing under the lock orders this message against the turn's decision,
	// on its result, that nothing more is coming.
	p.steerMu.Lock()
	defer p.steerMu.Unlock()
	if !p.steerActive || p.steerAppTurn != request.TurnID {
		return ErrNoActiveTurn
	}
	if err := p.write(map[string]any{"type": "user", "session_id": p.steerThread, "uuid": steerID, "priority": "next",
		"message": map[string]any{"role": "user", "content": content}, "parent_tool_use_id": nil}); err != nil {
		return err
	}
	p.steerPending = append(p.steerPending, pendingSteer{id: steerID})
	return nil
}

// claudeSteerLifecycle 根据 CLI 确认移除等待中的插话。
func (p *agentProcess) claudeSteerLifecycle(value map[string]any) (id string, started bool) {
	command, state := stringValue(value["command_uuid"]), stringValue(value["state"])
	switch state {
	case "started", "completed", "cancelled", "discarded", "refused", "rejected":
		id := p.takeClaudeSteer(command)
		return id, id != "" && (state == "started" || state == "completed")
	default:
		return "", false
	}
}

func (p *agentProcess) takeClaudeSteer(command string) string {
	p.steerMu.Lock()
	defer p.steerMu.Unlock()
	for i, pending := range p.steerPending {
		if pending.id == command {
			p.steerPending = append(p.steerPending[:i], p.steerPending[i+1:]...)
			return command
		}
	}
	return ""
}

// closeClaudeSteering 仅在没有未确认插话时原子关闭输入窗口。
func (p *agentProcess) closeClaudeSteering() bool {
	p.steerMu.Lock()
	defer p.steerMu.Unlock()
	if len(p.steerPending) > 0 {
		return false
	}
	p.steerActive = false
	return true
}
