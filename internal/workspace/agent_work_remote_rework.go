package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	chatmodel "spool/internal/model"
)

const federationWorkReworks = "work-reworks-v1"

// 分享批准与目标副本各自持久化；目标副本不引用源端 Acceptance 外键。
// 两端只保存冻结依据，不保存父 grant，也不宣称跨服务器事务原子性。
const agentWorkRemoteReworkSchema = `
CREATE TABLE IF NOT EXISTS agent_work_remote_rework_shares(
 share_id TEXT PRIMARY KEY, body TEXT NOT NULL,
 user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 origin_chat TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS agent_work_remote_rework_copies(
 task_id TEXT PRIMARY KEY REFERENCES agent_work_remote_copies(task_id) ON DELETE CASCADE,
 body TEXT NOT NULL
);
`

// 旧表只接纳本机执行；保留全部记录和分页序号，同时使服务器成为执行身份的一部分。
func migrateWorkReworkSchema(db *sql.DB) error {
	return execInTransaction(db, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('agent_work_reworks') WHERE name='server')`).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return nil
		}
		var highWater int64
		if err := tx.QueryRow(`SELECT COALESCE(MAX(seq),0) FROM sqlite_sequence WHERE name='agent_work_reworks'`).Scan(&highWater); err != nil {
			return err
		}
		if _, err := tx.Exec(`ALTER TABLE agent_work_reworks RENAME TO agent_work_reworks_legacy; DROP INDEX IF EXISTS agent_work_reworks_item;` + agentWorkReworkSchema); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO agent_work_reworks(sequence,rework_id,user_id,origin_chat,request_id,item_id,item_revision,acceptance_id,server,task_id,turn_id,body)
		 SELECT sequence,rework_id,user_id,origin_chat,request_id,item_id,item_revision,acceptance_id,COALESCE(NULLIF(json_extract(body,'$.target.server'),''),'local'),task_id,turn_id,body FROM agent_work_reworks_legacy;
		 DROP TABLE agent_work_reworks_legacy;`); err != nil {
			return err
		}
		// 删除后的高水位仍是已发出的 after 游标，重建不能再次使用这些序号。
		if _, err := tx.Exec(`DELETE FROM sqlite_sequence WHERE name='agent_work_reworks'`); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO sqlite_sequence(name,seq) SELECT 'agent_work_reworks',MAX(?,COALESCE(MAX(sequence),0)) FROM agent_work_reworks`, highWater)
		return err
	})
}

func validateRemoteWorkRework(request federationAgentPayload) error {
	r := request.WorkRework
	if r == nil {
		return nil
	}
	s := request.WorkShare
	if s == nil || !chatmodel.ValidID(r.ID) || r.RequestID != request.RequestID || r.CreatedTurn != request.OriginTurn ||
		!chatmodel.ValidID(r.CreatedBy) || r.CreatedAt <= 0 || len(r.InputDigest) != 64 || !gitCommitID.MatchString(r.InputDigest) ||
		r.Target != (agentWorkExecutionRef{Server: s.Item.Server}) {
		return errAgentWorkAccess
	}
	c := r.Cause
	if !chatmodel.ValidID(c.AcceptanceID) || !chatmodel.ValidID(c.SubmissionID) || !chatmodel.ValidID(c.CandidateID) ||
		c.WorkID != s.Spec.WorkID || c.SpecRevision != s.Spec.Revision || c.agentWorkAssignmentRef != s.Item.agentWorkAssignmentRef ||
		c.Execution.Server != s.Item.Server || !chatmodel.ValidID(c.Execution.TaskID) || !chatmodel.ValidID(c.Execution.TurnID) || c.Execution.ItemID != "" ||
		c.Kind != "git_commit" || !gitCommitID.MatchString(c.Head) || !gitCommitID.MatchString(c.Tree) || c.Digest != "" ||
		!chatmodel.ValidID(c.DecidedBy) || c.Source != "human_confirmed" && c.Source != "parent_agent" ||
		len(c.ReviewVersion) != 64 || !gitCommitID.MatchString(c.ReviewVersion) || len(c.DecisionVersion) != 64 || !gitCommitID.MatchString(c.DecisionVersion) ||
		c.Reason == "" || !validWorkText(1024, c.Reason) || len(c.Checks) != len(s.Spec.RequiredChecks) || c.UnresolvedReports < 0 || len(c.UnresolvedReportIDs) > c.UnresolvedReports {
		return errAgentWorkAccess
	}
	for i, check := range c.Checks {
		if check.ID != s.Spec.RequiredChecks[i].ID || !validWorkText(160, check.Status, check.Source) || check.EvidenceID != "" && !chatmodel.ValidID(check.EvidenceID) {
			return errAgentWorkAccess
		}
	}
	for _, id := range c.UnresolvedReportIDs {
		if !chatmodel.ValidID(id) {
			return errAgentWorkAccess
		}
	}
	return nil
}

// 接收端也核对原任务的受限分享与已保存候选，不相信跨项目/账号的自报引用。
func checkRemoteReworkTarget(ctx context.Context, query interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, peer, subject, user string, request federationAgentPayload) error {
	r := request.WorkRework
	if r == nil {
		return nil
	}
	if r.CreatedBy != subject || r.Cause.DecidedBy != subject {
		return errAgentWorkAccess
	}
	var shareBody, candidateBody string
	err := query.QueryRowContext(ctx, `SELECT w.body,c.body FROM agent_work_remote_copies w JOIN agent_work_remote_candidates c ON c.task_id=w.task_id AND c.turn_id=w.turn_id WHERE w.task_id=? AND w.turn_id=? AND w.peer_id=? AND w.subject=? AND w.user_id=? AND w.origin_chat=? AND c.candidate_id=?`,
		r.Cause.Execution.TaskID, r.Cause.Execution.TurnID, peer, subject, user, request.OriginChat, r.Cause.CandidateID).Scan(&shareBody, &candidateBody)
	if err != nil {
		return errAgentWorkAccess
	}
	var share remoteWorkShare
	var candidate agentWorkCandidate
	if json.Unmarshal([]byte(shareBody), &share) != nil || json.Unmarshal([]byte(candidateBody), &candidate) != nil ||
		share.Spec.WorkID != r.Cause.WorkID || share.Spec.Revision != r.Cause.SpecRevision || share.Item.agentWorkAssignmentRef != r.Cause.agentWorkAssignmentRef ||
		share.Item.Project != request.Project || share.Item.Backend != request.Backend || share.Item.Workspace != request.WorkspaceID ||
		candidate.ID != r.Cause.CandidateID || candidate.Head != r.Cause.Head || candidate.Tree != r.Cause.Tree || !candidate.Immutable || candidate.Request.Kind != r.Cause.Kind {
		return errAgentWorkAccess
	}
	return nil
}

func (a *App) prepareRemoteWorkRework(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in *remoteAgentOperation) (*agentWorkRework, error) {
	if in.reworkAcceptanceID == "" {
		return nil, nil
	}
	cause, item, err := a.workReworkCause(ctx, tx, grant, in.reworkAcceptanceID)
	if err != nil {
		return nil, err
	}
	if item.agentWorkAssignmentRef != *in.Work || item.Server != in.Server || item.Project != in.Project || item.Backend != in.Backend || item.Workspace != in.WorkspaceID {
		return nil, errAgentWorkRevision
	}
	return &agentWorkRework{ID: chatmodel.NewID(), RequestID: in.RequestID, InputDigest: in.reworkInputDigest, Cause: cause,
		Target: agentWorkExecutionRef{Server: item.Server}, CreatedBy: grant.identity.User.ID, CreatedTurn: grant.turn, CreatedAt: time.Now().UnixMilli()}, nil
}

func (a *App) checkRemoteReworkCurrent(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, work *approvedRemoteWork) error {
	if work.rework == nil || work.recoveryOnly {
		return nil
	}
	cause, _, err := a.workReworkCause(ctx, tx, grant, work.rework.Cause.AcceptanceID)
	if err != nil {
		return err
	}
	if cause.ReviewVersion != work.rework.Cause.ReviewVersion {
		return errAgentWorkRevision
	}
	return nil
}

// 每次实际派发前复核当前事实；回执绑定只保存已经发生的执行，不重放批准。
func (a *App) authorizeRemoteReworkAdmission(ctx context.Context, grant agentMCPGrant, in remoteAgentOperation) error {
	work := in.remoteWork
	if work == nil || work.rework == nil || work.recoveryOnly {
		return nil
	}
	raw, _ := json.Marshal(map[string]string{"acceptance_id": work.rework.Cause.AcceptanceID})
	scoped, err := a.preflightWorkRemoteRecords(ctx, grant, raw, "work.delegate_rework")
	if err != nil {
		return err
	}
	_, err = a.parentWorkOperation(scoped, grant, true, func(tx *sql.Tx) (any, error) {
		if err := checkDelegationLimit(tx.QueryRow, grant, in.delegationLimit); err != nil {
			return nil, err
		}
		if err := (&approvedAgentWork{item: work.share.Item}).checkCurrent(scoped, tx); err != nil {
			return nil, err
		}
		return nil, a.checkRemoteReworkCurrent(scoped, tx, grant, work)
	})
	return err
}

func saveRemoteReworkCopy(ctx context.Context, tx *sql.Tx, request federationAgentPayload, task remoteAgentTask) error {
	if request.WorkRework == nil {
		return nil
	}
	record := *request.WorkRework
	record.Target.TaskID, record.Target.Conversation = task.ID, task.Conversation
	body, err := json.Marshal(record)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_remote_rework_copies(task_id,body) VALUES(?,?) ON CONFLICT(task_id) DO NOTHING`, task.ID, string(body))
	if err != nil {
		return err
	}
	var previous string
	if err := tx.QueryRowContext(ctx, `SELECT body FROM agent_work_remote_rework_copies WHERE task_id=?`, task.ID).Scan(&previous); err != nil {
		return err
	}
	if previous != string(body) {
		return errors.New("Remote rework retry cannot change the frozen handoff")
	}
	return nil
}

