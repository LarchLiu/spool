package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	chatmodel "spool/internal/model"
)

const agentCollaborationMaxTasks = 32

var errAgentCollaborationNotReady = errors.New("This task is not registered for sibling messaging yet; retry after the delegation is confirmed")

type agentTaskPeerRef struct {
	Server string `json:"server"`
	TaskID string `json:"task_id"`
}

func (p agentTaskPeerRef) valid() bool {
	return (p.Server == localAgentServer || chatmodel.ValidID(p.Server)) && chatmodel.ValidID(p.TaskID)
}

func validAgentCollaborationLabel(label string) bool {
	if len(label) > 64 {
		return false
	}
	for _, c := range label {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func agentCollaborationDetail(label string) string {
	if label == "" {
		return "Default group in this parent turn"
	}
	return fmt.Sprintf("Group %q in this parent turn", label)
}

func operationForAgentAuthorization(operation string) string {
	if operation == federationAgentCollaborativeDelegate || operation == federationAgentRecoverDelegate || isDynamicFederationDelegation(operation) {
		return "delegate"
	}
	return operation
}

// 主聊天宿主在委派发出前固定组范围，收到回执后才绑定目标服务器分配的任务 ID。
// 请求 ID 重试可以找回原任务，但不能修改这些已批准的字段。
type agentCollaborationAdmission struct {
	server, generation, parent, turn, user, login, request, label, project string
	backend                                                                chatmodel.Backend
}

func newAgentCollaborationAdmission(identity authIdentity, server, generation, parent, turn, request, label, project string, backend chatmodel.Backend) agentCollaborationAdmission {
	return agentCollaborationAdmission{server: server, generation: generation, parent: parent, turn: turn, user: identity.User.ID, login: identity.TokenHash, request: request, label: label, project: project, backend: backend}
}

func (ad *agentCollaborationAdmission) reserve(ctx context.Context, tx *sql.Tx) error {
	_, err := ad.reserveAdmission(ctx, tx, "")
	return err
}

type agentCollaborationReservation struct {
	ad                agentCollaborationAdmission
	created, detached bool
	taskID            string
}

func (ad *agentCollaborationAdmission) reserveAdmission(ctx context.Context, tx *sql.Tx, fingerprint string) (agentCollaborationReservation, error) {
	var reservation agentCollaborationReservation
	if !chatmodel.ValidID(ad.request) || !chatmodel.ValidID(ad.turn) || !chatmodel.ValidID(ad.project) || !ad.backend.Valid() || !validAgentCollaborationLabel(ad.label) {
		return reservation, errAgentTaskMessageAccess
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO federation_agent_collaborators
		(server_id,request_id,origin_chat,origin_turn,user_id,login_hash,label,peer_generation,backend,project_id,fingerprint)
		VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(server_id,user_id,request_id) DO NOTHING`,
		ad.server, ad.request, ad.parent, ad.turn, ad.user, ad.login, ad.label, ad.generation, ad.backend, ad.project, fingerprint)
	if err != nil {
		return reservation, err
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return reservation, err
	}
	prior := agentCollaborationAdmission{server: ad.server, user: ad.user, request: ad.request}
	var priorFingerprint string
	if err := tx.QueryRowContext(ctx, `SELECT origin_chat,origin_turn,login_hash,label,peer_generation,backend,project_id,fingerprint,detached,COALESCE(task_id,'')
		FROM federation_agent_collaborators WHERE server_id=? AND user_id=? AND request_id=?`,
		ad.server, ad.user, ad.request).Scan(&prior.parent, &prior.turn, &prior.login, &prior.label, &prior.generation, &prior.backend, &prior.project, &priorFingerprint, &reservation.detached, &reservation.taskID); err != nil {
		return reservation, err
	}
	reservation.ad, reservation.created = prior, inserted == 1
	if ad.parent != prior.parent || ad.label != prior.label || ad.backend != prior.backend || ad.project != prior.project || fingerprint != priorFingerprint ||
		ad.server == localAgentServer && (ad.login != prior.login || ad.generation != prior.generation) {
		return reservation, errors.New("Request ID already belongs to a different delegation or collaboration authorization")
	}
	reservation.detached = reservation.detached || ad.login != prior.login || ad.generation != prior.generation
	ad.turn = prior.turn
	if !reservation.created {
		return reservation, nil
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM federation_agent_collaborators
		WHERE user_id=? AND origin_chat=? AND origin_turn=? AND label=? AND detached=0`, ad.user, ad.parent, ad.turn, ad.label).Scan(&count); err != nil {
		return reservation, err
	}
	if count > agentCollaborationMaxTasks {
		return reservation, errors.New("This collaboration group has reached its delegation limit")
	}
	return reservation, nil
}

func (ad agentCollaborationAdmission) bind(ctx context.Context, tx *sql.Tx, task string) error {
	result, err := tx.ExecContext(ctx, `UPDATE federation_agent_collaborators SET task_id=?
		WHERE server_id=? AND user_id=? AND request_id=? AND origin_turn=? AND detached=0 AND (task_id IS NULL OR task_id=?)`, task, ad.server, ad.user, ad.request, ad.turn, task)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errAgentTaskMessageAccess
	}
	return nil
}

func (a *App) reserveRemoteAgentCollaboration(ctx context.Context, ad agentCollaborationAdmission, fingerprint string) (agentCollaborationReservation, error) {
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return agentCollaborationReservation{}, err
	}
	defer tx.Rollback()
	if err := a.checkAgentCollaborationSource(ctx, tx, ad.parent, ad.user, ad.login); err != nil {
		return agentCollaborationReservation{}, err
	}
	reservation, err := ad.reserveAdmission(ctx, tx, fingerprint)
	if err != nil {
		return agentCollaborationReservation{}, err
	}
	return reservation, tx.Commit()
}

type collaborationExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (ad agentCollaborationAdmission) release(ctx context.Context, q collaborationExecer) error {
	_, err := q.ExecContext(ctx, `DELETE FROM federation_agent_collaborators
		WHERE server_id=? AND user_id=? AND request_id=? AND task_id IS NULL`, ad.server, ad.user, ad.request)
	return err
}

// Commit the verified receipt and any matching membership together, even if
// the caller canceled after the remote server accepted the delegation.
func (a *App) recordRemoteAgentDelegation(identity authIdentity, peer FederationPeer, request federationAgentPayload, task remoteAgentTask, reservation agentCollaborationReservation, titles ...string) error {
	ad := reservation.ad
	if ad.request == "" {
		return a.saveRemoteAgentCall(identity.User.ID, peer.ID, request.OriginChat, request.RequestID, request.Message, task, titles...)
	}
	if reservation.taskID != "" && (task.ID != reservation.taskID || task.CollaborationTurn != ad.turn) {
		return errors.New("Remote receipt does not match the recorded collaboration task")
	}
	if task.CollaborationTurn != "" && task.CollaborationTurn != ad.turn {
		return errors.New("Invalid collaboration turn in the remote task receipt")
	}
	ctx := context.Background()
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	switch {
	case task.CollaborationTurn == "" || task.Status == "failed" && task.TurnID == "":
		if err := ad.release(ctx, tx); err != nil {
			return err
		}
	case reservation.detached:
		// Keep an idempotency fence but never bind an old admission from a
		// different parent turn, login, or peer generation. It occupies no slot.
		if _, err := tx.ExecContext(ctx, `UPDATE federation_agent_collaborators SET detached=1
			WHERE server_id=? AND user_id=? AND request_id=? AND task_id IS NULL`, ad.server, ad.user, ad.request); err != nil {
			return err
		}
	default:
		if err := ad.bind(ctx, tx, task.ID); err != nil {
			return err
		}
	}
	if err := saveRemoteAgentCall(tx, identity.User.ID, peer.ID, request.OriginChat, request.RequestID, request.Message, task, titles...); err != nil {
		return err
	}
	if !reservation.detached && task.TurnID != "" && task.CollaborationTurn == ad.turn {
		grant := agentMCPGrant{identity: identity, chat: ad.parent, turn: ad.turn}
		if _, err := bindDelegationExecution(ctx, tx, agentTaskPeerRef{Server: peer.ID, TaskID: task.ID}, grant, task); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type agentCollaborationMember struct {
	agentTaskPeerRef
	Backend                                               chatmodel.Backend `json:"backend"`
	Project                                               string            `json:"project"`
	request, parent, turn, user, login, label, generation string
}

const agentCollaborationMemberColumns = `server_id,task_id,backend,project_id,request_id,origin_chat,origin_turn,user_id,login_hash,label,peer_generation`

func (m *agentCollaborationMember) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&m.Server, &m.TaskID, &m.Backend, &m.Project, &m.request, &m.parent, &m.turn, &m.user, &m.login, &m.label, &m.generation)
}

