package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	chatmodel "spool/internal/model"
)

// These references are host-only. Neither HTTP nor Code Mode input can construct them.
type workMandateSourceKey struct{}
type workMandatePreReceiptTaskKey struct{}
type workMandatePreReceiptTask struct{ peer, task, turn string }
type workMandateSource struct {
	authority workMandateAuthority
	turn      string
}

const workMandateSourceSchema = `
CREATE TABLE IF NOT EXISTS agent_work_mandate_turn_sources(
 origin_chat TEXT NOT NULL,turn_id TEXT NOT NULL,mandate_id TEXT NOT NULL,mandate_version INTEGER NOT NULL,
 attempt_id TEXT NOT NULL,user_id TEXT NOT NULL,work_id TEXT NOT NULL,spec_revision INTEGER NOT NULL,
 PRIMARY KEY(origin_chat,turn_id),UNIQUE(mandate_id,mandate_version,attempt_id),
 FOREIGN KEY(origin_chat,turn_id) REFERENCES turn_actors(session_id,turn_id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS agent_work_mandate_federation_sources(
 ref TEXT PRIMARY KEY REFERENCES federation_sources(ref) ON DELETE CASCADE,
 origin_chat TEXT NOT NULL,turn_id TEXT NOT NULL,authority TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS agent_work_mandate_delegation_cleanup(
 user_id TEXT NOT NULL,origin_chat TEXT NOT NULL,origin_turn TEXT NOT NULL,peer_id TEXT NOT NULL,
 task_id TEXT NOT NULL,turn_id TEXT NOT NULL,peer_generation TEXT NOT NULL,cleanup_ref TEXT NOT NULL,
 PRIMARY KEY(user_id,origin_chat,origin_turn,peer_id,task_id,turn_id));
CREATE TABLE IF NOT EXISTS agent_work_mandate_remote_cleanup(
 ref TEXT PRIMARY KEY,peer_id TEXT NOT NULL,peer_generation TEXT NOT NULL,subject TEXT NOT NULL,
 origin_chat TEXT NOT NULL,task_id TEXT NOT NULL,turn_id TEXT NOT NULL,chat_id TEXT NOT NULL,
 UNIQUE(peer_id,subject,origin_chat,task_id,turn_id));
`

func validWorkMandateAuthority(v workMandateAuthority) bool {
	return chatmodel.ValidID(v.MandateID) && v.Version > 0 && chatmodel.ValidID(v.AttemptID) && chatmodel.ValidID(v.UserID) && chatmodel.ValidID(v.OriginChat) && chatmodel.ValidID(v.WorkID) && v.SpecRevision > 0
}

