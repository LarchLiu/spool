package relay

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/coder/websocket"
)

var (
	errInvalidEgressServer = errors.New("select an online server that has allowed relay outbound access")
	errEgressUnavailable   = errors.New("selected push egress server unavailable")
)

// TLS 不在出站节点终止。两端都只接受这两个 Google HTTPS 目的地。
func validEgressTarget(address string) bool {
	return address == "oauth2.googleapis.com:443" || address == "fcm.googleapis.com:443"
}

// SetEgressEnabled 设置本机授权。撤销时立即取消已有拨号和隧道。
func (h *Host) SetEgressEnabled(enabled bool) {
	h.mu.Lock()
	if enabled && h.egressCancel == nil && h.ctx.Err() == nil {
		h.egressCtx, h.egressCancel = context.WithCancel(h.ctx)
	} else if !enabled && h.egressCancel != nil {
		h.egressCancel()
		h.egressCtx, h.egressCancel = nil, nil
	}
	h.mu.Unlock()
	h.notifyAdmission()
}

func (h *Host) EgressEnabled() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.egressCtx != nil && h.egressCtx.Err() == nil
}

func (h *Host) releaseSlotLocked() {
	h.reserved--
	close(h.slotsChanged)
	h.slotsChanged = make(chan struct{})
}

// 在控制循环内捕获当前授权。等待者有独立上限，且不阻塞控制循环。
func (h *Host) startEgress(session context.Context, control *websocket.Conn, m controlMessage) bool {
	if !validEgressTarget(m.Target) {
		return false
	}
	h.mu.Lock()
	permission := h.egressCtx
	if permission == nil || permission.Err() != nil || h.egressWaiting >= h.limit {
		h.mu.Unlock()
		return false
	}
	h.egressWaiting++
	h.mu.Unlock()
	h.workers.Add(1)
	go func() {
		defer h.workers.Done()
		h.openEgress(session, permission, control, m)
	}()
	return true
}

func (h *Host) reserveEgressSlot(ctx context.Context) bool {
	for {
		h.mu.Lock()
		if ctx.Err() != nil {
			h.egressWaiting--
			h.mu.Unlock()
			return false
		}
		if h.reserved < h.limit {
			h.egressWaiting--
			h.reserved++
			h.mu.Unlock()
			return true
		}
		changed := h.slotsChanged
		h.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
		}
	}
}

func (h *Host) openEgress(session, permission context.Context, control *websocket.Conn, m controlMessage) {
	joined := false
	defer func() {
		if !joined {
			_ = writeControl(session, control, controlMessage{Type: "reject", ID: m.ID})
		}
	}()
	// 工作期限始终短且有界，包括等待本机连接名额。
	ctx, cancel := context.WithTimeout(session, 30*time.Second)
	defer cancel()
	stopPermission := context.AfterFunc(permission, cancel)
	defer stopPermission()
	if permission.Err() != nil {
		cancel()
	}
	joinCtx, joinCancel := context.WithTimeout(ctx, handshakeTimeout)
	defer joinCancel()
	if !h.reserveEgressSlot(joinCtx) {
		return
	}
	defer func() { h.mu.Lock(); h.releaseSlotLocked(); h.mu.Unlock() }()

	// 先验证 Relay 仍允许加入配对，并把数据通道的关闭关联到实际拨号。
	socket, err := dialWebsocket(joinCtx, h.HTTPClient, h.URL, "/v1/data/"+m.ID, m.Secret)
	if err != nil {
		return
	}
	joined = true
	stream := byteStreamWithEOF(ctx, socket, cancel)
	defer stream.Close()
	go keepAlive(ctx, socket)
	deadline, _ := joinCtx.Deadline()
	_ = stream.SetReadDeadline(deadline)
	hello, err := readEgressClientHello(stream, m.Target)
	joinCancel()
	if err != nil || ctx.Err() != nil || permission.Err() != nil {
		return
	}
	_ = stream.SetReadDeadline(time.Time{})

	dialCtx, dialCancel := context.WithTimeout(ctx, 5*time.Second)
	var remote net.Conn
	if h.egressDial == nil {
		remote, err = dialGoogleEgress(dialCtx, m.Target, h.EgressProxy)
	} else {
		remote, err = h.egressDial(dialCtx, "tcp", m.Target)
	}
	dialCancel()
	if err != nil {
		return
	}
	defer remote.Close()
	stopRemote := context.AfterFunc(ctx, func() { remote.Close() })
	defer stopRemote()
	if ctx.Err() != nil || permission.Err() != nil {
		return
	}
	if _, err := io.Copy(remote, bytes.NewReader(hello)); err != nil {
		return
	}

	done := make(chan struct{}, 2)
	go func() {
		_ = copyEgressTLSRecords(remote, stream)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.CopyBuffer(stream, remote, make([]byte, 32<<10))
		done <- struct{}{}
	}()
	<-done
	cancel()
	remote.Close()
	stream.Close()
	<-done
}

