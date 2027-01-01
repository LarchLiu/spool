package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

func (ref *agentWorkExecutionRef) normalize() {
	if ref.Server == "" {
		ref.Server = localAgentServer
	}
	if ref.TaskID != "" {
		ref.ItemID = ""
	}
}

func (ref agentWorkExecutionRef) key() string {
	ref.normalize()
	ref.Conversation = ""
	body, _ := json.Marshal(ref)
	return string(body)
}

// 顺序仅表示真实准入的事实，不是调度队列，也不携带旧授权。
func recordWorkAdmission(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, ref agentWorkExecutionRef) error {
	ref.normalize()
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO agent_work_execution_admissions(user_id,origin_chat,server,task_id,turn_id) VALUES(?,?,?,?,?)`,
		grant.identity.User.ID, grant.chat, ref.Server, ref.TaskID, ref.TurnID)
	return err
}

func (a *App) saveParentWorkItem(ctx context.Context, grant agentMCPGrant, chat chatmodel.Session, in agentWorkItem) (any, error) {
	if in.Server != "" && in.Server != localAgentServer {
		return a.saveRemoteWorkItem(ctx, grant, chat, in)
	}
	if in.Project == "" {
		in.Project = chat.ProjectID
	}
	for _, id := range in.Dependencies {
		if err := a.preflightWorkDependency(ctx, grant, id); err != nil {
			return nil, err
		}
	}
	project, err := a.localDelegationProject(grant, in.Project)
	if err != nil {
		return nil, err
	}
	workspace, err := a.store.resolveDelegationWorkspace(ctx, project, in.Workspace)
	if err != nil {
		return nil, err
	}
	in.Server, in.Workspace = localAgentServer, workspace.ID
	return a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		if err := a.checkLocalDelegationTx(ctx, tx, grant, project); err != nil {
			return nil, err
		}
		for _, id := range in.Dependencies {
			if err := a.checkWorkDependencyAccess(ctx, tx, grant, id); err != nil {
				return nil, err
			}
		}
		if err := a.checkWorkRecoveryPlanWrite(ctx, tx, grant); err != nil {
			return nil, err
		}
		if err := a.checkWorkRecoveryWrite(ctx, tx, grant, in.WorkID, &in); err != nil {
			return nil, err
		}
		return saveWorkItem(ctx, tx, grant, chat, in)
	})
}

// 父容器权限不能代替目标读取权；先匹配持久精确执行，再走既有目标门禁。
func (a *App) checkParentWorkTarget(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, ref agentWorkExecutionRef) error {
	ref.normalize()
	if !chatmodel.ValidID(ref.TurnID) || ref.Server != localAgentServer && !chatmodel.ValidID(ref.Server) {
		return errAgentWorkAccess
	}
	user := grant.identity.User.ID
	if ref.TaskID == "" {
		if ref.Server != localAgentServer || !chatmodel.ValidID(ref.ItemID) {
			return errAgentWorkAccess
		}
		var owned bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_parent_executions
			WHERE user_id=? AND origin_chat=? AND turn_id=? AND item_id=?)`, user, grant.chat, ref.TurnID, ref.ItemID).Scan(&owned)
		if err != nil {
			return err
		}
		if !owned {
			return errAgentWorkAccess
		}
		return nil
	}
	if !chatmodel.ValidID(ref.TaskID) {
		return errAgentWorkAccess
	}
	var owned bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_delegation_executions
		WHERE user_id=? AND origin_chat=? AND peer_id=? AND task_id=? AND turn_id=?)`, user, grant.chat, ref.Server, ref.TaskID, ref.TurnID).Scan(&owned); err != nil {
		return err
	}
	if !owned {
		return errAgentWorkAccess
	}
	if ref.Server != localAgentServer {
		return a.checkRemoteParentWorkTarget(ctx, tx, grant, ref)
	}
	_, err := a.store.checkAgentTaskMessageTarget(ctx, tx, agentTaskMessageScope{
		peer: ref.Server, task: ref.TaskID, subject: user, parent: grant.chat, user: user,
	}, ref.Conversation, "", false)
	return err
}

func (a *App) checkWorkDependencyAccess(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, id string) error {
	var ref agentWorkExecutionRef
	err := tx.QueryRowContext(ctx, `SELECT server,task_id,turn_id,'' FROM agent_work_reports WHERE user_id=? AND origin_chat=? AND report_id=?
		UNION ALL SELECT 'local','',turn_id,item_id FROM agent_work_parent_reports WHERE user_id=? AND origin_chat=? AND report_id=?`,
		grant.identity.User.ID, grant.chat, id, grant.identity.User.ID, grant.chat, id).Scan(&ref.Server, &ref.TaskID, &ref.TurnID, &ref.ItemID)
	if errors.Is(err, sql.ErrNoRows) {
		err = errAgentWorkAccess
	}
	if err != nil {
		return err
	}
	return a.checkParentWorkTarget(ctx, tx, grant, ref)
}

func (a *App) preflightWorkTarget(ctx context.Context, grant agentMCPGrant, ref agentWorkExecutionRef, refreshReports ...bool) error {
	ref.normalize()
	if grant.token == "" || grant.messageTask != nil {
		return errAgentWorkAccess
	}
	if _, err := a.agentMCP.currentGrant(grant); err != nil {
		return err
	}
	if ref.Server != localAgentServer {
		return a.revalidateRemoteWorkTarget(ctx, grant, ref, refreshReports...)
	}
	return nil
}

func (a *App) preflightWorkDependency(ctx context.Context, grant agentMCPGrant, id string) error {
	var ref agentWorkExecutionRef
	err := a.store.db.QueryRowContext(ctx, `SELECT server,task_id,turn_id FROM agent_work_reports WHERE user_id=? AND origin_chat=? AND report_id=?`,
		grant.identity.User.ID, grant.chat, id).Scan(&ref.Server, &ref.TaskID, &ref.TurnID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return a.preflightWorkTarget(ctx, grant, ref)
}

// 读取共享报告仍需对其原始执行拥有当前访问权限。
// 身份来自宿主的原始来源登录，而非构造的父回合授权。
func (a *App) preflightSharedWorkDependency(ctx context.Context, identity authIdentity, parent, id string) error {
	var ref agentWorkExecutionRef
	err := a.store.db.QueryRowContext(ctx, `SELECT server,task_id,turn_id FROM agent_work_reports WHERE user_id=? AND origin_chat=? AND report_id=?`,
		identity.User.ID, parent, id).Scan(&ref.Server, &ref.TaskID, &ref.TurnID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && ref.Server == localAgentServer {
		return nil // 本地报告和父回合报告的访问权限在读取事务中检查。
	}
	if err != nil {
		return err
	}
	body, err := a.remoteAgentAuthorized(ctx, identity, parent, "", remoteAgentOperation{Server: ref.Server, singleTaskRead: true,
		federationAgentPayload: federationAgentPayload{Operation: "task", TaskID: ref.TaskID}}, nil)
	if err != nil {
		return err
	}
	var task remoteAgentTask
	if json.Unmarshal(body, &task) != nil || task.ID != ref.TaskID || task.TurnID != ref.TurnID {
		return errAgentWorkAccess
	}
	return nil
}

func workExecutionSchema() map[string]any {
	id := workText(128)
	return codeModeSchema(map[string]any{"server": id, "task_id": id, "turn_id": id, "item_id": id}, "turn_id")
}

func workReportSchema() map[string]any {
	text := workText(2048)
	return codeModeSchema(map[string]any{"server": workText(128), "task_id": workText(128), "turn_id": workText(128), "item_id": workText(128),
		"status":    map[string]any{"type": "string", "enum": []string{"progress", "waiting", "blocked", "failed", "ready", "no_work"}},
		"completed": text, "remaining": text, "reason": text, "candidate": text, "checks": text, "evidence": text}, "turn_id", "status")
}

type agentWorkParentSummaryInput struct {
	agentWorkReportContent
	Server string `json:"server"`
	TaskID string `json:"task_id"`
	TurnID string `json:"turn_id"`
	ItemID string `json:"item_id"`
}

func (a *App) parentSummaryCapability(grant agentMCPGrant) codeModeCapability {
	return workCapability("parent_summary", "write", "Append an unverified parent summary for an exact owned execution under current production authority and target read permission. Server defaults to local. For your bound implementation omit task_id and supply item_id. Source is fixed by the host, never worker_report or host_verified. Does not resolve older failures, accept work, change task state or execute anything.", workReportSchema(),
		func(ctx context.Context, in agentWorkParentSummaryInput) (any, error) {
			if err := in.agentWorkReportContent.validate(); err != nil {
				return nil, err
			}
			if err := a.preflightWorkTarget(ctx, grant, agentWorkExecutionRef{Server: in.Server, TaskID: in.TaskID, TurnID: in.TurnID, ItemID: in.ItemID}); err != nil {
				return nil, err
			}
			return a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
				ref := agentWorkExecutionRef{Server: in.Server, TaskID: in.TaskID, TurnID: in.TurnID, ItemID: in.ItemID}
				ref.normalize()
				if err := a.checkParentSummaryWrite(ctx, tx, grant, ref); err != nil {
					return nil, err
				}
				if ref.TaskID == "" {
					if ref.TurnID != grant.turn {
						return nil, errAgentWorkAccess
					}
					return insertParentWorkReport(ctx, tx, grant, ref, in.agentWorkReportContent)
				}
				if ref.Server != localAgentServer {
					return a.insertRemoteParentSummary(ctx, tx, grant, ref, in.agentWorkReportContent)
				}
				return insertAttributedWorkReport(ctx, tx, agentTaskMessageScope{user: grant.identity.User.ID, parent: grant.chat, peer: ref.Server, task: ref.TaskID}, ref.TurnID, in.agentWorkReportContent, "parent_summary")
			})
		})
}

func (a *App) checkParentSummaryWrite(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, ref agentWorkExecutionRef) error {
	record, recovering, err := readWorkRecoveryForTurn(ctx, tx, grant)
	if err != nil {
		return err
	}
	if !recovering {
		// 普通委派允许在没有结构化工作项的情况下转述 Worker 进度。
		return a.checkParentWorkTarget(ctx, tx, grant, ref)
	}
	item, _, _, err := a.ownedWorkExecution(ctx, tx, grant, ref)
	if err != nil {
		return err
	}
	return a.checkRecoveryRemainingItem(ctx, tx, grant, record, item.WorkID, &item)
}

func insertParentWorkReport(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, ref agentWorkExecutionRef, content agentWorkReportContent) (agentWorkReport, error) {
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_work_parent_reports WHERE user_id=? AND origin_chat=? AND turn_id=? AND item_id=?`,
		grant.identity.User.ID, grant.chat, ref.TurnID, ref.ItemID).Scan(&count); err != nil {
		return agentWorkReport{}, err
	}
	if count >= 32 {
		return agentWorkReport{}, errors.New("This execution's structured report limit has been reached")
	}
	report := agentWorkReport{agentWorkReportContent: content, ID: chatmodel.NewID(), Source: "parent_summary", Server: localAgentServer,
		TurnID: ref.TurnID, ItemID: ref.ItemID, EvidenceSource: "worker_claim", CreatedAt: time.Now().UnixMilli()}
	if content.Status == "waiting" {
		report.WaitingState = "declaration_only"
	}
	body, _ := json.Marshal(report)
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_work_parent_reports(report_id,user_id,origin_chat,turn_id,item_id,body) VALUES(?,?,?,?,?,?)`,
		report.ID, grant.identity.User.ID, grant.chat, ref.TurnID, ref.ItemID, string(body))
	return report, err
}

type agentWorkRelation struct {
	ID              string                 `json:"relation_id"`
	Kind            string                 `json:"kind"`
	WorkID          string                 `json:"work_id"`
	Source          *agentWorkExecutionRef `json:"source_execution,omitempty"`
	Target          *agentWorkExecutionRef `json:"target_execution,omitempty"`
	ItemID          string                 `json:"item_id"`
	FromRevision    int                    `json:"from_item_revision,omitempty"`
	ToRevision      int                    `json:"to_item_revision"`
	FromSpec        int                    `json:"from_spec_revision,omitempty"`
	ToSpec          int                    `json:"to_spec_revision"`
	ReportID        string                 `json:"report_id,omitempty"`
	Reason          string                 `json:"reason"`
	CreatedAt       int64                  `json:"created_at"`
	Acceptance      bool                   `json:"acceptance"`
	StopObligation  string                 `json:"stop_obligation"`
	ResolvedReports []string               `json:"resolved_report_ids,omitempty"`
}

type agentWorkReplaceInput struct {
	Source agentWorkExecutionRef `json:"source"`
	Target agentWorkExecutionRef `json:"target"`
	Reason string                `json:"reason"`
}

type agentWorkCarryInput struct {
	ItemID       string `json:"item_id"`
	FromRevision int    `json:"from_item_revision"`
	ToRevision   int    `json:"to_item_revision"`
	ReportID     string `json:"report_id"`
	Reason       string `json:"reason"`
}

func (a *App) parentWorkRelationCapabilities(grant agentMCPGrant, chat chatmodel.Session) []codeModeCapability {
	id, revision := workText(128), workInteger(1, 1<<30)
	return []codeModeCapability{
		workCapability("bind_parent", "write", "Bind a current work item to this real currently running parent turn, Agent, project and workspace. No child task is invented and no execution is started. Does not grant permission or accept work.", workAssignmentSchema(),
			func(ctx context.Context, in agentWorkAssignmentRef) (any, error) {
				return a.bindParentWork(ctx, grant, chat, in)
			}),
		workCapability("replace_execution", "write", "Explicitly replace an old execution with a later actually admitted execution of the same work item under its current revision. Explicitly resolves old failed/blocked report conclusions and terminal execution failures for acceptance review, without rewriting execution state or clearing stop obligations. Does not delegate, cancel or grant authority.",
			codeModeSchema(map[string]any{"source": workExecutionSchema(), "target": workExecutionSchema(), "reason": workText(1024)}, "source", "target", "reason"),
			func(ctx context.Context, in agentWorkReplaceInput) (any, error) {
				for _, ref := range []agentWorkExecutionRef{in.Source, in.Target} {
					if err := a.preflightWorkTarget(ctx, grant, ref); err != nil {
						return nil, err
					}
				}
				return a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) { return a.replaceWorkExecution(ctx, tx, grant, in) })
			}),
		workCapability("carry_forward", "write", "Record an explicit fact/report carry-forward between revisions of the same item and work goal. An optional report remains an unverified historical claim. Never carries Acceptance, resolves failures or silently changes the frozen worker context.",
			codeModeSchema(map[string]any{"item_id": id, "from_item_revision": revision, "to_item_revision": revision, "report_id": id, "reason": workText(1024)}, "item_id", "from_item_revision", "to_item_revision", "reason"),
			func(ctx context.Context, in agentWorkCarryInput) (any, error) {
				if in.ReportID != "" {
					if err := a.preflightWorkDependency(ctx, grant, in.ReportID); err != nil {
						return nil, err
					}
				}
				return a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) { return a.carryWorkRevision(ctx, tx, grant, in) })
			}),
		workCapability("relations", "read", "Read at most four durable replacement/carry-forward facts in an owned work goal. Pass next as after. Old cleanup responsibility is always preserved. Does not query targets, resume work or accept anything.",
			codeModeSchema(map[string]any{"work_id": id, "after": workInteger(1, 1<<53-1)}, "work_id"),
			func(ctx context.Context, in struct {
				WorkID string `json:"work_id"`
				After  int64  `json:"after"`
			}) (any, error) {
				return a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) { return listWorkRelations(ctx, tx, grant, in.WorkID, in.After) })
			}),
	}
}

// 自身实施绑定真实父回合和目录；记录不触发模型或伪造委派任务。
func (a *App) bindParentWork(ctx context.Context, grant agentMCPGrant, chat chatmodel.Session, in agentWorkAssignmentRef) (any, error) {
	current, ok := a.store.runtimeTurn(grant.chat)
	if !ok || current.ID != grant.turn || current.UserID != grant.identity.User.ID || current.Status != chatmodel.StatusRunning {
		return nil, errAgentWorkAccess
	}
	project, err := a.localDelegationProject(grant, chat.ProjectID)
	if err != nil {
		return nil, err
	}
	var directory string
	if err := a.store.db.QueryRowContext(ctx, `SELECT COALESCE(w.directory,p.path) FROM sessions s JOIN projects p ON p.id=s.project_id
		LEFT JOIN session_workspaces w ON w.session_id=s.id WHERE s.id=?`, chat.ID).Scan(&directory); err != nil {
		return nil, err
	}
	workspace, err := a.store.delegationWorkspaceForDirectory(ctx, project, directory)
	if err != nil {
		return nil, err
	}
	return a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		if err := a.checkLocalDelegationTx(ctx, tx, grant, project); err != nil {
			return nil, err
		}
		item, err := readWorkItem(ctx, tx, grant, in)
		if err != nil {
			return nil, err
		}
		if err := (&approvedAgentWork{item: item}).checkCurrent(ctx, tx); err != nil {
			return nil, err
		}
		if err := a.checkWorkRecoveryWrite(ctx, tx, grant, item.WorkID, &item); err != nil {
			return nil, err
		}
		var matches bool
		if err := tx.QueryRowContext(ctx, `SELECT s.project_id=? AND s.backend=? AND COALESCE(w.directory,p.path)=?
			FROM sessions s JOIN projects p ON p.id=s.project_id LEFT JOIN session_workspaces w ON w.session_id=s.id WHERE s.id=?`,
			item.Project, item.Backend, directory, chat.ID).Scan(&matches); err != nil {
			return nil, err
		}
		if !matches || item.Server != localAgentServer || item.Workspace != workspace.ID {
			return nil, errAgentWorkAccess
		}
		ref := agentWorkExecutionRef{Server: localAgentServer, TurnID: grant.turn, Conversation: chat.ID, ItemID: item.ItemID}
		body, _ := json.Marshal(ref)
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_parent_executions(user_id,origin_chat,turn_id,item_id,item_revision,body) VALUES(?,?,?,?,?,?)
			ON CONFLICT(user_id,origin_chat,turn_id,item_id) DO NOTHING`, grant.identity.User.ID, chat.ID, grant.turn, item.ItemID, item.ItemRevision, string(body))
		if err != nil {
			return nil, err
		}
		var boundRevision int
		if err := tx.QueryRowContext(ctx, `SELECT item_revision FROM agent_work_parent_executions WHERE user_id=? AND origin_chat=? AND turn_id=? AND item_id=?`,
			grant.identity.User.ID, chat.ID, grant.turn, item.ItemID).Scan(&boundRevision); err != nil {
			return nil, err
		}
		if boundRevision != item.ItemRevision {
			return nil, errAgentWorkRevision
		}
		return ref, recordWorkAdmission(ctx, tx, grant, ref)
	})
}

