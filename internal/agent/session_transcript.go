package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	chatmodel "spool/internal/model"
)

// ParseSessionTranscript reads a native Codex rollout or Claude Code JSONL
// session and returns Magpie-compatible transcript parts. The native files are
// treated as read-only; malformed or provider metadata records are ignored so
// a partially-written session can still be displayed.
func ParseSessionTranscript(backend chatmodel.Backend, path string) (chatmodel.Transcript, error) {
	return ParseSessionTranscriptFrom(backend, path, 0)
}

// ParseSessionTranscriptFrom reads native records starting at a byte offset.
func ParseSessionTranscriptFrom(backend chatmodel.Backend, path string, offset int64) (chatmodel.Transcript, error) {
	transcript := chatmodel.Transcript{Parts: []chatmodel.Part{}}
	if path == "" {
		return transcript, errors.New("session transcript path is empty")
	}
	if !backend.Native() {
		return transcript, fmt.Errorf("unsupported session backend %q", backend)
	}
	file, err := openResolvedTranscript(backend, path)
	if err != nil {
		return transcript, err
	}
	defer file.Close()
	err = file.withIndexInput(context.Background(), offset, 0, func(reader io.Reader, carry bool) error {
		var err error
		transcript, err = parseTranscriptReader(backend, reader, "", carry)
		return err
	})
	return transcript, err
}

func parseTranscriptReader(backend chatmodel.Backend, reader io.Reader, model string, carryNotes bool) (chatmodel.Transcript, error) {
	transcript := chatmodel.Transcript{Parts: []chatmodel.Part{}}
	codex := newCodexHistory()
	claudeCommands := make(map[string]bool)
	err := readJSONLines(reader, func(line []byte) error {
		var record map[string]any
		if json.Unmarshal(line, &record) != nil {
			return nil
		}
		var parts []chatmodel.Part
		switch backend {
		case chatmodel.BackendClaude:
			if part, command := claudeCommandOutput(record); command {
				if part.Text != "" && (part.ID == "" || !claudeCommands[part.ID]) {
					parts = []chatmodel.Part{part}
					claudeCommands[part.ID] = true
				}
			} else {
				parts = claudeSessionParts(record)
			}
			message, _ := record["message"].(map[string]any)
			if id, phase := stringValue(message["id"]), claudeMessagePhase(message); record["type"] == "assistant" && !claudeCompactionRecord(record) && record["isSidechain"] != true && id != "" && phase != "" && message["model"] != "<synthetic>" {
				// Native Claude files can store blocks of one message on separate
				// lines, with the stop reason appearing only on the last block.
				for i := range transcript.Parts {
					if transcript.Parts[i].ID == id && transcript.Parts[i].Role == "assistant" && transcript.Parts[i].Kind == "text" {
						transcript.Parts[i].Phase = phase
					}
				}
			}
		case chatmodel.BackendCodex:
			carryNotes = codexCarryNotes(record, carryNotes)
			if stringValue(record["type"]) == "turn_context" {
				payload, _ := record["payload"].(map[string]any)
				model = stringValue(payload["model"])
				codex.lastUserResponse = codexUserResponse{}
				return nil
			}
			switch stringValue(record["type"]) {
			case "response_item":
				payload, _ := record["payload"].(map[string]any)
				parts = codex.addResponse(payload, model, &transcript)
				codex.lastUserResponse = codexUserResponse{}
				if len(parts) > 0 && parts[0].Role == "user" {
					for i := range parts {
						parts[i].InputID = codexUserInputID(payload)
						parts[i].NativeInputID = parts[i].InputID
					}
					codex.lastUserResponse = codexUserResponse{len(transcript.Parts), codexUserEchoKey(parts)}
				}
			case "event_msg":
				payload, _ := record["payload"].(map[string]any)
				parts = codex.addEvent(payload, model, &transcript)
				codex.lastUserResponse = codexUserResponse{}
			case "compacted":
				payload, _ := record["payload"].(map[string]any)
				codex.hideCompaction(payload, &transcript)
				codex.lastUserResponse = codexUserResponse{}
			}
		default:
			return fmt.Errorf("unsupported session backend %q", backend)
		}
		if backend == chatmodel.BackendCodex && carryNotes {
			parts = restoreCarryNotes(parts)
		}
		for _, part := range parts {
			if part.Role == "user" {
				part.Timestamp = nativeTimestamp(record["timestamp"])
				if backend == chatmodel.BackendClaude {
					part.InputID = stringValue(record["uuid"])
					part.NativeInputID = part.InputID
				}
			}
			chatmodel.AppendPart(&transcript, part)
		}
		return nil
	})
	if err != nil {
		return transcript, err
	}
	codex.finish(&transcript)
	return transcript, nil
}

