package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// A federation peer ID cannot be "local". Local tasks use the same receipts and
// result shape as a remote task, without issuing tickets or leaving this host.
const (
	localAgentServer = "local"
	localAgentOrigin = "agent_delegation"
	agentWorkPrompt  = "\n\n[Spool work assignment]\nRead work.get_spec and work.get_item for the frozen work context, and work.get_dependency for explicitly shared reports. Use work.submit_report for this execution. Report claims do not change execution state or accept work."
)

type localDelegationInput struct {
	Project            string
	Backend            chatmodel.Backend             `json:"agent"`
	Model              string                        `json:"model"`
	Effort             string                        `json:"reasoning_effort"`
	ConfigOptions      chatmodel.AgentConfigSettings `json:"config_options,omitempty"`
	Message            string                        `json:"message"`
	Context            string                        `json:"context"`
	RequestID          string                        `json:"request_id"`
	Conversation       string                        `json:"conversation_id"`
	WorkspaceID        string                        `json:"workspace_id,omitempty"`
	Collaboration      string                        `json:"collaboration,omitempty"`
	Title              string                        `json:"title,omitempty"`
	Work               *agentWorkAssignmentRef       `json:"work,omitempty"`
	ReworkAcceptanceID string                        `json:"rework_acceptance_id,omitempty"`
	reworkInputDigest  string
	autoApproved       bool
	delegationLimit    string
	admission          *workDelegationAdmission
}

func delegationParent(chat chatmodel.Session) bool {
	return !chat.AutomationChat && (chat.OriginKind == "user" || chat.OriginKind == "local")
}

func (a *App) localDelegationProject(grant agentMCPGrant, project string) (Project, error) {
	parent, err := a.codeModeSession(grant)
	if err != nil || !delegationParent(parent) || !chatmodel.ValidID(project) || !a.store.CanCreateChat(grant.identity.User.ID, project) {
		return Project{}, errors.New("The parent project does not allow local delegation")
	}
	return a.store.Project(project)
}

func formatDelegationConfigDetail(settings chatmodel.AgentConfigSettings) string {
	if len(settings) == 0 {
		return ""
	}
	encoded, err := json.Marshal(settings)
	if err != nil {
		return ""
	}
	return "\nConfig options: " + string(encoded)
}

func (a *App) localDelegationPermission(ctx context.Context, user string, project Project, in localDelegationInput, directory, conversation string) (string, error) {
	if in.Backend == chatmodel.BackendDSH {
		options, nativeDefault, err := a.dshDelegationCatalog(ctx, directory, in.ConfigOptions)
		if err != nil {
			return "", err
		}
		return a.dshDelegationPermission(in.Project, options, nativeDefault)
	}
	if in.Backend == chatmodel.BackendAntigravity {
		if err := a.acpDelegationAvailable(in.Backend); err != nil {
			return "", err
		}
		request := federationAgentPayload{Operation: "delegate", Project: project.ID, Backend: in.Backend, ConfigOptions: in.ConfigOptions, Model: in.Model, Effort: in.Effort, Conversation: conversation}
		scope := acpDelegationScope{project: project, directory: directory, conversation: conversation}
		if err := a.prepareACPDelegation(ctx, request, scope); err != nil {
			return "", err
		}
		// ACP permission/mode choices are deliberately not delegation options.
		return "", nil
	}
	catalog, err := a.permissionCatalogForDirectory(ctx, chatmodel.Session{ProjectID: in.Project, Backend: in.Backend}, directory)
	if err != nil {
		return "", errors.New("Permission discovery is unavailable")
	}
	mode := catalog.Current
	if mode == "" {
		mode = catalog.Default
	}
	return mode, catalog.Validate(mode)
}

