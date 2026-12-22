package workspace

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/agent"
	"spool/internal/library"
	chatmodel "spool/internal/model"
)

func localAPIRequest(app *App, path string, cookie *http.Cookie, capabilities string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+path, nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.AddCookie(cookie)
	if capabilities != "" {
		req.Header.Set("X-Spool-Client-Capabilities", capabilities)
	}
	w := httptest.NewRecorder()
	app.ServeHTTP(w, req)
	return w
}

func TestAntigravityHistoryCacheHitInvalidationAndCoalescing(t *testing.T) {
	s, u, _, source, path := nativeAgyStore(t, 4)

	var reads atomic.Int32
	s.antigravityCache.read = func(ctx context.Context, p string, profile agent.ACPProfile, resources library.Runtime) (agent.AntigravityHistory, error) {
		reads.Add(1)
		return agent.ReadAntigravityHistoryForProfile(ctx, p, profile, resources)
	}

	app := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = app.Close() })
	cookie, _ := loginRequest(t, app, u.Username)

	get := func(route string) chatmodel.Session {
		t.Helper()
		w := localAPIRequest(app, "/api/chats/"+source.ID+route, cookie, "agent-profiles-v1")
		var out chatmodel.Session
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("GET %s failed: %d %s", route, w.Code, w.Body.String())
		}
		return out
	}

	// First full read populates the memory cache.
	first := get("")
	if len(first.Turns) == 0 {
		t.Fatalf("expected AGY turns, got %+v", first)
	}
	if reads.Load() != 1 {
		t.Fatalf("expected 1 disk read on cold fetch, got %d", reads.Load())
	}

	// Repeated GET and full native history reload hit the memory cache with 0 extra disk reads.
	_ = get("")
	_ = get("/history")
	if first.History != nil && first.History.Before != "" {
		_ = get("/history?before=" + url.QueryEscape(first.History.Before))
	}
	if reads.Load() != 1 {
		t.Fatalf("expected cache hits across GET and /history, got %d disk reads", reads.Load())
	}

	// Caller mutations on readAntigravityLocal must not corrupt the cached entry.
	snap1, err := s.readAntigravityLocal(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	originalPrompt := snap1.Turns[0].Prompt
	snap1.Turns[0].Prompt = "MUTATED_PROMPT"
	snap1.TurnSteps["mutated"] = 999
	snap2, err := s.readAntigravityLocal(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	if snap2.Turns[0].Prompt != originalPrompt || snap2.TurnSteps["mutated"] != 0 {
		t.Fatalf("cache leaked mutation: prompt=%q steps=%v", snap2.Turns[0].Prompt, snap2.TurnSteps)
	}
	if reads.Load() != 1 {
		t.Fatalf("expected readAntigravityLocal to stay cached, got %d reads", reads.Load())
	}

	// Appending a step to the native .db changes Generation and invalidates the cache.
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO steps VALUES(?,?)`, 900, nativeAgyStep(19, "new user turn")); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO steps VALUES(?,?)`, 903, nativeAgyStep(20, "new assistant reply")); err != nil {
		db.Close()
		t.Fatal(err)
	}
	_ = db.Close()

	updated := get("")
	if reads.Load() != 2 {
		t.Fatalf("expected cache invalidation after .db update, got %d reads", reads.Load())
	}
	if len(updated.Transcript.Parts) == 0 || !strings.Contains(updated.Transcript.Parts[len(updated.Transcript.Parts)-1].Text, "new assistant reply") {
		t.Fatalf("updated native turn missing: %+v", updated.Transcript.Parts)
	}

	// Changing a protected environment secret changes the protection fingerprint and invalidates the cache.
	t.Setenv("OPENAI_API_KEY", "sk-secret-rotation-value-123456")
	_ = get("")
	if reads.Load() != 3 {
		t.Fatalf("expected cache invalidation after secret env change, got %d reads", reads.Load())
	}

	// Shrinking byte budget evicts cached entry, and concurrent cold reads coalesce to 1 disk read.
	s.antigravityCache.setMaxBytes(1)
	s.antigravityCache.setMaxBytes(64 * 1024 * 1024)
	entered := make(chan struct{})
	release := make(chan struct{})
	var gateOnce sync.Once
	var coalescedReads atomic.Int32
	s.antigravityCache.read = func(ctx context.Context, p string, profile agent.ACPProfile, resources library.Runtime) (agent.AntigravityHistory, error) {
		coalescedReads.Add(1)
		gateOnce.Do(func() {
			close(entered)
			<-release
		})
		return agent.ReadAntigravityHistoryForProfile(ctx, p, profile, resources)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = s.readAntigravityLocal(t.Context(), source)
	}()
	<-entered
	go func() {
		defer wg.Done()
		_, _ = s.readAntigravityLocal(t.Context(), source)
	}()
	time.Sleep(25 * time.Millisecond)
	close(release)
	wg.Wait()
	if coalescedReads.Load() != 1 {
		t.Fatalf("expected concurrent AGY cold misses to coalesce into 1 read, got %d", coalescedReads.Load())
	}
}

