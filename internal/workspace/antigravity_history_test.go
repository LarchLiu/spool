package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"spool/internal/agent"
	"spool/internal/library"
	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

func nativeAgyField(tag int, value []byte) []byte {
	out := binary.AppendUvarint(nil, uint64(tag<<3|2))
	out = binary.AppendUvarint(out, uint64(len(value)))
	return append(out, value...)
}
func nativeAgyStep(tag int, text string) []byte {
	return nativeAgyField(tag, nativeAgyField(1, []byte(text)))
}
func nativeAgyFixture(t *testing.T, root, id, directory string, count int) string {
	t.Helper()
	parent := filepath.Join(root, "antigravity-cli", "conversations")
	if err := os.MkdirAll(parent, 0700); err != nil {
		t.Fatal(err)
	}
	summary, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(root, "antigravity-cli", "conversation_summaries.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer summary.Close()
	if _, err = summary.Exec(`CREATE TABLE IF NOT EXISTS conversation_summaries(conversation_id TEXT,title TEXT,workspace_uris TEXT)`); err != nil {
		t.Fatal(err)
	}
	uris, _ := json.Marshal([]string{(&url.URL{Scheme: "file", Path: directory}).String()})
	if _, err = summary.Exec(`INSERT INTO conversation_summaries VALUES(?,?,?)`, id, "Agy source", string(uris)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, id+".db")
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE steps(idx INTEGER PRIMARY KEY,step_payload BLOB)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i++ {
		if _, err = db.Exec(`INSERT INTO steps VALUES(?,?)`, i*10, nativeAgyStep(19, "same user prompt")); err != nil {
			t.Fatal(err)
		}
		answer := fmt.Sprintf("answer %d %s", i, strings.Repeat("x", 6000))
		if i == 0 {
			answer = "outside-window needle 中文短词 %_ " + answer
		}
		if _, err = db.Exec(`INSERT INTO steps VALUES(?,?)`, i*10+3, nativeAgyStep(20, answer)); err != nil {
			t.Fatal(err)
		}
	}
	return path
}
func nativeAgyStore(t *testing.T, count int) (*Store, User, Project, chatmodel.Session, string) {
	t.Helper()
	return nativeAgyStoreWithExecutable(t, count, "fixture-agy")
}

func nativeAgyStoreWithExecutable(t *testing.T, count int, executable string) (*Store, User, Project, chatmodel.Session, string) {
	t.Helper()
	s := testStore(t)
	u := testUser(t, s, "agy-history-owner")
	p := testProject(t, s, u)
	p.SharedChats, p.SharedLocalChats = true, true
	var err error
	p, err = s.SaveProject(p)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	t.Setenv("GEMINI_HOME", root)
	t.Setenv("HOME", t.TempDir())
	path := nativeAgyFixture(t, root, "native-source", p.Path, count)
	s.localSources = map[chatmodel.Backend]agent.SessionLister{chatmodel.BackendAntigravity: agent.AntigravitySessionLister{Root: root}}
	if err = s.saveAgent(AgentInfo{Backend: chatmodel.BackendAntigravity, Enabled: true, Installed: true, Executable: executable}); err != nil {
		t.Fatal(err)
	}
	if err = s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	chats, err := s.UserSessions(u.ID, p.ID)
	if err != nil || len(chats) != 1 {
		t.Fatalf("sources=%+v err=%v", chats, err)
	}
	if chats[0].NativeHistory == nil || chats[0].AgentState == nil || !chats[0].AgentState.Capabilities.HistoryBind || !*chats[0].CanControl || !*chats[0].CanEdit || !*chats[0].CanStop || *chats[0].CanDelete {
		t.Fatalf("source metadata/controls=%+v", chats[0])
	}
	return s, u, p, chats[0], path
}

func TestAntigravityWorkspaceBindingAndSourceRemoval(t *testing.T) {
	s, u, p, source, path := nativeAgyStore(t, 60)
	view, ok := s.Get(source.ID)
	if !ok || view.History != nil && view.History.Error != "" || len(view.Turns) != 60 || view.Transcript.Source != "antigravity-native" {
		t.Fatalf("view=%+v", view)
	}
	page, err := historyPage(view, "")
	if err != nil || !page.History.HasMore || len(page.Turns) >= 60 {
		t.Fatalf("page=%+v err=%v", page.History, err)
	}
	if _, err = s.bindAntigravityHistory(t.Context(), u.ID, p.ID, source.ID, "stale", nil); !errors.Is(err, errAntigravitySourceChanged) {
		t.Fatalf("stale import=%v", err)
	}
	chat, err := s.bindAntigravityHistory(t.Context(), u.ID, p.ID, source.ID, view.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	if chat.LocalSession || chat.ID == source.ID || len(chat.Turns) != 60 || chat.NativeHistory == nil || chat.NativeSessionID != source.NativeSessionID {
		t.Fatalf("import=%+v", chat)
	}
	again, err := s.bindAntigravityHistory(t.Context(), u.ID, p.ID, source.ID, view.NativeHistory.Version, nil)
	if err != nil || again.ID != chat.ID {
		t.Fatalf("retry=%+v err=%v", again, err)
	}
	if err = s.checkAntigravityBinding(t.Context(), chat.ID); err != nil {
		t.Fatal(err)
	}
	assertNoStoredHistoryBodyTables(t, s)
	if err = s.saveACPEvent(agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: chat.NativeSessionID, SessionID: chat.NativeSessionID, Generation: "after-restart", EntityID: "message", TurnID: chat.Turns[0].ID, Replay: true, Event: agent.AgentEvent{Part: &chatmodel.Part{ID: "message", Kind: "text", Role: "assistant", Text: "unknown-old-secret", Replace: true}}}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(chat.ID)
	transcript, _ := json.Marshal(got.Transcript)
	if strings.Contains(string(transcript), "unknown-old-secret") {
		t.Fatal("replay became history")
	}
	storeRoot := s.root
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(storeRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	got, ok = reopened.Get(chat.ID)
	if !ok || len(got.Turns) != 60 || got.Turns[0].Prompt != "same user prompt" {
		t.Fatalf("native history missing after restart: %+v", got.History)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	got, ok = reopened.Get(chat.ID)
	if !ok || len(got.Turns) != 0 || got.NativeHistory == nil || got.NativeHistory.Status != "unavailable" || got.History == nil || got.History.Error == "" {
		t.Fatal("missing source silently fell back", got)
	}
	if err = reopened.checkAntigravityBinding(t.Context(), chat.ID); err == nil {
		t.Fatal("missing source silently resumed")
	}
}

func TestAntigravityWorkspaceLegacyBindingRevision(t *testing.T) {
	for _, generation := range []string{"before-commands", "commands-disabled", "commands-enabled"} {
		t.Run(generation, func(t *testing.T) {
			s, user, project, source, _ := nativeAgyStore(t, 1)
			bound, err := s.bindAntigravityHistory(t.Context(), user.ID, project.ID, source.ID, source.NativeHistory.Version, nil)
			if err != nil {
				t.Fatal(err)
			}
			profile, err := antigravityProfileFromReader(s.db)
			if err != nil {
				t.Fatal(err)
			}
			root, err := agent.AntigravityHistoryRoot(profile, project.Path)
			if err != nil {
				t.Fatal(err)
			}
			var commands *bool
			if generation != "before-commands" {
				enabled := generation == "commands-enabled"
				commands = &enabled
			}
			// 固定历史序列化格式，不依赖当前 ACPProfile；旧版本没有
			// AllowCommands 字段，而不是带值为 false 的同名字段。
			type legacyProfile struct {
				Backend       chatmodel.Backend
				Executable    string
				Args          []string
				Env           []string
				RemoveEnv     []string
				Revision      string
				AllowResume   bool
				AllowLoad     bool
				AllowCommands *bool `json:",omitempty"`
				SessionConfig any
			}
			body, err := json.Marshal(struct {
				Profile legacyProfile
				Root    string
			}{legacyProfile{profile.Backend, profile.Executable, profile.Args, profile.Env, profile.RemoveEnv, "antigravity-acp-v1", true, true, commands, nil}, root})
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(body)
			legacy := fmt.Sprintf("%x", sum[:])
			if _, err = s.db.Exec(`UPDATE antigravity_native_bindings SET profile_revision=? WHERE chat_id=?`, legacy, bound.ID); err != nil {
				t.Fatal(err)
			}
			if err = s.checkAntigravityBinding(t.Context(), bound.ID); err != nil {
				t.Fatal("upgrade invalidated unchanged native source", err)
			}
			view, ok := s.Get(bound.ID)
			if !ok || len(view.Turns) != 1 || view.NativeHistory.Status != "complete" {
				t.Fatalf("legacy binding lost history: %+v", view)
			}
			assertAgyNavigation(t, s, user.ID, project.ID, bound.ID)
			var stored string
			if err = s.db.QueryRow(`SELECT profile_revision FROM antigravity_native_bindings WHERE chat_id=?`, bound.ID).Scan(&stored); err != nil || stored != legacy {
				t.Fatal("read rewrote the legacy binding", stored, err)
			}
			if err = s.saveAgent(AgentInfo{Backend: chatmodel.BackendAntigravity, Enabled: true, Installed: true, Executable: "different-provider"}); err != nil {
				t.Fatal(err)
			}
			if err = s.checkAntigravityBinding(t.Context(), bound.ID); !errors.Is(err, errAntigravitySourceChanged) {
				t.Fatal("legacy compatibility accepted changed executable", err)
			}
			assertAgyNavigation(t, s, user.ID, project.ID, source.ID, bound.ID)
		})
	}
}

func TestAntigravityWorkspaceLegacyIdentityAcrossReboot(t *testing.T) {
	s, user, project, source, path := nativeAgyStore(t, 1)
	bound, err := s.bindAntigravityHistory(t.Context(), user.ID, project.ID, source.ID, source.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	legacyHash := func(devShift bool) string {
		v := reflect.ValueOf(info.Sys())
		if v.Kind() == reflect.Pointer {
			v = v.Elem()
		}
		var raw strings.Builder
		for _, name := range []string{"Dev", "Ino", "CreationTime", "FileIndexHigh", "FileIndexLow", "VolumeSerialNumber"} {
			field := v.FieldByName(name)
			if !field.IsValid() || !field.CanInterface() {
				continue
			}
			val := field.Interface()
			if devShift && name == "Dev" {
				switch runtime.GOOS {
				case "darwin":
					dev := uint64(field.Int())
					major := (dev >> 24) & 0xff
					minor := (dev & 0xffffff) ^ 3
					val = int32((major << 24) | minor)
				case "linux":
					dev := field.Uint()
					major := ((dev & 0x00000000000fff00) >> 8) | ((dev & 0xfffff00000000000) >> 32)
					minor := ((dev & 0x00000000000000ff) | ((dev & 0x00000ffffff00000) >> 12)) ^ 3
					val = ((major & 0x00000fff) << 8) | ((major & 0xfffff000) << 32) | ((minor & 0x000000ff) << 0) | ((minor & 0xffffff00) << 12)
				}
			}
			_, _ = fmt.Fprintf(&raw, "%s=%v;", name, val)
		}
		sum := sha256.Sum256([]byte(raw.String()))
		return fmt.Sprintf("%x", sum[:])
	}
	legacy := legacyHash(true)
	// 同时验证 acp_native_turns 中保存的旧 identity（即使尚未回填 turn_step=-1）在跨重启后仍保留回合归属且不被改写为新格式。
	turnID := chatmodel.NewID()
	if _, err = s.db.Exec(`INSERT INTO acp_turn_metadata(chat_id,id,status,started_at) VALUES(?,?,?,?)`, bound.ID, turnID, chatmodel.StatusCompleted, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`INSERT INTO turn_actors(session_id,turn_id,user_id,native_session_id,actor_kind,started_at) VALUES(?,?,?,?,'user',?)`, bound.ID, turnID, user.ID, bound.NativeSessionID, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`INSERT INTO acp_native_turns(chat_id,turn_id,native_id,identity,before_step,turn_step) VALUES(?,?,?,?,?,?)`, bound.ID, turnID, bound.NativeSessionID, legacy, -1, -1); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`INSERT INTO acp_native_messages(chat_id,turn_id,native_id,generation,step) VALUES(?,?,?,?,?)`, bound.ID, turnID, bound.NativeSessionID, "gen", 3); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE antigravity_native_bindings SET identity=? WHERE chat_id=?`, legacy, bound.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.checkAntigravityBinding(t.Context(), bound.ID); err != nil {
		t.Fatalf("shifted st_dev invalidated unchanged Antigravity binding: %v", err)
	}
	view, ok := s.Get(bound.ID)
	if !ok || len(view.Turns) != 1 || view.NativeHistory == nil || view.NativeHistory.Status != "complete" {
		t.Fatalf("legacy identity binding lost history: %+v", view)
	}
	if view.Turns[0].ID != turnID || view.Turns[0].UserID != user.ID {
		t.Fatalf("legacy turn attribution lost across st_dev shift: %+v", view.Turns[0])
	}
	assertAgyNavigation(t, s, user.ID, project.ID, bound.ID)
	var storedBinding, storedTurn string
	var storedStep int64
	if err = s.db.QueryRow(`SELECT identity FROM antigravity_native_bindings WHERE chat_id=?`, bound.ID).Scan(&storedBinding); err != nil || storedBinding != legacy {
		t.Fatalf("read rewrote legacy binding identity: got %q want %q err=%v", storedBinding, legacy, err)
	}
	if err = s.db.QueryRow(`SELECT identity,turn_step FROM acp_native_turns WHERE chat_id=? AND turn_id=?`, bound.ID, turnID).Scan(&storedTurn, &storedStep); err != nil || storedTurn != legacy || storedStep != 0 {
		t.Fatalf("reconcile rewrote legacy turn identity or missed turn_step: got identity=%q step=%d want identity=%q step=0 err=%v", storedTurn, storedStep, legacy, err)
	}
	// 真正替换同路径 .db（inode 变化，即使内容与 mtime 相同）仍必须拒绝。
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	replacement := path + ".replacement"
	if err = os.WriteFile(replacement, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(replacement, time.Now(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	if err = s.checkAntigravityBinding(t.Context(), bound.ID); !errors.Is(err, errAntigravitySourceChanged) {
		t.Fatalf("file replacement was accepted by legacy identity matcher: %v", err)
	}
	replacedView, ok := s.Get(bound.ID)
	if !ok || len(replacedView.Turns) != 0 || replacedView.NativeHistory == nil || replacedView.NativeHistory.Status != "unavailable" {
		t.Fatalf("replaced file did not mark history unavailable: %+v", replacedView)
	}
	assertAgyNavigation(t, s, user.ID, project.ID, source.ID, bound.ID)
}

func TestAntigravityProfileFingerprintSeparatesCapabilities(t *testing.T) {
	t.Setenv("GEMINI_HOME", t.TempDir())
	directory := t.TempDir()
	profile := agent.AntigravityProfile("fixture-agy")
	original, err := antigravityProfileFingerprint(profile, directory)
	if err != nil {
		t.Fatal(err)
	}
	capabilities := profile
	capabilities.AllowResume, capabilities.AllowLoad, capabilities.AllowCommands = false, false, false
	capabilities.Revision = "new-capability-policy"
	if current, err := antigravityProfileFingerprint(capabilities, directory); err != nil || current != original {
		t.Fatal("runner policy changed native source identity", current, err)
	}
	otherDirectory, otherRoot := t.TempDir(), t.TempDir()
	for _, change := range []string{"executable", "args", "env", "remove-env", "root", "directory"} {
		t.Run(change, func(t *testing.T) {
			changed, cwd := profile, directory
			switch change {
			case "executable":
				changed.Executable = "different-provider"
			case "args":
				changed.Args = []string{"different-source-mode"}
			case "env":
				changed.Env = []string{"SOURCE_CONFIG=changed"}
			case "remove-env":
				changed.RemoveEnv = []string{"SOURCE_CONFIG"}
			case "root":
				changed.Env = []string{"GEMINI_HOME=" + otherRoot}
			case "directory":
				cwd = otherDirectory
			}
			if current, err := antigravityProfileFingerprint(changed, cwd); err != nil || current == original {
				t.Fatal("changed source configuration kept its revision", current, err)
			}
		})
	}
}

func TestAntigravityHistoryCacheRevalidatesAfterGate(t *testing.T) {
	for _, change := range []string{"db", "wal", "replacement", "missing", "symlink"} {
		t.Run(change, func(t *testing.T) {
			s, _, _, chat, path := nativeAgyStore(t, 1)
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if change == "wal" {
				db.SetMaxOpenConns(1)
				if _, err = db.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0`); err != nil {
					t.Fatal(err)
				}
			}
			first, err := s.readAntigravityLocal(t.Context(), chat)
			if err != nil {
				t.Fatal(err)
			}
			oldSource, err := agent.StatAntigravityHistory(t.Context(), path)
			if err != nil || oldSource.Generation != first.Generation {
				t.Fatal("fixture generation mismatch", err)
			}
			oldDBInfo, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			unlock, err := s.antigravityCache.lock(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(unlock) }
			ctx, cancel := context.WithCancel(t.Context())
			type result struct {
				history antigravityHistorySnapshot
				err     error
			}
			done := make(chan result, 1)
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				history, readErr := s.readAntigravityLocalWithSource(ctx, chat, &oldSource)
				done <- result{history, readErr}
			}()
			defer func() { cancel(); release(); <-finished }()
			deadline := time.NewTimer(5 * time.Second)
			defer deadline.Stop()
			for {
				s.antigravityCache.mu.Lock()
				waiting := s.antigravityCache.gates[filepath.Clean(path)].refs == 2
				s.antigravityCache.mu.Unlock()
				if waiting {
					break
				}
				select {
				case <-deadline.C:
					t.Fatal("reader did not wait for the file gate")
				case <-time.After(time.Millisecond):
				}
			}
			switch change {
			case "db", "wal":
				if _, err = db.Exec(`INSERT INTO steps VALUES(90,?), (93,?)`, nativeAgyStep(19, "gate update"), nativeAgyStep(20, "new gated answer")); err != nil {
					t.Fatal(err)
				}
				current, err := agent.StatAntigravityHistory(t.Context(), path)
				if err != nil || current.Generation == oldSource.Generation || current.Identity != oldSource.Identity {
					t.Fatal("append did not change only the generation", current, err)
				}
				if change == "wal" {
					currentDBInfo, err := os.Stat(path)
					if err != nil || !os.SameFile(oldDBInfo, currentDBInfo) || currentDBInfo.Size() != oldDBInfo.Size() || !currentDBInfo.ModTime().Equal(oldDBInfo.ModTime()) {
						t.Fatal("WAL-only fixture changed the DB file", err)
					}
				}
			case "replacement":
				if err = db.Close(); err != nil {
					t.Fatal(err)
				}
				body, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(path+".replacement", body, 0600); err != nil {
					t.Fatal(err)
				}
				if err = os.Rename(path+".replacement", path); err != nil {
					t.Fatal(err)
				}
			case "missing", "symlink":
				if err = db.Close(); err != nil {
					t.Fatal(err)
				}
				if change == "symlink" {
					if err = os.Rename(path, path+".held"); err != nil {
						t.Fatal(err)
					}
					if err = os.Symlink(path+".held", path); err != nil {
						t.Fatal(err)
					}
				} else if err = os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			release()
			got := <-done
			if change == "replacement" || change == "missing" || change == "symlink" {
				if got.err == nil {
					t.Fatalf("changed source returned stale cached generation %s", got.history.Generation)
				}
				return
			}
			if got.err != nil || got.history.Generation == first.Generation || len(got.history.Turns) != 2 || got.history.Turns[1].Prompt != "gate update" {
				t.Fatalf("reader returned pre-gate history: generation=%s old=%s turns=%d err=%v", got.history.Generation, first.Generation, len(got.history.Turns), got.err)
			}
		})
	}
}

