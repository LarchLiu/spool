package workspace

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func migrateTurnActorSchema(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 每张表仅查询一次 table_info，避免重复扫描同一表的列定义。
	tableColumns := map[string]map[string]bool{}
	for _, column := range []struct{ table, name, definition string }{
		{"turn_actors", "actor_kind", "TEXT NOT NULL DEFAULT 'user'"},
		{"turn_actors", "source_path", "TEXT NOT NULL DEFAULT ''"},
		{"turn_actors", "source_anchor", "TEXT NOT NULL DEFAULT ''"},
		{"turn_actors", "dsh_wiki_digest", "TEXT NOT NULL DEFAULT ''"},
		{"turn_input_actors", "dsh_wiki_digest", "TEXT NOT NULL DEFAULT ''"},
		{"turn_actions", "summary", "TEXT NOT NULL DEFAULT ''"},
		{"turn_actions", "source", "TEXT NOT NULL DEFAULT ''"},
		{"turn_actions", "agent", "TEXT NOT NULL DEFAULT ''"},
		{"kanban_steer_contexts", "inherited", "INTEGER NOT NULL DEFAULT 0"},
		{"kanban_steer_contexts", "alias_input_id", "TEXT NOT NULL DEFAULT ''"},
		{"kanban_steer_contexts", "alias_turn_id", "TEXT NOT NULL DEFAULT ''"},
	} {
		cols, loaded := tableColumns[column.table]
		if !loaded {
			rows, err := tx.Query(`PRAGMA table_info(` + column.table + `)`)
			if err != nil {
				return err
			}
			cols = map[string]bool{}
			for rows.Next() {
				var index, notNull, primaryKey int
				var name, kind string
				var defaultValue any
				if err = rows.Scan(&index, &name, &kind, &notNull, &defaultValue, &primaryKey); err != nil {
					break
				}
				cols[name] = true
			}
			if err == nil {
				err = rows.Err()
			}
			rows.Close()
			if err != nil {
				return err
			}
			tableColumns[column.table] = cols
		}
		// Existing identities and decisions retain their bindings. Old actions
		// have no request summary; do not invent one during migration.
		if !cols[column.name] {
			if _, err = tx.Exec(`ALTER TABLE ` + column.table + ` ADD COLUMN ` + column.name + ` ` + column.definition); err != nil {
				return err
			}
			cols[column.name] = true
		}
	}
	if _, err := tx.Exec(nativePromptSchema); err != nil {
		return err
	}
	return tx.Commit()
}

// Actor metadata is kept separately from provider-owned transcript bodies.
// The offset bridges a crash before the provider announces its native turn ID.
func (s *Store) attributeTurns(chat *chatmodel.Session) error {
	return s.attributeTurnsContext(context.Background(), chat)
}

