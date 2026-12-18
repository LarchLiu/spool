package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type dshReviewRunner struct {
	*workspaceDSHSteerer
	run func(context.Context, agent.AgentRequest, func(agent.AgentEvent) error) (agent.AgentResult, error)
}

func (r *dshReviewRunner) Run(ctx context.Context, q agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	return r.run(ctx, q, emit)
}

func dshReviewApp(t *testing.T) (*Store, chatmodel.Session, *App, *workspaceDSHSteerer, chatmodel.Turn) {
	t.Helper()
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	r := &workspaceDSHSteerer{workspaceDSHRunner: &workspaceDSHRunner{}}
	a := NewApp(s, r, "", "")
	t.Cleanup(func() { a.Close() })
	turn, err := s.BeginTurn(chat.ID, "root")
	if err != nil {
		t.Fatal(err)
	}
	a.live[chat.ID] = turn
	return s, chat, a, r, turn
}
func dshReviewSubmit(t *testing.T, a *App, r *workspaceDSHSteerer, chat chatmodel.Session, client string) string {
	t.Helper()
	if err := a.steerTurn(t.Context(), chat, &queuedMessage{id: chatmodel.NewID(), input: messageInput{Message: "same", userID: chat.UserID, ClientMessageID: client}}, nil); err != nil {
		t.Fatal(err)
	}
	return r.requests[len(r.requests)-1].ID
}

func TestDSHSteerReviewF2ClientCorrelationFinalAndReload(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "completed", true: "cancelled-final-settlement"}[cancelled], func(t *testing.T) { testDSHReviewClientCorrelation(t, cancelled) })
	}
}

func testDSHReviewClientCorrelation(t *testing.T, cancelled bool) {
	s, chat, a, steerer, turn := dshReviewApp(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var ids []string
	r := &dshReviewRunner{workspaceDSHSteerer: steerer}
	r.run = func(ctx context.Context, q agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
		result := agent.AgentResult{SessionID: "native-session", TurnID: "native-root", NativeTurnIDs: []string{"native-root"}, PartsFinal: true}
		for _, client := range []string{"client-A", "client-B"} {
			id := dshReviewSubmit(t, a, steerer, chat, client)
			ids = append(ids, id)
			for _, kind := range []string{"text", "context"} {
				result.Parts = append(result.Parts, chatmodel.Part{Role: "user", Kind: kind, Text: "same", InputID: id, ClientMessageID: "spool-steer-" + id, NativeInputID: "native-" + id, NativeTurnID: "native-root"})
			}
			result.SteeringEvents = append(result.SteeringEvents, agent.AgentEvent{Type: "steered", SteerID: id, Part: &chatmodel.Part{InputID: "native-" + id, NativeTurnID: "native-root"}})
		}
		if cancelled {
			cancel()
			if err := emit(result.SteeringEvents[0]); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled callback accepted settlement: %v", err)
			}
		}
		return result, ctx.Err()
	}
	a.runner = r
	result, err := a.executeTurn(ctx, chat.ID, "root", turn, func(agent.AgentEvent) error { return nil }, nil, nil)
	if err != nil && !(cancelled && errors.Is(err, context.Canceled)) || cancelled && err == nil {
		t.Fatal(err)
	}
	for i, part := range result.Parts {
		if want := []string{"client-A", "client-B"}[i/2]; part.ClientMessageID != want {
			t.Errorf("F2 final correlation[%d]=%q want %q", i, part.ClientMessageID, want)
		}
	}
	// Rebuild solely from native parts and durable metadata; no live steering state.
	chat, _ = s.Get(chat.ID)
	native := agent.DSHHistory{SessionID: "native-session", WorkingDirectory: "", Version: "v", Status: "available", Parts: []chatmodel.Part{}}
	native.WorkingDirectory, err = s.sessionDirectory(chat)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		native.Parts = append(native.Parts, chatmodel.Part{Role: "user", Kind: "text", Text: "same", InputID: id, ClientMessageID: "spool-steer-" + id, NativeInputID: "native-" + id, NativeTurnID: "native-root"})
	}
	native.Turns = []chatmodel.Turn{{ID: "native-root", PartStart: 0, InputEnd: 2, PartEnd: 2, Status: chatmodel.StatusCompleted}}
	projected, err := s.projectDSHHistory(chat, native)
	if err != nil {
		t.Fatal(err)
	}
	for i, part := range projected.Transcript.Parts {
		if want := []string{"client-A", "client-B"}[i]; part.ClientMessageID != want {
			t.Errorf("F2 reload correlation[%d]=%q want %q", i, part.ClientMessageID, want)
		}
	}
}

