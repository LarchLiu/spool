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

	relations, err := workReviewBodies(ctx, tx, h, "relation", `SELECT body FROM agent_work_relations WHERE user_id=? AND origin_chat=? AND work_id=? ORDER BY sequence LIMIT 129`, 128, grant.identity.User.ID, grant.chat, candidate.WorkID)
	if err != nil {
		return r, err
	}
	replacements := map[string]agentWorkRelation{}
	for _, body := range relations {
		var relation agentWorkRelation
		if err := json.Unmarshal(body, &relation); err != nil {
			return r, err
		}
		if relation.Kind == "replace_execution" && relation.Source != nil {
			replacements[relation.Source.key()] = relation
		}
	}
	if _, replaced := replacements[candidate.Request.Execution.key()]; replaced {
		r.Current = false
		r.reason("execution_replaced")
	}
	// 不限于提交者选择的报告；同工作项的旧修订/旧执行失败也必须显式处置。
	reports, err := workReviewBodies(ctx, tx, h, "report", `SELECT body FROM (
		SELECT 'worker' AS source,r.sequence,r.body FROM agent_work_reports r JOIN agent_work_assignments a USING(user_id,origin_chat,server,task_id,turn_id)
		WHERE r.user_id=? AND r.origin_chat=? AND a.item_id=?
		UNION ALL SELECT 'parent',r.sequence,r.body FROM agent_work_parent_reports r WHERE r.user_id=? AND r.origin_chat=? AND r.item_id=?
		) ORDER BY source,sequence LIMIT 257`, 256,
		grant.identity.User.ID, grant.chat, candidate.ItemID, grant.identity.User.ID, grant.chat, candidate.ItemID)
	if err != nil {
		return r, err
	}
	// UNION 查询按显式表内序号排序，不依赖数据库的默认行顺序。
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
	for _, body := range reports {
		var report agentWorkReport
		if err := json.Unmarshal(body, &report); err != nil {
			return r, err
		}
		execution := agentWorkExecutionRef{Server: report.Server, TaskID: report.TaskID, TurnID: report.TurnID, ItemID: report.ItemID}
		// 仅按显式替代关系投影，不改写旧报告或执行终态。
		projected := []agentWorkReport{report}
		applyWorkReportReplacement(projected, replacements[execution.key()])
		if (report.Status == "failed" || report.Status == "blocked") && projected[0].ResolvedBy == "" {
			r.UnresolvedReports++
			if len(r.UnresolvedReportIDs) < 8 {
				r.UnresolvedReportIDs = append(r.UnresolvedReportIDs, report.ID)
			}
		}
	}
	if r.UnresolvedReports > 0 {
		r.reason("unresolved_failed_or_blocked_reports")
	}
	if err := a.reviewWorkExecutions(ctx, tx, grant, candidate, replacements, h, &r); err != nil {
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
	if !candidate.Immutable || !candidate.IdentityVerified {
		r.reason("candidate_write_coordination_unverified")
	}
	if err := reviewWorkRequiredChecks(ctx, tx, grant, candidate, spec, h, &r); err != nil {
		return r, err
	}
	r.HumanEligible = r.Current && r.ReportCurrent && len(spec.RequiredChecks) > 0 && r.UnresolvedReports == 0 &&
		(r.ExecutionStatus == "completed" || r.ExecutionStatus == "parent_execution_available")
	for _, check := range r.Checks {
		if check.Status != "passed" {
			r.HumanEligible = false
		}
	}
	for _, reason := range []string{"stop_obligation_unconfirmed", "work_execution_query_uncertain", "failed_native_observation", "execution_facts_conflict", "unresolved_failed_executions"} {
		if slices.Contains(r.Reasons, reason) {
			r.HumanEligible = false
		}
	}
	r.OrdinaryEligible = r.HumanEligible && candidate.Immutable && candidate.IdentityVerified
	if r.OrdinaryEligible {
		r.Verification = "human_confirmed"
	}
	if err := writeWorkReviewFact(h, "qualification", r); err != nil {
		return r, err
	}
	r.Version = hex.EncodeToString(h.Sum(nil))
	return r, nil
}

