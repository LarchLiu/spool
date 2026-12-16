package workspace

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// 目录只复用已确认的安全配置；候选选项不是另一个会话的当前选择。
type acpConfigCatalog struct {
	Source        string                      `json:"source"`
	ConfigOptions []chatmodel.ACPConfigOption `json:"config_options"`
	Scope         string                      `json:"scope,omitempty"`
}

// 公开不透明修订而非宿主路径、环境或配置正文。
func acpPublicConfigRevision(info AgentInfo) string {
	if info.Backend != chatmodel.BackendAntigravity {
		return ""
	}
	profile := agent.AntigravityProfile(acpExecutable(info))
	body, err := json.Marshal(struct {
		Version, ResolvedPath string
		Profile               agent.ACPProfile
	}{info.Version, info.ResolvedPath, profile})
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(body))
}

func projectDirectoryRevision(path string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(canonicalDirectory(path))))
}

func (s *Store) antigravityAgentProfile() (agent.ACPProfile, string, bool, error) {
	var body string
	err := s.db.QueryRow(`SELECT body FROM agents WHERE backend=?`, chatmodel.BackendAntigravity).Scan(&body)
	if err == sql.ErrNoRows {
		return agent.ACPProfile{}, "", false, nil
	}
	if err != nil {
		return agent.ACPProfile{}, "", false, err
	}
	var info agentRecord
	if json.Unmarshal([]byte(body), &info) != nil || !info.Enabled || !info.Installed {
		return agent.ACPProfile{}, "", false, nil
	}
	info.AgentInfo.Executable, info.AgentInfo.ResolvedPath = info.Executable, info.ResolvedPath
	return agent.AntigravityProfile(acpExecutable(info.AgentInfo)), info.Version, true, nil
}

func (s *Store) acpConfigFingerprint(chat chatmodel.Session) string {
	if chat.Backend != chatmodel.BackendAntigravity {
		return ""
	}
	directory, err := s.sessionDirectory(chat)
	if err != nil {
		return ""
	}
	profile, version, ok, err := s.antigravityAgentProfile()
	if err != nil || !ok {
		return ""
	}
	fingerprint, _ := acpConfigScopeFingerprint(profile, version, chat.ProjectID, directory)
	return fingerprint
}

func acpConfigScopeFingerprint(profile agent.ACPProfile, version, project, directory string) (string, string) {
	fingerprint, err := antigravityProfileFingerprint(profile, directory)
	if err != nil {
		return "", ""
	}
	cwd, err := agent.WorkingDirectory(directory)
	if err != nil {
		return "", ""
	}
	value, err := json.Marshal(struct {
		Profile, Version, Project, Directory string
	}{fingerprint, version, project, cwd})
	if err != nil {
		return "", ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(value)), cwd
}

type CachedAgentModel struct {
	Value string `json:"value"`
	Name  string `json:"name"`
	Group string `json:"group,omitempty"`
}

func extractCachedAgentModels(state chatmodel.AgentState) []CachedAgentModel {
	if !state.Capabilities.Config {
		return nil
	}
	var fallback *chatmodel.ACPConfigOption
	var chosen *chatmodel.ACPConfigOption
	for i := range state.ConfigOptions {
		opt := &state.ConfigOptions[i]
		if opt.Type != "select" || len(opt.Options) == 0 {
			continue
		}
		if opt.Category == "model" {
			chosen = opt
			break
		}
		if fallback == nil && opt.ID == "model" && (opt.Category == "" || opt.Category == "other") {
			fallback = opt
		}
	}
	if chosen == nil {
		chosen = fallback
	}
	if chosen == nil {
		return nil
	}
	seen := map[string]bool{}
	models := make([]CachedAgentModel, 0, len(chosen.Options))
	for _, option := range chosen.Options {
		if option.Value != "" && !seen[option.Value] {
			seen[option.Value] = true
			models = append(models, CachedAgentModel{Value: option.Value, Name: option.Name, Group: option.Group})
		}
	}
	return models
}