func TestAntigravityWorkspaceCursorPermissionsAndPartial(t *testing.T) {
	s, u, p, source, path := nativeAgyStore(t, 3)
	view, _ := s.Get(source.ID)
	other := testUser(t, s, "other-history-user")
	if _, err := s.bindAntigravityHistory(t.Context(), other.ID, p.ID, source.ID, view.NativeHistory.Version, nil); !errors.Is(err, os.ErrPermission) {
		t.Fatal("non-member binding admitted", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO steps VALUES(99,?)`, []byte{0xff})
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	partial, ok := s.Get(source.ID)
	if !ok || partial.NativeHistory.Status != "partial" || partial.NativeHistory.SkippedSteps != 1 || len(partial.Turns) != 3 {
		t.Fatal("partial state lost", partial.NativeHistory)
	}
	if _, err = s.bindAntigravityHistory(t.Context(), u.ID, p.ID, source.ID, view.NativeHistory.Version, nil); !errors.Is(err, errAntigravitySourceChanged) {
		t.Fatal("stale version admitted", err)
	}
	bound, err := s.bindAntigravityHistory(t.Context(), u.ID, p.ID, source.ID, partial.NativeHistory.Version, nil)
	if err != nil || bound.NativeHistory.Status != "partial" {
		t.Fatal("partial binding failed", err)
	}
	p.SharedLocalChats = false
	if _, err = s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	if _, err = s.readAntigravityLocal(t.Context(), source); !errors.Is(err, os.ErrPermission) {
		t.Fatal("revoked local source remained readable", err)
	}
	if owned, ok := s.Get(bound.ID); !ok || len(owned.Turns) != 3 {
		t.Fatal("owned binding incorrectly inherited Local sharing", owned.History)
	}
	assertNoStoredHistoryBodyTables(t, s)
}

func TestAntigravityWorkspaceLocalReaderRechecksProfileRoot(t *testing.T) {
	s, _, _, source, _ := nativeAgyStore(t, 1)
	if history, err := s.readAntigravityLocal(t.Context(), source); err != nil || len(history.Turns) != 1 {
		t.Fatal("current profile source is unreadable", err)
	}
	t.Setenv("GEMINI_HOME", t.TempDir())
	if _, err := s.readAntigravityLocal(t.Context(), source); err == nil {
		t.Fatal("cached local source escaped the current effective provider home")
	}
	got, ok := s.Get(source.ID)
	if !ok || len(got.Turns) != 0 || got.NativeHistory.Status != "unavailable" || got.History == nil || got.History.Error == "" {
		t.Fatal("changed profile retained an old local body", got.NativeHistory)
	}
}

func TestAntigravityWorkspaceHTTPBindDoesNotPrepare(t *testing.T) {
	s, _, p, source, _ := nativeAgyStore(t, 2)
	runner := &publicACPRunner{}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { a.Close() })
	cookie, csrf := loginRequest(t, a, "agy-history-owner")
	request := func(method, path, body string, profiles bool) *httptest.ResponseRecorder {
		r := localRequest(method, path, strings.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		if profiles {
			r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	body, _ := json.Marshal(map[string]string{"project_id": p.ID, "source_id": source.ID, "source_version": source.NativeHistory.Version})
	unsupported := request("POST", "/api/chats/native-bind", string(body), false)
	if unsupported.Code != 409 {
		t.Fatal("missing profile capability admitted", unsupported.Code, unsupported.Body.String())
	}
	bad := request("POST", "/api/chats/native-bind", strings.TrimSuffix(string(body), "}")+`,"path":"/private"}`, true)
	if bad.Code != 400 {
		t.Fatal("unknown field admitted", bad.Code, bad.Body.String())
	}
	w := request("POST", "/api/chats/native-bind", string(body), true)
	if w.Code != 200 {
		t.Fatal("binding failed", w.Code, w.Body.String())
	}
	var bound struct {
		Chat    chatmodel.Session `json:"chat"`
		Binding struct {
			Status string `json:"status"`
		} `json:"binding"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &bound); err != nil || bound.Chat.ID == "" || bound.Binding.Status != "complete" {
		t.Fatal("binding response contract missing", err, w.Body.String())
	}
	if runner.prepared != 0 || runner.text != "" {
		t.Fatal("binding invoked agent")
	}
	assertNoStoredHistoryBodyTables(t, s)
	w = request("GET", "/api/chats/search?project_id="+p.ID+"&q=outside-window", "", true)
	if w.Code != 404 || runner.prepared != 0 {
		t.Fatal("unsupported search endpoint invoked agent", w.Code, w.Body.String())
	}
}

