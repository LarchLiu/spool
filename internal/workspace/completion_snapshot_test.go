package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type finalSnapshotRunner struct {
	fakeRunner
	run func(context.Context, agent.AgentRequest, func(agent.AgentEvent) error) (agent.AgentResult, error)
}

func (r *finalSnapshotRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	return r.run(ctx, request, emit)
}

func TestFinalPartsSnapshotSurvivesCancelledEventCallback(t *testing.T) {
	localSessionHomes(t)
	for _, final := range []bool{true, false} {
		for _, empty := range []bool{false, true} {
			name := "final"
			if !final {
				name = "incremental"
			}
			if empty {
				name += "/empty"
			}
			t.Run(name, func(t *testing.T) {
				s := testStore(t)
				chat, err := s.createSession("", "", chatmodel.BackendCodex)
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				live := []chatmodel.Part{
					{ID: "reply", Role: "assistant", Kind: "text", Text: "partial"},
					{ID: "tool", Role: "assistant", Kind: "tool_use", Name: "Read", Text: "{}", Native: &chatmodel.ToolNative{Kind: "read", Status: chatmodel.ToolRunning}},
					{ID: "tool", Role: "tool", Kind: "tool_result", Text: "long running output", Native: &chatmodel.ToolNative{Kind: "read", Status: chatmodel.ToolRunning}},
				}
				settled := []chatmodel.Part{
					{ID: "reply", Role: "assistant", Kind: "text", Text: "partial finished"},
					{ID: "tool", Role: "assistant", Kind: "tool_use", Name: "Read", Text: "{}", Native: &chatmodel.ToolNative{Kind: "read", Status: chatmodel.ToolFailed}},
					{ID: "tool", Role: "tool", Kind: "tool_result", Text: "x", Native: &chatmodel.ToolNative{Kind: "read", Status: chatmodel.ToolFailed}},
					{ID: "steered", Role: "user", Kind: "text", Text: "follow up"},
				}
				if empty {
					settled = nil
				}
				rejected := false
				runner := &finalSnapshotRunner{run: func(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
					if err := emit(agent.AgentEvent{Type: "turn", TurnID: "native-turn"}); err != nil {
						t.Fatal(err)
					}
					for _, part := range live {
						event := agent.AgentEvent{Type: "part", Part: &part}
						if part.Kind == "text" {
							event.Type, event.Text = "delta", part.Text
						}
						if err := emit(event); err != nil {
							t.Fatal(err)
						}
					}
					cancel()
					part := chatmodel.Part{ID: "tool", Role: "assistant", Kind: "tool_use", Native: &chatmodel.ToolNative{Kind: "read", Status: chatmodel.ToolFailed}}
					rejected = errors.Is(emit(agent.AgentEvent{Type: "tool", Part: &part}), context.Canceled)
					result := agent.AgentResult{Parts: settled, PartsFinal: final}
					if !empty {
						result.Text, result.Steered = "partial finished", 1
					}
					return result, ctx.Err()
				}}
				a := NewApp(s, runner, "", "")
				t.Cleanup(func() { _ = a.Close() })
				result, err := a.runTurn(ctx, chat.ID, "Run checks", nil)
				if !errors.Is(err, context.Canceled) || !rejected {
					t.Fatalf("fixture did not reject cancelled settlement: %v, rejected=%v", err, rejected)
				}
				want := live
				if final {
					want = settled
				}
				got := append([]chatmodel.Part(nil), result.Parts...)
				for i := range got {
					got[i].Tool = nil
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("terminal result replaced its parts: got %#v, want %#v", result.Parts, want)
				}
				a.liveMu.Lock()
				completed := a.completed[chat.ID]
				a.liveMu.Unlock()
				if completed.spans != 1+result.Steered || completed.turn.NativeTurnID != "native-turn" {
					t.Fatalf("terminal settlement changed steering/native binding: %+v", completed)
				}
				current, ok := s.Get(chat.ID)
				if !ok {
					t.Fatal("chat missing")
				}
				snapshot := a.snapshot(current)
				if len(snapshot.Turns) != 1 {
					t.Fatalf("terminal turn missing: %+v", snapshot.Turns)
				}
				turn := snapshot.Turns[0]
				if turn.Status != chatmodel.StatusStopped || turn.InputEnd-turn.PartStart != 1 || turn.PartEnd != len(snapshot.Transcript.Parts) {
					t.Fatalf("terminal status or input/output ranges changed: %+v", turn)
				}
				parts := snapshot.Transcript.Parts[turn.PartStart:turn.PartEnd]
				if len(parts) == 0 || parts[0].Role != "user" || parts[0].Text != "Run checks" {
					t.Fatalf("terminal snapshot lost its input prefix: %+v", parts)
				}
				if final {
					if !reflect.DeepEqual(parts[1:], completed.turn.Parts[1:]) || len(parts) != 1+len(settled) || turn.Reply != result.Text {
						t.Fatalf("terminal snapshot retained stale output: %+v", turn)
					}
					for i, part := range parts[1:] {
						if part.ID != settled[i].ID || part.Kind != settled[i].Kind || part.Text != settled[i].Text {
							t.Fatalf("terminal snapshot changed complete output: %+v", part)
						}
						if toolPart(part) && (part.Tool == nil || part.Tool.Status != chatmodel.ToolFailed) {
							t.Fatalf("cancelled terminal tool is still running: %+v", part)
						}
					}
				} else {
					if parts[2].Tool == nil || parts[2].Tool.Status != chatmodel.ToolRunning || parts[3].Text != live[2].Text {
						t.Fatalf("incremental runner behavior changed: %+v", parts)
					}
				}
			})
		}
	}
}

