package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const trafficFlushInterval = time.Minute

const secondsPerDay = int64(24 * time.Hour / time.Second)

type trafficTotals struct {
	Upload   uint64 `json:"upload_bytes"`
	Download uint64 `json:"download_bytes"`
}

type trafficKey struct {
	day      int64
	serverID string
}

type trafficShard struct {
	// Admission and completion are synchronized without holding a shard lock
	// across socket I/O or a bandwidth wait. Shutdown joins admitted operations.
	ioMu   sync.Mutex
	ioWG   sync.WaitGroup
	closed bool

	mu     sync.Mutex
	deltas map[trafficKey]trafficTotals
}

func (s *trafficShard) begin() bool {
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	if s.closed {
		return false
	}
	s.ioWG.Add(1)
	return true
}

func (s *trafficShard) record(serverID string, at time.Time, bytes trafficTotals) {
	key := trafficKey{day: at.Unix() / secondsPerDay, serverID: serverID}
	s.mu.Lock()
	if s.deltas == nil {
		s.deltas = make(map[trafficKey]trafficTotals)
	}
	total := s.deltas[key]
	total.Upload += bytes.Upload
	total.Download += bytes.Download
	s.deltas[key] = total
	s.mu.Unlock()
}

type dailyTraffic struct {
	directory string
	bandwidth *bandwidthController
	// 按隧道分片，避免多个隧道在每次读写时竞争同一把锁。
	shards [16]trafficShard

	stop, done chan struct{}
	// 由定时写入协程独占，停机时在该协程退出后接手。
	unsaved map[int64]map[string]trafficTotals
}

// start 由 Server 在首次分配数据隧道时持锁调用。
func (t *dailyTraffic) start() {
	if t.stop != nil {
		return
	}
	t.stop, t.done = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(t.done)
		ticker := time.NewTicker(trafficFlushInterval)
		defer ticker.Stop()
		for {
			select {
			case <-t.stop:
				return
			case <-ticker.C:
				if err := t.flush(); err != nil {
					log.Printf("relay traffic: %v", err)
				}
			}
		}
	}()
}

func (t *dailyTraffic) close() error {
	if t.stop == nil {
		return nil
	}
	for i := range t.shards {
		shard := &t.shards[i]
		shard.ioMu.Lock()
		shard.closed = true
		shard.ioMu.Unlock()
	}
	for i := range t.shards {
		t.shards[i].ioWG.Wait()
	}
	close(t.stop)
	<-t.done
	return t.flush()
}

// wrap 在 Relay 与 Spool 服务器之间的隧道上计量。读取是下载，写入是上传。
func (t *dailyTraffic) wrap(p *relayPair, conn net.Conn) net.Conn {
	return t.wrapContext(p, conn, p.ctx)
}

func (t *dailyTraffic) wrapContext(p *relayPair, conn net.Conn, ctx context.Context) net.Conn {
	// Egress carries FCM only; never throttle it or count it as tenant traffic.
	if p.egress != nil {
		return conn
	}
	// 在原始隧道 I/O 成功时计量，不能等外层限速 Write 的所有分块结束。
	conn = &trafficConn{Conn: conn, serverID: p.host.id, shard: &t.shards[int(p.id[0])%len(t.shards)]}
	if t.bandwidth != nil {
		conn = newBandwidthConn(t.bandwidth, p.host.id, ctx, conn)
	}
	return conn
}

type trafficConn struct {
	net.Conn
	serverID string
	shard    *trafficShard
}

func (c *trafficConn) Read(p []byte) (int, error) {
	if !c.shard.begin() {
		return 0, net.ErrClosed
	}
	defer c.shard.ioWG.Done()
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.shard.record(c.serverID, time.Now(), trafficTotals{Download: uint64(n)})
	}
	return n, err
}

