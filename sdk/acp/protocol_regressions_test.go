package acp_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"spool/sdk/acp"
)

func TestToolContentDiffTypedRoundTrip(t *testing.T) {
	old := "remove this\n"
	empty := ""
	for _, test := range []struct {
		name    string
		content acp.ToolContent
	}{
		{"delete", acp.ToolContent{Type: "diff", Path: "/fixture/deleted.txt", OldText: &old, NewText: ""}},
		{"empty-file", acp.ToolContent{Type: "diff", Path: "/fixture/empty.txt", OldText: &empty, NewText: ""}},
		{"create", acp.ToolContent{Type: "diff", Path: "/fixture/new.txt", NewText: "created\n"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			encoded, err := json.Marshal(test.content)
			if err != nil {
				t.Fatal(err)
			}
			fields := decodeMap(t, encoded)
			var newText string
			if raw, exists := fields["newText"]; !exists || string(raw) == "null" || json.Unmarshal(raw, &newText) != nil || newText != test.content.NewText {
				t.Fatalf("typed diff lost required newText: %s", encoded)
			}
			var decoded acp.ToolContent
			if err := json.Unmarshal(encoded, &decoded); err != nil || !reflect.DeepEqual(decoded, test.content) {
				t.Fatalf("diff round-trip changed content: %+v, %v", decoded, err)
			}
			contents := []acp.ToolContent{test.content}
			call := acp.ToolCall{ToolCallID: "edit", Content: &contents}
			encoded, err = json.Marshal(call)
			if err != nil {
				t.Fatal(err)
			}
			var wire struct {
				Content []map[string]json.RawMessage `json:"content"`
			}
			if err := json.Unmarshal(encoded, &wire); err != nil || len(wire.Content) != 1 || len(wire.Content[0]["newText"]) == 0 {
				t.Fatalf("tool-call content lost required diff field: %s, %v", encoded, err)
			}
			var restored acp.ToolCall
			if err := json.Unmarshal(encoded, &restored); err != nil || !reflect.DeepEqual(restored, call) {
				t.Fatalf("tool-call round-trip changed diff: %+v, %v", restored, err)
			}
		})
	}
}