func TestAntigravityWorkspacePersistedCanonicalRejectsUnknownSecretReplay(t *testing.T) {
	s := testStore(t)
	chat := acpStoreChat(t, s)
	turn, err := s.BeginTurn(chat.ID, "input")
	if err != nil {
		t.Fatal(err)
	}
	event := agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: "root-replay", SessionID: "root-replay", Generation: "initial-generation", TurnID: turn.ID, EntityID: "known-message", Event: agent.AgentEvent{Part: &chatmodel.Part{ID: "canonical-part", Kind: "text", Role: "assistant", Text: "sanitized canonical"}}}
	if err = s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{SessionID: "root-replay"}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	root := s.root
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	event.Generation = "new-generation"
	event.Replay = true
	event.Event.Part.Replace = true
	event.Event.Part.Text = "unknown-previous-credential"
	if err = reopened.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	got, _ := reopened.Get(chat.ID)
	if len(got.Turns) != 0 || got.History == nil || got.History.Error == "" {
		t.Fatal("restart or replay restored a non-native body", got)
	}
	event.Replay = false
	event.Event.Part.Replace = false
	event.Event.Part.Text = " live"
	if err = reopened.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	got, _ = reopened.Get(chat.ID)
	if len(got.Turns) != 1 || got.Turns[0].Reply != " live" {
		t.Fatal("live event blocked or old body restored", got.Turns)
	}
	assertNoStoredHistoryBodyTables(t, reopened)
}

