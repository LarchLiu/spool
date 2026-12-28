package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

// NativeTurn contains identity, display metadata and file boundaries, never transcript text.
type NativeTurn struct {
	Backend         chatmodel.Backend
	ID              string
	IDs             []string
	PromptID        string
	ParentID        string
	PromptIndex     int
	TurnIndex       int
	Ranges          []NativeRange
	Start           int64
	End             int64
	StartedAt       int64
	Model           string
	CarryNotes      bool
	FinishedAt      int64
	Status          chatmodel.SessionStatus
	ReasoningEffort string
	Error           string
	hasUserInput    bool
}

// HasUserInput preserves textless attachment turns without exposing display
// metadata in the public transcript or persisting it alongside native files.
func (t NativeTurn) HasUserInput() bool { return t.hasUserInput }

type NativeRange struct{ Start, End int64 }

type NativeSessionIndex struct {
	Turns     []NativeTurn
	Title     string
	Directory string
	state     *nativeIndexState
}

// 续接状态保留 EOF 展示收尾之前的解析上下文；Claude 父链或 prompt 链可将
// 追加记录归入任意旧回合。返回后不再修改，追加解析先克隆它。
type nativeIndexState struct {
	backend                   chatmodel.Backend
	start, position           int64
	terminated                bool
	metadata                  nativeSessionMetadata
	turns                     []NativeTurn
	carryNotes                bool
	model, effort             string
	lastStamp                 int64
	codexExplicit, nestedTurn bool
	roots                     map[string]string
	byPrompt, byUUID          map[string]int
	current                   int
}

func cloneNativeTurns(turns []NativeTurn) []NativeTurn {
	out := slices.Clone(turns)
	for i := range out {
		out[i].IDs = slices.Clone(out[i].IDs)
		out[i].Ranges = slices.Clone(out[i].Ranges)
	}
	return out
}

// RetainedBytes 近似计算索引和续接状态的保留成本，包含两份回合、切片容量
// 及父链映射。共享字符串可能重复计入；预算估算不依赖精确分配跟踪。
func (index NativeSessionIndex) RetainedBytes() int {
	bytes := 64 + nativeTurnsBytes(index.Turns) + len(index.Title) + len(index.Directory)
	if state := index.state; state != nil {
		bytes += 256 + nativeTurnsBytes(state.turns) + len(state.metadata.title.text) + len(state.metadata.directory) + len(state.model) + len(state.effort)
		bytes += 3 * 256 // 包含映射头、桶及小映射的固定开销。
		for key, value := range state.roots {
			bytes += 80 + len(key) + len(value)
		}
		for _, owners := range []map[string]int{state.byPrompt, state.byUUID} {
			for key := range owners {
				bytes += 64 + len(key)
			}
		}
	}
	return bytes
}

func nativeTurnsBytes(turns []NativeTurn) int {
	bytes := cap(turns) * 320
	for _, turn := range turns {
		bytes += len(turn.Backend) + len(turn.ID) + len(turn.PromptID) + len(turn.ParentID) + len(turn.Model) + len(turn.Status) + len(turn.ReasoningEffort) + len(turn.Error)
		bytes += cap(turn.IDs)*16 + cap(turn.Ranges)*16
		for _, id := range turn.IDs {
			bytes += len(id)
		}
	}
	return bytes
}

// CanAppend 判断索引是否保留了 end 对应的续接状态。
func (index NativeSessionIndex) CanAppend(backend chatmodel.Backend, end int64) bool {
	return index.state != nil && index.state.backend == backend && index.state.position == end && index.state.terminated
}

// AppendSessionIndex 在调用者验证记录前缀未变后续接索引；input 恰好从该前缀
// 末尾开始，不是文件开头。旧续接状态与已发布回合均保持不变。
func AppendSessionIndex(backend chatmodel.Backend, previous NativeSessionIndex, input io.Reader) (NativeSessionIndex, error) {
	if previous.state == nil || previous.state.backend != backend || !previous.state.terminated {
		return NativeSessionIndex{}, fmt.Errorf("native history index cannot be resumed")
	}
	state := *previous.state
	state.turns = cloneNativeTurns(state.turns)
	state.roots = maps.Clone(state.roots)
	state.byPrompt, state.byUUID = maps.Clone(state.byPrompt), maps.Clone(state.byUUID)
	return state.read(input)
}

