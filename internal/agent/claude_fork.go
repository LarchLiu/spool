package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	chatmodel "spool/internal/model"
)

// 分叉保留原生消息、工具、压缩记录与来源，但不复制撤销历史、子代理或可变旁文件。
func forkClaudeSession(ctx context.Context, request AgentRequest) (ForkedSession, error) {
	if _, err := uuid.Parse(request.NativeSessionID); err != nil || len(request.NativeSessionID) != 36 {
		return ForkedSession{}, fmt.Errorf("invalid Claude session ID")
	}
	path := request.NativeSessionPath
	if path == "" {
		var err error
		path, err = FindSessionTranscript(request.Backend, request.NativeSessionID, request.WorkingDirectory)
		if err != nil {
			return ForkedSession{}, err
		}
	}
	file, err := OpenSessionTranscript(chatmodel.BackendClaude, path)
	if err != nil {
		return ForkedSession{}, err
	}
	defer file.Close()
	root, err := SessionTranscriptRoot(chatmodel.BackendClaude)
	if err != nil {
		return ForkedSession{}, err
	}
	_, _, valid := claudeDeletionTarget(root, file.Path())
	if !valid {
		return ForkedSession{}, fmt.Errorf("invalid Claude fork source")
	}
	if _, err := file.inspect(ctx, request.NativeSessionID, true); err != nil {
		return ForkedSession{}, err
	}

	// 与原生轮次索引共用第一遍读取，只收集身份和边界；正文仅在当前记录存活。
	var messages []claudeForkMessage
	var index NativeSessionIndex
	err = file.WithDecodedRecords(ctx, func(input io.Reader) error {
		reader := &claudeForkIndexReader{input: bufio.NewReaderSize(input, 64<<10)}
		var err error
		index, err = indexTranscript(chatmodel.BackendClaude, reader, 0, false)
		messages = reader.messages
		return err
	})
	if err != nil {
		return ForkedSession{}, err
	}
	byID := make(map[string]int, len(messages))
	for i := range messages {
		byID[messages[i].ID] = i
	}
	if err := selectClaudeForkMessages(messages, byID, index.Turns, request.ForkThroughTurn); err != nil {
		return ForkedSession{}, err
	}
	result := ForkedSession{ID: uuid.NewString(), InputIDs: map[string]string{}}
	last := -1
	for i, message := range messages {
		if message.keep && message.Type != "progress" {
			if result.InputIDs[message.ID] == "" {
				result.InputIDs[message.ID] = uuid.NewString()
			}
			last = i
		}
	}
	if last < 0 {
		return ForkedSession{}, fmt.Errorf("Claude session has no messages to fork")
	}
	result.Path = filepath.Join(filepath.Dir(file.Path()), result.ID+".jsonl")
	folder, err := os.OpenRoot(filepath.Dir(file.Path()))
	if err != nil {
		return ForkedSession{}, err
	}
	defer folder.Close()
	name, temporary := result.ID+".jsonl", "."+result.ID+".fork"
	output, err := folder.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return ForkedSession{}, err
	}
	committed, published := false, false
	defer func() {
		_ = output.Close()
		_ = folder.Remove(temporary)
		if published && !committed {
			_ = folder.Remove(name)
		}
	}()
	encoder := json.NewEncoder(output)
	encoder.SetEscapeHTML(false)
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	var ancestors []any
	var origins []string
	seenOrigins := map[string]bool{}
	dataFlow, uncovered := false, false
	position := int64(0)
	err = file.WithDecodedRecords(ctx, func(input io.Reader) error {
		return readJSONLines(input, func(line []byte) error {
			start := position
			position += int64(len(line))
			record := decodeClaudeForkRecord(line)
			if record == nil || record["isSidechain"] == true {
				return nil
			}
			if claudeForkMessageType(stringValue(record["type"])) {
				original := stringValue(record["uuid"])
				i, ok := byID[original]
				if !ok || !messages[i].keep || messages[i].Start != start || record["type"] == "progress" {
					return nil
				}
				parent := stringValue(record["parentUuid"])
				seen := map[string]bool{}
				for {
					p, ok := byID[parent]
					if !ok || !messages[p].keep || messages[p].Type != "progress" || seen[parent] {
						break
					}
					seen[parent] = true
					parent = messages[p].Parent
				}
				var nextParent any
				if id := result.InputIDs[parent]; id != "" {
					nextParent = id
				}
				remapClaudeForkReferences(record, result.InputIDs)
				if record["type"] == "assistant" {
					if record["requestSessionId"] == nil {
						origin, _ := record["forkedFrom"].(map[string]any)
						original := stringValue(origin["sessionId"])
						if original == "" {
							original = request.NativeSessionID
						}
						record["requestSessionId"] = original
					}
					if origin := stringValue(record["requestSessionId"]); origin != "" && !seenOrigins[origin] {
						seenOrigins[origin] = true
						origins = append(origins, origin)
					}
				} else {
					delete(record, "requestSessionId")
				}
				record["uuid"], record["parentUuid"], record["sessionId"] = result.InputIDs[original], nextParent, result.ID
				record["isSidechain"] = false
				record["forkedFrom"] = map[string]any{"sessionId": request.NativeSessionID, "messageUuid": original}
				for _, key := range []string{"teamName", "agentName", "sessionKind", "entrypointInherited", "nestedSession", "slug", "sourceToolAssistantUUID", "summarizedTurnPromptUuids", "droppedPromptUuids", "sentAsUuid", "turnAttributionKey", "askedToGoOn"} {
					delete(record, key)
				}
				if record["type"] == "system" {
					if record["subtype"] == "model_refusal_fallback" {
						record["neutralizedByFork"] = true
					}
					if record["subtype"] == "compact_boundary" {
						uncovered = true
					}
				}
				if i == last {
					record["timestamp"] = now
				}
			} else {
				if !claudeForkMetadataType(stringValue(record["type"])) || record["sessionId"] != nil && record["sessionId"] != request.NativeSessionID {
					return nil
				}
				if record["agentId"] != nil && (record["type"] == "data-flow-records" || record["type"] == "data-flow-incomplete") {
					return nil
				}
				if record["type"] == "history-suppression" || record["type"] == "content-replacement" {
					if !remapClaudeForkMetadata(record, result.InputIDs, false) {
						return nil
					}
				}
				record["sessionId"] = result.ID
				if record["uuid"] != nil {
					record["uuid"] = uuid.NewString()
				}
				if record["type"] == "data-flow-records" || record["type"] == "data-flow-incomplete" {
					dataFlow = true
					if record["type"] == "data-flow-records" && record["snapshot"] == true {
						uncovered = false
					}
				}
				if record["type"] == "derived-from" {
					ancestors, _ = record["sessions"].([]any)
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			return encoder.Encode(record)
		})
	})
	if err != nil {
		return ForkedSession{}, err
	}
	if dataFlow && uncovered {
		if err := encoder.Encode(map[string]any{"type": "data-flow-incomplete", "v": 1, "sessionId": result.ID}); err != nil {
			return ForkedSession{}, err
		}
	}
	if dataFlow || ancestors != nil {
		seen := map[string]bool{}
		for _, value := range ancestors {
			if ancestor, ok := value.(map[string]any); ok {
				seen[stringValue(ancestor["id"])] = true
			}
		}
		for _, id := range append([]string{request.NativeSessionID}, origins...) {
			if id != "" && !seen[id] {
				seen[id] = true
				ancestors = append(ancestors, map[string]any{"type": "claude_code_session", "id": id, "via": "fork"})
			}
		}
		if err := encoder.Encode(map[string]any{"type": "derived-from", "v": 1, "sessionId": result.ID, "sessions": ancestors}); err != nil {
			return ForkedSession{}, err
		}
	}
	title := strings.TrimSpace(index.Title)
	if title == "" {
		title = "Forked session"
	}
	if err := encoder.Encode(map[string]any{"type": "custom-title", "sessionId": result.ID, "customTitle": title + " (fork)", "uuid": uuid.NewString(), "timestamp": now}); err != nil {
		return ForkedSession{}, err
	}
	if err := output.Sync(); err != nil {
		return ForkedSession{}, err
	}
	if err := output.Close(); err != nil {
		return ForkedSession{}, err
	}
	if err := ctx.Err(); err != nil {
		return ForkedSession{}, err
	}
	// 完整写入后才发布原生文件；硬链接原子创建且不会覆盖同名文件。
	if err := folder.Link(temporary, name); err != nil {
		return ForkedSession{}, err
	}
	published = true
	if err := folder.Remove(temporary); err != nil {
		return ForkedSession{}, err
	}
	if err := ctx.Err(); err != nil {
		return ForkedSession{}, err
	}
	committed = true
	return result, nil
}

// 第一遍的投影不解码 message、attachment 等正文，避免持有整份会话。
type claudeForkMessage struct {
	ID        string `json:"uuid"`
	Parent    string `json:"parentUuid"`
	Prompt    string `json:"promptId"`
	Type      string `json:"type"`
	Sidechain bool   `json:"isSidechain"`
	Start     int64  `json:"-"`
	End       int64  `json:"-"`
	keep      bool
}

type claudeForkIndexReader struct {
	input    *bufio.Reader
	pending  []byte
	err      error
	position int64
	messages []claudeForkMessage
}

func (r *claudeForkIndexReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(r.pending) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		line, err := r.input.ReadBytes('\n')
		r.pending, r.err = line, err
		var message claudeForkMessage
		if json.Unmarshal(line, &message) == nil && !message.Sidechain && message.ID != "" && claudeForkMessageType(message.Type) {
			message.Start, message.End = r.position, r.position+int64(len(line))
			r.messages = append(r.messages, message)
		}
		r.position += int64(len(line))
		if len(line) == 0 {
			return 0, err
		}
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	if len(r.pending) == 0 {
		r.pending = nil
	}
	return n, nil
}

func selectClaudeForkMessages(messages []claudeForkMessage, byID map[string]int, turns []NativeTurn, through string) error {
	if through == "" {
		for i := range messages {
			messages[i].keep = true
		}
		return nil
	}
	selected := -1
	byPrompt, byInput := map[string]int{}, map[string]int{}
	type ownedRange struct {
		NativeRange
		owner int
	}
	var ranges []ownedRange
	for i, turn := range turns {
		if turn.ID == through {
			selected = i
		}
		if turn.PromptID != "" {
			byPrompt[turn.PromptID] = i
		}
		if turn.ID != "" {
			byInput[turn.ID] = i
		}
		for _, span := range turn.Ranges {
			ranges = append(ranges, ownedRange{span, i})
		}
	}
	// 落盘状态可能没有完成标记，是否真实运行由 workspace 外层保护判断。
	if selected < 0 {
		return fmt.Errorf("Claude fork turn not found")
	}
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].Start < ranges[j].Start })
	owners := make([]int, len(messages))
	at := 0
	for i, message := range messages {
		owners[i] = -1
		for at < len(ranges) && message.Start >= ranges[at].End {
			at++
		}
		if at < len(ranges) && message.Start >= ranges[at].Start && message.End <= ranges[at].End {
			owners[i] = ranges[at].owner
		}
	}
	// 新 promptId 的前置记录不一定在轮次范围中，按最终 prompt/父链归属排除。
	// 迭代解析父链，长会话或循环引用不会递归耗尽栈。
	resolved := make([]uint8, len(messages))
	var chain []int
	for i := range messages {
		chain = chain[:0]
		cursor, owner := i, -1
		for {
			if resolved[cursor] != 0 {
				owner = owners[cursor]
				break
			}
			resolved[cursor] = 1
			chain = append(chain, cursor)
			if owners[cursor] >= 0 {
				// indexClaudeTurns 已为回合 Ranges 解析了最终归属（含后台 prompt 别名与复用边界）。
				owner = owners[cursor]
				break
			}
			message := messages[cursor]
			if turn, ok := byInput[message.ID]; ok {
				owner = turn
				break
			}
			if message.Prompt != "" {
				owner = len(turns)
				if turn, ok := byPrompt[message.Prompt]; ok {
					owner = turn
				}
				break
			}
			parent, ok := byID[message.Parent]
			if !ok {
				owner = owners[cursor]
				break
			}
			cursor = parent
		}
		for _, cursor := range chain {
			owners[cursor], resolved[cursor] = owner, 2
		}
	}
	end := int64(0)
	for i, message := range messages {
		if owners[i] == selected && (message.Type == "user" || message.Type == "assistant") {
			end = max(end, message.End)
		}
	}
	if end == 0 {
		return fmt.Errorf("Claude fork message not found")
	}
	for i := range messages {
		messages[i].keep = messages[i].End <= end && owners[i] <= selected
	}
	return nil
}

