package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

const (
	federationDSHCapability     = "dsh-delegation"
	federationDynamicAgents     = "agents-dynamic"
	federationDynamicAgentsPage = "agents-dynamic-page"
	federationDSHDelegate       = "delegate-dsh"
	federationDSHRecover        = "delegate-dsh-recover"
	federationACPCapability     = "acp-delegation"
	federationACPAgents         = "agents-acp"
	federationACPAgentsPage     = "agents-acp-page"
	federationACPDelegate       = "delegate-acp"
	federationACPRecover        = "delegate-acp-recover"
)

var errRemoteDSHUnsupported = errors.New("Remote server does not support DeepSeek Harness delegation")
var errRemoteACPUnsupported = errors.New("Remote server does not support Antigravity delegation")

type federationDelegationCapabilities struct {
	DynamicConfig      bool `json:"dynamic_config"`
	Delegation         bool `json:"delegation"`
	ConfigDependencies bool `json:"config_dependencies"`
}

type federationDelegationSupport struct {
	Backend        chatmodel.Backend                `json:"backend"`
	SchemaVersion  int                              `json:"schema_version"`
	Capabilities   federationDelegationCapabilities `json:"capabilities"`
	PeerGeneration string                           `json:"peer_generation"`
}

func federationDelegationSupportFor(backend chatmodel.Backend, generation string) federationDelegationSupport {
	return federationDelegationSupport{backend, 1, federationDelegationCapabilities{true, true, true}, generation}
}

func validFederationDelegationSupport(backend chatmodel.Backend, s federationDelegationSupport) bool {
	return s.Backend == backend && s.SchemaVersion == 1 && s.Capabilities == (federationDelegationCapabilities{true, true, true})
}

// dynamicDelegationBackend reports the dynamic-configuration Agent family that
// owns an operation. Empty means the operation is not dynamic-delegated.
func dynamicDelegationBackend(operation string, backend chatmodel.Backend) chatmodel.Backend {
	switch operation {
	case federationDSHCapability, federationDynamicAgents, federationDynamicAgentsPage, federationDSHDelegate, federationDSHRecover:
		return chatmodel.BackendDSH
	case federationACPCapability, federationACPAgents, federationACPAgentsPage, federationACPDelegate, federationACPRecover:
		return chatmodel.BackendAntigravity
	case "config":
		if isDynamicDelegationBackend(backend) {
			return backend
		}
	}
	return ""
}

func isDynamicDelegationBackend(backend chatmodel.Backend) bool {
	return backend == chatmodel.BackendDSH || backend == chatmodel.BackendAntigravity
}

func isACPFederationDelegation(operation string) bool {
	return operation == federationACPDelegate || operation == federationACPRecover
}

func isDynamicFederationDelegation(operation string) bool {
	return isDSHFederationDelegation(operation) || isACPFederationDelegation(operation)
}

func dynamicDelegationCapability(backend chatmodel.Backend) string {
	if backend == chatmodel.BackendDSH {
		return federationDSHCapability
	}
	return federationACPCapability
}

func dynamicDelegationRecovery(backend chatmodel.Backend) string {
	if backend == chatmodel.BackendAntigravity {
		return federationACPRecover
	}
	return federationDSHRecover
}

func dynamicDelegationName(backend chatmodel.Backend) string {
	if backend == chatmodel.BackendAntigravity {
		return "Antigravity"
	}
	return "DeepSeek Harness"
}

func (a *App) delegationDynamicCatalog(ctx context.Context, user, parent, peer, subject string, request federationAgentPayload) (federationDelegationCatalog, error) {
	switch request.Backend {
	case chatmodel.BackendDSH:
		return a.delegationDSHCatalog(ctx, user, parent, peer, subject, request)
	case chatmodel.BackendAntigravity:
		return a.acpDelegationCatalog(ctx, user, parent, peer, subject, request)
	default:
		return federationDelegationCatalog{}, errors.New("Agent configuration access denied")
	}
}

