package workspace

import (
	"context"
	"encoding/json"
	"errors"

	chatmodel "spool/internal/model"
)

// ACP delegation initially targets the only registered ACP profile. Its dynamic
// catalog is the same real config_options snapshot used by ordinary chats.
func isACPDelegationBackend(backend chatmodel.Backend) bool {
	return backend == chatmodel.BackendAntigravity
}

// Permission and execution-mode choices stay under the user's control in the
// ACP UI. A delegated child receives only model/thinking/speed overrides from a
// real confirmed catalog and otherwise uses the Agent's native defaults.
func acpDelegationOptionAllowed(option chatmodel.AgentConfigOption) bool {
	category := option.Category
	if category == "" || category == "other" {
		switch option.ID {
		case "model", "thought_level":
			category = option.ID
		default:
			return false
		}
	}
	switch category {
	case "model", "thought_level", "speed":
		return true
	default:
		return false
	}
}

func acpDelegationOptions(options []chatmodel.AgentConfigOption) []chatmodel.AgentConfigOption {
	result := make([]chatmodel.AgentConfigOption, 0, len(options))
	for _, option := range options {
		if acpDelegationOptionAllowed(option) {
			option.CurrentValue = nil
			result = append(result, option)
		}
	}
	return result
}

func (a *App) acpDelegationAvailable(backend chatmodel.Backend) error {
	if !isACPDelegationBackend(backend) {
		return errors.New("This ACP Agent is not available for delegation")
	}
	if a.runner == nil || !a.enabled(backend) {
		return errors.New("Antigravity delegation is unavailable")
	}
	if _, ok := a.runner.(acpHostRunner); !ok {
		return errors.New("ACP delegation runner is unavailable")
	}
	_, _, ok, err := a.store.antigravityAgentProfile()
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("Antigravity delegation is unavailable")
	}
	return nil
}

type acpDelegationScope struct {
	project      Project
	workspaceID  string
	directory    string
	conversation string
}

// resolveACPDelegationScope authenticates the target scope shared by catalog
// discovery, preflight and admission. It never starts an Agent.
func (a *App) resolveACPDelegationScope(ctx context.Context, user, parent, peer, subject string, request federationAgentPayload) (acpDelegationScope, error) {
	var scope acpDelegationScope
	if request.Backend != chatmodel.BackendAntigravity || !a.store.CanAccessProject(user, request.Project) {
		return scope, errors.New("Agent configuration access denied")
	}
	if err := a.acpDelegationAvailable(request.Backend); err != nil {
		return scope, err
	}
	project, err := a.store.Project(request.Project)
	if err != nil {
		return scope, err
	}
	scope.project = project
	if request.Conversation == "" {
		workspace, err := a.store.resolveDelegationWorkspace(ctx, project, request.WorkspaceID)
		if err != nil {
			return scope, err
		}
		scope.workspaceID, scope.directory = workspace.ID, workspace.Directory
		return scope, nil
	}
	if parent == "" || !a.remoteConversationAllowed(peer, subject, user, parent, request.Conversation) {
		return scope, errors.New("Agent configuration conversation access denied")
	}
	chat, ok := a.store.getSession(request.Conversation)
	if !ok || chat.ProjectID != project.ID || chat.Backend != request.Backend {
		return scope, errors.New("Agent configuration conversation changed")
	}
	directory, err := a.store.sessionDirectory(chat)
	if err != nil {
		return scope, err
	}
	workspace, err := a.store.delegationWorkspaceForDirectory(ctx, project, directory)
	if err != nil {
		return scope, err
	}
	if request.WorkspaceID != "" && request.WorkspaceID != workspace.ID {
		return scope, errDelegationWorkspaceUnavailable
	}
	scope.workspaceID, scope.directory, scope.conversation = workspace.ID, directory, chat.ID
	return scope, nil
}

