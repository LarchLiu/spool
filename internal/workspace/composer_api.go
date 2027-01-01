package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"spool/internal/agent"
	"spool/internal/i18n"
	"spool/internal/library"
	chatmodel "spool/internal/model"
)

type agentTaskMessagesKey struct{}

type messageInput struct {
	userID            string
	agentIdentity     *authIdentity
	workMandate       *workMandateAuthority // private host-only source; never decoded from JSON
	agentTaskMessages *agentTaskMessageScope
	agentStarted      func(string)
	agentFinished     func(agent.AgentResult, error)
	// Server-side admission for a scoped child turn. These hooks cannot be
	// supplied by a client or reused by queued composer messages.
	checkTurnCommit func(*sql.Tx, chatmodel.Turn) error
	commitTurn      func(func() error) error
	// 仅合法人工恢复桥使用：新建原生会话，不继承旧输入或原生上下文。
	freshNativeSession bool
	// 恢复桥读取的原来源元数据，只用于同事务条件准入，不包含原生正文。
	freshNativeSource *chatmodel.Session
	// Remote tasks return native goal get/clear output through their task result.
	// Local composer messages use the separate native goal control endpoint.
	allowGoalControl bool
	Message          string                        `json:"message"`
	Model            string                        `json:"model"`
	Effort           string                        `json:"reasoning_effort"`
	Backend          chatmodel.Backend             `json:"backend"`
	PermissionMode   string                        `json:"permission_mode"`
	ConfigOptions    chatmodel.AgentConfigSettings `json:"config_options,omitempty"`
	// Only explicit composer selections add project Kanban context. Message text
	// (including #numbers) is never used to infer a selection.
	KanbanThreadIDs []string `json:"kanban_item_ids,omitempty"`
	// 兼容旧版客户端；这些字段不决定 Code Mode 的接入或授权。
	MCPServers []string `json:"mcp_servers,omitempty"`
	// While a turn is running: "queue" waits for it to end, "steer" joins it.
	Delivery        string `json:"delivery"`
	ClientMessageID string `json:"client_message_id"`
	files           []uploadedAttachment
	voice           *uploadedVoice
	voiceReceipt    *voiceSubmissionKey
	// Wiki fixes the assistant command and passes the user's question as its body.
	wikiQuestion bool
	// Only the Wiki host route can supply an authorized DSH snapshot scope.
	dshWiki *dshWikiQuestionScope
	// Only the ordinary chat composer opts in. Generated prompts, including
	// delegation instructions and quoted context, are not project references.
	kanbanReferences bool
	// Only trusted server-side automation can grant additional writable roots.
	writableDirectories []string
}

