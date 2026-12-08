package workspace

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	chatmodel "spool/internal/model"
)

// Store only the hash and byte length of a host-added steering prefix. Provider
// history remains authoritative, while the chat displays the user's own input.
func recordKanbanSteeringContext(tx *sql.Tx, chat, input, prefix string) error {
	if prefix == "" {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO kanban_steer_contexts(session_id,input_id,prefix_hash,prefix_bytes) VALUES(?,?,?,?)`, chat, input, steeringPrefixHash(prefix), len(prefix))
	return err
}

// Native provider forks retain the identities of copied messages. Copy confirmed
// display receipts only, without inheriting actor identities or permissions.
func copyKanbanSteeringContexts(tx *sql.Tx, source, destination chatmodel.Session) error {
	_, err := tx.Exec(`INSERT INTO kanban_steer_contexts(session_id,input_id,prefix_hash,prefix_bytes,inherited,alias_input_id,alias_turn_id)
		SELECT ?,k.input_id,k.prefix_hash,k.prefix_bytes,1,
			CASE WHEN k.inherited THEN k.alias_input_id WHEN NOT EXISTS (
				SELECT 1 FROM turn_input_actors other WHERE other.session_id=i.session_id AND other.turn_id=i.turn_id
				AND other.consumed=1 AND other.input_id<>i.input_id AND other.native_input_id=i.native_input_id
			) THEN i.native_input_id ELSE '' END,
			CASE WHEN k.inherited THEN k.alias_turn_id ELSE t.native_turn_id END
		FROM kanban_steer_contexts k LEFT JOIN turn_input_actors i USING(session_id,input_id)
		LEFT JOIN turn_actors t ON t.session_id=i.session_id AND t.turn_id=i.turn_id
		WHERE k.session_id=? AND (k.inherited OR (i.consumed=1 AND (t.native_session_id='' OR t.native_session_id=?)))`, destination.ID, source.ID, source.NativeSessionID)
	return err
}

func steeringPrefixHash(text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
}

type kanbanSteeringContext struct {
	id, hash, alias, turn, nativeTurn string
	size                              int
}

func (s *Store) stripKanbanSteeringContext(chat *chatmodel.Session) error {
	rows, err := s.db.Query(`SELECT k.input_id,k.prefix_hash,k.prefix_bytes,
		CASE WHEN k.inherited THEN k.alias_input_id WHEN NOT EXISTS (
			SELECT 1 FROM turn_input_actors other WHERE other.session_id=i.session_id AND other.turn_id=i.turn_id
			AND other.consumed=1 AND other.input_id<>i.input_id AND other.native_input_id=i.native_input_id
		) THEN COALESCE(i.native_input_id,'') ELSE '' END,
		COALESCE(i.turn_id,''),CASE WHEN k.inherited THEN k.alias_turn_id ELSE COALESCE(t.native_turn_id,'') END
		FROM kanban_steer_contexts k LEFT JOIN turn_input_actors i USING(session_id,input_id)
		LEFT JOIN turn_actors t ON t.session_id=i.session_id AND t.turn_id=i.turn_id
		WHERE k.session_id=? AND (k.inherited OR (i.consumed=1 AND (t.native_session_id='' OR t.native_session_id=?)))`, chat.ID, chat.NativeSessionID)
	if err != nil {
		return err
	}
	defer rows.Close()
	byID := map[string]*kanbanSteeringContext{}
	byAlias := map[string][]*kanbanSteeringContext{}
	for rows.Next() {
		c := new(kanbanSteeringContext)
		if err := rows.Scan(&c.id, &c.hash, &c.size, &c.alias, &c.turn, &c.nativeTurn); err != nil {
			return err
		}
		byID[c.id] = c
		if c.alias != "" && c.alias != c.id {
			byAlias[c.alias] = append(byAlias[c.alias], c)
		}
	}
	if err := rows.Err(); err != nil || len(byID) == 0 {
		return err
	}

	// Content alone is never evidence of steering. Look for a single native
	// text fragment with the UUID we sent, or the provider's acknowledged item
	// ID in its owning turn. Do not guess if a provider grouped several texts
	// under one identity or if more than one receipt claims the same alias.
	type match struct{ turn, part, count int }
	exact, aliases := map[*kanbanSteeringContext]match{}, map[*kanbanSteeringContext]match{}
	for i := range chat.Turns {
		turn := &chat.Turns[i]
		for j, part := range turn.Parts {
			if part.Role != "user" || part.Kind != "text" || part.NativeInputID == "" {
				continue
			}
			if c := byID[part.NativeInputID]; c != nil {
				exact[c] = match{i, j, exact[c].count + 1}
				continue
			}
			var owner *kanbanSteeringContext
			for _, c := range byAlias[part.NativeInputID] {
				if !(c.turn != "" && c.turn == turn.ID || c.nativeTurn != "" && (c.nativeTurn == turn.NativeTurnID || slices.Contains(turn.NativeTurnIDs, c.nativeTurn))) {
					continue
				}
				if owner != nil {
					owner = nil
					break
				}
				owner = c
			}
			if owner != nil {
				aliases[owner] = match{i, j, aliases[owner].count + 1}
			}
		}
	}
	if len(exact)+len(aliases) == 0 {
		return nil
	}
	changed := map[int]bool{}
	for _, c := range byID {
		m, ok := exact[c]
		if !ok {
			m = aliases[c]
		}
		if m.count != 1 {
			continue
		}
		turn := &chat.Turns[m.turn]
		part := turn.Parts[m.part]
		index := turn.PartStart + m.part
		if index < 0 || index >= turn.PartEnd || index >= len(chat.Transcript.Parts) {
			continue
		}
		flat := chat.Transcript.Parts[index]
		if flat.Role != part.Role || flat.Kind != part.Kind || flat.NativeInputID != part.NativeInputID || flat.Text != part.Text {
			continue
		}
		if c.size <= 0 || len(part.Text) < c.size || steeringPrefixHash(part.Text[:c.size]) != c.hash {
			continue
		}
		if len(changed) == 0 {
			chat.Transcript.Parts = slices.Clone(chat.Transcript.Parts)
		}
		if !changed[m.turn] {
			turn.Parts = slices.Clone(turn.Parts)
			changed[m.turn] = true
		}
		part.Text = part.Text[c.size:]
		// This response-local copy no longer carries the raw native body.
		// A caller may attribute it again, including when the user's own text
		// starts with another exact copy of the injected prefix.
		part.NativeInputID = ""
		turn.Parts[m.part] = part
		chat.Transcript.Parts[index].Text = part.Text
		chat.Transcript.Parts[index].NativeInputID = ""
	}
	for i := range changed {
		var prompt strings.Builder
		for _, part := range chat.Turns[i].Parts {
			if part.Role == "user" && part.Kind == "text" {
				prompt.WriteString(part.Text)
			}
		}
		chat.Turns[i].Prompt = prompt.String()
	}
	return nil
}
