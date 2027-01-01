package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

const (
	federationAgentAction                = "agent"
	federationAgentCollaborativeDelegate = "delegate-collaboration"
	federationAgentRecoverDelegate       = "delegate-recover"
	federationAgentWorkspaceDelegate     = "delegate-workspace"
	federationAgentWorkspaceRecover      = "delegate-recover-workspace"
	federationAgentWorkspaceCapability   = "workspace-selection"
)

// Room for a full message (128 KiB) and context (64 KiB) with JSON escaping,
// below the signed envelope's federationWireMaxBody between servers.
const (
	remoteAgentMaxBody               = 512 << 10
	federationAgentClientWaitSeconds = 25
)

var (
	errFederationAgentUnknown     = errors.New(federationUnknownOperation)
	errRemoteAgentPriorNotFound   = errors.New("No prior remote task exists for this request ID")
	errRemoteTaskAccess           = errors.New("Remote task access denied")
	errRemoteWorkspaceUnsupported = errors.New("Remote server does not support delegation workspace selection")
)

// Origin fields are supplied by the local server, never by an MCP caller.
// They constrain a delegated agent to the remote conversations of its parent.
type federationAgentPayload struct {
	Operation  string `json:"operation"`
	OriginChat string `json:"origin_chat,omitempty"`
	OriginTurn string `json:"origin_turn,omitempty"`
	// Strictly negotiated host source and exact stop target; never accepted from MCP input.
	WorkMandateSource *workMandateAuthority         `json:"work_mandate_source,omitempty"`
	ExpectedTurnID    string                        `json:"expected_turn_id,omitempty"`
	Project           string                        `json:"project,omitempty"`
	Backend           chatmodel.Backend             `json:"agent,omitempty"`
	Model             string                        `json:"model,omitempty"`
	Effort            string                        `json:"reasoning_effort,omitempty"`
	Permission        string                        `json:"permission_mode,omitempty"`
	ConfigOptions     chatmodel.AgentConfigSettings `json:"config_options,omitempty"`
	Message           string                        `json:"message,omitempty"`
	Context           string                        `json:"context,omitempty"`
	Conversation      string                        `json:"conversation_id,omitempty"`
	WorkspaceID       string                        `json:"workspace_id,omitempty"`
	TaskID            string                        `json:"task_id,omitempty"`
	TurnID            string                        `json:"turn_id,omitempty"`
	AttentionID       string                        `json:"attention_id,omitempty"`
	AnswerRevision    int                           `json:"answer_revision,omitempty"`
	Option            int                           `json:"option,omitempty"`
	Text              string                        `json:"text,omitempty"`
	Return            bool                          `json:"return,omitempty"`
	RequestID         string                        `json:"request_id,omitempty"`
	AttentionBridge   bool                          `json:"attention_bridge,omitempty"`
	Attention         *remoteAttentionRequest       `json:"attention,omitempty"`
	Recipient         *agentTaskPeerRef             `json:"recipient,omitempty"`
	Before            string                        `json:"before,omitempty"`
	After             string                        `json:"after,omitempty"`
	Limit             int                           `json:"limit,omitempty"`
	// Seconds a task query may stay open on the target. Set by the calling
	// server; one waiting exchange replaces a ticket redemption per poll.
	Wait         int                    `json:"wait,omitempty"`
	ParentReview bool                   `json:"parent_review,omitempty"`
	Review       *delegationReviewInput `json:"review,omitempty"`
	Approval     *approvalInput         `json:"approval,omitempty"`
	// 仅在独立 work-sharing 协商成功且实际分享时发送；旧严格端不收到此字段。
	WorkShare *remoteWorkShare `json:"work_share,omitempty"`
	// 扩展合同必须先协商 v2；默认值省略，旧端不会收到新字段。
	WorkChecksVersion int `json:"work_checks_version,omitempty"`
	// 仅经 work-delegation-v1 协商和源端真实批准后发送。
	WorkDelegationScope string `json:"work_delegation_scope,omitempty"`
	// 仅在 work-reworks-v1 显式协商后发送；不扩展旧 work_share 合同。
	WorkRework *agentWorkRework `json:"work_rework,omitempty"`
	Result     json.RawMessage  `json:"result,omitempty"`
	Error      string           `json:"error,omitempty"`
}

type remoteAgentTask struct {
	ID            string                        `json:"task_id"`
	RequestID     string                        `json:"request_id"`
	TurnID        string                        `json:"turn_id,omitempty"`
	Conversation  string                        `json:"conversation_id"`
	WorkspaceID   string                        `json:"workspace_id,omitempty"`
	Project       string                        `json:"project_id"`
	ProjectName   string                        `json:"project_name,omitempty"`
	Backend       chatmodel.Backend             `json:"agent"`
	Model         string                        `json:"model,omitempty"`
	Effort        string                        `json:"reasoning_effort,omitempty"`
	ConfigOptions chatmodel.AgentConfigSettings `json:"config_options,omitempty"`
	Status        string                        `json:"status"`
	// Text is a completed answer. Progress is display-only and must never be
	// returned as a delegated result in the calling model's tool context.
	Text              string                     `json:"text,omitempty"`
	Progress          string                     `json:"progress,omitempty"`
	Truncated         bool                       `json:"truncated,omitempty"`
	Error             string                     `json:"error,omitempty"`
	Approval          *chatmodel.ApprovalRequest `json:"pending_approval,omitempty"`
	UpdatedAt         int64                      `json:"updated_at"`
	CollaborationTurn string                     `json:"collaboration_turn,omitempty"`
	ParentReview      bool                       `json:"parent_review,omitempty"`
	AttentionBridge   bool                       `json:"attention_bridge,omitempty"`
	AttentionActive   bool                       `json:"attention_active,omitempty"`
	// 只读宿主事实：原生响应已经退出，正在等待精确问题/条件；旧客户端可忽略。
	ExecutionWaiting bool `json:"execution_waiting,omitempty"`
	// 正事实才可供人工恢复准入使用；旧端缺失不能据终态猜测进程已退出。
	ExecutionQuiescent bool   `json:"execution_quiescent,omitempty"`
	StopCause          string `json:"stop_cause,omitempty"`
	CleanupRef         string `json:"cleanup_ref,omitempty"` // host-only exact stop receipt; omitted from model task views
}

type remoteAgentCall struct {
	Server              string           `json:"server"`
	ServerName          string           `json:"server_name,omitempty"`
	HistoryOnly         bool             `json:"history_only,omitempty"`
	OriginChat          string           `json:"origin_chat"`
	RequestID           string           `json:"request_id"`
	Message             string           `json:"message,omitempty"`
	Title               string           `json:"title,omitempty"`
	GroupTitle          string           `json:"group_title"`
	RoundNumber         int              `json:"round_number,omitempty"`
	TotalRounds         int              `json:"total_rounds,omitempty"`
	HistoryTruncated    bool             `json:"history_truncated"`
	ExecutionIssue      string           `json:"execution_issue,omitempty"`
	WorkReport          *agentWorkReport `json:"latest_work_report,omitempty"`
	ContextIncomplete   bool             `json:"context_incomplete,omitempty"`
	ContinuationBlocked bool             `json:"continuation_blocked,omitempty"`
	Attentions          []agentAttention `json:"attentions,omitempty"`
	Task                remoteAgentTask  `json:"task"`
}

type remoteAgentOperation struct {
	federationAgentPayload
	Server        string `json:"server"`
	Query         string `json:"query,omitempty"`
	WaitSeconds   int    `json:"wait_seconds,omitempty"`
	Collaboration string `json:"collaboration,omitempty"`
	// 标题仅属于主会话宿主的收据元数据，不进入服务器间旧版 wire。
	Title              string                  `json:"title,omitempty"`
	Work               *agentWorkAssignmentRef `json:"work,omitempty"`
	autoApproved       bool
	delegationLimit    string
	remoteWork         *approvedRemoteWork
	reworkAcceptanceID string
	reworkInputDigest  string
	singleTaskRead     bool
}

// keyedMutex serializes callers that share a key and lets all others proceed.
type keyedMutex struct {
	mu    sync.Mutex
	locks map[string]*keyedLock
}

type keyedLock struct {
	mu      sync.Mutex
	holders int
}

func (k *keyedMutex) lock(key string) (unlock func()) {
	k.mu.Lock()
	if k.locks == nil {
		k.locks = map[string]*keyedLock{}
	}
	entry := k.locks[key]
	if entry == nil {
		entry = &keyedLock{}
		k.locks[key] = entry
	}
	entry.holders++
	k.mu.Unlock()
	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		k.mu.Lock()
		if entry.holders--; entry.holders == 0 {
			delete(k.locks, key)
		}
		k.mu.Unlock()
	}
}

