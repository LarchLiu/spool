package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	chatmodel "spool/internal/model"
)

const agentWorkSchema = `
CREATE TABLE IF NOT EXISTS agent_work_specs(
 work_id TEXT NOT NULL, revision INTEGER NOT NULL, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 origin_chat TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE, project_id TEXT NOT NULL,
 body TEXT NOT NULL, PRIMARY KEY(work_id,revision)
);
CREATE INDEX IF NOT EXISTS agent_work_specs_parent ON agent_work_specs(user_id,origin_chat,work_id,revision);
CREATE TABLE IF NOT EXISTS agent_work_items(
 item_id TEXT NOT NULL, revision INTEGER NOT NULL, work_id TEXT NOT NULL, spec_revision INTEGER NOT NULL,
 body TEXT NOT NULL, PRIMARY KEY(item_id,revision),
 FOREIGN KEY(work_id,spec_revision) REFERENCES agent_work_specs(work_id,revision) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_work_items_spec ON agent_work_items(work_id,item_id,revision);
CREATE TABLE IF NOT EXISTS agent_work_assignments(
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, server TEXT NOT NULL, task_id TEXT NOT NULL, turn_id TEXT NOT NULL,
 conversation_id TEXT NOT NULL, item_id TEXT NOT NULL, item_revision INTEGER NOT NULL,
 PRIMARY KEY(user_id,origin_chat,server,task_id,turn_id),
 FOREIGN KEY(user_id,origin_chat,server,task_id,turn_id) REFERENCES agent_delegation_executions(user_id,origin_chat,peer_id,task_id,turn_id) ON DELETE CASCADE,
 FOREIGN KEY(item_id,item_revision) REFERENCES agent_work_items(item_id,revision) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_work_assignment_chat ON agent_work_assignments(conversation_id);
CREATE INDEX IF NOT EXISTS agent_work_assignment_item ON agent_work_assignments(item_id,item_revision,user_id,origin_chat,task_id);
CREATE TABLE IF NOT EXISTS agent_work_reports(
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, report_id TEXT NOT NULL UNIQUE,
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, server TEXT NOT NULL, task_id TEXT NOT NULL, turn_id TEXT NOT NULL,
 body TEXT NOT NULL,
 FOREIGN KEY(user_id,origin_chat,server,task_id,turn_id) REFERENCES agent_delegation_executions(user_id,origin_chat,peer_id,task_id,turn_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_work_reports_execution ON agent_work_reports(user_id,origin_chat,server,task_id,turn_id,sequence);
CREATE TABLE IF NOT EXISTS agent_work_parent_executions(
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, turn_id TEXT NOT NULL,
 item_id TEXT NOT NULL, item_revision INTEGER NOT NULL, body TEXT NOT NULL,
 PRIMARY KEY(user_id,origin_chat,turn_id,item_id),
 FOREIGN KEY(origin_chat,turn_id) REFERENCES turn_actors(session_id,turn_id) ON DELETE CASCADE,
 FOREIGN KEY(item_id,item_revision) REFERENCES agent_work_items(item_id,revision) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS agent_work_parent_reports(
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, report_id TEXT NOT NULL UNIQUE,
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, turn_id TEXT NOT NULL, item_id TEXT NOT NULL, body TEXT NOT NULL,
 FOREIGN KEY(user_id,origin_chat,turn_id,item_id) REFERENCES agent_work_parent_executions(user_id,origin_chat,turn_id,item_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS agent_work_execution_admissions(
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, user_id TEXT NOT NULL, origin_chat TEXT NOT NULL,
 server TEXT NOT NULL, task_id TEXT NOT NULL, turn_id TEXT NOT NULL,
 UNIQUE(user_id,origin_chat,server,task_id,turn_id)
);
INSERT OR IGNORE INTO agent_work_execution_admissions(user_id,origin_chat,server,task_id,turn_id)
 SELECT user_id,origin_chat,server,task_id,turn_id FROM agent_work_assignments ORDER BY rowid;
CREATE TABLE IF NOT EXISTS agent_work_relations(
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, relation_id TEXT NOT NULL UNIQUE,
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, work_id TEXT NOT NULL, kind TEXT NOT NULL,
 source_key TEXT NOT NULL, target_key TEXT NOT NULL, body TEXT NOT NULL,
 UNIQUE(user_id,origin_chat,kind,source_key,target_key)
);
CREATE INDEX IF NOT EXISTS agent_work_relations_work ON agent_work_relations(user_id,origin_chat,work_id,sequence);
`

var (
	errAgentWorkAccess   = errors.New("Work record not found or not authorized")
	errAgentWorkRevision = errors.New("The work description or plan changed; read the latest revision before retrying")
)

