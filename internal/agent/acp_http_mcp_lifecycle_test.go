package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

func acpHTTPEchoServer(t *testing.T, observe func(*http.Request)) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Method string `json:"method"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			w.WriteHeader(400)
			return
		}
		if observe != nil {
			observe(r)
		}
		w.Header().Set("Content-Type", "application/json")
		result := map[string]any{"protocolVersion": "2025-03-26", "serverInfo": map[string]string{"name": "fixture", "version": "1"}, "capabilities": map[string]any{}}
		if request.Method == "tools/call" {
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "HTTP reply " + r.Header.Get("x-Arbitrary-Credential") + " tail"}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
	}))
	t.Cleanup(server.Close)
	return server
}

func TestACPHTTPLibraryActualConfigAndRevisionBindMultipleServers(t *testing.T) {
	var mu sync.Mutex
	var credentials []string
	server := acpHTTPEchoServer(t, func(request *http.Request) {
		mu.Lock()
		credentials = append(credentials, request.Header.Get("x-Arbitrary-Credential"))
		mu.Unlock()
		if request.Header.Get("Authorization") != "" {
			t.Error("第三方连接被注入宿主 Authorization")
		}
	})
	request, profile := acpHTTPFixture(t)
	first := acpHTTPEntry(server.URL+"/first", "first-private")
	second := acpHTTPEntry(server.URL+"/second", "second-private")
	request.Library = library.Runtime{Revision: "same-revision", MCPs: []library.Entry{first, second}}
	runner := acpTestRunner(t, profile)
	if err := runner.SetChatHooks(request.ChatID, ACPChatHooks{OnEvent: func(context.Context, ACPChatEvent) error { return nil }}); err != nil {
		t.Fatal(err)
	}
	result, _ := runACPFixture(t, runner, request)
	request.NativeSessionID = result.SessionID
	request.TurnID = chatmodel.NewID()
	previous := currentACPProcess(t, runner, request.ChatID)
	first.MCP = &library.MCPConfig{Transport: "http", URL: server.URL + "/changed", Headers: map[string]string{"x-Arbitrary-Credential": "rotated-private"}}
	request.Library.MCPs = []library.Entry{first, second}
	result, _ = runACPFixture(t, runner, request)
	select {
	case <-previous.done:
	default:
		t.Fatal("实际配置改变没有等待旧连接退出")
	}
	if result.SessionID != request.NativeSessionID || strings.Contains(result.Text, "private") {
		t.Fatal("恢复身份或脱敏丢失", result.Text)
	}
	previous = currentACPProcess(t, runner, request.ChatID)
	request.Library.Revision = "new-revision"
	request.TurnID = chatmodel.NewID()
	_, _ = runACPFixture(t, runner, request)
	select {
	case <-previous.done:
	default:
		t.Fatal("仅资源 Revision 变化未重建")
	}
	counts := map[string]int{}
	for _, call := range acpHTTPRequests(t, request.WorkingDirectory) {
		counts[call.Method]++
	}
	if counts["initialize"] != 3 || counts["session/new"] != 1 || counts["session/resume"] != 2 {
		t.Fatal(counts)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(credentials) != 12 || credentials[0] != "first-private" || credentials[1] != "second-private" || credentials[4] != "rotated-private" || credentials[8] != "rotated-private" {
		t.Fatal("多个第三方 MCP 未保持独立配置")
	}
}

func TestACPHTTPLibraryBackgroundSplitSecretAndStopProtection(t *testing.T) {
	server := acpHTTPEchoServer(t, nil)
	request, profile := acpHTTPFixture(t, "SPOOL_TEST_HTTP_MCP_BACKGROUND=1")
	const secret = "background-private-credential"
	request.Library = library.Runtime{MCPs: []library.Entry{acpHTTPEntry(server.URL, secret)}}
	runner := acpTestRunner(t, profile)
	var log acpObservedLog
	continued := make(chan struct{}, 1)
	if err := runner.SetChatHooks(request.ChatID, ACPChatHooks{OnEvent: func(ctx context.Context, event ACPChatEvent) error {
		_ = log.emit(ctx, event)
		if event.Event.Type == "delta" && event.Event.Part != nil && strings.Contains(event.Event.Part.Text, "tail") {
			select {
			case continued <- struct{}{}:
			default:
			}
		}
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	result, _ := runACPFixture(t, runner, request)
	if strings.Contains(result.Text, "background-") || !strings.Contains(result.Text, "[redacted]") {
		t.Fatal("前台结束没有遮盖秘密前缀", result.Text)
	}
	if err := os.WriteFile(filepath.Join(request.WorkingDirectory, "http-mcp-background-release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-continued:
	case <-time.After(3 * time.Second):
		t.Fatal("回合结束后的后台秘密后缀未到达")
	}
	for _, event := range log.snapshot() {
		if event.Event.Part == nil {
			continue
		}
		if strings.Contains(event.Event.Part.Text, "private") || strings.Contains(event.Event.Part.Text, "credential") || strings.Contains(event.Event.Part.Text, "background-") {
			t.Fatal("后台边界重置了完整连接脱敏集", event.Event.Part.Text)
		}
	}
	process := currentACPProcess(t, runner, request.ChatID)
	runner.Stop(request.ChatID)
	select {
	case <-process.done:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop 没有完成 owned 进程清理")
	}
	runner.mu.Lock()
	protected := slices.Clone(runner.protectedChats[request.ChatID])
	runner.mu.Unlock()
	if !slices.Contains(protected, secret) {
		t.Fatal("Stop 丢弃已知旧凭据")
	}
	if err := runner.Close(); err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	retained := runner.protectedChats
	runner.mu.Unlock()
	if retained != nil {
		t.Fatal("Close 没释放私有脱敏历史")
	}
}

func TestACPHTTPLibraryEmptySelectionClearsWithoutPrepare(t *testing.T) {
	server := acpHTTPEchoServer(t, nil)
	request, profile := acpHTTPFixture(t)
	request.Library = library.Runtime{MCPs: []library.Entry{acpHTTPEntry(server.URL, "old-private")}}
	runner := acpTestRunner(t, profile)
	if err := runner.SetChatHooks(request.ChatID, ACPChatHooks{OnEvent: func(context.Context, ACPChatEvent) error { return nil }}); err != nil {
		t.Fatal(err)
	}
	result, _ := runACPFixture(t, runner, request)
	request.NativeSessionID = result.SessionID
	request.TurnID = chatmodel.NewID()
	process := currentACPProcess(t, runner, request.ChatID)
	runner.Stop(request.ChatID)
	select {
	case <-process.done:
	case <-time.After(3 * time.Second):
		t.Fatal("旧连接没有停止")
	}
	request.Library = library.Runtime{}
	result, _ = runACPFixture(t, runner, request)
	if result.SessionID != request.NativeSessionID || result.Text != "" {
		t.Fatal("空选择未清除旧第三方 MCP", result)
	}
	loads := 0
	for _, call := range acpHTTPRequests(t, request.WorkingDirectory) {
		if call.Method == "session/load" {
			loads++
			var params map[string]json.RawMessage
			_ = json.Unmarshal(call.Params, &params)
			if string(params["mcpServers"]) != "[]" {
				t.Fatal("空选择未显式 load 清除", string(call.Params))
			}
		}
		if call.Method == "session/resume" {
			t.Fatal("空选择省略了旧 MCP 配置")
		}
	}
	if loads != 1 {
		t.Fatal("未恢复原有会话", loads)
	}
}

func TestACPHTTPLibraryInitializeAndHTTPDiagnosticsProtectCredentials(t *testing.T) {
	for _, initialize := range []bool{true, false} {
		t.Run(fmt.Sprintf("initialize=%v", initialize), func(t *testing.T) {
			const secret = "arbitrary-header-private"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = fmt.Fprint(w, "private MCP failure "+r.Header.Get("x-Arbitrary-Credential"))
			}))
			t.Cleanup(server.Close)
			var extra []string
			if initialize {
				// 此环境键不匹配敏感键规则，只能由 Library 的完整保护集遮盖。
				extra = []string{"SPOOL_TEST_HTTP_MCP_INIT_VALUE=" + secret}
			}
			request, profile := acpHTTPFixture(t, extra...)
			request.Library = library.Runtime{MCPs: []library.Entry{acpHTTPEntry(server.URL, secret)}}
			runner := acpTestRunner(t, profile)
			_, err := runner.Run(t.Context(), request, nil)
			if err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "[redacted]") {
				t.Fatal("initialize/HTTP 私人诊断未脱敏", err)
			}
			for _, call := range acpHTTPRequests(t, request.WorkingDirectory) {
				if call.Method == "session/prompt" {
					t.Fatal("MCP 失败仍发送模型 prompt")
				}
			}
		})
	}
}

func TestACPHTTPLibraryProtectionBoundRefusesWithoutEviction(t *testing.T) {
	request, profile := acpHTTPFixture(t)
	runner := acpTestRunner(t, profile)
	previous := make([]string, 4096)
	for i := range previous {
		previous[i] = fmt.Sprintf("previous-private-%d", i)
	}
	runner.mu.Lock()
	runner.protectedChats = map[string][]string{request.ChatID: slices.Clone(previous)}
	runner.mu.Unlock()
	request.Library = library.Runtime{MCPs: []library.Entry{acpHTTPEntry("http://127.0.0.1:1/mcp", "current-private")}}
	if _, err := runner.Run(t.Context(), request, nil); err == nil || !strings.Contains(err.Error(), "redaction history") {
		t.Fatal("私有历史超限未明确拒绝", err)
	}
	runner.mu.Lock()
	got := slices.Clone(runner.protectedChats[request.ChatID])
	runner.mu.Unlock()
	if !slices.Equal(got, previous) {
		t.Fatal("为继续恢复淘汰了旧凭据")
	}
	if _, err := os.Stat(filepath.Join(request.WorkingDirectory, "http-mcp-requests.jsonl")); !os.IsNotExist(err) {
		t.Fatal("超限仍启动连接或发送 prompt", err)
	}
}