func TestDSHSteerReviewF2ReceiptRequiresExactEvidence(t *testing.T) {
	s, chat, a, r, turn := dshReviewApp(t)
	id := dshReviewSubmit(t, a, r, chat, "client")
	raw := "spool-steer-" + id
	part := chatmodel.Part{Role: "user", Kind: "text", Text: "same", InputID: id, NativeInputID: "native", ClientMessageID: raw}
	check := func(chatID, session, native, want string) {
		t.Helper()
		parts := []chatmodel.Part{part}
		parts[0].NativeInputID = native
		if err := s.hydrateDSHSteeringReceipts(chatID, session, parts); err != nil {
			t.Fatal(err)
		}
		if parts[0].ClientMessageID != want {
			t.Fatalf("receipt escaped evidence/chat/session boundary: got %q want %q", parts[0].ClientMessageID, want)
		}
	}
	check(chat.ID, "", "native", raw) // accepted is not consumed
	if err := s.settleInputActor(chat.ID, id, "native", true, 0); err != nil {
		t.Fatal(err)
	}
	check(chat.ID, "", "different-native", raw)
	other, err := s.CreateChat(chat.UserID, chat.ProjectID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}
	check(other.ID, "", "native", raw)
	if _, err := s.db.Exec("UPDATE turn_actors SET native_session_id=? WHERE session_id=? AND turn_id=?", "session-A", chat.ID, turn.ID); err != nil {
		t.Fatal(err)
	}
	check(chat.ID, "session-B", "native", raw)
	check(chat.ID, "session-A", "native", "client")
}

func TestDSHSteerReviewF2RecordingReceiptAndRemovedRetry(t *testing.T) {
	s, chat, a, r, turn := dshReviewApp(t)
	voiceID := saveVoiceFixture(t, s, chat.ID, chat.UserID, storedVoiceRecord{}, nil)
	entry := &queuedMessage{id: chatmodel.NewID(), input: messageInput{Message: "same", userID: chat.UserID, ClientMessageID: "voice-client", voice: &uploadedVoice{Saved: &chatmodel.VoiceMessage{ID: voiceID}}, voiceReceipt: &voiceSubmissionKey{chat: chat.ID, user: chat.UserID, clientID: "voice-client"}}}
	if err := a.steerTurn(t.Context(), chat, entry, nil); err != nil {
		t.Fatal(err)
	}
	id := r.requests[0].ID
	a.liveMu.Lock()
	_, err := a.settleSteeringLocked(chat.ID, &turn, id, "", false)
	a.liveMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.steerTurn(t.Context(), chat, entry, nil); err != nil {
		t.Fatal("confirmed removal prevented retry:", err)
	}
	id = r.requests[1].ID
	a.liveMu.Lock()
	_, err = a.settleSteeringLocked(chat.ID, &turn, id, "native-recording", true)
	a.liveMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	parts := []chatmodel.Part{{Role: "user", InputID: id, NativeInputID: "native-recording", ClientMessageID: "spool-steer-" + id}}
	if err := s.hydrateDSHSteeringReceipts(chat.ID, "", parts); err != nil || parts[0].ClientMessageID != "voice-client" {
		t.Fatalf("recording correlation lost: %+v %v", parts, err)
	}
	var bound string
	if err := s.db.QueryRow("SELECT native_input_id FROM voice_messages WHERE id=?", voiceID).Scan(&bound); err != nil || bound != "native-recording" {
		t.Fatalf("recording binding lost: %q %v", bound, err)
	}
}