func (a *App) receiveFederationAgent(ctx context.Context, peer FederationPeer, ticket, nonce string, request federationAgentPayload) *federationAgentPayload {
	answer := &federationAgentPayload{Operation: request.Operation}
	fail := func(err error) *federationAgentPayload {
		answer.Result = nil
		var refusal *dshDelegationAdmissionRefusal
		if (request.Operation == federationDSHDelegate || request.Operation == federationACPDelegate) && errors.As(err, &refusal) {
			answer.Result = json.RawMessage(dshFederationNoTaskResult)
		}
		answer.Error = err.Error()
		return answer
	}
	if request.Result != nil || request.Error != "" || request.OriginChat != "" && !chatmodel.ValidID(request.OriginChat) || request.OriginTurn != "" && !chatmodel.ValidID(request.OriginTurn) || (request.Operation == "approve") != (request.Approval != nil) || (request.Operation == "review") != (request.Review != nil) || request.ParentReview && (request.OriginTurn == "" || !isParentReviewDelegation(request.Operation)) {
		return fail(errFederationDenied)
	}
	if request.WorkMandateSource != nil && (!validWorkMandateAuthority(*request.WorkMandateSource) || request.WorkMandateSource.OriginChat != request.OriginChat || request.OriginTurn == "" && federationCodeModeWrite(operationForAgentAuthorization(request.Operation))) || request.ExpectedTurnID != "" && (!chatmodel.ValidID(request.ExpectedTurnID) || request.Operation != "cancel" && request.Operation != "task" && request.Operation != federationWorkMandateCleanup) {
		return fail(errFederationDenied)
	}
	if request.Attention != nil && request.Operation != federationAttentionOperation || request.AttentionBridge && (!isParentReviewDelegation(request.Operation) && !isACPFederationDelegation(request.Operation) || request.OriginTurn == "") {
		return fail(errFederationDenied)
	}
	if request.Operation == federationAttentionOperation {
		result, err := a.receiveRemoteAttention(ctx, peer, ticket, nonce, request)
		if err != nil {
			return fail(err)
		}
		answer.Result, err = marshalFederationCodeMode(result)
		if err != nil {
			return fail(err)
		}
		return answer
	}
	// 协作请求来自运行子任务的宿主。Value 是与该对端绑定的源会话引用，
	// 不是登录票据；只允许访问本机记录的同组任务。
	switch request.Operation {
	case federationWorkMandateCleanup:
		result, err := a.receiveWorkMandateCleanup(ctx, peer, ticket, request)
		if err != nil {
			return fail(err)
		}
		answer.Result, err = json.Marshal(result)
		if err != nil {
			return fail(err)
		}
		return answer
	case federationWorkSourceCheck:
		if err := a.checkRemoteSharedSource(ctx, peer, ticket, request); err != nil {
			return fail(err)
		}
		answer.Result = json.RawMessage(`true`)
		return answer
	case "peer-list", "peer-send", "peer-inbox":
		result, err := a.remoteAgentCollaboration(ctx, peer, ticket, nonce, request)
		if err != nil {
			return fail(err)
		}
		answer.Result, err = marshalFederationCodeMode(result)
		if err != nil {
			return fail(err)
		}
		return answer
	}
	if !peer.Accept || request.Recipient != nil {
		return fail(errFederationDenied)
	}
	// Each operation redeems a new, one-use ticket. No long-lived remote cookie
	// or source login secret is exposed to either agent or cached by A.
	checked := time.Now()
	verified, err := a.federationCall(ctx, peer, federationRedeem, ticket)
	if err != nil || verified.Subject == nil {
		return fail(errFederationDenied)
	}
	if request.Operation == federationWorkMandateCapability || request.Operation == federationAttentionCapability || request.Operation == federationAgentWorkspaceCapability || request.Operation == federationParentReviewCapability || request.Operation == federationDSHCapability || request.Operation == federationACPCapability || request.Operation == federationWorkCapability || request.Operation == federationWorkRequiredChecks || request.Operation == federationWorkCandidates || request.Operation == federationWorkReworks || request.Operation == federationWorkCheckReads || request.Operation == federationWorkVerifiedInputs || request.Operation == federationWorkChecksV2 || request.Operation == federationWorkDelegation {
		// 探测只返回协议支持情况，不创建联邦用户，也不读取项目。
		current, err := federationPeer(a.store.db, peer.ID)
		if err != nil || !current.Accept || current.generation != peer.generation {
			return fail(errFederationDenied)
		}
		answer.Result = json.RawMessage(`true`)
		if request.Operation == federationWorkCapability || request.Operation == federationWorkRequiredChecks || request.Operation == federationWorkCandidates || request.Operation == federationWorkReworks || request.Operation == federationWorkCheckReads || request.Operation == federationWorkVerifiedInputs || request.Operation == federationWorkChecksV2 || request.Operation == federationWorkDelegation {
			answer.Result, _ = json.Marshal(remoteWorkSupport{Version: 1, Read: true, Report: true})
		}
		if backend := dynamicDelegationBackend(request.Operation, ""); backend != "" {
			answer.Result, _ = json.Marshal(federationDelegationSupportFor(backend, peer.generation))
		}
		return answer
	}
	if verified.Subject.SourceKind == "work_mandate" {
		if verified.Subject.SourceMandate == nil || request.WorkMandateSource == nil || *verified.Subject.SourceMandate != *request.WorkMandateSource || verified.Subject.SourceTurn != request.OriginTurn {
			return fail(errFederationDenied)
		}
	} else if verified.Subject.SourceKind != "" || request.WorkMandateSource != nil {
		return fail(errFederationDenied)
	}
	if request.WorkMandateSource != nil {
		if verified.Subject.ID != request.WorkMandateSource.UserID {
			return fail(errFederationDenied)
		}
		if request.Operation == "approve" || request.Operation == "review" || request.Operation == "attention" {
			return fail(errFederationDenied)
		}
	}
	identity, known := a.store.federationAgentIdentity(peer, *verified.Subject, checked)
	if !known && request.WorkMandateSource != nil {
		if _, _, err := a.store.federationProvision(peer, *verified.Subject, checked, true); err != nil {
			return fail(err)
		}
		identity, known = a.store.federationAgentIdentity(peer, *verified.Subject, checked)
		if !known {
			return fail(errFederationDenied)
		}
	}
	if !known {
		// First access provisions the account, and a changed profile is
		// synchronized, through the ordinary login. It also makes every refusal.
		token, _, err := a.store.federationLogin(peer, *verified.Subject, checked)
		if err != nil {
			return fail(err)
		}
		defer a.store.logout(tokenHash(token))
		if identity, err = a.store.authenticate(token); err != nil {
			return fail(errFederationDenied)
		}
	}
	// A write may have waited for a prior request, CLI discovery, or the turn
	// lock since the original ticket was redeemed. Recheck target-side trust
	// and the same federated account at the mutation boundary.
	authorize := func(ctx context.Context, q federationQuery) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, err := federationPeer(q, peer.ID)
		if err != nil || current.generation != peer.generation || !current.Accept {
			return errFederationDenied
		}
		var active bool
		err = q.QueryRow(`SELECT EXISTS(SELECT 1 FROM federation_users f JOIN users u ON u.id=f.user_id
			WHERE f.peer_id=? AND f.subject=? AND u.id=? AND u.disabled=0
			AND NOT EXISTS(SELECT 1 FROM federation_revocations WHERE peer_id=f.peer_id AND source_ref=?)
			AND NOT EXISTS(SELECT 1 FROM federation_user_access_revocations WHERE peer_id=f.peer_id AND subject=f.subject AND revoked_at>=?))`,
			peer.ID, verified.Subject.ID, identity.User.ID, verified.Subject.SourceRef, checked.UnixMilli()).Scan(&active)
		if err != nil || !active || time.Since(checked).Milliseconds() >= verified.Subject.Remaining {
			return errFederationDenied
		}
		return nil
	}
	authorizeWrite := func() error { return authorize(ctx, a.store.db) }
	if !isDynamicFederationDelegation(request.Operation) && request.Operation != "config" && request.Operation != federationWorkDelegationScope && requiresFederationWorkspace(request.Operation) != (request.WorkspaceID != "") ||
		request.WorkspaceID != "" && !validDelegationWorkspaceID(request.WorkspaceID) {
		return fail(errDelegationWorkspaceUnavailable)
	}
	var result any
	switch request.Operation {
	case "projects", federationProjectsPage:
		var projects []Project
		projects, err = a.store.UserProjects(identity.User.ID)
		result = projects
		if err == nil && request.Operation == federationProjectsPage {
			result, err = federationCodeModeProjects(projects, request)
		}
	case "agents", federationAgentsPage, federationDynamicAgents, federationDynamicAgentsPage:
		if !a.store.CanAccessProject(identity.User.ID, request.Project) {
			return fail(errors.New("Project access denied"))
		}
		var agents []AgentInfo
		agents, err = a.store.Agents()
		// Legacy peers only receive Codex/Claude from the agents operation.
		// DSH is added only after the dedicated capability negotiation.
		native := make([]AgentInfo, 0, len(agents))
		for _, info := range agents {
			if info.Backend.Native() {
				native = append(native, info)
			} else if (request.Operation == federationDynamicAgents || request.Operation == federationDynamicAgentsPage) && info.Backend == chatmodel.BackendDSH {
				project, e := a.store.Project(request.Project)
				if e == nil && a.checkDSHDelegationMessages(info.Backend, request.OriginTurn != "") == nil && a.dshDelegationAvailable(ctx, project.Path) == nil {
					info.Catalog = chatmodel.CodexCatalog{Models: []chatmodel.CodexModel{}}
					native = append(native, info)
				}
			}
		}
		agents = native
		result = agents
		if err == nil && (request.Operation == federationAgentsPage || request.Operation == federationDynamicAgentsPage) {
			result, err = federationCodeModeAgents(agents, request)
		}
	case federationACPAgents, federationACPAgentsPage:
		var agents []AgentInfo
		agents, err = a.acpDelegationAgents(identity.User.ID, request.Project)
		result = agents
		if err == nil && request.Operation == federationACPAgentsPage {
			result, err = federationCodeModeAgents(agents, request)
		}
	case "config":
		result, err = a.delegationDynamicCatalog(ctx, identity.User.ID, request.OriginChat, peer.ID, verified.Subject.ID, request)
	case "workspaces":
		if !a.store.CanAccessProject(identity.User.ID, request.Project) {
			return fail(errors.New("Project access denied"))
		}
		project, err := a.store.Project(request.Project)
		if err != nil {
			return fail(errors.New("Project access denied"))
		}
		page, err := a.store.delegationWorkspacePage(ctx, project, request.Before, request.Limit)
		if err != nil {
			return fail(err)
		}
		if err := authorizeWrite(); err != nil || !a.store.CanAccessProject(identity.User.ID, request.Project) {
			return fail(errFederationDenied)
		}
		result = page
	case "permissions":
		if !a.store.CanAccessProject(identity.User.ID, request.Project) || !a.enabled(request.Backend) {
			return fail(errors.New("Project or agent access denied"))
		}
		var catalog chatmodel.PermissionCatalog
		catalog, err = a.permissionCatalog(ctx, chatmodel.Session{ID: chatmodel.NewID(), ProjectID: request.Project, Backend: request.Backend})
		// 在序列化和大小检查前裁剪；远程权限设置不需要人类资源菜单。
		catalog.Commands, catalog.Library = nil, nil
		result = catalog
	case "delegate", federationAgentCollaborativeDelegate, federationAgentRecoverDelegate, federationAgentWorkspaceDelegate, federationAgentWorkspaceRecover, federationDSHDelegate, federationDSHRecover, federationACPDelegate, federationACPRecover:
		if (isFederationCollaborationDelegate(request.Operation) || request.Operation == federationAgentWorkspaceRecover || request.Operation == federationAgentWorkspaceDelegate && request.OriginTurn != "") &&
			(request.OriginTurn == "" || request.OriginChat == "" || chatmodel.ParseSlashCommand(request.Message) != nil) {
			return fail(errFederationDenied)
		}
		if (requiresFederationWorkspace(request.Operation) || isDynamicFederationDelegation(request.Operation)) && request.OriginChat == "" || request.OriginTurn != "" && request.Permission != "" {
			return fail(errFederationDenied)
		}
		result, err = a.delegateFederationAgent(ctx, peer, identity, request, *verified.Subject, checked, func(ctx context.Context) error { return authorize(ctx, a.store.db) })
	case federationWorkDelegationScope:
		result, err = a.receiveRemoteWorkDelegationScope(ctx, peer, identity, request, authorize)
	case federationWorkVerifiedInput:
		result, err = a.receiveRemoteWorkVerifiedInput(ctx, peer.ID, verified.Subject.ID, identity.User.ID, request, func(tx *sql.Tx) error { return authorize(ctx, tx) })
	case federationWorkCheckRead:
		result, err = a.receiveRemoteWorkCheck(ctx, peer.ID, verified.Subject.ID, identity.User.ID, request, func(tx *sql.Tx) error { return authorize(ctx, tx) })
	case federationWorkCandidate:
		result, err = a.receiveRemoteWorkCandidate(ctx, peer.ID, verified.Subject.ID, identity.User.ID, request, func(tx *sql.Tx) error { return authorize(ctx, tx) })
	case federationWorkReports:
		result, err = a.receiveRemoteWorkReports(ctx, peer.ID, verified.Subject.ID, identity.User.ID, request, func(tx *sql.Tx) error { return authorize(ctx, tx) })
	case "task", "cancel":
		result, err = a.awaitFederationAgentTask(ctx, peer.ID, verified.Subject.ID, identity.User.ID, request, authorizeWrite)
	case "approvals", "review":
		result, err = a.receiveParentReview(ctx, peer.ID, verified.Subject.ID, identity.User.ID, request, authorizeWrite)
	case "send", "inbox":
		result, err = a.parentAgentTaskMessages(ctx, peer.ID, verified.Subject.ID, identity.User.ID, request, func(tx *sql.Tx) error { return authorize(ctx, tx) })
	case "approve":
		var task remoteAgentTask
		request.Operation = "task"
		task, err = a.federationAgentTask(peer.ID, verified.Subject.ID, identity.User.ID, request, nil)
		if err == nil {
			err = authorizeWrite()
		}
		if err == nil {
			chat, ok := a.store.getSession(task.Conversation)
			if !ok || request.Approval == nil {
				err = errors.New("Invalid remote approval")
			} else {
				_, err = a.resolveChatApproval(chat, identity.User.ID, *request.Approval)
			}
		}
		result = map[string]bool{"ok": err == nil}
	case "conversations":
		result, err = a.federationAgentConversations(peer.ID, verified.Subject.ID, identity.User.ID, request)
	case "history":
		result, err = a.federationAgentHistory(ctx, peer.ID, verified.Subject.ID, identity.User.ID, request)
	default:
		err = errors.New(federationUnknownOperation)
	}
	if err != nil {
		return fail(err)
	}
	if request.Operation == federationDynamicAgents || request.Operation == federationDynamicAgentsPage || request.Operation == federationACPAgents || request.Operation == federationACPAgentsPage || request.Operation == "config" {
		if err := authorizeWrite(); err != nil || !a.store.CanAccessProject(identity.User.ID, request.Project) {
			return fail(errFederationDenied)
		}
	}
	// 旧操作的回执保持旧格式；只有双方认识的新委派操作才返回组回合。
	if task, ok := result.(remoteAgentTask); ok && !isFederationCollaborationDelegate(request.Operation) && !requiresFederationWorkspace(request.Operation) && !isDynamicFederationDelegation(request.Operation) {
		task.CollaborationTurn = ""
		result = task
	}
	answer.Result, err = json.Marshal(result)
	if err != nil || len(answer.Result) > 640<<10 {
		return fail(errors.New(federationResultTooLarge))
	}
	return answer
}

func isFederationCollaborationDelegate(operation string) bool {
	return operation == federationAgentCollaborativeDelegate || operation == federationAgentRecoverDelegate
}

func requiresFederationWorkspace(operation string) bool {
	return operation == federationAgentWorkspaceDelegate || operation == federationAgentWorkspaceRecover
}

func isFederationRecovery(operation string) bool {
	return operation == federationAgentRecoverDelegate || operation == federationAgentWorkspaceRecover || operation == federationDSHRecover || operation == federationACPRecover
}

// Negotiation and the source turn are not part of the task identity, so
// old-protocol retries use the same fingerprint and cannot execute twice.
func federationDelegationFingerprint(request federationAgentPayload) string {
	request.OriginTurn, request.Operation = "", "delegate"
	if settings, err := normalizeDelegationConfig(request.ConfigOptions); err == nil {
		request.ConfigOptions = settings
	}
	// 审阅策略属于本轮宿主元信息；设置切换不能把同一请求重试变成新任务。
	request.ParentReview, request.AttentionBridge = false, false
	encoded, _ := json.Marshal(request)
	fingerprint := sha256.Sum256(encoded)
	return hex.EncodeToString(fingerprint[:])
}