func (state *nativeIndexState) read(input io.Reader) (NativeSessionIndex, error) {
	var err error
	if state.backend == chatmodel.BackendClaude {
		err = indexClaudeTurns(input, state)
	} else {
		err = indexCodexTurns(input, state)
	}
	if err != nil {
		return NativeSessionIndex{}, err
	}
	turns := cloneNativeTurns(state.turns)
	if state.backend == chatmodel.BackendCodex && len(turns) > 0 {
		last := &turns[len(turns)-1]
		last.End = state.position
		if !state.codexExplicit && last.FinishedAt == 0 {
			last.FinishedAt, last.Status = state.lastStamp, chatmodel.StatusCompleted
		}
	} else if len(turns) == 0 && state.position > state.start {
		turns = append(turns, NativeTurn{Backend: state.backend, Start: state.start, End: state.position, CarryNotes: state.carryNotes, Status: chatmodel.StatusCompleted})
	}
	return NativeSessionIndex{Turns: turns, Title: state.metadata.title.text, Directory: state.metadata.directory, state: state}, nil
}

type nativeSessionMetadata struct {
	title     nativeSessionTitle
	directory string
}

func (m *nativeSessionMetadata) collect(backend chatmodel.Backend, record map[string]any) {
	if m == nil {
		return
	}
	m.title.collect(backend, record)
	directory := ""
	if backend == chatmodel.BackendCodex {
		if record["type"] == "session_meta" || record["type"] == "turn_context" {
			payload, _ := record["payload"].(map[string]any)
			directory = stringValue(payload["cwd"])
		}
	} else if record["type"] == "user" || record["type"] == "assistant" || record["type"] == "system" {
		directory = stringValue(record["cwd"])
	}
	if filepath.IsAbs(directory) && !strings.ContainsAny(directory, "\x00\r\n") {
		m.directory = filepath.Clean(directory)
	}
}

// IndexSessionTo collects titles in the existing turn-indexing pass, without
// scanning large transcripts a second time just for metadata.
func IndexSessionTo(backend chatmodel.Backend, path string, offset, end int64) (NativeSessionIndex, error) {
	file, err := openResolvedTranscript(backend, path)
	if err != nil {
		return NativeSessionIndex{}, err
	}
	defer file.Close()
	return file.index(context.Background(), offset, end)
}

func (t *SessionTranscript) index(ctx context.Context, offset, end int64) (NativeSessionIndex, error) {
	var index NativeSessionIndex
	err := t.withIndexInput(ctx, offset, end, func(reader io.Reader, carry bool) error {
		var err error
		index, err = indexTranscript(t.backend, reader, offset, carry)
		return err
	})
	return index, err
}

// IndexSessionTurns scans metadata independently of transcript display limits.
// Offsets allow callers to read the newest turns first without replaying older text.
func IndexSessionTurns(backend chatmodel.Backend, path string, offset int64) ([]NativeTurn, error) {
	return IndexSessionTurnsTo(backend, path, offset, 0)
}

// A nonzero end indexes a fixed file snapshot, even if the source keeps growing.
func IndexSessionTurnsTo(backend chatmodel.Backend, path string, offset, end int64) ([]NativeTurn, error) {
	index, err := IndexSessionTo(backend, path, offset, end)
	return index.Turns, err
}

func (t *SessionTranscript) withIndexInput(ctx context.Context, offset, end int64, use func(io.Reader, bool) error) error {
	if !t.backend.Native() || offset < 0 || (end > 0 && end < offset) {
		return fmt.Errorf("invalid native history request")
	}
	if !t.compressed {
		file := transcriptContextReaderAt{ctx, t.file}
		carry := t.backend == chatmodel.BackendCodex && offset > 0 && codexCarryAt(io.NewSectionReader(file, 0, offset))
		return use(io.NewSectionReader(file, offset, max(0, infoEnd(end, t.info.Size())-offset)), carry)
	}
	return t.WithDecodedRecords(ctx, func(input io.Reader) error {
		prefix := &io.LimitedReader{R: input, N: offset}
		carry := offset > 0 && codexCarryAt(prefix)
		if _, err := io.Copy(io.Discard, prefix); err != nil {
			return err
		}
		if end > 0 {
			input = io.LimitReader(input, end-offset)
		}
		return use(input, carry)
	})
}

