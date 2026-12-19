package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

const (
	dshCodeModeMCPServerName       = "spool_code_mode"
	dshCodeModeMCPResourceRevision = "code-mode-v1"
)

// buildDSHCodeModeMCPSpec 将 Spool 内置 Code Mode MCP 服务规格转换为 DSH session-scoped 挂载规格。
// CredentialRevision 使用 token 的 SHA-256 十六进制摘要，避免在日志或状态视图中出现明文凭据。
func buildDSHCodeModeMCPSpec(mcp *MCPServer) (DSHMCPServerSpec, error) {
	if mcp == nil {
		return DSHMCPServerSpec{}, errors.New("DSH code mode MCP configuration is nil")
	}
	endpoint := strings.TrimSpace(mcp.URL)
	token := strings.TrimSpace(mcp.Token)
	if endpoint == "" || token == "" {
		return DSHMCPServerSpec{}, errors.New("DSH code mode MCP requires non-empty url and token")
	}
	sum := sha256.Sum256([]byte(token))
	spec := DSHMCPServerSpec{
		ServerName:         dshCodeModeMCPServerName,
		Transport:          "streamable-http",
		URL:                endpoint,
		Headers:            map[string]string{"Authorization": "Bearer " + token},
		ToolLoading:        "eager",
		ResourceRevision:   dshCodeModeMCPResourceRevision,
		CredentialRevision: hex.EncodeToString(sum[:]),
	}
	if err := validateDSHMCPServerSpec(spec); err != nil {
		return DSHMCPServerSpec{}, err
	}
	return spec, nil
}

// dshDesiredMCPSpecs 组合本次 DSH 回合需要挂载的全部 session-scoped MCP 服务规格。
// 内置 Spool Code Mode（当 q.MCP != nil 时）与额外资源（如 4B 的 Library MCP）在此统一去重校验。
func dshDesiredMCPSpecs(q AgentRequest, extra []DSHMCPServerSpec) ([]DSHMCPServerSpec, error) {
	specs := make([]DSHMCPServerSpec, 0, 1+len(extra))
	seen := make(map[string]struct{}, 1+len(extra))
	if q.MCP != nil {
		spec, err := buildDSHCodeModeMCPSpec(q.MCP)
		if err != nil {
			return nil, err
		}
		specs = append(specs, spec)
		seen[spec.ServerName] = struct{}{}
	}
	for _, spec := range extra {
		if err := validateDSHMCPServerSpec(spec); err != nil {
			return nil, err
		}
		name := strings.TrimSpace(spec.ServerName)
		if _, dup := seen[name]; dup {
			return nil, &DSHMCPBridgeError{
				Code:    "duplicate_server",
				Message: fmt.Sprintf("duplicate serverName %q", name),
			}
		}
		seen[name] = struct{}{}
		specs = append(specs, spec)
	}
	return specs, nil
}

// 卸载在插件的 session 队列中排在同步后；必须涵盖所有尚未结束的启动预算。
// 基础预算还覆盖默认关闭操作，调用者的取消不会缩短安全清理期限。
func dshBridgeCleanupTimeout(specs []DSHMCPServerSpec) time.Duration {
	budget := dshBridgeDefaultCallTimeout
	for _, spec := range specs {
		startup := spec.StartupTimeoutMs
		if startup == 0 {
			startup = 15000
		}
		budget += time.Duration(startup)*time.Millisecond + time.Duration(spec.CloseTimeoutMs)*time.Millisecond
	}
	return budget
}

// dshPermissionValueIsPlan 判断 DSH 权限预设值是否处于计划／只读限制状态。
func dshPermissionValueIsPlan(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "plan", "read-only":
		return true
	default:
		return false
	}
}

// dshPermissionIsPlan 基于 DSH 实时 configOptions（优先）或动态设置判断当前权限是否为计划／只读状态。
func dshPermissionIsPlan(options []chatmodel.AgentConfigOption, settings chatmodel.AgentConfigSettings) bool {
	for _, option := range options {
		if option.Category != "permission" && option.ID != "permission" {
			continue
		}
		if current, ok := option.CurrentValue.(string); ok && strings.TrimSpace(current) != "" {
			return dshPermissionValueIsPlan(current)
		}
	}
	if raw, ok := settings["permission"]; ok && len(raw) > 0 {
		if value, err := dshConfigString(raw); err == nil {
			return dshPermissionValueIsPlan(value)
		}
	}
	return false
}

// dshRecordsPlanModeActive 按 DSH 原生 journal 折叠规则计算当前会话的 plan/mode 激活状态。
// 最后一条有效的 plan/mode 事件生效；无记录时默认未激活。
func dshRecordsPlanModeActive(records []dshRecord) bool {
	active := false
	for _, record := range records {
		if next, ok := dshEventPlanMode(record.Event); ok {
			active = next
		}
	}
	return active
}

func dshEventPlanMode(event dshEvent) (bool, bool) {
	if event.Type != "plan/mode" {
		return false, false
	}
	var data struct {
		Active *bool `json:"active"`
	}
	if json.Unmarshal(event.Data, &data) != nil || data.Active == nil {
		return false, false
	}
	return *data.Active, true
}

func dshEventPermissionPreset(event dshEvent) (string, bool) {
	if event.Type != "permission/preset" {
		return "", false
	}
	var data struct {
		Preset *string `json:"preset"`
	}
	if json.Unmarshal(event.Data, &data) != nil || data.Preset == nil {
		return "", false
	}
	preset := strings.TrimSpace(*data.Preset)
	if preset == "" {
		return "", false
	}
	return preset, true
}

func dshUpdatePermissionOptionLocked(options []chatmodel.AgentConfigOption, preset string) {
	for i := range options {
		if options[i].Category == "permission" || options[i].ID == "permission" {
			options[i].CurrentValue = preset
			return
		}
	}
}