func (s *Store) attributeTurnsContext(ctx context.Context, chat *chatmodel.Session) error {
	rows, err := s.db.Query(`SELECT a.turn_id,CASE WHEN a.actor_kind='bot' THEN 'spool-bot' ELSE COALESCE(a.user_id,'') END,a.native_session_id,a.native_turn_id,a.source_offset,a.source_path,a.source_anchor,CASE WHEN a.actor_kind='work_recovery' THEN a.actor_kind ELSE '' END,COALESCE(x.mandate_id,''),COALESCE(x.mandate_version,0),COALESCE(x.attempt_id,'') FROM turn_actors a LEFT JOIN agent_work_mandate_turn_sources x ON x.origin_chat=a.session_id AND x.turn_id=a.turn_id WHERE a.session_id=? ORDER BY a.started_at,a.turn_id`, chat.ID)
	if err != nil {
		return err
	}
	type actor struct {
		id, user, session, native, path, anchor string
		kind, mandate, attempt                  string
		version                                 int
		offset                                  int64
	}
	var actors []actor
	for rows.Next() {
		var v actor
		if err = rows.Scan(&v.id, &v.user, &v.session, &v.native, &v.offset, &v.path, &v.anchor, &v.kind, &v.mandate, &v.version, &v.attempt); err != nil {
			break
		}
		actors = append(actors, v)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return err
	}
	byID, byNative := map[string]actor{}, map[string]actor{}
	for _, v := range actors {
		byID[v.id] = v
		if v.native != "" && (v.session == "" || v.session == chat.NativeSessionID) {
			byNative[v.native] = v
		}
	}
	// Prefer an exact provider identity. Never apply an unresolved offset to
	// every later turn, or a failed request to a different provider session.
	resolved := map[string]string{}
	var source *agent.SessionTranscript
	defer func() {
		if source != nil {
			_ = source.Close()
		}
	}()
	for _, v := range actors {
		if v.native != "" || v.offset < 0 || (v.session != "" && v.session != chat.NativeSessionID) {
			continue
		}
		if v.path != "" || chat.History != nil && chat.History.Native {
			if source == nil {
				if chat.LocalSession {
					source, _ = s.openNativeTranscript(ctx, *chat, true)
				} else {
					source, _ = agent.OpenSessionTranscript(chat.Backend, chat.NativeSessionPath)
				}
			}
			if source == nil || source.Path() != chat.NativeSessionPath || !matchesTranscriptOffset(ctx, chat.Backend, source, v.path, v.offset, v.anchor, chat.NativeSessionID) {
				continue
			}
		}
		identity := ""
		if chat.History != nil && chat.History.Native {
			// The saved offset is already a seek anchor. Read to the first turn
			// boundary after it, even when that turn is outside the native page.
			// A rollout that cannot be read right now leaves this one request
			// unattributed; it does not hide the history that was read.
			identity, _ = source.CodexTurnAfter(ctx, v.offset)
			resolved[v.id] = identity
		} else {
			for _, turn := range chat.Turns {
				if turn.NativeTurnID != "" && turn.SourceOffset >= v.offset {
					identity = turn.NativeTurnID
					break
				}
			}
			if chat.Backend == chatmodel.BackendCodex {
				resolved[v.id] = identity
			}
		}
		if identity != "" {
			if bound, ok := byNative[identity]; !ok || bound.native == "" {
				byNative[identity] = v
			}
		}
	}
	// A turn's identity does not change once its rollout names it, so the
	// request that owns it is bound for good instead of being searched for on
	// every read. A running request is bound by its own turn event, and one
	// that a later unbound request could still claim is left to the next read.
	running, active := s.runtimeTurn(chat.ID)
	for id, identity := range resolved {
		if identity == "" || byNative[identity].id != id || active && running.ID == id && running.Status == chatmodel.StatusRunning {
			continue
		}
		_, _ = s.db.Exec(`UPDATE turn_actors SET native_turn_id=?1 WHERE session_id=?2 AND turn_id=?3 AND native_turn_id='' AND NOT EXISTS (
			SELECT 1 FROM turn_actors o WHERE o.session_id=?2 AND o.turn_id<>?3 AND (o.native_turn_id=?1 OR o.native_turn_id='' AND o.source_offset>=0 AND o.started_at>=turn_actors.started_at))`, identity, chat.ID, id)
	}
	actions, err := s.db.Query(`SELECT turn_id,id,user_id,kind,approval_id,summary,source,agent,created_at FROM turn_actions WHERE session_id=? ORDER BY created_at,id`, chat.ID)
	if err != nil {
		return err
	}
	defer actions.Close()
	byTurn := map[string][]chatmodel.TurnAction{}
	for actions.Next() {
		var id string
		var v chatmodel.TurnAction
		if err := actions.Scan(&id, &v.ID, &v.UserID, &v.Kind, &v.ApprovalID, &v.Summary, &v.Source, &v.Agent, &v.CreatedAt); err != nil {
			return err
		}
		byTurn[id] = append(byTurn[id], v)
	}
	if err := actions.Err(); err != nil {
		return err
	}
	for i := range chat.Turns {
		turn := &chat.Turns[i]
		v, ok := byID[turn.ID]
		if !ok {
			v, ok = byNative[turn.NativeTurnID]
		}
		if !ok {
			for _, id := range turn.NativeTurnIDs {
				if v, ok = byNative[id]; ok {
					break
				}
			}
		}
		turn.UserID = chat.UserID
		if ok {
			turn.UserID = v.user
			turn.ActorKind, turn.MandateID, turn.MandateVersion, turn.MandateAttemptID = v.kind, v.mandate, v.version, v.attempt
			turn.Actions = append([]chatmodel.TurnAction(nil), byTurn[v.id]...)
		}
	}
	if err := s.stripKanbanSteeringContext(chat); err != nil {
		return err
	}
	if err := s.attributeInputs(chat); err != nil {
		return err
	}
	return s.attachVoiceMessages(chat)
}