func readMessageInput(w http.ResponseWriter, r *http.Request) (messageInput, bool) {
	var input messageInput
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;") {
		ok := decodeJSON(w, r, &input)
		if ok {
			if err := validateMCPSelection(input.MCPServers); err != nil {
				apiError(w, 400, err.Error())
				ok = false
			}
		}
		return input, ok
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes+chatmodel.MaxVoiceBytes+chatmodel.MaxMessageBytes+65536)
	reader, err := r.MultipartReader()
	if err != nil {
		apiError(w, 400, "Invalid attachment upload")
		return input, false
	}
	fields := map[string]*string{"message": &input.Message, "model": &input.Model, "reasoning_effort": &input.Effort, "permission_mode": &input.PermissionMode, "delivery": &input.Delivery, "client_message_id": &input.ClientMessageID}
	var backend string
	var selectedMCP string
	var selectedKanban string
	var selectedConfig string
	fields["config_options"] = &selectedConfig
	var voiceDurationRaw string
	var voiceWaveformRaw string
	fields["backend"] = &backend
	fields["mcp_servers"] = &selectedMCP
	fields["kanban_item_ids"] = &selectedKanban
	fields["voice_duration_ms"] = &voiceDurationRaw
	fields["voice_waveform"] = &voiceWaveformRaw
	seen := map[string]bool{}
	total := 0
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			apiError(w, 400, "Invalid attachment upload")
			return input, false
		}
		if part.FormName() == "files" && part.FileName() != "" {
			if len(input.files) >= maxAttachments {
				apiError(w, 400, "Attach at most 6 files, up to 16 MB total")
				return input, false
			}
			file, err := readAttachment(part)
			if err != nil {
				apiError(w, 400, err.Error())
				return input, false
			}
			total += file.Size
			if total > maxUploadBytes {
				apiError(w, 400, "Attach at most 6 files, up to 16 MB total")
				return input, false
			}
			input.files = append(input.files, file)
		} else if part.FormName() == "voice" {
			if input.voice != nil {
				apiError(w, 400, "Attach at most one voice recording")
				return input, false
			}
			voice, err := readVoiceUpload(part)
			if err != nil {
				apiError(w, 400, err.Error())
				return input, false
			}
			input.voice = voice
		} else {
			field, ok := fields[part.FormName()]
			if !ok || seen[part.FormName()] {
				apiError(w, 400, "Invalid attachment upload")
				return input, false
			}
			seen[part.FormName()] = true
			data, err := io.ReadAll(io.LimitReader(part, chatmodel.MaxMessageBytes+1))
			if err != nil || len(data) > chatmodel.MaxMessageBytes {
				apiError(w, 400, "Invalid attachment upload")
				return input, false
			}
			*field = string(data)
		}
		if err := part.Close(); err != nil {
			apiError(w, 400, "Invalid attachment upload")
			return input, false
		}
	}
	if input.voice != nil && voiceWaveformRaw != "" {
		var peaks []int
		if json.Unmarshal([]byte(voiceWaveformRaw), &peaks) == nil {
			input.voice.Waveform = peaks
		}
	}
	input.Backend = chatmodel.Backend(backend)
	if selectedConfig != "" && json.Unmarshal([]byte(selectedConfig), &input.ConfigOptions) != nil {
		apiError(w, 400, "Invalid Agent configuration")
		return input, false
	}
	if selectedKanban != "" && json.Unmarshal([]byte(selectedKanban), &input.KanbanThreadIDs) != nil {
		apiError(w, 400, "Invalid Kanban selection")
		return input, false
	}
	if selectedMCP != "" && json.Unmarshal([]byte(selectedMCP), &input.MCPServers) != nil {
		apiError(w, 400, "Invalid MCP selection")
		return input, false
	}
	if err := validateMCPSelection(input.MCPServers); err != nil {
		apiError(w, 400, err.Error())
		return input, false
	}
	return input, true
}

func validateMCPSelection(servers []string) error {
	if len(servers) > 1 || len(servers) == 1 && servers[0] != "spool_federation" {
		return fmt.Errorf("Invalid MCP selection")
	}
	return nil
}

func (a *App) permissionCatalog(ctx context.Context, chat chatmodel.Session) (chatmodel.PermissionCatalog, error) {
	directory, err := a.store.sessionDirectory(chat)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("event=permission_discovery_failed backend=%s project_id=%q chat_id=%q stage=session_directory error=%q", chat.Backend, chat.ProjectID, chat.ID, err)
		}
		return chatmodel.PermissionCatalog{}, err
	}
	return a.permissionCatalogForDirectory(ctx, chat, directory)
}

