package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"spool/internal/asr"
)

var (
	errDesktopMeetingUnsupported   = errors.New("native meeting recording is not supported on this desktop build")
	errDesktopMeetingAuthorization = errors.New("meeting recording authorization is no longer available")
	errDesktopMeetingStorage       = errors.New("could not save the meeting recording locally")
	errDesktopMeetingLimit         = errors.New("meeting recording reached its local limit")
	errDesktopMeetingUnavailable   = errors.New("meeting recorder is unavailable")
)

const desktopMeetingMaxTitleBytes = 512

type desktopMeetingScope struct{ Server, Account, Project string }

// The host supplies a transport frozen to the exact scope using credentials
// held only in memory. All operations must honor cancellation and be safe to
// replay after an ambiguous acknowledgment.
type desktopMeetingTransport interface {
	Create(ctx context.Context, title, clientID string) (id string, err error)
	Upload(ctx context.Context, id string, seq int, offsetMs int64, wav []byte) error
	Finish(ctx context.Context, id string, lastSeq int, interrupted bool) error
}

type desktopMeetingAuthorizationCheck interface {
	Check(ctx context.Context) error
}

type desktopMeetingLoginContext interface {
	loginContext() context.Context
}

func desktopMeetingTransportLogin(transport desktopMeetingTransport) context.Context {
	if scoped, ok := transport.(desktopMeetingLoginContext); ok {
		return scoped.loginContext()
	}
	return context.Background()
}

type desktopMeetingState struct {
	ID          string `json:"id,omitempty"`
	Project     string `json:"project,omitempty"`
	Status      string `json:"status,omitempty"`
	Error       string `json:"error,omitempty"`
	ElapsedMS   int64  `json:"elapsed_ms"`
	UploadedMS  int64  `json:"uploaded_ms"`
	PendingMS   int64  `json:"pending_ms"`
	Waveform    []int  `json:"waveform,omitempty"`
	CanRetry    bool   `json:"can_retry"`
	CanDiscard  bool   `json:"can_discard,omitempty"`
	LocalID     string `json:"local_id,omitempty"`
	NeedsAttach bool   `json:"-"`
	Frozen      bool   `json:"-"`
}

// The source supplies mono signed 16-bit samples at desktopMeetingRate. Close
// must release the device and stop publishing; the controller drains any final
// buffered audio after Close. Source buffers must not be reused after sending.
type desktopMeetingMic interface {
	Samples() <-chan []int16
	Errors() <-chan error
	Close()
}

type desktopMeetingConfig struct {
	openMic                           func(context.Context) (desktopMeetingMic, error)
	chunkSamples                      int
	spoolLimit                        int64
	retryMin, retryMax, checkInterval time.Duration
}

func desktopMeetingDefaults() desktopMeetingConfig {
	c := desktopMeetingConfig{chunkSamples: desktopMeetingChunkSamples, spoolLimit: desktopMeetingSpoolLimit,
		retryMin: time.Second, retryMax: 30 * time.Second, checkInterval: 15 * time.Second}
	if desktopMeetingCaptureSupported() {
		c.openMic = openDesktopMeetingMic
	}
	return c
}

type desktopMeetingRecorder struct {
	mu        sync.Mutex // capture and upload share local state, never network calls or device open/close
	wg        sync.WaitGroup
	closeOnce sync.Once
	closeDone chan struct{}
	closed    bool
	root      *os.Root
	lock      *os.File
	config    desktopMeetingConfig
	sessions  []*desktopMeetingSession
	capture   *desktopMeetingCapture
	bytes     int64 // 已暂存或等待删除的数据占用的预算
}

type desktopMeetingSession struct {
	dir                     string
	manifest                desktopMeetingManifest
	chunks, garbage         []desktopMeetingChunk
	pendingMS               int64
	quarantinedBytes        int64 // recovered damaged spool; no uploadable chunks
	partial                 []int16
	waveform                desktopMeetingWaveform
	status                  string
	problem, networkProblem error
	storageBlocked          bool
	manifestReady           bool
	discarding              bool
	frozen                  bool
	binding                 *desktopMeetingBinding
}

type desktopMeetingCapture struct {
	session *desktopMeetingSession
	cancel  context.CancelFunc
	ready   chan error
	done    chan struct{}
}

func newDesktopMeetingRecorder(spoolRoot string) (*desktopMeetingRecorder, error) {
	return newDesktopMeetingRecorderWithConfig(spoolRoot, desktopMeetingDefaults())
}

