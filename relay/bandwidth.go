package relay

import (
	"context"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	bandwidthChunk      = 16 << 10
	bandwidthBurst      = 50 * time.Millisecond
	bandwidthQuantum    = 10 * time.Millisecond
	bandwidthWindow     = time.Second
	bandwidthSample     = 100 * time.Millisecond
	maxBandwidthMbps    = 1_000_000 // Decimal Mbps, up to 1 Tbit/s.
	maxBandwidthServers = 1000
)

type bandwidthServerPolicy struct {
	Weight       int     `json:"weight"`
	UploadMbps   float64 `json:"upload_mbps"`
	DownloadMbps float64 `json:"download_mbps"`
}

type bandwidthPolicy struct {
	UploadMbps    float64                          `json:"upload_mbps"`
	DownloadMbps  float64                          `json:"download_mbps"`
	TotalMbps     float64                          `json:"total_mbps"`
	DefaultWeight int                              `json:"default_weight"`
	Servers       map[string]bandwidthServerPolicy `json:"servers"`
}

var errInvalidBandwidth = errors.New("invalid bandwidth policy: rates must be finite and between 0 and 1000000 Mbps, weights between 0 and 100, with at most 1000 valid server overrides")

func normalizeBandwidth(p bandwidthPolicy) (bandwidthPolicy, error) {
	validRate := func(rate float64) bool {
		return !math.IsNaN(rate) && !math.IsInf(rate, 0) && rate >= 0 && rate <= maxBandwidthMbps
	}
	if !validRate(p.UploadMbps) || !validRate(p.DownloadMbps) || !validRate(p.TotalMbps) || p.DefaultWeight < 0 || p.DefaultWeight > 100 || len(p.Servers) > maxBandwidthServers {
		return bandwidthPolicy{}, errInvalidBandwidth
	}
	if p.DefaultWeight == 0 {
		p.DefaultWeight = 1
	}
	servers := make(map[string]bandwidthServerPolicy, len(p.Servers))
	for id, override := range p.Servers {
		if !validServerID(id) || override.Weight < 0 || override.Weight > 100 || !validRate(override.UploadMbps) || !validRate(override.DownloadMbps) {
			return bandwidthPolicy{}, errInvalidBandwidth
		}
		servers[id] = override
	}
	p.Servers = servers
	return p, nil
}

func (p bandwidthPolicy) empty() bool {
	return p.UploadMbps == 0 && p.DownloadMbps == 0 && p.TotalMbps == 0 && p.DefaultWeight == 1 && len(p.Servers) == 0
}

func bandwidthValue(p *bandwidthPolicy) bandwidthPolicy {
	if p == nil {
		return bandwidthPolicy{DefaultWeight: 1, Servers: map[string]bandwidthServerPolicy{}}
	}
	copy, _ := normalizeBandwidth(*p)
	return copy
}

// A bucket shapes granted bytes, not the completion time of socket I/O. Saved
// credit is bounded, but blocked writes cannot hold other transfers' future
// tokens hostage. Each connection has only one bounded chunk per direction.
// All buckets, queues and live counters are protected by bandwidthController.mu.
// No controller lock is held across socket I/O or while acquiring Server.mu.
type bandwidthBucket struct {
	rate, tokens float64
	at           time.Time
}

func (b *bandwidthBucket) capacity() float64 {
	return math.Max(1, math.Min(64<<10, b.rate*bandwidthBurst.Seconds()))
}
func (b *bandwidthBucket) refill(now time.Time) {
	if b.rate > 0 {
		b.tokens = math.Min(b.capacity(), b.tokens+now.Sub(b.at).Seconds()*b.rate)
	}
	b.at = now
}
func (b *bandwidthBucket) set(mbps float64, now time.Time) {
	b.refill(now)
	old := b.rate
	b.rate = mbps * 1_000_000 / 8
	if old == 0 && b.rate > 0 {
		b.tokens = b.capacity()
	}
	b.tokens = math.Min(b.tokens, b.capacity())
}
func (b *bandwidthBucket) wait(n int, now time.Time) time.Duration {
	b.refill(now)
	if b.rate == 0 {
		return 0
	}
	if b.tokens >= float64(n) {
		return 0
	}
	// Tiny but finite policies can exceed time.Duration's range. Recheck them
	// at a bounded interval rather than overflowing into a negative wait.
	delay := math.Ceil((float64(n) - b.tokens) / b.rate * float64(time.Second))
	return time.Duration(math.Min(delay, float64(time.Hour)))
}
func (b *bandwidthBucket) take(n int) {
	if b.rate > 0 {
		b.tokens -= float64(n)
	}
}
func (b *bandwidthBucket) finish(reserved, used int) {
	if b.rate > 0 {
		b.tokens = math.Min(b.capacity(), b.tokens+float64(reserved-used))
	}
}

