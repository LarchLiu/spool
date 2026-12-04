//go:build linux && (amd64 || arm64)

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"
)

const (
	linuxMeetingPoll      = 20 * time.Millisecond
	linuxMeetingTimeout   = 5 * time.Second
	linuxMeetingMaxPCM    = 2 * desktopMeetingRate * 2 // two seconds of PCM16
	linuxMeetingQueueSize = 33                         // includes space for the tail at Close
)

func desktopMeetingCaptureSupported() bool { return true }

// Only pass explicit local UNIX endpoints to libpulse. Default libpulse
// discovery can try TCP/DNS (which may block even on its async API), SSH X11
// forwarding or daemon autospawn. Recording needs the user's local server.
func linuxMeetingPulseServer(getenv func(string) string, uid int) (string, error) {
	server := getenv("PULSE_SERVER")
	if server == "" {
		dir := getenv("PULSE_RUNTIME_PATH")
		if dir == "" {
			dir = getenv("XDG_RUNTIME_DIR")
			if dir == "" {
				dir = filepath.Join("/run/user", strconv.Itoa(uid))
			}
			dir = filepath.Join(dir, "pulse")
		}
		server = filepath.Join(dir, "native")
	}
	path := strings.TrimPrefix(server, "unix:")
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00 \t\r\n\v\f") {
		return "", errors.New("Linux microphone requires a local PulseAudio socket (PULSE_SERVER=unix:/absolute/path)")
	}
	return "unix:" + path, nil
}

type linuxMeetingPulseConn struct {
	a                 *linuxMeetingPulseAPI
	loop, ctx, stream uintptr
	sourceIndex       uint32
	sourceName        string
	sourceMonitor     bool
	moved, uncorked   bool
}

func (c *linuxMeetingPulseConn) close() {
	if c.ctx != 0 {
		// Disconnect cancels operations and unlinks streams; unlike a playback
		// drain, it does not wait for a server acknowledgement.
		c.a.contextDisconnect(c.ctx)
		linuxMeetingPulseOwners.Delete(c.ctx)
		if c.stream != 0 {
			c.a.streamUnref(c.stream)
		}
		c.a.contextUnref(c.ctx)
	}
	c.a.mainloopFree(c.loop)
}

func (c *linuxMeetingPulseConn) failure(message string) error {
	if errno := c.a.contextErrno(c.ctx); errno != 0 {
		return fmt.Errorf("%s: %s", message, c.a.strerror(errno))
	}
	return errors.New(message)
}

// Libpulse's ordered callbacks are dispatched by this goroutine only. No call
// blocks waiting for the server: iterate does a zero-timeout poll, and the Go
// select provides both pacing and cancellation.
func (c *linuxMeetingPulseConn) wait(ctx context.Context, action string, ready func() (bool, error)) error {
	tick := time.NewTicker(linuxMeetingPoll)
	defer tick.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%s: %w", action, err)
		}
		if c.a.mainloopIterate(c.loop, 0, nil) < 0 {
			return c.failure(action)
		}
		if ok, err := ready(); ok || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s: %w", action, ctx.Err())
		case <-tick.C:
		}
	}
}

func (c *linuxMeetingPulseConn) waitOperation(ctx context.Context, operation uintptr, action string) error {
	if operation == 0 {
		return c.failure(action)
	}
	defer c.a.operationUnref(operation)
	return c.wait(ctx, action, func() (bool, error) {
		if c.a.contextState(c.ctx) != linuxPulseContextReady {
			return false, c.failure(action)
		}
		return c.a.operationState(operation) != linuxPulseOperationRunning, nil
	})
}