func infoEnd(end, size int64) int64 {
	if end > 0 {
		return min(end, size)
	}
	return size
}

// IndexSessionReader indexes an already-open snapshot of decoded records.
func IndexSessionReader(backend chatmodel.Backend, reader io.Reader) (NativeSessionIndex, error) {
	return indexTranscript(backend, reader, 0, false)
}

func indexTranscript(backend chatmodel.Backend, input io.Reader, offset int64, carry bool) (NativeSessionIndex, error) {
	state := &nativeIndexState{backend: backend, start: offset, position: offset, terminated: true, carryNotes: carry, current: -1,
		roots: map[string]string{}, byPrompt: map[string]int{}, byUUID: map[string]int{}}
	return state.read(input)
}

func indexCodexTurns(input io.Reader, state *nativeIndexState) error {
	backend := chatmodel.BackendCodex
	turns, position, metadata := state.turns, state.position, &state.metadata
	model, effort, carryNotes := state.model, state.effort, state.carryNotes
	lastStamp, codexExplicit, nestedTurn, roots := state.lastStamp, state.codexExplicit, state.nestedTurn, state.roots
	reader := bufio.NewReader(input)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			state.terminated = line[len(line)-1] == '\n'
		}
		start := position
		position += int64(len(line))
		var record map[string]any
		if json.Unmarshal(line, &record) == nil {
			metadata.collect(backend, record)
			carryNotes = codexCarryNotes(record, carryNotes)
			stamp := nativeTimestamp(record["timestamp"])
			typ := stringValue(record["type"])
			payload, _ := record["payload"].(map[string]any)
			input := typ == "response_item" && payload["type"] == "message" && payload["role"] == "user" && genuineUserContent(payload["content"])
			if typ == "event_msg" && payload["type"] == "item_completed" {
				item, _ := payload["item"].(map[string]any)
				input = codexItemKind(item) == "usermessage" && genuineUserContent(item["content"])
			}
			id, prompt := "", ""
			boundary := false
			if backend == chatmodel.BackendCodex {
				if typ == "turn_context" {
					model = stringValue(payload["model"])
					effort = stringValue(payload["effort"])
					if effort == "" {
						effort = stringValue(payload["reasoning_effort"])
					}
					id = stringValue(payload["turn_id"])
					boundary = id != ""
					codexExplicit = codexExplicit || boundary
				} else if typ == "event_msg" && payload["type"] == "task_started" {
					id = stringValue(payload["turn_id"])
					boundary = id != ""
					codexExplicit = codexExplicit || boundary
				} else if input {
					id = stringValue(payload["id"])
					// A task_started/turn_context boundary already owns this input.
					boundary = !codexExplicit
				}
			}
			nativeID := id
			if boundary {
				root := stringValue(payload["root_turn_id"])
				if root == "" {
					root = roots[id]
				} else {
					roots[id] = root
				}
				nestedTurn = root != "" && root != id
				if nestedTurn {
					id = root
				}
			}
			if boundary && len(turns) > 0 && id != "" && id == turns[len(turns)-1].ID {
				boundary = false
			}
			if boundary {
				if len(turns) > 0 {
					previous := &turns[len(turns)-1]
					previous.End = start
					if previous.FinishedAt == 0 {
						previous.FinishedAt, previous.Status = lastStamp, chatmodel.StatusCompleted
					}
				}
				source := backend
				if carryNotes {
					source, model, effort = chatmodel.BackendClaude, "", ""
				}
				turns = append(turns, NativeTurn{Backend: source, ID: id, PromptID: prompt, Start: start, StartedAt: stamp, Model: model, CarryNotes: carryNotes, ReasoningEffort: effort, Status: chatmodel.StatusRunning})
			}
			if len(turns) > 0 {
				// An internal turn announces itself twice: when it starts, and
				// again with its context.
				if turn := &turns[len(turns)-1]; nativeID != "" && nativeID != id && !slices.Contains(turn.IDs, nativeID) {
					turn.IDs = append(turn.IDs, nativeID)
				}
				if origin := recordOrigin(record); origin.Backend.Valid() {
					turn := &turns[len(turns)-1]
					turn.Backend, turn.Model, turn.ReasoningEffort = origin.Backend, origin.Model, origin.ReasoningEffort
				}
			}
			if len(turns) > 0 && model != "" && typ == "turn_context" {
				turns[len(turns)-1].Model, turns[len(turns)-1].ReasoningEffort = model, effort
			}
			if len(turns) > 0 && input {
				turns[len(turns)-1].hasUserInput = true
			}
			if len(turns) > 0 && typ == "event_msg" {
				turn := &turns[len(turns)-1]
				if payload["type"] == "thread_settings_applied" && nestedTurn {
					settings, _ := payload["thread_settings"].(map[string]any)
					turn.Model, turn.ReasoningEffort = stringValue(settings["model"]), stringValue(settings["reasoning_effort"])
				}
				if eventID := stringValue(payload["turn_id"]); eventID == "" || eventID == turn.ID {
					switch stringValue(payload["type"]) {
					case "task_complete":
						turn.Status, turn.FinishedAt = chatmodel.StatusCompleted, stamp
						nestedTurn = false
					case "turn_aborted":
						turn.Status, turn.FinishedAt = chatmodel.StatusStopped, stamp
					case "task_failed":
						turn.Status, turn.FinishedAt, turn.Error = chatmodel.StatusFailed, stamp, stringValue(payload["error"])
					}
				}
			}
			if stamp > 0 {
				lastStamp = stamp
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				return readErr
			}
			break
		}
	}
	state.turns, state.position = turns, position
	state.model, state.effort, state.carryNotes = model, effort, carryNotes
	state.lastStamp, state.codexExplicit, state.nestedTurn = lastStamp, codexExplicit, nestedTurn
	return nil
}

