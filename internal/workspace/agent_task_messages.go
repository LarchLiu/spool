package workspace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	chatmodel "spool/internal/model"
)

const (
	agentTaskMessageMaxBytes = 2048
	agentTaskMessageMaxCount = 32
	agentTaskMessageMaxTotal = 32 << 10 // per task and direction
	agentTaskMessagePageSize = 8
	agentTaskMessagePageMax  = 32 << 10 // encoded, including JSON escapes

	agentTaskToChild  = 1
	agentTaskToParent = 2
)

var errAgentTaskMessageAccess = errors.New("Agent task message access denied")

// Supplied by the delegation host, never reconstructed from a conversation or
// model arguments. A manual/queued turn has no such scope, even in the same chat.
type agentTaskMessageScope struct {
	task, peer, subject, parent, user string
	collaborationTurn                 string // a host-authorized parent turn, or empty for parent-only messaging
	structuredWork                    bool
	attentionBridge                   bool               // 仅由专用协议探测后的宿主准入设置。
	attentionTurn                     string             // Attention 原父回合，独立于 sibling collaboration。
	sourceTokenHash                   string             // local delegation's original login
	mandate                           *workMandateSource // private local parent authority, never a child credential
	remoteMandate                     *workMandateSource // negotiated source identity, not a destination user login
	sourceRef, peerGeneration         string             // remote delegation's redeemed login and trust configuration
	sourceCheckedAt, sourceExpiresAt  int64
}

func (scope *agentTaskMessageScope) allowsPeerMessages() bool {
	return scope != nil && chatmodel.ValidID(scope.collaborationTurn)
}

type agentTaskMessage struct {
	Cursor    string            `json:"cursor"`
	Message   string            `json:"message"`
	CreatedAt int64             `json:"created_at"`
	Sender    *agentTaskPeerRef `json:"sender,omitempty"`
}

type agentTaskMessagePage struct {
	Items   []agentTaskMessage `json:"items"`
	Before  string             `json:"before"`
	After   string             `json:"after"`
	HasMore bool               `json:"has_more"`
}

