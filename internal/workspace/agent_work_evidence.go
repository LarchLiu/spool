package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

const agentWorkEvidenceSchema = `
CREATE TABLE IF NOT EXISTS agent_work_evidence(
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, evidence_id TEXT NOT NULL UNIQUE,
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, candidate_id TEXT NOT NULL,
 request_id TEXT NOT NULL, report_id TEXT NOT NULL, check_name TEXT NOT NULL, body TEXT NOT NULL,
 UNIQUE(user_id,origin_chat,request_id), UNIQUE(candidate_id,report_id,check_name),
 FOREIGN KEY(origin_chat) REFERENCES sessions(id) ON DELETE CASCADE,
 FOREIGN KEY(candidate_id) REFERENCES agent_work_candidates(candidate_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_work_evidence_candidate ON agent_work_evidence(user_id,origin_chat,candidate_id,sequence);
`

type agentWorkEvidenceInput struct {
	CandidateID string `json:"candidate_id"`
	RequestID   string `json:"request_id"`
	ReportID    string `json:"report_id"`
	CheckName   string `json:"check_name"`
}

type agentWorkEvidence struct {
	agentWorkAssignmentRef
	ID             string                 `json:"evidence_id"`
	WorkID         string                 `json:"work_id"`
	SpecRevision   int                    `json:"spec_revision"`
	Execution      agentWorkExecutionRef  `json:"execution"`
	Request        agentWorkEvidenceInput `json:"request"`
	Source         string                 `json:"source"`
	ReportSource   string                 `json:"report_source"`
	ReportedStatus string                 `json:"reported_status"`
	Fingerprint    string                 `json:"fingerprint"`
	Verification   string                 `json:"verification"`
	Reason         string                 `json:"reason"`
	RecordedBy     string                 `json:"recorded_by"`
	RecordedTurn   string                 `json:"recorded_turn"`
	RecordedAgent  chatmodel.Backend      `json:"recorded_agent"`
	CreatedAt      int64                  `json:"created_at"`
}

func (in *agentWorkEvidenceInput) validate() error {
	in.CheckName = strings.TrimSpace(in.CheckName)
	if !chatmodel.ValidID(in.CandidateID) || !chatmodel.ValidID(in.RequestID) || !chatmodel.ValidID(in.ReportID) ||
		in.CheckName == "" || !validWorkText(160, in.CheckName) || strings.ContainsAny(in.CheckName, "\r\n") {
		return errors.New("Evidence needs exact candidate, request and report IDs and a bounded check label; a label does not satisfy an acceptance requirement")
	}
	return nil
}

