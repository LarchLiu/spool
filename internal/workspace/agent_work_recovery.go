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

// 人工生命周期与执行、验收分开；收据只绑定新用户回合，不保存 grant 或待重放操作。
const workRecoverySchema = `
CREATE TABLE IF NOT EXISTS agent_work_lifecycle(
 user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 origin_chat TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE, work_id TEXT NOT NULL,
 version INTEGER NOT NULL, state TEXT NOT NULL CHECK(state IN ('active','paused','ended')),
 turn_id TEXT NOT NULL DEFAULT '', body TEXT NOT NULL,
 PRIMARY KEY(user_id,origin_chat,work_id)
);
CREATE TABLE IF NOT EXISTS agent_work_recovery_requests(
 recovery_id TEXT NOT NULL UNIQUE, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 origin_chat TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
 work_id TEXT NOT NULL, request_id TEXT NOT NULL, expected_version TEXT NOT NULL,
 turn_id TEXT NOT NULL DEFAULT '', state TEXT NOT NULL, body TEXT NOT NULL,
 PRIMARY KEY(user_id,origin_chat,request_id),
 UNIQUE(user_id,origin_chat,work_id,expected_version)
);
CREATE INDEX IF NOT EXISTS agent_work_recovery_turn ON agent_work_recovery_requests(user_id,origin_chat,turn_id);
CREATE TABLE IF NOT EXISTS agent_work_saved_answers(
 user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 origin_chat TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE, work_id TEXT NOT NULL,
 attention_id TEXT NOT NULL, item_id TEXT NOT NULL, item_revision INTEGER NOT NULL,
 revision INTEGER NOT NULL, body TEXT NOT NULL,
 PRIMARY KEY(user_id,origin_chat,work_id,attention_id)
);
CREATE TABLE IF NOT EXISTS agent_work_recovery_inputs(
 user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 origin_chat TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE, candidate_id TEXT NOT NULL,
 reason TEXT NOT NULL, PRIMARY KEY(user_id,origin_chat,candidate_id)
);`

var errWorkRecoveryChanged = errors.New("Work recovery facts changed; read the latest details before retrying")

const workRecoveryDetailLimit = 32 << 10

// ended 是人工结束，不是接受，也不证明执行已停止。
type agentWorkLifecycle struct {
	State   string `json:"state"`
	Version int    `json:"version"`
	// 补答/只读核查更新元数据版本，但不能停掉健康回合的新执行资格。
	TurnVersion int    `json:"turn_version,omitempty"`
	TurnID      string `json:"turn_id,omitempty"`
	DecidedBy   string `json:"decided_by,omitempty"`
	Reason      string `json:"reason,omitempty"`
	UpdatedAt   int64  `json:"updated_at,omitempty"`
}

type agentWorkRecoveryRetained struct {
	ItemID       string `json:"item_id"`
	SubmissionID string `json:"submission_id"`
	CandidateID  string `json:"candidate_id"`
	State        string `json:"state"`
	Verification string `json:"verification"`
}

type agentWorkSavedAnswer struct {
	Revision   int    `json:"revision"`
	Text       string `json:"text"`
	Option     int    `json:"option,omitempty"`
	AnsweredBy string `json:"answered_by"`
}

type agentWorkRecoveryQuestion struct {
	AttentionID string `json:"attention_id"`
	agentWorkAssignmentRef
	Server      string                `json:"server,omitempty"`
	TaskID      string                `json:"task_id,omitempty"`
	TurnID      string                `json:"turn_id,omitempty"`
	Question    string                `json:"question"`
	Options     []string              `json:"options,omitempty"`
	State       string                `json:"state"`
	SavedAnswer *agentWorkSavedAnswer `json:"saved_answer,omitempty"`
}

