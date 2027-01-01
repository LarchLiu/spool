package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"spool/internal/i18n"
	chatmodel "spool/internal/model"
)

type agentWorkHumanRequest struct {
	OriginChat       string                     `json:"origin_chat"`
	Operation        string                     `json:"operation"`
	ApprovalID       string                     `json:"approval_id,omitempty"`
	OriginTurn       string                     `json:"origin_turn,omitempty"`
	SubmissionID     string                     `json:"submission_id,omitempty"`
	RequestID        string                     `json:"request_id,omitempty"`
	ReviewVersion    string                     `json:"review_version,omitempty"`
	Checks           []agentWorkHumanCheckInput `json:"checks,omitempty"`
	Decision         string                     `json:"decision,omitempty"`
	Reason           string                     `json:"reason,omitempty"`
	AcceptRisk       bool                       `json:"accept_unverified_risk,omitempty"`
	After            int64                      `json:"after,omitempty"`
	WorkID           string                     `json:"work_id,omitempty"`
	SpecRevision     int                        `json:"spec_revision,omitempty"`
	RecoveryVersion  string                     `json:"recovery_version,omitempty"`
	AttentionID      string                     `json:"attention_id,omitempty"`
	AnswerText       string                     `json:"answer_text,omitempty"`
	AnswerOption     int                        `json:"answer_option,omitempty"`
	MandateID        string                     `json:"mandate_id,omitempty"`
	MandateVersion   int                        `json:"mandate_version,omitempty"`
	MaxAttempts      int                        `json:"max_attempts,omitempty"`
	MaxActiveSeconds int64                      `json:"max_active_seconds,omitempty"`
	ExpiresInSeconds int64                      `json:"expires_in_seconds,omitempty"`
}

type agentWorkHumanReview struct {
	Submission         agentWorkSubmission `json:"submission"`
	Candidate          agentWorkCandidate  `json:"candidate"`
	Spec               agentWorkSpec       `json:"spec"`
	Review             agentWorkReview     `json:"review"`
	Decisions          any                 `json:"decisions"`
	Confirmations      any                 `json:"confirmations"`
	HostChecks         any                 `json:"host_checks"`
	CheckReads         any                 `json:"check_reads,omitempty"`
	IndependentReviews any                 `json:"independent_reviews"`
	Reworks            agentWorkReworkPage `json:"reworks"`
	AcceptanceState    string              `json:"acceptance_state"`
	HandedBack         bool                `json:"handed_back"`
}