func (s *Store) checkWorkMandateSourceTx(ctx context.Context, tx *sql.Tx, v workMandateAuthority, turn string, preparing bool) error {
	if !validWorkMandateAuthority(v) {
		return os.ErrPermission
	}
	if err := s.checkWorkMandateAuthorityTx(ctx, tx, v); err != nil {
		return err
	}
	// Current ordinary account/project/chat authority is required, without a login cookie.
	var allowed bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users u JOIN sessions s ON s.id=?
 JOIN projects p ON p.id=s.project_id JOIN project_members m ON m.project_id=p.id AND m.user_id=u.id
 LEFT JOIN users owner ON owner.id=s.user_id
 WHERE u.id=? AND u.disabled=0 AND p.archived=0 AND owner.disabled=0 AND `+mainSessionSQL+`
 AND `+visibleSessionSQL+` AND `+controllableSessionSQL+`
 AND NOT EXISTS(SELECT 1 FROM federation_users WHERE user_id=u.id)
 AND NOT EXISTS(SELECT 1 FROM automation_chats WHERE session_id=s.id)
 AND NOT EXISTS(SELECT 1 FROM local_sessions WHERE session_id=s.id)
 AND (s.user_id=u.id OR p.shared_chats=1 OR EXISTS(SELECT 1 FROM chat_collaborators WHERE session_id=s.id AND user_id=u.id)))`, v.OriginChat, v.UserID).Scan(&allowed)
	if err != nil {
		return err
	}
	if !allowed {
		return os.ErrPermission
	}
	if preparing {
		return nil
	}
	if !chatmodel.ValidID(turn) {
		return os.ErrPermission
	}
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_mandate_turn_sources x
 JOIN turn_actors a ON a.session_id=x.origin_chat AND a.turn_id=x.turn_id
 JOIN agent_work_mandate_attempts attempt ON attempt.attempt_id=x.attempt_id AND attempt.mandate_id=x.mandate_id AND attempt.mandate_version=x.mandate_version AND attempt.turn_id=x.turn_id AND attempt.state='running'
 JOIN sessions s ON s.id=x.origin_chat
 WHERE x.origin_chat=? AND x.turn_id=? AND x.mandate_id=? AND x.mandate_version=? AND x.attempt_id=?
 AND x.user_id=? AND x.work_id=? AND x.spec_revision=? AND a.user_id=x.user_id AND a.actor_kind='work_recovery'
 AND s.status=? AND NOT EXISTS(SELECT 1 FROM turn_actors newer WHERE newer.session_id=a.session_id
 AND (newer.started_at>a.started_at OR newer.started_at=a.started_at AND newer.turn_id>a.turn_id)))`, v.OriginChat, turn, v.MandateID, v.Version, v.AttemptID, v.UserID, v.WorkID, v.SpecRevision, chatmodel.StatusRunning).Scan(&allowed)
	if err != nil {
		return err
	}
	if !allowed {
		return os.ErrPermission
	}
	grant := agentMCPGrant{chat: v.OriginChat, turn: turn, identity: authIdentity{User: User{ID: v.UserID}}}
	record, found, err := readWorkRecoveryForTurn(ctx, tx, grant)
	if err != nil {
		return err
	}
	if !found || record.Mandate == nil || *record.Mandate != v || record.WorkID != v.WorkID || record.SpecRevision != v.SpecRevision || record.TurnID != turn || record.State != "running" {
		return os.ErrPermission
	}
	return nil
}

func (a *App) checkWorkMandateSourceTx(ctx context.Context, tx *sql.Tx, v workMandateAuthority, turn string, preparing bool) error {
	return a.store.checkWorkMandateSourceTx(ctx, tx, v, turn, preparing)
}

func (a *App) withWorkMandateOperation(ctx context.Context, v workMandateAuthority, call func(*sql.Tx, agentMCPGrant) (any, error)) (any, error) {
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = a.checkWorkMandateSourceTx(ctx, tx, v, "", true); err != nil {
		return nil, err
	}
	grant := agentMCPGrant{chat: v.OriginChat, identity: authIdentity{User: User{ID: v.UserID}}, mandate: &v, ctx: ctx}
	result, err := call(tx, grant)
	if err != nil {
		return nil, err
	}
	return result, tx.Commit()
}

func (a *App) workMandateCodeModeSession(grant agentMCPGrant) (chatmodel.Session, error) {
	if grant.mandate == nil || grant.chat != grant.mandate.OriginChat || grant.identity.User.ID != grant.mandate.UserID {
		return chatmodel.Session{}, os.ErrPermission
	}
	tx, err := a.store.db.BeginTx(grant.ctx, nil)
	if err != nil {
		return chatmodel.Session{}, err
	}
	defer tx.Rollback()
	if err = a.checkWorkMandateSourceTx(grant.ctx, tx, *grant.mandate, grant.turn, false); err != nil {
		return chatmodel.Session{}, err
	}
	if err = tx.Commit(); err != nil {
		return chatmodel.Session{}, err
	}
	chat, ok := a.store.getSession(grant.chat)
	if !ok || !a.allowsAgentCodeMode(chat) {
		return chatmodel.Session{}, os.ErrPermission
	}
	return chat, nil
}