type agentWorkRecoveryDetails struct {
	Overview        agentWorkOverview           `json:"overview"`
	Spec            agentWorkSpec               `json:"spec"`
	Lifecycle       agentWorkLifecycle          `json:"lifecycle"`
	RecoveryVersion string                      `json:"recovery_version"`
	Complete        bool                        `json:"complete"`
	CanContinue     bool                        `json:"can_continue"`
	CanPause        bool                        `json:"can_pause"`
	CanEnd          bool                        `json:"can_end"`
	CanCheck        bool                        `json:"can_check"`
	CanSaveAnswer   bool                        `json:"can_save_answer"`
	ReadOnlyReason  string                      `json:"read_only_reason,omitempty"`
	Remaining       []agentWorkItem             `json:"remaining"`
	Retained        []agentWorkRecoveryRetained `json:"retained"`
	Blockers        []agentWorkRequiredAction   `json:"blockers"`
	Questions       []agentWorkRecoveryQuestion `json:"questions"`
	AutoRecovery    *agentWorkAutoRecovery      `json:"auto_recovery,omitempty"`
}

type agentWorkRecoveryRecord struct {
	ID            string                      `json:"recovery_id"`
	WorkID        string                      `json:"work_id"`
	SpecRevision  int                         `json:"spec_revision"`
	Version       int                         `json:"version"`
	TurnID        string                      `json:"turn_id,omitempty"`
	State         string                      `json:"state"`
	CheckComplete bool                        `json:"check_complete,omitempty"`
	FactsDigest   string                      `json:"facts_digest,omitempty"`
	Request       agentWorkHumanRequest       `json:"request"`
	Remaining     []agentWorkItem             `json:"remaining,omitempty"`
	Retained      []agentWorkRecoveryRetained `json:"retained,omitempty"`
	Questions     []agentWorkRecoveryQuestion `json:"questions,omitempty"`
	Mandate       *workMandateAuthority       `json:"mandate,omitempty"`
}

type agentWorkRecoveryResponse struct {
	RecoveryID string                   `json:"recovery_id,omitempty"`
	TurnID     string                   `json:"turn_id,omitempty"`
	State      string                   `json:"state"`
	Details    agentWorkRecoveryDetails `json:"details"`
}

func readWorkLifecycle(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, work string) (agentWorkLifecycle, error) {
	value, err := readWorkJSON[agentWorkLifecycle](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_lifecycle WHERE user_id=? AND origin_chat=? AND work_id=?`, scope.identity.User.ID, scope.chat, work))
	if errors.Is(err, errAgentWorkAccess) {
		return agentWorkLifecycle{State: "active", Version: 1, TurnVersion: 1}, nil
	}
	if value.TurnVersion == 0 {
		value.TurnVersion = value.Version
	}
	return value, err
}

func writeWorkLifecycle(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, work string, life agentWorkLifecycle) error {
	body, err := json.Marshal(life)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_lifecycle VALUES(?,?,?,?,?,?,?) ON CONFLICT(user_id,origin_chat,work_id) DO UPDATE SET version=excluded.version,state=excluded.state,turn_id=excluded.turn_id,body=excluded.body`, scope.identity.User.ID, scope.chat, work, life.Version, life.State, life.TurnID, string(body))
	return err
}

