package acp_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"spool/sdk/acp"
)

func TestContentBlockRoundTripAndValidation(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte("hello-bytes"))
	blocks := []acp.ContentBlock{
		acp.TextBlock("hello"),
		acp.ImageBlock("image/png", encoded, "file:///tmp/pic.png"),
		acp.AudioBlock("audio/wav", encoded),
		acp.ResourceLinkBlock("file:///tmp/notes.txt", "notes.txt", "text/plain", 42),
		acp.TextResourceBlock("file:///tmp/a.txt", "text/plain", "text content"),
		acp.TextResourceBlock("file:///tmp/.env.example", "text/plain", ""),
		acp.BlobResourceBlock("file:///tmp/b.bin", "application/octet-stream", encoded),
	}
	for _, block := range blocks {
		if err := block.Validate(); err != nil {
			t.Fatalf("expected valid block %s: %v", block.Type, err)
		}
		raw, err := json.Marshal(block)
		if err != nil {
			t.Fatalf("marshal %s: %v", block.Type, err)
		}
		if block.Type == "resource" && block.Resource != nil && block.Resource.Text != nil && *block.Resource.Text == "" {
			if !strings.Contains(string(raw), `"text":""`) {
				t.Fatalf("empty text resource did not serialize empty text field: %s", raw)
			}
		}
		var decoded acp.ContentBlock
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("unmarshal %s: %v", block.Type, err)
		}
		if decoded.Type != block.Type {
			t.Fatalf("type mismatch: got %q want %q", decoded.Type, block.Type)
		}
		decoded.Raw = nil
		if err := decoded.Validate(); err != nil {
			t.Fatalf("decoded %s invalid: %v", block.Type, err)
		}
	}

	secret := "!!!not-valid-base64-secret-payload!!!"
	textVal := "a"
	blobVal := encoded
	emptyVal := ""
	invalid := []acp.ContentBlock{
		{Type: ""},
		{Type: "unknown"},
		{Type: "text", Raw: json.RawMessage(`{"type":"image","mimeType":"image/png","data":"not-base64"}`)},
		acp.ImageBlock("", encoded, ""),
		acp.ImageBlock("image/png", "", ""),
		acp.ImageBlock("image/png", secret, ""),
		acp.AudioBlock("audio/wav", secret),
		acp.ResourceLinkBlock("", "a.txt", "text/plain", 1),
		acp.ResourceLinkBlock("file:///a.txt", "", "text/plain", 1),
		{Type: "resource_link", URI: "file:///a.txt", Name: "a.txt", Size: func() *int64 { v := int64(-1); return &v }()},
		{Type: "resource"},
		{Type: "resource", Resource: &acp.EmbeddedResource{URI: "file:///a.txt"}},
		{Type: "resource", Resource: &acp.EmbeddedResource{URI: "file:///a.txt", Text: &textVal, Blob: &blobVal}},
		{Type: "resource", Resource: &acp.EmbeddedResource{URI: "file:///a.bin", Blob: &emptyVal}},
		acp.BlobResourceBlock("file:///a.bin", "application/octet-stream", secret),
	}
	for i, block := range invalid {
		err := block.Validate()
		if err == nil {
			t.Fatalf("case %d (%+v): expected error", i, block)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("case %d: error leaked raw payload: %v", i, err)
		}
	}
}

