package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"

	"spool/internal/library"
	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

// AntigravityProfile 仅在宿主管理员启用后交给 runner；不自动登录或安装。
func AntigravityProfile(executable string) ACPProfile {
	if executable == "" {
		executable = "agy"
		if path, err := exec.LookPath(executable); err == nil {
			executable = path
		} else {
			for _, path := range commonAgentPaths("agy") {
				if info, err := os.Stat(path); err == nil && !info.IsDir() && info.Mode()&0111 != 0 {
					executable = path
					break
				}
			}
		}
	}
	return ACPProfile{Backend: chatmodel.BackendAntigravity, Executable: executable, Args: []string{"acp", "--disable-telemetry", "--process-per-session"}, Revision: "antigravity-acp-v1", AllowResume: true, AllowLoad: true, AllowCommands: true, trustedProcessGroup: true}
}

// IsACPAuthenticationError 只检查标准结构化错误码，不匹配私密消息或 stderr。
func IsACPAuthenticationError(err error) bool {
	var rpc *acp.RPCError
	return errors.As(err, &rpc) && rpc != nil && rpc.Code == acp.AuthRequired
}

// acpConfigCategory 优先使用显式 category；仅对 Antigravity 官方约定的三个精确 ID
// 在缺失或 "other" 类别时回退，不覆盖明确类别、不泛化其他 profiles。
func acpConfigCategory(backend chatmodel.Backend, id, category string) string {
	if backend == chatmodel.BackendAntigravity && (category == "" || category == "other") {
		switch id {
		case "model", "thought_level", "mode":
			return id
		}
	}
	return category
}

// Prepare 明确准备／恢复会话，但不提交模型 prompt；与 Run 共用 reservation。
func (r *ACPRunner) Prepare(ctx context.Context, request AgentRequest) (*ACPStateSnapshot, error) {
	request.prepareOnly = true
	request.Prompt = ""
	request.Library = library.Runtime{}
	result, err := r.Run(ctx, request, nil)
	return cloneACPState(result.ACPState), err
}

func (p *acpProcess) openSession(ctx context.Context, id, cwd string, servers []acp.HTTPMCPServer, clearMCP ...bool) (acp.NewSessionResult, error) {
	if id == "" {
		return p.client.NewSession(ctx, cwd, servers)
	}
	caps := p.client.InitializeResult.AgentCapabilities
	useResume := p.profile.AllowResume && caps.SessionCapabilities.Resume != nil
	if len(clearMCP) != 0 && clearMCP[0] && len(servers) == 0 {
		// Resume 的空 mcpServers 会被省略而保留旧配置。Load 的显式 [] 才能清除本宿主注入。
		useResume = false
		servers = []acp.HTTPMCPServer{}
	}
	if !useResume && (!p.profile.AllowLoad || !caps.LoadSession) {
		return acp.NewSessionResult{}, errors.New("ACP session restoration with the requested MCP configuration is unavailable; no message was sent")
	}
	if err := p.client.Registry.RegisterRoot(id, cwd, nil); err != nil {
		return acp.NewSessionResult{}, err
	}
	p.mu.Lock()
	p.replaying = true
	p.mu.Unlock()
	var restored acp.SessionLifecycleResult
	var err error
	if useResume {
		restored, err = p.client.ResumeSession(ctx, acp.ResumeSessionParams{SessionID: id, CWD: cwd, MCPServers: servers})
	} else {
		restored, err = p.client.LoadSession(ctx, acp.LoadSessionParams{SessionID: id, CWD: cwd, MCPServers: servers})
	}
	if err != nil {
		return acp.NewSessionResult{}, err
	}
	return acp.NewSessionResult{SessionID: id, ConfigOptions: restored.ConfigOptions, Modes: restored.Modes, Meta: restored.Meta}, nil
}

