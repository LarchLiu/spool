package workspace

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

// Only identity metadata is stored here; transcript bodies remain provider
// owned. Native message IDs survive paging and restarts. Older Codex rollouts
// can omit them, so a consumed message also has a digest and occurrence scoped
// to its original native turn, never a global search by message text.
func inputDigest(parts []chatmodel.Part) string {
	var text, files []string
	for _, part := range parts {
		if part.Kind == "text" {
			text = append(text, part.Text)
		} else if part.Name != "" {
			files = append(files, part.Name)
		}
	}
	slices.Sort(files)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(strings.Join(text, "\n"))+"\x00"+strings.Join(files, "\x00"))))
}

func inputRanges(parts []chatmodel.Part) [][2]int {
	var ranges [][2]int
	for i := 0; i < len(parts); {
		if parts[i].Role != "user" {
			i++
			continue
		}
		start := i
		i++
		for i < len(parts) && parts[i].Role == "user" {
			before, next := parts[i-1], parts[i]
			if before.InputID != next.InputID || before.UserID != next.UserID || before.NativeTurnID != next.NativeTurnID || before.Timestamp > 0 && next.Timestamp > 0 && before.Timestamp != next.Timestamp {
				break
			}
			i++
		}
		ranges = append(ranges, [2]int{start, i})
	}
	return ranges
}

func inputOccurrence(parts, previous []chatmodel.Part) int {
	digest, occurrence := inputDigest(parts), 1
	for _, span := range inputRanges(previous) {
		if inputDigest(previous[span[0]:span[1]]) == digest {
			occurrence++
		}
	}
	return occurrence
}

func (s *Store) recordInputActor(chatID, turnID, inputID, user string, parts []chatmodel.Part) error {
	if user == "" {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO turn_input_actors(session_id,turn_id,input_id,user_id,digest,occurrence) VALUES(?,?,?,?,?,0)`, chatID, turnID, inputID, user, inputDigest(parts)); err != nil {
		return err
	}
	return s.commitInputActorChange(tx, chatID)
}

// An input can add or remove a participant before its turn ends. Commit its
// membership and revision together, then wake navigation and chat subscribers.
func (s *Store) commitInputActorChange(tx *sql.Tx, chatID string) error {
	if _, err := tx.Exec(`UPDATE sessions SET updated_at=MAX(updated_at+1,?) WHERE id=?`, time.Now().UnixMilli(), chatID); err != nil {
		return err
	}
	return s.notify(tx.Commit(), changeNavigation)
}

func (s *Store) settleInputActor(chatID, inputID, nativeID string, taken bool, occurrence int) error {
	if !taken {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		result, err := tx.Exec(`DELETE FROM turn_input_actors WHERE session_id=? AND input_id=? AND consumed=0`, chatID, inputID)
		if err != nil {
			return err
		}
		removed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if removed == 0 {
			return tx.Commit()
		}
		return s.commitInputActorChange(tx, chatID)
	}
	// Count only inputs the provider actually consumed, in consumption order.
	// Pending inputs can be rejected or taken out of order. Without a consumption
	// event, retain zero so an ID-less history cannot guess by duplicated text.
	_, err := s.db.Exec(`UPDATE turn_input_actors SET occurrence=CASE WHEN consumed=0 THEN ? ELSE occurrence END,consumed=1,native_input_id=CASE WHEN ?<>'' THEN ? ELSE native_input_id END WHERE session_id=? AND input_id=?`, occurrence, nativeID, nativeID, chatID, inputID)
	return err
}

func (s *Store) attributeInputs(chat *chatmodel.Session) error {
	rows, err := s.db.Query(`SELECT i.input_id,i.native_input_id,i.user_id,i.digest,i.occurrence,i.consumed,t.turn_id,t.native_turn_id
		FROM turn_input_actors i JOIN turn_actors t ON t.session_id=i.session_id AND t.turn_id=i.turn_id
		WHERE i.session_id=? AND (t.native_session_id='' OR t.native_session_id=?)`, chat.ID, chat.NativeSessionID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type actor struct {
		id, native, user, digest, turn, nativeTurn string
		occurrence                                 int
		consumed                                   bool
	}
	var actors []actor
	byID := map[string]string{}
	byNative := map[string]string{}
	for rows.Next() {
		var a actor
		if err := rows.Scan(&a.id, &a.native, &a.user, &a.digest, &a.occurrence, &a.consumed, &a.turn, &a.nativeTurn); err != nil {
			return err
		}
		actors = append(actors, a)
		byID[a.id] = a.user
		if a.native != "" {
			// Older bindings may give one native item to multiple inputs. An
			// ambiguous alias must use the scoped digest/occurrence fallback.
			if _, exists := byNative[a.native]; exists {
				byNative[a.native] = ""
			} else {
				byNative[a.native] = a.user
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(actors) == 0 {
		return nil
	}
	for i := range chat.Turns {
		turn := &chat.Turns[i]
		parts := chat.Transcript.Parts[turn.PartStart:turn.PartEnd]
		copied := false
		occurrences := map[string]int{}
		for _, span := range inputRanges(parts) {
			input := parts[span[0]:span[1]]
			digest := inputDigest(input)
			nativeTurn := input[0].NativeTurnID
			key := nativeTurn + "\x00" + digest
			occurrences[key]++
			user := byID[input[0].InputID]
			if user == "" {
				user = byNative[input[0].InputID]
			}
			if user == "" {
				for _, a := range actors {
					parent := turn.ID == a.turn || a.nativeTurn != "" && (turn.NativeTurnID == a.nativeTurn || slices.Contains(turn.NativeTurnIDs, a.nativeTurn))
					if nativeTurn != "" {
						parent = a.nativeTurn == nativeTurn
					}
					if parent && a.consumed && a.digest == digest && a.occurrence == occurrences[key] {
						user = a.user
						break
					}
				}
			}
			if user == "" {
				continue
			}
			if !copied {
				// Runtime turns and native history caches can share these parts.
				// Attribution belongs only to this response.
				turn.Parts = slices.Clone(turn.Parts)
				copied = true
			}
			for j := span[0]; j < span[1]; j++ {
				parts[j].UserID = user
				if j < len(turn.Parts) {
					turn.Parts[j].UserID = user
				}
			}
			if span[0] == 0 {
				turn.UserID = user
			}
		}
	}
	return nil
}