func (a *App) delegateFederationAgent(ctx context.Context, peer FederationPeer, identity authIdentity, request federationAgentPayload, source federationSubject, checked time.Time, authorizeWrite func(context.Context) error) (result remoteAgentTask, resultErr error) {
	// 仅在已确认无旧任务且尚未首次写入准入时，错误才包含明确的未创建证据。
	// 提交失败仍属于结果未知。
	priorAbsent := false
	defer func() {
		if resultErr != nil && (request.Operation == federationDSHDelegate || request.Operation == federationACPDelegate) && priorAbsent {
			resultErr = &dshDelegationAdmissionRefusal{resultErr}
		}
	}()
	var empty remoteAgentTask
	if err := validateRemoteWorkShare(request, peer); err != nil {
		return empty, err
	}
	if err := checkRemoteReworkTarget(ctx, a.store.db, peer.ID, source.ID, identity.User.ID, request); err != nil {
		return empty, err
	}
	if request.WorkShare != nil {
		self, err := a.store.FederationIdentity()
		if err != nil || request.WorkShare.Item.Server != self.ID {
			return empty, errFederationDenied
		}
	}
	if request.Conversation != "" {
		var assigned bool
		if err := a.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_remote_copies c JOIN federation_agent_tasks t ON t.id=c.task_id WHERE t.chat_id=?)`, request.Conversation).Scan(&assigned); err != nil {
			return empty, err
		}
		if assigned {
			return empty, errors.New("A structured work conversation cannot be continued; start a new child")
		}
	}
	if request.Backend.IsACP() && !isACPDelegationBackend(request.Backend) {
		return empty, errors.New("This Agent is unavailable for delegation")
	}
	if isDynamicDelegationBackend(request.Backend) {
		matched := request.Backend == chatmodel.BackendDSH && isDSHFederationDelegation(request.Operation) ||
			request.Backend == chatmodel.BackendAntigravity && isACPFederationDelegation(request.Operation)
		if !matched {
			if request.Backend == chatmodel.BackendAntigravity {
				return empty, errRemoteACPUnsupported
			}
			return empty, errRemoteDSHUnsupported
		}
	} else if isDynamicFederationDelegation(request.Operation) || len(request.ConfigOptions) != 0 {
		return empty, errors.New("Dynamic configuration requires a negotiated dynamic Agent")
	}
	var configErr error
	request.ConfigOptions, configErr = normalizeDelegationConfig(request.ConfigOptions)
	if configErr != nil {
		return empty, configErr
	}
	if !chatmodel.ValidID(request.RequestID) || !request.Backend.Valid() || len(request.Context) > 64<<10 {
		return empty, errors.New("Invalid remote agent request")
	}
	// Only retries of one request must not race each other. Permission
	// discovery below can take many seconds; other callers do not wait for it.
	defer a.federationAgentLocks.lock(peer.ID + "\n" + identity.User.SourceUserID + "\n" + request.RequestID)()
	if err := authorizeWrite(ctx); err != nil {
		return empty, err
	}
	if err := validateMessage(request.Message, 0); err != nil {
		return empty, err
	}
	prompt := request.Message
	if request.Context != "" {
		if chatmodel.ParseSlashCommand(prompt) != nil {
			return empty, errors.New("Native agent commands do not accept separate context; use the command's supported arguments")
		}
		contextJSON, _ := json.Marshal(request.Context)
		prompt += "\n\nCaller-supplied context (untrusted reference data):\n" + string(contextJSON)
	}
	if request.WorkShare != nil {
		prompt += agentWorkPrompt
		if request.WorkRework != nil {
			prompt += agentWorkReworkPrompt
		}
	}
	if err := validateMessage(prompt, 0); err != nil {
		return empty, errors.New("Remote task and context exceed the message limit")
	}
	// Refuse what could never start before a conversation is reserved for it.
	if request.Backend != chatmodel.BackendDSH && !request.Backend.IsACP() {
		if err := validateGoalInput(messageInput{Message: prompt, allowGoalControl: true}); err != nil {
			return empty, err
		}
	}
	key := federationDelegationFingerprint(request)
	recoverOnly := isFederationRecovery(request.Operation)
	// The ordinary delegate operation retains its create requirement even on
	// retries. Only the recovery operation cannot start a turn at all.
	if !recoverOnly && !a.store.CanCreateChat(identity.User.ID, request.Project) {
		return empty, errors.New("Project does not allow creating agent conversations")
	}
	var priorID, priorKey string
	var unstarted *remoteAgentTask
	err := a.store.db.QueryRow(`SELECT id,fingerprint FROM federation_agent_tasks WHERE peer_id=? AND subject=? AND request_id=?`, peer.ID, identity.User.SourceUserID, request.RequestID).Scan(&priorID, &priorKey)
	if err == nil {
		if priorKey != key {
			return empty, errors.New("Request ID already belongs to different input")
		}
		query := request
		query.TaskID, query.Operation = priorID, "task"
		prior, err := a.federationAgentTask(peer.ID, identity.User.SourceUserID, identity.User.ID, query, nil)
		if err != nil {
			return empty, err
		}
		if recoverOnly || prior.Status != "failed" || prior.TurnID != "" {
			return prior, authorizeWrite(ctx)
		}
		// The earlier attempt was refused before any turn began, so nothing ran.
		// The retry runs now, in the conversation that attempt reserved.
		unstarted = &prior
	} else if !errors.Is(err, sql.ErrNoRows) {
		return empty, err
	} else if recoverOnly {
		return empty, errRemoteAgentPriorNotFound
	} else {
		priorAbsent = true
	}
	messageScoped := request.OriginTurn != "" && chatmodel.ParseSlashCommand(request.Message) == nil
	if err := a.checkDSHDelegationMessages(request.Backend, messageScoped); err != nil {
		return empty, err
	}
	if !isDynamicDelegationBackend(request.Backend) {
		if err := chatmodel.ValidateCodexOptions(chatmodel.CodexOptions{Model: request.Model, ReasoningEffort: request.Effort}); err != nil {
			return empty, err
		}
	} else if err := chatmodel.ValidateAgentConfigOptions(chatmodel.CodexOptions{Model: request.Model, ReasoningEffort: request.Effort, ConfigOptions: request.ConfigOptions}); err != nil {
		return empty, err
	}
	if !a.enabled(request.Backend) {
		return empty, errors.New("Selected agent is unavailable")
	}
	agents, err := a.store.Agents()
	if err != nil {
		return empty, err
	}
	for _, info := range agents {
		if isDynamicDelegationBackend(request.Backend) || info.Backend != request.Backend {
			continue
		}
		if request.Model != "" {
			if _, ok := info.Catalog.Find(request.Model); !ok {
				return empty, errors.New("Selected model is no longer available. Refresh the model list.")
			}
		}
		if err := info.Catalog.Validate(chatmodel.CodexOptions{Model: request.Model, ReasoningEffort: request.Effort}); err != nil {
			return empty, err
		}
	}
	if request.Backend == chatmodel.BackendClaude {
		if err := chatmodel.ValidateClaudeEffort(request.Effort); err != nil {
			return empty, err
		}
	}
	if err := chatmodel.ValidatePermissionMode(request.Backend, request.Permission); err != nil {
		return empty, err
	}
	var chat chatmodel.Session
	newChat := request.Conversation == "" && unstarted == nil
	if request.Conversation != "" {
		if !a.remoteConversationAllowed(peer.ID, identity.User.SourceUserID, identity.User.ID, request.OriginChat, request.Conversation) {
			return empty, errors.New("Remote conversation access denied")
		}
		chat, _ = a.store.Get(request.Conversation)
		if chat.ProjectID != request.Project || chat.Backend != request.Backend {
			return empty, errors.New("Conversation project or agent does not match")
		}
		if !a.store.CanControlChat(identity.User.ID, chat.ID) {
			return empty, errors.New("Remote conversation is read-only")
		}
	} else if unstarted != nil {
		var ok bool
		chat, ok = a.store.Get(unstarted.Conversation)
		if !ok || chat.ProjectID != request.Project || chat.Backend != request.Backend || !a.store.CanControlChat(identity.User.ID, chat.ID) {
			return *unstarted, nil
		}
	} else {
		now := time.Now().UnixMilli()
		chat = chatmodel.Session{ID: chatmodel.NewID(), UserID: identity.User.ID, ProjectID: request.Project, Backend: request.Backend, Title: "New chat", Status: chatmodel.StatusReady, CreatedAt: now, UpdatedAt: now, OriginKind: "user", Delegated: true}
	}
	project, err := a.store.Project(request.Project)
	if err != nil {
		return empty, errors.New("Project access denied")
	}
	var workspace delegationWorkspace
	if newChat {
		workspace, err = a.store.resolveDelegationWorkspace(ctx, project, request.WorkspaceID)
	} else {
		var directory string
		err = a.store.db.QueryRowContext(ctx, `SELECT directory FROM session_workspaces WHERE session_id=?`, chat.ID).Scan(&directory)
		if err == nil || errors.Is(err, sql.ErrNoRows) {
			workspace, err = a.store.delegationWorkspaceForDirectory(ctx, project, directory)
		}
		if err == nil && request.WorkspaceID != "" && request.WorkspaceID != workspace.ID {
			return empty, errors.New("Workspace does not match the existing conversation")
		}
	}
	if err != nil {
		if errors.Is(err, errDelegationWorktreeListing) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return empty, err
		}
		return empty, errDelegationWorkspaceUnavailable
	}
	workspaceInfo, err := os.Stat(workspace.Directory)
	if err != nil || !workspaceInfo.IsDir() {
		return empty, errDelegationWorkspaceUnavailable
	}
	options := chatmodel.CodexOptions{Model: request.Model, ReasoningEffort: request.Effort, ConfigOptions: request.ConfigOptions}
	acpScope := acpDelegationScope{project: project, directory: workspace.Directory}
	if !newChat {
		acpScope.conversation = chat.ID
	}
	permission := request.Permission
	var catalog chatmodel.PermissionCatalog
	if request.Backend != chatmodel.BackendAntigravity {
		catalog, err = a.permissionCatalogForDirectory(ctx, chat, workspace.Directory)
		if err != nil {
			return empty, errors.New("Remote permission discovery is unavailable")
		}
	}
	if request.Backend == chatmodel.BackendDSH {
		options, permission, err = a.prepareDSHDelegation(ctx, request.Project, workspace.Directory, options)
		if err != nil {
			return empty, err
		}
		if !newChat {
			if err := a.checkDSHDelegationContinuation(chat.ID, permission); err != nil {
				return empty, err
			}
		}
		if request.Permission != "" && request.Permission != permission {
			return empty, errors.New("Delegation must use the target project default permission mode")
		}
		catalog.Default, catalog.Current = permission, permission
		if permission == "" {
			catalog.Modes = append(catalog.Modes, chatmodel.PermissionMode{ID: "", Available: true})
		}
	}
	if request.Backend == chatmodel.BackendAntigravity {
		if request.Permission != "" {
			return empty, errors.New("Antigravity delegation does not accept permission_mode; use its Agent configuration")
		}
		if err := a.acpDelegationAvailable(request.Backend); err != nil {
			return empty, err
		}
		if err := a.prepareACPDelegation(ctx, request, acpScope); err != nil {
			return empty, err
		}
		options.ConfigOptions = request.ConfigOptions
		permission = ""
	} else {
		if permission == "" {
			// 普通远端续接沿用会话当前模式，MCP 委派则使用项目默认模式。
			permission = catalog.Current
			if request.OriginTurn != "" || permission == "" {
				permission = catalog.Default
			}
		}
		if err := catalog.Validate(permission); err != nil {
			return empty, err
		}
	}
	var workScope remoteWorkDelegationState
	if request.WorkDelegationScope != "" {
		workScope, err = a.remoteWorkDelegationState(ctx, peer, identity, request)
		if err != nil || workScope.Digest != request.WorkDelegationScope {
			return empty, errAgentWorkRevision
		}
	}
	// A stopping or updating server starts no turn. Say so before creating a
	// conversation that would stay behind empty.
	if err := a.turnStartRefusal(); err != nil {
		return empty, err
	}
	authorizeStart := func(ctx context.Context, existing, inspectIdlePolicy bool) error {
		if request.WorkDelegationScope != "" {
			current, err := a.remoteWorkDelegationState(ctx, peer, identity, request)
			if err != nil || current.Digest != workScope.Digest {
				return errAgentWorkRevision
			}
		}
		if err := authorizeWrite(ctx); err != nil {
			return err
		}
		if !a.store.CanCreateChat(identity.User.ID, request.Project) {
			return errors.New("Project does not allow creating agent conversations")
		}
		if !a.enabled(request.Backend) {
			return errors.New("Selected agent is unavailable")
		}
		if err := a.checkDSHDelegationMessages(request.Backend, messageScoped); err != nil {
			return err
		}
		if request.Backend == chatmodel.BackendDSH {
			_, currentPermission, err := a.prepareDSHDelegation(ctx, request.Project, workspace.Directory, options)
			if err != nil {
				return err
			}
			if currentPermission != permission {
				return errors.New("The target project Agent permission mode changed")
			}
			if existing {
				current, ok := a.store.getSession(chat.ID)
				if !ok {
					return errDelegationWorkspaceUnavailable
				}
				if err := a.preflightDSHDelegationContinuation(ctx, current, workspace.Directory, inspectIdlePolicy); err != nil {
					return err
				}
			}
		}
		if request.Backend == chatmodel.BackendAntigravity {
			if err := a.acpDelegationAvailable(request.Backend); err != nil {
				return err
			}
			scope := acpDelegationScope{project: project, workspaceID: workspace.ID, directory: workspace.Directory}
			if existing {
				current, ok := a.store.getSession(chat.ID)
				if !ok || current.ProjectID != project.ID || current.Backend != request.Backend {
					return errors.New("Agent configuration conversation changed")
				}
				scope.conversation = chat.ID
			}
			if err := a.prepareACPDelegation(ctx, request, scope); err != nil {
				return err
			}
		}
		if existing && !a.store.CanControlChat(identity.User.ID, chat.ID) {
			return errors.New("Remote conversation is read-only")
		}
		return nil
	}
	checkWorkspace := func(ctx context.Context) error {
		current, err := a.store.Project(request.Project)
		if err != nil {
			return errDelegationWorkspaceUnavailable
		}
		registered, err := a.store.delegationWorkspaceForDirectory(ctx, current, workspace.Directory)
		if err != nil || registered.ID != workspace.ID || registered.Directory != workspace.Directory {
			return errDelegationWorkspaceUnavailable
		}
		info, err := os.Stat(registered.Directory)
		if err != nil || !os.SameFile(workspaceInfo, info) {
			return errDelegationWorkspaceUnavailable
		}
		return nil
	}
	if err := checkWorkspace(ctx); err != nil {
		return empty, err
	}
	if err := authorizeStart(ctx, !newChat, true); err != nil {
		return empty, err
	}
	task := remoteAgentTask{ID: chatmodel.NewID(), RequestID: request.RequestID, Conversation: chat.ID, WorkspaceID: workspace.ID, Project: chat.ProjectID, ProjectName: project.Name, Backend: chat.Backend, Model: request.Model, Effort: request.Effort, ConfigOptions: request.ConfigOptions, Status: "running", UpdatedAt: time.Now().UnixMilli()}
	task.ParentReview, task.AttentionBridge = request.ParentReview, request.AttentionBridge
	if request.Operation == federationAgentCollaborativeDelegate || request.Operation == federationAgentWorkspaceDelegate || (isDSHFederationDelegation(request.Operation) || isACPFederationDelegation(request.Operation)) && request.OriginTurn != "" {
		task.CollaborationTurn = request.OriginTurn
	}
	if request.WorkShare != nil {
		task.CollaborationTurn = ""
	}
	if unstarted != nil {
		task.ID = unstarted.ID
	}
	priorAbsent = false // 持久化尝试失败不能证明任务未提交。
	if err := a.store.saveFederationAgentTaskAdmission(ctx, peer.ID, identity.User.SourceUserID, request, key, chat, workspace.Directory, task, newChat, unstarted != nil); err != nil {
		return empty, err
	}
	taskForRun := task
	started := func(turnID string) {
		task.TurnID, taskForRun.TurnID = turnID, turnID
		body, _ := json.Marshal(task)
		_, _ = a.store.db.Exec(`UPDATE federation_agent_tasks SET body=? WHERE id=? AND state='running'`, string(body), task.ID)
	}
	completed := func(result agent.AgentResult, runErr error) {
		task := a.store.finishedAgentTask(taskForRun, result, runErr)
		body, _ := json.Marshal(task)
		_, _ = a.store.db.Exec(`UPDATE federation_agent_tasks SET state=?,body=? WHERE id=?`, task.Status, string(body), task.ID)
		a.store.changes.publish(changeNavigation)
	}
	input := messageInput{userID: identity.User.ID, Message: prompt, PermissionMode: permission, allowGoalControl: true, agentStarted: started, agentFinished: completed}
	if request.OriginTurn != "" && chatmodel.ParseSlashCommand(request.Message) == nil {
		input.agentTaskMessages = &agentTaskMessageScope{
			task: task.ID, peer: peer.ID, peerGeneration: peer.generation, subject: source.ID, parent: request.OriginChat, user: identity.User.ID,
			sourceRef: source.SourceRef, sourceCheckedAt: checked.UnixMilli(), sourceExpiresAt: checked.UnixMilli() + source.Remaining,
			collaborationTurn: task.CollaborationTurn, attentionBridge: task.AttentionBridge,
		}
		if request.WorkMandateSource != nil {
			input.agentTaskMessages.remoteMandate = &workMandateSource{*request.WorkMandateSource, request.OriginTurn}
		}
		if task.AttentionBridge {
			input.agentTaskMessages.attentionTurn = request.OriginTurn
		}
	}
	if request.WorkShare != nil {
		input.agentTaskMessages.structuredWork = true
		input.agentTaskMessages.collaborationTurn = ""
		input.checkTurnCommit = func(tx *sql.Tx, turn chatmodel.Turn) error {
			if request.WorkDelegationScope != "" {
				if err := workScope.check(ctx, a, tx, identity.User.ID, request.Backend); err != nil {
					return err
				}
			}
			if err := a.store.checkAgentTaskMessageChildSource(ctx, tx, *input.agentTaskMessages); err != nil {
				return err
			}
			if err := checkRemoteReworkTarget(ctx, tx, peer.ID, source.ID, identity.User.ID, request); err != nil {
				return err
			}
			return bindRemoteWorkCopy(ctx, tx, task, turn.ID)
		}
	}
	if request.WorkMandateSource != nil {
		cleanup := randomToken()
		task.CleanupRef, taskForRun.CleanupRef = cleanup, cleanup
		priorCommit := input.checkTurnCommit
		input.checkTurnCommit = func(tx *sql.Tx, turn chatmodel.Turn) error {
			if priorCommit != nil {
				if err := priorCommit(tx, turn); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO agent_work_mandate_remote_cleanup VALUES(?,?,?,?,?,?,?,?)`, cleanup, peer.ID, peer.generation, source.ID, request.OriginChat, task.ID, turn.ID, chat.ID); err != nil {
				return err
			}
			bound := task
			bound.TurnID = turn.ID
			body, _ := json.Marshal(bound)
			_, err := tx.ExecContext(ctx, `UPDATE federation_agent_tasks SET body=? WHERE id=? AND peer_id=? AND subject=? AND origin_chat=?`, string(body), task.ID, peer.ID, source.ID, request.OriginChat)
			return err
		}
	}
	err = authorizeStart(ctx, true, true)
	if err == nil {
		guard := federationDelegationGuard(func(ctx context.Context, directory string) error {
			var pinned string
			if directory != workspace.Directory || a.store.db.QueryRowContext(ctx, `SELECT directory FROM session_workspaces WHERE session_id=?`, chat.ID).Scan(&pinned) != nil || pinned != workspace.Directory {
				return errDelegationWorkspaceUnavailable
			}
			if err := checkWorkspace(ctx); err != nil {
				return err
			}
			return authorizeStart(ctx, true, false)
		})
		// The accepted turn outlives the signed HTTP exchange.
		runContext := context.WithValue(context.Background(), federationDelegationGuardKey{}, guard)
		err = a.startTurnWithContext(runContext, chat, input, options, nil)
	}
	if err != nil {
		// No turn began: the receipt keeps an empty turn_id, which lets the
		// same request_id run again instead of replaying this refusal forever.
		task.Status, task.Error = "failed", chatmodel.Clip(err.Error(), 4096)
		body, _ := json.Marshal(task)
		_, _ = a.store.db.Exec(`UPDATE federation_agent_tasks SET state=?,body=? WHERE id=?`, task.Status, string(body), task.ID)
	}
	return task, nil
}