func (a *App) checkRemoteWorkMandateMessageSource(ctx context.Context, scope agentTaskMessageScope) error {
	if scope.remoteMandate == nil || scope.peer == localAgentServer {
		return errAgentTaskMessageAccess
	}
	peer, err := federationPeer(a.store.db, scope.peer)
	if err != nil || peer.generation != scope.peerGeneration || !peer.Accept {
		return errAgentTaskMessageAccess
	}
	checked, err := a.federationCall(ctx, peer, federationCheck, scope.sourceRef)
	if err != nil || checked.Subject == nil || checked.Subject.SourceKind != "work_mandate" || checked.Subject.SourceMandate == nil || *checked.Subject.SourceMandate != scope.remoteMandate.authority || checked.Subject.SourceTurn != scope.remoteMandate.turn {
		return errAgentTaskMessageAccess
	}
	return nil
}

func hasWorkMandateApprovalSource(ctx context.Context) bool {
	if _, ok := ctx.Value(workMandateSourceKey{}).(workMandateSource); ok {
		return true
	}
	scope, _ := ctx.Value(agentTaskMessagesKey{}).(agentTaskMessageScope)
	return scope.mandate != nil || scope.remoteMandate != nil
}

func (a *App) checkWorkMandateApprovalSource(ctx context.Context, chat, turn string) error {
	source, ok := ctx.Value(workMandateSourceKey{}).(workMandateSource)
	if !ok {
		scope, scoped := ctx.Value(agentTaskMessagesKey{}).(agentTaskMessageScope)
		if !scoped {
			return nil
		}
		if scope.remoteMandate != nil {
			return a.checkRemoteWorkMandateMessageSource(ctx, scope)
		}
		if scope.mandate == nil {
			return nil
		}
		source = *scope.mandate
		chat, turn = source.authority.OriginChat, source.turn
	}
	if source.authority.OriginChat != chat || source.turn != turn {
		return os.ErrPermission
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return a.checkWorkMandateSourceTx(ctx, tx, source.authority, turn, false)
}

// An admitted human input supersedes all background authorization for this chat,
// including an event waiting for a predecessor to exit. It never adds that input
// to an automated turn or changes its finite scope.
func (s *Store) invalidateWorkMandateUserInputTx(ctx context.Context, tx *sql.Tx, chat string, identity authIdentity) error {
	rows, err := tx.QueryContext(ctx, `SELECT body FROM agent_work_mandates WHERE origin_chat=? AND state IN ('active','needs_attention')`, chat)
	if err != nil {
		return err
	}
	var mandates []agentWorkMandate
	for rows.Next() {
		var body []byte
		var mandate agentWorkMandate
		if err = rows.Scan(&body); err == nil {
			err = json.Unmarshal(body, &mandate)
		}
		if err != nil {
			break
		}
		mandates = append(mandates, mandate)
	}
	rowsErr := rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if rowsErr != nil {
		return rowsErr
	}
	if len(mandates) == 0 {
		return nil
	}
	var current bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM auth_sessions a JOIN users u ON u.id=a.user_id WHERE a.token_hash=? AND a.user_id=? AND a.expires_at>? AND u.disabled=0)`, identity.TokenHash, identity.User.ID, time.Now().UnixMilli()).Scan(&current); err != nil {
		return err
	}
	if !current {
		return os.ErrPermission
	}
	for _, mandate := range mandates {
		mandate.State, mandate.Reason = "revoked", "human_takeover"
		mandate.Version++
		if err = writeWorkMandate(ctx, tx, mandate); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) takeOverWorkMandateInput(ctx context.Context, chat string, input messageInput) (bool, error) {
	if input.agentIdentity == nil || input.workMandate != nil || input.agentTaskMessages != nil {
		return false, nil
	}
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	var cancels []context.CancelFunc
	if control := a.activeTurns[chat]; control != nil && control.mandate != nil {
		cancels = append(cancels, control.cancel)
	}
	for preparation := range a.workMandatePreparations {
		if preparation.authority.OriginChat == chat {
			cancels = append(cancels, preparation.cancel)
		}
	}
	if len(cancels) == 0 {
		return false, nil
	}
	if !a.store.CanControlChat(input.agentIdentity.User.ID, chat) {
		return false, os.ErrPermission
	}
	if err := execInTransaction(a.store.db, func(tx *sql.Tx) error {
		return a.store.invalidateWorkMandateUserInputTx(ctx, tx, chat, *input.agentIdentity)
	}); err != nil {
		return false, err
	}
	for _, cancel := range cancels {
		cancel()
	}
	return true, nil
}

func (a *App) workMandateHumanTakeover(v workMandateAuthority, turn string) bool {
	var taken bool
	err := a.store.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM agent_work_mandates WHERE mandate_id=? AND origin_chat=? AND state='revoked' AND json_extract(body,'$.reason')='human_takeover') AND NOT EXISTS(SELECT 1 FROM agent_delegation_executions WHERE origin_chat=? AND origin_turn=? AND (stop_state IN ('requested','unconfirmed') OR (stop_state<>'confirmed' AND last_status NOT IN ('completed','failed','stopped'))))`, v.MandateID, v.OriginChat, v.OriginChat, turn).Scan(&taken)
	return err == nil && taken
}