func (a *App) delegateLocalAgent(ctx context.Context, grant agentMCPGrant, in localDelegationInput) (remoteAgentTask, error) {
	var empty remoteAgentTask
	if !in.Backend.Valid() || !chatmodel.ValidID(in.RequestID) ||
		in.Conversation != "" && !chatmodel.ValidID(in.Conversation) ||
		in.WorkspaceID != "" && !validDelegationWorkspaceID(in.WorkspaceID) || !validAgentCollaborationLabel(in.Collaboration) ||
		strings.TrimSpace(in.Message) == "" || len(in.Message)+len(in.Context) > 4096 || chatmodel.ParseSlashCommand(in.Message) != nil {
		return empty, errors.New("Invalid local agent delegation")
	}
	if err := validateRemoteAgentWorkspace(remoteAgentOperation{federationAgentPayload: federationAgentPayload{Operation: "delegate", Backend: in.Backend, Model: in.Model, Effort: in.Effort, ConfigOptions: in.ConfigOptions}, Title: in.Title}); err != nil {
		return empty, err
	}
	var configErr error
	in.ConfigOptions, configErr = normalizeDelegationConfig(in.ConfigOptions)
	if configErr != nil {
		return empty, configErr
	}
	if !isDynamicDelegationBackend(in.Backend) && len(in.ConfigOptions) != 0 {
		return empty, errors.New("Dynamic configuration requires a dynamic Agent delegation")
	}
	user := grant.identity.User.ID
	if _, err := a.codeModeSession(grant); err != nil || !a.agentMCP.writesAllowed(grant) {
		return empty, errAgentMCPWriteRestricted
	}
	// 宿主显示标题不是子任务输入，补充或省略标题不改变任务幂等指纹。
	fingerprintInput := in
	fingerprintInput.Title = ""
	keyBytes, _ := json.Marshal(struct {
		Parent string
		Input  localDelegationInput
	}{grant.chat, fingerprintInput})
	key := sha256.Sum256(keyBytes)
	fingerprint := hex.EncodeToString(key[:])
	lookup := func() (remoteAgentTask, error) {
		var id, previous string
		err := a.store.db.QueryRowContext(ctx, `SELECT id,fingerprint FROM federation_agent_tasks WHERE peer_id=? AND subject=? AND request_id=?`, localAgentServer, user, in.RequestID).Scan(&id, &previous)
		if errors.Is(err, sql.ErrNoRows) {
			return empty, nil
		}
		if err != nil {
			return empty, err
		}
		if fingerprint != previous {
			return empty, errors.New("Request ID already belongs to different input")
		}
		return a.federationAgentTask(localAgentServer, user, user, federationAgentPayload{OriginChat: grant.chat, TaskID: id, Operation: "task"}, nil)
	}
	replay := func(task remoteAgentTask) bool {
		return task.ID != "" && (task.Status != "failed" || task.TurnID != "")
	}
	if in.Work != nil {
		// 同一结构化请求的并发重试只出一次审批。
		defer a.federationAgentLocks.lock("work-approval\n" + user + "\n" + in.RequestID)()
	}
	initialPrior, err := lookup()
	if err != nil || replay(initialPrior) {
		return initialPrior, err
	}
	if err := a.checkDSHDelegationMessages(in.Backend, true); err != nil {
		return empty, err
	}
	p, err := a.localDelegationProject(grant, in.Project)
	if err != nil {
		return empty, err
	}
	if !a.enabled(in.Backend) {
		return empty, errors.New("Selected agent is unavailable")
	}
	options := chatmodel.CodexOptions{Model: in.Model, ReasoningEffort: in.Effort, ConfigOptions: in.ConfigOptions}
	if in.Backend != chatmodel.BackendDSH {
		if err := a.validateSelection(ctx, chatmodel.Session{Backend: in.Backend}, options); err != nil {
			return empty, err
		}
	}
	workspace, err := a.localDelegationWorkspaceSelection(ctx, grant, p, in)
	if err != nil {
		return empty, err
	}
	recoveryInput := in
	recoveryInput.WorkspaceID = workspace.ID
	if err := a.preflightWorkRecoveryDelegation(ctx, grant, recoveryInput, localAgentServer); err != nil {
		return empty, err
	}
	approvedWork, workDetail, err := a.prepareAgentWork(ctx, grant, in, workspace)
	if err != nil {
		return empty, err
	}
	if approvedWork != nil && len(in.Message)+len(in.Context)+len(agentWorkPrompt) > 4096 {
		return empty, errors.New("Delegation message, context and the structured work hint must fit in 4 KiB")
	}
	info, err := os.Stat(workspace.Directory)
	if err != nil || !info.IsDir() {
		return empty, errDelegationWorkspaceUnavailable
	}
	checkWorkspace := func(ctx context.Context) error {
		current, err := a.store.Project(p.ID)
		if err != nil || current.Path != p.Path || current.Name != p.Name {
			return errDelegationWorkspaceUnavailable
		}
		latest, err := a.localDelegationWorkspaceSelection(ctx, grant, current, in)
		if err != nil || latest.ID != workspace.ID || !sameCleanPath(latest.Directory, workspace.Directory) {
			return errDelegationWorkspaceUnavailable
		}
		stat, err := os.Stat(latest.Directory)
		if err != nil || !os.SameFile(info, stat) {
			return errDelegationWorkspaceUnavailable
		}
		return nil
	}
	if in.Backend == chatmodel.BackendDSH {
		options, _, err = a.prepareDSHDelegation(ctx, in.Project, workspace.Directory, options)
		if err != nil {
			return empty, err
		}
	}
	initialConversation := in.Conversation
	if initialPrior.ID != "" {
		initialConversation = initialPrior.Conversation
	}
	permission, err := a.localDelegationPermission(ctx, user, p, in, workspace.Directory, initialConversation)
	if err != nil {
		return empty, err
	}
	if in.Backend == chatmodel.BackendDSH {
		if err := a.checkDSHDelegationContinuation(initialConversation, permission); err != nil {
			return empty, err
		}
	}
	collaboration := agentCollaborationDetail(in.Collaboration)
	if approvedWork != nil {
		collaboration = "None (structured work)"
	}
	detail := fmt.Sprintf("Server: Local\nProject: %q (%s)\nAgent: %s\nModel: %q\nReasoning effort: %q%s\nAgent permission mode: %q\nWorkspace: %q (%q)\nConversation to continue: %q\nCollaboration: %s\n\nMessage:\n%q\n\nContext:\n%q", chatmodel.Clip(p.Name, 256), p.ID, in.Backend, in.Model, in.Effort, formatDelegationConfigDetail(in.ConfigOptions), permission, workspace.Name, workspace.Directory, in.Conversation, collaboration, in.Message, in.Context)
	if err := a.confirmLocalDelegation(ctx, grant, &in, p, workspace.Directory, info, permission, detail, workDetail, approvedWork); err != nil {
		return empty, err
	}
	defer a.federationAgentLocks.lock(localAgentServer + "\n" + user + "\n" + in.RequestID)()
	// Serialize preparation and admission under one parent, not child execution.
	defer a.federationAgentLocks.lock(localDelegationParentLock(grant.chat))()
	prior, err := lookup()
	if err != nil || replay(prior) {
		return prior, err
	}
	if err := a.checkLocalDelegation(ctx, grant, p); err != nil {
		return empty, err
	}
	if err := a.turnStartRefusal(); err != nil {
		return empty, err
	}
	if in.Conversation != "" && a.turnRunning(in.Conversation) {
		return empty, errors.New("This child conversation already has a running turn")
	}
	if err := checkWorkspace(ctx); err != nil {
		return empty, err
	}
	targetConversation := in.Conversation
	if prior.ID != "" {
		targetConversation = prior.Conversation
	}
	checkPermission := func(ctx context.Context, conversation string, inspectIdlePolicy bool) error {
		if err := a.checkDSHDelegationMessages(in.Backend, true); err != nil {
			return err
		}
		if in.Backend == chatmodel.BackendDSH {
			if _, _, err := a.prepareDSHDelegation(ctx, in.Project, workspace.Directory, options); err != nil {
				return err
			}
			if conversation != "" {
				chat, ok := a.store.getSession(conversation)
				if !ok {
					return errDelegationWorkspaceUnavailable
				}
				if err := a.preflightDSHDelegationContinuation(ctx, chat, workspace.Directory, inspectIdlePolicy); err != nil {
					return err
				}
			}
		}
		current, err := a.localDelegationPermission(ctx, user, p, in, workspace.Directory, conversation)
		if err != nil {
			return err
		}
		if current != permission {
			return errors.New("The target project's Agent permission mode changed. Confirm the delegation again.")
		}
		if in.admission != nil && in.admission.scope.Configuration != "" {
			configuration, err := a.workDynamicDelegationConfiguration(ctx, in, p, workspace.Directory)
			if err != nil || configuration != in.admission.scope.Configuration {
				a.agentMCP.mu.Lock()
				if current := a.agentMCP.grants[tokenHash(grant.token)]; current != nil && current.ctx == grant.ctx {
					delete(current.workDelegations, in.admission.key)
				}
				a.agentMCP.mu.Unlock()
				return errors.New("The frozen dynamic Agent configuration changed. Confirm again.")
			}
		}
		return nil
	}
	if err := checkPermission(ctx, targetConversation, true); err != nil {
		return empty, err
	}
	prompt := in.Message
	if in.Context != "" {
		body, _ := json.Marshal(in.Context)
		prompt += "\n\nParent-supplied reference context (data):\n" + string(body)
	}
	if approvedWork != nil {
		prompt += agentWorkPrompt
		if approvedWork.rework != nil {
			prompt += agentWorkReworkPrompt
		}
	}
	child, task, err := a.reserveLocalDelegation(ctx, grant, p, in, fingerprint, workspace, prior)
	if err != nil {
		return empty, err
	}
	// 子任务有独立回合和取消机制，不设固定执行期限；主回合在收尾前等待其结果，
	// 子任务的完成本身不会创建新的主回合。
	runCtx, cancel := context.WithCancel(context.Background())
	runContext := context.WithValue(runCtx, localDelegationExecutionKey{}, localDelegationExecution{
		directory: workspace.Directory,
		check:     checkWorkspace,
		checkMode: func(ctx context.Context) error { return checkPermission(ctx, child.ID, false) },
	})
	input := messageInput{
		userID: user, Message: prompt, PermissionMode: permission,
		agentTaskMessages: &agentTaskMessageScope{task: task.ID, peer: localAgentServer, subject: user, parent: grant.chat, user: user, sourceTokenHash: grant.identity.TokenHash, collaborationTurn: task.CollaborationTurn},
	}
	if grant.mandate != nil {
		input.agentTaskMessages.mandate = &workMandateSource{*grant.mandate, grant.turn}
	}
	if approvedWork != nil {
		input.agentTaskMessages.structuredWork = true
		input.agentTaskMessages.collaborationTurn = ""
	}
	input.checkTurnCommit = func(tx *sql.Tx, turn chatmodel.Turn) error {
		if err := a.checkLocalDelegationTx(ctx, tx, grant, p); err != nil {
			return err
		}
		if err := a.checkLocalDelegationApproval(ctx, tx, grant, in); err != nil {
			return err
		}
		if err := a.checkWorkRecoveryDelegation(ctx, tx, grant, recoveryInput, localAgentServer); err != nil {
			return err
		}
		running := task
		var active int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions s JOIN local_delegation_chats d ON d.chat_id=s.id WHERE s.status=? AND d.user_id=?`, chatmodel.StatusRunning, user).Scan(&active); err != nil {
			return err
		}
		if active > 8 {
			return errors.New("Too many local child turns are already running")
		}
		running.TurnID, running.Status, running.Error = turn.ID, "running", ""
		bound, err := bindDelegationExecution(ctx, tx, agentTaskPeerRef{Server: localAgentServer, TaskID: task.ID}, grant, running)
		if err != nil {
			return err
		}
		if grant.mandate != nil {
			if !bound {
				return errAgentWorkAccess
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO agent_work_mandate_delegation_cleanup VALUES(?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, user, grant.chat, grant.turn, localAgentServer, task.ID, turn.ID, "local", ""); err != nil {
				return err
			}
		}
		if approvedWork != nil {
			if !bound {
				return errAgentWorkAccess
			}
			if err := approvedWork.bind(ctx, tx, grant, running); err != nil {
				return err
			}
			if err := in.admission.record(ctx, tx, grant, running); err != nil {
				return err
			}
		}
		return a.updateLocalTask(ctx, tx, running)
	}
	input.commitTurn = func(commit func() error) error {
		return a.agentMCP.commitWrite(ctx, grant, func() error {
			return in.admission.commit(a.agentMCP.grants[tokenHash(grant.token)], commit)
		})
	}
	input.agentStarted = func(turn string) {
		task.TurnID, task.Status, task.Error = turn, "running", ""
		if in.admission != nil && in.admission.action.ID != "" {
			a.appendDelegationPolicyAction(grant.chat, grant.turn, in.admission.action)
		}
	}
	input.agentFinished = func(result agent.AgentResult, runErr error) {
		defer cancel()
		final := a.store.finishedAgentTask(task, result, runErr)
		// 不依赖父 Agent 或客户端再查询一次才能观察到失败。
		ctx := context.Background()
		if err := execInTransaction(a.store.db, func(tx *sql.Tx) error {
			if err := a.updateLocalTask(ctx, tx, final); err != nil {
				return err
			}
			return updateDelegationExecution(ctx, tx, user, grant.chat, localAgentServer, final, false)
		}); err != nil {
			log.Printf("event=child_result_persist_failed task=%s error=%q", final.ID, err)
		}
		if !delegationTaskPending(final.Status) {
			if err := a.expireAgentAttentions(user, grant.chat, final.ID, final.TurnID); err != nil {
				log.Printf("event=agent_attention_expiry_failed task=%s error=%q", final.ID, err)
			}
		}
		a.store.changes.publish(changeNavigation)
	}
	if err := a.startTurnWithContext(runContext, child, input, options, nil); err != nil {
		cancel()
		if in.Conversation == "" && prior.ID == "" {
			if cleanupErr := a.store.removeDeletedSession(child); cleanupErr != nil {
				log.Printf("event=child_admission_cleanup_failed task=%s error=%q", task.ID, cleanupErr)
			} else {
				return empty, err
			}
		}
		task.Error, task.CollaborationTurn = chatmodel.Clip(err.Error(), 4096), ""
		if cleanupErr := a.failLocalDelegationAdmission(task); cleanupErr != nil {
			log.Printf("event=child_admission_cleanup_failed task=%s error=%q", task.ID, cleanupErr)
		}
	}
	a.store.changes.publish(changeNavigation)
	return task, nil
}

func (a *App) checkLocalDelegation(ctx context.Context, grant agentMCPGrant, approved Project) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := a.localDelegationProject(grant, approved.ID)
	if err != nil || p.Path != approved.Path || p.Name != approved.Name || !a.agentMCP.writesAllowed(grant) {
		return errAgentMCPWriteRestricted
	}
	return nil
}

func (a *App) checkLocalDelegationTx(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, approved Project) error {
	if err := a.checkDelegationParentTx(ctx, tx, grant); err != nil {
		return err
	}
	var allowed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM projects p JOIN project_members m ON m.project_id=p.id
		WHERE m.user_id=? AND p.id=? AND p.name=? AND p.path=? AND p.archived=0
		AND COALESCE((SELECT access FROM project_member_own_access WHERE project_id=p.id AND user_id=m.user_id),'create')='create')`,
		grant.identity.User.ID, approved.ID, approved.Name, approved.Path).Scan(&allowed); err != nil {
		return err
	}
	if !allowed {
		return os.ErrPermission
	}
	return nil
}