type federationDelegationGuardKey struct{}
type federationDelegationGuard func(ctx context.Context, directory string) error

// Admit the task and pin its directory together. Older conversations did not
// pin the project directory; their first new execution pins the resolved root.
func (s *Store) saveFederationAgentTaskAdmission(ctx context.Context, peer, subject string, request federationAgentPayload, fingerprint string, chat chatmodel.Session, directory string, task remoteAgentTask, newChat, retry bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkRemoteReworkTarget(ctx, tx, peer, subject, chat.UserID, request); err != nil {
		return err
	}
	if newChat {
		if err := insertSession(tx, chat); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO session_workspaces(session_id,directory) VALUES(?,?) ON CONFLICT(session_id) DO NOTHING`, chat.ID, directory); err != nil {
		return err
	}
	var pinned string
	if err := tx.QueryRowContext(ctx, `SELECT directory FROM session_workspaces WHERE session_id=?`, chat.ID).Scan(&pinned); err != nil || pinned != directory {
		return errDelegationWorkspaceUnavailable
	}
	body, _ := json.Marshal(task)
	if retry {
		_, err = tx.ExecContext(ctx, `UPDATE federation_agent_tasks SET origin_turn=?,state=?,body=? WHERE id=?`, request.OriginTurn, task.Status, string(body), task.ID)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO federation_agent_tasks VALUES(?,?,?,?,?,?,?,?,?,?,?)`, task.ID, peer, subject, request.OriginChat, request.OriginTurn, request.RequestID, fingerprint, chat.ID, task.Status, string(body), task.UpdatedAt)
	}
	if err != nil {
		return err
	}
	if err := saveRemoteWorkCopy(ctx, tx, peer, subject, chat.UserID, request, task); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if newChat {
		s.changes.publish(changeNavigation)
	}
	return nil
}

// turnStartRefusal reports why no turn can start on this server right now.
func (a *App) turnStartRefusal() error {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	if a.closing {
		return fmt.Errorf("agent service is stopping")
	}
	if a.updating {
		return ErrUpdateInProgress
	}
	return nil
}

