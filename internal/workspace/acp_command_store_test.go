package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

// 模拟 handler 收到旧快照前，observer 已经提交更新目录。
type staleACPCommandRunner struct{ publicACPRunner }

func (r *staleACPCommandRunner) Prepare(ctx context.Context, request agent.AgentRequest) (*agent.ACPStateSnapshot, error) {
	r.muACP.Lock()
	hooks := r.hooks[request.ChatID]
	r.muACP.Unlock()
	older := &agent.ACPStateSnapshot{SessionID: "command-root", Connected: true, Revision: 2,
		AvailableCommandsKnown: true, AvailableCommands: []acp.AvailableCommand{{Name: "older"}}}
	newer := &agent.ACPStateSnapshot{SessionID: "command-root", Connected: true, Revision: 3,
		AvailableCommandsKnown: true, AvailableCommands: []acp.AvailableCommand{{Name: "newer"}}}
	for _, state := range []*agent.ACPStateSnapshot{older, newer} {
		if err := hooks.OnEvent(ctx, agent.ACPChatEvent{ChatID: request.ChatID, RootSessionID: state.SessionID,
			SessionID: state.SessionID, Generation: "command-generation", State: state}); err != nil {
			return nil, err
		}
	}
	return older, nil
}

func TestACPCommandsHandlerDoesNotOverwriteObserver(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"agent", "agent/config"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			s := testStore(t)
			chat := acpMetadataChat(t, s)
			a := NewApp(s, &staleACPCommandRunner{}, "", "")
			t.Cleanup(func() { _ = a.Close() })
			cookie, csrf := loginRequest(t, a, "acp-owner")
			request := func(method, path, body string) *httptest.ResponseRecorder {
				r := localRequest(method, path, strings.NewReader(body))
				r.AddCookie(cookie)
				r.Header.Set("X-CSRF-Token", csrf)
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
				w := httptest.NewRecorder()
				a.ServeHTTP(w, r)
				return w
			}
			prepared := request(http.MethodPost, "/api/chats/"+chat.ID+"/"+action, `{}`)
			if prepared.Code != http.StatusOK {
				t.Fatalf("prepare=%d %s", prepared.Code, prepared.Body.String())
			}
			var public chatmodel.AgentState
			if err := json.Unmarshal(prepared.Body.Bytes(), &public); err != nil {
				t.Fatal(err)
			}
			newRevision := agent.ACPCommandsRevision(true, []acp.AvailableCommand{{Name: "newer"}})
			if public.CommandsRevision != newRevision {
				t.Fatalf("prepare public revision=%q, want observer revision %q", public.CommandsRevision, newRevision)
			}
			current, ok := s.getSession(chat.ID)
			if !ok || current.AgentState == nil || current.AgentState.CommandsRevision != newRevision {
				t.Fatalf("persisted public state regressed after prepare: %+v", current.AgentState)
			}
			w := request(http.MethodGet, "/api/permissions?project_id="+chat.ProjectID+"&backend="+string(chatmodel.BackendAntigravity)+"&chat_id="+chat.ID, "")
			if w.Code != http.StatusOK {
				t.Fatalf("permissions=%d %s", w.Code, w.Body.String())
			}
			var catalog chatmodel.PermissionCatalog
			if err := json.Unmarshal(w.Body.Bytes(), &catalog); err != nil {
				t.Fatal(err)
			}
			if catalog.CommandsReady == nil || !*catalog.CommandsReady || len(catalog.Commands) != 1 || catalog.Commands[0].Name != "newer" {
				t.Fatalf("handler replaced newer observer catalog: %+v", catalog)
			}
			if _, allowed := a.acpNativeCommand(chat, "older"); allowed {
				t.Fatal("removed command passed native admission")
			}
			if _, allowed := a.acpNativeCommand(chat, "newer"); !allowed {
				t.Fatal("new command failed native admission")
			}
			// 提供方确实恢复 A 时，公共修订号必须从 B 变化，通知客户端刷新目录。
			older := &agent.ACPStateSnapshot{SessionID: "command-root", Connected: true, Revision: 4,
				AvailableCommandsKnown: true, AvailableCommands: []acp.AvailableCommand{{Name: "older"}}}
			if err := s.saveACPEvent(agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: older.SessionID,
				SessionID: older.SessionID, Generation: "command-generation", State: older}); err != nil {
				t.Fatal(err)
			}
			current, ok = s.getSession(chat.ID)
			oldRevision := agent.ACPCommandsRevision(true, older.AvailableCommands)
			if !ok || current.AgentState == nil || current.AgentState.CommandsRevision != oldRevision || oldRevision == newRevision {
				t.Fatalf("restored catalog did not advance public revision: %+v", current.AgentState)
			}
		})
	}
}