func (a *App) ownedWorkExecution(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, ref agentWorkExecutionRef) (agentWorkItem, int64, string, error) {
	ref.normalize()
	if err := a.checkParentWorkTarget(ctx, tx, grant, ref); err != nil {
		return agentWorkItem{}, 0, "", err
	}
	var assignment agentWorkAssignmentRef
	parentTurn := ref.TurnID
	var err error
	if ref.TaskID == "" {
		err = tx.QueryRowContext(ctx, `SELECT item_id,item_revision FROM agent_work_parent_executions WHERE user_id=? AND origin_chat=? AND turn_id=? AND item_id=?`,
			grant.identity.User.ID, grant.chat, ref.TurnID, ref.ItemID).Scan(&assignment.ItemID, &assignment.ItemRevision)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT a.item_id,a.item_revision,e.origin_turn FROM agent_work_assignments a
			JOIN agent_delegation_executions e ON e.user_id=a.user_id AND e.origin_chat=a.origin_chat AND e.peer_id=a.server AND e.task_id=a.task_id AND e.turn_id=a.turn_id
			WHERE a.user_id=? AND a.origin_chat=? AND a.server=? AND a.task_id=? AND a.turn_id=?`,
			grant.identity.User.ID, grant.chat, ref.Server, ref.TaskID, ref.TurnID).Scan(&assignment.ItemID, &assignment.ItemRevision, &parentTurn)
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = errAgentWorkAccess
	}
	if err != nil {
		return agentWorkItem{}, 0, "", err
	}
	item, err := readWorkItem(ctx, tx, grant, assignment)
	if err != nil {
		return item, 0, "", err
	}
	var sequence int64
	err = tx.QueryRowContext(ctx, `SELECT sequence FROM agent_work_execution_admissions WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=?`,
		grant.identity.User.ID, grant.chat, ref.Server, ref.TaskID, ref.TurnID).Scan(&sequence)
	if errors.Is(err, sql.ErrNoRows) {
		err = errAgentWorkAccess
	}
	return item, sequence, parentTurn, err
}

func (a *App) replaceWorkExecution(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in agentWorkReplaceInput) (agentWorkRelation, error) {
	var relation agentWorkRelation
	in.Source.normalize()
	in.Target.normalize()
	if strings.TrimSpace(in.Reason) == "" || !validWorkText(1024, in.Reason) || in.Source.key() == in.Target.key() {
		return relation, errAgentWorkAccess
	}
	old, oldSequence, _, err := a.ownedWorkExecution(ctx, tx, grant, in.Source)
	if err != nil {
		return relation, err
	}
	item, sequence, parentTurn, err := a.ownedWorkExecution(ctx, tx, grant, in.Target)
	if err != nil {
		return relation, err
	}
	if old.ItemID != item.ItemID || old.WorkID != item.WorkID || sequence <= oldSequence || parentTurn != grant.turn {
		return relation, errors.New("Replacement requires a later actually admitted execution of the same work item in this authorized parent turn")
	}
	if err := (&approvedAgentWork{item: item}).checkCurrent(ctx, tx); err != nil {
		return relation, err
	}
	var replaced bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_relations WHERE user_id=? AND origin_chat=? AND kind='replace_execution' AND source_key=? AND target_key<>?)`,
		grant.identity.User.ID, grant.chat, in.Source.key(), in.Target.key()).Scan(&replaced); err != nil {
		return relation, err
	}
	if replaced {
		return relation, errors.New("This execution already has an explicit replacement")
	}
	relation = agentWorkRelation{Kind: "replace_execution", WorkID: item.WorkID, Source: &in.Source, Target: &in.Target, ItemID: item.ItemID,
		FromRevision: old.ItemRevision, ToRevision: item.ItemRevision, FromSpec: old.SpecRevision, ToSpec: item.SpecRevision, Reason: in.Reason, StopObligation: "preserved"}
	// 单次执行已由写入端限量；远端最多 32 条直报之外，还可能有更早的父转述。
	// 在替代事务内冻结全部既有失败 ID，不按条数截断，也不纳入之后到达的报告。
	rows, err := tx.QueryContext(ctx, `SELECT report_id FROM agent_work_reports WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=?
		AND json_extract(body,'$.status') IN ('failed','blocked')
		UNION ALL SELECT report_id FROM agent_work_parent_reports WHERE user_id=? AND origin_chat=? AND turn_id=? AND item_id=?
		AND json_extract(body,'$.status') IN ('failed','blocked')`, grant.identity.User.ID, grant.chat, in.Source.Server, in.Source.TaskID, in.Source.TurnID,
		grant.identity.User.ID, grant.chat, in.Source.TurnID, in.Source.ItemID)
	if err != nil {
		return relation, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return relation, err
		}
		relation.ResolvedReports = append(relation.ResolvedReports, id)
	}
	if err := rows.Err(); err != nil {
		return relation, err
	}
	if err := rows.Close(); err != nil {
		return relation, err
	}
	return a.insertWorkRelation(ctx, tx, grant, relation, in.Source.key(), in.Target.key())
}