func (a *App) permissionCatalogForDirectory(ctx context.Context, chat chatmodel.Session, directory string) (catalog chatmodel.PermissionCatalog, err error) {
	defer func() {
		if err != nil && ctx.Err() == nil {
			// Native diagnostics belong in the service host's log, not in a
			// remote response that could disclose local paths or configuration.
			log.Printf("event=permission_discovery_failed backend=%s project_id=%q chat_id=%q stage=provider error=%q", chat.Backend, chat.ProjectID, chat.ID, err)
		}
	}()
	if chat.Backend == chatmodel.BackendDSH {
		catalog = chatmodel.PermissionCatalog{Backend: chat.Backend, Modes: []chatmodel.PermissionMode{}}
		host := a.store.dshRunner()
		if host == nil || !a.enabled(chat.Backend) {
			return catalog, fmt.Errorf("DeepSeek Harness is unavailable")
		}
		options, err := host.DSHConfigCatalog(ctx, directory)
		if err != nil {
			return catalog, err
		}
		for _, option := range options {
			if option.Category == "permission" && option.Type == "select" {
				catalog.Default, _ = option.CurrentValue.(string)
				catalog.Current = catalog.Default
				for _, choice := range option.Options {
					catalog.Modes = append(catalog.Modes, chatmodel.PermissionMode{ID: choice.Value, Available: true})
				}
			}
		}
		if chat.PermissionMode != "" {
			catalog.Current = chat.PermissionMode
		}
		return catalog, nil
	}
	provider, ok := a.runner.(interface {
		PermissionModes(context.Context, chatmodel.Backend, string) (chatmodel.PermissionCatalog, error)
	})
	if !ok {
		return chatmodel.PermissionCatalog{}, fmt.Errorf("Permission discovery is unavailable")
	}
	resources, err := a.store.permissionLibrary(chat.ProjectID)
	if err != nil {
		return catalog, err
	}
	if scoped, ok := a.runner.(interface {
		PermissionModesWithLibrary(context.Context, chatmodel.Backend, string, string, library.Runtime) (chatmodel.PermissionCatalog, error)
	}); ok {
		catalog, err = scoped.PermissionModesWithLibrary(ctx, chat.Backend, directory, chat.ProjectID, resources)
	} else if len(resources.Skills) != 0 {
		return catalog, fmt.Errorf("Library Skill discovery is unavailable")
	} else {
		catalog, err = provider.PermissionModes(ctx, chat.Backend, directory)
	}
	if err != nil {
		return chatmodel.PermissionCatalog{}, err
	}
	libraryCatalog, commands, err := a.store.LibraryCatalog(chat.ProjectID, chat.ID)
	catalog.Library = libraryCatalog
	if err != nil {
		return catalog, err
	}
	catalog.Commands = mergeLibraryCommands(catalog.Commands, commands)
	if chat.PermissionMode != "" {
		catalog.Current = chat.PermissionMode
	}
	mode, err := a.store.projectPermissionMode(chat.ProjectID, chat.Backend)
	if err != nil {
		return catalog, err
	}
	if mode != "" {
		// Keep the choice even when discovery now marks it unavailable. Clients
		// must ask the user to choose an available mode, as for saved chat modes.
		catalog.Default, catalog.Current = mode, mode
	}
	if chat.Backend == chatmodel.BackendCodex && catalog.Current == "fullAccess" {
		catalog.Policy, catalog.Sandbox = "never", "danger-full-access"
	}
	return catalog, nil
}

func permissionDiscoveryUnavailable(w http.ResponseWriter) {
	apiJSON(w, http.StatusServiceUnavailable, map[string]string{
		"error": i18n.Translate(w.Header().Get("Content-Language"), "Permission discovery is unavailable"),
		"code":  "permission_discovery_unavailable",
	})
}