func (c *linuxMeetingPulseConn) start(ctx context.Context, server, source string) error {
	const connect = "could not connect to PulseAudio or PipeWire audio"
	if c.a.contextConnect(c.ctx, server, linuxPulseContextNoAutospawn, 0) < 0 {
		return c.failure(connect)
	}
	if err := c.wait(ctx, connect, func() (bool, error) {
		switch state := c.a.contextState(c.ctx); {
		case state == linuxPulseContextReady:
			return true, nil
		case state > linuxPulseContextReady: // FAILED or TERMINATED
			return false, c.failure(connect)
		default:
			return false, nil
		}
	}); err != nil {
		return err
	}

	const lookup = "could not find the Linux microphone; choose an input device in sound settings"
	if err := c.waitOperation(ctx, c.a.contextSourceInfo(c.ctx, source, c.a.sourceCallback, 0), lookup); err != nil {
		return err
	}
	if c.sourceName == "" || c.sourceIndex == linuxPulseInvalidIndex {
		return c.failure(lookup)
	}
	if c.sourceMonitor || strings.HasSuffix(c.sourceName, ".monitor") {
		return errors.New("the Linux audio input is an output monitor; choose a microphone in sound settings")
	}
	const open = "could not open the Linux microphone"
	spec := linuxPulseSampleSpec{format: linuxPulseFormatS16LE, rate: desktopMeetingRate, channels: 1}
	c.stream = c.a.streamNew(c.ctx, "Spool meeting microphone", &spec, 0)
	if c.stream == 0 {
		return c.failure(open)
	}
	c.a.streamSetMoved(c.stream, c.a.movedCallback, c.ctx)
	attr := linuxPulseBufferAttr{maxLength: linuxMeetingMaxPCM, targetLength: ^uint32(0), prebuf: ^uint32(0), minreq: ^uint32(0), fragSize: desktopMeetingRate * 2 / 50}
	if c.a.streamConnect(c.stream, c.sourceName, &attr, linuxPulseStreamStartCorked|linuxPulseStreamDontMove|linuxPulseStreamAdjust) < 0 {
		return c.failure(open)
	}
	if err := c.wait(ctx, open, func() (bool, error) {
		switch state := c.a.streamState(c.stream); {
		case c.a.contextState(c.ctx) != linuxPulseContextReady || state > linuxPulseStreamReady:
			return false, c.failure(open)
		default:
			return state == linuxPulseStreamReady, nil
		}
	}); err != nil {
		return err
	}
	// Verify the server actually connected the pinned (non-monitor) source
	// before uncorking. Stop if the server subsequently moves the stream.
	if err := c.checkStream(); err != nil {
		return err
	}
	if err := c.waitOperation(ctx, c.a.streamCork(c.stream, 0, c.a.corkCallback, c.ctx), open); err != nil {
		return err
	}
	if !c.uncorked {
		return c.failure(open)
	}
	return c.checkStream()
}

func (c *linuxMeetingPulseConn) checkStream() error {
	if c.a.contextState(c.ctx) != linuxPulseContextReady || c.a.streamState(c.stream) != linuxPulseStreamReady {
		return c.failure("Linux microphone input disconnected")
	}
	if c.moved || c.a.streamDeviceIndex(c.stream) != c.sourceIndex || c.a.streamDeviceName(c.stream) != c.sourceName {
		return errors.New("the Linux microphone source changed; select a microphone and start again")
	}
	return nil
}

func openDesktopMeetingMic(ctx context.Context) (desktopMeetingMic, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a, err := loadLinuxMeetingPulse()
	if err != nil {
		return nil, err
	}
	server, err := linuxMeetingPulseServer(os.Getenv, os.Getuid())
	if err != nil {
		return nil, err
	}
	// libpulse can synchronously query the X server during pa_context_new
	// (even with an explicit UNIX server) in an X11-forwarded SSH session.
	if _, ssh := os.LookupEnv("SSH_CONNECTION"); ssh && os.Getenv("DISPLAY") != "" {
		return nil, errors.New("Linux microphone recording is unavailable with SSH X11 forwarding; start Spool in the local desktop session")
	}
	source := os.Getenv("PULSE_SOURCE")
	if source == "" {
		source = "@DEFAULT_SOURCE@"
	}
	return openLinuxMeetingPulse(ctx, a, server, source)
}