func TestCompletedSnapshotWaitsForAllStreamedOutput(t *testing.T) {
	t.Parallel()
	input := chatmodel.Part{Role: "user", Kind: "text", Text: "Run checks"}
	liveParts := []chatmodel.Part{
		input,
		{Role: "assistant", Kind: "text", Text: "I will "},
		{Role: "assistant", Kind: "text", Text: "run checks."},
		{Role: "assistant", Kind: "thinking", Text: "First "},
		{Role: "assistant", Kind: "thinking", Text: "think."},
		{Role: "assistant", Kind: "tool_use", Name: "exec_command", Text: "go test ./..."},
		{Role: "tool", Kind: "tool_result", Text: "chunk one\n"},
		{Role: "tool", Kind: "tool_result", Text: "chunk two\n"},
	}
	for _, status := range []chatmodel.SessionStatus{chatmodel.StatusCompleted, chatmodel.StatusStopped} {
		for _, scenario := range []string{"missing result", "partial result", "different result", "missing thinking", "newer answer", "no live answer"} {
			t.Run(string(status)+"/"+scenario, func(t *testing.T) {
				finished := chatmodel.Turn{ID: "turn-1", Status: status, InputEnd: 1, PartEnd: len(liveParts), Parts: liveParts}
				if scenario == "no live answer" {
					finished.Parts = append([]chatmodel.Part{input}, liveParts[3:]...)
					finished.PartEnd = len(finished.Parts)
				}
				populateTurnContent(&finished)
				reply := finished.Reply
				if scenario == "newer answer" || scenario == "no live answer" {
					reply += " All done."
				}
				fullParts := []chatmodel.Part{
					input,
					{Role: "assistant", Kind: "thinking", Text: "First think.", Model: "native-model"},
					{Role: "assistant", Kind: "tool_use", Name: "shell", Text: "go test ./...", Model: "native-model"},
					{Role: "tool", Kind: "tool_result", Text: "chunk one\nchunk two\n"},
					{Role: "assistant", Kind: "text", Text: reply},
				}
				partial := append([]chatmodel.Part(nil), fullParts...)
				switch scenario {
				case "missing result", "newer answer", "no live answer":
					partial = append(partial[:3], partial[4:]...)
				case "partial result":
					partial[3].Text = "chunk one\n"
				case "different result":
					partial = append([]chatmodel.Part(nil), liveParts...)
					partial[len(partial)-1].Text = "unrelated output with more bytes\n"
				case "missing thinking":
					partial = append(partial[:1], partial[2:]...)
				}
				snapshot := func(parts []chatmodel.Part) chatmodel.Session {
					turn := chatmodel.Turn{ID: finished.ID, Status: status, InputEnd: 1, PartEnd: len(parts), Parts: parts, Model: "native-model"}
					populateTurnContent(&turn)
					return chatmodel.Session{ID: "chat-1", Status: status, Turns: []chatmodel.Turn{turn}, Transcript: chatmodel.Transcript{Source: "codex-native", Parts: parts}}
				}
				app := &App{completed: map[string]completedTurn{"chat-1": {turn: finished}}}
				for range 2 {
					got := app.snapshot(snapshot(partial))
					if _, exists := app.completed[got.ID]; !exists {
						t.Fatal("fallback released before native tool/thinking content caught up")
					}
					last := got.Turns[0]
					if last.Reply != reply || last.Status != status || last.PartEnd != len(got.Transcript.Parts) || last.InputEnd != 1 {
						t.Fatalf("fallback lost answer, lifecycle or ranges: %+v", last)
					}
					var results, thoughts strings.Builder
					for _, part := range got.Transcript.Parts {
						if part.Kind == "tool_result" {
							results.WriteString(part.Text)
						}
						if part.Kind == "thinking" {
							thoughts.WriteString(part.Text)
						}
					}
					if results.String() != "chunk one\nchunk two\n" || thoughts.String() != "First think." {
						t.Fatal("fallback lost streamed output")
					}
				}
				got := app.snapshot(snapshot(fullParts))
				if _, exists := app.completed[got.ID]; exists {
					t.Fatal("normalized native content did not release the fallback")
				}
				if len(got.Transcript.Parts) != len(fullParts) || got.Turns[0].Reply != reply || finished.Parts[len(finished.Parts)-1].Text != "chunk two\n" {
					t.Fatal("native normalization duplicated content or mutated the fallback")
				}
			})
		}
	}
}

