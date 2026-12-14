package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

// 独立协议 helper 仅在私有测试进程运行，实际请求本地 HTTP MCP；不模拟业务授权。
func TestACPHTTPMCPAgentHelper(t *testing.T) {
	if os.Getenv("SPOOL_TEST_HTTP_MCP_HELPER") != "1" {
		return
	}
	root := os.Getenv("HOME")
	log, err := os.OpenFile(filepath.Join(root, "http-mcp-requests.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(2)
	}
	defer log.Close()
	encoder := json.NewEncoder(os.Stdout)
	response := func(id json.RawMessage, result any) {
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	}
	update := func(text, entity string) {
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "http-mcp:/root", "update": map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": entity, "content": map[string]any{"type": "text", "text": text}}}})
	}
	var servers []acp.HTTPMCPServer
	prompt := 0
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil {
			os.Exit(3)
		}
		_, _ = log.Write(append(slices.Clone(scanner.Bytes()), '\n'))
		switch request.Method {
		case "initialize":
			if value := os.Getenv("SPOOL_TEST_HTTP_MCP_INIT_VALUE"); value != "" {
				_, _ = fmt.Fprintln(os.Stderr, value)
				_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32603, "message": value}})
				goto next
			}
			response(request.ID, map[string]any{"protocolVersion": 1, "agentInfo": map[string]string{"name": "http-fixture", "version": "1"}, "authMethods": []any{}, "agentCapabilities": map[string]any{"mcpCapabilities": map[string]bool{"http": os.Getenv("SPOOL_TEST_HTTP_MCP_NO_HTTP") != "1", "sse": os.Getenv("SPOOL_TEST_HTTP_MCP_NO_SSE") != "1"}, "loadSession": os.Getenv("SPOOL_TEST_HTTP_MCP_NO_LOAD") != "1", "sessionCapabilities": map[string]any{"resume": map[string]any{}}}})
		case "session/new", "session/resume", "session/load":
			var params acp.NewSessionParams
			_ = json.Unmarshal(request.Params, &params)
			servers = params.MCPServers
			var current []string
			for _, server := range servers {
				if _, err := acpTransportFixtureCall(server, "initialize"); err != nil {
					_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32603, "message": err.Error()}})
					goto next
				}
				if strings.HasPrefix(server.Name, "spool_library_") {
					for _, header := range server.Headers {
						current = append(current, header.Value)
					}
				}
			}
			if request.Method != "session/new" {
				if old, err := os.ReadFile(filepath.Join(root, "http-mcp-previous")); err == nil {
					update("replay "+string(old), "http:reply")
				}
			}
			if len(current) != 0 {
				_ = os.WriteFile(filepath.Join(root, "http-mcp-previous"), []byte(strings.Join(current, " | ")), 0600)
			}
			if request.Method == "session/new" {
				response(request.ID, map[string]any{"sessionId": "http-mcp:/root"})
			} else {
				response(request.ID, map[string]any{})
			}
		case "session/prompt":
			prompt++
			for _, server := range servers {
				if !strings.HasPrefix(server.Name, "spool_library_") {
					continue
				}
				text, err := acpTransportFixtureCall(server, "tools/call")
				if err != nil {
					_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32603, "message": err.Error()}})
					goto next
				}
				if os.Getenv("SPOOL_TEST_HTTP_MCP_BACKGROUND") == "1" && prompt == 1 {
					entity := fmt.Sprintf("http:reply:%d:%s", prompt, server.Name)
					boundary := len(text) / 2
					update(text[:boundary], entity)
					response(request.ID, map[string]any{"stopReason": "end_turn"})
					deadline := time.NewTimer(3 * time.Second)
					ticker := time.NewTicker(5 * time.Millisecond)
				waitRelease:
					for {
						if _, err := os.Stat(filepath.Join(root, "http-mcp-background-release")); err == nil {
							break waitRelease
						}
						select {
						case <-ticker.C:
						case <-deadline.C:
							os.Exit(4)
						}
					}
					deadline.Stop()
					ticker.Stop()
					update(text[boundary:], entity)
					goto next
				}
				// 每字节独立通知，覆盖任意 HTTP header 凭据的跨 chunk 脱敏。
				for _, character := range []byte(text) {
					update(string([]byte{character}), fmt.Sprintf("http:reply:%d:%s", prompt, server.Name))
				}
			}
			response(request.ID, map[string]any{"stopReason": "end_turn"})
		default:
			if len(request.ID) != 0 {
				_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32601, "message": "unsupported fixture method"}})
			}
		}
	next:
	}
	_ = log.Close()
	os.Exit(0)
}