type agentTaskMessageInput struct {
	Message string `json:"message,omitempty"`
	Before  string `json:"before,omitempty"`
	After   string `json:"after,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

func (in agentTaskMessageInput) validate(send bool) error {
	if send {
		if strings.TrimSpace(in.Message) == "" || len(in.Message) > agentTaskMessageMaxBytes || !utf8.ValidString(in.Message) {
			return fmt.Errorf("Task message must be non-empty UTF-8 and at most %d bytes", agentTaskMessageMaxBytes)
		}
		if in.Before != "" || in.After != "" || in.Limit != 0 {
			return errors.New("Task send does not accept inbox pagination")
		}
		return nil
	}
	if in.Message != "" || in.Before != "" && in.After != "" || in.Limit < 0 || in.Limit > agentTaskMessagePageSize {
		return errors.New("Invalid task inbox arguments; use either before or after, with a limit of at most 8")
	}
	for _, cursor := range []string{in.Before, in.After} {
		if cursor == "" {
			continue
		}
		seq, err := strconv.Atoi(cursor)
		if err != nil || seq < 1 || seq > agentTaskMessageMaxCount || strconv.Itoa(seq) != cursor {
			return errors.New("Invalid task inbox cursor")
		}
	}
	return nil
}

// checkAgentTaskMessageTarget matches the durable task to the target account as
// well as the original caller's peer, subject and parent conversation. For a
// running operation, a stale receipt cannot authorize a new turn of that chat:
// the persisted task turn must also match the current process-local turn.
func (s *Store) checkAgentTaskMessageTarget(ctx context.Context, tx *sql.Tx, scope agentTaskMessageScope, chat, turn string, running bool) (string, error) {
	if !chatmodel.ValidID(scope.task) || !chatmodel.ValidID(scope.parent) || scope.peer == "" || scope.subject == "" || scope.user == "" {
		return "", errAgentTaskMessageAccess
	}
	var child, childTurn, state, nativeID string
	var status chatmodel.SessionStatus
	var backend chatmodel.Backend
	err := tx.QueryRowContext(ctx, `SELECT s.id,COALESCE(json_extract(t.body,'$.turn_id'),''),t.state,s.status,s.backend,s.native_session_id
		FROM federation_agent_tasks t JOIN sessions s ON s.id=t.chat_id JOIN projects p ON p.id=s.project_id
		JOIN users u ON u.id=s.user_id JOIN project_members m ON m.project_id=p.id AND m.user_id=u.id
		WHERE t.id=? AND t.peer_id=? AND t.subject=? AND t.origin_chat=? AND t.origin_turn<>'' AND u.id=? AND u.disabled=0 AND p.archived=0
		AND `+visibleSessionSQL+`
		AND NOT EXISTS(SELECT 1 FROM automation_chats WHERE session_id=s.id)
		AND (NOT ? OR `+controllableSessionSQL+`)
		AND ((t.peer_id=? AND t.subject=u.id AND EXISTS(SELECT 1 FROM local_delegation_chats d WHERE d.chat_id=s.id AND d.origin_chat=t.origin_chat AND d.user_id=u.id))
		 OR (t.peer_id<>? AND EXISTS(SELECT 1 FROM federation_users f WHERE f.peer_id=t.peer_id AND f.subject=t.subject AND f.user_id=u.id)))`,
		scope.task, scope.peer, scope.subject, scope.parent, scope.user, running, localAgentServer, localAgentServer).
		Scan(&child, &childTurn, &state, &status, &backend, &nativeID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (chat != "" && child != chat || s.nativeSessionArchived(backend, nativeID)) {
		return "", errAgentTaskMessageAccess
	}
	if err != nil {
		return "", err
	}
	if running {
		current, ok := s.runtimeTurn(child)
		if !ok || !chatmodel.ValidID(childTurn) || state != "running" || status != chatmodel.StatusRunning ||
			current.ID != childTurn || current.UserID != scope.user || current.Status != chatmodel.StatusRunning || turn != "" && turn != childTurn {
			return "", errors.New("The delegated task turn is no longer running")
		}
	}
	return child, nil
}

// The source login still authorizes the child's two tools after the parent's
// turn ends, but not after revocation. No credential or ticket is sent by a child.
func (s *Store) checkAgentTaskMessageChildSource(ctx context.Context, tx *sql.Tx, scope agentTaskMessageScope) error {
	var active bool
	if scope.peer == localAgentServer {
		if scope.mandate != nil {
			if scope.parent != scope.mandate.authority.OriginChat || scope.user != scope.mandate.authority.UserID {
				return errAgentTaskMessageAccess
			}
			return s.checkWorkMandateSourceTx(ctx, tx, scope.mandate.authority, scope.mandate.turn, false)
		}
		var backend chatmodel.Backend
		var nativeID string
		err := tx.QueryRowContext(ctx, `SELECT s.backend,s.native_session_id
			FROM auth_sessions auth JOIN users u ON u.id=auth.user_id JOIN sessions s ON s.id=?
			JOIN projects p ON p.id=s.project_id JOIN project_members m ON m.project_id=p.id AND m.user_id=u.id
			LEFT JOIN users owner ON owner.id=s.user_id
			WHERE auth.token_hash=? AND auth.expires_at>? AND u.id=? AND u.disabled=0 AND p.archived=0
			AND NOT EXISTS(SELECT 1 FROM federation_users WHERE user_id=u.id)
			AND NOT EXISTS(SELECT 1 FROM automation_chats WHERE session_id=s.id)
			AND (owner.disabled=0 OR EXISTS(SELECT 1 FROM local_sessions WHERE session_id=s.id))
			AND `+visibleSessionSQL+` AND `+controllableSessionSQL+`
			AND (s.user_id=u.id OR p.shared_chats=1 OR EXISTS(SELECT 1 FROM chat_collaborators WHERE session_id=s.id AND user_id=u.id))`,
			scope.parent, scope.sourceTokenHash, time.Now().UnixMilli(), scope.user).Scan(&backend, &nativeID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && s.nativeSessionArchived(backend, nativeID) {
			return errAgentTaskMessageAccess
		}
		return err
	}
	peer, err := federationPeer(tx, scope.peer)
	if err != nil || !peer.Accept || peer.generation != scope.peerGeneration || !federationSecret(scope.sourceRef) || scope.sourceExpiresAt <= time.Now().UnixMilli() {
		return errAgentTaskMessageAccess
	}
	err = tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM federation_revocations WHERE peer_id=? AND source_ref=?)
		AND NOT EXISTS(SELECT 1 FROM federation_user_access_revocations WHERE peer_id=? AND subject=? AND revoked_at>=?)`,
		scope.peer, scope.sourceRef, scope.peer, scope.subject, scope.sourceCheckedAt).Scan(&active)
	if err != nil {
		return err
	}
	if !active {
		return errAgentTaskMessageAccess
	}
	return nil
}