// codexCallRef lets event_msg.item_completed records enrich the response_item
// records around them. Codex writes a tool call first, then an event containing
// the native command/file result, and finally a response_item tool result. An
// event names its call by ID; a command run inside another tool has an ID of
// its own, so those fall back to file order.
type codexCallRef struct {
	callID      string
	useIndex    int
	resultIndex int
	eventKind   string
	eventOutput string
}

type codexHistory struct {
	calls                []*codexCallRef
	byCallID             map[string]*codexCallRef
	pendingAgentMessages map[string]int
	userEvents           map[string]int
	userResponses        map[string]int
	lastUserResponse     codexUserResponse
	eventCursor          int
	compactionStart      int
	compactionText       string
}

func newCodexHistory() *codexHistory {
	return &codexHistory{
		byCallID:             make(map[string]*codexCallRef),
		pendingAgentMessages: make(map[string]int),
		userEvents:           make(map[string]int),
		userResponses:        make(map[string]int),
		compactionStart:      -1,
	}
}

type codexUserResponse struct {
	start int
	key   string
}

func (h *codexHistory) addResponse(item map[string]any, model string, transcript *chatmodel.Transcript) []chatmodel.Part {
	parts := codexTranscriptParts(item, model)
	kind := codexItemKind(item)
	if kind == "message" {
		if item["role"] == "user" && h.userEcho(parts, false) {
			return nil
		}
		if stringValue(item["role"]) != "assistant" {
			// An event-only assistant message without a matching response item
			// must not suppress an identically-worded answer in a later turn.
			h.pendingAgentMessages = make(map[string]int)
		}
		filtered := parts[:0]
		matchedIDs := make(map[string]bool)
		for _, part := range parts {
			key := codexMessageKey(part)
			if part.Role == "assistant" && part.Kind == "text" && (h.pendingAgentMessages[key] > 0 || matchedIDs[part.ID]) {
				if !matchedIDs[part.ID] {
					h.pendingAgentMessages[key]--
				}
				if part.ID != "" {
					matchedIDs[part.ID] = true
					for i := range transcript.Parts {
						if transcript.Parts[i].ID == part.ID && part.Phase != "" {
							transcript.Parts[i].Phase = part.Phase
						}
					}
				}
				continue
			}
			filtered = append(filtered, part)
		}
		parts = filtered
	}
	if kind == "reasoning" {
		filtered := parts[:0]
		for _, part := range parts {
			duplicate := false
			for _, existing := range transcript.Parts {
				if existing.Kind == "thinking" && existing.Text == part.Text {
					duplicate = true
					break
				}
			}
			if !duplicate {
				filtered = append(filtered, part)
			}
		}
		parts = filtered
	}
	if kind == "websearchcall" && len(parts) > 0 && stringValue(item["id"]) != "" {
		h.byCallID[stringValue(item["id"])] = &codexCallRef{callID: stringValue(item["id"]), useIndex: len(transcript.Parts), resultIndex: -1, eventKind: kind}
	}
	if kind == "functioncall" || kind == "customtoolcall" || kind == "localshellcall" {
		call := &codexCallRef{callID: stringValue(item["call_id"]), useIndex: len(transcript.Parts), resultIndex: -1}
		if kind == "localshellcall" {
			call.callID = codexLocalShellID(item)
		}
		h.calls = append(h.calls, call)
		if call.callID != "" {
			h.byCallID[call.callID] = call
		}
	} else if kind == "functioncalloutput" || kind == "customtoolcalloutput" {
		call := h.byCallID[stringValue(item["call_id"])]
		if call != nil {
			if call.eventKind == "filechange" && call.eventOutput != "" {
				for i := range parts {
					if parts[i].Kind == "tool_result" {
						parts[i].Text = call.eventOutput
					}
				}
			} else if call.eventOutput != "" {
				for i := range parts {
					if parts[i].Kind == "tool_result" && strings.TrimSpace(parts[i].Text) == "" {
						parts[i].Text = call.eventOutput
					}
				}
			}
			for _, part := range parts {
				if part.Kind == "tool_result" && strings.TrimSpace(part.Text) != "" {
					call.resultIndex = len(transcript.Parts)
					break
				}
			}
		}
	}
	// Some Codex versions persist the internal compaction response as an
	// ordinary final_answer (and reasoning) before the compacted record. Only
	// that record's matching message may retract this uncorroborated tail.
	if kind == "reasoning" {
		h.compactionStart, h.compactionText = len(transcript.Parts), ""
	} else if kind == "message" && item["role"] == "assistant" && len(parts) > 0 {
		if h.compactionStart < 0 || h.compactionText != "" {
			h.compactionStart = len(transcript.Parts)
		}
		var texts []string
		for _, part := range parts {
			if part.Kind == "text" {
				texts = append(texts, part.Text)
			}
		}
		h.compactionText = strings.Join(texts, "\n\n")
	} else {
		h.compactionStart, h.compactionText = -1, ""
	}
	return parts
}

