package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	chatmodel "spool/internal/model"
)

func claudeStreamTranscript(answer string) []byte {
	return []byte(`{"type":"user","uuid":"input","promptId":"prompt","timestamp":"2026-12-01T00:00:00Z","message":{"role":"user","content":"native prompt"}}` + "\n" +
		fmt.Sprintf(`{"type":"assistant","uuid":"answer","parentUuid":"input","promptId":"prompt","timestamp":"2026-12-01T00:00:01Z","message":{"id":"answer","role":"assistant","content":[{"type":"text","text":%q}],"stop_reason":"end_turn"}}`, answer) + "\n")
}

func TestChatStreamUnchangedNativeDoesNotPollOrReparse(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	user := testUser(t, store, "viewer")
	project := testProject(t, store, user)
	chat, err := store.CreateChat(user.ID, project.ID, chatmodel.BackendClaude)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "native.jsonl")
	if err := os.WriteFile(path, claudeStreamTranscript("initial"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.SetNativeSessionPath(chat.ID, "native-stream", path); err != nil {
		t.Fatal(err)
	}
	indexes, reads := countNativeHistoryReads(store)
	app := NewApp(store, &fakeRunner{}, "", "")
	t.Cleanup(func() { app.Close() })
	app.streamHeartbeat = 30 * time.Second
	cookie, _ := loginRequest(t, app, "viewer")
	counted := countStreamSessionQueries(t, store)
	ctx, cancel := context.WithCancel(context.Background())
	request := localRequest("GET", "/api/chats/"+chat.ID+"/events", nil).WithContext(ctx)
	request.AddCookie(cookie)
	stream := newStreamRecorder()
	done := make(chan struct{})
	go func() { defer close(done); app.ServeHTTP(stream, request) }()
	defer func() { cancel(); <-done }()
	if event, value := readChatStreamFrame(t, stream); event != "snapshot" || len(value.Turns) != 1 {
		t.Fatal("missing initial native snapshot")
	}
	// 初始快照前已采集来源版本，首秒及后续探测周期都不应重复查询或解析。
	beforeIndexes, beforeReads := indexes.Load(), reads.Load()
	// 等待进入第一次 select 后再采样查询计数。
	time.Sleep(50 * time.Millisecond)
	before := counted.queries.Load()
	select {
	case chunk := <-stream.writes:
		t.Fatalf("unchanged native history was resent: %s", chunk)
	case <-time.After(2 * nativeStreamProbeInterval):
	}
	queries := counted.queries.Load() - before
	if queries > 0 {
		t.Fatalf("unchanged native stream polled session metadata: %d queries", queries)
	}
	if indexes.Load() != beforeIndexes || reads.Load() != beforeReads {
		t.Fatalf("unchanged native stream reparsed history: indexes=%d reads=%d", indexes.Load()-beforeIndexes, reads.Load()-beforeReads)
	}
}

func TestChatStreamIdleNativeChangesWithoutMetadataRevision(t *testing.T) {
	for _, tc := range []struct {
		name    string
		backend chatmodel.Backend
	}{
		{"append", chatmodel.BackendClaude},
		{"same-mtime", chatmodel.BackendClaude},
		{"replace-same-size-and-mtime", chatmodel.BackendClaude},
		{"truncate", chatmodel.BackendClaude},
		{"remove-and-restore", chatmodel.BackendClaude},
		{"during-initial-snapshot", chatmodel.BackendClaude},
		{"codex-append", chatmodel.BackendCodex},
		{"codex-compress-and-materialize", chatmodel.BackendCodex},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := testStore(t)
			user := testUser(t, store, "viewer")
			project := testProject(t, store, user)
			chat, err := store.CreateChat(user.ID, project.ID, tc.backend)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "native.jsonl")
			if tc.backend == chatmodel.BackendCodex {
				appendNativeTurns(t, path, 0, 1, 0)
			} else if err := os.WriteFile(path, claudeStreamTranscript("initial"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := store.SetNativeSessionPath(chat.ID, "native-stream", path); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			app := NewApp(store, &fakeRunner{}, "", "")
			t.Cleanup(func() { app.Close() })
			// 心跳不能代替来源探测；追加不会发布任何 Store change。
			app.streamHeartbeat = 30 * time.Second
			cookie, _ := loginRequest(t, app, "viewer")
			ctx, cancel := context.WithCancel(context.Background())
			request := localRequest("GET", "/api/chats/"+chat.ID+"/events", nil).WithContext(ctx)
			request.AddCookie(cookie)
			stream := newStreamRecorder()
			appendClaude := func() error {
				f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
				if err != nil {
					return err
				}
				_, err = f.WriteString(`{"type":"assistant","uuid":"late","parentUuid":"answer","promptId":"prompt","timestamp":"2026-12-01T00:00:02Z","message":{"id":"late","role":"assistant","content":[{"type":"text","text":"late reply"}],"stop_reason":"end_turn"}}` + "\n")
				closeErr := f.Close()
				if err != nil {
					return err
				}
				return closeErr
			}
			hookDone := make(chan error, 1)
			writer := &snapshotHookWriter{streamRecorder: stream, hook: func() {
				if tc.name == "during-initial-snapshot" {
					hookDone <- appendClaude()
				} else {
					hookDone <- nil
				}
			}}
			done := make(chan struct{})
			go func() { defer close(done); app.ServeHTTP(writer, request) }()
			defer func() { cancel(); <-done }()
			if event, value := readChatStreamFrame(t, stream); event != "snapshot" || len(value.Turns) != 1 || len(value.Transcript.Parts) != 2 || value.LocalSession {
				t.Fatalf("incorrect initial native snapshot: %s %+v", event, value)
			}
			if err := <-hookDone; err != nil {
				t.Fatal(err)
			}
			before, _ := store.getSession(chat.ID)
			want := "late reply"
			switch tc.name {
			case "codex-append", "codex-compress-and-materialize":
				appendNativeTurns(t, path, 1, 1, 0)
				want = "answer-001"
				if tc.name == "codex-compress-and-materialize" {
					body, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
					if err != nil {
						t.Fatal(err)
					}
					compressed := encoder.EncodeAll(body, nil)
					encoder.Close()
					if err := os.WriteFile(path+".zst", compressed, 0600); err != nil {
						t.Fatal(err)
					}
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				}
			case "replace-same-size-and-mtime":
				replacement := path + ".replacement"
				if err := os.WriteFile(replacement, claudeStreamTranscript("changed"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(replacement, info.ModTime(), info.ModTime()); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(replacement, path); err != nil {
					t.Fatal(err)
				}
				want = "changed"
			case "truncate":
				if err := os.WriteFile(path, nil, 0600); err != nil {
					t.Fatal(err)
				}
				want = ""
			case "remove-and-restore":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				want = ""
			case "during-initial-snapshot":
			default:
				if err := appendClaude(); err != nil {
					t.Fatal(err)
				}
				if tc.name == "same-mtime" {
					if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
						t.Fatal(err)
					}
				}
			}
			readUpdate := func(want string) chatmodel.Session {
				t.Helper()
				for range 4 {
					event, value := readChatStreamFrame(t, stream)
					if event == "metadata" {
						continue
					}
					if want == "" {
						if event != "snapshot" || len(value.Turns) != 0 || len(value.Transcript.Parts) != 0 {
							t.Fatalf("withdrawn native history was retained: %s %+v", event, value)
						}
					} else if event != "turn" || len(value.Transcript.Parts) == 0 || value.Transcript.Parts[len(value.Transcript.Parts)-1].Text != want {
						t.Fatalf("native change was not delivered: %s %+v", event, value)
					}
					return value
				}
				t.Fatal("missing native update")
				return chatmodel.Session{}
			}
			updated := readUpdate(want)
			if tc.name == "remove-and-restore" {
				if updated.History == nil || updated.History.Error == "" {
					t.Fatal("missing unavailable-history state")
				}
				if err := os.WriteFile(path, claudeStreamTranscript("restored"), 0600); err != nil {
					t.Fatal(err)
				}
				readUpdate("restored")
			}
			if tc.name == "codex-compress-and-materialize" {
				appendNativeTurns(t, path, 0, 3, 0)
				readUpdate("answer-002")
			}
			after, _ := store.getSession(chat.ID)
			if before.UpdatedAt != after.UpdatedAt || before.NativeSessionPath != after.NativeSessionPath {
				t.Fatal("native refresh rewrote session metadata")
			}
			// 来源未变不重复推送；撤权仍能在等待来源探测时关闭 SSE。
			select {
			case chunk := <-stream.writes:
				t.Fatalf("unchanged native history was resent: %s", chunk)
			case <-time.After(2 * nativeStreamProbeInterval):
			}
			project.Archived = true
			if _, err := store.SaveProject(project); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("native stream ignored revoked access")
			}
		})
	}
}