func TestACPCommandsGenerationAndRevisionFences(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	chat := acpMetadataChat(t, s)
	event := agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: "root", SessionID: "root", Generation: "old",
		State: &agent.ACPStateSnapshot{SessionID: "root", Revision: 4, Connected: true, AvailableCommandsKnown: true,
			AvailableCommands: []acp.AvailableCommand{{Name: "older"}}}}
	if err := s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	event.State = &agent.ACPStateSnapshot{SessionID: "root", Revision: 5, Connected: true, AvailableCommandsKnown: true,
		AvailableCommands: []acp.AvailableCommand{{Name: "newer"}}}
	if err := s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	assertCatalog := func(wantKnown bool, names ...string) {
		t.Helper()
		commands, known, err := s.acpCommands(chat.ID)
		if err != nil || known != wantKnown || len(commands) != len(names) {
			t.Fatalf("catalog=(%+v, %t, %v), want known=%t names=%v", commands, known, err, wantKnown, names)
		}
		available := make([]acp.AvailableCommand, len(names))
		for i, name := range names {
			if commands[i].Name != name {
				t.Fatalf("catalog=%+v, want %v", commands, names)
			}
			available[i] = acp.AvailableCommand{Name: name}
		}
		current, ok := s.getSession(chat.ID)
		wantRevision := agent.ACPCommandsRevision(wantKnown, available)
		if !ok || current.AgentState == nil || current.AgentState.CommandsRevision != wantRevision {
			t.Fatalf("public revision=%+v, want %q for authoritative catalog %v", current.AgentState, wantRevision, names)
		}
	}
	// 同代的迟到 observer 快照不能使目录回退。
	event.State = &agent.ACPStateSnapshot{SessionID: "root", Revision: 4, Connected: true, AvailableCommandsKnown: true,
		AvailableCommands: []acp.AvailableCommand{{Name: "older"}}}
	if err := s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	assertCatalog(true, "newer")

	// 新连接即便先收到 child 事件，也必须撤销旧根目录。
	old := event
	event.Generation, event.SessionID, event.State = "new", "child", nil
	if err := s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	assertCatalog(false)
	event.SessionID = "root"
	event.State = &agent.ACPStateSnapshot{SessionID: "root", Revision: 1, Connected: true}
	if err := s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	assertCatalog(false)

	// unknown 新根不能通过权限接口宣称旧目录已准备完毕。
	a := NewApp(s, &publicACPRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, _ := loginRequest(t, a, "acp-owner")
	r := localRequest(http.MethodGet, "/api/permissions?project_id="+chat.ProjectID+"&backend="+string(chatmodel.BackendAntigravity)+"&chat_id="+chat.ID, nil)
	r.AddCookie(cookie)
	r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	var catalog chatmodel.PermissionCatalog
	if err := json.Unmarshal(w.Body.Bytes(), &catalog); err != nil || w.Code != http.StatusOK || catalog.CommandsReady == nil || *catalog.CommandsReady {
		t.Fatalf("unknown catalog=%d %s err=%v", w.Code, w.Body.String(), err)
	}
	if err := s.saveACPEvent(old); !errors.Is(err, errACPGeneration) {
		t.Fatalf("obsolete generation accepted: %v", err)
	}
	assertCatalog(false)

	// 新目录的显式空数组也是 ready，而非 unknown。
	event.State.Revision, event.State.AvailableCommandsKnown = 2, true
	if err := s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	assertCatalog(true)
}

func TestACPCommandsRejectMismatchedSource(t *testing.T) {
	t.Parallel()
	for _, mismatch := range []string{"generation", "root", "native-root"} {
		t.Run(mismatch, func(t *testing.T) {
			t.Parallel()
			s := testStore(t)
			chat := acpMetadataChat(t, s)
			event := agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: "root", SessionID: "root", Generation: "source",
				State: &agent.ACPStateSnapshot{SessionID: "root", Revision: 1, AvailableCommandsKnown: true,
					AvailableCommands: []acp.AvailableCommand{{Name: "plan"}}}}
			if err := s.saveACPEvent(event); err != nil {
				t.Fatal(err)
			}
			query := `UPDATE acp_chat_state SET generation='different' WHERE chat_id=?`
			if mismatch == "root" {
				query = `UPDATE acp_chat_state SET root_id='different' WHERE chat_id=?`
			} else if mismatch == "native-root" {
				query = `UPDATE sessions SET native_session_id='different' WHERE id=?`
			}
			if _, err := s.db.Exec(query, chat.ID); err != nil {
				t.Fatal(err)
			}
			if commands, known, err := s.acpCommands(chat.ID); err != nil || known || len(commands) != 0 {
				t.Fatalf("mismatched source catalog=(%+v, %t, %v)", commands, known, err)
			}
		})
	}
}

func TestACPCommandsMigrateUnscopedCatalog(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	chat := acpMetadataChat(t, s)
	if _, err := s.db.Exec(`DROP TABLE acp_chat_commands;
		CREATE TABLE acp_chat_commands(chat_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,known INTEGER NOT NULL DEFAULT 0,commands TEXT NOT NULL DEFAULT '[]',updated_at INTEGER NOT NULL DEFAULT 0);
		INSERT INTO acp_chat_commands(chat_id,known,commands) VALUES(?,1,'[{"name":"old"}]')`, chat.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if commands, known, err := s.acpCommands(chat.ID); err != nil || known || len(commands) != 0 {
		t.Fatalf("unscoped migrated catalog=(%+v, %t, %v)", commands, known, err)
	}
	event := agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: "root", SessionID: "root", Generation: "new",
		State: &agent.ACPStateSnapshot{SessionID: "root", Revision: 1, AvailableCommandsKnown: true,
			AvailableCommands: []acp.AvailableCommand{{Name: "plan"}}}}
	if err := s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	if commands, known, err := s.acpCommands(chat.ID); err != nil || !known || len(commands) != 1 || commands[0].Name != "plan" {
		t.Fatalf("new scoped catalog=(%+v, %t, %v)", commands, known, err)
	}
}
