package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"hash"
	"regexp"
	"slices"
	"strings"
)

type agentWorkCheckRequirement struct {
	ID          string   `json:"check_id"`
	Description string   `json:"description"`
	Sources     []string `json:"sources"`
}

type agentWorkRequiredCheck struct {
	agentWorkCheckRequirement
	Status      string `json:"status"`
	ConfirmedBy string `json:"confirmed_by,omitempty"`
}

var workCheckID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

func workChecksSchema() map[string]any {
	return map[string]any{"type": "array", "maxItems": 8, "items": codeModeSchema(map[string]any{
		"check_id": workText(64), "description": workText(256), "sources": map[string]any{"type": "array", "minItems": 1, "maxItems": 4, "uniqueItems": true,
			"items": map[string]any{"type": "string", "enum": []string{"agent_observed", "host_verified", "independent_review", "human_confirmed"}}}}, "check_id", "description", "sources")}
}

func validateWorkChecks(checks []agentWorkCheckRequirement) error {
	seen := map[string]bool{}
	if len(checks) > 8 {
		return errors.New("At most eight required checks may be specified")
	}
	for _, check := range checks {
		if !workCheckID.MatchString(check.ID) || seen[check.ID] || strings.TrimSpace(check.Description) == "" || !validWorkText(256, check.Description) || len(check.Sources) == 0 || len(check.Sources) > 4 {
			return errors.New("Required checks need unique bounded IDs, descriptions and explicit allowed evidence sources")
		}
		seen[check.ID] = true
		sources := map[string]bool{}
		for _, source := range check.Sources {
			if sources[source] || !slices.Contains([]string{"agent_observed", "host_verified", "independent_review", "human_confirmed"}, source) {
				return errors.New("Required checks cannot be satisfied by worker_claim or an unknown source")
			}
			sources[source] = true
		}
	}
	return nil
}

func workChecksText(checks []agentWorkCheckRequirement) string {
	text := ""
	for _, check := range checks {
		text += check.ID + check.Description + strings.Join(check.Sources, "")
	}
	return text
}

const agentWorkHumanSchema = `
CREATE TABLE IF NOT EXISTS agent_work_human_checks(
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, confirmation_id TEXT NOT NULL UNIQUE,
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, candidate_id TEXT NOT NULL, request_id TEXT NOT NULL, body TEXT NOT NULL,
 UNIQUE(user_id,origin_chat,request_id),
 FOREIGN KEY(candidate_id) REFERENCES agent_work_candidates(candidate_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS agent_work_parent_terminals(
 origin_chat TEXT NOT NULL, turn_id TEXT NOT NULL, status TEXT NOT NULL,
 PRIMARY KEY(origin_chat,turn_id), FOREIGN KEY(origin_chat,turn_id) REFERENCES turn_actors(session_id,turn_id) ON DELETE CASCADE
);
`

type agentWorkHumanCheckInput struct {
	CheckID string `json:"check_id"`
	Status  string `json:"status"`
	Basis   string `json:"basis"`
}

type agentWorkHumanChecksInput struct {
	SubmissionID  string                     `json:"submission_id"`
	RequestID     string                     `json:"request_id"`
	ReviewVersion string                     `json:"review_version"`
	Checks        []agentWorkHumanCheckInput `json:"checks"`
}

type agentWorkHumanChecks struct {
	ID           string                    `json:"confirmation_id"`
	Request      agentWorkHumanChecksInput `json:"request"`
	CandidateID  string                    `json:"candidate_id"`
	WorkID       string                    `json:"work_id"`
	SpecRevision int                       `json:"spec_revision"`
	agentWorkAssignmentRef
	Source      string `json:"source"`
	ConfirmedBy string `json:"confirmed_by"`
	CreatedAt   int64  `json:"created_at"`
}