// 目录、配置目录与准入共用此检查；预检验证实际原生安装和自有回合清理能力，
// 不创建 Agent。
func (a *App) dshDelegationAvailable(ctx context.Context, directory string) error {
	if a.runner == nil || a.store.dshRunner() == nil || !a.enabled(chatmodel.BackendDSH) {
		return errors.New("DeepSeek Harness delegation is unavailable")
	}
	preflight, ok := a.runner.(interface {
		DSHPreflight(context.Context, agent.AgentRequest) error
	})
	if !ok {
		return errors.New("DeepSeek Harness delegation preflight is unavailable")
	}
	if err := preflight.DSHPreflight(ctx, agent.AgentRequest{Backend: chatmodel.BackendDSH, WorkingDirectory: directory, ReapAfterTurn: true}); err != nil {
		return err
	}
	options, err := a.store.dshRunner().DSHConfigCatalog(ctx, directory)
	if err != nil {
		return err
	}
	for _, option := range options {
		if option.Category == "model" && option.Type == "select" && len(option.Options) != 0 {
			return nil
		}
	}
	return errors.New("DeepSeek Harness model catalog is unavailable")
}

// 消息工作流要求目标桥接已开启（默认开启，可由管理员关闭）；普通无消息授权的委派不受此限制。
func (a *App) checkDSHDelegationMessages(backend chatmodel.Backend, scoped bool) error {
	if backend == chatmodel.BackendDSH && scoped && !a.dshMCPBridgeEnabled() {
		return errors.New("DeepSeek Harness child messages require the target administrator to enable the DSH MCP bridge")
	}
	return nil
}

// 续接始终复验原生来源；仅在启动前检查空闲策略归属，运行中允许当前回合自己的租约。
func (a *App) preflightDSHDelegationContinuation(ctx context.Context, chat chatmodel.Session, directory string, inspectIdlePolicy bool) error {
	if chat.Backend != chatmodel.BackendDSH || chat.NativeSessionID == "" {
		return nil
	}
	return preflightDSHWorkflow(ctx, a.runner, agent.AgentRequest{
		Backend: chatmodel.BackendDSH, WorkingDirectory: directory,
		NativeSessionID: chat.NativeSessionID, ReapAfterTurn: inspectIdlePolicy,
	})
}

func normalizeDelegationConfig(settings chatmodel.AgentConfigSettings) (chatmodel.AgentConfigSettings, error) {
	if err := chatmodel.ValidateAgentConfigOptions(chatmodel.CodexOptions{ConfigOptions: settings}); err != nil {
		return nil, err
	}
	if len(settings) == 0 {
		return nil, nil
	}
	result := make(chatmodel.AgentConfigSettings, len(settings))
	for id, raw := range settings {
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		result[id], _ = json.Marshal(value)
	}
	return result, nil
}

// 原生默认权限仅通过内部通道传递，不能从公共目录 CurrentValue 或调用者草稿推断。
func (a *App) dshDelegationCatalog(ctx context.Context, directory string, settings chatmodel.AgentConfigSettings) ([]chatmodel.AgentConfigOption, string, error) {
	host := a.store.dshRunner()
	if defaults, ok := host.(interface {
		DSHConfigCatalogWithDefaults(context.Context, string, ...chatmodel.AgentConfigSettings) ([]chatmodel.AgentConfigOption, string, error)
	}); ok {
		return defaults.DSHConfigCatalogWithDefaults(ctx, directory, settings)
	}
	options, err := host.DSHConfigCatalog(ctx, directory, settings)
	return options, "", err
}

// 委派权限沿用目标项目默认值，不能借通用动态选项隐式提权。
// 无法确认原生默认值时仍省略该字段。
func (a *App) dshDelegationPermission(project string, options []chatmodel.AgentConfigOption, nativeDefault string) (string, error) {
	mode, err := a.store.projectPermissionMode(project, chatmodel.BackendDSH)
	if err != nil {
		return "", err
	}
	for _, option := range options {
		if option.Category != "permission" || option.Type != "select" {
			continue
		}
		if mode == "" {
			mode = nativeDefault
		}
		if mode == "" {
			return "", nil
		}
		for _, choice := range option.Options {
			if choice.Value == mode {
				return mode, nil
			}
		}
		return "", errors.New("The target project's Agent permission mode is unavailable")
	}
	if mode != "" {
		return "", errors.New("The target project's Agent permission mode is unavailable")
	}
	return "", nil
}

func validateDelegationConfig(options []chatmodel.AgentConfigOption, settings chatmodel.AgentConfigSettings, permission string) error {
	for id, raw := range settings {
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			return err
		}
		found := false
		for _, option := range options {
			if option.ID != id {
				continue
			}
			if option.Category == "permission" && (permission == "" || value != permission) {
				return errors.New("Delegation must use the target project's default Agent permission mode")
			}
			switch option.Type {
			case "select":
				for _, choice := range option.Options {
					if value == choice.Value {
						found = true
						break
					}
				}
			case "boolean":
				_, found = value.(bool)
			}
			break
		}
		if !found {
			return fmt.Errorf("Agent configuration option %q is unavailable; refresh the catalog", id)
		}
	}
	return nil
}