func (a *App) checkAgentCollaborationSource(ctx context.Context, tx *sql.Tx, parent, user, login string) error {
	return a.store.checkAgentTaskMessageChildSource(ctx, tx, agentTaskMessageScope{peer: localAgentServer, parent: parent, user: user, sourceTokenHash: login})
}

func checkAgentCollaborationPeer(ctx context.Context, tx *sql.Tx, m agentCollaborationMember, sourceRef string) error {
	peer, err := federationPeer(tx, m.Server)
	if err != nil || peer.generation != m.generation || !peer.allows(m.user) {
		return errAgentTaskMessageAccess
	}
	var allowed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM federation_sources
		WHERE peer_id=? AND session_hash=? AND subject=? AND revoked=0 AND expires_at>?
		AND (?='' OR ref=?))`, m.Server, m.login, m.user, time.Now().UnixMilli(), sourceRef, sourceRef).Scan(&allowed); err != nil {
		return err
	}
	if !allowed {
		return errAgentTaskMessageAccess
	}
	return nil
}

func (a *App) checkAgentCollaborationRecipient(ctx context.Context, tx *sql.Tx, m agentCollaborationMember) error {
	if m.Server == localAgentServer {
		_, err := a.store.checkAgentTaskMessageTarget(ctx, tx, agentTaskMessageScope{task: m.TaskID, peer: m.Server, subject: m.user, parent: m.parent, user: m.user}, "", "", true)
		return err
	}
	if err := checkAgentCollaborationPeer(ctx, tx, m, ""); err != nil {
		return err
	}
	return checkRemoteCollaboratorRunning(ctx, tx, m)
}

func checkRemoteCollaboratorRunning(ctx context.Context, tx *sql.Tx, m agentCollaborationMember) error {
	// 远端只用已确认的任务状态，不为一条留言发起新的远端回合。
	// 远端收件人的实际子回合会在每次收信前由其宿主复核。
	var active bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM federation_agent_calls
		WHERE user_id=? AND peer_id=? AND request_id=? AND origin_chat=? AND json_extract(body,'$.task.task_id')=?
		AND json_extract(body,'$.task.status') IN ('running','awaiting_approval'))`, m.user, m.Server, m.request, m.parent, m.TaskID).Scan(&active); err != nil {
		return err
	}
	if !active {
		return errAgentTaskMessageAccess
	}
	return nil
}

func (a *App) childAgentCollaboration(ctx context.Context, grant agentMCPGrant, request federationAgentPayload) (any, error) {
	if _, err := a.agentMCP.currentGrant(grant); err != nil || grant.token == "" || grant.messageTask == nil || !chatmodel.ValidID(grant.messageTask.collaborationTurn) {
		return nil, errAgentTaskMessageAccess
	}
	scope := *grant.messageTask
	request.OriginChat, request.OriginTurn, request.TaskID = scope.parent, scope.collaborationTurn, scope.task
	if scope.peer != localAgentServer {
		// 不在 SQLite 事务中签名或等待网络。对端收到的是受信任的宿主请求，
		// 模型既不能改源头，也不能读取源会话引用。
		peer, err := federationPeer(a.store.db, scope.peer)
		if err != nil {
			return nil, errAgentTaskMessageAccess
		}
		answer, err := a.federationSendAuthorized(ctx, peer, federationMessage{Action: federationAgentAction, Value: scope.sourceRef, Agent: &request}, func() error {
			_, err := a.agentTaskMessageSession(grant)
			return err
		})
		if err != nil {
			return nil, err
		}
		if answer.Agent.Error != "" {
			return nil, errors.New(answer.Agent.Error)
		}
		if len(answer.Agent.Result) > agentTaskMessagePageMax || !json.Valid(answer.Agent.Result) {
			return nil, errors.New("Invalid collaboration response")
		}
		if _, err := a.agentTaskMessageSession(grant); err != nil {
			return nil, err
		}
		return answer.Agent.Result, nil
	}
	return a.agentCollaborationOperation(ctx, agentTaskPeerRef{localAgentServer, scope.task}, "", "", randomToken(), request, &grant)
}