type bandwidthSampleTotals struct {
	tick int64
	trafficTotals
}

type bandwidthServer struct {
	id       string
	weight   int
	buckets  [2]bandwidthBucket
	queues   [2][]*bandwidthRequest
	inflight int
	// Virtual service is accounting for weighted fairness, NOT a demand estimate.
	// Only actual queued bytes participate. A newly busy server starts at the
	// current virtual clock and never owes service to idle/historical tunnels.
	service       [3]float64
	idleSince     [3]time.Time
	nextDirection int
	last          time.Time
	samples       [10]bandwidthSampleTotals
}

type bandwidthRequest struct {
	controller    *bandwidthController
	server        *bandwidthServer
	direction     int // 0 upload, 1 download
	want, granted int
	queued        bool
	err           error
	ready         chan struct{}
}

type bandwidthController struct {
	mu               sync.Mutex
	policy           bandwidthPolicy
	servers          map[string]*bandwidthServer
	buckets          [3]bandwidthBucket // upload, download, combined
	virtual          [3]float64         // combined, upload, download scheduling lanes
	wake, stop, done chan struct{}
	running          bool
	closed           bool
	handshake        *bandwidthController
}

func newBandwidthController(p bandwidthPolicy) *bandwidthController {
	b := newBandwidthPool(p)
	b.handshake = newBandwidthPool(bandwidthPolicy{TotalMbps: tlsHandshakeMbps, DefaultWeight: 1})
	return b
}

func newBandwidthPool(p bandwidthPolicy) *bandwidthController {
	b := &bandwidthController{servers: map[string]*bandwidthServer{}}
	b.update(p)
	return b
}

func (b *bandwidthController) limited(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	server := b.policy.Servers[id]
	return b.policy.UploadMbps > 0 || b.policy.DownloadMbps > 0 || b.policy.TotalMbps > 0 || server.UploadMbps > 0 || server.DownloadMbps > 0
}

// Constructing an idle relay owns no background worker. Each active generation
// is started lazily and exits once both pending I/O and recent live state drain.
func (b *bandwidthController) startLocked() {
	if b.running {
		return
	}
	b.wake, b.stop = make(chan struct{}, 1), make(chan struct{})
	b.running = true
	b.done = make(chan struct{})
	go b.run(b.done)
}
func (b *bandwidthController) notify() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}
func (b *bandwidthController) update(p bandwidthPolicy) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.policy = p
	now := time.Now()
	b.buckets[0].set(p.UploadMbps, now)
	b.buckets[1].set(p.DownloadMbps, now)
	b.buckets[2].set(p.TotalMbps, now)
	b.virtual = [3]float64{}
	for _, server := range b.servers {
		b.configure(server, now)
		server.service = [3]float64{}
	}
	b.notify()
}
func (b *bandwidthController) configure(server *bandwidthServer, now time.Time) {
	p := b.policy.Servers[server.id]
	server.weight = p.Weight
	if server.weight == 0 {
		server.weight = b.policy.DefaultWeight
	}
	server.buckets[0].set(p.UploadMbps, now)
	server.buckets[1].set(p.DownloadMbps, now)
}
func (b *bandwidthController) enqueue(id string, direction, want int) *bandwidthRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := &bandwidthRequest{controller: b, direction: direction, want: want, ready: make(chan struct{})}
	if b.closed {
		r.err = net.ErrClosed
		close(r.ready)
		return r
	}
	now := time.Now()
	server := b.servers[id]
	if server == nil {
		server = &bandwidthServer{id: id, service: b.virtual}
		b.configure(server, now)
		b.servers[id] = server
	}
	lane := direction + 1
	if b.policy.TotalMbps > 0 {
		lane = 0
	}
	// Keep a just-served connection's place while it finishes its I/O and
	// requeues. Otherwise opening many connections could steal every burst from
	// a server with one fast connection. Truly idle servers get no catch-up credit.
	if !server.idleSince[lane].IsZero() && now.Sub(server.idleSince[lane]) > bandwidthQuantum {
		server.service[lane] = math.Max(server.service[lane], b.virtual[lane])
	}
	server.idleSince[lane] = time.Time{}
	server.last = now
	r.server, r.queued = server, true
	server.queues[direction] = append(server.queues[direction], r)
	b.startLocked()
	b.notify()
	return r
}

