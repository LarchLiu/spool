package agentfixture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// 原生进程从真实 MCP 配置调用宿主；不经测试内的 runner 或 dispatcher 替身。
type attentionFixtureMCP struct {
	url, authorization string
}

func newAttentionFixtureMCP() *attentionFixtureMCP {
	m := &attentionFixtureMCP{}
	for i, arg := range os.Args[:len(os.Args)-1] {
		if arg != "--mcp-config" {
			continue
		}
		body, err := os.ReadFile(os.Args[i+1])
		if err != nil {
			body = []byte(os.Args[i+1])
		}
		var config struct {
			Servers map[string]map[string]any `json:"mcpServers"`
		}
		if json.Unmarshal(body, &config) == nil {
			for _, server := range config.Servers {
				m.configure(server)
			}
		}
	}
	return m
}

func (m *attentionFixtureMCP) configure(server map[string]any) {
	url, _ := server["url"].(string)
	if url == "" {
		return
	}
	m.url = url
	if headers, ok := server["headers"].(map[string]any); ok {
		m.authorization, _ = headers["Authorization"].(string)
	}
	if headers, ok := server["headers"].([]any); ok {
		for _, value := range headers {
			header, _ := value.(map[string]any)
			if header["name"] == "Authorization" {
				m.authorization, _ = header["value"].(string)
			}
		}
	}
	if headers, ok := server["env_http_headers"].(map[string]any); ok {
		if name, ok := headers["Authorization"].(string); ok {
			m.authorization = os.Getenv(name)
		}
	}
}

func (m *attentionFixtureMCP) configureCodex(value map[string]any) {
	if value["method"] != "thread/start" && value["method"] != "thread/resume" {
		return
	}
	params, _ := value["params"].(map[string]any)
	config, _ := params["config"].(map[string]any)
	for key, url := range config {
		if !strings.HasPrefix(key, "mcp_servers.") || !strings.HasSuffix(key, ".url") {
			continue
		}
		prefix := strings.TrimSuffix(key, "url")
		m.configure(map[string]any{"url": url, "env_http_headers": config[prefix+"env_http_headers"]})
	}
}

func (m *attentionFixtureMCP) prompt(prompt string) (string, bool) {
	var operation string
	var args any
	workOperation, workCode, workHandled := WorkAcceptanceFixtureCode(prompt)
	switch {
	case workHandled:
		operation = workOperation
	case strings.Contains(prompt, "fixture-attention-worker"):
		operation = "attention.ask"
		args = map[string]any{"request_id": "fixture-attention-question", "question": "Which existing result should I keep?", "recipient": "user_required", "wait": true}
	case strings.Contains(prompt, "[Spool Attention continuation]") || strings.Contains(prompt, "[Spool Attention acknowledgment reminder]"):
		index := strings.LastIndex(prompt, "\n{")
		var item struct {
			ID     string `json:"attention_id"`
			Task   string `json:"task_id"`
			Turn   string `json:"turn_id"`
			Answer struct {
				Revision int `json:"revision"`
			} `json:"answer"`
		}
		if index < 0 || json.Unmarshal([]byte(prompt[index+1:]), &item) != nil {
			return "invalid Attention continuation", true
		}
		operation = "attention.ack"
		args = map[string]any{"attention_id": item.ID, "task_id": item.Task, "turn_id": item.Turn, "answer_revision": item.Answer.Revision}
	default:
		return "", false
	}
	arguments, _ := json.Marshal(args)
	code := fmt.Sprintf("return await api.call(%q, %s);", operation, arguments)
	if workHandled {
		code = workCode
	}
	result, err := m.execute(code)
	if err == nil && operation == "work.acceptance-full" {
		result, err = m.execute(WorkAcceptanceReworkCode(result))
		if err == nil {
			result, err = m.execute(WorkAcceptanceFinishCode(result))
		}
	}
	if err != nil {
		return err.Error(), true
	}
	entry, _ := json.Marshal(map[string]any{"operation": operation, "pid": os.Getpid(), "result": result})
	filename := "fixture-attention-events.jsonl"
	if workHandled {
		filename = "fixture-work-events.jsonl"
	}
	file, err := os.OpenFile(filename, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return "Attention fixture recording failed", true
	}
	_, err = file.Write(append(entry, '\n'))
	file.Close()
	if err != nil {
		return "Attention fixture recording failed", true
	}
	return operation + " succeeded", true
}

func (m *attentionFixtureMCP) execute(code string) (json.RawMessage, error) {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "execute", "arguments": map[string]any{"code": code}}})
	request, err := http.NewRequest(http.MethodPost, m.url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("Attention MCP request unavailable: %w", err)
	}
	request.Header.Set("Authorization", m.authorization)
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
	if err != nil {
		return nil, fmt.Errorf("Attention MCP transport failed: %w", err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	var result struct {
		Result struct {
			IsError    bool `json:"isError"`
			Structured struct {
				Result json.RawMessage `json:"result"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err != nil || response.StatusCode != http.StatusOK || json.Unmarshal(data, &result) != nil || result.Result.IsError || len(result.Result.Structured.Result) == 0 {
		return nil, fmt.Errorf("Attention MCP call failed: %s", data)
	}
	return result.Result.Structured.Result, nil
}
