package workspace

import (
	"errors"
	"net/http"
	"strings"

	"spool/internal/agent"
	"spool/internal/library"
	chatmodel "spool/internal/model"
)

func (s *Store) dshMCPBridgeEnabled() bool {
	if s == nil {
		return false
	}
	settings, err := s.Settings()
	return err == nil && settings.DSHMCPBridgeEnabled
}

func (a *App) dshMCPBridgeEnabled() bool {
	if a == nil {
		return false
	}
	return a.activeSettings().DSHMCPBridgeEnabled
}

// 在原生准备后的挂载和提交边界重新核验选择及资源版本，拒绝使用过期凭据／命令。
func (a *App) recheckDSHLibrary(chat chatmodel.Session, prompt string, expected library.Runtime) error {
	if (len(expected.MCPs) != 0 || len(expected.Skills) != 0) && !a.dshMCPBridgeEnabled() {
		return errors.New("DSH MCP bridge is disabled")
	}
	current, err := a.store.ChatLibrary(chat.ProjectID, chat.ID, prompt)
	if err != nil {
		return err
	}
	if current.Revision != expected.Revision {
		return errors.New("DSH Library resources changed; retry with the current selection")
	}
	return agent.ValidateDSHLibraryRuntime(current)
}

func clientDSHLibrary(r *http.Request) bool {
	return clientCapability(r, "dsh-library-v1", "dsh_library")
}

func dshAgentStateForClient(r *http.Request, state *chatmodel.AgentState) *chatmodel.AgentState {
	if state == nil || clientDSHLibrary(r) {
		return state
	}
	copyState := *state
	copyState.Capabilities.LibraryMCP = false
	copyState.Capabilities.LibraryStdio = false
	copyState.Capabilities.LibrarySSE = false
	copyState.Capabilities.LibrarySkills = false
	return &copyState
}

// dshSessionCapabilitiesFor publishes DSH Library capabilities in transport
// tiers only when the administrator has enabled the session-scoped MCP bridge.
// HTTP (streamable-http) and stdio are supported; SSE remains explicitly false.
func dshSessionCapabilitiesFor(bridgeEnabled bool) chatmodel.AgentCapabilities {
	caps := chatmodel.AgentCapabilities{
		Steering:                true,
		Config:                  true,
		ConfigCatalog:           true,
		Resume:                  true,
		Rename:                  true,
		Archive:                 true,
		Media:                   true,
		Fork:                    true,
		ForkFromReply:           true,
		HistoryBind:             true,
		Commands:                true,
		NativeSkills:            true,
		CommandCatalogWhileBusy: true,
	}
	if bridgeEnabled {
		caps.MCP = true
		caps.LibraryMCP = true
		caps.LibraryStdio = true
		caps.LibrarySSE = false
		caps.LibrarySkills = true
	}
	return caps
}

func (a *App) dshSessionCapabilities() chatmodel.AgentCapabilities {
	return dshSessionCapabilitiesFor(a.dshMCPBridgeEnabled())
}

func (a *App) dshChatMCPState(projectID, chatID string) (*library.Bindings, chatmodel.LibraryMCPSelectionResponse, error) {
	tx, err := a.store.db.Begin()
	if err != nil {
		return nil, chatmodel.LibraryMCPSelectionResponse{}, err
	}
	defer tx.Rollback()
	bindings, selection, err := chatMCPState(tx, projectID, chatID)
	if err != nil {
		return nil, chatmodel.LibraryMCPSelectionResponse{}, err
	}
	if err := tx.Rollback(); err != nil {
		return nil, chatmodel.LibraryMCPSelectionResponse{}, err
	}
	return bindings, selection, nil
}

