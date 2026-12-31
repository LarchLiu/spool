package relay

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestBandwidthLowRateSurvivesIdleWorkerRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := ServerID([]byte("slow intermittent server"))
		b := testBandwidthController(t, bandwidthPolicy{Servers: map[string]bandwidthServerPolicy{id: {UploadMbps: 0.00000008}}})
		c := newBandwidthConn(b, id, t.Context(), &bandwidthTestConn{writer: io.Discard})
		if _, err := c.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		b.mu.Lock()
		retained, running := b.servers[id] != nil, b.running
		b.mu.Unlock()
		if !retained || running || b.snapshot().ActiveServers != 0 {
			t.Fatal("低速额度必须保留，但不能维持空闲 worker 或活跃统计")
		}
		start := time.Now()
		if _, err := c.Write([]byte("y")); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed < 98*time.Second {
			t.Fatalf("重启 worker 重置了低速桶：%s", elapsed)
		}
		time.Sleep(101 * time.Second)
		synctest.Wait()
		// 恢复后的额度可在下一次活动结束时回收，不积累永久休眠状态。
		r := b.enqueue(id, 1, 1)
		<-r.ready
		b.finish(r, 1)
		time.Sleep(bandwidthWindow)
		synctest.Wait()
		b.mu.Lock()
		retained = b.servers[id] != nil
		b.mu.Unlock()
		if retained {
			t.Fatal("已恢复的低速桶未被回收")
		}
	})
}

func TestBandwidthTrafficCountsSuccessfulChunksAcrossMidnight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := ServerID([]byte("midnight chunks"))
		b := testBandwidthController(t, bandwidthPolicy{UploadMbps: 0.000008})
		traffic := &dailyTraffic{bandwidth: b}
		pair := &relayPair{id: "p", host: &registeredHost{id: id}, ctx: t.Context()}
		conn := traffic.wrap(pair, &bandwidthTestConn{writer: io.Discard})
		midnight := time.Date(2000, 1, 2, 0, 0, 0, 0, time.UTC)
		time.Sleep(midnight.Add(-100 * time.Second).Sub(time.Now()))
		start := time.Now()
		done := make(chan error, 1)
		go func() { _, err := conn.Write(make([]byte, 256)); done <- err }()
		time.Sleep(50 * time.Second)
		synctest.Wait()
		shard := &traffic.shards[int(pair.id[0])%len(traffic.shards)]
		day := start.Unix() / secondsPerDay
		shard.mu.Lock()
		before := shard.deltas[trafficKey{day: day, serverID: id}].Upload
		shard.mu.Unlock()
		if before != 51 {
			t.Fatalf("成功分块未即时计量：%d，预期 51", before)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		shard.mu.Lock()
		before = shard.deltas[trafficKey{day: day, serverID: id}].Upload
		after := shard.deltas[trafficKey{day: day + 1, serverID: id}].Upload
		shard.mu.Unlock()
		if before != 100 || after != 156 {
			t.Fatalf("UTC 日期未按实际转发拆分：%d / %d", before, after)
		}
	})
}

func TestBandwidthTrafficCountsBufferedDownloadBeforeCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := ServerID([]byte("buffered download"))
		b := testBandwidthController(t, bandwidthPolicy{TotalMbps: 0.000008})
		traffic := &dailyTraffic{bandwidth: b}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		pair := &relayPair{id: "p", host: &registeredHost{id: id}, ctx: ctx}
		conn := traffic.wrap(pair, &bandwidthTestConn{reader: bytes.NewReader([]byte("abc")), writer: io.Discard})
		if _, err := conn.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err := conn.Read(make([]byte, 3)); done <- err }()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		shard := &traffic.shards[int(pair.id[0])%len(traffic.shards)]
		shard.mu.Lock()
		got := shard.deltas[trafficKey{day: time.Now().Unix() / secondsPerDay, serverID: id}]
		shard.mu.Unlock()
		if got != (trafficTotals{Upload: 1, Download: 3}) {
			t.Fatalf("日报应计量隧道实际 I/O，而不是消费侧交付：%+v", got)
		}
	})
}

