package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"

	chatmodel "spool/internal/model"
)

// 仅宿主恢复入口设置；不是旧回合的 grant、future 或原生输入重放标记。
type workRecoveryUserTurnKey struct{}
type workRecoveryDSHSourceKey struct{}

type workRecoveryDSHSourceReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// 仅比较持久来源身份，不读取或要求旧原生 session 仍然存在。
// currentSource 在取得 SQLite 事务前由 dshSourceEnvironment 生成。
func checkWorkRecoveryDSHSource(ctx context.Context, reader workRecoveryDSHSourceReader, chat, currentSource string) error {
	var matches bool
	err := reader.QueryRowContext(ctx, `SELECT source=? FROM dsh_chat_bindings WHERE chat_id=?`, currentSource, chat).Scan(&matches)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (!matches || currentSource == "") {
		return errors.New("DeepSeek Harness native source binding is missing or changed; hand back to the user")
	}
	return err
}

// startWorkRecoveryUserTurn 创建真实用户的新回合。工作范围和一次性恢复记录
// 由调用者在同一准入事务内绑定，失败时不会启动 provider。
func (a *App) startWorkRecoveryUserTurn(ctx context.Context, identity authIdentity, origin, prompt string, commit func(*sql.Tx, chatmodel.Turn) error) (chatmodel.Turn, error) {
	var admitted chatmodel.Turn
	if commit == nil || chatmodel.ParseSlashCommand(prompt) != nil {
		return admitted, errAgentWorkAccess
	}
	current, err := a.store.authenticateHash(identity.TokenHash)
	if err != nil || current.User.ID != identity.User.ID {
		return admitted, os.ErrPermission
	}
	// 保留本次合法客户端入口的属性，不借持久工作记录重建身份。
	current.privateDesktopIngress = identity.privateDesktopIngress
	chat, ok := a.store.getSession(origin)
	if !ok || !delegationParent(chat) || chat.LocalSession || chat.ProjectID == "" ||
		chat.ProjectPlugin != "" || !a.store.CanControlChat(current.User.ID, origin) {
		return admitted, os.ErrPermission
	}
	if !a.enabled(chat.Backend) {
		return admitted, errors.New("Selected agent is unavailable")
	}
	if chat.Backend == chatmodel.BackendAntigravity {
		var bound bool
		if err := a.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM antigravity_native_bindings WHERE chat_id=?)`, origin).Scan(&bound); err != nil {
			return admitted, err
		}
		if bound {
			// 导入绑定要求继续核验原来源；不能为 fresh 擅自解除旧来源和责任。
			return admitted, errors.New("This bound native source cannot start a fresh recovery session; hand back to the user")
		}
	}
	if chat.Backend == chatmodel.BackendDSH {
		source := a.store.dshSourceEnvironment()
		if err := checkWorkRecoveryDSHSource(ctx, a.store.db, origin, source); err != nil {
			return admitted, err
		}
		ctx = context.WithValue(ctx, workRecoveryDSHSourceKey{}, source)
	}
	options := chatmodel.CodexOptions{Model: chat.Model, ReasoningEffort: chat.ReasoningEffort}
	if err := a.validateSelection(ctx, chat, options); err != nil {
		return admitted, err
	}
	if err := chatmodel.ValidatePermissionMode(chat.Backend, chat.PermissionMode); err != nil {
		return admitted, err
	}
	if !chat.Backend.HasAgentConfig() && chat.PermissionMode != "" {
		catalog, err := a.permissionCatalog(ctx, chat)
		if err != nil {
			return admitted, err
		}
		if err := catalog.Validate(chat.PermissionMode); err != nil {
			return admitted, err
		}
	}
	input := messageInput{Message: prompt, userID: current.User.ID, agentIdentity: &current, freshNativeSession: true, freshNativeSource: &chat}
	// 只验证新输入，不读取已失效的旧原生来源。保存的配置覆盖仍由正常执行入口继承。
	fresh := chat
	fresh.NativeSessionID, fresh.NativeSessionPath = "", ""
	if err := a.validateAgentInput(fresh, input, options, ctx); err != nil {
		return admitted, err
	}
	input.checkTurnCommit = func(tx *sql.Tx, turn chatmodel.Turn) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := a.checkWorkRecoveryUserTurnTx(ctx, tx, current, chat, turn); err != nil {
			return err
		}
		if err := commit(tx, turn); err != nil {
			return err
		}
		admitted = turn
		return nil
	}
	if err := a.startTurnWithContext(ctx, chat, input, options, nil); err != nil {
		return chatmodel.Turn{}, err
	}
	return admitted, nil
}

// 普通用户身份、成员、可见性和控制权在新 turn/session 事务中再次校验。
// 不要求写模式：当前 plan 仍能创建合法用户回合，其写能力由原有权限链拒绝。
func (a *App) checkWorkRecoveryUserTurnTx(ctx context.Context, tx *sql.Tx, identity authIdentity, source chatmodel.Session, turn chatmodel.Turn) error {
	if err := a.store.checkAgentTaskMessageChildSource(ctx, tx, agentTaskMessageScope{
		peer: localAgentServer, parent: source.ID, user: identity.User.ID, sourceTokenHash: identity.TokenHash,
	}); err != nil {
		return err
	}
	if source.Backend == chatmodel.BackendAntigravity {
		var bound bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM antigravity_native_bindings WHERE chat_id=?)`, source.ID).Scan(&bound); err != nil {
			return err
		}
		if bound {
			return errors.New("This bound native source cannot start a fresh recovery session; hand back to the user")
		}
	}
	if source.Backend == chatmodel.BackendDSH {
		currentSource, _ := ctx.Value(workRecoveryDSHSourceKey{}).(string)
		if err := checkWorkRecoveryDSHSource(ctx, tx, source.ID, currentSource); err != nil {
			return err
		}
	}
	var matches bool
	err := tx.QueryRowContext(ctx, `SELECT s.project_id=? AND s.backend=? AND s.model=? AND s.reasoning_effort=?
		AND s.permission_mode=? AND s.native_session_id='' AND s.native_session_path=''
		AND s.status=? AND `+mainSessionSQL+`
		AND NOT EXISTS(SELECT 1 FROM local_sessions WHERE session_id=s.id)
		AND EXISTS(SELECT 1 FROM turn_actors active WHERE active.session_id=s.id AND active.turn_id=?
		 AND active.user_id=? AND active.actor_kind='user')
		FROM sessions s WHERE s.id=?`, source.ProjectID, source.Backend, source.Model, source.ReasoningEffort,
		turn.PermissionMode, chatmodel.StatusRunning, turn.ID, identity.User.ID, source.ID).Scan(&matches)
	if err != nil {
		return err
	}
	if !matches || turn.UserID != identity.User.ID || turn.Backend != source.Backend {
		return errAgentWorkAccess
	}
	return nil
}

