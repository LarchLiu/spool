package agent

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	chatmodel "spool/internal/model"
)

type antigravityTurn struct {
	step              int64
	user              bool
	started, finished int64
	status            int
	errorText         string
}

type antigravityRecord struct {
	step              int64
	owner             int
	started, finished int64
	role, kind, text  string
	media             []antigravityMedia
	tool              *antigravityToolRecord
}

type antigravityToolRecord struct {
	id, name, input, output, path, query string
	synthetic                            bool
	update                               bool
	status                               int
	exitCode                             *int
	child                                *antigravityChild
}

type antigravityProjection struct {
	session, instance string
	turns             []antigravityTurn
	records           []antigravityRecord
	current           int
	toolOwners        map[string]int
	steps             map[int64]AntigravityHistoryStep
	starts            map[string]int64
	bytes             int
	mediaBytes        int
	limited           bool
	mediaLimited      bool
	invokedSubagents  bool
}

func newAntigravityProjection(session string, instance ...string) *antigravityProjection {
	p := &antigravityProjection{session: session, current: -1, toolOwners: make(map[string]int)}
	if len(instance) != 0 {
		p.instance = instance[0]
	}
	return p
}

func (p *antigravityProjection) displayID(step int64, kind, role string) string {
	digest := sha256.Sum256([]byte(fmt.Sprintf("antigravity\x00%s\x00%s\x00%d\x00%s\x00%s", p.instance, p.session, step, kind, role)))
	return "agy-" + hex.EncodeToString(digest[:16])
}

func antigravityToolInput(input string, protected []string) string {
	if input == "" {
		return ""
	}
	if json.Valid([]byte(input)) {
		return cleanACPJSON([]byte(input), protected)
	}
	raw, _ := json.Marshal(input)
	return cleanACPJSON(raw, protected)
}

