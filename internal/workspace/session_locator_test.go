package workspace

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func writeWorktreeTranscript(t *testing.T, directory, id string, cwd ...string) string {
	t.Helper()
	path := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", directory, id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	appendTitleRecord(t, path, map[string]any{"type": "user", "uuid": "prompt-id", "sessionId": id, "message": map[string]any{"role": "user", "content": "worktree prompt"}})
	appendTitleRecord(t, path, map[string]any{"type": "assistant", "sessionId": id, "message": map[string]any{"role": "assistant", "content": "worktree answer"}})
	if len(cwd) > 0 {
		appendTitleRecord(t, path, map[string]any{"type": "assistant", "sessionId": id, "cwd": cwd[0]})
	}
	return path
}

func saveTestTranscriptHint(t *testing.T, s *Store, chat chatmodel.Session, cwd string) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO session_transcript_hints VALUES(?,?,?,?) ON CONFLICT(session_id) DO UPDATE SET directory=excluded.directory`, chat.ID, chat.Backend, chat.NativeSessionID, cwd); err != nil {
		t.Fatal(err)
	}
}

func TestNativeTranscriptPathPersistsRunningWorktree(t *testing.T) {
	for _, moved := range []bool{false, true} {
		name := "initial lookup"
		if moved {
			name = "moved transcript"
		}
		t.Run(name, func(t *testing.T) {
			localSessionHomes(t)
			store := testStore(t)
			chat, err := store.createSession("", "", chatmodel.BackendClaude)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.BeginTurn(chat.ID, "worktree prompt"); err != nil {
				t.Fatal(err)
			}
			const nativeID = "worktree-session"
			oldPath := ""
			if moved {
				oldPath = filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "original", nativeID+".jsonl")
			}
			if err := store.SetNativeSessionPath(chat.ID, nativeID, oldPath); err != nil {
				t.Fatal(err)
			}
			before, _ := store.getSession(chat.ID)
			want := writeWorktreeTranscript(t, "worktree", nativeID)
			appendTitleRecord(t, want, map[string]any{"type": "custom-title", "customTitle": "Worktree title"})
			var readers sync.WaitGroup
			for range 8 {
				readers.Go(func() {
					got, ok := store.Get(chat.ID)
					if !ok || got.NativeSessionPath != want || got.History != nil && got.History.Error != "" || len(got.Transcript.Parts) != 2 || got.Title != "Worktree title" {
						t.Errorf("worktree history: %+v, found=%v", got, ok)
					}
				})
			}
			readers.Wait()
			saved, _ := store.getSession(chat.ID)
			if saved.NativeSessionPath != want || saved.UpdatedAt != before.UpdatedAt || saved.Status != chatmodel.StatusRunning {
				t.Fatalf("locator changed activity or failed to persist while running: %+v", saved)
			}
			// Even a request holding the old snapshot must reuse the saved path.
			t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
			if path, err := store.nativeTranscriptPath(before); err != nil || path != want {
				t.Fatalf("stale viewer did not reuse located path: %q, %v", path, err)
			}
			root := store.Root()
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := OpenStore(root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { reopened.Close() })
			if got, ok := reopened.Get(chat.ID); !ok || got.NativeSessionPath != want || len(got.Transcript.Parts) != 2 {
				t.Fatalf("located history did not survive restart: %+v, found=%v", got, ok)
			}
		})
	}
}

type directoryHintRunner struct {
	fakeRunner
	directory, sessionID string
	afterInit            func()
}

func (r *directoryHintRunner) Run(_ context.Context, _ agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	err := emit(agent.AgentEvent{Type: "session", SessionID: r.sessionID, WorkingDirectory: r.directory})
	if err == nil && r.afterInit != nil {
		r.afterInit()
	}
	return agent.AgentResult{SessionID: r.sessionID, Text: "worktree answer"}, err
}

func TestClaudeInitLocatesTranscriptBeforeTurnFinishes(t *testing.T) {
	localSessionHomes(t)
	store := testStore(t)
	project := testProject(t, store)
	chat, err := store.createSession("", project.ID, chatmodel.BackendClaude)
	if err != nil {
		t.Fatal(err)
	}
	const nativeID = "reported-session"
	// A duplicate in another project must not override the cwd from init.
	writeWorktreeTranscript(t, "a-copy", nativeID)
	worktree := filepath.Join(project.Path, ".claude", "worktrees", "branch")
	want := writeWorktreeTranscript(t, regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(worktree, "-"), nativeID)
	appendTitleRecord(t, want, map[string]any{"type": "assistant", "cwd": worktree})
	app := NewApp(store, &directoryHintRunner{directory: worktree, sessionID: nativeID}, "", "")
	t.Cleanup(func() { app.Close() })
	seen := false
	_, err = app.runTurn(t.Context(), chat.ID, "worktree prompt", func(event agent.AgentEvent) error {
		if event.Type != "session" {
			return nil
		}
		seen = true
		stored, _ := store.getSession(chat.ID)
		if stored.NativeSessionPath != "" {
			t.Fatal("init performed transcript resolution on the provider callback")
		}
		current, ok := store.Get(chat.ID)
		if !ok || current.NativeSessionPath != want || current.Status != chatmodel.StatusRunning {
			t.Fatalf("init locator unavailable while running: %+v", current)
		}
		if directory, err := store.sessionFileDirectory(current); err != nil || directory != worktree {
			t.Fatalf("native cwd was not available for file viewing: %q, %v", directory, err)
		}
		if directory, err := store.sessionDirectory(current); err != nil || directory != project.Path {
			t.Fatalf("locator changed execution directory: %q, %v", directory, err)
		}
		return nil
	})
	if err != nil || !seen {
		t.Fatalf("init was not processed: seen=%v, error=%v", seen, err)
	}
}

func TestClaudeInitRetriesLateTranscript(t *testing.T) {
	for _, readWhileRunning := range []bool{false, true} {
		name := "finish"
		if readWhileRunning {
			name = "viewer"
		}
		t.Run(name, func(t *testing.T) {
			localSessionHomes(t)
			store := testStore(t)
			project := testProject(t, store)
			chat, err := store.createSession("", project.ID, chatmodel.BackendClaude)
			if err != nil {
				t.Fatal(err)
			}
			const id = "late-worktree-session"
			oldPath := writeWorktreeTranscript(t, "a-old-copy", id)
			worktree := t.TempDir()
			var want string
			runner := &directoryHintRunner{directory: worktree, sessionID: id, afterInit: func() {
				// The provider writes its native file after system/init. The
				// fallback must not hide this file, even though it still exists.
				encoded := regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(worktree, "-")
				want = writeWorktreeTranscript(t, encoded, id)
				appendTitleRecord(t, want, map[string]any{"type": "assistant", "cwd": worktree})
				appendTitleRecord(t, want, map[string]any{"type": "custom-title", "customTitle": "Current worktree"})
				if readWhileRunning {
					var readers sync.WaitGroup
					for range 8 {
						readers.Go(func() {
							got, ok := store.Get(chat.ID)
							if !ok || got.NativeSessionPath != want || got.Title != "Current worktree" || got.Status != chatmodel.StatusRunning {
								t.Errorf("running viewer retained the fallback: %+v", got)
							}
						})
					}
					readers.Wait()
				}
			}}
			app := NewApp(store, runner, "", "")
			t.Cleanup(func() { app.Close() })
			if _, err := app.runTurn(t.Context(), chat.ID, "worktree prompt", func(agent.AgentEvent) error { return nil }); err != nil {
				t.Fatal(err)
			}
			current, ok := store.Get(chat.ID)
			if !ok || current.NativeSessionPath != want || current.Title != "Current worktree" || current.Status != chatmodel.StatusCompleted {
				t.Fatalf("finished turn retained the fallback: %+v", current)
			}
			if _, err := os.Stat(oldPath); err != nil {
				t.Fatalf("old copy should still exist: %v", err)
			}
			if directory, err := store.sessionFileDirectory(current); err != nil || directory != worktree {
				t.Fatalf("file viewing directory = %q, %v; want %q", directory, err, worktree)
			}
			if directory, err := store.sessionDirectory(current); err != nil || directory != project.Path {
				t.Fatalf("execution directory = %q, %v; want %q", directory, err, project.Path)
			}
		})
	}
}

func TestNativeTranscriptHintSurvivesRestart(t *testing.T) {
	localSessionHomes(t)
	store := testStore(t)
	project := testProject(t, store)
	chat, err := store.createSession("", project.ID, chatmodel.BackendClaude)
	if err != nil {
		t.Fatal(err)
	}
	const id = "late-worktree-session"
	if err := store.SetNativeSession(chat.ID, id); err != nil {
		t.Fatal(err)
	}
	chat, _ = store.getSession(chat.ID)
	oldPath := writeWorktreeTranscript(t, "a-old-copy", id)
	worktree := t.TempDir()
	saveTestTranscriptHint(t, store, chat, worktree)
	if got, err := store.nativeTranscriptPath(chat); err != nil || got != oldPath {
		t.Fatalf("initial fallback = %q, %v", got, err)
	}
	stale, _ := store.getSession(chat.ID)
	root := store.Root()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	encoded := regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(worktree, "-")
	want := writeWorktreeTranscript(t, encoded, id, worktree)
	got, ok := reopened.Get(chat.ID)
	if !ok || got.NativeSessionPath != want {
		t.Fatalf("restart lost the pending hint: %+v", got)
	}
	// An in-flight request can still hold the old, existing fallback path.
	if path, err := reopened.nativeTranscriptPath(stale); err != nil || path != want {
		t.Fatalf("stale reader reused the old copy: %q, %v", path, err)
	}
}

func TestNativeTranscriptHintClearsOnSessionChange(t *testing.T) {
	for _, running := range []bool{false, true} {
		name := "session"
		if running {
			name = "turn"
		}
		t.Run(name, func(t *testing.T) {
			localSessionHomes(t)
			store := testStore(t)
			project := testProject(t, store)
			chat, err := store.createSession("", project.ID, chatmodel.BackendClaude)
			if err != nil {
				t.Fatal(err)
			}
			turn, err := store.BeginTurn(chat.ID, "worktree prompt")
			if err != nil {
				t.Fatal(err)
			}
			announce := func(id string) error {
				if running {
					return store.setTurnNativeSession(chat.ID, turn.ID, id, "")
				}
				return store.SetNativeSession(chat.ID, id)
			}
			const id = "old-worktree-session"
			if err := announce(id); err != nil {
				t.Fatal(err)
			}
			encoded := regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(project.Path, "-")
			want := writeWorktreeTranscript(t, encoded, id, project.Path)
			worktree := t.TempDir()
			current, _ := store.getSession(chat.ID)
			saveTestTranscriptHint(t, store, current, worktree)
			if got, err := store.nativeTranscriptPath(current); err != nil || got != want {
				t.Fatalf("initial fallback = %q, %v", got, err)
			}
			if err := announce(id); err != nil {
				t.Fatal(err)
			}
			// An identical announcement keeps retrying its reported directory.
			encoded = regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(worktree, "-")
			oldPath := writeWorktreeTranscript(t, encoded, id, worktree)
			if err := os.Chtimes(oldPath, time.Now(), time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			if got, err := store.nativeTranscriptPath(current); err != nil || got != oldPath {
				t.Fatalf("same-session announcement lost its hint: %q, %v", got, err)
			}
			for _, native := range []string{"other-worktree-session", id} {
				if err := announce(native); err != nil {
					t.Fatal(err)
				}
			}
			current, _ = store.getSession(chat.ID)
			if got, err := store.nativeTranscriptPath(current); err != nil || got != want {
				t.Fatalf("switched session retained its old hint: %q, %v; want %q", got, err, want)
			}
		})
	}
}

func TestNativeTranscriptPathUsesSessionWorkspace(t *testing.T) {
	localSessionHomes(t)
	store := testStore(t)
	project, err := store.SaveProject(Project{Name: "Project", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := store.createSession("", project.ID, chatmodel.BackendClaude)
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(t.TempDir(), "worktree")
	if _, err := store.db.Exec(`INSERT INTO session_workspaces VALUES(?,?)`, chat.ID, workspace); err != nil {
		t.Fatal(err)
	}
	const id = "workspace-session"
	writeWorktreeTranscript(t, "a-copied-project", id)
	encoded := regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(workspace, "-")
	want := writeWorktreeTranscript(t, encoded, id, workspace)
	chat.NativeSessionID = id
	if err := store.SetNativeSession(chat.ID, id); err != nil {
		t.Fatal(err)
	}
	if got, err := store.nativeTranscriptPath(chat); err != nil || got != want {
		t.Fatalf("workspace path = %q, %v; want %q", got, err, want)
	}
	// The provider may initialize in a different worktree before its records
	// can be indexed. Its cwd is a locator hint, not a new execution directory.
	reported := filepath.Join(t.TempDir(), "reported-worktree")
	want = writeWorktreeTranscript(t, regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(reported, "-"), id, reported)
	if err := os.Chtimes(want, time.Now(), time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	saveTestTranscriptHint(t, store, chat, reported)
	if got, err := store.nativeTranscriptPath(chat); err != nil || got != want {
		t.Fatalf("reported cwd path = %q, %v; want %q", got, err, want)
	}
	if current, _ := store.getSession(chat.ID); current.NativeSessionPath != want {
		t.Fatal("provider cwd did not refresh the saved locator")
	}
	if got, err := store.sessionDirectory(chat); err != nil || got != workspace {
		t.Fatalf("locator changed launch directory: %q, %v", got, err)
	}
}

func TestNativeTranscriptPathDoesNotOverwriteChangedSession(t *testing.T) {
	localSessionHomes(t)
	store := testStore(t)
	chat, err := store.createSession("", "", chatmodel.BackendClaude)
	if err != nil {
		t.Fatal(err)
	}
	oldPath := writeWorktreeTranscript(t, "old-worktree", "old-session")
	chat.NativeSessionID = "old-session"
	newPath := writeWorktreeTranscript(t, "new-worktree", "new-session")
	if err := store.SetNativeSessionPath(chat.ID, "new-session", newPath); err != nil {
		t.Fatal(err)
	}
	if got, err := store.nativeTranscriptPath(chat); err != nil || got != oldPath {
		t.Fatalf("old snapshot locator = %q, %v", got, err)
	}
	if current, _ := store.getSession(chat.ID); current.NativeSessionID != "new-session" || current.NativeSessionPath != newPath {
		t.Fatalf("stale reader overwrote a switched session: %+v", current)
	}
}

func TestNativeSessionAnnouncementInvalidatesOldPath(t *testing.T) {
	t.Parallel()
	for _, running := range []bool{false, true} {
		t.Run(map[bool]string{false: "session", true: "running turn"}[running], func(t *testing.T) {
			store := testStore(t)
			chat, err := store.createSession("", "", chatmodel.BackendClaude)
			if err != nil {
				t.Fatal(err)
			}
			turn, err := store.BeginTurn(chat.ID, "worktree prompt")
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "old.jsonl")
			if err := store.SetNativeSessionPath(chat.ID, "old-session", path); err != nil {
				t.Fatal(err)
			}
			announce := func(id string) error {
				if running {
					return store.setTurnNativeSession(chat.ID, turn.ID, id, "")
				}
				return store.SetNativeSession(chat.ID, id)
			}
			if err := announce("old-session"); err != nil {
				t.Fatal(err)
			}
			if current, _ := store.getSession(chat.ID); current.NativeSessionPath != path {
				t.Fatal("repeated announcement discarded the same session's path")
			}
			if err := announce("new-session"); err != nil {
				t.Fatal(err)
			}
			if current, _ := store.getSession(chat.ID); current.NativeSessionID != "new-session" || current.NativeSessionPath != "" {
				t.Fatal("new session retained the previous session's path")
			}
		})
	}
}
