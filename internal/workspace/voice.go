package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"spool/internal/agent"
	"spool/internal/asr"
	"spool/internal/i18n"
	chatmodel "spool/internal/model"
)

type uploadedVoice struct {
	Data       []byte
	Info       asr.WAVInfo
	Waveform   []int
	Saved      *chatmodel.VoiceMessage
	Transcript string
	persisted  bool
	chatID     string
}

func voiceURL(chatID, voiceID string) string {
	return "/api/chats/" + url.PathEscape(chatID) + "/voice?id=" + url.QueryEscape(voiceID)
}

func voiceTextDigest(text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(text))))
}

func readVoiceUpload(part *multipart.Part) (*uploadedVoice, error) {
	data, err := io.ReadAll(io.LimitReader(part, chatmodel.MaxVoiceBytes+1))
	if err != nil {
		return nil, fmt.Errorf("Invalid voice upload")
	}
	info, err := asr.ParseWAV(data)
	if err != nil {
		return nil, err
	}
	return &uploadedVoice{
		Data: data,
		Info: info,
	}, nil
}

func (s *Store) voiceRoot() string {
	return filepath.Join(s.root, "voice")
}

var errVoiceDirectoryMissing = errors.New("voice storage directory does not exist")

// Open recording storage relative to the workspace, never through a symlink
// at voice/. A broken root is no longer fatal to the workspace itself.
func (s *Store) openVoiceRoot(create bool) (*os.Root, error) {
	base, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	if create {
		if err := base.Mkdir("voice", 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	info, err := base.Lstat("voice")
	if errors.Is(err, os.ErrNotExist) {
		return nil, errVoiceDirectoryMissing
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("voice storage is not a directory")
	}
	root, err := base.OpenRoot("voice")
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, errors.Join(errors.New("voice storage changed while opening"), err)
	}
	return root, nil
}

func (s *Store) saveVoiceFile(chatID, voiceID string, data []byte) error {
	root, err := s.openVoiceRoot(true)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(chatID, 0o700); err != nil {
		return err
	}
	rel := filepath.Join(chatID, voiceID+".wav")
	tmpName := filepath.Join(chatID, ".upload-"+chatmodel.NewID())
	tmp, err := root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := tmp.Write(data)
	closeErr := tmp.Close()
	if writeErr != nil || closeErr != nil {
		_ = root.Remove(tmpName)
		return fmt.Errorf("could not write voice recording")
	}
	if err := root.Rename(tmpName, rel); err != nil {
		_ = root.Remove(tmpName)
		return err
	}
	return nil
}

func (s *Store) deleteVoiceFile(chatID, voiceID string) {
	if chatID == "" || voiceID == "" {
		return
	}
	root, err := s.openVoiceRoot(false)
	if err != nil {
		return
	}
	defer root.Close()
	_ = root.Remove(filepath.Join(chatID, voiceID+".wav"))
}

func (s *Store) deleteSessionVoiceFiles(chatID string) {
	if !chatmodel.ValidID(chatID) {
		return
	}
	root, err := s.openVoiceRoot(false)
	if err != nil {
		return
	}
	defer root.Close()
	_ = root.RemoveAll(chatID)
}

var errVoiceReclaimLeaseLost = errors.New("voice cleanup no longer owns the database lease")

// The service must own the runtime lease, with no live App admitting messages.
// Its queue is in memory; an upload with no bound turn has no owner after that
// App is gone. A bound steer, even one without a durable acknowledgement, may
// already be in provider history and must not be deleted on that basis.
func (s *Store) reclaimQueuedVoice(lease string) (filesErr, dbErr error) {
	s.voiceMu.Lock()
	defer s.voiceMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Claim a SQLite write lock for the sweep, so a replacement service
	// cannot acquire the lease halfway through scanning the recording files.
	now := time.Now()
	result, err := tx.Exec(`UPDATE runtime_lease SET expires_at=? WHERE token=? AND expires_at>=?`,
		now.Add(30*time.Second).UnixMilli(), lease, now.UnixMilli())
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return nil, err
	} else if n != 1 {
		return nil, errVoiceReclaimLeaseLost // leave recovery to the lease owner
	}
	if _, err := tx.Exec(`DELETE FROM voice_messages WHERE turn_id=''`); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM voice_submission_receipts WHERE voice_id IS NULL AND turn_id=''`); err != nil {
		return nil, err
	}
	rows, err := tx.Query(`SELECT session_id,id FROM voice_messages`)
	if err != nil {
		return nil, err
	}
	keep := make(map[string]bool)
	for rows.Next() {
		var chat, id string
		if err := rows.Scan(&chat, &id); err != nil {
			rows.Close()
			return nil, err
		}
		keep[filepath.Join(chat, id+".wav")] = true
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Commit the stale queue deletion even if the files cannot be removed.
	// A later sweep will retry those files as orphans under the same protections.
	return s.sweepVoiceFiles(keep), tx.Commit()
}

// Also reclaims files left by a crash between the atomic rename and the DB
// insert, by a rolled-back fork, or by a database-first deletion.
func (s *Store) sweepVoiceFiles(keep map[string]bool) error {
	root, err := s.openVoiceRoot(false)
	if errors.Is(err, errVoiceDirectoryMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	chats, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	var firstErr error
	for _, chat := range chats {
		dir := chat.Name()
		if !chat.IsDir() || !chatmodel.ValidID(dir) {
			continue
		}
		files, err := fs.ReadDir(root.FS(), dir)
		if err != nil {
			if firstErr == nil && !errors.Is(err, os.ErrNotExist) {
				firstErr = err
			}
			continue
		}
		empty := true
		for _, file := range files {
			name := filepath.Join(dir, file.Name())
			if !file.Type().IsRegular() || !managedVoiceFilename(file.Name()) || keep[name] {
				empty = false
				continue
			}
			if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
				empty = false
				if firstErr == nil {
					firstErr = err
				}
			}
		}
		// Remove an empty owned directory only; leave unknown contents alone.
		if empty {
			if err := root.Remove(dir); firstErr == nil && err != nil && !errors.Is(err, os.ErrNotExist) {
				firstErr = err
			}
		}
	}
	return firstErr
}

func managedVoiceFilename(name string) bool {
	id, ok := strings.CutPrefix(name, ".upload-")
	if !ok {
		id, ok = strings.CutSuffix(name, ".wav")
	}
	return ok && len(id) == 32 && strings.Trim(id, "0123456789abcdef") == ""
}

type voiceRecordWriter interface {
	Exec(string, ...any) (sql.Result, error)
}

func saveVoiceRecord(db voiceRecordWriter, chatID, userID string, record storedVoiceRecord) error {
	voice := record.voice
	waveformJSON, err := json.Marshal(voice.Waveform)
	if err != nil {
		return err
	}
	// ACP／DSH 转写仍可用于当前输入，但不能作为完成历史的旁路副本保存。
	result, err := db.Exec(
		`INSERT INTO voice_messages(id,session_id,turn_id,input_id,native_input_id,user_id,media_type,size_bytes,duration_ms,waveform,transcript,language,digest,occurrence,created_at)
		 SELECT ?,?,?,?,?,?,?,?,?,?,CASE WHEN substr(backend,1,4)='acp:' OR backend='deepseek-harness' THEN '' ELSE ? END,?,?,?,? FROM sessions WHERE id=?
		 ON CONFLICT(id) DO UPDATE SET turn_id=excluded.turn_id,input_id=excluded.input_id,
		 native_input_id=excluded.native_input_id,transcript=excluded.transcript,digest=excluded.digest,occurrence=excluded.occurrence
		 WHERE voice_messages.session_id=excluded.session_id AND voice_messages.turn_id=''`,
		voice.ID, chatID, record.turnID, record.inputID, record.nativeID, userID, voice.MediaType, voice.Size, voice.DurationMs,
		string(waveformJSON), record.transcript, voice.Language, record.digest, record.occurrence, time.Now().UnixMilli(), chatID,
	)
	return requireVoiceRecord(result, err)
}

func (s *Store) deleteVoiceRecord(chatID, voiceID string) {
	if chatID == "" || voiceID == "" {
		return
	}
	_, _ = s.db.Exec(`DELETE FROM voice_messages WHERE id=? AND session_id=?`, voiceID, chatID)
	s.deleteVoiceFile(chatID, voiceID)
}

func (s *Store) bindVoiceSteer(chatID, turnID, inputID, voiceID string, parts []chatmodel.Part) error {
	if voiceID == "" {
		return nil
	}
	result, err := s.db.Exec(`UPDATE voice_messages SET turn_id=?,input_id=?,native_input_id='',transcript=?,digest=?,occurrence=0 WHERE id=? AND session_id=? AND turn_id=''`,
		turnID, inputID, inputText(parts), inputDigest(parts), voiceID, chatID)
	return requireVoiceRecord(result, err)
}

func requireVoiceRecord(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, errors.New("voice recording was not saved"))
	}
	return nil
}

func (s *Store) unbindVoiceSteer(chatID, inputID string) {
	if chatID == "" || inputID == "" {
		return
	}
	_, _ = s.db.Exec(`UPDATE voice_messages SET turn_id='',input_id='',native_input_id='' WHERE session_id=? AND input_id=?`, chatID, inputID)
}

func (s *Store) settleVoiceInput(chatID, inputID, nativeID string, occurrence int) {
	if chatID == "" || inputID == "" {
		return
	}
	_, _ = s.db.Exec(
		`UPDATE voice_messages SET
		   native_input_id=CASE WHEN ?<>'' THEN ? ELSE native_input_id END,
		   occurrence=CASE WHEN ?>0 THEN ? ELSE occurrence END
		 WHERE session_id=? AND input_id=?`,
		nativeID, nativeID, occurrence, occurrence, chatID, inputID,
	)
}

func (a *App) prepareVoiceMessage(w http.ResponseWriter, r *http.Request, input *messageInput) bool {
	if input.voice == nil {
		return true
	}
	if !a.asrAvailable() {
		apiJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": i18n.Translate(w.Header().Get("Content-Language"), asr.ErrUnavailable.Error()),
			"code":  "asr_unavailable",
		})
		return false
	}
	tmp, err := os.CreateTemp("", "spool-voice-*.wav")
	if err != nil {
		apiError(w, http.StatusInternalServerError, "Could not prepare voice recording for transcription")
		return false
	}
	tmpPath := tmp.Name()
	_, writeErr := tmp.Write(input.voice.Data)
	closeErr := tmp.Close()
	defer os.Remove(tmpPath)
	if writeErr != nil || closeErr != nil {
		apiError(w, http.StatusInternalServerError, "Could not prepare voice recording for transcription")
		return false
	}

	res, err := a.asr.Transcribe(r.Context(), tmpPath, input.voice.Info.DurationMs)
	if err != nil {
		switch {
		case errors.Is(err, asr.ErrUnavailable):
			apiJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error": i18n.Translate(w.Header().Get("Content-Language"), asr.ErrUnavailable.Error()),
				"code":  "asr_unavailable",
			})
		case errors.Is(err, asr.ErrBusy):
			w.Header().Set("Retry-After", "5")
			apiJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error": i18n.Translate(w.Header().Get("Content-Language"), asr.ErrBusy.Error()),
				"code":  "asr_busy",
			})
		case errors.Is(err, asr.ErrEmptyTranscript):
			if strings.TrimSpace(input.Message) != "" {
				// User supplied companion text alongside silent audio: keep going as text only.
				input.voice = nil
				return true
			}
			apiJSON(w, http.StatusUnprocessableEntity, map[string]string{
				"error": i18n.Translate(w.Header().Get("Content-Language"), asr.ErrEmptyTranscript.Error()),
				"code":  "voice_empty",
			})
		default:
			apiJSON(w, http.StatusBadGateway, map[string]string{
				"error": i18n.Translate(w.Header().Get("Content-Language"), "Voice transcription failed"),
				"code":  "asr_failed",
			})
		}
		return false
	}

	waveform := asr.NormalizeWaveform(input.voice.Waveform, input.voice.Data, input.voice.Info)
	if strings.TrimSpace(input.Message) == "" {
		input.Message = res.Text
	} else {
		input.Message = strings.TrimSpace(input.Message) + "\n" + res.Text
	}
	voiceID := chatmodel.NewID()
	input.voice.Transcript = input.Message
	input.voice.Saved = &chatmodel.VoiceMessage{
		ID:         voiceID,
		MediaType:  "audio/wav",
		Size:       len(input.voice.Data),
		DurationMs: input.voice.Info.DurationMs,
		Waveform:   waveform,
		Language:   res.Language,
	}
	return true
}

func (a *App) persistUploadedVoice(chatID, userID string, v *uploadedVoice) error {
	if v == nil || v.Saved == nil {
		return nil
	}
	if v.persisted && v.chatID == chatID {
		return nil
	}
	a.store.voiceMu.Lock()
	defer a.store.voiceMu.Unlock()
	select {
	case <-a.shutdown:
		return errors.New("agent service is stopping")
	default:
	}
	if err := a.store.saveVoiceFile(chatID, v.Saved.ID, v.Data); err != nil {
		return err
	}
	v.Saved.URL = voiceURL(chatID, v.Saved.ID)
	record := storedVoiceRecord{voice: *v.Saved, transcript: v.Transcript}
	if err := saveVoiceRecord(a.store.db, chatID, userID, record); err != nil {
		a.store.deleteVoiceFile(chatID, v.Saved.ID)
		return err
	}
	v.persisted = true
	v.chatID = chatID
	return nil
}

func (a *App) voiceResponse(w http.ResponseWriter, r *http.Request, chat chatmodel.Session) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" || strings.ContainsAny(id, `/\`) || id == "." || id == ".." {
		apiError(w, http.StatusNotFound, "Voice recording not found")
		return
	}
	var mediaType string
	var createdAt int64
	err := a.store.db.QueryRow(`SELECT media_type,created_at FROM voice_messages WHERE id=? AND session_id=?`, id, chat.ID).Scan(&mediaType, &createdAt)
	if err != nil {
		apiError(w, http.StatusNotFound, "Voice recording not found")
		return
	}
	root, err := a.store.openVoiceRoot(false)
	if err != nil {
		apiError(w, http.StatusNotFound, "Voice recording not found")
		return
	}
	defer root.Close()
	f, err := root.Open(filepath.Join(chat.ID, id+".wav"))
	if err != nil {
		apiError(w, http.StatusNotFound, "Voice recording not found")
		return
	}
	defer f.Close()
	if mediaType == "" {
		mediaType = "audio/wav"
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	modTime := time.UnixMilli(createdAt)
	http.ServeContent(w, r, id+".wav", modTime, f)
}

type storedVoiceRecord struct {
	voice      chatmodel.VoiceMessage
	turnID     string
	nativeTurn string
	inputID    string
	nativeID   string
	transcript string
	digest     string
	occurrence int
	clientID   string
}

func (v *storedVoiceRecord) belongsTo(turn *chatmodel.Turn) bool {
	if v.turnID != "" && turn.ID == v.turnID {
		return true
	}
	if v.nativeTurn != "" && (turn.NativeTurnID == v.nativeTurn || slices.Contains(turn.NativeTurnIDs, v.nativeTurn)) {
		return true
	}
	return false
}

// readVoiceRecords uses the actor's persisted digest/occurrence where available:
// it includes attachments, and a crash may precede the separate voice update.
func (s *Store) readVoiceRecords(chat chatmodel.Session) ([]*storedVoiceRecord, error) {
	if chat.Backend == chatmodel.BackendDSH {
		if err := s.checkDSHBinding(chat); err != nil {
			return nil, err
		}
		tx, err := s.db.Begin()
		if err != nil {
			return nil, err
		}
		if err = repairDSHVoiceBindings(tx, chat.ID); err != nil {
			_ = tx.Rollback()
			return nil, err
		}
		if err = tx.Commit(); err != nil {
			return nil, err
		}
	}
	rows, err := s.db.Query(
		`SELECT v.id,v.turn_id,COALESCE(t.native_turn_id,''),v.input_id,
		 COALESCE(NULLIF(i.native_input_id,''),v.native_input_id),v.media_type,v.size_bytes,v.duration_ms,v.waveform,v.language,v.transcript,
		 COALESCE(i.digest,v.digest),COALESCE(NULLIF(i.occurrence,0),v.occurrence),COALESCE(r.client_message_id,'')
		 FROM voice_messages v
		 LEFT JOIN voice_submission_receipts r ON r.voice_id=v.id
		 LEFT JOIN turn_actors t ON t.session_id=v.session_id AND t.turn_id=v.turn_id
		 LEFT JOIN turn_input_actors i ON i.session_id=v.session_id AND i.input_id=v.input_id AND i.consumed=1
		 WHERE v.session_id=? AND v.turn_id<>'' AND COALESCE(t.native_session_id,'') IN ('',?)`,
		chat.ID, chat.NativeSessionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []*storedVoiceRecord
	for rows.Next() {
		rec := new(storedVoiceRecord)
		var waveformJSON string
		if err := rows.Scan(
			&rec.voice.ID, &rec.turnID, &rec.nativeTurn, &rec.inputID, &rec.nativeID,
			&rec.voice.MediaType, &rec.voice.Size, &rec.voice.DurationMs, &waveformJSON, &rec.voice.Language,
			&rec.transcript, &rec.digest, &rec.occurrence, &rec.clientID,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(waveformJSON), &rec.voice.Waveform)
		rec.voice.URL = voiceURL(chat.ID, rec.voice.ID)
		records = append(records, rec)
	}
	return records, rows.Err()
}

type voiceInput struct {
	turn                 *chatmodel.Turn
	parts                []chatmodel.Part
	textIndex            int
	id, nativeID, digest string
	occurrence           int
	opener               bool
}

// Count every input (including inputs that already have a voice association)
// in the same attachment-aware order as the steering consumption event.
func voiceInputs(chat *chatmodel.Session) []voiceInput {
	var inputs []voiceInput
	for i := range chat.Turns {
		turn := &chat.Turns[i]
		parts := chat.Transcript.Parts[turn.PartStart:turn.PartEnd]
		occurrences := map[string]int{}
		for _, span := range inputRanges(parts) {
			input := parts[span[0]:span[1]]
			digest := inputDigest(input)
			occurrences[digest]++
			textAt := slices.IndexFunc(input, func(part chatmodel.Part) bool { return part.Kind == "text" })
			idx := -1
			if textAt >= 0 {
				idx = span[0] + textAt
			}
			inputs = append(inputs, voiceInput{turn: turn, parts: input, textIndex: idx,
				id: input[0].InputID, nativeID: input[0].NativeInputID, digest: digest, occurrence: occurrences[digest], opener: span[0] == 0})
		}
	}
	return inputs
}

// attachVoiceMessages reattaches persisted audio after native history loading
// and attribution. Reserve all exact matches before looking at occurrences:
// an ID-less duplicate earlier in the turn must not steal a later exact hit.
func (s *Store) attachVoiceMessages(chat *chatmodel.Session) error {
	records, err := s.readVoiceRecords(*chat)
	if err != nil || len(records) == 0 {
		return err
	}
	inputs := voiceInputs(chat)
	used := map[*storedVoiceRecord]bool{}
	blocked := make([]bool, len(inputs))
	copied := map[*chatmodel.Turn]bool{}
	apply := func(index int, rec *storedVoiceRecord) {
		used[rec], blocked[index] = true, true
		input := inputs[index]
		if input.textIndex < 0 {
			return
		}
		part := &chat.Transcript.Parts[input.turn.PartStart+input.textIndex]
		if part.Pending || part.Voice != nil && part.Voice.ID != rec.voice.ID {
			return
		}
		part.Voice = rec.voice.Clone()
		if rec.clientID != "" {
			part.ClientMessageID = rec.clientID
		}
		if input.textIndex < len(input.turn.Parts) {
			if !copied[input.turn] {
				input.turn.Parts = slices.Clone(input.turn.Parts)
				copied[input.turn] = true
			}
			turnPart := &input.turn.Parts[input.textIndex]
			turnPart.Voice = rec.voice.Clone()
			if rec.clientID != "" {
				turnPart.ClientMessageID = rec.clientID
			}
		}
	}
	indexVoice := func(id func(*storedVoiceRecord) string) map[string][]*storedVoiceRecord {
		out := map[string][]*storedVoiceRecord{}
		for _, rec := range records {
			if key := id(rec); key != "" {
				out[key] = append(out[key], rec)
			}
		}
		return out
	}
	byInput := indexVoice(func(rec *storedVoiceRecord) string { return rec.inputID })
	byNative := indexVoice(func(rec *storedVoiceRecord) string { return rec.nativeID })
	byScope := indexVoice(func(rec *storedVoiceRecord) string { return rec.turnID })
	for _, rec := range records {
		if rec.nativeTurn != "" && rec.nativeTurn != rec.turnID {
			byScope[rec.nativeTurn] = append(byScope[rec.nativeTurn], rec)
		}
	}
	// A provider can group multiple steers under one native item ID. A
	// repeated/ambiguous identity must not be chosen by row ordering.
	match := func(candidates func(voiceInput) []*storedVoiceRecord, eligible func(voiceInput, *storedVoiceRecord) bool, exact bool) {
		found := make([]*storedVoiceRecord, len(inputs))
		counts := map[*storedVoiceRecord]int{}
		for idx, input := range inputs {
			if blocked[idx] {
				continue
			}
			for _, rec := range candidates(input) {
				if used[rec] || !eligible(input, rec) {
					continue
				}
				counts[rec]++
				if found[idx] != nil {
					blocked[idx] = true
				}
				found[idx] = rec
			}
		}
		for idx, rec := range found {
			if rec != nil && counts[rec] == 1 && !blocked[idx] {
				apply(idx, rec)
			} else if exact && rec != nil {
				// A real but ambiguous ID is not permission to find a different
				// message by its text. The next pass can use other exact IDs.
				blocked[idx] = true
			}
		}
		if exact {
			for rec := range counts {
				used[rec] = true
			}
		}
	}
	match(func(input voiceInput) []*storedVoiceRecord { return byInput[input.id] }, func(_ voiceInput, _ *storedVoiceRecord) bool {
		return true
	}, true)
	match(func(input voiceInput) []*storedVoiceRecord { return byNative[input.id] }, func(input voiceInput, rec *storedVoiceRecord) bool {
		return rec.belongsTo(input.turn) && (rec.digest == input.digest || (len(byNative[input.id]) == 1 && !multipleInputTexts(input.parts)))
	}, true)
	match(func(input voiceInput) []*storedVoiceRecord {
		turn := input.turn
		candidates := slices.Clone(byScope[turn.ID])
		if turn.NativeTurnID != turn.ID {
			candidates = append(candidates, byScope[turn.NativeTurnID]...)
		}
		for _, id := range turn.NativeTurnIDs {
			if id != turn.ID && id != turn.NativeTurnID {
				candidates = append(candidates, byScope[id]...)
			}
		}
		seen := map[*storedVoiceRecord]bool{}
		return slices.DeleteFunc(candidates, func(rec *storedVoiceRecord) bool {
			duplicate := seen[rec]
			seen[rec] = true
			return duplicate
		})
	}, func(input voiceInput, rec *storedVoiceRecord) bool {
		// An unacknowledged steer has no known occurrence; a bare digest
		// may be an earlier, different message. Never guess in this case.
		if rec.occurrence <= 0 || rec.occurrence != input.occurrence || rec.nativeID != "" && input.id != "" {
			return false
		}
		if rec.inputID == "" && !input.opener {
			return false
		}
		if rec.digest == input.digest {
			return true
		}
		// Old opener records used a text-only digest. They are safe only
		// for this identified turn's opener, never for a later input.
		return rec.inputID == "" && rec.digest == voiceTextDigest(inputText(input.parts))
	}, false)
	return nil
}

func (s *Store) forkVoiceSnapshot(ctx context.Context, chat chatmodel.Session, source *agent.SessionTranscript) (chatmodel.Session, error) {
	if source == nil {
		var err error
		source, err = s.openNativeTranscript(ctx, chat, true)
		if err != nil {
			return chat, err
		}
		defer source.Close()
	}
	chat.NativeSessionPath = source.Path()
	err := s.historyCache.read(ctx, chat.Backend, source, true, func(file *nativeHistory) error {
		var err error
		chat, err = s.readHistorySnapshot(chat, file)
		return err
	})
	return chat, err
}

// Conversion writes a different provider history: Codex can put several user
// inputs in a single turn, while the converted Claude file gives each one a new
// UUID/turn (and vice versa for new Codex turns). Match the actual decoded user
// inputs, then bind the copy to the destination's identities, not the source's.
func (s *Store) prepareForkVoices(ctx context.Context, source chatmodel.Session, transcript *agent.SessionTranscript, fork *chatmodel.Session, nativeIDs ...map[string]string) ([]storedVoiceRecord, error) {
	var hasVoice bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM voice_messages WHERE session_id=? AND turn_id<>'')`, source.ID).Scan(&hasVoice); err != nil || !hasVoice {
		return nil, err
	}
	original, err := s.forkVoiceSnapshot(ctx, source, transcript)
	if err != nil {
		return nil, err
	}
	// 显示归属会改写 InputID，剥离看板前缀还会清空 NativeInputID。
	// 先按原生正文中的文本位置保存身份；归属不改变这些 part 的位置。
	var nativeInputs map[int]string
	if len(nativeIDs) > 0 && source.Backend == fork.Backend {
		nativeInputs = map[int]string{}
		for i, part := range original.Transcript.Parts {
			if part.Role == "user" && part.Kind == "text" {
				nativeInputs[i] = part.NativeInputID
			}
		}
	}
	if err := s.attributeTurnsContext(ctx, &original); err != nil {
		return nil, err
	}
	origin := voiceInputs(&original)
	for i := range origin {
		if origin[i].textIndex >= 0 {
			if id, ok := nativeInputs[origin[i].turn.PartStart+origin[i].textIndex]; ok {
				origin[i].nativeID = id
			}
		}
	}
	if !slices.ContainsFunc(origin, func(input voiceInput) bool { return inputVoice(input) != nil }) {
		return nil, nil
	}
	copied, err := s.forkVoiceSnapshot(ctx, *fork, nil)
	if err != nil {
		return nil, err
	}
	fork.NativeSessionPath = copied.NativeSessionPath
	target := voiceInputs(&copied)
	mapping := forkVoiceInputs(origin, target, source.Backend != fork.Backend, nativeIDs...)
	var records []storedVoiceRecord
	for i, input := range origin {
		voice := inputVoice(input)
		if voice == nil || mapping[i] < 0 || target[mapping[i]].textIndex < 0 {
			continue
		}
		to := target[mapping[i]]
		// Scope the association to the destination turn. Codex can expose
		// different item IDs in app-server history and the on-disk rollout,
		// so retain a native item ID only when its history uses the same ID.
		record := storedVoiceRecord{voice: *voice, turnID: to.turn.ID,
			transcript: inputText(to.parts), digest: to.digest, occurrence: to.occurrence}
		if fork.Backend == chatmodel.BackendClaude {
			record.nativeID = to.id
		}
		if !to.opener {
			record.inputID = chatmodel.NewID()
		}
		records = append(records, record)
	}
	return records, nil
}