// TLS 仍端到端加密；只约束发往目标的记录边界，不解密任何载荷。
func copyEgressTLSRecords(dst io.Writer, src io.Reader) error {
	const recordSize = (1 << 14) + 2048 // TLS 1.2 密文上限；TLS 1.3 更小。
	var record [5 + recordSize]byte
	for {
		if _, err := io.ReadFull(src, record[:5]); err != nil {
			return err
		}
		n := int(binary.BigEndian.Uint16(record[3:5]))
		if record[0] < 20 || record[0] > 23 || record[1] != 3 || record[2] < 1 || record[2] > 3 || n > recordSize {
			return errors.New("invalid egress TLS record")
		}
		if _, err := io.ReadFull(src, record[5:5+n]); err != nil {
			return err
		}
		if _, err := io.Copy(dst, bytes.NewReader(record[:5+n])); err != nil {
			return err
		}
	}
}

func (s *Server) setEgress(h *registeredHost, enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.hosts[h.id] != h || h.egress == enabled {
		return
	}
	h.egress = enabled
	if !enabled && s.egressRoute.id == h.id {
		// 即使以后重新授权，旧操作也不能恢复或使用新的配对。
		s.rotateEgressRouteLocked()
	}
}

type egressServerStatus struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Connected bool   `json:"connected"`
	Allowed   bool   `json:"allowed"`
}

// Caller holds s.mu. Include offline registrations so a saved choice remains
// understandable after a disconnect/restart; offline/disabled entries cannot
// be newly selected.
func (s *Server) egressServersLocked() []egressServerStatus {
	list := []egressServerStatus{}
	for _, record := range s.registrations {
		if !record.active() || record.ServerID == "" {
			continue
		}
		h := s.hosts[record.ServerID]
		connected := h != nil && h.ctx.Err() == nil
		list = append(list, egressServerStatus{ID: record.ServerID, Name: record.Name, Connected: connected, Allowed: connected && h.egress})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Name == list[j].Name {
			return list[i].ID < list[j].ID
		}
		return list[i].Name < list[j].Name
	})
	return list
}

// 每次操作（包括 OAuth 刷新）绑定一个不可变的路由代次。
type egressRoute struct {
	id     string
	ctx    context.Context
	cancel context.CancelFunc
}

