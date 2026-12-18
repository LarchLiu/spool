package workspace

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	chatmodel "spool/internal/model"
)

func historyRemoteParts(t *testing.T) []chatmodel.Part {
	t.Helper()
	parts := []chatmodel.Part{}
	add := func(id, name string, input, output any, timed bool) {
		in, _ := json.Marshal(input)
		out, _ := json.Marshal(map[string]any{"result": output})
		text := string(out)
		if timed {
			text = "Wall time: 0.0061 seconds\nOutput:\n" + text
		}
		parts = append(parts, chatmodel.Part{ID: id, Role: "assistant", Kind: "tool_use", Name: name, Text: string(in)},
			chatmodel.Part{ID: id, Role: "tool", Kind: "tool_result", Text: text})
	}
	add("servers", "spool_servers", map[string]any{}, []map[string]string{{"id": "peer", "name": "Original PC"}}, true)
	add("projects", "spool_projects", map[string]string{"server": "peer"}, []map[string]string{{"id": "remote-project", "name": "Remote project"}}, true)
	task := remoteAgentTask{ID: "remote-task", RequestID: "request", Conversation: "conversation", Project: "remote-project", Backend: "codex", Status: "running", Text: "unfinished answer"}
	add("delegate", "mcp__spool_federation__spool_delegate", map[string]string{"server": "peer", "project": "remote-project", "message": "Inspect remote project"}, task, true)
	task.Status, task.Text, task.Model = "completed", "**Final answer**", "remote-model"
	add("task", "spool_task", map[string]string{"server": "peer", "task_id": task.ID}, task, true)
	task.ID, task.Status, task.Text = "newer-task", "awaiting_approval", "stale partial output"
	task.Progress = "private progress"
	task.Approval = &chatmodel.ApprovalRequest{ID: "stale-approval"}
	add("newer", "spool_delegate", map[string]string{"server": "peer", "project": "remote-project", "message": "Follow up"}, task, false)
	return parts
}

func TestRemoteCallsFromNativeHistoryRecoverFinalSnapshots(t *testing.T) {
	t.Parallel()
	parts := historyRemoteParts(t)
	calls := remoteCallsFromHistory(chatmodel.Session{ID: "local-copy", Transcript: chatmodel.Transcript{Parts: parts}})
	if len(calls) != 2 || calls[0].Task.ID != "newer-task" || calls[1].Task.ID != "remote-task" {
		t.Fatalf("history did not deduplicate or retain newest-first order: %+v", calls)
	}
	for _, call := range calls {
		if !call.HistoryOnly || call.OriginChat != "local-copy" || call.ServerName != "Original PC" || call.Task.ProjectName != "Remote project" || call.Task.Progress != "" || call.Task.Approval != nil {
			t.Fatalf("history snapshot metadata or boundary incorrect: %+v", call)
		}
	}
	if calls[1].Message != "Inspect remote project" || calls[1].Task.Text != "**Final answer**" || calls[1].Task.Model != "remote-model" || calls[0].Task.Text != "" {
		t.Fatal("latest final result, original prompt or incomplete-output filtering lost")
	}
	if parts[len(parts)-1].Text == "" {
		t.Fatal("history extraction mutated native tool output")
	}
}

