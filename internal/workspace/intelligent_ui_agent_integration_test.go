package workspace

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"spool/internal/agent"
	"spool/internal/builtinskills"
	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

const intelligentUISkillReadCode = `return await api.call("intelligent-ui.skill", {});`

// 仅验证传输和 dispatcher，不评价模型创作质量。本地脚本 provider 依次请求
// search -> execute，再复制返回的内嵌 Skill 示例 JSX，全程不执行推理。
func TestIntelligentUISkillInstalledAgentLocalProvider(t *testing.T) {
	for _, tc := range []struct {
		backend chatmodel.Backend
		env     string
	}{
		{chatmodel.BackendClaude, "SPOOL_CLAUDE_LIBRARY_BIN"},
		{chatmodel.BackendCodex, "SPOOL_CODEX_LIBRARY_BIN"},
		{chatmodel.BackendDSH, "SPOOL_DSH_TEST_BIN"},
	} {
		t.Run(string(tc.backend), func(t *testing.T) {
			binary := os.Getenv(tc.env)
			if binary == "" {
				t.Skip("set " + tc.env + " for an isolated installed CLI + local scripted provider check (no inference)")
			}
			binary, err := exec.LookPath(binary)
			if err != nil {
				t.Fatal(err)
			}
			root := intelligentUIAgentPrivateEnvironment(t)
			runner := agent.NewRunner(nil, nil)
			runner.ConfigureBinaries(map[chatmodel.Backend]string{tc.backend: binary})
			if tc.backend == chatmodel.BackendDSH {
				runner.DSH.ConfigureDSH(binary, filepath.Join(root, "dsh"))
				runner.DSH.ConfigureDSHMCPBridge(true)
			}
			f := newIntelligentUIAgentFixture(t, runner, tc.backend)
			provider := &intelligentUILocalProvider{t: t, backend: tc.backend, instructions: f.instructions}
			server := httptest.NewServer(provider)
			t.Cleanup(server.Close)
			// 最后注册，确保断言失败时也先停止并等待 CLI，再关闭 HTTP 端点和删除私有 home。
			t.Cleanup(func() { _ = runner.Close() })
			for key, value := range map[string]string{
				"ANTHROPIC_BASE_URL": server.URL, "ANTHROPIC_API_KEY": "offline-fixture-only",
				"DEEPSEEK_BASE_URL": server.URL, "DEEPSEEK_API_KEY": "offline-fixture-only",
				"OPENAI_BASE_URL": server.URL, "OPENAI_API_KEY": "offline-fixture-only",
				"CLAUDE_CODE_SIMPLE": "1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
				"CLAUDE_CODE_DISABLE_METRICS": "1", "CLAUDE_CODE_DISABLE_CRASH_REPORTS": "1",
			} {
				t.Setenv(key, value)
			}
			if tc.backend == chatmodel.BackendCodex {
				config := fmt.Sprintf("model_provider = \"offline\"\nmodel = \"test-model\"\n[model_providers.offline]\nname = \"Offline scripted fixture\"\nbase_url = %q\nwire_api = \"responses\"\nrequires_openai_auth = false\n", server.URL)
				if err := os.WriteFile(filepath.Join(root, "codex", "config.toml"), []byte(config), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			defer cancel()
			version, err := exec.CommandContext(ctx, binary, "--version").CombinedOutput()
			if err != nil {
				t.Fatalf("isolated CLI version: %v: %s", err, version)
			}
			t.Logf("installed CLI: %s; provider: scripted loopback only", strings.TrimSpace(string(version)))
			request := f.request
			request.Binary, request.ReapAfterTurn = binary, true
			if tc.backend == chatmodel.BackendCodex {
				request.Model = "test-model"
			}
			result, events := f.run(t, ctx, runner, request)
			provider.mu.Lock()
			steps, final := provider.step, provider.final
			provider.mu.Unlock()
			if steps != 3 || final == "" || result.Text != final {
				t.Fatalf("scripted search/read/final roundtrip: steps=%d reply=%q", steps, result.Text)
			}
			f.verify(t, events, final)
			if tc.backend == chatmodel.BackendDSH {
				history, err := runner.DSH.History(ctx, result.SessionID)
				if err != nil {
					t.Fatal(err)
				}
				intelligentUIAssertModelReply(t, history.Parts, final, "native history")
				status, err := runner.DSH.DSHSessionMCPStatus(ctx, result.SessionID)
				if err != nil || len(status.Servers) != 0 {
					t.Fatalf("DSH idle unmount: %+v, %v", status, err)
				}
			} else {
				path, err := agent.FindSessionTranscript(tc.backend, result.SessionID, request.WorkingDirectory)
				if err != nil {
					t.Fatal(err)
				}
				history, err := agent.ParseSessionTranscript(tc.backend, path)
				if err != nil {
					t.Fatal(err)
				}
				intelligentUIAssertModelReply(t, history.Parts, final, "native history")
			}
		})
	}
}

func intelligentUIAgentPrivateEnvironment(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	// 清空继承的 provider 选择和凭据，不读取值或真实 home。CLI 配置和状态全部隔离。
	// XDG_CACHE_HOME 仅容纳受测 CLI 的私有缓存；不在此环境中编译 Go 或安装 Bun 依赖。
	for _, env := range os.Environ() {
		key, _, _ := strings.Cut(env, "=")
		for _, prefix := range []string{"ANTHROPIC_", "CLAUDE_", "CODEX_", "OPENAI_", "DEEPSEEK_", "DSH_"} {
			if strings.HasPrefix(key, prefix) {
				t.Setenv(key, "")
				break
			}
		}
	}
	for key, name := range map[string]string{
		"HOME": "home", "USERPROFILE": "home", "XDG_CONFIG_HOME": "config", "XDG_DATA_HOME": "data",
		"XDG_CACHE_HOME": "cache", "XDG_STATE_HOME": "state", "CLAUDE_CONFIG_DIR": "claude",
		"CODEX_HOME": "codex", "DSH_HOME": "dsh", "GEMINI_HOME": "gemini", "SPOOL_HOME": "spool",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(key, path)
	}
	for _, key := range []string{"CLAUDECODE", "GOOGLE_APPLICATION_CREDENTIALS", "GEMINI_API_KEY"} {
		t.Setenv(key, "")
	}
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(key, "http://127.0.0.1:9")
	}
	for _, key := range []string{"NO_PROXY", "no_proxy"} {
		t.Setenv(key, "127.0.0.1,localhost")
	}
	return root
}

type intelligentUIAgentFixture struct {
	request      agent.AgentRequest
	instructions string
	mu           sync.Mutex
	initialized  bool
	listed       bool
	searched     bool
	read         bool
}

func newIntelligentUIAgentFixture(t *testing.T, runner agent.AgentRunner, backend chatmodel.Backend) *intelligentUIAgentFixture {
	t.Helper()
	s := testStore(t)
	u := testUser(t, s, "iui-agent")
	p := testProject(t, s, u)
	if err := s.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true}); err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateChat(u.ID, p.ID, backend)
	if err != nil {
		t.Fatal(err)
	}
	_, identity, err := s.login(u.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp(s, runner, "", "")
	t.Cleanup(app.closeAgentMCP)
	prompt := "Load intelligent-ui.skill with Spool Code Mode and show its first fenced JSX example."
	turn, err := s.beginTurnBy(chat.ID, prompt, backend, "", nil, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	app.live[chat.ID] = turn
	mcp, release, err := app.agentMCPGrant(t.Context(), identity, chat.ID, turn.ID)
	if err != nil || mcp == nil {
		t.Fatalf("production MCP grant: %v", err)
	}
	t.Cleanup(release)
	bundled, err := builtinskills.IntelligentUIInstructions()
	if err != nil {
		t.Fatal(err)
	}
	f := &intelligentUIAgentFixture{instructions: codeModeIntelligentUISkillScope + "\n\n" + bundled}
	// 代理只旁观，不替换生产 HTTP dispatcher、grant、schema 校验或 JS guest，
	// 不在夹具中复制业务能力实现。
	target, _ := url.Parse(mcp.URL)
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 15 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		body, err := io.ReadAll(io.LimitReader(r.Body, 256<<10))
		if err != nil {
			http.Error(w, "read MCP request", 500)
			return
		}
		forward, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), bytes.NewReader(body))
		if err != nil {
			http.Error(w, "create MCP request", 500)
			return
		}
		forward.Header = r.Header.Clone()
		response, err := client.Do(forward)
		if err != nil {
			http.Error(w, "forward MCP request", 502)
			return
		}
		defer response.Body.Close()
		out, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		if err != nil {
			http.Error(w, "read MCP response", 502)
			return
		}
		if response.StatusCode == http.StatusOK {
			f.observe(t, body, out)
		}
		for key, values := range response.Header {
			w.Header()[key] = values
		}
		w.WriteHeader(response.StatusCode)
		_, _ = w.Write(out)
	}))
	t.Cleanup(proxy.Close)
	f.request = agent.AgentRequest{ChatID: chat.ID, TurnID: turn.ID, Backend: backend, WorkingDirectory: p.Path, Prompt: prompt,
		MCP: &agent.MCPServer{URL: proxy.URL + "/mcp", Token: mcp.Token}, SetHostPlanning: app.agentMCPPlanningCallback(mcp, turn.ID),
		Approve: func(context.Context, chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
			return chatmodel.ApprovalResponse{Decision: "allow"}, nil
		},
	}
	return f
}