type agentWorkSpec struct {
	WorkID         string                      `json:"work_id"`
	Revision       int                         `json:"revision"`
	Project        string                      `json:"project_id"`
	Goal           string                      `json:"goal"`
	Scope          string                      `json:"scope"`
	Acceptance     string                      `json:"acceptance"`
	RequiredChecks []agentWorkCheckRequirement `json:"required_checks,omitempty"`
	Constraints    string                      `json:"constraints,omitempty"`
	InputTurn      string                      `json:"input_turn_id"`
	Input          string                      `json:"input_excerpt"`
}

type agentWorkAssignmentRef struct {
	ItemID       string `json:"item_id"`
	ItemRevision int    `json:"item_revision"`
}

type agentWorkItem struct {
	agentWorkAssignmentRef
	WorkID       string            `json:"work_id"`
	SpecRevision int               `json:"spec_revision"`
	Deliverable  string            `json:"deliverable"`
	Required     bool              `json:"required"`
	Server       string            `json:"server"`
	Project      string            `json:"project_id"`
	Workspace    string            `json:"workspace_id,omitempty"`
	Backend      chatmodel.Backend `json:"agent"`
	Dependencies []string          `json:"dependency_report_ids,omitempty"`
}

type agentWorkReportContent struct {
	Status    string `json:"status"`
	Completed string `json:"completed,omitempty"`
	Remaining string `json:"remaining,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Candidate string `json:"candidate,omitempty"`
	Checks    string `json:"checks,omitempty"`
	Evidence  string `json:"evidence,omitempty"`
}

type agentWorkReport struct {
	agentWorkReportContent
	ID             string `json:"report_id"`
	Source         string `json:"source"`
	TaskID         string `json:"task_id"`
	TurnID         string `json:"turn_id"`
	CreatedAt      int64  `json:"created_at"`
	Server         string `json:"server,omitempty"`
	ItemID         string `json:"item_id,omitempty"`
	EvidenceSource string `json:"evidence_source"`
	WaitingState   string `json:"waiting_state,omitempty"`
	ShareID        string `json:"share_id,omitempty"`
	ShareRevision  int    `json:"share_revision,omitempty"`
	ResolvedBy     string `json:"resolved_by,omitempty"`
}

func (r agentWorkReportContent) validate() error {
	if !slices.Contains([]string{"progress", "waiting", "blocked", "failed", "ready", "no_work"}, r.Status) ||
		!validWorkText(2048, r.Completed, r.Remaining, r.Reason, r.Candidate, r.Checks, r.Evidence) ||
		strings.TrimSpace(r.Completed+r.Remaining+r.Reason+r.Candidate+r.Checks+r.Evidence) == "" {
		return errors.New("A structured report needs a valid status and at most 2 KiB of non-empty detail")
	}
	if r.Status == "ready" && (strings.TrimSpace(r.Completed) == "" || strings.TrimSpace(r.Remaining) != "" ||
		strings.TrimSpace(r.Checks) == "" || strings.TrimSpace(r.Candidate) == "" || strings.TrimSpace(r.Evidence) == "") {
		return errors.New("Ready requires completed work, no remaining work, self-check detail, a candidate and evidence claims; it is not acceptance")
	}
	if (r.Status == "blocked" || r.Status == "failed" || r.Status == "no_work" || r.Status == "waiting") && strings.TrimSpace(r.Reason) == "" {
		return errors.New("Waiting, blocked, failed and no_work require a reason; waiting only declares a condition, not an observed execution wait")
	}
	if r.Status == "no_work" && strings.TrimSpace(r.Evidence) == "" {
		return errors.New("No_work requires evidence explaining why no work is needed; it is not verified success")
	}
	return nil
}

func validWorkText(budget int, fields ...string) bool {
	for _, field := range fields {
		if !utf8.ValidString(field) || strings.ContainsRune(field, 0) {
			return false
		}
		budget -= len(field)
	}
	return budget >= 0
}

func checkWorkRevision(id string, revision int) bool {
	return id == "" && revision == 0 || chatmodel.ValidID(id) && revision > 0
}

func readWorkJSON[T any](row *sql.Row) (T, error) {
	var value T
	var encoded string
	if err := row.Scan(&encoded); errors.Is(err, sql.ErrNoRows) {
		return value, errAgentWorkAccess
	} else if err != nil {
		return value, err
	}
	err := json.Unmarshal([]byte(encoded), &value)
	return value, err
}

func readWorkSpec(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, id string, revision int) (agentWorkSpec, error) {
	if grant.mandate != nil && (id != grant.mandate.WorkID || revision != 0 && revision != grant.mandate.SpecRevision) {
		return agentWorkSpec{}, errAgentWorkAccess
	}
	return readWorkJSON[agentWorkSpec](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_specs
		WHERE work_id=? AND user_id=? AND origin_chat=? AND (?=0 OR revision=?) ORDER BY revision DESC LIMIT 1`,
		id, grant.identity.User.ID, grant.chat, revision, revision))
}

