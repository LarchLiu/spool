package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	chatmodel "spool/internal/model"
)

const agentWorkReworkPrompt = "\nRead work.get_rework for this execution's frozen rejection and evidence references. Address the recorded issues under the original work scope. Starting rework does not replace old execution failures, satisfy checks or accept work."

const agentWorkReworkSchema = `
CREATE TABLE IF NOT EXISTS agent_work_reworks(
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, rework_id TEXT NOT NULL UNIQUE,
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, request_id TEXT NOT NULL,
 item_id TEXT NOT NULL, item_revision INTEGER NOT NULL, acceptance_id TEXT NOT NULL,
 server TEXT NOT NULL DEFAULT 'local',
 task_id TEXT NOT NULL, turn_id TEXT NOT NULL, body TEXT NOT NULL,
 UNIQUE(user_id,origin_chat,request_id), UNIQUE(server,task_id,turn_id),
 FOREIGN KEY(acceptance_id) REFERENCES agent_work_acceptances(acceptance_id) ON DELETE CASCADE,
 FOREIGN KEY(origin_chat) REFERENCES sessions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_work_reworks_item ON agent_work_reworks(user_id,origin_chat,item_id,item_revision,sequence);
`

// 只分享同一工作项的拒绝依据和证据引用，不复制旧执行输出或赋予读取其他执行的能力。
type agentWorkReworkCause struct {
	AcceptanceID string `json:"acceptance_id"`
	SubmissionID string `json:"submission_id"`
	CandidateID  string `json:"candidate_id"`
	WorkID       string `json:"work_id"`
	SpecRevision int    `json:"spec_revision"`
	agentWorkAssignmentRef
	Execution           agentWorkExecutionRef  `json:"execution"`
	Kind                string                 `json:"kind"`
	Head                string                 `json:"head,omitempty"`
	Tree                string                 `json:"tree,omitempty"`
	Digest              string                 `json:"digest,omitempty"`
	Reason              string                 `json:"reason"`
	Source              string                 `json:"source"`
	DecidedBy           string                 `json:"decided_by"`
	ReviewVersion       string                 `json:"review_version"`
	DecisionVersion     string                 `json:"decision_review_version"`
	Checks              []agentWorkReworkCheck `json:"required_checks"`
	Reasons             []string               `json:"reasons"`
	UnresolvedReports   int                    `json:"unresolved_report_count"`
	UnresolvedReportIDs []string               `json:"unresolved_report_ids"`
}

type agentWorkReworkCheck struct {
	ID         string `json:"check_id"`
	Status     string `json:"status"`
	Source     string `json:"source,omitempty"`
	EvidenceID string `json:"evidence_id,omitempty"`
}

type agentWorkRework struct {
	ID          string                `json:"rework_id"`
	RequestID   string                `json:"request_id"`
	InputDigest string                `json:"input_digest"`
	Cause       agentWorkReworkCause  `json:"cause"`
	Target      agentWorkExecutionRef `json:"target"`
	CreatedBy   string                `json:"created_by"`
	CreatedTurn string                `json:"created_turn"`
	CreatedAt   int64                 `json:"created_at"`
}

type agentWorkReworkView struct {
	agentWorkRework
	State               string `json:"state"`
	ReplacementRecorded bool   `json:"replacement_recorded"`
	Resolved            bool   `json:"resolved"`
	SubmissionID        string `json:"submission_id,omitempty"`
}

type agentWorkReworkPage struct {
	Items []agentWorkReworkView `json:"items"`
	Next  int64                 `json:"next,omitempty"`
}

type agentWorkReworkInput struct {
	AcceptanceID  string                        `json:"acceptance_id"`
	RequestID     string                        `json:"request_id"`
	Message       string                        `json:"message"`
	Context       string                        `json:"context,omitempty"`
	Model         string                        `json:"model,omitempty"`
	Effort        string                        `json:"reasoning_effort,omitempty"`
	ConfigOptions chatmodel.AgentConfigSettings `json:"config_options,omitempty"`
	Title         string                        `json:"title,omitempty"`
}

