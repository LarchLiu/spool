package workspace

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func claudeTranscriptFixture(t *testing.T, cwd, id, uuid, prompt string, stamp int64) string {
	t.Helper()
	encoded := regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(cwd, "-")
	if len(encoded) > 200 {
		encoded = encoded[:200] + "-fixture"
	}
	path := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", encoded, id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	appendTitleRecord(t, path, map[string]any{"type": "user", "uuid": uuid, "sessionId": id, "cwd": cwd, "timestamp": time.UnixMilli(stamp).UTC().Format(time.RFC3339Nano), "message": map[string]any{"role": "user", "content": prompt}})
	return path
}

func TestSharedLocalTranscriptStaysInPublishedProject(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex} {
		t.Run(string(backend), func(t *testing.T) {
			localSessionHomes(t)
			store := testStore(t)
			viewer := testUser(t, store, "shared-reader")
			project, other := testProject(t, store, viewer), testProject(t, store)
			project.SharedChats, project.SharedLocalChats = true, true
			if _, err := store.SaveProject(project); err != nil {
				t.Fatal(err)
			}
			original := writeLocalSession(t, backend, "shared-record", project.Path, 1)
			nav, err := store.UserNavigation(viewer.ID)
			if err != nil || len(nav.Chats) != 1 {
				t.Fatalf("discovery = %+v, %v", nav.Chats, err)
			}
			chat := nav.Chats[0]
			if got, ok := store.Get(chat.ID); !ok || len(got.Turns) == 0 || got.NativeSessionPath != original {
				t.Fatalf("published transcript unavailable: %+v", got)
			}
			if err := os.Remove(original); err != nil {
				t.Fatal(err)
			}
			if backend == chatmodel.BackendClaude {
				claudeTranscriptFixture(t, other.Path, chat.NativeSessionID, "other-turn", "unshared history", 1)
			} else {
				appendTitleRecord(t, original, map[string]any{"type": "session_meta", "payload": map[string]any{"id": chat.NativeSessionID, "cwd": other.Path}})
				appendNativeTurns(t, original, 0, 1, 0)
			}
			got, ok := store.Get(chat.ID)
			if !ok || got.NativeSessionPath != "" || len(got.Transcript.Parts) != 0 || got.History == nil || got.History.Error == "" {
				t.Fatalf("unverified replacement must be unavailable: %+v", got)
			}
		})
	}
}