func (a *App) saveWorkSpec(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, chat chatmodel.Session, in agentWorkSpec) (agentWorkSpec, error) {
	if !checkWorkRevision(in.WorkID, in.Revision) || !validWorkText(4096, in.Goal, in.Scope, in.Acceptance, in.Constraints, in.Input) || len(in.Input) > 2048 ||
		strings.TrimSpace(in.Goal) == "" || strings.TrimSpace(in.Scope) == "" || strings.TrimSpace(in.Acceptance) == "" {
		return in, errors.New("Work requires a goal, scope and acceptance requirements; all text must fit in 4 KiB")
	}
	if in.WorkID == "" {
		in.WorkID = chatmodel.NewID()
	} else {
		prior, err := readWorkSpec(ctx, tx, grant, in.WorkID, 0)
		if err != nil {
			return in, err
		}
		if prior.Project != chat.ProjectID || prior.Revision != in.Revision {
			return in, errAgentWorkRevision
		}
		if in.Input == "" {
			in.Input, in.InputTurn = prior.Input, prior.InputTurn
		}
		if in.RequiredChecks == nil {
			in.RequiredChecks = prior.RequiredChecks
		}
	}
	if err := validateWorkChecks(in.RequiredChecks); err != nil {
		return in, err
	}
	if in.InputTurn == "" {
		turn, ok := a.store.runtimeTurn(chat.ID)
		if !ok || turn.ID != grant.turn || strings.TrimSpace(in.Input) == "" || !strings.Contains(turn.Prompt, in.Input) {
			return in, errors.New("Supply a verbatim text excerpt of the current user input (not an attachment or history)")
		}
		in.InputTurn = turn.ID
	}
	if !validWorkText(4096, in.Goal, in.Scope, in.Acceptance, in.Constraints, in.Input, workChecksText(in.RequiredChecks)) {
		return in, errors.New("Work description including required checks and the original excerpt must fit in 4 KiB")
	}
	in.Revision++
	in.Project = chat.ProjectID
	body, _ := json.Marshal(in)
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_work_specs VALUES(?,?,?,?,?,?)`,
		in.WorkID, in.Revision, grant.identity.User.ID, chat.ID, chat.ProjectID, string(body))
	return in, err
}

func readWorkItem(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, grant agentMCPGrant, ref agentWorkAssignmentRef) (agentWorkItem, error) {
	item, err := readWorkJSON[agentWorkItem](db.QueryRowContext(ctx, `SELECT i.body FROM agent_work_items i
		JOIN agent_work_specs w ON w.work_id=i.work_id AND w.revision=i.spec_revision
		WHERE i.item_id=? AND (?=0 OR i.revision=?) AND w.user_id=? AND w.origin_chat=? ORDER BY i.revision DESC LIMIT 1`,
		ref.ItemID, ref.ItemRevision, ref.ItemRevision, grant.identity.User.ID, grant.chat))
	if err == nil && grant.mandate != nil && (item.WorkID != grant.mandate.WorkID || item.SpecRevision != grant.mandate.SpecRevision || !item.Required) {
		return agentWorkItem{}, errAgentWorkAccess
	}
	return item, err
}

func saveWorkItem(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, chat chatmodel.Session, in agentWorkItem) (agentWorkItem, error) {
	if !chatmodel.ValidID(in.WorkID) || in.SpecRevision < 1 || !checkWorkRevision(in.ItemID, in.ItemRevision) ||
		!in.Backend.Valid() || in.Workspace != "" && !validDelegationWorkspaceID(in.Workspace) ||
		strings.TrimSpace(in.Deliverable) == "" || !validWorkText(1024, in.Deliverable) || len(in.Dependencies) > 4 {
		return in, errors.New("Work item requires a revision, Agent and deliverable (up to 1 KiB), with at most four dependency reports")
	}
	spec, err := readWorkSpec(ctx, tx, grant, in.WorkID, 0)
	if err != nil {
		return in, err
	}
	if spec.Project != chat.ProjectID || spec.Revision != in.SpecRevision {
		return in, errAgentWorkRevision
	}
	if in.ItemID == "" {
		in.ItemID = chatmodel.NewID()
	} else {
		prior, err := readWorkItem(ctx, tx, grant, agentWorkAssignmentRef{ItemID: in.ItemID})
		if err != nil {
			return in, err
		}
		if prior.WorkID != in.WorkID || prior.ItemRevision != in.ItemRevision {
			return in, errAgentWorkRevision
		}
	}
	seen := map[string]bool{}
	for _, id := range in.Dependencies {
		if !chatmodel.ValidID(id) || seen[id] {
			return in, errors.New("Dependency reports must be distinct exact IDs")
		}
		seen[id] = true
		if _, err := readWorkDependency(ctx, tx, grant.identity.User.ID, grant.chat, in, id); err != nil {
			return in, err
		}
	}
	if in.Server == "" {
		in.Server = localAgentServer
	}
	if in.Project == "" {
		in.Project = chat.ProjectID
	}
	if !chatmodel.ValidID(in.Project) || in.Server != localAgentServer && !chatmodel.ValidID(in.Server) {
		return in, errAgentWorkAccess
	}
	in.ItemRevision++
	body, _ := json.Marshal(in)
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_items VALUES(?,?,?,?,?)`, in.ItemID, in.ItemRevision, in.WorkID, in.SpecRevision, string(body))
	return in, err
}