func TestCompletedSnapshotPreservesSuffixOrigins(t *testing.T) {
	t.Parallel()
	input := chatmodel.Part{Role: "user", Kind: "text", Text: "prompt"}
	live := chatmodel.Turn{ID: "turn", Status: chatmodel.StatusCompleted, InputEnd: 1, Parts: []chatmodel.Part{
		input,
		{ID: "answer", Role: "assistant", Kind: "text", TextOrigin: chatmodel.TextOriginModel, Text: "pre"},
		{Role: "tool", Kind: "tool_result", Text: "still missing from native"},
	}}
	populateTurnContent(&live)
	nativeParts := []chatmodel.Part{
		input,
		{ID: "answer", Role: "assistant", Kind: "text", TextOrigin: chatmodel.TextOriginModel, Text: "prefix"},
		{ID: "command", Role: "assistant", Kind: "text", TextOrigin: chatmodel.TextOriginLocalCommand, Text: "local"},
		{ID: "unknown", Role: "assistant", Kind: "text", Text: "unknown"},
		{ID: "final", Role: "assistant", Kind: "text", TextOrigin: chatmodel.TextOriginModel, Text: "final"},
	}
	native := chatmodel.Turn{ID: live.ID, Status: live.Status, InputEnd: 1, Parts: nativeParts}
	populateTurnContent(&native)
	got, used := mergeCompletedTurn(chatmodel.Session{Turns: []chatmodel.Turn{native}, Transcript: chatmodel.Transcript{Parts: nativeParts}}, completedTurn{turn: live})
	if !used || got.Turns[0].Reply != "prefixlocalunknownfinal" {
		t.Fatalf("recovery failed: %+v", got.Turns)
	}
	want := []chatmodel.Part{
		{ID: "answer", Role: "assistant", Kind: "text", TextOrigin: chatmodel.TextOriginModel, Text: "fix"},
		nativeParts[2], nativeParts[3], nativeParts[4],
	}
	if !reflect.DeepEqual(got.Turns[0].Parts[len(live.Parts):], want) {
		t.Fatalf("suffix provenance changed: %+v", got.Turns[0].Parts)
	}
}

