package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type dshCacheTestCounts struct {
	mu          sync.Mutex
	projections map[string]int
	follows     map[string]int
	titles      map[string]string
	catalogs    map[string]json.RawMessage
}

func newDSHCacheTestFixture(t *testing.T) (*dshSubagentFixture, *dshCacheTestCounts) {
	t.Helper()
	s := dshHistorySubagentFixture(t)
	counts := &dshCacheTestCounts{
		projections: map[string]int{},
		follows:     map[string]int{},
		titles:      map[string]string{},
		catalogs:    map[string]json.RawMessage{},
	}
	original := s.base.server.Config.Handler
	s.base.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/session/projections" {
			body, err := io.ReadAll(r.Body)
			r.Body.Close()
			if err != nil {
				t.Error(err)
				return
			}
			var envelope struct {
				RPCID   string `json:"rpcId"`
				Payload struct {
					Args map[string]json.RawMessage `json:"args"`
				} `json:"payload"`
			}
			var req struct {
				SessionID string `json:"sessionId"`
			}
			if json.Unmarshal(body, &envelope) != nil || json.Unmarshal(envelope.Payload.Args["request"], &req) != nil {
				t.Error("invalid projection request")
				return
			}
			s.base.mu.Lock()
			records := s.base.records[req.SessionID]
			cursor := int64(-1)
			if len(records) > 0 {
				cursor = records[len(records)-1].Event.Seq
			}
			cwd := s.base.cwd
			s.base.mu.Unlock()

			s.mu.Lock()
			entries := s.catalogs[req.SessionID]
			if entries == nil {
				entries = []dshCatalogEntry{}
			}
			s.mu.Unlock()

			counts.mu.Lock()
			counts.projections[req.SessionID]++
			title := counts.titles[req.SessionID]
			catalog := counts.catalogs[req.SessionID]
			counts.mu.Unlock()

			values := map[string]any{
				"workingDirectory": cwd,
				"subagentCatalog":  entries,
				"permissions":      map[string]any{"currentValue": "workspace-write"},
				"modelSelection": map[string]any{
					"lastUsed": dshSelection{Provider: "fixture", Model: "alpha"},
				},
			}
			if title != "" {
				values["title"] = title
			}
			if catalog != nil {
				values["subagentCatalog"] = catalog
			}
			projection := map[string]any{
				"kind":    "sequenced",
				"asOfSeq": cursor,
				"values":  values,
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"type":   "server-response",
				"rpcId":  envelope.RPCID,
				"result": map[string]any{"ok": true, "value": projection},
			})
			return
		}
		original.ServeHTTP(w, r)
	})
	prevFollow := s.base.followSnapshot
	s.base.followSnapshot = func(id string, opening map[string]any) {
		counts.mu.Lock()
		counts.follows[id]++
		counts.mu.Unlock()
		prevFollow(id, opening)
	}
	return s, counts
}

func (c *dshCacheTestCounts) snapshot() (projections, follows map[string]int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	projections = make(map[string]int, len(c.projections))
	follows = make(map[string]int, len(c.follows))
	for k, v := range c.projections {
		projections[k] = v
	}
	for k, v := range c.follows {
		follows[k] = v
	}
	return projections, follows
}

func dshSimpleRootRecords(reply string) []dshRecord {
	return []dshRecord{
		dshTestRecord(0, "turn/start", `{"turn":1}`),
		dshTestRecord(1, "user/message", `{"id":"u0","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"hello"}]}`),
		dshTestRecord(2, "assistant/message", `{"turn":1,"step":0,"message":{"id":"a0","role":"assistant","content":[{"type":"text","text":"`+reply+`"}]}}`),
		dshTestRecord(3, "turn/end", `{"turn":1,"reason":{"kind":"completed"}}`),
	}
}