func readWorkRecoveryForTurn(ctx context.Context, tx *sql.Tx, grant agentMCPGrant) (agentWorkRecoveryRecord, bool, error) {
	if grant.turn == "" {
		return agentWorkRecoveryRecord{}, false, nil
	}
	record, err := readWorkJSON[agentWorkRecoveryRecord](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_recovery_requests WHERE user_id=? AND origin_chat=? AND turn_id=? AND turn_id<>''`, grant.identity.User.ID, grant.chat, grant.turn))
	if errors.Is(err, errAgentWorkAccess) {
		return record, false, nil
	}
	return record, err == nil, err
}

// 新回合可以使用当前账号策略，但不能扩展其明确恢复的工作/修订/剩余项。
func (a *App) checkWorkRecoveryWrite(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, workID string, item *agentWorkItem) error {
	if grant.mandate != nil {
		if err := a.store.checkWorkMandateAuthorityTx(ctx, tx, *grant.mandate); err != nil {
			return err
		}
	}
	if workID != "" {
		life, err := readWorkLifecycle(ctx, tx, grant, workID)
		if err != nil {
			return err
		}
		if life.State != "active" {
			return errors.New("This work is paused or ended; no new execution is authorized")
		}
	}
	record, recovery, err := readWorkRecoveryForTurn(ctx, tx, grant)
	if err != nil || !recovery {
		return err
	}
	return a.checkRecoveryRemainingItem(ctx, tx, grant, record, workID, item)
}

// 仅约束恢复回合的新写入。历史收据、普通回合和人工复核沿用各自的权限规则。
func (a *App) checkRecoveryItemMutation(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, ref agentWorkAssignmentRef) error {
	record, recovering, err := readWorkRecoveryForTurn(ctx, tx, grant)
	if err != nil || !recovering {
		return err
	}
	item, err := readWorkItem(ctx, tx, grant, ref)
	if err != nil {
		return err
	}
	return a.checkRecoveryRemainingItem(ctx, tx, grant, record, item.WorkID, &item)
}

func (a *App) checkRecoveryRemainingItem(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, record agentWorkRecoveryRecord, workID string, item *agentWorkItem) error {
	life, err := readWorkLifecycle(ctx, tx, grant, record.WorkID)
	if err != nil {
		return err
	}
	if life.State != "active" || life.TurnVersion != record.Version || life.TurnID != grant.turn || record.State != "running" || workID == "" || workID != record.WorkID {
		return errWorkRecoveryChanged
	}
	spec, err := readWorkSpec(ctx, tx, grant, record.WorkID, 0)
	if err != nil {
		return err
	}
	if spec.Revision != record.SpecRevision {
		return errWorkRecoveryChanged
	}
	if item == nil {
		return nil
	}
	if !slices.ContainsFunc(record.Remaining, func(original agentWorkItem) bool {
		return original.agentWorkAssignmentRef == item.agentWorkAssignmentRef && original.WorkID == item.WorkID && original.SpecRevision == item.SpecRevision && original.Server == item.Server && original.Project == item.Project && original.Workspace == item.Workspace && original.Backend == item.Backend && original.Required == item.Required && original.Deliverable == item.Deliverable && slices.Equal(original.Dependencies, item.Dependencies)
	}) {
		return errWorkRecoveryChanged
	}
	latest, err := readWorkItem(ctx, tx, grant, agentWorkAssignmentRef{ItemID: item.ItemID})
	if err != nil {
		return err
	}
	if !latest.Required || latest.ItemRevision != item.ItemRevision || latest.SpecRevision != record.SpecRevision {
		return errWorkRecoveryChanged
	}
	submission, err := recoveryAcceptanceSubmission(ctx, tx, grant, latest.agentWorkAssignmentRef)
	if err != nil || submission == "" {
		return err
	}
	review, err := a.reviewWorkCandidate(ctx, tx, grant, submission)
	if err != nil {
		return err
	}
	state, err := workAcceptanceState(ctx, tx, grant, review)
	if err != nil {
		return err
	}
	if state == "accepted" || state == "accepted_unverified" {
		return errors.New("This work item is already accepted; do not start another execution")
	}
	return nil
}

// 仅最新提交有过接受决定时才需复核该决定是否仍然有效。
func recoveryAcceptanceSubmission(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, ref agentWorkAssignmentRef) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT submission_id FROM agent_work_acceptances WHERE submission_id=(
		SELECT submission_id FROM agent_work_submissions WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? ORDER BY sequence DESC LIMIT 1)
		AND json_extract(body,'$.request.decision') IN ('accept','accept_unverified') LIMIT 1`,
		grant.identity.User.ID, grant.chat, ref.ItemID, ref.ItemRevision).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func recoveryRequestMatches(a, b agentWorkHumanRequest) bool {
	a.RequestID, b.RequestID = "", ""
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	return string(left) == string(right)
}

func validWorkRecoveryRequest(in agentWorkHumanRequest) bool {
	if !chatmodel.ValidID(in.OriginChat) || !chatmodel.ValidID(in.WorkID) || in.SpecRevision < 1 || in.SubmissionID != "" || in.ApprovalID != "" || in.OriginTurn != "" || in.ReviewVersion != "" || len(in.Checks) != 0 || in.Decision != "" || in.AcceptRisk || in.After != 0 {
		return false
	}
	if in.Operation == "details" {
		return in.RequestID == "" && in.RecoveryVersion == "" && in.Reason == "" && in.AttentionID == "" && in.AnswerText == "" && in.AnswerOption == 0
	}
	if !slices.Contains([]string{"continue", "pause", "end", "check", "save_answer"}, in.Operation) || !chatmodel.ValidID(in.RequestID) || in.RecoveryVersion == "" || len(in.RecoveryVersion) > 128 {
		return false
	}
	if in.Operation == "save_answer" {
		return in.Reason == "" && chatmodel.ValidID(in.AttentionID) && (validAttentionText(in.AnswerText, 1024) && in.AnswerOption == 0 || in.AnswerText == "" && in.AnswerOption > 0 && in.AnswerOption <= 4)
	}
	if in.AttentionID != "" || in.AnswerText != "" || in.AnswerOption != 0 {
		return false
	}
	if in.Operation == "pause" || in.Operation == "end" {
		return strings.TrimSpace(in.Reason) != "" && validWorkText(512, in.Reason)
	}
	return in.Reason == ""
}

func workRecoveryNow() int64 { return time.Now().UnixMilli() }

func (a *App) checkWorkRecoveryDelegation(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in localDelegationInput, server string) error {
	_, recovering, err := readWorkRecoveryForTurn(ctx, tx, grant)
	if err != nil {
		return err
	}
	if in.Work == nil {
		if recovering {
			return errors.New("A resumed work turn requires an explicit remaining work item")
		}
		return nil
	}
	item, err := readWorkItem(ctx, tx, grant, *in.Work)
	if err != nil {
		return err
	}
	if err := a.checkWorkRecoveryWrite(ctx, tx, grant, item.WorkID, &item); err != nil {
		return err
	}
	if recovering && (item.Server != server || item.Project != in.Project || item.Workspace != in.WorkspaceID || item.Backend != in.Backend) {
		return errWorkRecoveryChanged
	}
	return nil
}

func (a *App) prepareWorkRecovery(ctx context.Context, identity authIdentity, in agentWorkHumanRequest) (context.Context, agentWorkSpec, error) {
	value, err := a.humanWorkOperation(ctx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) { return readWorkSpec(ctx, tx, scope, in.WorkID, 0) })
	if err != nil {
		return ctx, agentWorkSpec{}, err
	}
	spec := value.(agentWorkSpec)
	var backend string
	if err := a.store.db.QueryRowContext(ctx, `SELECT backend FROM sessions WHERE id=?`, in.OriginChat).Scan(&backend); err != nil {
		return ctx, spec, err
	}
	if backend == string(chatmodel.BackendDSH) {
		ctx = context.WithValue(ctx, workRecoveryDSHSourceKey{}, a.store.dshSourceEnvironment())
	}
	if spec.Revision != in.SpecRevision {
		return ctx, spec, errWorkRecoveryChanged
	}
	ctx, err = a.prepareWorkOverview(ctx, agentMCPGrant{identity: identity, chat: in.OriginChat}, spec)
	if err != nil {
		return ctx, spec, err
	}
	ctx, err = a.prepareWorkRecoveryInputs(ctx, identity, in, spec)
	if err != nil {
		return ctx, spec, err
	}
	controls := map[string]string{}
	a.turnMu.Lock()
	for chat, control := range a.activeTurns {
		if control != nil {
			controls[chat] = control.id
		}
	}
	for chat, retiring := range a.retiringTurns {
		for control := range retiring {
			if controls[chat] == "" || control.id < controls[chat] {
				controls[chat] = control.id
			}
		}
	}
	a.turnMu.Unlock()
	ctx = context.WithValue(ctx, workRecoveryControlsKey{}, controls)
	ctx = context.WithValue(ctx, workRecoveryQueuesKey{}, a.workRecoveryQueuedChats())
	return ctx, spec, nil
}

