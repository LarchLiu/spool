package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

const federationParentReviewCapability = "parent-review-capability"

func isParentReviewDelegation(operation string) bool {
	return operation == "delegate" || isFederationCollaborationDelegate(operation) || requiresFederationWorkspace(operation) || isDSHFederationDelegation(operation)
}

func (a *App) negotiateParentReview(ctx context.Context, identity authIdentity, peer FederationPeer, authorize func() error) bool {
	preferences, err := a.store.DelegationPreferences(identity.User.ID)
	if err != nil || !preferences.Allows("parent_review", peer.ID) {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ticket, err := a.federationIssueForSource(ctx, identity, peer.ID)
	if err != nil {
		return false
	}
	request := federationAgentPayload{Operation: federationParentReviewCapability}
	answer, err := a.federationSendTracked(probeCtx, peer, federationMessage{Action: federationAgentAction, Value: ticket, Agent: &request}, authorize, nil)
	return err == nil && answer.Agent != nil && answer.Agent.Error == "" && string(answer.Agent.Result) == "true"
}

func (a *App) receiveParentReview(ctx context.Context, peer, subject, user string, request federationAgentPayload, authorize func() error) (any, error) {
	if request.OriginTurn == "" {
		return nil, errFederationDenied
	}
	var body string
	err := a.store.db.QueryRowContext(ctx, `SELECT body FROM federation_agent_tasks WHERE id=? AND peer_id=? AND subject=? AND origin_chat=? AND origin_turn=?`, request.TaskID, peer, subject, request.OriginChat, request.OriginTurn).Scan(&body)
	var task remoteAgentTask
	if err != nil || json.Unmarshal([]byte(body), &task) != nil || !task.ParentReview {
		return nil, errFederationDenied
	}
	if request.Review == nil || request.Review.Decision != "human" {
		if !a.reviewableNativeTask(task) {
			return nil, errors.New("Native request requires human review")
		}
	}
	return a.resolveDelegationReview(ctx, task, request.OriginChat, request.OriginTurn, user, request.Review, request.Backend, authorize)
}

// 绑定来自宿主任务账本，不从子 Agent 的正文或模型参数取得身份。
type delegationReviewBinding struct {
	task, parent, turn, user, peer string
	grant                          agentMCPGrant
}

type delegationReviewInput struct {
	ID       string `json:"id"`
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
}

func (a *App) delegationReviewBinding(ctx context.Context, chat, turn string) (*delegationReviewBinding, bool) {
	scope, ok := ctx.Value(agentTaskMessagesKey{}).(agentTaskMessageScope)
	if !ok || scope.task == "" {
		return nil, false
	}
	var b delegationReviewBinding
	var body string
	err := a.store.db.QueryRowContext(ctx, `SELECT id,origin_chat,origin_turn,peer_id,body FROM federation_agent_tasks WHERE id=? AND chat_id=? AND state='running' AND json_extract(body,'$.turn_id')=?`, scope.task, chat, turn).Scan(&b.task, &b.parent, &b.turn, &b.peer, &body)
	if err != nil || b.parent != scope.parent || b.peer != scope.peer || b.turn == "" {
		return nil, false
	}
	b.user = scope.user
	if b.peer != localAgentServer {
		var task remoteAgentTask
		if json.Unmarshal([]byte(body), &task) != nil || !task.ParentReview {
			return nil, false
		}
	}
	return &b, true
}

func (a *App) parentReviewGrant(b *delegationReviewBinding) (agentMCPGrant, error) {
	a.agentMCP.mu.Lock()
	var grant agentMCPGrant
	for _, current := range a.agentMCP.grants {
		if current.chat == b.parent && current.turn == b.turn && current.identity.User.ID == b.user && current.messageTask == nil {
			grant = *current
			grant.steers = nil
			break
		}
	}
	a.agentMCP.mu.Unlock()
	if grant.token == "" {
		return grant, errors.New("The parent agent is no longer active")
	}
	if err := a.authorizeFederationCodeMode(grant, "review"); err != nil {
		return grant, err
	}
	preferences, err := a.store.DelegationPreferences(b.user)
	if err != nil || !preferences.Allows("parent_review", localAgentServer) {
		return grant, errors.New("Parent review is disabled")
	}
	return grant, nil
}

// 新文件尚未存在时解析最近的现有祖先，避免符号链接把路径带出任务目录。
func reviewResolvedPath(path string) (string, error) {
	remaining := []string{}
	for {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			for i := len(remaining) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, remaining[i])
			}
			return resolved, nil
		}
		if !os.IsNotExist(err) || filepath.Dir(path) == path {
			return "", err
		}
		// EvalSymlinks 的 ENOENT 也可能来自悬空链接；只有路径本身不存在才回退。
		if _, statErr := os.Lstat(path); statErr == nil {
			return "", err
		} else if !os.IsNotExist(statErr) {
			return "", statErr
		}
		remaining = append(remaining, filepath.Base(path))
		path = filepath.Dir(path)
	}
}

