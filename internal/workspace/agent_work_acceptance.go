package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

const agentWorkAcceptanceSchema = `
CREATE TABLE IF NOT EXISTS agent_work_submissions(
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, submission_id TEXT NOT NULL UNIQUE,
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, item_id TEXT NOT NULL, item_revision INTEGER NOT NULL,
 candidate_id TEXT NOT NULL, request_id TEXT NOT NULL, body TEXT NOT NULL,
 UNIQUE(user_id,origin_chat,request_id),
 FOREIGN KEY(candidate_id) REFERENCES agent_work_candidates(candidate_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_work_submissions_item ON agent_work_submissions(user_id,origin_chat,item_id,item_revision,sequence);
CREATE TABLE IF NOT EXISTS agent_work_acceptances(
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, acceptance_id TEXT NOT NULL UNIQUE,
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, submission_id TEXT NOT NULL,
 request_id TEXT NOT NULL, review_version TEXT NOT NULL, body TEXT NOT NULL,
 UNIQUE(user_id,origin_chat,request_id), UNIQUE(submission_id,review_version),
 FOREIGN KEY(submission_id) REFERENCES agent_work_submissions(submission_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_work_acceptances_submission ON agent_work_acceptances(user_id,origin_chat,submission_id,sequence);
`

type agentWorkSubmissionInput struct {
	CandidateID string `json:"candidate_id"`
	RequestID   string `json:"request_id"`
	ReportID    string `json:"report_id"`
}

type agentWorkSubmission struct {
	agentWorkAssignmentRef
	ID                   string                   `json:"submission_id"`
	WorkID               string                   `json:"work_id"`
	SpecRevision         int                      `json:"spec_revision"`
	Execution            agentWorkExecutionRef    `json:"execution"`
	Request              agentWorkSubmissionInput `json:"request"`
	EvidenceIDs          []string                 `json:"evidence_ids"`
	CheckReadIDs         []string                 `json:"check_read_ids"`
	HostCheckIDs         []string                 `json:"host_check_ids,omitempty"`
	IndependentReviewIDs []string                 `json:"independent_review_ids,omitempty"`
	SubmittedBy          string                   `json:"submitted_by"`
	SubmittedTurn        string                   `json:"submitted_turn"`
	CreatedAt            int64                    `json:"created_at"`
}

type agentWorkDecisionInput struct {
	SubmissionID  string `json:"submission_id"`
	RequestID     string `json:"request_id"`
	ReviewVersion string `json:"review_version"`
	Decision      string `json:"decision"`
	Reason        string `json:"reason"`
}

type agentWorkAcceptance struct {
	ID           string                 `json:"acceptance_id"`
	Request      agentWorkDecisionInput `json:"request"`
	Review       agentWorkReview        `json:"review"`
	Source       string                 `json:"source"`
	DecidedBy    string                 `json:"decided_by"`
	DecidedTurn  string                 `json:"decided_turn"`
	DecidedAgent chatmodel.Backend      `json:"decided_agent"`
	CreatedAt    int64                  `json:"created_at"`
}