func (a *App) reviewWorkExecutions(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, candidate agentWorkCandidate, replacements map[string]agentWorkRelation, h hash.Hash, r *agentWorkReview) error {
	type executionFact struct{ Server, TaskID, TurnID, ItemID, Status, QueryIssue, StopState string }
	// 覆盖整个工作说明的停止责任，以及同工作项各修订的执行失败（即使没有报告）。
	rows, err := tx.QueryContext(ctx, `SELECT * FROM (
		SELECT j.peer_id,j.task_id,j.turn_id,a.item_id,j.last_status,j.query_issue,j.stop_state FROM agent_delegation_executions j
		JOIN agent_work_assignments a ON a.user_id=j.user_id AND a.origin_chat=j.origin_chat AND a.server=j.peer_id AND a.task_id=j.task_id AND a.turn_id=j.turn_id
		JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision
		WHERE j.user_id=? AND j.origin_chat=? AND i.work_id=?
		UNION ALL SELECT 'local','',p.turn_id,p.item_id,COALESCE(t.status,''),'','' FROM agent_work_parent_executions p
		JOIN agent_work_items i ON i.item_id=p.item_id AND i.revision=p.item_revision
		LEFT JOIN agent_work_parent_terminals t ON t.origin_chat=p.origin_chat AND t.turn_id=p.turn_id
		WHERE p.user_id=? AND p.origin_chat=? AND i.work_id=?
		) ORDER BY 1,2,3,4 LIMIT 129`, grant.identity.User.ID, grant.chat, candidate.WorkID, grant.identity.User.ID, grant.chat, candidate.WorkID)
	if err != nil {
		return err
	}
	defer rows.Close()
	queryIssue := false
	journalStatus := ""
	count := 0
	for rows.Next() {
		count++
		if count > 128 {
			return errors.New("Candidate review exceeds its execution budget; no decision was recorded")
		}
		var fact executionFact
		if err := rows.Scan(&fact.Server, &fact.TaskID, &fact.TurnID, &fact.ItemID, &fact.Status, &fact.QueryIssue, &fact.StopState); err != nil {
			return err
		}
		if fact.TaskID == "" {
			turn, ok := a.store.runtimeTurn(grant.chat)
			if fact.Status == "completed" || fact.Status == "" && ok && turn.ID == fact.TurnID && turn.Status == chatmodel.StatusRunning {
				fact.Status = "parent_execution_available"
			}
		}
		if err := writeWorkReviewFact(h, "execution", fact); err != nil {
			return err
		}
		ref := agentWorkExecutionRef{Server: fact.Server, TaskID: fact.TaskID, TurnID: fact.TurnID, ItemID: fact.ItemID}
		if fact.ItemID == candidate.ItemID && slices.Contains([]string{"failed", "stopped", "interrupted"}, fact.Status) {
			if _, replaced := replacements[ref.key()]; !replaced {
				r.reason("unresolved_failed_executions")
			}
		}
		if fact.StopState != "" && fact.StopState != "confirmed" {
			r.reason("stop_obligation_unconfirmed")
		}
		if fact.QueryIssue != "" {
			r.reason("work_execution_query_uncertain")
		}
		if fact.Server == candidate.Request.Execution.Server && fact.TaskID == candidate.Request.Execution.TaskID && fact.TurnID == candidate.Request.Execution.TurnID {
			queryIssue, journalStatus = fact.QueryIssue != "", fact.Status
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	ref := candidate.Request.Execution
	if ref.TaskID == "" {
		// 当前父回合或宿主已保存的成功终态都可建立稳定边界；不借新回合状态证明旧回合。
		var status string
		err := tx.QueryRowContext(ctx, `SELECT status FROM agent_work_parent_terminals WHERE origin_chat=? AND turn_id=?`, grant.chat, ref.TurnID).Scan(&status)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		turn, ok := a.store.runtimeTurn(grant.chat)
		if status == "completed" || status == "" && ok && turn.ID == ref.TurnID && turn.Status == chatmodel.StatusRunning {
			r.ExecutionStatus = "parent_execution_available"
		} else if slices.Contains([]string{"failed", "stopped", "interrupted"}, status) {
			r.ExecutionStatus = status
			r.reason("parent_execution_not_completed")
		} else {
			r.reason("parent_execution_state_unverified")
		}
		return writeWorkReviewFact(h, "parent_execution_status", r.ExecutionStatus)
	}
	var body, state string
	err = tx.QueryRowContext(ctx, `SELECT body,state FROM federation_agent_tasks WHERE id=? AND peer_id=? AND subject=? AND origin_chat=?`, ref.TaskID, ref.Server, grant.identity.User.ID, grant.chat).Scan(&body, &state)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var task remoteAgentTask
	if err == nil {
		if err := json.Unmarshal([]byte(body), &task); err != nil {
			return err
		}
		if task.ID == ref.TaskID && task.TurnID == ref.TurnID && task.Status == state && !queryIssue &&
			slices.Contains([]string{"running", "awaiting_approval", "completed", "failed", "stopped", "interrupted"}, state) {
			r.ExecutionStatus = state
			if slices.Contains([]string{"completed", "failed", "stopped"}, journalStatus) && journalStatus != state {
				r.reason("execution_facts_conflict")
				if state == "completed" {
					r.ExecutionStatus = "unknown"
				}
			}
		}
	}
	// 只取宿主真实任务回调写入的精确轮次状态，不使用 Session.Status 或展示 Progress。
	if err := writeWorkReviewFact(h, "task", struct{ ID, Turn, State, Status string }{task.ID, task.TurnID, state, task.Status}); err != nil {
		return err
	}
	if r.ExecutionStatus != "completed" {
		r.reason("execution_not_verified_completed")
	}
	return nil
}
