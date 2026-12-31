package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// Exercise the production queue/grant dispatcher with a controlled clock and
// saturated connections. No timer sampling or throughput-derived demand model.
type bandwidthTestFlow struct {
	id        string
	direction int
	request   *bandwidthRequest
	bytes     int
}

type bandwidthTestScheduler struct {
	b     *bandwidthController
	flows []*bandwidthTestFlow
}

func manualBandwidth(t *testing.T, p bandwidthPolicy) *bandwidthTestScheduler {
	t.Helper()
	p, err := normalizeBandwidth(p)
	if err != nil {
		t.Fatal(err)
	}
	b := &bandwidthController{servers: map[string]*bandwidthServer{}, running: true} // This harness owns the dispatcher loop.
	b.update(p)
	return &bandwidthTestScheduler{b: b}
}
func (s *bandwidthTestScheduler) add(id string, direction, connections int) {
	for i := 0; i < connections; i++ {
		s.flows = append(s.flows, &bandwidthTestFlow{id: id, direction: direction, request: s.b.enqueue(id, direction, bandwidthChunk)})
	}
}
func (s *bandwidthTestScheduler) advance(t *testing.T, duration time.Duration) {
	t.Helper()
	end := time.Now().Add(duration)
	for time.Now().Before(end) {
		s.settle(t)
		time.Sleep(time.Millisecond)
	}
	s.settle(t)
}
func (s *bandwidthTestScheduler) settle(t *testing.T) {
	t.Helper()
	for rounds := 0; rounds < 1000; rounds++ {
		s.b.dispatch(time.Now())
		progress := false
		for _, flow := range s.flows {
			if flow.request.granted == 0 {
				continue
			}
			n := flow.request.granted
			flow.bytes += n
			s.b.finish(flow.request, n)
			flow.request = s.b.enqueue(flow.id, flow.direction, bandwidthChunk)
			progress = true
		}
		if !progress {
			return
		}
	}
	t.Fatal("unbounded dispatcher progress")
}
func (s *bandwidthTestScheduler) totals(id string, direction int) int {
	total := 0
	for _, flow := range s.flows {
		if (id == "" || id == flow.id) && (direction < 0 || direction == flow.direction) {
			total += flow.bytes
		}
	}
	return total
}

func TestBandwidthGlobalAndCombinedBudgets(t *testing.T) {
	for _, p := range []bandwidthPolicy{
		{UploadMbps: 0.08, DownloadMbps: 0.16},
		{TotalMbps: 0.08},
		{UploadMbps: 0.04, DownloadMbps: 0.08, TotalMbps: 0.08},
	} {
		t.Run(fmt.Sprintf("up=%g/down=%g/total=%g", p.UploadMbps, p.DownloadMbps, p.TotalMbps), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := manualBandwidth(t, p)
				s.add(ServerID([]byte("a")), 0, 3)
				s.add(ServerID([]byte("b")), 1, 3)
				s.advance(t, time.Second)
				check := func(mbps float64, direction int) {
					t.Helper()
					if mbps == 0 {
						return
					}
					rate := mbps * 1_000_000 / 8
					got := s.totals("", direction)
					if float64(got) > rate*(1+bandwidthBurst.Seconds())+1 {
						t.Errorf("budget %g direction %d: %d bytes exceeds rate plus bounded burst", mbps, direction, got)
					}
				}
				check(p.UploadMbps, 0)
				check(p.DownloadMbps, 1)
				check(p.TotalMbps, -1)
				if s.totals("", 0) == 0 || s.totals("", 1) == 0 {
					t.Fatal("a direction starved")
				}
				if p.TotalMbps > 0 && float64(s.totals("", -1)) < p.TotalMbps*1_000_000/8*0.98 {
					t.Fatal("combined scheduler did not use available bandwidth")
				}
			})
		})
	}
}

