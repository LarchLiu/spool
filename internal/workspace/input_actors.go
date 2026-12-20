package workspace

import (
	"context"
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
// to its original logical turn, never a global search by message text.
func inputText(parts []chatmodel.Part) string {
	var text []string
	for _, part := range parts {
		if part.Kind == "text" {
			text = append(text, part.Text)
		}
	}
	return strings.Join(text, "\n")
}

func inputDigest(parts []chatmodel.Part) string {
	var files []string
	for _, part := range parts {
		if part.Kind != "text" && part.Name != "" {
			files = append(files, part.Name)
		}
	}
	slices.Sort(files)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(inputText(parts))+"\x00"+strings.Join(files, "\x00"))))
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
	_, err := s.recordSteeringInput(context.Background(), chatmodel.Session{ID: chatID}, turnID, inputID, user, parts, messageInput{})
	return err
}

func (s *Store) recordSteeringInput(ctx context.Context, chat chatmodel.Session, turnID, inputID, user string, parts []chatmodel.Part, message messageInput) (string, error) {
	if user == "" {
		return "", nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	wikiDigest := ""
	if chat.Backend == chatmodel.BackendDSH && !chat.LocalSession && chat.ProjectPlugin == "wiki" && message.wikiQuestion && message.dshWiki != nil && message.dshWiki.project == chat.ProjectID && message.Message == dshWikiHostMessage(message.dshWiki) {
		wikiDigest, err = dshWikiScopeInputDigest(message.dshWiki)
		if err != nil {
			return "", err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO turn_input_actors(session_id,turn_id,input_id,user_id,digest,occurrence,dsh_wiki_digest) VALUES(?,?,?,?,?,0,?)`, chat.ID, turnID, inputID, user, inputDigest(parts), wikiDigest); err != nil {
		return "", err
	}
	var prefix string
	if message.kanbanReferences && chat.ProjectPlugin == "" && !chat.AutomationChat && len(message.KanbanThreadIDs) > 0 {
		prefix, err = prepareKanbanSteering(ctx, tx, chat.ProjectID, chat.ID, inputID, message.Message, message.KanbanThreadIDs)
		if err != nil {
			return "", err
		}
	}
	return prefix, s.commitInputActorChange(tx, chat.ID)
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
		if _, err := tx.Exec(`DELETE FROM kanban_steer_contexts WHERE session_id=? AND input_id=?`, chatID, inputID); err != nil {
			return err
		}
		return s.commitInputActorChange(tx, chatID)
	}
	// Count only inputs the provider actually consumed, in consumption order.
	// Pending inputs can be rejected or taken out of order. Without a consumption
	// event, retain zero so an ID-less history cannot guess by duplicated text.
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE turn_input_actors SET occurrence=CASE WHEN consumed=0 THEN ? ELSE occurrence END,consumed=1,native_input_id=CASE WHEN ?<>'' THEN ? ELSE native_input_id END WHERE session_id=? AND input_id=?`, occurrence, nativeID, nativeID, chatID, inputID); err != nil {
		return err
	}
	links, err := tx.Exec(`INSERT OR IGNORE INTO kanban_item_chats(project_id,item_id,session_id)
		SELECT project_id,item_id,session_id FROM kanban_steer_items WHERE session_id=? AND input_id=?`, chatID, inputID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM kanban_steer_items WHERE session_id=? AND input_id=?`, chatID, inputID); err != nil {
		return err
	}
	if added, err := links.RowsAffected(); err != nil {
		return err
	} else if added > 0 {
		return s.commitInputActorChange(tx, chatID)
	}
	return tx.Commit()
}

type inputActor struct {
	id, native, user, digest, turn, nativeTurn string
	occurrence                                 int
}

func (a *inputActor) belongsTo(turn *chatmodel.Turn) bool {
	return turn.ID == a.turn || a.nativeTurn != "" && (turn.NativeTurnID == a.nativeTurn || slices.Contains(turn.NativeTurnIDs, a.nativeTurn))
}

func (s *Store) attributeInputs(chat *chatmodel.Session) error {
	sessionFilter := "(t.native_session_id='' OR t.native_session_id=?)"
	if chat.Backend == chatmodel.BackendDSH && chat.ProjectPlugin == "wiki" {
		sessionFilter = "t.native_session_id=?"
	}
	rows, err := s.db.Query(`SELECT i.input_id,i.native_input_id,i.user_id,i.digest,i.occurrence,t.turn_id,t.native_turn_id
		FROM turn_input_actors i JOIN turn_actors t ON t.session_id=i.session_id AND t.turn_id=i.turn_id
		WHERE i.session_id=? AND i.consumed=1 AND `+sessionFilter, chat.ID, chat.NativeSessionID)
	if err != nil {
		return err
	}
	defer rows.Close()
	byID, byNative := map[string]*inputActor{}, map[string]*inputActor{}
	for rows.Next() {
		a := new(inputActor)
		if err := rows.Scan(&a.id, &a.native, &a.user, &a.digest, &a.occurrence, &a.turn, &a.nativeTurn); err != nil {
			return err
		}
		byID[a.id] = a
		if a.native != "" {
			// A native item may have been bound to several inputs. In that case
			// only the scoped digest/occurrence can distinguish them.
			if _, exists := byNative[a.native]; exists {
				byNative[a.native] = nil
			} else {
				byNative[a.native] = a
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(byID) == 0 {
		return nil
	}
	for i := range chat.Turns {
		turn := &chat.Turns[i]
		parts := chat.Transcript.Parts[turn.PartStart:turn.PartEnd]
		attributeTurnInputs(turn, parts, byID, byNative)
	}
	return nil
}

type inputOccurrenceKey struct {
	digest string
	n      int
}

func attributeTurnInputs(turn *chatmodel.Turn, parts []chatmodel.Part, byID, byNative map[string]*inputActor) {
	byOccurrence := map[inputOccurrenceKey]*inputActor{}
	for _, a := range byID {
		if a.occurrence <= 0 || !a.belongsTo(turn) {
			continue
		}
		key := inputOccurrenceKey{a.digest, a.occurrence}
		if _, exists := byOccurrence[key]; exists {
			byOccurrence[key] = nil
		} else {
			byOccurrence[key] = a
		}
	}

	spans := inputRanges(parts)
	exact := make([]*inputActor, len(spans))
	digests := make([]string, len(spans))
	used := map[*inputActor]int{}
	for i, span := range spans {
		input := parts[span[0]:span[1]]
		digests[i] = inputDigest(input)
		id := input[0].InputID
		a := byID[id]
		if turn.Backend == chatmodel.BackendDSH {
			// A native-local user can quote or spoof a Spool request ID. DSH
			// attribution requires the separately consumed native item identity;
			// neither identical text nor occurrence is proof of its actor.
			if a != nil && a.native != "" && a.native == input[0].NativeInputID {
				used[a]++
				exact[i] = a
			}
			continue
		}
		if a == nil {
			// Older runs could bind the entire item after matching only one of
			// its blocks. Trust a multi-text item alias only with a full match.
			if native := byNative[id]; native != nil && native.belongsTo(turn) && (native.digest == digests[i] || !multipleInputTexts(input)) {
				a = native
			}
		}
		if a != nil {
			used[a]++
			exact[i] = a
		}
	}

	copied := false
	apply := func(start, end int, id, user string) {
		if !copied {
			// Runtime turns and native history caches can share these parts.
			// Attribution belongs only to this response.
			turn.Parts = slices.Clone(turn.Parts)
			copied = true
		}
		for j := start; j < end; j++ {
			parts[j].UserID, parts[j].InputID = user, id
			if j < len(turn.Parts) {
				turn.Parts[j].UserID, turn.Parts[j].InputID = user, id
			}
		}
		if start == 0 && user != "" {
			turn.UserID = user
		}
	}

	// Count the opener and steers in logical turn order, as the live turn does.
	// A child native turn's ID still identifies its parts for other purposes,
	// but doesn't reset the occurrence or rule out the actor of the root turn.
	occurrences := map[string]int{}
	for i, span := range spans {
		digest := digests[i]
		occurrences[digest]++
		if actor := exact[i]; actor != nil && used[actor] == 1 {
			apply(span[0], span[1], actor.id, actor.user)
			continue
		}
		if turn.Backend == chatmodel.BackendDSH {
			continue
		}
		key := inputOccurrenceKey{digest, occurrences[digest]}
		actor, whole := byOccurrence[key]
		input := parts[span[0]:span[1]]
		if turn.Backend == chatmodel.BackendCodex && len(input) > 1 {
			// Do not divide prose or guess attachment ownership. Only separate
			// text blocks when every one matches and no whole input also fits.
			if group := groupedInputActors(input, byOccurrence, occurrences, used); group != nil {
				if !whole {
					occurrences[digest]--
					for j, a := range group {
						apply(span[0]+j, span[0]+j+1, a.id, a.user)
						used[a] = 1
						occurrences[a.digest]++
					}
				}
				continue
			}
		}
		if actor != nil && used[actor] == 0 {
			apply(span[0], span[1], actor.id, actor.user)
			used[actor] = 1
		}
	}
	if !copied {
		return
	}
	// Clients need two nonempty identities to separate adjacent inputs of the
	// same time. Keep ID-less native neighbors, especially the initial prompt
	// of a grouped response, out of the bubbles of matched steers.
	for _, span := range spans {
		start, end := span[0], span[1]
		if parts[start].InputID != "" {
			continue
		}
		named := func(at int) bool {
			return at >= 0 && at < len(parts) && parts[at].Role == "user" && byID[parts[at].InputID] != nil
		}
		if named(start-1) || named(end) {
			apply(start, end, fmt.Sprintf("%s-input-%d", turn.ID, start), parts[start].UserID)
		}
	}
}

func multipleInputTexts(parts []chatmodel.Part) bool {
	count := 0
	for _, part := range parts {
		if part.Kind == "text" {
			count++
			if count > 1 {
				return true
			}
		}
	}
	return false
}

func groupedInputActors(parts []chatmodel.Part, byOccurrence map[inputOccurrenceKey]*inputActor, occurrences map[string]int, used map[*inputActor]int) []*inputActor {
	var actors []*inputActor
	counts := map[string]int{}
	for i, part := range parts {
		if part.Kind != "text" || part.Cut != 0 || strings.TrimSpace(part.Text) == "" {
			return nil
		}
		digest := inputDigest(parts[i : i+1])
		counts[digest]++
		actor := byOccurrence[inputOccurrenceKey{digest, occurrences[digest] + counts[digest]}]
		if actor == nil || used[actor] != 0 {
			return nil
		}
		actors = append(actors, actor)
	}
	return actors
}
