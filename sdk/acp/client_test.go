package acp_test

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"spool/sdk/acp"
)

type clientMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type clientPeer struct {
	client *acp.Client
	frames chan clientMessage
	done   chan struct{}
	err    error
}

const clientSessionID = "opaque:session/中文 value"

func clientResult(message clientMessage) any {
	switch message.Method {
	case "initialize":
		result := acp.InitializeResult{ProtocolVersion: acp.ProtocolVersion}
		result.AgentCapabilities.MCPCapabilities.HTTP = true
		return result
	case "session/new":
		return acp.NewSessionResult{SessionID: clientSessionID}
	default:
		return acp.PromptResult{StopReason: acp.EndTurn}
	}
}

// 只使用 SDK 公共 API 和标准库内存管道，不依赖 Spool runner 或 Agent fixture。
func newClientPeer(t *testing.T, result func(clientMessage) any) *clientPeer {
	t.Helper()
	clientRead, peerWrite := io.Pipe()
	peerRead, clientWrite := io.Pipe()
	connection := acp.NewConnection(clientRead, clientWrite, acp.Handler{}, acp.Limits{})
	peer := &clientPeer{client: &acp.Client{Connection: connection}, frames: make(chan clientMessage, 32), done: make(chan struct{})}
	if result == nil {
		result = clientResult
	}
	go func() {
		defer close(peer.done)
		decoder, encoder := json.NewDecoder(peerRead), json.NewEncoder(peerWrite)
		for {
			var message clientMessage
			if err := decoder.Decode(&message); err != nil {
				peer.err = err
				return
			}
			peer.frames <- message
			if len(message.ID) == 0 {
				continue
			}
			if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": result(message)}); err != nil {
				peer.err = err
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = connection.Close()
		_ = peerRead.Close()
		_ = peerWrite.Close()
		select {
		case <-peer.done:
		case <-time.After(time.Second):
			t.Error("SDK peer did not stop")
		}
	})
	return peer
}

func (p *clientPeer) next(t *testing.T, method string) clientMessage {
	t.Helper()
	select {
	case message := <-p.frames:
		if message.JSONRPC != "2.0" || message.Method != method {
			t.Fatalf("unexpected SDK message: %#v", message)
		}
		return message
	case <-p.done:
		t.Fatal("SDK peer stopped", p.err)
	case <-time.After(time.Second):
		t.Fatal("SDK did not send", method)
	}
	return clientMessage{}
}

func TestClientIdentity(t *testing.T) {
	for _, test := range []struct {
		name string
		info acp.Implementation
		want acp.Implementation
	}{
		{"default", acp.Implementation{}, acp.Implementation{Name: "acp-go-client", Version: acp.SDKVersion}},
		{"custom", acp.Implementation{Name: "example-client", Version: "2", Title: "示例客户端"}, acp.Implementation{Name: "example-client", Version: "2", Title: "示例客户端"}},
		{"name-only", acp.Implementation{Name: "example-client"}, acp.Implementation{Name: "example-client", Version: acp.SDKVersion}},
		{"version-only", acp.Implementation{Version: "2"}, acp.Implementation{Name: "acp-go-client", Version: "2"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			peer := newClientPeer(t, nil)
			peer.client.ClientInfo = test.info
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if err := peer.client.Initialize(ctx); err != nil {
				t.Fatal(err)
			}
			message := peer.next(t, "initialize")
			var params acp.InitializeParams
			if err := json.Unmarshal(message.Params, &params); err != nil {
				t.Fatal(err)
			}
			// schema 1.38.0 的 meta.version 仍为 1，不能把 schema 版本当作握手值。
			if len(message.ID) == 0 || params.ProtocolVersion != 1 || params.ClientInfo != test.want || peer.client.ClientInfo != test.info {
				t.Fatal("SDK lost client configuration or protocol version", params)
			}
			var advertised struct {
				Capabilities map[string]json.RawMessage `json:"clientCapabilities"`
			}
			if err := json.Unmarshal(message.Params, &advertised); err != nil {
				t.Fatal(err)
			}
			if len(advertised.Capabilities) != 0 {
				t.Fatal("schema bump advertised unimplemented host capabilities", advertised.Capabilities)
			}
			if peer.client.InitializeResult.ProtocolVersion != acp.ProtocolVersion || !peer.client.InitializeResult.AgentCapabilities.MCPCapabilities.HTTP {
				t.Fatal("SDK lost initialized capabilities")
			}
		})
	}
}