func openLinuxMeetingPulse(ctx context.Context, a *linuxMeetingPulseAPI, server, source string) (desktopMeetingMic, error) {
	opening, cancel := context.WithTimeout(ctx, linuxMeetingTimeout)
	defer cancel()
	if err := opening.Err(); err != nil {
		return nil, err
	}
	c := &linuxMeetingPulseConn{a: a, loop: a.mainloopNew(), sourceIndex: linuxPulseInvalidIndex}
	if c.loop == 0 {
		return nil, errors.New("could not initialize Linux microphone recording")
	}
	c.ctx = a.contextNew(a.mainloopGetAPI(c.loop), "Spool")
	if c.ctx == 0 {
		c.close()
		return nil, errors.New("could not initialize the Linux audio connection")
	}
	linuxMeetingPulseOwners.Store(c.ctx, c)
	if err := c.start(opening, server, source); err != nil {
		c.close()
		return nil, err
	}
	if err := opening.Err(); err != nil {
		c.close()
		return nil, err
	}
	m := &linuxMeetingMic{samples: make(chan []int16, linuxMeetingQueueSize), errors: make(chan error, 1), stop: make(chan struct{}), done: make(chan struct{})}
	go m.run(c)
	return m, nil
}

type linuxMeetingMic struct {
	samples chan []int16
	errors  chan error
	stop    chan struct{}
	done    chan struct{}
	once    sync.Once
}

func (m *linuxMeetingMic) Samples() <-chan []int16 { return m.samples }
func (m *linuxMeetingMic) Errors() <-chan error    { return m.errors }
func (m *linuxMeetingMic) Close() {
	m.once.Do(func() { close(m.stop) })
	<-m.done
}

func (m *linuxMeetingMic) run(c *linuxMeetingPulseConn) {
	defer close(m.done)
	defer close(m.samples)
	defer close(m.errors)
	defer c.close()
	tick := time.NewTicker(linuxMeetingPoll)
	defer tick.Stop()
	lastAudio := time.Now()
	for {
		select {
		case <-m.stop:
			// Don't dispatch more events or wait for new data. Save the tail
			// already delivered to libpulse before releasing the stream.
			if err := m.drain(c, true, &lastAudio); err != nil {
				m.errors <- err
			}
			return
		case <-tick.C:
			if c.a.mainloopIterate(c.loop, 0, nil) < 0 {
				m.errors <- c.failure("Linux microphone input disconnected")
				return
			}
			if err := m.drain(c, false, &lastAudio); err != nil {
				m.errors <- err
				return
			}
			if time.Since(lastAudio) >= linuxMeetingTimeout {
				m.errors <- errors.New("the Linux microphone stopped supplying audio")
				return
			}
		}
	}
}

func (m *linuxMeetingMic) drain(c *linuxMeetingPulseConn, closing bool, lastAudio *time.Time) error {
	if err := c.checkStream(); err != nil {
		return err
	}
	pcm, err := c.readPCM()
	if len(pcm) != 0 {
		*lastAudio = time.Now()
		// This is the only sender. Report a slow consumer instead of waiting
		// on it. The Close path can always place its final PCM in this queue.
		backlogged := !closing && len(m.samples) >= cap(m.samples)-1
		m.samples <- pcm
		if err == nil && backlogged {
			return errors.New("the Linux microphone could not keep up with local storage")
		}
	}
	return err
}

func (c *linuxMeetingPulseConn) readPCM() ([]int16, error) {
	var pcm []int16
	for {
		var ptr unsafe.Pointer
		var n uintptr
		if c.a.streamPeek(c.stream, &ptr, &n) < 0 {
			return pcm, c.failure("could not read the Linux microphone")
		}
		if n == 0 {
			return pcm, nil
		}
		if n%2 != 0 || n > uintptr(linuxMeetingMaxPCM-2*len(pcm)) {
			_ = c.a.streamDrop(c.stream)
			return pcm, errors.New("the Linux microphone supplied invalid or excessive PCM")
		}
		if ptr == nil {
			_ = c.a.streamDrop(c.stream)
			return pcm, errors.New("the Linux microphone lost audio data")
		}
		// Copy the borrowed bytes before Drop invalidates the pointer.
		data := unsafe.Slice((*byte)(ptr), int(n))
		for i := 0; i < len(data); i += 2 {
			pcm = append(pcm, int16(binary.LittleEndian.Uint16(data[i:])))
		}
		if c.a.streamDrop(c.stream) < 0 {
			return pcm, c.failure("could not advance the Linux microphone buffer")
		}
	}
}