func (a *App) parentWorkAcceptanceCapabilities(grant agentMCPGrant) []codeModeCapability {
	id := workText(128)
	return []codeModeCapability{
		workCapability("submit_candidate", "write", "Explicitly submit a captured candidate with an existing ready/no_work report from its exact owned execution. Remote capture records retain their negotiated provenance and original unverified status. Source-host verified input/check receipts may separately qualify ordinary acceptance; submission grants neither check execution nor Agent risk acceptance. Freeze all currently bound evidence/read receipt IDs; neither capture nor submission accepts work. Stable request_id retries preserve the original submission. A newer explicit submission supersedes the prior submission for that item revision; merely capturing another identity does not.",
			codeModeSchema(map[string]any{"candidate_id": id, "request_id": id, "report_id": id}, "candidate_id", "request_id", "report_id"),
			func(ctx context.Context, in agentWorkSubmissionInput) (any, error) {
				if !chatmodel.ValidID(in.CandidateID) || !chatmodel.ValidID(in.RequestID) || !chatmodel.ValidID(in.ReportID) {
					return nil, errAgentWorkAccess
				}
				return a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) { return a.submitWorkCandidate(ctx, tx, grant, in) })
			}),
		workCapability("submissions", "read", "Read two durable candidate submissions for an exact item revision under current read permission. Pass next as after. Records preserve their original evidence references; reading does not select a candidate, accept work or restore execution/grants.",
			codeModeSchema(map[string]any{"item_id": id, "item_revision": workInteger(1, 1<<30), "after": workInteger(1, 1<<53-1)}, "item_id", "item_revision"),
			func(ctx context.Context, in struct {
				agentWorkAssignmentRef
				After int64 `json:"after"`
			}) (any, error) {
				if !chatmodel.ValidID(in.ItemID) || in.ItemRevision < 1 || in.After < 0 {
					return nil, errAgentWorkAccess
				}
				return a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
					return a.listWorkSubmissions(ctx, tx, grant, in.agentWorkAssignmentRef, in.After)
				})
			}),
		workCapability("review_candidate", "read", "Read bounded host-derived qualification and a review_version for an exact submission under current permission. Examine all unresolved item failures, work stop obligations and bound candidate evidence, not just selected success claims. Superseded submissions and old requirement revisions remain readable with current=false; current only tracks submission/revision ownership and does not verify unchanged artifact contents. Existing unverified evidence cannot satisfy ordinary acceptance; no human exception or check execution is exposed.",
			codeModeSchema(map[string]any{"submission_id": id}, "submission_id"),
			func(ctx context.Context, in struct {
				SubmissionID string `json:"submission_id"`
			}) (any, error) {
				if !chatmodel.ValidID(in.SubmissionID) {
					return nil, errAgentWorkAccess
				}
				return a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) { return a.reviewWorkCandidate(ctx, tx, grant, in.SubmissionID) })
			}),
		workCapability("decide_candidate", "write", "Persist a parent Agent decision against an exact current submission and host review_version. Rejection retains rework responsibility and does not execute, stop, resolve failures or close work. Ordinary accept requires every explicit required check on the same immutable candidate, allowed evidence sources and no failed or uncertain execution. Missing contracts and unverified observations fail closed; an Agent cannot confirm checks as a human or accept unverified risk. Retry with the identical request_id and inputs to recover the original decision.",
			codeModeSchema(map[string]any{"submission_id": id, "request_id": id, "review_version": workText(64), "decision": map[string]any{"type": "string", "enum": []string{"accept", "reject"}}, "reason": workText(512)}, "submission_id", "request_id", "review_version", "decision", "reason"),
			func(ctx context.Context, in agentWorkDecisionInput) (any, error) {
				in.Reason = strings.TrimSpace(in.Reason)
				if !chatmodel.ValidID(in.SubmissionID) || !chatmodel.ValidID(in.RequestID) || len(in.ReviewVersion) != 64 ||
					!slices.Contains([]string{"accept", "reject"}, in.Decision) || in.Reason == "" || !validWorkText(512, in.Reason) {
					return nil, errors.New("A decision needs exact submission/request IDs, a host review version and a bounded reason")
				}
				return a.decideWorkCandidateRequest(ctx, grant, in)
			}),
		workCapability("acceptances", "read", "Read two durable decisions for an exact submission under current read permission. current compares each recorded review with current host facts; an expired review never overwrites the historical decision. Reading does not restore grants, inspect native history, restart execution or remove rework responsibility. Pass next as after.",
			codeModeSchema(map[string]any{"submission_id": id, "after": workInteger(1, 1<<53-1)}, "submission_id"),
			func(ctx context.Context, in struct {
				SubmissionID string `json:"submission_id"`
				After        int64  `json:"after"`
			}) (any, error) {
				if !chatmodel.ValidID(in.SubmissionID) || in.After < 0 {
					return nil, errAgentWorkAccess
				}
				return a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) { return a.listWorkAcceptances(ctx, tx, grant, in.SubmissionID, in.After) })
			}),
	}
}