func (a *App) remoteAgentCollaboration(ctx context.Context, peer FederationPeer, sourceRef, nonce string, request federationAgentPayload) (any, error) {
	if !federationSecret(sourceRef) || !federationSecret(nonce) {
		return nil, errAgentTaskMessageAccess
	}
	return a.agentCollaborationOperation(ctx, agentTaskPeerRef{peer.ID, request.TaskID}, sourceRef, peer.generation, nonce, request, nil)
}

func (a *App) agentCollaborationOperation(ctx context.Context, sender agentTaskPeerRef, sourceRef, generation, nonce string, request federationAgentPayload, grant *agentMCPGrant) (any, error) {
	if !sender.valid() || !chatmodel.ValidID(request.OriginChat) || !chatmodel.ValidID(request.OriginTurn) || request.Project != "" || request.Backend != "" || request.Model != "" || request.Effort != "" || request.Permission != "" || request.Context != "" || request.Conversation != "" || request.RequestID != "" || request.Wait != 0 || request.Approval != nil {
		return nil, errAgentTaskMessageAccess
	}
	send := request.Operation == "peer-send"
	in := agentTaskMessageInput{Message: request.Message, Before: request.Before, After: request.After, Limit: request.Limit}
	if err := in.validate(send); err != nil {
		return nil, err
	}
	if send && (request.Recipient == nil || !request.Recipient.valid() || *request.Recipient == sender) || !send && request.Recipient != nil || request.Operation == "peer-list" && (in.Before != "" || in.After != "" || in.Limit != 0) {
		return nil, errAgentTaskMessageAccess
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var member agentCollaborationMember
	err = member.scan(tx.QueryRowContext(ctx, `SELECT `+agentCollaborationMemberColumns+` FROM federation_agent_collaborators
		WHERE server_id=? AND task_id=? AND origin_chat=? AND origin_turn=?`, sender.Server, sender.TaskID, request.OriginChat, request.OriginTurn))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errAgentCollaborationNotReady
	}
	if err != nil {
		return nil, err
	}
	if grant != nil {
		if grant.identity.User.ID != member.user || grant.messageTask.sourceTokenHash != member.login {
			return nil, errAgentTaskMessageAccess
		}
		if err := a.checkChildAgentMessageScope(ctx, tx, *grant); err != nil {
			return nil, err
		}
	} else {
		if generation != member.generation {
			return nil, errAgentTaskMessageAccess
		}
		if err := checkAgentCollaborationPeer(ctx, tx, member, sourceRef); err != nil {
			return nil, err
		}
		if err := a.checkAgentCollaborationSource(ctx, tx, member.parent, member.user, member.login); err != nil {
			return nil, err
		}
		if err := checkRemoteCollaboratorRunning(ctx, tx, member); err != nil {
			return nil, err
		}
	}
	var result any
	switch request.Operation {
	case "peer-list":
		result, err = a.listAgentCollaborators(ctx, tx, member)
	case "peer-send":
		var to agentCollaborationMember
		err = to.scan(tx.QueryRowContext(ctx, `SELECT `+agentCollaborationMemberColumns+` FROM federation_agent_collaborators
			WHERE server_id=? AND task_id=? AND user_id=? AND origin_chat=? AND origin_turn=? AND label=? AND login_hash=?`,
			request.Recipient.Server, request.Recipient.TaskID, member.user, member.parent, member.turn, member.label, member.login))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errAgentTaskMessageAccess
		}
		if err == nil {
			err = a.checkAgentCollaborationRecipient(ctx, tx, to)
		}
		if err == nil {
			result, err = sendAgentPeerMessage(ctx, tx, sender, to.agentTaskPeerRef, nonce, in.Message)
		}
	case "peer-inbox":
		result, err = readAgentPeerMessages(ctx, tx, sender, in)
	default:
		return nil, errAgentTaskMessageAccess
	}
	if err != nil {
		return nil, err
	}
	return result, a.finishTaskMessageTransaction(ctx, tx, grant, send)
}

