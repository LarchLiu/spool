package agentfixture

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

type Fixture struct{ ID, Binary, Directory string }

var launcher string

// Main 在任何测试 fork 之前准备不可变启动脚本，等测试及其子进程停止后再清理。
// 接受回调以便与其他夹具的生命周期组合，不能重复执行 m.Run。
func Main(run func() int) int {
	if os.Getenv("SPOOL_TEST_AGENT") == "1" {
		return run()
	}
	if _, err := os.Stat("/bin/sh"); err != nil {
		return run() // New 会跳过不支持 shell 夹具的平台。
	}
	executable, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "prepare agent fixture:", err)
		return 1
	}
	root, err := os.MkdirTemp("", "spool-agent-template-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "prepare agent fixture:", err)
		return 1
	}
	path := filepath.Join(root, "launcher")
	// 只省略 race runtime 的默认退出等待，不覆盖调用者显式设置的 GORACE。
	// $0 是每个测试的私有链接路径，模板不包含或共享任何可变测试数据。
	script := "#!/bin/sh\nexport SPOOL_TEST_AGENT=1\ncase \" ${GORACE-} \" in *atexit_sleep_ms=*) ;; *) export GORACE=\"${GORACE:+$GORACE }atexit_sleep_ms=0\" ;; esac\ncd \"${0%/*}\" || exit 2\nexec '" + strings.ReplaceAll(executable, "'", "'\\''") + "' -test.run=^TestAgentHelperProcess$ -- \"$@\"\n"
	code := 1
	if err := os.WriteFile(path, []byte(script), 0o500); err != nil {
		fmt.Fprintln(os.Stderr, "prepare agent fixture:", err)
	} else {
		launcher = path
		code = run()
		launcher = ""
	}
	if err := os.RemoveAll(root); err != nil {
		fmt.Fprintln(os.Stderr, "remove agent fixture:", err)
		return 1
	}
	return code
}

func New(t *testing.T) Fixture {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("process fixture requires /bin/sh")
	}
	if launcher == "" {
		t.Fatal("agentfixture.Main must prepare the launcher before tests run")
	}
	root := t.TempDir()
	binary := filepath.Join(root, "fake-agent")
	// 硬链接保留私有可执行路径，避免 profile 解析符号链接后失去测试自己的 cwd。
	if err := os.Link(launcher, binary); err != nil {
		t.Fatal(err)
	}
	return Fixture{ID: chatmodel.NewID(), Binary: binary, Directory: root}
}

func Log(t *testing.T, directory string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(directory, "fixture-log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var entries []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, entry)
	}
	return entries
}

func Count(t *testing.T, directory, method string) int {
	t.Helper()
	n := 0
	for _, entry := range Log(t, directory) {
		if entry["method"] == method {
			n++
		}
	}
	return n
}