func insertTurnAction(tx *sql.Tx, chat, turn, user, kind, approval, summary string) (chatmodel.TurnAction, error) {
	return insertTurnActionSource(tx, chat, turn, user, kind, approval, summary, "", "")
}

func insertTurnActionSource(tx *sql.Tx, chat, turn, user, kind, approval, summary, source string, backend chatmodel.Backend) (chatmodel.TurnAction, error) {
	v := chatmodel.TurnAction{ID: chatmodel.NewID(), UserID: user, Kind: kind, ApprovalID: approval, Summary: summary, Source: source, Agent: backend, CreatedAt: time.Now().UnixMilli()}
	_, err := tx.Exec(`INSERT INTO turn_actions(session_id,turn_id,id,kind,user_id,approval_id,summary,source,agent,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, chat, turn, v.ID, kind, user, approval, summary, source, backend, v.CreatedAt)
	return v, err
}

func (s *Store) recordTurnAction(chat, turn, user, kind, approval, summary string) (chatmodel.TurnAction, error) {
	return s.recordTurnActionSource(chat, turn, user, kind, approval, summary, "", "")
}

func (s *Store) recordTurnActionSource(chat, turn, user, kind, approval, summary, source string, backend chatmodel.Backend) (chatmodel.TurnAction, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return chatmodel.TurnAction{}, err
	}
	defer tx.Rollback()
	v, err := insertTurnActionSource(tx, chat, turn, user, kind, approval, summary, source, backend)
	if err != nil {
		return v, err
	}
	if _, err = tx.Exec(`UPDATE sessions SET updated_at=MAX(updated_at+1,?) WHERE id=?`, v.CreatedAt, chat); err != nil {
		return v, err
	}
	return v, s.notify(tx.Commit(), changeNavigation)
}

// touchSession advances a chat's revision for state kept outside the store.
func (s *Store) touchSession(chat string) error {
	_, err := s.db.Exec(`UPDATE sessions SET updated_at=MAX(updated_at+1,?) WHERE id=?`, time.Now().UnixMilli(), chat)
	return s.notify(err, changeNavigation)
}

// Batch only the already-authorized chat IDs; listing chats must not decode
// native histories or expose users from unrelated projects. Include the owner
// for legacy turns, plus everyone who actually sent, stopped or approved a turn.
func populateParticipants(db chatMetadataReader, chats []chatmodel.Session) error {
	for start := 0; start < len(chats); start += 200 {
		batch := chats[start:min(start+200, len(chats))]
		args, positions := make([]any, 0, len(batch)), map[string]int{}
		for i := range batch {
			args = append(args, batch[i].ID)
			positions[batch[i].ID] = i
			batch[i].Participants = nil
		}
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		rows, err := db.Query(`WITH selected AS (SELECT id,user_id FROM sessions WHERE id IN (`+placeholders+`)), operators AS (
			SELECT id AS session_id,user_id FROM selected s WHERE COALESCE((SELECT source_offset FROM turn_actors WHERE session_id=s.id ORDER BY started_at,turn_id LIMIT 1),-1)<>0
			UNION SELECT a.session_id,a.user_id FROM turn_actors a JOIN selected s ON s.id=a.session_id
			UNION SELECT a.session_id,a.user_id FROM turn_input_actors a JOIN selected s ON s.id=a.session_id
			UNION SELECT a.session_id,a.user_id FROM turn_actions a JOIN selected s ON s.id=a.session_id
		), people AS (
			SELECT o.session_id,u.id,0 AS bot FROM operators o JOIN users u ON u.id=o.user_id
			UNION ALL SELECT DISTINCT a.session_id,'spool-bot',1 FROM turn_actors a JOIN selected s ON s.id=a.session_id WHERE a.actor_kind='bot'
		) SELECT session_id,id FROM people ORDER BY session_id,bot DESC,id`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			var v chatmodel.ChatParticipant
			if err = rows.Scan(&id, &v.ID); err != nil {
				break
			}
			i := positions[id]
			batch[i].Participants = append(batch[i].Participants, v)
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