func TestDSHHistoryCacheHitInvalidationAndCloneIsolation(t *testing.T) {
	t.Parallel()
	s, counts := newDSHCacheTestFixture(t)
	s.base.records["root"] = dshSimpleRootRecords("FIRST_REPLY")
	counts.titles["root"] = "Initial Title"
	runner := s.base.runner(t)

	first, err := runner.History(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}
	if first.Title != "Initial Title" || len(first.Turns) != 1 || first.Turns[0].Reply != "FIRST_REPLY" {
		t.Fatalf("unexpected first history: %+v", first)
	}
	proj, follows := counts.snapshot()
	if proj["root"] != 1 || follows["root"] != 1 {
		t.Fatalf("expected single projection and follow on miss: projections=%d follows=%d", proj["root"], follows["root"])
	}

	// Mutating the returned history must not corrupt the cached copy.
	first.Turns[0].Reply = "MUTATED"
	first.Parts[0].Text = "MUTATED"
	first.ConfigOptions[0].Name = "MUTATED"

	second, err := runner.History(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}
	if second.Turns[0].Reply != "FIRST_REPLY" || second.Parts[0].Text != "hello" || second.ConfigOptions[0].Name == "MUTATED" {
		t.Fatalf("cache leaked caller mutation: %+v", second)
	}
	proj, follows = counts.snapshot()
	if proj["root"] != 2 || follows["root"] != 1 {
		t.Fatalf("expected cache hit with 1 projection and 0 new follows: projections=%d follows=%d", proj["root"], follows["root"])
	}

	// Changing projection metadata at the same cursor must invalidate the cache.
	counts.mu.Lock()
	counts.titles["root"] = "Renamed Title"
	counts.mu.Unlock()
	renamed, err := runner.History(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}
	if renamed.Title != "Renamed Title" {
		t.Fatalf("title change did not invalidate cache: %+v", renamed)
	}
	_, follows = counts.snapshot()
	if follows["root"] != 2 {
		t.Fatalf("expected follow after projection change, got %d", follows["root"])
	}

	// Appending new records (advancing asOfSeq) must invalidate the cache.
	s.base.mu.Lock()
	s.base.records["root"] = append(s.base.records["root"],
		dshTestRecord(4, "turn/start", `{"turn":2}`),
		dshTestRecord(5, "user/message", `{"id":"u1","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"next"}]}`),
		dshTestRecord(6, "assistant/message", `{"turn":2,"step":0,"message":{"id":"a1","role":"assistant","content":[{"type":"text","text":"SECOND_REPLY"}]}}`),
		dshTestRecord(7, "turn/end", `{"turn":2,"reason":{"kind":"completed"}}`),
	)
	s.base.mu.Unlock()
	appended, err := runner.History(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}
	if len(appended.Turns) != 2 || appended.Turns[1].Reply != "SECOND_REPLY" {
		t.Fatalf("appended turn missing: %+v", appended)
	}
	_, follows = counts.snapshot()
	if follows["root"] != 3 {
		t.Fatalf("expected follow after cursor advance, got %d", follows["root"])
	}

	// Evicting via byte budget forces a fresh read on the next call.
	runner.SetHistoryCacheBytes(1)
	if _, err := runner.History(t.Context(), "root"); err != nil {
		t.Fatal(err)
	}
	_, follows = counts.snapshot()
	if follows["root"] != 4 {
		t.Fatalf("expected cache eviction on tiny budget, got follows=%d", follows["root"])
	}
}

