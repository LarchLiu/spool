package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

func acpTextPart(id, role, kind, model string) chatmodel.Part {
	part := chatmodel.Part{ID: id, Role: role, Kind: kind, Model: model}
	if role == "assistant" && kind == "text" {
		part.TextOrigin = chatmodel.TextOriginModel
	}
	return part
}

// These bounded projection helpers have no process, registry, callback or storage
// dependencies. Live sessions and native history both enter with SDK typed data.
func mergeACPTool(tools map[string]acp.ToolCall, update acp.ToolCall) (acp.ToolCall, error) {
	if update.ToolCallID == "" || len(update.ToolCallID) > 4096 {
		return acp.ToolCall{}, errors.New("invalid ACP tool ID")
	}
	call, exists := tools[update.ToolCallID]
	if !exists {
		if len(tools) >= 1024 {
			return acp.ToolCall{}, errors.New("too many ACP tools")
		}
		call.ToolCallID = update.ToolCallID
	}
	if update.Title != nil {
		call.Title = update.Title
	}
	if update.Kind != nil {
		call.Kind = update.Kind
	}
	if update.Status != nil {
		call.Status = update.Status
	}
	if update.Content != nil {
		call.Content = update.Content
	}
	if update.Locations != nil {
		call.Locations = update.Locations
	}
	if acpRawProvided(update.RawInput) {
		call.RawInput = update.RawInput
	}
	if acpRawProvided(update.RawOutput) {
		call.RawOutput = update.RawOutput
	}
	if acpRawProvided(update.Meta) {
		call.Meta = update.Meta
	}
	return call, nil
}

func projectACPTool(call acp.ToolCall, id, model string, protected []string) ([]chatmodel.Part, error) {
	status := chatmodel.ToolRunning
	if call.Status != nil {
		switch *call.Status {
		case "pending", "in_progress":
		case "completed":
			status = chatmodel.ToolCompleted
		case "failed":
			status = chatmodel.ToolFailed
		default:
			return nil, errors.New("unknown ACP tool status")
		}
	}
	clean := func(text string) string { return cleanACPVisible(text, protected) }
	name := "Tool"
	if call.Title != nil {
		name = clean(*call.Title)
	}
	native := &chatmodel.ToolNative{Status: status}
	if call.Kind != nil {
		native.Kind = clean(*call.Kind)
	}
	if call.Locations != nil && len(*call.Locations) != 0 {
		native.Path = clean((*call.Locations)[0].Path)
	}
	input := name
	if acpRawProvided(call.RawInput) {
		input = cleanACPJSON(call.RawInput, protected)
	}
	var output []string
	if acpRawProvided(call.RawOutput) {
		output = append(output, cleanACPJSON(call.RawOutput, protected))
	}
	if call.Content != nil {
		for _, item := range *call.Content {
			switch item.Type {
			case "content":
				if item.Content != nil && item.Content.Type == "text" {
					output = append(output, clean(item.Content.Text))
				} else {
					native.OutputIncomplete = true
					output = append(output, "[Unsupported ACP tool content]")
				}
			case "diff":
				before, kind := "", "create"
				if item.OldText != nil {
					before, kind = *item.OldText, "write"
				}
				output = append(output, clean(fmt.Sprintf("--- %s\n[before]\n%s\n[after]\n%s", item.Path, before, item.NewText)))
				native.Files = append(native.Files, chatmodel.ToolFile{Path: clean(item.Path), Kind: kind})
			case "session":
				output = append(output, "Session: "+clean(item.SessionID))
			case "terminal":
				native.OutputIncomplete = true
				output = append(output, "[ACP terminal output is unavailable]")
			default:
				native.OutputIncomplete = true
				output = append(output, "[Unsupported ACP tool content]")
			}
		}
	}
	parts := []chatmodel.Part{{ID: id, Role: "assistant", Kind: "tool_use", Name: name, Text: input, Model: model, Native: native}}
	if len(output) != 0 || status != chatmodel.ToolRunning || call.Content != nil || acpRawProvided(call.RawOutput) {
		parts = append(parts, chatmodel.Part{ID: id, Role: "tool", Kind: "tool_result", Text: clean(strings.Join(output, "\n")), Native: native, Replace: true})
	}
	return parts, nil
}

