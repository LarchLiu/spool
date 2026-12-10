package agentfixture

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
)

// 使用 Claude mcp_status 和 Codex ListMcpServerStatusResponse 的原生字段。
// 仅存在配置不能视为连接成功。
type libraryFixtureMCP struct {
	names []string
	polls int
}

func newLibraryFixtureMCP() *libraryFixtureMCP {
	state := &libraryFixtureMCP{}
	for i, arg := range os.Args[:len(os.Args)-1] {
		if arg != "--mcp-config" {
			continue
		}
		body, err := os.ReadFile(os.Args[i+1])
		if err != nil {
			body = []byte(os.Args[i+1])
		}
		var config struct {
			Servers map[string]any `json:"mcpServers"`
		}
		if json.Unmarshal(body, &config) == nil {
			for name := range config.Servers {
				state.names = append(state.names, name)
			}
		}
	}
	slices.Sort(state.names)
	return state
}

func (s *libraryFixtureMCP) configureCodex(params map[string]any) {
	config, _ := params["config"].(map[string]any)
	for key, value := range config {
		if !strings.HasPrefix(key, "mcp_servers.") || !strings.HasSuffix(key, ".enabled") || value != true {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(key, "mcp_servers."), ".enabled")
		if !slices.Contains(s.names, name) {
			s.names = append(s.names, name)
		}
	}
	slices.Sort(s.names)
}

func (s *libraryFixtureMCP) respond(codex bool, value map[string]any, send func(any)) bool {
	params, _ := value["params"].(map[string]any)
	if codex && (value["method"] == "thread/start" || value["method"] == "thread/resume") {
		s.configureCodex(params)
	}
	marker := ""
	if codex && value["method"] == "initialize" || !codex && NestedString(value, "request", "subtype") == "initialize" {
		marker = "fixture-library-mcp-startup-error"
	} else if codex && (value["method"] == "thread/start" || value["method"] == "thread/resume") {
		marker = "fixture-library-mcp-thread-error"
	}
	if marker != "" {
		if body, err := os.ReadFile(marker); err == nil {
			if codex {
				send(map[string]any{"id": value["id"], "error": map[string]any{"code": -32603, "message": string(body)}})
			} else {
				send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "error", "request_id": value["request_id"], "error": string(body)}})
			}
			return true
		}
	}
	if codex && value["method"] != "mcpServerStatus/list" || !codex && NestedString(value, "request", "subtype") != "mcp_status" {
		return false
	}
	var options struct {
		Status    string            `json:"status"`
		Overrides map[string]string `json:"overrides"`
		Pending   int               `json:"pending"`
		Paginate  bool              `json:"paginate"`
	}
	if body, err := os.ReadFile("fixture-library-mcp.json"); err == nil {
		_ = json.Unmarshal(body, &options)
	}
	if options.Status == "unsupported" {
		// 原生 CLI 的诊断可能含凭据，验证调用者不会将原始内容返回给用户。
		err := "unsupported MCP status; Authorization=private-http-secret API_KEY=private-stdio-secret"
		if codex {
			send(map[string]any{"id": value["id"], "error": map[string]any{"code": -32601, "message": err}})
		} else {
			send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "error", "request_id": value["request_id"], "error": err}})
		}
		return true
	}
	s.polls++
	rows := []any{}
	if len(s.names) != 0 || options.Status != "" {
		rows = append(rows, map[string]any{"name": "unrelated-native-server", "status": "failed", "runtimeStatus": "failed"})
	}
	for _, name := range s.names {
		if codex && params["serverName"] != nil && params["serverName"] != name {
			continue
		}
		status := options.Status
		if status == "" {
			status = "connected"
		}
		for id, override := range options.Overrides {
			if strings.Contains(name, id) {
				status = override
			}
		}
		if s.polls <= options.Pending {
			status = "starting"
		}
		if status == "missing" {
			continue
		}
		row := map[string]any{"name": name}
		if codex {
			row["runtimeStatus"], row["toolsError"] = status, nil
			row["tools"] = map[string]any{}
			if status == "tools-error" {
				row["runtimeStatus"], row["toolsError"] = "connected", "private-http-secret"
			}
			if status == "legacy" {
				delete(row, "runtimeStatus")
			}
		} else {
			if status == "starting" {
				status = "pending"
			}
			if status == "authenticationRequired" {
				status = "needs-auth"
			}
			row["status"] = status
			row["error"] = "private-http-secret private-stdio-secret"
			row["config"] = map[string]any{"headers": map[string]string{"Authorization": "private-http-secret"}}
			if status == "legacy" {
				delete(row, "status")
			}
		}
		rows = append(rows, row)
	}
	if codex {
		var cursor any
		if options.Paginate && params["cursor"] == nil {
			rows, cursor = rows[:1], "bound-server-page"
		} else if options.Paginate {
			rows = rows[1:]
		}
		var data any = rows
		if options.Status == "malformed" {
			data = "private-http-secret"
		}
		send(map[string]any{"id": value["id"], "result": map[string]any{"data": data, "nextCursor": cursor}})
	} else {
		// 会议 fixture 故意不配置 MCP；验证空状态，不加入普通对话的无关服务器。
		if len(s.names) == 0 && options.Status == "" {
			rows = []any{}
		}
		if _, err := os.Stat("fixture-notes-mcp-enabled"); err == nil {
			rows = append(rows, map[string]any{"name": "fixture", "status": "disabled"})
		}
		var data any = rows
		if options.Status == "malformed" {
			data = "private-http-secret"
		}
		send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": value["request_id"], "response": map[string]any{"mcpServers": data}}})
	}
	return true
}