func (h *codexHistory) hideCompaction(payload map[string]any, transcript *chatmodel.Transcript) {
	message := stringValue(payload["message"])
	text := h.compactionText
	if h.compactionStart >= 0 && text != "" && (message == text || strings.HasSuffix(message, "\n"+text)) {
		transcript.Parts = transcript.Parts[:h.compactionStart]
	}
	h.compactionStart, h.compactionText = -1, ""
}

func (h *codexHistory) addEvent(payload map[string]any, model string, transcript *chatmodel.Transcript) []chatmodel.Part {
	if payload["type"] == "task_started" {
		h.userEvents, h.userResponses = make(map[string]int), make(map[string]int)
	}
	if payload["type"] == "user_message" {
		// Legacy rollouts use user_message rather than an item_completed
		// record. Its client_id identifies the immediately preceding user item.
		if id := codexClientInputID(payload); id != "" {
			h.bindUserEcho(transcript, codexLegacyUserParts(payload), id)
		}
		return nil
	}
	if stringValue(payload["type"]) != "item_completed" {
		return nil
	}
	item, _ := payload["item"].(map[string]any)
	if item == nil {
		return nil
	}
	if !codexCompactionItem(item) {
		h.compactionStart, h.compactionText = -1, ""
	}
	switch kind := codexItemKind(item); kind {
	case "usermessage":
		parts := codexThreadParts([]any{item}, 0)
		if h.userEcho(parts, true) {
			h.bindUserEcho(transcript, parts, codexUserInputID(item))
			return nil
		}
		return parts
	case "reasoning":
		// response_item reasoning can contain only encrypted content. The event
		// record is the readable summary used by the native Codex UI.
		if summary := codexReasoningSummary(item); summary != "" {
			for _, existing := range transcript.Parts {
				if existing.Kind == "thinking" && existing.Text == summary {
					return nil
				}
			}
			return []chatmodel.Part{{Role: "assistant", Kind: "thinking", Text: summary, Model: model}}
		}
	case "commandexecution":
		return h.addCommandExecution(item, model, transcript)
	case "filechange":
		return h.addFileChange(item, model, transcript)
	case "imageview":
		if h.byCallID[stringValue(item["id"])] == nil {
			return codexTranscriptParts(item, model)
		}
	case "mcptoolcall", "dynamictoolcall", "websearch", "collabagenttoolcall", "imagegeneration":
		parts, ok := codexToolParts(item, model)
		if !ok {
			return nil
		}
		call := h.byCallID[stringValue(item["id"])]
		if call == nil {
			// No response item showed this call (an image generation, or a tool
			// recorded only by its event): the event is the call and its result,
			// exactly as native history returns it.
			return parts
		}
		// The response items around this event already show the call; the event
		// only adds what the provider recorded about its outcome.
		if call.useIndex >= 0 && call.useIndex < len(transcript.Parts) && parts[0].Native != nil && transcript.Parts[call.useIndex].Native == nil {
			transcript.Parts[call.useIndex].Native = parts[0].Native
		}
	case "agentmessage":
		// Some native Codex rollouts only persist the human-readable final
		// answer in event_msg.item_completed.AgentMessage. Newer rollouts also
		// write a response_item.message for the same text, so suppress exact
		// duplicates when both records are present.
		text := codexAgentMessageText(item)
		if text == "" {
			return nil
		}
		part := chatmodel.Part{ID: stringValue(item["id"]), Phase: stringValue(item["phase"]), Role: "assistant", Kind: "text", TextOrigin: chatmodel.TextOriginModel, Text: text, Model: model}
		key := codexMessageKey(part)
		for i, existing := range transcript.Parts {
			if existing.Role == "assistant" && existing.Kind == "text" && codexMessageKey(existing) == key {
				if part.Phase != "" {
					transcript.Parts[i].Phase = part.Phase
				}
				return nil
			}
		}
		h.pendingAgentMessages[key]++
		return []chatmodel.Part{part}
	}
	return nil
}