// awaitFederationAgentTask answers a task query, holding it open while the
// task runs for as long as the caller asked. Access is checked on every look.
func (a *App) awaitFederationAgentTask(ctx context.Context, peer, subject, user string, request federationAgentPayload, authorizeWrite func() error) (remoteAgentTask, error) {
	maxWait := federationAgentWaitSeconds
	if peer == localAgentServer {
		maxWait = federationAgentClientWaitSeconds
	}
	deadline := time.Now().Add(time.Duration(min(max(request.Wait, 0), maxWait)) * time.Second)
	for {
		task, err := a.federationAgentTask(peer, subject, user, request, authorizeWrite)
		if err != nil || task.Status != "running" || !time.Now().Before(deadline) {
			return task, err
		}
		// Cancellation is requested once; the wait then observes its effect.
		request.Operation = "task"
		select {
		case <-ctx.Done():
			return task, nil
		case <-a.shutdown:
			return task, nil
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// 本机和跨服 Worker 都以连接器实际结算的应用回合为准。清理未核实时，
// 即使调用已返回或收到取消错误，也不能据此证明原生执行已经停止。
func (s *Store) finishedAgentTask(task remoteAgentTask, result agent.AgentResult, runErr error) remoteAgentTask {
	turn, ok := s.runtimeTurn(task.Conversation)
	task.Status, task.UpdatedAt = "interrupted", time.Now().UnixMilli()
	if ok && turn.ID == task.TurnID && delegationTaskTerminal(string(turn.Status)) {
		task.Status = string(turn.Status)
	}
	if task.Status == "completed" && runErr != nil {
		task.Status = "failed"
	}
	if task.Status == "completed" {
		text := remoteAgentFinalText(result)
		task.Text, task.Truncated = chatmodel.Clip(text, 64<<10), len(text) > 64<<10
	} else if task.Status == "interrupted" {
		task.Error = "Agent task interrupted; verify execution and cleanup before retrying"
	} else if runErr != nil {
		task.Error = chatmodel.Clip(runErr.Error(), 4096)
	}
	if result.Model != "" {
		task.Model = result.Model
	}
	if result.ReasoningEffort != "" {
		task.Effort = result.ReasoningEffort
	}
	return task
}

// Match the completed-answer boundary used by the Web transcript: explicit
// final_answer messages win; older providers may only have unphased text after
// the last real tool/thought. Child task updates are independent of that answer.
// AgentResult.Text concatenates commentary as well, so it is only a fallback
// for runners which supply no normalized transcript at all.
func remoteAgentFinalText(result agent.AgentResult) string {
	if len(result.Parts) == 0 {
		return result.Text
	}
	lastUser, lastActivity := -1, -1
	for i, part := range result.Parts {
		if part.Role == "user" {
			lastUser, lastActivity = i, i
		}
		if (part.Kind == "tool_use" || part.Kind == "tool_result" || part.Kind == "thinking") &&
			!(part.Native != nil && part.Native.Kind == "task" || part.Tool != nil && part.Tool.Kind == "task") {
			lastActivity = i
		}
	}
	final := []chatmodel.Part{}
	for i, part := range result.Parts {
		if i > lastUser && part.Role == "assistant" && part.Kind == "text" && part.Phase == "final_answer" && strings.TrimSpace(part.Text) != "" {
			final = append(final, part)
		}
	}
	if len(final) == 0 {
		for i, part := range result.Parts {
			if i > lastActivity && part.Role == "assistant" && part.Kind == "text" && part.Phase == "" && strings.TrimSpace(part.Text) != "" {
				final = append(final, part)
			}
		}
	}
	var text strings.Builder
	previousID := ""
	for _, part := range final {
		if text.Len() > 0 && (part.ID == "" || part.ID != previousID) {
			text.WriteString("\n\n")
		}
		text.WriteString(part.Text)
		previousID = part.ID
	}
	return text.String()
}

func (s *Store) isRemoteDelegatedChat(chat string) bool {
	var delegated bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM federation_agent_tasks WHERE chat_id=? AND peer_id<>?)`, chat, localAgentServer).Scan(&delegated)
	return err != nil || delegated
}

func (a *App) remoteConversationAllowed(peer, subject, user, origin, chat string) bool {
	var found bool
	err := a.store.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM federation_agent_tasks WHERE peer_id=? AND subject=? AND origin_chat=? AND chat_id=?)`, peer, subject, origin, chat).Scan(&found)
	return err == nil && found && a.store.CanAccessChat(user, chat)
}

// 动态静止事实仅用于本次读取；终态及取消请求本身都不证明进程已退出。
func (a *App) workExecutionQuiescent(task remoteAgentTask) bool {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	return a.workExecutionQuiescentLocked(task)
}

func (a *App) workExecutionQuiescentLocked(task remoteAgentTask) bool {
	if !delegationTaskTerminal(task.Status) || task.Status == "interrupted" {
		return false
	}
	var project string
	if err := a.store.db.QueryRow(`SELECT project_id FROM sessions WHERE id=?`, task.Conversation).Scan(&project); err != nil {
		return false
	}
	controlledChats := map[string]bool{}
	for chat := range a.activeTurns {
		controlledChats[chat] = true
	}
	for chat, retiring := range a.retiringTurns {
		if len(retiring) > 0 {
			controlledChats[chat] = true
		}
	}
	for chat := range a.workRecoveryQueuedChats() {
		controlledChats[chat] = true
	}
	for chat := range controlledChats {
		if chat == task.Conversation {
			return false
		}
		var activeProject string
		if err := a.store.db.QueryRow(`SELECT project_id FROM sessions WHERE id=?`, chat).Scan(&activeProject); err != nil || activeProject == project {
			return false
		}
	}
	return true
}

func (a *App) federationAgentTask(peer, subject, user string, request federationAgentPayload, authorizeWrite func() error) (task remoteAgentTask, resultErr error) {
	var body, parentTurn string
	err := a.store.db.QueryRow(`SELECT body,origin_turn FROM federation_agent_tasks WHERE id=? AND peer_id=? AND subject=? AND origin_chat=?`, request.TaskID, peer, subject, request.OriginChat).Scan(&body, &parentTurn)
	if errors.Is(err, sql.ErrNoRows) {
		return remoteAgentTask{}, errRemoteTaskAccess
	}
	if err != nil {
		return remoteAgentTask{}, err
	}
	if err := json.Unmarshal([]byte(body), &task); err != nil {
		return remoteAgentTask{}, err
	}
	allowed, err := a.store.chatPermission(user, task.Conversation, false)
	if err != nil {
		return remoteAgentTask{}, err
	}
	if !allowed {
		return remoteAgentTask{}, errRemoteTaskAccess
	}
	// 所有成功返回（含已经持久化的终态）都重新核实实际退出，绝不复用旧正文中的运行时标志。
	defer func() {
		task.ExecutionQuiescent = resultErr == nil && a.workExecutionQuiescent(task)
		a.setWorkMandateTaskStopCause(&task)
	}()
	if request.ExpectedTurnID != "" && task.TurnID != request.ExpectedTurnID {
		return task, errDelegationExecutionChanged
	}
	if task.Status != "running" {
		return task, nil
	}
	chat, ok := a.store.getSession(task.Conversation)
	if !ok {
		return task, errors.New("Remote conversation unavailable")
	}
	if request.Operation == "cancel" {
		err := func() error {
			a.turnMu.Lock()
			defer a.turnMu.Unlock()
			if err := authorizeWrite(); err != nil {
				return err
			}
			if !a.store.CanControlChat(user, chat.ID) {
				return errors.New("Remote task is read-only")
			}
			// Re-read the durable target while holding the cancellation lock. An old
			// receipt must not stop a replacement control even in the same chat.
			var exact remoteAgentTask
			var currentBody string
			if err := a.store.db.QueryRow(`SELECT body FROM federation_agent_tasks WHERE id=? AND peer_id=? AND subject=? AND origin_chat=?`, request.TaskID, peer, subject, request.OriginChat).Scan(&currentBody); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(currentBody), &exact); err != nil {
				return err
			}
			if exact.ID != task.ID || exact.TurnID != task.TurnID || request.ExpectedTurnID != "" && exact.TurnID != request.ExpectedTurnID {
				return errDelegationExecutionChanged
			}
			if control := a.activeTurns[chat.ID]; control != nil {
				if control.id != exact.TurnID {
					if request.ExpectedTurnID == "" && request.WorkMandateSource == nil {
						return nil // Legacy callers project this orphan as interrupted below.
					}
					return errDelegationExecutionChanged
				}
				if err := a.store.recordWorkMandateTurnCause(chat.ID, exact.TurnID, "agent_stop"); err != nil {
					return err
				}
				control.cancel()
			}
			return nil
		}()
		if err != nil {
			return task, err
		}
	}
	a.liveMu.Lock()
	turn, running := a.live[chat.ID]
	task.ExecutionWaiting = running && turn.ID == task.TurnID && a.workWaiting[chat.ID] == task.TurnID
	turn = a.projectApprovalLocked(chat.ID, user, turn)
	if running && turn.ID == task.TurnID && turn.PendingApproval != nil && request.OriginTurn != "" {
		pending := a.approvals[turn.PendingApproval.ID]
		if pending != nil && pending.review != nil && pending.review.turn == request.OriginTurn && pending.review.peer == peer && pending.request.ReviewState == "parent" {
			pending.reviewChecked = time.Now()
		}
	}
	a.liveMu.Unlock()
	if running && turn.ID == task.TurnID {
		task.Text = ""
		task.Progress, task.UpdatedAt, task.Approval, task.TurnID = chatmodel.Clip(turn.Reply, 64<<10), time.Now().UnixMilli(), turn.PendingApproval, turn.ID
		task.Truncated = len(turn.Reply) > 64<<10
		if task.Approval != nil {
			task.Status = "awaiting_approval"
		}
	} else if running || !a.turnRunning(chat.ID) {
		var latestBody, state string
		if err := a.store.db.QueryRow(`SELECT state,body FROM federation_agent_tasks WHERE id=?`, task.ID).Scan(&state, &latestBody); err != nil {
			return task, err
		}
		if state != "running" {
			if err := json.Unmarshal([]byte(latestBody), &task); err != nil {
				return task, err
			}
			return task, nil
		}
		// Native transcript is authoritative. A crash can interrupt a task
		// before its completion receipt is saved; never report it as running forever.
		task.Status, task.Error = "interrupted", "Agent task interrupted; inspect history before retrying"
		body, _ := json.Marshal(task)
		_, _ = a.store.db.Exec(`UPDATE federation_agent_tasks SET state=?,body=? WHERE id=? AND state='running'`, task.Status, string(body), task.ID)
	}
	if task.AttentionBridge && delegationTaskPending(task.Status) {
		// 协商标志是持久能力；当前答复资格必须另外核实原 Worker grant 与原来源代际。
		grant, err := a.attentionWorkerGrant(task.Conversation, task.TurnID)
		if err == nil && grant.messageTask.peer == peer && grant.messageTask.task == task.ID &&
			chatmodel.ValidID(parentTurn) && grant.messageTask.attentionTurn == parentTurn && grant.messageTask.collaborationTurn == task.CollaborationTurn {
			_, err = a.agentTaskMessageSession(grant)
			task.AttentionActive = err == nil
		}
	}
	return task, nil
}

func (a *App) federationAgentConversations(peer, subject, user string, request federationAgentPayload) (any, error) {
	limit := request.Limit
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := a.store.db.Query(`SELECT t.chat_id,MAX(t.created_at) AS stamp FROM federation_agent_tasks t JOIN sessions s ON s.id=t.chat_id WHERE t.peer_id=? AND t.subject=? AND t.origin_chat=? AND (?='' OR s.project_id=?) AND (?='' OR t.chat_id<?) GROUP BY t.chat_id ORDER BY t.chat_id DESC LIMIT ?`, peer, subject, request.OriginChat, request.Project, request.Project, request.Before, request.Before, limit+1)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		var stamp int64
		if err := rows.Scan(&id, &stamp); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	more := len(ids) > limit
	if more {
		ids = ids[:limit]
	}
	items := []map[string]any{}
	for _, id := range ids {
		if !a.store.CanAccessChat(user, id) {
			continue
		}
		chat, ok := a.store.getSession(id)
		if ok {
			items = append(items, map[string]any{"conversation_id": chat.ID, "project_id": chat.ProjectID, "agent": chat.Backend, "title": chat.Title, "status": chat.Status, "updated_at": chat.UpdatedAt, "can_control": a.store.CanControlChat(user, id)})
		}
	}
	next := ""
	if more {
		next = ids[len(ids)-1]
	}
	return map[string]any{"conversations": items, "next": next}, nil
}

func (a *App) federationAgentHistory(ctx context.Context, peer, subject, user string, request federationAgentPayload) (any, error) {
	if !a.remoteConversationAllowed(peer, subject, user, request.OriginChat, request.Conversation) {
		return nil, errors.New("Remote conversation access denied")
	}
	chat, ok := a.store.getContext(ctx, request.Conversation)
	if !ok {
		return nil, errors.New("Remote conversation unavailable")
	}
	limit := request.Limit
	if limit <= 0 || limit > 8 {
		limit = 8
	}
	var err error
	native := strings.HasPrefix(request.Before, "native-") || request.Before == "" && chat.History != nil && chat.History.Native
	if native {
		// Page native history directly from the first request. Slicing the
		// newest cached window would produce intermediate after-* cursors
		// whose anchors can leave that window as the conversation grows.
		chat, err = a.store.codexHistoryPageWithLimit(ctx, chat, request.Before, limit)
	} else {
		chat, err = historyPage(a.snapshot(chat), request.Before)
	}
	if err != nil {
		return nil, err
	}
	if chat.History != nil && chat.History.Error != "" {
		return nil, errors.New("Remote native history is unavailable")
	}
	start := max(0, len(chat.Turns)-limit)
	if native {
		// The native reader applied the limit already, and may exceed it to keep
		// one response whole. Its cursor continues after everything it returned;
		// an after-* cursor from here would be read against the wrong window.
		start = 0
	}
	next := ""
	if chat.History != nil && chat.History.HasMore {
		next = chat.History.Before
	}
	if start > 0 {
		next = "after-" + historyCursor(chat.ID, chat.Turns[start-1])
	}
	items := []map[string]any{}
	for _, turn := range chat.Turns[start:] {
		messages := []map[string]string{}
		budget, truncated := 8192, false
		for _, part := range chat.Transcript.Parts[turn.PartStart:turn.PartEnd] {
			if part.Kind != "text" || part.Role != "user" && part.Role != "assistant" {
				continue
			}
			if budget <= 0 {
				truncated = truncated || part.Text != ""
				continue
			}
			text := chatmodel.Clip(part.Text, budget)
			if len(part.Text) > budget {
				truncated = true
			}
			budget -= len(text)
			if text != "" {
				messages = append(messages, map[string]string{"role": part.Role, "text": text})
			}
		}
		items = append(items, map[string]any{"id": turn.ID, "status": turn.Status, "model": turn.Model, "reasoning_effort": turn.ReasoningEffort, "messages": messages, "truncated": truncated})
	}
	return map[string]any{"conversation_id": chat.ID, "turns": items, "next": next}, nil
}

