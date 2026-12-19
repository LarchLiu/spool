package workspace

import (
	"net/http"
	"strings"

	chatmodel "spool/internal/model"
)

func clientCapability(r *http.Request, token, query string) bool {
	if r.URL.Query().Get(query) == "1" {
		return true
	}
	for _, part := range strings.Split(r.Header.Get("X-Spool-Client-Capabilities"), ",") {
		if strings.TrimSpace(part) == token {
			return true
		}
	}
	return false
}
func clientAgentProfiles(r *http.Request) bool {
	return clientCapability(r, "agent-profiles-v1", "agent_profiles")
}
func clientDSHCompact(r *http.Request) bool {
	return clientCapability(r, "dsh-compact-v1", "dsh_compact")
}
func clientDSHNative(r *http.Request) bool {
	return clientAgentProfiles(r) && clientCapability(r, "dsh-native-v1", "dsh_native")
}
func clientBackend(r *http.Request, backend chatmodel.Backend) bool {
	if backend == chatmodel.BackendDSH {
		return clientDSHNative(r)
	}
	return backend.Native() || backend.IsACP() && clientAgentProfiles(r)
}
func requireClientBackend(w http.ResponseWriter, r *http.Request, backend chatmodel.Backend) bool {
	if backend == chatmodel.BackendDSH && !clientDSHNative(r) {
		varyAgentProfiles(w)
		apiJSON(w, http.StatusConflict, map[string]string{"code": "dsh_native_required", "error": "Upgrade your client to use DeepSeek Harness"})
		return false
	}
	if backend.IsACP() && !clientAgentProfiles(r) {
		agentProfilesRequired(w)
		return false
	}
	return true
}
func varyAgentProfiles(w http.ResponseWriter) { w.Header().Add("Vary", "X-Spool-Client-Capabilities") }
func agentsForClient(r *http.Request, agents []AgentInfo) []AgentInfo {
	out := make([]AgentInfo, 0, len(agents))
	for _, agent := range agents {
		if clientBackend(r, agent.Backend) {
			if agent.Backend == chatmodel.BackendDSH && !clientDSHLibrary(r) && agent.Capabilities != nil {
				caps := *agent.Capabilities
				caps.LibraryMCP = false
				caps.LibraryStdio = false
				caps.LibrarySSE = false
				caps.LibrarySkills = false
				agent.Capabilities = &caps
			}
			out = append(out, agent)
		}
	}
	return out
}
func chatsForClient(r *http.Request, chats []chatmodel.Session) []chatmodel.Session {
	out := make([]chatmodel.Session, 0, len(chats))
	for _, chat := range chats {
		if clientBackend(r, chat.Backend) {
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
	varyAgentProfiles(w)
	apiJSON(w, http.StatusConflict, map[string]string{"code": "agent_profiles_required", "error": "Upgrade your client to use this Agent profile"})
}
