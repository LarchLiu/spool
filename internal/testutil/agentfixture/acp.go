package agentfixture

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

type acpFixtureTurn struct {
	id     any
	text   string
	cancel chan struct{}
	once   sync.Once
}

// 仅模拟协议和 owned 子进程，不实现或替代 Spool 业务授权。
func runACPFixture(send func(any), rawLog func(map[string]any)) {
	var mu, logMu sync.Mutex
	log := func(value map[string]any) { logMu.Lock(); defer logMu.Unlock(); rawLog(value) }
	var active, background *acpFixtureTurn
	subagents := false
	permissions := make(map[string]chan map[string]any)
	session := os.Getenv("SPOOL_TEST_ACP_SESSION")
	if session == "" {
		session = "opaque:session/中文 value"
	} else if session == "process" {
		session = fmt.Sprintf("fixture-acp-%d", os.Getpid())
	}
	token := ""
	attentionMCP := newAttentionFixtureMCP()
	features := os.Getenv("SPOOL_TEST_ACP_FEATURES") == "1"
	thinking := os.Getenv("SPOOL_TEST_ACP_THINKING")
	if thinking == "" {
		thinking = "thinking"
	}
	// 按输入选择真实 wire 身份；由宿主测试独立准备对应的原生记录。
	messageIDs := make(map[string]string)
	if value := os.Getenv("SPOOL_TEST_ACP_MESSAGE_IDS"); value != "" {
		if err := json.Unmarshal([]byte(value), &messageIDs); err != nil {
			panic(err)
		}
	}
	fast := true
	config := func() []any {
		options := []any{
			map[string]any{"type": "select", "id": "model", "name": "Model", "category": "model", "currentValue": "provider/模型", "options": []any{map[string]any{"value": "provider/模型", "name": "Fixture"}}},
			map[string]any{"type": "select", "id": "effort", "name": "Thought level", "category": "thought_level", "currentValue": "off", "options": []any{map[string]any{"value": "off", "name": "Off"}}},
		}
		if features {
			options = append(options, map[string]any{"type": "boolean", "id": "actual-speed-id", "name": "Fast", "category": "speed", "currentValue": fast})
		}
		return options
	}
	response := func(id any, result any) { send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result}) }
	update := func(value any) {
		send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": session, "update": value}})
	}
	text := func(value string) {
		update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": value}})
	}
	end := func(turn *acpFixtureTurn, reason string) {
		mu.Lock()
		if active == turn {
			active = nil
		}
		mu.Unlock()
		response(turn.id, map[string]any{"stopReason": reason})
	}
	cancelled := func(turn *acpFixtureTurn) {
		update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tool:1", "status": "failed"})
		text("cancelled tail")
		end(turn, "cancelled")
	}
	prompt := func(turn *acpFixtureTurn) {
		text := func(value string) {
			chunk := map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": value}}
			if id := messageIDs[turn.text]; id != "" {
				chunk["messageId"] = id
			}
			update(chunk)
		}
		if attentionText, handled := attentionMCP.prompt(turn.text); handled {
			text(attentionText)
			end(turn, "end_turn")
			return
		}
		if turn.text == "subagents" || turn.text == "subagents-background" || turn.text == "subagents-ignore-cancel" || turn.text == "subagents-split-background" {
			if !subagents {
				text("root-only")
				end(turn, "end_turn")
				return
			}
			childUpdate := func(id string, value any) {
				send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": id, "update": value}})
			}
			state := func(value string) {
				update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": "child", "title": "Worker", "capabilities": map[string]any{"cancel": map[string]any{}}, "state": map[string]any{"state": value}})
			}
			state("running")
			initialText := "parent"
			if turn.text == "subagents-split-background" {
				initialText = "fixture-"
			}
			update(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "shared", "content": map[string]any{"type": "text", "text": initialText}})
			if turn.text != "subagents-split-background" {
				update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "shared", "title": "Parent tool", "status": "completed"})
			}
			mu.Lock()
			background = turn
			mu.Unlock()
			defer func() {
				mu.Lock()
				if background == turn {
					background = nil
				}
				mu.Unlock()
			}()
			if turn.text == "subagents-background" || turn.text == "subagents-split-background" {
				state("unknown")
			}
			end(turn, "end_turn")
			if turn.text == "subagents-ignore-cancel" {
				select {}
			}
			ticker := time.NewTicker(5 * time.Millisecond)
			defer ticker.Stop()
			for {
				if _, err := os.Stat("acp-background-release"); err == nil {
					break
				}
				select {
				case <-turn.cancel:
					update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": "child", "state": map[string]any{"state": "idle", "stopReason": "cancelled"}})
					return
				case <-ticker.C:
				}
			}
			if turn.text == "subagents-split-background" {
				update(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "shared", "content": map[string]any{"type": "text", "text": "secret"}})
				state("idle")
				return
			}
			childUpdate("child", map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "shared", "content": map[string]any{"type": "text", "text": "child output"}})
			childUpdate("child", map[string]any{"sessionUpdate": "tool_call", "toolCallId": "shared", "title": "Child tool", "status": "in_progress"})
			permissionID := fmt.Sprintf("child-permission:%v", turn.id)
			answer := make(chan map[string]any, 1)
			mu.Lock()
			permissions[permissionID] = answer
			mu.Unlock()
			defer func() { mu.Lock(); delete(permissions, permissionID); mu.Unlock() }()
			send(map[string]any{"jsonrpc": "2.0", "id": permissionID, "method": "session/request_permission", "params": map[string]any{"sessionId": "child", "toolCall": map[string]any{"toolCallId": "shared"}, "options": []any{map[string]any{"optionId": "once:opaque", "name": "Allow once", "kind": "allow_once"}}}})
			select {
			case <-answer:
			case <-turn.cancel:
				return
			}
			childUpdate("child", map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "shared", "status": "completed"})
			update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "shared", "status": "completed"})
			update(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "shared", "content": map[string]any{"type": "text", "text": " automatic follow-up"}})
			update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": "child", "state": map[string]any{"state": "idle", "stopReason": "end_turn"}})
			return
		}
		if features && turn.text == "features" {
			update(map[string]any{"sessionUpdate": "plan_update", "plan": map[string]any{"type": "items", "planId": "main", "entries": []any{map[string]any{"content": "First step", "priority": "high", "status": "pending"}}}})
			update(map[string]any{"sessionUpdate": "plan_update", "plan": map[string]any{"type": "markdown", "planId": "main", "content": "# Final plan", "path": "/fixture/plan.md"}})
			update(map[string]any{"sessionUpdate": "plan_update", "plan": map[string]any{"type": "items", "planId": "removed", "entries": []any{}}})
			update(map[string]any{"sessionUpdate": "plan_removed", "planId": "removed"})
			update(map[string]any{"sessionUpdate": "usage_update", "used": uint64(9007199254740993), "size": uint64(18446744073709551615), "cost": map[string]any{"amount": json.Number("0.1234567890123456789"), "currency": "USD"}})
			text("features")
			end(turn, "end_turn")
			return
		}
		if turn.text == "split-secrets" {
			for _, secret := range []string{token, os.Getenv("SPOOL_TEST_PROVIDER_API_KEY")} {
				if secret != "" {
					text(secret[:len(secret)/2])
					text(secret[len(secret)/2:])
				}
			}
			end(turn, "end_turn")
			return
		}
		if turn.text == "inherited-secret-error" {
			secret := os.Getenv("SPOOL_TEST_PROVIDER_API_KEY")
			fmt.Fprintln(os.Stderr, "authorization="+secret)
			send(map[string]any{"jsonrpc": "2.0", "id": turn.id, "error": map[string]any{"code": -32000, "message": "credential=" + secret}})
			mu.Lock()
			active = nil
			mu.Unlock()
			return
		}
		if strings.HasPrefix(turn.text, "unfinished:") {
			update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "unfinished", "title": "Unfinished tool", "status": "in_progress"})
			end(turn, strings.TrimPrefix(turn.text, "unfinished:"))
			return
		}
		if strings.HasPrefix(turn.text, "stop:") {
			text("partial")
			end(turn, strings.TrimPrefix(turn.text, "stop:"))
			return
		}
		if turn.text == "crash" {
			text("partial")
			os.Exit(7)
		}
		if turn.text == "stdout-invalid" {
			fmt.Println("not ACP JSON")
			return
		}
		if turn.text == "stderr-secret" {
			fmt.Fprintln(os.Stderr, "authorization="+token)
			send(map[string]any{"jsonrpc": "2.0", "id": turn.id, "error": map[string]any{"code": -32000, "message": "credential=" + token}})
			mu.Lock()
			active = nil
			mu.Unlock()
			return
		}
		if turn.text == "silent" {
			select {
			case <-time.After(80 * time.Millisecond):
				text("after silence")
				end(turn, "end_turn")
			case <-turn.cancel:
				text("cancelled")
				end(turn, "cancelled")
			}
			return
		}
		text("Hello ")
		toolID := "tool:1"
		if id := messageIDs[turn.text]; id != "" {
			toolID = "tool:" + id
		}
		update(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": thinking}})
		update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": toolID, "title": "Run tests", "kind": "execute", "status": "in_progress", "rawInput": map[string]any{"command": "echo hello"}, "locations": []any{map[string]any{"path": "/fixture/file", "line": 3}}})
		if turn.text == "block" || turn.text == "ignore-cancel" {
			if turn.text == "ignore-cancel" {
				select {}
			}
			<-turn.cancel
			cancelled(turn)
			return
		}
		if turn.text == "spawn-child" || turn.text == "spawn-grandchild" || turn.text == "exit-child" || turn.text == "crash-child" {
			child := exec.Command("sleep", "30")
			if turn.text == "spawn-grandchild" {
				child = exec.Command("sh", "-c", "sleep 30 & printf '%s' \"$!\" > acp-grandchild-pid; wait")
			}
			if err := child.Start(); err != nil {
				os.Exit(8)
			}
			_ = os.WriteFile("acp-child-pid", []byte(strconv.Itoa(child.Process.Pid)), 0600)
			log(map[string]any{"method": "child", "child_pid": child.Process.Pid})
			go child.Wait()
			if turn.text == "crash-child" {
				os.Exit(7)
			}
			if turn.text == "exit-child" {
				end(turn, "end_turn")
				os.Exit(0)
			}
			<-turn.cancel
			cancelled(turn)
			return
		}
		if turn.text == "approval" || turn.text == "early-response" {
			id := fmt.Sprintf("permission:%v", turn.id)
			answer := make(chan map[string]any, 1)
			mu.Lock()
			permissions[id] = answer
			mu.Unlock()
			defer func() { mu.Lock(); delete(permissions, id); mu.Unlock() }()
			send(map[string]any{"jsonrpc": "2.0", "id": id, "method": "session/request_permission", "params": map[string]any{
				"sessionId": session, "toolCall": map[string]any{"toolCallId": "tool:1", "content": []any{map[string]any{"type": "diff", "path": "/fixture/file", "oldText": "old", "newText": "new"}}},
				"options": []any{map[string]any{"optionId": "once:opaque", "name": "Allow once", "kind": "allow_once"}, map[string]any{"optionId": "always:opaque", "name": "Always allow", "kind": "allow_always"}, map[string]any{"optionId": "reject:opaque", "name": "Reject once", "kind": "reject_once"}, map[string]any{"optionId": "reject-always:opaque", "name": "Always reject", "kind": "reject_always"}}}})
			if turn.text == "early-response" {
				end(turn, "end_turn")
				return
			}
			select {
			case <-answer:
			case <-turn.cancel:
				cancelled(turn)
				return
			}
		}
		update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": toolID, "status": "completed", "rawInput": nil, "content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "output"}}}})
		text(turn.text)
		suffix := " tail"
		if messageIDs[turn.text] != "" {
			// 完整消息边界避免随机 MCP token 前缀碰巧截住 fixture 的末字母。
			suffix += "\n"
		}
		text(suffix)
		end(turn, "end_turn")
	}
	decoder := json.NewDecoder(os.Stdin)
	for {
		var message map[string]any
		if err := decoder.Decode(&message); err != nil {
			return
		}
		method, _ := message["method"].(string)
		id := message["id"]
		if method == "" {
			result, _ := message["result"].(map[string]any)
			log(map[string]any{"method": "permission_result", "result": result, "request_id": id})
			mu.Lock()
			waiting := permissions[fmt.Sprint(id)]
			mu.Unlock()
			if waiting != nil {
				select {
				case waiting <- result:
				default:
				}
			}
			continue
		}
		params, _ := message["params"].(map[string]any)
		log(map[string]any{"method": method, "params": params})
		switch method {
		case "initialize":
			clientCaps, _ := params["clientCapabilities"].(map[string]any)
			_, subagents = clientCaps["subagents"].(map[string]any)
			_ = os.WriteFile("acp-initialize-seen", []byte("1"), 0600)
			if os.Getenv("SPOOL_TEST_ACP_BLOCK_INIT") == "1" {
				continue
			}
			version := 1
			if os.Getenv("SPOOL_TEST_ACP_BAD_VERSION") == "1" {
				version = 99
			}
			capabilities := map[string]any{"mcpCapabilities": map[string]any{"http": os.Getenv("SPOOL_TEST_ACP_NO_HTTP") != "1"}}
			if os.Getenv("SPOOL_TEST_ACP_IMAGE") == "1" {
				capabilities["promptCapabilities"] = map[string]any{"image": true, "embeddedContext": true}
			}
			if features {
				capabilities["sessionCapabilities"] = map[string]any{"title": map[string]any{}}
				capabilities["auth"] = map[string]any{"status": map[string]any{}}
			}
			if os.Getenv("SPOOL_TEST_ACP_RESUME") == "1" {
				capabilities["loadSession"] = true
				sessionCapabilities, _ := capabilities["sessionCapabilities"].(map[string]any)
				if sessionCapabilities == nil {
					sessionCapabilities = map[string]any{}
				}
				sessionCapabilities["resume"] = map[string]any{}
				capabilities["sessionCapabilities"] = sessionCapabilities
			}
			agentVersion := "1"
			if os.Getenv("SPOOL_TEST_ACP_FORK_ID") != "" {
				caps, _ := capabilities["sessionCapabilities"].(map[string]any)
				if caps == nil {
					caps = map[string]any{}
				}
				caps["fork"] = map[string]any{}
				capabilities["sessionCapabilities"] = caps
				agentVersion = os.Getenv("SPOOL_TEST_ACP_AGENT_VERSION")
			}
			response(id, map[string]any{"protocolVersion": version, "agentInfo": map[string]any{"name": "fixture-acp", "version": agentVersion}, "authMethods": []any{}, "agentCapabilities": capabilities})
		case "session/fork":
			if fork := os.Getenv("SPOOL_TEST_ACP_FORK_ID"); fork != "" {
				response(id, map[string]any{"sessionId": fork})
			} else {
				send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32601, "message": "fork unavailable"}})
			}
		case "session/new", "session/resume", "session/load":
			if servers, ok := params["mcpServers"].([]any); ok && len(servers) != 0 {
				server, _ := servers[0].(map[string]any)
				attentionMCP.configure(server)
				headers, _ := server["headers"].([]any)
				if len(headers) != 0 {
					header, _ := headers[0].(map[string]any)
					value, _ := header["value"].(string)
					token = strings.TrimPrefix(value, "Bearer ")
				}
			}
			if os.Getenv("SPOOL_TEST_ACP_AUTH_REQUIRED") == "1" {
				send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32000, "message": "Authentication required"}})
				continue
			}
			if features {
				update(map[string]any{"sessionUpdate": "session_info_update", "title": "Initial title"})
			}
			var advertisedCommands []any
			if raw := os.Getenv("SPOOL_TEST_ACP_COMMANDS"); raw != "" {
				_ = json.Unmarshal([]byte(raw), &advertisedCommands)
			}
			sendCommands := func() {
				if os.Getenv("SPOOL_TEST_ACP_COMMANDS") != "" {
					if advertisedCommands == nil {
						advertisedCommands = []any{}
					}
					update(map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": advertisedCommands})
				}
			}
			if os.Getenv("SPOOL_TEST_ACP_COMMANDS_AFTER_RESPONSE") != "1" {
				sendCommands()
			}
			if subagents && os.Getenv("SPOOL_TEST_ACP_INITIAL_SUBAGENT") == "1" {
				update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": "initial-child", "state": map[string]any{"state": "idle"}})
				text("initial background")
			}
			response(id, map[string]any{"sessionId": session, "configOptions": config()})
			if os.Getenv("SPOOL_TEST_ACP_COMMANDS_AFTER_RESPONSE") == "1" {
				go func() {
					time.Sleep(25 * time.Millisecond)
					sendCommands()
				}()
			}
			if os.Getenv("SPOOL_TEST_ACP_CONFIG_UPDATE") == "1" {
				update(map[string]any{"sessionUpdate": "config_option_update", "configOptions": []any{
					map[string]any{"type": "select", "id": "model", "name": "Model", "category": "model", "currentValue": "latest-model", "options": []any{map[string]any{"value": "latest-model", "name": "Latest"}}},
				}})
			}
		case "session/set_config_option":
			value, ok := params["value"].(bool)
			if !features || !ok || params["configId"] != "actual-speed-id" || params["type"] != "boolean" {
				send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32602, "message": "invalid fixture config"}})
				continue
			}
			fast = value
			response(id, map[string]any{"configOptions": config()})
		case "session/set_title":
			if !features {
				send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32601, "message": "unsupported fixture title"}})
				continue
			}
			title, _ := params["title"].(string)
			title = strings.TrimSpace(title)
			response(id, map[string]any{"title": title})
		case "auth/status":
			if !features {
				send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32601, "message": "unsupported fixture auth"}})
				continue
			}
			response(id, map[string]any{"state": "authenticated", "accounts": []any{map[string]any{"label": "fixture-account"}}})
		case "session/prompt":
			blocks, _ := params["prompt"].([]any)
			value := ""
			if len(blocks) != 0 {
				block, _ := blocks[0].(map[string]any)
				value, _ = block["text"].(string)
			}
			turn := &acpFixtureTurn{id: id, text: value, cancel: make(chan struct{})}
			mu.Lock()
			busy := active != nil
			if !busy {
				active = turn
			}
			mu.Unlock()
			if busy {
				send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32000, "message": "already prompting"}})
			} else {
				go prompt(turn)
			}
		case "fixture/write-barrier":
			// 仅供测试确认前一帧已完成宿主 writer 的写入；通知不产生响应。
		case "session/cancel":
			_ = os.WriteFile("acp-cancel-seen", []byte("1"), 0600)
			mu.Lock()
			turn := active
			if turn == nil {
				turn = background
			}
			mu.Unlock()
			if turn != nil && turn.text != "ignore-cancel" && turn.text != "subagents-ignore-cancel" {
				turn.once.Do(func() { close(turn.cancel) })
			}
		default:
			send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32601, "message": "unsupported fixture method"}})
		}
	}
}
