package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

func testLibrarySkill(t *testing.T) library.Entry {
	t.Helper()
	entry, err := library.NormalizeEntry(library.Entry{ID: chatmodel.NewID(), Kind: library.KindSkill, Name: "项目检查", Enabled: true, Skill: &library.Skill{Files: []library.File{
		{Path: "SKILL.md", Content: []byte("---\nname: inspect-library\ndescription: Inspect the project only when needed\n---\nFULL_LIBRARY_SKILL_INSTRUCTIONS\n")},
		{Path: "scripts/check.sh", Content: []byte("#!/bin/sh\nexit 0\n"), Executable: true},
		{Path: "reference/data.bin", Content: []byte{0, 1, 2}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

func testLibraryMCPs() []library.Entry {
	return []library.Entry{
		{ID: chatmodel.NewID(), Kind: library.KindMCP, Name: "本机工具", Enabled: true, MCP: &library.MCPConfig{Transport: "stdio", Command: "project-mcp", Args: []string{"--mode", "read"}, Env: map[string]string{"API_KEY": "private-stdio-secret"}}},
		{ID: chatmodel.NewID(), Kind: library.KindMCP, Name: "远程工具", Enabled: true, MCP: &library.MCPConfig{Transport: "http", URL: "https://example.invalid/mcp", Headers: map[string]string{"Authorization": "private-http-secret"}}},
	}
}

func TestLibraryMCPMergeAndNativeConfigurationPreserved(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex} {
		t.Run(string(backend), func(t *testing.T) {
			request := newAgentFixture(t, backend)
			request.MCP = &MCPServer{URL: "http://127.0.0.1:12345/mcp", Token: strings.Repeat("s", 43)}
			request.Library = library.Runtime{Revision: "version-one", MCPs: testLibraryMCPs()}
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
			t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
			originals := map[string][]byte{
				filepath.Join(home, ".codex", "config.toml"):         []byte("model = \"personal\"\n[mcp_servers.personal]\ncommand = \"keep-me\"\n"),
				filepath.Join(home, ".claude", "settings.json"):      []byte(`{"permissions":{"deny":["Bash(rm *)"]}}`),
				filepath.Join(request.WorkingDirectory, ".mcp.json"): []byte(`{"mcpServers":{"personal":{"command":"keep-me"}}}`),
			}
			for path, body := range originals {
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, body, 0640); err != nil {
					t.Fatal(err)
				}
			}
			config, _ := json.Marshal(map[string]any{"mcp_servers": map[string]any{"spool": map[string]any{"command": "personal"}, "spool_library_" + request.Library.MCPs[0].ID: map[string]any{"command": "keep-existing", "enabled": false}}})
			if err := os.WriteFile(filepath.Join(request.WorkingDirectory, "fixture-config.json"), config, 0600); err != nil {
				t.Fatal(err)
			}
			runner := newTestRunner(t)
			first, _ := runFixture(t, runner, request)
			process := currentProcess(t, runner, request.ChatID)
			var privatePath string
			if backend == chatmodel.BackendClaude {
				index := slices.Index(process.cmd.Args, "--mcp-config")
				if index < 0 || slices.Contains(process.cmd.Args, "--strict-mcp-config") {
					t.Fatal("未合并 MCP 或覆盖了原生配置", process.cmd.Args)
				}
				privatePath = process.cmd.Args[index+1]
				body, err := os.ReadFile(privatePath)
				var combined struct {
					Servers map[string]map[string]any `json:"mcpServers"`
				}
				if err != nil || json.Unmarshal(body, &combined) != nil || len(combined.Servers) != 3 {
					t.Fatalf("应用与 Library MCP 未同时接入：%v", err)
				}
			} else {
				var overrides map[string]any
				for _, entry := range fixtureLog(t, request) {
					if entry["method"] == "thread/start" {
						overrides = entry["value"].(map[string]any)["params"].(map[string]any)["config"].(map[string]any)
					}
				}
				stdio := "mcp_servers.spool_library_" + request.Library.MCPs[0].ID + "_2."
				http := "mcp_servers.spool_library_" + request.Library.MCPs[1].ID + "."
				if overrides[stdio+"command"] != "project-mcp" || overrides[http+"url"] != "https://example.invalid/mcp" || overrides["mcp_servers.spool_code_mode_1.url"] != request.MCP.URL {
					t.Fatal("MCP 名称冲突或合并丢失", overrides)
				}
				headers := overrides[http+"env_http_headers"].(map[string]any)
				name := headers["Authorization"].(string)
				if !slices.Contains(process.cmd.Env, name+"=private-http-secret") {
					t.Fatal("HTTP 凭据未通过私有进程环境传递")
				}
			}
			if strings.Contains(strings.Join(process.cmd.Args, " "), "private-") {
				t.Fatal("凭据出现在命令行")
			}
			request.NativeSessionID = first.SessionID
			runFixture(t, runner, request)
			if fixtureCount(t, request, "spawn") != 1 {
				t.Fatal("未变更资源导致重复启动")
			}
			request.Library.MCPs[0].MCP.Env["API_KEY"] = "updated-private-secret"
			// 生产 Store 会随完整内容变更更新运行时版本。
			request.Library.Revision = "version-two"
			second, _ := runFixture(t, runner, request)
			if second.SessionID != first.SessionID || fixtureCount(t, request, "spawn") != 2 {
				t.Fatal("配置变更未恢复同一原生会话")
			}
			if privatePath != "" {
				if _, err := os.Stat(filepath.Dir(privatePath)); !os.IsNotExist(err) {
					t.Fatal("旧私有配置未回收", err)
				}
			}
			request.Library = library.Runtime{}
			runFixture(t, runner, request)
			if fixtureCount(t, request, "spawn") != 3 {
				t.Fatal("解绑后仍复用旧进程")
			}
			for path, original := range originals {
				body, err := os.ReadFile(path)
				info, statErr := os.Stat(path)
				if err != nil || statErr != nil || !bytes.Equal(body, original) || info.Mode().Perm() != 0640 {
					t.Fatal("原生配置被修改", path, err)
				}
			}
		})
	}
}

func TestLibrarySkillsDiscoveryAndNativeInvocation(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex} {
		t.Run(string(backend), func(t *testing.T) {
			request := newAgentFixture(t, backend)
			skill := testLibrarySkill(t)
			request.Library = library.Runtime{Revision: "one", Skills: []library.Entry{skill}, MCPs: testLibraryMCPs()}
			runner := newTestRunner(t)
			runner.ConfigureBinaries(map[chatmodel.Backend]string{backend: request.Binary})
			catalog, err := runner.PermissionModesWithLibrary(t.Context(), backend, request.WorkingDirectory, "project-one", request.Library)
			command, ok := chatmodel.FindSlashCommand(catalog.Commands, libraryToken(skill.ID))
			if err != nil || !ok || command.Kind != "skill" || command.Scope != "library" || command.DisplayName != skill.Name {
				t.Fatalf("项目技能目录错误：%#v %v", catalog.Commands, err)
			}
			if fixtureCount(t, request, "user") != 0 || fixtureCount(t, request, "thread/start") != 0 || fixtureCount(t, request, "turn/start") != 0 {
				t.Fatal("目录发现启动了推理")
			}
			for _, entry := range fixtureLog(t, request) {
				if entry["method"] == "spawn" {
					for _, argument := range entry["args"].([]any) {
						if argument == "--mcp-config" {
							t.Fatal("仅打开目录启动了 Library MCP")
						}
					}
				}
			}
			request.Prompt = "/" + libraryToken(skill.ID) + " Check the project"
			runFixture(t, runner, request)
			process := currentProcess(t, runner, request.ChatID)
			var skillPath string
			for path := range process.library.skills {
				skillPath = path
			}
			asset, err := os.ReadFile(filepath.Join(filepath.Dir(skillPath), "reference", "data.bin"))
			if err != nil || !bytes.Equal(asset, []byte{0, 1, 2}) {
				t.Fatal("完整 Skill 资源未物化", err)
			}
			script, err := os.Stat(filepath.Join(filepath.Dir(skillPath), "scripts", "check.sh"))
			if err != nil || script.Mode().Perm() != 0700 {
				t.Fatal("Skill 执行位丢失", err)
			}
			found := false
			for _, entry := range fixtureLog(t, request) {
				if backend == chatmodel.BackendCodex && entry["method"] == "turn/start" {
					input := entry["value"].(map[string]any)["params"].(map[string]any)["input"].([]any)
					if len(input) != 2 || input[1].(map[string]any)["type"] != "skill" || input[1].(map[string]any)["path"] != skillPath {
						t.Fatal("未使用原生按需 Skill 输入", input)
					}
					found = true
				}
				if backend == chatmodel.BackendClaude && entry["method"] == "user" {
					body, _ := json.Marshal(entry["value"])
					if !bytes.Contains(body, []byte(libraryPlugin(skill.ID)+":"+skill.Skill.Name)) || bytes.Contains(body, []byte("FULL_LIBRARY_SKILL_INSTRUCTIONS")) {
						t.Fatal("未使用原生 slash 或全量注入正文", string(body))
					}
					found = true
				}
			}
			if !found || request.SystemPrompt != "" {
				t.Fatal("未按需调用技能")
			}
			runner.Stop(request.ChatID)
			waitProcessExit(t, process)
			if _, err := os.Stat(skillPath); !os.IsNotExist(err) {
				t.Fatal("Skill 目录未随进程回收", err)
			}
		})
	}
}

func TestLibrarySkillUnsupportedCLIAndConflictFailBeforeInference(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude} {
		t.Run(string(backend), func(t *testing.T) {
			request := newAgentFixture(t, backend)
			request.Library = library.Runtime{Skills: []library.Entry{testLibrarySkill(t)}}
			marker := "unsupported-library-roots"
			if backend == chatmodel.BackendClaude {
				marker = "unsupported-library-plugins"
			}
			if err := os.WriteFile(filepath.Join(request.WorkingDirectory, marker), nil, 0600); err != nil {
				t.Fatal(err)
			}
			_, err := newTestRunner(t).Run(t.Context(), request, nil)
			if err == nil || !strings.Contains(err.Error(), "Library Skills") || fixtureCount(t, request, "turn/start") != 0 || fixtureCount(t, request, "user") != 0 {
				t.Fatal("旧 CLI 静默忽略绑定或启动推理", err)
			}
		})
	}
	request := newAgentFixture(t, chatmodel.BackendCodex)
	request.Library = library.Runtime{Skills: []library.Entry{testLibrarySkill(t)}}
	writeFixtureSkills(t, request, []any{fixtureSkill("inspect-library", "/personal/SKILL.md", "user")})
	_, err := newTestRunner(t).Run(t.Context(), request, nil)
	if err == nil || !strings.Contains(err.Error(), "conflicts") || fixtureCount(t, request, "skills/extraRoots/set") != 0 {
		t.Fatal("Library 遮盖原生技能", err)
	}
}

func TestLibrarySkillsCacheIncludesProjectAndRevision(t *testing.T) {
	request := newAgentFixture(t, chatmodel.BackendCodex)
	resources := library.Runtime{Revision: "one", Skills: []library.Entry{testLibrarySkill(t)}}
	runner := newTestRunner(t)
	runner.ConfigureBinaries(map[chatmodel.Backend]string{request.Backend: request.Binary})
	for _, project := range []string{"project-one", "project-one", "project-two"} {
		if _, err := runner.PermissionModesWithLibrary(t.Context(), request.Backend, request.WorkingDirectory, project, resources); err != nil {
			t.Fatal(err)
		}
	}
	if fixtureCount(t, request, "spawn") != 2 {
		t.Fatal("缓存未复用或缺少项目身份")
	}
	resources.Revision = "two"
	if _, err := runner.PermissionModesWithLibrary(t.Context(), request.Backend, request.WorkingDirectory, "project-one", resources); err != nil {
		t.Fatal(err)
	}
	if fixtureCount(t, request, "spawn") != 3 {
		t.Fatal("资源版本变更未刷新目录")
	}
}

func TestLibraryIsolatedGeneratorsDoNotLoadResources(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex} {
		t.Run(string(backend), func(t *testing.T) {
			request := newAgentFixture(t, backend)
			request.SummaryOnly = true
			request.Library = library.Runtime{Revision: "bound", MCPs: testLibraryMCPs(), Skills: []library.Entry{testLibrarySkill(t)}}
			runFixture(t, newTestRunner(t), request)
			for _, entry := range fixtureLog(t, request) {
				if entry["method"] == "skills/extraRoots/set" {
					t.Fatal("摘要生成器加载了 Library Skill")
				}
				if entry["method"] == "spawn" {
					for _, argument := range entry["args"].([]any) {
						if argument == "--plugin-dir" {
							t.Fatal("摘要生成器加载了 Library 插件")
						}
					}
				}
				body, _ := json.Marshal(entry)
				if bytes.Contains(body, []byte("spool_library_")) || bytes.Contains(body, []byte("FULL_LIBRARY_SKILL_INSTRUCTIONS")) {
					t.Fatal("摘要生成器注入了 Library 资源")
				}
			}
			notes := meetingNotesRequest(t, backend)
			notes.Library = request.Library
			if _, err := newTestRunner(t).Run(t.Context(), notes, nil); err == nil {
				t.Fatal("纪要生成器未在启动前拒绝 Library")
			}
			if _, err := os.Stat(filepath.Join(notes.WorkingDirectory, "fixture-log.jsonl")); !os.IsNotExist(err) {
				t.Fatal("拒绝纪要请求之前启动了 Agent", err)
			}
		})
	}
}

func TestLibraryExplicitSkillRejectsUnavailableBeforeNativeStartup(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex} {
		request := newAgentFixture(t, backend)
		skill := testLibrarySkill(t)
		for _, prompt := range []string{"/library:invalid", "/library:" + skill.ID, "/library:" + skill.ID + "/bad"} {
			request.Prompt = prompt
			if _, err := newTestRunner(t).Run(t.Context(), request, nil); err == nil {
				t.Fatal("unavailable library token became a prompt", prompt)
			}
		}
		skill.Skill.Files[0].Content = []byte("---\nname: inspect-library\ndescription: Inspect the project only when needed\nuser-invocable: false\n---\nMODEL_ONLY\n")
		request.Prompt = "/library:" + skill.ID
		request.Library = library.Runtime{Skills: []library.Entry{skill}}
		if _, err := newTestRunner(t).Run(t.Context(), request, nil); err == nil {
			t.Fatal("model-only skill invoked")
		}
		if _, err := os.Stat(filepath.Join(request.WorkingDirectory, "fixture-log.jsonl")); !os.IsNotExist(err) {
			t.Fatal("invalid invocation started native process", err)
		}
	}
}