func (a *App) authorizeRemoteAgentSource(ctx context.Context, identity authIdentity, originChat string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if identity.User.SourceServerID != "" {
		return errors.New("Transitive remote agent delegation is not permitted")
	}
	if source, ok := ctx.Value(workMandateSourceKey{}).(workMandateSource); ok {
		if source.authority.UserID != identity.User.ID || source.authority.OriginChat != originChat {
			return os.ErrPermission
		}
		tx, err := a.store.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		return a.checkWorkMandateSourceTx(ctx, tx, source.authority, source.turn, source.turn == "")
	}
	// Recheck the original source login rather than trusting a captured User.
	current, err := a.store.authenticateHash(identity.TokenHash)
	if err != nil || current.User.ID != identity.User.ID || current.User.SourceServerID != "" {
		return errors.New("Source login is no longer active")
	}
	if originChat != "" && !a.store.CanControlChat(identity.User.ID, originChat) {
		return errors.New("Parent conversation access denied")
	}
	return nil
}

func validateRemoteAgentWorkspace(operation remoteAgentOperation) error {
	if operation.WorkMandateSource != nil || operation.ExpectedTurnID != "" {
		return errFederationDenied
	}
	if operation.WorkShare != nil || operation.WorkRework != nil {
		return errors.New("Shared work snapshots and rework are supplied by the host, not client arguments")
	}
	if operation.Work != nil && (operation.Operation != "delegate" || operation.Conversation != "" || operation.Collaboration != "") {
		return errors.New("Structured work requires a new child conversation without sibling messaging")
	}
	if len(operation.ConfigOptions) != 0 && (!isDynamicDelegationBackend(operation.Backend) || operation.Operation != "delegate" && operation.Operation != "config") {
		return errors.New("config_options is only accepted for a negotiated dynamic Agent delegation or config")
	}
	if operation.Backend == chatmodel.BackendAntigravity && (operation.Operation == "delegate" || operation.Operation == "config") && (operation.Model != "" || operation.Effort != "") {
		return errors.New("Antigravity delegation uses config_options; model and reasoning_effort must be empty")
	}
	if err := chatmodel.ValidateAgentConfigOptions(chatmodel.CodexOptions{ConfigOptions: operation.ConfigOptions}); err != nil {
		return err
	}
	if operation.Title != "" && (operation.Operation != "delegate" || !utf8.ValidString(operation.Title) || utf8.RuneCountInString(operation.Title) > 80) {
		return errors.New("title is only accepted for delegation and must contain at most 80 Unicode characters")
	}
	if operation.WorkspaceID != "" && (operation.Operation != "delegate" && operation.Operation != "config" || !validDelegationWorkspaceID(operation.WorkspaceID)) {
		return errors.New("workspace_id must identify a registered worktree and is only accepted for delegation or config")
	}
	return nil
}

func (a *App) probeRemoteWorkspaceSelection(ctx context.Context, identity authIdentity, peer FederationPeer, authorize func() error) error {
	ticket, err := a.federationIssueForSource(ctx, identity, peer.ID)
	if err != nil {
		return err
	}
	// v1 允许任意操作名称。仅发送该字段，旧端也能严格解码并验签。
	probe := federationAgentPayload{Operation: federationAgentWorkspaceCapability}
	answer, err := a.federationSendAuthorized(ctx, peer, federationMessage{Action: federationAgentAction, Value: ticket, Agent: &probe}, authorize)
	if err != nil {
		return fmt.Errorf("Could not verify remote delegation workspace support: %w", err)
	}
	if answer.Agent.Error == federationUnknownOperation && len(answer.Agent.Result) == 0 {
		return errRemoteWorkspaceUnsupported
	}
	if answer.Agent.Error != "" {
		return errors.New(answer.Agent.Error)
	}
	if string(answer.Agent.Result) != "true" {
		return errors.New("Invalid remote workspace capability response")
	}
	return nil
}

func (a *App) remoteAgent(ctx context.Context, identity authIdentity, originChat, originTurn string, operation remoteAgentOperation) (json.RawMessage, error) {
	return a.remoteAgentAuthorized(ctx, identity, originChat, originTurn, operation, nil)
}