// 目录接收未归一化的依赖草稿：换模型后旧 effort 可能已不在新 schema 中，
// 甚至新模型完全不支持思考选项。只宽容这一个字符串依赖，执行仍严格校验。
func validateDelegationCatalogConfig(options []chatmodel.AgentConfigOption, settings chatmodel.AgentConfigSettings, permission string) error {
	choices := make(chatmodel.AgentConfigSettings, len(settings))
	for id, raw := range settings {
		if id == "reasoning_effort" {
			var value *string
			if json.Unmarshal(raw, &value) != nil || value == nil {
				return errors.New("DeepSeek Harness reasoning effort requires a string")
			}
			continue
		}
		choices[id] = raw
	}
	return validateDelegationConfig(options, choices, permission)
}

func (a *App) prepareDSHDelegation(ctx context.Context, project, directory string, options chatmodel.CodexOptions) (chatmodel.CodexOptions, string, error) {
	if err := a.dshDelegationAvailable(ctx, directory); err != nil {
		return options, "", err
	}
	q := agent.AgentRequest{Backend: chatmodel.BackendDSH, WorkingDirectory: directory, Model: options.Model, ReasoningEffort: options.ReasoningEffort, ConfigOptions: mergeAgentConfigChoices(nil, options.ConfigOptions)}
	if err := a.configureDSHRequest(ctx, &q); err != nil {
		return options, "", err
	}
	catalog, nativeDefault, err := a.dshDelegationCatalog(ctx, directory, q.ConfigOptions)
	if err != nil {
		return options, "", err
	}
	permission, err := a.dshDelegationPermission(project, catalog, nativeDefault)
	if err != nil {
		return options, "", err
	}
	if err := validateDelegationConfig(catalog, q.ConfigOptions, permission); err != nil {
		return options, "", err
	}
	options.ConfigOptions = q.ConfigOptions
	if permission != "" {
		for _, option := range catalog {
			if option.Category == "permission" {
				options.ConfigOptions[option.ID], _ = json.Marshal(permission)
			}
		}
	}
	return options, permission, nil
}

// 候选配置目录刻意不暴露原生权限默认值。未确认项目或原生默认值时，
// 不能将已有 Agent 的更宽权限模式或继承覆盖项作为委派执行的默认值。
func (a *App) checkDSHDelegationContinuation(chat, permission string) error {
	if chat != "" && permission == "" {
		return errors.New("DeepSeek Harness continuation requires a verified target project permission default")
	}
	return nil
}

type federationDelegationCatalog struct {
	agentConfigCatalog
	Dependencies   chatmodel.AgentConfigSettings    `json:"dependencies"`
	Capabilities   federationDelegationCapabilities `json:"capabilities"`
	PeerGeneration string                           `json:"peer_generation"`
}

