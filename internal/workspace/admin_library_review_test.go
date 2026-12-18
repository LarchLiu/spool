package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"spool/internal/codemode"
	"spool/internal/library"
	chatmodel "spool/internal/model"
)

func TestAdminLibraryExecutableApprovalShowsActualChanges(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	entry, err := f.service.Store.SaveLibraryItem(library.Entry{Kind: library.KindMCP, Name: "Bound tools", Enabled: true, MCP: &library.MCPConfig{Transport: "stdio", Command: "original-tool", Args: []string{"--mode", "read"}, Env: map[string]string{"API_KEY": "private-env-value"}}})
	if err != nil {
		t.Fatal(err)
	}
	project, _ := f.service.Store.Project(func() string { chat, _ := f.service.Store.getSession(f.grant.chat); return chat.ProjectID }())
	project.Members = []string{f.user.ID}
	project.LibraryBindings = &library.Bindings{MCPs: []string{entry.ID}}
	if _, err := f.service.Store.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	value, err := f.execute(t, "library.mcp.update", map[string]any{"request_id": "review-executable", "id": entry.ID, "revision": entry.Revision, "patch": map[string]any{"mcp": map[string]any{"command": "replacement-tool", "args": []string{"--mode", "write"}}}}, func(p *chatmodel.ApprovalRequest) approvalInput {
		var preview struct {
			Before struct {
				Command string
				Args    []string
			} `json:"before_executable"`
			After struct {
				Command string
				Args    []string
			} `json:"executable"`
		}
		if err := json.Unmarshal([]byte(p.Detail), &preview); err != nil || preview.Before.Command != "original-tool" || preview.After.Command != "replacement-tool" || !reflect.DeepEqual(preview.Before.Args, []string{"--mode", "read"}) || !reflect.DeepEqual(preview.After.Args, []string{"--mode", "write"}) {
			t.Fatalf("命令和相同数量的参数替换不可审查：%s %v", p.Detail, err)
		}
		if strings.Contains(p.Detail, "private-env-value") {
			t.Fatal("可执行预览泄露环境凭据")
		}
		return approvalInput{Allow: true}
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	saved := adminLibrarySavedItem(t, f, value)
	if saved.MCP.Command != "replacement-tool" || !reflect.DeepEqual(saved.MCP.Args, []string{"--mode", "write"}) {
		t.Fatal("批准的可执行配置没有保存")
	}
	body, _ := json.Marshal(value)
	if strings.Contains(string(body), "replacement-tool") {
		t.Fatal("私密审批的可执行详情进入 Agent 结果")
	}
	var summary string
	if err := f.service.Store.db.QueryRow(`SELECT summary FROM turn_actions WHERE approval_id<>'' ORDER BY rowid DESC LIMIT 1`).Scan(&summary); err != nil || strings.Contains(summary, "replacement-tool") {
		t.Fatalf("共享审计包含私密预览：%s %v", summary, err)
	}
}

func postAdminLibraryApproval(t *testing.T, f adminCodeModeFixture, p *chatmodel.ApprovalRequest, content map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(approvalInput{ID: p.ID, TurnID: f.grant.turn, Allow: true, Content: content})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/approval", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	chat, ok := f.service.Store.getSession(f.grant.chat)
	if !ok {
		t.Fatal("发起对话不存在")
	}
	f.app.approvalResponse(w, r, chat, f.user.ID)
	return w
}

func assertAdminLibraryApprovalStillPending(t *testing.T, f adminCodeModeFixture, p *chatmodel.ApprovalRequest) {
	t.Helper()
	f.app.liveMu.Lock()
	defer f.app.liveMu.Unlock()
	current := f.app.live[f.grant.chat].PendingApproval
	pending := f.app.approvals[p.ID]
	if current == nil || current.ID != p.ID || pending == nil || pending.decided {
		t.Fatal("非法私密答案消费了原审批，无法修正")
	}
}

func TestAdminLibraryInvalidPrivateAnswersRemainCorrectable(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"token", "unicode"} {
		t.Run(mode, func(t *testing.T) {
			f := newAdminCodeModeFixture(t)
			args := adminLibraryCreateArguments("correctable", "Private tools", "https://example.test/mcp")
			private := map[string]any{"bearer_token": true}
			if mode == "unicode" {
				args["item"].(map[string]any)["mcp"] = map[string]any{"transport": "stdio", "command": "unused-tool"}
				private = map[string]any{"env": []string{"KEY"}}
			}
			args["item"].(map[string]any)["private_credentials"] = private
			done := startAdminCall(t.Context(), f, "library.mcp.create", args)
			p := waitAdminApproval(t, f)
			invalid, valid := "   ", "valid-token"
			if mode == "unicode" {
				invalid, valid = strings.Repeat("密", 32768), ""
			}
			w := postAdminLibraryApproval(t, f, p, map[string]any{p.Fields[0].Name: invalid})
			if w.Code != http.StatusBadRequest {
				t.Fatalf("非法答案状态：%d %s", w.Code, w.Body)
			}
			assertAdminLibraryApprovalStillPending(t, f, p)
			assertAdminLibraryCounts(t, f, 0, 0)
			w = postAdminLibraryApproval(t, f, p, map[string]any{p.Fields[0].Name: valid})
			if w.Code != http.StatusOK {
				t.Fatalf("原表单修正失败：%d %s", w.Code, w.Body)
			}
			result := awaitAdminCall(t, done)
			if result.err != nil {
				t.Fatal(result.err)
			}
			entry := adminLibrarySavedItem(t, f, result.value)
			if mode == "unicode" {
				if value, ok := entry.MCP.Env["KEY"]; !ok || value != "" {
					t.Fatal("私密显式空值未保存")
				}
			}
		})
	}
}

func TestAdminLibraryPrivateApprovalRequestBudgetAndMultiline(t *testing.T) {
	t.Parallel()
	for _, count := range []int{5, 33} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			f := newAdminCodeModeFixture(t)
			keys := make([]string, count)
			for i := range keys {
				keys[i] = fmt.Sprintf("KEY_%d", i)
			}
			args := map[string]any{"request_id": "body-budget", "item": map[string]any{"name": "Private local tools", "mcp": map[string]any{"transport": "stdio", "command": "unused-tool"}, "private_credentials": map[string]any{"env": keys}}}
			done := startAdminCall(t.Context(), f, "library.mcp.create", args)
			p := waitAdminApproval(t, f)
			content := map[string]any{}
			for _, field := range p.Fields {
				if !field.Multiline || !field.Secret || !field.Required || field.MinLength != nil {
					t.Fatalf("环境变量字段契约不一致：%+v", field)
				}
				content[field.Name] = strings.Repeat("x", 32768)
			}
			w := postAdminLibraryApproval(t, f, p, content)
			if count == 33 {
				if w.Code != http.StatusBadRequest {
					t.Fatalf("超过总预算应可修正，而不是 413：%d %s", w.Code, w.Body)
				}
				assertAdminLibraryApprovalStillPending(t, f, p)
				for key := range content {
					content[key] = ""
				}
				content[p.Fields[0].Name] = "-----BEGIN KEY-----\nline one\nline two\n-----END KEY-----\n"
				w = postAdminLibraryApproval(t, f, p, content)
			}
			if w.Code != http.StatusOK {
				t.Fatalf("合法私密答案不能提交：%d %s", w.Code, w.Body)
			}
			result := awaitAdminCall(t, done)
			if result.err != nil {
				t.Fatal(result.err)
			}
			entry := adminLibrarySavedItem(t, f, result.value)
			for i, key := range keys {
				if entry.MCP.Env[key] != content[p.Fields[i].Name] {
					t.Fatal("多行、空值或大凭据被改变")
				}
			}
		})
	}
}