func bindRemoteRework(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, work *approvedRemoteWork, task remoteAgentTask) error {
	if work.rework == nil {
		return nil
	}
	record := *work.rework
	record.Target = agentWorkExecutionRef{Server: work.share.Item.Server, TaskID: task.ID, TurnID: task.TurnID, Conversation: task.Conversation}
	body, err := json.Marshal(record)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_reworks(rework_id,user_id,origin_chat,request_id,item_id,item_revision,acceptance_id,server,task_id,turn_id,body) VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(user_id,origin_chat,request_id) DO NOTHING`,
		record.ID, grant.identity.User.ID, grant.chat, record.RequestID, record.Cause.ItemID, record.Cause.ItemRevision, record.Cause.AcceptanceID, record.Target.Server, task.ID, task.TurnID, string(body))
	if err != nil {
		return err
	}
	var previous string
	if err := tx.QueryRowContext(ctx, `SELECT body FROM agent_work_reworks WHERE user_id=? AND origin_chat=? AND request_id=?`, grant.identity.User.ID, grant.chat, record.RequestID).Scan(&previous); err != nil {
		return err
	}
	if previous != string(body) {
		return errors.New("Remote rework receipt changed the frozen execution")
	}
	return nil
}

// 仅从实际投影的两条交接或精确候选开始，递归复核原拒绝依赖；sentinel 不扩展读取权。
func (a *App) preflightWorkReworkRefs(ctx context.Context, grant agentMCPGrant, operation string, items map[agentWorkAssignmentRef]bool, after int64, request string, refs map[string]agentWorkExecutionRef, origins map[string]*workRemoteCandidateOrigin) error {
	var targets []string
	for _, ref := range refs {
		targets = append(targets, ref.Server+":"+ref.TaskID+":"+ref.TurnID)
	}
	for item := range items {
		frontier := targets
		seen := map[string]bool{}
		first := true
		for first || len(frontier) > 0 {
			encodedTargets, _ := json.Marshal(frontier)
			query := `SELECT body FROM agent_work_reworks WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? AND server||':'||task_id||':'||turn_id IN (SELECT value FROM json_each(?))`
			args := []any{grant.identity.User.ID, grant.chat, item.ItemID, item.ItemRevision, string(encodedTargets)}
			if first && operation == "work.delegate_rework" {
				query = `SELECT body FROM agent_work_reworks WHERE user_id=? AND origin_chat=? AND request_id=?`
				args = []any{grant.identity.User.ID, grant.chat, request}
			} else if first && slices.Contains([]string{"work.reworks", "reworks", "review"}, operation) {
				query = `SELECT body FROM agent_work_reworks WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? AND sequence>? ORDER BY sequence LIMIT 2`
				args = []any{grant.identity.User.ID, grant.chat, item.ItemID, item.ItemRevision, after}
			}
			first, frontier = false, nil
			rows, err := a.store.db.QueryContext(ctx, query, args...)
			if err != nil {
				return err
			}
			var records []agentWorkRework
			for rows.Next() {
				var body []byte
				var record agentWorkRework
				if err := rows.Scan(&body); err != nil {
					rows.Close()
					return err
				}
				if json.Unmarshal(body, &record) != nil {
					rows.Close()
					return errAgentWorkAccess
				}
				if !seen[record.ID] {
					seen[record.ID] = true
					records = append(records, record)
				}
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
			for _, record := range records {
				cause := record.Cause.Execution
				frontier = append(frontier, cause.Server+":"+cause.TaskID+":"+cause.TurnID)
				for _, ref := range []agentWorkExecutionRef{cause, record.Target} {
					if ref.Server != localAgentServer {
						refs[ref.key()] = ref
					}
				}
				// 投影还读取原拒绝提交和本项最新提交；最新提交不扩大祖先遍历的起点。
				rows, err := a.store.db.QueryContext(ctx, `SELECT c.body FROM agent_work_candidates c WHERE c.user_id=? AND c.origin_chat=? AND (c.candidate_id=? OR c.candidate_id=(SELECT candidate_id FROM agent_work_submissions WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? ORDER BY sequence DESC LIMIT 1))`,
					grant.identity.User.ID, grant.chat, record.Cause.CandidateID, grant.identity.User.ID, grant.chat, item.ItemID, item.ItemRevision)
				if err != nil {
					return err
				}
				for rows.Next() {
					var body []byte
					var candidate agentWorkCandidate
					if err := rows.Scan(&body); err != nil {
						rows.Close()
						return err
					}
					if json.Unmarshal(body, &candidate) != nil {
						rows.Close()
						return errAgentWorkAccess
					}
					ref := candidate.Request.Execution
					if ref.Server != localAgentServer && candidate.Remote != nil {
						refs[ref.key()], origins[ref.key()] = ref, candidate.Remote
					}
				}
				err = rows.Err()
				rows.Close()
				if err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func remoteReworkExecutionInputBytes(in federationAgentPayload) int {
	size := len(in.Model) + len(in.Effort)
	if len(in.ConfigOptions) != 0 {
		body, _ := json.Marshal(in.ConfigOptions)
		size += len(body)
	}
	return size
}

func remoteReworkApprovalDetail(work *approvedRemoteWork, in *remoteAgentOperation) string {
	if work.rework == nil {
		return ""
	}
	body, _ := json.Marshal(work.rework)
	settings, _ := json.Marshal(in.ConfigOptions)
	return fmt.Sprintf("\n\nRework handoff (frozen reference data):\n%s\n\nMessage:\n%s\nContext:\n%s\nModel: %s\nEffort: %s\nConfiguration: %s", body, in.Message, in.Context, in.Model, in.Effort, settings)
}