func TestRemoteHistoryEnvelopesAndBounds(t *testing.T) {
	t.Parallel()
	task := remoteAgentTask{ID: "remote-task", Conversation: "conversation", Project: "remote-project", Backend: "claude", Status: "completed", Text: strings.Repeat("界", 4000)}
	for _, envelope := range []any{
		task,
		map[string]any{"result": task},
		map[string]any{"structuredContent": map[string]any{"result": task}},
		map[string]any{"content": []any{map[string]any{"type": "text", "text": func() string { data, _ := json.Marshal(task); return string(data) }()}}},
	} {
		data, _ := json.Marshal(envelope)
		parts := []chatmodel.Part{{ID: "call", Role: "assistant", Kind: "tool_use", Name: "spool_delegate", Text: `{"server":"peer","project":"remote-project"}`},
			{ID: "call", Role: "tool", Kind: "tool_result", Text: string(data)}}
		calls := remoteCallsFromHistory(chatmodel.Session{Transcript: chatmodel.Transcript{Parts: parts}})
		if len(calls) != 1 || len(calls[0].Task.Text) > 8196 || !calls[0].Task.Truncated {
			t.Fatal("native envelope was not decoded or bounded")
		}
		for _, invalid := range []string{`{"isError":true,"result":` + string(data) + `}`, "prose containing " + string(data), "{}", "null"} {
			parts[1].Text = invalid
			if got := remoteCallsFromHistory(chatmodel.Session{Transcript: chatmodel.Transcript{Parts: parts}}); len(got) != 0 {
				t.Fatal("unrecognized/error tool output created a remote call")
			}
		}
		parts[0].Role = "user"
		parts[1].Text = string(data)
		if got := remoteCallsFromHistory(chatmodel.Session{Transcript: chatmodel.Transcript{Parts: parts}}); len(got) != 0 {
			t.Fatal("user-provided text created a remote call")
		}
	}
}

