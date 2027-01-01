package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

const maxStderrBytes = 8 * 1024

type AgentRequest struct {
	ChatID string
	TurnID string // application turn ID, distinct from the provider's turn ID
	// InputID 是宿主续接输入身份，不改变应用 TurnID，也不由公共请求指定。
	InputID string `json:"-"`
	// DSHNoTools 为宿主只读工作流禁用全部原生工具，普通持久历史仍可保留。
	DSHNoTools bool `json:"-"`
	// DSHWorkflowExpectedFingerprint 由宿主绑定工作流配置代际，不能由公共请求指定。
	DSHWorkflowExpectedFingerprint string `json:"-"`
	Backend                        chatmodel.Backend
	Binary                         string
	WorkingDirectory               string
	WritableDirectories            []string
	NativeSessionID                string
	NativeSessionPath              string
	// FreshSession 仅由合法恢复桥设置，不回落宿主缓存的旧原生会话。
	FreshSession bool `json:"-"`
	// ForkThroughTurn is an inclusive native turn identity (agy: a verified AIR
	// message ID). Empty forks all history.
	ForkThroughTurn string
	Prompt          string
	Model           string
	ReasoningEffort string
	PermissionMode  string
	ConfigOptions   chatmodel.AgentConfigSettings
	// ConfigDefaults 是聊天已保存的覆盖；仅这些继承项允许按真实 schema 自动修复。
	ConfigDefaults chatmodel.AgentConfigSettings
	// PersistConfig 标记非 Prepare 回合中的显式 ConfigOptions 将写入聊天配置，
	// 协调时需按新 schema 清理不再兼容的旧继承项。
	PersistConfig bool `json:"-"`
	// ReuseIdleProcess 允许仅改配置（POST /agent/config）复用当前已有空闲进程，
	// 不因 MCP／Library 差异冷重启或强制 session/load，也不放宽显式 Prepare 的清空语义。
	ReuseIdleProcess bool `json:"-"`
	// ReconcileConfig 在配置和准入检查成功后、prompt 前持久化失效继承项。
	ReconcileConfig func(context.Context, []string) error
	// 仅由准备／配置入口设置，不能通过公共请求选择。
	prepareOnly      bool
	acpOperation     func(context.Context, *acpProcess) error
	ACPNativeCommand string `json:"-"`
	Attachments      []chatmodel.AgentAttachment
	Files            []chatmodel.AgentAttachment
	Approve          chatmodel.ApprovalHandler
	// SummaryOnly uses a fresh, non-persistent session with no write grants.
	SummaryOnly bool
	// NotesOnly summarizes an untrusted transcript in a fresh, restricted
	// session. Native history remains available for the read-only review chat.
	// It requires StageReadOnly and ReapAfterTurn, with no grants or attachments.
	NotesOnly bool
	// DialogueReview and EphemeralNotes use NotesOnly isolation without native
	// history. DialogueReview uses a separate correction schema.
	DialogueReview bool
	EphemeralNotes bool
	// WorkReview 使用独立的新 Codex 无工具执行，只审核宿主绑定的候选正文。
	WorkReview bool `json:"-"`
	// BeforeTranscript optionally rechecks authorization immediately before
	// submitting input after CLI initialization. It is required for NotesOnly.
	BeforeTranscript func(context.Context) error
	// MeetingReceiver is the confirmed Codex inference endpoint for an isolated
	// meeting turn. It is never inferred from a model ID or sent to a client.
	MeetingReceiver string
	SystemPrompt    string
	// StageReadOnly is an enforced provider policy for independent task review.
	// Adapters that cannot implement it must reject the request before execution.
	StageReadOnly bool
	// ReapAfterTurn makes Run wait for provider cleanup even on success.
	ReapAfterTurn bool
	MCP           *MCPServer
	// Library 只在普通项目会话中启用，不安装到原生配置。
	Library library.Runtime
	// RestrictHostWrites 在整个回合内收紧固定只读约束，不能解除。
	RestrictHostWrites func()
	// SetHostPlanning 仅由受信 connector 的当前原生会话状态调用。
	// 退出 plan 只解除动态规划限制，不授予额外权限或解除固定只读约束。
	SetHostPlanning func(bool)
}