func (a *App) workRecoveryDetailsTx(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, spec agentWorkSpec, live workOverviewSnapshot) (agentWorkRecoveryDetails, error) {
	d := agentWorkRecoveryDetails{Spec: spec, Complete: true, Remaining: []agentWorkItem{}, Retained: []agentWorkRecoveryRetained{}, Blockers: []agentWorkRequiredAction{}, Questions: []agentWorkRecoveryQuestion{}}
	life, err := readWorkLifecycle(ctx, tx, scope, spec.WorkID)
	if err != nil {
		return d, err
	}
	d.Lifecycle = life
	current, err := readWorkSpec(ctx, tx, scope, spec.WorkID, 0)
	if err != nil {
		return d, err
	}
	if current.Revision != spec.Revision {
		return d, errWorkRecoveryChanged
	}
	d.Overview, err = a.projectWorkOverview(ctx, tx, scope, current, live)
	if err != nil {
		return d, err
	}
	d.Complete = d.Overview.Complete
	// humanWorkOperation 已在本事务核对当前登录、成员及聊天控制权，不能持事务另取数据库连接。
	controlled := true
	d.CanCheck = controlled
	d.CanPause = controlled && life.State != "paused" && life.State != "ended"
	d.CanEnd = controlled && life.State != "ended"
	d.CanSaveAnswer = controlled && life.State != "ended"
	rows, err := tx.QueryContext(ctx, `SELECT body FROM agent_work_items i WHERE work_id=? AND spec_revision=? AND NOT EXISTS(SELECT 1 FROM agent_work_items n WHERE n.item_id=i.item_id AND n.revision>i.revision) ORDER BY item_id LIMIT 257`, spec.WorkID, spec.Revision)
	if err != nil {
		return d, err
	}
	items := []agentWorkItem{}
	for rows.Next() {
		if len(items) == 256 {
			d.Complete = false
			break
		}
		var body []byte
		var item agentWorkItem
		if err = rows.Scan(&body); err != nil {
			break
		}
		if err = json.Unmarshal(body, &item); err != nil {
			break
		}
		items = append(items, item)
	}
	rows.Close()
	if err != nil {
		return d, err
	}
	if err = rows.Err(); err != nil {
		return d, err
	}
	for _, item := range items {
		if !item.Required {
			continue
		}
		var submission string
		err := tx.QueryRowContext(ctx, `SELECT submission_id FROM agent_work_submissions WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? ORDER BY sequence DESC LIMIT 1`, scope.identity.User.ID, scope.chat, item.ItemID, item.ItemRevision).Scan(&submission)
		if errors.Is(err, sql.ErrNoRows) {
			d.Remaining = append(d.Remaining, item)
			continue
		}
		if err != nil {
			return d, err
		}
		review, err := a.reviewWorkCandidate(ctx, tx, scope, submission)
		if err != nil {
			d.Complete = false
			d.Remaining = append(d.Remaining, item)
			d.Blockers = append(d.Blockers, agentWorkRequiredAction{Kind: "execution_unverified", Owner: "user", ItemID: item.ItemID, SubmissionID: submission})
			continue
		}
		state, err := workAcceptanceState(ctx, tx, scope, review)
		if err != nil {
			return d, err
		}
		if state == "accepted" || state == "accepted_unverified" {
			d.Retained = append(d.Retained, agentWorkRecoveryRetained{ItemID: item.ItemID, SubmissionID: submission, CandidateID: review.CandidateID, State: state, Verification: review.Verification})
		} else {
			d.Remaining = append(d.Remaining, item)
		}
	}
	for _, action := range d.Overview.RequiredActions {
		if slices.Contains([]string{"cleanup_unconfirmed", "unreachable"}, action.Kind) {
			d.Blockers = append(d.Blockers, action)
		}
	}
	if live.Active != "" {
		d.Blockers = append(d.Blockers, agentWorkRequiredAction{Kind: "parent_running", Owner: "user", TurnID: live.Active})
	}
	if err := workRecoveryControlBlockers(ctx, tx, scope, spec, items, &d); err != nil {
		return d, err
	}
	var boundNative bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM antigravity_native_bindings WHERE chat_id=?)`, scope.chat).Scan(&boundNative); err != nil {
		return d, err
	}
	if boundNative {
		d.Blockers = append(d.Blockers, agentWorkRequiredAction{Kind: "execution_unverified", Owner: "user"})
	}
	// 恢复还要核查整个原工作的旧执行，不能只看当前候选的最高展示阶段。
	if err := a.workRecoveryExecutionBlockers(ctx, tx, scope, spec, live, &d); err != nil {
		return d, err
	}
	questions, complete, err := workRecoveryQuestions(ctx, tx, scope, spec, d.Overview.replaced)
	if err != nil {
		return d, err
	}
	d.Questions = questions
	d.Complete = d.Complete && complete
	var pending bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_recovery_requests WHERE user_id=? AND origin_chat=? AND work_id=? AND state='reserved')`, scope.identity.User.ID, scope.chat, spec.WorkID).Scan(&pending); err != nil {
		return d, err
	}
	if pending {
		d.Blockers = append(d.Blockers, agentWorkRequiredAction{Kind: "admission_pending", Owner: "user"})
	}
	var chatProject, chatPermission, chatBackend, chatModel, chatEffort string
	chatErr := tx.QueryRowContext(ctx, `SELECT project_id,permission_mode,backend,model,reasoning_effort FROM sessions WHERE id=?`, scope.chat).Scan(&chatProject, &chatPermission, &chatBackend, &chatModel, &chatEffort)
	if chatBackend == string(chatmodel.BackendDSH) {
		source, ok := ctx.Value(workRecoveryDSHSourceKey{}).(string)
		if !ok || checkWorkRecoveryDSHSource(ctx, tx, scope.chat, source) != nil {
			d.Blockers = append(d.Blockers, agentWorkRequiredAction{Kind: "execution_unverified", Owner: "user"})
		}
	}
	switch {
	case !controlled:
		d.ReadOnlyReason = "permission_denied"
	case life.State == "ended":
		d.ReadOnlyReason = "work_ended"
	case chatErr != nil || chatProject != spec.Project:
		d.ReadOnlyReason = "work_scope_changed"
	case chatPermission == "plan":
		d.ReadOnlyReason = "read_only"
	case !d.Complete:
		d.ReadOnlyReason = "facts_incomplete"
	case len(d.Blockers) > 0:
		d.ReadOnlyReason = "execution_unverified"
	case len(d.Remaining) == 0:
		d.ReadOnlyReason = "nothing_remaining"
	default:
		d.CanContinue = true
	}
	d.RecoveryVersion = workTestDigest([]any{d.Overview.FactsVersion, spec, life, d.Remaining, d.Retained, d.Questions, d.Blockers, d.Complete, controlled, chatProject, chatPermission, chatBackend, chatModel, chatEffort})
	if err := a.workAutoRecoveryTx(ctx, tx, scope, &d); err != nil {
		return d, err
	}
	if d.AutoRecovery != nil && d.AutoRecovery.Mandate != nil {
		m := d.AutoRecovery.Mandate
		d.RecoveryVersion = workTestDigest([]any{d.RecoveryVersion, m.ID, m.Version, m.State})
	}
	boundWorkRecoveryDetails(&d)
	return d, nil
}