// Uses the installed protocol with local MCPs only, never an authenticated model.
// Both the native collision name and the Spool suffix must remain independent.
func TestLibraryRealCodexMCPSelectionRevoke(t *testing.T) {
	binary := os.Getenv("SPOOL_CODEX_LIBRARY_BIN")
	if binary == "" {
		t.Skip("set SPOOL_CODEX_LIBRARY_BIN for the isolated native protocol check")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("OPENAI_API_KEY", "local-test-only")
	var calls, toolCalls, responses atomic.Int32
	var selectedName string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(204)
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(405)
			return
		}
		var request struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			w.WriteHeader(400)
			return
		}
		if request.ID == nil {
			w.WriteHeader(202)
			return
		}
		var result any
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "local-only", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "local_echo", "description": "Local echo", "annotations": map[string]any{"readOnlyHint": true, "destructiveHint": false, "openWorldHint": false}, "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}}}}
			calls.Add(1)
		case "tools/call":
			toolCalls.Add(1)
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "local result"}}}
		default:
			result = map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}))
	defer server.Close()
	toolsReceived := make(chan string, 8)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			w.WriteHeader(400)
			return
		}
		tools, _ := json.Marshal(body["tools"])
		toolsReceived <- string(tools)
		item := map[string]any{"id": "msg_local", "type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "local result", "annotations": []any{}}}}
		if responses.Add(1) == 1 {
			// Copy the actual native tool name; do not invent a protocol alias.
			tools, _ := body["tools"].([]any)
			for _, raw := range tools {
				tool, _ := raw.(map[string]any)
				name, _ := tool["name"].(string)
				if tool["type"] == "namespace" && strings.Contains(name, selectedName) {
					members, _ := tool["tools"].([]any)
					if len(members) != 0 {
						member, _ := members[0].(map[string]any)
						item = map[string]any{"id": "call_local", "type": "function_call", "call_id": "call_local", "namespace": name, "name": member["name"], "arguments": "{}", "status": "completed"}
					}
					break
				}
				if tool["type"] == "function" && strings.Contains(name, selectedName) {
					item = map[string]any{"id": "call_local", "type": "function_call", "call_id": "call_local", "name": name, "arguments": "{}", "status": "completed"}
					break
				}
			}
		}
		response := map[string]any{"id": "resp_local", "object": "response", "model": "test-model", "status": "completed", "output": []any{item}, "usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []map[string]any{
			{"type": "response.output_item.added", "output_index": 0, "item": item},
			{"type": "response.output_item.done", "output_index": 0, "item": item},
			{"type": "response.completed", "response": response},
		} {
			encoded, _ := json.Marshal(event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], encoded)
		}
	}))
	defer provider.Close()
	item := library.Entry{ID: chatmodel.NewID(), Kind: library.KindMCP, Enabled: true, Name: "local", MCP: &library.MCPConfig{Transport: "http", URL: server.URL}}
	base := "spool_library_" + item.ID
	selectedName = base + "_2"
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf("model = \"test-model\"\nmodel_provider = \"offline\"\n[model_providers.offline]\nname = \"offline\"\nbase_url = %q\nwire_api = \"responses\"\nrequires_openai_auth = false\n[mcp_servers.personal]\nurl = %q\n[mcp_servers.%s]\nurl = %q\n", provider.URL, server.URL, base, server.URL)
	configPath := filepath.Join(home, ".codex", "config.toml")
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	request := AgentRequest{Backend: chatmodel.BackendCodex, Binary: binary, WorkingDirectory: t.TempDir(), Library: library.Runtime{MCPs: []library.Entry{item}}}
	open := func(request AgentRequest, threadID string) (*agentProcess, string) {
		t.Helper()
		process, err := startAgentProcess(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { process.cmd.Process.Kill(); <-process.done })
		if err := process.initializeCodex(ctx); err != nil {
			t.Fatal(err)
		}
		overrides, err := process.codexLibraryOverrides(ctx, request.WorkingDirectory)
		if err != nil {
			t.Fatal(err)
		}
		params := map[string]any{"cwd": request.WorkingDirectory, "model": "test-model", "modelProvider": "offline", "config": overrides, "approvalPolicy": "never", "sandbox": "read-only"}
		method := "thread/start"
		if threadID != "" {
			method = "thread/resume"
			params["threadId"] = threadID
			params["excludeTurns"] = true
		}
		result, err := process.codexRPC(ctx, method, params)
		if err != nil {
			t.Fatal(err)
		}
		thread := nestedString(result, "thread", "id")
		return process, thread
	}
	inventory := func(process *agentProcess, threadID, name string) bool {
		t.Helper()
		result, err := process.codexRPC(ctx, "mcpServerStatus/list", map[string]any{"threadId": threadID, "serverName": name})
		if err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(result)
		return bytes.Contains(body, []byte("local_echo"))
	}
	first, threadID := open(request, "")
	if !inventory(first, threadID, base+"_2") || !inventory(first, threadID, "personal") || !inventory(first, threadID, base) || calls.Load() == 0 {
		t.Fatal("selected and native tools were not available")
	}
	runLocalTurn := func(process *agentProcess, threadID string) string {
		t.Helper()
		if _, err := process.codexRPC(ctx, "turn/start", map[string]any{"threadId": threadID, "input": []any{map[string]any{"type": "text", "text": "local test"}}}); err != nil {
			t.Fatal(err)
		}
		for {
			value, err := process.read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if value["method"] == "turn/completed" {
				if nestedString(value, "params", "turn", "status") != "completed" {
					t.Fatalf("local turn failed: %v", value)
				}
				break
			}
			if value["id"] != nil && value["method"] != nil {
				if err := process.denyCodexRequest(value); err != nil {
					t.Fatal(err)
				}
			}
		}
		select {
		case tools := <-toolsReceived:
			for {
				select {
				case next := <-toolsReceived:
					tools = next
				default:
					return tools
				}
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return ""
		}
	}
	firstTools := runLocalTurn(first, threadID)
	if !strings.Contains(firstTools, base+"_2") || toolCalls.Load() != 1 {
		t.Fatalf("selected tool offered=%v calls=%d responses=%d", strings.Contains(firstTools, base+"_2"), toolCalls.Load(), responses.Load())
	}
	// Shutdown owns this process only. No turn is interrupted.
	if err := first.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-first.done
	request.Library = library.Runtime{}
	second, resumed := open(request, threadID)
	if resumed != threadID {
		t.Fatal("native ID changed")
	}
	if inventory(second, resumed, base+"_2") {
		t.Fatal("removed Spool MCP tools remain available after native resume")
	}
	if !inventory(second, resumed, "personal") || !inventory(second, resumed, base) {
		t.Fatal("native user MCP was removed")
	}
	secondTools := runLocalTurn(second, resumed)
	if strings.Contains(secondTools, base+"_2") || !strings.Contains(secondTools, "personal") || !strings.Contains(secondTools, base) {
		t.Fatal("removed tools offered at next safe turn, or native tools lost", secondTools)
	}
	body, err := os.ReadFile(configPath)
	if err != nil || string(body) != config {
		t.Fatal("native configuration changed", err)
	}
}

// 此可选检查仅初始化 CLI 和发现目录，不创建 thread、不发送模型请求。
func TestLibraryRealCodexExtraRoots(t *testing.T) {
	binary := os.Getenv("SPOOL_CODEX_LIBRARY_BIN")
	if binary == "" {
		t.Skip("设置 SPOOL_CODEX_LIBRARY_BIN 以验证本机原生协议")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	request := AgentRequest{Backend: chatmodel.BackendCodex, Binary: binary, WorkingDirectory: t.TempDir(), Library: library.Runtime{Skills: []library.Entry{testLibrarySkill(t)}}}
	process, err := startAgentProcess(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); <-process.done }()
	if err := process.initializeCodex(ctx); err != nil {
		t.Fatal(err)
	}
	skills, err := process.codexSkills(ctx, request.WorkingDirectory)
	if err != nil || len(skills) == 0 {
		t.Fatal("原生 Codex 未发现 Library Skill", err)
	}
	found := false
	for _, skill := range skills {
		found = found || skill.command.Scope == "library"
	}
	if !found {
		t.Fatal("原生 Skills 目录未包含 Library")
	}
}