func Catalog() chatmodel.CodexCatalog {
	return chatmodel.CodexCatalog{
		DefaultModel: "test-model", DefaultEffort: "high",
		Models: []chatmodel.CodexModel{
			{Model: "test-model", DisplayName: "Test Model", Description: "Fixture coding model", DefaultEffort: "medium", Efforts: []chatmodel.ReasoningOption{{Effort: "low"}, {Effort: "medium"}, {Effort: "high"}, {Effort: "xhigh"}}},
			{Model: "other-model", DisplayName: "Other Model", DefaultEffort: "low", Efforts: []chatmodel.ReasoningOption{{Effort: "low"}, {Effort: "high"}}},
			{Model: "fixed-model", DisplayName: "Fixed Model", DefaultEffort: "none", Efforts: []chatmodel.ReasoningOption{}},
		},
	}
}
func Run(t *testing.T) {
	if os.Getenv("SPOOL_TEST_AGENT") != "1" {
		return
	}
	logFile, err := os.OpenFile("fixture-log.jsonl", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(2)
	}
	defer logFile.Close()
	var outputMu sync.Mutex
	send := func(value any) {
		outputMu.Lock()
		defer outputMu.Unlock()
		_ = json.NewEncoder(os.Stdout).Encode(value)
	}
	log := func(value map[string]any) { value["pid"] = os.Getpid(); _ = json.NewEncoder(logFile).Encode(value) }
	log(map[string]any{"method": "spawn", "args": os.Args})
	if os.Getenv("SPOOL_TEST_PROXY_ENV") == "1" {
		log(map[string]any{"method": "proxy-env", "http": os.Getenv("HTTP_PROXY"), "https": os.Getenv("HTTPS_PROXY"), "all": os.Getenv("ALL_PROXY"), "no": os.Getenv("NO_PROXY")})
	}
	for _, arg := range os.Args {
		if arg == "--version" {
			fmt.Println("fixture-agent 1.0.0")
			return
		}
	}
	for _, arg := range os.Args {
		if arg == "--spool-acp-fixture" {
			runACPFixture(send, log)
			return
		}
	}
	codex := false
	for _, arg := range os.Args {
		if arg == "app-server" {
			codex = true
		}
	}
	thread := "native-session-123"
	if os.Getenv("SPOOL_TEST_NATIVE_SESSION") == "process" {
		thread = fmt.Sprintf("fixture-session-%d", os.Getpid())
	}
	for i, arg := range os.Args {
		if arg == "--resume" && i+1 < len(os.Args) {
			thread = os.Args[i+1]
		}
	}
	claudeModel := "test-model"
	claudeEffort := "high"
	claudeMode := "acceptEdits"
	var permissionPrompts, permissionPromptTool string
	hooksDisabled := false
	for i, arg := range os.Args[:len(os.Args)-1] {
		switch arg {
		case "--permission-mode":
			claudeMode = os.Args[i+1]
		case "--permission-prompts":
			permissionPrompts = os.Args[i+1]
		case "--permission-prompt-tool":
			permissionPromptTool = os.Args[i+1]
		case "--settings":
			var settings struct{ DisableAllHooks bool }
			if json.Unmarshal([]byte(os.Args[i+1]), &settings) == nil {
				hooksDisabled = settings.DisableAllHooks
			}
		}
	}
	libraryMCP := newLibraryFixtureMCP()
	attentionMCP := newAttentionFixtureMCP()
	var libraryRoots, libraryPlugins []string
	for i, arg := range os.Args[:len(os.Args)-1] {
		if arg == "--plugin-dir" {
			libraryPlugins = append(libraryPlugins, os.Args[i+1])
		}
	}
	if _, err := os.Stat("unsupported-library-plugins"); err == nil {
		libraryPlugins = nil
	}
	forwardSubagentText := false
	var claudeHooks map[string]any
	turn := 0
	var goal any
	var chatter sync.Once
	childPolls := map[string]int{}
	scanner := scannerFor(os.Stdin)
	for scanner.Scan() {
		var value map[string]any
		if json.Unmarshal(scanner.Bytes(), &value) != nil {
			os.Exit(3)
		}
		method := StringValue(value["method"])
		if !codex {
			method = StringValue(value["type"])
		}
		log(map[string]any{"method": method, "value": value, "effort": claudeEffort, "permission_mode": claudeMode})
		params, _ := value["params"].(map[string]any)
		if codex {
			attentionMCP.configureCodex(value)
		}
		if libraryMCP.respond(codex, value, send) {
			continue
		}
		if codex {
			switch method {
			case "thread/settings/update":
				send(map[string]any{"id": value["id"], "result": map[string]any{"threadSettings": params}})
			case "thread/compact/start":
				// A completion can precede the acknowledgement on the transport.
				send(map[string]any{"method": "thread/compacted", "params": map[string]any{"threadId": thread}})
				send(map[string]any{"id": value["id"], "result": map[string]any{}})
			case "skills/extraRoots/set":
				if _, err := os.Stat("unsupported-library-roots"); err == nil {
					send(map[string]any{"id": value["id"], "error": map[string]any{"code": -32601, "message": "unsupported extra roots"}})
					continue
				}
				libraryRoots = nil
				roots, _ := params["extraRoots"].([]any)
				for _, root := range roots {
					libraryRoots = append(libraryRoots, StringValue(root))
				}
				send(map[string]any{"id": value["id"], "result": map[string]any{}})
			case "skills/list":
				var skills []any
				if data, err := os.ReadFile("fixture-skills.json"); err == nil {
					_ = json.Unmarshal(data, &skills)
				}
				skills = append(skills, libraryFixtureSkills(libraryRoots, false)...)
				cwds, _ := params["cwds"].([]any)
				entries := []any{}
				for _, cwd := range cwds {
					entries = append(entries, map[string]any{"cwd": cwd, "skills": skills, "errors": []any{}})
				}
				send(map[string]any{"id": value["id"], "result": map[string]any{"data": entries}})
			case "hooks/list", "plugin/list", "app/list", "mcpServerStatus/list", "account/rateLimits/read", "thread/memory/read", "thread/backgroundTerminals/list", "thread/backgroundTerminals/clean":
				send(map[string]any{"id": value["id"], "result": map[string]any{"data": []any{}}})
			case "thread/fork":
				send(map[string]any{"id": value["id"], "result": map[string]any{"thread": map[string]any{"id": "forked-native-session"}}})
			case "initialize":
				send(map[string]any{"id": value["id"], "result": map[string]any{}})
			case "config/read":
				if message, err := os.ReadFile("fixture-config-error"); err == nil {
					send(map[string]any{"id": value["id"], "error": map[string]any{"code": -32603, "message": string(message)}})
					continue
				}
				config := map[string]any{"model": "test-model", "model_reasoning_effort": "high", "model_provider": "fixture-provider"}
				if data, err := os.ReadFile("fixture-config.json"); err == nil {
					_ = json.Unmarshal(data, &config)
				}
				send(map[string]any{"id": value["id"], "result": map[string]any{"config": config}})
			case "configRequirements/read":
				var requirements any
				if data, err := os.ReadFile("fixture-policy.json"); err == nil {
					_ = json.Unmarshal(data, &requirements)
				}
				send(map[string]any{"id": value["id"], "result": map[string]any{"requirements": requirements}})
			case "experimentalFeature/list":
				if cursor, exists := params["cursor"]; exists && cursor == "" {
					send(map[string]any{"id": value["id"], "error": map[string]any{"code": -32600, "message": "invalid cursor"}})
					continue
				}
				send(map[string]any{"id": value["id"], "result": map[string]any{"data": []any{map[string]any{"name": "guardian_approval", "enabled": true}}, "nextCursor": nil}})
			case "model/list":
				models := []chatmodel.CodexModel{Catalog().Models[0]}
				var cursor any = "page-2"
				if params["cursor"] == "page-2" {
					models = Catalog().Models[1:]
					cursor = nil
				}
				send(map[string]any{"id": value["id"], "result": map[string]any{"data": models, "nextCursor": cursor}})
			case "thread/name/set":
				if _, err := os.Stat("unsupported-rename"); err == nil {
					send(map[string]any{"id": value["id"], "error": map[string]any{"code": -32601, "message": "rename is not supported"}})
					continue
				}
				send(map[string]any{"id": value["id"], "result": map[string]any{}})
			case "thread/archive":
				if _, err := os.Stat("unsupported-archive"); err == nil {
					send(map[string]any{"id": value["id"], "error": map[string]any{"code": -32601, "message": "archive is not supported"}})
					continue
				}
				send(map[string]any{"id": value["id"], "result": map[string]any{}})
			case "thread/delete":
				if _, err := os.Stat("unsupported-delete"); err == nil {
					send(map[string]any{"id": value["id"], "error": map[string]any{"code": -32601, "message": "delete is not supported"}})
					continue
				}
				send(map[string]any{"id": value["id"], "result": map[string]any{}})
			case "thread/list":
				var pages map[string]json.RawMessage
				pageFile := "fixture-thread-pages.json"
				if params["archived"] == true {
					pageFile = "fixture-archived-thread-pages.json"
				}
				body, err := os.ReadFile(pageFile)
				if os.IsNotExist(err) && params["archived"] == true {
					send(map[string]any{"id": value["id"], "result": map[string]any{"data": []any{}, "nextCursor": nil}})
					continue
				}
				if err != nil || json.Unmarshal(body, &pages) != nil {
					send(map[string]any{"id": value["id"], "error": map[string]any{"code": -32603, "message": "fixture list unavailable"}})
					continue
				}
				result, ok := pages[StringValue(params["cursor"])]
				if !ok {
					send(map[string]any{"id": value["id"], "error": map[string]any{"code": -32600, "message": "unexpected fixture cursor"}})
					continue
				}
				send(map[string]any{"id": value["id"], "result": result})
			case "thread/read", "thread/turns/list", "thread/items/read", "thread/items/list":
				if n, ok := childPolls[StringValue(params["threadId"])]; ok {
					if method == "thread/turns/list" {
						childPolls[StringValue(params["threadId"])] = n + 1
						status := "inProgress"
						if n > 0 {
							status = "completed"
						}
						send(map[string]any{"id": value["id"], "result": map[string]any{"data": []any{map[string]any{"id": "child-turn", "status": status}}}})
					} else {
						send(map[string]any{"id": value["id"], "result": map[string]any{"data": []any{map[string]any{"turnId": "child-turn", "item": map[string]any{"type": "agentMessage", "id": "child-message", "text": "Checking child files"}}, map[string]any{"turnId": "child-turn", "item": map[string]any{"type": "commandExecution", "id": "child-read", "command": "cat child.go", "status": "completed"}}}}})
					}
					continue
				}
				// fixture-thread-history.json maps a thread ID to its metadata and
				// turns (newest first); without it the fixture has no paged history.
				var threads map[string]struct {
					Thread map[string]any `json:"thread"`
					Turns  []any          `json:"turns"`
				}
				body, err := os.ReadFile("fixture-thread-history.json")
				ok := false
				entry := threads[""]
				if err == nil && json.Unmarshal(body, &threads) == nil {
					entry, ok = threads[StringValue(params["threadId"])]
				}
				if !ok {
					send(map[string]any{"id": value["id"], "error": map[string]any{"code": -32601, "message": method + " is not supported yet"}})
					continue
				}
				if method == "thread/read" {
					send(map[string]any{"id": value["id"], "result": map[string]any{"thread": entry.Thread}})
					continue
				}
				if method == "thread/items/read" || method == "thread/items/list" {
					if method == "thread/items/read" {
						if _, err := os.Stat("unsupported-item-read"); err == nil {
							send(map[string]any{"id": value["id"], "error": map[string]any{"code": -32601, "message": "unsupported item read"}})
							continue
						}
					}
					var data []any
					for _, raw := range entry.Turns {
						turn, _ := raw.(map[string]any)
						if turn["id"] != params["turnId"] {
							continue
						}
						items, _ := turn["items"].([]any)
						for _, rawItem := range items {
							item, _ := rawItem.(map[string]any)
							keep := method == "thread/items/list"
							ids, _ := params["itemIds"].([]any)
							for _, id := range ids {
								keep = keep || id == item["id"]
							}
							if keep {
								data = append(data, map[string]any{"turnId": turn["id"], "item": item})
							}
						}
					}
					send(map[string]any{"id": value["id"], "result": map[string]any{"data": data}})
					continue
				}
				start, _ := strconv.Atoi(StringValue(params["cursor"]))
				limit, _ := params["limit"].(float64)
				end := min(len(entry.Turns), start+max(1, int(limit)))
				var next any
				if end < len(entry.Turns) {
					next = strconv.Itoa(end)
				}
				send(map[string]any{"id": value["id"], "result": map[string]any{"data": entry.Turns[min(start, end):end], "nextCursor": next}})
			case "thread/start", "thread/resume":
				if method == "thread/resume" {
					if provider, err := os.ReadFile("fixture-resume-provider"); err == nil && StringValue(params["modelProvider"]) == "" {
						send(map[string]any{"id": value["id"], "error": map[string]any{"code": -32600, "message": fmt.Sprintf("This chat uses model provider “%s”, which is no longer configured. Restore this provider’s configuration to continue.", provider)}})
						continue
					}
					thread = StringValue(params["threadId"])
				}
				model := StringValue(params["model"])
				if model == "" {
					model = "test-model"
				}
				sandbox := map[string]string{"workspace-write": "workspaceWrite", "read-only": "readOnly", "danger-full-access": "dangerFullAccess"}[StringValue(params["sandbox"])]
				response := map[string]any{"thread": map[string]any{"id": thread}, "model": model, "approvalsReviewer": params["approvalsReviewer"], "approvalPolicy": params["approvalPolicy"], "sandbox": map[string]any{"type": sandbox}}
				if data, err := os.ReadFile("fixture-applied-permissions.json"); err == nil {
					_ = json.Unmarshal(data, &response)
				}
				send(map[string]any{"id": value["id"], "result": response})
				// Replayed output must not be attached to the next user turn.
				send(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": thread, "turnId": "old-turn", "itemId": "old-item", "delta": "STALE"}})
			case "thread/goal/set", "thread/goal/get", "thread/goal/clear":
				if _, err := os.Stat("unsupported-goal"); err == nil {
					send(map[string]any{"id": value["id"], "error": map[string]any{"code": -32601, "message": "unsupported native goal"}})
					continue
				}
				if method == "thread/goal/set" {
					goal = map[string]any{"objective": params["objective"], "status": params["status"]}
				} else if method == "thread/goal/clear" {
					goal = nil
				}
				send(map[string]any{"id": value["id"], "result": map[string]any{"goal": goal}})
			case "turn/start", "review/start":
				// Handled below.
			default:
				continue
			}
			if method != "turn/start" && method != "review/start" {
				continue
			}
		} else if method == "control_request" {
			if NestedString(value, "request", "subtype") == "get_skills_dialog" {
				if _, err := os.Stat("unsupported-skills-dialog"); err == nil {
					send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "error", "request_id": value["request_id"], "error": "unsupported control request"}})
				} else {
					send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": value["request_id"], "response": map[string]any{"skills": append([]any{
						map[string]any{"name": "project:check", "display_name": "project:check", "description": "Project check", "source": "project", "state": "on", "advertised": true, "handles": map[string]any{}},
					}, append(libraryFixtureSkills(libraryPlugins, true), fixtureNativeMCPs()...)...)}}})
				}
				continue
			}
			if NestedString(value, "request", "subtype") == "set_permission_mode" {
				mode := NestedString(value, "request", "mode")
				if _, err := os.Stat("reject-auto"); err == nil && mode == "auto" {
					send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "error", "request_id": value["request_id"], "error": "fixture project policy denied auto"}})
					continue
				}
				claudeMode = mode
				send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": value["request_id"], "response": map[string]any{"mode": mode}}})
				continue
			}
			if NestedString(value, "request", "subtype") == "set_model" && NestedString(value, "request", "model") == "reject-model" {
				send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "error", "request_id": value["request_id"], "error": "fixture model rejected"}})
				continue
			}
			if NestedString(value, "request", "subtype") == "set_model" {
				claudeModel = NestedString(value, "request", "model")
				if claudeModel == "" {
					claudeModel = "test-model"
				}
			}
			if NestedString(value, "request", "subtype") == "apply_flag_settings" {
				if claudeModel == "reject-effort" {
					send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "error", "request_id": value["request_id"], "error": "fixture effort rejected"}})
					continue
				}
				claudeEffort = NestedString(value, "request", "settings", "effortLevel")
				if claudeEffort == "" {
					claudeEffort = "high"
				}
			}
			body := map[string]any{"models": []any{map[string]any{"value": "test-claude", "displayName": "Test Claude", "description": "Fixture Claude model", "supportedEffortLevels": []string{"low", "high"}}}}
			if NestedString(value, "request", "subtype") == "initialize" {
				initialization, _ := value["request"].(map[string]any)
				forwardSubagentText = initialization["forwardSubagentText"] == true
				claudeHooks, _ = initialization["hooks"].(map[string]any)
				body["current_permission_mode"] = claudeMode
				if _, err := os.Stat("fixture-notes-permission-mismatch"); err == nil {
					body["current_permission_mode"] = "acceptEdits"
				}
				body["commands"] = []any{
					map[string]any{"name": "code-review", "description": "Review code changes", "argumentHint": "[target]", "aliases": []any{"review"}, "builtin": true},
					map[string]any{"name": "loop", "description": "Run a prompt on a recurring interval", "argumentHint": "[interval] [prompt]", "builtin": true},
					map[string]any{"name": "deep-research", "description": "Research a topic and write a cited report", "argumentHint": "[topic]", "builtin": true},
					map[string]any{"name": "compact", "description": "Compact native context", "builtin": true},
					map[string]any{"name": "context", "description": "Context usage", "builtin": true},
					map[string]any{"name": "model", "description": "Select model", "builtin": true},
					map[string]any{"name": "simplify", "description": "Simplify changes", "argumentHint": "[target]", "aliases": []any{"tidy"}, "builtin": true},
					map[string]any{"name": "project:check", "description": "Project check", "builtin": false},
				}
				body["commands"] = append(body["commands"].([]any), append(libraryFixtureSkills(libraryPlugins, true), fixtureNativeMCPs()...)...)
				if _, err := os.Stat("unsupported-goal"); os.IsNotExist(err) {
					body["commands"] = append(body["commands"].([]any), map[string]any{"name": "goal", "builtin": true})
				}
			}
			if NestedString(value, "request", "subtype") == "get_settings" {
				effort := claudeEffort
				if claudeModel == "clamp-effort" {
					effort = "low"
				}
				_, policyErr := os.Stat("fixture-notes-hooks-enabled")
				body = map[string]any{"applied": map[string]any{"model": claudeModel, "effort": effort, "permissionMode": claudeMode},
					"effective": map[string]any{"disableAllHooks": hooksDisabled && os.IsNotExist(policyErr)}}
			}
			if NestedString(value, "request", "subtype") == "mcp_status" {
				servers := []any{}
				if _, err := os.Stat("fixture-notes-mcp-enabled"); err == nil {
					servers = append(servers, map[string]any{"name": "fixture", "status": "disabled"})
				}
				body = map[string]any{"mcpServers": servers}
			}
			send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": value["request_id"], "response": body}})
			continue
		} else if method != "user" {
			continue
		}
		turn++
		turnID := fmt.Sprintf("fixture-turn-%d", turn)
		prompt := NestedString(value, "message", "content")
		if parts, ok := value["message"].(map[string]any); ok && prompt == "" {
			if blocks, ok := parts["content"].([]any); ok && len(blocks) > 0 {
				first, _ := blocks[0].(map[string]any)
				prompt = StringValue(first["text"])
			}
		}
		slash := chatmodel.ParseSlashCommand(prompt)
		forkedReview := !codex && slash != nil && (slash.Name == "code-review" || slash.Name == "review")
		if codex {
			input, _ := params["input"].([]any)
			if len(input) > 0 {
				part, _ := input[0].(map[string]any)
				prompt = StringValue(part["text"])
			}
			if strings.Contains(prompt, "queued-delta") {
				send(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{
					"threadId": thread, "turnId": turnID, "itemId": "reply", "delta": "Queued ",
				}})
			}
			send(map[string]any{"id": value["id"], "result": map[string]any{"turn": map[string]any{"id": turnID, "status": "inProgress"}}})
		} else if turn == 1 && !forkedReview {
			send(map[string]any{"type": "system", "subtype": "init", "session_id": thread, "model": claudeModel})
		}
		if attentionText, handled := attentionMCP.prompt(prompt); handled {
			prompt = attentionText
		}
		if strings.Contains(prompt, "subagent-live") {
			fixtureLiveTasks(codex, prompt, thread, turnID, send, childPolls)
			continue
		}
		if !codex && strings.HasPrefix(prompt, "background-live") {
			fixtureBackgroundTasks(prompt, thread, send)
			continue
		}
		if !codex && strings.HasPrefix(prompt, "resume-background") {
			// An orphaned task's synthetic resume turn ends before the newly
			// queued user message starts, exactly as in Claude Code 2.1.333.
			send(map[string]any{"type": "result", "subtype": "success", "num_turns": 0, "result": ""})
			send(map[string]any{"type": "command_lifecycle", "command_uuid": value["uuid"], "state": "queued"})
			send(map[string]any{"type": "result", "subtype": "success", "user_message_uuid": "older-input", "result": ""})
			send(map[string]any{"type": "command_lifecycle", "command_uuid": value["uuid"], "state": "started"})
			reply := "Conversation resumed"
			if strings.Contains(prompt, "empty-reply") {
				reply = ""
			}
			send(map[string]any{"type": "assistant", "message": map[string]any{"id": "resumed-reply", "content": []any{map[string]any{"type": "text", "text": reply}}}})
			send(map[string]any{"type": "result", "subtype": "success", "user_message_uuid": value["uuid"], "result": reply})
			continue
		}
		if !codex {
			if forkedReview {
				fixtureForkedReview(prompt, thread, turnID, claudeModel, forwardSubagentText, claudeHooks, scanner.Scan, scanner.Bytes, send)
				continue
			}
			if slash := chatmodel.ParseSlashCommand(prompt); slash != nil && (slash.Name == "context" || slash.Name == "compact" || slash.Name == "model") {
				if slash.Name == "model" && slash.Arguments != "" {
					claudeModel = slash.Arguments
				}
				send(map[string]any{"type": "result", "subtype": "success", "session_id": thread, "result": "Native command: " + slash.Name})
				continue
			}
			command, _ := chatmodel.ParseGoalCommand(prompt)
			if command != nil {
				if command.Action == "set" {
					goal = command.Objective
				} else {
					text := "No goal set."
					if command.Action == "clear" {
						goal, text = nil, "Goal cleared."
					} else if goal != nil {
						text = fmt.Sprint(goal)
					}
					send(map[string]any{"type": "assistant", "message": map[string]any{"model": "<synthetic>", "content": []any{map[string]any{"type": "text", "text": text}}}})
					send(map[string]any{"type": "result", "subtype": "success", "session_id": thread, "result": text, "local_command": "goal"})
					continue
				}
			}
		}
		if strings.Contains(prompt, "spawn-child") {
			child := exec.Command("sleep", "30")
			if child.Start() != nil {
				os.Exit(4)
			}
			_ = os.WriteFile("child-pid.txt", []byte(fmt.Sprint(child.Process.Pid)), 0o600)
		}
		if strings.Contains(prompt, "silent-task") {
			time.Sleep(300 * time.Millisecond)
		}
		notify := func(method string, params map[string]any) {
			params["threadId"], params["turnId"] = thread, turnID
			send(map[string]any{"method": method, "params": params})
		}
		if strings.Contains(prompt, "compact-stream") {
			if codex {
				// Other threads/turns must not change this run's state.
				send(map[string]any{"method": "item/started", "params": map[string]any{"threadId": "other-thread", "turnId": turnID, "item": map[string]any{"type": "contextCompaction"}}})
				send(map[string]any{"method": "item/started", "params": map[string]any{"threadId": thread, "turnId": "other-turn", "item": map[string]any{"type": "contextCompaction"}}})
				for i := 0; i < 2; i++ {
					notify("item/started", map[string]any{"item": map[string]any{"type": "contextCompaction", "id": "compact"}})
				}
				if strings.Contains(prompt, "legacy-end") {
					send(map[string]any{"method": "thread/compacted", "params": map[string]any{"threadId": thread}})
				} else if !strings.Contains(prompt, "no-end") {
					notify("item/completed", map[string]any{"item": map[string]any{"type": "contextCompaction", "id": "compact", "text": "INTERNAL COMPACTION SUMMARY"}})
				}
			} else {
				send(map[string]any{"type": "system", "subtype": "status", "status": "compacting", "parent_tool_use_id": "nested-tool"})
				for i := 0; i < 2; i++ {
					send(map[string]any{"type": "system", "subtype": "status", "status": "compacting"})
				}
				send(map[string]any{"type": "assistant", "isCompactSummary": true, "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "INTERNAL COMPACTION SUMMARY"}}}})
				send(map[string]any{"type": "user", "isCompactSummary": true, "message": map[string]any{"content": "INTERNAL COMPACTION SUMMARY"}})
				if strings.Contains(prompt, "legacy-end") {
					send(map[string]any{"type": "system", "subtype": "status", "status": nil})
				} else if !strings.Contains(prompt, "no-end") {
					send(map[string]any{"type": "system", "subtype": "compact_boundary"})
				}
			}
		}
		text := "Hello world"
		if codex && params["outputSchema"] != nil {
			if response, err := os.ReadFile("fixture-structured-response.json"); err == nil {
				text = string(response)
			}
		}
		if !codex && strings.Contains(prompt, "refusal-dialog") {
			send(map[string]any{"type": "stream_event", "event": map[string]any{"type": "message_start", "message": map[string]any{"id": "refused-message"}}})
			send(map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": "Retracted refusal."}}})
			send(map[string]any{"type": "assistant", "uuid": "refused-wire-uuid", "message": map[string]any{"id": "refused-message", "content": []any{map[string]any{"type": "text", "text": "Retracted refusal."}}}})
			send(map[string]any{"type": "control_request", "request_id": "dialog-1", "request": map[string]any{"subtype": "request_user_dialog", "dialog_kind": "refusal_fallback_prompt", "payload": map[string]any{"originalModel": "original", "fallbackModel": "fallback", "retractedMessageUuids": []string{"refused-wire-uuid"}}}})
			if !scanner.Scan() {
				os.Exit(8)
			}
			var reply map[string]any
			_ = json.Unmarshal(scanner.Bytes(), &reply)
			log(map[string]any{"method": "dialog-reply", "value": reply})
			send(map[string]any{"type": "stream_event", "event": map[string]any{"type": "message_stop"}})
		}
		if strings.Contains(prompt, "large-reply") {
			text = strings.Repeat("x", 900_000)
		}
		if strings.Contains(prompt, "block-task") || strings.Contains(prompt, "exit-task") {
			text = "Partial reply"
		}
		if strings.Contains(prompt, "message-timeline") {
			for i, message := range []string{"Checking.", "One more check.", "Done."} {
				if i == 1 && strings.Contains(prompt, "result-only-suffix") {
					message += " Done."
				}
				id, phase := fmt.Sprintf("message-%d", i), "commentary"
				if i == 2 {
					phase = "final_answer"
					if !codex && strings.Contains(prompt, "result-only") {
						break
					}
				}
				if codex {
					notify("item/started", map[string]any{"item": map[string]any{"type": "agentMessage", "id": id}})
					if i != 1 && !strings.Contains(prompt, "full-only") {
						notify("item/agentMessage/delta", map[string]any{"itemId": id, "delta": message[:2]})
					}
					notify("item/completed", map[string]any{"item": map[string]any{"type": "agentMessage", "id": id, "text": message, "phase": phase}})
				} else {
					send(map[string]any{"type": "stream_event", "event": map[string]any{"type": "message_start", "message": map[string]any{"id": id}}})
					if i != 1 && !strings.Contains(prompt, "full-only") {
						send(map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": message[:2]}}})
					}
					content := []any{map[string]any{"type": "text", "text": message}}
					reason := "end_turn"
					if i < 2 {
						reason = "tool_use"
						content = append(content, map[string]any{"type": "tool_use", "id": fmt.Sprintf("tool-%d", i), "name": "Read", "input": map[string]any{"file_path": "main.go"}})
					}
					send(map[string]any{"type": "stream_event", "event": map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": reason}}})
					send(map[string]any{"type": "assistant", "message": map[string]any{"id": id, "model": claudeModel, "content": content, "stop_reason": reason}})
				}
				if i < 2 {
					if codex {
						notify("item/started", map[string]any{"item": map[string]any{"id": fmt.Sprintf("tool-%d", i), "type": "commandExecution", "command": "pwd"}})
						notify("item/completed", map[string]any{"item": map[string]any{"id": fmt.Sprintf("tool-%d", i), "type": "commandExecution", "command": "pwd", "aggregatedOutput": "workspace"}})
					} else {
						send(map[string]any{"type": "user", "message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": fmt.Sprintf("tool-%d", i), "content": "workspace"}}}})
					}
				}
			}
			if codex {
				notify("turn/completed", map[string]any{"turn": map[string]any{"id": turnID, "status": "completed"}})
			} else {
				send(map[string]any{"type": "result", "subtype": "success", "session_id": thread, "result": "Done."})
			}
			continue
		}
		if codex {
			notify := func(method string, params map[string]any) {
				params["threadId"], params["turnId"] = thread, turnID
				send(map[string]any{"method": method, "params": params})
			}
			notify("item/started", map[string]any{"item": map[string]any{"id": "reasoning", "type": "reasoning", "summary": []any{}}})
			notify("item/reasoning/summaryTextDelta", map[string]any{"itemId": "reasoning", "summaryIndex": 0, "delta": "Checking the fixture"})
			notify("item/reasoning/summaryTextDelta", map[string]any{"itemId": "reasoning", "summaryIndex": 0, "delta": " before running the tool."})
			notify("item/completed", map[string]any{"item": map[string]any{"id": "reasoning", "type": "reasoning", "summary": []any{map[string]any{"text": "Checking the fixture before running the tool."}}}})
			if params["outputSchema"] == nil {
				notify("item/started", map[string]any{"item": map[string]any{"id": "tool", "type": "commandExecution", "command": []string{"git", "status", "--short"}}})
				notify("item/commandExecution/outputDelta", map[string]any{"itemId": "tool", "delta": "fixture output\n"})
			}
			if strings.Contains(prompt, "restated-items") {
				// Completions that restate what was streamed rather than continue it.
				notify("item/started", map[string]any{"item": map[string]any{"id": "sections", "type": "reasoning", "summary": []any{}}})
				notify("item/reasoning/summaryTextDelta", map[string]any{"itemId": "sections", "summaryIndex": 0, "delta": "First section"})
				notify("item/reasoning/summaryTextDelta", map[string]any{"itemId": "sections", "summaryIndex": 1, "delta": "Second section"})
				notify("item/completed", map[string]any{"item": map[string]any{"id": "sections", "type": "reasoning", "summary": []any{map[string]any{"text": "First section"}, map[string]any{"text": "Second section"}}}})
				notify("item/completed", map[string]any{"item": map[string]any{"id": "tool", "type": "commandExecution", "command": []string{"git", "status", "--short"}, "aggregatedOutput": "", "exitCode": 0, "status": "completed"}})
				notify("item/started", map[string]any{"item": map[string]any{"id": "rerun", "type": "commandExecution", "command": []string{"go", "test"}}})
				notify("item/commandExecution/outputDelta", map[string]any{"itemId": "rerun", "delta": "streamed\n"})
				notify("item/completed", map[string]any{"item": map[string]any{"id": "rerun", "type": "commandExecution", "command": []string{"go", "test"}, "aggregatedOutput": "final\n", "exitCode": 1, "status": "failed"}})
			}
			if strings.Contains(prompt, "file-change") {
				notify("item/started", map[string]any{"item": map[string]any{"id": "file-change", "type": "fileChange"}})
				notify("item/fileChange/patchUpdated", map[string]any{"itemId": "file-change", "changes": []any{map[string]any{"path": "main.go", "diff": "@@ -1 +1 @@\n-old\n+new"}}})
				notify("item/completed", map[string]any{"item": map[string]any{"id": "file-change", "type": "fileChange", "changes": []any{map[string]any{"path": "main.go", "diff": "@@ -1 +1 @@\n-old\n+new"}}}})
			}
			kind := "agentMessage"
			if strings.Contains(prompt, "full-only") {
				kind = "agent_message"
			} else {
				notify("item/agentMessage/delta", map[string]any{"itemId": "reply", "delta": text})
			}
			if strings.Contains(prompt, "queued-delta") {
				text = "Queued " + text
			}
			notify("item/completed", map[string]any{"item": map[string]any{"id": "reply", "type": kind, "text": text}})
			if strings.Contains(prompt, "multiple-items") {
				notify("item/completed", map[string]any{"item": map[string]any{"id": "reply-2", "type": "agentMessage", "text": " More"}})
			}
		} else {
			if !strings.Contains(prompt, "full-only") {
				send(map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": text}}})
			}
			if !hooksDisabled || strings.Contains(prompt, "unexpected-notes-tool") {
				content := []any{map[string]any{"type": "tool_use", "id": "tool", "name": "Read"}}
				if strings.Contains(prompt, "thinking-tool") {
					content = append([]any{map[string]any{"type": "thinking", "thinking": "Fixture thought"}}, content...)
				}
				send(map[string]any{"type": "assistant", "message": map[string]any{"model": claudeModel, "content": content}})
			}
			if strings.Contains(prompt, "structured-diff") {
				send(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "tool", "content": "edited"}}}, "toolUseResult": map[string]any{"filePath": "main.go", "structuredPatch": []any{map[string]any{"oldStart": 1, "oldLines": 1, "newStart": 1, "newLines": 1, "lines": []any{"-old", "+new"}}}}})
			}
		}
		if strings.Contains(prompt, "exit-task") {
			os.Exit(7)
		}
		if strings.Contains(prompt, "block-task") {
			time.Sleep(time.Hour)
		}
		// 模拟没有预先授权的 MCP 调用，使用收到本回合消息时的有效权限模式。
		mcpApproval := !codex && strings.Contains(prompt, "mcp-approval-test") &&
			permissionPrompts == "host" && permissionPromptTool == "stdio" &&
			(claudeMode == "manual" || claudeMode == "default" || claudeMode == "acceptEdits")
		if strings.Contains(prompt, "permission-test") || mcpApproval {
			if codex {
				send(map[string]any{"id": "permission-1", "method": "item/commandExecution/requestApproval", "params": map[string]any{"threadId": thread, "turnId": turnID, "command": "echo permission-check", "reason": "Fixture permission check"}})
			} else {
				request := map[string]any{"subtype": "can_use_tool", "tool_name": "Bash", "input": map[string]any{"command": "echo permission-check"}}
				if mcpApproval {
					request["tool_name"], request["tool_use_id"] = "mcp__spool_code_mode_fixture__search", "mcp-search"
					request["input"] = map[string]any{"query": "admin.settings.get"}
				}
				send(map[string]any{"type": "control_request", "request_id": "permission-1", "request": request})
			}
			if !scanner.Scan() {
				os.Exit(8)
			}
			var reply map[string]any
			_ = json.Unmarshal(scanner.Bytes(), &reply)
			log(map[string]any{"method": "permission-reply", "value": reply})
		}
		lateSteer := ""
		if strings.Contains(prompt, "steer-wait") || strings.Contains(prompt, "steer-late") || strings.Contains(prompt, "steer-hold") {
			// The running turn takes one more user message before it ends.
			if !scanner.Scan() {
				os.Exit(8)
			}
			var steer map[string]any
			_ = json.Unmarshal(scanner.Bytes(), &steer)
			log(map[string]any{"method": "steer", "value": steer})
			// A held message is accepted, and the model never gets to it.
			hold := strings.Contains(prompt, "steer-hold")
			if strings.Contains(prompt, "steer-ack-gate") {
				for {
					if _, err := os.Stat("fixture-steer-release"); err == nil {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
			}
			if codex {
				rejected := strings.Contains(prompt, "steer-rejected")
				if rejected {
					send(map[string]any{"id": steer["id"], "error": map[string]any{"message": "no active turn"}})
				} else {
					send(map[string]any{"id": steer["id"], "result": map[string]any{"turnId": turnID}})
				}
				// Codex adds the message to the turn once the model is about to see it.
				steerParams, _ := steer["params"].(map[string]any)
				item := map[string]any{"id": "steer-input", "type": "userMessage", "content": steerParams["input"]}
				if !strings.Contains(prompt, "steer-unnamed") {
					item["clientId"] = steerParams["clientUserMessageId"]
				}
				if !hold && !rejected {
					notify("item/started", map[string]any{"item": item})
					notify("item/completed", map[string]any{"item": item})
				}
			} else {
				send(map[string]any{"type": "command_lifecycle", "command_uuid": steer["uuid"], "state": "queued"})
				if strings.Contains(prompt, "steer-late") {
					lateSteer = StringValue(steer["uuid"])
				} else if strings.Contains(prompt, "steer-cancelled") {
					// The message leaves the queue without any turn taking it.
					send(map[string]any{"type": "command_lifecycle", "command_uuid": steer["uuid"], "state": "cancelled"})
					if strings.Contains(prompt, "steer-finish-gate") {
						for {
							if _, err := os.Stat("fixture-steer-finish"); err == nil {
								break
							}
							time.Sleep(5 * time.Millisecond)
						}
					}
				} else if !hold {
					send(map[string]any{"type": "command_lifecycle", "command_uuid": steer["uuid"], "state": "started"})
				}
			}
			if hold {
				time.Sleep(time.Hour)
			}
		}
		if codex && strings.Contains(prompt, "mcp-elicitation") {
			requestParams := map[string]any{
				"threadId": thread, "serverName": "computer-use", "mode": "form",
				"message":         "Allow Computer Use to use Calculator?",
				"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			}
			if data, err := os.ReadFile("fixture-elicitation.json"); err == nil {
				_ = json.Unmarshal(data, &requestParams)
			}
			send(map[string]any{"id": "elicitation-1", "method": "mcpServer/elicitation/request", "params": requestParams})
			if !scanner.Scan() {
				os.Exit(8)
			}
			var reply map[string]any
			_ = json.Unmarshal(scanner.Bytes(), &reply)
			log(map[string]any{"method": "elicitation-reply", "value": reply})
		}
		if codex {
			terminal := map[string]any{"id": turnID, "status": "completed"}
			if strings.Contains(prompt, "failed-turn") {
				terminal["status"] = "failed"
				terminal["error"] = map[string]any{"message": "fixture failure"}
			}
			if strings.Contains(prompt, "conflicting-terminal") {
				terminal["items"] = []any{map[string]any{"id": "reply", "type": "agentMessage", "text": "different final message"}}
			}
			notify("turn/completed", map[string]any{"turn": terminal})
		} else {
			subtype := "success"
			if strings.Contains(prompt, "failed-turn") {
				subtype = "error_during_execution"
			}
			send(map[string]any{"type": "result", "subtype": subtype, "session_id": thread, "result": text, "errors": []string{"fixture failure"}})
			if strings.Contains(prompt, "idle-tool-hook") {
				for i := 0; i < 300; i++ {
					send(map[string]any{"type": "system", "subtype": "heartbeat"})
				}
				fixtureToolHook(claudeHooks, "PreToolUse", "", "idle-read", map[string]any{"file_path": "idle.go"}, scanner.Scan, scanner.Bytes, send)
				if err := os.WriteFile("fixture-idle-hook-ack", nil, 0o600); err != nil {
					panic(err)
				}
			}
			if lateSteer != "" {
				// Claude Code answers a message the turn never took in a turn of its own.
				send(map[string]any{"type": "command_lifecycle", "command_uuid": lateSteer, "state": "started"})
				send(map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": " Steered"}}})
				send(map[string]any{"type": "result", "subtype": "success", "session_id": thread, "result": " Steered"})
			}
		}
		if strings.Contains(prompt, "idle-chatter") {
			chatter.Do(func() {
				go func() {
					for {
						time.Sleep(10 * time.Millisecond)
						send(map[string]any{"method": "thread/status/changed", "type": "system", "subtype": "heartbeat"})
					}
				}()
			})
		}
	}
	os.Exit(0)
}

func fixtureNativeMCPs() []any {
	if _, err := os.Stat("fixture-native-mcps"); err != nil {
		return nil
	}
	return []any{map[string]any{"name": "mcps", "display_name": "mcps", "description": "Native MCP inspection Skill", "source": "project", "state": "on", "advertised": true}}
}

func scannerFor(reader io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 24*1024*1024)
	return scanner
}

func StringValue(value any) string {
	text, _ := value.(string)
	return text
}

func NestedString(value map[string]any, keys ...string) string {
	var current any = value
	for _, key := range keys {
		object, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current = object[key]
	}
	return StringValue(current)
}