func boundWorkRecoveryDetails(d *agentWorkRecoveryDetails) {
	for {
		body, err := json.Marshal(d)
		if err == nil && len(body) <= workRecoveryDetailLimit {
			return
		}
		d.Complete = false
		d.CanContinue = false
		d.ReadOnlyReason = "facts_incomplete"
		d.Overview.Complete = false
		if d.AutoRecovery != nil {
			d.AutoRecovery.CanAuthorize = false
			d.AutoRecovery.Complete = false
		}
		switch {
		case d.AutoRecovery != nil && len(d.AutoRecovery.Attempts) > 0:
			d.AutoRecovery.Attempts = d.AutoRecovery.Attempts[:len(d.AutoRecovery.Attempts)-1]
		case len(d.Questions) > 0:
			d.Questions = d.Questions[:len(d.Questions)-1]
		case len(d.Remaining) > 0:
			d.Remaining = d.Remaining[:len(d.Remaining)-1]
		case len(d.Retained) > 0:
			d.Retained = d.Retained[:len(d.Retained)-1]
		case len(d.Overview.Items) > 0:
			d.Overview.Items = d.Overview.Items[:len(d.Overview.Items)-1]
		case len(d.Overview.RequiredActions) > 1:
			d.Overview.RequiredActions = d.Overview.RequiredActions[:len(d.Overview.RequiredActions)-1]
		case len(d.Blockers) > 1:
			d.Blockers = d.Blockers[:len(d.Blockers)-1]
		// 仅缩减展示投影；恢复准入仍读取完整的存储契约，事实不完整时不能继续。
		case len(d.Spec.RequiredChecks) > 0:
			d.Spec.RequiredChecks = d.Spec.RequiredChecks[:len(d.Spec.RequiredChecks)-1]
		case d.Spec.Input != "":
			d.Spec.Input = ""
		case d.Spec.Constraints != "":
			d.Spec.Constraints = ""
		case d.Overview.Goal != "":
			d.Overview.Goal = ""
		case d.Spec.Acceptance != "":
			d.Spec.Acceptance = ""
		case d.Spec.Scope != "":
			d.Spec.Scope = ""
		case d.Spec.Goal != "":
			d.Spec.Goal = ""
		default:
			return
		}
	}
}