func (a *App) parentWorkEvidenceCapabilities(grant agentMCPGrant) []codeModeCapability {
	id := workText(128)
	return []codeModeCapability{
		workCapability("record_evidence", "write", "Bind an existing report from the candidate's exact owned structured execution (local or explicitly negotiated remote) to that candidate and its frozen work/item revisions. check_name is only a label, not an acceptance requirement. Source is fixed as worker_claim even for a parent summary; records never assert checks passed, candidate consistency or acceptance. Does not execute tools, grant permission or resolve failures. Use a stable request_id; duplicate report/check bindings do not create progress.",
			codeModeSchema(map[string]any{"candidate_id": id, "request_id": id, "report_id": id, "check_name": workText(160)}, "candidate_id", "request_id", "report_id", "check_name"),
			func(ctx context.Context, in agentWorkEvidenceInput) (any, error) {
				if err := in.validate(); err != nil {
					return nil, err
				}
				return a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
					return a.recordWorkEvidence(ctx, tx, grant, in)
				})
			}),
		workCapability("evidence", "read", "Read two durable unverified evidence bindings for an exact candidate under current read permission. Pass next as after. Historical evidence is not a current acceptance conclusion; reading does not inspect files or native history, execute tools, restore old grants or change work state.",
			codeModeSchema(map[string]any{"candidate_id": id, "after": workInteger(1, 1<<53-1)}, "candidate_id"),
			func(ctx context.Context, in struct {
				CandidateID string `json:"candidate_id"`
				After       int64  `json:"after"`
			}) (any, error) {
				if !chatmodel.ValidID(in.CandidateID) || in.After < 0 {
					return nil, errAgentWorkAccess
				}
				return a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
					if _, err := a.readWorkEvidenceCandidate(ctx, tx, grant, in.CandidateID, false); err != nil {
						return nil, err
					}
					rows, err := tx.QueryContext(ctx, `SELECT sequence,body FROM agent_work_evidence WHERE user_id=? AND origin_chat=? AND candidate_id=? AND sequence>? ORDER BY sequence LIMIT 3`,
						grant.identity.User.ID, grant.chat, in.CandidateID, in.After)
					if err != nil {
						return nil, err
					}
					defer rows.Close()
					page := struct {
						Items []agentWorkEvidence `json:"items"`
						Next  int64               `json:"next,omitempty"`
					}{Items: []agentWorkEvidence{}}
					var sequence int64
					for rows.Next() {
						if len(page.Items) == 2 {
							page.Next = sequence
							break
						}
						var body string
						var evidence agentWorkEvidence
						if err := rows.Scan(&sequence, &body); err != nil {
							return nil, err
						}
						if err := json.Unmarshal([]byte(body), &evidence); err != nil {
							return nil, err
						}
						page.Items = append(page.Items, evidence)
					}
					return page, rows.Err()
				})
			}),
	}
}

func (a *App) readWorkEvidenceCandidate(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, id string, current bool) (agentWorkCandidate, error) {
	candidate, err := readWorkJSON[agentWorkCandidate](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_candidates WHERE user_id=? AND origin_chat=? AND candidate_id=?`, grant.identity.User.ID, grant.chat, id))
	if err != nil {
		return candidate, err
	}
	item, _, _, err := a.ownedWorkExecution(ctx, tx, grant, candidate.Request.Execution)
	if err != nil {
		return candidate, err
	}
	if item.agentWorkAssignmentRef != candidate.agentWorkAssignmentRef || item.WorkID != candidate.WorkID || item.SpecRevision != candidate.SpecRevision {
		return candidate, errAgentWorkAccess
	}
	if current {
		if err := (&approvedAgentWork{item: item}).checkCurrent(ctx, tx); err != nil {
			return candidate, err
		}
	}
	if candidate.Request.Execution.Server != localAgentServer {
		proof, err := a.checkWorkRemoteProofTx(ctx, tx, grant, candidate.Request.Execution)
		if err != nil || candidate.Remote == nil || candidate.Remote.ShareID != proof.Origin.ShareID || candidate.Remote.ShareRevision != proof.Origin.ShareRevision || proof.Item != candidate.agentWorkAssignmentRef || proof.WorkID != candidate.WorkID || proof.SpecRevision != candidate.SpecRevision {
			return candidate, errAgentWorkAccess
		}
		if current && candidate.Remote.ScopeDigest != proof.Origin.ScopeDigest {
			return candidate, errAgentWorkRevision
		}
		return candidate, nil
	}
	var accessible bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM projects p JOIN project_members m ON m.project_id=p.id WHERE p.id=? AND m.user_id=? AND p.archived=0)`, item.Project, grant.identity.User.ID).Scan(&accessible); err != nil {
		return candidate, err
	}
	if !accessible {
		return candidate, errAgentWorkAccess
	}
	return candidate, nil
}

