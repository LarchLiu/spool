package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"

	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

// ACPStateSnapshot 是宿主内部的 ACP 元数据快照，不进入公共事件 JSON。
type ACPStateSnapshot struct {
	SessionID     string
	Revision      uint64
	ParentID      string
	Description   *string
	WorkState     *acp.StateUpdate
	Connected     bool
	Plans         []acp.Plan
	LegacyPlan    []acp.PlanEntry
	Title                  *string
	UpdatedAt              *string
	ConfigOptions          []acp.ConfigOption
	AvailableCommands      []acp.AvailableCommand
	AvailableCommandsKnown bool
	Usage                  *acp.UsageUpdate
	Capabilities           chatmodel.AgentCapabilities
	Cleanup                string
}

func cloneACPState(value *ACPStateSnapshot) *ACPStateSnapshot {
	if value == nil {
		return nil
	}
	clone := *value
	clone.SessionID = value.SessionID
	clone.Description = cloneString(value.Description)
	clone.WorkState = cloneACPWorkState(value.WorkState, nil)
	clone.Title = cloneString(value.Title)
	clone.UpdatedAt = cloneString(value.UpdatedAt)
	clone.Plans = cloneACPPlans(value.Plans)
	clone.LegacyPlan = cloneACPPlanEntries(value.LegacyPlan)
	clone.ConfigOptions = cloneACPConfigOptions(value.ConfigOptions)
	clone.AvailableCommands = cloneACPAvailableCommands(value.AvailableCommands)
	clone.Usage = cloneACPUsage(value.Usage)
	return &clone
}

func acpStateFromSnapshot(value acp.SessionSnapshot, protected []string) *ACPStateSnapshot {
	state := &ACPStateSnapshot{
		SessionID:              cleanACPVisible(value.SessionID, protected),
		Revision:               value.Revision,
		ParentID:               cleanACPVisible(value.ParentID, protected),
		Description:            cloneAndCleanACPString(value.Description, protected),
		WorkState:              cloneACPWorkState(value.State, protected),
		Connected:              value.Connected,
		Plans:                  cloneACPPlans(value.Plans),
		LegacyPlan:             cloneACPPlanEntries(value.LegacyPlan),
		Title:                  cloneAndCleanACPString(value.Title, protected),
		UpdatedAt:              cloneAndCleanACPString(value.UpdatedAt, protected),
		ConfigOptions:          cloneACPConfigOptions(value.ConfigOptions),
		AvailableCommands:      cloneACPAvailableCommands(value.AvailableCommands),
		AvailableCommandsKnown: value.AvailableCommandsKnown,
		Usage:                  cloneACPUsage(value.Usage),
	}
	cleanACPPlans(state.Plans, protected)
	cleanACPPlanEntries(state.LegacyPlan, protected)
	cleanACPConfigOptions(state.ConfigOptions, protected)
	cleanACPAvailableCommands(state.AvailableCommands, protected)
	cleanACPUsage(state.Usage, protected)
	return state
}

func (value *ACPStateSnapshot) sanitize(protected []string) *ACPStateSnapshot {
	if value == nil {
		return nil
	}
	result := acpStateFromSnapshot(acp.SessionSnapshot{
		SessionID:              value.SessionID,
		Revision:               value.Revision,
		ParentID:               value.ParentID,
		Description:            value.Description,
		State:                  value.WorkState,
		Connected:              value.Connected,
		Plans:                  value.Plans,
		LegacyPlan:             value.LegacyPlan,
		Title:                  value.Title,
		UpdatedAt:              value.UpdatedAt,
		ConfigOptions:          value.ConfigOptions,
		AvailableCommands:      value.AvailableCommands,
		AvailableCommandsKnown: value.AvailableCommandsKnown,
		Usage:                  value.Usage,
	}, protected)
	result.Capabilities, result.Cleanup = value.Capabilities, value.Cleanup
	return result
}

func cloneACPWorkState(value *acp.StateUpdate, protected []string) *acp.StateUpdate {
	if value == nil {
		return nil
	}
	copy := *value
	copy.State = cleanACPVisible(value.State, protected)
	if value.StopReason != nil {
		reason := acp.StopReason(cleanACPVisible(string(*value.StopReason), protected))
		copy.StopReason = &reason
	}
	copy.Raw = sanitizeACPJSON(value.Raw, protected)
	return &copy
}