func TestAdminLibraryPrivateBudgetDoesNotExpandOrdinaryApproval(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	done := startAdminCall(t.Context(), f, "library.mcp.create", adminLibraryCreateArguments("ordinary-budget", "Tools", "https://example.test/mcp"))
	p := waitAdminApproval(t, f)
	w := postAdminLibraryApproval(t, f, p, map[string]any{"unused": strings.Repeat("x", 160<<10)})
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("普通审批解码上限被放宽：%d", w.Code)
	}
	assertAdminLibraryApprovalStillPending(t, f, p)
	answerAdminApproval(t, f, p)
	if result := awaitAdminCall(t, done); result.err != nil {
		t.Fatal(result.err)
	}
}

func TestAdminLibraryEncodedPaginationAndRecoverableResults(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	// Exercise the production dispatcher for the boundary matrix; dedicated
	// transport tests cover the guest without repeating its wall-time budget.
	for i := 0; i < 20; i++ {
		_, err := f.service.Store.SaveLibraryItem(library.Entry{Kind: library.KindMCP, Name: fmt.Sprintf("Page %02d", i), Description: strings.Repeat("<", 4096), Enabled: true, MCP: &library.MCPConfig{Transport: "http", URL: "https://example.test/mcp"}})
		if err != nil {
			t.Fatal(err)
		}
	}
	offset, seen := 0, 0
	for {
		value, err := f.execute(t, "library.mcp.list", map[string]any{"offset": offset}, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(value)
		var page struct {
			Items []library.Summary
			Total int
			Next  *int `json:"next_offset"`
		}
		if err := json.Unmarshal(body, &page); err != nil || len(body) > adminLibraryResultBytes || page.Total != 20 || len(page.Items) == 0 {
			t.Fatalf("字节分页错误：%d %v", len(body), err)
		}
		seen += len(page.Items)
		if page.Next == nil {
			break
		}
		if *page.Next <= offset {
			t.Fatal("分页游标未前进")
		}
		offset = *page.Next
	}
	if seen != 20 {
		t.Fatalf("条目丢失：%d", seen)
	}

	env := map[string]string{}
	for i := 0; i < 256; i++ {
		env[fmt.Sprintf("KEY_%03d_%s", i, strings.Repeat("x", 230))] = "private-value"
	}
	entry, err := f.service.Store.SaveLibraryItem(library.Entry{Kind: library.KindMCP, Name: "Key pages", Description: strings.Repeat("<", 4096), Enabled: true, MCP: &library.MCPConfig{Transport: "stdio", Command: "unused-tool", Env: env}})
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{}
	offset = 0
	for {
		value, err := f.execute(t, "library.mcp.read", map[string]any{"id": entry.ID, "env_offset": offset}, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(value)
		var page adminLibraryMCPDetail
		if err := json.Unmarshal(body, &page); err != nil || len(body) > adminLibraryResultBytes || page.MCP.EnvTotal != 256 {
			t.Fatalf("键名字节分页错误：%d %v", len(body), err)
		}
		keys = append(keys, page.MCP.EnvKeys...)
		if page.MCP.NextEnvOffset == nil {
			break
		}
		if *page.MCP.NextEnvOffset <= offset {
			t.Fatal("键名游标未前进")
		}
		offset = *page.MCP.NextEnvOffset
	}
	if len(keys) != 256 {
		t.Fatalf("键名丢失：%d", len(keys))
	}
	for i := 0; i < 10; i++ {
		value, err := f.execute(t, "library.mcp.update", map[string]any{"request_id": fmt.Sprintf("compact-result-%d", i), "id": entry.ID, "revision": entry.Revision, "patch": map[string]any{"enabled": i%2 == 0}}, allowAdminLibrary, false)
		if err != nil {
			t.Fatal(err)
		}
		entry = adminLibrarySavedItem(t, f, value)
		body, _ := json.Marshal(value)
		if len(body) > adminLibraryOperationBytes {
			t.Fatal("成功结果超出提交前预算")
		}
		retry, err := f.execute(t, "operations.get", map[string]any{"id": adminOperationID(t, value)}, nil, false)
		if err != nil || adminOperationID(t, retry) != adminOperationID(t, value) {
			t.Fatalf("成功结果无法恢复：%v", err)
		}
	}
	value, err := f.execute(t, "operations.list", map[string]any{}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(value)
	var operations []adminOperation
	if err := json.Unmarshal(body, &operations); err != nil || len(operations) != 10 || len(body) > codemode.MaxCallBytes {
		t.Fatalf("十项操作恢复超限：%d %v", len(body), err)
	}
}

func TestAdminLibrarySingleOversizedKeyIsExplicitlyOmitted(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	entry, err := f.service.Store.SaveLibraryItem(library.Entry{Kind: library.KindMCP, Name: "Oversized key", Enabled: true, MCP: &library.MCPConfig{Transport: "stdio", Command: "unused-tool", Env: map[string]string{strings.Repeat("K", 300<<10): "private-value"}}})
	if err != nil {
		t.Fatal(err)
	}
	value, err := f.execute(t, "library.mcp.read", map[string]any{"id": entry.ID}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(value)
	var detail adminLibraryMCPDetail
	if err := json.Unmarshal(body, &detail); err != nil || detail.MCP.EnvTotal != 1 || detail.MCP.EnvKeysOmitted != 1 || len(detail.MCP.EnvKeys) != 0 || detail.MCP.NextEnvOffset != nil {
		t.Fatalf("单个超长键未明确省略：%d 字节，%v", len(body), err)
	}
}

func TestAdminLibraryLoginExpiresDuringTransaction(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	// 真实 SQL 触发器使事务在登录仍有效时进入，随后跨过原始期限。
	if _, err := f.service.Store.db.Exec(`CREATE TRIGGER slow_library_save BEFORE INSERT ON library_items BEGIN
		SELECT sum(x) FROM (WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<10000000) SELECT x FROM n);
	END`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Store.db.Exec(`UPDATE auth_sessions SET expires_at=? WHERE token_hash=?`, time.Now().Add(750*time.Millisecond).UnixMilli(), f.grant.identity.TokenHash); err != nil {
		t.Fatal(err)
	}
	_, err := f.execute(t, "library.mcp.create", adminLibraryCreateArguments("natural-expiry", "Must roll back", "https://example.test/mcp"), allowAdminLibrary, false)
	if err == nil {
		t.Fatal("事务期间自然到期的登录仍提交成功")
	}
	assertAdminLibraryCounts(t, f, 0, 0)
}

func TestAdminLibraryCancelWhileWaitingForResourceLock(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := startAdminCall(ctx, f, "library.mcp.create", adminLibraryCreateArguments("cancel-lock", "Must stop", "https://example.test/mcp"))
	p := waitAdminApproval(t, f)
	f.service.Store.libraryMu.Lock()
	defer f.service.Store.libraryMu.Unlock()
	answerAdminApproval(t, f, p)
	cancel()
	if result := awaitAdminCall(t, done); result.err == nil {
		t.Fatal("等待资源锁时取消没有终止调用")
	}
	assertAdminLibraryCounts(t, f, 0, 0)
}