func (c *trafficConn) Write(p []byte) (int, error) {
	if !c.shard.begin() {
		return 0, net.ErrClosed
	}
	defer c.shard.ioWG.Done()
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.shard.record(c.serverID, time.Now(), trafficTotals{Upload: uint64(n)})
	}
	return n, err
}

func (t *dailyTraffic) flush() error {
	if t.unsaved == nil {
		t.unsaved = make(map[int64]map[string]trafficTotals)
	}
	for i := range t.shards {
		shard := &t.shards[i]
		shard.mu.Lock()
		deltas := shard.deltas
		shard.deltas = nil
		shard.mu.Unlock()
		for key, delta := range deltas {
			day := t.unsaved[key.day]
			if day == nil {
				day = make(map[string]trafficTotals)
				t.unsaved[key.day] = day
			}
			total := day[key.serverID]
			total.Upload += delta.Upload
			total.Download += delta.Download
			day[key.serverID] = total
		}
	}
	if len(t.unsaved) == 0 {
		return nil
	}
	if err := os.MkdirAll(t.directory, 0700); err != nil {
		return err
	}
	var flushErr error
	for day, deltas := range t.unsaved {
		date := time.Unix(day*secondsPerDay, 0).UTC().Format(time.DateOnly)
		if err := t.saveDay(date, deltas); err != nil {
			flushErr = errors.Join(flushErr, fmt.Errorf("save daily totals for %s: %w", date, err))
		} else {
			delete(t.unsaved, day)
		}
	}
	return flushErr
}

// 日报通过重命名原子发布，查询不需要与计量或写入协程共用锁。
func (t *dailyTraffic) readDay(date string) (map[string]trafficTotals, error) {
	data, err := os.ReadFile(filepath.Join(t.directory, date+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return make(map[string]trafficTotals), nil
	}
	if err != nil {
		return nil, err
	}
	var totals map[string]trafficTotals
	if err := json.Unmarshal(data, &totals); err != nil {
		return nil, err
	}
	if totals == nil {
		return nil, errors.New("invalid traffic totals")
	}
	return totals, nil
}

func (t *dailyTraffic) saveDay(date string, deltas map[string]trafficTotals) error {
	totals, err := t.readDay(date)
	if err != nil {
		return err
	}
	for id, delta := range deltas {
		total := totals[id]
		total.Upload += delta.Upload
		total.Download += delta.Download
		totals[id] = total
	}
	file, err := os.CreateTemp(t.directory, ".traffic-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err = json.NewEncoder(file).Encode(totals); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err := errors.Join(err, closeErr); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(t.directory, date+".json"))
}

type trafficRow struct {
	ServerID string `json:"server_id"`
	Name     string `json:"name,omitempty"`
	trafficTotals
}

func (s *Server) trafficRows(date string) ([]trafficRow, error) {
	totals, err := s.traffic.readDay(date)
	if err != nil {
		return nil, err
	}
	rows := make([]trafficRow, 0, len(totals))
	if len(totals) == 0 {
		return rows, nil
	}
	// 日报只保留 Server ID；展示时优先使用当前授权名称，再回退到最近的历史名称。
	s.mu.Lock()
	records := make(map[string]registrationRecord, len(totals))
	for _, record := range s.registrations {
		if _, ok := totals[record.ServerID]; !ok {
			continue
		}
		previous, exists := records[record.ServerID]
		if !exists || record.active() && !previous.active() || record.active() == previous.active() &&
			(record.CreatedAt.After(previous.CreatedAt) || record.CreatedAt.Equal(previous.CreatedAt) && record.ID < previous.ID) {
			records[record.ServerID] = record
		}
	}
	s.mu.Unlock()
	for id, total := range totals {
		rows = append(rows, trafficRow{ServerID: id, Name: records[id].Name, trafficTotals: total})
	}
	slices.SortFunc(rows, func(a, b trafficRow) int {
		if order := strings.Compare(a.Name, b.Name); order != 0 {
			return order
		}
		return strings.Compare(a.ServerID, b.ServerID)
	})
	return rows, nil
}
