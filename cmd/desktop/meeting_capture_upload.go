package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

var (
	errDesktopMeetingOffline   = errors.New("meeting upload is pending; retrying when the server is available")
	errDesktopMeetingPreflight = errors.New("could not verify that the meeting server is ready to record")
	errDesktopMeetingRejected  = errors.New("The server rejected this meeting recording")
)

type desktopMeetingBinding struct {
	transport desktopMeetingTransport
	ctx       context.Context
	cancel    context.CancelFunc
	wake      chan struct{}
	retry     bool // guarded by recorder.mu
}

func (r *desktopMeetingRecorder) bind(s *desktopMeetingSession, transport desktopMeetingTransport) {
	ctx, cancel := context.WithCancel(desktopMeetingTransportLogin(transport))
	b := &desktopMeetingBinding{transport: transport, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1)}
	s.binding = b
	r.wg.Add(1)
	go r.uploadLoop(s, b)
}

func (r *desktopMeetingRecorder) unbind(s *desktopMeetingSession) {
	if s.binding != nil {
		s.binding.cancel()
		s.binding = nil
	}
}

func (r *desktopMeetingRecorder) wake(s *desktopMeetingSession) {
	if s.binding == nil {
		return
	}
	select {
	case s.binding.wake <- struct{}{}:
	default:
	}
}

type desktopMeetingCheckExisting interface {
	CheckMeeting(ctx context.Context, id string) error
}

func desktopMeetingCheck(ctx context.Context, transport desktopMeetingTransport, id string) error {
	if existing, ok := transport.(desktopMeetingCheckExisting); ok && id != "" {
		return existing.CheckMeeting(ctx, id)
	}
	if checker, ok := transport.(desktopMeetingAuthorizationCheck); ok {
		return checker.Check(ctx)
	}
	return nil
}

const desktopMeetingRequestTimeout = 12 * time.Second

type desktopMeetingRequest struct {
	kind                string
	title, clientID, id string
	seq                 int
	offset              int64
	interrupted         bool
	wav                 []byte
}