func (a *App) carryWorkRevision(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in agentWorkCarryInput) (agentWorkRelation, error) {
	var relation agentWorkRelation
	if !chatmodel.ValidID(in.ItemID) || in.FromRevision < 1 || in.ToRevision <= in.FromRevision || strings.TrimSpace(in.Reason) == "" || !validWorkText(1024, in.Reason) {
		return relation, errAgentWorkRevision
	}
	old, err := readWorkItem(ctx, tx, grant, agentWorkAssignmentRef{ItemID: in.ItemID, ItemRevision: in.FromRevision})
	if err != nil {
		return relation, err
	}
	item, err := readWorkItem(ctx, tx, grant, agentWorkAssignmentRef{ItemID: in.ItemID, ItemRevision: in.ToRevision})
	if err != nil {
		return relation, err
	}
	if old.WorkID != item.WorkID {
		return relation, errAgentWorkAccess
	}
	if err := (&approvedAgentWork{item: item}).checkCurrent(ctx, tx); err != nil {
		return relation, err
	}
	if in.ReportID != "" {
		var ref agentWorkExecutionRef
		var status string
		err := tx.QueryRowContext(ctx, `SELECT r.server,r.task_id,r.turn_id,'',json_extract(r.body,'$.status') FROM agent_work_reports r JOIN agent_work_assignments a USING(user_id,origin_chat,server,task_id,turn_id)
			WHERE r.user_id=? AND r.origin_chat=? AND r.report_id=? AND a.item_id=? AND a.item_revision=?
			UNION ALL SELECT 'local','',r.turn_id,r.item_id,json_extract(r.body,'$.status') FROM agent_work_parent_reports r JOIN agent_work_parent_executions e USING(user_id,origin_chat,turn_id,item_id)
			WHERE r.user_id=? AND r.origin_chat=? AND r.report_id=? AND e.item_id=? AND e.item_revision=?`,
			grant.identity.User.ID, grant.chat, in.ReportID, in.ItemID, in.FromRevision, grant.identity.User.ID, grant.chat, in.ReportID, in.ItemID, in.FromRevision).
			Scan(&ref.Server, &ref.TaskID, &ref.TurnID, &ref.ItemID, &status)
		if errors.Is(err, sql.ErrNoRows) {
			err = errAgentWorkAccess
		}
		if err != nil {
			return relation, err
		}
		if status == "failed" || status == "blocked" || status == "waiting" {
			return relation, errors.New("Failure, blockage and waiting conclusions cannot be carried forward as unaffected results")
		}
		if err := a.checkParentWorkTarget(ctx, tx, grant, ref); err != nil {
			return relation, err
		}
	}
	relation = agentWorkRelation{Kind: "carry_forward", WorkID: item.WorkID, ItemID: item.ItemID, FromRevision: old.ItemRevision, ToRevision: item.ItemRevision,
		FromSpec: old.SpecRevision, ToSpec: item.SpecRevision, ReportID: in.ReportID, Reason: in.Reason, StopObligation: "preserved"}
	source := in.ItemID + "/" + strconv.Itoa(in.FromRevision) + "/" + in.ReportID
	target := in.ItemID + "/" + strconv.Itoa(in.ToRevision)
	return a.insertWorkRelation(ctx, tx, grant, relation, source, target)
}

