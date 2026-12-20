package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	chatmodel "spool/internal/model"
)

// ErrDSHRecovering 不等于没有活动回合，调用者不得据此重发或开始替代回合。
var ErrDSHRecovering = errors.New("DSH connection is recovering")

// All fields except deliveries are guarded by DSHRunner.mu. A Run owns every
// admitted delivery until its RPC finishes, independently of the HTTP caller.
type dshActiveRun struct {
	turn, session string
	client        *dshClient
	ctx           context.Context
	closed        bool
	sending       int
	deliveries    sync.WaitGroup
	inputs        map[string]*dshRunInput // requestId, never message text
	order         []string
	current       string
	queues        map[string][]dshMessage
	ended         map[string]chatmodel.SessionStatus
	ownedOrder    []string // first durable consumption, including surface-hidden turns
	unknownWrite  bool

	// Owned native /goal work tracking.
	goalMode         bool
	goalID           string
	goalBefore       *dshGoalView
	goalStartSeq     int64
	goalFirstTurn    string
	goalItems        map[string]bool
	goalTurns        map[string]bool
	goalUnknownWrite bool

	// Owned native /plan <message> work tracking.
	planMode         bool
	planName         string
	planStartSeq     int64
	planRootRequest  string
	planRootID       string
	planUnknownWrite bool
}

type dshRunInput struct {
	id, request, native, turn string
	claimTurn                 string
	state                     string // submitting, accepted, claimed, consumed, removed, rejected, unknown
	announced                 bool
	uncertain                 bool
}

func dshReadRunRecords(ctx context.Context, c *dshClient, id string) ([]dshRecord, error) {
	stream, err := c.open(ctx, "session/follow", dshArgs(map[string]any{"address": map[string]any{"kind": "session", "sessionId": id}, "maxMessages": 1000}))
	if err != nil {
		return nil, err
	}
	defer stream.close()
	var opening dshFollowFrame
	if err = stream.next(ctx, &opening); err != nil {
		return nil, err
	}
	if opening.Type != "snapshot" || opening.Header.ID != id {
		return nil, errors.New("DSH history source changed")
	}
	return dshHistoryRecords(ctx, c, id, opening)
}

func newDSHActiveRun(q AgentRequest, c *dshClient, ctx context.Context, session, request string) *dshActiveRun {
	return &dshActiveRun{turn: q.TurnID, session: session, client: c, ctx: ctx,
		inputs: map[string]*dshRunInput{request: {request: request, state: "submitting"}}, order: []string{request},
		queues: map[string][]dshMessage{"next-step": {}, "next-turn": {}}, ended: map[string]chatmodel.SessionStatus{}}
}

func newDSHGoalRun(q AgentRequest, c *dshClient, ctx context.Context, session string) *dshActiveRun {
	return &dshActiveRun{turn: q.TurnID, session: session, client: c, ctx: ctx,
		inputs:    map[string]*dshRunInput{},
		queues:    map[string][]dshMessage{"next-step": {}, "next-turn": {}},
		ended:     map[string]chatmodel.SessionStatus{},
		goalMode:  true,
		goalItems: map[string]bool{},
		goalTurns: map[string]bool{}}
}

func newDSHPlanRun(q AgentRequest, c *dshClient, ctx context.Context, session, request, planName string, startSeq int64) *dshActiveRun {
	return &dshActiveRun{turn: q.TurnID, session: session, client: c, ctx: ctx,
		inputs:          map[string]*dshRunInput{request: {request: request, state: "submitting"}},
		order:           []string{request},
		queues:          map[string][]dshMessage{"next-step": {}, "next-turn": {}},
		ended:           map[string]chatmodel.SessionStatus{},
		planMode:        true,
		planName:        planName,
		planStartSeq:    startSeq,
		planRootRequest: request}
}

func (run *dshActiveRun) inputForMessage(message dshMessage) *dshRunInput {
	if message.Source.Kind != "user" {
		return nil
	}
	if message.Source.RPCID != "" {
		return run.inputs[message.Source.RPCID]
	}
	if run.planMode && run.planRootID != "" && message.ID == run.planRootID {
		return run.inputs[run.planRootRequest]
	}
	return nil
}