func newDesktopMeetingRecorderWithConfig(spoolRoot string, config desktopMeetingConfig) (*desktopMeetingRecorder, error) {
	if spoolRoot == "" {
		return nil, errDesktopMeetingUnavailable
	}
	root, lock, err := desktopMeetingOpenSpool(spoolRoot)
	if err != nil {
		return nil, err
	}
	r := &desktopMeetingRecorder{root: root, lock: lock, config: config, closeDone: make(chan struct{})}
	if err := r.recoverSpools(); err != nil {
		lock.Close()
		root.Close()
		return nil, err
	}
	return r, nil
}

func desktopMeetingValidProject(project string) bool {
	return project != "" && len(project) <= 512 && strings.IndexFunc(project, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }) == -1
}

func (s desktopMeetingScope) valid(projectRequired bool) bool {
	return s.Server != "" && len(s.Server) <= 4096 && s.Account != "" && len(s.Account) <= 512 &&
		(!projectRequired && s.Project == "" || desktopMeetingValidProject(s.Project))
}

func (r *desktopMeetingRecorder) find(scope desktopMeetingScope) *desktopMeetingSession {
	for _, s := range r.sessions {
		if s.manifest.matches(scope) {
			return s
		}
	}
	return nil
}

func (r *desktopMeetingRecorder) canDiscard(s *desktopMeetingSession) bool {
	return s.status == "stopping" && (r.capture == nil || r.capture.session != s)
}

// 调用方持有 r.mu。
func (r *desktopMeetingRecorder) state(s *desktopMeetingSession) desktopMeetingState {
	if s == nil {
		return desktopMeetingState{}
	}
	pending := s.pendingMS + desktopMeetingSamplesMS(len(s.partial))
	state := desktopMeetingState{ID: s.manifest.ID, Project: s.manifest.Project, Status: s.status,
		ElapsedMS: s.manifest.AckMS + pending, UploadedMS: s.manifest.AckMS, PendingMS: pending,
		CanDiscard: r.canDiscard(s), NeedsAttach: s.binding == nil && s.status == "stopping" && s.manifestReady && !s.manifest.FailedStart && !s.discarding && !s.manifest.MissingChunk,
		Frozen: s.frozen || s.manifest.Rejected}
	if state.CanDiscard {
		state.LocalID = strings.TrimPrefix(s.dir, desktopMeetingDiscardPrefix)
	}
	if s.manifest.MissingChunk {
		state.Error = "A local meeting audio chunk is missing or damaged"
	} else if s.problem != nil {
		state.Error = s.problem.Error()
	} else if s.manifest.Rejected {
		state.Error = errDesktopMeetingRejected.Error()
	} else if s.networkProblem != nil {
		state.Error = s.networkProblem.Error()
	}
	state.CanRetry = s.status == "stopping" && s.manifestReady && !s.manifest.FailedStart && !s.discarding && !s.manifest.MissingChunk && state.Error != "" &&
		(r.capture == nil || r.capture.session != s)
	return state
}

func desktopMeetingSamplesMS(n int) int64 {
	if n == 0 {
		return 0
	}
	return max(1, int64(n)*1000/desktopMeetingRate)
}

func (r *desktopMeetingRecorder) snapshot(scope desktopMeetingScope) (desktopMeetingState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return desktopMeetingState{}, errDesktopMeetingUnavailable
	}
	if !scope.valid(false) {
		return desktopMeetingState{}, errDesktopMeetingAuthorization
	}
	s := r.find(scope)
	state := r.state(s)
	if s != nil && scope.Project != "" && (s.status == "recording" || s.status == "paused") {
		state.Waveform = s.waveform.snapshot()
	}
	return state, nil
}