func (req desktopMeetingRequest) send(ctx context.Context, transport desktopMeetingTransport) (string, error) {
	timeout := desktopMeetingRequestTimeout
	if req.kind == "upload" {
		timeout = desktopMeetingUploadTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	switch req.kind {
	case "check":
		return "", desktopMeetingCheck(ctx, transport, req.id)
	case "create":
		return transport.Create(ctx, req.title, req.clientID)
	case "upload":
		return "", transport.Upload(ctx, req.id, req.seq, req.offset, req.wav)
	case "finish":
		return "", transport.Finish(ctx, req.id, req.seq, req.interrupted)
	default:
		panic("invalid meeting upload operation")
	}
}

// Called with mu held; reading a bounded, private local file does not wait on
// the network. There is exactly one uploader for each credential attachment.
func (r *desktopMeetingRecorder) nextMeetingRequest(s *desktopMeetingSession) desktopMeetingRequest {
	if s.storageBlocked {
		return desktopMeetingRequest{}
	}
	m := s.manifest
	if m.Finished {
		r.removeFinished(s)
		return desktopMeetingRequest{}
	}
	if m.ID == "" {
		return desktopMeetingRequest{kind: "create", title: m.Title, clientID: s.dir}
	}
	if len(s.chunks) > 0 {
		chunk := s.chunks[0]
		wav, err := desktopMeetingReadFile(r.root, filepath.Join(s.dir, chunk.filename()), desktopMeetingChunkBytes)
		if err != nil || int64(len(wav)) != chunk.size {
			r.blockStorage(s)
			if errors.Is(err, os.ErrNotExist) || err == nil {
				s.manifest.MissingChunk = true
			}
			r.stopMeeting(s, true, nil)
			r.stopCapture(s)
			if s.manifest.MissingChunk {
				r.persistMeetingStop(s)
				r.unbind(s)
			}
			return desktopMeetingRequest{}
		}
		return desktopMeetingRequest{kind: "upload", id: m.ID, seq: chunk.seq, offset: m.AckMS, wav: wav}
	}
	if !(m.Sealed || m.Interrupted || m.FinishIssued) || (r.capture != nil && r.capture.session == s) || len(s.partial) > 0 {
		return desktopMeetingRequest{}
	}
	if !m.FinishIssued {
		m.FinishIssued = true
		if _, err := desktopMeetingWriteManifest(r.root, s.dir, m); err != nil {
			r.blockStorage(s)
			return desktopMeetingRequest{}
		}
		s.manifest = m
	}
	return desktopMeetingRequest{kind: "finish", id: m.ID, seq: m.AckSeq, interrupted: m.Interrupted}
}

func (r *desktopMeetingRecorder) uploadLoop(s *desktopMeetingSession, b *desktopMeetingBinding) {
	defer r.wg.Done()
	retryDelay := r.config.retryMin
	checkAt := time.Now()
	var retryAt time.Time
	for {
		r.mu.Lock()
		if s.binding != b || r.closed || b.ctx.Err() != nil {
			r.mu.Unlock()
			return
		}
		now := time.Now()
		req := desktopMeetingRequest{}
		var deadline time.Time
		if b.retry {
			b.retry = false
			retryAt = time.Time{}
			retryDelay = r.config.retryMin
			checkAt = now
		}
		if !s.frozen && !s.manifest.Rejected {
			if !now.Before(checkAt) {
				req = desktopMeetingRequest{kind: "check", id: s.manifest.ID}
			} else if !now.Before(retryAt) {
				req = r.nextMeetingRequest(s)
			}
			deadline = checkAt
			if now.Before(retryAt) && retryAt.Before(deadline) {
				deadline = retryAt
			}
		}
		r.mu.Unlock()
		if req.kind == "" {
			var timer *time.Timer
			var timeout <-chan time.Time
			if !deadline.IsZero() {
				timer = time.NewTimer(time.Until(deadline))
				timeout = timer.C
			}
			select {
			case <-b.ctx.Done():
				if timer != nil {
					timer.Stop()
				}
				return
			case <-b.wake:
			case <-timeout:
			}
			if timer != nil {
				timer.Stop()
			}
			continue
		}
		id, err := req.send(b.ctx, b.transport)
		r.mu.Lock()
		if s.binding != b || r.closed || b.ctx.Err() != nil {
			r.mu.Unlock()
			return
		}
		if errors.Is(err, errDesktopMeetingRejected) {
			r.unbind(s)
			s.manifest.Rejected = true
			s.status, s.manifest.Stopping = "stopping", true
			if !s.manifest.Sealed && !s.manifest.FinishIssued {
				s.manifest.Interrupted = true
			}
			// 不改变已封存或已发出的 Finish，但始终保存拒收标记。
			r.stopCapture(s)
			r.persistMeetingStop(s)
			r.mu.Unlock()
			return
		}
		if errors.Is(err, errDesktopMeetingAuthorization) {
			r.unbind(s)
			s.frozen = true
			s.networkProblem = errDesktopMeetingAuthorization
			r.stopMeeting(s, true, nil)
			r.stopCapture(s)
			r.mu.Unlock()
			return
		}
		if req.kind == "check" {
			checkAt = time.Now().Add(r.config.checkInterval)
		}
		if err == nil && req.kind == "create" && (id == "" || len(id) > 512) {
			err = errDesktopMeetingOffline
		}
		if err != nil {
			s.networkProblem = errDesktopMeetingOffline
			if req.kind != "check" {
				retryAt = time.Now().Add(retryDelay)
				retryDelay = min(2*retryDelay, r.config.retryMax)
			}
		} else if req.kind == "check" {
			if retryAt.IsZero() {
				s.networkProblem = nil
			}
		} else {
			s.networkProblem = nil
			retryDelay = r.config.retryMin
			retryAt = time.Time{}
			r.acceptMeetingResponse(s, req, id)
		}
		r.mu.Unlock()
	}
}

func (r *desktopMeetingRecorder) acceptMeetingResponse(s *desktopMeetingSession, req desktopMeetingRequest, id string) {
	m := s.manifest
	switch req.kind {
	case "create":
		m.ID = id
	case "upload":
		m.AckSeq = req.seq
		m.AckMS += s.chunks[0].ms
	case "finish":
		m.Finished = true
	}
	if _, err := desktopMeetingWriteManifest(r.root, s.dir, m); err != nil {
		r.blockStorage(s)
		r.stopMeeting(s, true, nil)
		r.stopCapture(s)
		return
	}
	s.manifest = m
	if req.kind == "upload" {
		// The durable ack is already published; a crash after unlink will never
		// cause us to reuse a sequence or reset the timeline offset.
		chunk := s.chunks[0]
		s.chunks = s.chunks[1:]
		s.pendingMS -= chunk.ms
		path := filepath.Join(s.dir, chunk.filename())
		if err := r.root.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.garbage = append(s.garbage, chunk)
			r.blockStorage(s)
			r.stopMeeting(s, true, nil)
			r.stopCapture(s)
			return
		}
		r.bytes -= chunk.size
	}
	if req.kind == "finish" {
		r.removeFinished(s)
	}
}

