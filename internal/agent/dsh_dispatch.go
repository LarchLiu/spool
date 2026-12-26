package agent

import (
	"context"
	"errors"
	chatmodel "spool/internal/model"
)

func (r *Runner) ConfigureDSH(binary, home string) {
	if r.DSH != nil {
		r.DSH.ConfigureDSH(binary, home)
	}
}
func (r *Runner) SetDSHHistoryCacheBytes(limit int) {
	if r.DSH != nil {
		r.DSH.SetHistoryCacheBytes(limit)
	}
}
func (r *Runner) ConfigureDSHMCPBridge(enabled bool) {
	if r.DSH != nil {
		r.DSH.ConfigureDSHMCPBridge(enabled)
	}
}
func (r *Runner) DSHMCPBridgeEnabled() bool {
	if r.DSH == nil {
		return false
	}
	return r.DSH.DSHMCPBridgeEnabled()
}
func (r *Runner) DSHMCPBridgeStatus(ctx context.Context) (DSHMCPBridgeInfo, error) {
	if r.DSH == nil {
		return DSHMCPBridgeInfo{}, errors.New("DSH adapter is unavailable")
	}
	return r.DSH.DSHMCPBridgeStatus(ctx)
}
func (r *Runner) DSHSyncSessionMCPs(ctx context.Context, sessionID string, specs []DSHMCPServerSpec) (DSHMCPBridgeSyncResult, error) {
	if r.DSH == nil {
		return DSHMCPBridgeSyncResult{}, errors.New("DSH adapter is unavailable")
	}
	return r.DSH.DSHSyncSessionMCPs(ctx, sessionID, specs)
}
func (r *Runner) DSHSessionMCPStatus(ctx context.Context, sessionID string) (DSHMCPSessionStatus, error) {
	if r.DSH == nil {
		return DSHMCPSessionStatus{}, errors.New("DSH adapter is unavailable")
	}
	return r.DSH.DSHSessionMCPStatus(ctx, sessionID)
}
func (r *Runner) DSHUnmountSessionMCPs(ctx context.Context, sessionID string, force bool) (DSHMCPBridgeUnmountResult, error) {
	if r.DSH == nil {
		return DSHMCPBridgeUnmountResult{}, errors.New("DSH adapter is unavailable")
	}
	return r.DSH.DSHUnmountSessionMCPs(ctx, sessionID, force)
}
func (r *Runner) DSHPrepare(ctx context.Context, q AgentRequest) (*chatmodel.AgentState, error) {
	if r.DSH == nil {
		return nil, errors.New("DSH adapter is unavailable")
	}
	ctx, release, err := r.admit(ctx, q)
	if err != nil {
		return nil, err
	}
	defer release()
	q.prepareOnly = true
	return r.DSH.Prepare(ctx, q)
}
func (r *Runner) DSHConfigure(ctx context.Context, q AgentRequest) (*chatmodel.AgentState, error) {
	if r.DSH == nil {
		return nil, errors.New("DSH adapter is unavailable")
	}
	ctx, release, err := r.admit(ctx, q)
	if err != nil {
		return nil, err
	}
	defer release()
	return r.DSH.Configure(ctx, q)
}
func (r *Runner) DSHValidateSession(ctx context.Context, q AgentRequest) error {
	if r.DSH == nil {
		return errors.New("DSH adapter is unavailable")
	}
	ctx, release, err := r.admit(ctx, q)
	if err != nil {
		return err
	}
	defer release()
	return r.DSH.ValidateSession(ctx, q)
}
// DSHCommands 是只读目录读取，不申请 runner 执行槽，因此会话运行中也能发现命令；
// 归属、来源与 Host generation 由 DSHRunner.Commands 核验，控制命令仍走 DSHCommand 的独占准入。
func (r *Runner) DSHCommands(ctx context.Context, q AgentRequest) ([]chatmodel.SlashCommand, bool, error) {
	if r.DSH == nil {
		return nil, false, errors.New("DSH adapter is unavailable")
	}
	if !chatmodel.ValidID(q.ChatID) {
		return nil, false, errors.New("invalid chat ID")
	}
	return r.DSH.Commands(ctx, q)
}
func (r *Runner) DSHCommand(ctx context.Context, q AgentRequest, command string) (DSHCommandResult, error) {
	if r.DSH == nil {
		return DSHCommandResult{}, errors.New("DSH adapter is unavailable")
	}
	ctx, release, err := r.admit(ctx, q)
	if err != nil {
		return DSHCommandResult{}, err
	}
	defer release()
	return r.DSH.Command(ctx, q, command)
}
func (r *Runner) DSHCompact(ctx context.Context, q AgentRequest, command string, started func()) (DSHCommandResult, error) {
	if r.DSH == nil {
		return DSHCommandResult{}, errors.New("DSH adapter is unavailable")
	}
	ctx, release, err := r.admit(ctx, q)
	if err != nil {
		return DSHCommandResult{}, err
	}
	defer release()
	return r.DSH.Compact(ctx, q, command, started)
}