func TestAntigravityWorkspaceKnownCredentialsAreRedactedFromNativeHistory(t *testing.T) {
	secret := "fixture-private-credential-do-not-publish"
	t.Setenv("SPOOL_TEST_SECRET", secret)
	s, u, p, source, path := nativeAgyStore(t, 1)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE steps SET step_payload=? WHERE idx=3`, nativeAgyStep(20, "public reply "+secret))
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	view, ok := s.Get(source.ID)
	if !ok || view.History != nil && view.History.Error != "" || view.Turns[0].Reply != "public reply [redacted]" {
		t.Fatalf("unsafe history=%+v", view)
	}
	assertNoStoredHistoryBodyTables(t, s)
	chat, err := s.bindAntigravityHistory(t.Context(), u.ID, p.ID, source.ID, view.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	if chat.Turns[0].Reply != "public reply [redacted]" {
		t.Fatal("secret imported", chat.Turns[0].Reply)
	}
}

func TestAntigravityWorkspaceChatMCPSecretsAreRedactedFromLocalAndBoundHistory(t *testing.T) {
	s, u, p, source, path := nativeAgyStore(t, 1)
	secrets := []string{"fixture-chat-header-private", "fixture-chat-env-private"}
	entries := []library.Entry{
		{Kind: library.KindMCP, Name: "chat HTTP", Enabled: true, MCP: &library.MCPConfig{Transport: "http", URL: "http://127.0.0.1:1/mcp", Headers: map[string]string{"X-Arbitrary": secrets[0]}}},
		{Kind: library.KindMCP, Name: "chat stdio", Enabled: true, MCP: &library.MCPConfig{Transport: "stdio", Command: "fixture-command", Env: map[string]string{"API_KEY": secrets[1]}}},
	}
	for _, entry := range entries {
		item, err := s.SaveLibraryItem(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.UpdateChatLibraryMCP(source.ID, item.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	resources, err := s.ChatLibrary(p.ID, source.ID, "")
	if err != nil || len(resources.MCPs) != 2 {
		t.Fatal("chat runtime selection missing", resources, err)
	}
	defaults, err := s.ChatLibrary(p.ID, "", "")
	if err != nil || len(defaults.MCPs) != 0 {
		t.Fatal("chat-only resources entered project defaults", defaults, err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	private := strings.Join(secrets, " ")
	for index, step := range map[int64][]byte{
		0: nativeAgyStep(19, "public prompt "+private),
		3: nativeAgyStep(20, "public reply "+private),
		4: nativeAgyField(28, nativeAgyField(4, []byte("public tool output "+private))),
	} {
		if _, err = db.Exec(`INSERT OR REPLACE INTO steps VALUES(?,?)`, index, step); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	assertSafe := func(chat chatmodel.Session) {
		t.Helper()
		if chat.History != nil && chat.History.Error != "" || len(chat.Turns) != 1 || chat.Turns[0].Prompt != "public prompt [redacted] [redacted]" || chat.Turns[0].Reply != "public reply [redacted] [redacted]" {
			t.Fatal("chat-level MCP credentials were not redacted", chat.Turns, chat.History)
		}
		body, err := json.Marshal(chat)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range secrets {
			if strings.Contains(string(body), secret) {
				t.Fatal("chat snapshot exposed an MCP credential")
			}
		}
		foundTool := false
		for i, part := range chat.Transcript.Parts {
			if part.Kind != "tool_result" {
				continue
			}
			ref := toolPartRef(chat.ID, chat.Turns[0], i, part)
			page, ok := readToolDetailPage(chat, ref, 0, "")
			if !ok || !strings.Contains(page.Text, "public tool output [redacted] [redacted]") {
				t.Fatal("tool details were not redacted", page, ok)
			}
			foundTool = true
		}
		if !foundTool {
			t.Fatal("native tool result missing from snapshot")
		}
	}
	view, ok := s.Get(source.ID)
	if !ok {
		t.Fatal("local source missing")
	}
	assertSafe(view)
	bound, err := s.bindAntigravityHistory(t.Context(), u.ID, p.ID, source.ID, view.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal("chat-specific resources prevented native binding", err)
	}
	assertSafe(bound)
	boundResources, err := s.ChatLibrary(p.ID, bound.ID, "")
	if err != nil || len(boundResources.MCPs) != len(resources.MCPs) || boundResources.Revision != resources.Revision {
		t.Fatal("binding did not preserve source runtime selection", boundResources, err)
	}
	assertNoStoredHistoryBodyTables(t, s)
}

func TestAntigravityWorkspaceChatMCPSecretsAreRedactedFromDiscoveredTitle(t *testing.T) {
	s, u, p, source, path := nativeAgyStore(t, 1)
	item, err := s.SaveLibraryItem(acpLibraryHTTPEntry("chat-title"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdateChatLibraryMCP(source.ID, item.ID, true); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(filepath.Dir(filepath.Dir(path)), "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE conversation_summaries SET title=? WHERE conversation_id=?`, "public title chat-title-private", source.NativeSessionID)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err = s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	chats, err := s.UserSessions(u.ID, p.ID)
	if err != nil || len(chats) != 1 || chats[0].ID != source.ID || chats[0].Title != "public title [redacted]" {
		t.Fatal("discovery exposed chat-level MCP credential in title", chats, err)
	}
	view, ok := s.Get(source.ID)
	if !ok || view.Title != chats[0].Title {
		t.Fatal("discovery and opened history titles diverged", view.Title, ok)
	}
}