func (p *antigravityProjection) add(index int64, step antigravityStep) {
	if step.child != nil || step.toolName == "invoke_subagent" || step.call != nil && step.call.name == "invoke_subagent" {
		p.invokedSubagents = true
	}
	for _, call := range step.announced {
		if call.name == "invoke_subagent" {
			p.invokedSubagents = true
		}
	}
	if p.limited {
		return
	}
	// ERROR 正文可能保留工具调用元数据；将失败保留在工具上，不要因此终结仍可恢复的回合。
	if step.errorText != "" && (step.toolName != "" || step.call != nil) {
		if step.toolOutput != "" {
			step.toolOutput += "\n"
		}
		step.toolOutput += step.errorText
		step.errorText = ""
		if step.status != 6 {
			step.status = 7
		}
	}
	if !step.userPresent && step.reply == "" && step.thinking == "" && step.errorText == "" && step.toolName == "" && len(step.announced) == 0 && (step.call == nil || step.toolOutput == "") {
		if p.current >= 0 && step.call == nil && !step.unknown {
			turn := &p.turns[p.current]
			if step.status == 6 || step.status == 7 || step.status == 3 && turn.status != 6 && turn.status != 7 {
				turn.status = step.status
				turn.finished = max(turn.finished, step.finished)
			}
		}
		return
	}
	size := len(step.user) + len(step.reply) + len(step.thinking) + len(step.errorText) + len(step.toolName) + len(step.toolInput) + len(step.toolOutput) + len(step.toolPath) + len(step.toolQuery)
	for _, call := range step.announced {
		size += len(call.id) + len(call.name) + len(call.input)
	}
	if step.call != nil {
		size += len(step.call.id) + len(step.call.name) + len(step.call.input)
	}
	if size > acpTurnOutputLimit-p.bytes || len(p.records)+3+len(step.announced) > 4096 {
		p.limited = true
		return
	}
	p.bytes += size
	if step.userPresent || p.current < 0 {
		p.turns = append(p.turns, antigravityTurn{step: index, user: step.userPresent, started: step.started})
		p.current = len(p.turns) - 1
	}
	turn := &p.turns[p.current]
	if turn.started == 0 {
		turn.started = step.started
	}
	if step.userPresent {
		var kept []antigravityMedia
		for _, item := range step.media {
			if item.Skipped {
				kept = append(kept, item)
				continue
			}
			if len(item.Data) > antigravityMaxProjectedMediaBytes-p.mediaBytes {
				p.mediaLimited = true
				kept = append(kept, antigravityMedia{Skipped: true})
				continue
			}
			p.mediaBytes += len(item.Data)
			kept = append(kept, item)
		}
		p.records = append(p.records, antigravityRecord{step: index, owner: p.current, started: step.started, role: "user", kind: "text", text: step.user, media: kept})
	}
	if step.thinking != "" {
		p.records = append(p.records, antigravityRecord{step: index, owner: p.current, started: step.started, role: "assistant", kind: "thinking", text: step.thinking})
	}
	if step.reply != "" {
		p.records = append(p.records, antigravityRecord{step: index, owner: p.current, started: step.started, role: "assistant", kind: "text", text: step.reply})
	}
	for n, value := range step.announced {
		id := value.id
		if id == "" {
			id = fmt.Sprintf("native-step:%d:call:%d", index, n)
		}
		owner, exists := p.toolOwners[id]
		if !exists {
			owner = p.current
			p.toolOwners[id] = owner
		}
		p.records = append(p.records, antigravityRecord{step: index, owner: owner, started: step.started,
			tool: &antigravityToolRecord{id: id, name: value.name, input: value.input, synthetic: value.id == ""}})
	}
	oldToolOwner := false
	if step.toolName != "" || step.call != nil && step.toolOutput != "" {
		name, input, id := step.toolName, step.toolInput, fmt.Sprintf("native-step:%d:tool", index)
		if step.call != nil {
			if step.call.name != "" {
				name = step.call.name
			}
			if step.call.input != "" {
				input = step.call.input
			}
			if step.call.id != "" {
				id = step.call.id
			}
		}
		if name == "" {
			name = "tool"
		}
		if input == "" {
			if step.toolPath != "" {
				b, _ := json.Marshal(map[string]string{"path": step.toolPath})
				input = string(b)
			}
			if step.toolQuery != "" {
				b, _ := json.Marshal(map[string]string{"query": step.toolQuery})
				input = string(b)
			}
		}
		owner, exists := p.toolOwners[id]
		if !exists {
			owner = p.current
			p.toolOwners[id] = owner
		}
		oldToolOwner = owner != p.current
		path := step.toolPath
		if strings.HasPrefix(path, "file://") {
			path = antigravityFileURI(path)
		}
		p.records = append(p.records, antigravityRecord{step: index, owner: owner, started: step.started, finished: step.finished,
			tool: &antigravityToolRecord{id: id, name: name, input: input, output: step.toolOutput, path: path, query: step.toolQuery,
				synthetic: step.call == nil || step.call.id == "", update: true, status: step.status, exitCode: step.exitCode, child: step.child}})
	}
	// 迟到的工具结果只更新原属实体，不改变新回合的终态。
	if oldToolOwner && !step.userPresent && step.reply == "" && step.thinking == "" {
		return
	}
	turn = &p.turns[p.current]
	if step.errorText != "" {
		turn.errorText = step.errorText
		turn.status = 7
	}
	turn.finished = max(turn.finished, step.finished)
	if (step.status == 6 || step.status == 7) && step.toolName == "" && step.call == nil && len(step.announced) == 0 {
		turn.status = step.status
	}
	if step.reply != "" && len(step.announced) == 0 && step.status == 3 && turn.status != 6 && turn.status != 7 {
		turn.status = 3
	}
}

type antigravityMergedTool struct {
	name, input, path string
	hasInput          bool
}

func antigravityCommonImageExt(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	default:
		return false
	}
}

