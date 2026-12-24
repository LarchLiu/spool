package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"

	chatmodel "spool/internal/model"
)

// DSH 原生 Session Remote 日志保留不透明元数据，
// 使明确允许忽略的新事件仍然可读。
type dshEvent struct {
	Type            string          `json:"type"`
	Seq             int64           `json:"seq"`
	Time            int64           `json:"time"`
	Data            json.RawMessage `json:"data"`
	SurfaceOp       json.RawMessage `json:"surfaceOp,omitempty"`
	SourceEventSeqs json.RawMessage `json:"sourceEventSeqs,omitempty"`
	Ignorable       bool            `json:"ignorable,omitempty"`
}

type dshRecord struct {
	Type  string   `json:"type"`
	Event dshEvent `json:"event"`
}

// A partial projection always accompanies the usable history preceding the
// unsupported or malformed record. Callers must not label it complete.
var errDSHPartialHistory = errors.New("partial DeepSeek Harness history")
var errDSHPartialStream = errors.New("partial DeepSeek Harness assistant stream")

const dshMaxSafeInteger int64 = 1<<53 - 1

// 同一原生日志的可见正文发生变化时递增，使客户端丢弃旧视图。
const dshHistoryProjectionVersion = "4"

type dshMessage struct {
	ID         string            `json:"id"`
	Role       string            `json:"role"`
	Content    []json.RawMessage `json:"content"`
	ToolCallID string            `json:"toolCallId"`
	IsError    bool              `json:"isError"`
	Source     struct {
		Kind     string `json:"kind"`
		CallID   string `json:"callId"`
		RPCID    string `json:"rpcId"`
		Model    string `json:"model"`
		GoalID   string `json:"goalId"`
		Revision int64  `json:"revision"`
		Round    int64  `json:"round"`
	} `json:"source"`
}

type dshHistoryData struct {
	Turn      *int64          `json:"turn"`
	Step      int64           `json:"step"`
	Message   dshMessage      `json:"message"`
	CallID    string          `json:"callId"`
	Name      string          `json:"name"`
	Arguments *string         `json:"arguments"`
	Reason    json.RawMessage `json:"reason"`
}

type dshProjectionNode struct {
	seq     int64
	surface bool
	owner   string
	step    int64
	parts   []chatmodel.Part
}

type dshProjectionTurn struct {
	turn       chatmodel.Turn
	hadContent bool
}

func dshIdentity(sessionID, kind string, position int64) string {
	return "dsh:" + strconv.Itoa(len(sessionID)) + ":" + sessionID + ":" + kind + ":" + strconv.FormatInt(position, 10)
}

// projectDSHHistory folds the ordered, ascending native journal. Replacement
// endpoints are positions in the CURRENT surface, which need not be seq-sorted
// after an earlier replacement. System/developer nodes participate even though
// they have no reader-visible parts. Failed attempts do not become messages.
func projectDSHHistory(sessionID string, records []dshRecord) ([]chatmodel.Turn, []chatmodel.Part, error) {
	turns, parts, _, err := projectDSHHistoryState(sessionID, records)
	return turns, parts, err
}