func codexLegacyUserParts(payload map[string]any) []chatmodel.Part {
	var parts []chatmodel.Part
	if text := stringValue(payload["message"]); text != "" {
		parts = append(parts, chatmodel.Part{Role: "user", Kind: "text", Text: text})
	}
	for _, key := range []string{"images", "local_images", "file_ids"} {
		images, _ := payload[key].([]any)
		for range images {
			parts = append(parts, chatmodel.Part{Role: "user", Kind: "image", Text: "[image]"})
		}
	}
	return projectUserParts(parts)
}

// A persisted Codex user response is written just before its canonical display
// event. Only bind an identity across that native pair, not any earlier or
// later matching prose that the legacy de-duplication path might suppress.
func (h *codexHistory) bindUserEcho(transcript *chatmodel.Transcript, event []chatmodel.Part, id string) {
	last := h.lastUserResponse
	if id == "" || len(event) == 0 || last.key != codexUserEchoKey(event) {
		return
	}
	for i := last.start; i < len(transcript.Parts); i++ {
		transcript.Parts[i].InputID = id
		transcript.Parts[i].NativeInputID = id
	}
}

// Native event and response IDs differ for the same input. The two records may
// also name an image differently, so an image matches by its place alone.
func codexUserEchoKey(parts []chatmodel.Part) string {
	content := make([][4]string, len(parts))
	for i, part := range parts {
		content[i] = [4]string{part.Kind, part.Text, part.Name, part.FilePath}
		if part.Kind == "image" {
			content[i] = [4]string{part.Kind}
		}
	}
	encoded, _ := json.Marshal(content)
	return string(encoded)
}

// Match each echo once by its projected content, preserving genuine repeats.
func (h *codexHistory) userEcho(parts []chatmodel.Part, event bool) bool {
	if len(parts) == 0 {
		return false
	}
	key := codexUserEchoKey(parts)
	previous, next := h.userEvents, h.userResponses
	if event {
		previous, next = next, previous
	}
	if previous[key] > 0 {
		previous[key]--
		return true
	}
	next[key]++
	return false
}

func codexMessageKey(part chatmodel.Part) string {
	if part.ID != "" {
		return "id:" + part.ID
	}
	return "text:" + part.Phase + ":" + part.Text
}

func codexAgentMessageText(item map[string]any) string {
	content := item["content"]
	if text := stringValue(content); text != "" {
		return text
	}
	blocks, _ := content.([]any)
	var text []string
	for _, raw := range blocks {
		block, _ := raw.(map[string]any)
		if block == nil {
			continue
		}
		kind := strings.ToLower(stringValue(block["type"]))
		if kind != "" && kind != "text" && kind != "output_text" {
			continue
		}
		if value := stringValue(block["text"]); value != "" {
			text = append(text, value)
		}
	}
	return strings.Join(text, "\n\n")
}