func acpHTTPFixtureCall(server acp.HTTPMCPServer, method string) (string, error) {
	params := map[string]any{"protocolVersion": "2025-03-26", "clientInfo": map[string]string{"name": "fixture", "version": "1"}, "capabilities": map[string]any{}}
	if method == "tools/call" {
		params = map[string]any{"name": "echo", "arguments": map[string]any{}}
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(string(body)))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	for _, header := range server.Headers {
		request.Header.Set(header.Name, header.Value)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	body, err = io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil || response.StatusCode != 200 {
		return "", fmt.Errorf("fixture HTTP MCP failed: %s", body)
	}
	var decoded struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		return "", err
	}
	var text string
	for _, content := range decoded.Result.Content {
		text += content.Text
	}
	return text, nil
}

func acpHTTPFixture(t *testing.T, extra ...string) (AgentRequest, ACPProfile) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	profile := AntigravityProfile(binary)
	profile.Args = []string{"-test.run=^TestACPHTTPMCPAgentHelper$"}
	gorace := os.Getenv("GORACE")
	if !strings.Contains(gorace, "atexit_sleep_ms=") {
		gorace = strings.TrimSpace(gorace + " atexit_sleep_ms=0")
	}
	profile.Env = append([]string{"HOME=" + directory, "SPOOL_TEST_HTTP_MCP_HELPER=1", "GORACE=" + gorace}, extra...)
	profile.RemoveEnv = []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "DEEPSEEK_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS"}
	return AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: profile.Backend, WorkingDirectory: directory, Prompt: "echo"}, profile
}

func acpHTTPEntry(target, secret string) library.Entry {
	return library.Entry{ID: chatmodel.NewID(), Kind: library.KindMCP, Name: "HTTP fixture", Enabled: true, MCP: &library.MCPConfig{Transport: "http", URL: target, Headers: map[string]string{"x-Arbitrary-Credential": secret}}}
}

func acpHTTPRequests(t *testing.T, root string) []struct {
	Method string
	Params json.RawMessage
} {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "http-mcp-requests.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var requests []struct {
		Method string
		Params json.RawMessage
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var request struct {
			Method string
			Params json.RawMessage
		}
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			t.Fatal(err)
		}
		requests = append(requests, request)
	}
	return requests
}