// This is both the discovery and dispatch allowlist. New capability families do
// not inherit background authority merely because an authorizer can use them.
func workMandateCapabilityAllowed(id string) bool {
	switch id {
	case "work.read_spec", "work.read_item", "work.executions", "work.reports", "work.parent_summary", "work.bind_parent",
		"work.replace_execution", "work.carry_forward", "work.relations", "work.overview",
		"work.capture_candidate", "work.candidates", "work.record_evidence", "work.evidence",
		"work.check_tools", "work.read_check", "work.check_reads", "work.verify_check", "work.host_checks", "work.stop_check",
		"work.review_check", "work.independent_reviews", "work.submit_candidate", "work.submissions", "work.review_candidate",
		"work.decide_candidate", "work.acceptances", "work.delegate_rework", "work.reworks",
		"federation.delegate", "federation.task", "federation.cancel", "federation.send", "federation.inbox":
		return true
	default:
		return false
	}
}

func (a *App) checkWorkMandateCapabilityTarget(ctx context.Context, grant agentMCPGrant, id string, args json.RawMessage) error {
	if id == "work.reports" || id == "work.parent_summary" {
		var ref agentWorkExecutionRef
		if err := json.Unmarshal(args, &ref); err != nil {
			return err
		}
		ref.normalize()
		tx, err := a.store.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var item agentWorkAssignmentRef
		if ref.TaskID == "" {
			err = tx.QueryRowContext(ctx, `SELECT item_id,item_revision FROM agent_work_parent_executions WHERE user_id=? AND origin_chat=? AND turn_id=? AND item_id=?`, grant.identity.User.ID, grant.chat, ref.TurnID, ref.ItemID).Scan(&item.ItemID, &item.ItemRevision)
		} else {
			err = tx.QueryRowContext(ctx, `SELECT item_id,item_revision FROM agent_work_assignments WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=?`, grant.identity.User.ID, grant.chat, ref.Server, ref.TaskID, ref.TurnID).Scan(&item.ItemID, &item.ItemRevision)
		}
		if err != nil {
			return err
		}
		// These legacy capabilities otherwise check only chat/execution ownership.
		// Keep remote target preflight in their existing dispatcher, outside this transaction.
		_, err = readWorkItem(ctx, tx, grant, item)
		return err
	}
	if id != "federation.task" && id != "federation.cancel" && id != "federation.send" && id != "federation.inbox" {
		return nil // Work parameters and structured delegation use their existing transaction scopes.
	}
	var input struct {
		Server string `json:"server"`
		TaskID string `json:"task_id"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return err
	}
	if input.Server == "" {
		input.Server = localAgentServer
	}
	var owned bool
	if err := a.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_delegation_executions WHERE user_id=? AND origin_chat=? AND origin_turn=? AND peer_id=? AND task_id=? AND turn_id<>'')`, grant.identity.User.ID, grant.chat, grant.turn, input.Server, input.TaskID).Scan(&owned); err != nil {
		return err
	}
	if !owned {
		return os.ErrPermission
	}
	return nil
}