// ActiveConfig 读取同一活动会话的原生有效配置，不使用可能过时的缓存，
// 不调用需要空闲的 Prepare/Configure，也不能跨重连 generation。
func (r *DSHRunner) ActiveConfig(ctx context.Context, chatID, turnID string) (*chatmodel.AgentState, error) {
	r.mu.Lock()
	chat := r.chats[chatID]
	if r.closed || chat == nil || chat.run == nil || chat.run.closed || chat.run.turn != turnID || chat.run.ctx.Err() != nil {
		r.mu.Unlock()
		return nil, ErrNoActiveTurn
	}
	run := chat.run
	client := run.client
	if chat.state.Status == "recovering" || client.ctx.Err() != nil {
		r.mu.Unlock()
		return nil, ErrDSHRecovering
	}
	state := cloneDSHState(chat.state)
	r.mu.Unlock()
	options, _, err := dshReadSessionOptions(ctx, client, run.session)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if chat.run != run || run.closed || run.ctx.Err() != nil || run.turn != turnID {
		return nil, ErrNoActiveTurn
	}
	if chat.state.Status == "recovering" || run.client != client || client.ctx.Err() != nil {
		return nil, ErrDSHRecovering
	}
	state.NativeSessionID, state.ConfigOptions, state.Connected = run.session, options, true
	return state, nil
}

// Steer only admits plain input to an existing ordinary Run. Commands and
// Skills must be resolved again at an idle boundary by the normal queue.
func (r *DSHRunner) Steer(ctx context.Context, q SteerRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if chatmodel.ParseSlashCommand(q.Prompt) != nil || strings.HasPrefix(strings.TrimSpace(q.Prompt), "/library:") {
		return ErrNoActiveTurn
	}
	limit := chatmodel.MaxMessageBytes
	if q.DSHWikiSnapshot {
		if q.BeforeSend == nil || len(q.Attachments) != 0 || len(q.Files) != 0 {
			return errors.New("invalid Wiki steering scope")
		}
		limit = MaxDSHWikiSteerBytes
	}
	if (strings.TrimSpace(q.Prompt) == "" && len(q.Attachments) == 0) || len(q.Prompt) > limit {
		return errors.New("invalid steering input")
	}
	// 首次准入在返回成功前完成；私有授权拒绝不得变成后台 unsteered。
	if q.BeforeSend != nil {
		if err := q.BeforeSend(ctx); err != nil {
			return err
		}
	}
	if q.ID == "" {
		q.ID = NewSteerID()
	}
	if parsed, err := uuid.Parse(q.ID); err != nil || parsed.String() != q.ID {
		return errors.New("invalid steering identity")
	}
	input := AgentRequest{Prompt: q.Prompt, Attachments: q.Attachments, Files: q.Files}
	uploads, err := readDSHAttachments(input)
	if err != nil {
		return err
	}
	r.mu.Lock()
	chat := r.chats[q.ChatID]
	var run *dshActiveRun
	if chat != nil {
		run = chat.run
	}
	if r.closed || run == nil || run.closed || run.ctx.Err() != nil || run.turn != q.TurnID {
		r.mu.Unlock()
		return ErrNoActiveTurn
	}
	request := "spool-steer-" + q.ID
	if _, exists := run.inputs[request]; exists {
		r.mu.Unlock()
		return ErrSteerPending
	}
	run.inputs[request] = &dshRunInput{id: q.ID, request: request, state: "submitting"}
	run.order = append(run.order, request)
	run.deliveries.Add(1)
	run.sending++
	client := run.client // 同次投递固定 generation，不能在上传后换连接重发。
	r.mu.Unlock()
	// 账本先登记，保证 Stop 等待自有投递结束。调用者等待全部真实投递前
	// 检查的回执；仅 RPC 已准备提交时才返回 pending，拒绝保留客户端草稿。
	admitted := make(chan error, 1)
	go func() {
		defer func() { r.mu.Lock(); run.sending--; r.mu.Unlock(); run.deliveries.Done() }()
		deliveryCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		prepareCtx, prepareCancel := context.WithCancel(deliveryCtx)
		stopPreparing := context.AfterFunc(ctx, prepareCancel)
		defer prepareCancel()
		defer stopPreparing()
		reject := func(err error) {
			// 尚未发送原生输入，可以删除私有登记；不能再发 unsteered 自动回队。
			r.mu.Lock()
			delete(run.inputs, request)
			run.order = slices.DeleteFunc(run.order, func(id string) bool { return id == request })
			r.mu.Unlock()
			admitted <- err
		}
		content, e := dshPromptContent(prepareCtx, client, run.session, q.Prompt, uploads)
		if e != nil {
			reject(e)
			return
		}
		if q.BeforeSend != nil {
			if e = q.BeforeSend(prepareCtx); e != nil {
				reject(e)
				return
			}
		}
		r.mu.Lock()
		unavailable := run.closed || run.ctx.Err() != nil || chat.state.Status == "recovering" || run.client != client
		r.mu.Unlock()
		if unavailable {
			reject(ErrNoActiveTurn)
			return
		}
		if e = ctx.Err(); e != nil {
			reject(e)
			return
		}
		stopPreparing()
		var receipt struct {
			Accepted bool `json:"accepted"`
		}
		admitted <- nil
		e = client.call(deliveryCtx, "session/prompt", dshArgs(map[string]any{"sessionId": run.session, "requestId": request, "mode": "steer", "content": content}), &receipt)
		r.mu.Lock()
		defer r.mu.Unlock()
		item := run.inputs[request]
		var remote *dshRemoteError
		var localErr dshLocalRequestError
		switch {
		case e == nil && receipt.Accepted:
			if item.state == "submitting" {
				item.state = "accepted"
			}
		case errors.As(e, &remote), errors.As(e, &localErr), e == nil:
			if item.state == "submitting" {
				item.state = "rejected"
			}
		default:
			// A failed HTTP read cannot retract admission still running in the
			// Host. Never replay or claim that an idle sample proved cleanup.
			item.uncertain = item.native == ""
			run.unknownWrite = run.unknownWrite || item.uncertain
			if item.state == "submitting" {
				item.state = "unknown"
			}
		}
	}()
	if err := <-admitted; err != nil {
		return err
	}
	return ErrSteerPending
}