func (a *App) permissionResponse(w http.ResponseWriter, r *http.Request, user, projectID, plugin string) {
	chat := chatmodel.Session{ProjectID: projectID, Backend: chatmodel.Backend(r.URL.Query().Get("backend"))}
	if !a.store.CanAccessProject(user, chat.ProjectID) || !chat.Backend.Valid() {
		apiError(w, 404, "Permission discovery is unavailable")
		return
	}
	if !requireClientBackend(w, r, chat.Backend) {
		return
	}
	if chat.Backend == chatmodel.BackendDSH && r.Method != http.MethodGet {
		apiError(w, 409, "Use Agent configuration to change DeepSeek Harness permissions")
		return
	}
	if chat.Backend == chatmodel.BackendDSH {
		if !a.enabled(chat.Backend) {
			apiError(w, 409, "agent 未启用或尚未安装")
			return
		}
		a.dshCommandsResponse(w, r, user, projectID, plugin)
		return
	}
	if id := r.URL.Query().Get("chat_id"); id != "" {
		owned, ok := a.accessibleChat(user, id)
		if !ok || owned.ProjectID != chat.ProjectID || (owned.ProjectPlugin != "" && owned.UserID != user) || (plugin != "" && (owned.UserID != user || owned.ProjectPlugin != plugin)) || !*owned.CanControl {
			apiError(w, 404, "聊天不存在")
			return
		}
		if owned.Backend == chat.Backend {
			chat.PermissionMode = owned.PermissionMode
		}
		chat.ID, chat.LocalSession = owned.ID, owned.LocalSession
	} else if !a.store.CanCreateChat(user, chat.ProjectID) {
		apiError(w, 404, "Permission discovery is unavailable")
		return
	}
	if !a.enabled(chat.Backend) {
		apiError(w, 409, "agent 未启用或尚未安装")
		return
	}
	if chat.Backend.IsACP() {
		if !clientAgentProfiles(r) {
			agentProfilesRequired(w)
			return
		}
		if r.Method != http.MethodGet || chat.Backend != chatmodel.BackendAntigravity {
			apiError(w, 409, "ACP permission modes are unavailable")
			return
		}
		catalog, libCommands, err := a.store.LibraryCatalog(chat.ProjectID, chat.ID)
		if err != nil {
			permissionDiscoveryUnavailable(w)
			return
		}
		if !a.store.CanAccessProject(user, chat.ProjectID) || chat.ID != "" && !a.store.CanControlChat(user, chat.ID) {
			apiError(w, 403, "Library access denied")
			return
		}
		nativeCommands, ready, err := a.store.acpCommands(chat.ID)
		if err != nil {
			permissionDiscoveryUnavailable(w)
			return
		}
		commands := mergeACPSlashCommands(nativeCommands, libCommands)
		varyAgentProfiles(w)
		apiJSON(w, 200, chatmodel.PermissionCatalog{Backend: chat.Backend, Modes: []chatmodel.PermissionMode{}, Library: catalog, Commands: commands, CommandSource: "native", CommandsReady: &ready})
		return
	}
	var input struct {
		Mode string `json:"mode"`
	}
	if r.Method == "POST" {
		if !decodeJSON(w, r, &input) {
			return
		}
		if input.Mode == "" || chatmodel.ValidatePermissionMode(chat.Backend, input.Mode) != nil {
			apiError(w, 400, "Invalid permission mode")
			return
		}
	}
	catalog, err := a.permissionCatalog(r.Context(), chat)
	if err != nil {
		permissionDiscoveryUnavailable(w)
		return
	}
	if r.Method == "POST" {
		if err := catalog.Validate(input.Mode); err != nil {
			apiError(w, 400, err.Error())
			return
		}
		if err := a.store.saveProjectPermissionMode(chat.ProjectID, chat.Backend, input.Mode); err != nil {
			apiError(w, 500, "Could not save preferences")
			return
		}
		catalog.Default, catalog.Current = input.Mode, input.Mode
		if chat.Backend == chatmodel.BackendCodex {
			catalog.Policy, catalog.Sandbox = "on-request", "workspace-write"
			if input.Mode == "fullAccess" {
				catalog.Policy, catalog.Sandbox = "never", "danger-full-access"
			}
		}
	}
	apiJSON(w, 200, catalog)
}

// 仅内部调用可指定特定 pending approval 的有界解码预算。
type approvalBodyLimitKey struct{}

type pendingApproval struct {
	bodyLimit     int64
	acpGeneration string
	source        authIdentity
	chatID        string
	turnID        string
	actor         string
	ctx           context.Context
	grant         agentMCPGrant
	request       chatmodel.ApprovalRequest
	decision      chan chatmodel.ApprovalResponse
	finished      chan struct{}
	validate      func(chatmodel.ApprovalResponse) error
	decided       bool
	review        *delegationReviewBinding
	reviewChecked time.Time
}

// projectApprovalLocked changes only the outgoing copy of a turn. Provider
// approvals without an actor keep the existing shared-chat behavior.
func (a *App) projectApprovalLocked(chatID, viewer string, turn chatmodel.Turn) chatmodel.Turn {
	if turn.PendingApproval == nil {
		return turn
	}
	pending := a.approvals[turn.PendingApproval.ID]
	if pending == nil || pending.chatID != chatID || pending.turnID != turn.ID {
		turn.PendingApproval = nil
		return turn
	}
	if pending.decided || (pending.ctx != nil && pending.ctx.Err() != nil) {
		turn.PendingApproval = nil
	} else if pending.actor != "" && pending.actor != viewer {
		turn.PendingApproval = nil
		turn.ApprovalWaiting = true
	}
	return turn
}

func (a *App) requestApproval(ctx context.Context, chatID, turnID string, request chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
	return a.requestScopedApproval(ctx, chatID, turnID, "", request)
}

func (a *App) requestScopedApproval(ctx context.Context, chatID, turnID, actor string, request chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
	return a.requestValidatedScopedApproval(ctx, chatID, turnID, actor, request, nil)
}