func cloneString(value *string) *string {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

func cloneAndCleanACPString(value *string, protected []string) *string {
	if value == nil {
		return nil
	}
	clone := cleanACPVisible(*value, protected)
	return &clone
}

func cleanACPVisible(value string, protected []string) string {
	for _, secret := range protected {
		value = strings.ReplaceAll(value, secret, "[redacted]")
	}
	return value
}

func cloneACPPlans(value []acp.Plan) []acp.Plan {
	if value == nil {
		return nil
	}
	clone := make([]acp.Plan, len(value))
	for i, plan := range value {
		clone[i] = plan
		clone[i].Entries = cloneACPPlanEntries(plan.Entries)
		clone[i].Path = cloneString(plan.Path)
		clone[i].Meta = bytes.Clone(plan.Meta)
	}
	return clone
}

func cleanACPPlans(value []acp.Plan, protected []string) {
	for i := range value {
		value[i].Type = cleanACPVisible(value[i].Type, protected)
		value[i].PlanID = cleanACPVisible(value[i].PlanID, protected)
		value[i].Content = cleanACPVisible(value[i].Content, protected)
		if value[i].Path != nil {
			path := cleanACPVisible(*value[i].Path, protected)
			value[i].Path = &path
		}
		cleanACPPlanEntries(value[i].Entries, protected)
		value[i].Meta = sanitizeACPJSON(value[i].Meta, protected)
	}
}

func cloneACPPlanEntries(value []acp.PlanEntry) []acp.PlanEntry {
	if value == nil {
		return nil
	}
	clone := make([]acp.PlanEntry, len(value))
	for i, entry := range value {
		clone[i] = entry
		clone[i].Meta = bytes.Clone(entry.Meta)
	}
	return clone
}

func cleanACPPlanEntries(value []acp.PlanEntry, protected []string) {
	for i := range value {
		value[i].Content = cleanACPVisible(value[i].Content, protected)
		value[i].Priority = cleanACPVisible(value[i].Priority, protected)
		value[i].Status = cleanACPVisible(value[i].Status, protected)
		value[i].Meta = sanitizeACPJSON(value[i].Meta, protected)
	}
}

func cloneACPConfigOptions(value []acp.ConfigOption) []acp.ConfigOption {
	if value == nil {
		return nil
	}
	clone := make([]acp.ConfigOption, len(value))
	for i, option := range value {
		clone[i] = option
		clone[i].Meta = bytes.Clone(option.Meta)
		clone[i].CurrentValue.Raw = bytes.Clone(option.CurrentValue.Raw)
		if option.Options == nil {
			continue
		}
		options := &acp.SelectOptions{
			Values: append([]acp.SelectOption(nil), option.Options.Values...),
			Groups: append([]acp.SelectGroup(nil), option.Options.Groups...),
		}
		for j := range options.Values {
			options.Values[j].Meta = bytes.Clone(options.Values[j].Meta)
		}
		for j := range options.Groups {
			options.Groups[j].Meta = bytes.Clone(options.Groups[j].Meta)
			options.Groups[j].Options = append([]acp.SelectOption(nil), options.Groups[j].Options...)
			for k := range options.Groups[j].Options {
				options.Groups[j].Options[k].Meta = bytes.Clone(options.Groups[j].Options[k].Meta)
			}
		}
		clone[i].Options = options
	}
	return clone
}

func cleanACPConfigOptions(value []acp.ConfigOption, protected []string) {
	for i := range value {
		value[i].ID = cleanACPVisible(value[i].ID, protected)
		value[i].Name = cleanACPVisible(value[i].Name, protected)
		value[i].Description = cleanACPVisible(value[i].Description, protected)
		value[i].Category = cleanACPVisible(value[i].Category, protected)
		value[i].Type = cleanACPVisible(value[i].Type, protected)
		value[i].CurrentValue.String = cleanACPVisible(value[i].CurrentValue.String, protected)
		value[i].CurrentValue.Raw = sanitizeACPJSON(value[i].CurrentValue.Raw, protected)
		value[i].Meta = sanitizeACPJSON(value[i].Meta, protected)
		if value[i].Options == nil {
			continue
		}
		for j := range value[i].Options.Values {
			value[i].Options.Values[j].Value = cleanACPVisible(value[i].Options.Values[j].Value, protected)
			value[i].Options.Values[j].Name = cleanACPVisible(value[i].Options.Values[j].Name, protected)
			value[i].Options.Values[j].Meta = sanitizeACPJSON(value[i].Options.Values[j].Meta, protected)
		}
		for j := range value[i].Options.Groups {
			value[i].Options.Groups[j].Group = cleanACPVisible(value[i].Options.Groups[j].Group, protected)
			value[i].Options.Groups[j].Name = cleanACPVisible(value[i].Options.Groups[j].Name, protected)
			value[i].Options.Groups[j].Meta = sanitizeACPJSON(value[i].Options.Groups[j].Meta, protected)
			for k := range value[i].Options.Groups[j].Options {
				value[i].Options.Groups[j].Options[k].Value = cleanACPVisible(value[i].Options.Groups[j].Options[k].Value, protected)
				value[i].Options.Groups[j].Options[k].Name = cleanACPVisible(value[i].Options.Groups[j].Options[k].Name, protected)
				value[i].Options.Groups[j].Options[k].Meta = sanitizeACPJSON(value[i].Options.Groups[j].Options[k].Meta, protected)
			}
		}
	}
}

func cloneACPUsage(value *acp.UsageUpdate) *acp.UsageUpdate {
	if value == nil {
		return nil
	}
	clone := *value
	clone.Meta = bytes.Clone(value.Meta)
	if value.Cost != nil {
		cost := *value.Cost
		cost.Meta = bytes.Clone(value.Cost.Meta)
		clone.Cost = &cost
	}
	return &clone
}

func cloneACPAvailableCommands(value []acp.AvailableCommand) []acp.AvailableCommand {
	if value == nil {
		return nil
	}
	clone := make([]acp.AvailableCommand, len(value))
	for i, command := range value {
		clone[i] = command
		clone[i].Meta = bytes.Clone(command.Meta)
		if command.Input != nil {
			input := *command.Input
			input.Meta = bytes.Clone(command.Input.Meta)
			clone[i].Input = &input
		}
	}
	return clone
}

func cleanACPAvailableCommands(value []acp.AvailableCommand, protected []string) {
	for i := range value {
		value[i].Name = cleanACPVisible(value[i].Name, protected)
		value[i].Description = cleanACPVisible(value[i].Description, protected)
		value[i].Meta = sanitizeACPJSON(value[i].Meta, protected)
		if value[i].Input != nil {
			value[i].Input.Hint = cleanACPVisible(value[i].Input.Hint, protected)
			value[i].Input.Meta = sanitizeACPJSON(value[i].Input.Meta, protected)
		}
	}
}

func cleanACPUsage(value *acp.UsageUpdate, protected []string) {
	if value == nil {
		return
	}
	value.SessionUpdate = cleanACPVisible(value.SessionUpdate, protected)
	value.Meta = sanitizeACPJSON(value.Meta, protected)
	if value.Cost != nil {
		value.Cost.Currency = cleanACPVisible(value.Cost.Currency, protected)
		if cleanACPVisible(value.Cost.Amount.String(), protected) != value.Cost.Amount.String() {
			value.Cost = nil
			return
		}
		value.Cost.Meta = sanitizeACPJSON(value.Cost.Meta, protected)
	}
}

func sanitizeACPJSON(raw json.RawMessage, protected []string) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	turn := acpTurn{protected: protected}
	cleaned := json.RawMessage(turn.cleanJSON(raw))
	if !json.Valid(cleaned) {
		return nil
	}
	return cleaned
}

