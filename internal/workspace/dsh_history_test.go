package workspace

import (
	"context"
	"reflect"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestDSHHistoryRevisionStream(t *testing.T) {
	for _, empty := range []bool{false, true} {
		t.Run(map[bool]string{false: "turn", true: "empty-snapshot"}[empty], func(t *testing.T) {
			store := testStore(t)
			chat := dshWorkspaceChat(t, store)
			runner := &workspaceDSHRunner{}
			app := NewApp(store, runner, "", "")
			t.Cleanup(func() { app.Close() })
			if _, err := app.runTurn(t.Context(), chat.ID, "initial prompt", nil); err != nil {
				t.Fatal(err)
			}
			cookie, _ := loginRequest(t, app, "dsh-owner")
			ctx, cancel := context.WithCancel(t.Context())
			request := localRequest("GET", "/api/chats/"+chat.ID+"/events?dsh_native=1&agent_profiles=1", nil).WithContext(ctx)
			request.AddCookie(cookie)
			stream, done := newStreamRecorder(), make(chan struct{})
			go func() { defer close(done); app.ServeHTTP(stream, request) }()
			defer func() { cancel(); <-done }()
			event, initial := readChatStreamFrame(t, stream)
			if event != "snapshot" || initial.NativeHistory == nil || initial.NativeHistory.Version != "header:1" {
				t.Fatalf("initial native version missing: %s %+v", event, initial.NativeHistory)
			}
			runner.dshMu.Lock()
			runner.history.Version = "header:2"
			if empty {
				runner.history.Turns, runner.history.Parts = []chatmodel.Turn{}, []chatmodel.Part{}
			} else {
				runner.history.Parts = ownedParts(runner.history.Parts)
				runner.history.Parts[1].Text = "short replacement"
			}
			runner.dshMu.Unlock()
			if err := store.touchSession(chat.ID); err != nil {
				t.Fatal(err)
			}
			for range 4 {
				event, revised := readChatStreamFrame(t, stream)
				if event == "metadata" {
					continue
				}
				want := "turn"
				if empty {
					want = "snapshot"
				}
				if event != want || revised.NativeHistory == nil || revised.NativeHistory.Version != "header:2" || revised.Transcript.SourceID != initial.Transcript.SourceID {
					t.Fatalf("missing authoritative revision: %s %+v", event, revised)
				}
				if empty && (len(revised.Turns) != 0 || len(revised.Transcript.Parts) != 0) {
					t.Fatalf("empty replacement revived history: %+v", revised)
				}
				if !empty && revised.Transcript.Parts[len(revised.Transcript.Parts)-1].Text != "short replacement" {
					t.Fatalf("old body survived: %+v", revised.Transcript)
				}
				return
			}
			t.Fatal("revision body was not sent")
		})
	}
}

func TestLiveToolProjectionReplayIsIdempotent(t *testing.T) {
	t.Parallel()
	call := chatmodel.Part{ID: "call", Role: "assistant", Kind: "tool_use", Name: "read", Text: `{"path":"file.go"}`, Replace: true,
		Native: &chatmodel.ToolNative{Status: chatmodel.ToolCompleted}}
	result := chatmodel.Part{ID: "call", Role: "tool", Kind: "tool_result", Text: "complete result", Images: []string{"data:image/png;base64,AA=="}, Replace: true,
		Native: &chatmodel.ToolNative{Status: chatmodel.ToolCompleted}}
	turn := chatmodel.Turn{}
	for range 3 {
		for _, part := range []chatmodel.Part{call, result} {
			if !updateTurnTool(&turn, part) {
				appendTurnPart(&turn, part)
			}
		}
	}
	if len(turn.Parts) != 2 || turn.Parts[0].Text != call.Text || turn.Parts[1].Text != result.Text || len(turn.Parts[1].Images) != 1 {
		t.Fatalf("complete replay lost arguments or duplicated results: %+v", turn.Parts)
	}
	before := ownedParts(turn.Parts)
	if updateTurnTool(&turn, chatmodel.Part{ID: "call", Role: "user", Kind: "tool_use", Text: "wrong role", Replace: true}) || !reflect.DeepEqual(before, turn.Parts) {
		t.Fatal("tool update crossed role identity")
	}
	if !updateTurnTool(&turn, chatmodel.Part{ID: "call", Kind: "tool_use", Native: &chatmodel.ToolNative{Status: chatmodel.ToolFailed}}) || turn.Parts[0].Text != call.Text {
		t.Fatal("legacy partial call completion lost its arguments")
	}
}

type dshHistoryIdentityRunner struct{ *workspaceDSHRunner }

func (r *dshHistoryIdentityRunner) Run(ctx context.Context, q agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	for _, event := range r.events {
		if event.History == nil {
			continue
		}
		for i := range event.History.Parts {
			if event.History.Parts[i].ID == "input" {
				event.History.Parts[i].ClientMessageID = "spool-" + q.TurnID
			}
		}
	}
	return r.workspaceDSHRunner.Run(ctx, q, emit)
}

func TestDSHHistoryReplacementRebasesLiveSnapshot(t *testing.T) {
	store := testStore(t)
	chat := dshWorkspaceChat(t, store)
	runner := &dshHistoryIdentityRunner{workspaceDSHRunner: &workspaceDSHRunner{}}
	app := NewApp(store, runner, "", "")
	t.Cleanup(func() { app.Close() })
	directory, err := store.sessionDirectory(chat)
	if err != nil {
		t.Fatal(err)
	}
	parts := []chatmodel.Part{{ID: "historic", Role: "assistant", Kind: "text", Text: "revised history"},
		{ID: "input", Role: "user", Kind: "text", Text: "prompt"}, {ID: "answer", Role: "assistant", Kind: "text", Text: "short"}}
	history := agent.DSHHistory{SessionID: "session:opaque/one", WorkingDirectory: directory, Version: "header:9", Status: "available", Parts: parts,
		Turns: []chatmodel.Turn{{ID: "older", PartStart: 0, InputEnd: 0, PartEnd: 1, Status: chatmodel.StatusCompleted},
			{ID: "dsh:turn/one", PartStart: 1, InputEnd: 2, PartEnd: 3, Status: chatmodel.StatusRunning}}}
	runner.events = []agent.AgentEvent{{Type: "history", TurnID: "dsh:turn/one", History: &history},
		{Type: "part", Part: &chatmodel.Part{ID: "answer", Role: "assistant", Kind: "text", Text: "short", Replace: true}}}
	replacements := 0
	_, err = app.runTurn(t.Context(), chat.ID, "prompt", func(event agent.AgentEvent) error {
		if event.Type != "history" && event.Type != "part" {
			return nil
		}
		meta, _ := store.getSession(chat.ID)
		// A fresh read can still describe the previous native surface. The
		// in-memory body must retain the matching runner revision.
		meta.Transcript = chatmodel.Transcript{SourceID: "stale", Parts: []chatmodel.Part{{Text: "obsolete"}}}
		meta.NativeHistory = &chatmodel.NativeHistorySource{Version: "header:1"}
		snapshot := app.snapshot(meta)
		if snapshot.NativeHistory == nil || snapshot.NativeHistory.Version != history.Version || snapshot.History != nil || len(snapshot.Turns) != 2 || len(snapshot.Transcript.Parts) != 3 || snapshot.Transcript.Parts[0].Text != "revised history" || snapshot.Transcript.Parts[2].Text != "short" {
			t.Fatalf("live projection did not replace its historical baseline: %+v", snapshot)
		}
		live := snapshot.Turns[1]
		if live.NativeTurnID != "dsh:turn/one" || live.Status != chatmodel.StatusRunning || live.PartStart != 1 || live.InputEnd != 2 || live.PartEnd != 3 || live.ID == "dsh:turn/one" {
			t.Fatalf("local running identity or ranges changed: %+v", live)
		}
		replacements++
		return nil
	})
	if err != nil || replacements != 2 {
		t.Fatalf("replacement execution: %d %v", replacements, err)
	}
}

func TestDSHHistoryRevisionRetiresCompletedOverlay(t *testing.T) {
	t.Parallel()
	live := chatmodel.Turn{ID: "local", Status: chatmodel.StatusCompleted, PartStart: 0, InputEnd: 1, PartEnd: 2,
		Prompt: "prompt", Reply: "long previous reply", Parts: []chatmodel.Part{{Role: "user", Kind: "text", Text: "prompt"}, {Role: "assistant", Kind: "text", Text: "long previous reply"}}}
	origin := &chatmodel.NativeHistorySource{SourceID: "stable", Version: "header:1", Status: "available"}
	native := chatmodel.Session{Backend: chatmodel.BackendDSH, NativeHistory: &chatmodel.NativeHistorySource{SourceID: "stable", Version: "header:2", Status: "available"},
		Turns:      []chatmodel.Turn{{ID: "local", Status: chatmodel.StatusCompleted, PartStart: 0, InputEnd: 1, PartEnd: 2, Prompt: "prompt", Reply: "short"}},
		Transcript: chatmodel.Transcript{Parts: []chatmodel.Part{{Role: "user", Kind: "text", Text: "prompt"}, {Role: "assistant", Kind: "text", Text: "short"}}}}
	got, used := mergeCompletedTurn(native, completedTurn{turn: live, spans: 1, nativeHistory: origin})
	if used || !reflect.DeepEqual(got, native) {
		t.Fatal("completed overlay restored the retired native version")
	}
	native.NativeHistory = origin
	if got, used := mergeCompletedTurn(native, completedTurn{turn: live, spans: 1, nativeHistory: origin}); !used || got.Transcript.Parts[1].Text != live.Reply {
		t.Fatal("same revision lost the bridge to its final native write")
	}
}