func claudeForkMessageType(typ string) bool {
	switch typ {
	case "user", "assistant", "system", "attachment", "progress":
		return true
	}
	return false
}

func claudeForkMetadataType(typ string) bool {
	switch typ {
	case "history-suppression", "content-replacement", "atis-latch", "tools-used", "data-flow-records", "data-flow-incomplete", "derived-from", "relocated", "hybrid-organization", "session-owner", "curious-sprout", "isolation-latch", "request-route":
		return true
	}
	return false
}

func decodeClaudeForkRecord(line []byte) map[string]any {
	var record map[string]any
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.UseNumber()
	if decoder.Decode(&record) != nil || decoder.Decode(new(any)) != io.EOF {
		return nil
	}
	return record
}

// 只改原生身份引用，不递归消息、工具输入、替换正文、来源或账户标识。
func remapClaudeForkMetadata(record map[string]any, ids map[string]string, replacement bool) bool {
	for key, value := range record {
		switch key {
		case "uuid":
			if !replacement {
				continue
			}
			fallthrough
		case "messageUuid", "messageUUID", "message_uuid", "targetUuid", "targetUUID", "target_uuid", "originalUuid", "source_uuid", "anchorUuid", "headUuid", "tailUuid", "logicalParentUuid":
			if value == nil {
				continue
			}
			id := ids[stringValue(value)]
			if id == "" {
				return false
			}
			record[key] = id
		case "uuids", "allUuids", "messageUuids", "messageUUIDs", "message_uuids", "suppressedUuids":
			if values, ok := value.([]any); ok {
				copied := make([]any, 0, len(values))
				for _, original := range values {
					if id := ids[stringValue(original)]; id != "" {
						copied = append(copied, id)
					}
				}
				record[key] = copied
			}
		case "replacements":
			if values, ok := value.([]any); ok {
				copied := make([]any, 0, len(values))
				for _, original := range values {
					if item, ok := original.(map[string]any); ok && remapClaudeForkMetadata(item, ids, true) {
						copied = append(copied, item)
					}
				}
				record[key] = copied
			}
		}
	}
	return true
}