func (f *intelligentUIAgentFixture) observe(t *testing.T, request, response []byte) {
	t.Helper()
	var call struct {
		Method string
		Params struct {
			Name      string
			Arguments json.RawMessage
		}
	}
	var reply struct{ Result json.RawMessage }
	if json.Unmarshal(request, &call) != nil || json.Unmarshal(response, &reply) != nil {
		t.Error("invalid observed MCP envelope")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch call.Method {
	case "initialize":
		var result struct{ Instructions string }
		if json.Unmarshal(reply.Result, &result) == nil && strings.Contains(result.Instructions, "intelligent-ui.skill") {
			f.initialized = true
		}
	case "tools/list":
		var result struct{ Tools []struct{ Name string } }
		if json.Unmarshal(reply.Result, &result) == nil && len(result.Tools) == 2 {
			f.listed = result.Tools[0].Name == "search" && result.Tools[1].Name == "execute"
		}
	case "tools/call":
		var result struct {
			IsError           bool
			StructuredContent struct{ Result json.RawMessage }
		}
		if err := json.Unmarshal(reply.Result, &result); err != nil || result.IsError {
			t.Errorf("production tool %s failed: %s", call.Params.Name, reply.Result)
			return
		}
		if call.Params.Name == "search" {
			var search codeModeSearchResult
			if json.Unmarshal(result.StructuredContent.Result, &search) == nil && len(search.Capabilities) == 1 {
				entry := search.Capabilities[0]
				f.searched = entry.ID == "intelligent-ui.skill" && entry.Access == "read" && entry.InputSchema != nil
			}
		}
		if call.Params.Name == "execute" {
			var args struct{ Code string }
			var skill codeModeIntelligentUISkill
			f.read = json.Unmarshal(call.Params.Arguments, &args) == nil && args.Code == intelligentUISkillReadCode &&
				json.Unmarshal(result.StructuredContent.Result, &skill) == nil && skill.Instructions == f.instructions
		}
	}
}

func (f *intelligentUIAgentFixture) run(t *testing.T, ctx context.Context, runner agent.AgentRunner, request agent.AgentRequest) (agent.AgentResult, []chatmodel.Part) {
	t.Helper()
	var parts []chatmodel.Part
	result, err := runner.Run(ctx, request, func(event agent.AgentEvent) error {
		if (event.Type == "part" || event.Type == "delta") && event.Part != nil {
			part := *event.Part
			if part.Replace {
				for i := range parts {
					if parts[i].ID == part.ID && parts[i].Kind == part.Kind && parts[i].Role == part.Role {
						parts[i] = part
						return nil
					}
				}
			}
			parts = append(parts, part)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Agent Skill roundtrip: %v", err)
	}
	return result, parts
}

func (f *intelligentUIAgentFixture) verify(t *testing.T, parts []chatmodel.Part, final string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.initialized || !f.listed || !f.searched || !f.read {
		t.Fatalf("production MCP evidence: initialize=%t tools/list=%t search=%t embedded-read=%t", f.initialized, f.listed, f.searched, f.read)
	}
	// DSH 的流式投影与提交后 journal 使用不同 ID；逐消息核对，避免重复拼接正文。
	messages := map[string]string{}
	for _, part := range parts {
		if part.Kind == "text" && part.Role == "assistant" {
			if part.TextOrigin != chatmodel.TextOriginModel {
				t.Fatalf("live events: assistant JSX origin = %q", part.TextOrigin)
			}
			messages[part.ID] += part.Text
		}
	}
	found := false
	for _, text := range messages {
		found = found || text == final
	}
	if !found {
		t.Fatal("live events never delivered the complete scripted JSX reply")
	}
	t.Log("verified production grant -> MCP initialize/catalog -> discovery/schema -> JS dispatcher -> exact embedded Skill -> scripted JSX -> model-origin live/history parts")
}

func intelligentUIAssertModelReply(t *testing.T, parts []chatmodel.Part, want, source string) {
	t.Helper()
	var text strings.Builder
	for _, part := range parts {
		if part.Kind == "tool_result" && part.TextOrigin != "" {
			t.Fatalf("%s: tool output gained assistant text origin %q", source, part.TextOrigin)
		}
		if part.Kind == "text" && part.Role == "assistant" {
			if part.TextOrigin != chatmodel.TextOriginModel {
				t.Fatalf("%s: assistant JSX origin = %q", source, part.TextOrigin)
			}
			text.WriteString(part.Text)
		}
	}
	if text.String() != want {
		t.Fatalf("%s: normalized model JSX = %q, want %q", source, text.String(), want)
	}
}

// 将嵌套 MCP tool-result JSON 和原生协议的 JSON 字符串包装解析为数据，
// 不把普通文本子串当成已读取 Skill 的证据。
func intelligentUIFindData(value any, predicate func(map[string]any) bool) map[string]any {
	var visit func(any, int) map[string]any
	visit = func(value any, depth int) map[string]any {
		if depth > 24 {
			return nil
		}
		switch value := value.(type) {
		case map[string]any:
			if predicate(value) {
				return value
			}
			for _, child := range value {
				if found := visit(child, depth+1); found != nil {
					return found
				}
			}
		case []any:
			for _, child := range value {
				if found := visit(child, depth+1); found != nil {
					return found
				}
			}
		case string:
			var decoded any
			if json.Unmarshal([]byte(value), &decoded) == nil {
				return visit(decoded, depth+1)
			}
			// Codex 为 function_call_output 添加可读前缀；只解析完整 JSON 对象后缀，
			// 不用文本子串匹配冒充结构化结果。
			for start := strings.IndexByte(value, '{'); start >= 0; {
				if json.Unmarshal([]byte(value[start:]), &decoded) == nil {
					return visit(decoded, depth+1)
				}
				next := strings.IndexByte(value[start+1:], '{')
				if next < 0 {
					break
				}
				start += next + 1
			}
		}
		return nil
	}
	return visit(value, 0)
}

func intelligentUIFirstSkillExample(instructions string) (string, error) {
	const fence = "```intelligent-ui\n"
	_, rest, ok := strings.Cut(instructions, fence)
	if !ok {
		return "", fmt.Errorf("embedded Skill has no fenced example")
	}
	body, _, ok := strings.Cut(rest, "\n```")
	if !ok {
		return "", fmt.Errorf("embedded Skill example is not closed")
	}
	return fence + body + "\n```\n", nil
}

type intelligentUILocalProvider struct {
	t            *testing.T
	backend      chatmodel.Backend
	instructions string
	mu           sync.Mutex
	step         int
	final        string
}

func (p *intelligentUILocalProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	if r.Method == http.MethodPost && r.URL.Path == "/v1/messages/count_tokens" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"input_tokens":1}`)
		return
	}
	path := "/v1/messages"
	if p.backend == chatmodel.BackendCodex {
		path = "/responses"
	}
	var body map[string]any
	if r.Method != http.MethodPost || r.URL.Path != path || json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&body) != nil {
		p.t.Errorf("unexpected local provider request: %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected local fixture request", 400)
		return
	}
	// DSH 独立请求会话标题；只对这个已知且无工具的后台请求返回固定文本，
	// 不将其计入 Skill 调用步骤。
	messages, _ := json.Marshal(body["messages"])
	if p.backend == chatmodel.BackendDSH && body["tools"] == nil && strings.Contains(string(messages), "Generate the session title from this JSON array of human messages:") {
		intelligentUIWriteMessages(w, "deepseek-flash", "iui_title", "", nil, "Local Skill transport check")
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.step++
	fail := func(message string) {
		p.t.Error(message)
		http.Error(w, message, 400)
	}
	var name, namespace string
	var args any
	switch p.step {
	case 1, 2:
		tool := "search"
		args = map[string]any{"query": "intelligent-ui.skill", "include_schema": true}
		if p.step == 1 {
			if intelligentUIFindData(body, func(v map[string]any) bool { return v["instructions"] == p.instructions }) != nil {
				fail("Skill instructions were eagerly injected before discovery")
				return
			}
		} else {
			found := intelligentUIFindData(body, func(v map[string]any) bool {
				return v["capability_id"] == "intelligent-ui.skill" && v["access"] == "read" && v["input_schema"] != nil
			})
			if found == nil {
				fail("CLI did not deliver the production discovery/schema result to its provider")
				return
			}
			tool, args = "execute", map[string]any{"code": intelligentUISkillReadCode}
		}
		tools, _ := body["tools"].([]any)
		for _, raw := range tools {
			entry, _ := raw.(map[string]any)
			n, _ := entry["name"].(string)
			if !strings.Contains(n, "spool_code_mode") && n != "mcp__spool" {
				continue
			}
			if entry["type"] == "namespace" {
				members, _ := entry["tools"].([]any)
				for _, raw := range members {
					member, _ := raw.(map[string]any)
					if member["name"] == tool {
						name, namespace = tool, n
					}
				}
			} else if strings.HasSuffix(n, tool) {
				name = n
			}
		}
		if name == "" {
			fail("CLI provider catalog is missing the actual Spool Code Mode tool: " + tool)
			return
		}
	case 3:
		found := intelligentUIFindData(body, func(v map[string]any) bool { return v["instructions"] == p.instructions })
		if found == nil {
			fail("CLI did not deliver the exact embedded Skill to its provider")
			return
		}
		var err error
		p.final, err = intelligentUIFirstSkillExample(found["instructions"].(string))
		if err != nil {
			fail(err.Error())
			return
		}
	default:
		fail("unexpected additional scripted provider turn")
		return
	}
	id := fmt.Sprintf("iui_fixture_%d", p.step)
	if p.backend == chatmodel.BackendCodex {
		item := map[string]any{"id": "msg_" + id, "type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": p.final, "annotations": []any{}}}}
		if name != "" {
			encoded, _ := json.Marshal(args)
			item = map[string]any{"id": "fc_" + id, "type": "function_call", "call_id": id, "name": name, "arguments": string(encoded), "status": "completed"}
			if namespace != "" {
				item["namespace"] = namespace
			}
		}
		response := map[string]any{"id": "resp_" + id, "object": "response", "model": "test-model", "status": "completed", "output": []any{item}, "usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}
		intelligentUIProviderSSE(w, "response.output_item.added", map[string]any{"output_index": 0, "item": item})
		intelligentUIProviderSSE(w, "response.output_item.done", map[string]any{"output_index": 0, "item": item})
		intelligentUIProviderSSE(w, "response.completed", map[string]any{"response": response})
		return
	}
	model := "claude-local-fixture"
	if p.backend == chatmodel.BackendDSH {
		model = "deepseek-flash"
	}
	intelligentUIWriteMessages(w, model, id, name, args, p.final)
}

func intelligentUIWriteMessages(w http.ResponseWriter, model, id, name string, args any, text string) {
	intelligentUIProviderSSE(w, "message_start", map[string]any{"message": map[string]any{"id": id, "type": "message", "role": "assistant", "model": model, "content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 1, "output_tokens": 0}}})
	stop := "end_turn"
	if name != "" {
		stop = "tool_use"
		encoded, _ := json.Marshal(args)
		intelligentUIProviderSSE(w, "content_block_start", map[string]any{"index": 0, "content_block": map[string]any{"type": "tool_use", "id": id, "name": name, "input": map[string]any{}}})
		intelligentUIProviderSSE(w, "content_block_delta", map[string]any{"index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": string(encoded)}})
	} else {
		intelligentUIProviderSSE(w, "content_block_start", map[string]any{"index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
		intelligentUIProviderSSE(w, "content_block_delta", map[string]any{"index": 0, "delta": map[string]any{"type": "text_delta", "text": text}})
	}
	intelligentUIProviderSSE(w, "content_block_stop", map[string]any{"index": 0})
	intelligentUIProviderSSE(w, "message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 1}})
	intelligentUIProviderSSE(w, "message_stop", map[string]any{})
}

func intelligentUIProviderSSE(w http.ResponseWriter, event string, value map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	value["type"] = event
	encoded, _ := json.Marshal(value)
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, encoded)
}

func TestIntelligentUISkillACPHTTPProtocol(t *testing.T) {
	intelligentUIAgentPrivateEnvironment(t)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// 复用 Darwin 下受信的 process-per-session 所有权策略。
	// Agent 侧仅是协议夹具，不是真实 Antigravity CLI。
	profile := agent.AntigravityProfile(binary)
	profile.Args = []string{"-test.run=^TestIntelligentUISkillACPHelper$"}
	profile.Env = []string{"SPOOL_TEST_AGENT=1"}
	if !strings.Contains(os.Getenv("GORACE"), "atexit_sleep_ms=") {
		profile.Env = append(profile.Env, "GORACE="+strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	}
	acpRunner, err := agent.NewACPRunner(profile)
	if err != nil {
		t.Fatal(err)
	}
	runner := agent.NewRunner(nil, acpRunner)
	f := newIntelligentUIAgentFixture(t, runner, profile.Backend)
	t.Cleanup(func() { _ = runner.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	result, parts := f.run(t, ctx, runner, f.request)
	want, err := intelligentUIFirstSkillExample(f.instructions)
	if err != nil {
		t.Fatal(err)
	}
	if result.Text != want {
		t.Fatalf("ACP reply = %q", result.Text)
	}
	f.verify(t, parts, want)
	intelligentUIAssertModelReply(t, result.Parts, want, "ACP final parts")
}

// 仅运行于 TestIntelligentUISkillACPHTTPProtocol 的私有子进程。
// 沿用现有 helper 标记，跳过 TestMain 的普通 home 和模板初始化。
func TestIntelligentUISkillACPHelper(t *testing.T) {
	if os.Getenv("SPOOL_TEST_AGENT") != "1" {
		return
	}
	if err := intelligentUIRunACPHelper(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Exit(0) // 禁止 Go 测试运行器向 ACP 流写入 PASS 行。
}

func intelligentUIRunACPHelper() error {
	encoder := json.NewEncoder(os.Stdout)
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 8 * time.Second}
	defer client.CloseIdleConnections()
	var server acp.MCPServer
	rpc := func(method string, params any) (json.RawMessage, error) {
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		request, err := http.NewRequest(http.MethodPost, server.URL, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		for _, header := range server.Headers {
			request.Header.Set(header.Name, header.Value)
		}
		response, err := client.Do(request)
		if err != nil {
			return nil, err
		}
		defer response.Body.Close()
		var decoded struct {
			Result json.RawMessage
			Error  json.RawMessage
		}
		if err := json.NewDecoder(response.Body).Decode(&decoded); err != nil {
			return nil, err
		}
		if response.StatusCode != 200 || len(decoded.Error) != 0 {
			return nil, fmt.Errorf("production MCP %s failed (status %d)", method, response.StatusCode)
		}
		return decoded.Result, nil
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage
			Method string
			Params json.RawMessage
		}
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			return err
		}
		var result any
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentInfo": map[string]string{"name": "scripted-http-mcp-fixture", "version": "1"}, "authMethods": []any{}, "agentCapabilities": map[string]any{"mcpCapabilities": map[string]bool{"http": true}}}
		case "session/new":
			var params acp.NewSessionParams
			if err := json.Unmarshal(request.Params, &params); err != nil {
				return err
			}
			if len(params.MCPServers) != 1 || params.MCPServers[0].Type != "http" {
				return fmt.Errorf("expected one production HTTP MCP server in session/new")
			}
			server = params.MCPServers[0]
			if _, err := rpc("initialize", map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "scripted-acp-fixture", "version": "1"}}); err != nil {
				return err
			}
			if _, err := rpc("tools/list", map[string]any{}); err != nil {
				return err
			}
			result = map[string]any{"sessionId": "iui-fixture:/session"}
		case "session/prompt":
			search, err := rpc("tools/call", map[string]any{"name": "search", "arguments": map[string]any{"query": "intelligent-ui.skill", "include_schema": true}})
			if err != nil {
				return err
			}
			var data any
			_ = json.Unmarshal(search, &data)
			if intelligentUIFindData(data, func(v map[string]any) bool {
				return v["capability_id"] == "intelligent-ui.skill" && v["input_schema"] != nil
			}) == nil {
				return fmt.Errorf("ACP did not discover Skill schema")
			}
			read, err := rpc("tools/call", map[string]any{"name": "execute", "arguments": map[string]any{"code": intelligentUISkillReadCode}})
			if err != nil {
				return err
			}
			_ = json.Unmarshal(read, &data)
			found := intelligentUIFindData(data, func(v map[string]any) bool { _, ok := v["instructions"].(string); return ok })
			if found == nil {
				return fmt.Errorf("ACP did not receive Skill instructions")
			}
			text, err := intelligentUIFirstSkillExample(found["instructions"].(string))
			if err != nil {
				return err
			}
			if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "iui-fixture:/session", "update": map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "fixture-answer", "content": map[string]any{"type": "text", "text": text}}}}); err != nil {
				return err
			}
			result = map[string]any{"stopReason": "end_turn"}
		case "session/cancel":
			continue
		default:
			return fmt.Errorf("unexpected ACP fixture method %q", request.Method)
		}
		if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}); err != nil {
			return err
		}
	}
	return scanner.Err()
}