func TestChatRouteSkipsRedundantHydrationForMetadataAndSSE(t *testing.T) {
	t.Run("antigravity", func(t *testing.T) {
		s, u, _, source, _ := nativeAgyStore(t, 2)
		var reads atomic.Int32
		s.antigravityCache.read = func(ctx context.Context, p string, profile agent.ACPProfile, resources library.Runtime) (agent.AntigravityHistory, error) {
			reads.Add(1)
			return agent.ReadAntigravityHistoryForProfile(ctx, p, profile, resources)
		}
		app := NewApp(s, &fakeRunner{}, "", "")
		t.Cleanup(func() { _ = app.Close() })
		cookie, _ := loginRequest(t, app, u.Username)

		// Metadata-only workspace/files requests must not trigger AGY history reads.
		for _, sub := range []string{"/workspace", "/files", "/agent"} {
			w := localAPIRequest(app, "/api/chats/"+source.ID+sub, cookie, "agent-profiles-v1")
			if w.Code != http.StatusOK {
				t.Fatalf("GET %s failed: %d %s", sub, w.Code, w.Body.String())
			}
		}
		if reads.Load() != 0 {
			t.Fatalf("metadata-only routes triggered %d AGY history reads", reads.Load())
		}

		// Disable cache to prove route/SSE deduplication independently of cache hits.
		s.antigravityCache.setMaxBytes(1)

		// GET /history?before="" on non-running AGY must hydrate once, not twice.
		w := localAPIRequest(app, "/api/chats/"+source.ID+"/history", cookie, "agent-profiles-v1")
		if w.Code != http.StatusOK {
			t.Fatalf("GET /history failed: %d %s", w.Code, w.Body.String())
		}
		if reads.Load() != 1 {
			t.Fatalf("expected 1 AGY read for GET /history, got %d", reads.Load())
		}

		// SSE connect on a LocalSession must hydrate once (snapshot only), not 2-3 times.
		reads.Store(0)
		server := httptest.NewServer(app)
		t.Cleanup(server.Close)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		sseReq, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/chats/"+source.ID+"/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		sseReq.AddCookie(cookie)
		sseReq.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
		resp, err := server.Client().Do(sseReq)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		gotSnapshot := false
		for scanner.Scan() {
			if strings.HasPrefix(scanner.Text(), "event: snapshot") {
				gotSnapshot = true
				break
			}
		}
		if !gotSnapshot {
			t.Fatal("SSE stream did not emit initial snapshot")
		}
		// Give the stream loop a brief moment to enter its idle select wait.
		time.Sleep(50 * time.Millisecond)
		cancel()
		if reads.Load() != 1 {
			t.Fatalf("expected 1 AGY read on LocalSession SSE startup, got %d", reads.Load())
		}
	})

	t.Run("dsh", func(t *testing.T) {
		t.Setenv("DSH_HOME", t.TempDir())
		s := testStore(t)
		chat := dshWorkspaceChat(t, s)
		if err := s.SetNativeSession(chat.ID, "dsh-session-1"); err != nil {
			t.Fatal(err)
		}
		project, err := s.Project(chat.ProjectID)
		if err != nil {
			t.Fatal(err)
		}
		project.SharedChats = true
		project.SharedLocalChats = true
		project.Members = []string{chat.UserID}
		if _, err := s.SaveProject(project); err != nil {
			t.Fatal(err)
		}
		var dshReads atomic.Int32
		runner := &workspaceDSHCommandRunner{
			workspaceDSHSessionsRunner: workspaceDSHSessionsRunner{
				histories: map[string]agent.DSHHistory{
					"dsh-session-1": {
						SessionID:        "dsh-session-1",
						WorkingDirectory: project.Path,
						Title:            "DSH chat",
						Version:          "4:1:projection:1",
						Status:           "available",
						Parts:            []chatmodel.Part{{ID: "u1", Role: "user", Kind: "text", Text: "hi"}, {ID: "a1", Role: "assistant", Kind: "text", Text: "hello"}},
						Turns:            []chatmodel.Turn{{ID: "t1", NativeTurnID: "t1", Backend: chatmodel.BackendDSH, PartStart: 0, InputEnd: 1, PartEnd: 2, Status: chatmodel.StatusCompleted}},
					},
				},
				historyHook: func(context.Context, string) error {
					dshReads.Add(1)
					return nil
				},
			},
			commandsReady: true,
		}
		app := NewApp(s, runner, "", "")
		t.Cleanup(func() { _ = app.Close() })
		cookie, _ := loginRequest(t, app, "dsh-owner")

		// Workspace and files endpoints must not call DSHHistory.
		for _, sub := range []string{"/workspace", "/files"} {
			w := localAPIRequest(app, "/api/chats/"+chat.ID+sub, cookie, "agent-profiles-v1, dsh-native-v1")
			if w.Code != http.StatusOK {
				t.Fatalf("GET %s failed: %d %s", sub, w.Code, w.Body.String())
			}
		}

		// /api/permissions?backend=deepseek-harness&chat_id=... must not call DSHHistory.
		permW := localAPIRequest(app, "/api/permissions?backend=deepseek-harness&project_id="+url.QueryEscape(chat.ProjectID)+"&chat_id="+url.QueryEscape(chat.ID), cookie, "agent-profiles-v1, dsh-native-v1")
		if permW.Code != http.StatusOK {
			t.Fatalf("GET /api/permissions failed: %d %s", permW.Code, permW.Body.String())
		}
		if dshReads.Load() != 0 {
			t.Fatalf("metadata/permissions endpoints triggered %d DSHHistory reads", dshReads.Load())
		}

		// Also verify a real discovered DSH LocalSession SSE stream calls DSHHistory once, not 2-3 times.
		localSourceID := "dsh-local-session-1"
		runner.mu.Lock()
		runner.histories[localSourceID] = agent.DSHHistory{
			SessionID:        localSourceID,
			WorkingDirectory: project.Path,
			Title:            "Local DSH chat",
			Version:          "4:1:projection:1",
			Status:           "available",
			Parts:            []chatmodel.Part{{ID: "lu1", Role: "user", Kind: "text", Text: "hi"}, {ID: "la1", Role: "assistant", Kind: "text", Text: "hello"}},
			Turns:            []chatmodel.Turn{{ID: "lt1", NativeTurnID: "lt1", Backend: chatmodel.BackendDSH, PartStart: 0, InputEnd: 1, PartEnd: 2, Status: chatmodel.StatusCompleted}},
		}
		runner.mu.Unlock()
		s.localSources[chatmodel.BackendDSH] = agent.SessionListerFunc(runner.DSHListSessions)
		if err := s.syncLocalSessionsContext(t.Context(), true); err != nil {
			t.Fatal(err)
		}
		var localID string
		if err := s.db.QueryRow(`SELECT s.id FROM sessions s JOIN local_sessions l ON l.session_id=s.id WHERE s.native_session_id=? AND l.visible=1`, localSourceID).Scan(&localID); err != nil {
			t.Fatal(err)
		}
		dshReads.Store(0)

		server := httptest.NewServer(app)
		t.Cleanup(server.Close)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		sseReq, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/chats/"+localID+"/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		sseReq.AddCookie(cookie)
		sseReq.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
		resp, err := server.Client().Do(sseReq)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("DSH SSE failed with status %d", resp.StatusCode)
		}
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		gotSnapshot := false
		for scanner.Scan() {
			if strings.HasPrefix(scanner.Text(), "event: snapshot") {
				gotSnapshot = true
				break
			}
		}
		if !gotSnapshot {
			t.Fatal("DSH SSE stream did not emit initial snapshot")
		}
		time.Sleep(50 * time.Millisecond)
		cancel()
		if dshReads.Load() != 1 {
			t.Fatalf("expected 1 DSHHistory read on LocalSession SSE startup, got %d", dshReads.Load())
		}
	})
}