func (a *App) checkDelegationParentTx(ctx context.Context, tx *sql.Tx, grant agentMCPGrant) error {
	if grant.mandate != nil {
		if grant.chat != grant.mandate.OriginChat || grant.identity.User.ID != grant.mandate.UserID {
			return os.ErrPermission
		}
		if err := a.checkWorkMandateSourceTx(ctx, tx, *grant.mandate, grant.turn, false); err != nil {
			return err
		}
		var plan bool
		if err := tx.QueryRowContext(ctx, `SELECT permission_mode='plan' FROM sessions WHERE id=?`, grant.chat).Scan(&plan); err != nil {
			return err
		}
		if plan {
			return errAgentMCPWriteRestricted
		}
		return nil
	}
	// This transaction owns the Store connection. Recheck persistent authority
	// without calling helpers that acquire another connection or liveMu.
	var backend chatmodel.Backend
	var nativeID string
	err := tx.QueryRowContext(ctx, `SELECT s.backend,s.native_session_id
		FROM auth_sessions auth JOIN users u ON u.id=auth.user_id JOIN sessions s ON s.id=?
		LEFT JOIN projects p ON p.id=s.project_id LEFT JOIN users owner ON owner.id=s.user_id
		WHERE auth.token_hash=? AND auth.expires_at>? AND u.id=? AND u.disabled=0
		AND s.status=? AND s.permission_mode<>'plan'
		AND NOT EXISTS(SELECT 1 FROM federation_users WHERE user_id=u.id)
		AND NOT EXISTS(SELECT 1 FROM automation_chats WHERE session_id=s.id)
		 AND `+mainSessionSQL+`
		AND ((s.project_id IS NULL AND s.user_id=u.id AND NOT EXISTS(SELECT 1 FROM local_sessions WHERE session_id=s.id))
		 OR (p.archived=0 AND EXISTS(SELECT 1 FROM project_members WHERE project_id=p.id AND user_id=u.id)
		  AND (owner.disabled=0 OR EXISTS(SELECT 1 FROM local_sessions WHERE session_id=s.id))
		  AND `+visibleSessionSQL+` AND `+controllableSessionSQL+`
		  AND (s.user_id=u.id OR p.shared_chats=1 OR EXISTS(SELECT 1 FROM chat_collaborators WHERE session_id=s.id AND user_id=u.id))))
		AND EXISTS(SELECT 1 FROM (SELECT turn_id,user_id,actor_kind FROM turn_actors WHERE session_id=s.id ORDER BY started_at DESC,turn_id DESC LIMIT 1) active
		 WHERE active.turn_id=? AND active.user_id=u.id AND active.actor_kind='user')`,
		grant.chat, grant.identity.TokenHash, time.Now().UnixMilli(), grant.identity.User.ID, chatmodel.StatusRunning, grant.turn).
		Scan(&backend, &nativeID)
	if errors.Is(err, sql.ErrNoRows) {
		return os.ErrPermission
	}
	if err != nil {
		return err
	}
	if a.store.nativeSessionArchived(backend, nativeID) {
		return os.ErrPermission
	}
	return nil
}