func reviewWorkRequiredChecks(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, candidate agentWorkCandidate, spec agentWorkSpec, h hash.Hash, r *agentWorkReview) error {
	r.Checks = []agentWorkRequiredCheck{}
	bodies, err := workReviewBodies(ctx, tx, h, "human_checks", `SELECT body FROM agent_work_human_checks WHERE user_id=? AND origin_chat=? AND candidate_id=? ORDER BY sequence LIMIT 33`, 32, grant.identity.User.ID, grant.chat, candidate.ID)
	if err != nil {
		return err
	}
	inherited, err := reviewWorkArtifactFailures(ctx, tx, grant, candidate, h, r)
	if err != nil {
		return err
	}
	bodies = append(bodies, inherited...)
	if len(spec.RequiredChecks) == 0 {
		r.reason("required_check_contract_unavailable")
		r.reason("same_candidate_checks_unverified")
		return nil
	}
	for _, requirement := range spec.RequiredChecks {
		check := agentWorkRequiredCheck{agentWorkCheckRequirement: requirement, Status: "missing"}
		for _, body := range bodies {
			var confirmation agentWorkHumanChecks
			if err := json.Unmarshal(body, &confirmation); err != nil {
				return err
			}
			if confirmation.Source != "human_confirmed" || confirmation.WorkID != candidate.WorkID || confirmation.SpecRevision != candidate.SpecRevision || confirmation.agentWorkAssignmentRef != candidate.agentWorkAssignmentRef {
				continue
			}
			for _, observed := range confirmation.Request.Checks {
				if observed.CheckID != requirement.ID {
					continue
				}
				// 已知失败不可被后续确认覆盖；同一候选必须保留失败历史。
				if observed.Status == "failed" {
					check.Status = "failed"
					check.ConfirmedBy = confirmation.ConfirmedBy
				}
				if check.Status != "failed" && confirmation.CandidateID == candidate.ID && observed.Status == "passed" && slices.Contains(requirement.Sources, "human_confirmed") {
					check.Status = "passed"
					check.ConfirmedBy = confirmation.ConfirmedBy
				}
			}
		}
		r.Checks = append(r.Checks, check)
		if check.Status != "passed" {
			r.reason("required_checks_not_satisfied")
		}
		if check.Status == "failed" {
			r.reason("required_check_failed")
		}
	}
	return nil
}

// 重采集不解除相同产物、冻结工作范围内的失败；通过仍必须确认精确候选。
func reviewWorkArtifactFailures(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, candidate agentWorkCandidate, h hash.Hash, r *agentWorkReview) ([]json.RawMessage, error) {
	rows, err := tx.QueryContext(ctx, `SELECT body FROM agent_work_candidates WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? ORDER BY sequence LIMIT 33`, grant.identity.User.ID, grant.chat, candidate.ItemID, candidate.ItemRevision)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	count := 0
	for rows.Next() {
		count++
		if count > 32 {
			return nil, errors.New("Candidate review exceeds its artifact identity budget")
		}
		var body string
		var other agentWorkCandidate
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &other); err != nil {
			return nil, err
		}
		if other.ID != candidate.ID && other.WorkID == candidate.WorkID && other.SpecRevision == candidate.SpecRevision &&
			other.Request.Kind == candidate.Request.Kind && slices.Equal(other.Request.Paths, candidate.Request.Paths) &&
			other.Head == candidate.Head && other.Tree == candidate.Tree && other.Digest == candidate.Digest && other.FileCount == candidate.FileCount {
			ids = append(ids, other.ID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	// 每修订至多 32 个候选，每候选至多 32 条确认/收据；只纳入失败事实，空重采集不改变审阅。
	bodies, err := workReviewBodies(ctx, tx, h, "same_artifact_failed_checks", `SELECT body FROM agent_work_human_checks WHERE user_id=? AND origin_chat=? AND candidate_id IN (SELECT value FROM json_each(?))
		AND EXISTS(SELECT 1 FROM json_each(body,'$.request.checks') WHERE json_extract(value,'$.status')='failed') ORDER BY sequence LIMIT 1025`, 1024, grant.identity.User.ID, grant.chat, string(encoded))
	if err != nil {
		return nil, err
	}
	reads, err := workReviewBodies(ctx, tx, h, "same_artifact_failed_reads", `SELECT body FROM agent_work_check_reads WHERE user_id=? AND origin_chat=? AND candidate_id IN (SELECT value FROM json_each(?))
		AND (json_extract(body,'$.reported_status') IN ('failed','declined') OR json_extract(body,'$.reported_exit_code')<>0) ORDER BY sequence LIMIT 1025`, 1024, grant.identity.User.ID, grant.chat, string(encoded))
	if err != nil {
		return nil, err
	}
	if len(reads) > 0 {
		r.reason("failed_native_observation")
	}
	return bodies, nil
}