// 保留已有原生压缩语义，工具 ID、正文、来源及提供方请求身份不变。
func remapClaudeForkReferences(record map[string]any, ids map[string]string) {
	for key, value := range record {
		switch key {
		case "logicalParentUuid":
			if value != nil {
				if id := ids[stringValue(value)]; id != "" {
					record[key] = id
				} else {
					record[key] = nil
				}
			}
		case "source_uuid", "anchorUuid", "headUuid", "tailUuid":
			if id := ids[stringValue(value)]; id != "" {
				record[key] = id
			}
		case "compactMetadata", "preservedMessages", "preservedSegment", "attachment", "fold", "command":
			if nested, ok := value.(map[string]any); ok {
				if key == "compactMetadata" {
					delete(nested, "runningTurnSends")
				}
				remapClaudeForkReferences(nested, ids)
			}
		case "uuids", "allUuids":
			if values, ok := value.([]any); ok {
				for i, original := range values {
					if id := ids[stringValue(original)]; id != "" {
						values[i] = id
					}
				}
			}
		case "nameOnlyAnnouncements":
			if values, ok := value.([]any); ok {
				copied := []any{}
				for _, original := range values {
					if id := ids[stringValue(original)]; id != "" {
						copied = append(copied, id)
					}
				}
				record[key] = copied
			}
		}
	}
}