func (a *App) delegationDSHCatalog(ctx context.Context, user, parent, peer, subject string, request federationAgentPayload) (federationDelegationCatalog, error) {
	var result federationDelegationCatalog
	if request.Backend != chatmodel.BackendDSH || !a.store.CanAccessProject(user, request.Project) {
		return result, errors.New("Agent configuration access denied")
	}
	messageScoped := peer == localAgentServer || request.OriginTurn != ""
	if err := a.checkDSHDelegationMessages(request.Backend, messageScoped); err != nil {
		return result, err
	}
	settings, err := normalizeDelegationConfig(request.ConfigOptions)
	if err != nil {
		return result, err
	}
	project, err := a.store.Project(request.Project)
	if err != nil {
		return result, err
	}
	var workspace delegationWorkspace
	if request.Conversation == "" {
		workspace, err = a.store.resolveDelegationWorkspace(ctx, project, request.WorkspaceID)
	} else {
		if parent == "" || !a.remoteConversationAllowed(peer, subject, user, parent, request.Conversation) {
			return result, errors.New("Agent configuration conversation access denied")
		}
		chat, ok := a.store.Get(request.Conversation)
		if !ok || chat.ProjectID != request.Project || chat.Backend != request.Backend {
			return result, errors.New("Agent configuration conversation changed")
		}
		var directory string
		err = a.store.db.QueryRowContext(ctx, `SELECT directory FROM session_workspaces WHERE session_id=?`, chat.ID).Scan(&directory)
		if err == nil {
			workspace, err = a.store.delegationWorkspaceForDirectory(ctx, project, directory)
		}
		if err == nil && request.WorkspaceID != "" && request.WorkspaceID != workspace.ID {
			err = errDelegationWorkspaceUnavailable
		}
		if err == nil {
			err = a.preflightDSHDelegationContinuation(ctx, chat, workspace.Directory, true)
		}
	}
	if err != nil {
		return result, err
	}
	source := a.store.dshSourceEnvironment()
	if err = a.dshDelegationAvailable(ctx, workspace.Directory); err != nil {
		return result, err
	}
	catalog, nativeDefault, err := a.dshDelegationCatalog(ctx, workspace.Directory, settings)
	if err != nil {
		return result, err
	}
	permission, err := a.dshDelegationPermission(project.ID, catalog, nativeDefault)
	if err != nil {
		return result, err
	}
	if err := a.checkDSHDelegationContinuation(request.Conversation, permission); err != nil {
		return result, err
	}
	// 权限菜单不能提供生产准入会拒绝的覆盖选项。
	catalog = append([]chatmodel.AgentConfigOption{}, catalog...)
	for i := range catalog {
		catalog[i].CurrentValue = nil
		if catalog[i].Category == "permission" {
			choices := []chatmodel.AgentConfigChoice{}
			for _, choice := range catalog[i].Options {
				if permission != "" && choice.Value == permission {
					choices = append(choices, choice)
				}
			}
			catalog[i].Options = choices
		}
	}
	if err = validateDelegationCatalogConfig(catalog, settings, permission); err != nil {
		return result, err
	}
	current, err := a.store.Project(project.ID)
	if err != nil || current.Path != project.Path || current.Name != project.Name || !a.store.CanAccessProject(user, project.ID) || !a.enabled(chatmodel.BackendDSH) || source != a.store.dshSourceEnvironment() {
		return result, errors.New("Agent configuration target changed")
	}
	if err := a.checkDSHDelegationMessages(request.Backend, messageScoped); err != nil {
		return result, err
	}
	registered, err := a.store.delegationWorkspaceForDirectory(ctx, current, workspace.Directory)
	if err != nil || registered.ID != workspace.ID || !sameCleanPath(registered.Directory, workspace.Directory) {
		return result, errDelegationWorkspaceUnavailable
	}
	// 依赖草稿使用独立字段；稳定来源作用域刻意排除模型专属的思考选项，
	// 避免刷新配置目录时丢失草稿。
	identity := []chatmodel.AgentConfigOption{}
	for _, option := range catalog {
		if option.Category != "thought_level" {
			identity = append(identity, option)
		}
	}
	binding, _ := json.Marshal(struct {
		User, Parent, Peer, Subject, Project, Directory, Source string
		Backend                                                 chatmodel.Backend
		Options                                                 []chatmodel.AgentConfigOption
	}{user, parent, peer, subject, project.ID, workspace.Directory, source, request.Backend, identity})
	result.agentConfigCatalog = agentConfigCatalog{Source: "candidate", ConfigOptions: catalog, Scope: delegationBindingFingerprint(binding)}
	result.Dependencies = settings
	if result.Dependencies == nil {
		result.Dependencies = chatmodel.AgentConfigSettings{}
	}
	result.Capabilities = federationDelegationSupportFor(chatmodel.BackendDSH, "").Capabilities
	return result, nil
}

// probeRemoteDynamicDelegation negotiates the exact dynamic-configuration
// Agent family. An old peer's explicit unknown-operation reply maps to the
// corresponding unsupported error; no other backend is used as a fallback.
func (a *App) probeRemoteDynamicDelegation(ctx context.Context, identity authIdentity, peer FederationPeer, backend chatmodel.Backend, authorize func() error) (federationDelegationSupport, error) {
	var result federationDelegationSupport
	ticket, err := a.federationIssueForSource(ctx, identity, peer.ID)
	if err != nil {
		return result, err
	}
	probe := federationAgentPayload{Operation: dynamicDelegationCapability(backend)}
	answer, err := a.federationSendAuthorized(ctx, peer, federationMessage{Action: federationAgentAction, Value: ticket, Agent: &probe}, authorize)
	if err != nil {
		return result, fmt.Errorf("Could not verify dynamic agent delegation support: %w", err)
	}
	if answer.Agent.Error == federationUnknownOperation && len(answer.Agent.Result) == 0 {
		if backend == chatmodel.BackendAntigravity {
			return result, errRemoteACPUnsupported
		}
		return result, errRemoteDSHUnsupported
	}
	if answer.Agent.Error != "" {
		return result, errors.New(answer.Agent.Error)
	}
	if json.Unmarshal(answer.Agent.Result, &result) != nil || !validFederationDelegationSupport(backend, result) {
		return result, errors.New("Invalid dynamic agent capability response")
	}
	if err := authorize(); err != nil {
		return result, err
	}
	result.PeerGeneration = peer.generation
	return result, nil
}