func (r *desktopMeetingRecorder) start(ctx context.Context, scope desktopMeetingScope, transport desktopMeetingTransport, title string) (desktopMeetingState, error) {
	if err := ctx.Err(); err != nil {
		return desktopMeetingState{}, err
	}
	if r.config.openMic == nil {
		return desktopMeetingState{}, errDesktopMeetingUnsupported
	}
	if !scope.valid(true) || transport == nil {
		return desktopMeetingState{}, errDesktopMeetingAuthorization
	}
	title = strings.TrimSpace(title)
	if title == "" || len(title) > desktopMeetingMaxTitleBytes || !utf8.ValidString(title) || strings.ContainsAny(title, "\x00\r\n") {
		return desktopMeetingState{}, errors.New("invalid meeting title")
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return desktopMeetingState{}, errDesktopMeetingUnavailable
	}
	// 登录切换会先取消旧凭据，再在同一把锁下解绑。已排队的旧
	// 请求即使晚于解绑取得锁，也不能重新启动麦克风。
	if desktopMeetingTransportLogin(transport).Err() != nil {
		r.mu.Unlock()
		return desktopMeetingState{}, errDesktopMeetingAuthorization
	}
	account := desktopMeetingScope{Server: scope.Server, Account: scope.Account}
	if existing := r.find(account); existing != nil {
		var state desktopMeetingState
		if existing.manifest.matches(scope) {
			state = r.state(existing)
		}
		r.mu.Unlock()
		return state, errors.New("there is already a pending meeting recording for this account")
	}
	if r.capture != nil {
		r.mu.Unlock()
		return desktopMeetingState{}, errors.New("the microphone is already recording a meeting")
	}
	if len(r.sessions) >= desktopMeetingMaxSpools || !r.chunkFits() {
		r.mu.Unlock()
		return desktopMeetingState{}, errDesktopMeetingLimit
	}
	id, err := uuid.NewRandom()
	if err != nil {
		r.mu.Unlock()
		return desktopMeetingState{}, errDesktopMeetingStorage
	}
	dir := id.String()
	if err = desktopMeetingMakeSessionDir(r.root, dir); err != nil {
		r.mu.Unlock()
		return desktopMeetingState{}, errDesktopMeetingStorage
	}
	m := desktopMeetingManifest{Version: 1, Server: desktopMeetingKey(scope.Server), Account: desktopMeetingKey(scope.Account), Project: scope.Project, Title: title}
	s := &desktopMeetingSession{dir: dir, manifest: m, status: "starting"}
	r.sessions = append(r.sessions, s)
	c := r.beginCapture(ctx, s, transport)
	r.mu.Unlock()
	err = <-c.ready
	return r.stateAfterAction(scope, err)
}

func (r *desktopMeetingRecorder) stateAfterAction(scope desktopMeetingScope, err error) (desktopMeetingState, error) {
	state, snapshotErr := r.snapshot(scope)
	if err != nil {
		return state, err
	}
	return state, snapshotErr
}

func (r *desktopMeetingRecorder) action(ctx context.Context, scope desktopMeetingScope, action string) (desktopMeetingState, error) {
	return r.actionForLogin(ctx, context.Background(), scope, action, "")
}

func (r *desktopMeetingRecorder) actionForLogin(ctx, login context.Context, scope desktopMeetingScope, action, localID string) (desktopMeetingState, error) {
	if err := ctx.Err(); err != nil {
		return desktopMeetingState{}, err
	}
	if !scope.valid(action != "discard" || localID == "") {
		return desktopMeetingState{}, errDesktopMeetingAuthorization
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return desktopMeetingState{}, errDesktopMeetingUnavailable
	}
	if login.Err() != nil {
		return desktopMeetingState{}, errDesktopMeetingAuthorization
	}
	if err := ctx.Err(); err != nil {
		return desktopMeetingState{}, err
	}
	s := r.find(scope)
	if s == nil {
		return desktopMeetingState{}, nil
	}
	if action == "discard" {
		if !r.canDiscard(s) || localID != "" && localID != strings.TrimPrefix(s.dir, desktopMeetingDiscardPrefix) {
			return r.state(s), errors.New("this meeting recording cannot be discarded")
		}
		return r.discardLocalRecording(s)
	}
	if s.manifest.FailedStart || s.discarding || s.manifest.MissingChunk {
		return r.state(s), errDesktopMeetingStorage
	}
	switch action {
	case "pause":
		if s.status == "recording" {
			s.status = "paused"
			r.stopCapture(s)
		}
		if s.storageBlocked {
			return r.state(s), errDesktopMeetingStorage
		}
	case "resume":
		if s.status != "paused" || s.binding == nil || s.frozen {
			return r.state(s), errors.New("this meeting cannot resume")
		}
		if r.capture != nil {
			return r.state(s), errors.New("the microphone is already recording a meeting")
		}
		if !r.chunkFits() {
			return r.state(s), errDesktopMeetingLimit
		}
		s.status = "starting"
		s.problem = nil
		c := r.beginCapture(ctx, s, nil)
		r.mu.Unlock()
		err := <-c.ready
		r.mu.Lock()
		return r.state(r.find(scope)), err
	case "stop":
		r.stopMeeting(s, false, nil)
		if r.capture != nil && r.capture.session == s {
			r.stopCapture(s) // The capture goroutine seals after draining its tail.
		} else {
			r.sealStoppedMeeting(s)
		}
		if s.storageBlocked {
			return r.state(s), errDesktopMeetingStorage
		}
	case "retry":
		if s.binding == nil {
			return r.state(s), errDesktopMeetingAuthorization
		}
		if s.storageBlocked {
			if err := r.retryLocalStorage(s); err != nil {
				return r.state(s), err
			}
		}
		if s.manifest.Rejected {
			m := s.manifest
			m.Rejected = false
			if _, err := desktopMeetingWriteManifest(r.root, s.dir, m); err != nil {
				r.blockStorage(s)
				return r.state(s), errDesktopMeetingStorage
			}
			s.manifest = m
		}
		s.networkProblem = nil
		s.frozen = false
		s.binding.retry = true
		r.wake(s)
	default:
		return r.state(s), errors.New("unknown meeting recorder action")
	}
	return r.state(s), nil
}