func TestDSHHistoryCacheLateInsertDoesNotCrossSources(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"host", "home"} {
		for _, warm := range []bool{false, true} {
			name := change + "/cold"
			if warm {
				name = change + "/warm"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				oldSource, _ := newDSHCacheTestFixture(t)
				newSource, counts := newDSHCacheTestFixture(t)
				// 两个来源刻意使用相同的会话 ID、游标和原始投影摘要，
				// 只有 journal 正文不同。
				newSource.base.cwd = oldSource.base.cwd
				oldSource.base.records["root"] = dshSimpleRootRecords("OLD_SOURCE_REPLY")
				newSource.base.records["root"] = dshSimpleRootRecords("NEW_SOURCE_REPLY")
				runner := oldSource.base.runner(t)
				oldHost := runner.host
				t.Cleanup(func() {
					if err := oldHost.Close(); err != nil {
						t.Error(err)
					}
				})
				replacement := newSource.base.runner(t)
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				check := runner.metadataHostCheck(oldHost)
				checked, resume, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
				var resumeOnce sync.Once
				resumeOld := func() { resumeOnce.Do(func() { close(resume) }) }
				var oldHistory DSHHistory
				var oldErr error
				go func() {
					defer close(done)
					// 在生产缓存读取路径完成最后一次来源校验后、
					// 发布旧快照之前暂停。
					oldHistory, oldErr = dshHistoryWithCache(ctx, oldHost.client, "root", &runner.historyCache, func(ctx context.Context) error {
						if err := check(ctx); err != nil {
							return err
						}
						close(checked)
						select {
						case <-resume:
							return nil
						case <-ctx.Done():
							return ctx.Err()
						}
					})
				}()
				t.Cleanup(func() {
					resumeOld()
					<-done
				})
				select {
				case <-checked:
				case <-done:
					t.Fatalf("old read failed before cache publication: %v", oldErr)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}

				home := ""
				if change == "home" {
					home = t.TempDir()
					runner.ConfigureDSH(runner.hostBinary, home)
					replacement.host.home = home
				}
				// 安装替换 host 夹具，再通过真实 acquisition 清除新连接的缓存。
				// 迟到读取直接调用内部缓存路径，不持有会阻止 host 替换的
				// 活跃 runner 引用。
				runner.mu.Lock()
				runner.host = replacement.host
				runner.hostBinary, runner.hostHome = replacement.hostBinary, home
				runner.mu.Unlock()
				_, release, err := runner.acquire(ctx)
				if err != nil {
					t.Fatal(err)
				}
				release()
				if err := check(ctx); err == nil {
					t.Fatal("old metadata source remained valid after replacement")
				}
				if warm {
					history, err := runner.History(ctx, "root")
					if err != nil || len(history.Turns) != 1 || history.Turns[0].Reply != "NEW_SOURCE_REPLY" {
						t.Fatalf("new source could not populate its own cache: history=%+v err=%v", history, err)
					}
				}
				resumeOld()
				<-done
				if oldErr != nil || len(oldHistory.Turns) != 1 || oldHistory.Turns[0].Reply != "OLD_SOURCE_REPLY" {
					t.Fatalf("old snapshot did not reach late publication: history=%+v err=%v", oldHistory, oldErr)
				}
				_, cursor, digest, err := dshReadProjection(ctx, replacement.host.client, "root")
				if err != nil || cursor == nil {
					t.Fatalf("new projection is unavailable: cursor=%v err=%v", cursor, err)
				}
				late, ok := runner.historyCache.get(oldHost.client, "root", *cursor, digest)
				if !ok || late.base.Turns[0].Reply != "OLD_SOURCE_REPLY" {
					t.Fatal("late old body was not cached with the new source's cursor and digest")
				}
				for read := range 2 {
					history, err := runner.History(ctx, "root")
					if err != nil || len(history.Turns) != 1 || history.Turns[0].Reply != "NEW_SOURCE_REPLY" {
						t.Fatalf("read %d reused the old source body: history=%+v err=%v", read, history, err)
					}
				}
				projections, follows := counts.snapshot()
				wantProjections := 3
				if warm {
					wantProjections++
				}
				if projections["root"] != wantProjections || follows["root"] != 1 {
					t.Fatalf("new source cache was not reused: projections=%+v follows=%+v", projections, follows)
				}
			})
		}
	}
}