func TestBandwidthServerAggregationWeightsAndRotation(t *testing.T) {
	for _, combined := range []bool{false, true} {
		t.Run(fmt.Sprintf("combined=%t", combined), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, b := ServerID([]byte("many connections")), ServerID([]byte("one connection"))
				p := bandwidthPolicy{DefaultWeight: 1, UploadMbps: 0.8, Servers: map[string]bandwidthServerPolicy{b: {Weight: 3}}}
				if combined {
					p.TotalMbps, p.UploadMbps = p.UploadMbps, 0
				}
				s := manualBandwidth(t, p)
				s.add(a, 0, 20)
				s.add(b, 0, 1)
				s.advance(t, 3*time.Second)
				first, second := s.totals(a, -1), s.totals(b, -1)
				if ratio := float64(second) / float64(first); ratio < 2.9 || ratio > 3.1 {
					t.Fatalf("one vs twenty connections, weight 3:1: bytes %d:%d, ratio %.3f", second, first, ratio)
				}
				low, high := math.MaxInt, 0
				for _, flow := range s.flows[:20] {
					low, high = min(low, flow.bytes), max(high, flow.bytes)
				}
				if low == 0 || high-low > 2000 {
					t.Fatalf("connections did not rotate: min %d max %d", low, high)
				}
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		a, b := ServerID([]byte("two directions")), ServerID([]byte("one direction"))
		s := manualBandwidth(t, bandwidthPolicy{TotalMbps: 0.8})
		s.add(a, 0, 10)
		s.add(a, 1, 10)
		s.add(b, 0, 1)
		s.advance(t, 3*time.Second)
		first, second := s.totals(a, -1), s.totals(b, -1)
		if math.Abs(float64(first-second)) > 2000 {
			t.Fatalf("combined budget counted directions as separate servers: %d:%d", first, second)
		}
		if s.totals(a, 0) == 0 || s.totals(a, 1) == 0 {
			t.Fatal("combined server directions did not rotate")
		}
	})
	synctest.Test(t, func(t *testing.T) {
		a, b := ServerID([]byte("capped")), ServerID([]byte("borrower"))
		s := manualBandwidth(t, bandwidthPolicy{TotalMbps: 0.8, DefaultWeight: 4, Servers: map[string]bandwidthServerPolicy{a: {UploadMbps: 0.08}}})
		s.add(a, 0, 20)
		s.add(b, 0, 1)
		s.advance(t, time.Second)
		if got := s.totals(a, 0); got > 10500 || got < 9800 {
			t.Fatalf("per-server aggregate cap: %d bytes", got)
		}
		if got := s.totals(b, 0); got < 88000 {
			t.Fatalf("uncapped server did not borrow capped share: %d", got)
		}
	})
}

func TestBandwidthIdleBorrowingAndNewParticipant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := ServerID([]byte("first")), ServerID([]byte("late"))
		s := manualBandwidth(t, bandwidthPolicy{TotalMbps: 0.08})
		s.add(a, 0, 1)
		s.advance(t, time.Second)
		before := s.totals(a, 0)
		if before < 9900 {
			t.Fatalf("idle share not borrowed: %d", before)
		}
		s.add(b, 0, 1)
		s.advance(t, 100*time.Millisecond)
		if s.totals(b, 0) == 0 {
			t.Fatal("new participant starved")
		}
		s.advance(t, time.Second)
		first, late := s.totals(a, 0)-before, s.totals(b, 0)
		if math.Abs(float64(first-late)) > 300 {
			t.Fatalf("late participant fairness: %d:%d", first, late)
		}
		for _, flow := range s.flows {
			if flow.id == b {
				s.b.withdraw(flow.request)
			}
		}
		s.flows = s.flows[:1]
		before = s.totals(a, 0)
		s.advance(t, time.Second)
		if got := s.totals(a, 0) - before; got < 9900 {
			t.Fatalf("idle share retained after participant stopped: %d", got)
		}
	})
}

func TestBandwidthGrantedBytesBoundBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := manualBandwidth(t, bandwidthPolicy{TotalMbps: 0.08})
		s.add(ServerID([]byte("blocked")), 0, 100)
		s.b.dispatch(time.Now())
		granted := func() int {
			n := 0
			for _, flow := range s.flows {
				n += flow.request.granted
			}
			return n
		}
		if got := granted(); got != 500 {
			t.Fatalf("initial grant burst: %d", got)
		}
		// Outstanding writes do not own future token refills. Grant timing remains
		// bounded even though successful I/O can complete later, in a larger burst.
		time.Sleep(bandwidthBurst)
		s.b.dispatch(time.Now())
		if got := granted(); got != 1000 {
			t.Fatalf("blocked writes held future grants or bypassed pacing: %d", got)
		}
	})
}

func TestBandwidthCanceledParticipantRejoinsFairly(t *testing.T) {
	for _, lane := range []string{"combined", "upload", "download"} {
		t.Run(lane, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, direction := bandwidthPolicy{TotalMbps: 0.08}, 0
				if lane == "upload" {
					p = bandwidthPolicy{UploadMbps: 0.08}
				} else if lane == "download" {
					p, direction = bandwidthPolicy{DownloadMbps: 0.08}, 1
				}
				a, b := ServerID([]byte("canceled A")), ServerID([]byte("continuous B"))
				s := manualBandwidth(t, p)
				s.add(a, direction, 1)
				s.add(b, direction, 1)
				s.advance(t, 100*time.Millisecond)
				s.b.withdraw(s.flows[0].request)
				s.flows = s.flows[1:]
				s.advance(t, 900*time.Millisecond)
				before := s.totals(b, direction)
				s.add(a, direction, 1)
				s.advance(t, 200*time.Millisecond)
				first, second := s.totals(a, direction), s.totals(b, direction)-before
				if first < 900 || second < 900 || math.Abs(float64(first-second)) > 200 {
					t.Fatalf("cancellation retained catch-up credit: A %d B %d bytes", first, second)
				}
			})
		})
	}
}

