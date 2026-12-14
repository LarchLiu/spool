package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

// 合成 Agent 真正启动 stdio MCP 或连接 SSE MCP，不复制业务授权逻辑。
func acpTransportFixtureCall(server acp.MCPServer, method string) (string, error) {
	if server.Type == "http" {
		return acpHTTPFixtureCall(server, method)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": map[string]any{}})
	decode := func(body []byte) (string, error) {
		var message struct {
			Result struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal(body, &message); err != nil {
			return "", err
		}
		text := ""
		for _, item := range message.Result.Content {
			text += item.Text
		}
		return text, nil
	}
	if server.Type == "" {
		cmd := exec.CommandContext(ctx, server.Command, server.Args...)
		cmd.Env = os.Environ()
		for _, entry := range server.Env {
			cmd.Env = append(cmd.Env, entry.Name+"="+entry.Value)
		}
		cmd.Stdin = strings.NewReader(string(body) + "\n")
		out, err := cmd.Output()
		if err != nil {
			return "", err
		}
		return decode(out)
	}
	if server.Type != "sse" {
		return "", fmt.Errorf("unexpected fixture transport")
	}
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	for _, header := range server.Headers {
		request.Header.Set(header.Name, header.Value)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	event, endpoint := "", ""
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event: ") {
			event = strings.TrimPrefix(line, "event: ")
		}
		if event == "endpoint" && strings.HasPrefix(line, "data: ") {
			endpoint = strings.TrimPrefix(line, "data: ")
			break
		}
	}
	if endpoint == "" {
		return "", fmt.Errorf("fixture SSE endpoint missing")
	}
	u, err := response.Request.URL.Parse(endpoint)
	if err != nil || u.Scheme != response.Request.URL.Scheme || u.Host != response.Request.URL.Host {
		return "", fmt.Errorf("fixture SSE endpoint invalid")
	}
	post, _ := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(string(body)))
	post.Header.Set("Content-Type", "application/json")
	for _, header := range server.Headers {
		post.Header.Set(header.Name, header.Value)
	}
	sent, err := http.DefaultClient.Do(post)
	if err != nil {
		return "", err
	}
	_ = sent.Body.Close()
	if sent.StatusCode != http.StatusAccepted {
		return "", fmt.Errorf("fixture SSE POST failed")
	}
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event: ") {
			event = strings.TrimPrefix(line, "event: ")
		}
		if event == "message" && strings.HasPrefix(line, "data: ") {
			return decode([]byte(strings.TrimPrefix(line, "data: ")))
		}
	}
	return "", fmt.Errorf("fixture SSE response missing")
}

func TestACPStdioMCPHelper(t *testing.T) {
	if os.Getenv("SPOOL_TEST_STDIO_MCP") != "1" {
		return
	}
	var message struct {
		Method string `json:"method"`
	}
	if json.NewDecoder(os.Stdin).Decode(&message) != nil {
		os.Exit(2)
	}
	text := ""
	if message.Method == "tools/call" {
		text = "stdio reply " + os.Getenv("SPOOL_TEST_MCP_PRIVATE")
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"content": []any{map[string]string{"type": "text", "text": text}}}})
	os.Exit(0)
}

func TestACPStdioLibraryRealCallsAndSecretRotation(t *testing.T) {
	request, profile := acpHTTPFixture(t, "SPOOL_TEST_HTTP_MCP_NO_HTTP=1")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	entry := library.Entry{ID: chatmodel.NewID(), Kind: library.KindMCP, Enabled: true, MCP: &library.MCPConfig{Transport: "stdio", Command: binary, Args: []string{"-test.run=^TestACPStdioMCPHelper$", "--", "argument with spaces 中文"}, Env: map[string]string{"SPOOL_TEST_STDIO_MCP": "1", "SPOOL_TEST_MCP_PRIVATE": "private-stdio-one"}}}
	request.Library = library.Runtime{MCPs: []library.Entry{entry}}
	runner := acpTestRunner(t, profile)
	first, _ := runACPFixture(t, runner, request)
	if first.Text != "stdio reply [redacted]" {
		t.Fatal("stdio MCP call/redaction", first.Text)
	}
	previous := currentACPProcess(t, runner, request.ChatID)
	entry.MCP.Env["SPOOL_TEST_MCP_PRIVATE"] = "private-stdio-two"
	request.NativeSessionID, request.TurnID = first.SessionID, chatmodel.NewID()
	second, _ := runACPFixture(t, runner, request)
	select {
	case <-previous.done:
	default:
		t.Fatal("stdio old process not reaped")
	}
	if second.SessionID != first.SessionID || second.Text != "stdio reply [redacted]" {
		t.Fatal("stdio rotation changed session or leaked", second)
	}
	for _, call := range acpHTTPRequests(t, request.WorkingDirectory) {
		if call.Method != "session/new" && call.Method != "session/resume" {
			continue
		}
		var params struct {
			Servers []map[string]json.RawMessage `json:"mcpServers"`
		}
		if json.Unmarshal(call.Params, &params) != nil || len(params.Servers) != 1 {
			t.Fatal("stdio wire missing", string(call.Params))
		}
		if _, exists := params.Servers[0]["type"]; exists {
			t.Fatal("stdio must omit type")
		}
		var args []string
		_ = json.Unmarshal(params.Servers[0]["args"], &args)
		if len(args) != 3 || args[2] != "argument with spaces 中文" {
			t.Fatal("stdio args changed", args)
		}
	}
}

func TestACPSSELibraryRealCallsAndCapabilityGate(t *testing.T) {
	messages := make(chan []byte, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-Arbitrary-Credential") != "private-sse" {
			w.WriteHeader(403)
			return
		}
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "event: endpoint\ndata: /messages\n\n")
			w.(http.Flusher).Flush()
			select {
			case body := <-messages:
				_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", body)
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
			}
			return
		}
		var request struct {
			Method string `json:"method"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			w.WriteHeader(400)
			return
		}
		text := ""
		if request.Method == "tools/call" {
			text = "SSE reply " + r.Header.Get("x-Arbitrary-Credential")
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"content": []any{map[string]string{"type": "text", "text": text}}}})
		select {
		case messages <- body:
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	entry := acpHTTPEntry(server.URL+"/events", "private-sse")
	entry.MCP.Transport = "sse"
	request, profile := acpHTTPFixture(t)
	request.Library = library.Runtime{MCPs: []library.Entry{entry}}
	result, _ := runACPFixture(t, acpTestRunner(t, profile), request)
	if result.Text != "SSE reply [redacted]" {
		t.Fatal("SSE call/redaction", result.Text)
	}
	denied, unsupported := acpHTTPFixture(t, "SPOOL_TEST_HTTP_MCP_NO_SSE=1")
	denied.Library = request.Library
	_, err := acpTestRunner(t, unsupported).Run(t.Context(), denied, nil)
	if err == nil {
		t.Fatal("SSE without advertised capability was sent")
	}
	for _, call := range acpHTTPRequests(t, denied.WorkingDirectory) {
		if call.Method == "session/new" || call.Method == "session/prompt" {
			t.Fatal("unsupported SSE was submitted")
		}
	}
}