func sendAgentTaskMessage(ctx context.Context, tx *sql.Tx, task string, direction int, message string) (agentTaskMessage, error) {
	var seq, size int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sequence),0),COALESCE(SUM(length(CAST(message AS BLOB))),0)
		FROM federation_agent_task_messages WHERE task_id=? AND direction=?`, task, direction).Scan(&seq, &size); err != nil {
		return agentTaskMessage{}, err
	}
	if seq >= agentTaskMessageMaxCount || size+len(message) > agentTaskMessageMaxTotal {
		return agentTaskMessage{}, errors.New("This task's message limit has been reached")
	}
	seq++
	item := agentTaskMessage{Cursor: strconv.Itoa(seq), Message: message, CreatedAt: time.Now().UnixMilli()}
	_, err := tx.ExecContext(ctx, `INSERT INTO federation_agent_task_messages(task_id,direction,sequence,message,created_at) VALUES(?,?,?,?,?)`,
		task, direction, seq, item.Message, item.CreatedAt)
	return item, err
}

func readAgentTaskMessages(ctx context.Context, tx *sql.Tx, task string, direction int, in agentTaskMessageInput) (agentTaskMessagePage, error) {
	limit := in.Limit
	if limit == 0 {
		limit = agentTaskMessagePageSize
	}
	const query = `SELECT sequence,message,created_at,'','' FROM federation_agent_task_messages WHERE task_id=? AND direction=?`
	after, _ := strconv.Atoi(in.After) // already validated; absent means start at 0
	statement, cursor := query+` AND sequence>? ORDER BY sequence LIMIT ?`, after
	if in.Before != "" {
		cursor, _ = strconv.Atoi(in.Before)
		statement = query + ` AND sequence<? ORDER BY sequence DESC LIMIT ?`
	}
	rows, err := tx.QueryContext(ctx, statement, task, direction, cursor, limit+1)
	if err != nil {
		return agentTaskMessagePage{}, err
	}
	return readAgentTaskMessagePage(rows, in, limit)
}

// Both inboxes use the same bounds and cursor semantics. The parent channel's
// projection leaves the sender fields empty, preserving its existing shape.
func readAgentTaskMessagePage(rows *sql.Rows, in agentTaskMessageInput, limit int) (agentTaskMessagePage, error) {
	defer rows.Close()
	page := agentTaskMessagePage{Items: []agentTaskMessage{}, Before: in.Before, After: in.After}
	used := 128 // room for envelope fields and cursors
	for rows.Next() {
		var seq int
		var item agentTaskMessage
		var sender agentTaskPeerRef
		if err := rows.Scan(&seq, &item.Message, &item.CreatedAt, &sender.Server, &sender.TaskID); err != nil {
			return agentTaskMessagePage{}, err
		}
		if sender.Server != "" && sender.TaskID != "" {
			item.Sender = &sender
		}
		item.Cursor = strconv.Itoa(seq)
		encoded, err := marshalFederationCodeMode(item)
		if err != nil {
			return agentTaskMessagePage{}, err
		}
		used += len(encoded) + 1
		if len(page.Items) == limit || used > agentTaskMessagePageMax {
			page.HasMore = true
			break
		}
		page.Items = append(page.Items, item)
	}
	if err := rows.Err(); err != nil {
		return agentTaskMessagePage{}, err
	}
	if in.Before != "" {
		slices.Reverse(page.Items)
	}
	if len(page.Items) > 0 {
		page.Before = page.Items[0].Cursor
		page.After = page.Items[len(page.Items)-1].Cursor
	}
	return page, nil
}
