package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

const meetingAgentConfigBodyLimit = 80 * 1024

type meetingWorkflowConfigCatalog struct {
	agentConfigCatalog
	Dependencies chatmodel.AgentConfigSettings `json:"dependencies"`
	Workflow     string                        `json:"workflow"`
	Ready        bool                          `json:"ready"`
	Reason       string                        `json:"reason,omitempty"`
}

// 会议只接受标量配置；精确解码避免重复键、null 和大小写别名绕过选择身份。
func decodeMeetingConfig(decoder *json.Decoder) (chatmodel.AgentConfigSettings, error) {
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, errMeetingNotesSelection
	}
	settings := chatmodel.AgentConfigSettings{}
	for decoder.More() {
		token, err := decoder.Token()
		id, ok := token.(string)
		if err != nil || !ok {
			return nil, errMeetingNotesSelection
		}
		if _, duplicate := settings[id]; duplicate {
			return nil, errMeetingNotesSelection
		}
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return nil, errMeetingNotesSelection
		}
		settings[id] = raw
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return nil, errMeetingNotesSelection
	}
	return normalizeDelegationConfig(settings)
}

func decodeMeetingConfigQuery(raw string) (chatmodel.AgentConfigSettings, error) {
	if len(raw) > meetingAgentConfigBodyLimit {
		return nil, errMeetingNotesSelection
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	settings, err := decodeMeetingConfig(decoder)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errMeetingNotesSelection
	}
	return settings, nil
}

func meetingConfigJSON(settings chatmodel.AgentConfigSettings) string {
	if len(settings) == 0 {
		return "{}"
	}
	body, _ := json.Marshal(settings) // 已通过标量边界验证，RawMessage 均为规范 JSON。
	return string(body)
}

func meetingConfigsEqual(a, b chatmodel.AgentConfigSettings) bool {
	a, err := normalizeDelegationConfig(a)
	if err != nil {
		return false
	}
	b, err = normalizeDelegationConfig(b)
	return err == nil && meetingConfigJSON(a) == meetingConfigJSON(b)
}

func normalizeMeetingOptions(backend chatmodel.Backend, options chatmodel.CodexOptions) (chatmodel.CodexOptions, error) {
	if backend != chatmodel.BackendDSH {
		if len(options.ConfigOptions) != 0 || chatmodel.ValidateCodexOptions(options) != nil {
			return options, errMeetingNotesSelection
		}
		return options, nil
	}
	if chatmodel.ValidateAgentConfigOptions(options) != nil {
		return options, errMeetingNotesSelection
	}
	settings, err := normalizeDelegationConfig(options.ConfigOptions)
	if err != nil {
		return options, errMeetingNotesSelection
	}
	// 实际目录仍按 category 拒绝权限；这里先拒绝已知的原生权限字段。
	if _, present := settings["permission"]; present {
		return options, errMeetingNotesSelection
	}
	options.ConfigOptions = settings
	return options, nil
}

// 工作流目录来自独立 provider owner，不能用持久聊天 Host 的目录作为兜底。
func (a *App) meetingDSHConfig(ctx context.Context, request agent.AgentRequest) (agent.DSHWorkflowCatalog, error) {
	host, ok := a.runner.(interface {
		DSHWorkflowConfigCatalog(context.Context, agent.AgentRequest) (agent.DSHWorkflowCatalog, error)
	})
	if !ok {
		return agent.DSHWorkflowCatalog{}, errMeetingNotesAgent
	}
	catalog, err := host.DSHWorkflowConfigCatalog(ctx, request)
	if err != nil {
		return catalog, err
	}
	if catalog.Source == "" || catalog.Scope == "" || catalog.SourceFingerprint == "" {
		return catalog, errMeetingNotesAgent
	}
	return catalog, nil
}

func (a *App) resolveMeetingDSH(ctx context.Context, request *agent.AgentRequest, expected string) (agent.DSHWorkflowCatalog, error) {
	catalog, err := a.meetingDSHConfig(ctx, *request)
	if err != nil {
		return catalog, err
	}
	if !catalog.Ready || catalog.Fingerprint == "" {
		return catalog, errMeetingNotesSelection
	}
	if expected != "" && expected != catalog.Fingerprint {
		return catalog, errMeetingNotesSelection
	}
	request.Model, request.ReasoningEffort = "", ""
	request.ConfigDefaults = nil
	request.ConfigOptions = mergeAgentConfigChoices(nil, catalog.Resolved)
	request.DSHWorkflowExpectedFingerprint = catalog.Fingerprint
	return catalog, nil
}

// 客户端只见稳定且不敏感的来源身份；权限由原生产会议入口检查。
func meetingCatalogScope(project, meeting, workflow string, catalog agent.DSHWorkflowCatalog) string {
	// 执行 fingerprint 包含当前选择，不能用于会随选项依赖刷新的草稿 scope。
	digest := sha256.Sum256([]byte(strings.Join([]string{project, meeting, workflow, catalog.Source, catalog.Scope, catalog.SourceFingerprint}, "\x00")))
	return hex.EncodeToString(digest[:])
}

func readMeetingChatConfig(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, chat string) (chatmodel.AgentConfigSettings, error) {
	var body string
	err := db.QueryRowContext(ctx, `SELECT body FROM agent_chat_config WHERE chat_id=?`, chat).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeMeetingConfigQuery(body)
}

// Dialogue 沿用旧字段，但新配置必须使用精确的有界对象解码。
func decodeMeetingDialogueRequest(w http.ResponseWriter, r *http.Request) (meetingDialogueRequest, bool) {
	var out meetingDialogueRequest
	if r.Body == nil {
		return out, false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, meetingAgentConfigBodyLimit))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return out, false
	}
	seen := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return out, false
		}
		seen[key] = true
		switch key {
		case "speaker_count":
			err = decoder.Decode(&out.SpeakerCount)
		case "speaker_names":
			err = decoder.Decode(&out.SpeakerNames)
		case "backend":
			err = decoder.Decode(&out.Backend)
		case "model", "reasoning_effort":
			var value *string
			err = decoder.Decode(&value)
			if value == nil {
				return out, false
			}
			if key == "model" {
				out.Model = *value
			} else {
				out.ReasoningEffort = *value
			}
		case "config_options":
			out.ConfigOptions, err = decodeMeetingConfig(decoder)
		default:
			return out, false
		}
		if err != nil {
			return out, false
		}
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return out, false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return out, false
	}
	options, err := normalizeMeetingOptions(out.Backend, chatmodel.CodexOptions{
		Model: out.Model, ReasoningEffort: out.ReasoningEffort, ConfigOptions: out.ConfigOptions,
	})
	out.ConfigOptions = options.ConfigOptions
	return out, seen["backend"] && seen["speaker_count"] && err == nil
}