// validate checks the normalized response before the approval is consumed. It
// must not block or acquire liveMu: a rejected response leaves the form open.
func (a *App) requestValidatedScopedApproval(ctx context.Context, chatID, turnID, actor string, request chatmodel.ApprovalRequest, validate func(chatmodel.ApprovalResponse) error) (chatmodel.ApprovalResponse, error) {
	request.ID = chatmodel.NewID()
	return a.awaitScopedApproval(ctx, chatID, turnID, actor, request, validate)
}

// request.ID 只由宿主生成；允许准入事务关联同一条真实审批审计。
func (a *App) awaitScopedApproval(ctx context.Context, chatID, turnID, actor string, request chatmodel.ApprovalRequest, validate func(chatmodel.ApprovalResponse) error) (chatmodel.ApprovalResponse, error) {
	if err := a.checkWorkMandateApprovalSource(ctx, chatID, turnID); err != nil {
		return chatmodel.ApprovalResponse{}, err
	}
	grant, _ := ctx.Value(codeModeApprovalGrantKey{}).(agentMCPGrant)
	bodyLimit, _ := ctx.Value(approvalBodyLimitKey{}).(int64)
	review := a.prepareParentReview(ctx, chatID, turnID, actor, &request)
	pending := &pendingApproval{bodyLimit: bodyLimit, chatID: chatID, turnID: turnID, actor: actor, ctx: ctx, grant: grant, request: request, decision: make(chan chatmodel.ApprovalResponse, 1), finished: make(chan struct{}), validate: validate, review: review, reviewChecked: time.Now()}
	for {
		releaseInput, err := a.reserveNativeAttentionInput(ctx, chatID, turnID, request)
		if err != nil {
			return chatmodel.ApprovalResponse{}, err
		}
		a.liveMu.Lock()
		current, exists := a.live[chatID]
		if !exists || current.ID != turnID || current.Status != chatmodel.StatusRunning || ctx.Err() != nil {
			a.liveMu.Unlock()
			releaseInput()
			return chatmodel.ApprovalResponse{}, context.Canceled
		}
		if current.PendingApproval == nil {
			a.approvals[request.ID] = pending
			current.PendingApproval = &request
			a.live[chatID] = current
			a.liveMu.Unlock()
			releaseInput()
			break
		}
		previous := a.approvals[current.PendingApproval.ID]
		a.liveMu.Unlock()
		releaseInput()
		if previous == nil {
			return chatmodel.ApprovalResponse{Decision: "deny"}, nil
		}
		select {
		case <-previous.finished:
		case <-ctx.Done():
			return chatmodel.ApprovalResponse{}, ctx.Err()
		case <-a.shutdown:
			return chatmodel.ApprovalResponse{}, context.Canceled
		}
	}
	if request.ReviewState != "parent" {
		a.enqueuePush(pushJob{chatID: chatID, turnID: turnID, approvalID: request.ID, approvalActor: actor, kind: "approval"})
	}
	defer func() {
		a.liveMu.Lock()
		delete(a.approvals, request.ID)
		turn := a.live[chatID]
		if turn.PendingApproval != nil && turn.PendingApproval.ID == request.ID {
			turn.PendingApproval = nil
			a.live[chatID] = turn
		}
		close(pending.finished)
		a.liveMu.Unlock()
	}()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case response := <-pending.decision:
			if err := a.checkWorkMandateApprovalSource(ctx, chatID, turnID); err != nil {
				return chatmodel.ApprovalResponse{}, err
			}
			return response, nil
		case <-ctx.Done():
			return chatmodel.ApprovalResponse{}, ctx.Err()
		case <-a.shutdown:
			return chatmodel.ApprovalResponse{}, context.Canceled
		case <-ticker.C:
			a.refreshLocalParentReview(pending)
		}
	}
}

type approvalInput struct {
	ID       string         `json:"id"`
	TurnID   string         `json:"turn_id"`
	Allow    bool           `json:"allow"`
	Content  map[string]any `json:"content"`
	Decision string         `json:"decision"`
	Feedback string         `json:"feedback"`
}