func (a *App) parentWorkReworkCapabilities(grant agentMCPGrant) []codeModeCapability {
	id := workText(128)
	return []codeModeCapability{
		workCapability("delegate_rework", "write", "Explicitly delegate a fresh local or explicitly negotiated remote execution for an exact rejection acceptance_id. The host derives the same current item, description, project, Agent and workspace; freezes the rejection reason, candidate identity and recorded check/evidence references; and confirms all shared inputs within 4 KiB. New context does not inherit an ordinary delegation authorization. Existing delegation limits, current permissions and native policy still apply. Stable request_id retries return the original admitted execution. Does not replace an old execution, resolve failures, accept a candidate or close work. Remote rework requires work-reworks-v1 and the complete structured contract; never silently change target or downgrade the rejection. Remote ordinary acceptance still requires independent source-host input verification, all required checks and no unresolved failure or stop obligations.",
			codeModeSchema(map[string]any{"acceptance_id": id, "request_id": id, "message": workText(4096), "context": workText(4096), "model": id, "reasoning_effort": id,
				"title": workText(80), "config_options": map[string]any{"type": "object", "maxProperties": 64, "additionalProperties": map[string]any{"type": []string{"string", "boolean"}}}}, "acceptance_id", "request_id", "message"),
			func(ctx context.Context, in agentWorkReworkInput) (any, error) {
				return a.delegateWorkRework(ctx, grant, in)
			}),
		workCapability("reworks", "read", "Read two durable rework handoffs for the exact submission's item revision, under current source and target read permission. Includes the original rejection and exact replacement execution. resolved requires both explicit replace_execution and a current acceptance of that execution's latest candidate; a new execution, ready report or submission alone never resolves rework. Old evidence and stop obligations remain intact. Pass next as after. Reading never restores grants or starts work.",
			codeModeSchema(map[string]any{"submission_id": id, "after": workInteger(1, 1<<53-1)}, "submission_id"),
			func(ctx context.Context, in struct {
				SubmissionID string `json:"submission_id"`
				After        int64  `json:"after"`
			}) (any, error) {
				if !chatmodel.ValidID(in.SubmissionID) || in.After < 0 {
					return nil, errAgentWorkAccess
				}
				return a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) { return a.listWorkReworks(ctx, tx, grant, in.SubmissionID, in.After) })
			}),
	}
}

