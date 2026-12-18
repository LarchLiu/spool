package workspace

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"spool/internal/agent"
)

func TestDSHArchiveRegressionListMergesCompleteSetDuringDirectoryFailure(t *testing.T) {
	s, _, chat, runner, request := dshSessionsHarness(t)
	other, err := s.CreateChat(chat.UserID, chat.ProjectID, chat.Backend)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetNativeSession(other.ID, "other:bound"); err != nil {
		t.Fatal(err)
	}
	other, _ = s.getSession(other.ID)
	runner.histories[other.NativeSessionID] = dshSessionHistory(other.NativeSessionID, runner.histories[chat.NativeSessionID].WorkingDirectory)
	runner.archived[other.NativeSessionID] = true
	if err = s.syncLocalSessionsContext(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	s.localSources[chat.Backend] = agent.SessionListerFunc(func(context.Context, agent.ListSessionsOptions) ([]agent.LocalSession, error) {
		return nil, errDSHSourceChanged
	})
	runner.archived[chat.NativeSessionID], runner.archived[other.NativeSessionID] = true, false
	for i := 0; i < 2; i++ {
		w := request("GET", "/api/projects/"+chat.ProjectID+"/archived-chats", "")
		var rows []chatMetadata
		if err = json.Unmarshal(w.Body.Bytes(), &rows); err != nil || w.Code != 200 || len(rows) != 1 || rows[0].ID != chat.ID {
			t.Fatal("归档列表未反映完整集合", w.Code, w.Body.String(), err)
		}
		if s.CanAccessChat(chat.UserID, chat.ID) || !s.CanAccessChat(chat.UserID, other.ID) {
			t.Fatal("完整归档读取没有更新普通聊天的访问边界")
		}
		if err = s.syncLocalSessionsContext(t.Context(), true); err != nil {
			t.Fatal(err)
		}
		if !s.nativeSessionArchived(chat.Backend, chat.NativeSessionID) || s.nativeSessionArchived(other.Backend, other.NativeSessionID) || len(s.localIndex.Failing()) != 1 {
			t.Fatal("失败的全局发现复活了旧归档状态或被误判为成功")
		}
	}
	if w := request("POST", "/api/chats/"+chat.ID+"/messages", `{"message":"不得发送"}`); w.Code != 404 {
		t.Fatal("已归档聊天被普通写入口放行", w.Code, w.Body.String())
	}
}

func TestDSHArchiveRegressionUnknownFormatIsNotRecoverable(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing", true: "archive-only"}[cached], func(t *testing.T) {
			s, _, chat, runner, request := dshSessionsHarness(t)
			project, err := s.Project(chat.ProjectID)
			if err != nil {
				t.Fatal(err)
			}
			project.Members, project.SharedLocalChats = []string{chat.UserID}, false
			if _, err = s.SaveProject(project); err != nil {
				t.Fatal(err)
			}
			runner.archived[chat.NativeSessionID] = true
			if cached {
				if err = s.syncLocalSessionsContext(t.Context(), true); err != nil {
					t.Fatal(err)
				}
			}
			w := request("GET", "/api/projects/"+chat.ProjectID+"/archived-chats", "")
			var rows []chatMetadata
			if err = json.Unmarshal(w.Body.Bytes(), &rows); err != nil || w.Code != 200 || len(rows) != 0 || !s.nativeSessionArchived(chat.Backend, chat.NativeSessionID) || s.CanAccessChat(chat.UserID, chat.ID) {
				t.Fatal("未知格式被视为当前格式，或归档真值未合并", w.Code, w.Body.String(), err)
			}
			if runner.listCalls != 0 {
				t.Fatal("未知格式检查枚举了全局目录", runner.listCalls)
			}
		})
	}
}