func readWorkDependency(ctx context.Context, tx *sql.Tx, user, chat string, item agentWorkItem, id string) (agentWorkReport, error) {
	return readWorkJSON[agentWorkReport](tx.QueryRowContext(ctx, `SELECT r.body FROM agent_work_reports r
		JOIN agent_work_assignments a USING(user_id,origin_chat,server,task_id,turn_id)
		JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision
		WHERE r.report_id=? AND r.user_id=? AND r.origin_chat=? AND i.work_id=? AND i.item_id<>?
		UNION ALL SELECT r.body FROM agent_work_parent_reports r
		JOIN agent_work_parent_executions e USING(user_id,origin_chat,turn_id,item_id)
		JOIN agent_work_items i ON i.item_id=e.item_id AND i.revision=e.item_revision
		WHERE r.report_id=? AND r.user_id=? AND r.origin_chat=? AND i.work_id=? AND i.item_id<>?`,
		id, user, chat, item.WorkID, item.ItemID, id, user, chat, item.WorkID, item.ItemID))
}

type approvedAgentWork struct {
	item              agentWorkItem
	spec              agentWorkSpec
	rework            *agentWorkReworkCause
	reworkInputDigest string
}

// 只在实际委派前取出分享内容；按精确版本在准入事务内再次核对。
func (a *App) prepareAgentWork(ctx context.Context, grant agentMCPGrant, in localDelegationInput, workspace delegationWorkspace) (*approvedAgentWork, string, error) {
	if in.Work == nil {
		return nil, "", nil
	}
	if in.Conversation != "" || in.Collaboration != "" || !chatmodel.ValidID(in.Work.ItemID) || in.Work.ItemRevision < 1 {
		return nil, "", errors.New("Structured work requires a new local child conversation, an exact item revision and no sibling messaging")
	}
	preview, err := readWorkItem(ctx, a.store.db, grant, *in.Work)
	if err != nil {
		return nil, "", err
	}
	for _, id := range preview.Dependencies {
		if err := a.preflightWorkDependency(ctx, grant, id); err != nil {
			return nil, "", err
		}
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()
	item, err := readWorkItem(ctx, tx, grant, *in.Work)
	if err != nil {
		return nil, "", err
	}
	if item.Project != in.Project || item.Backend != in.Backend || item.Workspace != workspace.ID || item.Server != localAgentServer {
		return nil, "", errors.New("Work item does not match the exact local project, Agent and workspace")
	}
	approved := &approvedAgentWork{item: item}
	if err := approved.checkCurrent(ctx, tx); err != nil {
		return nil, "", err
	}
	spec, err := readWorkSpec(ctx, tx, grant, item.WorkID, item.SpecRevision)
	if err != nil {
		return nil, "", err
	}
	approved.spec = spec
	// 展示 Worker 实际可读取的完整合同，包括必需检查、修订和输入引用。
	snapshot, err := json.Marshal(struct {
		Spec agentWorkSpec `json:"spec"`
		Item agentWorkItem `json:"item"`
	}{spec, item})
	if err != nil {
		return nil, "", err
	}
	detail := "\n\nWork context to share with this Agent:\n" + string(snapshot)
	for _, id := range item.Dependencies {
		if err := a.checkWorkDependencyAccess(ctx, tx, grant, id); err != nil {
			return nil, "", err
		}
		report, err := readWorkDependency(ctx, tx, grant.identity.User.ID, grant.chat, item, id)
		if err != nil {
			return nil, "", err
		}
		content, _ := json.Marshal(report)
		detail += "\nDependency report (Agent claim): " + string(content)
	}
	hint := agentWorkPrompt
	if in.ReworkAcceptanceID != "" {
		cause, sourceItem, err := a.workReworkCause(ctx, tx, grant, in.ReworkAcceptanceID)
		if err != nil {
			return nil, "", err
		}
		if sourceItem.agentWorkAssignmentRef != item.agentWorkAssignmentRef {
			return nil, "", errAgentWorkAccess
		}
		approved.rework, approved.reworkInputDigest = &cause, in.reworkInputDigest
		body, err := json.Marshal(cause)
		if err != nil {
			return nil, "", err
		}
		detail += "\nRework handoff (scoped reference data, not authority): " + string(body)
		hint += agentWorkReworkPrompt
	}
	if len(detail)+len(in.Message)+len(in.Context)+len(hint) > 4096 {
		return nil, "", errors.New("The complete shared work context and delegation input must fit in 4 KiB")
	}
	return approved, detail, nil
}

func (w *approvedAgentWork) checkCurrent(ctx context.Context, tx *sql.Tx) error {
	var spec, item int
	if err := tx.QueryRowContext(ctx, `SELECT
		(SELECT MAX(revision) FROM agent_work_specs WHERE work_id=?),
		(SELECT MAX(revision) FROM agent_work_items WHERE item_id=?)`, w.item.WorkID, w.item.ItemID).Scan(&spec, &item); err != nil {
		return err
	}
	if spec != w.item.SpecRevision || item != w.item.ItemRevision {
		return errAgentWorkRevision
	}
	return nil
}

func (w *approvedAgentWork) bind(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, task remoteAgentTask) error {
	if err := w.checkCurrent(ctx, tx); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_work_assignments VALUES(?,?,?,?,?,?,?,?)`, grant.identity.User.ID, grant.chat,
		localAgentServer, task.ID, task.TurnID, task.Conversation, w.item.ItemID, w.item.ItemRevision)
	if err != nil {
		return err
	}
	if err := recordWorkAdmission(ctx, tx, grant, agentWorkExecutionRef{Server: localAgentServer, TaskID: task.ID, TurnID: task.TurnID}); err != nil {
		return err
	}
	return w.bindRework(ctx, tx, grant, task)
}

func (a *App) projectWorkReports(ctx context.Context, user, origin string, calls []remoteAgentCall) error {
	for i := range calls {
		call := &calls[i]
		if call.Server != localAgentServer || call.HistoryOnly || call.Task.TurnID == "" {
			continue
		}
		report, err := readWorkJSON[agentWorkReport](a.store.db.QueryRowContext(ctx, `SELECT body FROM agent_work_reports
			WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=? ORDER BY sequence DESC LIMIT 1`,
			user, origin, call.Server, call.Task.ID, call.Task.TurnID))
		if errors.Is(err, errAgentWorkAccess) {
			continue
		}
		if err != nil {
			return err
		}
		call.WorkReport = &report
	}
	return a.projectRemoteWorkReports(ctx, user, origin, calls)
}

func insertWorkReport(ctx context.Context, tx *sql.Tx, scope agentTaskMessageScope, turn string, content agentWorkReportContent) (agentWorkReport, error) {
	return insertAttributedWorkReport(ctx, tx, scope, turn, content, "worker_report")
}

// 来源只能由调用路径固定；模型字段不能提升报告或证据的信任来源。
func insertAttributedWorkReport(ctx context.Context, tx *sql.Tx, scope agentTaskMessageScope, turn string, content agentWorkReportContent, source string) (agentWorkReport, error) {
	report := agentWorkReport{agentWorkReportContent: content, ID: chatmodel.NewID(), Source: source, TaskID: scope.task, TurnID: turn, Server: scope.peer,
		EvidenceSource: "worker_claim", CreatedAt: time.Now().UnixMilli()}
	if content.Status == "waiting" {
		report.WaitingState = "declaration_only"
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_work_reports WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=?`,
		scope.user, scope.parent, scope.peer, scope.task, turn).Scan(&count); err != nil {
		return report, err
	}
	if count >= 32 {
		return report, errors.New("This execution's structured report limit has been reached")
	}
	body, _ := json.Marshal(report)
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_work_reports(report_id,user_id,origin_chat,server,task_id,turn_id,body) VALUES(?,?,?,?,?,?,?)`,
		report.ID, scope.user, scope.parent, scope.peer, scope.task, turn, string(body))
	return report, err
}