func workMandateContext(ctx context.Context, grant agentMCPGrant) context.Context {
	if grant.mandate != nil {
		return context.WithValue(ctx, workMandateSourceKey{}, workMandateSource{*grant.mandate, grant.turn})
	}
	return ctx
}

func (s *Store) federationIssueWorkMandate(ctx context.Context, identity authIdentity, target string, source workMandateSource) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if identity.User.ID != source.authority.UserID {
		return "", os.ErrPermission
	}
	if err = s.checkWorkMandateSourceTx(ctx, tx, source.authority, source.turn, source.turn == ""); err != nil {
		return "", err
	}
	peer, err := federationPeer(tx, target)
	if err != nil || !peer.allows(identity.User.ID) {
		return "", errFederationDenied
	}
	now := time.Now()
	mandate, err := readWorkMandate(ctx, tx, agentMCPGrant{identity: identity, chat: source.authority.OriginChat}, source.authority.MandateID)
	if err != nil {
		return "", err
	}
	expires := min(mandate.ExpiresAt, now.Add(time.Duration(mandate.MaxActiveSeconds-mandate.SpentActiveSeconds)*time.Second).UnixMilli())
	ref := randomToken()
	// session_hash is a private source discriminator, not an auth session/token.
	_, err = tx.ExecContext(ctx, `INSERT INTO federation_sources(ref,peer_id,session_hash,subject,expires_at) VALUES(?,?,?,?,?)`, ref, target, "work_mandate\n"+ref, identity.User.ID, expires)
	if err != nil {
		return "", err
	}
	body, _ := json.Marshal(source.authority)
	if _, err = tx.ExecContext(ctx, `INSERT INTO agent_work_mandate_federation_sources VALUES(?,?,?,?)`, ref, source.authority.OriginChat, source.turn, string(body)); err != nil {
		return "", err
	}
	ticket := randomToken()
	if _, err = tx.ExecContext(ctx, `INSERT INTO federation_tickets VALUES(?,?,?)`, tokenHash(ticket), ref, min(expires, now.Add(federationTicketTTL).UnixMilli())); err != nil {
		return "", err
	}
	return ticket, tx.Commit()
}

func (a *App) federationIssueForSource(ctx context.Context, identity authIdentity, target string) (string, error) {
	if source, ok := ctx.Value(workMandateSourceKey{}).(workMandateSource); ok {
		return a.store.federationIssueWorkMandate(ctx, identity, target, source)
	}
	return a.store.federationIssue(identity, target)
}

func (s *Store) verifyWorkMandateFederationSourceTx(ctx context.Context, tx *sql.Tx, peer FederationPeer, ref string) (federationSubject, error) {
	var subject federationSubject
	var body, turn string
	var expires int64
	err := tx.QueryRowContext(ctx, `SELECT u.id,u.nickname,COALESCE(v.style,?),COALESCE(v.seed,''),f.ref,f.expires_at,x.authority,x.turn_id
 FROM federation_sources f JOIN agent_work_mandate_federation_sources x ON x.ref=f.ref
 JOIN users u ON u.id=f.subject LEFT JOIN user_avatars v ON v.user_id=u.id
 WHERE f.ref=? AND f.peer_id=? AND f.revoked=0 AND f.expires_at>? AND u.disabled=0`, DefaultAvatar().Style, ref, peer.ID, time.Now().UnixMilli()).Scan(&subject.ID, &subject.Nickname, &subject.Avatar.Style, &subject.Avatar.Seed, &subject.SourceRef, &expires, &body, &turn)
	if err != nil {
		return subject, err
	}
	var authority workMandateAuthority
	if err = json.Unmarshal([]byte(body), &authority); err != nil {
		return subject, err
	}
	if !peer.allows(subject.ID) {
		return subject, errFederationDenied
	}
	if err = s.checkWorkMandateSourceTx(ctx, tx, authority, turn, turn == ""); err != nil {
		return subject, err
	}
	subject.Remaining = expires - time.Now().UnixMilli()
	subject.SourceKind = "work_mandate"
	subject.SourceMandate = &authority
	subject.SourceTurn = turn
	return subject, nil
}