func (a *App) insertWorkRelation(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, relation agentWorkRelation, source, target string) (agentWorkRelation, error) {
	prior, err := readWorkJSON[agentWorkRelation](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_relations WHERE user_id=? AND origin_chat=? AND kind=? AND source_key=? AND target_key=?`,
		grant.identity.User.ID, grant.chat, relation.Kind, source, target))
	if err == nil {
		if prior.Reason != relation.Reason {
			return relation, errors.New("An existing relation cannot be rewritten")
		}
		return prior, nil
	}
	if !errors.Is(err, errAgentWorkAccess) {
		return relation, err
	}
	ref := agentWorkAssignmentRef{ItemID: relation.ItemID, ItemRevision: relation.ToRevision}
	if err := a.checkRecoveryItemMutation(ctx, tx, grant, ref); err != nil {
		return relation, err
	}
	relation.ID, relation.CreatedAt = chatmodel.NewID(), time.Now().UnixMilli()
	body, _ := json.Marshal(relation)
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_relations(relation_id,user_id,origin_chat,work_id,kind,source_key,target_key,body) VALUES(?,?,?,?,?,?,?,?)`,
		relation.ID, grant.identity.User.ID, grant.chat, relation.WorkID, relation.Kind, source, target, string(body))
	return relation, err
}