func workRecoveryQuestions(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, spec agentWorkSpec, replaced map[string]bool) ([]agentWorkRecoveryQuestion, bool, error) {
	// 已处理的历史问题不占恢复预算；未答的过期问题和人工补答仍按精确工作项保留。
	// 流式读取而非按历史总条数截断，预算只约束实际需要交给新回合的上下文。
	rows, err := tx.QueryContext(ctx, `SELECT q.body,i.item_id,i.revision,COALESCE(s.body,'') FROM agent_attentions q JOIN agent_work_assignments a ON a.user_id=q.user_id AND a.origin_chat=q.origin_chat AND a.server=q.server AND a.task_id=q.task_id AND a.turn_id=q.turn_id JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision LEFT JOIN agent_work_saved_answers s ON s.user_id=q.user_id AND s.origin_chat=q.origin_chat AND s.work_id=i.work_id AND s.attention_id=q.id AND s.item_id=i.item_id AND s.item_revision=i.revision WHERE q.user_id=? AND q.origin_chat=? AND i.work_id=? AND i.spec_revision=? AND NOT EXISTS(SELECT 1 FROM agent_work_items n WHERE n.item_id=i.item_id AND n.revision>i.revision)
	 AND (s.attention_id IS NOT NULL OR (COALESCE(json_extract(q.body,'$.state'),'')<>'processed' AND (COALESCE(json_extract(q.body,'$.state'),'')<>'expired' OR COALESCE(json_extract(q.body,'$.answer.processed_at'),0)<=0))) ORDER BY q.rowid`, scope.identity.User.ID, scope.chat, spec.WorkID, spec.Revision)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []agentWorkRecoveryQuestion{}
	complete := true
	size := 2
	for rows.Next() {
		var body []byte
		var saved string
		var item agentWorkAssignmentRef
		var question agentAttention
		if err := rows.Scan(&body, &item.ItemID, &item.ItemRevision, &saved); err != nil {
			return out, false, err
		}
		if err := json.Unmarshal(body, &question); err != nil {
			return out, false, err
		}
		ref := agentWorkExecutionRef{Server: question.Server, TaskID: question.TaskID, TurnID: question.TurnID}
		if replaced[ref.key()] {
			continue
		}
		value := agentWorkRecoveryQuestion{AttentionID: question.ID, agentWorkAssignmentRef: item, Server: question.Server, TaskID: question.TaskID, TurnID: question.TurnID, Question: question.Question, Options: question.Options, State: question.State}
		if saved != "" {
			var answer agentWorkSavedAnswer
			if err := json.Unmarshal([]byte(saved), &answer); err != nil {
				return out, false, err
			}
			value.SavedAnswer = &answer
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return out, false, err
		}
		size += len(encoded) + 1
		if size > workRecoveryDetailLimit {
			complete = false
			break
		}
		out = append(out, value)
	}
	return out, complete, rows.Err()
}

