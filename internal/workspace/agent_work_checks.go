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
	// 仅显式选择的内建检查可使用宿主检查证据；名称和描述不能暗示执行方法。
	Verifier string `json:"verifier,omitempty"`
	// 内容审核路径随说明冻结，不能由调用者临时缩小为更容易通过的文件子集。
	ReviewPaths []string         `json:"review_paths,omitempty"`
	Test        *workJSTestSpec  `json:"test,omitempty"`
	Command     *workCommandSpec `json:"command,omitempty"`
}

type agentWorkRequiredCheck struct {
	agentWorkCheckRequirement
	Status      string `json:"status"`
	ConfirmedBy string `json:"confirmed_by,omitempty"`
	Source      string `json:"source,omitempty"`
	EvidenceID  string `json:"evidence_id,omitempty"`
}

var workCheckID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

func workChecksSchema() map[string]any {
	return map[string]any{"type": "array", "maxItems": 8, "items": codeModeSchema(map[string]any{
		"check_id": workText(64), "description": workText(256),
		"verifier":     map[string]any{"type": "string", "enum": []string{workGitTreeVerifier, workContentReviewer, workJSTestVerifier, workCommandVerifier}},
		"test":         workJSTestSchema(),
		"command":      workCommandSchema(),
		"review_paths": map[string]any{"type": "array", "minItems": 1, "maxItems": 8, "uniqueItems": true, "items": workText(256)},
		"sources": map[string]any{"type": "array", "minItems": 1, "maxItems": 4, "uniqueItems": true,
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
		if check.Test != nil && check.Verifier != workJSTestVerifier {
			return errors.New("A test contract requires the isolated_js_test verifier")
		}
		if check.Command != nil && check.Verifier != workCommandVerifier {
			return errors.New("A project command requires isolated_project_command")
		}
		switch check.Verifier {
		case workCommandVerifier:
			if !slices.Contains(check.Sources, "host_verified") || check.ReviewPaths != nil || !check.Command.valid() {
				return errors.New("A project command requires host_verified, an exact local image ID and frozen bounded argv")
			}
		case workJSTestVerifier:
			if !slices.Contains(check.Sources, "host_verified") || check.ReviewPaths != nil || !check.Test.valid() {
				return errors.New("An isolated JS test requires host_verified, a .js script, optional distinct files and 1-8 frozen input/expected string cases")
			}
		case "":
			if len(check.ReviewPaths) != 0 {
				return errors.New("Review paths require an explicit independent_content_review verifier")
			}
		case workGitTreeVerifier:
			if !slices.Contains(check.Sources, "host_verified") || len(check.ReviewPaths) != 0 {
				return errors.New("Git integrity requires host_verified and cannot imply content review")
			}
		case workContentReviewer:
			if !slices.Contains(check.Sources, "independent_review") || len(check.ReviewPaths) == 0 || len(check.ReviewPaths) > 8 {
				return errors.New("Content review requires independent_review and one to eight exact frozen paths")
			}
			paths := map[string]bool{}
			for _, path := range check.ReviewPaths {
				if !validWorkReviewPath(path) || paths[path] {
					return errors.New("Content review paths must be unique bounded ordinary relative paths")
				}
				paths[path] = true
			}
		default:
			return errors.New("Unsupported verifier; arbitrary test commands are not exposed")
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
		text += check.ID + check.Description + check.Verifier + strings.Join(check.ReviewPaths, "") + strings.Join(check.Sources, "")
		if check.Test != nil {
			body, _ := json.Marshal(check.Test)
			text += string(body)
		}
		if check.Command != nil {
			body, _ := json.Marshal(check.Command)
			text += string(body)
		}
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
	hostBodies, err := workReviewBodies(ctx, tx, h, "host_checks", `SELECT body FROM agent_work_host_checks WHERE user_id=? AND origin_chat=? AND candidate_id=? ORDER BY sequence LIMIT 33`, 32, grant.identity.User.ID, grant.chat, candidate.ID)
	if err != nil {
		return err
	}
	hostFailures, err := reviewWorkHostArtifactFailures(ctx, tx, grant, candidate, h)
	if err != nil {
		return err
	}
	hostChecks := make(map[string]agentWorkHostCheck)
	for _, body := range append(hostBodies, hostFailures...) {
		var observed agentWorkHostCheck
		if err := json.Unmarshal(body, &observed); err != nil {
			return err
		}
		if observed.WorkID != candidate.WorkID || observed.SpecRevision != candidate.SpecRevision || observed.agentWorkAssignmentRef != candidate.agentWorkAssignmentRef || observed.Head != candidate.Head || observed.Tree != candidate.Tree {
			continue
		}
		id := observed.Request.CheckID
		current := observed.Request.CandidateID == candidate.ID
		if observed.State == "running" {
			r.reason("host_check_running")
		}
		if hostChecks[id].Status == "failed" {
			continue
		}
		// 同一候选的新测试取代先前的通过；中断或未核实不能沿用旧通过。重采集只继承阻断事实。
		if current && (observed.Verifier == workJSTestVerifier || observed.Verifier == workCommandVerifier) {
			delete(hostChecks, id)
		}
		if observed.Command != nil && !observed.Command.CleanupConfirmed && observed.State != "running" {
			r.reason("host_check_stop_unconfirmed")
		}
		if observed.Source != "host_verified" || observed.Verification != "verified" {
			continue
		}
		if observed.Status == "failed" {
			r.reason("failed_host_check")
			hostChecks[id] = observed
		} else if current && observed.Status == "passed" {
			hostChecks[id] = observed
		}
	}
	// 旧候选或旧修订的运行中检查与容器停止责任不能被新候选或新通过掩盖。
	cleanupBodies, err := workReviewBodies(ctx, tx, h, "command_stop_obligations", `SELECT h.body FROM agent_work_host_checks h JOIN agent_work_candidates c ON c.candidate_id=h.candidate_id WHERE h.user_id=? AND h.origin_chat=? AND json_extract(c.body,'$.work_id')=? AND json_extract(h.body,'$.command.cleanup_confirmed')=0 AND json_extract(h.body,'$.state') IN ('running','interrupted','cleanup_unconfirmed') ORDER BY h.sequence LIMIT 1025`, 1024, grant.identity.User.ID, grant.chat, candidate.WorkID)
	if err != nil {
		return err
	}
	for _, body := range cleanupBodies {
		var observed agentWorkHostCheck
		if err := json.Unmarshal(body, &observed); err != nil {
			return err
		}
		if observed.State == "running" {
			r.reason("host_check_running")
		} else {
			r.reason("host_check_stop_unconfirmed")
		}
	}
	independentBodies, err := workReviewBodies(ctx, tx, h, "independent_reviews", `SELECT body FROM agent_work_independent_reviews WHERE user_id=? AND origin_chat=? AND candidate_id=? ORDER BY sequence LIMIT 33`, 32, grant.identity.User.ID, grant.chat, candidate.ID)
	if err != nil {
		return err
	}
	independentFailures, err := workReviewBodies(ctx, tx, h, "same_artifact_failed_independent_reviews", `SELECT r.body FROM agent_work_independent_reviews r JOIN agent_work_candidates c ON c.candidate_id=r.candidate_id
		WHERE r.user_id=? AND r.origin_chat=? AND r.candidate_id<>? AND c.user_id=r.user_id AND c.origin_chat=r.origin_chat
		AND c.item_id=? AND c.item_revision=? AND json_extract(c.body,'$.work_id')=? AND json_extract(c.body,'$.spec_revision')=?
		AND json_extract(c.body,'$.request.kind')='git_commit' AND json_extract(c.body,'$.head')=? AND json_extract(c.body,'$.tree')=?
		AND (json_extract(r.body,'$.status')='failed' OR r.state='running') ORDER BY r.sequence LIMIT 1025`, 1024, grant.identity.User.ID, grant.chat, candidate.ID, candidate.ItemID, candidate.ItemRevision, candidate.WorkID, candidate.SpecRevision, candidate.Head, candidate.Tree)
	if err != nil {
		return err
	}
	reviews := make(map[string]agentWorkIndependentReview)
	for _, body := range append(independentBodies, independentFailures...) {
		var observed agentWorkIndependentReview
		if err := json.Unmarshal(body, &observed); err != nil {
			return err
		}
		if observed.WorkID != candidate.WorkID || observed.SpecRevision != candidate.SpecRevision || observed.agentWorkAssignmentRef != candidate.agentWorkAssignmentRef || observed.Head != candidate.Head || observed.Tree != candidate.Tree {
			continue
		}
		id := observed.Request.CheckID
		// 新审核取代同一候选的旧通过；未核实或中断也不能恢复旧通过，已知失败仍保留。
		if observed.Request.CandidateID == candidate.ID && observed.Verifier == workContentReviewer && reviews[id].Status != "failed" {
			delete(reviews, id)
		}
		if observed.State == "running" {
			r.reason("independent_review_running")
			continue
		}
		if observed.State != "finished" || observed.Source != "independent_review" || observed.Verification != "verified" || observed.Verifier != workContentReviewer {
			continue
		}
		if observed.Status == "failed" {
			r.reason("failed_independent_review")
			reviews[id] = observed
		} else if observed.Status == "passed" && observed.Request.CandidateID == candidate.ID && reviews[id].Status != "failed" {
			reviews[id] = observed
		}
	}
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
					check.Source, check.EvidenceID = confirmation.Source, confirmation.ID
				}
				if check.Status != "failed" && confirmation.CandidateID == candidate.ID && observed.Status == "passed" && slices.Contains(requirement.Sources, "human_confirmed") {
					check.Status = "passed"
					check.ConfirmedBy = confirmation.ConfirmedBy
					check.Source, check.EvidenceID = confirmation.Source, confirmation.ID
				}
			}
		}
		if observed, ok := hostChecks[requirement.ID]; ok && observed.Verifier == requirement.Verifier && slices.Contains(requirement.Sources, "host_verified") {
			if observed.Status == "failed" || check.Status != "failed" && (observed.Verifier != workJSTestVerifier || observed.completeJSTest(requirement)) && (observed.Verifier != workCommandVerifier || observed.completeCommand(requirement)) {
				check.Status, check.Source, check.EvidenceID, check.ConfirmedBy = observed.Status, observed.Source, observed.ID, observed.CheckedBy
				if observed.Verifier == workCommandVerifier {
					check.ConfirmedBy = ""
					if observed.Status == "passed" {
						r.commandSnapshots = append(r.commandSnapshots, observed.Command.workCommandSnapshot)
					}
				}
				if observed.Verifier == workJSTestVerifier {
					check.ConfirmedBy = "" // 人工批准执行不是人工确认测试通过。
					if observed.Status == "passed" {
						r.verifiedFiles = append(r.verifiedFiles, observed.Test.Artifacts)
					}
				}
				if observed.Verifier == workGitTreeVerifier && observed.Status == "passed" {
					r.gitIntegrity = true
				}
			}
		}
		if observed, ok := reviews[requirement.ID]; ok && requirement.Verifier == workContentReviewer && slices.Contains(requirement.Sources, "independent_review") && check.Status != "failed" {
			// 批准发送不等于人工确认检查通过。
			check.Status, check.Source, check.EvidenceID, check.ConfirmedBy = observed.Status, observed.Source, observed.ID, ""
			if observed.Status == "passed" {
				r.verifiedFiles = append(r.verifiedFiles, observed.Artifacts)
				if validWorkInputProof(observed.RemoteInputs, candidate) {
					r.remoteIdentityVerified = true
				}
			}
		}
		if observed, ok := hostChecks[requirement.ID]; ok && check.EvidenceID == observed.ID && check.Status == "passed" && validWorkInputProof(observed.RemoteInputs, candidate) {
			r.remoteIdentityVerified = true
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