func (p *antigravityProjection) projectUserRecord(record antigravityRecord, protected []string) []chatmodel.Part {
	text := stripACPLibraryPrompt(cleanACPVisible(record.text, protected))
	hasImages := false
	for _, item := range record.media {
		if !item.Skipped {
			hasImages = true
			break
		}
	}
	clean := cleanUserTextBlocks([]string{text}, hasImages)
	out := make([]chatmodel.Part, 0, 1+len(record.media)+len(clean.Files))
	if clean.Text != "" || (len(record.media) == 0 && len(clean.Files) == 0) {
		part := acpTextPart(p.displayID(record.step, record.kind, record.role), record.role, record.kind, "")
		part.Text, part.Timestamp = clean.Text, record.started
		out = append(out, part)
	}
	slotPartIdx := make([]int, len(record.media))
	for slot, item := range record.media {
		if item.Skipped {
			slotPartIdx[slot] = -1
			continue
		}
		slotPartIdx[slot] = len(out)
		out = append(out, chatmodel.Part{
			ID:        p.displayID(record.step, fmt.Sprintf("image:%d", slot), "user"),
			Role:      "user",
			Kind:      "image",
			Text:      "[image]",
			ImageURL:  "data:" + item.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(item.Data),
			Timestamp: record.started,
		})
	}
	// 按原始媒体槽位精确配对附件文件名与本地路径，防止某张图被跳过或无扩展名时发生像素张冠李戴。
	pairedFiles := make([]bool, len(clean.Files))
	if len(record.media) > 0 && len(clean.Files) > 0 {
		var extImgFiles []int
		var extOrNoExtFiles []int
		for i, file := range clean.Files {
			if antigravityCommonImageExt(file.Name) {
				extImgFiles = append(extImgFiles, i)
				extOrNoExtFiles = append(extOrNoExtFiles, i)
			} else if path.Ext(file.Name) == "" {
				extOrNoExtFiles = append(extOrNoExtFiles, i)
			}
		}
		var slotToFile []int
		switch {
		case len(extImgFiles) == len(record.media):
			slotToFile = extImgFiles
		case len(clean.Files) == len(record.media):
			slotToFile = make([]int, len(clean.Files))
			for i := range clean.Files {
				slotToFile[i] = i
			}
		case len(extOrNoExtFiles) == len(record.media):
			slotToFile = extOrNoExtFiles
		}
		for slot, fileIdx := range slotToFile {
			if partIdx := slotPartIdx[slot]; partIdx >= 0 {
				out[partIdx].Name = clean.Files[fileIdx].Name
				out[partIdx].FilePath = clean.Files[fileIdx].FilePath
				pairedFiles[fileIdx] = true
			}
		}
	}
	contextIdx := 0
	for i, file := range clean.Files {
		if pairedFiles[i] {
			continue
		}
		if file.Timestamp == 0 {
			file.Timestamp = record.started
		}
		if file.ID == "" {
			file.ID = p.displayID(record.step, fmt.Sprintf("context:%d", contextIdx), "user")
			contextIdx++
		}
		out = append(out, file)
	}
	if len(out) == 0 {
		part := acpTextPart(p.displayID(record.step, record.kind, record.role), record.role, record.kind, "")
		part.Text, part.Timestamp = "", record.started
		out = append(out, part)
	}
	return out
}