func genuineUserContent(content any) bool {
	texts, images := userContentTexts(content)
	return images || cleanUserTextBlocks(texts, false).genuine()
}

func genuineUserText(text string) bool {
	return cleanUserText(text, false).genuine()
}

func ReadSessionTurn(backend chatmodel.Backend, path string, turn NativeTurn) (chatmodel.Transcript, error) {
	if !backend.Native() || turn.Start < 0 || turn.End < turn.Start {
		return chatmodel.Transcript{}, fmt.Errorf("invalid native turn boundary")
	}
	file, err := openResolvedTranscript(backend, path)
	if err != nil {
		return chatmodel.Transcript{}, err
	}
	defer file.Close()
	if !file.compressed {
		return ReadSessionTurnAt(backend, file.file, turn)
	}
	var transcript chatmodel.Transcript
	err = file.WithDecodedRecords(context.Background(), func(input io.Reader) error {
		if _, err := io.CopyN(io.Discard, input, turn.Start); err != nil {
			return err
		}
		var err error
		transcript, err = parseTranscriptReader(backend, io.LimitReader(input, turn.End-turn.Start), turn.Model, turn.CarryNotes)
		return err
	})
	return transcript, err
}

// ReadSessionTurnAt reads turn ranges from the same snapshot used to index them.
func ReadSessionTurnAt(backend chatmodel.Backend, file io.ReaderAt, turn NativeTurn) (chatmodel.Transcript, error) {
	if !backend.Native() || turn.Start < 0 || turn.End < turn.Start {
		return chatmodel.Transcript{}, fmt.Errorf("invalid native turn boundary")
	}
	if len(turn.Ranges) > 0 {
		readers := make([]io.Reader, 0, len(turn.Ranges))
		for _, span := range turn.Ranges {
			if span.Start < turn.Start || span.End < span.Start || span.End > turn.End {
				return chatmodel.Transcript{}, fmt.Errorf("invalid native record boundary")
			}
			readers = append(readers, io.NewSectionReader(file, span.Start, span.End-span.Start))
		}
		return parseTranscriptReader(backend, io.MultiReader(readers...), turn.Model, turn.CarryNotes)
	}
	return parseTranscriptReader(backend, io.NewSectionReader(file, turn.Start, turn.End-turn.Start), turn.Model, turn.CarryNotes)
}