func readWorkEvidenceRequest(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in agentWorkEvidenceInput) (agentWorkEvidence, bool, error) {
	evidence, err := readWorkJSON[agentWorkEvidence](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_evidence WHERE user_id=? AND origin_chat=? AND request_id=?`, grant.identity.User.ID, grant.chat, in.RequestID))
	if errors.Is(err, errAgentWorkAccess) {
		return evidence, false, nil
	}
	if err != nil {
		return evidence, false, err
	}
	if evidence.Request != in {
		return evidence, false, errors.New("Evidence request ID already belongs to different inputs")
	}
	return evidence, true, nil
}

func readCandidateWorkReport(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, candidate agentWorkCandidate, id string) (agentWorkReport, error) {
	ref := candidate.Request.Execution
	var row *sql.Row
	if ref.TaskID == "" {
		row = tx.QueryRowContext(ctx, `SELECT body FROM agent_work_parent_reports WHERE user_id=? AND origin_chat=? AND turn_id=? AND item_id=? AND report_id=?`,
			grant.identity.User.ID, grant.chat, ref.TurnID, candidate.ItemID, id)
	} else {
		row = tx.QueryRowContext(ctx, `SELECT body FROM agent_work_reports WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=? AND report_id=?`,
			grant.identity.User.ID, grant.chat, ref.Server, ref.TaskID, ref.TurnID, id)
	}
	return readWorkJSON[agentWorkReport](row)
}

func (a *App) recordWorkEvidence(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in agentWorkEvidenceInput) (agentWorkEvidence, error) {
	var evidence agentWorkEvidence
	candidate, err := a.readWorkEvidenceCandidate(ctx, tx, grant, in.CandidateID, true)
	if err != nil {
		return evidence, err
	}
	if stored, found, err := readWorkEvidenceRequest(ctx, tx, grant, in); err != nil || found {
		return stored, err
	}
	if err := a.checkRecoveryItemMutation(ctx, tx, grant, candidate.agentWorkAssignmentRef); err != nil {
		return evidence, err
	}
	report, err := readCandidateWorkReport(ctx, tx, grant, candidate, in.ReportID)
	if err != nil {
		return evidence, err
	}
	var duplicate bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_evidence WHERE candidate_id=? AND report_id=? AND check_name=?)`, in.CandidateID, in.ReportID, in.CheckName).Scan(&duplicate); err != nil {
		return evidence, err
	}
	if duplicate {
		return evidence, errors.New("This report and check label are already bound to this candidate; read existing evidence instead of recording duplicate progress")
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_work_evidence WHERE candidate_id=?`, candidate.ID).Scan(&count); err != nil {
		return evidence, err
	}
	if count >= 32 {
		return evidence, errors.New("This candidate's evidence limit has been reached")
	}
	// 只保存报告引用和完整结构的指纹，不复制自由文本、命令输出或原生历史。
	body, err := json.Marshal(report)
	if err != nil {
		return evidence, err
	}
	fingerprint := sha256.Sum256(body)
	evidence = agentWorkEvidence{agentWorkAssignmentRef: candidate.agentWorkAssignmentRef, ID: chatmodel.NewID(),
		WorkID: candidate.WorkID, SpecRevision: candidate.SpecRevision, Execution: candidate.Request.Execution, Request: in,
		Source: "worker_claim", ReportSource: report.Source, ReportedStatus: report.Status, Fingerprint: hex.EncodeToString(fingerprint[:]),
		Verification: "unverified", Reason: "report_claim_only", RecordedBy: grant.identity.User.ID, RecordedTurn: grant.turn, CreatedAt: time.Now().UnixMilli()}
	if err := tx.QueryRowContext(ctx, `SELECT backend FROM sessions WHERE id=?`, grant.chat).Scan(&evidence.RecordedAgent); err != nil {
		return evidence, err
	}
	body, err = json.Marshal(evidence)
	if err != nil {
		return evidence, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_evidence(evidence_id,user_id,origin_chat,candidate_id,request_id,report_id,check_name,body) VALUES(?,?,?,?,?,?,?,?)`,
		evidence.ID, grant.identity.User.ID, grant.chat, candidate.ID, in.RequestID, in.ReportID, in.CheckName, string(body))
	return evidence, err
}