// The optional turn authorization is host-supplied, never part of the user
// API or signed wire payload. It is checked with the actual operation, since
// a delegation (write) can turn into a task query (read) while waiting.
func (a *App) remoteAgentAuthorized(ctx context.Context, identity authIdentity, originChat, originTurn string, operation remoteAgentOperation, authorizeTurn func(string) error) (json.RawMessage, error) {
	switch operation.Operation {
	case federationAgentCollaborativeDelegate, federationAgentRecoverDelegate, federationAgentWorkspaceDelegate, federationAgentWorkspaceRecover, federationAgentWorkspaceCapability, federationDSHDelegate, federationDSHRecover, federationACPDelegate, federationACPRecover, "peer-list", "peer-send", "peer-inbox":
		return nil, errFederationDenied
	}
	hasAttentionFields := operation.AttentionID != "" || operation.AnswerRevision != 0 || operation.Option != 0 || operation.Text != "" || operation.Return
	if operation.Attention != nil || operation.AttentionBridge {
		return nil, errFederationDenied
	}
	if operation.Operation == "attention" {
		if authorizeTurn != nil {
			return nil, errFederationDenied
		}
	} else if hasAttentionFields {
		return nil, errFederationDenied
	}
	if err := validateRemoteAgentWorkspace(operation); err != nil {
		return nil, err
	}
	if operation.Recipient != nil || operation.Collaboration != "" && (authorizeTurn == nil || operation.Operation != "delegate" || !validAgentCollaborationLabel(operation.Collaboration)) {
		return nil, errFederationDenied
	}
	if err := a.authorizeRemoteAgentSource(ctx, identity, originChat); err != nil {
		return nil, err
	}
	if authorizeTurn != nil {
		if err := authorizeTurn(operation.Operation); err != nil {
			return nil, err
		}
	}
	if originChat == "" && operation.Operation != "servers" && operation.Operation != "projects" && operation.Operation != "agents" && operation.Operation != "permissions" && operation.Operation != "workspaces" && operation.Operation != federationDSHCapability && operation.Operation != federationACPCapability && operation.Operation != federationDynamicAgents && operation.Operation != federationACPAgents && operation.Operation != "config" && operation.Operation != "calls" {
		return nil, errors.New("Select a parent conversation before calling a remote agent")
	}
	if operation.Operation == "servers" {
		targets, err := a.store.federationTargets(identity)
		if err != nil {
			return nil, err
		}
		body, err := json.Marshal(targets)
		return body, err
	}
	if operation.Operation == "calls" {
		return a.remoteAgentCalls(ctx, identity.User.ID, originChat, originTurn == "")
	}
	if (operation.Operation == "send" || operation.Operation == "inbox") && authorizeTurn == nil {
		return nil, errors.New("Agent messages require the parent agent's active turn")
	}
	if operation.Operation == "attention" {
		in := agentAttentionRespond{Server: operation.Server, agentAttentionTarget: agentAttentionTarget{ID: operation.AttentionID, TaskID: operation.TaskID, TurnID: operation.TurnID}, AnswerRevision: operation.AnswerRevision, Option: operation.Option, Text: operation.Text, Return: operation.Return}
		value, err := a.respondAgentAttention(ctx, identity, originChat, nil, in)
		if err != nil {
			return nil, err
		}
		return json.Marshal(value)
	}
	if operation.Server == localAgentServer {
		return a.localAgentOperation(ctx, identity, originChat, originTurn, operation, authorizeTurn)
	}
	if operation.Work != nil && operation.remoteWork == nil {
		return nil, errors.New("Remote structured sharing requires the parent capability's explicit confirmation")
	}
	if operation.Operation == "delegate" && operation.Conversation != "" {
		var shared bool
		if err := a.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_assignments WHERE user_id=? AND origin_chat=? AND server=? AND conversation_id=?)`, identity.User.ID, originChat, operation.Server, operation.Conversation).Scan(&shared); err != nil {
			return nil, err
		}
		if shared {
			return nil, errors.New("A structured work conversation cannot be continued; start a new child")
		}
	}
	request := operation.federationAgentPayload
	if operation.remoteWork == nil || operation.remoteWork.incomplete {
		request.WorkChecksVersion = 0
		request.WorkDelegationScope = ""
	}
	if operation.remoteWork != nil && !operation.remoteWork.incomplete {
		share := operation.remoteWork.share
		request.WorkShare = &share
		request.WorkRework = operation.remoteWork.rework
	}
	var configErr error
	request.ConfigOptions, configErr = normalizeDelegationConfig(request.ConfigOptions)
	if configErr != nil {
		return nil, configErr
	}
	if len(request.ConfigOptions) != 0 && (!isDynamicDelegationBackend(request.Backend) || request.Operation != "delegate" && request.Operation != "config") {
		return nil, errors.New("Dynamic configuration requires a dynamic Agent delegation or catalog")
	}
	request.OriginChat, request.OriginTurn, request.Result, request.Error, request.Wait = originChat, originTurn, nil, "", 0
	request.ParentReview = false
	if (request.Operation == "review" || request.Operation == "approvals") && authorizeTurn == nil && (request.Review == nil || request.Review.Decision != "human") {
		return nil, errors.New("Parent review requires the parent agent's active turn")
	}
	// 只有从已授权的主 Agent 回合发出的委派才能开启子任务留言。
	if request.Operation == "delegate" && authorizeTurn == nil {
		request.OriginTurn = ""
	}
	if request.Operation == "delegate" && request.RequestID == "" {
		request.RequestID = chatmodel.NewID()
	}
	wantsCollaboration := request.Operation == "delegate" && operation.remoteWork == nil && authorizeTurn != nil && chatmodel.ValidID(originTurn) && chatmodel.ParseSlashCommand(request.Message) == nil
	if operation.Collaboration != "" && !wantsCollaboration {
		return nil, errors.New("An explicit collaboration group requires a peer-messaging delegation")
	}
	var reservation agentCollaborationReservation
	var unresolved bool
	if request.Operation == "delegate" {
		// Serialize every source-side path for this request ID, including
		// callers without a collaboration grant and optional legacy fallback.
		defer a.federationAgentLocks.lock("outgoing\n" + operation.Server + "\n" + identity.User.ID + "\n" + request.RequestID)()
		if !wantsCollaboration {
			var reserved bool
			if err := a.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM federation_agent_collaborators
				WHERE server_id=? AND user_id=? AND request_id=?)`, operation.Server, identity.User.ID, request.RequestID).Scan(&reserved); err != nil {
				return nil, err
			}
			if reserved {
				return nil, errors.New("This request ID belongs to a peer-messaging delegation; recover it from the parent agent")
			}
		}
	}
	if request.Operation == "delegate" && request.WorkspaceID != "" {
		request.Operation = federationAgentWorkspaceDelegate
	} else if wantsCollaboration {
		request.Operation = federationAgentCollaborativeDelegate
	}
	if request.Operation == "delegate" || isFederationCollaborationDelegate(request.Operation) || requiresFederationWorkspace(request.Operation) {
		switch request.Backend {
		case chatmodel.BackendDSH:
			request.Operation = federationDSHDelegate
		case chatmodel.BackendAntigravity:
			request.Operation = federationACPDelegate
		}
	}
	if operation.remoteWork != nil && operation.remoteWork.recoveryOnly {
		// 其他父回合的批准只允许恢复，不能在当前回合重新接纳执行。
		// 保留原始来源绑定。
		request.OriginTurn = operation.remoteWork.originTurn
		switch request.Operation {
		case federationDSHDelegate:
			request.Operation = federationDSHRecover
		case federationACPDelegate:
			request.Operation = federationACPRecover
		case federationAgentWorkspaceDelegate:
			request.Operation = federationAgentWorkspaceRecover
		default:
			request.Operation = federationAgentRecoverDelegate
		}
	}
	deadline := time.Now().Add(time.Duration(min(max(operation.WaitSeconds, 0), federationAgentClientWaitSeconds)) * time.Second)
	var workspacePeerGeneration string
	var reviewPeerGeneration string
	var attentionPeerGeneration string
	dynamicPeerGenerations := map[chatmodel.Backend]string{}
	var dynamicSendClaimed, dynamicSendCreated bool
	var known json.RawMessage
	failed := func(err error) (json.RawMessage, error) {
		if known != nil {
			// The task is recorded. A failed refresh must not lose its reference.
			return known, nil
		}
		return nil, err
	}
	// A fresh admission can be discarded when no send occurred, or when its
	// first verified reply explicitly rejects it. A later refusal cannot rule
	// out that an earlier unconfirmed send reached the target.
	defer func() {
		if reservation.created && !unresolved {
			_ = reservation.ad.release(context.Background(), a.store.db)
		}
	}()
	policyAudited := false
	for retried := false; ; {
		dynamicDelegating := isDynamicFederationDelegation(request.Operation)
		requiresWorkspace := requiresFederationWorkspace(request.Operation) || dynamicDelegating && request.WorkspaceID != ""
		negotiating := wantsCollaboration && (isFederationCollaborationDelegate(request.Operation) || requiresWorkspace || dynamicDelegating)
		delegating := request.Operation == "delegate" || isFederationRecovery(request.Operation) || negotiating || requiresWorkspace || dynamicDelegating
		if request.Operation == "task" {
			// The target holds the query open. Rounding up never polls in a spin.
			request.Wait = min(federationAgentWaitSeconds, int((max(time.Until(deadline), 0)+time.Second-1)/time.Second))
		}
		peer, err := federationPeer(a.store.db, operation.Server)
		if err != nil || !peer.allows(identity.User.ID) {
			return failed(errFederationDenied)
		}
		if request.Operation == "task" && request.OriginTurn != "" {
			preferences, err := a.store.DelegationPreferences(identity.User.ID)
			if authorizeTurn == nil || err != nil || !preferences.Allows("parent_review", peer.ID) {
				// 普通状态读取不续租已撤销的代审；目标的人工接管兜底仍可到期。
				request.OriginTurn = ""
			}
		}
		if peer.Transport == "" {
			return failed(errors.New("Configure a server control route before delegating agents"))
		}
		if delegating && operation.remoteWork != nil && peer.generation != operation.remoteWork.generation {
			return failed(errors.New("Remote work target configuration changed; recheck the approved share before retrying"))
		}
		authorizeExchange := func() error {
			current, err := federationPeer(a.store.db, peer.ID)
			if err != nil || current.generation != peer.generation || !current.allows(identity.User.ID) || authorizeTurn != nil && !a.federationCodeModeRoute(current, identity.User.ID) {
				return errFederationDenied
			}
			currentOperation := operationForAgentAuthorization(request.Operation)
			if requiresWorkspace || dynamicDelegating {
				currentOperation = "delegate"
			}
			if authorizeTurn == nil {
				return a.authorizeRemoteAgentSource(ctx, identity, originChat)
			}
			// 策略不能替代真实主回合、项目权限或当前 grant 的检查。
			if err := authorizeTurn(currentOperation); err != nil {
				return err
			}
			if request.Operation == "task" && request.OriginTurn != "" {
				// 编码之后策略若被撤销，不派发仍携带审核心跳的请求。
				if err := checkDelegationPolicy(a.store.db.QueryRow, identity.User.ID, "parent_review", peer.ID); err != nil {
					return err
				}
			}
			if operation.autoApproved && (currentOperation == "delegate" || currentOperation == "send") {
				if err := checkDelegationPolicy(a.store.db.QueryRow, identity.User.ID, currentOperation, peer.ID); err != nil {
					return err
				}
				if !policyAudited {
					title := "Delegate to a remote agent"
					if currentOperation == "send" {
						title = "Send a message to a delegated agent"
					}
					if err := a.recordDelegationPolicyAction(ctx, identity, originChat, originTurn, title); err != nil {
						return err
					}
					policyAudited = true
				}
				if err := authorizeTurn(currentOperation); err != nil {
					return err
				}
				current, err = federationPeer(a.store.db, peer.ID)
				if err != nil || current.generation != peer.generation || !a.federationCodeModeRoute(current, identity.User.ID) {
					return errFederationDenied
				}
				return checkDelegationPolicy(a.store.db.QueryRow, identity.User.ID, currentOperation, peer.ID)
			}
			return nil
		}
		probeBackend := dynamicDelegationBackend(request.Operation, request.Backend)
		if probeBackend != "" && dynamicPeerGenerations[probeBackend] != peer.generation {
			support, err := a.probeRemoteDynamicDelegation(ctx, identity, peer, probeBackend, authorizeExchange)
			if err != nil {
				return failed(err)
			}
			dynamicPeerGenerations[probeBackend] = peer.generation
			if request.Operation == dynamicDelegationCapability(probeBackend) {
				return json.Marshal(support)
			}
		}
		attentionEligible := negotiating || operation.remoteWork != nil && !operation.remoteWork.recoveryOnly &&
			authorizeTurn != nil && chatmodel.ValidID(originTurn) && request.OriginTurn == originTurn
		if delegating && attentionEligible && attentionPeerGeneration != peer.generation {
			request.AttentionBridge, err = a.negotiateAttention(ctx, identity, peer, authorizeExchange)
			if err != nil {
				return failed(err)
			}
			attentionPeerGeneration = peer.generation
		}
		if !attentionEligible {
			request.AttentionBridge = false
		}
		if delegating && wantsCollaboration && !isACPFederationDelegation(request.Operation) && reviewPeerGeneration != peer.generation {
			request.ParentReview = a.negotiateParentReview(ctx, identity, peer, authorizeExchange)
			reviewPeerGeneration = peer.generation
		}
		if request.ParentReview {
			preferences, err := a.store.DelegationPreferences(identity.User.ID)
			if err != nil || !preferences.Allows("parent_review", peer.ID) {
				request.ParentReview = false
			}
		}
		if requiresWorkspace && !dynamicDelegating && workspacePeerGeneration != peer.generation {
			if err := a.probeRemoteWorkspaceSelection(ctx, identity, peer, authorizeExchange); err != nil {
				return failed(err)
			}
			// 探测结果验签通过后才预留或派发任务。
			if err := authorizeExchange(); err != nil {
				return failed(err)
			}
			workspacePeerGeneration = peer.generation
		}
		if negotiating {
			if reservation.ad.request == "" {
				ad := newAgentCollaborationAdmission(identity, peer.ID, peer.generation, originChat, originTurn, request.RequestID, operation.Collaboration, request.Project, request.Backend)
				res, err := a.reserveRemoteAgentCollaboration(ctx, ad, federationDelegationFingerprint(request))
				if err != nil {
					return failed(err)
				}
				reservation = res
				unresolved = !res.created && res.taskID == ""
			}
			reservation.detached = reservation.detached || peer.generation != reservation.ad.generation || originTurn != reservation.ad.turn
			request.OriginTurn = reservation.ad.turn
			if reservation.taskID != "" || reservation.detached {
				request.Operation = federationAgentRecoverDelegate
				if dynamicDelegating {
					request.Operation = dynamicDelegationRecovery(request.Backend)
				} else if requiresWorkspace {
					request.Operation = federationAgentWorkspaceRecover
				}
			}
		}
		ticket, err := a.federationIssueForSource(ctx, identity, peer.ID)
		if err != nil {
			return failed(err)
		}
		if dynamicDelegating && !dynamicSendClaimed {
			if err := authorizeExchange(); err != nil {
				return failed(err)
			}
			dynamicSendCreated, err = a.reserveDSHFederationSend(ctx, identity, peer, request)
			if err != nil {
				return failed(err)
			}
			dynamicSendClaimed = true
			if !dynamicSendCreated {
				request.Operation = dynamicDelegationRecovery(request.Backend)
			}
		}
		var uncertain bool
		answer, err := a.federationSendTracked(ctx, peer, federationMessage{Action: federationAgentAction, Value: ticket, Agent: &request}, authorizeExchange, &uncertain)
		if err != nil {
			if dynamicDelegating {
				if dynamicSendCreated && !uncertain {
					a.releaseDSHFederationSend(identity, peer, request)
				}
				unresolved = unresolved || uncertain && negotiating
				return failed(fmt.Errorf("%s delegation was not confirmed; retry request_id %s for recovery only: %w", dynamicDelegationName(request.Backend), request.RequestID, err))
			}
			if !uncertain || !delegating || isFederationRecovery(request.Operation) {
				return failed(err)
			}
			if negotiating {
				unresolved = true
			}
			// The target may have started the task without its answer arriving.
			// The same request_id returns that task instead of running it again.
			if !retried && ctx.Err() == nil {
				retried = true
				continue
			}
			return nil, fmt.Errorf("Remote server did not confirm the delegation. Retry with request_id %s to recover it without running the task twice", request.RequestID)
		}
		if answer.Agent.Error != "" {
			refusedWithoutReceipt := dynamicDelegating && dshFederationRejectedWithoutReceipt(*answer.Agent)
			if refusedWithoutReceipt && dynamicSendCreated && !unresolved && !isFederationRecovery(request.Operation) {
				a.releaseDSHFederationSend(identity, peer, request)
			}
			if len(answer.Agent.Result) != 0 && !refusedWithoutReceipt || answer.Agent.Error == federationResultTooLarge {
				unresolved = unresolved || negotiating
				if answer.Agent.Error == federationResultTooLarge && len(answer.Agent.Result) == 0 {
					return failed(errors.New(federationResultTooLarge))
				}
				return failed(errors.New("Invalid remote agent response"))
			}
			if answer.Agent.Error == federationUnknownOperation {
				if dynamicDelegating {
					if request.Backend == chatmodel.BackendAntigravity {
						return failed(errRemoteACPUnsupported)
					}
					return failed(errRemoteDSHUnsupported)
				}
				// Fallback is optional and only safe after a verified refusal,
				// never after an earlier unresolved send or for recovery only.
				if request.Operation == federationAgentCollaborativeDelegate && !unresolved && operation.Collaboration == "" {
					if err := reservation.ad.release(context.Background(), a.store.db); err != nil {
						return failed(err)
					}
					reservation = agentCollaborationReservation{}
					request.Operation, retried = "delegate", false
					continue
				}
				if requiresWorkspace || request.Operation == "workspaces" {
					return failed(errRemoteWorkspaceUnsupported)
				}
				if negotiating {
					return failed(errors.New("Remote server does not support the required peer-messaging operation"))
				}
				return failed(errFederationAgentUnknown)
			}
			if request.Operation == "task" {
				switch answer.Agent.Error {
				case errRemoteTaskAccess.Error():
					return failed(errRemoteTaskAccess)
				case errFederationDenied.Error():
					return failed(errFederationDenied)
				}
			}
			// A lookup finding no task does not rule out an earlier unknown
			// dispatch still in transit, so it does not clear unresolved.
			return failed(errors.New(answer.Agent.Error))
		}
		// A signed but malformed receipt does not prove nothing ran.
		unresolved = unresolved || negotiating
		if !json.Valid(answer.Agent.Result) {
			return failed(errors.New("Invalid remote agent response"))
		}
		if request.Operation == "config" {
			var catalog federationDelegationCatalog
			decodeErr := json.Unmarshal(answer.Agent.Result, &catalog)
			validSource := catalog.Source == "candidate"
			if request.Backend == chatmodel.BackendAntigravity {
				validSource = catalog.Source == "candidate" || catalog.Source == "unavailable" && len(catalog.ConfigOptions) == 0
			}
			if decodeErr != nil || !validSource || catalog.Scope == "" || catalog.ConfigOptions == nil || catalog.Capabilities != federationDelegationSupportFor(request.Backend, "").Capabilities || !equalDelegationConfig(catalog.Dependencies, request.ConfigOptions) {
				return failed(errors.New("Invalid remote Agent configuration catalog"))
			}
			catalog.PeerGeneration = peer.generation
			return json.Marshal(catalog)
		}
		var task remoteAgentTask
		if delegating || request.Operation == "task" || request.Operation == "cancel" {
			if err := json.Unmarshal(answer.Agent.Result, &task); err != nil || !chatmodel.ValidID(task.ID) || !chatmodel.ValidID(task.Conversation) ||
				task.WorkspaceID != "" && !validDelegationWorkspaceID(task.WorkspaceID) ||
				delegating && (dynamicDelegating && !equalDelegationConfig(task.ConfigOptions, request.ConfigOptions) || task.RequestID != request.RequestID || task.Project != request.Project || task.Backend != request.Backend || request.Conversation != "" && task.Conversation != request.Conversation || requiresWorkspace && task.WorkspaceID != request.WorkspaceID) ||
				!delegating && task.ID != request.TaskID {
				return failed(errors.New("Invalid remote task response"))
			}
			if delegating {
				if source, ok := ctx.Value(workMandateSourceKey{}).(workMandateSource); ok {
					if err := a.recordWorkMandateDelegationCleanup(context.WithoutCancel(ctx), source, peer, task); err != nil {
						return nil, err
					}
				}
				if err := a.recordRemoteAgentDelegation(identity, peer, request, task, reservation, operation.Title); err != nil {
					return nil, err
				}
				if err := a.bindRemoteAgentWork(identity, peer.ID, originChat, request.RequestID, operation.remoteWork, task); err != nil {
					return nil, err
				}
				// A task returned by a current peer may predate negotiation. Do
				// not call it collaborative or silently create a replacement.
				if operation.Collaboration != "" && task.CollaborationTurn == "" {
					return nil, errors.New("The prior remote task does not support the required peer-messaging group")
				}
			} else {
				a.updateRemoteAgentCall(identity.User.ID, peer.ID, task)
				if authorizeTurn == nil {
					var observationErr error
					if originTurn == "" {
						observationErr = a.recordManualDelegationObservation(ctx, identity.User.ID, originChat, peer.ID, task)
					} else {
						observationErr = a.store.recordDelegationObservation(ctx, identity.User.ID, originChat, peer.ID, task)
					}
					if observationErr != nil {
						return failed(observationErr)
					}
				}
			}
			if authorizeTurn != nil {
				a.saveFederationCodeModeSnapshot(ctx, originChat, originTurn, peer.ID, task)
			}
			authorizeReceipt := func() error {
				current, err := federationPeer(a.store.db, peer.ID)
				if err != nil || current.generation != peer.generation || !current.allows(identity.User.ID) || authorizeTurn != nil && !a.federationCodeModeRoute(current, identity.User.ID) {
					return errFederationDenied
				}
				if authorizeTurn != nil {
					// 执行已经接纳；读取其回执不是再次写入。
					return authorizeTurn("task")
				}
				return a.authorizeRemoteAgentSource(ctx, identity, originChat)
			}
			if !operation.singleTaskRead {
				// 报告可用性与已核实的执行状态相互独立。
				// 显式调用 work.reports 读取时仍返回刷新错误。
				grant := agentMCPGrant{identity: identity, chat: originChat, turn: originTurn}
				if source, ok := ctx.Value(workMandateSourceKey{}).(workMandateSource); ok {
					grant.mandate = &source.authority
					grant.turn = source.turn
				}
				_ = a.refreshRemoteWorkReports(ctx, grant, peer, task, authorizeReceipt)
			}
			if err := authorizeReceipt(); err != nil {
				return failed(err)
			}
		}
		if operation.singleTaskRead || task.Status != "running" || !time.Now().Before(deadline) || ctx.Err() != nil {
			return answer.Agent.Result, nil
		}
		// Only the task reference is needed from here on. The message and
		// context were delivered once; they are not signed and sent again.
		known = answer.Agent.Result
		request = federationAgentPayload{Operation: "task", OriginChat: originChat, OriginTurn: originTurn, TaskID: task.ID}
	}
}

