package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// 在字节已发出但 Write 尚未返回时暂停，模拟发送完成边界的抢占。
type dshPausedWriteConn struct {
	net.Conn
	pause   atomic.Bool
	written chan struct{}
	resume  chan struct{}
	closed  chan struct{}
	once    sync.Once
}

func (c *dshPausedWriteConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if err == nil && c.pause.CompareAndSwap(true, false) {
		close(c.written)
		select {
		case <-c.resume:
		case <-c.closed:
		}
	}
	return n, err
}

func (c *dshPausedWriteConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

func TestDSHMuxReadbackCancellationDuringWrite(t *testing.T) {
	serverDone := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(serverDone)
		socket, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer socket.CloseNow()
		for {
			_, body, err := socket.Read(r.Context())
			if err != nil {
				return
			}
			var frame struct {
				Type, StreamID, Endpoint string
			}
			if err := json.Unmarshal(body, &frame); err != nil {
				return
			}
			// 第一次快照保持挂起；取消后仍须能在同一 mux 读取新流。
			if frame.Type == "open" && frame.Endpoint == "probe" {
				body, _ := json.Marshal(map[string]any{"type": "item", "streamId": frame.StreamID, "value": true})
				if socket.Write(r.Context(), websocket.MessageText, body) != nil {
					return
				}
			}
		}
	}))
	t.Cleanup(server.Close)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	t.Cleanup(transport.CloseIdleConnections)
	var connection *dshPausedWriteConn
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		connection = &dshPausedWriteConn{Conn: conn, written: make(chan struct{}), resume: make(chan struct{}), closed: make(chan struct{})}
		return connection, nil
	}
	socket, _, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{HTTPClient: &http.Client{Transport: transport}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	client := &dshClient{ctx: ctx, cancel: stop, http: &http.Client{Transport: transport}, socket: socket, streams: map[string]*dshStream{}, done: make(chan struct{})}
	go client.readLoop()
	t.Cleanup(func() { client.Close(); <-serverDone })
	var resume sync.Once
	release := func() { resume.Do(func() { close(connection.resume) }) }
	t.Cleanup(release)
	connection.pause.Store(true)
	readCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		stream, err := client.open(readCtx, "session/follow", map[string]any{})
		if err == nil {
			err = stream.next(readCtx, nil)
			stream.close()
		}
		finished <- err
	}()
	t.Cleanup(func() { release(); cancel(); <-done })
	select {
	case <-connection.written:
	case <-time.After(3 * time.Second):
		t.Fatal("快照请求没有到达受控写入边界")
	}
	cancel()
	select {
	case <-connection.closed:
		t.Fatal("日志回读取消关闭了仍在完成写入的共享 mux")
	case <-time.After(100 * time.Millisecond):
		// 保持写入挂起，给 WebSocket 的取消回调实际执行机会。
	}
	release()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("日志回读未返回调用者取消：%v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("日志回读取消没有完成")
	}
	probeCtx, cancelProbe := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancelProbe()
	probe, err := client.open(probeCtx, "probe", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	defer probe.close()
	var value bool
	if err := probe.next(probeCtx, &value); err != nil || !value || client.ctx.Err() != nil {
		t.Fatalf("取消后共享 mux 不可复用：value=%v err=%v host=%v", value, err, client.ctx.Err())
	}
	cancelledCtx, cancelBeforeWrite := context.WithCancel(t.Context())
	cancelBeforeWrite()
	if err := client.write(cancelledCtx, map[string]any{"type": "cancel", "streamId": "never-opened"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消的请求仍尝试写入 mux：%v", err)
	}
}