// attach only accepts a transport for the exact durable binding. Automatic
// recovery never overrides a frozen session; only an explicit retry can do so.
func (r *desktopMeetingRecorder) attach(scope desktopMeetingScope, transport desktopMeetingTransport, automatic bool) (desktopMeetingState, error) {
	if !scope.valid(true) || transport == nil {
		return desktopMeetingState{}, errDesktopMeetingAuthorization
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return desktopMeetingState{}, errDesktopMeetingUnavailable
	}
	s := r.find(scope)
	if s == nil {
		return desktopMeetingState{}, nil
	}
	if desktopMeetingTransportLogin(transport).Err() != nil {
		return desktopMeetingState{}, errDesktopMeetingAuthorization
	}
	if s.binding == nil && s.manifestReady && !s.manifest.FailedStart && !s.discarding && !s.manifest.MissingChunk && (r.capture == nil || r.capture.session != s) &&
		(!automatic || s.status == "stopping" && !s.frozen && !s.manifest.Rejected) {
		r.bind(s, transport)
	}
	return r.state(s), nil
}

// detach is for credential invalidation / explicit local scope switches, never
// a window close. It releases the mic and cancels work against that login.
func (r *desktopMeetingRecorder) detach(scope desktopMeetingScope) {
	if !scope.valid(false) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	if s := r.find(scope); s != nil {
		r.detachSession(s)
		r.stopCapture(s)
	}
}

func (r *desktopMeetingRecorder) detachServer(server string) {
	if server == "" {
		return
	}
	key := desktopMeetingKey(server)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	for _, s := range r.sessions {
		if s.manifest.Server == key {
			r.detachSession(s)
		}
	}
	if c := r.capture; c != nil && c.session.manifest.Server == key {
		c.cancel()
	}
}

func (r *desktopMeetingRecorder) detachSession(s *desktopMeetingSession) {
	r.unbind(s)
	s.networkProblem = errDesktopMeetingAuthorization
	r.stopMeeting(s, true, nil)
}

func (r *desktopMeetingRecorder) beginShutdown() <-chan struct{} {
	r.closeOnce.Do(func() {
		go func() {
			defer close(r.closeDone)
			r.mu.Lock()
			r.closed = true
			if r.capture != nil {
				r.capture.cancel()
			}
			// 退出不等待远端确认。先解绑，再把本地尾段写入 spool，
			// 后续由原账号凭据继续上传。正在正常停止的录音仍可正常封存。
			for _, s := range r.sessions {
				r.unbind(s)
				if s.status != "stopping" {
					r.stopMeeting(s, true, nil)
				}
			}
			r.mu.Unlock()
			r.wg.Wait()
			_ = r.root.Close()
			_ = r.lock.Close()
		}()
	})
	return r.closeDone
}

func (r *desktopMeetingRecorder) shutdown() { <-r.beginShutdown() }

func (r *desktopMeetingRecorder) beginCapture(startup context.Context, s *desktopMeetingSession, transport desktopMeetingTransport) *desktopMeetingCapture {
	ctx, cancel := context.WithCancel(context.Background())
	// 原生设备打开期间跟随控制请求。成功接管后，由宿主继续持有录音。
	stopStartup := context.AfterFunc(startup, cancel)
	login := desktopMeetingTransportLogin(transport)
	if transport == nil && s.binding != nil {
		login = desktopMeetingTransportLogin(s.binding.transport)
	}
	stopLogin := context.AfterFunc(login, cancel)
	c := &desktopMeetingCapture{session: s, cancel: cancel, ready: make(chan error, 1), done: make(chan struct{})}
	r.capture = c
	r.wg.Add(1)
	go func() {
		defer stopLogin()
		r.runCapture(ctx, startup, stopStartup, c, transport)
	}()
	return c
}