func (s *Store) currentWorkMandateFederationRef(ctx context.Context, peer FederationPeer, ref string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var typed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_mandate_federation_sources WHERE ref=?)`, ref).Scan(&typed); err != nil || !typed {
		return typed, err
	}
	if _, err = s.verifyWorkMandateFederationSourceTx(ctx, tx, peer, ref); err != nil {
		return true, err
	}
	return true, tx.Commit()
}

func bindWorkMandateTurnSourceTx(ctx context.Context, tx *sql.Tx, v workMandateAuthority, turn chatmodel.Turn) error {
	if !validWorkMandateAuthority(v) || turn.UserID != v.UserID {
		return os.ErrPermission
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_work_mandate_turn_sources VALUES(?,?,?,?,?,?,?,?)`, v.OriginChat, turn.ID, v.MandateID, v.Version, v.AttemptID, v.UserID, v.WorkID, v.SpecRevision)
	return err
}

// Record an explicit host/user cause before cancellation; context.Canceled alone
// does not identify who stopped execution.
func (s *Store) recordWorkMandateTurnCause(chat, turn, cause string) error {
	return execInTransaction(s.db, func(tx *sql.Tx) error {
		return s.recordWorkMandateTurnEndTx(context.Background(), tx, chat, turn, string(chatmodel.StatusRunning), cause)
	})
}

func isWorkMandateRootTurn(ctx context.Context, chat, turn string) bool {
	source, ok := ctx.Value(workMandateSourceKey{}).(workMandateSource)
	return ok && source.authority.OriginChat == chat && source.turn == turn
}

func (a *App) workMandateExecutionStop(ctx context.Context, chat, turn string) error {
	source, ok := ctx.Value(workMandateSourceKey{}).(workMandateSource)
	if !ok || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil // A provider/tool's own timeout is not the host execution budget.
	}
	if source.authority.OriginChat != chat || source.turn != turn {
		return errors.Join(ctx.Err(), os.ErrPermission)
	}
	// The canceled execution context cannot write its own terminal cause. This
	// independent transaction records only the exact stop; it grants no new work.
	return errors.Join(ctx.Err(), a.store.recordWorkMandateTurnCause(chat, turn, "budget_stop"))
}

func workMandateTerminalCause(status chatmodel.SessionStatus, runErr error, stoppedBy string) string {
	if stoppedBy != "" {
		return "user_stop"
	}
	if status == chatmodel.StatusFailed && runErr != nil && !errors.Is(runErr, context.Canceled) && !errors.Is(runErr, context.DeadlineExceeded) {
		return "backend_interrupted"
	}
	return "unknown"
}

const federationWorkMandateCapability = "work-mandate-source-v1"

func (a *App) probeRemoteWorkMandateSource(ctx context.Context, identity authIdentity, peer FederationPeer, authorize func() error) error {
	ticket, err := a.federationIssueForSource(ctx, identity, peer.ID)
	if err != nil {
		return err
	}
	request := federationAgentPayload{Operation: federationWorkMandateCapability}
	answer, err := a.federationSendTracked(ctx, peer, federationMessage{Action: federationAgentAction, Value: ticket, Agent: &request}, authorize, nil)
	if err != nil {
		return err
	}
	if answer.Agent == nil || answer.Agent.Error != "" || string(answer.Agent.Result) != "true" {
		return errors.New("Remote server does not support work mandate sources and exact cancellation; hand back to the user")
	}
	return nil
}

func workMandateGrantKey(v workMandateAuthority, turn string) string {
	return fmt.Sprintf("work_mandate\n%s\n%d\n%s\n%s", v.MandateID, v.Version, v.AttemptID, turn)
}

func (a *App) setWorkMandateTaskStopCause(task *remoteAgentTask) {
	if task.TurnID == "" || task.Conversation == "" {
		return
	}
	var cause string
	if a.store.db.QueryRow(`SELECT cause FROM agent_work_mandate_interruptions WHERE origin_chat=? AND turn_id=?`, task.Conversation, task.TurnID).Scan(&cause) == nil {
		task.StopCause = cause
	} else if task.Status == "stopped" {
		task.StopCause = "unknown"
	}
}