func TestCodexTranscriptReplacesRenamedFallback(t *testing.T) {
	localSessionHomes(t)
	store := testStore(t)
	chat, err := store.createSession("", "", chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	const id = "late-rollout"
	root := filepath.Join(os.Getenv("CODEX_HOME"), "sessions")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(root, "backup.jsonl")
	meta := map[string]any{"type": "session_meta", "payload": map[string]any{"id": id}}
	appendTitleRecord(t, backup, meta)
	appendNativeTurns(t, backup, 0, 2, 0)
	if err := store.SetNativeSession(chat.ID, id); err != nil {
		t.Fatal(err)
	}
	turn, err := store.BeginTurn(chat.ID, "next prompt")
	if err != nil || turn.SourcePath != backup {
		t.Fatalf("initial backup not used: %+v %v", turn, err)
	}
	path := filepath.Join(root, "rollout-2026-10-29T00-00-00-"+id+".jsonl")
	appendTitleRecord(t, path, meta)
	appendNativeTurns(t, path, 0, 1, 0)
	if err := store.FinishTurn(chat.ID, turn.ID, agent.AgentResult{TurnID: "native-turn-000"}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	got, ok := store.Get(chat.ID)
	if !ok || got.NativeSessionPath != path || len(got.Turns) != 1 || got.Turns[0].ID != turn.ID {
		t.Fatalf("new rollout did not replace the saved backup: %+v", got)
	}
}

func TestClaudeFinishTurnRechecksPathBeforeBindingActor(t *testing.T) {
	localSessionHomes(t)
	store := testStore(t)
	owner, actor := testUser(t, store, "locator-owner"), testUser(t, store, "locator-actor")
	project := testProject(t, store, owner, actor)
	chat, err := store.CreateChat(owner.ID, project.ID, chatmodel.BackendClaude)
	if err != nil {
		t.Fatal(err)
	}
	const native = "moving-transcript"
	root := claudeTranscriptFixture(t, project.Path, native, "root-history", strings.Repeat("x", 2000), 1)
	if err := store.SetNativeSessionPath(chat.ID, native, root); err != nil {
		t.Fatal(err)
	}
	turn, err := store.beginTurnBy(chat.ID, "moving prompt", chat.Backend, "", nil, actor.ID)
	if err != nil || turn.SourcePath != root {
		t.Fatalf("turn did not start from the root copy: %+v %v", turn, err)
	}
	if err := store.setTurnNativeSession(chat.ID, turn.ID, native, project.Path); err != nil {
		t.Fatal(err)
	}
	chat, _ = store.getSession(chat.ID)
	action, err := store.recordTurnAction(chat.ID, turn.ID, owner.ID, "deny", "approval", "Test review")
	if err != nil {
		t.Fatal(err)
	}
	claudeTranscriptFixture(t, project.Path, native, "obsolete-turn", "moving prompt", turn.StartedAt)
	worktree := filepath.Join(project.Path, "worktree")
	if err := os.Mkdir(worktree, 0700); err != nil {
		t.Fatal(err)
	}
	var want string
	// Simulate a second reader finding the worktree while the finisher is
	// indexing the root copy, before its write transaction starts.
	// beginTurnBy 已索引根文件前缀；追加路径仍须保留完整索引时的定位器 CAS
	// 与 actor 绑定不变量。
	store.historyCache.appendIndex = func(backend chatmodel.Backend, path string, previous agent.NativeSessionIndex, input io.Reader) (agent.NativeSessionIndex, error) {
		if path == root && want == "" {
			want = claudeTranscriptFixture(t, worktree, native, "worktree-turn", "moving prompt", turn.StartedAt)
			now := time.Now()
			if err := os.Chtimes(root, now, now.Add(-time.Second)); err != nil {
				t.Fatal(err)
			}
			if path, err := store.nativeTranscriptPath(chat); err != nil || path != want {
				t.Fatalf("concurrent locator selected %q, %v; want %s", path, err, want)
			}
		}
		return agent.AppendSessionIndex(backend, previous, input)
	}
	if err := store.FinishTurn(chat.ID, turn.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	got, ok := store.Get(chat.ID)
	if !ok || want == "" || got.NativeSessionPath != want || len(got.Turns) != 1 {
		t.Fatalf("finisher did not keep the newer path: %+v", got)
	}
	bound := got.Turns[0]
	if bound.ID != turn.ID || bound.NativeTurnID != "worktree-turn" || bound.UserID != actor.ID || !reflect.DeepEqual(bound.Actions, []chatmodel.TurnAction{action}) {
		t.Fatalf("actor and approval were not bound to the new file: %+v", bound)
	}
	if err := store.SetNativeSession(chat.ID, native); err != nil {
		t.Fatal(err)
	}
	got, _ = store.Get(chat.ID)
	if got.NativeSessionPath != want {
		t.Fatalf("stale init took precedence over the written worktree: %+v", got)
	}
}

func TestClaudeRunningSnapshotAndStreamAdoptWorktree(t *testing.T) {
	localSessionHomes(t)
	store := testStore(t)
	user := testUser(t, store, "locator-viewer")
	project := testProject(t, store, user)
	chat, err := store.CreateChat(user.ID, project.ID, chatmodel.BackendClaude)
	if err != nil {
		t.Fatal(err)
	}
	const native = "live-worktree"
	old := claudeTranscriptFixture(t, project.Path, native, "old-history", "root-only history", 1)
	if err := store.SetNativeSessionPath(chat.ID, native, old); err != nil {
		t.Fatal(err)
	}
	initial, _ := store.Get(chat.ID)
	turn, err := store.BeginTurn(chat.ID, "live prompt")
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp(store, &fakeRunner{}, "", "")
	t.Cleanup(func() { app.Close() })
	app.seedLiveTurn(initial, turn)
	cookie, _ := loginRequest(t, app, user.Username)
	ctx, cancel := context.WithCancel(t.Context())
	request := localRequest("GET", "/api/chats/"+chat.ID+"/events", nil).WithContext(ctx)
	request.AddCookie(cookie)
	stream, done := newStreamRecorder(), make(chan struct{})
	go func() { defer close(done); app.ServeHTTP(stream, request) }()
	defer func() { cancel(); <-done }()
	event, before := readChatStreamFrame(t, stream)
	if event != "snapshot" || len(before.Turns) != 2 || before.Transcript.Parts[0].Text != "root-only history" || before.Transcript.SourceID == "" {
		t.Fatalf("initial stream state: %s %+v", event, before)
	}
	if err := store.setTurnNativeSession(chat.ID, turn.ID, native, project.Path); err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(project.Path, "worktree")
	if err := os.Mkdir(worktree, 0700); err != nil {
		t.Fatal(err)
	}
	claudeTranscriptFixture(t, worktree, native, "worktree-history", "new worktree history", 1)
	claudeTranscriptFixture(t, worktree, native, "new-input", "live prompt", turn.StartedAt)
	now := time.Now()
	if err := os.Chtimes(old, now, now.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	check := func(got chatmodel.Session) {
		t.Helper()
		if got.Status != chatmodel.StatusRunning || len(got.Turns) != 2 || len(got.Transcript.Parts) != 2 || got.Transcript.Parts[0].Text != "new worktree history" || got.Transcript.Parts[1].Text != "live prompt" || got.Turns[1].PartStart != 1 || got.Transcript.SourceID == "" || got.Transcript.SourceID == before.Transcript.SourceID {
			t.Fatalf("worktree history and live overlay were not merged: %+v", got)
		}
	}
	// No separate GET is needed to make an already open stream pick up a
	// worktree file written after the init event.
	for {
		event, got := readChatStreamFrame(t, stream)
		if event == "turn" && len(got.Transcript.Parts) > 0 && got.Transcript.Parts[0].Text == "new worktree history" {
			check(got)
			break
		}
	}
	response := apiRequest(app, "GET", "/api/chats/"+chat.ID, "", cookie, "")
	var got chatmodel.Session
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &got) != nil {
		t.Fatalf("chat GET = %d %s", response.Code, response.Body.String())
	}
	check(got)
}

func TestNativeTranscriptReadSurvivesLocatorWriteFailure(t *testing.T) {
	localSessionHomes(t)
	store := testStore(t)
	chat, err := store.createSession("", "", chatmodel.BackendClaude)
	if err != nil {
		t.Fatal(err)
	}
	path := writeWorktreeTranscript(t, "worktree", "reachable-transcript")
	if err := store.SetNativeSession(chat.ID, "reachable-transcript"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`CREATE TRIGGER reject_locator BEFORE UPDATE OF native_session_path ON sessions BEGIN SELECT RAISE(ABORT,'temporary write failure'); END`); err != nil {
		t.Fatal(err)
	}
	got, ok := store.Get(chat.ID)
	if !ok || got.NativeSessionPath != path || len(got.Transcript.Parts) != 2 || got.History != nil && got.History.Error != "" {
		t.Fatalf("cache write failure hid readable history: %+v", got)
	}
	if _, err := store.db.Exec(`DROP TRIGGER reject_locator`); err != nil {
		t.Fatal(err)
	}
	_, _ = store.Get(chat.ID)
	if got, _ := store.getSession(chat.ID); got.NativeSessionPath != path {
		t.Fatalf("later read did not repair stored locator: %+v", got)
	}
}