func (h *codexHistory) addCommandExecution(item map[string]any, model string, transcript *chatmodel.Transcript) []chatmodel.Part {
	parts, _ := codexToolParts(item, model)
	command := codexCommandText(item)
	call := h.byCallID[stringValue(item["id"])]
	if call != nil && call.eventKind != "" {
		call = nil
	}
	if call == nil {
		// A command run inside another tool: match in file order, preferring an
		// un-enriched call immediately before this event.
		for i := len(h.calls) - 1; i >= h.eventCursor; i-- {
			candidate := h.calls[i]
			if candidate.eventKind == "" && candidate.useIndex >= 0 {
				call = candidate
				h.eventCursor = i + 1
				break
			}
		}
	}
	if call == nil {
		for i := len(h.calls) - 1; i >= 0; i-- {
			if h.calls[i].eventKind == "" && h.calls[i].useIndex >= 0 {
				call = h.calls[i]
				break
			}
		}
	}
	output := codexCommandOutput(item)
	if call != nil {
		call.eventKind, call.eventOutput = "commandexecution", output
		if call.useIndex >= 0 && call.useIndex < len(transcript.Parts) {
			if command != "" {
				transcript.Parts[call.useIndex].Text = command
			}
			transcript.Parts[call.useIndex].Native = parts[0].Native
		}
		if call.resultIndex >= 0 && call.resultIndex < len(transcript.Parts) && output != "" {
			transcript.Parts[call.resultIndex].Text = output
		}
		return nil
	}
	return parts
}

func (h *codexHistory) addFileChange(item map[string]any, model string, transcript *chatmodel.Transcript) []chatmodel.Part {
	parts, _ := codexToolParts(item, model)
	call := h.byCallID[stringValue(item["id"])]
	diff := codexFileChangeDiff(item)
	if call != nil {
		call.eventKind, call.eventOutput = "filechange", diff
		if call.useIndex >= 0 && call.useIndex < len(transcript.Parts) {
			// The call keeps its own input; the files it changed are native facts.
			transcript.Parts[call.useIndex].Native = parts[0].Native
		}
		if call.resultIndex >= 0 && call.resultIndex < len(transcript.Parts) && diff != "" {
			transcript.Parts[call.resultIndex].Text = diff
		}
		return nil
	}
	return parts
}

func (h *codexHistory) finish(transcript *chatmodel.Transcript) {
	// A native event can be the only record carrying a result. Insert it after
	// its tool use when no response_item output was written later.
	for i := len(h.calls) - 1; i >= 0; i-- {
		call := h.calls[i]
		if call.resultIndex >= 0 || call.eventOutput == "" || call.useIndex < 0 || call.useIndex >= len(transcript.Parts) {
			continue
		}
		part := chatmodel.Part{ID: call.callID, Role: "tool", Kind: "tool_result", Text: call.eventOutput}
		at := call.useIndex + 1
		transcript.Parts = append(transcript.Parts, chatmodel.Part{})
		copy(transcript.Parts[at+1:], transcript.Parts[at:])
		transcript.Parts[at] = part
		for _, ref := range h.calls {
			if ref.useIndex >= at {
				ref.useIndex++
			}
			if ref.resultIndex >= at {
				ref.resultIndex++
			}
		}
	}
}

func codexReasoningSummary(item map[string]any) string {
	summary, _ := item["summary_text"].([]any)
	if len(summary) == 0 {
		summary, _ = item["summary"].([]any)
	}
	var text []string
	for _, value := range summary {
		if block, ok := value.(map[string]any); ok {
			if value := stringValue(block["text"]); value != "" {
				text = append(text, value)
			}
		} else if value := stringValue(value); value != "" {
			text = append(text, value)
		}
	}
	return strings.Join(text, "\n\n")
}

func claudeSessionParts(record map[string]any) []chatmodel.Part {
	if claudeCompactionRecord(record) {
		return nil
	}
	if part, command := claudeCommandOutput(record); command {
		if part.Text == "" {
			return nil
		}
		return []chatmodel.Part{part}
	}
	typ := stringValue(record["type"])
	if typ == "attachment" {
		return claudeSteerParts(record)
	}
	if typ != "user" && typ != "assistant" {
		return nil
	}
	if record["isSidechain"] == true || (typ == "user" && (record["isMeta"] == true || record["isCompactSummary"] == true || record["isVisibleInTranscriptOnly"] == true)) {
		return nil
	}
	message, _ := record["message"].(map[string]any)
	role := stringValue(message["role"])
	if role == "" {
		role = typ
	}
	model := stringValue(message["model"])
	carryNotes := model == "<synthetic>"
	if carryNotes {
		model = ""
	}
	parts := claudeTranscriptParts(role, message["content"], model)
	// Converted carry notes reuse one synthetic ID and end_turn across the
	// whole turn. Only native messages have meaningful identity/phase metadata.
	if role == "assistant" && !carryNotes {
		for i := range parts {
			if parts[i].Kind == "text" {
				parts[i].ID = stringValue(message["id"])
				parts[i].Phase = claudeMessagePhase(message)
			}
		}
	}
	if typ == "user" {
		if diff := claudeToolResultDiff(record["toolUseResult"]); diff != "" {
			for i := range parts {
				if parts[i].Kind == "tool_result" {
					parts[i].Text = strings.TrimSpace(parts[i].Text + "\n" + diff)
					break
				}
			}
		}
	}
	if carryNotes {
		parts = restoreCarryNotes(parts)
	}
	return parts
}

