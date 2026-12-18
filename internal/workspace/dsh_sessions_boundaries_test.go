package workspace

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestDSHForkLocalCommitFailureIsRecoverable(t *testing.T) {
	s, _, chat, runner, request := dshSessionsHarness(t)
	if _, err := s.db.Exec(`CREATE TRIGGER reject_dsh_fork BEFORE INSERT ON sessions WHEN NEW.native_session_id='fork:opaque/session' BEGIN SELECT RAISE(FAIL,'local commit fixture'); END`); err != nil {
		t.Fatal(err)
	}
	w := request("POST", "/api/chats/"+chat.ID+"/fork", `{"backend":"deepseek-harness"}`)
	var failure struct{ Code, RecoveryID string }
	if err := json.Unmarshal(w.Body.Bytes(), &failure); err != nil || w.Code != 502 {
		t.Fatal(w.Code, w.Body.String(), err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM dsh_fork_recovery WHERE native_session_id='fork:opaque/session'`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if len(runner.forks) != 1 {
		t.Fatal("fork was retried")
	}
	if _, err := s.db.Exec(`DROP TRIGGER reject_dsh_fork`); err != nil {
		t.Fatal(err)
	}
	if err := s.syncLocalSessionsContext(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	var local string
	if err := s.db.QueryRow(`SELECT s.id FROM sessions s JOIN local_sessions l ON l.session_id=s.id WHERE s.native_session_id='fork:opaque/session' AND l.visible=1`).Scan(&local); err != nil {
		t.Fatal(err)
	}
	w = request("POST", "/api/chats/native-bind", `{"project_id":"`+chat.ProjectID+`","source_id":"`+local+`","source_version":"v:1"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestDSHVoiceLegacyRepairRequiresReceiptAndNativeActor(t *testing.T) {
	s, _, chat, runner, _ := dshSessionsHarness(t)
	if _, err := s.db.Exec(`INSERT INTO turn_actors(session_id,turn_id,user_id,native_session_id,native_turn_id,started_at) VALUES(?,?,?,?,?,0)`, chat.ID, "verified-turn", chat.UserID, chat.NativeSessionID, "turn:1"); err != nil {
		t.Fatal(err)
	}
	recorded, unproven := chatmodel.NewID(), chatmodel.NewID()
	for _, id := range []string{recorded, unproven} {
		record := storedVoiceRecord{voice: chatmodel.VoiceMessage{ID: id, MediaType: "audio/wav"}, digest: inputDigest(runner.histories[chat.NativeSessionID].Parts[:1]), occurrence: 1}
		if err := saveVoiceRecord(s.db, chat.ID, chat.UserID, record); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`UPDATE voice_messages SET transcript='old duplicate text' WHERE id=?`, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO voice_submission_receipts(source_chat_id,user_id,client_message_id,target_chat_id,voice_id,turn_id) VALUES(?,?,?,?,?,?)`, chat.ID, chat.UserID, "receipt", chat.ID, recorded, "verified-turn"); err != nil {
		t.Fatal(err)
	}
	loaded, ok := s.Get(chat.ID)
	if !ok || loaded.Transcript.Parts[0].Voice == nil || loaded.Transcript.Parts[0].Voice.ID != recorded || loaded.Transcript.Parts[2].Voice != nil {
		t.Fatalf("legacy voices=%+v", loaded.Transcript.Parts)
	}
	var turn, text string
	if err := s.db.QueryRow(`SELECT turn_id,transcript FROM voice_messages WHERE id=?`, unproven).Scan(&turn, &text); err != nil || turn != "" || text != "" {
		t.Fatal(turn, text, err)
	}
}

func TestDSHArchivedLocalCanRestoreButCannotWrite(t *testing.T) {
	s, _, chat, runner, request := dshSessionsHarness(t)
	id := "external:archived"
	runner.histories[id] = dshSessionHistory(id, runner.histories[chat.NativeSessionID].WorkingDirectory)
	runner.archived[id] = true
	if err := s.syncLocalSessionsContext(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	w := request("GET", "/api/projects/"+chat.ProjectID+"/archived-chats", "")
	var rows []chatMetadata
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || w.Code != 200 || len(rows) != 1 || !rows[0].LocalSession {
		t.Fatal(w.Code, w.Body.String(), err)
	}
	local := rows[0].ID
	if s.CanAccessChat(chat.UserID, local) {
		t.Fatal("archived Local got normal access")
	}
	w = request("POST", "/api/chats/"+local+"/unarchive", `{}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("POST", "/api/chats/"+local+"/messages", `{"message":"not imported"}`)
	if w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestDSHArchiveSetFailureIsNotEmptySuccess(t *testing.T) {
	_, _, chat, runner, request := dshSessionsHarness(t)
	runner.archiveIDsErr = errDSHSourceChanged
	w := request("GET", "/api/projects/"+chat.ProjectID+"/archived-chats", "")
	if w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestDSHArchiveSuccessSurvivesUnrelatedDirectoryFailure(t *testing.T) {
	for _, restore := range []bool{false, true} {
		t.Run(map[bool]string{false: "archive", true: "unarchive"}[restore], func(t *testing.T) {
			s, _, chat, runner, request := dshSessionsHarness(t)
			runner.archived[chat.NativeSessionID] = restore
			// 首次扫描前直接归档；包括响应导航在内，不得调用全局目录。
			var listings atomic.Int32
			s.localSources[chatmodel.BackendDSH] = agent.SessionListerFunc(func(context.Context, agent.ListSessionsOptions) ([]agent.LocalSession, error) {
				listings.Add(1)
				return nil, errDSHSourceChanged
			})
			action := "archive"
			if restore {
				action = "unarchive"
			}
			w := request("POST", "/api/chats/"+chat.ID+"/"+action, `{}`)
			if w.Code != 200 || s.nativeSessionArchived(chat.Backend, chat.NativeSessionID) == restore {
				t.Fatal("已确认的原生归档被无关目录故障覆盖", w.Code, w.Body.String())
			}
			if listings.Load() != 0 {
				t.Fatal("单会话归档或响应导航触发了全局发现", listings.Load())
			}
			var navigation Navigation
			if err := json.Unmarshal(w.Body.Bytes(), &navigation); err != nil || len(navigation.Chats) != map[bool]int{false: 0, true: 1}[restore] {
				t.Fatal("归档响应的导航未更新", w.Body.String(), err)
			}
			// 下一次失败扫描保留已确认的目标观察，不能复活旧归档状态。
			if err := s.syncLocalSessionsContext(t.Context(), true); err != nil {
				t.Fatal(err)
			}
			if s.nativeSessionArchived(chat.Backend, chat.NativeSessionID) == restore {
				t.Fatal("失败扫描恢复了陈旧归档状态")
			}
			s.localSources[chatmodel.BackendDSH] = agent.SessionListerFunc(runner.DSHListSessions)
			if err := s.syncLocalSessionsContext(t.Context(), true); err != nil {
				t.Fatal(err)
			}
			w = request("GET", "/api/projects/"+chat.ProjectID+"/archived-chats", "")
			var archives []chatMetadata
			if err := json.Unmarshal(w.Body.Bytes(), &archives); err != nil || w.Code != 200 || len(archives) != map[bool]int{false: 1, true: 0}[restore] {
				t.Fatal("目录恢复后归档列表不匹配", w.Code, w.Body.String(), err)
			}
		})
	}
}

func TestDSHArchivedListUsesOnlyArchiveSetAndBoundMetadata(t *testing.T) {
	s, _, chat, runner, request := dshSessionsHarness(t)
	// 先确认当前格式；归档列表本身只读取归档集合，不推断未知格式。
	if err := s.syncLocalSessionsContext(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	runner.listCalls = 0
	runner.archived[chat.NativeSessionID] = true
	runner.archived["unbound:other-project"] = true
	other := testUser(t, s, "archive-other-owner")
	project := testProject(t, s, other)
	foreign, err := s.CreateChat(other.ID, project.ID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetNativeSession(foreign.ID, "foreign:private"); err != nil {
		t.Fatal(err)
	}
	runner.archived["foreign:private"] = true
	var listings atomic.Int32
	s.localSources[chatmodel.BackendDSH] = agent.SessionListerFunc(func(context.Context, agent.ListSessionsOptions) ([]agent.LocalSession, error) {
		listings.Add(1)
		return nil, errDSHSourceChanged
	})
	runner.historyHook = func(context.Context, string) error {
		t.Error("归档元信息列表读取了原生正文")
		return errDSHSourceChanged
	}
	w := request("GET", "/api/projects/"+chat.ProjectID+"/archived-chats", "")
	var rows []chatMetadata
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || w.Code != 200 || len(rows) != 1 || rows[0].ID != chat.ID {
		t.Fatal(w.Code, w.Body.String(), err)
	}
	if listings.Load() != 0 || runner.listCalls != 0 || runner.archiveIDsCalls != 1 || strings.Contains(w.Body.String(), chat.NativeSessionID) || strings.Contains(w.Body.String(), "foreign:private") {
		t.Fatal("归档列表触发了全局发现或泄漏原生身份", listings.Load(), runner.listCalls, runner.archiveIDsCalls, w.Body.String())
	}
	w = request("GET", "/api/projects/"+project.ID+"/archived-chats", "")
	if w.Code != 404 || runner.archiveIDsCalls != 1 {
		t.Fatal("跨项目权限校验晚于原生读取", w.Code, runner.archiveIDsCalls)
	}
}

func TestDSHArchiveObservationInvalidatesOnHomeChange(t *testing.T) {
	s, _, chat, runner, request := dshSessionsHarness(t)
	if w := request("POST", "/api/chats/"+chat.ID+"/archive", `{}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	t.Setenv("DSH_HOME", t.TempDir())
	runner.archived = map[string]bool{}
	w := request("GET", "/api/projects/"+chat.ProjectID+"/archived-chats", "")
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" || s.nativeSessionArchived(chat.Backend, chat.NativeSessionID) || len(s.localIndex.Snapshot()) != 0 || runner.listCalls != 0 {
		t.Fatal("home 变化保留了旧归档观察或触发了全局发现", w.Code, w.Body.String(), runner.listCalls)
	}
	if err := s.observeDSHArchive(t.Context(), chat, "", true); err == nil {
		t.Fatal("旧 source 的观察进入了新 home")
	}
}

func TestDSHArchivedListRejectsHomeChangeDuringRead(t *testing.T) {
	s, _, chat, runner, request := dshSessionsHarness(t)
	runner.archived[chat.NativeSessionID] = true
	otherHome := t.TempDir()
	runner.archiveIDsHook = func(context.Context) error {
		t.Setenv("DSH_HOME", otherHome)
		return nil
	}
	w := request("GET", "/api/projects/"+chat.ProjectID+"/archived-chats", "")
	if w.Code != 503 || strings.Contains(w.Body.String(), chat.ID) || len(s.localIndex.Snapshot()) != 0 {
		t.Fatal("旧 home 的归档集合跨来源返回", w.Code, w.Body.String())
	}
}

func TestDSHBoundDiscoveryAvoidsGlobalDirectoryWithoutLocalSharing(t *testing.T) {
	s, _, chat, runner, request := dshSessionsHarness(t)
	project, err := s.Project(chat.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	project.Members = []string{chat.UserID}
	project.SharedLocalChats = false
	if _, err = s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	var listings atomic.Int32
	s.localSources[chatmodel.BackendDSH] = agent.SessionListerFunc(func(ctx context.Context, options agent.ListSessionsOptions) ([]agent.LocalSession, error) {
		listings.Add(1)
		return runner.DSHListSessions(ctx, options)
	})
	runner.archived["unknown:outside-project"] = true
	for _, archived := range []bool{true, false} {
		runner.archived[chat.NativeSessionID] = archived
		if err := s.syncLocalSessionsContext(t.Context(), true); err != nil {
			t.Fatal(err)
		}
		if s.nativeSessionArchived(chat.Backend, chat.NativeSessionID) != archived || len(s.localIndex.Snapshot()) != 1 {
			t.Fatal("已绑定归档集合未同步或混入未知条目", archived, s.localIndex.Snapshot())
		}
		w := request("GET", "/api/navigation", "")
		var nav Navigation
		want := 1
		if archived {
			want = 0
		}
		if err := json.Unmarshal(w.Body.Bytes(), &nav); err != nil || w.Code != 200 || len(nav.Chats) != want {
			t.Fatal(w.Code, w.Body.String(), err)
		}
	}
	if listings.Load() != 0 || runner.archiveIDsCalls != 2 {
		t.Fatal("未分享 Local 时读取了全局目录", listings.Load(), runner.archiveIDsCalls)
	}
	// 开启 Local 分享后恢复集中目录发现，临时 source 替换不能污染配置。
	project.SharedLocalChats = true
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	if err := s.syncLocalSessionsContext(t.Context(), true); err != nil || listings.Load() != 1 {
		t.Fatal("开启 Local 分享后未恢复全局发现", listings.Load(), err)
	}
}

func TestDSHBoundDiscoveryPreservesObservationWhenArchiveSetFails(t *testing.T) {
	s, _, chat, runner, request := dshSessionsHarness(t)
	project, err := s.Project(chat.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	project.Members = []string{chat.UserID}
	project.SharedLocalChats = false
	if _, err = s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	if w := request("POST", "/api/chats/"+chat.ID+"/archive", `{}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	runner.archiveIDsErr = errDSHSourceChanged
	if err := s.syncLocalSessionsContext(t.Context(), true); err != nil || !s.nativeSessionArchived(chat.Backend, chat.NativeSessionID) {
		t.Fatal("归档集合读取失败覆盖了最近目标观察", err)
	}
	if runner.listCalls != 0 || runner.archiveIDsCalls != 1 {
		t.Fatal("归档集合失败回退到了全局目录", runner.listCalls, runner.archiveIDsCalls)
	}
}

func TestDSHDirectoryMigrationMetadataIsNotImportable(t *testing.T) {
	s, _, chat, runner, request := dshSessionsHarness(t)
	s.localSources[chatmodel.BackendDSH] = agent.SessionListerFunc(func(ctx context.Context, opts agent.ListSessionsOptions) ([]agent.LocalSession, error) {
		rows, err := runner.DSHListSessions(ctx, opts)
		return append(rows, agent.LocalSession{ID: "old-native", Directory: runner.histories[chat.NativeSessionID].WorkingDirectory, Backend: chatmodel.BackendDSH, Archived: true, RequiresMigration: true}), err
	})
	if err := s.syncLocalSessionsContext(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM sessions WHERE native_session_id='old-native'`).Scan(&count); err != nil || count != 0 {
		t.Fatal("旧格式创建了可操作 Local 会话", count, err)
	}
	w := request("GET", "/api/projects/"+chat.ProjectID+"/archived-chats", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "old-native") {
		t.Fatal("旧格式污染了可恢复归档目录", w.Code, w.Body.String())
	}
}

func TestDSHNavigationPreservesUnknownArchiveState(t *testing.T) {
	s, _, chat, runner, request := dshSessionsHarness(t)
	for _, known := range []bool{true, false} {
		if !known {
			runner.mu.Lock()
			delete(runner.histories, chat.NativeSessionID)
			runner.mu.Unlock()
		}
		if err := s.syncLocalSessionsContext(context.Background(), true); err != nil {
			t.Fatal(err)
		}
		w := request("GET", "/api/navigation", "")
		var navigation Navigation
		if err := json.Unmarshal(w.Body.Bytes(), &navigation); err != nil || w.Code != 200 || len(navigation.Chats) != 1 {
			t.Fatal(w.Code, w.Body.String(), err)
		}
		got := navigation.Chats[0]
		if got.ID != chat.ID || got.NativeSessionID != "" || known && (got.Archived == nil || *got.Archived) || !known && got.Archived != nil {
			t.Fatalf("known=%v chat=%+v", known, got)
		}
	}
}

func TestDSHArchiveOptionalBodyRemainsStrict(t *testing.T) {
	cases := []struct {
		name, body, contentType string
		length                  int64
		status                  int
	}{
		{"known-empty", "", "", 0, 200},
		{"unknown-empty", "", "", -1, 200},
		{"unknown-object", `{}`, "application/json", -1, 200},
		{"unknown-field", `{"stopActivity":true}`, "application/json", -1, 400},
		{"unknown-malformed", `{`, "application/json", -1, 400},
		{"unknown-multiple", `{} {}`, "application/json", -1, 400},
		{"unknown-whitespace", " ", "application/json", -1, 400},
		{"unknown-content-type", `{}`, "text/plain", -1, 415},
	}
	for _, restore := range []bool{false, true} {
		action := "archive"
		if restore {
			action = "unarchive"
		}
		t.Run(action, func(t *testing.T) {
			s, app, chat, runner, _ := dshSessionsHarness(t)
			cookie, csrf := loginRequest(t, app, "dsh-owner")
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					runner.mu.Lock()
					runner.archived[chat.NativeSessionID] = restore
					runner.mu.Unlock()
					if err := s.syncLocalSessionsContext(context.Background(), true); err != nil {
						t.Fatal(err)
					}
					r := localRequest("POST", "/api/chats/"+chat.ID+"/"+action, strings.NewReader(tc.body))
					r.ContentLength = tc.length
					r.AddCookie(cookie)
					r.Header.Set("X-CSRF-Token", csrf)
					r.Header.Set("Content-Type", tc.contentType)
					r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
					w := httptest.NewRecorder()
					app.ServeHTTP(w, r)
					if w.Code != tc.status {
						t.Fatal(w.Code, w.Body.String())
					}
					runner.mu.Lock()
					archived := runner.archived[chat.NativeSessionID]
					runner.mu.Unlock()
					if archived != (restore == (tc.status != 200)) {
						t.Fatal("unexpected native archive mutation", archived)
					}
				})
			}
		})
	}
}

func dshExternalSource(t *testing.T, s *Store, chat chatmodel.Session, runner *workspaceDSHSessionsRunner) string {
	t.Helper()
	const nativeID = "external:opaque/session"
	runner.mu.Lock()
	runner.histories[nativeID] = dshSessionHistory(nativeID, runner.histories[chat.NativeSessionID].WorkingDirectory)
	runner.mu.Unlock()
	if err := s.syncLocalSessionsContext(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := s.db.QueryRow(`SELECT s.id FROM sessions s JOIN local_sessions l ON l.session_id=s.id WHERE s.native_session_id=? AND l.visible=1`, nativeID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func dshNativeWait(t *testing.T, runner *workspaceDSHSessionsRunner, phase string) (<-chan struct{}, func()) {
	t.Helper()
	entered, resumed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(resumed) }) }
	t.Cleanup(release)
	wait := func(ctx context.Context) error {
		close(entered)
		select {
		case <-resumed:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if phase == "validation" {
		runner.validateHook = func(ctx context.Context, _ agent.AgentRequest) error { return wait(ctx) }
	} else {
		var reads atomic.Int32
		want := int32(1)
		if phase == "history-recheck" {
			want = 2
		} else if phase == "history-hydration" {
			want = 3
		}
		runner.historyHook = func(ctx context.Context, id string) error {
			if id == "external:opaque/session" && reads.Add(1) == want {
				return wait(ctx)
			}
			return nil
		}
	}
	return entered, release
}

func TestDSHBindNativeRPCDoesNotBlockUnrelatedWrite(t *testing.T) {
	for _, phase := range []string{"history", "validation", "history-recheck", "history-hydration", "existing-history"} {
		t.Run(phase, func(t *testing.T) {
			s, _, chat, runner, request := dshSessionsHarness(t)
			local := dshExternalSource(t, s, chat, runner)
			body := `{"project_id":"` + chat.ProjectID + `","source_id":"` + local + `","source_version":"v:1"}`
			if phase == "existing-history" {
				w := request("POST", "/api/chats/native-bind", body)
				if w.Code != 200 {
					t.Fatal(w.Code, w.Body.String())
				}
				if err := s.syncLocalSessionsContext(context.Background(), true); err != nil || s.CanAccessChat(chat.UserID, local) {
					t.Fatal("bound Local visibility", err)
				}
			}
			entered, release := dshNativeWait(t, runner, phase)
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- request("POST", "/api/chats/native-bind", body) }()
			select {
			case <-entered:
			case w := <-done:
				t.Fatal("native RPC did not wait", w.Code, w.Body.String())
			case <-time.After(2 * time.Second):
				t.Fatal("native RPC was not reached")
			}
			if w := request("POST", "/api/chats/native-bind", body); w.Code != 409 {
				t.Fatal("concurrent bind bypassed the native lease/turn", w.Code, w.Body.String())
			}
			written := make(chan error, 1)
			go func() { written <- s.SetNativeSession(chat.ID, chat.NativeSessionID) }()
			select {
			case err := <-written:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				release()
				<-written
				<-done
				t.Fatal("native RPC blocked an unrelated Store write")
			}
			// Local directory synchronization has its own lock and must also remain usable.
			if err := s.syncLocalSessionsContext(context.Background(), true); err != nil {
				t.Fatal(err)
			}
			release()
			w := <-done
			if w.Code != 200 || strings.Contains(w.Body.String(), "external:opaque/session") {
				t.Fatal(w.Code, w.Body.String())
			}
		})
	}
}

func TestDSHBindRejectsChangesWhileNativeValidationWaits(t *testing.T) {
	for _, change := range []string{"native-identity", "local-identity", "directory", "home", "source-sharing", "create-permission", "authentication", "version"} {
		t.Run(change, func(t *testing.T) {
			s, _, chat, runner, request := dshSessionsHarness(t)
			local := dshExternalSource(t, s, chat, runner)
			body := `{"project_id":"` + chat.ProjectID + `","source_id":"` + local + `","source_version":"v:1"}`
			entered, release := dshNativeWait(t, runner, "validation")
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- request("POST", "/api/chats/native-bind", body) }()
			select {
			case <-entered:
			case w := <-done:
				t.Fatal("native validation did not wait", w.Code, w.Body.String())
			case <-time.After(2 * time.Second):
				t.Fatal("native validation was not reached")
			}
			want := 409
			var err error
			switch change {
			case "native-identity":
				written := make(chan error, 1)
				go func() { written <- s.SetNativeSession(local, "retarget:opaque/session") }()
				select {
				case err = <-written:
				case <-time.After(2 * time.Second):
					release()
					<-written
					<-done
					t.Fatal("native validation blocked source identity changes")
				}
			case "local-identity":
				if _, err = s.db.Exec(`DELETE FROM local_session_files WHERE session_id=?`, local); err == nil {
					_, err = s.db.Exec(`DELETE FROM local_sessions WHERE session_id=?`, local)
				}
			case "directory":
				_, err = s.db.Exec(`UPDATE local_sessions SET directory=? WHERE session_id=?`, t.TempDir(), local)
			case "home":
				t.Setenv("DSH_HOME", t.TempDir())
			case "source-sharing", "create-permission":
				want = 403
				var p Project
				p, err = s.Project(chat.ProjectID)
				if err == nil {
					p.Members = []string{chat.UserID}
					p.MemberOwnAccess = map[string]string{chat.UserID: "create"}
					if change == "source-sharing" {
						p.SharedLocalChats = false
					} else {
						p.MemberOwnAccess[chat.UserID] = "read-only"
					}
					_, err = s.SaveProject(p)
				}
			case "authentication":
				want = 403
				_, err = s.db.Exec(`DELETE FROM auth_sessions WHERE user_id=?`, chat.UserID)
			case "version":
				runner.mu.Lock()
				history := runner.histories["external:opaque/session"]
				history.Version = "v:2"
				runner.histories[history.SessionID] = history
				runner.mu.Unlock()
			}
			if err != nil {
				t.Fatal(err)
			}
			release()
			w := <-done
			if w.Code != want {
				t.Fatal(w.Code, w.Body.String())
			}
			var bindings int
			if err := s.db.QueryRow(`SELECT count(*) FROM dsh_history_bindings WHERE source_id=?`, local).Scan(&bindings); err != nil || bindings != 0 {
				t.Fatal("rejected source was bound", bindings, err)
			}
		})
	}
}

func TestDSHBindResponseRechecksAccessAfterHydration(t *testing.T) {
	for _, phase := range []string{"history-hydration", "existing-history"} {
		for _, change := range []string{"authentication", "membership"} {
			t.Run(phase+"/"+change, func(t *testing.T) {
				s, _, chat, runner, request := dshSessionsHarness(t)
				local := dshExternalSource(t, s, chat, runner)
				body := `{"project_id":"` + chat.ProjectID + `","source_id":"` + local + `","source_version":"v:1"}`
				if phase == "existing-history" {
					w := request("POST", "/api/chats/native-bind", body)
					if w.Code != 200 {
						t.Fatal(w.Code, w.Body.String())
					}
					if err := s.syncLocalSessionsContext(context.Background(), true); err != nil {
						t.Fatal(err)
					}
				}
				entered, release := dshNativeWait(t, runner, phase)
				done := make(chan *httptest.ResponseRecorder, 1)
				go func() { done <- request("POST", "/api/chats/native-bind", body) }()
				select {
				case <-entered:
				case w := <-done:
					t.Fatal("hydration did not wait", w.Code, w.Body.String())
				case <-time.After(2 * time.Second):
					t.Fatal("hydration was not reached")
				}
				if change == "authentication" {
					if _, err := s.db.Exec(`DELETE FROM auth_sessions WHERE user_id=?`, chat.UserID); err != nil {
						t.Fatal(err)
					}
				} else {
					p, err := s.Project(chat.ProjectID)
					if err != nil {
						t.Fatal(err)
					}
					p.Members = nil
					if _, err = s.SaveProject(p); err != nil {
						t.Fatal(err)
					}
				}
				release()
				w := <-done
				if w.Code != 403 || strings.Contains(w.Body.String(), "first reply") || strings.Contains(w.Body.String(), "external:opaque/session") {
					t.Fatal("hydration leaked after access changed", w.Code, w.Body.String())
				}
				var bindings int
				if err := s.db.QueryRow(`SELECT count(*) FROM dsh_history_bindings WHERE source_id=?`, local).Scan(&bindings); err != nil || bindings != 1 {
					t.Fatal("committed binding was lost", bindings, err)
				}
			})
		}
	}
}