func (a *App) readWorkSubmission(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, id string) (agentWorkSubmission, agentWorkCandidate, error) {
	submission, err := readWorkJSON[agentWorkSubmission](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_submissions WHERE user_id=? AND origin_chat=? AND submission_id=?`, grant.identity.User.ID, grant.chat, id))
	if err != nil {
		return submission, agentWorkCandidate{}, err
	}
	candidate, err := a.readWorkEvidenceCandidate(ctx, tx, grant, submission.Request.CandidateID, false)
	return submission, candidate, err
}

func (a *App) submitWorkCandidate(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in agentWorkSubmissionInput) (agentWorkSubmission, error) {
	candidate, err := a.readWorkEvidenceCandidate(ctx, tx, grant, in.CandidateID, true)
	if err != nil {
		return agentWorkSubmission{}, err
	}
	stored, err := readWorkJSON[agentWorkSubmission](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_submissions WHERE user_id=? AND origin_chat=? AND request_id=?`, grant.identity.User.ID, grant.chat, in.RequestID))
	if err == nil {
		if stored.Request != in {
			return stored, errors.New("Submission request ID already belongs to different inputs")
		}
		return stored, nil
	}
	if !errors.Is(err, errAgentWorkAccess) {
		return stored, err
	}
	if err := a.checkRecoveryItemMutation(ctx, tx, grant, candidate.agentWorkAssignmentRef); err != nil {
		return stored, err
	}
	report, err := readCandidateWorkReport(ctx, tx, grant, candidate, in.ReportID)
	if err != nil {
		return stored, err
	}
	if report.Status != "ready" && report.Status != "no_work" {
		return stored, errors.New("Submit an exact ready/no_work report; it remains an unverified declaration")
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_work_submissions WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=?`, grant.identity.User.ID, grant.chat, candidate.ItemID, candidate.ItemRevision).Scan(&count); err != nil {
		return stored, err
	}
	if count >= 32 {
		return stored, errors.New("This item revision's submission limit has been reached")
	}
	stored = agentWorkSubmission{agentWorkAssignmentRef: candidate.agentWorkAssignmentRef, ID: chatmodel.NewID(), WorkID: candidate.WorkID, SpecRevision: candidate.SpecRevision,
		Execution: candidate.Request.Execution, Request: in, EvidenceIDs: []string{}, CheckReadIDs: []string{}, SubmittedBy: grant.identity.User.ID, SubmittedTurn: grant.turn, CreatedAt: time.Now().UnixMilli()}
	for _, query := range []struct {
		sql string
		ids *[]string
	}{
		{`SELECT evidence_id FROM agent_work_evidence WHERE user_id=? AND origin_chat=? AND candidate_id=? ORDER BY sequence`, &stored.EvidenceIDs},
		{`SELECT check_read_id FROM agent_work_check_reads WHERE user_id=? AND origin_chat=? AND candidate_id=? ORDER BY sequence`, &stored.CheckReadIDs},
		{`SELECT host_check_id FROM agent_work_host_checks WHERE user_id=? AND origin_chat=? AND candidate_id=? ORDER BY sequence`, &stored.HostCheckIDs},
		{`SELECT review_id FROM agent_work_independent_reviews WHERE user_id=? AND origin_chat=? AND candidate_id=? ORDER BY sequence`, &stored.IndependentReviewIDs},
	} {
		rows, err := tx.QueryContext(ctx, query.sql, grant.identity.User.ID, grant.chat, candidate.ID)
		if err != nil {
			return stored, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return stored, err
			}
			*query.ids = append(*query.ids, id)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return stored, err
		}
	}
	body, err := json.Marshal(stored)
	if err != nil {
		return stored, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_submissions(submission_id,user_id,origin_chat,item_id,item_revision,candidate_id,request_id,body) VALUES(?,?,?,?,?,?,?,?)`, stored.ID, grant.identity.User.ID, grant.chat, stored.ItemID, stored.ItemRevision, candidate.ID, in.RequestID, string(body))
	return stored, err
}