type bandwidthDeadlineConn struct {
	bandwidthTestConn
	mu      sync.Mutex
	times   [2]time.Time
	entered chan struct{}
	release chan struct{}
}

func (c *bandwidthDeadlineConn) set(direction int, at time.Time) error {
	c.mu.Lock()
	if direction < 0 {
		c.times = [2]time.Time{at, at}
	} else {
		c.times[direction] = at
	}
	c.mu.Unlock()
	if !at.IsZero() {
		close(c.entered)
		<-c.release
	}
	return nil
}
func (c *bandwidthDeadlineConn) SetDeadline(at time.Time) error      { return c.set(-1, at) }
func (c *bandwidthDeadlineConn) SetReadDeadline(at time.Time) error  { return c.set(1, at) }
func (c *bandwidthDeadlineConn) SetWriteDeadline(at time.Time) error { return c.set(0, at) }

func TestBandwidthConcurrentDeadlinePublication(t *testing.T) {
	for _, kind := range []string{"read", "write", "both"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := testBandwidthController(t, bandwidthValue(nil))
				raw := &bandwidthDeadlineConn{bandwidthTestConn: bandwidthTestConn{writer: io.Discard, reader: bytes.NewReader([]byte("xy"))}, entered: make(chan struct{}), release: make(chan struct{})}
				c := newBandwidthConn(b, ServerID([]byte(kind)), t.Context(), raw)
				set := c.SetDeadline
				if kind == "read" {
					set = c.SetReadDeadline
				}
				if kind == "write" {
					set = c.SetWriteDeadline
				}
				done := make(chan error, 2)
				var workers sync.WaitGroup
				workers.Add(2)
				t.Cleanup(func() { workers.Wait() })
				go func() { defer workers.Done(); done <- set(time.Now().Add(time.Second)) }()
				<-raw.entered
				started := make(chan struct{})
				go func() { defer workers.Done(); close(started); done <- set(time.Time{}) }()
				<-started
				// mutex 等待不属于 synctest 的 durable block，不能在此使用 Wait。
				runtime.Gosched()
				close(raw.release)
				for i := 0; i < 2; i++ {
					if err := <-done; err != nil {
						t.Fatal(err)
					}
				}
				c.stateMu.Lock()
				wrapped := c.deadlines
				c.stateMu.Unlock()
				raw.mu.Lock()
				underlying := raw.times
				raw.mu.Unlock()
				if wrapped != underlying || wrapped != ([2]time.Time{}) {
					t.Fatalf("并发清除后的 deadline 不一致：包装层 %v，底层 %v", wrapped, underlying)
				}
				time.Sleep(2 * time.Second)
				for i := 0; i < 2; i++ {
					var err error
					if kind == "read" {
						_, err = c.Read(make([]byte, 1))
					} else {
						_, err = c.Write([]byte("x"))
					}
					if err != nil {
						t.Fatalf("清除后第 %d 次 I/O：%v", i+1, err)
					}
				}
			})
		})
	}
}