func TestAntigravityWorkspaceSameIDDifferentInstances(t *testing.T) {
	s, u, p, first, path := nativeAgyStore(t, 1)
	root1 := filepath.Dir(filepath.Dir(filepath.Dir(path)))
	root2 := t.TempDir()
	nativeAgyFixture(t, root2, first.NativeSessionID, p.Path, 1)
	s.localSources[chatmodel.BackendAntigravity] = agent.SessionListerFunc(func(ctx context.Context, options agent.ListSessionsOptions) ([]agent.LocalSession, error) {
		a, e := (agent.AntigravitySessionLister{Root: root1}).ListSessions(ctx, options)
		if e != nil {
			return nil, e
		}
		b, e := (agent.AntigravitySessionLister{Root: root2}).ListSessions(ctx, options)
		return append(a, b...), e
	})
	if err := s.syncLocalSessions(true); err != nil {
		t.Fatal(err)
	}
	chats, err := s.UserSessions(u.ID, p.ID)
	if err != nil || len(chats) != 2 || chats[0].ID == chats[1].ID {
		t.Fatalf("instances=%+v err=%v", chats, err)
	}
	ids := map[string]bool{}
	for _, source := range chats {
		t.Setenv("GEMINI_HOME", filepath.Dir(filepath.Dir(filepath.Dir(source.NativeSessionPath))))
		chat, e := s.bindAntigravityHistory(t.Context(), u.ID, p.ID, source.ID, source.NativeHistory.Version, nil)
		if e != nil {
			t.Fatal(e)
		}
		if ids[chat.ID] {
			t.Fatal("different source instances merged")
		}
		ids[chat.ID] = true
	}
}