// Requires mu on entry and return. The capture goroutine may take the mutex
// while closing/draining, so the waiter must not hold it.
func (r *desktopMeetingRecorder) stopCapture(s *desktopMeetingSession) {
	if c := r.capture; c != nil && c.session == s {
		c.cancel()
		r.mu.Unlock()
		<-c.done
		r.mu.Lock()
	}
}

func (r *desktopMeetingRecorder) runCapture(ctx, startup context.Context, stopStartup func() bool, c *desktopMeetingCapture, transport desktopMeetingTransport) {
	defer r.wg.Done()
	defer close(c.done)
	defer c.cancel()
	defer stopStartup()
	s := c.session
	var mic desktopMeetingMic
	var err error
	if transport != nil {
		_, err = (desktopMeetingRequest{kind: "check"}).send(ctx, transport)
		if err != nil && !errors.Is(err, errDesktopMeetingAuthorization) {
			err = errDesktopMeetingPreflight
		}
	}
	if err == nil {
		err = startup.Err()
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		mic, err = r.config.openMic(ctx)
	}
	r.mu.Lock()
	if err == nil && ctx.Err() == nil && startup.Err() == nil && transport != nil {
		s.manifestReady, err = desktopMeetingWriteManifest(r.root, s.dir, s.manifest)
		if err == nil {
			err = desktopMeetingSyncDir(r.root, ".")
		}
		if err != nil {
			err = errDesktopMeetingStorage
		}
	}
	if err == nil {
		// 在回报成功前解除请求取消；超时和成功不能同时接管设备。
		if !stopStartup() || startup.Err() != nil {
			err = startup.Err()
		} else {
			err = ctx.Err()
		}
	}
	if err != nil {
		if mic != nil {
			r.mu.Unlock()
			mic.Close()
			r.mu.Lock()
		}
		r.capture = nil
		if transport != nil {
			// 未开始采集的目录绝不能被重新绑定或创建空白服务器会议。
			// 清理受阻时保留可丢弃的状态，而不是卡在 starting。
			s.manifest.FailedStart, s.manifest.Stopping = true, true
			s.status = "stopping"
			if _, cleanupErr := r.discardLocalRecording(s); cleanupErr != nil {
				if !s.discarding {
					r.persistMeetingStop(s)
				}
				err = cleanupErr
			}
		} else if s.status == "starting" {
			s.status = "paused"
			s.problem = err
		} else {
			// Stop may have canceled a resume before it accepted any PCM.
			r.sealStoppedMeeting(s)
			r.wake(s)
		}
		r.mu.Unlock()
		if startup.Err() != nil {
			err = startup.Err()
		}
		c.ready <- err
		return
	}
	s.status = "recording"
	if transport != nil {
		r.bind(s, transport)
	}
	r.mu.Unlock()
	c.ready <- nil
	failure := r.collectPCM(ctx, s, mic)
	mic.Close()
	r.mu.Lock()
	defer r.mu.Unlock()
	// Save all PCM delivered before Close, even when the source raised an
	// error, unless we have already stopped because of a storage limit.
	samples := mic.Samples()
	for !s.storageBlocked && !errors.Is(failure, errDesktopMeetingLimit) {
		select {
		case pcm, ok := <-samples:
			if ok {
				if err := r.addSamples(s, pcm); err != nil {
					failure = err
					break
				}
				continue
			}
		default:
		}
		break
	}
	if failure == nil {
		select {
		case failure = <-mic.Errors():
		default:
		}
	}
	if !s.storageBlocked {
		if err := r.flush(s); err != nil {
			failure = err
			r.blockStorage(s)
		}
	}
	r.capture = nil
	if failure != nil {
		r.stopMeeting(s, true, failure)
	} else {
		r.sealStoppedMeeting(s)
	}
	r.wake(s)
}

