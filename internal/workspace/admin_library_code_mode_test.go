package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

func adminLibraryCreateArguments(request, name, url string) map[string]any {
	return map[string]any{"request_id": request, "item": map[string]any{"name": name, "mcp": map[string]any{"transport": "http", "url": url}}}
}

func adminLibrarySavedItem(t *testing.T, f adminCodeModeFixture, value any) library.Entry {
	t.Helper()
	operation := f.wait(t, adminOperationID(t, value))
	if operation.Status != "succeeded" {
		t.Fatalf("资源操作未同步完成：%+v", operation)
	}
	var result struct {
		Item adminLibraryMCPDetail `json:"item"`
	}
	if err := json.Unmarshal(operation.Result, &result); err != nil || result.Item.ID == "" {
		t.Fatalf("无资源结果：%s %v", operation.Result, err)
	}
	entry, err := f.service.Store.LibraryItem(result.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Revision != result.Item.Revision {
		t.Fatal("操作结果不是实际提交版本")
	}
	return entry
}

func allowAdminLibrary(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }

func assertAdminLibraryCounts(t *testing.T, f adminCodeModeFixture, items, operations int) {
	t.Helper()
	var gotItems, gotOperations int
	if err := f.service.Store.db.QueryRow(`SELECT count(*) FROM library_items WHERE kind='mcp'`).Scan(&gotItems); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Store.db.QueryRow(`SELECT count(*) FROM admin_operations WHERE kind LIKE 'library.mcp.%'`).Scan(&gotOperations); err != nil {
		t.Fatal(err)
	}
	if gotItems != items || gotOperations != operations {
		t.Fatalf("资源/操作数量：%d/%d，期望 %d/%d", gotItems, gotOperations, items, operations)
	}
}

func TestAdminLibraryHTTPTransportPrivateCredentialsAndRecovery(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(http.StatusTeapot) }))
	t.Cleanup(server.Close)
	url := server.URL + "/private-url-path?token=private-query-token"
	args := adminLibraryCreateArguments("http-create", "HTTP tools", url)
	args["item"].(map[string]any)["private_credentials"] = map[string]any{"bearer_token": true, "headers": []string{"X-API-Key"}}
	value, err := f.execute(t, "library.mcp.create", args, func(p *chatmodel.ApprovalRequest) approvalInput {
		if len(p.Fields) != 2 {
			t.Fatalf("缺少私密输入：%+v", p.Fields)
		}
		content := map[string]any{}
		for _, field := range p.Fields {
			if !field.Secret {
				t.Fatal("凭据字段不是私密字段")
			}
			if field.Name == "mcp_bearer_token" {
				content[field.Name] = "private-bearer-token"
			} else {
				content[field.Name] = "private-api-key"
			}
		}
		if strings.Contains(p.Detail, "private-") {
			t.Fatal("审批回显配置秘密")
		}
		if !strings.Contains(p.Detail, server.URL) {
			t.Fatal("审批未展示 HTTP 服务 origin")
		}
		assertAdminLibraryCounts(t, f, 0, 0)
		return approvalInput{Allow: true, Content: content}
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	entry := adminLibrarySavedItem(t, f, value)
	if !entry.Enabled || entry.MCP.URL != url || entry.MCP.Headers["Authorization"] != "Bearer private-bearer-token" || entry.MCP.Headers["X-API-Key"] != "private-api-key" {
		t.Fatal("HTTP 配置或私密凭据未保存")
	}
	if requests.Load() != 0 {
		t.Fatal("保存配置主动连接了 MCP 服务")
	}
	for _, name := range []string{"library.mcp.list", "library.mcp.read", "operations.get", "operations.list"} {
		input := map[string]any{}
		if name == "library.mcp.read" {
			input["id"] = entry.ID
		}
		if name == "operations.get" {
			input["id"] = adminOperationID(t, value)
		}
		safe, err := f.call(t.Context(), name, input)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(safe)
		if strings.Contains(string(body), "private-") {
			t.Fatalf("%s 泄露秘密：%s", name, body)
		}
	}
	recovered, err := f.execute(t, "library.mcp.create", args, nil, false)
	if err != nil || adminOperationID(t, recovered) != adminOperationID(t, value) {
		t.Fatalf("成功请求未恢复：%v", err)
	}
	assertAdminLibraryCounts(t, f, 1, 1)
	rows, err := f.service.Store.db.Query(`SELECT summary FROM turn_actions`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var summary string
		if err := rows.Scan(&summary); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(summary, "private-") {
			t.Fatal("私密配置进入共享审计")
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestAdminLibraryPartialUpdateCredentialsAndTransportSwitch(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	entry, err := f.service.Store.SaveLibraryItem(library.Entry{Kind: library.KindMCP, Name: "Original", Description: "description", Enabled: true, MCP: &library.MCPConfig{Transport: "http", URL: "https://example.test/mcp?token=private-query", Headers: map[string]string{"Authorization": "private-token", "X-Key": "private-old", "X-Keep": "private-keep"}}})
	if err != nil {
		t.Fatal(err)
	}
	update := func(request string, patch any) (any, library.Entry) {
		t.Helper()
		value, err := f.execute(t, "library.mcp.update", map[string]any{"request_id": request, "id": entry.ID, "revision": entry.Revision, "patch": patch}, allowAdminLibrary, false)
		if err != nil {
			t.Fatal(err)
		}
		return value, adminLibrarySavedItem(t, f, value)
	}
	args := map[string]any{"request_id": "credentials", "id": entry.ID, "revision": entry.Revision, "patch": map[string]any{"enabled": false, "description": "", "credentials": map[string]any{"headers": map[string]any{"authorization": nil, "x-key": "private-new", "X-Empty": ""}}}}
	value, err := f.execute(t, "library.mcp.update", args, allowAdminLibrary, false)
	if err != nil {
		t.Fatal(err)
	}
	entry = adminLibrarySavedItem(t, f, value)
	if entry.Enabled || entry.Description != "" || entry.MCP.Headers["X-Keep"] != "private-keep" || entry.MCP.Headers["x-key"] != "private-new" || len(entry.MCP.Headers) != 3 {
		t.Fatal("部分更新或凭据合并不正确")
	}
	if _, ok := entry.MCP.Headers["X-Empty"]; !ok {
		t.Fatal("显式空凭据被丢弃")
	}
	recovered, err := f.execute(t, "library.mcp.update", args, nil, false)
	if err != nil || adminOperationID(t, recovered) != adminOperationID(t, value) {
		t.Fatal("成功更新的旧 revision 重试未恢复")
	}
	_, entry = update("metadata", map[string]any{"name": "Renamed"})
	if len(entry.MCP.Headers) != 3 || !strings.Contains(entry.MCP.URL, "private-query") {
		t.Fatal("元数据更新清除了旧配置")
	}
	_, entry = update("stdio", map[string]any{"mcp": map[string]any{"transport": "stdio", "command": "private-never-executed-command", "args": []string{"private-argument"}}, "credentials": map[string]any{"env": map[string]any{"API_KEY": "private-env"}}})
	if entry.MCP.Transport != "stdio" || entry.MCP.URL != "" || len(entry.MCP.Headers) != 0 || entry.MCP.Env["API_KEY"] != "private-env" {
		t.Fatal("HTTP→stdio 保留了旧字段或丢失了新凭据")
	}
	_, entry = update("clear-args", map[string]any{"mcp": map[string]any{"args": []string{}}})
	if len(entry.MCP.Args) != 0 || entry.MCP.Command != "private-never-executed-command" {
		t.Fatal("显式空参数未生效")
	}
	_, entry = update("http-again", map[string]any{"mcp": map[string]any{"transport": "http", "url": "https://example.test/new-mcp"}})
	if entry.MCP.Command != "" || len(entry.MCP.Args) != 0 || len(entry.MCP.Env) != 0 || len(entry.MCP.Headers) != 0 {
		t.Fatal("切换传输恢复了不兼容的旧凭据")
	}
}

func TestAdminLibraryPrivateEnvironmentAndCredentialDigest(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	args := map[string]any{"request_id": "private-environment", "item": map[string]any{"name": "Local tools", "mcp": map[string]any{"transport": "stdio", "command": "never-executed-local-command"}, "private_credentials": map[string]any{"env": []string{"API_KEY"}}}}
	value, err := f.execute(t, "library.mcp.create", args, func(p *chatmodel.ApprovalRequest) approvalInput {
		if len(p.Fields) != 1 || !p.Fields[0].Secret || p.Fields[0].Label != "API_KEY" {
			t.Fatal("环境变量未使用私密输入")
		}
		return approvalInput{Allow: true, Content: map[string]any{p.Fields[0].Name: "private-environment-value"}}
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	entry := adminLibrarySavedItem(t, f, value)
	if entry.MCP.Env["API_KEY"] != "private-environment-value" {
		t.Fatal("私密环境变量未保存")
	}
	args = map[string]any{"request_id": "credential-digest", "id": entry.ID, "revision": entry.Revision, "patch": map[string]any{"credentials": map[string]any{"env": map[string]any{"API_KEY": "credential-one"}}}}
	value, err = f.execute(t, "library.mcp.update", args, allowAdminLibrary, false)
	if err != nil {
		t.Fatal(err)
	}
	entry = adminLibrarySavedItem(t, f, value)
	args["patch"].(map[string]any)["credentials"].(map[string]any)["env"].(map[string]any)["API_KEY"] = "credential-two"
	if _, err := f.call(t.Context(), "library.mcp.update", args); err == nil || !strings.Contains(err.Error(), "different arguments") || strings.Contains(err.Error(), "credential-two") {
		t.Fatalf("异参凭据未拒绝或被回显：%v", err)
	}
	entry, err = f.service.Store.LibraryItem(entry.ID)
	if err != nil || entry.MCP.Env["API_KEY"] != "credential-one" {
		t.Fatal("异参重试修改了凭据")
	}
	assertAdminLibraryCounts(t, f, 1, 2)
}

func TestAdminLibrarySchemaAndMCPOnlyBoundaries(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	invalid := []map[string]any{
		{"request_id": "bad", "item": map[string]any{"name": "bad", "mcp": map[string]any{"transport": "http", "url": "https://example.test/mcp", "unknown": true}}},
		{"request_id": "bad", "item": map[string]any{"name": nil, "mcp": map[string]any{"transport": "http", "url": "https://example.test/mcp"}}},
		{"request_id": "bad", "item": map[string]any{"name": "bad", "mcp": map[string]any{"transport": "http", "url": "https://user:private-secret@example.test/mcp"}}},
		{"request_id": "bad", "item": map[string]any{"name": "bad", "mcp": map[string]any{"transport": "http", "url": "https://example.test/mcp", "command": "private-command"}}},
		{"request_id": "bad", "item": map[string]any{"name": "bad", "mcp": map[string]any{"transport": "http", "url": "https://example.test/mcp"}, "credentials": map[string]any{"headers": map[string]any{"X-Key": "private-secret", "x-key": "other-secret"}}}},
		{"request_id": "bad", "item": map[string]any{"name": "bad", "mcp": map[string]any{"transport": "http", "url": "https://example.test/mcp"}, "private_credentials": map[string]any{"bearer_token": true, "headers": []string{"Authorization"}}}},
	}
	for index, args := range invalid {
		if _, err := f.call(t.Context(), "library.mcp.create", args); err == nil || strings.Contains(err.Error(), "private-secret") {
			t.Fatalf("非法输入 %d：%v", index, err)
		}
	}
	if _, err := f.app.callCodeModeCapability(t.Context(), f.grant, "admin.settings.library.mcp.create", json.RawMessage(`{"request_id":"duplicate","request_id":"duplicate","item":{"name":"bad","mcp":{"transport":"http","url":"https://example.test/mcp"}}}`)); err == nil {
		t.Fatal("重复字段被接受")
	}
	for _, patch := range []any{map[string]any{}, map[string]any{"credentials": map[string]any{"headers": map[string]any{}}}, map[string]any{"mcp": map[string]any{"url": nil}}} {
		if _, err := f.call(t.Context(), "library.mcp.update", map[string]any{"request_id": "empty", "id": "missing", "revision": strings.Repeat("0", 64), "patch": patch}); err == nil {
			t.Fatal("非法更新被接受")
		}
	}
	skill := saveLibrarySkill(t, f.service.Store)
	for _, name := range []string{"read", "update", "delete"} {
		args := map[string]any{"id": skill.ID}
		if name != "read" {
			args["request_id"], args["revision"] = "skill-"+name, skill.Revision
		}
		if name == "update" {
			args["patch"] = map[string]any{"name": "Changed"}
		}
		if _, err := f.call(t.Context(), "library.mcp."+name, args); err == nil {
			t.Fatalf("MCP 接口访问了 Skill：%s", name)
		}
	}
	assertAdminLibraryCounts(t, f, 0, 0)
}

func TestAdminLibraryConfirmationRevisionAndAtomicRollback(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	args := adminLibraryCreateArguments("rejected", "Rejected", "https://example.test/mcp")
	if _, err := f.execute(t, "library.mcp.create", args, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{} }, false); err == nil {
		t.Fatal("未批准请求执行")
	}
	assertAdminLibraryCounts(t, f, 0, 0)
	if _, err := f.service.Store.db.Exec(`CREATE TRIGGER reject_library_operation BEFORE INSERT ON admin_operations WHEN NEW.kind LIKE 'library.mcp.%' BEGIN SELECT RAISE(ABORT,'fixture operation failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.execute(t, "library.mcp.create", adminLibraryCreateArguments("rollback", "Rollback", "https://example.test/mcp"), allowAdminLibrary, false); err == nil {
		t.Fatal("操作记录失败未回滚")
	}
	assertAdminLibraryCounts(t, f, 0, 0)
	if _, err := f.service.Store.db.Exec(`DROP TRIGGER reject_library_operation`); err != nil {
		t.Fatal(err)
	}
	entry := saveLibraryMCP(t, f.service.Store, "Original")
	update := map[string]any{"request_id": "stale", "id": entry.ID, "revision": entry.Revision, "patch": map[string]any{"name": "Agent change"}}
	if _, err := f.execute(t, "library.mcp.update", update, func(*chatmodel.ApprovalRequest) approvalInput {
		entry.Name = "Manual change"
		var err error
		entry, err = f.service.Store.SaveLibraryItem(entry)
		if err != nil {
			t.Fatal(err)
		}
		return approvalInput{Allow: true}
	}, false); err == nil {
		t.Fatal("过期确认覆盖了手动更新")
	}
	got, err := f.service.Store.LibraryItem(entry.ID)
	if err != nil || got.Name != "Manual change" {
		t.Fatal("资源冲突仍产生了写入")
	}
	assertAdminLibraryCounts(t, f, 1, 0)
	update["request_id"], update["revision"] = "unrelated-settings", entry.Revision
	value, err := f.execute(t, "library.mcp.update", update, func(*chatmodel.ApprovalRequest) approvalInput {
		if err := f.service.UpdateSettings(func(settings *Settings) error { settings.ServerName = "Unrelated"; return nil }); err != nil {
			t.Fatal(err)
		}
		return approvalInput{Allow: true}
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	entry = adminLibrarySavedItem(t, f, value)
	if entry.Name != "Agent change" {
		t.Fatal("无关主机设置使资源更新失效")
	}
	if _, err := f.service.Store.db.Exec(`CREATE TRIGGER reject_library_update BEFORE INSERT ON admin_operations WHEN NEW.kind LIKE 'library.mcp.%' BEGIN SELECT RAISE(ABORT,'fixture operation failure'); END`); err != nil {
		t.Fatal(err)
	}
	update["request_id"], update["revision"], update["patch"] = "rollback-update", entry.Revision, map[string]any{"name": "Must roll back"}
	if _, err := f.execute(t, "library.mcp.update", update, allowAdminLibrary, false); err == nil {
		t.Fatal("更新未与成功记录共同回滚")
	}
	got, err = f.service.Store.LibraryItem(entry.ID)
	if err != nil || got.Revision != entry.Revision {
		t.Fatal("失败事务修改了资源")
	}
	assertAdminLibraryCounts(t, f, 1, 1)
}

func TestAdminLibraryDeleteReferencesAndRetry(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	entry := saveLibraryMCP(t, f.service.Store, "Referenced")
	project, err := f.service.Store.SaveProject(Project{Name: "Archived reference", Path: t.TempDir(), Archived: true, LibraryBindings: &library.Bindings{MCPs: []string{entry.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"request_id": "delete", "id": entry.ID, "revision": entry.Revision}
	if _, err := f.execute(t, "library.mcp.delete", args, allowAdminLibrary, false); err == nil {
		t.Fatal("删除了归档项目引用的资源")
	}
	assertAdminLibraryCounts(t, f, 1, 0)
	project.LibraryBindings = &library.Bindings{MCPs: []string{}, Skills: []string{}}
	if _, err := f.service.Store.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	value, err := f.execute(t, "library.mcp.delete", args, allowAdminLibrary, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Store.LibraryItem(entry.ID); err != sql.ErrNoRows {
		t.Fatalf("删除后仍存在：%v", err)
	}
	retry, err := f.execute(t, "library.mcp.delete", args, nil, false)
	if err != nil || adminOperationID(t, retry) != adminOperationID(t, value) {
		t.Fatalf("删除成功重试未恢复：%v", err)
	}
	assertAdminLibraryCounts(t, f, 0, 1)
}

func TestAdminLibraryConcurrentRequestAndDigest(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	args := adminLibraryCreateArguments("concurrent", "Concurrent", "https://example.test/mcp")
	first := startAdminCall(ctx, f, "library.mcp.create", args)
	pending := waitAdminApproval(t, f)
	second := startAdminCall(ctx, f, "library.mcp.create", args)
	select {
	case result := <-second:
		t.Fatalf("重复调用在批准前返回：%+v", result)
	case <-time.After(25 * time.Millisecond):
	}
	changed := adminLibraryCreateArguments("concurrent", "Concurrent", "https://example.test/different")
	if _, err := f.call(ctx, "library.mcp.create", changed); err == nil || !strings.Contains(err.Error(), "different arguments") {
		t.Fatalf("在途异参请求未拒绝：%v", err)
	}
	answerAdminApproval(t, f, pending)
	one, two := awaitAdminCall(t, first), awaitAdminCall(t, second)
	if one.err != nil || two.err != nil || adminOperationID(t, one.value) != adminOperationID(t, two.value) {
		t.Fatalf("并发创建未合并：%v / %v", one.err, two.err)
	}
	if _, err := f.call(ctx, "library.mcp.create", changed); err == nil || !strings.Contains(err.Error(), "different arguments") {
		t.Fatal("持久化异参请求未拒绝")
	}
	var approvals int
	if err := f.service.Store.db.QueryRow(`SELECT count(*) FROM turn_actions WHERE approval_id<>''`).Scan(&approvals); err != nil || approvals != 1 {
		t.Fatalf("重复创建产生额外审批：%d %v", approvals, err)
	}
	assertAdminLibraryCounts(t, f, 1, 1)
}

func TestAdminLibraryPlanRevocationAndSteerBoundaries(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"plan", "revoked", "expired", "steer", "canceled"} {
		t.Run(state, func(t *testing.T) {
			f := newAdminCodeModeFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			args := adminLibraryCreateArguments(state, "Blocked", "https://example.test/mcp")
			decide := func(*chatmodel.ApprovalRequest) approvalInput {
				switch state {
				case "plan":
					f.app.restrictAgentMCPWrites(f.m.config, f.grant.turn)
				case "revoked":
					if _, err := f.service.Store.db.Exec(`UPDATE user_administrators SET enabled=0 WHERE user_id=?`, f.user.ID); err != nil {
						t.Fatal(err)
					}
				case "expired":
					if _, err := f.service.Store.db.Exec(`UPDATE auth_sessions SET expires_at=0 WHERE token_hash=?`, f.grant.identity.TokenHash); err != nil {
						t.Fatal(err)
					}
				case "steer":
					f.app.agentMCP.mu.Lock()
					f.app.agentMCP.grants[tokenHash(f.m.config.Token)].pauseForSteer("foreign-input")
					f.app.agentMCP.mu.Unlock()
				case "canceled":
					cancel()
				}
				return approvalInput{Allow: true}
			}
			if state == "canceled" {
				done := startAdminCall(ctx, f, "library.mcp.create", args)
				_ = waitAdminApproval(t, f)
				cancel()
				if result := awaitAdminCall(t, done); result.err == nil {
					t.Fatal("取消请求仍写入")
				}
			} else if _, err := f.execute(t, "library.mcp.create", args, decide, false); err == nil {
				t.Fatal("失效授权仍写入")
			}
			assertAdminLibraryCounts(t, f, 0, 0)
		})
	}
}

func TestAdminLibraryDiscoveryPaginationAndOrdinaryMember(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	for _, name := range []string{"Alpha", "Beta", "Gamma"} {
		saveLibraryMCP(t, f.service.Store, name)
	}
	saveLibrarySkill(t, f.service.Store)
	value, err := f.call(t.Context(), "library.mcp.list", map[string]any{"offset": 1, "limit": 1})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(value)
	var page struct {
		Items      []library.Summary
		Total      int
		NextOffset int `json:"next_offset"`
	}
	if err := json.Unmarshal(body, &page); err != nil || len(page.Items) != 1 || page.Items[0].Name != "Beta" || page.Total != 3 || page.NextOffset != 2 {
		t.Fatalf("资源分页错误：%s %v", body, err)
	}
	caps, err := f.app.codeModeCapabilities(f.grant)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, capability := range caps {
		if strings.HasPrefix(capability.ID, "admin.settings.library.mcp.") {
			count++
		}
	}
	if count != 5 {
		t.Fatalf("管理能力不完整：%d", count)
	}
	f.app.restrictAgentMCPWrites(f.m.config, f.grant.turn)
	caps, err = f.app.codeModeCapabilities(f.grant)
	if err != nil {
		t.Fatal(err)
	}
	for _, capability := range caps {
		if strings.HasPrefix(capability.ID, "admin.settings.library.mcp.") && capability.Access != "read" {
			t.Fatal("计划模式发现了写能力")
		}
	}
	if _, err := f.call(t.Context(), "library.mcp.create", adminLibraryCreateArguments("plan-direct", "No", "https://example.test/mcp")); err == nil {
		t.Fatal("计划模式直接调用仍可写入")
	}
	if _, err := f.call(t.Context(), "library.mcp.list", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	other := testUser(t, f.service.Store, "ordinary-library-member")
	_, identity, err := f.service.Store.login(other.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	grant := f.grant
	grant.identity, grant.token = identity, ""
	if len(f.app.adminCodeModeCapabilities(grant)) != 0 {
		t.Fatal("普通成员发现了资源库管理")
	}
}