func TestAntigravityWorkspaceBoundProductionResume(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("需要 POSIX 进程 fixture")
	}
	// 完整消息明确结束，避免随机 MCP token 的首字符与尾部 thinking 文本形成部分秘密前缀。
	// 前缀脱敏由专门的协议测试覆盖，native handoff 不依赖随机凭据的具体取值。
	const thinkingText = "thinking\n"
	fixture := agentfixture.New(t)
	s, u, p, source, nativePath := nativeAgyStoreWithExecutable(t, 2, fixture.Binary)
	info := AgentInfo{Backend: chatmodel.BackendAntigravity, Enabled: true, Installed: true, Executable: fixture.Binary}
	if err := s.saveAgent(info); err != nil {
		t.Fatal(err)
	}
	chat, err := s.bindAntigravityHistory(t.Context(), u.ID, p.ID, source.ID, source.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	profile := agent.AntigravityProfile(fixture.Binary)
	profile.Args = []string{"--spool-acp-fixture"}
	profile.Env = []string{"HOME=" + fixture.Directory, "SPOOL_TEST_ACP_FEATURES=1", "SPOOL_TEST_ACP_RESUME=1", "SPOOL_TEST_ACP_SESSION=" + source.NativeSessionID, `SPOOL_TEST_ACP_MESSAGE_IDS={"first":"step-23","second":"step-33"}`}
	// 固定 g 前缀，让旧的随机尾部冲突成为可重复验证的边界，而不放宽脱敏。
	profile.Env = append(profile.Env, "SPOOL_TEST_ACP_THINKING="+thinkingText, "SPOOL_TEST_PROVIDER_API_KEY=g-private-handoff-key")
	profile.RemoveEnv = []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "DEEPSEEK_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS"}
	acpRunner, err := agent.NewACPRunner(profile)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, agent.NewRunner(agent.NewCLIRunner(), acpRunner), "", "")
	t.Cleanup(func() { a.Close() })
	cookie, csrf := loginRequest(t, a, "agy-history-owner")
	r := localRequest("POST", "/api/chats/"+chat.ID+"/agent", strings.NewReader(`{}`))
	r.AddCookie(cookie)
	r.Header.Set("X-CSRF-Token", csrf)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal("explicit prepare", w.Code, w.Body.String())
	}
	if agentfixture.Count(t, fixture.Directory, "session/new") != 0 || agentfixture.Count(t, fixture.Directory, "session/load") != 1 || agentfixture.Count(t, fixture.Directory, "session/prompt") != 0 {
		t.Fatal("prepare created or prompted a new session")
	}
	identity, err := s.authenticate(cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), agentIdentityKey{}, identity)
	for i, message := range []string{"first", "second"} {
		result, e := a.runTurn(ctx, chat.ID, message, nil)
		if e != nil || result.Text != "Hello "+message+" tail\n" {
			t.Fatalf("result=%+v err=%v", result, e)
		}
		// 模拟 CLI 的延迟落盘；绑定证据来自生产 observer，不从 SQL 人工补映射。
		db, err := sql.Open("sqlite", nativePath)
		if err != nil {
			t.Fatal(err)
		}
		userStep := int64(20 + i*10)
		_, err = db.Exec(`INSERT INTO steps VALUES(?,?)`, userStep, nativeAgyStep(19, message))
		call := nativeAgyField(1, []byte(fmt.Sprintf("tool:step-%d", userStep+3)))
		call = append(call, nativeAgyField(2, []byte("Run tests"))...)
		call = append(call, nativeAgyField(3, []byte(`{"command":"echo hello"}`))...)
		if err == nil {
			planner := append(nativeAgyField(3, []byte(thinkingText)), nativeAgyField(7, call)...)
			_, err = db.Exec(`INSERT INTO steps VALUES(?,?)`, userStep+1, nativeAgyField(20, planner))
		}
		if err == nil {
			tool := nativeAgyField(5, nativeAgyField(4, call))
			tool = append(tool, nativeAgyField(28, nativeAgyField(4, []byte("output")))...)
			_, err = db.Exec(`INSERT INTO steps VALUES(?,?)`, userStep+2, append(tool, 4<<3, 3))
		}
		if err == nil {
			_, err = db.Exec(`INSERT INTO steps VALUES(?,?)`, userStep+3, append(nativeAgyStep(20, result.Text), 4<<3, 3))
		}
		db.Close()
		if err != nil {
			t.Fatal(err)
		}
		got, ok := s.Get(chat.ID)
		if !ok || len(got.Turns) != 3+i || got.NativeHistory.Status != "complete" || got.Turns[len(got.Turns)-1].UserID != u.ID {
			history, readErr := s.readAntigravityLocal(t.Context(), got)
			live, active := s.runtimeTurn(chat.ID)
			var native chatmodel.Turn
			if len(history.Turns) > 0 {
				native = history.Turns[len(history.Turns)-1]
			}
			parts := func(turn chatmodel.Turn) []string {
				var values []string
				for _, part := range turn.Parts {
					values = append(values, fmt.Sprintf("%s/%s=%q", part.Role, part.Kind, part.Text))
				}
				return values
			}
			s.mu.Lock()
			covers := antigravityNativeCovers(native, live, s.acpMemory[chat.ID], history)
			s.mu.Unlock()
			retry, _ := s.Get(chat.ID)
			t.Fatalf("native handoff: turns=%d source=%+v read=%v active=%t covers=%t next_source=%+v native=%v live=%v", len(got.Turns), got.NativeHistory, readErr, active, covers, retry.NativeHistory, parts(native), parts(live))
		}
		if _, exists := s.runtimeTurn(chat.ID); exists {
			t.Fatal("production messageId failed to release the completed runtime")
		}
	}
	got, ok := s.Get(chat.ID)
	if !ok || len(got.Turns) != 4 || got.NativeSessionID != source.NativeSessionID {
		t.Fatalf("resumed history=%+v", got)
	}
	if agentfixture.Count(t, fixture.Directory, "session/new") != 0 || agentfixture.Count(t, fixture.Directory, "session/resume") != 2 {
		t.Fatal("continuation silently created a new session")
	}
	if err = acpRunner.Close(); err != nil {
		t.Fatal(err)
	}
	info.Executable = "different-provider"
	if err = s.saveAgent(info); err != nil {
		t.Fatal(err)
	}
	if err = s.checkAntigravityBinding(t.Context(), chat.ID); !errors.Is(err, errAntigravitySourceChanged) {
		t.Fatal("changed provider accepted", err)
	}
}