func (p *acpProcess) protectedValues() []string {
	if p.protected != nil {
		return p.protected
	}
	return protectedACPValues(p.profile, MCPServer{})
}

// 调用方持有 p.mu；SDK 已在有序通知／响应阶段提交，这里只读取并投影。
func (p *acpProcess) refreshStateLocked() error {
	if p.client.Registry == nil {
		return nil
	}
	s, err := p.client.Registry.Snapshot(p.session.SessionID)
	if err != nil {
		return err
	}
	p.state = acpStateFromSnapshot(s, p.protectedValues())
	p.decorateACPState(p.state)
	if s.AvailableCommandsKnown {
		p.markCommandsReady()
	}
	raw, err := rawACPConfigOptions(s.ConfigOptions)
	if err != nil {
		return err
	}
	p.session.ConfigOptions = raw
	return nil
}

func (p *acpProcess) applySessionConfig(ctx context.Context, settings []acp.ConfigSetting, request AgentRequest) error {
	for _, setting := range settings {
		if _, err := p.applyConfigSetting(ctx, setting, request, false); err != nil {
			return err
		}
	}
	return nil
}

// 仅继承的聊天覆盖可以跳过本地 schema 已证明失效的项；RPC 和生命周期错误仍严格失败。
func (p *acpProcess) applyConfigSetting(ctx context.Context, setting acp.ConfigSetting, request AgentRequest, inherited bool) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	id := p.sessionID()
	s, err := p.client.Registry.Snapshot(id)
	if err != nil {
		return false, err
	}
	var selected *acp.ConfigOption
	for i := range s.ConfigOptions {
		if s.ConfigOptions[i].ID == setting.ConfigID {
			selected = &s.ConfigOptions[i]
			break
		}
	}
	if selected == nil || !selected.Accepts(setting.Value) {
		if inherited {
			return false, nil
		}
		return false, errors.New("ACP profile configuration is not currently available")
	}
	// 模型配置只能降低宿主写权限，不能依据模式名称启用写入。
	if acpConfigCategory(p.profile.Backend, selected.ID, selected.Category) == "mode" && (setting.Value.String == "plan" || setting.Value.String == "review") {
		request.restrictHostWrites()
	}
	if selected.CurrentValue.Type == setting.Value.Type && selected.CurrentValue.String == setting.Value.String && selected.CurrentValue.Boolean == setting.Value.Boolean {
		return true, nil
	}
	if _, err := p.client.SetSessionConfigOption(ctx, id, setting.ConfigID, setting.Value); err != nil {
		return false, err
	}
	p.mu.Lock()
	err = p.refreshStateLocked()
	p.mu.Unlock()
	return err == nil, err
}