func TestBandwidthSettingsStorageSizeIsAtomic(t *testing.T) {
	s := testBroker(t)
	if err := s.updateSettings(settingsInput{Bandwidth: &bandwidthPolicy{TotalMbps: 10}}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.opts.DataDir, "settings.json")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	status := s.settingsStatus()
	body, _ := json.Marshal(settingsInput{BrowserOrigin: "https://" + strings.Repeat("a", 80_000) + ".invalid", Bandwidth: &bandwidthPolicy{TotalMbps: 1}})
	if len(body) >= maxRelaySettingsBytes {
		t.Fatal("请求夹具应在请求大小上限内")
	}
	if response := adminRequest(t, s, "PUT", "/v1/settings", testAdminToken, string(body)); response.Code != http.StatusBadRequest {
		t.Fatal(response.Code, response.Body)
	}
	s.mu.Lock()
	next := s.settings
	next.DetectedOrigin = strings.Repeat("x", maxRelaySettingsBytes)
	err = s.saveSettingsLocked(next)
	s.mu.Unlock()
	if !errors.Is(err, errSettingsTooLarge) {
		t.Fatalf("最终序列化长度未验证：%v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(original, got) || !reflect.DeepEqual(status.Bandwidth, s.settingsStatus().Bandwidth) {
		t.Fatal("拒绝超限配置时改变了持久化或实时策略", err)
	}
	loaded, err := NewServer(s.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer loaded.Close()
	if !reflect.DeepEqual(loaded.settingsStatus().Bandwidth, status.Bandwidth) {
		t.Fatal("保留的配置无法恢复")
	}
}

func TestBandwidthTLSHandshakeHasIndependentBudget(t *testing.T) {
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		t.Run(fmt.Sprintf("TLS-%x", version), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				identity, err := NewIdentity()
				if err != nil {
					t.Fatal(err)
				}
				serverConfig, err := identity.TLSConfig()
				if err != nil {
					t.Fatal(err)
				}
				clientConfig := (Pairing{PublicKey: identity.PublicKey()}).TLSConfig()
				serverConfig.MinVersion, serverConfig.MaxVersion = version, version
				clientConfig.MinVersion, clientConfig.MaxVersion = version, version
				left, right := net.Pipe()
				t.Cleanup(func() { left.Close(); right.Close() })
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
				defer cancel()
				b := testBandwidthController(t, bandwidthPolicy{TotalMbps: 0.001})
				wrapped := newBandwidthConn(b, identity.ID(), ctx, left)
				client, server := tls.Client(wrapped, clientConfig), tls.Server(right, serverConfig)
				done := make(chan error, 1)
				go func() { done <- server.HandshakeContext(ctx) }()
				if err := client.HandshakeContext(ctx); err != nil {
					t.Fatal("独立预算下握手失败", err)
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if status := b.snapshot(); status.ActiveServers != 1 || status.UploadMbps == 0 || status.DownloadMbps == 0 {
					t.Fatalf("握手字节应合并到实时统计：%+v", status)
				}
				payload := bytes.Repeat([]byte("x"), 32)
				go func() {
					got := make([]byte, len(payload))
					_, err := io.ReadFull(server, got)
					if err == nil && !bytes.Equal(got, payload) {
						err = errors.New("业务数据不一致")
					}
					done <- err
				}()
				start := time.Now()
				if _, err := client.Write(payload); err != nil {
					t.Fatal(err)
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if time.Since(start) < 250*time.Millisecond {
					t.Fatal("握手后的业务绕过了全局预算")
				}
			})
		})
	}
}