// acpDelegationState returns the full confirmed catalog plus the safe subset
// that delegation may override. A missing catalog becomes an empty candidate
// schema: default-only delegation is still possible, but no options may be set.
func (a *App) acpDelegationState(scope acpDelegationScope, backend chatmodel.Backend) (agentConfigCatalog, []chatmodel.AgentConfigOption, error) {
	profile, version, ok, err := a.store.antigravityAgentProfile()
	if err != nil {
		return agentConfigCatalog{}, nil, err
	}
	if !ok {
		return agentConfigCatalog{}, nil, errors.New("Antigravity delegation is unavailable")
	}
	full, err := a.store.acpConfigurationCatalogForDirectory(scope.project.ID, backend, scope.conversation, scope.directory, profile, version)
	if err != nil {
		return full, nil, err
	}
	return full, acpDelegationOptions(full.ConfigOptions), nil
}

// A child chat inherits its saved config options on continuation. Previously
// saved permission/mode overrides are not part of the delegation contract and
// fail closed instead of being reapplied or silently sent as high privilege.
func validateACPSavedDelegationConfig(allowed []chatmodel.AgentConfigOption, saved chatmodel.AgentConfigSettings) error {
	if len(saved) == 0 {
		return nil
	}
	if err := validateDelegationConfig(allowed, saved, ""); err != nil {
		return errors.New("This delegated Antigravity conversation has a saved configuration override that delegation cannot verify; clear it or start a new conversation")
	}
	return nil
}

func validateACPCatalogConfig(options []chatmodel.AgentConfigOption, settings chatmodel.AgentConfigSettings) error {
	tolerant := make(chatmodel.AgentConfigSettings, len(settings))
	for id, raw := range settings {
		var matched *chatmodel.AgentConfigOption
		for i := range options {
			if options[i].ID == id {
				matched = &options[i]
				break
			}
		}
		if matched != nil && matched.Type == "select" {
			category := matched.Category
			if (category == "" || category == "other") && matched.ID == "thought_level" {
				category = "thought_level"
			}
			if category == "thought_level" {
				var value string
				if err := json.Unmarshal(raw, &value); err != nil || value == "" {
					return errors.New("Antigravity thought level requires a non-empty string")
				}
				continue
			}
		}
		tolerant[id] = raw
	}
	return validateDelegationConfig(options, tolerant, "")
}