func (p *acpProcess) applyRequestConfig(ctx context.Context, request AgentRequest) ([]string, error) {
	type configSetting struct {
		acp.ConfigSetting
		inherited bool
		temporary bool
	}
	values := effectiveAgentConfigOptions(request)
	if len(values) == 0 && request.Model == "" && request.ReasoningEffort == "" {
		return nil, nil
	}
	settings := make(map[string]configSetting, len(values)+2)
	persistExplicit := request.prepareOnly || request.PersistConfig
	for id, raw := range values {
		var value acp.ConfigValue
		if json.Unmarshal(raw, &value) != nil || value.Type != "select" && value.Type != "boolean" {
			return nil, errors.New("invalid ACP configuration value")
		}
		_, explicit := request.ConfigOptions[id]
		settings[id] = configSetting{
			ConfigSetting: acp.ConfigSetting{ConfigID: id, Value: value},
			inherited:     !explicit,
			temporary:     explicit && !persistExplicit,
		}
	}
	snapshot, err := p.client.Registry.Snapshot(p.sessionID())
	if err != nil {
		return nil, err
	}
	for _, category := range []struct{ name, value string }{{"model", request.Model}, {"thought_level", request.ReasoningEffort}} {
		if category.value == "" {
			continue
		}
		id := ""
		for _, option := range snapshot.ConfigOptions {
			if acpConfigCategory(p.profile.Backend, option.ID, option.Category) == category.name {
				if id != "" {
					return nil, errors.New("ACP configuration category is ambiguous")
				}
				id = option.ID
			}
		}
		if id == "" {
			return nil, errors.New("ACP configuration category is unavailable; no message was sent")
		}
		if setting, exists := settings[id]; exists && !setting.inherited && (setting.Value.Type != "select" || setting.Value.String != category.value) {
			return nil, errors.New("conflicting ACP configuration values")
		}
		_, explicit := request.ConfigOptions[id]
		settings[id] = configSetting{
			ConfigSetting: acp.ConfigSetting{ConfigID: id, Value: acp.SelectValue(category.value)},
			temporary:     !request.prepareOnly && !(explicit && request.PersistConfig),
		}
	}
	keys := make([]string, 0, len(settings))
	modelIDs := make(map[string]bool)
	for _, option := range snapshot.ConfigOptions {
		if acpConfigCategory(p.profile.Backend, option.ID, option.Category) == "model" {
			modelIDs[option.ID] = true
		}
	}
	for id := range settings {
		keys = append(keys, id)
	}
	// 模型变化可发布新的依赖选项；其余设置保持确定的 ID 顺序，并逐项读取最新 schema。
	slices.SortFunc(keys, func(a, b string) int {
		if modelIDs[a] != modelIDs[b] {
			if modelIDs[a] {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	var invalid []string
	var temporarySchema map[string]acp.ConfigOption
	temporaryBaseKnown := true
	sameValue := func(a, b acp.ConfigValue) bool {
		return a.Type == b.Type && a.String == b.String && a.Boolean == b.Boolean
	}
	for _, id := range keys {
		setting := settings[id]
		if setting.temporary && temporarySchema == nil {
			var saved acp.ConfigValue
			raw, exists := request.ConfigDefaults[id]
			if !exists || json.Unmarshal(raw, &saved) != nil || !sameValue(saved, setting.Value) {
				before, err := p.client.Registry.Snapshot(p.sessionID())
				if err != nil {
					return nil, err
				}
				// 临时选择可能改变依赖项 schema；只持久化此前已经失效的继承项。
				temporarySchema = make(map[string]acp.ConfigOption, len(before.ConfigOptions))
				for _, option := range before.ConfigOptions {
					temporarySchema[option.ID] = option
					if acpConfigCategory(p.profile.Backend, option.ID, option.Category) == "model" {
						var model acp.ConfigValue
						if raw, exists := request.ConfigDefaults[option.ID]; exists &&
							(json.Unmarshal(raw, &model) != nil || !sameValue(model, option.CurrentValue)) {
							temporaryBaseKnown = false
						}
					}
				}
			}
		}
		accepted, err := p.applyConfigSetting(ctx, setting.ConfigSetting, request, setting.inherited)
		if err != nil {
			return nil, err
		}
		if !accepted {
			before, existed := temporarySchema[id]
			if temporarySchema == nil || temporaryBaseKnown && (!existed || !before.Accepts(setting.Value)) {
				invalid = append(invalid, id)
			}
		}
	}
	// 后续设置也能替换完整 schema；落库前必须再次核对较早应用的选择。
	final, err := p.client.Registry.Snapshot(p.sessionID())
	if err != nil {
		return nil, err
	}
	finalOptions := make(map[string]acp.ConfigOption, len(final.ConfigOptions))
	for _, option := range final.ConfigOptions {
		finalOptions[option.ID] = option
	}
	for _, id := range keys {
		setting := settings[id]
		option, exists := finalOptions[id]
		if exists && option.Accepts(setting.Value) {
			continue
		}
		if !setting.inherited {
			return nil, errors.New("ACP profile configuration is not currently available")
		}
		before, existed := temporarySchema[id]
		if !slices.Contains(invalid, id) && (temporarySchema == nil || temporaryBaseKnown && (!existed || !before.Accepts(setting.Value))) {
			invalid = append(invalid, id)
		}
	}
	return invalid, nil
}

func (p *acpProcess) decorateACPState(state *ACPStateSnapshot) {
	if state == nil {
		return
	}
	state.Cleanup = "owned-processes"
	if runtime.GOOS == "windows" {
		state.Cleanup = "job-object"
	}
	if runtime.GOOS == "darwin" {
		state.Cleanup = "process-group-limited"
	}
	if state.ParentID != "" {
		return
	}
	caps := p.client.InitializeResult.AgentCapabilities
	config := false
	for _, option := range state.ConfigOptions {
		config = config || option.Type == "select" || option.Type == "boolean"
	}
	state.Capabilities = chatmodel.AgentCapabilities{Config: config, Resume: p.profile.AllowResume && caps.SessionCapabilities.Resume != nil || p.profile.AllowLoad && caps.LoadSession, MCP: caps.MCPCapabilities.HTTP, Media: caps.PromptCapabilities.Image, LibraryMCP: caps.MCPCapabilities.HTTP,
		LibraryStdio: p.initialized, LibrarySSE: caps.MCPCapabilities.SSE, LibrarySkills: caps.MCPCapabilities.HTTP,
		Rename: caps.SessionCapabilities.Title != nil, Fork: caps.SessionCapabilities.UnstableFork != nil && p.profile.AllowLoad && caps.LoadSession,
		HistoryBind: p.profile.Backend == chatmodel.BackendAntigravity, Commands: p.profile.AllowCommands}
	state.Capabilities.ForkFromReply = state.Capabilities.Fork && p.profile.Backend == chatmodel.BackendAntigravity && AntigravityReplyForkSupported(p.client.InitializeResult.AgentInfo.Version)
}

// PublicAgentState 仅投影宿主已实现的数据，不发布原始 SDK 元信息或账号。
func PublicAgentState(snapshot *ACPStateSnapshot) *chatmodel.AgentState {
	result := &chatmodel.AgentState{Status: "not_prepared", ConfigOptions: []chatmodel.AgentConfigOption{}}
	if snapshot == nil {
		return result
	}
	result.Connected = snapshot.Connected
	result.Cleanup = snapshot.Cleanup
	result.Capabilities = snapshot.Capabilities
	result.CommandsRevision = ACPCommandsRevision(snapshot.AvailableCommandsKnown, snapshot.AvailableCommands)
	result.Status = "disconnected"
	if snapshot.Connected {
		result.Status = "ready"
	}
	for _, option := range snapshot.ConfigOptions {
		if option.Type != "select" && option.Type != "boolean" {
			continue
		}
		item := chatmodel.AgentConfigOption{ID: option.ID, Name: option.Name, Description: option.Description, Category: option.Category, Type: option.Type}
		if option.Type == "boolean" {
			item.CurrentValue = option.CurrentValue.Boolean
		} else {
			item.CurrentValue = option.CurrentValue.String
		}
		if option.Options != nil {
			for _, choice := range option.Options.Values {
				item.Options = append(item.Options, chatmodel.AgentConfigChoice{Value: choice.Value, Name: choice.Name})
			}
			for _, group := range option.Options.Groups {
				for _, choice := range group.Options {
					item.Options = append(item.Options, chatmodel.AgentConfigChoice{Value: choice.Value, Name: choice.Name, Group: group.Name})
				}
			}
		}
		result.ConfigOptions = append(result.ConfigOptions, item)
	}
	return result
}

// ProbeACP 只初始化协议；不创建／恢复会话，不注入业务 MCP，也不发模型输入。
func ProbeACP(ctx context.Context, profile ACPProfile, cwd string) (result acp.InitializeResult, err error) {
	cwd, err = WorkingDirectory(cwd)
	if err != nil {
		return result, err
	}
	env, err := acpEnvironment(profile, profile.Executable, cwd)
	if err != nil {
		return result, err
	}
	binary, err := resolveACPExecutable(profile.Executable, env)
	if err != nil {
		return result, err
	}
	profile.Env = slices.Clone(env)
	p, err := startACPProcess(profile, binary, cwd, env)
	if err != nil {
		return result, err
	}
	defer func() {
		p.cancel()
		<-p.done
		err = errors.Join(err, p.cleanupErr)
		if err != nil {
			err = sanitizeACPError(err, profile, MCPServer{}, p)
		}
	}()
	if err = p.client.Initialize(ctx); err != nil {
		return result, err
	}
	result = p.client.InitializeResult
	result.AgentInfo.Name = sanitizeACPText(result.AgentInfo.Name, profile, MCPServer{})
	result.AgentInfo.Version = sanitizeACPText(result.AgentInfo.Version, profile, MCPServer{})
	result.AgentInfo.Title = sanitizeACPText(result.AgentInfo.Title, profile, MCPServer{})
	result.Meta = nil
	result.AgentCapabilities.Meta = nil
	for i := range result.AuthMethods {
		result.AuthMethods[i] = sanitizeACPJSON(result.AuthMethods[i], p.protectedValues())
	}
	return result, nil
}