func (a *App) workRecoveryExecutionBlockers(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, spec agentWorkSpec, snapshot workOverviewSnapshot, d *agentWorkRecoveryDetails) error {
	rows, err := tx.QueryContext(ctx, `SELECT j.peer_id,j.task_id,j.turn_id,j.last_status,j.query_issue,j.stop_state,a.item_id,a.conversation_id,COALESCE(t.state,''),COALESCE(t.body,'') FROM agent_work_assignments a JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision JOIN agent_delegation_executions j ON j.user_id=a.user_id AND j.origin_chat=a.origin_chat AND j.peer_id=a.server AND j.task_id=a.task_id AND j.turn_id=a.turn_id LEFT JOIN federation_agent_tasks t ON t.peer_id=j.peer_id AND t.id=j.task_id AND t.subject=j.user_id AND t.origin_chat=j.origin_chat WHERE a.user_id=? AND a.origin_chat=? AND i.work_id=? ORDER BY j.peer_id,j.task_id,j.turn_id LIMIT 257`, scope.identity.User.ID, scope.chat, spec.WorkID)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	remote, _ := ctx.Value(workOverviewRemoteKey{}).(map[string]remoteAgentTask)
	for rows.Next() {
		count++
		if count > 256 {
			d.Complete = false
			break
		}
		var ref agentWorkExecutionRef
		var status, issue, stop, item, localStatus, body string
		if err := rows.Scan(&ref.Server, &ref.TaskID, &ref.TurnID, &status, &issue, &stop, &item, &ref.Conversation, &localStatus, &body); err != nil {
			return err
		}
		kind := ""
		if ref.Server == localAgentServer {
			var task remoteAgentTask
			if json.Unmarshal([]byte(body), &task) != nil || task.ID != ref.TaskID || task.TurnID != ref.TurnID || task.Status != localStatus || localStatus != status {
				kind = "execution_unverified"
			}
			if live := snapshot.Live[ref.Conversation]; live.Turn == ref.TurnID && (live.Status == "running" || live.Status == "pending") {
				kind = "shared_execution_running"
			}
		} else {
			task, ok := remote[ref.key()]
			if !ok || task.ID != ref.TaskID || task.TurnID != ref.TurnID || task.Status != status || !task.ExecutionQuiescent {
				kind = "execution_unverified"
			}
		}
		if issue != "" || status == "interrupted" || !delegationTaskTerminal(status) {
			kind = "execution_unverified"
		}
		if delegationTaskPending(status) {
			kind = "shared_execution_running"
		}
		if stop != "" && stop != "confirmed" {
			kind = "cleanup_unconfirmed"
		}
		if err := a.checkParentWorkTarget(ctx, tx, scope, ref); err != nil {
			kind = "execution_unverified"
		}
		if kind != "" {
			action := agentWorkRequiredAction{Kind: kind, Owner: "user", ItemID: item, Server: ref.Server, TaskID: ref.TaskID, TurnID: ref.TurnID}
			if !slices.Contains(d.Blockers, action) {
				d.Blockers = append(d.Blockers, action)
			}
		}
	}
	return rows.Err()
}

func (a *App) readWorkRecoveryDetails(ctx context.Context, identity authIdentity, in agentWorkHumanRequest) (agentWorkRecoveryDetails, error) {
	ctx, spec, err := a.prepareWorkRecovery(ctx, identity, in)
	if err != nil {
		return agentWorkRecoveryDetails{}, err
	}
	live := a.workOverviewLiveSnapshot(in.OriginChat)
	value, err := a.humanWorkOperation(ctx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		return a.workRecoveryDetailsTx(ctx, tx, scope, spec, live)
	})
	if err != nil {
		return agentWorkRecoveryDetails{}, err
	}
	return value.(agentWorkRecoveryDetails), nil
}