func inputVoice(input voiceInput) *chatmodel.VoiceMessage {
	for _, part := range input.parts {
		if part.Voice != nil && !part.Pending {
			return part.Voice
		}
	}
	return nil
}

func forkVoiceInputs(from, to []voiceInput, converted bool, nativeIDs ...map[string]string) []int {
	mapping := make([]int, len(from))
	for i := range mapping {
		mapping[i] = -1
	}
	unique := func(inputs []voiceInput, key func(voiceInput) string) map[string]int {
		out := map[string]int{}
		for i, input := range inputs {
			value := key(input)
			if value == "" {
				continue
			}
			if _, exists := out[value]; exists {
				out[value] = -1
			} else {
				out[value] = i
			}
		}
		return out
	}
	used := make([]bool, len(to))
	matchUnique := func(sourceKey, targetKey func(voiceInput) string, eligible func(int) bool) {
		target := unique(to, targetKey)
		for value, i := range unique(from, sourceKey) {
			if j, ok := target[value]; ok && i >= 0 && j >= 0 && mapping[i] < 0 && !used[j] && eligible(i) {
				mapping[i] = j
				used[j] = true
			}
		}
	}
	allowFallback := func(i int) bool {
		// 明确的原生重映射中，已知身份未命中表示未复制或无法确认，正文不能推翻身份。
		// Codex 不返回重映射，其历史可使用不同 item ID，保留原有的唯一正文回退。
		return converted || len(nativeIDs) == 0 || nativeIDs[0] == nil || from[i].nativeID == ""
	}
	if !converted && len(nativeIDs) > 0 {
		// 原生 fork 可用确认的输入和所属 turn 身份消歧，不依赖重复正文。
		// Codex 的 nil 映射在此阶段仅匹配两个 snapshot 中实际相同的原生身份。
		identity := func(input voiceInput, ids map[string]string) string {
			if input.turn == nil {
				return ""
			}
			turn, id := input.turn.NativeTurnID, input.nativeID
			if ids != nil {
				turn, id = ids[turn], ids[id]
			}
			if turn == "" || id == "" {
				return ""
			}
			return turn + "\x00" + id
		}
		matchUnique(func(input voiceInput) string { return identity(input, nativeIDs[0]) },
			func(input voiceInput) string { return identity(input, nil) }, func(int) bool { return true })
	}
	// If the full message sequences match, position disambiguates duplicate
	// prompts even when conversion changes which logical turns own them.
	if len(from) == len(to) && slices.EqualFunc(from, to, func(a, b voiceInput) bool {
		return a.digest == b.digest && a.digest != ""
	}) {
		for i := range mapping {
			if mapping[i] < 0 && !used[i] && allowFallback(i) {
				mapping[i] = i
				used[i] = true
			}
		}
		return mapping
	}
	// An old or compacted provider history may omit some inputs. Match only a
	// signature present once on both sides; don't slide a duplicate forward.
	digest := func(input voiceInput) string { return input.digest }
	matchUnique(digest, digest, allowFallback)
	if converted {
		// Conversion can drop provider-only attachments. Fall back only
		// when the text identifies exactly one input in each whole history.
		text := func(input voiceInput) string { return strings.TrimSpace(inputText(input.parts)) }
		matchUnique(text, text, allowFallback)
	}
	return mapping
}

func (s *Store) copyForkVoices(ctx context.Context, tx *sql.Tx, sourceID string, fork chatmodel.Session, records []storedVoiceRecord) error {
	if len(records) == 0 {
		return nil
	}
	root, err := s.openVoiceRoot(false)
	if errors.Is(err, errVoiceDirectoryMissing) {
		return nil // there are no files to copy, even if voice rows remain
	}
	if err != nil {
		return err
	}
	defer root.Close()
	for _, rec := range records {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := fs.ReadFile(root.FS(), sourceID+"/"+rec.voice.ID+".wav")
		if errors.Is(err, os.ErrNotExist) {
			// Older crashes could leave a recording row whose WAV was lost.
			// Do not expose a broken clone or fail to fork its text history.
			continue
		}
		if err != nil {
			return err
		}
		rec.voice.ID = chatmodel.NewID()
		if err := s.saveVoiceFile(fork.ID, rec.voice.ID, data); err != nil {
			return err
		}
		if err := saveVoiceRecord(tx, fork.ID, fork.UserID, rec); err != nil {
			return err
		}
	}
	return nil
}