// project 直接将原生 step 投影到公共 Turn/Part，复用统一脱敏函数，不绕道合成 ACP wire 事件。
func (p *antigravityProjection) project(protected []string) ([]chatmodel.Turn, map[string]int64) {
	turns := make([]chatmodel.Turn, len(p.turns))
	boundaries := make(map[string]int64)
	p.steps = make(map[int64]AntigravityHistoryStep)
	p.starts = make(map[string]int64)
	for i, native := range p.turns {
		turn := chatmodel.Turn{ID: p.displayID(native.step, "turn", ""), Backend: chatmodel.BackendAntigravity, NativeHistory: true,
			StartedAt: native.started, FinishedAt: native.finished, Status: chatmodel.StatusInterrupted, Parts: []chatmodel.Part{}, Error: cleanACPVisible(native.errorText, protected)}
		switch native.status {
		case 3:
			turn.Status = chatmodel.StatusCompleted
		case 6:
			turn.Status = chatmodel.StatusStopped
		case 7:
			turn.Status = chatmodel.StatusFailed
		}
		if turn.Status == chatmodel.StatusInterrupted {
			turn.FinishedAt = 0
		}
		turns[i] = turn
		p.starts[turn.ID] = native.step
	}
	tools := make(map[string]antigravityMergedTool)
	toolIDs := make(map[string]string)
	usedToolIDs := make(map[string]bool)
	outputBytes := 0
	for _, record := range p.records {
		turn := &turns[record.owner]
		var parts []chatmodel.Part
		if record.tool == nil {
			if record.role == "user" {
				parts = p.projectUserRecord(record, protected)
			} else {
				part := acpTextPart(p.displayID(record.step, record.kind, record.role), record.role, record.kind, "")
				part.Text, part.Timestamp = cleanACPVisible(record.text, protected), record.started
				parts = []chatmodel.Part{part}
			}
		} else {
			tr := record.tool
			if tr.id == "" || len(tr.id) > 4096 {
				p.limited = true
				break
			}
			merged, exists := tools[tr.id]
			if !exists && len(tools) >= 1024 {
				p.limited = true
				break
			}
			if tr.name != "" {
				merged.name = tr.name
			}
			if tr.input != "" {
				merged.input = tr.input
				merged.hasInput = true
			}
			if tr.path != "" {
				merged.path = tr.path
			}
			tools[tr.id] = merged
			id := toolIDs[tr.id]
			if id == "" {
				if tr.synthetic {
					id = p.displayID(record.step, "tool", tr.id)
				} else {
					id = cleanACPVisible(tr.id, protected)
					if id == "" || usedToolIDs[id] {
						id = p.displayID(record.step, "tool", tr.id)
					}
				}
				toolIDs[tr.id] = id
				usedToolIDs[id] = true
			}
			name := cleanACPVisible(merged.name, protected)
			if name == "" && !tr.update {
				name = ""
			}
			input := name
			if merged.hasInput {
				input = antigravityToolInput(merged.input, protected)
			}
			status := chatmodel.ToolRunning
			if tr.status != 0 {
				status = antigravityToolStatus(tr.status)
			}
			native := &chatmodel.ToolNative{
				Status:   status,
				Path:     cleanACPVisible(merged.path, protected),
				Query:    cleanACPVisible(tr.query, protected),
				ExitCode: tr.exitCode,
			}
			if record.finished >= record.started && record.started != 0 {
				native.DurationMs = record.finished - record.started
			}
			if tr.child != nil {
				native.Kind = "task"
				native.Task = &chatmodel.TaskProgress{ID: cleanACPVisible(tr.child.ID, protected), Summary: cleanACPVisible(tr.child.Summary, protected), AgentType: cleanACPVisible(tr.child.AgentType, protected)}
			}
			parts = []chatmodel.Part{{ID: id, Role: "assistant", Kind: "tool_use", Name: name, Text: input, Timestamp: record.started, Native: native}}
			if tr.update {
				var output []string
				output = append(output, cleanACPVisible(tr.output, protected))
				if tr.child != nil && tr.child.ID != "" {
					output = append(output, "Session: "+cleanACPVisible(tr.child.ID, protected))
				}
				parts = append(parts, chatmodel.Part{ID: id, Role: "tool", Kind: "tool_result", Text: cleanACPVisible(strings.Join(output, "\n"), protected), Timestamp: record.finished, Native: native, Replace: true})
			}
		}
		cost := 0
		for _, part := range parts {
			cost += len(part.Text) + len(part.Name)
		}
		if cost > acpTurnOutputLimit-outputBytes {
			p.limited = true
			break
		}
		newParts := len(parts)
		for _, part := range parts {
			for _, existing := range turn.Parts {
				if existing.ID == part.ID && existing.Kind == part.Kind {
					newParts--
					break
				}
			}
		}
		if newParts > 4096-len(turn.Parts) {
			p.limited = true
			break
		}
		outputBytes += cost
		// A late tool result can update an older bubble after a new user step.
		// Such a step belongs to a later native turn and cannot anchor this one.
		withinTurn := record.owner+1 >= len(p.turns) || record.step < p.turns[record.owner+1].step
		if withinTurn && (record.role == "assistant" || record.tool != nil) {
			turn.ForkMessageID = fmt.Sprintf("step-%d", record.step)
		}
		if record.tool == nil {
			step, exists := p.steps[record.step]
			if !exists {
				step.TurnID = turn.ID
			} else if step.TurnID != turn.ID {
				// 一个 idx 不得成为两个回合的身份依据。
				step.TurnID = ""
			}
			step.Parts = append(step.Parts, parts...)
			p.steps[record.step] = step
		}
		for _, part := range parts {
			if part.Role == "user" && part.Kind == "text" {
				turn.Prompt = part.Text
			}
			if part.Role == "user" && p.turns[record.owner].user && record.step == p.turns[record.owner].step {
				boundaries[turn.ID] = record.step
			}
			if record.tool != nil {
				if _, err := storeACPToolPart(&turn.Parts, part); err != nil {
					p.limited = true
					break
				}
			} else {
				turn.Parts = append(turn.Parts, part)
			}
		}
	}
	for i := range turns {
		turn := &turns[i]
		var reply strings.Builder
		for _, part := range turn.Parts {
			if part.Role == "assistant" && part.Kind == "text" {
				reply.WriteString(part.Text)
			}
		}
		turn.Reply = reply.String()
	}
	return turns, boundaries
}

func antigravityToolStatus(status int) string {
	switch status {
	case 3, 12:
		return chatmodel.ToolCompleted
	case 6:
		return "stopped"
	case 7:
		return chatmodel.ToolFailed
	case 0, 1, 2:
		return chatmodel.ToolRunning
	default:
		return "unknown"
	}
}