// 调用方持有 s.mu，且已将成功持久化的设置发布到 s.settings。
func (s *Server) rotateEgressRouteLocked() {
	if old := s.egressRoute; old != nil {
		old.cancel()
		for _, p := range s.pending {
			if p.egress == old {
				p.cancel()
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.egressRoute = &egressRoute{id: s.settings.FCMEgressServer, ctx: ctx, cancel: cancel}
}

// 合并调用方与代次的取消信号。net/http 的建连上下文可能脱离请求取消，
// 因此操作本身和底层拨号分别显式绑定。
func bindEgressContext(parent, lifetime context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(lifetime, cancel)
	if lifetime.Err() != nil {
		cancel()
	}
	return ctx, func() { stop(); cancel() }
}

func (s *Server) fcmRequestClient(ctx context.Context, baseClient *http.Client) (context.Context, *http.Client, func(), func(), error) {
	noop := func() {}
	if s == nil {
		return ctx, baseClient, noop, noop, nil
	}
	s.mu.Lock()
	route := s.egressRoute
	h := s.hosts[route.id]
	available := !s.closed && (route.id == "" || h != nil && h.egress && h.ctx.Err() == nil)
	s.mu.Unlock()
	if !available {
		return ctx, nil, noop, noop, errEgressUnavailable
	}
	operation, cancel := bindEgressContext(ctx, route.ctx)
	if h != nil {
		var stop context.CancelFunc
		operation, stop = bindEgressContext(operation, h.ctx)
		parentCancel := cancel
		cancel = func() { stop(); parentCancel() }
	}
	base := baseClient.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	original, ok := base.(*http.Transport)
	if !ok {
		if route.id == "" {
			return operation, baseClient, noop, cancel, nil
		}
		cancel()
		return ctx, nil, noop, noop, errors.New("push transport does not support egress")
	}
	transport := original.Clone()
	transport.DisableKeepAlives = true
	var connectionsMu sync.Mutex
	var connections []net.Conn
	closeConnections := func() {
		connectionsMu.Lock()
		closing := connections
		connections = nil
		connectionsMu.Unlock()
		for _, conn := range closing {
			conn.Close()
		}
	}
	stopConnections := context.AfterFunc(operation, closeConnections)
	wrapDial := func(dial func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
		return func(ctx context.Context, network, address string) (net.Conn, error) {
			ctx, cancel := bindEgressContext(ctx, operation)
			defer cancel()
			if route.ctx.Err() != nil || ctx.Err() != nil {
				return nil, context.Canceled
			}
			conn, err := dial(ctx, network, address)
			if err != nil {
				return nil, err
			}
			connectionsMu.Lock()
			if route.ctx.Err() != nil || operation.Err() != nil || ctx.Err() != nil {
				connectionsMu.Unlock()
				conn.Close()
				return nil, context.Canceled
			}
			connections = append(connections, conn)
			connectionsMu.Unlock()
			return conn, nil
		}
	}
	if route.id == "" {
		dial := original.DialContext
		if dial == nil {
			if original.Dial != nil {
				dial = func(_ context.Context, network, address string) (net.Conn, error) {
					return original.Dial(network, address)
				}
			} else {
				dial = (&net.Dialer{}).DialContext
			}
		}
		transport.DialContext = wrapDial(dial)
		if original.DialTLSContext != nil {
			transport.DialTLSContext = wrapDial(original.DialTLSContext)
		} else if original.DialTLS != nil {
			transport.DialTLSContext = wrapDial(func(_ context.Context, network, address string) (net.Conn, error) {
				return original.DialTLS(network, address)
			})
		}
	} else {
		transport.Proxy = nil
		transport.DialTLSContext, transport.DialTLS = nil, nil
		if transport.TLSClientConfig == nil {
			transport.TLSClientConfig = &tls.Config{}
		}
		transport.TLSClientConfig.ServerName = ""
		transport.TLSClientConfig.InsecureSkipVerify = false
		transport.TLSClientConfig.EncryptedClientHelloConfigList = nil
		transport.DialContext = wrapDial(func(ctx context.Context, _, address string) (net.Conn, error) {
			return s.dialEgress(ctx, route, h, address)
		})
	}
	client := *baseClient
	client.Transport = transport
	return operation, &client, closeConnections, func() {
		cancel()
		stopConnections()
		closeConnections()
		transport.CloseIdleConnections()
	}, nil
}

func (s *Server) reserveEgressPair(ctx context.Context, route *egressRoute, h *registeredHost) (*relayPair, error) {
	for reclaimed := false; ; reclaimed = true {
		s.mu.Lock()
		if s.closed || s.egressRoute != route || s.hosts[h.id] != h || !h.egress || h.ctx.Err() != nil {
			s.mu.Unlock()
			return nil, errEgressUnavailable
		}
		if err := ctx.Err(); err != nil {
			s.mu.Unlock()
			return nil, err
		}
		if s.connections < s.opts.MaxConnections && len(h.pairs) < s.opts.MaxConnectionsPerHost {
			pair := s.reservePairLocked(h, route)
			s.mu.Unlock()
			return pair, nil
		}
		changed := s.pairChanged
		s.mu.Unlock()
		if !reclaimed {
			h.web.closeIdle()
			continue
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-route.ctx.Done():
			return nil, errEgressUnavailable
		case <-h.ctx.Done():
			return nil, errEgressUnavailable
		}
	}
}

func (s *Server) egressOpenCurrent(h *registeredHost, message controlMessage) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	pair := h.pairs[message.ID]
	return pair != nil && pair.egress == s.egressRoute && pair.secret == message.Secret && pair.ctx.Err() == nil
}

func (s *Server) dialEgress(ctx context.Context, route *egressRoute, h *registeredHost, address string) (net.Conn, error) {
	if !validEgressTarget(address) {
		return nil, errors.New("egress destination is not allowed")
	}
	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	p, err := s.reserveEgressPair(ctx, route, h)
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			s.releasePair(p)
		}
	}()
	select {
	case h.open <- controlMessage{Type: "egress_open", ID: p.id, Secret: p.secret, Target: address}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.ctx.Done():
		return nil, p.ctx.Err()
	}
	select {
	case socket := <-p.data:
		stream := byteStream(p.ctx, socket)
		// FCM 不计入原生与 Web/PWA 客户流量。
		conn := &webConn{Conn: stream, release: func() { s.releasePair(p) }}
		context.AfterFunc(p.ctx, func() { conn.Close() })
		go keepAliveStream(p.ctx, socket, stream)
		success = true
		return conn, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.ctx.Done():
		return nil, p.ctx.Err()
	}
}