func (a *App) reviewableNativeRequest(chat string, request chatmodel.ApprovalRequest) bool {
	if len(request.ReviewPaths) == 0 || len(request.ReviewPaths) > 128 || request.Kind == "input" || request.Unavailable != "" || request.URL != "" || request.Schema != nil || request.JSONForm {
		return false
	}
	current, ok := a.store.getSession(chat)
	if !ok {
		return false
	}
	directory, err := a.store.sessionDirectory(current)
	if err != nil {
		return false
	}
	root, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return false
	}
	for _, path := range request.ReviewPaths {
		if strings.TrimSpace(path) == "" || strings.ContainsAny(path, "\x00*?[]") {
			return false
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(directory, path)
		}
		resolved, err := reviewResolvedPath(filepath.Clean(path))
		if err != nil {
			return false
		}
		relative, err := filepath.Rel(root, resolved)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return false
		}
		// 同时检查请求路径和解析结果：敏感目录中的链接和指向敏感目录的链接都保留人工审批。
		requested, err := filepath.Rel(directory, filepath.Clean(path))
		if err != nil || reviewSensitivePath(requested) || reviewSensitivePath(relative) {
			return false
		}
	}
	choice, err := request.Decision(chatmodel.ApprovalResponse{Decision: "allow"})
	return err == nil && choice.Kind == "approve"
}

func reviewSensitivePath(path string) bool {
	for _, part := range strings.Split(path, string(filepath.Separator)) {
		lower := strings.ToLower(part)
		switch lower {
		case ".git", ".ssh", ".aws", ".claude", ".codex", ".gemini", ".dsh", ".agents", "credentials.json":
			return true
		}
		if strings.HasPrefix(lower, ".env") {
			return true
		}
	}
	return false
}

func (a *App) prepareParentReview(ctx context.Context, chat, turn, actor string, request *chatmodel.ApprovalRequest) *delegationReviewBinding {
	b, ok := a.delegationReviewBinding(ctx, chat, turn)
	if !ok {
		return nil
	}
	request.ReviewState = "human"
	if actor != "" && actor != b.user || !a.reviewableNativeRequest(chat, *request) {
		request.ReviewReason = "This native request requires human review"
		return b
	}
	if b.peer == localAgentServer {
		grant, err := a.parentReviewGrant(b)
		if err != nil {
			return b
		}
		b.grant = grant
		if !a.store.CanControlChat(b.user, chat) {
			return b
		}
	}
	request.ReviewState, request.ReviewReason = "parent", ""
	return b
}

func (a *App) humanReviewLocked(pending *pendingApproval, reason string) {
	pending.request.ReviewState = "human"
	pending.request.ReviewReason = chatmodel.Clip(reason, 1024)
	turn := a.live[pending.chatID]
	if turn.ID == pending.turnID && turn.PendingApproval != nil && turn.PendingApproval.ID == pending.request.ID {
		copy := pending.request
		turn.PendingApproval = &copy
		a.live[pending.chatID] = turn
	}
}

func (a *App) refreshLocalParentReview(pending *pendingApproval) {
	if pending.review == nil {
		return
	}
	if pending.review.peer != localAgentServer {
		a.liveMu.Lock()
		changed := !pending.decided && pending.request.ReviewState == "parent" && time.Since(pending.reviewChecked) > 3*time.Minute
		if changed {
			a.humanReviewLocked(pending, "The remote reviewer is no longer reachable; human review is required")
		}
		a.liveMu.Unlock()
		if changed {
			a.enqueuePush(pushJob{chatID: pending.chatID, turnID: pending.turnID, approvalID: pending.request.ID, approvalActor: pending.actor, kind: "approval"})
		}
		return
	}
	_, err := a.parentReviewGrant(pending.review)
	if err == nil {
		return
	}
	a.liveMu.Lock()
	changed := !pending.decided && pending.request.ReviewState == "parent"
	if changed {
		a.humanReviewLocked(pending, "The parent agent is unavailable or parent review was disabled")
	}
	a.liveMu.Unlock()
	if changed {
		a.enqueuePush(pushJob{chatID: pending.chatID, turnID: pending.turnID, approvalID: pending.request.ID, approvalActor: pending.actor, kind: "approval"})
	}
}