type bandwidthBlockingWriter struct {
	entered chan<- struct{}
	release <-chan struct{}
}

func (w bandwidthBlockingWriter) Write(p []byte) (int, error) {
	w.entered <- struct{}{}
	<-w.release
	return len(p), nil
}

func TestBandwidthBlockedWritesDoNotFreezeAnotherServerDownload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := testBandwidthController(t, bandwidthPolicy{TotalMbps: 0.08})
		entered, release := make(chan struct{}, 5), make(chan struct{})
		var writers sync.WaitGroup
		t.Cleanup(func() { close(release); writers.Wait() })
		for i := 0; i < 5; i++ {
			writers.Add(1)
			go func() {
				defer writers.Done()
				c := newBandwidthConn(b, ServerID([]byte("blocked A")), t.Context(), &bandwidthTestConn{writer: bandwidthBlockingWriter{entered: entered, release: release}})
				if n, err := c.Write(make([]byte, 100)); n != 100 || err != nil {
					t.Errorf("blocked upload: %d %v", n, err)
				}
			}()
		}
		for i := 0; i < 5; i++ {
			<-entered
		}
		synctest.Wait()
		// A's five unfinished writes consume the initial 500-byte burst. B must
		// still use new tokens while A's socket I/O remains durably blocked.
		payload := bytes.Repeat([]byte{'d'}, 1000)
		c := newBandwidthConn(b, ServerID([]byte("downloading B")), t.Context(), &bandwidthTestConn{reader: bytes.NewReader(payload)})
		got := make([]byte, len(payload))
		began := time.Now()
		if n, err := io.ReadFull(c, got); n != len(payload) || err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("B did not download behind blocked A writes: %d %v", n, err)
		}
		if elapsed := time.Since(began); elapsed > 150*time.Millisecond {
			t.Fatalf("blocked A writes delayed B's budget: %s", elapsed)
		}
	})
}

type bandwidthTestConn struct {
	net.Conn
	reader io.Reader
	writer io.Writer
}

func (c *bandwidthTestConn) Read(p []byte) (int, error)       { return c.reader.Read(p) }
func (c *bandwidthTestConn) Write(p []byte) (int, error)      { return c.writer.Write(p) }
func (c *bandwidthTestConn) Close() error                     { return nil }
func (c *bandwidthTestConn) SetDeadline(time.Time) error      { return nil }
func (c *bandwidthTestConn) SetReadDeadline(time.Time) error  { return nil }
func (c *bandwidthTestConn) SetWriteDeadline(time.Time) error { return nil }

func testBandwidthController(t *testing.T, p bandwidthPolicy) *bandwidthController {
	t.Helper()
	p, err := normalizeBandwidth(p)
	if err != nil {
		t.Fatal(err)
	}
	b := newBandwidthController(p)
	t.Cleanup(b.close)
	return b
}

type bandwidthPartialWriter struct {
	count int
	err   error
}

func (w bandwidthPartialWriter) Write(p []byte) (int, error) { return min(w.count, len(p)), w.err }

type bandwidthPartialReader struct{ done bool }

func (r *bandwidthPartialReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	return copy(p, "partial"), io.EOF
}

func TestBandwidthPartialIOAndLiveWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := testBandwidthController(t, bandwidthPolicy{UploadMbps: 0.008})
		id := ServerID([]byte("partial"))
		c := newBandwidthConn(b, id, t.Context(), &bandwidthTestConn{reader: &bandwidthPartialReader{}, writer: bandwidthPartialWriter{count: 3, err: io.ErrUnexpectedEOF}})
		if n, err := c.Write(make([]byte, 100)); n != 3 || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("partial write %d %v", n, err)
		}
		p := make([]byte, 32)
		if n, err := c.Read(p); n != 7 || err != io.EOF || string(p[:n]) != "partial" {
			t.Fatalf("partial read %d %v %q", n, err, p[:n])
		}
		status := b.snapshot()
		if status.UploadMbps != 3*8.0/1_000_000 || status.DownloadMbps != 7*8.0/1_000_000 || status.ActiveServers != 1 {
			t.Fatalf("partial I/O counted reservations rather than successes: %+v", status)
		}
		b.mu.Lock()
		tokens := b.buckets[0].tokens
		b.mu.Unlock()
		if tokens != 47 {
			t.Fatalf("partial I/O did not refund unused tokens: %g", tokens)
		}
		// A short nil-error Write must remain visible as io.ErrShortWrite.
		c.Conn = &bandwidthTestConn{writer: bandwidthPartialWriter{count: 2}}
		if n, err := c.Write(make([]byte, 10)); n != 2 || !errors.Is(err, io.ErrShortWrite) {
			t.Fatalf("short write %d %v", n, err)
		}
		time.Sleep(bandwidthWindow)
		synctest.Wait()
		if status := b.snapshot(); status.ActiveServers != 0 || status.UploadMbps != 0 || status.DownloadMbps != 0 {
			t.Fatalf("idle speed did not return to zero: %+v", status)
		}
		b.mu.Lock()
		states := len(b.servers)
		b.mu.Unlock()
		if states != 0 {
			t.Fatalf("idle live state accumulated: %d", states)
		}
	})
}

func TestBandwidthIdleReadDoesNotConsumeOrReserve(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := testBandwidthController(t, bandwidthPolicy{TotalMbps: 0.008})
		left, right := net.Pipe()
		t.Cleanup(func() { left.Close(); right.Close() })
		c := newBandwidthConn(b, ServerID([]byte("idle")), t.Context(), left)
		done := make(chan error, 1)
		go func() { _, err := c.Read(make([]byte, 100)); done <- err }()
		synctest.Wait()
		if got := b.snapshot(); got.ActiveServers != 0 || got.WaitingServers != 0 {
			t.Fatalf("idle read created demand: %+v", got)
		}
		b.mu.Lock()
		states := len(b.servers)
		b.mu.Unlock()
		if states != 0 {
			t.Fatal("idle read retained a live state")
		}
		c.Close()
		if err := <-done; err == nil {
			t.Fatal("closing idle read did not abort it")
		}
	})
}

func TestBandwidthUnderlyingReadDeadlineCanRecover(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := testBandwidthController(t, bandwidthValue(nil))
		left, right := net.Pipe()
		t.Cleanup(func() { left.Close(); right.Close() })
		c := newBandwidthConn(b, ServerID([]byte("real deadline")), t.Context(), left)
		done := make(chan error, 1)
		go func() { _, err := c.Read(make([]byte, 5)); done <- err }()
		synctest.Wait()
		if err := c.SetReadDeadline(time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("underlying deadline: %v", err)
		}
		if err := c.SetReadDeadline(time.Time{}); err != nil {
			t.Fatal(err)
		}
		go func() { _, err := right.Write([]byte("retry")); done <- err }()
		got := make([]byte, 5)
		if n, err := io.ReadFull(c, got); n != 5 || err != nil || string(got) != "retry" {
			t.Fatalf("cleared underlying deadline stayed cached: %d %v %q", n, err, got)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

type bandwidthTemporaryReader struct{ reads int }

func (r *bandwidthTemporaryReader) Read(p []byte) (int, error) {
	r.reads++
	if r.reads == 1 {
		return copy(p, "abc"), os.ErrDeadlineExceeded
	}
	if r.reads == 2 {
		return copy(p, "def"), nil
	}
	return 0, io.EOF
}

func TestBandwidthDataBearingTemporaryReadError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := testBandwidthController(t, bandwidthPolicy{DownloadMbps: 0.0008}) // one-byte grants
		c := newBandwidthConn(b, ServerID([]byte("temporary data")), t.Context(), &bandwidthTestConn{reader: &bandwidthTemporaryReader{}})
		got := make([]byte, 8)
		for i := 0; i < 3; i++ {
			n, err := c.Read(got)
			if n != 1 || got[0] != "abc"[i] || i < 2 && err != nil || i == 2 && !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("temporary error/pending data contract at %d: %d %v %q", i, n, err, got[:n])
			}
		}
		if n, err := io.ReadFull(c, got[:3]); n != 3 || err != nil || string(got[:3]) != "def" {
			t.Fatalf("temporary error prevented subsequent I/O: %d %v %q", n, err, got[:3])
		}
		if n, err := c.Read(got); n != 0 || !errors.Is(err, io.EOF) {
			t.Fatalf("terminal error: %d %v", n, err)
		}
		if n, err := c.Read(got); n != 0 || !errors.Is(err, io.EOF) {
			t.Fatalf("terminal error not retained: %d %v", n, err)
		}
	})
}