const federationWorkMandateCleanup = "work-mandate-cleanup-v1"

// Cleanup waits for this admitted child, not for its parent's shared project.
// The parent is necessarily still active while it joins this cleanup.
func (a *App) workMandateExecutionQuiescentLocked(task remoteAgentTask) bool {
	if !delegationTaskTerminal(task.Status) || task.Status == "interrupted" {
		return false
	}
	if control := a.activeTurns[task.Conversation]; control != nil && control.id == task.TurnID {
		return false
	}
	for control := range a.retiringTurns[task.Conversation] {
		if control.id == task.TurnID {
			return false
		}
	}
	return true
}

// The signed peer and an opaque admission receipt authorize only the exact owned
// task's stop/query. There is deliberately no login, project read, or active Mandate.
func (a *App) receiveWorkMandateCleanup(ctx context.Context, peer FederationPeer, ref string, request federationAgentPayload) (remoteAgentTask, error) {
	var task remoteAgentTask
	if !peer.Accept || !federationSecret(ref) || !chatmodel.ValidID(request.TaskID) || !chatmodel.ValidID(request.ExpectedTurnID) || request.WorkMandateSource != nil || (request.Text != "task" && request.Text != "cancel") {
		return task, errFederationDenied
	}
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	current, err := federationPeer(a.store.db, peer.ID)
	if err != nil || !current.Accept || current.generation != peer.generation {
		return task, errFederationDenied
	}
	var generation, body, chat string
	err = a.store.db.QueryRowContext(ctx, `SELECT x.peer_generation,t.body,x.chat_id FROM agent_work_mandate_remote_cleanup x
 JOIN federation_agent_tasks t ON t.id=x.task_id AND t.peer_id=x.peer_id AND t.subject=x.subject AND t.origin_chat=x.origin_chat
 WHERE x.ref=? AND x.peer_id=? AND x.origin_chat=? AND x.task_id=? AND x.turn_id=?`, ref, peer.ID, request.OriginChat, request.TaskID, request.ExpectedTurnID).Scan(&generation, &body, &chat)
	if err != nil {
		return task, errFederationDenied
	}
	if generation != peer.generation {
		return task, errFederationDenied
	}
	if err = json.Unmarshal([]byte(body), &task); err != nil {
		return task, err
	}
	if task.ID != request.TaskID || task.TurnID != request.ExpectedTurnID || task.Conversation != chat {
		return task, errDelegationExecutionChanged
	}
	if control := a.activeTurns[chat]; control != nil {
		if control.id != task.TurnID {
			return task, errDelegationExecutionChanged
		}
		if request.Text == "cancel" {
			if err := a.store.recordWorkMandateTurnCause(chat, task.TurnID, "parent_cleanup"); err != nil {
				return task, err
			}
			control.cancel()
		}
	} else if task.Status == "running" {
		return task, errors.New("Owned execution exit is unconfirmed")
	}
	// This is not a general status/read capability: only the minimum cleanup facts.
	task.Progress, task.Text, task.Approval = "", "", nil
	task.ExecutionQuiescent = a.workMandateExecutionQuiescentLocked(task)
	a.setWorkMandateTaskStopCause(&task)
	return task, nil
}