func TestChatStreamMissingNativeDoesNotReparseOnNavigationOrHeartbeat(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	user := testUser(t, store, "viewer")
	project := testProject(t, store, user)
	chat, err := store.CreateChat(user.ID, project.ID, chatmodel.BackendClaude)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "native.jsonl")
	if err := os.WriteFile(path, claudeStreamTranscript("initial"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.SetNativeSessionPath(chat.ID, "native-stream", path); err != nil {
		t.Fatal(err)
	}
	indexes, reads := countNativeHistoryReads(store)
	app := NewApp(store, &fakeRunner{}, "", "")
	t.Cleanup(func() { app.Close() })
	app.streamHeartbeat = 150 * time.Millisecond
	cookie, _ := loginRequest(t, app, "viewer")
	ctx, cancel := context.WithCancel(context.Background())
	request := localRequest("GET", "/api/chats/"+chat.ID+"/events", nil).WithContext(ctx)
	request.AddCookie(cookie)
	stream := newStreamRecorder()
	done := make(chan struct{})
	go func() { defer close(done); app.ServeHTTP(stream, request) }()
	defer func() { cancel(); <-done }()
	if event, value := readChatStreamFrame(t, stream); event != "snapshot" || len(value.Turns) != 1 {
		t.Fatal("missing initial native snapshot")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		event, value := readChatStreamFrame(t, stream)
		if event == "snapshot" && len(value.Turns) == 0 {
			break
		}
	}
	beforeIndexes, beforeReads := indexes.Load(), reads.Load()
	// 触发导航变更和多次心跳，缺失路径不应被反复当成 pathChanged 触发全量重读。
	for range 3 {
		store.changes.publish(changeNavigation)
		time.Sleep(100 * time.Millisecond)
	}
	if indexes.Load() != beforeIndexes || reads.Load() != beforeReads {
		t.Fatalf("missing native file triggered repeated reparsing on navigation/heartbeat: indexes=%d reads=%d", indexes.Load()-beforeIndexes, reads.Load()-beforeReads)
	}
}

func TestChatStreamIdleNativeEarlierTurnMetadataUpdateDeliversFrame(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	user := testUser(t, store, "viewer")
	project := testProject(t, store, user)
	chat, err := store.CreateChat(user.ID, project.ID, chatmodel.BackendClaude)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "native.jsonl")
	initial := `{"type":"user","uuid":"u1","promptId":"p1","timestamp":"2026-12-01T00:00:00Z","message":{"role":"user","content":"first"}}` + "\n" +
		`{"type":"assistant","uuid":"a1","parentUuid":"u1","promptId":"p1","timestamp":"2026-12-01T00:00:01Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"first reply"}],"stop_reason":"end_turn"}}` + "\n" +
		`{"type":"user","uuid":"u2","parentUuid":"a1","promptId":"p2","timestamp":"2026-12-01T00:00:02Z","message":{"role":"user","content":"second"}}` + "\n" +
		`{"type":"assistant","uuid":"a2","parentUuid":"u2","promptId":"p2","timestamp":"2026-12-01T00:00:03Z","message":{"id":"m2","role":"assistant","content":[{"type":"text","text":"second reply"}],"stop_reason":"end_turn"}}` + "\n"
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.SetNativeSessionPath(chat.ID, "native-stream", path); err != nil {
		t.Fatal(err)
	}
	app := NewApp(store, &fakeRunner{}, "", "")
	t.Cleanup(func() { app.Close() })
	app.streamHeartbeat = 30 * time.Second
	cookie, _ := loginRequest(t, app, "viewer")
	ctx, cancel := context.WithCancel(context.Background())
	request := localRequest("GET", "/api/chats/"+chat.ID+"/events", nil).WithContext(ctx)
	request.AddCookie(cookie)
	stream := newStreamRecorder()
	done := make(chan struct{})
	go func() { defer close(done); app.ServeHTTP(stream, request) }()
	defer func() { cancel(); <-done }()
	event, value := readChatStreamFrame(t, stream)
	if event != "snapshot" || len(value.Turns) != 2 {
		t.Fatalf("missing initial two-turn snapshot: %s %+v", event, value)
	}
	initialFinished := value.Turns[0].FinishedAt
	// 追加只更新较早回合 Turn 0 元数据（不改变可见 Transcript.Parts、Turn 1 与 UpdatedAt）的记录。
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"type":"system","subtype":"turn_duration","uuid":"d1","parentUuid":"a1","promptId":"p1","durationMs":45000,"timestamp":"2026-12-01T00:00:45Z"}` + "\n")
	if closeErr := f.Close(); err != nil || closeErr != nil {
		t.Fatalf("append failed: %v %v", err, closeErr)
	}
	for range 4 {
		event, updated := readChatStreamFrame(t, stream)
		if event == "metadata" {
			continue
		}
		if event != "turn" || len(updated.Turns) != 2 || updated.Turns[0].FinishedAt <= initialFinished {
			t.Fatalf("earlier turn metadata update was not delivered: %s %+v", event, updated.Turns)
		}
		return
	}
	t.Fatal("missing turn frame for earlier turn metadata update")
}