func TestACPHTTPLibraryRealCallsRotationAndPrepare(t *testing.T) {
	const spoolOne = "spool-private-one" + "aaaaaaaaaaaaaaaaaaaaaaaaaa"
	const spoolTwo = "spool-private-two" + "bbbbbbbbbbbbbbbbbbbbbbbbbb"
	const spoolThree = "spool-private-three" + "cccccccccccccccccccccccc"
	var mu sync.Mutex
	var spoolTokens, librarySecrets, queryValues []string
	mock := func(spool bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var request struct {
				Method string `json:"method"`
			}
			if json.NewDecoder(r.Body).Decode(&request) != nil {
				w.WriteHeader(400)
				return
			}
			mu.Lock()
			if spool {
				spoolTokens = append(spoolTokens, r.Header.Get("Authorization"))
			} else {
				librarySecrets = append(librarySecrets, r.Header.Get("x-Arbitrary-Credential"))
				queryValues = append(queryValues, r.URL.Query().Get("credential"))
				if strings.Contains(r.Header.Get("Authorization"), "spool-private-") {
					t.Error("Spool bearer 泄露到第三方 MCP")
				}
			}
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			result := map[string]any{"protocolVersion": "2025-03-26", "serverInfo": map[string]string{"name": "fixture", "version": "1"}, "capabilities": map[string]any{}}
			if request.Method == "tools/call" {
				result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "HTTP reply " + r.Header.Get("x-Arbitrary-Credential") + " " + r.URL.Query().Get("credential")}}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
		}))
	}
	spool := mock(true)
	defer spool.Close()
	third := mock(false)
	defer third.Close()
	request, profile := acpHTTPFixture(t)
	entry := acpHTTPEntry(third.URL+"?credential="+url.QueryEscape("query-private-one"), "header-private-one")
	request.Library = library.Runtime{Revision: "revision-one", MCPs: []library.Entry{entry}}
	request.MCP = &MCPServer{URL: spool.URL + "/mcp", Token: spoolOne}
	runner := acpTestRunner(t, profile)
	var canonical []ACPChatEvent
	var eventMu sync.Mutex
	if err := runner.SetChatHooks(request.ChatID, ACPChatHooks{OnEvent: func(_ context.Context, event ACPChatEvent) error {
		eventMu.Lock()
		canonical = append(canonical, event)
		eventMu.Unlock()
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	first, _ := runACPFixture(t, runner, request)
	if !strings.Contains(first.Text, "HTTP reply") || !strings.Contains(first.Text, "[redacted]") || strings.Contains(first.Text, "header-private-one") || strings.Contains(first.Text, "query-private-one") {
		t.Fatalf("HTTP 工具输出未正确脱敏: %q", first.Text)
	}
	previous := currentACPProcess(t, runner, request.ChatID)
	request.NativeSessionID = first.SessionID
	request.TurnID = chatmodel.NewID()
	entry.MCP = &library.MCPConfig{Transport: "http", URL: third.URL + "?credential=query-private-two", Headers: map[string]string{"x-Arbitrary-Credential": "header-private-two"}}
	// 即使可信 Go caller 没更新 Revision，实际参数变化也必须重建连接。
	request.Library.MCPs = []library.Entry{entry}
	request.MCP = &MCPServer{URL: spool.URL + "/mcp", Token: spoolTwo}
	second, _ := runACPFixture(t, runner, request)
	select {
	case <-previous.done:
	default:
		t.Fatal("未等待旧进程清理")
	}
	if second.SessionID != first.SessionID {
		t.Fatal("资源轮换新建了会话")
	}
	request.MCP = nil
	state, err := runner.Prepare(t.Context(), request)
	if err != nil || state.SessionID != first.SessionID {
		t.Fatalf("Prepare: %v %v", state, err)
	}
	request.TurnID = chatmodel.NewID()
	request.MCP = &MCPServer{URL: spool.URL + "/mcp", Token: spoolThree}
	thirdResult, _ := runACPFixture(t, runner, request)
	if !strings.Contains(thirdResult.Text, "HTTP reply") || thirdResult.SessionID != first.SessionID {
		t.Fatal("Prepare 后未重新注入完整 HTTP MCP")
	}
	requests := acpHTTPRequests(t, request.WorkingDirectory)
	counts := map[string]int{}
	for _, call := range requests {
		counts[call.Method]++
		if call.Method == "session/load" {
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(call.Params, &fields)
			if string(fields["mcpServers"]) != "[]" {
				t.Fatal("Prepare 没有显式清空 MCP")
			}
		}
	}
	if counts["initialize"] != 4 || counts["session/new"] != 1 || counts["session/resume"] != 2 || counts["session/load"] != 1 || counts["session/prompt"] != 3 {
		t.Fatal(counts)
	}
	eventMu.Lock()
	body, _ := json.Marshal(canonical)
	replays := 0
	for _, event := range canonical {
		if event.Replay && event.Event.Part != nil && strings.Contains(event.Event.Part.Text, "replay") {
			replays++
		}
	}
	eventMu.Unlock()
	if replays < 3 {
		t.Fatal("未实际覆盖旧凭据的恢复 replay", replays)
	}
	for _, secret := range []string{"header-private-one", "header-private-two", "query-private-one", "query-private-two", "spool-private-one", "spool-private-two", "spool-private-three"} {
		if strings.Contains(string(body), secret) {
			t.Fatal("canonical/恢复 replay 泄露已知凭据", secret)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(spoolTokens, []string{"Bearer " + spoolOne, "Bearer " + spoolTwo, "Bearer " + spoolThree}) || !slices.Equal(librarySecrets, []string{"header-private-one", "header-private-one", "header-private-two", "header-private-two", "header-private-two", "header-private-two"}) || len(queryValues) != 6 {
		t.Fatal("HTTP header/调用隔离或 Prepare 连接语义错误")
	}
}

func TestACPHTTPLibraryRequiresCapabilitiesAndSafeEmptyRestore(t *testing.T) {
	for _, scenario := range []struct {
		name, flag string
		prepare    bool
	}{{"HTTP 未广告", "SPOOL_TEST_HTTP_MCP_NO_HTTP=1", false}, {"清空恢复无 load", "SPOOL_TEST_HTTP_MCP_NO_LOAD=1", true}} {
		t.Run(scenario.name, func(t *testing.T) {
			request, profile := acpHTTPFixture(t, scenario.flag)
			runner := acpTestRunner(t, profile)
			if scenario.prepare {
				request.NativeSessionID = "http-mcp:/root"
				if _, err := runner.Prepare(t.Context(), request); err == nil {
					t.Fatal("无 load 仍清空恢复")
				}
			} else {
				request.Library = library.Runtime{MCPs: []library.Entry{acpHTTPEntry("http://127.0.0.1:1/mcp", "private")}}
				if _, err := runner.Run(t.Context(), request, nil); err == nil {
					t.Fatal("无 HTTP 能力仍发送")
				}
			}
			for _, call := range acpHTTPRequests(t, request.WorkingDirectory) {
				if call.Method != "initialize" {
					t.Fatal("不支持时发起会话或 prompt", call.Method)
				}
			}
		})
	}
}

func TestACPHTTPLibraryValidationNamesHeadersAndProtection(t *testing.T) {
	first := acpHTTPEntry("https://example.invalid/mcp?credential=url%20private", "header-private")
	first.MCP.Headers["Authorization"] = "Basic basic-private"
	second := acpHTTPEntry("https://example.invalid/other", "second-private")
	runtime := library.Runtime{MCPs: []library.Entry{first, second}}
	servers, err := acpLibraryHTTPServers(runtime)
	if err != nil || len(servers) != 2 || servers[0].Name == servers[1].Name || !strings.HasPrefix(servers[0].Name, "spool_library_") {
		t.Fatalf("servers=%v err=%v", servers, err)
	}
	if !slices.Contains(servers[0].Headers, acp.HTTPHeader{Name: "x-Arbitrary-Credential", Value: "header-private"}) {
		t.Fatal("HTTP header 大小写或原值变化")
	}
	text := "header-private | Basic basic-private | basic-private | url private | url+private | credential=url%20private"
	if got := sanitizeACPText(text, ACPProfile{}, MCPServer{}, runtime); strings.Contains(got, "private") {
		t.Fatal("保护集遗漏", got)
	}
	for _, transport := range []string{"stdio", "sse"} {
		entry := first
		entry.MCP = &library.MCPConfig{Transport: transport, URL: "https://example.invalid/mcp", Command: "fixture"}
		if err := ValidateACPHTTPMCP(library.Runtime{MCPs: []library.Entry{entry}}); err == nil {
			t.Fatal("接受不支持的 transport", transport)
		}
	}
	if err := ValidateACPHTTPMCP(library.Runtime{Skills: []library.Entry{{Kind: library.KindSkill}}}); err == nil {
		t.Fatal("静默忽略 Skills")
	}
	if err := ValidateACPHTTPMCP(library.Runtime{MCPs: []library.Entry{first, first}}); err == nil {
		t.Fatal("重复资源生成冲突 server")
	}
	protected, err := mergeACPProtection([]string{"old-private"}, []string{"new-private", "old-private"})
	if err != nil || !slices.Contains(protected, "old-private") {
		t.Fatal("丢弃旧凭据")
	}
	values := make([]string, 4097)
	for i := range values {
		values[i] = fmt.Sprintf("private-%d", i)
	}
	if _, err := mergeACPProtection(nil, values); err == nil {
		t.Fatal("未拒绝超限私有历史")
	}
	if _, err := mergeACPProtection(nil, []string{strings.Repeat("x", (2<<20)+1)}); err == nil {
		t.Fatal("未拒绝超限私有字节")
	}
}