func projectDSHHistoryState(sessionID string, records []dshRecord) ([]chatmodel.Turn, []chatmodel.Part, *chatmodel.DSHHistoryState, error) {
	state := &chatmodel.DSHHistoryState{SessionID: sessionID, Cursor: -1, ReplacedTurns: map[string]int64{}}
	var nodes []dshProjectionNode
	turns := make(map[string]*dshProjectionTurn)
	current := ""
	lastSeq := int64(-1)
	// Calls are correlated exclusively by native turn, step, and callId.
	callOwners := make(map[string]int64)
	callNames := make(map[string]string)
	var projectionErr error
	ensureTurn := func(owner string, seq, stamp int64) *dshProjectionTurn {
		if turn := turns[owner]; turn != nil {
			return turn
		}
		turn := &dshProjectionTurn{turn: chatmodel.Turn{
			ID: owner, NativeTurnID: owner, Backend: chatmodel.Backend("deepseek-harness"),
			NativeHistory: true, SourceOffset: seq, StartedAt: stamp, Status: chatmodel.StatusRunning,
		}}
		turns[owner] = turn
		return turn
	}
	for index, record := range records {
		event := record.Event
		fail := func(err error) {
			projectionErr = fmt.Errorf("%w: record %d, seq %d (%s): %v", errDSHPartialHistory, index, event.Seq, event.Type, err)
		}
		if record.Type != "event" || event.Type == "" || !dshSafeNumber(event.Seq) || event.Seq <= lastSeq || !dshSafeNumber(event.Time) || !json.Valid(event.Data) {
			fail(errors.New("invalid or out-of-order event envelope"))
			break
		}
		if lastSeq >= 0 && event.Seq != lastSeq+1 {
			fail(errors.New("gap in Session event sequence"))
			break
		}
		lastSeq = event.Seq
		surface := dshSurfaceType(event.Type)
		if !surface && !dshKnownLogType(event.Type) {
			if event.Ignorable {
				continue
			}
			fail(errors.New("unsupported required event"))
			break
		}
		start, end, err := dshSurfaceRange(event, nodes, surface)
		if err != nil {
			fail(err)
			break
		}
		var data dshHistoryData
		if event.Type == "user/message" {
			if err = json.Unmarshal(event.Data, &data.Message); err == nil {
				err = dshValidateMessage(data.Message, "user")
			}
		} else if surface || event.Type == "turn/start" || event.Type == "turn/end" || event.Type == "tool/call" {
			err = json.Unmarshal(event.Data, &data)
			if err == nil && surface {
				role := strings.TrimSuffix(event.Type, "/message")
				if event.Type == "tool/result" {
					role = "tool"
				}
				err = dshValidateMessage(data.Message, role)
			}
		}
		if err == nil && (event.Type == "assistant/message" || event.Type == "tool/call" || event.Type == "tool/result") && (data.Turn == nil || !dshSafeNumber(data.Step)) {
			err = errors.New("missing or invalid turn/step identity")
		}
		if err != nil {
			fail(err)
			break
		}
		owner := current
		if data.Turn != nil {
			if !dshSafeNumber(*data.Turn) {
				fail(errors.New("invalid turn number"))
				break
			}
			owner = dshIdentity(sessionID, "turn", *data.Turn)
		}
		if event.Type == "turn/start" || event.Type == "turn/end" {
			if data.Turn == nil {
				fail(errors.New("missing turn number"))
				break
			}
			if event.Type == "turn/start" {
				current = owner
				ensureTurn(owner, event.Seq, event.Time).turn.StartedAt = event.Time
			} else {
				status, detail, reasonErr := dshTurnEnd(data.Reason)
				if reasonErr != nil {
					fail(reasonErr)
					break
				}
				turn := ensureTurn(owner, event.Seq, event.Time)
				turn.turn.Status, turn.turn.Error, turn.turn.FinishedAt = status, detail, event.Time
				current = ""
			}
			nodes = append(nodes, dshProjectionNode{seq: event.Seq, owner: owner})
			continue
		}
		if !surface && event.Type != "tool/call" {
			continue
		}
		if start >= 0 && event.Type == "user/message" {
			// A compaction summary replaces older surface content; it must not
			// become the prompt of a currently running or future turn.
			owner = ""
			for _, previous := range nodes[start : end+1] {
				if previous.surface && turns[previous.owner] != nil {
					owner = previous.owner
					break
				}
			}
			if owner == "" {
				owner = dshIdentity(sessionID, "event", event.Seq)
			}
		}
		if owner == "" && event.Type == "user/message" {
			// A backwards history page may begin after turn/start. The next
			// identified event can attribute that user; text is never a key.
			owner = dshNextTurn(sessionID, records[index+1:])
		}
		if owner == "" {
			owner = dshIdentity(sessionID, "event", event.Seq)
		}
		node := dshProjectionNode{seq: event.Seq, surface: surface, owner: owner, step: data.Step}
		switch event.Type {
		case "user/message", "assistant/message":
			node.parts, err = dshMessageParts(sessionID, event, data.Message)
		case "tool/call":
			if data.CallID == "" || data.Name == "" || data.Arguments == nil {
				err = errors.New("invalid tool call identity or arguments")
			} else {
				node.parts = []chatmodel.Part{{ID: data.CallID, Role: "assistant", Kind: "tool_use", Name: data.Name, Text: *data.Arguments, Timestamp: event.Time, Native: &chatmodel.ToolNative{Status: chatmodel.ToolRunning}}}
			}
		case "tool/result":
			node.parts, err = dshToolResult(event, data.Message)
		}
		if err != nil {
			fail(err)
			break
		}
		if len(node.parts) > 0 {
			turn := ensureTurn(owner, event.Seq, event.Time)
			turn.hadContent = true
			for _, part := range node.parts {
				if part.Kind == "tool_use" {
					key := dshCallKey(owner, data.Step, part.ID)
					callNames[key] = part.Name
					if surface {
						callOwners[key] = event.Seq
					}
				}
			}
		}
		if start >= 0 {
			replacement := make([]dshProjectionNode, 0, len(nodes)-(end-start))
			replacement = append(replacement, nodes[:start]...)
			replacement = append(replacement, node)
			for _, previous := range nodes[start : end+1] {
				if previous.surface && len(previous.parts) > 0 {
					state.ReplacedTurns[previous.owner] = event.Seq
				}
				if !previous.surface {
					replacement = append(replacement, previous)
				}
			}
			nodes = append(replacement, nodes[end+1:]...)
		} else {
			nodes = append(nodes, node)
		}
	}
	projectedTurns, parts := dshFinishHistory(nodes, turns, callOwners, callNames)
	if projectionErr != nil {
		return projectedTurns, parts, nil, projectionErr
	}
	state.Cursor = lastSeq
	return projectedTurns, parts, state, nil
}