func TestDSHSteerReviewF4UnknownWithoutVisibleRoot(t *testing.T) {
	for _, unrelated := range []bool{false, true} {
		t.Run(map[bool]string{false: "unavailable", true: "hidden-root"}[unrelated], func(t *testing.T) {
			_, chat, a, r, turn := dshReviewApp(t)
			id := dshReviewSubmit(t, a, r, chat, "client-unknown")
			a.liveMu.Lock()
			defer a.liveMu.Unlock()
			a.endSteeringLocked(chat.ID, turn.ID, true)
			chat.Status = chatmodel.StatusStopped
			chat.Turns = nil
			chat.Transcript.Parts = nil
			if unrelated {
				p := []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "unrelated"}}
				chat.Turns = []chatmodel.Turn{{ID: "other", NativeTurnID: "other", Parts: p, PartEnd: 1}}
				chat.Transcript.Parts = p
			}
			got := a.withDSHPendingSteeringLocked(chat)
			found := 0
			for _, part := range got.Transcript.Parts {
				if part.InputID == id && part.Pending && part.ClientMessageID == "client-unknown" && part.UserID == chat.UserID {
					found++
				}
			}
			if found != 1 || len(a.queuedMessages(chat.ID)) != 0 {
				t.Fatalf("F4: unknown vanished/replayed: parts=%+v", got.Transcript.Parts)
			}
			for _, turn := range got.Turns {
				if turn.PartStart < 0 || turn.InputEnd < turn.PartStart || turn.PartEnd > len(got.Transcript.Parts) || turn.PartEnd-turn.PartStart != len(turn.Parts) {
					t.Fatal("invalid pending bounds")
				}
			}
		})
	}
}

func TestDSHSteerReviewF5LeadingSteerIsNotRootPrefix(t *testing.T) {
	_, chat, a, _, live := dshReviewApp(t)
	root := chatmodel.Part{Role: "user", Kind: "text", Text: "same", InputID: "root"}
	steer := chatmodel.Part{Role: "user", Kind: "text", Text: "same", InputID: "steer", ClientMessageID: "spool-steer-steer"}
	live.Parts = []chatmodel.Part{root}
	live.PartStart = 0
	live.InputEnd = 1
	live.NativeTurnID = "native-root"
	live.NativeTurnIDs = []string{"native-root"}
	chat.Transcript.Parts = []chatmodel.Part{root, steer}
	chat.Turns = []chatmodel.Turn{{ID: "native-root", NativeTurnID: "native-root", Parts: chat.Transcript.Parts, InputEnd: 2, PartEnd: 2}}
	a.seedLiveTurn(chat, live)
	a.liveMu.Lock()
	defer a.liveMu.Unlock()
	got, err := a.replaceDSHHistoryLocked(chat, live, "native-root")
	if err != nil {
		t.Fatal(err)
	}
	suffix := []chatmodel.Part{steer, {Role: "assistant", Kind: "text", Text: "answer"}}
	final := append(append([]chatmodel.Part{}, got.Parts[:got.InputEnd-got.PartStart]...), suffix...)
	if len(final) != 3 || final[0].InputID != "root" || final[1].InputID != "steer" {
		t.Fatalf("F5: duplicated final user prefix: %+v", final)
	}
	// Compaction can hide the entire root while preserving the steer. The
	// retained root prefix must then be empty, regardless of equal text.
	chat.Transcript.Parts = []chatmodel.Part{steer}
	chat.Turns[0].Parts, chat.Turns[0].InputEnd, chat.Turns[0].PartEnd = chat.Transcript.Parts, 1, 1
	got, err = a.replaceDSHHistoryLocked(chat, live, "native-root")
	if err != nil || got.InputEnd != got.PartStart {
		t.Fatalf("hidden root adopted steer prefix: %+v %v", got, err)
	}
}