func TestRemoteAgentCallCannotWriteAfterParentDeletion(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	user := testUser(t, s, "caller")
	project := testProject(t, s, user)
	parent, err := s.CreateChat(user.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	task := remoteAgentTask{ID: "remote-task", Conversation: "conversation", Project: "remote-project", Backend: "codex", Status: "running"}
	save := func() error {
		return saveRemoteAgentCall(s.db, user.ID, "peer", parent.ID, "request", "Inspect project", task)
	}
	if err := save(); err != nil {
		t.Fatal(err)
	}
	if err := s.removeDeletedSession(parent); err != nil {
		t.Fatal(err)
	}
	task.Status = "completed"
	if err := save(); err == nil {
		t.Fatal("an in-flight receipt for the deleted parent was accepted")
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM federation_agent_calls WHERE origin_chat=?`, parent.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("the deleted parent retained receipts: %d %v", count, err)
	}
}

func TestRemoteAgentCallsKeepActionableLocalTasksBeyondRecentHistory(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{})
	store, user := f.a.store, f.identity.User
	project := testProject(t, store, user)
	child, err := store.CreateChat(user.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	save := func(peer string, task remoteAgentTask, stamp int) {
		t.Helper()
		if err := f.a.saveRemoteAgentCall(user.ID, peer, f.origin, task.RequestID, "Inspect project", task); err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.Exec(`UPDATE federation_agent_calls SET updated_at=? WHERE user_id=? AND peer_id=? AND request_id=?`, stamp, user.ID, peer, task.RequestID); err != nil {
			t.Fatal(err)
		}
	}
	writeLedger := func(task remoteAgentTask) {
		t.Helper()
		body, _ := json.Marshal(task)
		if _, err := store.db.Exec(`INSERT INTO federation_agent_tasks VALUES(?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET state=excluded.state,body=excluded.body`, task.ID, localAgentServer, user.ID, f.origin, "", task.RequestID, "fixture", child.ID, task.Status, string(body), 0); err != nil {
			t.Fatal(err)
		}
	}
	// 模拟子会话已结束、但任务回调尚未写入终态回执的窗口。
	var active []remoteAgentTask
	for _, status := range []string{"running", "awaiting_approval"} {
		task := remoteAgentTask{ID: chatmodel.NewID(), RequestID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Conversation: child.ID, Status: "failed", Error: "stale admission receipt"}
		save(localAgentServer, task, 0)
		task.Status, task.Error = status, ""
		writeLedger(task)
		active = append(active, task)
	}
	for i := 1; i <= recentAgentCallsLimit+3; i++ {
		save(f.peer, remoteAgentTask{ID: chatmodel.NewID(), RequestID: fmt.Sprintf("history-%02d", i), Conversation: chatmodel.NewID(), Status: "completed"}, i)
	}
	read := func(turn string) []remoteAgentCall {
		t.Helper()
		var calls []remoteAgentCall
		body, err := f.a.remoteAgent(t.Context(), f.identity, f.origin, turn, remoteAgentOperation{federationAgentPayload: federationAgentPayload{Operation: "calls"}})
		if err != nil || json.Unmarshal(body, &calls) != nil {
			t.Fatalf("calls failed: %s (%v)", body, err)
		}
		return calls
	}
	for _, turn := range []string{"", chatmodel.NewID()} {
		calls := read(turn)
		if len(calls) != recentAgentCallsLimit+len(active) || calls[2].RequestID != "history-23" || calls[len(calls)-1].RequestID != "history-04" {
			t.Fatalf("active tasks displaced history, or vanished from the list: %+v", calls)
		}
		got := map[string]remoteAgentTask{calls[0].Task.ID: calls[0].Task, calls[1].Task.ID: calls[1].Task}
		for _, want := range active {
			if task := got[want.ID]; task.Status != want.Status || task.TurnID != want.TurnID || task.Error != "" {
				t.Fatalf("task state came from a stale receipt: %+v, want %+v", task, want)
			}
		}
	}
	// 账本先于展示回执进入终态时，任务即重新占用普通历史名额。
	finished := active[0]
	finished.Status = "completed"
	writeLedger(finished)
	if calls := read(""); len(calls) != recentAgentCallsLimit+1 || calls[0].Task.ID != active[1].ID {
		t.Fatalf("terminal task retained active priority: %+v", calls)
	}
}

func TestRemoteAgentDisplayCallsKeepLocalChildReachableForCleanup(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{})
	store, user := f.a.store, f.identity.User
	owner := testUser(t, store, "other-parent-member")
	project := testProject(t, store, user, owner)
	save := func(who, peer string, chat chatmodel.Session, stamp int) {
		t.Helper()
		task := remoteAgentTask{ID: chatmodel.NewID(), RequestID: chatmodel.NewID(), Conversation: chat.ID, Status: "completed"}
		if err := f.a.saveRemoteAgentCall(who, peer, f.origin, task.RequestID, "Inspect project", task); err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.Exec(`UPDATE federation_agent_calls SET updated_at=? WHERE user_id=? AND peer_id=? AND request_id=?`, stamp, who, peer, task.RequestID); err != nil {
			t.Fatal(err)
		}
	}
	makeChild := func(who, projectID string, stamp int) chatmodel.Session {
		t.Helper()
		child, err := store.CreateChat(who, projectID, chatmodel.BackendCodex)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.Exec(`INSERT INTO local_delegation_chats(chat_id,origin_chat,user_id) VALUES(?,?,?)`, child.ID, f.origin, who); err != nil {
			t.Fatal(err)
		}
		save(who, localAgentServer, child, stamp)
		return child
	}
	first := makeChild(user.ID, project.ID, 1)
	second := makeChild(user.ID, project.ID, 2)
	readOnly := testProject(t, store, user)
	makeChild(user.ID, readOnly.ID, 3)
	if _, err := store.db.Exec(`UPDATE project_member_own_access SET access='read-only' WHERE project_id=? AND user_id=?`, readOnly.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	makeChild(owner.ID, project.ID, 4)
	for i := range recentAgentCallsLimit {
		save(user.ID, f.peer, chatmodel.Session{ID: chatmodel.NewID()}, 5+i)
	}
	cookie, csrf := loginRequest(t, f.a, user.Username)
	for _, want := range []chatmodel.Session{second, first} {
		w := apiRequest(f.a, http.MethodPost, "/api/federation/agents", fmt.Sprintf(`{"operation":"calls","origin_chat":%q}`, f.origin), cookie, csrf)
		var calls []remoteAgentCall
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &calls) != nil || len(calls) != recentAgentCallsLimit+1 || calls[recentAgentCallsLimit].Task.Conversation != want.ID {
			t.Fatalf("required cleanup entry missing from HTTP calls: %d %s", w.Code, w.Body.String())
		}
		// 仅供用户清理的额外历史条目不加入 Agent 的任务引用。
		body := f.call(t, "calls", federationAgentPayload{})
		if json.Unmarshal(body, &calls) != nil || len(calls) != recentAgentCallsLimit {
			t.Fatalf("agent received cleanup-only history: %s", body)
		}
		chat, ok := store.getSession(want.ID)
		if !ok {
			t.Fatalf("child %s is missing", want.ID)
		}
		if err := store.removeDeletedSession(chat); err != nil {
			t.Fatal(err)
		}
	}
	w := apiRequest(f.a, http.MethodPost, "/api/federation/agents", fmt.Sprintf(`{"operation":"calls","origin_chat":%q}`, f.origin), cookie, csrf)
	var calls []remoteAgentCall
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &calls) != nil || len(calls) != recentAgentCallsLimit {
		t.Fatalf("HTTP calls exposed an undeletable child: %d %s", w.Code, w.Body.String())
	}
}

func TestRemoteAgentDisplayCallsRecoverLocalHistoryWithoutImportingCapabilities(t *testing.T) {
	localSessionHomes(t)
	s := testStore(t)
	user := testUser(t, s, "viewer")
	project := testProject(t, s, user)
	project.SharedChats, project.SharedLocalChats = true, true
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateChat(user.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "native.jsonl")
	const native = "published-codex-session"
	appendTitleRecord(t, path, map[string]any{"type": "session_meta", "payload": map[string]any{"id": native, "cwd": project.Path}})
	appendTitleRecord(t, path, map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []any{map[string]string{"type": "input_text", "text": "Inspect project"}}}})
	for _, part := range historyRemoteParts(t) {
		item := map[string]any{"type": "function_call_output", "call_id": part.ID, "output": part.Text}
		if part.Kind == "tool_use" {
			item = map[string]any{"type": "function_call", "call_id": part.ID, "name": part.Name, "arguments": part.Text}
		}
		appendTitleRecord(t, path, map[string]any{"type": "response_item", "payload": item})
	}
	if _, err := s.db.Exec(`UPDATE sessions SET native_session_id=?,native_session_path=? WHERE id=?`, native, path, chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO local_sessions VALUES(?,1,?)`, chat.ID, project.Path); err != nil {
		t.Fatal(err)
	}
	app := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = app.Close() })
	_, identity, err := s.login(user.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	read := func(turn string) []remoteAgentCall {
		t.Helper()
		body, err := app.remoteAgent(t.Context(), identity, chat.ID, turn, remoteAgentOperation{federationAgentPayload: federationAgentPayload{Operation: "calls"}})
		if err != nil {
			t.Fatal(err)
		}
		var calls []remoteAgentCall
		if err := json.Unmarshal(body, &calls); err != nil {
			t.Fatal(err)
		}
		return calls
	}
	if calls := read(""); len(calls) != 2 || !calls[0].HistoryOnly || calls[1].Task.Text != "**Final answer**" {
		t.Fatalf("display did not recover native history without a trusted-server index: %+v", calls)
	}
	if calls := read("model-turn"); len(calls) != 0 {
		t.Fatal("historical snapshots became live MCP task references")
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM federation_agent_calls`).Scan(&count); err != nil || count != 0 {
		t.Fatal("display recovery wrote references into the live call index", err)
	}
	persisted := remoteAgentTask{ID: "remote-task", Conversation: "conversation", Project: "remote-project", Backend: "codex", Status: "stopped"}
	if err := app.saveRemoteAgentCall(user.ID, "peer", chat.ID, "live-request", "Live task", persisted); err != nil {
		t.Fatal(err)
	}
	if calls := read(""); len(calls) != 2 || calls[0].HistoryOnly || calls[0].Task.Status != "stopped" {
		t.Fatal("a historical snapshot replaced the live persisted reference")
	}
	outsider := testUser(t, s, "outsider")
	_, denied, _ := s.login(outsider.Username, "test-password-2026")
	if _, err := app.remoteAgent(t.Context(), denied, chat.ID, "", remoteAgentOperation{federationAgentPayload: federationAgentPayload{Operation: "calls"}}); err == nil {
		t.Fatal("history recovery bypassed parent chat access checks")
	}
}