func (a *App) recordWorkMandateDelegationCleanup(ctx context.Context, source workMandateSource, peer FederationPeer, task remoteAgentTask) error {
	if !chatmodel.ValidID(task.ID) || !chatmodel.ValidID(task.TurnID) || !federationSecret(task.CleanupRef) {
		return errors.New("Remote work mandate execution did not return an exact cleanup receipt")
	}
	_, err := a.store.db.ExecContext(ctx, `INSERT INTO agent_work_mandate_delegation_cleanup VALUES(?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, source.authority.UserID, source.authority.OriginChat, source.turn, peer.ID, task.ID, task.TurnID, peer.generation, task.CleanupRef)
	return err
}

func (a *App) workMandateOwnedCleanup(ctx context.Context, ref agentTaskPeerRef, owner agentDelegationOwnedTask, operation string) (json.RawMessage, error) {
	if operation != "task" && operation != "cancel" {
		return nil, os.ErrPermission
	}
	var stop bool
	if err := a.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_delegation_executions WHERE user_id=? AND origin_chat=? AND origin_turn=? AND peer_id=? AND task_id=? AND turn_id=? AND stop_state='requested')`, owner.grant.identity.User.ID, owner.grant.chat, owner.grant.turn, ref.Server, ref.TaskID, owner.turn).Scan(&stop); err != nil {
		return nil, err
	}
	if !stop {
		return nil, os.ErrPermission
	}
	if ref.Server == localAgentServer {
		a.turnMu.Lock()
		defer a.turnMu.Unlock()
		var task remoteAgentTask
		var body string
		if err := a.store.db.QueryRowContext(ctx, `SELECT t.body FROM federation_agent_tasks t JOIN local_delegation_chats d ON d.chat_id=t.chat_id
 JOIN agent_work_mandate_delegation_cleanup x ON x.user_id=d.user_id AND x.origin_chat=d.origin_chat AND x.peer_id=t.peer_id AND x.task_id=t.id
 WHERE x.user_id=? AND x.origin_chat=? AND x.origin_turn=? AND x.task_id=? AND x.turn_id=? AND t.subject=? AND t.origin_chat=?`, owner.grant.identity.User.ID, owner.grant.chat, owner.grant.turn, ref.TaskID, owner.turn, owner.grant.identity.User.ID, owner.grant.chat).Scan(&body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &task); err != nil {
			return nil, err
		}
		if task.ID != ref.TaskID || task.TurnID != owner.turn {
			return nil, errDelegationExecutionChanged
		}
		if control := a.activeTurns[task.Conversation]; control != nil {
			if control.id != owner.turn {
				return nil, errDelegationExecutionChanged
			}
			if operation == "cancel" {
				if err := a.store.recordWorkMandateTurnCause(task.Conversation, task.TurnID, "parent_cleanup"); err != nil {
					return nil, err
				}
				control.cancel()
			}
		}
		task.ExecutionQuiescent = a.workMandateExecutionQuiescentLocked(task)
		a.setWorkMandateTaskStopCause(&task)
		return json.Marshal(task)
	}
	var generation, cleanup string
	if err := a.store.db.QueryRowContext(ctx, `SELECT peer_generation,cleanup_ref FROM agent_work_mandate_delegation_cleanup WHERE user_id=? AND origin_chat=? AND origin_turn=? AND peer_id=? AND task_id=? AND turn_id=?`, owner.grant.identity.User.ID, owner.grant.chat, owner.grant.turn, ref.Server, ref.TaskID, owner.turn).Scan(&generation, &cleanup); err != nil {
		return nil, err
	}
	peer, err := federationPeer(a.store.db, ref.Server)
	if err != nil || peer.generation != generation || !peer.allows(owner.grant.identity.User.ID) {
		return nil, errFederationDenied
	}
	request := federationAgentPayload{Operation: federationWorkMandateCleanup, OriginChat: owner.grant.chat, TaskID: ref.TaskID, ExpectedTurnID: owner.turn, Text: operation}
	authorize := func() error {
		current, err := federationPeer(a.store.db, peer.ID)
		if err != nil || current.generation != generation || !current.allows(owner.grant.identity.User.ID) {
			return errFederationDenied
		}
		return nil
	}
	answer, err := a.federationSendTracked(ctx, peer, federationMessage{Action: federationAgentAction, Value: cleanup, Agent: &request}, authorize, nil)
	if err != nil {
		return nil, err
	}
	if answer.Agent == nil {
		return nil, errFederationDenied
	}
	if answer.Agent.Error != "" {
		return nil, errors.New(answer.Agent.Error)
	}
	return answer.Agent.Result, nil
}
