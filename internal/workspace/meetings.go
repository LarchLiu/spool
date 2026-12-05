package workspace

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"spool/internal/asr"
	chatmodel "spool/internal/model"
)

func (a *App) handleProjectMeetings(w http.ResponseWriter, r *http.Request, identity authIdentity, project Project, parts []string) {
	user := identity.User.ID
	ctx := r.Context()
	if len(parts) == 0 {
		switch r.Method {
		case http.MethodGet:
			collection, err := a.store.listMeetings(ctx, user, project.ID)
			collection.CanRecord = collection.CanManageRecordings && a.meetingASRAvailable()
			meetingResponse(w, collection, http.StatusOK, err)
		case http.MethodPost:
			var input meetingCreate
			if !decodeJSONLimit(w, r, &input, 4096) {
				return
			}
			input.Title, input.Device = strings.TrimSpace(input.Title), strings.TrimSpace(input.Device)
			if !validMeetingLabel(input.Title, 512) || !validMeetingLabel(input.Device, 128) || !validMeetingKey(input.ClientID) {
				apiError(w, http.StatusBadRequest, "A meeting requires a title, device, and client ID")
				return
			}
			detail, created, err := a.store.createMeeting(ctx, user, project.ID, input, a.meetingASRAvailable())
			status := http.StatusOK
			if created {
				status = http.StatusCreated
			}
			a.meetingDetailResponse(w, user, project.ID, detail, status, err)
		default:
			meetingMethodNotAllowed(w, "GET, POST")
		}
		return
	}
	id := parts[0]
	if !chatmodel.ValidID(id) {
		meetingError(w, sql.ErrNoRows)
		return
	}
	switch {
	case len(parts) == 1:
		switch r.Method {
		case http.MethodHead:
			if err := a.store.checkMeetingUpload(ctx, user, project.ID, id); err != nil {
				meetingError(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet:
			a.readMeetingDetail(w, r, user, project.ID, id)
		case http.MethodPatch:
			var input meetingPatch
			if !decodeJSONLimit(w, r, &input, 4096) {
				return
			}
			if !validateMeetingPatch(&input) {
				apiError(w, http.StatusBadRequest, "Invalid meeting edit")
				return
			}
			detail, err := a.store.patchMeeting(ctx, user, project.ID, id, input)
			a.meetingDetailResponse(w, user, project.ID, detail, http.StatusOK, err)
		default:
			meetingMethodNotAllowed(w, "GET, HEAD, PATCH")
		}
	case len(parts) == 2 && parts[1] == "finish":
		if r.Method != http.MethodPost {
			meetingMethodNotAllowed(w, "POST")
			return
		}
		var input meetingFinish
		if !decodeJSONLimit(w, r, &input, 4096) {
			return
		}
		if input.LastSeq == nil || *input.LastSeq < 0 || *input.LastSeq > meetingMaxSeq {
			apiError(w, http.StatusBadRequest, "Invalid last meeting chunk sequence")
			return
		}
		summary, err := a.store.finishMeeting(ctx, user, project.ID, id, input)
		meetingResponse(w, summary, http.StatusOK, err)
	case len(parts) == 2 && parts[1] == "chunks":
		switch r.Method {
		case http.MethodPost:
			a.uploadMeetingChunk(w, r, user, project.ID, id)
		case http.MethodGet:
			if a.readMeetingChanges(w, r, user, project.ID, id, "chunks") {
				return
			}
			after := 0
			if raw := r.URL.Query().Get("after"); raw != "" {
				var ok bool
				after, ok = meetingNumber(raw, 1, meetingMaxSeq)
				if !ok {
					apiError(w, http.StatusBadRequest, "Invalid meeting chunk cursor")
					return
				}
			}
			page, err := meetingPage(ctx, a.store, user, project.ID, id, func(tx *sql.Tx, _ meetingRow) (meetingChunkPage, error) {
				return readMeetingChunkPage(ctx, tx, id, after)
			})
			meetingResponse(w, page, http.StatusOK, err)
		default:
			meetingMethodNotAllowed(w, "GET, POST")
		}
	case len(parts) == 2 && parts[1] == "segments":
		if r.Method != http.MethodGet {
			meetingMethodNotAllowed(w, "GET")
			return
		}
		if a.readMeetingChanges(w, r, user, project.ID, id, "segments") {
			return
		}
		after, ok := parseMeetingSegmentCursor(r.URL.Query().Get("after"))
		if !ok {
			apiError(w, http.StatusBadRequest, "Invalid meeting segment cursor")
			return
		}
		page, err := meetingPage(ctx, a.store, user, project.ID, id, func(tx *sql.Tx, _ meetingRow) (meetingSegmentPage, error) {
			return readMeetingSegmentPage(ctx, tx, id, after)
		})
		meetingResponse(w, page, http.StatusOK, err)
	case len(parts) == 3 && parts[1] == "audio":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			meetingMethodNotAllowed(w, "GET, HEAD")
			return
		}
		seq, ok := meetingNumber(parts[2], 1, meetingMaxSeq)
		if !ok {
			meetingError(w, sql.ErrNoRows)
			return
		}
		wav, err := a.store.meetingAudio(ctx, user, project.ID, id, seq)
		if err != nil {
			if errors.Is(err, errMeetingInvalidAudio) {
				// 客户端只跳过明确损坏或已丢失的单片。重传可能修好它，不缓存 410。
				w.Header().Set("Cache-Control", "no-store")
				apiError(w, http.StatusGone, errMeetingInvalidAudio.Error())
			} else {
				meetingError(w, err)
			}
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		http.ServeContent(w, r, "meeting.wav", time.Time{}, bytes.NewReader(wav))
	default:
		meetingError(w, sql.ErrNoRows)
	}
}

// At 256 kbit/s the full 2 MiB body takes about 66 seconds. Native clients
// allow 90 seconds total to leave time for connection setup and the response.
const meetingUploadReadTimeout = 75 * time.Second

func (a *App) uploadMeetingChunk(w http.ResponseWriter, r *http.Request, user, projectID, id string) {
	ctx := r.Context()
	// Authorize before reading audio, then recheck during the write in case
	// membership or ownership changed while the upload was in flight.
	if err := a.store.checkMeetingUpload(ctx, user, projectID, id); err != nil {
		meetingError(w, err)
		return
	}
	query := r.URL.Query()
	seq, seqOK := meetingNumber(query.Get("seq"), 1, meetingMaxSeq)
	offset, offsetOK := meetingNumber(query.Get("offset_ms"), 0, meetingMaxDurationMs-1)
	if !seqOK || !offsetOK || len(query["seq"]) != 1 || len(query["offset_ms"]) != 1 || (seq == 1 && offset != 0) {
		apiError(w, http.StatusBadRequest, "Invalid meeting chunk sequence or offset")
		return
	}
	if value := r.Header.Get("Content-Type"); value != "" {
		kind, _, err := mime.ParseMediaType(value)
		if err != nil || (kind != "audio/wav" && kind != "audio/x-wav" && kind != "audio/wave" && kind != "application/octet-stream") {
			apiError(w, http.StatusUnsupportedMediaType, "A meeting chunk must be raw WAV audio")
			return
		}
	}
	if r.ContentLength > meetingMaxChunkBytes {
		apiError(w, http.StatusRequestEntityTooLarge, "Meeting chunk exceeds 2 MB")
		return
	}
	// Extend only the authorized, size-limited audio request, not the
	// ingress-wide 30-second read timeout for other routes.
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(meetingUploadReadTimeout))
	wav, err := io.ReadAll(http.MaxBytesReader(w, r.Body, meetingMaxChunkBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			apiError(w, http.StatusRequestEntityTooLarge, "Meeting chunk exceeds 2 MB")
		} else {
			// Timeouts and interrupted reads do not imply an invalid WAV.
			// Native uploaders keep the local chunk and retry on 408.
			if r.ProtoMajor == 1 {
				w.Header().Set("Connection", "close")
			}
			apiError(w, http.StatusRequestTimeout, "Could not read meeting audio")
		}
		return
	}
	_ = controller.SetReadDeadline(time.Time{})
	info, err := asr.ParseWAV(wav)
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(wav)-info.DataSize > meetingMaxWAVOverhead {
		apiError(w, http.StatusBadRequest, "Meeting WAV metadata exceeds the allowed size")
		return
	}
	if info.DataSize > meetingMaxChunkMs*asr.RequiredSampleRate/1000*2 || offset+info.DurationMs > meetingMaxDurationMs {
		apiError(w, http.StatusBadRequest, "Meeting chunk exceeds the allowed duration")
		return
	}
	chunk := meetingChunk{Seq: seq, OffsetMs: offset, DurationMs: info.DurationMs}
	err = a.store.addMeetingChunk(ctx, user, projectID, id, chunk, wav)
	meetingResponse(w, chunk, http.StatusOK, err)
}

func (a *App) meetingASRAvailable() bool {
	return a.asr != nil && a.asr.SegmentsAvailable()
}

func meetingNumber(s string, lo, hi int) (int, bool) {
	if len(s) == 0 || len(s) > 9 {
		return 0, false
	}
	for _, ch := range s {
		if ch < '0' || ch > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && lo <= n && n <= hi
}

func validateMeetingPatch(p *meetingPatch) bool {
	if p.Title == nil && p.SpeakerID == nil && p.SegmentID == nil {
		return false
	}
	if (p.SpeakerID == nil) != (p.SpeakerName == nil) || (p.SegmentID == nil) != (p.SegmentSpeaker == nil) {
		return false
	}
	if p.Title != nil {
		*p.Title = strings.TrimSpace(*p.Title)
		if !validMeetingLabel(*p.Title, 512) {
			return false
		}
	}
	if p.SpeakerID != nil {
		*p.SpeakerName = strings.TrimSpace(*p.SpeakerName)
		if !validMeetingKey(*p.SpeakerID) || !validMeetingLabel(*p.SpeakerName, 128) {
			return false
		}
	}
	return p.SegmentID == nil || (chatmodel.ValidID(*p.SegmentID) && (*p.SegmentSpeaker == "" || validMeetingKey(*p.SegmentSpeaker)))
}

func meetingMethodNotAllowed(w http.ResponseWriter, methods string) {
	w.Header().Set("Allow", methods)
	apiError(w, http.StatusMethodNotAllowed, "Unsupported meeting method")
}

func (a *App) meetingDetailResponse(w http.ResponseWriter, user, projectID string, detail meetingDetail, status int, err error) {
	if err == nil {
		if _, ok := a.store.readableMeetingNotesChat(user, projectID, detail.NotesChatID); !ok {
			detail.NotesChatID = ""
		}
	}
	meetingResponse(w, detail, status, err)
}

func meetingResponse(w http.ResponseWriter, payload any, status int, err error) {
	if err != nil {
		meetingError(w, err)
		return
	}
	apiJSON(w, status, payload)
}

func meetingError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		apiError(w, http.StatusNotFound, "Meeting is unavailable")
	case errors.Is(err, errMeetingForbidden):
		apiError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, errMeetingClosed), errors.Is(err, errMeetingChunk), errors.Is(err, errMeetingFinish):
		apiError(w, http.StatusConflict, err.Error())
	case errors.Is(err, errMeetingSpeaker):
		apiError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, errMeetingAudioUnavailable):
		w.Header().Set("Cache-Control", "no-store")
		log.Printf("event=meeting_audio_unavailable reason=%s", meetingAudioFailureKind(err))
		apiError(w, http.StatusServiceUnavailable, errMeetingAudioUnavailable.Error())
	case errors.Is(err, errMeetingASR):
		apiError(w, http.StatusServiceUnavailable, err.Error())
	default:
		log.Printf("event=meeting_store_failed error=%q", err)
		apiError(w, http.StatusInternalServerError, "Could not access meeting data")
	}
}
