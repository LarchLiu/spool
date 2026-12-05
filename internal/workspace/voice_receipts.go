package workspace

import (
	"database/sql"
	"errors"
	"net/http"

	chatmodel "spool/internal/model"
)

type voiceSubmissionKey struct {
	chat, user, clientID string
}

func (key voiceSubmissionKey) lock(s *Store) func() {
	return s.voiceSubmissions.lock(key.chat + "\x00" + key.user + "\x00" + key.clientID)
}

// The original chat scopes a submission even when switching backends forks it.
// The target is where the client can see the accepted message and recording.
func (s *Store) voiceReceipt(key voiceSubmissionKey) (target string, err error) {
	err = s.db.QueryRow(`SELECT target_chat_id FROM voice_submission_receipts WHERE source_chat_id=? AND user_id=? AND client_message_id=?`,
		key.chat, key.user, key.clientID).Scan(&target)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return target, err
}

// Reserve within the admission transaction, or immediately before calling the
// steerer with a corresponding rollback on rejection. A queued receipt follows
// its recording on removal/recovery; silent uploads are explicitly reclaimed.
func saveVoiceReceipt(db voiceRecordWriter, input messageInput, chatID, turnID string) error {
	key := input.voiceReceipt
	if key == nil {
		return nil
	}
	var voiceID any
	if input.voice != nil && input.voice.Saved != nil {
		voiceID = input.voice.Saved.ID
	}
	result, err := db.Exec(`INSERT INTO voice_submission_receipts(source_chat_id,user_id,client_message_id,target_chat_id,voice_id,turn_id)
	 VALUES(?,?,?,?,?,?) ON CONFLICT(source_chat_id,user_id,client_message_id) DO UPDATE SET turn_id=excluded.turn_id
	 WHERE voice_submission_receipts.target_chat_id=excluded.target_chat_id
	   AND voice_submission_receipts.voice_id IS excluded.voice_id
	   AND voice_submission_receipts.turn_id=''`, key.chat, key.user, key.clientID, chatID, voiceID, turnID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, errors.New("voice submission already accepted"))
	}
	return nil
}

func (s *Store) deleteVoiceReceipt(key *voiceSubmissionKey, chatID string) {
	if key != nil {
		_, _ = s.db.Exec(`DELETE FROM voice_submission_receipts WHERE source_chat_id=? AND user_id=? AND client_message_id=? AND target_chat_id=? AND turn_id=''`,
			key.chat, key.user, key.clientID, chatID)
	}
}

// Silent uploads have no recording row to act as their durable marker. A
// consumed steer must survive restart, whereas a still-queued one must not.
func (s *Store) settleSilentVoiceReceipt(input messageInput, chatID, turnID string) error {
	if input.voice != nil || input.voiceReceipt == nil {
		return nil
	}
	return saveVoiceReceipt(s.db, input, chatID, turnID)
}

func (a *App) acceptedMessage(w http.ResponseWriter, r *http.Request, user, target string) {
	chat, ok := a.accessibleChatContext(r.Context(), user, target)
	if !ok {
		apiError(w, http.StatusNotFound, "聊天不存在")
		return
	}
	apiJSON(w, http.StatusAccepted, transportWindow(r, a.snapshotForViewer(chat, user)))
}

// Provider adapters can interpret leading slash text as an instruction to the
// CLI itself. Reject commands in a voice submission, including after ASR or a
// queue edit, before passing the message to any command-capable adapter.
func validateVoicePrompt(prompt string) error {
	if chatmodel.ParseSlashCommand(prompt) != nil {
		return errors.New("Send slash commands separately from voice recordings")
	}
	return nil
}
