package workspace

import (
	"net/http"
	"strings"

	chatmodel "spool/internal/model"
)

// 格式协商不授予权限；旧客户端不接收无法正确解释的 ACP 身份。
func clientAgentProfiles(r *http.Request) bool {
	if r.URL.Query().Get("agent_profiles") == "1" {
		return true
	}
	for _, part := range strings.Split(r.Header.Get("X-Spool-Client-Capabilities"), ",") {
		if strings.TrimSpace(part) == "agent-profiles-v1" {
			return true
		}
	}
	return false
}
func varyAgentProfiles(w http.ResponseWriter) { w.Header().Add("Vary", "X-Spool-Client-Capabilities") }
func agentsForClient(r *http.Request, agents []AgentInfo) []AgentInfo {
	if clientAgentProfiles(r) {
		return agents
	}
	out := make([]AgentInfo, 0, len(agents))
	for _, agent := range agents {
		if agent.Backend.Native() {
			out = append(out, agent)
		}
	}
	return out
}
func chatsForClient(r *http.Request, chats []chatmodel.Session) []chatmodel.Session {
	if clientAgentProfiles(r) {
		return chats
	}
	out := make([]chatmodel.Session, 0, len(chats))
	for _, chat := range chats {
		if chat.Backend.Native() {
			out = append(out, chat)
		}
	}
	return out
}
func navigationForClient(r *http.Request, navigation Navigation) Navigation {
	navigation.Chats = chatsForClient(r, navigation.Chats)
	return navigation
}
func agentProfilesRequired(w http.ResponseWriter) {
	apiJSON(w, http.StatusConflict, map[string]string{"code": "agent_profiles_required", "error": "Upgrade your client to use this Agent profile"})
}