// 只移除本地副本。先把目录原子改名，进程在删除途中退出也不会
// 恢复或上传部分已删除的录音；未删掉的文件仍计入本地限额。
func (r *desktopMeetingRecorder) discardLocalRecording(s *desktopMeetingSession) (desktopMeetingState, error) {
	r.unbind(s)
	if !s.discarding {
		target := desktopMeetingDiscardPrefix + s.dir
		if err := r.root.Rename(s.dir, target); err != nil && !errors.Is(err, os.ErrNotExist) {
			r.blockStorage(s)
			return r.state(s), errDesktopMeetingStorage
		}
		s.dir, s.discarding = target, true
	}
	if err := desktopMeetingSyncDir(r.root, "."); err != nil {
		r.blockStorage(s)
		return r.state(s), errDesktopMeetingStorage
	}
	if err := desktopMeetingRemoveDiscarded(r.root, s.dir); err != nil {
		if s.quarantinedBytes > 0 {
			// A partial discard may have removed some files. Keep charging
			// the remaining files, or the full budget if inspection fails.
			remaining, _ := desktopMeetingRemainingBytes(r.root, s.dir, r.config.spoolLimit)
			r.bytes += remaining - s.quarantinedBytes
			s.quarantinedBytes = remaining
		}
		r.blockStorage(s)
		return r.state(s), errDesktopMeetingStorage
	}
	r.bytes -= s.quarantinedBytes
	for _, chunk := range s.chunks {
		r.bytes -= chunk.size
	}
	for _, chunk := range s.garbage {
		r.bytes -= chunk.size
	}
	r.removeSession(s)
	return desktopMeetingState{}, nil
}

func (r *desktopMeetingRecorder) removeFinished(s *desktopMeetingSession) {
	if err := r.root.RemoveAll(s.dir); err != nil {
		r.blockStorage(s)
		return
	}
	r.unbind(s)
	r.removeSession(s)
}

func (r *desktopMeetingRecorder) retryLocalStorage(s *desktopMeetingSession) error {
	for len(s.garbage) > 0 {
		chunk := s.garbage[0]
		if err := r.root.Remove(filepath.Join(s.dir, chunk.filename())); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errDesktopMeetingStorage
		}
		r.bytes -= chunk.size
		s.garbage = s.garbage[1:]
	}
	if err := r.flush(s); err != nil {
		return err
	}
	if _, err := desktopMeetingWriteManifest(r.root, s.dir, s.manifest); err != nil {
		return errDesktopMeetingStorage
	}
	s.storageBlocked = false
	s.problem = nil
	return nil
}
