package relay

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// 使用真实 WebSocket 验证 Pong 与业务数据共用读取路径，而不是模拟心跳结果。
func heartbeatSockets(t *testing.T) (context.Context, context.CancelFunc, *websocket.Conn, *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	accepted := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		accepted <- socket
		<-ctx.Done()
		socket.CloseNow()
	}))
	t.Cleanup(server.Close)
	t.Cleanup(cancel)
	peer, _, err := websocket.Dial(ctx, "ws"+server.URL[len("http"):], nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { peer.CloseNow() })
	select {
	case socket := <-accepted:
		t.Cleanup(func() { socket.CloseNow() })
		return ctx, cancel, socket, peer
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		return nil, nil, nil, nil
	}
}

func TestBandwidthHeartbeatSurvivesReadBackpressure(t *testing.T) {
	ctx, cancel, socket, peer := heartbeatSockets(t)
	stream := byteStream(ctx, socket).(*streamConn)
	peerStream := byteStream(ctx, peer)
	t.Cleanup(func() { stream.Close(); peerStream.Close() })
	controller := newBandwidthController(bandwidthPolicy{DownloadMbps: 0.001, DefaultWeight: 1})
	t.Cleanup(controller.close)
	limited := newBandwidthConn(controller, ServerID([]byte("heartbeat")), ctx, stream)
	payload := make([]byte, 128<<10)
	var children sync.WaitGroup
	children.Add(3)
	t.Cleanup(func() { cancel(); children.Wait() })
	written, copied, heartbeat := make(chan error, 1), make(chan error, 1), make(chan struct{})
	go func() { defer children.Done(); _, err := peerStream.Write(payload); written <- err }()
	go func() {
		defer children.Done()
		_, err := io.CopyN(io.Discard, limited, int64(len(payload)))
		copied <- err
	}()
	go func() {
		defer children.Done()
		defer close(heartbeat)
		keepAliveWithBackpressure(ctx, socket, stream.readBackpressure.Load, 10*time.Millisecond, 40*time.Millisecond)
	}()
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	check := time.NewTicker(time.Millisecond)
	defer check.Stop()
	for !stream.readBackpressure.Load() {
		select {
		case <-check.C:
		case <-heartbeat:
			t.Fatal("healthy data tunnel closed before backpressure was observed")
		case <-deadline.C:
			t.Fatal("bounded read pump did not apply backpressure")
		}
	}
	select {
	case <-heartbeat:
		t.Fatal("active throttling was mistaken for a missing Pong")
	case <-time.After(150 * time.Millisecond):
	}
	controller.update(bandwidthPolicy{DefaultWeight: 1})
	select {
	case err := <-copied:
		if err != nil {
			t.Fatalf("throttled transfer did not resume: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	ping, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	if err := socket.Ping(ping); err != nil {
		t.Fatalf("healthy tunnel lost Pong processing: %v", err)
	}
	cancel()
	<-heartbeat
}

func TestBandwidthHeartbeatStillClosesUnresponsivePeer(t *testing.T) {
	ctx, cancel, socket, _ := heartbeatSockets(t)
	stream := byteStream(ctx, socket).(*streamConn)
	t.Cleanup(func() { stream.Close() })
	done := make(chan struct{})
	go func() {
		defer close(done)
		keepAliveWithBackpressure(ctx, socket, stream.readBackpressure.Load, 5*time.Millisecond, 40*time.Millisecond)
	}()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("unpaused tunnel without a Pong was not closed")
	}
	if err := socket.Write(ctx, websocket.MessageBinary, []byte("probe")); err == nil {
		t.Fatal("heartbeat failure left the socket open")
	}
}

func TestBandwidthHeartbeatPauseAfterPingStarts(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		t.Run(map[bool]string{false: "resume", true: "cancel"}[canceled], func(t *testing.T) {
			ctx, cancel, socket, peer := heartbeatSockets(t)
			stream := byteStream(ctx, socket)
			t.Cleanup(func() { stream.Close() })
			var paused atomic.Bool
			paused.Store(true)
			observed := make(chan struct{}, 1)
			result := make(chan error, 1)
			go func() {
				result <- pingWhileReadable(ctx, socket, func() bool {
					select {
					case observed <- struct{}{}:
					default:
					}
					return paused.Load()
				}, 40*time.Millisecond)
			}()
			finished := false
			t.Cleanup(func() {
				cancel()
				if !finished {
					<-result
				}
			})
			select {
			case <-observed:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			select {
			case err := <-result:
				finished = true
				t.Fatalf("Pong wait expired during read backpressure: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			if canceled {
				cancel()
			} else {
				peerStream := byteStream(ctx, peer)
				t.Cleanup(func() { peerStream.Close() })
				paused.Store(false)
			}
			select {
			case err := <-result:
				finished = true
				if canceled && !errors.Is(err, context.Canceled) {
					t.Fatalf("cancellation did not join pending Ping: %v", err)
				}
				if !canceled && err != nil {
					t.Fatalf("Pong did not recover after read resumed: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("pending Ping did not finish")
			}
		})
	}
}