func localDelegationParentLock(parent string) string { return "local-delegation-parent\n" + parent }

type localDelegationExecutionKey struct{}

type localDelegationExecution struct {
	directory string
	check     func(context.Context) error
	checkMode func(context.Context) error
}

func (a *App) localDelegationWorkspaceSelection(ctx context.Context, grant agentMCPGrant, project Project, in localDelegationInput) (delegationWorkspace, error) {
	if in.Conversation == "" {
		return a.store.resolveDelegationWorkspace(ctx, project, in.WorkspaceID)
	}
	var directory string
	err := a.store.db.QueryRowContext(ctx, `SELECT w.directory FROM local_delegation_chats d
		JOIN sessions s ON s.id=d.chat_id JOIN session_workspaces w ON w.session_id=d.chat_id
		WHERE d.chat_id=? AND d.origin_chat=? AND d.user_id=? AND s.project_id=? AND s.backend=?`,
		in.Conversation, grant.chat, grant.identity.User.ID, project.ID, in.Backend).Scan(&directory)
	if err != nil || directory == "" || !a.store.CanControlChat(grant.identity.User.ID, in.Conversation) {
		return delegationWorkspace{}, errDelegationWorkspaceUnavailable
	}
	workspace, err := a.store.delegationWorkspaceForDirectory(ctx, project, directory)
	if err != nil || in.WorkspaceID != "" && in.WorkspaceID != workspace.ID {
		return delegationWorkspace{}, errDelegationWorkspaceUnavailable
	}
	return workspace, nil
}