func TestDSHArchiveRegressionSuccessfulOperationClearsMigration(t *testing.T) {
	for _, restore := range []bool{false, true} {
		t.Run(map[bool]string{false: "archive", true: "restore"}[restore], func(t *testing.T) {
			s, _, chat, runner, request := dshSessionsHarness(t)
			s.localSources[chat.Backend] = agent.SessionListerFunc(func(context.Context, agent.ListSessionsOptions) ([]agent.LocalSession, error) {
				return []agent.LocalSession{{ID: chat.NativeSessionID, Backend: chat.Backend, Archived: restore, RequiresMigration: true, FormatKnown: true}}, nil
			})
			if err := s.syncLocalSessionsContext(t.Context(), true); err != nil {
				t.Fatal(err)
			}
			runner.archived[chat.NativeSessionID] = restore
			action := "archive"
			if restore {
				action = "unarchive"
			}
			w := request("POST", "/api/chats/"+chat.ID+"/"+action, `{}`)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			s.nativeMu.RLock()
			native := s.nativeSessions[string(chat.Backend)+":"+chat.NativeSessionID]
			s.nativeMu.RUnlock()
			rows := s.localIndex.Snapshot()
			if native.RequiresMigration || !native.FormatKnown || native.Archived == restore || len(rows) != 1 || rows[0].RequiresMigration || !rows[0].FormatKnown || rows[0].Archived == restore {
				t.Fatal("成功格式预检没有同时清除两层缓存的迁移标记", native, rows)
			}
			w = request("GET", "/api/projects/"+chat.ProjectID+"/archived-chats", "")
			var archived []chatMetadata
			if err := json.Unmarshal(w.Body.Bytes(), &archived); err != nil || w.Code != 200 || len(archived) != map[bool]int{false: 1, true: 0}[restore] {
				t.Fatal("修复后的归档状态仍不可恢复", w.Code, w.Body.String(), err)
			}
		})
	}
}

func TestDSHArchiveRegressionSharingChangeDiscardsBoundDiscovery(t *testing.T) {
	s, _, chat, runner, _ := dshSessionsHarness(t)
	local := dshExternalSource(t, s, chat, runner)
	project, err := s.Project(chat.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	project.Members, project.SharedLocalChats = []string{chat.UserID}, false
	if _, err = s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	runner.archiveIDsHook = func(context.Context) error {
		project.SharedLocalChats = true
		_, err := s.SaveProject(project)
		return err
	}
	before := runner.listCalls
	if err = s.syncLocalSessionsContext(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	var visible bool
	if err = s.db.QueryRow(`SELECT visible FROM local_sessions WHERE session_id=?`, local).Scan(&visible); err != nil || !visible || runner.listCalls != before {
		t.Fatal("不完整的 bound 发现清空了已有 Local", visible, runner.listCalls, err)
	}
	s.localMu.Lock()
	fresh := !s.localScanAt.IsZero()
	s.localMu.Unlock()
	if fresh {
		t.Fatal("丢弃的部分发现阻止了立即重扫")
	}
	runner.archiveIDsHook = nil
	if err = s.syncLocalSessionsContext(t.Context(), false); err != nil || runner.listCalls != before+1 || !s.CanAccessChat(chat.UserID, local) {
		t.Fatal("分享开启后未立即恢复完整发现", runner.listCalls, err)
	}
}

func TestDSHArchiveRegressionListSerializesWithOldDiscovery(t *testing.T) {
	s, _, chat, runner, request := dshSessionsHarness(t)
	if err := s.syncLocalSessionsContext(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	old := s.localIndex.Snapshot()
	entered, resumed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(resumed) }) }
	t.Cleanup(release)
	s.localSources[chat.Backend] = agent.SessionListerFunc(func(ctx context.Context, _ agent.ListSessionsOptions) ([]agent.LocalSession, error) {
		close(entered)
		select {
		case <-resumed:
			return old, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	scan := make(chan error, 1)
	go func() { scan <- s.syncLocalSessionsContext(t.Context(), true) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("旧快照发现没有进入等待点")
	}
	runner.archived[chat.NativeSessionID] = true
	read := make(chan struct{}, 1)
	runner.archiveIDsHook = func(context.Context) error { read <- struct{}{}; return nil }
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- request("GET", "/api/projects/"+chat.ProjectID+"/archived-chats", "") }()
	select {
	case <-read:
		release()
		<-scan
		<-done
		t.Fatal("完整集合读取越过了旧快照扫描锁")
	case <-time.After(50 * time.Millisecond):
	}
	release()
	if err := <-scan; err != nil {
		t.Fatal(err)
	}
	w := <-done
	if w.Code != 200 || !s.nativeSessionArchived(chat.Backend, chat.NativeSessionID) || s.CanAccessChat(chat.UserID, chat.ID) {
		t.Fatal("串行扫描覆盖了成功读取的归档状态", w.Code, w.Body.String())
	}
}