func parentReviewRequest(request chatmodel.ApprovalRequest) chatmodel.ApprovalRequest {
	request.Fields, request.Schema, request.ReviewPaths = nil, nil, nil
	choices := []chatmodel.ApprovalDecision{}
	for _, choice := range request.Decisions {
		if choice.ID == "allow" && choice.Kind == "approve" || choice.ID == "deny" && choice.Kind == "deny" {
			choices = append(choices, choice)
		}
	}
	if len(request.Decisions) == 0 {
		choices = []chatmodel.ApprovalDecision{{ID: "allow", Label: "Allow once", Kind: "approve"}, {ID: "deny", Label: "Deny", Kind: "deny"}}
	}
	request.Decisions = choices
	return request
}

func (a *App) resolveDelegationReview(ctx context.Context, task remoteAgentTask, parent, turn, user string, input *delegationReviewInput, backend chatmodel.Backend, authorize func() error) (any, error) {
	if err := authorize(); err != nil {
		return nil, err
	}
	if !a.store.CanControlChat(user, task.Conversation) {
		return nil, errors.New("Delegated task is read-only")
	}
	a.liveMu.Lock()
	defer a.liveMu.Unlock()
	live := a.live[task.Conversation]
	if live.ID != task.TurnID || live.Status != chatmodel.StatusRunning || live.PendingApproval == nil {
		return nil, errors.New("No native approval is pending")
	}
	pending := a.approvals[live.PendingApproval.ID]
	if pending == nil || pending.decided || pending.ctx.Err() != nil || pending.review == nil || pending.review.task != task.ID || pending.review.parent != parent || pending.review.turn != turn || pending.review.user != user || pending.actor != "" && pending.actor != user || pending.request.ReviewState != "parent" {
		return nil, errors.New("This parent review is no longer pending")
	}
	if pending.review.peer == localAgentServer {
		parentLive := a.live[parent]
		if parentLive.ID != turn || parentLive.Status != chatmodel.StatusRunning || parentLive.UserID != user || !a.agentMCP.writesAllowed(pending.review.grant) {
			return nil, errors.New("The parent agent is no longer authorized")
		}
	}
	pending.reviewChecked = time.Now()
	if input == nil {
		return map[string]any{"task_id": task.ID, "approval": parentReviewRequest(pending.request)}, nil
	}
	if input.ID != pending.request.ID {
		return nil, errors.New("This approval request is no longer pending")
	}
	if input.Decision == "human" {
		action, err := a.store.recordTurnActionSource(task.Conversation, task.TurnID, user, "review_handoff", input.ID, chatmodel.ApprovalRequest{Title: pending.request.Title}.AuditSummary(), "agent", backend)
		if err != nil {
			return nil, err
		}
		live.Actions = append(append([]chatmodel.TurnAction(nil), live.Actions...), action)
		a.live[task.Conversation] = live
		a.humanReviewLocked(pending, input.Reason)
		a.enqueuePush(pushJob{chatID: task.Conversation, turnID: task.TurnID, approvalID: input.ID, approvalActor: pending.actor, kind: "approval"})
		return map[string]bool{"ok": true}, nil
	}
	if input.Decision != "allow" && input.Decision != "deny" {
		return nil, errors.New("Only one-time allow, deny, or human handoff is permitted")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	feedback := ""
	if pending.request.Feedback {
		feedback = input.Reason
	}
	response, err := pending.request.NormalizeResponse(chatmodel.ApprovalResponse{Decision: input.Decision, Feedback: feedback})
	if err == nil && pending.validate != nil {
		err = pending.validate(response)
	}
	if err != nil {
		return nil, err
	}
	kind, _ := pending.request.ResponseAudit(response)
	action, err := a.recordParentReviewDecision(ctx, pending, kind, backend)
	if err != nil {
		return nil, err
	}
	live.Actions = append(append([]chatmodel.TurnAction(nil), live.Actions...), action)
	a.live[task.Conversation] = live
	pending.decided = true
	pending.decision <- response
	return map[string]bool{"ok": true}, nil
}

func (a *App) recordParentReviewDecision(ctx context.Context, pending *pendingApproval, kind string, backend chatmodel.Backend) (chatmodel.TurnAction, error) {
	b := pending.review
	summary := chatmodel.ApprovalRequest{Title: pending.request.Title}.AuditSummary()
	if b.peer != localAgentServer {
		return a.store.recordTurnActionSource(pending.chatID, pending.turnID, b.user, kind, pending.request.ID, summary, "agent", backend)
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return chatmodel.TurnAction{}, err
	}
	defer tx.Rollback()
	if err := checkDelegationPolicy(tx.QueryRow, b.user, "parent_review", localAgentServer); err != nil {
		return chatmodel.TurnAction{}, err
	}
	if err := a.checkDelegationParentTx(ctx, tx, b.grant); err != nil {
		return chatmodel.TurnAction{}, err
	}
	// 原任务控制权和策略在同一审计事务内复核，grant 锁序与其他本机写入一致。
	var allowed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions s JOIN projects p ON p.id=s.project_id JOIN project_members m ON m.project_id=p.id JOIN users u ON u.id=m.user_id WHERE s.id=? AND u.id=? AND u.disabled=0 AND p.archived=0 AND `+controllableSessionSQL+`)`, pending.chatID, b.user).Scan(&allowed); err != nil || !allowed {
		return chatmodel.TurnAction{}, os.ErrPermission
	}
	action, err := insertTurnActionSource(tx, pending.chatID, pending.turnID, b.user, kind, pending.request.ID, summary, "agent", backend)
	if err != nil {
		return action, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET updated_at=MAX(updated_at+1,?) WHERE id=?`, action.CreatedAt, pending.chatID); err != nil {
		return action, err
	}
	err = a.agentMCP.commitWrite(ctx, b.grant, tx.Commit)
	return action, a.store.notify(err, changeNavigation)
}

