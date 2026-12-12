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