// 使用真实登录身份，不创建/恢复 Agent grant；所有读写重验当前来源与精确目标权限。
func (a *App) humanWorkOperation(ctx context.Context, identity authIdentity, origin string, call func(*sql.Tx, agentMCPGrant) (any, error)) (any, error) {
	if !chatmodel.ValidID(origin) {
		return nil, errAgentWorkAccess
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	scope := agentTaskMessageScope{peer: localAgentServer, parent: origin, user: identity.User.ID, sourceTokenHash: identity.TokenHash}
	if err := a.store.checkAgentTaskMessageChildSource(ctx, tx, scope); err != nil {
		return nil, err
	}
	value, err := call(tx, agentMCPGrant{identity: identity, chat: origin})
	if err != nil {
		return nil, err
	}
	if err := a.store.checkAgentTaskMessageChildSource(ctx, tx, scope); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return value, tx.Commit()
}

func (a *App) humanWorkReview(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, id string) (agentWorkHumanReview, error) {
	submission, candidate, err := a.readWorkSubmission(ctx, tx, scope, id)
	if err != nil {
		return agentWorkHumanReview{}, err
	}
	spec, err := readWorkSpec(ctx, tx, scope, candidate.WorkID, candidate.SpecRevision)
	if err != nil {
		return agentWorkHumanReview{}, err
	}
	review, err := a.reviewWorkCandidate(ctx, tx, scope, id)
	if err != nil {
		return agentWorkHumanReview{}, err
	}
	decisions, err := a.listWorkAcceptances(ctx, tx, scope, id, 0)
	if err != nil {
		return agentWorkHumanReview{}, err
	}
	confirmations, err := a.listHumanWorkChecks(ctx, tx, scope, id, 0)
	if err != nil {
		return agentWorkHumanReview{}, err
	}
	hostChecks, err := listWorkHostChecks(ctx, tx, scope, candidate.ID, 0)
	if err != nil {
		return agentWorkHumanReview{}, err
	}
	checkReads, err := listWorkCheckReads(ctx, tx, scope, candidate.ID, 0)
	if err != nil {
		return agentWorkHumanReview{}, err
	}
	independentReviews, err := listWorkIndependentReviews(ctx, tx, scope, candidate.ID, 0)
	if err != nil {
		return agentWorkHumanReview{}, err
	}
	reworks, err := a.listWorkReworks(ctx, tx, scope, id, 0)
	if err != nil {
		return agentWorkHumanReview{}, err
	}
	state, err := workAcceptanceState(ctx, tx, scope, review)
	if err != nil {
		return agentWorkHumanReview{}, err
	}
	handedBack, err := workAcceptanceHandedBack(ctx, tx, scope, candidate)
	return agentWorkHumanReview{Submission: submission, Candidate: candidate, Spec: spec, Review: review,
		Decisions: decisions, Confirmations: confirmations, HostChecks: hostChecks, CheckReads: checkReads, IndependentReviews: independentReviews, Reworks: reworks, AcceptanceState: state, HandedBack: handedBack}, err
}

func (a *App) humanWorkList(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, after int64) (any, error) {
	rows, err := tx.QueryContext(ctx, `SELECT sequence,body FROM agent_work_submissions WHERE user_id=? AND origin_chat=? AND sequence>? ORDER BY sequence LIMIT 33`, scope.identity.User.ID, scope.chat, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := struct {
		Items        []agentWorkSubmission `json:"items"`
		Next         int64                 `json:"next,omitempty"`
		Delegations  bool                  `json:"work_delegations,omitempty"`
		Overview     bool                  `json:"work_overview,omitempty"`
		Recovery     bool                  `json:"work_recovery,omitempty"`
		AutoRecovery bool                  `json:"work_auto_recovery,omitempty"`
	}{Items: []agentWorkSubmission{}, Delegations: after == 0, Overview: after == 0, Recovery: after == 0, AutoRecovery: after == 0}
	type entry struct {
		sequence   int64
		submission agentWorkSubmission
	}
	entries := []entry{}
	for rows.Next() {
		var body string
		var value entry
		if err := rows.Scan(&value.sequence, &body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &value.submission); err != nil {
			return nil, err
		}
		entries = append(entries, value)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	// 有界扫描失去目标权限的旧记录，仍允许从游标继续，不暴露其内容。
	for i, value := range entries {
		if i == 32 || len(page.Items) == 2 {
			page.Next = entries[i-1].sequence
			break
		}
		if _, _, err := a.readWorkSubmission(ctx, tx, scope, value.submission.ID); err != nil {
			if errors.Is(err, errAgentWorkAccess) || errors.Is(err, errAgentTaskMessageAccess) {
				continue
			}
			return nil, err
		}
		page.Items = append(page.Items, value.submission)
	}
	return page, nil
}

func (a *App) listHumanWorkChecks(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, id string, after int64) (any, error) {
	_, candidate, err := a.readWorkSubmission(ctx, tx, scope, id)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence,body FROM agent_work_human_checks WHERE user_id=? AND origin_chat=? AND candidate_id=? AND sequence>? ORDER BY sequence LIMIT 3`, scope.identity.User.ID, scope.chat, candidate.ID, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := struct {
		Items []agentWorkHumanChecks `json:"items"`
		Next  int64                  `json:"next,omitempty"`
	}{Items: []agentWorkHumanChecks{}}
	var sequence int64
	for rows.Next() {
		if len(page.Items) == 2 {
			page.Next = sequence
			break
		}
		var body string
		var item agentWorkHumanChecks
		if err := rows.Scan(&sequence, &body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &item); err != nil {
			return nil, err
		}
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}

func (a *App) observeHumanWorkCandidate(ctx context.Context, identity authIdentity, in agentWorkHumanRequest) (workCandidateSnapshot, error) {
	value, err := a.humanWorkOperation(ctx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		_, candidate, err := a.readWorkSubmission(ctx, tx, scope, in.SubmissionID)
		if err != nil {
			return nil, err
		}
		target, err := a.checkWorkCandidateTarget(ctx, tx, scope, candidate.Request.Execution)
		if err != nil {
			return nil, err
		}
		snapshot := workCandidateSnapshot{Candidate: candidate, Target: target}
		if in.Operation == "decide" {
			review, err := a.reviewWorkCandidate(ctx, tx, scope, in.SubmissionID)
			if err != nil {
				return nil, err
			}
			if review.Version != in.ReviewVersion || !review.HumanEligible {
				return nil, errors.New("Candidate review changed or is not eligible for acceptance")
			}
			snapshot.verifiedFiles = review.verifiedFiles
			snapshot.gitIntegrity = review.gitIntegrity
			snapshot.commandSnapshots = review.commandSnapshots
		}
		return snapshot, nil
	})
	if err != nil {
		return workCandidateSnapshot{}, err
	}
	snapshot := value.(workCandidateSnapshot)
	err = snapshot.observe(ctx, a)
	return snapshot, err
}

func (a *App) recordHumanWorkChecks(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, in agentWorkHumanChecksInput) (agentWorkHumanChecks, error) {
	var confirmation agentWorkHumanChecks
	submission, candidate, err := a.readWorkSubmission(ctx, tx, scope, in.SubmissionID)
	if err != nil {
		return confirmation, err
	}
	stored, err := readWorkJSON[agentWorkHumanChecks](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_human_checks WHERE user_id=? AND origin_chat=? AND request_id=?`, scope.identity.User.ID, scope.chat, in.RequestID))
	if err == nil {
		old, _ := json.Marshal(stored.Request)
		next, _ := json.Marshal(in)
		if string(old) != string(next) {
			return stored, errors.New("Confirmation request ID already belongs to different inputs")
		}
		return stored, nil
	}
	if !errors.Is(err, errAgentWorkAccess) {
		return confirmation, err
	}
	review, err := a.reviewWorkCandidate(ctx, tx, scope, submission.ID)
	if err != nil {
		return confirmation, err
	}
	if !review.Current || !review.ReportCurrent || review.Version != in.ReviewVersion {
		return confirmation, errors.New("Candidate review changed; refresh before confirming checks")
	}
	spec, err := readWorkSpec(ctx, tx, scope, candidate.WorkID, candidate.SpecRevision)
	if err != nil {
		return confirmation, err
	}
	if len(spec.RequiredChecks) == 0 {
		return confirmation, errors.New("Required check contract has not been specified")
	}
	seen := map[string]bool{}
	for _, input := range in.Checks {
		if seen[input.CheckID] || strings.TrimSpace(input.Basis) == "" || !validWorkText(256, input.Basis) || !slices.Contains([]string{"passed", "failed"}, input.Status) {
			return confirmation, errors.New("Checks need unique IDs, passed/failed status and a bounded basis describing verification against this candidate")
		}
		seen[input.CheckID] = true
		found := false
		for _, required := range spec.RequiredChecks {
			if input.CheckID == required.ID {
				found = true
				if input.Status == "passed" && !slices.Contains(required.Sources, "human_confirmed") {
					return confirmation, errors.New("This required check does not permit human_confirmed evidence")
				}
			}
		}
		if !found {
			return confirmation, errors.New("Check is not in this candidate's frozen required-check contract")
		}
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_work_human_checks WHERE candidate_id=?`, candidate.ID).Scan(&count); err != nil {
		return confirmation, err
	}
	if count >= 32 {
		return confirmation, errors.New("This candidate's human confirmation limit has been reached")
	}
	confirmation = agentWorkHumanChecks{ID: chatmodel.NewID(), Request: in, CandidateID: candidate.ID, WorkID: candidate.WorkID, SpecRevision: candidate.SpecRevision,
		agentWorkAssignmentRef: candidate.agentWorkAssignmentRef, Source: "human_confirmed", ConfirmedBy: scope.identity.User.ID, CreatedAt: time.Now().UnixMilli()}
	body, err := json.Marshal(confirmation)
	if err != nil {
		return confirmation, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_human_checks(confirmation_id,user_id,origin_chat,candidate_id,request_id,body) VALUES(?,?,?,?,?,?)`, confirmation.ID, scope.identity.User.ID, scope.chat, candidate.ID, in.RequestID, string(body))
	return confirmation, err
}

func (a *App) agentWorkHuman(ctx context.Context, identity authIdentity, in agentWorkHumanRequest) (any, error) {
	if in.Operation == "authorize_auto_recovery" || in.Operation == "revoke_auto_recovery" {
		return a.humanWorkMandate(ctx, identity, in)
	}
	if hasWorkMandateFields(in) {
		return nil, errAgentWorkAccess
	}
	if slices.Contains([]string{"details", "continue", "pause", "end", "check", "save_answer"}, in.Operation) {
		return a.humanWorkRecovery(ctx, identity, in)
	}
	if in.WorkID != "" || in.SpecRevision != 0 || in.RecoveryVersion != "" || in.AttentionID != "" || in.AnswerText != "" || in.AnswerOption != 0 {
		return nil, errAgentWorkAccess
	}
	if in.Operation == "overview" {
		return a.humanWorkOverview(ctx, identity, in)
	}
	if in.Operation == "delegations" || in.Operation == "revoke_delegation" || in.Operation == "limit_delegation" {
		return a.humanWorkDelegations(ctx, identity, in)
	}
	if in.ApprovalID != "" || in.OriginTurn != "" || !chatmodel.ValidID(in.OriginChat) || in.After < 0 || !slices.Contains([]string{"list", "review", "confirmations", "decisions", "host_checks", "check_reads", "independent_reviews", "reworks", "confirm_checks", "decide"}, in.Operation) {
		return nil, errAgentWorkAccess
	}
	write := in.Operation == "confirm_checks" || in.Operation == "decide"
	if !write && (in.RequestID != "" || in.ReviewVersion != "" || len(in.Checks) > 0 || in.Decision != "" || in.Reason != "" || in.AcceptRisk) || !slices.Contains([]string{"list", "confirmations", "decisions", "host_checks", "check_reads", "independent_reviews", "reworks"}, in.Operation) && in.After != 0 {
		return nil, errAgentWorkAccess
	}
	if in.Operation == "list" && in.SubmissionID != "" || in.Operation != "list" && !chatmodel.ValidID(in.SubmissionID) {
		return nil, errAgentWorkAccess
	}
	if write && (!chatmodel.ValidID(in.RequestID) || len(in.ReviewVersion) != 64) {
		return nil, errAgentWorkAccess
	}
	if in.Operation == "confirm_checks" && (len(in.Checks) == 0 || len(in.Checks) > 8 || in.Decision != "" || in.Reason != "" || in.AcceptRisk) {
		return nil, errAgentWorkAccess
	}
	if in.Operation == "decide" && (len(in.Checks) > 0 || !slices.Contains([]string{"accept", "reject", "accept_unverified"}, in.Decision) || strings.TrimSpace(in.Reason) == "" || !validWorkText(512, in.Reason) || in.AcceptRisk != (in.Decision == "accept_unverified")) {
		return nil, errAgentWorkAccess
	}
	scope := agentMCPGrant{identity: identity, chat: in.OriginChat}
	raw, _ := json.Marshal(in)
	var err error
	ctx, err = a.preflightWorkRemoteRecords(ctx, scope, raw, in.Operation)
	if err != nil {
		return nil, err
	}
	if write {
		prior, err := a.humanWorkOperation(ctx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
			if _, _, err := a.readWorkSubmission(ctx, tx, scope, in.SubmissionID); err != nil {
				return nil, err
			}
			if in.Operation == "confirm_checks" {
				stored, err := readWorkJSON[agentWorkHumanChecks](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_human_checks WHERE user_id=? AND origin_chat=? AND request_id=?`, identity.User.ID, in.OriginChat, in.RequestID))
				if errors.Is(err, errAgentWorkAccess) {
					return nil, nil
				}
				if err != nil {
					return nil, err
				}
				expected := agentWorkHumanChecksInput{in.SubmissionID, in.RequestID, in.ReviewVersion, in.Checks}
				old, _ := json.Marshal(stored.Request)
				next, _ := json.Marshal(expected)
				if string(old) != string(next) {
					return nil, errors.New("Confirmation request ID already belongs to different inputs")
				}
				return stored, nil
			}
			stored, err := readWorkJSON[agentWorkAcceptance](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_acceptances WHERE user_id=? AND origin_chat=? AND request_id=?`, identity.User.ID, in.OriginChat, in.RequestID))
			if errors.Is(err, errAgentWorkAccess) {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			expected := agentWorkDecisionInput{in.SubmissionID, in.RequestID, in.ReviewVersion, in.Decision, strings.TrimSpace(in.Reason)}
			if stored.Request != expected {
				return nil, errors.New("Decision request ID already belongs to different inputs")
			}
			return stored, nil
		})
		if err != nil || prior != nil {
			return prior, err
		}
	}
	var observed *workCandidateSnapshot
	if in.Operation == "confirm_checks" || in.Operation == "decide" && in.Decision != "reject" {
		target, err := a.observeHumanWorkCandidate(ctx, identity, in)
		if err != nil {
			return nil, err
		}
		observed = &target
	}
	return a.humanWorkOperation(ctx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		if observed != nil {
			if err := observed.checkCurrent(ctx, a, tx, scope); err != nil {
				return nil, err
			}
		}
		switch in.Operation {
		case "list":
			return a.humanWorkList(ctx, tx, scope, in.After)
		case "review":
			return a.humanWorkReview(ctx, tx, scope, in.SubmissionID)
		case "confirmations":
			return a.listHumanWorkChecks(ctx, tx, scope, in.SubmissionID, in.After)
		case "independent_reviews":
			_, candidate, err := a.readWorkSubmission(ctx, tx, scope, in.SubmissionID)
			if err != nil {
				return nil, err
			}
			return listWorkIndependentReviews(ctx, tx, scope, candidate.ID, in.After)
		case "check_reads":
			_, candidate, err := a.readWorkSubmission(ctx, tx, scope, in.SubmissionID)
			if err != nil {
				return nil, err
			}
			return listWorkCheckReads(ctx, tx, scope, candidate.ID, in.After)
		case "host_checks":
			_, candidate, err := a.readWorkSubmission(ctx, tx, scope, in.SubmissionID)
			if err != nil {
				return nil, err
			}
			return listWorkHostChecks(ctx, tx, scope, candidate.ID, in.After)
		case "reworks":
			return a.listWorkReworks(ctx, tx, scope, in.SubmissionID, in.After)
		case "decisions":
			return a.listWorkAcceptances(ctx, tx, scope, in.SubmissionID, in.After)
		case "confirm_checks":
			return a.recordHumanWorkChecks(ctx, tx, scope, agentWorkHumanChecksInput{in.SubmissionID, in.RequestID, in.ReviewVersion, in.Checks})
		case "decide":
			return a.decideWorkCandidateAs(ctx, tx, scope, agentWorkDecisionInput{in.SubmissionID, in.RequestID, in.ReviewVersion, in.Decision, strings.TrimSpace(in.Reason)}, true)
		}
		return nil, errAgentWorkAccess
	})
}

func (a *App) agentWorkHumanResponse(w http.ResponseWriter, r *http.Request, identity authIdentity) {
	var in agentWorkHumanRequest
	if !decodeJSONLimit(w, r, &in, 16<<10) {
		return
	}
	value, err := a.agentWorkHuman(r.Context(), identity, in)
	if err != nil {
		if errors.Is(err, errStaleWorkCheck) {
			apiJSON(w, http.StatusConflict, map[string]string{"code": "stale_work_check", "error": i18n.Translate(w.Header().Get("Content-Language"), err.Error())})
			return
		}
		apiError(w, http.StatusConflict, err.Error())
		return
	}
	apiJSON(w, http.StatusOK, value)
}