func TestDSHSteerReviewF6RemovedSubmissionOrder(t *testing.T) {
	for _, mode := range []string{"final-batch", "live-reverse", "live-forward"} {
		t.Run(mode, func(t *testing.T) {
			_, chat, a, r, turn := dshReviewApp(t)
			ids := []string{dshReviewSubmit(t, a, r, chat, "A"), dshReviewSubmit(t, a, r, chat, "B")}
			dshReviewSubmit(t, a, r, chat, "unknown")
			a.restoreQueued(chat.ID, &queuedMessage{id: "Q", input: messageInput{Message: "queue", ClientMessageID: "Q"}})
			a.liveMu.Lock()
			defer a.liveMu.Unlock()
			if mode != "final-batch" {
				order := ids
				if mode == "live-reverse" {
					order = []string{ids[1], ids[0]}
				}
				for _, id := range order {
					if _, err := a.settleSteeringLocked(chat.ID, &turn, id, "", false); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				result := agent.AgentResult{SteeringEvents: []agent.AgentEvent{{Type: "unsteered", SteerID: ids[0]}, {Type: "unsteered", SteerID: ids[1]}}}
				for range 2 {
					if _, err := a.settleDSHRunSteeringLocked(chat.ID, turn, result); err != nil {
						t.Fatal(err)
					}
				}
			}
			queue := a.queuedMessages(chat.ID)
			if len(queue) != 3 {
				t.Fatalf("unknown replay/duplicate: %+v", queue)
			}
			for i, want := range []string{"A", "B", "Q"} {
				if queue[i].ClientMessageID != want {
					t.Errorf("F6 queue[%d]=%q want %q", i, queue[i].ClientMessageID, want)
				}
			}
		})
	}
}

func TestDSHSteerReviewF7InterruptedSnapshotKeepsBridge(t *testing.T) {
	version := &chatmodel.NativeHistorySource{SourceID: "source", Version: "V", Status: "available"}
	partial := []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "partial"}}
	final := []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "partial finished"}}
	chat := chatmodel.Session{NativeHistory: version, Turns: []chatmodel.Turn{{ID: "history", NativeTurnID: "root", Status: chatmodel.StatusInterrupted, Parts: partial, PartEnd: 1, Reply: "partial"}}, Transcript: chatmodel.Transcript{Parts: partial}}
	finished := completedTurn{nativeHistory: version, turn: chatmodel.Turn{ID: "app", NativeTurnID: "root", NativeTurnIDs: []string{"root"}, Status: chatmodel.StatusCompleted, Parts: final, PartEnd: 1, Reply: "partial finished", FinishedAt: 10}}
	got, used := mergeDSHCompletedTurns(chat, finished)
	if !used || got.Transcript.Parts[0].Text != "partial finished" {
		t.Errorf("F7 stale normalized interrupted retired completion: used=%v parts=%+v", used, got.Transcript.Parts)
	}
	chat.Turns[0].Status = chatmodel.StatusCompleted
	chat.Turns[0].FinishedAt = 10
	if _, used := mergeDSHCompletedTurns(chat, finished); !used {
		t.Error("F7 terminal without output coverage retired completion")
	}
	chat.Turns[0].Parts = final
	chat.Turns[0].Reply = "partial finished"
	chat.Transcript.Parts = final
	if _, used := mergeDSHCompletedTurns(chat, finished); used {
		t.Error("covered native terminal did not retire bridge")
	}
}