func (b *bandwidthController) bucketsFor(r *bandwidthRequest) [3]*bandwidthBucket {
	return [3]*bandwidthBucket{&b.buckets[r.direction], &b.buckets[2], &r.server.buckets[r.direction]}
}
func (b *bandwidthController) quantum(r *bandwidthRequest) int {
	n := min(r.want, bandwidthChunk)
	for _, bucket := range b.bucketsFor(r) {
		if bucket.rate > 0 {
			n = min(n, max(1, int(math.Ceil(bucket.rate*bandwidthQuantum.Seconds()))))
		}
	}
	return n
}
func (b *bandwidthController) wait(r *bandwidthRequest, n int, now time.Time) time.Duration {
	var wait time.Duration
	for _, bucket := range b.bucketsFor(r) {
		wait = max(wait, bucket.wait(n, now))
	}
	return wait
}

// Weighted virtual-service scheduling is work-conserving across Server IDs.
// Connection queues are FIFO within each server/direction; combined scheduling
// alternates directions. Capped/blocked lanes cannot hold up eligible work.
func (b *bandwidthController) dispatch(now time.Time) time.Duration {
	var next time.Duration = -1
	lanes := []int{1, 2}
	if b.policy.TotalMbps > 0 {
		lanes = []int{0}
	}
	for {
		progress := false
		for _, lane := range lanes {
			var chosen *bandwidthRequest
			var size int
			for _, server := range b.servers {
				for offset := 0; offset < 2; offset++ {
					direction := (server.nextDirection + offset) % 2
					if lane != 0 && direction != lane-1 || len(server.queues[direction]) == 0 {
						continue
					}
					r := server.queues[direction][0]
					n := b.quantum(r)
					wait := b.wait(r, n, now)
					if wait > 0 && (next < 0 || wait < next) {
						next = wait
					}
					if wait != 0 {
						continue
					}
					if chosen == nil || server.service[lane] < chosen.server.service[lane] || server.service[lane] == chosen.server.service[lane] && server.id < chosen.server.id {
						chosen, size = r, n
					}
					break
				}
			}
			if chosen == nil {
				continue
			}
			server := chosen.server
			b.virtual[lane] = math.Max(b.virtual[lane], server.service[lane])
			server.service[lane] += float64(size) / float64(server.weight)
			server.nextDirection = 1 - chosen.direction
			queue := server.queues[chosen.direction]
			queue[0] = nil
			server.queues[chosen.direction] = queue[1:]
			b.markIdle(server, lane, now)
			chosen.queued, chosen.granted = false, size
			server.inflight++
			for _, bucket := range b.bucketsFor(chosen) {
				bucket.take(size)
			}
			close(chosen.ready)
			progress = true
		}
		if !progress {
			break
		}
	}
	return next
}

func (b *bandwidthController) markIdle(server *bandwidthServer, lane int, now time.Time) {
	if lane == 0 && len(server.queues[0])+len(server.queues[1]) == 0 || lane != 0 && len(server.queues[lane-1]) == 0 {
		server.idleSince[lane] = now
	}
}

func (b *bandwidthController) withdraw(r *bandwidthRequest) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if r.queued {
		queue := r.server.queues[r.direction]
		for i, queued := range queue {
			if queued == r {
				r.server.queues[r.direction] = slices.Delete(queue, i, i+1)
				break
			}
		}
		r.queued = false
		lane := r.direction + 1
		if b.policy.TotalMbps > 0 {
			lane = 0
		}
		b.markIdle(r.server, lane, time.Now())
	} else if r.granted > 0 {
		b.finishLocked(r, 0, time.Now())
	}
	b.notify()
}
func (b *bandwidthController) finish(r *bandwidthRequest, used int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.finishLocked(r, used, time.Now())
	b.notify()
}
func (b *bandwidthController) finishLocked(r *bandwidthRequest, used int, now time.Time) {
	if r.granted == 0 {
		return
	}
	for _, bucket := range b.bucketsFor(r) {
		bucket.finish(r.granted, used)
	}
	r.server.inflight--
	r.server.last = now
	if used > 0 {
		tick := now.UnixNano() / int64(bandwidthSample)
		sample := &r.server.samples[tick%int64(len(r.server.samples))]
		if sample.tick != tick {
			*sample = bandwidthSampleTotals{tick: tick}
		}
		if r.direction == 0 {
			sample.Upload += uint64(used)
		} else {
			sample.Download += uint64(used)
		}
	}
	r.granted = 0
}