func storeACPToolPart(parts *[]chatmodel.Part, part chatmodel.Part) (AgentEvent, error) {
	for i := range *parts {
		if (*parts)[i].ID == part.ID && (*parts)[i].Kind == part.Kind {
			(*parts)[i] = part
			part.Replace = true
			kind := "tool"
			if part.Kind == "tool_result" {
				kind = "part"
			}
			return AgentEvent{Type: kind, Part: &part}, nil
		}
	}
	if len(*parts) >= 4096 {
		return AgentEvent{}, errors.New("too many ACP transcript parts")
	}
	*parts = append(*parts, part)
	return AgentEvent{Type: "part", Part: &part}, nil
}

// A complete content snapshot still may end with a protected prefix. Redaction
// spans blocks and also updates Raw so marshaling cannot restore hidden text.
func projectACPContent(content *[]acp.ContentBlock, protected []string) (*[]acp.ContentBlock, string, error) {
	if content == nil {
		return nil, "", nil
	}
	blocks := append([]acp.ContentBlock(nil), (*content)...)
	stream := acpTextStream{}
	lastText := -1
	for i := range blocks {
		if blocks[i].Type == "text" {
			blocks[i].Text = stream.redact(blocks[i].Text, protected)
			lastText = i
		}
	}
	if stream.pending != "" && lastText >= 0 {
		blocks[lastText].Text += "[redacted]"
	}
	var text strings.Builder
	for i := range blocks {
		block := &blocks[i]
		if block.Type != "text" {
			text.WriteString("[Unsupported ACP message content]")
			continue
		}
		if len(block.Raw) != 0 {
			var fields map[string]json.RawMessage
			if json.Unmarshal(block.Raw, &fields) != nil {
				return nil, "", errors.New("ACP message content cannot be projected")
			}
			fields["text"], _ = json.Marshal(block.Text)
			var err error
			block.Raw, err = json.Marshal(fields)
			if err != nil {
				return nil, "", errors.New("ACP message content cannot be projected")
			}
		}
		text.WriteString(block.Text)
	}
	return &blocks, cleanACPVisible(text.String(), protected), nil
}

func projectACPMessage(message acp.SessionMessageSnapshot, id string, protected []string) (acp.SessionMessageSnapshot, chatmodel.Part, error) {
	b, err := json.Marshal(message)
	if err != nil {
		return acp.SessionMessageSnapshot{}, chatmodel.Part{}, errors.New("ACP message cannot be projected")
	}
	b = sanitizeACPJSON(b, protected)
	var visible acp.SessionMessageSnapshot
	if json.Unmarshal(b, &visible) != nil {
		return visible, chatmodel.Part{}, errors.New("ACP message cannot be projected")
	}
	content, text, err := projectACPContent(visible.Content, protected)
	if err != nil {
		return visible, chatmodel.Part{}, err
	}
	visible.Content = content
	part := acpTextPart(id, "assistant", "text", "")
	part.Text, part.Replace = redactACPDiagnostic(text, protected), true
	if visible.SenderSessionID != nil {
		part.Name = redactACPDiagnostic(*visible.SenderSessionID, protected)
	}
	return visible, part, nil
}

func projectACPTaskPart(task *liveTask, part chatmodel.Part) {
	if part.Kind == "text" || part.Kind == "thinking" {
		text := part.Text
		for _, step := range task.steps {
			if step.ID == part.ID {
				text = step.Text + text
				break
			}
		}
		text = chatmodel.Clip(text, taskStepBytes)
		task.progress.Summary = text
		task.step(chatmodel.TaskStep{ID: part.ID, Kind: chatmodel.TaskStepMessage, Text: text})
	} else if part.Kind == "tool_use" || part.Kind == "tool_result" {
		status := ""
		if part.Native != nil {
			status = part.Native.Status
		}
		if part.Kind == "tool_use" {
			task.tool(part.ID, part.Name)
		}
		task.step(chatmodel.TaskStep{ID: part.ID, Kind: "tool", Name: part.Name, Text: part.Text, Status: status})
	}
}