// validateDSHLibraryInput validates DSH Library MCP selections and /library:<id>
// requests. When the bridge is disabled, any Library MCP, bound Library Skill,
// or /library:<id> command is rejected. When enabled, missing/disabled selected
// MCPs, SSE MCPs, server name conflicts, invalid /library:<id>, and attachments
// on /library:<id> are rejected explicitly with no silent drop or prompt fallback.
// It returns isLibrarySkill=true when input.Message is a valid /library:<id>
// invocation so validateDSHInput skips native DSH slash-skill lookup.
func (a *App) validateDSHLibraryInput(chat chatmodel.Session, input messageInput) (bool, error) {
	explicitSkillID, err := chatmodel.ParseLibrarySkillCommand(input.Message)
	if err != nil {
		return false, agentInputError{err: err}
	}
	hasExplicitSkill := explicitSkillID != ""

	// Check selections before loading resources: disabled or missing entries are
	// still selected and must not silently disappear from a DSH request.
	bindings, selection, err := a.dshChatMCPState(chat.ProjectID, chat.ID)
	if err != nil {
		return false, err
	}
	if !a.dshMCPBridgeEnabled() {
		if len(selection.SelectedMCPIDs) != 0 || len(bindings.Skills) != 0 || hasExplicitSkill {
			return false, agentInputError{err: errors.New("DeepSeek Harness Library resources are unavailable")}
		}
		return false, nil
	}

	if hasExplicitSkill && len(input.files) > 0 {
		return false, agentInputError{err: errors.New("Agent commands do not accept attachments")}
	}
	resources, err := a.store.ChatLibrary(chat.ProjectID, chat.ID, input.Message)
	if err != nil {
		return false, agentInputError{err: err}
	}
	resolvedMCPs := make(map[string]bool, len(resources.MCPs))
	for _, entry := range resources.MCPs {
		if entry.Enabled {
			resolvedMCPs[entry.ID] = true
		}
	}
	for _, id := range selection.SelectedMCPIDs {
		if !resolvedMCPs[id] {
			return false, agentInputError{err: errors.New("Selected Library MCP is disabled or unavailable; update chat MCP selection before sending")}
		}
	}
	if err := agent.ValidateDSHLibraryRuntime(resources); err != nil {
		return false, agentInputError{err: err}
	}
	return hasExplicitSkill, nil
}

func mergeDSHLibraryCommands(native, resources []chatmodel.SlashCommand) []chatmodel.SlashCommand {
	seenTokens, seenIDs := map[string]bool{}, map[string]bool{}
	out := make([]chatmodel.SlashCommand, 0, len(native)+len(resources))
	for _, command := range native {
		nameKey := strings.ToLower(command.Name)
		if nameKey == "" {
			continue
		}
		// Reserve the library: namespace strictly for Spool Library skills so native
		// DSH skills cannot shadow Library skills or create duplicate client tokens.
		if command.Scope != "library" && strings.HasPrefix(nameKey, "library:") {
			continue
		}
		if seenTokens[nameKey] || command.Scope == "library" && command.PluginID != "" && seenIDs[command.PluginID] {
			continue
		}
		seenTokens[nameKey] = true
		if len(command.Aliases) > 0 {
			filteredAliases := make([]string, 0, len(command.Aliases))
			for _, alias := range command.Aliases {
				aliasKey := strings.ToLower(alias)
				if aliasKey == "" || aliasKey == nameKey || seenTokens[aliasKey] {
					continue
				}
				if command.Scope != "library" && strings.HasPrefix(aliasKey, "library:") {
					continue
				}
				seenTokens[aliasKey] = true
				filteredAliases = append(filteredAliases, alias)
			}
			if len(filteredAliases) == 0 {
				command.Aliases = nil
			} else {
				command.Aliases = filteredAliases
			}
		}
		if command.Scope == "library" && command.PluginID != "" {
			seenIDs[command.PluginID] = true
		}
		out = append(out, command)
	}
	for _, command := range resources {
		nameKey := strings.ToLower(command.Name)
		if nameKey == "" || seenTokens[nameKey] || command.PluginID != "" && seenIDs[command.PluginID] {
			continue
		}
		seenTokens[nameKey] = true
		if command.PluginID != "" {
			seenIDs[command.PluginID] = true
		}
		out = append(out, command)
	}
	return out
}

func (a *App) dshLibraryCatalogAndCommands(projectID, chatID string, commands []chatmodel.SlashCommand) (*chatmodel.LibraryPermissionCatalog, []chatmodel.SlashCommand, error) {
	if !a.dshMCPBridgeEnabled() {
		return nil, commands, nil
	}
	libCatalog, libCommands, err := a.store.LibraryCatalog(projectID, chatID)
	if err != nil {
		return nil, nil, err
	}
	return libCatalog, mergeDSHLibraryCommands(commands, libCommands), nil
}