func TestAntigravityWorkspaceConcurrentImportIsIdempotent(t *testing.T) {
	s, u, p, source, _ := nativeAgyStore(t, 2)
	var wg sync.WaitGroup
	results := make(chan chatmodel.Session, 2)
	failures := make(chan error, 2)
	for range 2 {
		wg.Go(func() {
			chat, err := s.bindAntigravityHistory(context.Background(), u.ID, p.ID, source.ID, source.NativeHistory.Version, nil)
			if err != nil {
				failures <- err
			} else {
				results <- chat
			}
		})
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}
	first := ""
	for chat := range results {
		if first != "" && first != chat.ID {
			t.Fatal("duplicate import")
		}
		if len(chat.Turns) != 2 || len(chat.Transcript.Parts) == 0 {
			t.Fatalf("concurrent bind returned unhydrated session: turns=%d parts=%d", len(chat.Turns), len(chat.Transcript.Parts))
		}
		first = chat.ID
	}
}

func TestAntigravityRunTurnRefreshesPathForSameSourceLease(t *testing.T) {
	s, u, p, source, nativePath := nativeAgyStore(t, 1)
	// 创建两个指向同一原生会话的聊天，其中 chatA 初始 NativeSessionPath 为空（由 checkAntigravityBinding 解析写回）。
	chatA, err := s.createSession(u.ID, p.ID, chatmodel.BackendAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	chatB, err := s.createSession(u.ID, p.ID, chatmodel.BackendAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE sessions SET native_session_id=?,native_session_path='' WHERE id=?`, source.NativeSessionID, chatA.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE sessions SET native_session_id=?,native_session_path=? WHERE id=?`, source.NativeSessionID, nativePath, chatB.ID); err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, newTestRunner(t), "", "")
	t.Cleanup(func() { a.Close() })
	// 先让 chatB 持有同源租约。
	latestB, _ := s.getSession(chatB.ID)
	releaseB, err := a.acquireNativeSessionLease(latestB)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseB()
	// chatA 通过 runTurn 运行时应先刷新解析后的 NativeSessionPath，并被同源租约拒绝。
	if _, err = a.runTurn(t.Context(), chatA.ID, "conflict prompt", nil); err == nil {
		t.Fatal("runTurn bypassed same-source lease when initial NativeSessionPath was empty")
	}
}
