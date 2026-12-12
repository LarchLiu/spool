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
