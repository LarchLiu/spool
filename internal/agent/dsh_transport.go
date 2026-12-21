package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const (
	dshMaxMessage = 16 << 20
	dshMaxStreams = 256
	// 子树快照共享低优先级预算，为根 follow、事件和控制读取保留容量。
	dshObserverStreams = 16
	dshReservedStreams = 32
)

var (
	errDSHResponseEnvelopeInvalid = errors.New("DSH invalid response envelope")
	errDSHResponseResultMissing   = errors.New("DSH response has no result")
	errDSHResponseValueMissing    = errors.New("DSH response value is missing")
)

// dshRemoteError 保留上游错误码；业务失败不能被 HTTP 200 掩盖。
type dshRemoteError struct {
	Code    string          `json:"code"`
	Message string          `json:"message"`
	Details json.RawMessage `json:"details,omitempty"`
}

func (e *dshRemoteError) Error() string { return "DSH " + e.Code + ": " + e.Message }

// dshLocalRequestError 表示在发出任何 HTTP 字节前的本地序列化或体积校验失败，不可能产生远端写入。
type dshLocalRequestError struct{ err error }

func (e dshLocalRequestError) Error() string { return e.err.Error() }
func (e dshLocalRequestError) Unwrap() error { return e.err }

type dshWireFrame struct {
	Type     string          `json:"type"`
	StreamID string          `json:"streamId"`
	Value    json.RawMessage `json:"value"`
	Error    *dshRemoteError `json:"error"`
}
type dshStream struct {
	client   *dshClient
	id       string
	frames   chan dshWireFrame
	once     sync.Once
	observer bool
}

func (s *dshStream) close() {
	s.once.Do(func() {
		s.client.removeStream(s.id)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = s.client.write(ctx, map[string]any{"type": "cancel", "streamId": s.id})
	})
}
func (s *dshStream) next(ctx context.Context, value any) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.client.ctx.Done():
		return s.client.failure()
	case f := <-s.frames:
		switch f.Type {
		case "error":
			if f.Error != nil {
				return f.Error
			}
			return errors.New("DSH stream failed")
		case "end":
			return io.EOF
		case "item":
			if value == nil {
				return nil
			}
			if len(f.Value) == 0 {
				return errors.New("DSH stream item has no value")
			}
			return json.Unmarshal(f.Value, value)
		default:
			return errors.New("DSH invalid stream frame")
		}
	}
}

type dshClient struct {
	ctx           context.Context
	cancel        context.CancelFunc
	origin        *url.URL
	http          *http.Client
	socket        *websocket.Conn
	seq           atomic.Uint64
	mu            sync.Mutex
	writeMu       sync.Mutex
	streams       map[string]*dshStream
	observers     int
	streamChanged chan struct{}
	err           error
	done          chan struct{}
}

func connectDSH(ctx context.Context, startup *url.URL) (*dshClient, error) {
	if startup.Scheme != "http" || startup.Hostname() != "127.0.0.1" || startup.Port() == "" || startup.User != nil {
		return nil, errors.New("DSH did not publish a loopback HTTP listener")
	}
	token := startup.Query().Get("token")
	if token == "" {
		return nil, errors.New("DSH startup token is missing")
	}
	origin := &url.URL{Scheme: startup.Scheme, Host: startup.Host}
	jar, _ := cookiejar.New(nil)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	hc := &http.Client{Jar: jar, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	exchange := origin.ResolveReference(&url.URL{Path: "/connect"})
	q := url.Values{"token": {token}, "interactions": {"answer"}}
	exchange.RawQuery = q.Encode()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, exchange.String(), nil)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, errors.New("DSH authentication exchange failed")
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || len(jar.Cookies(origin)) == 0 {
		return nil, fmt.Errorf("DSH authentication rejected (%d)", resp.StatusCode)
	}
	mux := origin.ResolveReference(&url.URL{Path: "/api/remote.mux"})
	mux.Scheme = "ws"
	socket, _, err := websocket.Dial(ctx, mux.String(), &websocket.DialOptions{HTTPClient: hc})
	if err != nil {
		return nil, errors.New("DSH mux connection failed")
	}
	socket.SetReadLimit(dshMaxMessage)
	life, cancel := context.WithCancel(context.Background())
	c := &dshClient{ctx: life, cancel: cancel, origin: origin, http: hc, socket: socket, streams: map[string]*dshStream{}, done: make(chan struct{})}
	go c.readLoop()
	go c.heartbeat()
	return c, nil
}
func (c *dshClient) failure() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	return errors.New("DSH connection closed")
}
func (c *dshClient) removeStream(id string) {
	c.mu.Lock()
	if stream := c.streams[id]; stream != nil {
		if stream.observer {
			c.observers--
		}
		delete(c.streams, id)
		if c.streamChanged != nil {
			close(c.streamChanged)
			c.streamChanged = nil
		}
	}
	c.mu.Unlock()
}
func (c *dshClient) fail(err error) {
	c.mu.Lock()
	if c.err == nil {
		c.err = err
	}
	c.mu.Unlock()
	c.cancel()
}
func (c *dshClient) readLoop() {
	defer close(c.done)
	defer c.cancel()
	for {
		_, body, err := c.socket.Read(c.ctx)
		if err != nil {
			c.fail(errors.New("DSH mux disconnected"))
			return
		}
		var frame dshWireFrame
		if json.Unmarshal(body, &frame) != nil || frame.StreamID == "" || (frame.Type != "item" && frame.Type != "error" && frame.Type != "end") {
			c.fail(errors.New("DSH invalid mux frame"))
			return
		}
		c.mu.Lock()
		s := c.streams[frame.StreamID]
		c.mu.Unlock()
		if s == nil {
			continue
		}
		select {
		case s.frames <- frame:
		default:
			c.fail(errors.New("DSH stream buffer exceeded"))
			return
		}
	}
}
func (c *dshClient) write(ctx context.Context, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(body) > dshMaxMessage {
		return errors.New("DSH message is too large")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.ctx.Err() != nil {
		return c.failure()
	}
	// WebSocket 会在写入 context 取消时关闭整条连接。已经开始的 mux 帧
	// 使用连接生命周期和短期限完成，不让单个请求取消中断其他流。
	writeCtx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()
	return c.socket.Write(writeCtx, websocket.MessageText, body)
}
func (c *dshClient) open(ctx context.Context, endpoint string, args any) (*dshStream, error) {
	return c.openStream(ctx, endpoint, args, false)
}

func (c *dshClient) openStream(ctx context.Context, endpoint string, args any, observer bool) (*dshStream, error) {
	id := strconv.FormatUint(c.seq.Add(1), 10)
	s := &dshStream{client: c, id: id, frames: make(chan dshWireFrame, 128), observer: observer}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c.mu.Lock()
		if !observer && len(c.streams) >= dshMaxStreams {
			c.mu.Unlock()
			return nil, errors.New("DSH stream limit exceeded")
		}
		if !observer || c.observers < dshObserverStreams && len(c.streams) < dshMaxStreams-dshReservedStreams {
			c.streams[id] = s
			if observer {
				c.observers++
			}
			c.mu.Unlock()
			break
		}
		if c.streamChanged == nil {
			c.streamChanged = make(chan struct{})
		}
		changed := c.streamChanged
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.ctx.Done():
			return nil, c.failure()
		case <-changed:
		}
	}
	if err := c.write(ctx, map[string]any{"type": "open", "streamId": id, "endpoint": endpoint, "payload": map[string]any{"args": args}}); err != nil {
		c.removeStream(id)
		return nil, err
	}
	return s, nil
}
func (c *dshClient) call(ctx context.Context, method string, args any, out any) error {
	return c.callWithTimeout(ctx, method, args, out, 30*time.Second)
}