// acpDelegationCatalog is the remote/Code Mode catalog endpoint. It returns
// candidate-only schema data bound to the requesting parent, peer generation,
// target project and exact directory. It never returns saved current values.
func (a *App) acpDelegationCatalog(ctx context.Context, user, parent, peer, subject string, request federationAgentPayload) (federationDelegationCatalog, error) {
	var result federationDelegationCatalog
	if request.Backend != chatmodel.BackendAntigravity {
		return result, errors.New("Agent configuration access denied")
	}
	settings, err := normalizeDelegationConfig(request.ConfigOptions)
	if err != nil {
		return result, err
	}
	scope, err := a.resolveACPDelegationScope(ctx, user, parent, peer, subject, request)
	if err != nil {
		return result, err
	}
	full, allowed, err := a.acpDelegationState(scope, request.Backend)
	if err != nil {
		return result, err
	}
	if scope.conversation != "" {
		saved, err := a.store.agentConfigChoices(scope.conversation)
		if err != nil {
			return result, err
		}
		if err := validateACPSavedDelegationConfig(allowed, saved); err != nil {
			return result, err
		}
	}
	if full.Source == "unavailable" && len(settings) != 0 {
		return result, errors.New("Antigravity configuration is unavailable; omit config_options to use Agent defaults")
	}
	if err := validateACPCatalogConfig(allowed, settings); err != nil {
		return result, err
	}
	current, err := a.store.Project(scope.project.ID)
	if err != nil || current.Path != scope.project.Path || current.Name != scope.project.Name || !a.store.CanAccessProject(user, scope.project.ID) || a.acpDelegationAvailable(request.Backend) != nil {
		return result, errors.New("Agent configuration target changed")
	}
	registered, err := a.store.delegationWorkspaceForDirectory(ctx, current, scope.directory)
	if err != nil || registered.ID != scope.workspaceID || !sameCleanPath(registered.Directory, scope.directory) {
		return result, errDelegationWorkspaceUnavailable
	}
	if scope.conversation != "" {
		if parent == "" || !a.remoteConversationAllowed(peer, subject, user, parent, scope.conversation) {
			return result, errors.New("Agent configuration conversation access denied")
		}
		chat, ok := a.store.getSession(scope.conversation)
		if !ok || chat.ProjectID != current.ID || chat.Backend != request.Backend {
			return result, errors.New("Agent configuration conversation changed")
		}
		directory, err := a.store.sessionDirectory(chat)
		if err != nil || !sameCleanPath(directory, scope.directory) {
			return result, errDelegationWorkspaceUnavailable
		}
	}
	result.agentConfigCatalog = agentConfigCatalog{Source: "candidate", ConfigOptions: allowed}
	if result.ConfigOptions == nil {
		result.ConfigOptions = []chatmodel.AgentConfigOption{}
	}
	// Keep thought-level dependency drafts stable while the model changes, as
	// for DSH. The full confirm-scope fingerprint still changes with the catalog.
	identity := make([]chatmodel.AgentConfigOption, 0, len(allowed))
	for _, option := range allowed {
		if option.Category != "thought_level" && option.ID != "thought_level" {
			identity = append(identity, option)
		}
	}
	sourceBinding := full.Scope + "\n" + full.Source
	binding, _ := json.Marshal(struct {
		User, Parent, Peer, Subject, Project, Directory, Source string
		Backend                                                 chatmodel.Backend
		Options                                                 []chatmodel.AgentConfigOption
	}{user, parent, peer, subject, scope.project.ID, scope.directory, sourceBinding, request.Backend, identity})
	result.Scope = delegationBindingFingerprint(binding)
	result.Dependencies = settings
	if result.Dependencies == nil {
		result.Dependencies = chatmodel.AgentConfigSettings{}
	}
	result.Capabilities = federationDelegationSupportFor(request.Backend, "").Capabilities
	return result, nil
}

// prepareACPDelegation validates explicit dynamic options immediately before
// admission. It also rechecks saved continuation overrides so a previously
// confirmed child cannot carry an unverified permission choice into a new turn.
func (a *App) prepareACPDelegation(ctx context.Context, request federationAgentPayload, scope acpDelegationScope) error {
	if request.Model != "" || request.Effort != "" {
		return errors.New("Antigravity delegation uses config_options; model and reasoning_effort must be empty")
	}
	settings, err := normalizeDelegationConfig(request.ConfigOptions)
	if err != nil {
		return err
	}
	_, allowed, err := a.acpDelegationState(scope, request.Backend)
	if err != nil {
		return err
	}
	if scope.conversation != "" {
		saved, err := a.store.agentConfigChoices(scope.conversation)
		if err != nil {
			return err
		}
		if err := validateACPSavedDelegationConfig(allowed, saved); err != nil {
			return err
		}
	}
	if err := validateDelegationConfig(allowed, settings, ""); err != nil {
		return err
	}
	if len(settings) != 0 && len(allowed) == 0 {
		return errors.New("Antigravity configuration is unavailable; omit config_options to use Agent defaults")
	}
	return nil
}

// ACP agents are advertised only after the dedicated capability probe. The
// legacy agents operation stays Codex/Claude-only for old clients.
func (a *App) acpDelegationAgents(user, project string) ([]AgentInfo, error) {
	if !a.store.CanAccessProject(user, project) {
		return nil, errors.New("Project or Antigravity agent unavailable")
	}
	if a.acpDelegationAvailable(chatmodel.BackendAntigravity) != nil {
		return []AgentInfo{}, nil
	}
	agents, err := a.store.Agents()
	if err != nil {
		return nil, err
	}
	result := make([]AgentInfo, 0, 1)
	for _, info := range agents {
		if info.Backend == chatmodel.BackendAntigravity && info.Enabled && info.Installed {
			info.Catalog = chatmodel.CodexCatalog{Models: []chatmodel.CodexModel{}}
			result = append(result, info)
		}
	}
	return result, nil
}
