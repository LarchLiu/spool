package workspace

import (
	"encoding/json"
	"net/http"
	chatmodel "spool/internal/model"
)

// 目录只复用已确认的安全配置；候选选项不是另一个会话的当前选择。
type agentConfigCatalog struct {
	Source        string                        `json:"source"`
	ConfigOptions []chatmodel.AgentConfigOption `json:"config_options"`
	Scope         string                        `json:"scope,omitempty"`
}

func (a *App) agentConfigCatalogResponse(w http.ResponseWriter, r *http.Request, user string) {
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
	var catalog agentConfigCatalog
	var err error
	if chat.Backend == chatmodel.BackendDSH {
		var settings chatmodel.AgentConfigSettings
		if raw := r.URL.Query().Get("config_options"); raw != "" {
			if len(raw) > 16384 || json.Unmarshal([]byte(raw), &settings) != nil || chatmodel.ValidateAgentConfigOptions(chatmodel.CodexOptions{ConfigOptions: settings}) != nil {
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