func (b *bandwidthController) run(done chan struct{}) {
	for {
		b.mu.Lock()
		if b.closed {
			b.running = false
			close(done)
			b.wake, b.stop, b.done = nil, nil, nil
			b.mu.Unlock()
			return
		}
		now := time.Now()
		wait := b.dispatch(now)
		active := false
		for id, server := range b.servers {
			if len(server.queues[0])+len(server.queues[1])+server.inflight != 0 {
				active = true
				continue
			}
			remaining := server.last.Add(bandwidthWindow).Sub(now)
			if remaining <= 0 {
				// 实时窗口可以过期，但低速令牌桶的未恢复额度必须保留。
				full := true
				for i := range server.buckets {
					bucket := &server.buckets[i]
					bucket.refill(now)
					if bucket.rate > 0 && bucket.tokens < bucket.capacity() {
						full = false
					}
				}
				if full {
					delete(b.servers, id)
				}
			} else {
				active = true
				if wait < 0 || remaining < wait {
					wait = remaining
				}
			}
		}
		// 只保留休眠的令牌桶状态，不为超低速配置保持后台计时协程。
		if !active {
			b.running = false
			close(done)
			b.wake, b.stop, b.done = nil, nil, nil
			b.mu.Unlock()
			return
		}
		b.mu.Unlock()
		var timer *time.Timer
		var timeout <-chan time.Time
		if wait >= 0 {
			timer = time.NewTimer(max(wait, time.Nanosecond))
			timeout = timer.C
		}
		select {
		case <-b.wake:
		case <-timeout:
		case <-b.stop:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}
func (b *bandwidthController) close() {
	b.mu.Lock()
	if !b.closed {
		b.closed = true
		for _, server := range b.servers {
			for direction, queue := range server.queues {
				for _, r := range queue {
					r.queued = false
					r.err = net.ErrClosed
					close(r.ready)
				}
				server.queues[direction] = nil
			}
		}
		if b.stop != nil {
			close(b.stop)
		}
	}
	done := b.done
	b.mu.Unlock()
	if done != nil {
		<-done
	}
	if b.handshake != nil {
		b.handshake.close()
	}
}

type bandwidthRow struct {
	ServerID        string  `json:"server_id"`
	Name            string  `json:"name"`
	UploadMbps      float64 `json:"upload_mbps"`
	DownloadMbps    float64 `json:"download_mbps"`
	WaitingUpload   int     `json:"waiting_upload"`
	WaitingDownload int     `json:"waiting_download"`
}

type bandwidthStatus struct {
	UploadMbps     float64        `json:"upload_mbps"`
	DownloadMbps   float64        `json:"download_mbps"`
	ActiveServers  int            `json:"active_servers"`
	WaitingServers int            `json:"waiting_servers"`
	Servers        []bandwidthRow `json:"servers"`
}

func (b *bandwidthController) snapshot() bandwidthStatus {
	status := b.poolSnapshot()
	if b.handshake == nil {
		return status
	}
	// 两个池独立加锁，握手仍计入真实吞吐；按 Server ID 去重活跃和等待数。
	handshake := b.handshake.poolSnapshot()
	status.UploadMbps += handshake.UploadMbps
	status.DownloadMbps += handshake.DownloadMbps
	rows := make(map[string]int, len(status.Servers))
	for i, row := range status.Servers {
		rows[row.ServerID] = i
	}
	for _, row := range handshake.Servers {
		if i, ok := rows[row.ServerID]; ok {
			current := &status.Servers[i]
			current.UploadMbps += row.UploadMbps
			current.DownloadMbps += row.DownloadMbps
			current.WaitingUpload += row.WaitingUpload
			current.WaitingDownload += row.WaitingDownload
		} else {
			status.Servers = append(status.Servers, row)
		}
	}
	status.ActiveServers, status.WaitingServers = len(status.Servers), 0
	for _, row := range status.Servers {
		if row.WaitingUpload+row.WaitingDownload > 0 {
			status.WaitingServers++
		}
	}
	return status
}

func (b *bandwidthController) poolSnapshot() bandwidthStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	status := bandwidthStatus{Servers: []bandwidthRow{}}
	tick := time.Now().UnixNano() / int64(bandwidthSample)
	for _, server := range b.servers {
		row := bandwidthRow{ServerID: server.id, WaitingUpload: len(server.queues[0]), WaitingDownload: len(server.queues[1])}
		for _, sample := range server.samples {
			if age := tick - sample.tick; age >= 0 && age < int64(len(server.samples)) {
				row.UploadMbps += float64(sample.Upload) * 8 / 1_000_000 / bandwidthWindow.Seconds()
				row.DownloadMbps += float64(sample.Download) * 8 / 1_000_000 / bandwidthWindow.Seconds()
			}
		}
		if row.UploadMbps == 0 && row.DownloadMbps == 0 && row.WaitingUpload+row.WaitingDownload+server.inflight == 0 {
			continue
		}
		status.ActiveServers++
		if row.WaitingUpload+row.WaitingDownload > 0 {
			status.WaitingServers++
		}
		status.UploadMbps += row.UploadMbps
		status.DownloadMbps += row.DownloadMbps
		status.Servers = append(status.Servers, row)
	}
	return status
}
func (s *Server) bandwidthStatus() bandwidthStatus {
	// Release the scheduler lock BEFORE looking up administrative names.
	status := s.bandwidth.snapshot()
	if len(status.Servers) == 0 {
		return status
	}
	wanted := make(map[string]struct{}, len(status.Servers))
	for _, row := range status.Servers {
		wanted[row.ServerID] = struct{}{}
	}
	s.mu.Lock()
	records := make(map[string]registrationRecord, len(status.Servers))
	for _, record := range s.registrations {
		if _, ok := wanted[record.ServerID]; !ok {
			continue
		}
		previous, exists := records[record.ServerID]
		if !exists || record.active() && !previous.active() || record.active() == previous.active() && (record.CreatedAt.After(previous.CreatedAt) || record.CreatedAt.Equal(previous.CreatedAt) && record.ID < previous.ID) {
			records[record.ServerID] = record
		}
	}
	for i := range status.Servers {
		status.Servers[i].Name = records[status.Servers[i].ServerID].Name
	}
	s.mu.Unlock()
	slices.SortFunc(status.Servers, func(a, b bandwidthRow) int { return strings.Compare(a.ServerID, b.ServerID) })
	return status
}

// One bounded read chunk establishes real download demand before requesting a
// grant. No idle read consumes tokens, and no speculative tunnel read loop is
// introduced. Read/write serialization is local to this connection only.
type bandwidthConn struct {
	net.Conn
	controller       *bandwidthController
	serverID         string
	ctx              context.Context
	readMu, writeMu  sync.Mutex
	pending          []byte
	pendingHandshake int
	handshake        tlsHandshakeTracker
	readErr          error
	stateMu          sync.Mutex
	deadlines        [2]time.Time
	changed, done    chan struct{}
	closed           bool
}

func newBandwidthConn(b *bandwidthController, id string, ctx context.Context, conn net.Conn) *bandwidthConn {
	return &bandwidthConn{Conn: conn, controller: b, serverID: id, ctx: ctx, handshake: newTLSHandshakeTracker(), changed: make(chan struct{}), done: make(chan struct{})}
}
func (c *bandwidthConn) state(direction int) (time.Time, <-chan struct{}, error) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.closed {
		return time.Time{}, c.changed, net.ErrClosed
	}
	if c.ctx.Err() != nil {
		return time.Time{}, c.changed, c.ctx.Err()
	}
	deadline := c.deadlines[direction]
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return deadline, c.changed, os.ErrDeadlineExceeded
	}
	return deadline, c.changed, nil
}
func (c *bandwidthConn) acquire(direction, want int, handshake bool) (*bandwidthRequest, error) {
	if _, _, err := c.state(direction); err != nil {
		return nil, err
	}
	controller := c.controller
	if handshake && controller.handshake != nil && controller.limited(c.serverID) {
		controller = controller.handshake
	}
	r := controller.enqueue(c.serverID, direction, want)
	for {
		deadline, changed, err := c.state(direction)
		if err != nil {
			controller.withdraw(r)
			return nil, err
		}
		var timer *time.Timer
		var timeout <-chan time.Time
		if !deadline.IsZero() {
			timer = time.NewTimer(time.Until(deadline))
			timeout = timer.C
		}
		select {
		case <-r.ready:
			if timer != nil {
				timer.Stop()
			}
			if _, _, err := c.state(direction); err != nil {
				controller.withdraw(r)
				return nil, err
			}
			if r.err != nil {
				return nil, r.err
			}
			return r, nil
		case <-changed:
		case <-timeout:
		case <-c.ctx.Done():
		case <-c.done:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}
func (c *bandwidthConn) consumeReadError() error {
	err := c.readErr
	var temporary net.Error
	if errors.As(err, &temporary) && (temporary.Timeout() || temporary.Temporary()) {
		// A deadline interrupts this Read, not every subsequent Read after reset.
		// Keep a data-bearing error until the pending bytes have all been returned.
		c.readErr = nil
	}
	return err
}

func (c *bandwidthConn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	if _, _, err := c.state(1); err != nil {
		return 0, err
	}
	if len(c.pending) == 0 {
		if c.readErr != nil {
			return 0, c.consumeReadError()
		}
		buffer := make([]byte, min(len(p), bandwidthChunk))
		n, err := c.Conn.Read(buffer)
		c.pending, c.readErr = buffer[:n], err
		if n == 0 {
			return 0, c.consumeReadError()
		}
		c.pendingHandshake = c.handshake.prefix(1, c.pending, true)
	}
	want := min(len(p), len(c.pending))
	if c.pendingHandshake > 0 {
		want = min(want, c.pendingHandshake)
	}
	r, err := c.acquire(1, want, c.pendingHandshake > 0)
	if err != nil {
		return 0, err
	} // Preserve data across an interruptible deadline.
	n := copy(p, c.pending[:r.granted])
	c.pending = c.pending[n:]
	c.pendingHandshake = max(0, c.pendingHandshake-n)
	r.controller.finish(r, n)
	if len(c.pending) == 0 {
		return n, c.consumeReadError()
	}
	return n, nil
}
func (c *bandwidthConn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	total := 0
	for len(p) > 0 {
		want := min(len(p), bandwidthChunk)
		handshake := c.handshake.prefix(0, p[:want], false)
		if handshake > 0 {
			want = handshake
		}
		r, err := c.acquire(0, want, handshake > 0)
		if err != nil {
			return total, err
		}
		reserved := r.granted
		n, err := c.Conn.Write(p[:reserved])
		// 只提交实际成功写出的记录，超时/部分写不会提前消耗识别状态。
		c.handshake.prefix(0, p[:n], true)
		r.controller.finish(r, n)
		total += n
		p = p[n:]
		if err != nil {
			return total, err
		}
		if n < reserved {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}

func (c *bandwidthConn) Close() error {
	c.stateMu.Lock()
	if !c.closed {
		c.closed = true
		close(c.done)
	}
	c.stateMu.Unlock()
	return c.Conn.Close()
}
func (c *bandwidthConn) setDeadline(direction int, t time.Time) error {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	// 底层更新与调度等待状态必须按同一顺序发布，避免并发设置/清除交错。
	var err error
	if direction == 0 {
		err = c.Conn.SetWriteDeadline(t)
	} else {
		err = c.Conn.SetReadDeadline(t)
	}
	if err != nil {
		return err
	}
	c.deadlines[direction] = t
	close(c.changed)
	c.changed = make(chan struct{})
	return nil
}
func (c *bandwidthConn) SetReadDeadline(t time.Time) error {
	return c.setDeadline(1, t)
}
func (c *bandwidthConn) SetWriteDeadline(t time.Time) error {
	return c.setDeadline(0, t)
}
func (c *bandwidthConn) SetDeadline(t time.Time) error {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if err := c.Conn.SetDeadline(t); err != nil {
		return err
	}
	c.deadlines = [2]time.Time{t, t}
	close(c.changed)
	c.changed = make(chan struct{})
	return nil
}
