package workspace

import (
	"strings"

	chatmodel "spool/internal/model"
)

// The existing receipt stores identity metadata only. Namespace its turn slot
// by input, since a steer may be consumed in a native continuation turn.
const dshSteerReceiptPrefix = "dsh-steer:"

func (s *Store) saveDSHSteeringReceipt(chatID, user, id string, input messageInput) error {
	if input.ClientMessageID == "" {
		return nil
	}
	receipt := messageInput{voiceReceipt: &voiceSubmissionKey{chat: chatID, user: user, clientID: input.ClientMessageID}}
	if input.voiceReceipt != nil && input.voiceReceipt.clientID == input.ClientMessageID {
		receipt.voiceReceipt, receipt.voice = input.voiceReceipt, input.voice
	}
	return saveVoiceReceipt(s.db, receipt, chatID, dshSteerReceiptPrefix+id)
}

func (s *Store) releaseDSHSteeringReceipt(chatID string, steer *steeringMessage) {
	// Keep an original voice reservation with its queued recording. A generated
	// text correlation reservation is removed when native non-consumption is proven.
	input := steer.entry.input
	if input.voiceReceipt == nil || input.voiceReceipt.clientID != input.ClientMessageID {
		_, _ = s.db.Exec(`DELETE FROM voice_submission_receipts WHERE target_chat_id=? AND turn_id=? AND client_message_id=?`, chatID, dshSteerReceiptPrefix+steer.id, input.ClientMessageID)
	} else {
		_, _ = s.db.Exec(`UPDATE voice_submission_receipts SET turn_id='' WHERE target_chat_id=? AND turn_id=?`, chatID, dshSteerReceiptPrefix+steer.id)
	}
}

// Restore original client correlation only through an exact consumed actor and
// its receipt. Neither equal text nor a receipt from another chat/session counts.
func (s *Store) hydrateDSHSteeringReceipts(chatID, session string, parts []chatmodel.Part) error {
	rows, err := s.db.Query(`SELECT i.input_id,i.native_input_id,r.client_message_id
  FROM turn_input_actors i JOIN turn_actors t ON t.session_id=i.session_id AND t.turn_id=i.turn_id
  JOIN voice_submission_receipts r ON r.target_chat_id=i.session_id AND r.user_id=i.user_id AND r.turn_id=?||i.input_id
  WHERE i.session_id=? AND i.consumed=1 AND i.native_input_id<>'' AND (t.native_session_id=? OR t.native_session_id='' AND i.dsh_wiki_digest='')`, dshSteerReceiptPrefix, chatID, session)
	if err != nil {
		return err
	}
	defer rows.Close()
	type receipt struct{ native, client string }
	receipts := map[string]receipt{}
	for rows.Next() {
		var id string
		var value receipt
		if err := rows.Scan(&id, &value.native, &value.client); err != nil {
			return err
		}
		if prior, exists := receipts[id]; exists && prior != value {
			value = receipt{}
		}
		receipts[id] = value
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range parts {
		part := &parts[i]
		value := receipts[part.InputID]
		if part.Role == "user" && value.client != "" && value.native == part.NativeInputID && (part.ClientMessageID == "spool-steer-"+part.InputID || part.ClientMessageID == value.client) {
			part.ClientMessageID = value.client
		}
	}
	return nil
}

// Native InputEnd includes all leading user items. The app's retained prefix
// includes only its root, identified by request/item/client identity.
func dshRootInputCount(parts, root []chatmodel.Part, appTurn string) int {
	count := 0
	for _, part := range parts {
		if part.Role != "user" {
			break
		}
		matches := part.ClientMessageID == "spool-"+appTurn
		for _, original := range root {
			matches = matches || original.NativeInputID != "" && original.NativeInputID == part.NativeInputID || original.InputID != "" && original.InputID == part.InputID || original.ClientMessageID != "" && original.ClientMessageID == part.ClientMessageID
		}
		if !matches {
			break
		}
		count++
	}
	return count
}

// A normalized historical interrupted status can still represent a running
// native turn. Require turn/end metadata and coverage before retiring a bridge.
func dshCompletedCovered(native []chatmodel.Part, reply string, finished chatmodel.Turn) bool {
	if !strings.HasPrefix(reply, finished.Reply) || !nativeOutputCovers(native, finished.Parts) {
		return false
	}
	var nativeText, finalText strings.Builder
	for _, part := range native {
		if part.Role == "assistant" && part.Kind == "text" {
			nativeText.WriteString(part.Text)
		}
	}
	for _, part := range finished.Parts {
		if part.Role == "assistant" && part.Kind == "text" {
			finalText.WriteString(part.Text)
		}
	}
	if !strings.HasPrefix(nativeText.String(), finalText.String()) {
		return false
	}
	for _, part := range finished.Parts {
		if part.Role != "user" || part.InputID == "" {
			continue
		}
		found := false
		for _, candidate := range native {
			if candidate.Role == "user" && (candidate.InputID == part.InputID || part.NativeInputID != "" && candidate.NativeInputID == part.NativeInputID) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Called with liveMu. Insert proven removals relative to still-queued restored
// peers, so both final batches and live callbacks preserve submission order.
func (a *App) restoreDSHSteeringLocked(chatID string, state *turnSteering, steer *steeringMessage) {
	a.queueMu.Lock()
	defer a.queueMu.Unlock()
	ranks := map[*queuedMessage]int{}
	rank := 0
	for i, item := range state.order {
		if item == steer {
			rank = i
		}
		if item.restored {
			ranks[item.entry] = i
		}
	}
	queue := a.queues[chatID]
	at := 0
	for i, entry := range queue {
		if prior, ok := ranks[entry]; ok {
			if prior > rank {
				at = i
				break
			}
			at = i + 1
		}
	}
	if a.queues == nil {
		a.queues = map[string][]*queuedMessage{}
	}
	next := append([]*queuedMessage{}, queue[:at]...)
	next = append(next, steer.entry)
	a.queues[chatID] = append(next, queue[at:]...)
	steer.restored = true
}