func isDSHFederationDelegation(operation string) bool {
	return operation == federationDSHDelegate || operation == federationDSHRecover
}

// 交换前记录“可能已发送”；丢失回复或进程崩溃后只能恢复查询，
// 未携带协作授权的 HTTP 委派也遵循此规则。
func (a *App) reserveDSHFederationSend(ctx context.Context, identity authIdentity, peer FederationPeer, request federationAgentPayload) (bool, error) {
	fingerprint := federationDelegationFingerprint(request)
	result, err := a.store.db.ExecContext(ctx, `INSERT INTO federation_agent_admissions(user_id,peer_id,request_id,origin_chat,peer_generation,fingerprint) VALUES(?,?,?,?,?,?) ON CONFLICT DO NOTHING`, identity.User.ID, peer.ID, request.RequestID, request.OriginChat, peer.generation, fingerprint)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	var parent, generation, prior string
	if err := a.store.db.QueryRowContext(ctx, `SELECT origin_chat,peer_generation,fingerprint FROM federation_agent_admissions WHERE user_id=? AND peer_id=? AND request_id=?`, identity.User.ID, peer.ID, request.RequestID).Scan(&parent, &generation, &prior); err != nil {
		return false, err
	}
	if parent != request.OriginChat || prior != fingerprint {
		return false, errors.New("Request ID already belongs to different input")
	}
	// 对端信任关系改变后，不能将执行状态未知的请求重新绑定到新的对端代次。
	if generation != peer.generation {
		return false, errFederationDenied
	}
	return count == 1, nil
}

// 目标只在已查明无旧任务且尚未尝试持久化准入时产生此错误证据。
// 不以普通 error 的空 Result 推断未创建：读取旧收据失败也可能返回空结果。
type dshDelegationAdmissionRefusal struct{ err error }

func (e *dshDelegationAdmissionRefusal) Error() string { return e.err.Error() }
func (e *dshDelegationAdmissionRefusal) Unwrap() error { return e.err }

const dshFederationNoTaskResult = `{"task_created":false}`

// 只有首次验签的显式未创建标记（或不认识该操作）才能释放本次准入。
// 空/null、收据和未知结果形状都保留恢复保护。
func dshFederationRejectedWithoutReceipt(answer federationAgentPayload) bool {
	if answer.Error == "" || answer.Error == federationResultTooLarge {
		return false
	}
	result := bytes.TrimSpace(answer.Result)
	if answer.Error == federationUnknownOperation && (len(result) == 0 || bytes.Equal(result, []byte("null"))) {
		return true
	}
	var marker map[string]json.RawMessage
	return json.Unmarshal(result, &marker) == nil && len(marker) == 1 && bytes.Equal(bytes.TrimSpace(marker["task_created"]), []byte("false"))
}

func (a *App) releaseDSHFederationSend(identity authIdentity, peer FederationPeer, request federationAgentPayload) {
	_, _ = a.store.db.Exec(`DELETE FROM federation_agent_admissions WHERE user_id=? AND peer_id=? AND request_id=? AND peer_generation=? AND fingerprint=?`, identity.User.ID, peer.ID, request.RequestID, peer.generation, federationDelegationFingerprint(request))
}

func equalDelegationConfig(a, b chatmodel.AgentConfigSettings) bool {
	x, ex := normalizeDelegationConfig(a)
	y, ey := normalizeDelegationConfig(b)
	return ex == nil && ey == nil && reflect.DeepEqual(x, y)
}

// 保持哈希不透明，配置目录作用域不能暴露目标路径。
func delegationBindingFingerprint(binding []byte) string {
	return federationDelegationFingerprint(federationAgentPayload{Context: string(binding)})
}