func TestBandwidthHotUpdateDisableCancelAndDeadlines(t *testing.T) {
	for _, action := range []string{"update", "disable", "cancel", "close", "controller-close", "read-deadline", "write-deadline", "deadline-reset"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := testBandwidthController(t, bandwidthPolicy{TotalMbps: 0.000008}) // one byte/s
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				c := newBandwidthConn(b, ServerID([]byte(action)), ctx, &bandwidthTestConn{reader: bytes.NewReader([]byte("abc")), writer: io.Discard})
				if n, err := c.Write([]byte("x")); n != 1 || err != nil {
					t.Fatal(n, err)
				}
				done := make(chan error, 1)
				reading := action == "read-deadline"
				go func() {
					if reading {
						_, err := c.Read(make([]byte, 3))
						done <- err
					} else {
						_, err := c.Write([]byte("x"))
						done <- err
					}
				}()
				synctest.Wait()
				if status := b.snapshot(); status.WaitingServers != 1 {
					t.Fatalf("operation not queued: %+v", status)
				}
				var want error
				switch action {
				case "update":
					b.update(bandwidthPolicy{TotalMbps: 1, DefaultWeight: 1})
				case "disable":
					b.update(bandwidthValue(nil))
				case "cancel":
					cancel()
					want = context.Canceled
				case "close":
					c.Close()
					want = net.ErrClosed
				case "controller-close":
					b.close()
					want = net.ErrClosed
				case "read-deadline":
					c.SetReadDeadline(time.Now())
					want = os.ErrDeadlineExceeded
				case "write-deadline":
					c.SetWriteDeadline(time.Now())
					want = os.ErrDeadlineExceeded
				case "deadline-reset":
					c.SetDeadline(time.Now().Add(100 * time.Millisecond))
					c.SetDeadline(time.Time{})
					b.update(bandwidthValue(nil))
				}
				err := <-done
				if !errors.Is(err, want) {
					t.Fatalf("%s: %v, want %v", action, err, want)
				}
				if got := b.snapshot(); got.WaitingServers != 0 {
					t.Fatalf("canceled operation stayed queued: %+v", got)
				}
				if reading {
					c.SetReadDeadline(time.Time{})
					b.update(bandwidthValue(nil))
					p := make([]byte, 3)
					if n, err := c.Read(p); n != 3 || err != nil || string(p) != "abc" {
						t.Fatalf("deadline lost buffered bytes: %d %v %q", n, err, p)
					}
				}
			})
		})
	}
}

func TestBandwidthIdleWorkerLifecycle(t *testing.T) {
	// Match callers whose cleanup belongs to the outer test, not the bubble.
	// Merely constructing an idle relay must let the bubble exit immediately.
	outer := t
	synctest.Test(t, func(t *testing.T) {
		_ = testBroker(outer)
	})
	for _, policy := range []bandwidthPolicy{bandwidthValue(nil), {TotalMbps: 1, DefaultWeight: 1}} {
		var controller *bandwidthController
		synctest.Test(t, func(t *testing.T) {
			controller = newBandwidthController(policy)
			c := newBandwidthConn(controller, ServerID([]byte("auto-stop")), t.Context(), &bandwidthTestConn{writer: io.Discard})
			if _, err := c.Write([]byte("x")); err != nil {
				t.Fatal(err)
			}
			// Let the short live window drain without explicitly closing a worker.
			time.Sleep(bandwidthWindow)
			synctest.Wait()
			if got := controller.snapshot(); got.ActiveServers != 0 {
				t.Fatal(got)
			}
			// A later transfer must restart a fresh worker generation.
			if _, err := c.Write([]byte("y")); err != nil {
				t.Fatal(err)
			}
			time.Sleep(bandwidthWindow)
			synctest.Wait()
		})
		controller.close()
	}
}

func TestBandwidthConcurrentSnapshotAndPolicyUpdates(t *testing.T) {
	b := testBandwidthController(t, bandwidthValue(nil))
	var workers sync.WaitGroup
	for i := 0; i < 8; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			c := newBandwidthConn(b, ServerID([]byte(fmt.Sprintf("server-%d", i))), t.Context(), &bandwidthTestConn{writer: io.Discard})
			defer c.Close()
			for j := 0; j < 30; j++ {
				if _, err := c.Write(make([]byte, 32)); err != nil {
					t.Error(err)
					return
				}
				b.snapshot()
			}
		}()
	}
	for i := 0; i < 30; i++ {
		b.update(bandwidthPolicy{TotalMbps: 100, DefaultWeight: 1 + i%10})
		b.snapshot()
	}
	workers.Wait()
}