// observe folds durable inbox identities, then binds consumption only on a
// user/message in its native turn. Claims and successful RPCs are not echoes.
func (run *dshActiveRun) observe(session string, event dshEvent) error {
	switch event.Type {
	case "turn/start", "turn/end":
		var data dshHistoryData
		if json.Unmarshal(event.Data, &data) != nil || data.Turn == nil {
			return errors.New("DSH turn identity is missing")
		}
		turn := dshIdentity(session, "turn", *data.Turn)
		if event.Type == "turn/start" {
			run.current = turn
		} else {
			status, _, err := dshTurnEnd(data.Reason)
			if err != nil {
				return err
			}
			run.ended[turn] = status
			run.current = ""
		}
	case "agent/inbox/spliced":
		var data struct {
			Target   string       `json:"target"`
			Start    int          `json:"start"`
			Removed  int          `json:"removedCount"`
			Inserted []dshMessage `json:"inserted"`
			Outcome  string       `json:"outcome"`
		}
		if json.Unmarshal(event.Data, &data) != nil {
			return errors.New("DSH inbox splice is invalid")
		}
		queue, ok := run.queues[data.Target]
		if !ok || data.Start < 0 || data.Removed < 0 || data.Start > len(queue) || data.Removed > len(queue)-data.Start {
			return errors.New("DSH inbox splice identity is incomplete")
		}
		for _, message := range queue[data.Start : data.Start+data.Removed] {
			item := run.inputForMessage(message)
			if item == nil || item.state == "consumed" {
				continue
			}
			reinserted := false
			for _, replacement := range data.Inserted {
				if replacement.ID == message.ID {
					reinserted = true
				}
			}
			if data.Outcome == "canceled" && !reinserted {
				item.state = "removed"
			} else if !reinserted {
				item.state = "claimed"
				item.claimTurn = run.current
			}
		}
		for _, message := range data.Inserted {
			if run.goalID != "" && message.Source.Kind == "goal" && message.Source.GoalID == run.goalID && validDSHID(message.ID) {
				run.goalItems[message.ID] = true
			}
			if item := run.inputForMessage(message); item != nil {
				if item.native != "" && item.native != message.ID {
					return errors.New("DSH input changed native identity")
				}
				item.native = message.ID
				item.uncertain = false
				if item.state != "consumed" {
					item.state = "accepted"
				}
			}
		}
		next := append([]dshMessage{}, queue[:data.Start]...)
		next = append(next, data.Inserted...)
		run.queues[data.Target] = append(next, queue[data.Start+data.Removed:]...)
	case "user/message":
		var message dshMessage
		if json.Unmarshal(event.Data, &message) != nil {
			return errors.New("DSH input echo is invalid")
		}
		var surface struct {
			Op string `json:"op"`
		}
		_ = json.Unmarshal(event.SurfaceOp, &surface)
		if surface.Op == "replace" {
			return nil
		}
		if run.goalID != "" && message.Source.Kind == "goal" && message.Source.GoalID == run.goalID && message.Source.Round > 0 && event.Seq > run.goalStartSeq {
			if run.current == "" || !validDSHID(message.ID) {
				return errors.New("DSH goal round consumption identity is incomplete")
			}
			run.goalTurns[run.current] = true
			if run.goalFirstTurn == "" {
				run.goalFirstTurn = run.current
			}
			known := false
			for _, turn := range run.ownedOrder {
				known = known || turn == run.current
			}
			if !known {
				run.ownedOrder = append(run.ownedOrder, run.current)
			}
			return nil
		}
		item := run.inputForMessage(message)
		if item == nil {
			return nil
		}
		if run.current == "" || !validDSHID(message.ID) || item.native != "" && item.native != message.ID {
			return errors.New("DSH consumption identity is incomplete")
		}
		if item.turn != "" && item.turn != run.current {
			return errors.New("DSH input consumed in multiple turns")
		}
		item.native, item.turn, item.state = message.ID, run.current, "consumed"
		item.uncertain = false
		known := false
		for _, turn := range run.ownedOrder {
			known = known || turn == run.current
		}
		if !known {
			run.ownedOrder = append(run.ownedOrder, run.current)
		}
	}
	run.unknownWrite = run.goalUnknownWrite || run.planUnknownWrite
	for _, item := range run.inputs {
		run.unknownWrite = run.unknownWrite || item.uncertain
	}
	return nil
}