// 恢复只处理已批准的剩余合同，不能在新回合创建或改写工作/工作项计划。
func (a *App) checkWorkRecoveryPlanWrite(ctx context.Context, tx *sql.Tx, grant agentMCPGrant) error {
	_, recovering, err := readWorkRecoveryForTurn(ctx, tx, grant)
	if err != nil {
		return err
	}
	if recovering {
		return errors.New("A resumed work turn cannot create or revise the approved work plan")
	}
	return nil
}

// 恢复写门禁会复核最近提交的验收；其远端证明必须属于这个新 grant。
// 所有网络读取在门禁事务前完成，最终事务仍复核当前提交和授权。
func (a *App) prepareWorkRecoveryWriteContext(ctx context.Context, grant agentMCPGrant, ref *agentWorkAssignmentRef, server, task string) (context.Context, error) {
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return ctx, err
	}
	defer tx.Rollback()
	_, recovering, err := readWorkRecoveryForTurn(ctx, tx, grant)
	if err != nil || !recovering || ref == nil && task == "" {
		return ctx, err
	}
	if ref == nil {
		item, err := a.readWorkRecoveryTaskMessageItem(ctx, tx, grant, server, task)
		if err != nil {
			return ctx, err
		}
		ref = &item.agentWorkAssignmentRef
	}
	var submission string
	err = tx.QueryRowContext(ctx, `SELECT submission_id FROM agent_work_submissions WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? ORDER BY sequence DESC LIMIT 1`, grant.identity.User.ID, grant.chat, ref.ItemID, ref.ItemRevision).Scan(&submission)
	if errors.Is(err, sql.ErrNoRows) {
		return ctx, nil
	}
	if err != nil {
		return ctx, err
	}
	if err := tx.Rollback(); err != nil {
		return ctx, err
	}
	raw, err := json.Marshal(map[string]string{"submission_id": submission})
	if err != nil {
		return ctx, err
	}
	return a.preflightWorkRemoteRecords(ctx, grant, raw, "work.review_candidate")
}

// 本机和远端派发共用同一持久范围门禁；省略 work 也必须核查。
func (a *App) preflightWorkRecoveryDelegation(ctx context.Context, grant agentMCPGrant, in localDelegationInput, server string) error {
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return a.checkWorkRecoveryDelegation(ctx, tx, grant, in, server)
}

// 恢复父回合不能接管旧/其他执行的输入；只允许本回合真实派发的剩余必需项。
// 读取 inbox、取消及迟到报告不走此门禁。
func (a *App) checkWorkRecoveryTaskMessage(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, server, task string) error {
	_, recovering, err := readWorkRecoveryForTurn(ctx, tx, grant)
	if err != nil || !recovering {
		return err
	}
	item, err := a.readWorkRecoveryTaskMessageItem(ctx, tx, grant, server, task)
	if err != nil {
		return err
	}
	return a.checkWorkRecoveryWrite(ctx, tx, grant, item.WorkID, &item)
}