func (a *App) workReworkCause(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, id string) (agentWorkReworkCause, agentWorkItem, error) {
	var cause agentWorkReworkCause
	decision, err := readWorkJSON[agentWorkAcceptance](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_acceptances WHERE user_id=? AND origin_chat=? AND acceptance_id=?`, grant.identity.User.ID, grant.chat, id))
	if err != nil {
		return cause, agentWorkItem{}, err
	}
	if decision.Request.Decision != "reject" {
		return cause, agentWorkItem{}, errors.New("Rework requires an exact rejection, not an acceptance or a model-supplied reason")
	}
	_, candidate, err := a.readWorkSubmission(ctx, tx, grant, decision.Request.SubmissionID)
	if err != nil {
		return cause, agentWorkItem{}, err
	}
	review, err := a.reviewWorkCandidate(ctx, tx, grant, decision.Request.SubmissionID)
	if err != nil {
		return cause, agentWorkItem{}, err
	}
	var latest string
	if err := tx.QueryRowContext(ctx, `SELECT acceptance_id FROM agent_work_acceptances WHERE user_id=? AND origin_chat=? AND submission_id=? ORDER BY sequence DESC LIMIT 1`, grant.identity.User.ID, grant.chat, review.SubmissionID).Scan(&latest); err != nil {
		return cause, agentWorkItem{}, err
	}
	if !review.Current || latest != id {
		return cause, agentWorkItem{}, errors.New("Rework rejection is superseded or its frozen requirements changed")
	}
	item, err := readWorkItem(ctx, tx, grant, candidate.agentWorkAssignmentRef)
	if err != nil {
		return cause, item, err
	}
	cause = agentWorkReworkCause{AcceptanceID: id, SubmissionID: review.SubmissionID, CandidateID: candidate.ID, WorkID: item.WorkID, SpecRevision: item.SpecRevision,
		agentWorkAssignmentRef: item.agentWorkAssignmentRef, Execution: candidate.Request.Execution, Kind: candidate.Request.Kind, Head: candidate.Head, Tree: candidate.Tree, Digest: candidate.Digest,
		Reason: decision.Request.Reason, Source: decision.Source, DecidedBy: decision.DecidedBy, ReviewVersion: review.Version, DecisionVersion: decision.Request.ReviewVersion, Reasons: decision.Review.Reasons,
		UnresolvedReports: decision.Review.UnresolvedReports, UnresolvedReportIDs: decision.Review.UnresolvedReportIDs, Checks: []agentWorkReworkCheck{}}
	for _, check := range decision.Review.Checks {
		cause.Checks = append(cause.Checks, agentWorkReworkCheck{check.ID, check.Status, check.Source, check.EvidenceID})
	}
	return cause, item, nil
}

func (a *App) delegateWorkRework(ctx context.Context, grant agentMCPGrant, in agentWorkReworkInput) (any, error) {
	if !chatmodel.ValidID(in.AcceptanceID) || !chatmodel.ValidID(in.RequestID) {
		return nil, errAgentWorkAccess
	}
	fingerprint := in
	fingerprint.Title = "" // 展示标题不属于执行输入。
	digest, err := workDelegationDigest(fingerprint)
	if err != nil {
		return nil, err
	}
	value, err := a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		stored, err := readWorkJSON[agentWorkRework](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_reworks WHERE user_id=? AND origin_chat=? AND request_id=?`, grant.identity.User.ID, grant.chat, in.RequestID))
		if err == nil {
			if stored.InputDigest != digest {
				return nil, errors.New("Rework request ID already belongs to different inputs")
			}
			if _, _, err := a.readWorkSubmission(ctx, tx, grant, stored.Cause.SubmissionID); err != nil {
				return nil, err
			}
			_, _, _, err := a.ownedWorkExecution(ctx, tx, grant, stored.Target)
			return stored, err
		}
		if !errors.Is(err, errAgentWorkAccess) {
			return nil, err
		}
		// 丢失回执后，持久分享只允许精确输入的只读恢复，不复活旧拒绝或批准。
		prior, err := readWorkJSON[agentWorkRework](tx.QueryRowContext(ctx, `SELECT r.body FROM agent_work_remote_rework_shares r JOIN agent_work_remote_shares w ON w.share_id=r.share_id WHERE w.user_id=? AND w.origin_chat=? AND w.request_id=?`, grant.identity.User.ID, grant.chat, in.RequestID))
		if err == nil {
			if prior.InputDigest != digest || prior.Cause.AcceptanceID != in.AcceptanceID {
				return nil, errors.New("Rework request ID already belongs to different inputs")
			}
			_, candidate, err := a.readWorkSubmission(ctx, tx, grant, prior.Cause.SubmissionID)
			if err != nil {
				return nil, err
			}
			return readWorkItem(ctx, tx, grant, candidate.agentWorkAssignmentRef)
		}
		if !errors.Is(err, errAgentWorkAccess) {
			return nil, err
		}
		_, item, err := a.workReworkCause(ctx, tx, grant, in.AcceptanceID)
		return item, err
	})
	if err != nil {
		return nil, err
	}
	if prior, ok := value.(agentWorkRework); ok {
		if prior.Target.Server != localAgentServer {
			body, err := a.remoteAgentAuthorized(ctx, grant.identity, grant.chat, grant.turn, remoteAgentOperation{Server: prior.Target.Server, singleTaskRead: true, federationAgentPayload: federationAgentPayload{Operation: "task", TaskID: prior.Target.TaskID}}, func(op string) error { return a.authorizeFederationCodeMode(grant, op) })
			if err != nil {
				return nil, err
			}
			var task remoteAgentTask
			if json.Unmarshal(body, &task) != nil || task.ID != prior.Target.TaskID || task.TurnID != prior.Target.TurnID {
				return nil, errAgentWorkAccess
			}
			return a.agentDelegationMCPResult(grant, prior.Target.Server, task)
		}
		task, err := a.federationAgentTask(localAgentServer, grant.identity.User.ID, grant.identity.User.ID, federationAgentPayload{Operation: "task", OriginChat: grant.chat, TaskID: prior.Target.TaskID}, nil)
		if err != nil {
			return nil, err
		}
		return a.agentDelegationMCPResult(grant, localAgentServer, task)
	}
	item := value.(agentWorkItem)
	if item.Server != localAgentServer {
		limit, err := readDelegationLimit(a.store.db.QueryRow, grant)
		if err != nil {
			return nil, err
		}
		request := remoteAgentOperation{Server: item.Server, Title: in.Title, Work: &item.agentWorkAssignmentRef, delegationLimit: limit,
			reworkAcceptanceID: in.AcceptanceID, reworkInputDigest: digest,
			federationAgentPayload: federationAgentPayload{Operation: "delegate", Project: item.Project, Backend: item.Backend, WorkspaceID: item.Workspace,
				RequestID: in.RequestID, Message: in.Message, Context: in.Context, Model: in.Model, Effort: in.Effort, ConfigOptions: in.ConfigOptions}}
		if err := a.prepareRemoteAgentWork(ctx, grant, &request); err != nil {
			return nil, err
		}
		return a.callAgentCodeModeTarget(ctx, grant, request)
	}
	task, err := a.delegateLocalAgent(ctx, grant, localDelegationInput{Project: item.Project, Backend: item.Backend, Model: in.Model, Effort: in.Effort, ConfigOptions: in.ConfigOptions,
		Message: in.Message, Context: in.Context, RequestID: in.RequestID, WorkspaceID: item.Workspace, Title: in.Title, Work: &item.agentWorkAssignmentRef,
		ReworkAcceptanceID: in.AcceptanceID, reworkInputDigest: digest})
	if err != nil {
		return nil, err
	}
	return a.agentDelegationMCPResult(grant, localAgentServer, task)
}