type workCandidateSnapshot struct {
	Candidate        agentWorkCandidate
	Target           workCandidateTarget
	verifiedFiles    [][]workReviewArtifact
	gitIntegrity     bool
	commandSnapshots []workCommandSnapshot
	boundaries       string
}

// 接受时只复核输入，不重跑测试。仅解析 commit/tree 名称无法发现测试后缺失或损坏的 blob。
func (s *workCandidateSnapshot) observe(ctx context.Context, a *App) error {
	candidate := s.Candidate
	if candidate.Request.Execution.Server != localAgentServer {
		return s.observeRemote(ctx, a)
	}
	for _, expected := range s.commandSnapshots {
		observed, boundaries, err := a.workCommandSnapshot(ctx, s.Target, candidate, "")
		if err != nil {
			return err
		}
		if observed != expected || s.boundaries != "" && s.boundaries != boundaries {
			return errWorkCandidateUnavailable
		}
		s.boundaries = boundaries
	}
	if len(s.verifiedFiles) > 0 {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		for _, artifacts := range s.verifiedFiles {
			paths := make([]string, len(artifacts))
			for i, file := range artifacts {
				paths[i] = file.Path
			}
			files, boundaries, err := a.workImmutableTextFiles(ctx, s.Target, candidate, paths)
			if err != nil {
				return err
			}
			if !slices.Equal(artifacts, workFileArtifacts(files)) || s.boundaries != "" && s.boundaries != boundaries {
				return errWorkCandidateUnavailable
			}
			s.boundaries = boundaries
		}
	}
	if s.gitIntegrity {
		if err := s.observeGitIntegrity(ctx, a); err != nil {
			return err
		}
	}
	if len(s.verifiedFiles) > 0 || s.gitIntegrity {
		return nil
	}
	workspace, err := a.store.resolveDelegationWorkspace(ctx, s.Target.Project, s.Target.Item.Workspace)
	if err != nil {
		return err
	}
	observed, err := a.observeWorkCandidate(ctx, workspace.Directory, s.Target.Project.ID, candidate.Request)
	if err != nil {
		return err
	}
	if candidate.Head != observed.Head || candidate.Tree != observed.Tree || candidate.Digest != observed.Digest || candidate.FileCount != observed.FileCount || candidate.Immutable != observed.Immutable || candidate.IdentityVerified != observed.IdentityVerified {
		return errors.New("Candidate contents changed; capture and submit a new candidate before confirmation")
	}
	return nil
}

// Git 完整性收据覆盖全部对象；只重读和认证对象链，不执行项目测试或另建检查收据。
func (s *workCandidateSnapshot) observeGitIntegrity(ctx context.Context, a *App) error {
	workspace, err := a.store.resolveDelegationWorkspace(ctx, s.Target.Project, s.Target.Item.Workspace)
	if err != nil {
		return err
	}
	boundaries, projects, err := workHostProjectBoundaries(ctx, a.store.db)
	if err != nil {
		return err
	}
	if s.boundaries != "" && s.boundaries != boundaries {
		return errWorkCandidateUnavailable
	}
	mappings := localSessionProjects(projects)
	allowed := func(path string) bool {
		return !a.store.protectedServicePath(path) && matchLocalSessionProject(path, mappings).ID == s.Target.Project.ID
	}
	check := runWorkGitTreeCheck(ctx, workspace.Directory, s.Candidate, func(path string) bool {
		return workspaceGitPath(workspace.Directory, path, allowed)
	})
	if err := ctx.Err(); err != nil {
		return err
	}
	if check.Status != "passed" || check.Verification != "verified" {
		return errWorkCandidateUnavailable
	}
	s.boundaries = boundaries
	return nil
}