func TestDSHSteerReviewF7CursorAdvanceKeepsBridge(t *testing.T) {
	before := &chatmodel.NativeHistorySource{SourceID: "source", Version: "4:100:projection:4", Status: "available"}
	after := &chatmodel.NativeHistorySource{SourceID: "source", Version: "4:101:projection:4", Status: "available"}
	partial := []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "partial"}}
	final := []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "partial finished"}}
	chat := chatmodel.Session{Backend: chatmodel.BackendDSH, NativeHistory: after, Turns: []chatmodel.Turn{{ID: "history", NativeTurnID: "root", Status: chatmodel.StatusInterrupted, Parts: partial, PartEnd: 1, Reply: "partial"}}, Transcript: chatmodel.Transcript{Parts: partial}}
	finished := completedTurn{nativeHistory: before, turn: chatmodel.Turn{ID: "app", NativeTurnID: "root", NativeTurnIDs: []string{"root"}, Status: chatmodel.StatusCompleted, Parts: final, PartEnd: 1, Reply: "partial finished", FinishedAt: 10}}
	got, used := mergeDSHCompletedTurns(chat, finished)
	if !used || len(got.Transcript.Parts) != 1 || got.Transcript.Parts[0].Text != "partial finished" {
		t.Fatalf("cursor-only advancement retired final bridge: used=%v parts=%+v", used, got.Transcript.Parts)
	}
	chat.Turns[0].Status, chat.Turns[0].FinishedAt = chatmodel.StatusCompleted, 10
	chat.Turns[0].Parts, chat.Turns[0].Reply, chat.Transcript.Parts = final, "partial finished", final
	if _, used := mergeDSHCompletedTurns(chat, finished); used {
		t.Fatal("covered terminal after cursor advancement retained bridge")
	}
}

func TestDSHSteerReviewF7SourceAndSurfaceEvidence(t *testing.T) {
	for _, test := range []struct {
		name, source, session, owner string
		cursor, replaced             int64
		missing, keep                bool
	}{
		{name: "ordinary-cursor", source: "source", session: "session", cursor: 101, keep: true},
		{name: "source-change", source: "other-source", session: "session", cursor: 101},
		{name: "session-change", source: "source", session: "other-session", cursor: 101},
		{name: "owned-surface-invalidated", source: "source", session: "session", cursor: 103, owner: "root", replaced: 102},
		{name: "unrelated-surface", source: "source", session: "session", cursor: 103, owner: "other", replaced: 102, keep: true},
		{name: "replacement-already-in-final", source: "source", session: "session", cursor: 103, owner: "root", replaced: 99, keep: true},
		{name: "older-snapshot", source: "source", session: "session", cursor: 99, owner: "root", replaced: 98, keep: true},
		{name: "missing-owner-no-proof", source: "source", session: "session", cursor: 103, missing: true, keep: true},
		{name: "missing-owner-invalidated", source: "source", session: "session", cursor: 103, owner: "root", replaced: 102, missing: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := &chatmodel.NativeHistorySource{SourceID: "source", Status: "available", Version: "4:100:projection:4", DSHState: &chatmodel.DSHHistoryState{SessionID: "session", Cursor: 100}}
			after := &chatmodel.NativeHistorySource{SourceID: test.source, Status: "available", Version: "4:" + strconv.FormatInt(test.cursor, 10) + ":projection:4", DSHState: &chatmodel.DSHHistoryState{SessionID: test.session, Cursor: test.cursor, ReplacedTurns: map[string]int64{test.owner: test.replaced}}}
			partial := []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "partial"}}
			chat := chatmodel.Session{Backend: chatmodel.BackendDSH, NativeSessionID: test.session, NativeHistory: after, Transcript: chatmodel.Transcript{Parts: partial}, Turns: []chatmodel.Turn{{NativeTurnID: "root", Parts: partial, PartEnd: 1, Reply: "partial", Status: chatmodel.StatusInterrupted}}}
			finished := completedTurn{nativeHistory: before, turn: chatmodel.Turn{ID: "app", NativeTurnIDs: []string{"root"}, Reply: "partial finished", Parts: []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "partial finished"}}, PartEnd: 1, Status: chatmodel.StatusCompleted, FinishedAt: 10}}
			if test.missing {
				chat.Turns = nil
				chat.Transcript.Parts = nil
			}
			got, used := mergeDSHCompletedTurns(chat, finished)
			if used != test.keep {
				t.Fatalf("bridge used=%v want %v", used, test.keep)
			}
			if !used {
				for _, part := range got.Transcript.Parts {
					if part.Text == "partial finished" {
						t.Fatal("invalidated/source-switched body resurrected")
					}
				}
			}
			if used && !test.missing && got.Transcript.Parts[0].Text != "partial finished" {
				t.Fatal("uninvalidated final bridge lost")
			}
		})
	}
}