func (a *App) reserveLocalDelegation(ctx context.Context, grant agentMCPGrant, project Project, in localDelegationInput, fingerprint string, workspace delegationWorkspace, prior remoteAgentTask) (chatmodel.Session, remoteAgentTask, error) {
	var child chatmodel.Session
	var task remoteAgentTask
	user := grant.identity.User.ID
	conversation := in.Conversation
	if prior.ID != "" {
		conversation = prior.Conversation
	}
	if conversation != "" {
		// B1 不把已分享的工作上下文隐式带入新分工或普通续接。
		var assigned bool
		if err := a.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_assignments WHERE conversation_id=?)`, conversation).Scan(&assigned); err != nil {
			return child, task, err
		}
		if assigned {
			return child, task, errors.New("A structured work conversation cannot be continued; start a new child with explicit work context")
		}
		var ok bool
		child, ok = a.store.getContext(ctx, conversation)
		if !ok {
			return child, task, os.ErrNotExist
		}
		if prior.ID != "" {
			directory, err := a.store.sessionDirectory(child)
			if err != nil || prior.WorkspaceID != workspace.ID || !sameCleanPath(directory, workspace.Directory) {
				return child, task, errDelegationWorkspaceUnavailable
			}
		}
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return child, task, err
	}
	defer tx.Rollback()
	if err := a.checkLocalDelegationTx(ctx, tx, grant, project); err != nil {
		return child, task, err
	}
	if err := a.checkLocalDelegationApproval(ctx, tx, grant, in); err != nil {
		return child, task, err
	}
	var policyAction chatmodel.TurnAction
	if in.autoApproved {
		policyAction, err = insertDelegationPolicyAction(tx, grant, "Delegate to a local agent")
		if err != nil {
			return child, task, err
		}
	}
	var active int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions s JOIN local_delegation_chats d ON d.chat_id=s.id WHERE s.status=? AND d.user_id=?`, chatmodel.StatusRunning, user).Scan(&active); err != nil {
		return child, task, err
	}
	if active >= 8 {
		return child, task, errors.New("Too many local child turns are already running")
	}
	now := time.Now().UnixMilli()
	if child.ID == "" {
		child = chatmodel.Session{ID: chatmodel.NewID(), UserID: user, ProjectID: project.ID, Title: "New chat", Backend: in.Backend, Status: chatmodel.StatusReady, OriginKind: localAgentOrigin, Delegated: true, CreatedAt: now, UpdatedAt: now}
		if err := insertSession(tx, child); err != nil {
			return child, task, err
		}
		if !in.Backend.IsACP() && in.Work == nil {
			if err := copyKanbanLinks(tx, grant.chat, child.ID, child.ProjectID); err != nil {
				return child, task, err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO local_delegation_chats(chat_id,origin_chat,user_id) VALUES(?,?,?)`, child.ID, grant.chat, user); err != nil {
			return child, task, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO session_workspaces VALUES(?,?)`, child.ID, workspace.Directory); err != nil {
			return child, task, err
		}
	}
	taskID := prior.ID
	if taskID == "" {
		taskID = chatmodel.NewID()
	}
	task = remoteAgentTask{ID: taskID, RequestID: in.RequestID, Conversation: child.ID, Project: project.ID, ProjectName: project.Name, Backend: in.Backend, Model: in.Model, Effort: in.Effort, ConfigOptions: in.ConfigOptions, Status: "failed", Error: "The child turn did not start", UpdatedAt: now, WorkspaceID: workspace.ID}
	body, _ := json.Marshal(task)
	if prior.ID == "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO federation_agent_tasks VALUES(?,?,?,?,?,?,?,?,?,?,?)`, task.ID, localAgentServer, user, grant.chat, grant.turn, in.RequestID, fingerprint, child.ID, task.Status, string(body), now); err != nil {
			return child, task, err
		}
	} else {
		// 确认尚未提交回合，并在同一事务内重新绑定本次批准的协作组。
		result, err := tx.ExecContext(ctx, `UPDATE federation_agent_tasks SET origin_turn=?,body=? WHERE id=? AND fingerprint=? AND state='failed' AND COALESCE(json_extract(body,'$.turn_id'),'')=''`, grant.turn, string(body), task.ID, fingerprint)
		if err != nil {
			return child, task, err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return child, task, errors.New("The local delegation is no longer eligible for retry")
		}
		if err := deleteLocalTaskCollaboration(ctx, tx, task.ID); err != nil {
			return child, task, err
		}
	}
	if in.Work == nil {
		admission := newAgentCollaborationAdmission(grant.identity, localAgentServer, "", grant.chat, grant.turn, in.RequestID, in.Collaboration, project.ID, in.Backend)
		if err := admission.reserve(ctx, tx); err != nil {
			return child, task, err
		}
		if err := admission.bind(ctx, tx, task.ID); err != nil {
			return child, task, err
		}
		task.CollaborationTurn = admission.turn
	}
	body, _ = json.Marshal(remoteAgentCall{Server: localAgentServer, OriginChat: grant.chat, RequestID: in.RequestID, Message: in.Message, Title: in.Title, Task: task})
	if _, err := tx.ExecContext(ctx, `INSERT INTO federation_agent_calls VALUES(?,?,?,?,?,?)
		ON CONFLICT(user_id,peer_id,request_id) DO UPDATE SET body=`+remoteAgentCallBodyUpdate+`,updated_at=excluded.updated_at`, user, grant.chat, localAgentServer, in.RequestID, string(body), now); err != nil {
		return child, task, err
	}
	if err := a.agentMCP.commitWrite(ctx, grant, tx.Commit); err != nil {
		return child, task, err
	}
	if policyAction.ID != "" {
		a.appendDelegationPolicyAction(grant.chat, grant.turn, policyAction)
	}
	return child, task, nil
}

