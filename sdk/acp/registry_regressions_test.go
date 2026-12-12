package acp_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"spool/sdk/acp"
)

func applyRegistryUpdate(t *testing.T, r *acp.SessionRegistry, id, raw string) acp.SessionSnapshot {
	t.Helper()
	snapshot, err := r.Apply(acp.SessionUpdate{SessionID: id, Update: json.RawMessage(raw)})
	if err != nil {
		t.Fatalf("Apply(%q, %s): %v", id, raw, err)
	}
	return snapshot
}

func registryMessage(t *testing.T, r *acp.SessionRegistry, id, messageID string) acp.SessionMessageSnapshot {
	t.Helper()
	snapshot, err := r.Snapshot(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range snapshot.Messages {
		if message.MessageID == messageID {
			return message
		}
	}
	t.Fatalf("message %q missing from %q", messageID, id)
	return acp.SessionMessageSnapshot{}
}

func TestRegistryReplayRebuildsMessages(t *testing.T) {
	for _, target := range []string{"root", "grandchild"} {
		for _, test := range []struct {
			name    string
			updates []string
			text    string
			blocks  int
			meta    string
		}{
			{"no-message-replay", nil, "hello", 1, `{"source":"original"}`},
			{"metadata-and-chunks", []string{
				`{"sessionUpdate":"session_message","messageId":"m","recipientSessionId":null,"_meta":{"source":"replay"}}`,
				`{"sessionUpdate":"session_message_chunk","messageId":"m","content":{"type":"text","text":"he"}}`,
				`{"sessionUpdate":"session_message","messageId":"m","senderMessageId":"sender-message"}`,
				`{"sessionUpdate":"session_message_chunk","messageId":"m","content":{"type":"text","text":"llo"}}`,
			}, "hello", 2, `{"source":"replay"}`},
			{"chunk-only", []string{
				`{"sessionUpdate":"session_message_chunk","messageId":"m","content":{"type":"text","text":"he"}}`,
				`{"sessionUpdate":"session_message_chunk","messageId":"m","content":{"type":"text","text":"llo"}}`,
			}, "hello", 2, `{"source":"original"}`},
			{"metadata-only", []string{
				`{"sessionUpdate":"session_message","messageId":"m","_meta":{"source":"replay"}}`,
			}, "", 0, `{"source":"replay"}`},
			{"complete-body-and-chunk", []string{
				`{"sessionUpdate":"session_message","messageId":"m","content":[{"type":"text","text":"hello"}]}`,
				`{"sessionUpdate":"session_message_chunk","messageId":"m","content":{"type":"text","text":"!"}}`,
			}, "hello!", 2, `{"source":"original"}`},
		} {
			t.Run(target+"/"+test.name, func(t *testing.T) {
				r := acp.NewSessionRegistry(acp.RegistryLimits{})
				if err := r.RegisterRoot("root", "/fixture", nil); err != nil {
					t.Fatal(err)
				}
				applyRegistryUpdate(t, r, "root", `{"sessionUpdate":"subagent_update","sessionId":"child"}`)
				applyRegistryUpdate(t, r, "child", `{"sessionUpdate":"subagent_update","sessionId":"grandchild"}`)
				applyRegistryUpdate(t, r, target, `{"sessionUpdate":"session_message","messageId":"m","senderSessionId":"peer","senderMessageId":"sender-message","recipientSessionId":"root","content":[{"type":"text","text":"hello"}],"_meta":{"source":"original"}}`)
				applyRegistryUpdate(t, r, target, `{"sessionUpdate":"session_message","messageId":"untouched","content":[{"type":"text","text":"keep"}]}`)
				untouched := registryMessage(t, r, target, "untouched")

				for pass := 0; pass < 3; pass++ {
					if err := r.ResetSession("root"); err != nil {
						t.Fatal(err)
					}
					for _, raw := range test.updates {
						applyRegistryUpdate(t, r, target, raw)
					}
					if err := r.EndReplay("root"); err != nil {
						t.Fatal(err)
					}
					message := registryMessage(t, r, target, "m")
					var text strings.Builder
					blocks := 0
					if message.Content != nil {
						blocks = len(*message.Content)
						for _, block := range *message.Content {
							text.WriteString(block.Text)
						}
					}
					if text.String() != test.text || blocks != test.blocks || (test.blocks == 0 && message.Content != nil) {
						t.Fatalf("replay %d retained or duplicated an old body: %#v", pass, message)
					}
					if message.SenderSessionID == nil || *message.SenderSessionID != "peer" || message.SenderMessageID == nil || *message.SenderMessageID != "sender-message" || string(message.Meta) != test.meta {
						t.Fatalf("replay %d lost message metadata: %#v", pass, message)
					}
					if test.name == "metadata-and-chunks" && message.RecipientSessionID != nil {
						t.Fatal("explicit null did not clear replay recipient", message)
					}
					if got := registryMessage(t, r, target, "untouched"); !reflect.DeepEqual(got, untouched) {
						t.Fatal("replay removed an unreplayed message", got)
					}
				}
			})
		}
	}
}

func TestRegistryReplayQueryTracksNewDescendants(t *testing.T) {
	r := acp.NewSessionRegistry(acp.RegistryLimits{})
	for _, id := range []string{"root", "other"} {
		if err := r.RegisterRoot(id, "/fixture", nil); err != nil {
			t.Fatal(err)
		}
	}
	if replaying, err := r.CheckUpdate("root"); err != nil || replaying {
		t.Fatal("new root is not live", replaying, err)
	}
	if _, err := r.CheckUpdate("missing"); err == nil {
		t.Fatal("unknown session accepted an update")
	}
	if err := r.BeginReplay("root"); err != nil {
		t.Fatal(err)
	}
	applyRegistryUpdate(t, r, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","capabilities":{"cancel":{}}}`)
	applyRegistryUpdate(t, r, "child", `{"sessionUpdate":"subagent_update","sessionId":"grandchild","capabilities":{"cancel":{}}}`)
	applyRegistryUpdate(t, r, "child", `{"sessionUpdate":"session_message_chunk","messageId":"m","content":{"type":"text","text":"he"}}`)
	applyRegistryUpdate(t, r, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","title":"replayed"}`)
	applyRegistryUpdate(t, r, "child", `{"sessionUpdate":"session_message_chunk","messageId":"m","content":{"type":"text","text":"llo"}}`)
	for _, id := range []string{"root", "child", "grandchild"} {
		if replaying, err := r.CheckUpdate(id); err != nil || !replaying {
			t.Fatal("new descendant did not inherit replay", id, replaying, err)
		}
	}
	if replaying, err := r.CheckUpdate("other"); err != nil || replaying {
		t.Fatal("replay affected an unrelated root", replaying, err)
	}
	if err := r.EndReplay("root"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"root", "child", "grandchild"} {
		if replaying, err := r.CheckUpdate(id); err != nil || replaying {
			t.Fatal("replay marker survived the lifecycle response", id, replaying, err)
		}
	}
	applyRegistryUpdate(t, r, "child", `{"sessionUpdate":"session_message","messageId":"m","_meta":{"live":true}}`)
	applyRegistryUpdate(t, r, "child", `{"sessionUpdate":"session_message_chunk","messageId":"m","content":{"type":"text","text":"!"}}`)
	message := registryMessage(t, r, "child", "m")
	if message.Content == nil || len(*message.Content) != 3 || (*message.Content)[0].Text != "he" || (*message.Content)[1].Text != "llo" || (*message.Content)[2].Text != "!" {
		t.Fatal("repeated subagent replay or live metadata reset a rebuilt message", message)
	}
	if err := r.BeginReplay("root"); err != nil {
		t.Fatal(err)
	}
	if err := r.MarkClosed("root"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"root", "child", "grandchild"} {
		if replaying, err := r.CheckUpdate(id); err == nil || replaying {
			t.Fatal("close retained replay authority", id, replaying, err)
		}
	}
	if err := r.BeginReplay("root"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"root", "child", "grandchild"} {
		if replaying, err := r.CheckUpdate(id); err != nil || !replaying {
			t.Fatal("closed subtree could not rebuild history", id, replaying, err)
		}
	}
	if err := r.AbortReplay("root"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"root", "child", "grandchild"} {
		if replaying, err := r.CheckUpdate(id); err == nil || replaying {
			t.Fatal("aborted replay reactivated a closed subtree", id, replaying, err)
		}
	}
	r.Disconnect()
	if _, err := r.CheckUpdate("other"); err == nil {
		t.Fatal("disconnected root accepted an update")
	}
}

func TestRegistryReplayRejectedBodyDoesNotConsumeFirstUpdate(t *testing.T) {
	r := acp.NewSessionRegistry(acp.RegistryLimits{MaxBytes: 700})
	if err := r.RegisterRoot("root", "/fixture", nil); err != nil {
		t.Fatal(err)
	}
	original := `{"sessionUpdate":"session_message","messageId":"m","content":[{"type":"text","text":"hello"}],"_meta":{"note":"` + strings.Repeat("m", 400) + `"}}`
	applyRegistryUpdate(t, r, "root", original)
	if err := r.BeginReplay("root"); err != nil {
		t.Fatal(err)
	}
	before := registryMessage(t, r, "root", "m")
	oversized := `{"sessionUpdate":"session_message_chunk","messageId":"m","content":{"type":"text","text":"` + strings.Repeat("x", 300) + `"}}`
	if _, err := r.Apply(acp.SessionUpdate{SessionID: "root", Update: json.RawMessage(oversized)}); err == nil {
		t.Fatal("replay exceeded the registry byte limit")
	}
	if got := registryMessage(t, r, "root", "m"); !reflect.DeepEqual(got, before) {
		t.Fatal("rejected first replay body changed history", got)
	}
	applyRegistryUpdate(t, r, "root", `{"sessionUpdate":"session_message_chunk","messageId":"m","content":{"type":"text","text":"hello"}}`)
	message := registryMessage(t, r, "root", "m")
	if message.Content == nil || len(*message.Content) != 1 || (*message.Content)[0].Text != "hello" || !reflect.DeepEqual(message.Meta, before.Meta) {
		t.Fatal("rejected replay consumed first-body replacement or lost metadata", message)
	}
}

func TestRegistryCloseAndDeleteRevokeSubtreeControl(t *testing.T) {
	for _, method := range []string{"session/close", "session/delete"} {
		t.Run(method, func(t *testing.T) {
			r := acp.NewSessionRegistry(acp.RegistryLimits{})
			for _, id := range []string{"root", "other"} {
				if err := r.RegisterRoot(id, "/fixture", nil); err != nil {
					t.Fatal(err)
				}
			}
			applyRegistryUpdate(t, r, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","title":"Worker","cwd":"/child","capabilities":{"cancel":{}},"state":{"state":"working"}}`)
			applyRegistryUpdate(t, r, "child", `{"sessionUpdate":"subagent_update","sessionId":"grandchild","capabilities":{"cancel":{}},"state":{"state":"working"}}`)
			applyRegistryUpdate(t, r, "grandchild", `{"sessionUpdate":"session_message","messageId":"history","content":[{"type":"text","text":"keep"}]}`)
			before, err := r.Subtree("root")
			if err != nil {
				t.Fatal(err)
			}
			peer := newFeaturePeer(t, func(c *acp.Client) {
				c.Registry = r
				c.InitializeResult.AgentCapabilities.SessionCapabilities.Close = &acp.Capability{}
				c.InitializeResult.AgentCapabilities.SessionCapabilities.Delete = &acp.Capability{}
			}, func(_ *featurePeer, m clientMessage) any {
				if m.Method != method {
					t.Errorf("unexpected lifecycle request: %s", m.Method)
				}
				return struct{}{}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if method == "session/close" {
				err = peer.client.CloseSession(ctx, "root")
			} else {
				err = peer.client.DeleteSession(ctx, "root")
			}
			if err != nil {
				t.Fatal(err)
			}
			peer.next(t, method)
			after, err := r.Subtree("root")
			if err != nil || len(after) != len(before) {
				t.Fatal("close/delete removed historical topology", after, err)
			}
			for i, snapshot := range after {
				if snapshot.Capabilities != nil || snapshot.State != nil || snapshot.Revision <= before[i].Revision {
					t.Fatal("close/delete retained current subtree control", snapshot)
				}
				want := before[i]
				want.Capabilities, want.State = nil, nil
				want.Revision = snapshot.Revision
				if !reflect.DeepEqual(snapshot, want) {
					t.Fatal("close/delete changed historical data", snapshot, want)
				}
			}
			for _, id := range []string{"child", "grandchild"} {
				for _, mutation := range []string{"session/cancel", "session/prompt", "session/load", "session/resume", "session/delete", "session/set_title"} {
					if err := r.CheckMutation(id, mutation); err == nil {
						t.Fatalf("closed descendant %q allowed %s", id, mutation)
					}
				}
				if err := r.EndReplay(id); err == nil {
					t.Fatal("descendant replay reactivated a closed subtree", id)
				}
			}
			for _, update := range []acp.SessionUpdate{
				{SessionID: "root", Update: json.RawMessage(`{"sessionUpdate":"subagent_update","sessionId":"child","capabilities":{"cancel":{}}}`)},
				{SessionID: "child", Update: json.RawMessage(`{"sessionUpdate":"subagent_update","sessionId":"grandchild","capabilities":{"cancel":{}}}`)},
				{SessionID: "grandchild", Update: json.RawMessage(`{"sessionUpdate":"session_message_chunk","messageId":"history","content":{"type":"text","text":"stale"}}`)},
			} {
				if _, err := r.Apply(update); err == nil {
					t.Fatal("closed subtree accepted a stale update", update)
				}
			}
			if got, err := r.Subtree("root"); err != nil || !reflect.DeepEqual(got, after) {
				t.Fatal("rejected stale update changed the subtree", got, err)
			}
			if r.CheckMutation("root", "session/prompt") == nil || r.CheckMutation("root", "session/resume") != nil || r.CheckMutation("other", "session/prompt") != nil {
				t.Fatal("close/delete changed root lifecycle or unrelated root semantics")
			}

			if err := r.BeginReplay("root"); err != nil {
				t.Fatal(err)
			}
			applyRegistryUpdate(t, r, "child", `{"sessionUpdate":"subagent_update","sessionId":"grandchild","capabilities":{"cancel":{}},"state":{"state":"working"}}`)
			if err := r.EndReplay("root"); err != nil {
				t.Fatal(err)
			}
			if r.CheckMutation("grandchild", "session/cancel") == nil {
				t.Fatal("historical replay restored descendant control")
			}
			applyRegistryUpdate(t, r, "child", `{"sessionUpdate":"subagent_update","sessionId":"grandchild","capabilities":{"cancel":{}}}`)
			if err := r.CheckMutation("grandchild", "session/cancel"); err != nil {
				t.Fatal("fresh declaration after explicit root resume did not restore control", err)
			}
		})
	}
}
