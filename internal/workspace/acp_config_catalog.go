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
	cwd := canonicalDirectory(directory)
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
	// 当前聊天优先；候选仅取当前用户自己的同作用域聊天，不泄露共享用户配置。
	rows, err := s.db.Query(`SELECT s.id,a.body FROM acp_config_scope c JOIN sessions s ON s.id=c.chat_id JOIN acp_chat_state a ON a.chat_id=s.id AND a.generation=c.generation WHERE c.fingerprint=? AND s.project_id=? AND s.backend=? AND (s.id=? OR s.user_id=?) ORDER BY CASE WHEN s.id=? THEN 0 ELSE 1 END,s.updated_at DESC,s.id LIMIT 64`, fingerprint, chat.ProjectID, chat.Backend, chat.ID, user, chat.ID)
	if err != nil {
		return result, err
	}
	type entry struct{ id, body string }
	entries := []entry{}
	for rows.Next() {
		var value entry
		if err = rows.Scan(&value.id, &value.body); err != nil {
			rows.Close()
			return result, err
		}
		entries = append(entries, value)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	for _, value := range entries {
		if !s.CanAccessChat(user, value.id) {
			continue
		}
		current, exists := s.getSession(value.id)
		if !exists {
			continue
		}
		currentDir, e := s.sessionDirectory(current)
		if e != nil {
			continue
		}
		if currentFP, _ := acpConfigScopeFingerprint(profile, version, current.ProjectID, currentDir); currentFP != fingerprint {
			continue
		}
		var state chatmodel.AgentState
		if json.Unmarshal([]byte(value.body), &state) != nil || !state.Capabilities.Config || len(state.ConfigOptions) == 0 {
			continue
		}
		result.Source, result.ConfigOptions = "confirmed", state.ConfigOptions
		if value.id != chat.ID {
			result.Source = "candidate"
			for i := range result.ConfigOptions {
				result.ConfigOptions[i].CurrentValue = nil
			}
		}
		return result, nil
	}
	return result, nil
}

func (a *App) acpConfigCatalogResponse(w http.ResponseWriter, r *http.Request, user string) {
	if !clientAgentProfiles(r) {
		agentProfilesRequired(w)
		return
	}
	chat := chatmodel.Session{ProjectID: r.URL.Query().Get("project_id"), Backend: chatmodel.Backend(r.URL.Query().Get("backend"))}
	if chat.Backend != chatmodel.BackendAntigravity || !a.store.CanAccessProject(user, chat.ProjectID) {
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
		apiError(w, 409, "ACP profile is unavailable")
		return
	}
	catalog, err := a.store.acpConfigurationCatalog(user, chat)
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
