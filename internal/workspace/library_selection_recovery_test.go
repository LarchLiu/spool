package workspace

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

func TestLibraryPermissionCatalogRecoversOversizedMCPSelection(t *testing.T) {
	t.Parallel()
	f := newQueueFixture(t, chatmodel.BackendCodex)
	skill := library.Entry{Kind: library.KindSkill, Enabled: true, Skill: &library.Skill{Files: []library.File{{Path: "SKILL.md", Content: []byte("---\nname: recovery-skill\ndescription: Check recovery\n---\nPRIVATE_RECOVERY_SKILL\n")}}}}
	bound := bindLibraryForTest(t, f.store, f.chat.ProjectID, skill)[0]
	ids := []string{}
	for i := range library.MaxRuntimeEntries {
		ids = append(ids, saveLibraryMCP(t, f.store, fmt.Sprintf("recovery-%03d", i)).ID)
	}
	body, err := json.Marshal(map[string]any{"project_id": f.chat.ProjectID, "backend": "codex", "library_mcp_ids": ids})
	if err != nil {
		t.Fatal(err)
	}
	w := apiRequest(f.app, "POST", "/api/chats", string(body), f.cookie, f.csrf)
	var chat chatmodel.Session
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &chat) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err := f.store.ChatLibrary(chat.ProjectID, chat.ID, ""); err == nil {
		t.Fatal("超限运行时未被拒绝")
	}
	permissions := "/api/permissions?project_id=" + chat.ProjectID + "&backend=codex&chat_id=" + chat.ID
	w = apiRequest(f.app, "GET", permissions, "", f.cookie, "")
	var catalog chatmodel.PermissionCatalog
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &catalog) != nil || catalog.Library == nil || !reflect.DeepEqual(catalog.Library.SelectedMCPIDs, ids) {
		t.Fatal("无法打开目录修复超限选择", w.Code, w.Body.String())
	}
	if _, ok := chatmodel.FindSlashCommand(catalog.Commands, "library:"+bound.ID); !ok || strings.Contains(w.Body.String(), "PRIVATE_RECOVERY_SKILL") || strings.Contains(w.Body.String(), "private-env") {
		t.Fatal("发现丢失 Skill 或泄露资源内容")
	}
	endpoint := "/api/chats/" + chat.ID + "/library-mcps"
	w = apiRequest(f.app, "PUT", endpoint, `{"id":"`+ids[0]+`","selected":false}`, f.cookie, f.csrf)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if runtime, err := f.store.ChatLibrary(chat.ProjectID, chat.ID, ""); err != nil || len(runtime.MCPs) != library.MaxRuntimeEntries-1 || len(runtime.Skills) != 1 {
		t.Fatal("移除 MCP 后运行时未恢复", err)
	}
	w = apiRequest(f.app, "DELETE", endpoint, "", f.cookie, f.csrf)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"library_mcp_selection":null`) {
		t.Fatal("无法恢复项目默认", w.Code, w.Body.String())
	}
	if fixtureCount(t, f.request, "turn/start") != 0 || fixtureCount(t, f.request, "thread/start") != 0 {
		t.Fatal("目录或修复选择创建了模型回合")
	}
}

func TestFederationPermissionsPrunesLargeLibraryBeforeWireLimit(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{})
	for i := range 170 {
		entry := runtimeMCPEntry(fmt.Sprintf("unbound-%03d", i))
		entry.Description = strings.Repeat("x", 4096)
		if _, err := f.b.store.SaveLibraryItem(entry); err != nil {
			t.Fatal(err)
		}
	}
	local, err := f.b.permissionCatalog(t.Context(), chatmodel.Session{ProjectID: f.project, Backend: chatmodel.BackendCodex})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(local)
	if err != nil || len(body) <= 640<<10 {
		t.Fatal("测试目录未超过远程响应上限", len(body), err)
	}
	m := newFederationCodeModeFixture(t, f)
	m.direct = true
	data := m.execute(t, "permissions", map[string]any{"server": f.peer, "project": f.project, "agent": "codex"}, nil).data(t)
	var remote chatmodel.PermissionCatalog
	if err := json.Unmarshal(data, &remote); err != nil {
		t.Fatal(err)
	}
	if remote.Library != nil || len(remote.Commands) != 0 || !reflect.DeepEqual(remote.Modes, local.Modes) || remote.Default != local.Default {
		t.Fatal("远程权限投影丢失设置或携带资源菜单", string(data))
	}
}