func TestBandwidthLowRateNativeAndWebHandshakes(t *testing.T) {
	broker, host, public, _ := webFixture(t, true, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	if err := broker.updateSettings(settingsInput{Bandwidth: &bandwidthPolicy{TotalMbps: 0.001}}); err != nil {
		t.Fatal(err)
	}
	pair := Pairing{Version: 2, RelayURL: public.URL, PublicKey: host.Identity.PublicKey(), AccessToken: host.Identity.AccessToken}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	dialer, err := NewDialer(ctx, pair, public.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer dialer.Close()
	native, err := dialer.DialTLSContext(ctx, "tcp", pair.ID()+".spool.invalid:443")
	if err != nil {
		t.Fatal("原生低速握手", err)
	}
	defer native.Close()
	broker.mu.Lock()
	registered := broker.hosts[host.Identity.ID()]
	broker.mu.Unlock()
	web, err := broker.dialWeb(ctx, registered, "127.0.0.1")
	if err != nil {
		t.Fatal("Web 低速握手", err)
	}
	defer web.Close()
}

func TestBandwidthHandshakeQueueCancellationAndReadRetry(t *testing.T) {
	for _, action := range []string{"cancel", "close", "controller-close", "read-deadline"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				id := ServerID([]byte(action))
				b := testBandwidthController(t, bandwidthPolicy{TotalMbps: 0.000008})
				// 消耗独立池的 64 KiB 初始突发，下一条真实握手记录必须排队。
				for i := 0; i < 4; i++ {
					r := b.handshake.enqueue(id, 0, bandwidthChunk)
					<-r.ready
					b.handshake.finish(r, r.granted)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				payload := handshakeRecord(22, make([]byte, bandwidthChunk-5))
				c := newBandwidthConn(b, id, ctx, &bandwidthTestConn{reader: bytes.NewReader(payload)})
				done := make(chan error, 1)
				go func() { _, err := c.Read(make([]byte, len(payload))); done <- err }()
				synctest.Wait()
				if got := b.snapshot(); got.ActiveServers != 1 || got.WaitingServers != 1 || got.Servers[0].WaitingDownload != 1 {
					t.Fatalf("独立池统计未按服务器合并：%+v", got)
				}
				want := context.Canceled
				switch action {
				case "cancel":
					cancel()
				case "close":
					c.Close()
					want = net.ErrClosed
				case "controller-close":
					b.close()
					want = net.ErrClosed
				case "read-deadline":
					c.SetReadDeadline(time.Now())
					want = os.ErrDeadlineExceeded
				}
				if err := <-done; !errors.Is(err, want) {
					t.Fatalf("%s：%v", action, err)
				}
				if b.snapshot().WaitingServers != 0 {
					t.Fatal("握手等待未撤销")
				}
				if action == "read-deadline" {
					c.SetReadDeadline(time.Time{})
					got := make([]byte, len(payload))
					if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, payload) {
						t.Fatal("重试丢失握手缓冲或错误使用业务预算", err)
					}
				}
			})
		})
	}
}

func handshakeRecord(kind byte, payload []byte) []byte {
	return append([]byte{kind, 3, 3, byte(len(payload) >> 8), byte(len(payload))}, payload...)
}

func TestBandwidthHandshakeBoundariesAndBounds(t *testing.T) {
	for _, fragment := range []int{1, 3, 64} {
		tracker := newTLSHandshakeTracker()
		for direction := 0; direction < 2; direction++ {
			hello := handshakeRecord(22, []byte("hello"))
			for len(hello) > 0 {
				n := min(fragment, len(hello))
				if got := tracker.prefix(direction, hello[:n], true); got != n {
					t.Fatalf("分片记录 %d/%d", got, n)
				}
				hello = hello[n:]
			}
		}
		finished := handshakeRecord(23, []byte("finished"))
		business := handshakeRecord(23, []byte("business"))
		combined := append(bytes.Clone(finished), business...)
		if got := tracker.prefix(0, combined, true); got != len(finished) {
			t.Fatalf("合并记录误放行业务：%d", got)
		}
		if got := tracker.prefix(1, business, true); got != 0 {
			t.Fatal("握手后下载被豁免")
		}
	}
	for _, kind := range []string{"invalid", "oversize", "timeout"} {
		tracker := newTLSHandshakeTracker()
		var p []byte
		switch kind {
		case "invalid":
			p = []byte("not TLS business")
		case "oversize":
			p = bytes.Repeat(handshakeRecord(22, make([]byte, 4096)), 20)
		case "timeout":
			tracker.state.until = time.Now()
			p = handshakeRecord(22, []byte("late"))
		}
		got := tracker.prefix(0, p, true)
		if got > tlsHandshakeBytes || kind != "oversize" && got != 0 || tracker.prefix(0, handshakeRecord(22, []byte("again")), true) != 0 {
			t.Fatalf("%s 未限制异常启动流量：%d", kind, got)
		}
	}
}