func dshSafeNumber(value int64) bool { return value >= 0 && value <= dshMaxSafeInteger }

func dshSurfaceType(kind string) bool {
	switch kind {
	case "user/message", "assistant/message", "system/message", "developer/message", "tool/result":
		return true
	}
	return false
}

func dshKnownLogType(kind string) bool {
	// Released 0.3.0-rc.3 log-only vocabulary. image/offload is intentionally
	// excluded: it has a separate model-message interpreter, not a log-only effect.
	switch kind {
	case "turn/start", "turn/end", "step/start", "step/end", "tool/call", "assistant/attempt",
		"request/header", "request/context", "session/end-seed", "session/title", "session/title-llm-request",
		"compaction/start", "compaction/end", "compaction/summary", "compaction/prune",
		"action-cards/decision", "agent-preset/selected", "agent/inbox/spliced", "approval/asked", "approval/decided", "approval/policy",
		"command/done", "command/run", "deliverables/presented", "feedback/message-delete", "feedback/message-put", "feedback/record",
		"goal/change", "hook/invoked", "hook/result", "job/registered", "job/settled", "llm/retry", "llm/retry-started",
		"model/selection", "permission/preset", "plan/mode", "sandbox/mode", "schedule/change", "session-log-deepseek/delivery-accepted",
		"subagent/catalog", "subagent/descriptor", "subagent/model-selection-policy", "team/member", "team/message/delivered", "team/message/queued",
		"team/mode", "team/task", "todo/write", "tool-workflow/agent-end", "tool-workflow/agent-start", "tool-workflow/run-end", "tool-workflow/run-start",
		"tool/ptc-dispatch", "tool/ptc-dispatch-start", "web/deepseek-search-llm-request", "working-directory/change", "workspace-root/change", "workspace/changes":
		return true
	}
	return false
}