func (a *App) approvalResponse(w http.ResponseWriter, r *http.Request, chat chatmodel.Session, user string) {
	// 默认上限不变；只匹配仍活跃且属于本发起人的内部私密审批。
	limit := int64(chatmodel.MaxMessageBytes + 16384)
	a.liveMu.Lock()
	if turn, ok := a.live[chat.ID]; ok && turn.PendingApproval != nil && turn.Status == chatmodel.StatusRunning {
		pending := a.approvals[turn.PendingApproval.ID]
		if pending != nil && pending.chatID == chat.ID && pending.turnID == turn.ID && !pending.decided && pending.actor == user && pending.ctx != nil && pending.ctx.Err() == nil && pending.bodyLimit > limit {
			limit = pending.bodyLimit
		}
	}
	a.liveMu.Unlock()
	var input approvalInput
	if !decodeJSONLimit(w, r, &input, limit) {
		return
	}
	status, err := a.resolveChatApproval(chat, user, input)
	if err != nil {
		apiError(w, status, err.Error())
		return
	}
	apiJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) resolveChatApproval(chat chatmodel.Session, user string, input approvalInput) (int, error) {
	if !a.store.CanControlChat(user, chat.ID) {
		return 403, fmt.Errorf("Remote task is read-only")
	}
	a.liveMu.Lock()
	pending, ok := a.approvals[input.ID]
	if ok && pending.chatID == chat.ID && pending.acpGeneration != "" {
		status, err := a.resolveACPBackgroundLocked(chat, user, input, pending)
		a.liveMu.Unlock()
		return status, err
	}
	if ok && pending.ctx != nil && hasWorkMandateApprovalSource(pending.ctx) {
		// A remote child's source may need a signed check. Never hold the live
		// lock across that exchange; recheck the exact pending object afterward.
		a.liveMu.Unlock()
		if err := a.checkWorkMandateApprovalSource(pending.ctx, chat.ID, input.TurnID); err != nil {
			return 409, fmt.Errorf("This approval source is no longer authorized")
		}
		a.liveMu.Lock()
		if a.approvals[input.ID] != pending {
			a.liveMu.Unlock()
			return 409, fmt.Errorf("This approval request is no longer pending")
		}
	}
	current, running := a.live[chat.ID]
	if !ok || pending.chatID != chat.ID || pending.turnID != input.TurnID || pending.decided || (pending.ctx != nil && pending.ctx.Err() != nil) || chat.Status != chatmodel.StatusRunning || !running || current.ID != input.TurnID || current.Status != chatmodel.StatusRunning {
		a.liveMu.Unlock()
		return 409, fmt.Errorf("This approval request is no longer pending")
	}
	if pending.actor != "" && pending.actor != user {
		a.liveMu.Unlock()
		return 403, fmt.Errorf("Only the actor who started this turn can answer this request")
	}
	if input.Decision == "human" && pending.request.ReviewState == "parent" {
		a.humanReviewLocked(pending, "The user took over this review")
		a.liveMu.Unlock()
		return 200, nil
	}
	response, err := pending.request.NormalizeResponse(chatmodel.ApprovalResponse{Allow: input.Allow, Decision: input.Decision, Content: input.Content, Feedback: input.Feedback})
	if err == nil && response.Allow && pending.grant.token != "" {
		grant, grantErr := a.agentMCP.currentGrant(pending.grant)
		if grantErr != nil || grant.plan || grant.writeEpoch != pending.grant.writeEpoch {
			a.liveMu.Unlock()
			return 409, fmt.Errorf("Code Mode is not authorized for this operation in the current turn")
		}
	}
	if err == nil && pending.validate != nil {
		err = pending.validate(response)
	}
	if err != nil {
		a.liveMu.Unlock()
		return 400, err
	}
	kind, summary := pending.request.ResponseAudit(response)
	if pending.actor != "" {
		// The audit trail is shared. Never copy a scoped form's private preview
		// into it, even after the originating actor has responded.
		summary = chatmodel.ApprovalRequest{Title: pending.request.Title}.AuditSummary()
	}
	action, err := a.store.recordTurnAction(chat.ID, input.TurnID, user, kind, input.ID, summary)
	if err != nil {
		a.liveMu.Unlock()
		return 500, fmt.Errorf("Could not record this operation")
	}
	turn := a.live[chat.ID]
	turn.Actions = append(append([]chatmodel.TurnAction(nil), turn.Actions...), action)
	a.live[chat.ID] = turn
	pending.decided = true
	pending.decision <- response
	a.liveMu.Unlock()
	return 200, nil
}
