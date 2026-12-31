package relay

import (
	"sync"
	"time"
)

const (
	// 启动预算独立于业务预算，所有服务器仍在同一个池中公平竞争。
	tlsHandshakeMbps  = 64
	tlsHandshakeBytes = 32 << 10
	tlsRecordBytes    = (16 << 10) + 2048
)

// 仅检查公开的 TLS 记录头，不解密或识别业务内容。原生 TLS 1.3 客户端的
// 第一个加密记录是 Finished；TLS 1.2 则等待两端 CCS 后的 Finished 记录。
// Spool 的 TCP TLS 不使用 0-RTT；每方向额度及时间窗口都限制异常握手。
type tlsHandshakeState struct {
	until    time.Time
	left     [2]int
	records  [2]tlsHandshakeRecord
	finished [2]bool
	done     bool
}

type tlsHandshakeRecord struct {
	header     [5]byte
	headerN    int
	remaining  int
	seen       bool
	ccs        bool
	finishing  bool
	isTLS13Fin bool
}

type tlsHandshakeTracker struct {
	mu    sync.Mutex
	state tlsHandshakeState
}

func newTLSHandshakeTracker() tlsHandshakeTracker {
	return tlsHandshakeTracker{state: tlsHandshakeState{
		until: time.Now().Add(handshakeTimeout),
		left:  [2]int{tlsHandshakeBytes, tlsHandshakeBytes},
	}}
}

func (t *tlsHandshakeTracker) prefix(direction int, p []byte, commit bool) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.state
	n := state.consume(direction, p)
	if commit {
		t.state = state
	}
	return n
}

func (s *tlsHandshakeState) consume(direction int, p []byte) int {
	if s.done || !time.Now().Before(s.until) {
		return 0
	}
	r := &s.records[direction]
	consumed := 0
	for len(p) > 0 && !s.done && s.left[direction] > 0 {
		if r.remaining == 0 && r.headerN < len(r.header) {
			value := p[0]
			// 初始必须是 Handshake；后续只接受握手阶段的标准记录类型。
			if r.headerN == 0 && ((!r.seen && value != 22) || (value != 20 && value != 22 && value != 23)) ||
				r.headerN == 1 && value != 3 || r.headerN == 2 && (value < 1 || value > 3) {
				s.done = true
				break
			}
			r.header[r.headerN] = value
			r.headerN++
			p = p[1:]
			consumed++
			s.left[direction]--
			if r.headerN < len(r.header) {
				continue
			}
			r.remaining = int(r.header[3])<<8 | int(r.header[4])
			if r.remaining == 0 || r.remaining > tlsRecordBytes {
				s.done = true
				break
			}
			r.finishing = r.ccs && r.header[0] == 22
			r.isTLS13Fin = direction == 0 && r.header[0] == 23
			r.seen = true
		}
		n := min(len(p), r.remaining, s.left[direction])
		p = p[n:]
		consumed += n
		s.left[direction] -= n
		r.remaining -= n
		if r.remaining == 0 {
			if r.header[0] == 20 {
				r.ccs = true
			}
			if r.finishing {
				s.finished[direction] = true
			}
			if r.isTLS13Fin || s.finished[0] && s.finished[1] {
				s.done = true
			}
			r.headerN = 0
		}
	}
	if s.left[direction] == 0 {
		s.done = true
	}
	return consumed
}
