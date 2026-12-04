//go:build linux && (amd64 || arm64)

package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"
)

func TestLinuxMeetingPulseServer(t *testing.T) {
	for _, tt := range []struct {
		name, server, runtime, xdg, want string
	}{
		{name: "systemd", want: "unix:/run/user/1001/pulse/native"},
		{name: "session", xdg: "/session", want: "unix:/session/pulse/native"},
		{name: "runtime override", runtime: "/app/audio", xdg: "/session", want: "unix:/app/audio/native"},
		{name: "server override", server: "unix:/sockets/native", runtime: "/app/audio", want: "unix:/sockets/native"},
		{name: "bare path", server: "/sockets/native", want: "unix:/sockets/native"},
		{name: "remote", server: "tcp:example.test"},
		{name: "mixed", server: "unix:/sockets/native tcp:example.test"},
		{name: "relative", runtime: "relative"},
		{name: "abstract", server: "unix:@audio"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env := map[string]string{"PULSE_SERVER": tt.server, "PULSE_RUNTIME_PATH": tt.runtime, "XDG_RUNTIME_DIR": tt.xdg}
			got, err := linuxMeetingPulseServer(func(key string) string { return env[key] }, 1001)
			if got != tt.want || (err != nil) != (tt.want == "") {
				t.Fatalf("server = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestLinuxMeetingPulseRead(t *testing.T) {
	for _, tt := range []struct {
		name string
		size uintptr
		want string
	}{
		{name: "empty"},
		{name: "lost data", size: 4, want: "lost audio"},
		{name: "misaligned", size: 3, want: "invalid or excessive"},
		{name: "excessive", size: linuxMeetingMaxPCM, want: "invalid or excessive"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			buf := []byte{0, 128, 0xff, 0x7f, 0xfc, 0xff}
			var drops int
			c := &linuxMeetingPulseConn{a: &linuxMeetingPulseAPI{
				streamPeek: func(_ uintptr, ptr *unsafe.Pointer, n *uintptr) int32 {
					if drops == 0 {
						*ptr, *n = unsafe.Pointer(&buf[0]), uintptr(len(buf))
					} else {
						*ptr, *n = nil, tt.size
					}
					return 0
				},
				streamDrop: func(uintptr) int32 {
					clear(buf) // libpulse may reuse the backing storage after Drop.
					drops++
					return 0
				},
			}}
			pcm, err := c.readPCM()
			if !slices.Equal(pcm, []int16{-32768, 32767, -4}) {
				t.Errorf("unexpected PCM %v", pcm)
			}
			if tt.want == "" {
				if err != nil || drops != 1 {
					t.Errorf("empty fragment: %d drops, error %v", drops, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.want) || drops != 2 {
				t.Errorf("expected %q with 2 drops; got %d drops, error %v", tt.want, drops, err)
			}
		})
	}
}

func TestLinuxMeetingPulseCloseDrainsAndReleases(t *testing.T) {
	var released []string
	mic := &linuxMeetingMic{samples: make(chan []int16, linuxMeetingQueueSize), errors: make(chan error, 1), stop: make(chan struct{}), done: make(chan struct{})}
	for i := 1; i < cap(mic.samples); i++ {
		mic.samples <- []int16{int16(i)}
	}
	pcm := []byte{42, 0}
	c := &linuxMeetingPulseConn{ctx: 1, loop: 2, stream: 3, sourceIndex: 4, sourceName: "mic", a: &linuxMeetingPulseAPI{
		mainloopIterate:   func(uintptr, int32, *int32) int32 { return 0 },
		contextState:      func(uintptr) int32 { return linuxPulseContextReady },
		streamState:       func(uintptr) int32 { return linuxPulseStreamReady },
		streamDeviceIndex: func(uintptr) uint32 { return 4 },
		streamDeviceName:  func(uintptr) string { return "mic" },
		streamPeek: func(_ uintptr, ptr *unsafe.Pointer, n *uintptr) int32 {
			if len(pcm) != 0 {
				*ptr, *n = unsafe.Pointer(&pcm[0]), uintptr(len(pcm))
			}
			return 0
		},
		streamDrop:        func(uintptr) int32 { pcm = nil; return 0 },
		contextDisconnect: func(uintptr) { released = append(released, "disconnect") },
		streamUnref:       func(uintptr) { released = append(released, "stream") },
		contextUnref:      func(uintptr) { released = append(released, "context") },
		mainloopFree:      func(uintptr) { released = append(released, "mainloop") },
	}}
	// Request Close before starting run so the tail is available in native
	// storage when the goroutine gets the stop signal.
	mic.once.Do(func() { close(mic.stop) })
	go mic.run(c)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(mic.Close)
	}
	wg.Wait()
	if err := <-mic.Errors(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(released, []string{"disconnect", "stream", "context", "mainloop"}) {
		t.Fatalf("release order = %v", released)
	}
	var n int
	var last []int16
	for samples := range mic.Samples() {
		n++
		last = samples
	}
	if n != cap(mic.samples) || !slices.Equal(last, []int16{42}) {
		t.Fatalf("drained %d batches, last = %v", n, last)
	}
}

func TestLinuxMeetingPulseCancel(t *testing.T) {
	a, err := loadLinuxMeetingPulse()
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	// The wrapper's TMPDIR plus a test name can exceed sockaddr_un.sun_path.
	// The procfs alias still points into this test's owned temporary directory.
	fd, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer fd.Close()
	path := filepath.Join("/proc/self/fd", strconv.FormatUint(uint64(fd.Fd()), 10), "native")
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("DISPLAY", "")
	cookie := filepath.Join(dir, "cookie")
	if err := os.WriteFile(cookie, make([]byte, 256), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PULSE_COOKIE", cookie)
	address := "unix:" + path
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if mic, err := openLinuxMeetingPulse(ctx, a, address, "@DEFAULT_SOURCE@"); err == nil {
		mic.Close()
		t.Fatal("opened a nonexistent audio server")
	} else if !strings.Contains(err.Error(), "could not connect") || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("missing server returned %v", err)
	}
	// A private listener that never responds simulates a stalled Pulse server
	// during authentication without connecting to the user's audio session.
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := listener.(*net.UnixListener).SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	start, stop := context.WithCancel(t.Context())
	defer stop()
	result := make(chan error, 1)
	go func() {
		mic, err := openLinuxMeetingPulse(start, a, address, "@DEFAULT_SOURCE@")
		if mic != nil {
			mic.Close()
		}
		result <- err
	}()
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	stop()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("stalled server returned %v after cancellation", err)
		}
	case <-time.After(time.Second):
		t.Fatal("stalled server ignored cancellation")
	}
}

// Opt in only with a disposable server containing a virtual input called
// spool_test_input as its default, and an output called spool_test_sink.
func TestLinuxMeetingPulseSyntheticServer(t *testing.T) {
	address := os.Getenv("SPOOL_TEST_LINUX_MEETING_PULSE")
	if address == "" {
		t.Skip("requires an isolated synthetic PulseAudio or PipeWire server")
	}
	t.Setenv("PULSE_SERVER", address)
	t.Setenv("PULSE_SOURCE", "spool_test_sink.monitor")
	if mic, err := openDesktopMeetingMic(t.Context()); err == nil {
		mic.Close()
		t.Fatal("opened an output monitor for microphone recording")
	} else if !strings.Contains(err.Error(), "output monitor") {
		t.Fatalf("monitor lookup failed unexpectedly: %v", err)
	}
	t.Setenv("PULSE_SOURCE", "")
	mic, err := openDesktopMeetingMic(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer mic.Close()
	deadline := time.After(5 * time.Second)
	var samples int
	for samples < desktopMeetingRate/4 {
		select {
		case pcm, ok := <-mic.Samples():
			if !ok {
				t.Fatalf("synthetic audio stopped (%d samples): %v", samples, <-mic.Errors())
			}
			samples += len(pcm)
		case err := <-mic.Errors():
			t.Fatalf("synthetic input failed (%d samples): %v", samples, err)
		case <-deadline:
			t.Fatalf("only received %d synthetic samples", samples)
		}
	}
	mic.Close()
	for range mic.Samples() {
	}
	if err := <-mic.Errors(); err != nil {
		t.Fatal(err)
	}
}