func listWorkRelations(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, work string, after int64) (any, error) {
	if _, err := readWorkSpec(ctx, tx, grant, work, 0); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence,body FROM agent_work_relations WHERE user_id=? AND origin_chat=? AND work_id=? AND sequence>? ORDER BY sequence LIMIT 5`,
		grant.identity.User.ID, grant.chat, work, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := struct {
		Items []agentWorkRelation `json:"items"`
		Next  int64               `json:"next,omitempty"`
	}{Items: []agentWorkRelation{}}
	var sequence int64
	for rows.Next() {
		if len(page.Items) == 4 {
			page.Next = sequence
			break
		}
		var body string
		var relation agentWorkRelation
		if err := rows.Scan(&sequence, &body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &relation); err != nil {
			return nil, err
		}
		page.Items = append(page.Items, relation)
	}
	return page, rows.Err()
}

func workReportReplacement(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, ref agentWorkExecutionRef) (agentWorkRelation, error) {
	relation, err := readWorkJSON[agentWorkRelation](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_relations WHERE user_id=? AND origin_chat=? AND kind='replace_execution' AND source_key=? LIMIT 1`,
		grant.identity.User.ID, grant.chat, ref.key()))
	if errors.Is(err, errAgentWorkAccess) {
		err = nil
	}
	return relation, err
}

