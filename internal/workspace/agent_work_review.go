package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"slices"

	chatmodel "spool/internal/model"
)

type agentWorkReview struct {
	SubmissionID string `json:"submission_id"`
	CandidateID  string `json:"candidate_id"`
	WorkID       string `json:"work_id"`
	SpecRevision int    `json:"spec_revision"`
	agentWorkAssignmentRef
	Version             string                   `json:"review_version"`
	Current             bool                     `json:"current"`
	OrdinaryEligible    bool                     `json:"ordinary_eligible"`
	HumanEligible       bool                     `json:"human_eligible"`
	Checks              []agentWorkRequiredCheck `json:"required_checks"`
	Verification        string                   `json:"verification"`
	ExecutionStatus     string                   `json:"last_execution_status"`
	ReportID            string                   `json:"report_id"`
	ReportStatus        string                   `json:"reported_status"`
	ReportCurrent       bool                     `json:"report_current"`
	EvidenceCount       int                      `json:"evidence_count"`
	CheckReadCount      int                      `json:"check_read_count"`
	UnresolvedReports   int                      `json:"unresolved_report_count"`
	UnresolvedReportIDs []string                 `json:"unresolved_report_ids"`
	Reasons             []string                 `json:"reasons"`
	// 仅用于接受前重验，来源是已纳入版本指纹的精确收据，不写回审阅 JSON。
	verifiedFiles          [][]workReviewArtifact
	gitIntegrity           bool
	commandSnapshots       []workCommandSnapshot
	remoteIdentityVerified bool
}

func (r *agentWorkReview) reason(reason string) {
	if !slices.Contains(r.Reasons, reason) {
		r.Reasons = append(r.Reasons, reason)
	}
}

// 带标签且逐条编码，覆盖全部有界事实；返回只包含摘要，不复制报告/原生正文。
func writeWorkReviewFact(h hash.Hash, key string, value any) error {
	body, err := json.Marshal(struct {
		Key   string
		Value any
	}{key, value})
	if err != nil {
		return err
	}
	_, err = h.Write(append(body, '\n'))
	return err
}

func workReviewBodies(ctx context.Context, tx *sql.Tx, h hash.Hash, key, query string, limit int, args ...any) ([]json.RawMessage, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bodies := []json.RawMessage{}
	for rows.Next() {
		if len(bodies) >= limit {
			return nil, errors.New("Candidate review exceeds its bounded fact budget; no decision was recorded")
		}
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		if err := writeWorkReviewFact(h, key, json.RawMessage(body)); err != nil {
			return nil, err
		}
		bodies = append(bodies, json.RawMessage(body))
	}
	return bodies, rows.Err()
}

// 跨执行/修订的历史没有总量上限。按表内序号翻页，限制排序和解码占用；
// 分页边界不写入摘要；h 为 nil 时由 visit 选择与候选关联的事实写入。
func walkWorkReviewHistory(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, h hash.Hash, key, query, scope string, visit func([]byte) error) error {
	const pageSize = 256
	var after int64
	for {
		rows, err := tx.QueryContext(ctx, query, grant.identity.User.ID, grant.chat, scope, after, pageSize)
		if err != nil {
			return err
		}
		count := 0
		for rows.Next() {
			var body []byte
			if err = rows.Scan(&after, &body); err != nil {
				break
			}
			if h != nil {
				if err = writeWorkReviewFact(h, key, json.RawMessage(body)); err != nil {
					break
				}
			}
			if err = visit(body); err != nil {
				break
			}
			count++
		}
		rows.Close()
		if err != nil {
			return err
		}
		if rows.Err() != nil || count < pageSize {
			return rows.Err()
		}
	}
}