func (a *App) listAgentCollaborators(ctx context.Context, tx *sql.Tx, self agentCollaborationMember) (any, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+agentCollaborationMemberColumns+` FROM federation_agent_collaborators
		WHERE user_id=? AND origin_chat=? AND origin_turn=? AND label=? AND login_hash=? AND task_id IS NOT NULL
		AND NOT (server_id=? AND task_id=?) ORDER BY server_id,task_id`, self.user, self.parent, self.turn, self.label, self.login, self.Server, self.TaskID)
	if err != nil {
		return nil, err
	}
	candidates := []agentCollaborationMember{}
	for rows.Next() {
		var m agentCollaborationMember
		if err := m.scan(rows); err != nil {
			rows.Close()
			return nil, err
		}
		candidates = append(candidates, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	items := []agentCollaborationMember{}
	for _, m := range candidates {
		if a.checkAgentCollaborationRecipient(ctx, tx, m) == nil {
			items = append(items, m)
		}
	}
	return map[string]any{"items": items}, nil
}

func sendAgentPeerMessage(ctx context.Context, tx *sql.Tx, sender, to agentTaskPeerRef, nonce, message string) (agentTaskMessage, error) {
	var seq, outCount, outSize, inSize int
	var storedTo agentTaskPeerRef
	item := agentTaskMessage{Message: message, Sender: &sender}
	// 传输重放不能再次投递，即使消息已接近数量或大小上限。
	err := tx.QueryRowContext(ctx, `SELECT server_id,task_id,sequence,message,created_at FROM federation_agent_peer_messages
		WHERE sender_server=? AND sender_task=? AND nonce=?`, sender.Server, sender.TaskID, nonce).
		Scan(&storedTo.Server, &storedTo.TaskID, &seq, &item.Message, &item.CreatedAt)
	if err == nil {
		if storedTo != to || item.Message != message {
			return agentTaskMessage{}, errAgentTaskMessageAccess
		}
		item.Cursor = strconv.Itoa(seq)
		return item, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return agentTaskMessage{}, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(length(CAST(message AS BLOB))),0)
		FROM federation_agent_peer_messages WHERE sender_server=? AND sender_task=?`, sender.Server, sender.TaskID).Scan(&outCount, &outSize); err != nil {
		return agentTaskMessage{}, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sequence),0),COALESCE(SUM(length(CAST(message AS BLOB))),0)
		FROM federation_agent_peer_messages WHERE server_id=? AND task_id=?`, to.Server, to.TaskID).Scan(&seq, &inSize); err != nil {
		return agentTaskMessage{}, err
	}
	if max(seq, outCount) >= agentTaskMessageMaxCount || max(inSize, outSize)+len(message) > agentTaskMessageMaxTotal {
		return agentTaskMessage{}, errors.New("This task's peer message limit has been reached")
	}
	seq++
	item.Cursor, item.CreatedAt = strconv.Itoa(seq), time.Now().UnixMilli()
	_, err = tx.ExecContext(ctx, `INSERT INTO federation_agent_peer_messages
		(server_id,task_id,sequence,sender_server,sender_task,nonce,message,created_at) VALUES(?,?,?,?,?,?,?,?)`,
		to.Server, to.TaskID, seq, sender.Server, sender.TaskID, nonce, message, item.CreatedAt)
	return item, err
}

func readAgentPeerMessages(ctx context.Context, tx *sql.Tx, task agentTaskPeerRef, in agentTaskMessageInput) (agentTaskMessagePage, error) {
	limit := in.Limit
	if limit == 0 {
		limit = agentTaskMessagePageSize
	}
	const query = `SELECT sequence,message,created_at,sender_server,sender_task FROM federation_agent_peer_messages WHERE server_id=? AND task_id=?`
	cursor, _ := strconv.Atoi(in.After)
	statement := query + ` AND sequence>? ORDER BY sequence LIMIT ?`
	if in.Before != "" {
		cursor, _ = strconv.Atoi(in.Before)
		statement = query + ` AND sequence<? ORDER BY sequence DESC LIMIT ?`
	}
	rows, err := tx.QueryContext(ctx, statement, task.Server, task.TaskID, cursor, limit+1)
	if err != nil {
		return agentTaskMessagePage{}, err
	}
	return readAgentTaskMessagePage(rows, in, limit)
}