func TestResultOnlyRecoveryDoesNotInferModelOrigin(t *testing.T) {
	localSessionHomes(t)
	for _, origin := range []string{"", chatmodel.TextOriginModel, chatmodel.TextOriginLocalCommand} {
		t.Run("origin="+origin, func(t *testing.T) {
			s := testStore(t)
			chat, err := s.createSession("", "", chatmodel.BackendCodex)
			if err != nil {
				t.Fatal(err)
			}
			runner := &finalSnapshotRunner{run: func(_ context.Context, _ agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
				if origin != "" {
					part := chatmodel.Part{Role: "assistant", Kind: "text", TextOrigin: origin, Text: "prefix"}
					if err := emit(agent.AgentEvent{Type: "delta", Text: part.Text, Part: &part}); err != nil {
						return agent.AgentResult{}, err
					}
					return agent.AgentResult{Text: "prefix missing"}, nil
				}
				return agent.AgentResult{Text: "missing"}, nil
			}}
			a := NewApp(s, runner, "", "")
			t.Cleanup(func() { _ = a.Close() })
			if _, err := a.runTurn(t.Context(), chat.ID, "prompt", nil); err != nil {
				t.Fatal(err)
			}
			a.liveMu.Lock()
			parts := a.completed[chat.ID].turn.Parts
			a.liveMu.Unlock()
			if len(parts) < 2 || parts[len(parts)-1].TextOrigin != "" {
				t.Fatalf("unattributed recovery promoted to model: %+v", parts)
			}
		})
	}
}