// AgentCachedModelsForHost 为可信宿主管理提供每个 Agent 最新有效的模型目录。
// 项目／目录只用于验证缓存，既不分组展示，也不合并旧目录；不探测或准备 Agent。
func (s *Store) AgentCachedModelsForHost() (map[chatmodel.Backend][]CachedAgentModel, error) {
	result := map[chatmodel.Backend][]CachedAgentModel{}
	profile, version, ok, err := s.antigravityAgentProfile()
	if err != nil || !ok {
		return result, err
	}
	rows, err := s.db.Query(`SELECT COALESCE(s.project_id,''),
		CASE WHEN l.session_id IS NOT NULL THEN COALESCE(l.directory,'') ELSE COALESCE(w.directory,p.path,'') END,
		c.fingerprint,a.body
		FROM acp_config_scope c
		JOIN sessions s ON s.id=c.chat_id
		JOIN acp_chat_state a ON a.chat_id=s.id AND a.generation=c.generation
		LEFT JOIN local_sessions l ON l.session_id=s.id
		LEFT JOIN session_workspaces w ON w.session_id=s.id
		LEFT JOIN projects p ON p.id=s.project_id
		WHERE s.backend=?
		ORDER BY s.updated_at DESC,s.id`, chatmodel.BackendAntigravity)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type directoryScope struct{ project, directory string }
	type currentScope struct{ fingerprint, cwd string }
	current := map[directoryScope]currentScope{}
	for rows.Next() {
		var project, directory, fingerprint, body string
		if err = rows.Scan(&project, &directory, &fingerprint, &body); err != nil {
			return nil, err
		}
		key := directoryScope{project, directory}
		scope, cached := current[key]
		if !cached {
			scope.fingerprint, scope.cwd = acpConfigScopeFingerprint(profile, version, project, directory)
			current[key] = scope
		}
		if scope.cwd == "" || fingerprint != scope.fingerprint {
			continue
		}
		var state chatmodel.AgentState
		if json.Unmarshal([]byte(body), &state) != nil {
			continue
		}
		if models := extractCachedAgentModels(state); len(models) > 0 {
			result[chatmodel.BackendAntigravity] = models
			return result, nil
		}
	}
	return result, rows.Err()
}

func recordACPConfigScope(tx *sql.Tx, chatID, fingerprint, generation string, state *chatmodel.AgentState) error {
	if fingerprint == "" || state == nil || !state.Capabilities.Config || len(state.ConfigOptions) == 0 {
		return nil
	}
	// 同一旧连接不能在管理员修改 profile 后把旧目录重新标成当前目录。
	_, err := tx.Exec(`INSERT INTO acp_config_scope VALUES(?,?,?) ON CONFLICT(chat_id) DO UPDATE SET fingerprint=excluded.fingerprint,generation=excluded.generation WHERE acp_config_scope.generation<>excluded.generation OR acp_config_scope.fingerprint=excluded.fingerprint`, chatID, fingerprint, generation)
	return err
}

func (s *Store) acpConfigurationCatalog(user string, chat chatmodel.Session) (acpConfigCatalog, error) {
	result := acpConfigCatalog{Source: "unavailable", ConfigOptions: []chatmodel.ACPConfigOption{}}
	if chat.Backend != chatmodel.BackendAntigravity {
		return result, nil
	}
	// 用户决定是否可在目标作用域使用配置，不隔离 Agent 的候选 schema。
	if chat.ID == "" && !s.CanCreateChat(user, chat.ProjectID) || chat.ID != "" && !s.CanControlChat(user, chat.ID) {
		return result, nil
	}
	profile, version, ok, err := s.antigravityAgentProfile()
	if err != nil || !ok {
		return result, err
	}
	directory, err := s.sessionDirectory(chat)
	if err != nil {
		return result, nil
	}
	fingerprint, _ := acpConfigScopeFingerprint(profile, version, chat.ProjectID, directory)
	result.Scope = fingerprint
	if fingerprint == "" {
		return result, nil
	}
	// 当前聊天确认值 > 同作用域候选 > 跨项目／cwd 的最新有效候选。
	// 候选 schema 可跨用户共享；来源选择与正文不随目录返回。
	rows, err := s.db.Query(`SELECT s.id,COALESCE(s.project_id,''),
		CASE WHEN l.session_id IS NOT NULL THEN COALESCE(l.directory,'') ELSE COALESCE(w.directory,p.path,'') END,
		c.fingerprint,a.body
		FROM acp_config_scope c
		JOIN sessions s ON s.id=c.chat_id
		JOIN acp_chat_state a ON a.chat_id=s.id AND a.generation=c.generation
		LEFT JOIN local_sessions l ON l.session_id=s.id
		LEFT JOIN session_workspaces w ON w.session_id=s.id
		LEFT JOIN projects p ON p.id=s.project_id
		WHERE s.backend=?
		ORDER BY CASE WHEN s.id=? THEN 0 WHEN c.fingerprint=? THEN 1 ELSE 2 END,s.updated_at DESC,s.id`, chat.Backend, chat.ID, fingerprint)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	type directoryScope struct{ project, directory string }
	// 只在本次读取内复用指纹（包括失败）；同作用域的每份正文仍须独立检查。
	current := map[directoryScope]string{{chat.ProjectID, directory}: fingerprint}
	for rows.Next() {
		var id, project, directory, savedFingerprint, body string
		if err = rows.Scan(&id, &project, &directory, &savedFingerprint, &body); err != nil {
			return result, err
		}
		// 以来源自身的当前目录验证旧指纹，不能把来源指纹冒充目标 scope。
		key := directoryScope{project, directory}
		currentFP, cached := current[key]
		if !cached {
			currentFP, _ = acpConfigScopeFingerprint(profile, version, project, directory)
			current[key] = currentFP
		}
		if currentFP == "" || currentFP != savedFingerprint || id == chat.ID && currentFP != fingerprint {
			continue
		}
		var state chatmodel.AgentState
		if json.Unmarshal([]byte(body), &state) != nil || !state.Capabilities.Config || len(state.ConfigOptions) == 0 {
			continue
		}
		result.Source, result.ConfigOptions = "confirmed", state.ConfigOptions
		if id != chat.ID {
			result.Source = "candidate"
			for i := range result.ConfigOptions {
				result.ConfigOptions[i].CurrentValue = nil
			}
		}
		return result, nil
	}
	return result, rows.Err()
}