func (s workCandidateSnapshot) checkCurrent(ctx context.Context, a *App, tx *sql.Tx, grant agentMCPGrant) error {
	current, err := a.checkWorkCandidateTarget(ctx, tx, grant, s.Candidate.Request.Execution)
	if err != nil {
		return err
	}
	if current.Project.Path != s.Target.Project.Path || current.Item.Workspace != s.Target.Item.Workspace || current.Item.agentWorkAssignmentRef != s.Target.Item.agentWorkAssignmentRef || current.Item.SpecRevision != s.Target.Item.SpecRevision {
		return errAgentWorkRevision
	}
	if s.boundaries != "" {
		boundaries, _, err := workHostProjectBoundaries(ctx, tx)
		if err != nil {
			return err
		}
		if boundaries != s.boundaries {
			return errAgentWorkRevision
		}
	}
	return nil
}

// 接受已验证检查前仍须核对当前产物；身份 I/O 不在 SQLite 事务或 live 锁内执行。
func (a *App) decideWorkCandidateRequest(ctx context.Context, grant agentMCPGrant, in agentWorkDecisionInput) (any, error) {
	if in.Decision != "accept" {
		return a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) { return a.decideWorkCandidate(ctx, tx, grant, in) })
	}
	value, err := a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		_, candidate, err := a.readWorkSubmission(ctx, tx, grant, in.SubmissionID)
		if err != nil {
			return nil, err
		}
		stored, err := readWorkJSON[agentWorkAcceptance](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_acceptances WHERE user_id=? AND origin_chat=? AND request_id=?`, grant.identity.User.ID, grant.chat, in.RequestID))
		if err == nil {
			if stored.Request != in {
				return nil, errors.New("Decision request ID already belongs to different inputs")
			}
			return stored, nil
		}
		if !errors.Is(err, errAgentWorkAccess) {
			return nil, err
		}
		review, err := a.reviewWorkCandidate(ctx, tx, grant, in.SubmissionID)
		if err != nil {
			return nil, err
		}
		if !review.Current || review.Version != in.ReviewVersion || !review.OrdinaryEligible {
			return nil, errors.New("Current ordinary acceptance qualification is required before checking the candidate")
		}
		target, err := a.checkWorkCandidateTarget(ctx, tx, grant, candidate.Request.Execution)
		return workCandidateSnapshot{Candidate: candidate, Target: target, verifiedFiles: review.verifiedFiles, gitIntegrity: review.gitIntegrity, commandSnapshots: review.commandSnapshots}, err
	})
	if err != nil {
		return nil, err
	}
	if _, ok := value.(agentWorkAcceptance); ok {
		return value, nil
	}
	before := value.(workCandidateSnapshot)
	if err := before.observe(ctx, a); err != nil {
		return nil, err
	}
	return a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		if err := before.checkCurrent(ctx, a, tx, grant); err != nil {
			return nil, err
		}
		return a.decideWorkCandidate(ctx, tx, grant, in)
	})
}

func (a *App) decideWorkCandidate(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in agentWorkDecisionInput) (agentWorkAcceptance, error) {
	return a.decideWorkCandidateAs(ctx, tx, grant, in, false)
}

func (a *App) decideWorkCandidateAs(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in agentWorkDecisionInput, human bool) (agentWorkAcceptance, error) {
	submission, candidate, err := a.readWorkSubmission(ctx, tx, grant, in.SubmissionID)
	if err != nil {
		return agentWorkAcceptance{}, err
	}
	// 重试只读原决策；仍须当前来源/目标权限，但不会重新接受旧修订或恢复授权。
	stored, err := readWorkJSON[agentWorkAcceptance](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_acceptances WHERE user_id=? AND origin_chat=? AND request_id=?`, grant.identity.User.ID, grant.chat, in.RequestID))
	if err == nil {
		if stored.Request != in {
			return stored, errors.New("Decision request ID already belongs to different inputs")
		}
		return stored, nil
	}
	if !errors.Is(err, errAgentWorkAccess) {
		return stored, err
	}
	if err := a.checkRecoveryItemMutation(ctx, tx, grant, candidate.agentWorkAssignmentRef); err != nil {
		return stored, err
	}
	if _, err := a.readWorkEvidenceCandidate(ctx, tx, grant, candidate.ID, true); err != nil {
		return stored, err
	}
	review, err := a.reviewWorkCandidate(ctx, tx, grant, submission.ID)
	if err != nil {
		return stored, err
	}
	if !review.Current || review.Version != in.ReviewVersion {
		return stored, errors.New("Candidate review changed or expired; read review_candidate before deciding")
	}
	if in.Decision == "accept" && !review.OrdinaryEligible {
		return stored, errors.New("Ordinary acceptance requires every required check on the same immutable candidate and no unresolved failure or uncertain execution")
	}
	if in.Decision == "accept_unverified" && (!human || !review.HumanEligible) {
		return stored, errors.New("Only a human may explicitly accept unverified candidate risk; required checks, failures and execution obligations cannot be skipped")
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_work_acceptances WHERE submission_id=?`, submission.ID).Scan(&count); err != nil {
		return stored, err
	}
	if count >= 32 {
		return stored, errors.New("This submission's decision limit has been reached")
	}
	stored = agentWorkAcceptance{ID: chatmodel.NewID(), Request: in, Review: review, Source: "parent_agent", DecidedBy: grant.identity.User.ID, DecidedTurn: grant.turn, CreatedAt: time.Now().UnixMilli()}
	if human {
		stored.Source, stored.DecidedTurn = "human_confirmed", ""
	} else {
		if err := tx.QueryRowContext(ctx, `SELECT backend FROM sessions WHERE id=?`, grant.chat).Scan(&stored.DecidedAgent); err != nil {
			return stored, err
		}
	}
	body, err := json.Marshal(stored)
	if err != nil {
		return stored, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_acceptances(acceptance_id,user_id,origin_chat,submission_id,request_id,review_version,body) VALUES(?,?,?,?,?,?,?)`, stored.ID, grant.identity.User.ID, grant.chat, submission.ID, in.RequestID, review.Version, string(body))
	return stored, err
}