func TestClientRejectsProtocolVersion(t *testing.T) {
	peer := newClientPeer(t, func(clientMessage) any { return acp.InitializeResult{ProtocolVersion: 99} })
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := peer.client.Initialize(ctx); err == nil || !strings.Contains(err.Error(), "unsupported ACP protocol version") {
		t.Fatal("SDK accepted unsupported protocol", err)
	}
	if peer.client.InitializeResult.ProtocolVersion != 0 {
		t.Fatal("SDK stored unsupported capabilities")
	}
}

func TestClientSessionPromptAndCancel(t *testing.T) {
	peer := newClientPeer(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := peer.client.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	peer.next(t, "initialize")
	cwd, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	session, err := peer.client.NewSession(ctx, cwd, nil)
	if err != nil || session.SessionID != clientSessionID {
		t.Fatal("SDK changed opaque session ID", session, err)
	}
	message := peer.next(t, "session/new")
	var params map[string]json.RawMessage
	if err := json.Unmarshal(message.Params, &params); err != nil {
		t.Fatal(err)
	}
	var actualCWD string
	if err := json.Unmarshal(params["cwd"], &actualCWD); err != nil || actualCWD != cwd || string(params["mcpServers"]) != "[]" {
		t.Fatal("SDK changed cwd or omitted required empty MCP array", params, err)
	}
	for _, text := range []string{"first", "第二轮"} {
		result, err := peer.client.Prompt(ctx, session.SessionID, text)
		if err != nil || result.StopReason != acp.EndTurn {
			t.Fatal(result, err)
		}
		message := peer.next(t, "session/prompt")
		var prompt acp.PromptParams
		if err := json.Unmarshal(message.Params, &prompt); err != nil {
			t.Fatal(err)
		}
		want := acp.PromptParams{SessionID: clientSessionID, Prompt: []acp.ContentBlock{{Type: "text", Text: text}}}
		if !reflect.DeepEqual(prompt, want) {
			t.Fatal("SDK changed prompt or session", prompt)
		}
	}
	if err := peer.client.Cancel(ctx, session.SessionID); err != nil {
		t.Fatal(err)
	}
	message = peer.next(t, "session/cancel")
	var cancellation acp.CancelParams
	if err := json.Unmarshal(message.Params, &cancellation); err != nil || cancellation.SessionID != clientSessionID || len(message.ID) != 0 {
		t.Fatal("SDK cancel was not a session notification", message, err)
	}
}

func TestClientHTTPMCPCapability(t *testing.T) {
	servers := []acp.HTTPMCPServer{{Type: "http", Name: "example-mcp", URL: "http://127.0.0.1:1/mcp", Headers: []acp.HTTPHeader{{Name: "Authorization", Value: "Bearer fixture-only"}}}}
	for _, supported := range []bool{false, true} {
		name := "unsupported"
		if supported {
			name = "supported"
		}
		t.Run(name, func(t *testing.T) {
			peer := newClientPeer(t, func(message clientMessage) any {
				if message.Method == "initialize" {
					result := acp.InitializeResult{ProtocolVersion: acp.ProtocolVersion}
					result.AgentCapabilities.MCPCapabilities.HTTP = supported
					return result
				}
				return clientResult(message)
			})
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if err := peer.client.Initialize(ctx); err != nil {
				t.Fatal(err)
			}
			peer.next(t, "initialize")
			cwd, err := filepath.Abs(".")
			if err != nil {
				t.Fatal(err)
			}
			_, err = peer.client.NewSession(ctx, cwd, servers)
			if !supported {
				if err == nil || !strings.Contains(err.Error(), "does not support HTTP MCP") {
					t.Fatal("SDK bypassed capability gate", err)
				}
				select {
				case message := <-peer.frames:
					t.Fatal("SDK sent unsupported MCP request", message)
				default:
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			message := peer.next(t, "session/new")
			var params acp.NewSessionParams
			if err := json.Unmarshal(message.Params, &params); err != nil || params.CWD != cwd || !reflect.DeepEqual(params.MCPServers, servers) {
				t.Fatal("SDK changed HTTP MCP parameters", params, err)
			}
		})
	}
}

func callMCPSession(ctx context.Context, client *acp.Client, method string, servers []acp.MCPServer) error {
	switch method {
	case "session/new":
		_, err := client.NewSession(ctx, "/fixture", servers)
		return err
	case "session/load":
		_, err := client.LoadSession(ctx, acp.LoadSessionParams{SessionID: clientSessionID, CWD: "/fixture", MCPServers: servers})
		return err
	case "session/resume":
		_, err := client.ResumeSession(ctx, acp.ResumeSessionParams{SessionID: clientSessionID, CWD: "/fixture", MCPServers: servers})
		return err
	default:
		_, err := client.Unstable.Fork(ctx, acp.UnstableForkParams{SessionID: clientSessionID, CWD: "/fixture", MCPServers: servers})
		return err
	}
}

func mcpClientResult(caps map[string]bool, message clientMessage) any {
	switch message.Method {
	case "initialize":
		agent := map[string]any{"loadSession": true, "sessionCapabilities": map[string]any{"resume": map[string]any{}, "fork": map[string]any{}}}
		if caps != nil {
			agent["mcpCapabilities"] = caps
		}
		return map[string]any{"protocolVersion": 1, "agentCapabilities": agent}
	case "session/fork":
		return acp.NewSessionResult{SessionID: "forked"}
	case "session/new":
		return acp.NewSessionResult{SessionID: clientSessionID}
	default:
		return acp.SessionLifecycleResult{}
	}
}

func TestClientMCPTransportsAllSessionEntrypoints(t *testing.T) {
	stdio := acp.MCPServer{Name: "local", Command: "/fixture/mcp"}
	http := acp.HTTPMCPServer{Type: "http", Name: "remote", URL: "https://example.invalid/mcp"}
	sse := acp.MCPServer{Type: "sse", Name: "events", URL: "https://example.invalid/sse"}
	stdioWire := `{"name":"local","command":"/fixture/mcp","args":[],"env":[]}`
	httpWire := `{"type":"http","name":"remote","url":"https://example.invalid/mcp","headers":[]}`
	sseWire := `{"type":"sse","name":"events","url":"https://example.invalid/sse","headers":[]}`
	for _, method := range []string{"session/new", "session/load", "session/resume", "session/fork"} {
		for _, test := range []struct {
			name    string
			caps    map[string]bool
			servers []acp.MCPServer
			wire    string
			gate    string
		}{
			{"stdio-default", nil, []acp.MCPServer{stdio}, "[" + stdioWire + "]", ""},
			{"stdio-false", map[string]bool{"http": false, "sse": false}, []acp.MCPServer{stdio}, "[" + stdioWire + "]", ""},
			{"http-default", nil, []acp.HTTPMCPServer{http}, "", "HTTP"},
			{"sse-default", nil, []acp.MCPServer{sse}, "", "SSE"},
			{"http-false-sse-true", map[string]bool{"http": false, "sse": true}, []acp.MCPServer{http}, "", "HTTP"},
			{"sse-false-http-true", map[string]bool{"http": true, "sse": false}, []acp.MCPServer{sse}, "", "SSE"},
			{"http-enabled", map[string]bool{"http": true}, []acp.HTTPMCPServer{http}, "[" + httpWire + "]", ""},
			{"sse-enabled", map[string]bool{"sse": true}, []acp.MCPServer{sse}, "[" + sseWire + "]", ""},
			{"mixed-enabled", map[string]bool{"http": true, "sse": true}, []acp.MCPServer{stdio, http, sse}, "[" + stdioWire + "," + httpWire + "," + sseWire + "]", ""},
			{"mixed-http-only", map[string]bool{"http": true}, []acp.MCPServer{stdio, http, sse}, "", "SSE"},
			{"mixed-sse-only", map[string]bool{"sse": true}, []acp.MCPServer{stdio, http, sse}, "", "HTTP"},
			{"nil", nil, nil, "[]", ""},
			{"empty", nil, []acp.MCPServer{}, "[]", ""},
		} {
			t.Run(method+"/"+test.name, func(t *testing.T) {
				peer := newClientPeer(t, func(message clientMessage) any { return mcpClientResult(test.caps, message) })
				acp.NewUnstableClient(peer.client, nil)
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				if err := peer.client.Initialize(ctx); err != nil {
					t.Fatal(err)
				}
				peer.next(t, "initialize")
				err := callMCPSession(ctx, peer.client, method, test.servers)
				if test.gate != "" {
					if err == nil || !strings.Contains(err.Error(), "does not support "+test.gate+" MCP") {
						t.Fatal("MCP transport gate was bypassed", err)
					}
					select {
					case message := <-peer.frames:
						t.Fatal("unsupported MCP transport reached wire", message)
					default:
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				params := decodeMap(t, peer.next(t, method).Params)
				want := test.wire
				if len(test.servers) == 0 && (method == "session/resume" || method == "session/fork") {
					want = ""
				}
				if string(params["mcpServers"]) != want {
					t.Fatalf("MCP wire = %s, want %s", params["mcpServers"], want)
				}
			})
		}
	}
}

func TestClientRejectsInvalidMCPAllSessionEntrypoints(t *testing.T) {
	for _, method := range []string{"session/new", "session/load", "session/resume", "session/fork"} {
		for _, test := range []struct {
			name   string
			server acp.MCPServer
		}{
			{"unknown", acp.MCPServer{Type: "future", Name: "bad", URL: "https://example.invalid"}},
			{"stdio-type", acp.MCPServer{Type: "stdio", Name: "bad", Command: "/fixture/mcp"}},
			{"stdio-url", acp.MCPServer{Name: "bad", Command: "/fixture/mcp", URL: "https://example.invalid"}},
			{"stdio-empty-headers", acp.MCPServer{Name: "bad", Command: "/fixture/mcp", Headers: []acp.HTTPHeader{}}},
			{"http-command", acp.MCPServer{Type: "http", Name: "bad", URL: "https://example.invalid", Command: "/fixture/mcp"}},
			{"http-empty-args", acp.MCPServer{Type: "http", Name: "bad", URL: "https://example.invalid", Args: []string{}}},
			{"sse-empty-env", acp.MCPServer{Type: "sse", Name: "bad", URL: "https://example.invalid", Env: []acp.EnvVariable{}}},
			{"missing-name", acp.MCPServer{Command: "/fixture/mcp"}},
			{"missing-command", acp.MCPServer{Name: "bad"}},
			{"missing-url", acp.MCPServer{Type: "http", Name: "bad"}},
			{"invalid-env", acp.MCPServer{Name: "bad", Command: "/fixture/mcp", Env: []acp.EnvVariable{{Value: "value"}}}},
			{"invalid-header", acp.MCPServer{Type: "sse", Name: "bad", URL: "https://example.invalid", Headers: []acp.HTTPHeader{{Value: "value"}}}},
		} {
			t.Run(method+"/"+test.name, func(t *testing.T) {
				if _, err := json.Marshal(test.server); err == nil {
					t.Fatal("marshaled invalid MCP union")
				}
				peer := newClientPeer(t, func(message clientMessage) any {
					return mcpClientResult(map[string]bool{"http": true, "sse": true}, message)
				})
				acp.NewUnstableClient(peer.client, nil)
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				if err := peer.client.Initialize(ctx); err != nil {
					t.Fatal(err)
				}
				peer.next(t, "initialize")
				if err := callMCPSession(ctx, peer.client, method, []acp.MCPServer{test.server}); err == nil {
					t.Fatal("accepted invalid MCP union")
				}
				select {
				case message := <-peer.frames:
					t.Fatal("invalid MCP union reached wire", message)
				default:
				}
			})
		}
	}
}

func TestClientInvalidSessionAndMissingStopReason(t *testing.T) {
	for _, id := range []string{"", strings.Repeat("s", 4097)} {
		peer := newClientPeer(t, func(clientMessage) any { return acp.NewSessionResult{SessionID: id} })
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		_, err := peer.client.NewSession(ctx, "/fixture", nil)
		cancel()
		if err == nil || !strings.Contains(err.Error(), "invalid session ID") {
			t.Fatal("SDK accepted invalid session", err)
		}
	}
	peer := newClientPeer(t, func(clientMessage) any { return acp.PromptResult{} })
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, err := peer.client.Prompt(ctx, clientSessionID, "prompt"); err == nil || !strings.Contains(err.Error(), "no stop reason") {
		t.Fatal("SDK accepted incomplete prompt response", err)
	}
}