func (request AgentRequest) restrictHostWrites() {
	if request.RestrictHostWrites != nil {
		request.RestrictHostWrites()
	}
}

func (request AgentRequest) setHostPlanning(planning bool) {
	if request.StageReadOnly || request.SummaryOnly || request.NotesOnly {
		request.restrictHostWrites()
	}
	if request.SetHostPlanning != nil {
		request.SetHostPlanning(planning)
	} else if planning {
		// 保留没有动态状态回调的调用者原有单向限制。
		request.restrictHostWrites()
	}
}

func (request AgentRequest) ephemeralMeetingSession() bool {
	return request.DialogueReview || request.EphemeralNotes || request.WorkReview
}

// validateMeetingNotesRequest also runs before choosing a provider process.
func validateMeetingNotesRequest(request AgentRequest) error {
	ephemeral := request.ephemeralMeetingSession()
	if request.WorkReview && (request.Backend != chatmodel.BackendCodex || request.DialogueReview || request.EphemeralNotes || request.MeetingReceiver != "") {
		return fmt.Errorf("work review requires a fresh isolated Codex execution; no message was sent")
	}
	if request.MeetingReceiver != "" && (!request.NotesOnly || request.Backend != chatmodel.BackendCodex || !ValidCodexMeetingReceiver(request.MeetingReceiver)) {
		return errCodexMeetingReceiver
	}
	if request.DialogueReview && request.EphemeralNotes || ephemeral && !request.NotesOnly || request.NotesOnly && request.BeforeTranscript == nil {
		return fmt.Errorf("meeting processing requires notes-only isolation and a transcript authorization check; no message was sent")
	}
	if request.NotesOnly && (!request.Backend.Valid() || !request.StageReadOnly || !request.ReapAfterTurn ||
		request.SummaryOnly || request.SystemPrompt == "" || request.NativeSessionID != "" || request.NativeSessionPath != "" ||
		request.MCP != nil || libraryRuntimeKey(AgentRequest{Library: request.Library}) != "" || len(request.WritableDirectories) != 0 || len(request.Attachments) != 0 || len(request.Files) != 0 ||
		!json.Valid([]byte(request.Prompt))) {
		return fmt.Errorf("meeting notes require a fresh, isolated agent session and transcript JSON; no message was sent")
	}
	return nil
}