func (a *App) readWorkRecoveryTaskMessageItem(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, server, task string) (agentWorkItem, error) {
	var ref agentWorkAssignmentRef
	err := tx.QueryRowContext(ctx, `SELECT a.item_id,a.item_revision FROM agent_work_assignments a
		JOIN agent_delegation_executions e ON e.user_id=a.user_id AND e.origin_chat=a.origin_chat
		 AND e.peer_id=a.server AND e.task_id=a.task_id AND e.turn_id=a.turn_id
		JOIN federation_agent_calls c ON c.user_id=a.user_id AND c.origin_chat=a.origin_chat AND c.peer_id=a.server
		 AND json_extract(c.body,'$.task.task_id')=a.task_id AND json_extract(c.body,'$.task.turn_id')=a.turn_id
		WHERE a.user_id=? AND a.origin_chat=? AND a.server=? AND a.task_id=? AND e.origin_turn=?`,
		grant.identity.User.ID, grant.chat, server, task, grant.turn).Scan(&ref.ItemID, &ref.ItemRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return agentWorkItem{}, errors.New("A resumed work turn can message only its newly delegated remaining work items")
	}
	if err != nil {
		return agentWorkItem{}, err
	}
	return readWorkItem(ctx, tx, grant, ref)
}

func (a *App) preflightWorkRecoveryTaskMessage(ctx context.Context, grant agentMCPGrant, server, task string) error {
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return a.checkWorkRecoveryTaskMessage(ctx, tx, grant, server, task)
}

func workRecoveryLocalDelegationInput(in remoteAgentOperation) localDelegationInput {
	return localDelegationInput{Project: in.Project, Backend: in.Backend, Model: in.Model,
		Effort: in.Effort, ConfigOptions: in.ConfigOptions, Work: in.Work,
		WorkspaceID: in.WorkspaceID, Conversation: in.Conversation, Collaboration: in.Collaboration}
}

// 收据只记录这个新回合的终态，不修改人工生命周期、绑定或已结束的收据。
func finishWorkRecoveryTurnTx(tx *sql.Tx, chat, turn string, status chatmodel.SessionStatus) error {
	state := "interrupted"
	if status == chatmodel.StatusCompleted {
		state = "finished"
	}
	_, err := tx.Exec(`UPDATE agent_work_recovery_requests SET state=?,body=json_set(body,'$.state',?)
		WHERE origin_chat=? AND turn_id=? AND turn_id<>'' AND state='running'`, state, state, chat, turn)
	return err
}

// queued 输入尚未取得 turn control，但已获准在当前执行退出后自动运行。
func (a *App) workRecoveryQueuedChats() map[string]bool {
	a.queueMu.Lock()
	defer a.queueMu.Unlock()
	chats := map[string]bool{}
	for chat, queue := range a.queues {
		if len(queue) > 0 {
			chats[chat] = true
		}
	}
	for chat, count := range a.drainingQueues {
		if count > 0 {
			chats[chat] = true
		}
	}
	return chats
}

// 调用者持有 turnMu。stopped 只是界面终态，所有 active/retiring 控制消失才说明应用执行已退出；
// 再由已有宿主 StopAndWait 核实空闲连接的回收，不能拿 Stop 请求冒充退出证明。
func (a *App) prepareWorkRecoveryNativeTurn(ctx context.Context, chat chatmodel.Session) error {
	if a.activeTurns[chat.ID] != nil || len(a.retiringTurns[chat.ID]) != 0 || a.nativeCommandRunning(chat.ID) || len(a.queuedMessages(chat.ID)) != 0 {
		return errors.New("this chat already has a running turn or queued input")
	}
	stopper, ok := a.runner.(interface {
		StopAndWait(context.Context, string) error
	})
	if !ok {
		return errors.New("Agent connection cleanup cannot be confirmed; hand back to the user")
	}
	if err := stopper.StopAndWait(ctx, chat.ID); err != nil {
		return err
	}
	// 空闲连接退出时仍可能写入最后一批本机产物；不能沿用回收前的观察。
	if snapshots, ok := ctx.Value(workRecoveryInputsKey{}).([]workCandidateSnapshot); ok {
		for i := range snapshots {
			if snapshots[i].Candidate.Request.Execution.Server == localAgentServer {
				if err := snapshots[i].observe(ctx, a); err != nil {
					return err
				}
			}
		}
	}
	if chat.Backend == chatmodel.BackendDSH {
		// 回收可能耗时；入 SQLite 事务前再次核查当前环境，回调只比较持久绑定。
		source, _ := ctx.Value(workRecoveryDSHSourceKey{}).(string)
		if source == "" || source != a.store.dshSourceEnvironment() {
			return errors.New("DeepSeek Harness native source changed during cleanup; hand back to the user")
		}
	}
	if queued, ok := ctx.Value(workRecoveryQueuesKey{}).(map[string]bool); ok {
		clear(queued)
		for chat := range a.workRecoveryQueuedChats() {
			queued[chat] = true
		}
	}
	return nil
}