func indexClaudeTurns(input io.Reader, state *nativeIndexState) error {
	turns, metadata := state.turns, &state.metadata
	byPrompt, byUUID := state.byPrompt, state.byUUID
	reader := bufio.NewReader(input)
	position, current := state.position, state.current
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			state.terminated = line[len(line)-1] == '\n'
		}
		start := position
		position += int64(len(line))
		var record map[string]any
		if json.Unmarshal(line, &record) == nil && record["isSidechain"] != true {
			id, parent, prompt := stringValue(record["uuid"]), stringValue(record["parentUuid"]), stringValue(record["promptId"])
			message, _ := record["message"].(map[string]any)
			owner := current
			parentOwner, parentKnown := byUUID[parent]
			if parentKnown {
				owner = parentOwner
			}
			if previous, ok := byPrompt[prompt]; ok && prompt != "" {
				owner = previous
			}
			visibleUser := record["type"] == "user" && record["isMeta"] != true && record["isVisibleInTranscriptOnly"] != true
			input := visibleUser && !claudeCompactionRecord(record) && (genuineUserContent(message["content"]) || claudeCommandInput(message["content"]) != "")
			promptOwner, known := byPrompt[prompt]
			// 后台 prompt 只是原回合的别名；同 prompt 下真正的新用户输入仍需独立回合。
			if input && (prompt == "" || !known || turns[promptOwner].PromptID != prompt) {
				if current >= 0 && turns[current].Status == chatmodel.StatusRunning {
					turns[current].Status = chatmodel.StatusCompleted
				}
				turn := NativeTurn{Backend: chatmodel.BackendClaude, ID: id, PromptID: prompt, ParentID: parent, Start: start, StartedAt: nativeTimestamp(record["timestamp"]), Status: chatmodel.StatusRunning, hasUserInput: true}
				if pos, ok := record["turnPosition"].(map[string]any); ok {
					turn.PromptIndex, _ = numberValue(pos["promptIndex"])
					turn.TurnIndex, _ = numberValue(pos["turnIndex"])
				}
				turns = append(turns, turn)
				current, owner = len(turns)-1, len(turns)-1
				if prompt != "" {
					byPrompt[prompt] = owner
				}
			} else if prompt != "" && !known && owner >= 0 && turns[owner].PromptID != prompt {
				if parentKnown && parentOwner >= 0 && claudeBackgroundPrompt(record, message["content"]) {
					// 通知沿已知父链续接，保留 prompt 别名以读取随后带该 ID 的工具结果和答复。
					// 不用当前回合作兜底，避免把迟到或无归属的通知绑定给其他用户输入。
					byPrompt[prompt] = owner
				} else {
					// /model 等新输入前的本地命令仍不属于上一回合。
					owner = -1
				}
			}
			if id != "" {
				byUUID[id] = owner
			}
			if owner == current {
				metadata.collect(chatmodel.BackendClaude, record)
			} else if metadata != nil {
				// A delayed reply still belongs to its earlier turn. It may
				// update titles, but must not restore that turn's old cwd.
				metadata.title.collect(chatmodel.BackendClaude, record)
			}
			if owner >= 0 {
				turn := &turns[owner]
				if !claudeCompactionRecord(record) {
					if record["type"] == "assistant" || recordOrigin(record).Backend.Valid() || legacyClaudeCarry(record, message) {
						origin := claudeRecordOrigin(record)
						turn.Backend = origin.Backend
						if origin.Model != "" {
							turn.Model = origin.Model
						}
						if origin.ReasoningEffort != "" {
							turn.ReasoningEffort = origin.ReasoningEffort
						}
					} else if effort := stringValue(record["perTurnEffort"]); effort != "" {
						turn.ReasoningEffort = effort
					}
					output, command := claudeCommandOutput(record)
					commandReply := command && output.Text != ""
					userMeaningful := visibleUser && (input || claudeToolResultContent(message["content"]) || interruptedUserContent(message["content"]))
					meaningful := userMeaningful || record["type"] == "assistant" || record["subtype"] == "turn_duration" || commandReply
					if stamp := nativeTimestamp(record["timestamp"]); stamp > 0 && meaningful {
						turn.FinishedAt = stamp
					}
					if turn.Status != chatmodel.StatusStopped {
						switch stringValue(message["stop_reason"]) {
						case "end_turn", "stop_sequence", "max_tokens":
							turn.Status = chatmodel.StatusCompleted
						case "":
							// Older and converted sessions omit stop_reason. Tool-use
							// and thinking-only records are not a completed answer.
							if record["type"] == "assistant" && claudeFinalText(message["content"]) {
								turn.Status = chatmodel.StatusCompleted
							}
						}
						if record["subtype"] == "turn_duration" || commandReply {
							turn.Status = chatmodel.StatusCompleted
						}
					}
					if visibleUser && interruptedUserContent(message["content"]) {
						turn.Status = chatmodel.StatusStopped
					}
				}
				n := len(turn.Ranges)
				if n > 0 && turn.Ranges[n-1].End == start {
					turn.Ranges[n-1].End = position
				} else {
					turn.Ranges = append(turn.Ranges, NativeRange{start, position})
				}
				turn.End = position
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				return readErr
			}
			break
		}
	}
	state.turns, state.position, state.current = turns, position, current
	return nil
}