func TestMCPServerWireRoundTrip(t *testing.T) {
	for _, test := range []struct {
		name   string
		server acp.MCPServer
		wire   string
	}{
		{"stdio", acp.MCPServer{Name: "local", Command: "/fixture/mcp server", Args: []string{"a b", "$(literal);x"}, Env: []acp.EnvVariable{{Name: "KEY", Value: "a=b; $HOME"}, {Name: "EMPTY", Value: ""}}}, `{"name":"local","command":"/fixture/mcp server","args":["a b","$(literal);x"],"env":[{"name":"KEY","value":"a=b; $HOME"},{"name":"EMPTY","value":""}]}`},
		{"stdio-empty", acp.MCPServer{Name: "local", Command: "/fixture/mcp"}, `{"name":"local","command":"/fixture/mcp","args":[],"env":[]}`},
		{"http", acp.HTTPMCPServer{Type: "http", Name: "remote", URL: "https://example.invalid/mcp", Headers: []acp.HTTPHeader{{Name: "Authorization", Value: "fixture-only"}}}, `{"type":"http","name":"remote","url":"https://example.invalid/mcp","headers":[{"name":"Authorization","value":"fixture-only"}]}`},
		{"http-empty", acp.HTTPMCPServer{Type: "http", Name: "remote", URL: "https://example.invalid/mcp"}, `{"type":"http","name":"remote","url":"https://example.invalid/mcp","headers":[]}`},
		{"sse", acp.MCPServer{Type: "sse", Name: "events", URL: "https://example.invalid/sse", Headers: []acp.HTTPHeader{{Name: "Empty", Value: ""}}}, `{"type":"sse","name":"events","url":"https://example.invalid/sse","headers":[{"name":"Empty","value":""}]}`},
		{"sse-empty", acp.MCPServer{Type: "sse", Name: "events", URL: "https://example.invalid/sse"}, `{"type":"sse","name":"events","url":"https://example.invalid/sse","headers":[]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			original := test.server
			encoded, err := json.Marshal(test.server)
			if err != nil || string(encoded) != test.wire {
				t.Fatalf("MCP wire differs: %s, %v", encoded, err)
			}
			if !reflect.DeepEqual(test.server, original) {
				t.Fatal("marshaling mutated caller's MCP server")
			}
			var decoded acp.MCPServer
			if err := json.Unmarshal(encoded, &decoded); err != nil {
				t.Fatal(err)
			}
			reencoded, err := json.Marshal(decoded)
			if err != nil || string(reencoded) != test.wire {
				t.Fatalf("MCP round-trip differs: %s, %v", reencoded, err)
			}
			if decoded.Type != original.Type || decoded.Name != original.Name || decoded.Command != original.Command || decoded.URL != original.URL || (len(original.Args) != 0 && !reflect.DeepEqual(decoded.Args, original.Args)) || (len(original.Env) != 0 && !reflect.DeepEqual(decoded.Env, original.Env)) || (len(original.Headers) != 0 && !reflect.DeepEqual(decoded.Headers, original.Headers)) {
				t.Fatalf("MCP round-trip changed values: %+v", decoded)
			}
		})
	}
}

func TestMCPServerRejectsMalformedWire(t *testing.T) {
	for _, raw := range []string{
		`null`, `[]`, `{}`,
		`{"name":"local","command":"/fixture/mcp","args":[],"env":[],"type":"stdio"}`,
		`{"type":"future","name":"remote","url":"https://example.invalid","headers":[]}`,
		`{"type":"","name":"local","command":"/fixture/mcp","args":[],"env":[]}`,
		`{"type":null,"name":"local","command":"/fixture/mcp","args":[],"env":[]}`,
		`{"name":"local","command":"/fixture/mcp","env":[]}`,
		`{"name":"local","command":"/fixture/mcp","args":[]}`,
		`{"name":null,"command":"/fixture/mcp","args":[],"env":[]}`,
		`{"name":"local","command":null,"args":[],"env":[]}`,
		`{"name":"local","command":"/fixture/mcp","args":null,"env":[]}`,
		`{"name":"local","command":"/fixture/mcp","args":[null],"env":[]}`,
		`{"name":"local","command":"/fixture/mcp","args":[1],"env":[]}`,
		`{"name":"local","command":"/fixture/mcp","args":[],"env":null}`,
		`{"name":"local","command":"/fixture/mcp","args":[],"env":{"KEY":"value"}}`,
		`{"name":"local","command":"/fixture/mcp","args":[],"env":[null]}`,
		`{"name":"local","command":"/fixture/mcp","args":[],"env":[{"name":"KEY"}]}`,
		`{"name":"local","command":"/fixture/mcp","args":[],"env":[{"value":"v"}]}`,
		`{"name":"local","command":"/fixture/mcp","args":[],"env":[{"name":"KEY","value":null}]}`,
		`{"name":"local","command":"/fixture/mcp","args":[],"env":[{"name":"KEY","value":1}]}`,
		`{"name":"local","command":"/fixture/mcp","args":[],"env":[],"url":""}`,
		`{"name":"local","command":"/fixture/mcp","args":[],"env":[],"headers":[]}`,
		`{"type":"http","name":"remote","url":"https://example.invalid"}`,
		`{"type":"http","name":"remote","url":null,"headers":[]}`,
		`{"type":"http","name":"remote","url":"https://example.invalid","headers":null}`,
		`{"type":"http","name":"remote","url":"https://example.invalid","headers":[null]}`,
		`{"type":"http","name":"remote","url":"https://example.invalid","headers":[{"name":"X"}]}`,
		`{"type":"http","name":"remote","url":"https://example.invalid","headers":[{"name":"X","value":null}]}`,
		`{"type":"http","name":"remote","url":"https://example.invalid","headers":[],"command":""}`,
		`{"type":"http","name":"remote","url":"https://example.invalid","headers":[],"args":[]}`,
		`{"type":"sse","name":"remote","url":"https://example.invalid","headers":[],"env":null}`,
	} {
		t.Run(raw, func(t *testing.T) {
			server := acp.MCPServer{Name: "unchanged", Command: "/fixture/mcp"}
			original := server
			if err := json.Unmarshal([]byte(raw), &server); err == nil {
				t.Fatal("accepted malformed MCP wire")
			}
			if !reflect.DeepEqual(server, original) {
				t.Fatal("invalid MCP wire mutated receiver")
			}
		})
	}
}

func TestOtherToolContentOmitsDiffNewText(t *testing.T) {
	for _, content := range []acp.ToolContent{
		{Type: "content", Content: &acp.ContentBlock{Type: "text", Text: "result"}},
		{Type: "terminal", TerminalID: "terminal"},
		{Type: "session", SessionID: "child"},
	} {
		t.Run(content.Type, func(t *testing.T) {
			encoded, err := json.Marshal(content)
			if err != nil {
				t.Fatal(err)
			}
			if _, exists := decodeMap(t, encoded)["newText"]; exists {
				t.Fatalf("non-diff content emitted unused field: %s", encoded)
			}
			var decoded acp.ToolContent
			if err := json.Unmarshal(encoded, &decoded); err != nil || !reflect.DeepEqual(decoded, content) {
				t.Fatalf("tool content round-trip changed: %+v, %v", decoded, err)
			}
		})
	}
}