// 只有已核实的长维护调用使用专用期限，普通 RPC 保持原有上限。
func (c *dshClient) callWithTimeout(ctx context.Context, method string, args any, out any, limit time.Duration) error {
	if c.ctx.Err() != nil {
		return c.failure()
	}
	id := strconv.FormatUint(c.seq.Add(1), 10)
	body, err := json.Marshal(map[string]any{"type": "client-request", "rpcId": id, "method": method, "payload": map[string]any{"args": args}})
	if err != nil {
		return dshLocalRequestError{err: err}
	}
	requestLimit := dshMaxMessage
	if method == "commands/execute" {
		requestLimit = dshMaxCommandRequest
	}
	if len(body) > requestLimit {
		return dshLocalRequestError{err: errors.New("DSH request is too large")}
	}
	requestCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	endpoint := c.origin.ResolveReference(&url.URL{Path: "/api/" + method})
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return dshLocalRequestError{err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return errors.New("DSH request failed; its result may be unconfirmed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("DSH request rejected (%d)", resp.StatusCode)
	}
	responseLimit := dshMaxMessage
	if method == "session/attachment" {
		responseLimit = dshMaxAttachmentResponse
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(responseLimit)+1))
	if err != nil || len(data) > responseLimit {
		return errors.New("DSH response limit exceeded")
	}
	var envelope struct {
		Type   string `json:"type"`
		RPCID  string `json:"rpcId"`
		Result struct {
			OK    bool            `json:"ok"`
			Value json.RawMessage `json:"value"`
			Error *dshRemoteError `json:"error"`
		} `json:"result"`
	}
	if err = json.Unmarshal(data, &envelope); err != nil || envelope.Type != "server-response" || envelope.RPCID != id {
		return errDSHResponseEnvelopeInvalid
	}
	if !envelope.Result.OK {
		if envelope.Result.Error != nil {
			return envelope.Result.Error
		}
		return errDSHResponseResultMissing
	}
	if out == nil {
		return nil
	}
	if len(envelope.Result.Value) == 0 {
		return errDSHResponseValueMissing
	}
	return json.Unmarshal(envelope.Result.Value, out)
}
func (c *dshClient) heartbeat() {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
			err := c.socket.Ping(ctx)
			cancel()
			if err != nil {
				c.fail(errors.New("DSH heartbeat failed"))
				return
			}
		}
	}
}
func (c *dshClient) Close() {
	c.cancel()
	_ = c.socket.CloseNow()
	<-c.done
	if t, ok := c.http.Transport.(*http.Transport); ok {
		t.CloseIdleConnections()
	}
}
func dshArgs(request any) map[string]any { return map[string]any{"request": request} }
func validDSHID(id string) bool {
	return id != "" && len(id) <= 512 && !strings.ContainsAny(id, "\x00\r\n")
}