// 只识别历史中的后台输入；通知本身仍由正文解析器隐藏，不成为用户消息。
func claudeBackgroundPrompt(record map[string]any, content any) bool {
	if record["type"] != "user" || record["isVisibleInTranscriptOnly"] == true || claudeCompactionRecord(record) {
		return false
	}
	texts, images := userContentTexts(content)
	text := strings.TrimSpace(strings.Join(texts, "\n"))
	if images || text == "" {
		return false
	}
	if record["isMeta"] == true {
		return claudeMetaBackgroundNotification(text)
	}
	return strings.TrimSpace(stripAgentNotifications(text)) == ""
}

// claudeMetaBackgroundNotification 仅接受已知的跨会话/后台通知格式，避免把
// 本地命令 caveat、技能指令或下一轮私有 isMeta 前置上下文误归入上一回合。
func claudeMetaBackgroundNotification(text string) bool {
	if strings.HasPrefix(text, "<command-") || strings.HasPrefix(text, "<local-command-") || strings.HasPrefix(text, localCommandCaveat) {
		return false
	}
	if strings.TrimSpace(stripAgentNotifications(text)) == "" {
		return true
	}
	lines := userMarkdownLines(text)
	for _, line := range lines {
		start := line.start + len(text[line.start:line.end]) - len(strings.TrimLeft(text[line.start:line.end], " "))
		if !userMarkdownOutside(text, lines, start) {
			continue
		}
		for _, tag := range []string{"agent-message", "cross-session-message", "teammate-message"} {
			if strings.HasPrefix(text[start:], "<"+tag) && completeUserTagEnd(text, lines, start, tag) > start {
				return true
			}
		}
	}
	return false
}

func claudeFinalText(content any) bool {
	if text, ok := content.(string); ok {
		return strings.TrimSpace(text) != ""
	}
	blocks, _ := content.([]any)
	text := false
	for _, raw := range blocks {
		block, _ := raw.(map[string]any)
		if block["type"] == "tool_use" {
			return false
		}
		text = text || (block["type"] == "text" && strings.TrimSpace(stringValue(block["text"])) != "")
	}
	return text
}

func nativeTimestamp(value any) int64 {
	stamp, _ := time.Parse(time.RFC3339Nano, stringValue(value))
	if stamp.IsZero() {
		return 0
	}
	return stamp.UnixMilli()
}

func interruptedUserContent(content any) bool {
	texts, images := userContentTexts(content)
	text := strings.TrimSpace(strings.Join(texts, "\n"))
	return !images && userInterruptionEnd(text) > 0 && !cleanUserTextBlocks(texts, false).genuine()
}

func claudeToolResultContent(content any) bool {
	blocks, _ := content.([]any)
	for _, raw := range blocks {
		block, _ := raw.(map[string]any)
		if stringValue(block["type"]) == "tool_result" {
			return true
		}
	}
	return false
}
