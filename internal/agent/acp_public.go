package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"slices"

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
	return ACPProfile{Backend: chatmodel.BackendAntigravity, Executable: executable, Args: []string{"acp", "--disable-telemetry", "--process-per-session"}, Revision: "antigravity-acp-v1", AllowResume: true, AllowLoad: true, trustedProcessGroup: true}
}

// IsACPAuthenticationError 只检查标准结构化错误码，不匹配私密消息或 stderr。
func IsACPAuthenticationError(err error) bool {
	var rpc *acp.RPCError
	return errors.As(err, &rpc) && rpc != nil && rpc.Code == acp.AuthRequired
}

// Prepare 明确准备／恢复会话，但不提交模型 prompt；与 Run 共用 reservation。
func (r *ACPRunner) Prepare(ctx context.Context, request AgentRequest) (*ACPStateSnapshot, error) {
	request.acpPrepare = true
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

func (p *acpProcess) applyRequestConfig(ctx context.Context, request AgentRequest) error {
	settings := make([]acp.ConfigSetting, 0, len(request.ACPConfigOptions)+2)
	keys := make([]string, 0, len(request.ACPConfigOptions))
	for key := range request.ACPConfigOptions {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		var value acp.ConfigValue
		if json.Unmarshal(request.ACPConfigOptions[key], &value) != nil || value.Type != "select" && value.Type != "boolean" {
			return errors.New("invalid ACP configuration value")
		}
		settings = append(settings, acp.ConfigSetting{ConfigID: key, Value: value})
	}
	for _, category := range []struct{ name, value string }{{"model", request.Model}, {"thought_level", request.ReasoningEffort}} {
		if category.value == "" {
			continue
		}
		snapshot, err := p.client.Registry.Snapshot(p.sessionID())
		if err != nil {
			return err
		}
		id := ""
		for _, option := range snapshot.ConfigOptions {
			if option.Category == category.name {
				if id != "" {
					return errors.New("ACP configuration category is ambiguous")
				}
				id = option.ID
			}
		}
		if id == "" {
			return errors.New("ACP configuration category is unavailable; no message was sent")
		}
		for _, setting := range settings {
			if setting.ConfigID == id && (setting.Value.Type != "select" || setting.Value.String != category.value) {
				return errors.New("conflicting ACP configuration values")
			}
		}
		settings = append(settings, acp.ConfigSetting{ConfigID: id, Value: acp.SelectValue(category.value)})
	}
	return p.applySessionConfig(ctx, settings, request)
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
		HistoryBind: p.profile.Backend == chatmodel.BackendAntigravity}
	state.Capabilities.ForkFromReply = state.Capabilities.Fork && p.profile.Backend == chatmodel.BackendAntigravity && AntigravityReplyForkSupported(p.client.InitializeResult.AgentInfo.Version)
}

// PublicAgentState 仅投影宿主已实现的数据，不发布原始 SDK 元信息或账号。
func PublicAgentState(snapshot *ACPStateSnapshot) *chatmodel.AgentState {
	result := &chatmodel.AgentState{Status: "not_prepared", ConfigOptions: []chatmodel.ACPConfigOption{}}
	if snapshot == nil {
		return result
	}
	result.Connected = snapshot.Connected
	result.Cleanup = snapshot.Cleanup
	result.Capabilities = snapshot.Capabilities
	result.Status = "disconnected"
	if snapshot.Connected {
		result.Status = "ready"
	}
	for _, option := range snapshot.ConfigOptions {
		if option.Type != "select" && option.Type != "boolean" {
			continue
		}
		item := chatmodel.ACPConfigOption{ID: option.ID, Name: option.Name, Description: option.Description, Category: option.Category, Type: option.Type}
		if option.Type == "boolean" {
			item.CurrentValue = option.CurrentValue.Boolean
		} else {
			item.CurrentValue = option.CurrentValue.String
		}
		if option.Options != nil {
			for _, choice := range option.Options.Values {
				item.Options = append(item.Options, chatmodel.ACPConfigChoice{Value: choice.Value, Name: choice.Name})
			}
			for _, group := range option.Options.Groups {
				for _, choice := range group.Options {
					item.Options = append(item.Options, chatmodel.ACPConfigChoice{Value: choice.Value, Name: choice.Name, Group: group.Name})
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