func (a *App) listWorkSubmissions(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, ref agentWorkAssignmentRef, after int64) (any, error) {
	if _, err := readWorkItem(ctx, tx, grant, ref); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence,body FROM agent_work_submissions WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? AND sequence>? ORDER BY sequence LIMIT 3`, grant.identity.User.ID, grant.chat, ref.ItemID, ref.ItemRevision, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := struct {
		Items []agentWorkSubmission `json:"items"`
		Next  int64                 `json:"next,omitempty"`
	}{Items: []agentWorkSubmission{}}
	var sequence int64
	for rows.Next() {
		if len(page.Items) == 2 {
			page.Next = sequence
			break
		}
		var body string
		var submission agentWorkSubmission
		if err := rows.Scan(&sequence, &body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &submission); err != nil {
			return nil, err
		}
		page.Items = append(page.Items, submission)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for _, submission := range page.Items {
		if _, _, err := a.readWorkSubmission(ctx, tx, grant, submission.ID); err != nil {
			return nil, err
		}
	}
	return page, nil
}

func (a *App) listWorkAcceptances(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, id string, after int64) (any, error) {
	review, err := a.reviewWorkCandidate(ctx, tx, grant, id)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence,body FROM agent_work_acceptances WHERE user_id=? AND origin_chat=? AND submission_id=? AND sequence>? ORDER BY sequence LIMIT 3`, grant.identity.User.ID, grant.chat, id, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type entry struct {
		agentWorkAcceptance
		Current bool `json:"current"`
	}
	page := struct {
		Items []entry `json:"items"`
		Next  int64   `json:"next,omitempty"`
	}{Items: []entry{}}
	var sequence int64
	for rows.Next() {
		if len(page.Items) == 2 {
			page.Next = sequence
			break
		}
		var body string
		var decision agentWorkAcceptance
		if err := rows.Scan(&sequence, &body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &decision); err != nil {
			return nil, err
		}
		page.Items = append(page.Items, entry{decision, review.Current && review.Version == decision.Review.Version})
	}
	return page, rows.Err()
}