func (a *App) callParentReview(ctx context.Context, grant agentMCPGrant, operation remoteAgentOperation) (json.RawMessage, error) {
	if err := a.authorizeFederationCodeMode(grant, operation.Operation); err != nil {
		return nil, err
	}
	human := operation.Review != nil && operation.Review.Decision == "human"
	preferences, err := a.store.DelegationPreferences(grant.identity.User.ID)
	if !human && (err != nil || !preferences.Allows("parent_review", operation.Server)) {
		return nil, errors.New("Parent review is disabled for this target")
	}
	if operation.TaskID == "" {
		return nil, errors.New("Select a delegated task")
	}
	parent, err := a.codeModeSession(grant)
	if err != nil {
		return nil, err
	}
	operation.Backend = parent.Backend
	if operation.Server != localAgentServer {
		return a.remoteAgentAuthorized(ctx, grant.identity, grant.chat, grant.turn, operation, func(op string) error {
			if err := a.authorizeFederationCodeMode(grant, op); err != nil {
				return err
			}
			if human {
				return nil
			}
			return checkDelegationPolicy(a.store.db.QueryRow, grant.identity.User.ID, "parent_review", operation.Server)
		})
	}
	var body string
	err = a.store.db.QueryRowContext(ctx, `SELECT body FROM federation_agent_tasks WHERE id=? AND peer_id=? AND subject=? AND origin_chat=? AND origin_turn=?`, operation.TaskID, localAgentServer, grant.identity.User.ID, grant.chat, grant.turn).Scan(&body)
	var task remoteAgentTask
	if err != nil || json.Unmarshal([]byte(body), &task) != nil {
		return nil, errors.New("This task does not belong to the active parent turn")
	}
	if !human && !a.reviewableNativeTask(task) {
		return nil, errors.New("Native request requires human review")
	}
	value, err := a.resolveDelegationReview(ctx, task, grant.chat, grant.turn, grant.identity.User.ID, operation.Review, parent.Backend, func() error {
		if err := a.authorizeFederationCodeMode(grant, operation.Operation); err != nil {
			return err
		}
		if human {
			return nil
		}
		return checkDelegationPolicy(a.store.db.QueryRow, grant.identity.User.ID, "parent_review", localAgentServer)
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func (a *App) reviewableNativeTask(task remoteAgentTask) bool {
	a.liveMu.Lock()
	live := a.live[task.Conversation]
	var request chatmodel.ApprovalRequest
	if live.ID == task.TurnID && live.PendingApproval != nil {
		request = *live.PendingApproval
	}
	a.liveMu.Unlock()
	return a.reviewableNativeRequest(task.Conversation, request)
}

// 读取与写入共享宿主身份校验；子 Agent 的 messaging grant 不会发现这些能力。
func (a *App) parentReviewCapabilities(grant agentMCPGrant) []codeModeCapability {
	common := map[string]any{"server": map[string]any{"type": "string"}, "task_id": map[string]any{"type": "string"}}
	read := codeModeCapability{ID: "federation.approvals", Menu: "Federation / Agents", Summary: "Read the actual native approval for a delegated task in this active parent turn. Choose only a retained one-time decision; uncertain actions require human handoff.", Access: "read", InputSchema: codeModeSchema(common, "server", "task_id")}
	read.Call = func(ctx context.Context, raw json.RawMessage) (any, error) {
		var request remoteAgentOperation
		if err := decodeCodeModeArgs(raw, &request); err != nil {
			return nil, err
		}
		request.Operation = "approvals"
		return a.callParentReview(ctx, grant, request)
	}
	writeFields := map[string]any{"server": common["server"], "task_id": common["task_id"], "approval_id": map[string]any{"type": "string"}, "decision": map[string]any{"type": "string", "enum": []string{"allow", "deny", "human"}}, "reason": map[string]any{"type": "string", "maxLength": 1024}}
	write := codeModeCapability{ID: "federation.review", Menu: read.Menu, Summary: "Review a retained child native operation: allow once, deny, or hand off to a human when uncertain. This cannot answer user questions, edit tool inputs, grant session permissions, or approve your own operations.", Access: "write", InputSchema: codeModeSchema(writeFields, "server", "task_id", "approval_id", "decision")}
	write.Call = func(ctx context.Context, raw json.RawMessage) (any, error) {
		var input struct {
			Server   string `json:"server"`
			Task     string `json:"task_id"`
			ID       string `json:"approval_id"`
			Decision string `json:"decision"`
			Reason   string `json:"reason"`
		}
		if err := decodeCodeModeArgs(raw, &input); err != nil {
			return nil, err
		}
		return a.callParentReview(ctx, grant, remoteAgentOperation{Server: input.Server, federationAgentPayload: federationAgentPayload{Operation: "review", TaskID: input.Task, Review: &delegationReviewInput{ID: input.ID, Decision: input.Decision, Reason: input.Reason}}})
	}
	return []codeModeCapability{read, write}
}

// 父回合停止／失败先清理实际 owned 任务；本函数只转交剩余审核，不新建后台回合。
func (a *App) handoffRemainingReviews(state *agentDelegationWait, backend chatmodel.Backend) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for ref, grant := range state.snapshot() {
		if ref.Server == localAgentServer {
			a.liveMu.Lock()
			for _, pending := range a.approvals {
				if pending.review != nil && pending.review.task == ref.TaskID && pending.review.parent == grant.chat && pending.review.turn == grant.turn && !pending.decided && pending.request.ReviewState == "parent" {
					a.humanReviewLocked(pending, "The parent turn ended before resolving this request")
					a.enqueuePush(pushJob{chatID: pending.chatID, turnID: pending.turnID, approvalID: pending.request.ID, approvalActor: pending.actor, kind: "approval"})
				}
			}
			a.liveMu.Unlock()
			continue
		}
		operation := remoteAgentOperation{Server: ref.Server, federationAgentPayload: federationAgentPayload{Operation: "task", TaskID: ref.TaskID}}
		body, err := a.remoteAgentAuthorized(ctx, grant.identity, grant.chat, grant.turn, operation, nil)
		var task remoteAgentTask
		if err != nil || json.Unmarshal(body, &task) != nil || task.Approval == nil || task.Approval.ReviewState != "parent" {
			continue
		}
		operation.Operation, operation.Backend = "review", backend
		operation.Review = &delegationReviewInput{ID: task.Approval.ID, Decision: "human", Reason: "The parent turn ended before resolving this request"}
		// 只降级到人工，不授予原生权限。目标仍验证原始父子绑定和登录。
		_, _ = a.remoteAgentAuthorized(ctx, grant.identity, grant.chat, grant.turn, operation, nil)
	}
}

// 防止未被主模型处理的审核通知重复自动续接；下一次等待转交人工。
func (a *App) handoffUnhandledReview(ctx context.Context, ref agentTaskPeerRef, grant agentMCPGrant, task remoteAgentTask) error {
	if task.Approval == nil || task.Approval.ReviewState != "parent" {
		return nil
	}
	operation := remoteAgentOperation{Server: ref.Server, federationAgentPayload: federationAgentPayload{Operation: "review", TaskID: ref.TaskID, Review: &delegationReviewInput{ID: task.Approval.ID, Decision: "human", Reason: "The parent agent did not resolve this request; human review is required"}}}
	_, err := a.callParentReview(ctx, grant, operation)
	if err != nil {
		// 人工接管或原生请求撤回可以与本次轮询并发；只忽略已核实的终态。
		latest, queryErr := a.queryAgentDelegation(ctx, ref, grant, 0)
		if queryErr == nil && (latest.Approval == nil || latest.Approval.ReviewState != "parent") {
			return nil
		}
	}
	return err
}