func applyWorkReportReplacement(reports []agentWorkReport, relation agentWorkRelation) {
	for i := range reports {
		if reports[i].Status != "failed" && reports[i].Status != "blocked" {
			continue
		}
		for _, id := range relation.ResolvedReports {
			if id == reports[i].ID {
				reports[i].ResolvedBy = relation.ID
				break
			}
		}
	}
}

func (a *App) listParentWorkReports(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in agentWorkReportsInput) (any, error) {
	limit := in.Limit
	if limit == 0 {
		limit = 2
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence,body FROM agent_work_parent_reports WHERE user_id=? AND origin_chat=? AND turn_id=? AND item_id=? AND (?=0 OR sequence<?) ORDER BY sequence DESC LIMIT ?`,
		grant.identity.User.ID, grant.chat, in.TurnID, in.ItemID, in.Before, in.Before, limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := struct {
		Items []agentWorkReport `json:"items"`
		Next  int64             `json:"next,omitempty"`
	}{Items: []agentWorkReport{}}
	var sequence int64
	for rows.Next() {
		if len(page.Items) == limit {
			page.Next = sequence
			break
		}
		var body string
		var report agentWorkReport
		if err := rows.Scan(&sequence, &body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &report); err != nil {
			return nil, err
		}
		page.Items = append(page.Items, report)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	resolved, err := workReportReplacement(ctx, tx, grant, agentWorkExecutionRef{Server: localAgentServer, TurnID: in.TurnID, ItemID: in.ItemID})
	applyWorkReportReplacement(page.Items, resolved)
	return page, err
}