func TestPromptBlocksCapabilityGatingAndWireFormat(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte("png-data"))

	t.Run("rejects unsupported capabilities before sending RPC", func(t *testing.T) {
		peer := newClientPeer(t, clientResult)
		ctx := context.Background()
		if err := peer.client.Initialize(ctx); err != nil {
			t.Fatal(err)
		}
		peer.next(t, "initialize")
		session, err := peer.client.NewSession(ctx, "/tmp", nil)
		if err != nil {
			t.Fatal(err)
		}
		peer.next(t, "session/new")

		cases := [][]acp.ContentBlock{
			{},
			{{Type: "text", Raw: json.RawMessage(`{"type":"image","mimeType":"image/png","data":"not-base64"}`)}},
			{acp.ImageBlock("image/png", encoded, "")},
			{acp.AudioBlock("audio/wav", encoded)},
			{acp.TextResourceBlock("file:///a.txt", "text/plain", "body")},
		}
		for i, blocks := range cases {
			var submittedErr error
			called := 0
			_, err := peer.client.PromptBlocksWithSubmission(ctx, ctx, session.SessionID, blocks, func(e error) {
				called++
				submittedErr = e
			})
			if err == nil || called != 1 || submittedErr == nil {
				t.Fatalf("case %d: expected pre-send rejection (err=%v called=%d submittedErr=%v)", i, err, called, submittedErr)
			}
		}
		// Mandatory text + resource_link are accepted even without image/audio/embeddedContext capabilities.
		res, err := peer.client.PromptBlocks(ctx, session.SessionID, []acp.ContentBlock{
			acp.TextBlock("see file"),
			acp.ResourceLinkBlock("file:///tmp/log.txt", "log.txt", "text/plain", 12),
		})
		if err != nil || res.StopReason != acp.EndTurn {
			t.Fatalf("mandatory blocks failed: res=%+v err=%v", res, err)
		}
		frame := peer.next(t, "session/prompt")
		var params acp.PromptParams
		if err := json.Unmarshal(frame.Params, &params); err != nil {
			t.Fatal(err)
		}
		if len(params.Prompt) != 2 || params.Prompt[0].Type != "text" || params.Prompt[1].Type != "resource_link" || params.Prompt[1].URI != "file:///tmp/log.txt" || params.Prompt[1].Name != "log.txt" || params.Prompt[1].Size == nil || *params.Prompt[1].Size != 12 {
			t.Fatalf("unexpected prompt params: %+v", params)
		}
	})

	t.Run("sends image audio and embedded resource when advertised", func(t *testing.T) {
		peer := newClientPeer(t, func(message clientMessage) any {
			if message.Method == "initialize" {
				result := acp.InitializeResult{ProtocolVersion: acp.ProtocolVersion}
				result.AgentCapabilities.PromptCapabilities = acp.PromptCapabilities{Image: true, Audio: true, EmbeddedContext: true}
				return result
			}
			return clientResult(message)
		})
		ctx := context.Background()
		if err := peer.client.Initialize(ctx); err != nil {
			t.Fatal(err)
		}
		peer.next(t, "initialize")
		session, err := peer.client.NewSession(ctx, "/tmp", nil)
		if err != nil {
			t.Fatal(err)
		}
		peer.next(t, "session/new")

		res, err := peer.client.PromptBlocks(ctx, session.SessionID, []acp.ContentBlock{
			acp.TextBlock("inspect"),
			acp.ImageBlock("image/png", encoded, "file:///tmp/shot.png"),
			acp.AudioBlock("audio/wav", encoded),
			acp.TextResourceBlock("file:///tmp/note.md", "text/markdown", "# hi"),
		})
		if err != nil || res.StopReason != acp.EndTurn {
			t.Fatalf("PromptBlocks failed: res=%+v err=%v", res, err)
		}
		frame := peer.next(t, "session/prompt")
		var params acp.PromptParams
		if err := json.Unmarshal(frame.Params, &params); err != nil {
			t.Fatal(err)
		}
		if len(params.Prompt) != 4 || params.Prompt[1].MIMEType != "image/png" || params.Prompt[1].Data != encoded || params.Prompt[1].URI != "file:///tmp/shot.png" || params.Prompt[2].Type != "audio" || params.Prompt[3].Resource == nil || params.Prompt[3].Resource.Text == nil || *params.Prompt[3].Resource.Text != "# hi" {
			t.Fatalf("unexpected wire prompt blocks: %+v", params.Prompt)
		}
	})
}

func TestLimitsSeparateOutgoingAndIncomingMessageBytes(t *testing.T) {
	clientRead, peerWrite := io.Pipe()
	peerRead, clientWrite := io.Pipe()
	conn := acp.NewConnection(clientRead, clientWrite, acp.Handler{}, acp.Limits{
		MessageBytes:         512,
		OutgoingMessageBytes: 8192,
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		dec, enc := json.NewDecoder(peerRead), json.NewEncoder(peerWrite)
		for {
			var msg clientMessage
			if err := dec.Decode(&msg); err != nil {
				return
			}
			switch msg.Method {
			case "big_out":
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"ok": true}})
			case "big_in":
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"data": strings.Repeat("x", 1024)}})
			}
		}
	}()
	t.Cleanup(func() {
		_ = conn.Close()
		_ = peerRead.Close()
		_ = peerWrite.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("peer did not stop")
		}
	})

	// Outgoing message > MessageBytes (512) but <= OutgoingMessageBytes (8192) succeeds.
	var ok map[string]bool
	if err := conn.Call(context.Background(), "big_out", map[string]string{"payload": strings.Repeat("a", 2048)}, &ok); err != nil || !ok["ok"] {
		t.Fatalf("expected large outgoing call to succeed: ok=%v err=%v", ok, err)
	}
	// Outgoing message > OutgoingMessageBytes (8192) fails without disconnecting.
	if err := conn.Call(context.Background(), "big_out", map[string]string{"payload": strings.Repeat("b", 9000)}, &ok); err == nil {
		t.Fatal("expected oversized outgoing call to fail")
	}
	// Incoming response > MessageBytes (512) still fails the connection.
	if err := conn.Call(context.Background(), "big_in", map[string]any{}, &ok); err == nil {
		t.Fatal("expected oversized incoming response to fail")
	}
}