func dshSurfaceRange(event dshEvent, nodes []dshProjectionNode, surface bool) (int, int, error) {
	if !surface {
		if len(event.SurfaceOp) != 0 || len(event.SourceEventSeqs) != 0 {
			return -1, -1, errors.New("log-only event carries surface metadata")
		}
		return -1, -1, nil
	}
	sources := make(map[int64]bool)
	if len(event.SourceEventSeqs) > 0 {
		var seqs []*int64
		if event.Type == "assistant/message" || json.Unmarshal(event.SourceEventSeqs, &seqs) != nil || len(seqs) == 0 {
			return -1, -1, errors.New("invalid sourceEventSeqs")
		}
		for _, seq := range seqs {
			if seq == nil || !dshSafeNumber(*seq) || *seq >= event.Seq || sources[*seq] {
				return -1, -1, errors.New("invalid source event reference")
			}
			sources[*seq] = true
		}
	}
	if bytes.Equal(bytes.TrimSpace(event.SurfaceOp), []byte(`"append"`)) {
		return -1, -1, nil
	}
	var op struct {
		Op       string `json:"op"`
		StartSeq *int64 `json:"startSeq"`
		EndSeq   *int64 `json:"endSeq"`
	}
	decoder := json.NewDecoder(bytes.NewReader(event.SurfaceOp))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&op) != nil || op.Op != "replace" || op.StartSeq == nil || op.EndSeq == nil || !dshSafeNumber(*op.StartSeq) || !dshSafeNumber(*op.EndSeq) || *op.StartSeq >= event.Seq || *op.EndSeq >= event.Seq {
		return -1, -1, errors.New("missing or unsupported surface operation")
	}
	start, end := -1, -1
	for index, node := range nodes {
		if !node.surface {
			continue
		}
		if node.seq == *op.StartSeq {
			start = index
		}
		if node.seq == *op.EndSeq {
			end = index
		}
	}
	if start < 0 || end < start {
		return -1, -1, errors.New("replacement endpoints are unavailable in the current surface")
	}
	for _, node := range nodes[start : end+1] {
		if node.surface && !sources[node.seq] {
			return -1, -1, fmt.Errorf("replacement omits shadowed source seq %d", node.seq)
		}
	}
	return start, end, nil
}

func dshValidateMessage(message dshMessage, role string) error {
	if message.ID == "" || message.Role != role || message.Content == nil {
		return fmt.Errorf("invalid %s message", role)
	}
	return nil
}

func dshNextTurn(sessionID string, records []dshRecord) string {
	for _, record := range records {
		switch record.Event.Type {
		case "turn/start":
			return ""
		case "assistant/message", "tool/call", "tool/result", "turn/end":
			var data dshHistoryData
			if json.Unmarshal(record.Event.Data, &data) == nil && data.Turn != nil && dshSafeNumber(*data.Turn) {
				return dshIdentity(sessionID, "turn", *data.Turn)
			}
		}
	}
	return ""
}

func dshPublicUserText(text string) string {
	text = stripDSHLibraryPrompt(text)
	// DSH source 已明确区分人类与原生上下文；不能抹去用户主动引用的 system-reminder。
	if strings.HasPrefix(text, "<app-context>\nSpool bundled business-wiki skill. ") {
		if end := completeUserTagEnd(text, userMarkdownLines(text), 0, "app-context"); end > 0 {
			return strings.TrimPrefix(text[end:], "\n")
		}
	}
	return text
}

func dshCallKey(owner string, step int64, callID string) string {
	return owner + ":" + strconv.FormatInt(step, 10) + ":" + callID
}

func dshMessageParts(sessionID string, event dshEvent, message dshMessage) ([]chatmodel.Part, error) {
	// DSH 的上下文、通知和压缩 checkpoint 也使用 user role。
	// 只有原生人类来源生成用户气泡，其余消息仍参与 surface 替换，不公开正文。
	if message.Role == "user" && message.Source.Kind != "user" {
		return nil, nil
	}
	var parts []chatmodel.Part
	for index, raw := range message.Content {
		part, err := dshBlockPart(raw)
		if err != nil {
			return nil, err
		}
		part.Role, part.Timestamp, part.Model = message.Role, event.Time, message.Source.Model
		if message.Role == "assistant" && part.Kind == "text" {
			part.TextOrigin = chatmodel.TextOriginModel
		}
		if part.Kind != "tool_use" {
			part.ID = dshIdentity(sessionID, "seq", event.Seq) + ":block:" + strconv.Itoa(index)
		}
		if message.Role == "user" {
			if part.Kind == "text" {
				part.Text = dshPublicUserText(part.Text)
			}
			part.InputID, part.NativeInputID, part.ClientMessageID = message.ID, message.ID, message.Source.RPCID
			// The application input identity travels durably in requestId. Native
			// message identity remains separate, including across later turns and
			// history reloads; identical text is never an attribution key.
			if id, ok := strings.CutPrefix(message.Source.RPCID, "spool-steer-"); ok {
				if parsed, err := uuid.Parse(id); err == nil && parsed.String() == id {
					part.InputID = id
				}
			}
		}
		if part.Text != "" || part.Kind == "tool_use" {
			parts = append(parts, part)
		}
	}
	return parts, nil
}

