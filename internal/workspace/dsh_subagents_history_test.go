package workspace

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// Agent 测试已从真实原生目录与日志生成此结构。
// 本边界测试确认：没有 App 的 30 秒 completion bridge 或 Spool 正文副本时，
// 公开任务语义仍可重读，并在 Store/App 重启后保留。
func TestDSHSubagentHistoryPublicCardsSurviveStoreRestart(t *testing.T) {
	root := t.TempDir()
	store, err := openTestStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { store.Close() }()
	chat := dshWorkspaceChat(t, store)
	const nativeID = "session:opaque/one"
	if err := store.SetNativeSession(chat.ID, nativeID); err != nil {
		t.Fatal(err)
	}
	directory, err := store.sessionDirectory(chat)
	if err != nil {
		t.Fatal(err)
	}
	parts := []chatmodel.Part{
		{ID: "root-input", Role: "user", Kind: "text", Text: "root task"},
		{ID: "root-reply", Role: "assistant", Kind: "text", Text: "ROOT_REPLY_ONLY"},
		{ID: "dsh-subagent:child", Role: "assistant", Kind: "tool_use", Name: "worker", Text: "worker\nCHILD_SUMMARY_ONLY", Native: &chatmodel.ToolNative{Kind: "task", Status: chatmodel.ToolCompleted, DurationMs: 6, Task: &chatmodel.TaskProgress{
			ID: "child", WorkState: "idle", Summary: "CHILD_SUMMARY_ONLY", ToolUses: 1, LastTool: "read_file", StartedAt: 1000,
			Steps: []chatmodel.TaskStep{{Kind: "tool", Name: "read_file", Status: chatmodel.ToolCompleted}, {Kind: chatmodel.TaskStepMessage, Text: "CHILD_SUMMARY_ONLY"}},
		}}},
	}
	runner := &workspaceDSHRunner{history: agent.DSHHistory{
		SessionID: nativeID, WorkingDirectory: directory, Version: "4:4:projection:4:subagents:stable", Status: "available", Parts: parts,
		Turns: []chatmodel.Turn{{ID: "dsh-native-turn", NativeTurnID: "dsh-native-turn", PartStart: 0, InputEnd: 1, PartEnd: 3, StartedAt: 1000, FinishedAt: 1004, Status: chatmodel.StatusCompleted}},
	}}
	app := NewApp(store, runner, "", "")
	defer func() { app.Close() }()
	assertPublicCard := func() {
		t.Helper()
		// 到期后的 completion bridge 没有条目。不构造实时结果，
		// App 获得的任务只能来自原生历史读取。
		if len(app.completed) != 0 {
			t.Fatal("test depends on an in-memory completion bridge")
		}
		cookie, _ := loginRequest(t, app, "dsh-owner")
		req := localRequest(http.MethodGet, "/api/chats/"+chat.ID, nil)
		req.AddCookie(cookie)
		req.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
		req.Header.Set("X-Tool-Details", "lazy")
		response := httptest.NewRecorder()
		app.ServeHTTP(response, req)
		if response.Code != http.StatusOK {
			t.Fatalf("native history request failed: %d %s", response.Code, response.Body.String())
		}
		body := response.Body.String()
		for _, fact := range []string{`"kind":"task"`, `"work_state":"idle"`, `"summary":"CHILD_SUMMARY_ONLY"`, `"tool_uses":1`, `"name":"read_file"`} {
			if !strings.Contains(body, fact) {
				t.Fatalf("public task card lost %s: %s", fact, body)
			}
		}
		loaded, ok := store.Get(chat.ID)
		if !ok || len(loaded.Turns) != 1 || loaded.Turns[0].Reply != "ROOT_REPLY_ONLY" || len(loaded.Turns[0].Parts) != 3 {
			t.Fatalf("child content polluted root reply: %+v", loaded)
		}
		assertNoStoredHistoryBodyTables(t, store)
	}
	assertPublicCard()
	assertPublicCard()
	app.Close()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	app = NewApp(store, runner, "", "")
	assertPublicCard()
}