func (r *Runner) DSHValidateSkill(ctx context.Context, q AgentRequest, prompt string, hasAttachments ...bool) error {
	if r.DSH == nil {
		return errors.New("DSH adapter is unavailable")
	}
	ctx, release, err := r.admit(ctx, q)
	if err != nil {
		return err
	}
	defer release()
	return r.DSH.ValidateSkill(ctx, q, prompt, hasAttachments...)
}
func (r *Runner) DSHArchivedSessionIDs(ctx context.Context) ([]string, error) {
	if r.DSH == nil {
		return nil, errors.New("DSH adapter is unavailable")
	}
	return r.DSH.ArchivedSessionIDs(ctx)
}
func (r *Runner) DSHListSessions(ctx context.Context, opts ListSessionsOptions) ([]LocalSession, error) {
	if r.DSH == nil {
		return nil, errors.New("DSH adapter is unavailable")
	}
	return r.DSH.ListSessions(ctx, opts)
}
func (r *Runner) DSHSnapshot(id string) *chatmodel.AgentState {
	if r.DSH == nil {
		return nil
	}
	return r.DSH.Snapshot(id)
}
func (r *Runner) DSHActiveConfig(ctx context.Context, chatID, turnID string) (*chatmodel.AgentState, error) {
	if r.DSH == nil {
		return nil, errors.New("DSH adapter is unavailable")
	}
	return r.DSH.ActiveConfig(ctx, chatID, turnID)
}
func (r *Runner) DSHHistory(ctx context.Context, id string) (DSHHistory, error) {
	if r.DSH == nil {
		return DSHHistory{}, errors.New("DSH adapter is unavailable")
	}
	return r.DSH.History(ctx, id)
}
func (r *Runner) DSHHistoryConfig(ctx context.Context, q AgentRequest) ([]chatmodel.AgentConfigOption, error) {
	if r.DSH == nil {
		return nil, errors.New("DSH adapter is unavailable")
	}
	return r.DSH.HistoryConfig(ctx, q)
}
func (r *Runner) DSHAttachment(ctx context.Context, id, partID, cwd string) (chatmodel.Part, []byte, error) {
	if r.DSH == nil {
		return chatmodel.Part{}, nil, errors.New("DSH adapter is unavailable")
	}
	return r.DSH.Attachment(ctx, id, partID, cwd)
}
func (r *Runner) DSHConfigCatalog(ctx context.Context, cwd string, settings ...chatmodel.AgentConfigSettings) ([]chatmodel.AgentConfigOption, error) {
	if r.DSH == nil {
		return nil, errors.New("DSH adapter is unavailable")
	}
	return r.DSH.ConfigCatalog(ctx, cwd, settings...)
}

// DSHConfigCatalogWithDefaults 提供内部委派准入通道；
// 公共配置目录仍不包含已确认的会话值。
func (r *Runner) DSHConfigCatalogWithDefaults(ctx context.Context, cwd string, settings ...chatmodel.AgentConfigSettings) ([]chatmodel.AgentConfigOption, string, error) {
	if r.DSH == nil {
		return nil, "", errors.New("DSH adapter is unavailable")
	}
	return r.DSH.ConfigCatalogWithDefaults(ctx, cwd, settings...)
}
func (r *Runner) DSHCatalog(ctx context.Context) (chatmodel.CodexCatalog, error) {
	if r.DSH == nil {
		return chatmodel.CodexCatalog{}, errors.New("DSH adapter is unavailable")
	}
	return r.DSH.Catalog(ctx)
}

// DSHSubagents / DSHInterruptSubagent / DSHSelectSubagentModel 允许在根会话运行中并发
// 查询或控制已核验的子 Agent，不调用阻塞并发回合的 r.admit；归属与权限由 DSHRunner 核验。
func (r *Runner) DSHSubagents(ctx context.Context, q AgentRequest) (DSHSubagentTree, error) {
	if r.DSH == nil {
		return DSHSubagentTree{}, errors.New("DSH adapter is unavailable")
	}
	if !chatmodel.ValidID(q.ChatID) {
		return DSHSubagentTree{}, errors.New("invalid chat ID")
	}
	return r.DSH.Subagents(ctx, q)
}
func (r *Runner) DSHInterruptSubagent(ctx context.Context, q AgentRequest, childSessionID string) (DSHSubagentInterruptResult, error) {
	if r.DSH == nil {
		return DSHSubagentInterruptResult{}, errors.New("DSH adapter is unavailable")
	}
	if !chatmodel.ValidID(q.ChatID) {
		return DSHSubagentInterruptResult{}, errors.New("invalid chat ID")
	}
	return r.DSH.InterruptSubagent(ctx, q, childSessionID)
}
func (r *Runner) DSHSelectSubagentModel(ctx context.Context, q AgentRequest, childSessionID, provider, model, reasoningEffort string) (DSHSubagentSelectModelResult, error) {
	if r.DSH == nil {
		return DSHSubagentSelectModelResult{}, errors.New("DSH adapter is unavailable")
	}
	if !chatmodel.ValidID(q.ChatID) {
		return DSHSubagentSelectModelResult{}, errors.New("invalid chat ID")
	}
	return r.DSH.SelectSubagentModel(ctx, q, childSessionID, provider, model, reasoningEffort)
}