func (a *App) acpConfigCatalogResponse(w http.ResponseWriter, r *http.Request, user string) {
	chat := chatmodel.Session{ProjectID: r.URL.Query().Get("project_id"), Backend: chatmodel.Backend(r.URL.Query().Get("backend"))}
	if !requireClientBackend(w, r, chat.Backend) {
		return
	}
	if !clientAgentProfiles(r) {
		agentProfilesRequired(w)
		return
	}
	if (chat.Backend != chatmodel.BackendAntigravity && chat.Backend != chatmodel.BackendDSH) || !a.store.CanAccessProject(user, chat.ProjectID) {
		apiError(w, 404, "Agent configuration is unavailable")
		return
	}
	if id := r.URL.Query().Get("chat_id"); id != "" {
		owned, ok := a.store.getSession(id)
		if !ok || owned.ProjectID != chat.ProjectID || owned.Backend != chat.Backend || owned.ProjectPlugin != "" || owned.AutomationChat || !a.store.CanControlChat(user, id) {
			apiError(w, 404, "Agent configuration is unavailable")
			return
		}
		chat = owned
	} else if !a.store.CanCreateChat(user, chat.ProjectID) {
		apiError(w, 404, "Agent configuration is unavailable")
		return
	}
	if !a.enabled(chat.Backend) {
		apiError(w, 409, "Agent profile is unavailable")
		return
	}
	var catalog acpConfigCatalog
	var err error
	if chat.Backend == chatmodel.BackendDSH {
		var settings chatmodel.ACPConfigSettings
		if raw := r.URL.Query().Get("config_options"); raw != "" {
			if len(raw) > 16384 || json.Unmarshal([]byte(raw), &settings) != nil || chatmodel.ValidateACPOptions(chatmodel.CodexOptions{ConfigOptions: settings}) != nil {
				apiError(w, 400, "Invalid Agent configuration")
				return
			}
		}
		catalog, err = a.dshConfigurationCatalog(r.Context(), chat, settings)
	} else {
		catalog, err = a.store.acpConfigurationCatalog(user, chat)
	}
	if err != nil {
		apiError(w, 503, "Agent configuration is unavailable")
		return
	}
	// I/O 完成后再次检查来源登录由路由负责，项目／聊天权限不能使用陈旧快照。
	if !a.store.CanAccessProject(user, chat.ProjectID) || chat.ID != "" && !a.store.CanControlChat(user, chat.ID) || chat.ID == "" && !a.store.CanCreateChat(user, chat.ProjectID) {
		apiError(w, 403, "Agent configuration access denied")
		return
	}
	varyAgentProfiles(w)
	apiJSON(w, 200, catalog)
}