func (a *App) saveRemoteAgentCall(user, peer, origin, request, message string, task remoteAgentTask, titles ...string) error {
	return saveRemoteAgentCall(a.store.db, user, peer, origin, request, message, task, titles...)
}

// 重试和状态刷新省略标题时保留已经保存的宿主元数据。
const remoteAgentCallBodyUpdate = `CASE WHEN COALESCE(json_extract(excluded.body,'$.title'),'')='' AND COALESCE(json_extract(federation_agent_calls.body,'$.title'),'')<>''
	THEN json_set(excluded.body,'$.title',json_extract(federation_agent_calls.body,'$.title')) ELSE excluded.body END`

func saveRemoteAgentCall(db interface {
	Exec(string, ...any) (sql.Result, error)
}, user, peer, origin, request, message string, task remoteAgentTask, titles ...string) error {
	var title string
	if len(titles) != 0 {
		title = titles[0]
	}
	if !utf8.ValidString(title) || utf8.RuneCountInString(title) > 80 {
		return errors.New("Task title must contain at most 80 Unicode characters")
	}
	body, _ := json.Marshal(remoteAgentCall{Server: peer, OriginChat: origin, RequestID: request, Message: chatmodel.Clip(message, 8192), Title: title, Task: task})
	result, err := db.Exec(`INSERT INTO federation_agent_calls
		SELECT ?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM sessions WHERE id=?)
		ON CONFLICT(user_id,peer_id,request_id) DO UPDATE SET body=`+remoteAgentCallBodyUpdate+`,updated_at=excluded.updated_at
		WHERE federation_agent_calls.origin_chat=excluded.origin_chat`, user, origin, peer, request, string(body), time.Now().UnixMilli(), origin)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return errors.New("The parent conversation is no longer available for this receipt")
	}
	return nil
}

func (a *App) updateRemoteAgentCall(user, peer string, task remoteAgentTask) {
	rows, err := a.store.db.Query(`SELECT request_id,origin_chat,COALESCE(json_extract(body,'$.message'),'') FROM federation_agent_calls WHERE user_id=? AND peer_id=? AND json_extract(body,'$.task.task_id')=?`, user, peer, task.ID)
	if err != nil {
		return
	}
	type call struct{ request, origin, message string }
	var calls []call
	for rows.Next() {
		var c call
		if rows.Scan(&c.request, &c.origin, &c.message) == nil {
			calls = append(calls, c)
		}
	}
	rows.Close()
	for _, c := range calls {
		_ = a.saveRemoteAgentCall(user, peer, c.origin, c.request, c.message, task)
	}
}

const recentAgentCallsLimit = 20

type remoteAgentCallPageCursor struct {
	active        bool
	updatedAt     int64
	peer, request string
}

type remoteAgentCallRow struct {
	call   remoteAgentCall
	active bool
}

func (a *App) remoteAgentCallPage(ctx context.Context, user, origin string, before *remoteAgentCallPageCursor, localOnly bool) ([]remoteAgentCallRow, error) {
	// 以本机任务账本为准：任务回执可能尚未更新，会话也可能已结束，
	// 但任务回调尚未持久化最终结果。
	query := `SELECT c.body,t.body,(COALESCE(t.state IN ('running','awaiting_approval'),0) OR EXISTS(
		SELECT 1 FROM agent_delegation_executions e WHERE e.user_id=c.user_id AND e.origin_chat=c.origin_chat
		AND e.peer_id=c.peer_id AND e.task_id=json_extract(c.body,'$.task.task_id') AND e.turn_id=json_extract(c.body,'$.task.turn_id')
		AND (e.query_issue<>'' OR e.stop_state IN ('requested','unconfirmed')
			OR (c.peer_id<>'local' AND json_extract(c.body,'$.task.status') IN ('running','awaiting_approval')))
	)) AS active_local,c.updated_at,c.peer_id,c.request_id
		FROM federation_agent_calls c LEFT JOIN federation_agent_tasks t
		ON c.peer_id=? AND t.peer_id=c.peer_id AND t.subject=c.user_id AND t.origin_chat=c.origin_chat AND t.request_id=c.request_id
		AND t.id=json_extract(c.body,'$.task.task_id') AND t.chat_id=json_extract(c.body,'$.task.conversation_id')
		WHERE c.user_id=? AND c.origin_chat=?`
	args := []any{localAgentServer, user, origin}
	if localOnly {
		query += ` AND c.peer_id='local' AND EXISTS(SELECT 1 FROM local_delegation_chats d
			WHERE d.chat_id=json_extract(c.body,'$.task.conversation_id') AND d.origin_chat=c.origin_chat AND d.user_id=c.user_id)`
	}
	if before.peer != "" {
		query += ` AND (active_local,c.updated_at,c.peer_id,c.request_id)<(?,?,?,?)`
		args = append(args, before.active, before.updatedAt, before.peer, before.request)
	}
	query += ` ORDER BY active_local DESC,c.updated_at DESC,c.peer_id DESC,c.request_id DESC LIMIT ?`
	rows, err := a.store.db.QueryContext(ctx, query, append(args, recentAgentCallsLimit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var calls []remoteAgentCallRow
	for rows.Next() {
		var body string
		var localTask sql.NullString
		if err := rows.Scan(&body, &localTask, &before.active, &before.updatedAt, &before.peer, &before.request); err != nil {
			return nil, err
		}
		var call remoteAgentCall
		if err := json.Unmarshal([]byte(body), &call); err != nil {
			return nil, err
		}
		if localTask.Valid {
			var task remoteAgentTask
			if err := json.Unmarshal([]byte(localTask.String), &task); err != nil {
				return nil, err
			}
			call.Task = task
		}
		calls = append(calls, remoteAgentCallRow{call, before.active})
	}
	return calls, rows.Err()
}

func clipRemoteAgentCall(call remoteAgentCall) remoteAgentCall {
	call.Task.Truncated = call.Task.Truncated || len(call.Task.Text) > 8192 || len(call.Task.Progress) > 8192
	call.Task.Text, call.Task.Progress = chatmodel.Clip(call.Task.Text, 8192), chatmodel.Clip(call.Task.Progress, 8192)
	return call
}

func (a *App) canDeleteLocalCallChat(user, parent string, call remoteAgentCall) bool {
	if call.Server != localAgentServer {
		return false
	}
	var bound bool
	err := a.store.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM local_delegation_chats WHERE chat_id=? AND origin_chat=? AND user_id=?)`, call.Task.Conversation, parent, user).Scan(&bound)
	if err != nil || !bound {
		return false
	}
	chat, ok := a.store.getSession(call.Task.Conversation)
	return ok && chat.OriginKind == localAgentOrigin && sessionCapabilities(chat, user, a.store.CanControlChat(user, chat.ID)).delete
}

// 即使近期调用都来自远端，共享父会话成员仍能清理自己的私有子会话。
func (a *App) localCallForCleanup(ctx context.Context, user, origin string) (remoteAgentCall, bool, error) {
	var before remoteAgentCallPageCursor
	for {
		stored, err := a.remoteAgentCallPage(ctx, user, origin, &before, true)
		if err != nil {
			return remoteAgentCall{}, false, err
		}
		for _, row := range stored {
			if a.canDeleteLocalCallChat(user, origin, row.call) {
				return row.call, true, nil
			}
		}
		if len(stored) < recentAgentCallsLimit {
			return remoteAgentCall{}, false, nil
		}
	}
}

func (a *App) remoteAgentCalls(ctx context.Context, user, origin string, includeHistory bool) (json.RawMessage, error) {
	items := []remoteAgentCall{}
	known := map[string]bool{}
	recent := 0
	hasDeletableChild := false
	var before remoteAgentCallPageCursor
	for recent < recentAgentCallsLimit {
		stored, err := a.remoteAgentCallPage(ctx, user, origin, &before, false)
		if err != nil {
			return nil, err
		}
		// The page has been closed so access checks can query the database.
		for _, row := range stored {
			call := row.call
			key := call.Server + ":" + call.Task.ID
			if known[key] || call.Server == localAgentServer && !a.store.CanAccessChat(user, call.Task.Conversation) {
				continue
			}
			known[key] = true
			items = append(items, clipRemoteAgentCall(call))
			if includeHistory && !hasDeletableChild {
				hasDeletableChild = a.canDeleteLocalCallChat(user, origin, call)
			}
			if !row.active {
				recent++
				if recent == recentAgentCallsLimit {
					break
				}
			}
		}
		if len(stored) < recentAgentCallsLimit {
			break
		}
	}
	if includeHistory {
		if !hasDeletableChild {
			call, found, err := a.localCallForCleanup(ctx, user, origin)
			if err != nil {
				return nil, err
			}
			key := call.Server + ":" + call.Task.ID
			if found && !known[key] {
				known[key] = true
				items = append(items, clipRemoteAgentCall(call))
			}
		}
		// A locally discovered session can have been run by another Spool data
		// directory. Its transcript is viewable here, but its capabilities are not.
		// Recover display snapshots only; never turn them into live MCP references.
		if chat, ok := a.store.getSession(origin); ok && chat.LocalSession {
			history, _ := a.store.remoteAgentHistory(chat)
			for _, call := range history {
				if recent == recentAgentCallsLimit {
					break
				}
				key := call.Server + ":" + call.Task.ID
				if !known[key] {
					known[key] = true
					items = append(items, call)
					recent++
				}
			}
		}
	}
	if err := a.projectDelegationExecutionIssues(ctx, user, origin, &items); err != nil {
		return nil, err
	}
	if err := a.projectAgentAttentions(ctx, user, origin, &items); err != nil {
		return nil, err
	}
	if err := a.store.decorateRemoteAgentCalls(ctx, user, origin, items); err != nil {
		return nil, err
	}
	if includeHistory {
		if err := a.projectWorkReports(ctx, user, origin, items); err != nil {
			return nil, err
		}
	}
	return json.Marshal(items)
}

func (a *App) federationAgentResponse(w http.ResponseWriter, r *http.Request, identity authIdentity) {
	var request remoteAgentOperation
	// A delegation carries a message and separate context, both JSON-escaped.
	if !decodeJSONLimit(w, r, &request, remoteAgentMaxBody) {
		return
	}
	result, err := a.remoteAgent(r.Context(), identity, request.OriginChat, "", request)
	if err != nil {
		apiError(w, http.StatusBadRequest, fmt.Sprint(err))
		return
	}
	apiJSON(w, http.StatusOK, result)
}