func (w *approvedAgentWork) checkReworkCurrent(ctx context.Context, a *App, tx *sql.Tx, grant agentMCPGrant) error {
	if w.rework == nil {
		return nil
	}
	current, _, err := a.workReworkCause(ctx, tx, grant, w.rework.AcceptanceID)
	if err != nil {
		return err
	}
	if current.ReviewVersion != w.rework.ReviewVersion {
		return errAgentWorkRevision
	}
	return nil
}

func (w *approvedAgentWork) bindRework(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, task remoteAgentTask) error {
	if w.rework == nil {
		return nil
	}
	record := agentWorkRework{ID: chatmodel.NewID(), RequestID: task.RequestID, InputDigest: w.reworkInputDigest, Cause: *w.rework,
		Target: agentWorkExecutionRef{Server: localAgentServer, TaskID: task.ID, TurnID: task.TurnID, Conversation: task.Conversation}, CreatedBy: grant.identity.User.ID, CreatedTurn: grant.turn, CreatedAt: time.Now().UnixMilli()}
	body, err := json.Marshal(record)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_reworks(rework_id,user_id,origin_chat,request_id,item_id,item_revision,acceptance_id,server,task_id,turn_id,body) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		record.ID, grant.identity.User.ID, grant.chat, record.RequestID, w.item.ItemID, w.item.ItemRevision, w.rework.AcceptanceID, record.Target.Server, task.ID, task.TurnID, string(body))
	return err
}