func TestDSHSteerReviewF7FinalEvidenceSurvivesCancelledCallback(t *testing.T) {
	s, chat, a, steerer, turn := dshReviewApp(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	final := &chatmodel.DSHHistoryState{SessionID: "native-session", Cursor: 100, ReplacedTurns: map[string]int64{"root": 95}}
	r := &dshReviewRunner{workspaceDSHSteerer: steerer}
	r.run = func(ctx context.Context, q agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
		cancel()
		if err := emit(agent.AgentEvent{Type: "delta", Text: "late"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("callback not rejected: %v", err)
		}
		return agent.AgentResult{SessionID: "native-session", TurnID: "root", NativeTurnIDs: []string{"root"}, Text: "full", PartsFinal: true, Parts: []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "full"}}, DSHHistoryState: final}, ctx.Err()
	}
	a.runner = r
	a.liveNativeHistory = map[string]*chatmodel.NativeHistorySource{chat.ID: {SourceID: s.dshHistorySourceID(chat.ID, "native-session"), Version: "4:90:projection:4", Status: "available", DSHState: &chatmodel.DSHHistoryState{SessionID: "native-session", Cursor: 90}}}
	if _, err := a.executeTurn(ctx, chat.ID, "root", turn, func(agent.AgentEvent) error { return nil }, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	a.liveMu.Lock()
	finished := a.completed[chat.ID]
	a.liveMu.Unlock()
	if finished.nativeHistory.DSHState.Cursor != 100 {
		t.Fatal("completion used pre-cancel live history cursor")
	}
	after := chatmodel.Session{NativeSessionID: "native-session", NativeHistory: &chatmodel.NativeHistorySource{SourceID: finished.nativeHistory.SourceID, Status: "available", DSHState: &chatmodel.DSHHistoryState{SessionID: "native-session", Cursor: 101, ReplacedTurns: map[string]int64{"root": 95}}}}
	if dshCompletionInvalidated(after, finished) {
		t.Fatal("replacement already folded into final result invalidated its bridge")
	}
	// Normal history hydration retains this internal proof without changing the
	// public NativeHistorySource JSON contract.
	chat, _ = s.Get(chat.ID)
	directory, err := s.sessionDirectory(chat)
	if err != nil {
		t.Fatal(err)
	}
	native := agent.DSHHistory{SessionID: "native-session", WorkingDirectory: directory, Version: "4:101:projection:4", Status: "available", State: after.NativeHistory.DSHState, Parts: []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "partial"}}, Turns: []chatmodel.Turn{{ID: "root", NativeTurnID: "root", Status: chatmodel.StatusRunning, PartEnd: 1}}}
	projected, err := s.projectDSHHistory(chat, native)
	if err != nil {
		t.Fatal(err)
	}
	if projected.NativeHistory.DSHState == nil || projected.NativeHistory.DSHState.Cursor != 101 {
		t.Fatal("history hydration lost internal journal evidence")
	}
	got, used := mergeDSHCompletedTurns(projected, finished)
	if !used || got.Transcript.Parts[len(got.Transcript.Parts)-1].Text != "full" {
		t.Fatal("stale hydrated history lost final bridge")
	}
	encoded, err := json.Marshal(projected.NativeHistory)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &wire); err != nil || len(wire) != 3 || wire["source_id"] == nil || wire["version"] == nil || wire["status"] == nil {
		t.Fatalf("internal evidence expanded public API: %s %v", encoded, err)
	}
}