func (request AgentRequest) checkBeforeTranscript(ctx context.Context) error {
	if request.BeforeTranscript != nil {
		if err := request.BeforeTranscript(ctx); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// MCPServer is an application-owned local capability. Its token stays the same
// for a chat's user across turns, so the persistent CLI is not restarted for
// each message; the application honors it only while that user's turn runs. It
// is not persisted to the user's CLI configuration or provider transcript.
type MCPServer struct{ URL, Token string }

// AgentEvent types: session, turn, model, delta, message, retract, part,
// activity, compaction, tool (a call already shown, now with its outcome),
// steered (the model is about to see a steering message) and unsteered (the
// provider gave a steering message up; the model will not see it).
type AgentEvent struct {
	Type string `json:"type"`
	// SteerID names the message of a steered or unsteered event.
	SteerID         string          `json:"steer_id,omitempty"`
	Compacting      bool            `json:"compacting,omitempty"`
	TurnID          string          `json:"turn_id,omitempty"`
	Text            string          `json:"text,omitempty"`
	SessionID       string          `json:"session_id,omitempty"`
	Model           string          `json:"model,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
	Part            *chatmodel.Part `json:"part,omitempty"`
	RetractedIDs    []string        `json:"retracted_ids,omitempty"`
	// WorkingDirectory is an internal locator hint on session events, not a
	// change to the directory or permissions used to launch the agent.
	WorkingDirectory string `json:"-"`
	// Verified Codex receiver carried on the session event for this live turn.
	MeetingReceiver string `json:"-"`
	// ACPState 仅用于内部 ACP 元信息，不进入公共事件 JSON。
	ACPState *ACPStateSnapshot `json:"-"`
	// AgentState 供原生 API 适配器传递配置状态，不暴露宿主绑定。
	AgentState *chatmodel.AgentState `json:"-"`
	// History 在原生 surface 替换后传递完整基线，供执行层同步已显示的历史。
	History *DSHHistory `json:"-"`
}

type AgentResult struct {
	// Final DSH journal evidence also survives cancellation of live callbacks.
	DSHHistoryState *chatmodel.DSHHistoryState `json:"-"`
	// DSHInputNotSubmitted 确认普通原生回合没有尝试提交输入；不是可自动重试的凭据。
	DSHInputNotSubmitted bool `json:"-"`
	// NativeTurnIDs is the ordered set proven to belong to this operation.
	NativeTurnIDs []string `json:"-"`
	// SteeringEvents retains definitive input settlements even if cancellation
	// made the live callback reject them. Apply idempotently by SteerID.
	SteeringEvents  []AgentEvent `json:"-"`
	TurnID          string
	SessionID       string
	Model           string
	ReasoningEffort string
	PermissionMode  string
	Text            string
	Activities      []string
	Parts           []chatmodel.Part
	// PartsFinal 表示 Parts 是完整终态输出，包含实时回调可能拒收的结算结果。
	// 消费方应优先采用它，而不是累积的实时输出；false 保留原来的增量契约。
	PartsFinal bool `json:"-"`
	// Steered counts the steering messages the model took in. A provider may
	// record one as a turn of its own, so the native session holds up to that
	// many turns after the one this request began.
	Steered int
	// ACPState 仅用于内部 ACP 元信息，不进入公共结果 JSON。
	ACPState *ACPStateSnapshot `json:"-"`
	// AgentState 供原生 API 适配器传递配置状态，不暴露宿主绑定。
	AgentState *chatmodel.AgentState `json:"-"`
	// CommandResult 携带已确认的原生命令回执（如 DSH goal 终态或无回合编辑结果），不进入公共 JSON。
	CommandResult *DSHCommandResult `json:"-"`
}

type AgentRunner interface {
	Binary(chatmodel.Backend) (string, error)
	Run(context.Context, AgentRequest, func(AgentEvent) error) (AgentResult, error)
}

func (r *CLIRunner) Binary(backend chatmodel.Backend) (string, error) {
	if !backend.Native() {
		return "", fmt.Errorf("unsupported native agent backend")
	}
	r.mu.Lock()
	override := r.binaryOverrides[backend]
	r.mu.Unlock()
	if override != "" {
		path, err := exec.LookPath(override)
		if err != nil {
			return "", fmt.Errorf("configured %s executable is unavailable: %w", backend, err)
		}
		return path, nil
	}
	variable := "SPOOL_CODEX_BIN"
	name := "codex"
	if backend == chatmodel.BackendClaude {
		variable = "SPOOL_CLAUDE_BIN"
		name = "claude"
	}
	if override := strings.TrimSpace(os.Getenv(variable)); override != "" {
		if path, err := exec.LookPath(override); err == nil {
			return path, nil
		}
		return "", fmt.Errorf("%s points to an executable that cannot be found: %s", variable, override)
	}
	if path, err := exec.LookPath(name); err == nil {
		return path, nil
	}
	for _, candidate := range commonAgentPaths(name) {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%s CLI is not installed or is not available on PATH", name)
}

func commonAgentPaths(name string) []string {
	home, _ := os.UserHomeDir()
	paths := []string{
		filepath.Join(home, ".local", "bin", name),
		filepath.Join(home, ".cargo", "bin", name),
		filepath.Join(home, ".npm-global", "bin", name),
		filepath.Join("/opt/homebrew/bin", name),
		filepath.Join("/usr/local/bin", name),
	}
	if appdata := os.Getenv("APPDATA"); appdata != "" {
		paths = append(paths, filepath.Join(appdata, "npm", name+".cmd"))
	}
	return paths
}

// WorkingDirectory resolves and validates an existing project directory.
func WorkingDirectory(directory string) (string, error) {
	if directory == "" {
		directory = "."
	}
	abs, err := filepath.Abs(directory)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("agent working directory is not a directory: %s", resolved)
	}
	return resolved, nil
}

func readJSONLines(reader io.Reader, use func([]byte) error) error {
	buffer := bufio.NewReaderSize(reader, 64*1024)
	for {
		line, err := buffer.ReadBytes('\n')
		if len(line) > 0 {
			if useErr := use(line); useErr != nil {
				return useErr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func codexActivity(item map[string]any) string {
	if item == nil {
		return ""
	}
	kind := codexItemKind(item)
	switch kind {
	case "commandexecution", "localshellcall":
		command := codexCommandText(item)
		if command == "" {
			command = "command"
		}
		return "Ran " + chatmodel.Clip(command, 220)
	case "filechange":
		return "Updated workspace files"
	default:
		if title := stringValue(item["title"]); title != "" {
			return chatmodel.Clip(title, 240)
		}
		return "Working with " + kind
	}
}

func codexItemKind(item map[string]any) string {
	value := strings.ToLower(stringValue(item["type"]))
	return strings.NewReplacer("_", "", "-", "").Replace(value)
}

func stringValues(values []any, separator string) string {
	items := make([]string, 0, len(values))
	for _, value := range values {
		if text := stringValue(value); text != "" {
			items = append(items, text)
		}
	}
	return strings.Join(items, separator)
}

func codexCommandText(item map[string]any) string {
	if command := stringValue(item["command"]); command != "" {
		return command
	}
	if values, ok := item["command"].([]any); ok {
		return codexCommandArgs(values)
	}
	if action, ok := item["action"].(map[string]any); ok {
		if command := stringValue(action["command"]); command != "" {
			return command
		}
		if values, ok := action["command"].([]any); ok {
			return codexCommandArgs(values)
		}
	}
	return ""
}

// Keep argv boundaries when showing native command events as shell text, so
// a shell's -c script can still be recognized by the activity classifier.
func codexCommandArgs(values []any) string {
	args := make([]string, 0, len(values))
	for _, value := range values {
		arg, ok := value.(string)
		if !ok {
			continue
		}
		quoted := arg == ""
		for _, char := range arg {
			if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-", char) {
				quoted = true
				break
			}
		}
		if quoted {
			arg = "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
		}
		args = append(args, arg)
	}
	return strings.Join(args, " ")
}

func codexTranscriptPart(item map[string]any, model string) chatmodel.Part {
	parts := codexTranscriptParts(item, model)
	if len(parts) > 0 {
		return parts[0]
	}
	kind := stringValue(item["type"])
	return chatmodel.Part{
		Role:  "assistant",
		Kind:  "tool_use",
		Name:  kind,
		Model: model,
		Text:  codexActivity(item),
	}
}

// codexTranscriptParts accepts both app-server items and native rollout items.
// Keeping the conversion here makes the stored transcript independent of the
// agent protocol used to produce it.
func codexTranscriptParts(item map[string]any, model string) []chatmodel.Part {
	if codexCompactionItem(item) {
		return nil
	}
	if parts, ok := codexToolParts(item, model); ok {
		return parts
	}
	kind := codexItemKind(item)
	switch kind {
	case "message":
		role := stringValue(item["role"])
		if role != "user" && role != "assistant" {
			return nil
		}
		content, _ := item["content"].([]any)
		parts := make([]chatmodel.Part, 0, len(content))
		for _, value := range content {
			block, _ := value.(map[string]any)
			blockType := stringValue(block["type"])
			text := stringValue(block["text"])
			switch blockType {
			case "input_text", "output_text", "text":
				if text != "" {
					part := transcriptTextPart(role, text, model)
					if role == "assistant" {
						part.ID, part.Phase = stringValue(item["id"]), stringValue(item["phase"])
					}
					parts = append(parts, part)
				}
			case "image", "input_image":
				parts = append(parts, transcriptModelPart(chatmodel.Part{Role: role, Kind: "image", Text: "[image]", ImageURL: nativeImageURL(stringValue(block["image_url"]))}, model))
			}
		}
		if role == "user" {
			return projectUserParts(parts)
		}
		return parts
	case "reasoning":
		summary, _ := item["summary"].([]any)
		if len(summary) == 0 {
			summary, _ = item["summary_text"].([]any)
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
		if len(text) == 0 {
			if content, ok := item["content"].([]any); ok {
				for _, value := range content {
					// App-server content is a string array; rollout content uses
					// typed text blocks. Both carry the body when no summary exists.
					if value, ok := value.(string); ok {
						if value != "" {
							text = append(text, value)
						}
						continue
					}
					block, _ := value.(map[string]any)
					for _, key := range []string{"text", "reasoning_text", "summary_text"} {
						if value := stringValue(block[key]); value != "" {
							text = append(text, value)
							break
						}
					}
				}
			}
		}
		if len(text) == 0 {
			return nil
		}
		return []chatmodel.Part{transcriptModelPart(chatmodel.Part{ID: stringValue(item["id"]), Role: "assistant", Kind: "thinking", Text: strings.Join(text, "\n\n")}, model)}
	case "functioncall":
		return []chatmodel.Part{{ID: stringValue(item["call_id"]), Role: "assistant", Kind: "tool_use", Name: stringValue(item["name"]), Text: prettyJSONText(stringValue(item["arguments"])), Model: model}}
	case "customtoolcall":
		return []chatmodel.Part{{ID: stringValue(item["call_id"]), Role: "assistant", Kind: "tool_use", Name: stringValue(item["name"]), Text: stringValue(item["input"]), Model: model}}
	case "localshellcall":
		return []chatmodel.Part{{ID: codexLocalShellID(item), Role: "assistant", Kind: "tool_use", Name: "shell", Text: codexCommandText(item), Model: model}}
	case "imageview":
		if path := stringValue(item["path"]); path != "" {
			input, _ := json.Marshal(map[string]string{"path": path})
			return []chatmodel.Part{{ID: stringValue(item["id"]), Role: "assistant", Kind: "tool_use", Name: "view_image", Text: string(input), Model: model}}
		}
		return nil
	case "functioncalloutput", "customtoolcalloutput":
		return []chatmodel.Part{{ID: stringValue(item["call_id"]), Role: "tool", Kind: "tool_result", Text: codexTranscriptOutput(item["output"]), Images: codexToolImages(item["output"])}}
	default:
		return nil
	}
}

// A local shell call's output names it by call_id, like any function call; the
// item's own id is only a fallback for a record without one.
func codexLocalShellID(item map[string]any) string {
	if id := stringValue(item["call_id"]); id != "" {
		return id
	}
	return stringValue(item["id"])
}

func codexCommandOutput(item map[string]any) string {
	for _, key := range []string{"aggregated_output", "aggregatedOutput", "formatted_output", "formattedOutput"} {
		if text := codexTranscriptOutput(item[key]); text != "" {
			return text
		}
	}
	var output []string
	for _, key := range []string{"stdout", "stderr"} {
		if text := codexTranscriptOutput(item[key]); text != "" {
			output = append(output, text)
		}
	}
	if len(output) > 0 {
		return strings.Join(output, "\n")
	}
	for _, key := range []string{"output", "result"} {
		if text := codexTranscriptOutput(item[key]); text != "" {
			return text
		}
	}
	return ""
}

// codexFileChangeDiff is a file change as one unified diff of all its files.
func codexFileChangeDiff(item map[string]any) string {
	var diffs []string
	for _, change := range codexFileChanges(item) {
		if change.diff != "" {
			diffs = append(diffs, change.diff)
		}
	}
	if len(diffs) > 0 {
		return strings.Join(diffs, "\n")
	}
	// Older records carry one combined patch instead of per-file changes.
	if diff := stringValue(item["diff"]); diff != "" {
		return diff
	}
	return stringValue(item["patch"])
}

func transcriptTextPart(role, text, model string) chatmodel.Part {
	part := chatmodel.Part{Role: role, Kind: "text", Text: text}
	if role == "assistant" {
		part.TextOrigin = chatmodel.TextOriginModel
	}
	return transcriptModelPart(part, model)
}

func transcriptModelPart(part chatmodel.Part, model string) chatmodel.Part {
	if part.Role == "assistant" {
		part.Model = model
	}
	return part
}

func prettyJSONText(text string) string {
	if text == "" || len(text) > 4000 {
		return text
	}
	var formatted bytes.Buffer
	if json.Indent(&formatted, []byte(text), "", "  ") == nil {
		return formatted.String()
	}
	return text
}

func codexTranscriptOutput(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	if values, ok := value.([]any); ok {
		var output []string
		for _, item := range values {
			if text := codexTranscriptOutput(item); text != "" {
				output = append(output, text)
			}
		}
		return strings.Join(output, "\n")
	}
	if object, ok := value.(map[string]any); ok {
		switch stringValue(object["type"]) {
		case "input_image", "output_image", "image":
			return "[image]"
		}
		for _, key := range []string{"content", "output", "text", "aggregated_output", "aggregatedOutput", "stdout", "stderr"} {
			if text := codexTranscriptOutput(object[key]); text != "" {
				return text
			}
		}
	}
	encoded, err := json.Marshal(value)
	if err != nil || string(encoded) == "null" {
		return ""
	}
	return string(encoded)
}

func codexToolImages(value any) []string {
	var images []string
	switch value := value.(type) {
	case []any:
		for _, block := range value {
			images = append(images, codexToolImages(block)...)
		}
	case map[string]any:
		switch stringValue(value["type"]) {
		case "input_image", "output_image", "image":
			if url := nativeImageURL(stringValue(value["image_url"])); url != "" {
				images = append(images, url)
			}
		default:
			for _, key := range []string{"content", "output"} {
				images = append(images, codexToolImages(value[key])...)
			}
		}
	}
	return images
}

func claudeToolResultPart(item map[string]any) chatmodel.Part {
	parts := claudeTranscriptParts("user", []any{map[string]any{
		"type": "tool_result", "content": item["content"], "tool_use_id": item["tool_use_id"], "is_error": item["is_error"],
	}}, "")
	if len(parts) > 0 {
		return parts[0]
	}
	return chatmodel.Part{}
}

func claudeToolUsePart(item map[string]any, model string) chatmodel.Part {
	parts := claudeTranscriptParts("assistant", []any{item}, model)
	if len(parts) > 0 {
		return parts[0]
	}
	return chatmodel.Part{}
}

func claudeTranscriptParts(role string, content any, model string) []chatmodel.Part {
	if role == "user" {
		if command := claudeCommandInput(content); command != "" {
			content = command
		}
	}
	if text, ok := content.(string); ok {
		parts := []chatmodel.Part{transcriptTextPart(role, text, model)}
		if role == "user" {
			return projectUserParts(parts)
		}
		return parts
	}
	blocks, _ := content.([]any)
	parts := make([]chatmodel.Part, 0, len(blocks))
	for _, value := range blocks {
		block, _ := value.(map[string]any)
		switch stringValue(block["type"]) {
		case "text":
			if text := stringValue(block["text"]); text != "" {
				parts = append(parts, transcriptTextPart(role, text, model))
			}
		case "thinking":
			if text := stringValue(block["thinking"]); text != "" {
				parts = append(parts, transcriptModelPart(chatmodel.Part{Role: role, Kind: "thinking", Text: text}, model))
			}
		case "tool_use":
			if role == "assistant" {
				name := stringValue(block["name"])
				text := ""
				if input, ok := block["input"]; ok && input != nil {
					if encoded, err := json.MarshalIndent(input, "", "  "); err == nil && string(encoded) != "null" {
						text = string(encoded)
					}
				}
				parts = append(parts, chatmodel.Part{ID: stringValue(block["id"]), Role: role, Kind: "tool_use", Name: name, Model: model, Text: text})
			}
		case "tool_result":
			var text string
			var images []string
			switch result := block["content"].(type) {
			case string:
				text = result
			case []any:
				var content []string
				for _, resultBlock := range result {
					entry, _ := resultBlock.(map[string]any)
					switch stringValue(entry["type"]) {
					case "text":
						if value := stringValue(entry["text"]); value != "" {
							content = append(content, value)
						}
					case "image":
						content = append(content, "[image]")
						source, _ := entry["source"].(map[string]any)
						if source["type"] == "base64" {
							if url := nativeImageURL("data:" + stringValue(source["media_type"]) + ";base64," + stringValue(source["data"])); url != "" {
								images = append(images, url)
							}
						}
					}
				}
				text = strings.Join(content, "\n")
			}
			if text != "" || block["is_error"] != nil {
				part := chatmodel.Part{ID: stringValue(block["tool_use_id"]), Role: "tool", Kind: "tool_result", Text: text, Images: images}
				if failed, ok := block["is_error"].(bool); ok {
					part.Native = &chatmodel.ToolNative{Status: chatmodel.ToolCompleted}
					if failed {
						part.Native.Status = chatmodel.ToolFailed
					}
				}
				parts = append(parts, part)
			}
		case "image":
			source, _ := block["source"].(map[string]any)
			url := ""
			if source["type"] == "base64" {
				url = nativeImageURL("data:" + stringValue(source["media_type"]) + ";base64," + stringValue(source["data"]))
			}
			parts = append(parts, transcriptModelPart(chatmodel.Part{Role: role, Kind: "image", Text: "[image]", ImageURL: url}, model))
		}
	}
	if role == "user" {
		return projectUserParts(parts)
	}
	return parts
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}

func nestedString(value map[string]any, keys ...string) string {
	var current any = value
	for _, key := range keys {
		object, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current = object[key]
	}
	return stringValue(current)
}

func processError(name string, err error, stderr string) error {
	detail := strings.TrimSpace(stderr)
	if detail != "" {
		return fmt.Errorf("%s exited with an error: %s", name, chatmodel.Clip(detail, maxStderrBytes))
	}
	return fmt.Errorf("%s exited with an error: %w", name, err)
}

func contextError(ctx context.Context) error {
	err := context.Cause(ctx)
	if err == context.DeadlineExceeded {
		return fmt.Errorf("agent timed out: %w", err)
	}
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("agent stopped; no result was imported: %w", err)
	}
	return err
}

type limitedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(data []byte) (int, error) {
	n := len(data)
	remaining := b.limit - b.Len()
	if remaining > 0 {
		if len(data) > remaining {
			data = data[:remaining]
		}
		_, _ = b.Buffer.Write(data)
	}
	return n, nil
}

// Never turn native local paths or arbitrary URLs into browser image fetches.
func nativeImageURL(value string) string {
	for _, kind := range []string{"png", "jpeg", "gif", "webp"} {
		if strings.HasPrefix(value, "data:image/"+kind+";base64,") {
			return value
		}
	}
	return ""
}