func TestDSHHistoryCacheSubagentReusesRootAndDetectsChildChange(t *testing.T) {
	t.Parallel()
	s, counts := newDSHCacheTestFixture(t)
	s.child("root", "child", false)
	s.base.records["root"] = dshHistoryRootRecords("child")
	s.base.records["child"] = dshHistoryChildRecords("CHILD_V1", "completed")
	runner := s.base.runner(t)

	first, err := runner.History(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}
	proj, follows := counts.snapshot()
	if proj["root"] != 1 || follows["root"] != 1 || follows["child"] != 1 {
		t.Fatalf("unexpected initial RPC counts: proj=%+v follows=%+v", proj, follows)
	}

	// Child changes while root cursor stays identical: root follow is skipped,
	// but the updated child summary and version must still be observed.
	s.base.mu.Lock()
	s.base.records["child"][6] = dshHistoryChildRecords("CHILD_V2", "completed")[6]
	s.base.mu.Unlock()

	second, err := runner.History(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}
	if second.Version == first.Version || dshHistoryCards(second)[0].Native.Task.Summary != "CHILD_V2" {
		t.Fatalf("child update not reflected on root cache hit: %+v", second)
	}
	proj, follows = counts.snapshot()
	if proj["root"] != 2 || follows["root"] != 1 || follows["child"] != 2 {
		t.Fatalf("root follow should have been skipped while child refreshed: proj=%+v follows=%+v", proj, follows)
	}
}

func TestDSHHistoryCacheCoalescesConcurrentMisses(t *testing.T) {
	t.Parallel()
	s, counts := newDSHCacheTestFixture(t)
	s.base.records["root"] = dshSimpleRootRecords("CONCURRENT_REPLY")

	entered := make(chan struct{})
	release := make(chan struct{})
	var followOnce sync.Once
	prevFollow := s.base.followSnapshot
	s.base.followSnapshot = func(id string, opening map[string]any) {
		prevFollow(id, opening)
		if id == "root" {
			followOnce.Do(func() {
				close(entered)
				<-release
			})
		}
	}

	runner := s.base.runner(t)
	var first, second DSHHistory
	var err1, err2 error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		first, err1 = runner.History(context.Background(), "root")
	}()
	<-entered
	go func() {
		defer wg.Done()
		second, err2 = runner.History(context.Background(), "root")
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		proj, _ := counts.snapshot()
		if proj["root"] >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	wg.Wait()
	if err1 != nil || err2 != nil {
		t.Fatalf("concurrent history failed: %v %v", err1, err2)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("concurrent callers diverged: %+v vs %+v", first, second)
	}
	_, follows := counts.snapshot()
	if follows["root"] != 1 {
		t.Fatalf("expected concurrent cold misses to coalesce into 1 follow, got %d", follows["root"])
	}
}