func dshBlockPart(raw json.RawMessage) (chatmodel.Part, error) {
	var block struct {
		Type       string                     `json:"type"`
		Text       *string                    `json:"text"`
		Thinking   *string                    `json:"thinking"`
		ID         string                     `json:"id"`
		Name       string                     `json:"name"`
		Arguments  *string                    `json:"arguments"`
		Attachment chatmodel.AttachmentNative `json:"attachment"`
	}
	if err := json.Unmarshal(raw, &block); err != nil {
		return chatmodel.Part{}, err
	}
	part := chatmodel.Part{Kind: block.Type}
	switch block.Type {
	case "text", "reasoning", "thinking":
		text := block.Text
		if text == nil && block.Type == "thinking" {
			text = block.Thinking
		}
		if text == nil {
			return part, errors.New("content block lacks text")
		}
		part.Text = *text
		if block.Type != "text" {
			part.Kind = "thinking"
		}
	case "tool-call":
		if block.ID == "" || block.Name == "" || block.Arguments == nil {
			return part, errors.New("invalid tool-call block")
		}
		part.ID, part.Kind, part.Name, part.Text = block.ID, "tool_use", block.Name, *block.Arguments
		part.Native = &chatmodel.ToolNative{Status: chatmodel.ToolRunning}
	case "image", "file":
		if block.Attachment.ID == "" {
			return part, errors.New("attachment block lacks durable identity")
		}
		// 既有原生附件超出代理读取能力时保留文本占位，不阻断历史或后续回合。
		if validateDSHNativeAttachment(block.Type, block.Attachment) == nil {
			// 原生引用只留在服务端；Workspace 按 chat 授权生成公开资源 URL。
			ref := block.Attachment
			part.NativeAttachment = &ref
			mediaType := ref.MediaType
			if block.Type == "file" {
				mediaType = "application/octet-stream"
			}
			part.Attachment = &chatmodel.Attachment{Name: ref.Name, MediaType: mediaType, Size: int(ref.Bytes)}
		}
		part.Name = block.Attachment.Name
		part.Text = "[" + block.Type + "]"
		if part.Name != "" {
			part.Text += " " + part.Name
		}
	default:
		return part, fmt.Errorf("unsupported content block %q", block.Type)
	}
	return part, nil
}

func dshToolResult(event dshEvent, message dshMessage) ([]chatmodel.Part, error) {
	id := message.ToolCallID
	if id == "" || message.Source.CallID != "" && message.Source.CallID != id {
		return nil, errors.New("missing or inconsistent tool result callId")
	}
	var body []string
	for _, raw := range message.Content {
		part, err := dshBlockPart(raw)
		if err != nil {
			return nil, err
		}
		if part.Kind == "tool_use" {
			return nil, errors.New("tool result contains a tool call")
		}
		body = append(body, part.Text)
	}
	status := chatmodel.ToolCompleted
	if message.IsError {
		status = chatmodel.ToolFailed
	}
	return []chatmodel.Part{{ID: id, Role: "tool", Kind: "tool_result", Text: strings.Join(body, "\n"), Timestamp: event.Time, Native: &chatmodel.ToolNative{Status: status}}}, nil
}