func deleteLocalTaskCollaboration(ctx context.Context, tx *sql.Tx, taskID string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM federation_agent_collaborators WHERE server_id=? AND task_id=?`, localAgentServer, taskID)
	return err
}

func (a *App) failLocalDelegationAdmission(task remoteAgentTask) error {
	ctx := context.Background()
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteLocalTaskCollaboration(ctx, tx, task.ID); err != nil {
		return err
	}
	if err := a.updateLocalTask(ctx, tx, task); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *App) updateLocalTask(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, task remoteAgentTask) error {
	body, _ := json.Marshal(task)
	_, err := q.ExecContext(ctx, `UPDATE federation_agent_tasks SET state=?,body=? WHERE id=?`, task.Status, string(body), task.ID)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `UPDATE federation_agent_calls SET body=json_set(body,'$.task',json(?)),updated_at=?
		WHERE peer_id=? AND request_id=? AND json_extract(body,'$.task.task_id')=?`, string(body), task.UpdatedAt, localAgentServer, task.RequestID, task.ID)
	return err
}

func (a *App) callLocalAgentCodeMode(ctx context.Context, grant agentMCPGrant, operation remoteAgentOperation) (json.RawMessage, error) {
	user := grant.identity.User.ID
	request := operation.federationAgentPayload
	authorize := func(op string) error { return a.authorizeFederationCodeMode(grant, op) }
	if err := authorize(request.Operation); err != nil {
		return nil, err
	}
	if request.Operation == "delegate" {
		if a.runner == nil {
			return nil, errors.New("The local agent runner is unavailable")
		}
		task, err := a.delegateLocalAgent(ctx, grant, localDelegationInput{
			Project: request.Project, Backend: request.Backend, Model: request.Model, Effort: request.Effort, ConfigOptions: request.ConfigOptions,
			Message: request.Message, Context: request.Context, RequestID: request.RequestID, Conversation: request.Conversation,
			WorkspaceID: request.WorkspaceID, Collaboration: operation.Collaboration, Title: operation.Title, Work: operation.Work,
		})
		if err != nil {
			return nil, err
		}
		if task.Status == "running" && operation.WaitSeconds > 0 {
			query := remoteAgentOperation{Server: localAgentServer, WaitSeconds: operation.WaitSeconds,
				federationAgentPayload: federationAgentPayload{Operation: "task", TaskID: task.ID}}
			var latest remoteAgentTask
			if body, err := a.remoteAgentAuthorized(ctx, grant.identity, grant.chat, grant.turn, query, authorize); err == nil && json.Unmarshal(body, &latest) == nil {
				task = latest
			}
		}
		return a.agentDelegationMCPResult(grant, localAgentServer, task)
	}
	if request.Operation == "cancel" {
		if !chatmodel.ValidID(request.TaskID) {
			return nil, errors.New("A valid task ID is required")
		}
		if _, err := a.federationAgentTask(localAgentServer, user, user, federationAgentPayload{OriginChat: grant.chat, TaskID: request.TaskID, Operation: "task"}, nil); err != nil {
			return nil, err
		}
		answer, err := a.requestScopedApproval(ctx, grant.chat, grant.turn, user, chatmodel.ApprovalRequest{
			Kind: "permission", Title: "Stop a local agent task", Detail: "Task: " + request.TaskID,
		})
		if err != nil {
			return nil, err
		}
		if !answer.Allow {
			return nil, errors.New("The user declined cancellation")
		}
	}
	return a.callAgentCodeModeTarget(ctx, grant, operation)
}

func (a *App) localAgentOperation(ctx context.Context, identity authIdentity, parent, turn string, operation remoteAgentOperation, authorizeTurn func(string) error) (json.RawMessage, error) {
	user := identity.User.ID
	if operation.Operation == "delegate" {
		return nil, errors.New("Local delegation must start from the parent agent's active turn")
	}
	request := operation.federationAgentPayload
	request.OriginChat = parent
	request.Wait = operation.WaitSeconds
	authorize := func() error {
		if err := a.authorizeRemoteAgentSource(ctx, identity, parent); err != nil {
			return err
		}
		if authorizeTurn != nil {
			return authorizeTurn(request.Operation)
		}
		return nil
	}
	var value any
	var err error
	switch request.Operation {
	case federationProjectsPage, "projects":
		var projects []Project
		projects, err = a.store.UserProjects(user)
		value = projects
		if err == nil && request.Operation == federationProjectsPage {
			value, err = federationCodeModeProjects(projects, request)
		}
	case federationDSHCapability, federationACPCapability:
		value = federationDelegationSupportFor(dynamicDelegationBackend(request.Operation, ""), localAgentServer)
	case "config":
		var catalog federationDelegationCatalog
		catalog, err = a.delegationDynamicCatalog(ctx, user, parent, localAgentServer, user, request)
		catalog.PeerGeneration = localAgentServer
		value = catalog
	case federationACPAgents, federationACPAgentsPage:
		var agents []AgentInfo
		agents, err = a.acpDelegationAgents(user, request.Project)
		value = agents
		if err == nil && request.Operation == federationACPAgentsPage {
			value, err = federationCodeModeAgents(agents, request)
		}
	case federationAgentsPage, "agents", federationDynamicAgents, federationDynamicAgentsPage:
		if a.runner == nil || !a.store.CanAccessProject(user, request.Project) {
			return nil, errors.New("Project or local runner unavailable")
		}
		var agents []AgentInfo
		agents, err = a.store.Agents()
		if err == nil {
			available := agents[:0]
			for _, info := range agents {
				supported := info.Backend.Native()
				if info.Backend == chatmodel.BackendDSH && (request.Operation == federationDynamicAgents || request.Operation == federationDynamicAgentsPage) {
					project, e := a.store.Project(request.Project)
					supported = e == nil && a.checkDSHDelegationMessages(info.Backend, true) == nil && a.dshDelegationAvailable(ctx, project.Path) == nil
					info.Catalog = chatmodel.CodexCatalog{Models: []chatmodel.CodexModel{}}
				}
				if supported && info.Enabled && info.Installed {
					available = append(available, info)
				}
			}
			value = available
			if request.Operation == federationAgentsPage || request.Operation == federationDynamicAgentsPage {
				value, err = federationCodeModeAgents(available, request)
			}
		}
	case "workspaces":
		if !a.store.CanAccessProject(user, request.Project) {
			return nil, os.ErrPermission
		}
		project, err := a.store.Project(request.Project)
		if err != nil {
			return nil, err
		}
		page, err := a.store.delegationWorkspacePage(ctx, project, request.Before, request.Limit)
		if err == nil && !a.store.CanAccessProject(user, request.Project) {
			return nil, os.ErrPermission
		}
		if err != nil {
			return nil, err
		}
		value = page
	case "permissions":
		if !a.store.CanAccessProject(user, request.Project) || !a.enabled(request.Backend) {
			return nil, errors.New("Project or agent access denied")
		}
		value, err = a.permissionCatalog(ctx, chatmodel.Session{ProjectID: request.Project, Backend: request.Backend})
	case "task", "cancel":
		if source, ok := ctx.Value(workMandateSourceKey{}).(workMandateSource); ok {
			if err := a.store.db.QueryRowContext(ctx, `SELECT turn_id FROM agent_delegation_executions WHERE user_id=? AND origin_chat=? AND origin_turn=? AND peer_id=? AND task_id=? ORDER BY rowid DESC LIMIT 1`, user, parent, source.turn, localAgentServer, request.TaskID).Scan(&request.ExpectedTurnID); err != nil {
				return nil, errAgentWorkAccess
			}
		}
		value, err = a.awaitFederationAgentTask(ctx, localAgentServer, user, user, request, authorize)
	case "conversations":
		value, err = a.federationAgentConversations(localAgentServer, user, user, request)
	case "history":
		value, err = a.federationAgentHistory(ctx, localAgentServer, user, user, request)
	case "attention":
		if err := authorize(); err != nil {
			return nil, err
		}
		in := agentAttentionRespond{Server: operation.Server, agentAttentionTarget: agentAttentionTarget{ID: request.AttentionID, TaskID: request.TaskID, TurnID: request.TurnID}, AnswerRevision: request.AnswerRevision, Option: request.Option, Text: request.Text, Return: request.Return}
		value, err = a.respondAgentAttention(ctx, identity, parent, nil, in)
	case "approve":
		if turn != "" || request.Approval == nil {
			return nil, errors.New("Child approvals require a human")
		}
		request.Operation = "task"
		var task remoteAgentTask
		task, err = a.federationAgentTask(localAgentServer, user, user, request, nil)
		if err == nil {
			if task.Status != "awaiting_approval" || !a.store.CanControlChat(user, task.Conversation) || authorize() != nil {
				return nil, errors.New("The child approval is unavailable")
			}
			chat, ok := a.store.getSession(task.Conversation)
			if !ok {
				return nil, os.ErrNotExist
			}
			var status int
			status, err = a.resolveChatApproval(chat, user, *request.Approval)
			if status != http.StatusOK && err == nil {
				err = errors.New("The child approval is unavailable")
			}
		}
		value = map[string]bool{"ok": err == nil}
	default:
		return nil, errors.New("Unsupported local agent operation")
	}
	if err != nil {
		return nil, err
	}
	if request.Operation != "attention" {
		if err := authorize(); err != nil {
			return nil, err
		}
	}
	if (request.Operation == federationDynamicAgents || request.Operation == federationDynamicAgentsPage || request.Operation == federationACPAgents || request.Operation == federationACPAgentsPage || request.Operation == "config") && !a.store.CanAccessProject(user, request.Project) {
		return nil, os.ErrPermission
	}
	if task, ok := value.(remoteAgentTask); ok {
		var observationErr error
		if authorizeTurn == nil && turn == "" {
			observationErr = a.recordManualDelegationObservation(ctx, user, parent, localAgentServer, task)
		} else {
			observationErr = a.store.recordDelegationObservation(ctx, user, parent, localAgentServer, task)
		}
		if observationErr != nil {
			return nil, observationErr
		}
		// Keep the call receipt recoverable if a process restart interrupted it.
		if task.Status == "interrupted" {
			_ = a.updateLocalTask(ctx, a.store.db, task)
		}
	}
	return json.Marshal(value)
}