func TestDSHHistoryCacheMalformedCatalogPreservesRoot(t *testing.T) {
	t.Parallel()
	for name, catalog := range map[string]string{
		"createdAt": `[{"id":"child","createdAt":"1000","mode":"continuable"}]`,
		"name":      `[{"id":"child","createdAt":1000,"mode":"continuable","name":42}]`,
		"shape":     `{"id":"child","createdAt":1000,"mode":"continuable"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, counts := newDSHCacheTestFixture(t)
			s.child("root", "child", false)
			s.base.records["root"] = dshHistoryRootRecords("child")
			s.base.records["child"] = dshHistoryChildRecords("PRIVATE_CHILD_REPLY", "completed")
			counts.titles["root"] = "Root Title"
			counts.catalogs["root"] = json.RawMessage(catalog)
			runner := s.base.runner(t)
			var first DSHHistory
			for read := range 2 {
				history, err := runner.History(t.Context(), "root")
				if err != nil {
					t.Fatalf("read %d rejected valid root history: %v", read, err)
				}
				if history.Status != "available" || history.Title != "Root Title" || len(history.Turns) != 2 || history.Turns[0].Reply != "ROOT_REPLY_ONLY" || history.Turns[1].Reply != "LATER_ROOT_REPLY_ONLY" {
					t.Fatalf("read %d lost root metadata or replies: %+v", read, history)
				}
				cards := dshHistoryCards(history)
				if len(cards) != 1 || cards[0].Native.Task == nil {
					t.Fatalf("read %d lost the catalog creation diagnostic: %+v", read, cards)
				}
				task := cards[0].Native.Task
				if task.WorkState != "unknown" || task.Summary != "" || len(task.Steps) != 1 || task.Steps[0].Text == "" {
					t.Fatalf("read %d did not produce a local diagnostic: %+v", read, task)
				}
				if read == 0 {
					first = history
				} else if !reflect.DeepEqual(first, history) {
					t.Fatalf("cached diagnostic differs from cold history: %+v vs %+v", first, history)
				}
			}
			_, follows := counts.snapshot()
			if follows["root"] != 1 || follows["child"] != 0 {
				t.Fatalf("expected root cache reuse without unauthorized child reads: %+v", follows)
			}
			dshAssertPassiveHistory(t, s)
		})
	}
}

func TestDSHHistoryCacheRejectsOversizedCatalogFields(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 4096)
	for _, field := range []string{"id", "mode", "name", "label"} {
		for _, location := range []string{"anchor", "fallback"} {
			t.Run(location+"/"+field, func(t *testing.T) {
				catalog := dshCatalogEntry{ID: "child", Mode: "continuable"}
				switch field {
				case "id":
					catalog.ID = long
				case "mode":
					catalog.Mode = long
				case "name":
					catalog.Name = long
				case "label":
					catalog.Label = long
				}
				entry := &dshHistoryCacheEntry{sessionID: "root"}
				if location == "anchor" {
					entry.anchors = map[string]dshHistoryCatalogAnchor{"child": {entry: catalog}}
				} else {
					entry.fallbackEntries = []dshCatalogEntry{catalog}
				}
				cache := &dshHistoryCache{maxBytes: 1024}
				cache.put(entry)
				if _, ok := cache.get(nil, "root", 0, [32]byte{}); ok || cache.bytes != 0 {
					t.Fatalf("oversized %s %s was retained: bytes=%d", location, field, cache.bytes)
				}
			})
		}
	}
	for name, anchor := range map[string]dshHistoryCatalogAnchor{
		"key":   {entry: dshCatalogEntry{ID: "child"}},
		"owner": {owner: long, entry: dshCatalogEntry{ID: "child"}},
	} {
		t.Run("anchor/"+name, func(t *testing.T) {
			key := "child"
			if name == "key" {
				key = long
			}
			cache := &dshHistoryCache{maxBytes: 1024}
			cache.put(&dshHistoryCacheEntry{sessionID: "root", anchors: map[string]dshHistoryCatalogAnchor{key: anchor}})
			if _, ok := cache.get(nil, "root", 0, [32]byte{}); ok || cache.bytes != 0 {
				t.Fatalf("oversized anchor %s was retained: bytes=%d", name, cache.bytes)
			}
		})
	}
}

func TestDSHHistoryCacheCatalogBytesEvictLeastRecentlyUsed(t *testing.T) {
	t.Parallel()
	cache := &dshHistoryCache{maxBytes: 6000}
	put := func(id string) {
		cache.put(&dshHistoryCacheEntry{
			sessionID: id,
			anchors: map[string]dshHistoryCatalogAnchor{
				"child": {entry: dshCatalogEntry{ID: "child", Name: strings.Repeat("n", 1024)}},
			},
			fallbackEntries: []dshCatalogEntry{{ID: "child", Label: strings.Repeat("l", 1024)}},
		})
	}
	put("first")
	put("second")
	if _, ok := cache.get(nil, "first", 0, [32]byte{}); !ok {
		t.Fatal("budget should retain two catalog entries")
	}
	put("third")
	if _, ok := cache.get(nil, "second", 0, [32]byte{}); ok {
		t.Fatal("catalog bytes did not evict the least recently used entry")
	}
	for _, id := range []string{"first", "third"} {
		if _, ok := cache.get(nil, id, 0, [32]byte{}); !ok {
			t.Fatalf("recent entry %q was unexpectedly evicted", id)
		}
	}
	if cache.bytes > cache.maxBytes || cache.bytes < 4096 {
		t.Fatalf("retained catalog strings were not charged to the byte budget: %d", cache.bytes)
	}
}