// existingProcess 不启动新 Agent，也不延长或改变 idle／回合所有权。
func (r *ACPRunner) existingProcess(chatID string) (*acpProcess, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, errors.New("ACP runner is closed")
	}
	chat := r.chats[chatID]
	if chat == nil || chat.process == nil {
		return nil, errors.New("ACP chat has no initialized process")
	}
	p := chat.process
	p.mu.Lock()
	ready := p.initialized && p.session.SessionID != ""
	p.mu.Unlock()
	if !ready {
		return nil, errors.New("ACP chat has no initialized session")
	}
	select {
	case <-p.connection.Done():
		return nil, errors.New("ACP connection is closed")
	default:
	}
	return p, nil
}

// SessionSnapshot 是可信 Go 宿主的只读入口，不改动 public Session／Chat。
func (r *ACPRunner) SessionSnapshot(chatID string) (*ACPStateSnapshot, error) {
	p, err := r.existingProcess(chatID)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err = p.refreshStateLocked(); err != nil {
		return nil, err
	}
	return cloneACPState(p.state), nil
}
func (r *ACPRunner) SetSessionTitle(ctx context.Context, chatID, title string) (acp.SetSessionTitleResult, error) {
	p, err := r.existingProcess(chatID)
	if err != nil {
		return acp.SetSessionTitleResult{}, err
	}
	result, err := p.client.SetSessionTitle(ctx, p.sessionID(), title)
	if err != nil {
		return acp.SetSessionTitleResult{}, p.internalError(err)
	}
	p.mu.Lock()
	err = p.refreshStateLocked()
	protected := p.protectedValues()
	p.mu.Unlock()
	if err != nil {
		return acp.SetSessionTitleResult{}, err
	}
	result.Title = cleanACPVisible(result.Title, protected)
	result.Meta = sanitizeACPJSON(result.Meta, protected)
	return result, nil
}

// 先按当前进程的完整凭据集脱敏，再截断诊断，保留原始错误链供可信宿主判断。
func (p *acpProcess) internalError(err error) error {
	p.mu.Lock()
	protected := append([]string(nil), p.protectedValues()...)
	p.mu.Unlock()
	text := redactACPDiagnostic(err.Error(), protected)
	if stderr := p.stderr.String(); stderr != "" {
		text += "; stderr: " + redactACPDiagnostic(stderr, protected)
	}
	return &acpRunError{cause: err, message: chatmodel.Clip(text, maxStderrBytes)}
}

// AuthStatus 只按需查询；账号不进入 ACPState、聊天正文或诊断。
func (r *ACPRunner) AuthStatus(ctx context.Context, chatID string) (acp.AuthStatusResult, error) {
	p, err := r.existingProcess(chatID)
	if err != nil {
		return acp.AuthStatusResult{}, err
	}
	result, err := p.client.AuthStatus(ctx)
	if err != nil {
		return acp.AuthStatusResult{}, &acpRunError{cause: err, message: "ACP auth status query failed"}
	}
	return result, nil
}

func rawACPConfigOptions(options []acp.ConfigOption) ([]json.RawMessage, error) {
	if options == nil {
		return nil, nil
	}
	raw := make([]json.RawMessage, len(options))
	for i, option := range options {
		body, err := json.Marshal(option)
		if err != nil {
			return nil, errors.New("invalid ACP config options")
		}
		raw[i] = body
	}
	return raw, nil
}