func (run *dshActiveRun) settlements() []AgentEvent {
	return run.inputSettlements(false)
}

func (run *dshActiveRun) inputSettlements(all bool) []AgentEvent {
	var events []AgentEvent
	for _, request := range run.order {
		item := run.inputs[request]
		if item.id == "" || item.announced && !all {
			continue
		}
		event := AgentEvent{SteerID: item.id}
		switch item.state {
		case "consumed":
			event.Type = "steered"
			event.TurnID = item.turn
			event.Part = &chatmodel.Part{InputID: item.native, NativeInputID: item.native, NativeTurnID: item.turn, ClientMessageID: item.request}
		case "removed", "rejected":
			event.Type = "unsteered"
		default:
			continue
		}
		if !all {
			item.announced = true
		}
		events = append(events, event)
	}
	return events
}

func (run *dshActiveRun) ownedTurns() map[string]bool {
	owned := map[string]bool{}
	for turn := range run.goalTurns {
		owned[turn] = true
	}
	for _, item := range run.inputs {
		if item.state == "consumed" {
			owned[item.turn] = true
		}
	}
	return owned
}

// Keep native steering inputs in the final output suffix. The root input is
// already owned by the caller's live turn and must not be duplicated there.
func (run *dshActiveRun) outputParts(parts []chatmodel.Part) []chatmodel.Part {
	result := []chatmodel.Part{}
	for _, part := range parts {
		if part.Role == "user" {
			item := run.inputs[part.ClientMessageID]
			if item == nil || item.id == "" || item.state != "consumed" {
				continue
			}
		}
		result = append(result, part)
	}
	return result
}

func (run *dshActiveRun) ready() bool {
	if run.sending != 0 || run.unknownWrite {
		return false
	}
	for _, item := range run.inputs {
		switch item.state {
		case "consumed":
			if _, ok := run.ended[item.turn]; !ok {
				return false
			}
		case "removed", "rejected":
		default:
			return false
		}
	}
	if run.goalMode {
		for _, turn := range run.ownedOrder {
			if _, ok := run.ended[turn]; !ok {
				return false
			}
		}
		return true
	}
	return run.inputs[run.order[0]].state == "consumed"
}

// Root identity stays stable; outputs from every proven owned native turn are
// retained. An unrelated history tail never decides this operation's result.
func (run *dshActiveRun) result(turns []chatmodel.Turn) (AgentResult, error) {
	rootTurn := ""
	if run.goalMode {
		rootTurn = run.goalFirstTurn
		if rootTurn == "" && len(run.ownedOrder) > 0 {
			rootTurn = run.ownedOrder[0]
		}
	} else {
		rootTurn = run.inputs[run.order[0]].turn
	}
	result := AgentResult{TurnID: rootTurn, SessionID: run.session, Parts: []chatmodel.Part{}, PartsFinal: true}
	owned := run.ownedTurns()
	var terminal error
	for _, id := range run.ownedOrder {
		result.NativeTurnIDs = append(result.NativeTurnIDs, id)
		switch run.ended[id] {
		case chatmodel.StatusCompleted:
		case chatmodel.StatusStopped:
			terminal = errors.Join(terminal, fmt.Errorf("DSH native turn stopped: %w", context.Canceled))
		case chatmodel.StatusFailed:
			terminal = errors.Join(terminal, errors.New("DSH native turn failed"))
		default:
			terminal = errors.Join(terminal, errors.New("DSH native turn is incomplete"))
		}
	}
	for _, turn := range turns {
		if !owned[turn.NativeTurnID] {
			continue
		}
		result.Parts = append(result.Parts, run.outputParts(turn.Parts)...)
		result.Text += turn.Reply
		if turn.Model != "" {
			result.Model = turn.Model
		}
	}
	if len(owned) == 0 && !run.goalMode {
		return result, errors.New("DSH has no confirmed owned turn")
	}
	for _, input := range run.inputs {
		if input.id != "" && input.state == "consumed" {
			result.Steered++
		}
	}
	return result, terminal
}