func (r *desktopMeetingRecorder) collectPCM(ctx context.Context, s *desktopMeetingSession, mic desktopMeetingMic) error {
	micErrors := mic.Errors()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err, ok := <-micErrors:
			if !ok {
				micErrors = nil
				continue
			}
			if err != nil {
				return err
			}
		case pcm, ok := <-mic.Samples():
			if !ok {
				// A native error can be ready alongside EOF. Preserve it rather
				// than losing the reason the device stopped.
				select {
				case err := <-micErrors:
					if err != nil {
						return err
					}
				default:
				}
				if ctx.Err() != nil {
					return nil // A source may close its channels in response to cancellation.
				}
				return errors.New("the microphone stopped supplying audio")
			}
			r.mu.Lock()
			err := r.addSamples(s, pcm)
			r.mu.Unlock()
			if err != nil {
				return err
			}
		}
	}
}

func (r *desktopMeetingRecorder) chunkFits() bool {
	return r.bytes+44+2*int64(r.config.chunkSamples) <= r.config.spoolLimit
}

func (r *desktopMeetingRecorder) addSamples(s *desktopMeetingSession, pcm []int16) error {
	for len(pcm) > 0 {
		remainingMS := desktopMeetingMaxMS - s.manifest.AckMS - s.pendingMS
		chunkSamples := int(min(int64(r.config.chunkSamples), remainingMS*desktopMeetingRate/1000))
		if !r.chunkFits() || s.manifest.AckSeq+len(s.chunks) >= desktopMeetingMaxSeq || chunkSamples <= 0 {
			return errDesktopMeetingLimit
		}
		if s.partial == nil {
			s.partial = make([]int16, 0, r.config.chunkSamples)
		}
		n := min(len(pcm), chunkSamples-len(s.partial))
		s.partial = append(s.partial, pcm[:n]...)
		s.waveform.append(pcm[:n])
		pcm = pcm[n:]
		if len(s.partial) == chunkSamples {
			if err := r.flush(s); err != nil {
				r.blockStorage(s)
				return err
			}
			r.wake(s)
		}
	}
	return nil
}

func (r *desktopMeetingRecorder) flush(s *desktopMeetingSession) error {
	if len(s.partial) == 0 {
		return nil
	}
	c := desktopMeetingChunk{seq: s.manifest.AckSeq + len(s.chunks) + 1, ms: desktopMeetingSamplesMS(len(s.partial)), size: 44 + 2*int64(len(s.partial))}
	if r.bytes+c.size > r.config.spoolLimit {
		return errDesktopMeetingLimit
	}
	wav := asr.EncodePCM16WAV(s.partial, desktopMeetingRate)
	committed, err := desktopMeetingAtomicWrite(r.root, s.dir+"/"+c.filename(), wav)
	if committed {
		s.chunks = append(s.chunks, c)
		s.pendingMS += c.ms
		r.bytes += c.size
		s.partial = s.partial[:0]
	}
	if err != nil {
		return errDesktopMeetingStorage
	}
	return nil
}

func (r *desktopMeetingRecorder) blockStorage(s *desktopMeetingSession) {
	s.storageBlocked = true
	s.problem = errDesktopMeetingStorage
}

func (r *desktopMeetingRecorder) stopMeeting(s *desktopMeetingSession, interrupted bool, problem error) {
	if problem != nil && !s.storageBlocked {
		s.problem = problem
	}
	s.status = "stopping"
	s.manifest.Stopping = true
	if interrupted && !s.manifest.Interrupted && !s.manifest.Sealed && !s.manifest.FinishIssued {
		s.manifest.Interrupted = true
		r.persistMeetingStop(s)
	}
	r.wake(s)
}

// A Stop request is only an intent until the microphone has closed and all of
// its tail audio has been saved. Upload acknowledgments can meanwhile persist
// Stopping, so recovery must not use Stopping alone as proof of a normal end.
func (r *desktopMeetingRecorder) sealStoppedMeeting(s *desktopMeetingSession) {
	m := &s.manifest
	if !m.Stopping || m.Interrupted || m.Sealed || m.FinishIssued || !s.manifestReady || s.storageBlocked ||
		(r.capture != nil && r.capture.session == s) || len(s.partial) != 0 {
		return
	}
	m.Sealed = true
	r.persistMeetingStop(s)
	r.wake(s)
}

func (r *desktopMeetingRecorder) persistMeetingStop(s *desktopMeetingSession) {
	if s.manifestReady {
		if _, err := desktopMeetingWriteManifest(r.root, s.dir, s.manifest); err != nil {
			r.blockStorage(s)
		}
	}
}

func (r *desktopMeetingRecorder) removeSession(s *desktopMeetingSession) {
	for i, v := range r.sessions {
		if s == v {
			r.sessions = append(r.sessions[:i], r.sessions[i+1:]...)
			return
		}
	}
}