// claudeSteerParts is a message the user sent while a turn was running. Claude
// Code keeps it as a queued command attached to that turn, not as a user
// record. Other queued commands, such as task notifications and replies from
// other agents, are not something the user said.
func claudeSteerParts(record map[string]any) []chatmodel.Part {
	attachment, _ := record["attachment"].(map[string]any)
	if record["isSidechain"] == true || attachment["type"] != "queued_command" || attachment["isMeta"] == true {
		return nil
	}
	if mode := stringValue(attachment["commandMode"]); mode != "" && mode != "prompt" {
		return nil
	}
	if origin, known := attachment["origin"].(map[string]any); known && origin["kind"] != "human" {
		return nil
	}
	return claudeTranscriptParts("user", attachment["prompt"], "")
}

func claudeMessagePhase(message map[string]any) string {
	switch stringValue(message["stop_reason"]) {
	case "tool_use":
		return "commentary"
	case "end_turn":
		return "final_answer"
	default:
		return ""
	}
}

// claudeToolResultDiff preserves Claude's structured file changes in the
// shared transcript so the web client can render them with a diff viewer.
func claudeToolResultDiff(value any) string {
	result, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	path := stringValue(result["filePath"])
	if path == "" {
		path = "file"
	}
	var body []string
	if entries, ok := result["structuredPatch"].([]any); ok {
		for _, raw := range entries {
			entry, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			oldStart, oldOK := numberValue(entry["oldStart"])
			oldLines, oldLinesOK := numberValue(entry["oldLines"])
			newStart, newOK := numberValue(entry["newStart"])
			newLines, newLinesOK := numberValue(entry["newLines"])
			if !oldOK {
				oldStart = 0
			}
			if !oldLinesOK {
				oldLines = 0
			}
			if !newOK {
				newStart = 0
			}
			if !newLinesOK {
				newLines = 0
			}
			body = append(body, fmt.Sprintf("@@ -%d,%d +%d,%d @@", oldStart, oldLines, newStart, newLines))
			lines, _ := entry["lines"].([]any)
			for _, rawLine := range lines {
				line := stringValue(rawLine)
				if line == "" || (line[0] != ' ' && line[0] != '+' && line[0] != '-') {
					line = " " + line
				}
				body = append(body, line)
			}
		}
	}
	if len(body) == 0 {
		kind := stringValue(result["type"])
		content := stringValue(result["content"])
		if content == "" {
			content = stringValue(result["newString"])
		}
		if kind == "delete" {
			content = stringValue(result["originalFile"])
			if content != "" {
				lines := prefixedLines(content, "-")
				body = append([]string{fmt.Sprintf("@@ -1,%d +0,0 @@", len(lines))}, lines...)
			}
		} else if kind == "create" && content != "" {
			lines := prefixedLines(content, "+")
			body = append([]string{fmt.Sprintf("@@ -0,0 +1,%d @@", len(lines))}, lines...)
		}
	}
	if len(body) == 0 {
		return ""
	}
	return strings.Join(append([]string{
		"diff --git a/" + path + " b/" + path,
		"--- a/" + path,
		"+++ b/" + path,
	}, body...), "\n")
}

func prefixedLines(text, prefix string) []string {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, prefix+line)
	}
	return out
}

func numberValue(value any) (int, bool) {
	switch number := value.(type) {
	case float64:
		return int(number), true
	case int:
		return number, true
	case json.Number:
		parsed, err := strconv.Atoi(string(number))
		return parsed, err == nil
	default:
		return 0, false
	}
}