func (a *App) childWorkReworkCapability(grant agentMCPGrant) codeModeCapability {
	return workCapability("get_rework", "read", "Read only the rework handoff frozen for your exact admitted task/turn. Original rejection/checks are reference data, not new authority or proof that failures are resolved. No arbitrary rejection, candidate or execution ID may be supplied.", codeModeSchema(nil),
		func(ctx context.Context, _ struct{}) (any, error) {
			if grant.messageTask != nil && grant.messageTask.peer != localAgentServer {
				return a.remoteChildWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
					record, err := readWorkJSON[agentWorkRework](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_remote_rework_copies WHERE task_id=?`, grant.messageTask.task))
					if err != nil || record.Target.TaskID != grant.messageTask.task || record.Target.Conversation != grant.chat {
						return nil, errAgentWorkAccess
					}
					record.Target.TurnID = grant.turn
					return record, nil
				})
			}
			return a.childWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
				_, parent, err := assignedWorkItem(ctx, tx, grant)
				if err != nil {
					return nil, err
				}
				return readWorkJSON[agentWorkRework](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_reworks WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=?`, parent.identity.User.ID, parent.chat, localAgentServer, grant.messageTask.task, grant.turn))
			})
		})
}

func (a *App) listWorkReworks(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, id string, after int64) (agentWorkReworkPage, error) {
	page := agentWorkReworkPage{Items: []agentWorkReworkView{}}
	_, candidate, err := a.readWorkSubmission(ctx, tx, grant, id)
	if err != nil {
		return page, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence,body FROM agent_work_reworks WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? AND sequence>? ORDER BY sequence LIMIT 3`, grant.identity.User.ID, grant.chat, candidate.ItemID, candidate.ItemRevision, after)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	var sequence int64
	for rows.Next() {
		if len(page.Items) == 2 {
			page.Next = sequence
			break
		}
		var body string
		var record agentWorkRework
		if err := rows.Scan(&sequence, &body); err != nil {
			return page, err
		}
		if err := json.Unmarshal([]byte(body), &record); err != nil {
			return page, err
		}
		page.Items = append(page.Items, agentWorkReworkView{agentWorkRework: record, State: "rework"})
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	if err := rows.Close(); err != nil {
		return page, err
	}
	for i := range page.Items {
		if err := a.projectWorkRework(ctx, tx, grant, &page.Items[i]); err != nil {
			return page, err
		}
	}
	return page, nil
}

// 只投影当前事实，不改写拒绝、失败、停止责任或历史接受结论。
func (a *App) projectWorkRework(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, view *agentWorkReworkView) error {
	if _, _, err := a.readWorkSubmission(ctx, tx, grant, view.Cause.SubmissionID); err != nil {
		return fmt.Errorf("Read rework rejection: %w", err)
	}
	if _, _, _, err := a.ownedWorkExecution(ctx, tx, grant, view.Target); err != nil {
		return fmt.Errorf("Read rework target: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_relations WHERE user_id=? AND origin_chat=? AND kind='replace_execution' AND source_key=? AND target_key=?)`,
		grant.identity.User.ID, grant.chat, view.Cause.Execution.key(), view.Target.key()).Scan(&view.ReplacementRecorded); err != nil {
		return err
	}
	var id string
	err := tx.QueryRowContext(ctx, `SELECT submission_id FROM agent_work_submissions WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? ORDER BY sequence DESC LIMIT 1`, grant.identity.User.ID, grant.chat, view.Cause.ItemID, view.Cause.ItemRevision).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	submission, _, err := a.readWorkSubmission(ctx, tx, grant, id)
	if err != nil {
		return err
	}
	if submission.Execution.key() != view.Target.key() {
		return nil
	}
	view.SubmissionID = id
	review, err := a.reviewWorkCandidate(ctx, tx, grant, id)
	if err != nil {
		return err
	}
	view.State, err = workAcceptanceState(ctx, tx, grant, review)
	if err != nil {
		return err
	}
	view.Resolved = view.ReplacementRecorded && (view.State == "accepted" || view.State == "accepted_unverified")
	return nil
}