func dshTurnEnd(raw json.RawMessage) (chatmodel.SessionStatus, string, error) {
	var reason struct {
		Kind  string `json:"kind"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &reason); err != nil {
		return "", "", err
	}
	switch reason.Kind {
	case "completed":
		return chatmodel.StatusCompleted, "", nil
	case "aborted":
		return chatmodel.StatusStopped, "", nil
	case "interrupted", "forked":
		return chatmodel.StatusInterrupted, "", nil
	case "blocked", "max-tokens":
		return chatmodel.StatusFailed, reason.Kind, nil
	case "error":
		return chatmodel.StatusFailed, reason.Error.Message, nil
	default:
		return "", "", fmt.Errorf("unsupported turn end reason %q", reason.Kind)
	}
}

func dshFinishHistory(nodes []dshProjectionNode, states map[string]*dshProjectionTurn, callOwners map[string]int64, names map[string]string) ([]chatmodel.Turn, []chatmodel.Part) {
	active := make(map[int64]bool)
	for _, node := range nodes {
		if node.surface {
			active[node.seq] = true
		}
	}
	seenCalls := make(map[string]bool)
	var visibleOrder []string
	seenTurns := make(map[string]bool)
	for _, node := range nodes {
		state := states[node.owner]
		if state != nil && !state.hadContent && !seenTurns[node.owner] {
			seenTurns[node.owner] = true
			visibleOrder = append(visibleOrder, node.owner)
		}
		for _, part := range node.parts {
			key := dshCallKey(node.owner, node.step, part.ID)
			if part.Kind == "tool_use" {
				if seq, owned := callOwners[key]; owned && !active[seq] || seenCalls[key] {
					continue
				}
				seenCalls[key] = true
			}
			if part.Kind == "tool_result" {
				part.Name = names[key]
			}
			part.NativeTurnID = node.owner
			if !seenTurns[node.owner] {
				seenTurns[node.owner] = true
				visibleOrder = append(visibleOrder, node.owner)
			}
			if part.Role == "user" {
				if len(state.turn.Parts) == 0 {
					state.turn.NativePromptID = part.NativeInputID
				}
				if part.Kind == "text" {
					state.turn.Prompt += part.Text
				}
				if state.turn.InputEnd == len(state.turn.Parts) {
					state.turn.InputEnd++
				}
			} else if part.Role == "assistant" && part.Kind == "text" {
				state.turn.Reply += part.Text
			}
			if state.turn.Model == "" && part.Model != "" {
				state.turn.Model = part.Model
			}
			state.turn.Parts = append(state.turn.Parts, part)
		}
	}
	// Flatten by first visible owner so even a late native tool result remains
	// inside its turn's contiguous global range, as required by workspace.
	parts := []chatmodel.Part{}
	result := make([]chatmodel.Turn, 0, len(visibleOrder))
	for _, owner := range visibleOrder {
		turn := states[owner].turn
		turn.PartStart = len(parts)
		turn.InputEnd += turn.PartStart
		parts = append(parts, turn.Parts...)
		turn.PartEnd = len(parts)
		result = append(result, turn)
	}
	return result, parts
}

// dshStreamParts returns complete bodies, keyed by attempt + block index, not
// deltas. It accepts native compact records and raw StreamChunk objects from
// live chunk frames. First-seen order and authoritative first block-end match
// the native BlockAssembler. An unfinished stream is a valid live snapshot.
func dshStreamParts(attemptID string, chunks []json.RawMessage) ([]chatmodel.Part, error) {
	assembler := dshStreamProjection{attemptID: attemptID, blocks: make(map[int64]*dshStreamBlock)}
	var projectionErr error
	for index, raw := range chunks {
		if err := assembler.pushRecord(raw); err != nil {
			projectionErr = fmt.Errorf("%w: record %d: %v", errDSHPartialStream, index, err)
			break
		}
	}
	parts := assembler.parts()
	return parts, projectionErr
}

const (
	dshMaxStreamBytes   = 32 << 20
	dshMaxStreamRecords = 100000
	dshMaxStreamBlocks  = 4096
)

type dshStreamBlock struct {
	kind   string
	part   chatmodel.Part
	text   strings.Builder
	closed bool
}

type dshStreamProjection struct {
	attemptID string
	blocks    map[int64]*dshStreamBlock
	order     []int64
	finish    string
	bytes     int
	records   int
}

func (p *dshStreamProjection) pushRecord(raw json.RawMessage) error {
	if len(raw) > dshMaxStreamBytes-p.bytes || p.records >= dshMaxStreamRecords {
		return errors.New("DSH assistant stream limit exceeded")
	}
	p.bytes += len(raw)
	p.records++
	var record struct {
		Type  string          `json:"type"`
		Time0 *int64          `json:"time0"`
		Time  *int64          `json:"time"`
		Index *int64          `json:"index"`
		DT    []*int64        `json:"dt"`
		Texts []*string       `json:"texts"`
		Args  []*string       `json:"args"`
		ID    string          `json:"id"`
		Name  *string         `json:"name"`
		Chunk json.RawMessage `json:"chunk"`
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		return err
	}
	if record.Type == "chunk" {
		if record.Time == nil || *record.Time < -dshMaxSafeInteger || *record.Time > dshMaxSafeInteger || len(record.Chunk) == 0 {
			return errors.New("invalid timed stream chunk")
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || len(fields) != 3 {
			return errors.New("unsupported timed stream record fields")
		}
		return p.pushChunk(record.Chunk, *record.Time)
	}
	if record.Type != "text-chunks" && record.Type != "reasoning-chunks" && record.Type != "tool-call-chunks" {
		return p.pushChunk(raw, 0)
	}
	members := record.Texts
	if record.Type == "tool-call-chunks" {
		members = record.Args
		if record.ID == "" || record.Name != nil && *record.Name == "" {
			return errors.New("invalid compact tool call identity")
		}
	}
	if record.Time0 == nil || *record.Time0 < -dshMaxSafeInteger || *record.Time0 > dshMaxSafeInteger || record.Index == nil || !dshSafeNumber(*record.Index) || record.DT == nil || len(members) == 0 || len(record.DT) != len(members)-1 {
		return errors.New("invalid compact stream run")
	}
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(raw, &keys)
	wantKeys := 5
	if record.Type == "tool-call-chunks" {
		wantKeys = 6
		if _, present := keys["name"]; present {
			if record.Name == nil {
				return errors.New("invalid compact tool call name")
			}
			wantKeys++
		}
	}
	if len(keys) != wantKeys {
		return errors.New("unsupported compact stream record fields")
	}
	stamp := *record.Time0
	for _, gap := range record.DT {
		if gap == nil || *gap < -dshMaxSafeInteger || *gap > dshMaxSafeInteger || stamp+*gap < -dshMaxSafeInteger || stamp+*gap > dshMaxSafeInteger {
			return errors.New("invalid compact stream timestamp")
		}
		stamp += *gap
	}
	var joined strings.Builder
	for _, member := range members {
		if member == nil {
			return errors.New("compact stream fragments must be strings")
		}
		joined.WriteString(*member)
	}
	chunk := map[string]any{"index": *record.Index, "text": joined.String()}
	switch record.Type {
	case "text-chunks":
		chunk["type"] = "text-delta"
	case "reasoning-chunks":
		chunk["type"] = "reasoning-delta"
	case "tool-call-chunks":
		chunk["type"], chunk["id"], chunk["argumentsDelta"] = "tool-call-delta", record.ID, joined.String()
		if record.Name != nil {
			chunk["name"] = *record.Name
		}
	}
	encoded, _ := json.Marshal(chunk)
	return p.pushChunk(encoded, *record.Time0)
}

func (p *dshStreamProjection) pushChunk(raw json.RawMessage, stamp int64) error {
	var chunk struct {
		Type           string          `json:"type"`
		Index          *int64          `json:"index"`
		BlockType      string          `json:"blockType"`
		Text           *string         `json:"text"`
		ID             string          `json:"id"`
		Name           *string         `json:"name"`
		ArgumentsDelta *string         `json:"argumentsDelta"`
		Block          json.RawMessage `json:"block"`
		Reason         struct {
			Kind    string `json:"kind"`
			Failure struct {
				Message string `json:"message"`
			} `json:"failure"`
		} `json:"reason"`
	}
	if err := json.Unmarshal(raw, &chunk); err != nil {
		return err
	}
	switch chunk.Type {
	case "usage":
		return nil
	case "finish":
		switch chunk.Reason.Kind {
		case "stop", "tool-calls", "max-tokens", "error", "aborted":
			p.finish = chunk.Reason.Kind
			return nil
		default:
			return fmt.Errorf("unsupported stream finish %q", chunk.Reason.Kind)
		}
	case "block-start", "block-end", "text-delta", "reasoning-delta", "tool-call-delta":
		if chunk.Index == nil || !dshSafeNumber(*chunk.Index) {
			return errors.New("invalid stream block index")
		}
	default:
		return fmt.Errorf("unsupported stream chunk %q", chunk.Type)
	}
	kind := chunk.BlockType
	var authoritative chatmodel.Part
	switch chunk.Type {
	case "text-delta", "reasoning-delta":
		if chunk.Text == nil {
			return errors.New("stream delta lacks text")
		}
		kind = strings.TrimSuffix(chunk.Type, "-delta")
	case "tool-call-delta":
		if chunk.ID == "" || chunk.ArgumentsDelta == nil {
			return errors.New("invalid tool-call delta")
		}
		kind = "tool-call"
	case "block-end":
		var err error
		authoritative, err = dshBlockPart(chunk.Block)
		if err != nil {
			return err
		}
		kind = authoritative.Kind
		if kind == "thinking" {
			kind = "reasoning"
		} else if kind == "tool_use" {
			kind = "tool-call"
		}
	}
	if kind != "text" && kind != "reasoning" && kind != "tool-call" && kind != "image" && kind != "file" {
		return fmt.Errorf("unsupported stream block type %q", kind)
	}
	block := p.blocks[*chunk.Index]
	if block != nil && block.closed {
		return nil
	}
	if block != nil && block.kind != kind {
		return errors.New("stream block changed type")
	}
	if block == nil {
		if len(p.blocks) >= dshMaxStreamBlocks {
			return errors.New("DSH assistant stream block limit exceeded")
		}
		block = &dshStreamBlock{kind: kind, part: chatmodel.Part{Role: "assistant", Timestamp: stamp}}
		p.blocks[*chunk.Index] = block
		p.order = append(p.order, *chunk.Index)
	}
	switch chunk.Type {
	case "text-delta", "reasoning-delta":
		block.text.WriteString(*chunk.Text)
	case "tool-call-delta":
		if block.part.ID != "" && block.part.ID != chunk.ID {
			return errors.New("stream tool call changed identity")
		}
		block.part.ID = chunk.ID
		if chunk.Name != nil && *chunk.Name != "" {
			block.part.Name = *chunk.Name
		}
		block.text.WriteString(*chunk.ArgumentsDelta)
	case "block-end":
		authoritative.Role, authoritative.Timestamp = "assistant", block.part.Timestamp
		block.part, block.closed = authoritative, true
		block.text.Reset()
	}
	return nil
}

func (p *dshStreamProjection) parts() []chatmodel.Part {
	var parts []chatmodel.Part
	for _, index := range p.order {
		block := p.blocks[index]
		part := block.part
		if !block.closed {
			part.Text = block.text.String()
		}
		switch block.kind {
		case "text", "reasoning":
			if part.Text == "" {
				continue
			}
			part.Kind = "text"
			if block.kind == "reasoning" {
				part.Kind = "thinking"
			} else {
				part.TextOrigin = chatmodel.TextOriginModel
			}
			part.ID = dshIdentity(p.attemptID, "block", index)
		case "tool-call":
			if p.finish == "max-tokens" || p.finish == "aborted" || p.finish == "error" || part.ID == "" || part.Name == "" {
				continue
			}
			part.Kind = "tool_use"
			part.Native = &chatmodel.ToolNative{Status: chatmodel.ToolRunning}
		default:
			if !block.closed {
				continue
			}
			part.ID = dshIdentity(p.attemptID, "block", index)
		}
		part.Replace = true
		parts = append(parts, part)
	}
	return parts
}