func TestResultOnlyRecoveryDoesNotDuplicateSteeredAnswer(t *testing.T) {
	localSessionHomes(t)
	s := testStore(t)
	chat, err := s.createSession("", "", chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	runner := &finalSnapshotRunner{run: func(_ context.Context, _ agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
		for _, text := range []string{"earlier answer", "latest answer"} {
			part := chatmodel.Part{ID: text, Role: "assistant", Kind: "text", TextOrigin: chatmodel.TextOriginModel}
			if err := emit(agent.AgentEvent{Type: "delta", Text: text, Part: &part}); err != nil {
				return agent.AgentResult{}, err
			}
		}
		return agent.AgentResult{Text: "latest answer", Steered: 1}, nil
	}}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	if _, err := a.runTurn(t.Context(), chat.ID, "prompt", nil); err != nil {
		t.Fatal(err)
	}
	a.liveMu.Lock()
	parts := a.completed[chat.ID].turn.Parts
	a.liveMu.Unlock()
	if len(parts) != 3 || parts[2].Text != "latest answer" || parts[2].TextOrigin != chatmodel.TextOriginModel {
		t.Fatalf("latest answer duplicated or lost provenance: %+v", parts)
	}
}

func TestCompletedSnapshotKeepsInputBeforeNativeWritesAnything(t *testing.T) {
	t.Parallel()
	for _, input := range []chatmodel.Part{
		{Role: "user", Kind: "text", Text: "A failed prompt"},
		{Role: "user", Kind: "image", Text: "[image]"},
		{Role: "user", Kind: "context", Text: "notes.txt"},
	} {
		t.Run(input.Kind, func(t *testing.T) {
			turn := chatmodel.Turn{ID: "turn-1", Status: chatmodel.StatusFailed, InputEnd: 1, PartEnd: 1, Parts: []chatmodel.Part{input}}
			populateTurnContent(&turn)
			app := &App{completed: map[string]completedTurn{"chat-1": {turn: turn}}}
			got := app.snapshot(chatmodel.Session{ID: "chat-1", Status: turn.Status, Turns: []chatmodel.Turn{{ID: turn.ID, Status: turn.Status}}})
			if _, exists := app.completed[got.ID]; !exists || len(got.Transcript.Parts) != 1 || !reflect.DeepEqual(got.Transcript.Parts[0], input) {
				t.Fatal("empty native metadata discarded the failed input")
			}
		})
	}
}

func TestCompletedSnapshotAcceptsNativeFileChangeNormalization(t *testing.T) {
	t.Parallel()
	for _, withCall := range []bool{false, true} {
		t.Run(map[bool]string{false: "event-only", true: "patch-call"}[withCall], func(t *testing.T) {
			patch := "*** Begin Patch\n*** Update File: main.go\n@@\n-old\n+new\n*** End Patch"
			diff := "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-old\n+new"
			parts := []chatmodel.Part{
				{Role: "user", Kind: "text", Text: "Update main.go"},
				{Role: "assistant", Kind: "tool_use", Name: "fileChange", Text: "Updated workspace files"},
				{Role: "tool", Kind: "tool_result", Text: diff},
				{Role: "assistant", Kind: "text", Text: "Updated."},
			}
			finished := chatmodel.Turn{ID: "turn-1", Status: chatmodel.StatusCompleted, InputEnd: 1, PartEnd: len(parts), Parts: parts}
			populateTurnContent(&finished)
			path := filepath.Join(t.TempDir(), "native.jsonl")
			file, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			encoder := json.NewEncoder(file)
			add := func(kind string, payload map[string]any) {
				t.Helper()
				if err := encoder.Encode(map[string]any{"type": kind, "payload": payload}); err != nil {
					t.Fatal(err)
				}
			}
			add("response_item", map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": finished.Prompt}}})
			if withCall {
				add("response_item", map[string]any{"type": "custom_tool_call", "call_id": "patch-1", "name": "apply_patch", "input": patch})
			}
			add("event_msg", map[string]any{"type": "item_completed", "item": map[string]any{"type": "FileChange", "id": "patch-1", "changes": []any{map[string]any{"path": "main.go", "diff": "@@ -1 +1 @@\n-old\n+new"}}}})
			if withCall {
				add("response_item", map[string]any{"type": "custom_tool_call_output", "call_id": "patch-1", "output": "Success. Updated main.go"})
			}
			add("response_item", map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": finished.Reply}}})
			transcript, err := agent.ParseSessionTranscript(chatmodel.BackendCodex, path)
			if err != nil {
				t.Fatal(err)
			}
			native := chatmodel.Turn{ID: finished.ID, Status: finished.Status, InputEnd: 1, PartEnd: len(transcript.Parts), Parts: transcript.Parts}
			populateTurnContent(&native)
			app := &App{completed: map[string]completedTurn{"chat-1": {turn: finished}}}
			got := app.snapshot(chatmodel.Session{ID: "chat-1", Status: native.Status, Turns: []chatmodel.Turn{native}, Transcript: transcript})
			if _, exists := app.completed[got.ID]; exists {
				t.Fatal("native file-change normalization did not release the fallback")
			}
			if len(got.Transcript.Parts) != 4 || got.Transcript.Parts[2].Text != diff || (withCall && got.Transcript.Parts[1].Text != patch) {
				t.Fatal("native file-change content was replaced by the live title", got.Transcript.Parts)
			}
		})
	}
}

func TestNativeOutputCoveragePreservesRepeatedAndOrderedContent(t *testing.T) {
	t.Parallel()
	result := func(text string) chatmodel.Part {
		return chatmodel.Part{Role: "tool", Kind: "tool_result", Text: text}
	}
	for _, test := range []struct {
		name         string
		native, live []chatmodel.Part
		covered      bool
	}{
		{"joined native", []chatmodel.Part{result("firstsecond")}, []chatmodel.Part{result("first"), result("second")}, true},
		{"split native", []chatmodel.Part{result("first"), result("second")}, []chatmodel.Part{result("firstsecond")}, true},
		{"additional native", []chatmodel.Part{result("first extra second")}, []chatmodel.Part{result("first"), result("second")}, true},
		{"repeated content missing", []chatmodel.Part{result("same")}, []chatmodel.Part{result("same"), result("same")}, false},
		{"reordered output", []chatmodel.Part{result("secondfirst")}, []chatmodel.Part{result("first"), result("second")}, false},
		{"wrong kind", []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "result"}}, []chatmodel.Part{result("result")}, false},
		{"different tool input", []chatmodel.Part{{Role: "assistant", Kind: "tool_use", Text: "false"}}, []chatmodel.Part{{Role: "assistant", Kind: "tool_use", Text: "ls"}}, false},
		{"missing repeated call", []chatmodel.Part{{Role: "assistant", Kind: "tool_use", Text: "ls"}}, []chatmodel.Part{{Role: "assistant", Kind: "tool_use", Text: "ls"}, {Role: "assistant", Kind: "tool_use", Text: "ls"}}, false},
		{"no assistant answer", []chatmodel.Part{result("tool-only")}, []chatmodel.Part{result("tool-only")}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := nativeOutputCovers(test.native, test.live); got != test.covered {
				t.Fatalf("coverage = %v, want %v", got, test.covered)
			}
		})
	}
}