func (a *App) reviewWorkCandidate(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, id string) (agentWorkReview, error) {
	submission, candidate, err := a.readWorkSubmission(ctx, tx, grant, id)
	if err != nil {
		return agentWorkReview{}, err
	}
	r := agentWorkReview{SubmissionID: id, CandidateID: candidate.ID, WorkID: candidate.WorkID, SpecRevision: candidate.SpecRevision,
		agentWorkAssignmentRef: candidate.agentWorkAssignmentRef, Current: true, Verification: "unverified", ExecutionStatus: "unknown", ReportID: submission.Request.ReportID,
		UnresolvedReportIDs: []string{}, Reasons: []string{}}
	h := sha256.New()
	for _, fact := range []struct {
		key   string
		value any
	}{{"submission", submission}, {"candidate", candidate}} {
		if err := writeWorkReviewFact(h, fact.key, fact.value); err != nil {
			return r, err
		}
	}
	item, err := readWorkItem(ctx, tx, grant, candidate.agentWorkAssignmentRef)
	if err != nil {
		return r, err
	}
	spec, err := readWorkSpec(ctx, tx, grant, candidate.WorkID, candidate.SpecRevision)
	if err != nil {
		return r, err
	}
	latestSpec, err := readWorkSpec(ctx, tx, grant, candidate.WorkID, 0)
	if err != nil {
		return r, err
	}
	latestItem, err := readWorkItem(ctx, tx, grant, agentWorkAssignmentRef{ItemID: candidate.ItemID})
	if err != nil {
		return r, err
	}
	var latestSubmission string
	if err := tx.QueryRowContext(ctx, `SELECT submission_id FROM agent_work_submissions WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? ORDER BY sequence DESC LIMIT 1`, grant.identity.User.ID, grant.chat, candidate.ItemID, candidate.ItemRevision).Scan(&latestSubmission); err != nil {
		return r, err
	}
	for _, fact := range []struct {
		key   string
		value any
	}{{"item", item}, {"spec", spec}, {"latest_spec", latestSpec}, {"latest_item", latestItem}, {"latest_submission", latestSubmission}} {
		if err := writeWorkReviewFact(h, fact.key, fact.value); err != nil {
			return r, err
		}
	}
	if latestSpec.Revision != candidate.SpecRevision || latestItem.ItemRevision != candidate.ItemRevision {
		r.Current = false
		r.reason("requirements_changed")
	}
	if latestSubmission != id {
		r.Current = false
		r.reason("submission_superseded")
	}

	candidateKey := candidate.Request.Execution.key()
	// 同工作中其他工作项的替代/修订不改变本候选；本工作项的关系仍完整入指纹。
	err = walkWorkReviewHistory(ctx, tx, grant, nil, "relation", `SELECT sequence,body FROM agent_work_relations
		WHERE user_id=? AND origin_chat=? AND work_id=? AND sequence>? ORDER BY sequence LIMIT ?`, candidate.WorkID, func(body []byte) error {
		var relation agentWorkRelation
		if err := json.Unmarshal(body, &relation); err != nil {
			return err
		}
		if relation.ItemID != candidate.ItemID {
			return nil
		}
		if err := writeWorkReviewFact(h, "relation", json.RawMessage(body)); err != nil {
			return err
		}
		if relation.Kind == "replace_execution" && relation.Source != nil && relation.Source.key() == candidateKey {
			r.Current = false
			r.reason("execution_replaced")
		}
		return nil
	})
	if err != nil {
		return r, err
	}
	// 保留原 ORDER BY source,sequence 的 parent、worker 顺序。旧修订/旧执行的失败
	// 只按替代时已记录的报告 ID 处置，不能把后来追加的失败一并解除。
	for _, query := range []string{
		`SELECT sequence,body FROM agent_work_parent_reports WHERE user_id=? AND origin_chat=? AND item_id=? AND sequence>? ORDER BY sequence LIMIT ?`,
		`SELECT r.sequence,r.body FROM agent_work_reports r JOIN agent_work_assignments a USING(user_id,origin_chat,server,task_id,turn_id)
		 WHERE r.user_id=? AND r.origin_chat=? AND a.item_id=? AND r.sequence>? ORDER BY r.sequence LIMIT ?`,
	} {
		err := walkWorkReviewHistory(ctx, tx, grant, h, "report", query, candidate.ItemID, func(body []byte) error {
			var report agentWorkReport
			if err := json.Unmarshal(body, &report); err != nil {
				return err
			}
			if report.Status != "failed" && report.Status != "blocked" {
				return nil
			}
			ref := agentWorkExecutionRef{Server: report.Server, TaskID: report.TaskID, TurnID: report.TurnID, ItemID: report.ItemID}
			relation, err := workReportReplacement(ctx, tx, grant, ref)
			if err != nil {
				return err
			}
			if !slices.Contains(relation.ResolvedReports, report.ID) {
				r.UnresolvedReports++
				if len(r.UnresolvedReportIDs) < 8 {
					r.UnresolvedReportIDs = append(r.UnresolvedReportIDs, report.ID)
				}
			}
			return nil
		})
		if err != nil {
			return r, err
		}
	}
	// 选定报告的后继判断另取同一精确执行的最新报告。
	selected, err := readCandidateWorkReport(ctx, tx, grant, candidate, submission.Request.ReportID)
	if err != nil {
		return r, err
	}
	r.ReportStatus = selected.Status
	ref := candidate.Request.Execution
	var latestReport string
	if ref.TaskID == "" {
		err = tx.QueryRowContext(ctx, `SELECT report_id FROM agent_work_parent_reports WHERE user_id=? AND origin_chat=? AND turn_id=? AND item_id=? ORDER BY sequence DESC LIMIT 1`, grant.identity.User.ID, grant.chat, ref.TurnID, candidate.ItemID).Scan(&latestReport)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT report_id FROM agent_work_reports WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=? ORDER BY sequence DESC LIMIT 1`, grant.identity.User.ID, grant.chat, ref.Server, ref.TaskID, ref.TurnID).Scan(&latestReport)
	}
	if err != nil {
		return r, err
	}
	if err := writeWorkReviewFact(h, "latest_report", latestReport); err != nil {
		return r, err
	}
	r.ReportCurrent = latestReport == selected.ID
	if !r.ReportCurrent {
		r.reason("report_superseded")
	}
	if r.UnresolvedReports > 0 {
		r.reason("unresolved_failed_or_blocked_reports")
	}
	if err := a.reviewWorkExecutions(ctx, tx, grant, candidate, h, &r); err != nil {
		return r, err
	}
	for _, query := range []struct{ key, sql string }{
		{"evidence", `SELECT body FROM agent_work_evidence WHERE user_id=? AND origin_chat=? AND candidate_id=? ORDER BY sequence LIMIT 33`},
		{"check_read", `SELECT body FROM agent_work_check_reads WHERE user_id=? AND origin_chat=? AND candidate_id=? ORDER BY sequence LIMIT 33`},
	} {
		bodies, err := workReviewBodies(ctx, tx, h, query.key, query.sql, 32, grant.identity.User.ID, grant.chat, candidate.ID)
		if err != nil {
			return r, err
		}
		if query.key == "evidence" {
			r.EvidenceCount = len(bodies)
		} else {
			r.CheckReadCount = len(bodies)
			for _, body := range bodies {
				var read agentWorkCheckRead
				if err := json.Unmarshal(body, &read); err != nil {
					return r, err
				}
				if read.Status == "failed" || read.Status == "declined" || read.ExitCode != nil && *read.ExitCode != 0 {
					r.reason("failed_native_observation")
				}
			}
		}
	}
	if candidate.Remote != nil {
		proof, err := workRemoteProof(ctx, grant, candidate.Request.Execution)
		if err != nil {
			return r, err
		}
		if candidate.Remote.ScopeDigest != proof.Origin.ScopeDigest {
			r.Current = false
			r.reason("remote_scope_changed")
		}
	}
	if err := reviewWorkRequiredChecks(ctx, tx, grant, candidate, spec, h, &r); err != nil {
		return r, err
	}
	var inputIssue string
	inputErr := tx.QueryRowContext(ctx, `SELECT reason FROM agent_work_recovery_inputs WHERE user_id=? AND origin_chat=? AND candidate_id=?`, grant.identity.User.ID, grant.chat, candidate.ID).Scan(&inputIssue)
	if inputErr != nil && !errors.Is(inputErr, sql.ErrNoRows) {
		return r, inputErr
	}
	if inputIssue != "" {
		r.Current = false
		r.reason(inputIssue)
		if err := writeWorkReviewFact(h, "current_candidate_inputs", inputIssue); err != nil {
			return r, err
		}
	}
	identityVerified := candidate.IdentityVerified || candidate.Remote != nil && r.remoteIdentityVerified
	if !candidate.Immutable || !identityVerified {
		r.reason("candidate_write_coordination_unverified")
	}
	r.HumanEligible = r.Current && r.ReportCurrent && len(spec.RequiredChecks) > 0 && r.UnresolvedReports == 0 &&
		(r.ExecutionStatus == "completed" || r.ExecutionStatus == "parent_execution_available")
	for _, check := range r.Checks {
		if check.Status != "passed" {
			r.HumanEligible = false
		}
	}
	for _, reason := range []string{"stop_obligation_unconfirmed", "work_execution_query_uncertain", "failed_native_observation", "failed_host_check", "host_check_running", "host_check_stop_unconfirmed", "failed_independent_review", "independent_review_running", "execution_facts_conflict", "unresolved_failed_executions"} {
		if slices.Contains(r.Reasons, reason) {
			r.HumanEligible = false
		}
	}
	r.OrdinaryEligible = r.HumanEligible && candidate.Immutable && identityVerified
	if r.OrdinaryEligible {
		r.Verification = r.Checks[0].Source
		for _, check := range r.Checks {
			if check.Source != r.Verification {
				r.Verification = "verified"
				break
			}
		}
	}
	if err := writeWorkReviewFact(h, "qualification", r); err != nil {
		return r, err
	}
	r.Version = hex.EncodeToString(h.Sum(nil))
	return r, nil
}

func (a *App) reviewWorkExecutions(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, candidate agentWorkCandidate, h hash.Hash, r *agentWorkReview) error {
	type executionFact struct{ Server, TaskID, TurnID, ItemID, Status, QueryIssue, StopState string }
	// 旧版本在首次查询前可能只有任务表写入了终态。逐条核对所有本机执行，不借会话进度或其他轮次证明成功。
	rows, err := tx.QueryContext(ctx, `SELECT * FROM (
		SELECT j.peer_id,j.task_id,j.turn_id,a.item_id,j.last_status,j.query_issue,j.stop_state,COALESCE(t.state,''),j.origin_turn,j.orphan_verified_at FROM agent_delegation_executions j
		JOIN agent_work_assignments a ON a.user_id=j.user_id AND a.origin_chat=j.origin_chat AND a.server=j.peer_id AND a.task_id=j.task_id AND a.turn_id=j.turn_id
		JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision
		LEFT JOIN federation_agent_tasks t ON j.peer_id='local' AND t.peer_id=j.peer_id AND t.subject=j.user_id AND t.origin_chat=j.origin_chat
		 AND t.id=j.task_id AND t.chat_id=a.conversation_id AND json_extract(t.body,'$.task_id')=j.task_id
		 AND json_extract(t.body,'$.turn_id')=j.turn_id AND json_extract(t.body,'$.status')=t.state
		WHERE j.user_id=? AND j.origin_chat=? AND i.work_id=?
		UNION ALL SELECT 'local','',p.turn_id,p.item_id,COALESCE(t.status,''),'','','',p.turn_id,0 FROM agent_work_parent_executions p
		JOIN agent_work_items i ON i.item_id=p.item_id AND i.revision=p.item_revision
		LEFT JOIN agent_work_parent_terminals t ON t.origin_chat=p.origin_chat AND t.turn_id=p.turn_id
		WHERE p.user_id=? AND p.origin_chat=? AND i.work_id=?
		) ORDER BY 1,2,3,4`, grant.identity.User.ID, grant.chat, candidate.WorkID, grant.identity.User.ID, grant.chat, candidate.WorkID)
	if err != nil {
		return err
	}
	defer rows.Close()
	parent, live := a.store.runtimeTurn(grant.chat)
	active := ""
	if live && parent.Status == chatmodel.StatusRunning {
		active = parent.ID
	}
	selected := candidate.Request.Execution
	var selectedTask struct{ ID, Turn, State, Status string }
	for rows.Next() {
		var fact executionFact
		var state, originTurn string
		var orphanVerifiedAt int64
		if err := rows.Scan(&fact.Server, &fact.TaskID, &fact.TurnID, &fact.ItemID, &fact.Status, &fact.QueryIssue, &fact.StopState, &state, &originTurn, &orphanVerifiedAt); err != nil {
			return err
		}
		if access, ok := ctx.Value(workRemoteAccessKey{}).(*workRemoteAccess); ok && access.ExecutionIssues[(agentWorkExecutionRef{Server: fact.Server, TaskID: fact.TaskID, TurnID: fact.TurnID}).key()] {
			fact.QueryIssue = "remote_execution_query_unavailable"
		}
		journal := fact.Status
		// 旧父回合留下的待完成 Worker 未经核实，仍是整个工作的执行责任。
		if fact.TaskID != "" && originTurn != active && orphanVerifiedAt == 0 && (delegationTaskPending(journal) || journal == "interrupted") {
			fact.QueryIssue = "original_parent_turn_inactive"
		}
		conflict := false
		if fact.TaskID == "" {
			if fact.Status == "completed" || fact.Status == "" && live && parent.ID == fact.TurnID && parent.Status == chatmodel.StatusRunning {
				fact.Status = "parent_execution_available"
			} else if !delegationTaskTerminal(fact.Status) {
				fact.Status = "unknown"
			}
		} else if fact.Server == localAgentServer {
			conflict = delegationTaskTerminal(journal) && journal != state
			fact.Status = state
			if !delegationTaskPending(state) && !delegationTaskTerminal(state) {
				fact.Status = "unknown"
			}
		}
		if fact.ItemID == candidate.ItemID {
			if err := writeWorkReviewFact(h, "execution", fact); err != nil {
				return err
			}
			// 两个终态冲突时都属于本工作项事实，不能共享同一版本。
			if conflict {
				if err := writeWorkReviewFact(h, "conflicting_journal_status", journal); err != nil {
					return err
				}
			}
		} else {
			// 其他工作项的正常准入/进展不撤销接受；只纳入真实的工作级阻塞边界。
			stop := fact.StopState
			if stop == "confirmed" {
				stop = ""
			}
			if stop != "" || fact.QueryIssue != "" {
				blocker := struct {
					Execution             agentWorkExecutionRef
					QueryIssue, StopState string
				}{agentWorkExecutionRef{Server: fact.Server, TaskID: fact.TaskID, TurnID: fact.TurnID, ItemID: fact.ItemID}, fact.QueryIssue, stop}
				if err := writeWorkReviewFact(h, "work_execution_blocker", blocker); err != nil {
					return err
				}
			}
		}
		// 失去运行时归属的父执行与缺少精确任务记录的 Worker 都必须显式处置。
		if fact.ItemID == candidate.ItemID && (conflict || fact.Status == "unknown" || slices.Contains([]string{"failed", "stopped", "interrupted"}, fact.Status)) {
			ref := agentWorkExecutionRef{Server: fact.Server, TaskID: fact.TaskID, TurnID: fact.TurnID, ItemID: fact.ItemID}
			relation, err := workReportReplacement(ctx, tx, grant, ref)
			if err != nil {
				return err
			}
			if relation.ID == "" {
				if conflict {
					r.reason("execution_facts_conflict")
				}
				if fact.Status == "unknown" {
					r.reason("work_execution_query_uncertain")
				} else {
					r.reason("unresolved_failed_executions")
				}
			}
		}
		if fact.StopState != "" && fact.StopState != "confirmed" {
			r.reason("stop_obligation_unconfirmed")
		}
		if fact.QueryIssue != "" {
			r.reason("work_execution_query_uncertain")
		}
		if fact.ItemID == candidate.ItemID && fact.Server == selected.Server && fact.TaskID == selected.TaskID && fact.TurnID == selected.TurnID {
			selectedTask.ID, selectedTask.Turn = fact.TaskID, fact.TurnID
			selectedTask.State, selectedTask.Status = state, state
			if fact.QueryIssue == "" && !(conflict && state == "completed") {
				r.ExecutionStatus = fact.Status
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if selected.TaskID == "" {
		if r.ExecutionStatus == "unknown" {
			r.reason("parent_execution_state_unverified")
		} else if r.ExecutionStatus != "parent_execution_available" {
			r.reason("parent_execution_not_completed")
		}
		return writeWorkReviewFact(h, "parent_execution_status", r.ExecutionStatus)
	}
	if err := writeWorkReviewFact(h, "task", selectedTask); err != nil {
		return err
	}
	if r.ExecutionStatus != "completed" {
		r.reason("execution_not_verified_completed")
	}
	return nil
}
