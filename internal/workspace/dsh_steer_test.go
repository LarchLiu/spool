package workspace

import (
	"context"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type workspaceDSHSteerer struct {
	*workspaceDSHRunner
	requests []agent.SteerRequest
	during   func()
}

func (r *workspaceDSHSteerer) Steer(_ context.Context, q agent.SteerRequest) error {
	r.requests = append(r.requests, q)
	if r.during != nil {
		r.during()
	}
	return agent.ErrSteerPending
}

func TestDSHSteeringRequiresEvidenceAtTurnEnd(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		t.Run(map[bool]string{false: "completed", true: "stopped"}[stopped], func(t *testing.T) {
			s := testStore(t)
			chat := dshWorkspaceChat(t, s)
			sender := testUser(t, s, "dsh-steerer")
			runner := &workspaceDSHSteerer{workspaceDSHRunner: &workspaceDSHRunner{}}
			a := NewApp(s, runner, "", "")
			t.Cleanup(func() { a.Close() })
			turn, err := s.BeginTurn(chat.ID, "root")
			if err != nil {
				t.Fatal(err)
			}
			a.live[chat.ID] = turn
			entry := &queuedMessage{id: chatmodel.NewID(), input: messageInput{Message: "same", userID: sender.ID, ClientMessageID: "steer-client"}}
			voiceID := saveVoiceFixture(t, s, chat.ID, sender.ID, storedVoiceRecord{}, nil)
			entry.input.voice = &uploadedVoice{Saved: &chatmodel.VoiceMessage{ID: voiceID}, Transcript: "same"}
			entry.input.voiceReceipt = &voiceSubmissionKey{chat: chat.ID, user: sender.ID, clientID: "voice-steer-client"}
			// Native completion wins the race with the steering HTTP acknowledgement.
			runner.during = func() {
				a.liveMu.Lock()
				defer a.liveMu.Unlock()
				if a.endSteeringLocked(chat.ID, turn.ID, stopped) {
					t.Error("unconfirmed input was replayed")
				}
			}
			if err := a.steerTurn(t.Context(), chat, entry, nil); err != nil {
				t.Fatal(err)
			}
			if len(runner.requests) != 1 || len(a.queuedMessages(chat.ID)) != 0 {
				t.Fatal("unknown input was submitted twice or requeued")
			}
			id := runner.requests[0].ID
			var consumed int
			var user string
			if err := s.db.QueryRow("SELECT consumed,user_id FROM turn_input_actors WHERE session_id=? AND input_id=?", chat.ID, id).Scan(&consumed, &user); err != nil || consumed != 0 || user != sender.ID {
				t.Fatalf("actor consumed=%d user=%s err=%v", consumed, user, err)
			}
			var boundInput string
			if err := s.db.QueryRow("SELECT input_id FROM voice_messages WHERE id=?", voiceID).Scan(&boundInput); err != nil || boundInput != id {
				t.Fatalf("unknown input lost voice binding: %q %v", boundInput, err)
			}
			a.liveMu.Lock()
			pending := a.withSteeringLocked(chat.ID, turn)
			a.liveMu.Unlock()
			if len(pending.Parts) == 0 || !pending.Parts[len(pending.Parts)-1].Pending || pending.Parts[len(pending.Parts)-1].ClientMessageID != "steer-client" {
				t.Fatal("unknown native input lost its pending/client identity")
			}
			a.liveMu.Lock()
			requeued, err := a.settleSteeringLocked(chat.ID, &turn, id, "native-input", !stopped)
			a.liveMu.Unlock()
			if err != nil || requeued != stopped {
				t.Fatalf("evidence settlement requeued=%v err=%v", requeued, err)
			}
			if stopped {
				if len(a.queuedMessages(chat.ID)) != 1 || a.queuedMessages(chat.ID)[0].UserID != sender.ID {
					t.Fatal("confirmed removal lost sender/queue entry")
				}
				if err := s.db.QueryRow("SELECT input_id FROM voice_messages WHERE id=?", voiceID).Scan(&boundInput); err != nil || boundInput != "" {
					t.Fatalf("removed input retained voice binding: %q %v", boundInput, err)
				}
			} else {
				if err := s.db.QueryRow("SELECT consumed FROM turn_input_actors WHERE session_id=? AND input_id=?", chat.ID, id).Scan(&consumed); err != nil || consumed != 1 {
					t.Fatalf("confirmed consumption=%d err=%v", consumed, err)
				}
				if err := s.db.QueryRow("SELECT native_input_id FROM voice_messages WHERE id=?", voiceID).Scan(&boundInput); err != nil || boundInput != "native-input" {
					t.Fatalf("consumed input lost native voice alias: %q %v", boundInput, err)
				}
			}
		})
	}
}

func TestDSHSteeringFinalReceiptsAndUnknownSnapshot(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	runner := &workspaceDSHSteerer{workspaceDSHRunner: &workspaceDSHRunner{}}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { a.Close() })
	turn, err := s.BeginTurn(chat.ID, "root")
	if err != nil {
		t.Fatal(err)
	}
	a.live[chat.ID] = turn
	if err := a.steerTurn(t.Context(), chat, &queuedMessage{id: chatmodel.NewID(), input: messageInput{Message: "unknown", userID: chat.UserID}}, nil); err != nil {
		t.Fatal(err)
	}
	id := runner.requests[0].ID
	a.liveMu.Lock()
	defer a.liveMu.Unlock()
	if _, err := a.settleDSHRunSteeringLocked(chat.ID, turn, agent.AgentResult{TurnID: "native-root"}); err != nil {
		t.Fatal(err)
	}
	a.endSteeringLocked(chat.ID, turn.ID, true)
	native := chat
	native.Status = chatmodel.StatusStopped
	native.Turns = []chatmodel.Turn{{ID: "history-root", NativeTurnID: "native-root", Status: chatmodel.StatusStopped, Parts: []chatmodel.Part{{Role: "user", Kind: "text", Text: "root"}}, PartStart: 0, InputEnd: 1, PartEnd: 1}}
	native.Transcript.Parts = native.Turns[0].Parts
	snapshot := a.withDSHPendingSteeringLocked(native)
	if len(snapshot.Transcript.Parts) != 2 || !snapshot.Transcript.Parts[1].Pending || snapshot.Transcript.Parts[1].InputID != id || len(a.queuedMessages(chat.ID)) != 0 {
		t.Fatal("unknown native input vanished or became replayable")
	}
	result := agent.AgentResult{TurnID: "native-root", SteeringEvents: []agent.AgentEvent{{Type: "unsteered", SteerID: id}}}
	for i := 0; i < 2; i++ {
		changed, err := a.settleDSHRunSteeringLocked(chat.ID, turn, result)
		if err != nil || changed != (i == 0) {
			t.Fatalf("final receipt changed=%v err=%v", changed, err)
		}
	}
	if len(a.queuedMessages(chat.ID)) != 1 {
		t.Fatal("final receipt was lost or replayed twice")
	}
}

func TestDSHSteeringHistoryReadRepairsOnlyExactNativeReceipts(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	runner := &workspaceDSHSteerer{workspaceDSHRunner: &workspaceDSHRunner{}}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { a.Close() })
	turn, err := s.BeginTurn(chat.ID, "root")
	if err != nil {
		t.Fatal(err)
	}
	a.live[chat.ID] = turn
	voiceID := saveVoiceFixture(t, s, chat.ID, chat.UserID, storedVoiceRecord{}, nil)
	entry := &queuedMessage{id: chatmodel.NewID(), input: messageInput{Message: "same", userID: chat.UserID, voice: &uploadedVoice{Saved: &chatmodel.VoiceMessage{ID: voiceID}}}}
	if err := a.steerTurn(t.Context(), chat, entry, nil); err != nil {
		t.Fatal(err)
	}
	id := runner.requests[0].ID
	chat.NativeSessionID = "native-session"
	chat.Transcript.Parts = []chatmodel.Part{{Role: "user", Kind: "text", Text: "same", InputID: id, NativeInputID: "native-item", ClientMessageID: "different-request", NativeTurnID: "native-root"}}
	if err := s.reconcileDSHSteeringActors(chat); err != nil {
		t.Fatal(err)
	}
	var consumed int
	if err := s.db.QueryRow("SELECT consumed FROM turn_input_actors WHERE session_id=? AND input_id=?", chat.ID, id).Scan(&consumed); err != nil || consumed != 0 {
		t.Fatal("unrelated same-text receipt was matched")
	}
	chat.Transcript.Parts[0].ClientMessageID = "spool-steer-" + id
	if err := s.reconcileDSHSteeringActors(chat); err != nil {
		t.Fatal(err)
	}
	var native string
	if err := s.db.QueryRow("SELECT consumed,native_input_id FROM turn_input_actors WHERE session_id=? AND input_id=?", chat.ID, id).Scan(&consumed, &native); err != nil || consumed != 1 || native != "native-item" {
		t.Fatalf("exact input repair consumed=%d native=%s err=%v", consumed, native, err)
	}
	if err := s.db.QueryRow("SELECT native_input_id FROM voice_messages WHERE id=?", voiceID).Scan(&native); err != nil || native != "native-item" {
		t.Fatalf("voice repair native=%s err=%v", native, err)
	}
	chat.Status = chatmodel.StatusStopped
	chat.Transcript.Parts[0].ClientMessageID = "voice-client-correlation"
	a.liveMu.Lock()
	a.endSteeringLocked(chat.ID, turn.ID, true)
	a.withDSHPendingSteeringLocked(chat)
	a.liveMu.Unlock()
	if len(a.queuedMessages(chat.ID)) != 0 || a.steering[chat.ID] != nil {
		t.Fatal("confirmed late consumption was replayed or remained duplicated as pending")
	}
}

func TestDSHSteeringCompletedOwnershipPreservesUnrelatedTurns(t *testing.T) {
	parts := []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "old-root"}, {Role: "assistant", Kind: "text", Text: "old-steer"}, {Role: "assistant", Kind: "text", Text: "unrelated"}}
	chat := chatmodel.Session{Backend: chatmodel.BackendDSH, Transcript: chatmodel.Transcript{Parts: parts}}
	for i, id := range []string{"root", "steer", "other"} {
		chat.Turns = append(chat.Turns, chatmodel.Turn{ID: id, NativeTurnID: id, Status: chatmodel.StatusRunning, PartStart: i, InputEnd: i, PartEnd: i + 1, Parts: parts[i : i+1]})
	}
	finished := completedTurn{spans: 99, turn: chatmodel.Turn{ID: "app-root", NativeTurnID: "root", NativeTurnIDs: []string{"root", "steer"}, Parts: []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "owned-final"}}, InputEnd: 0, PartEnd: 1}}
	got, used := mergeDSHCompletedTurns(chat, finished)
	if !used || len(got.Turns) != 2 || got.Turns[1].NativeTurnID != "other" || got.Transcript.Parts[1].Text != "unrelated" {
		t.Fatalf("unowned tail was merged: %+v", got.Turns)
	}
	chat.Turns[0].Status, chat.Turns[1].Status = chatmodel.StatusCompleted, chatmodel.StatusCompleted
	chat.Turns[0].FinishedAt, chat.Turns[1].FinishedAt = 10, 11
	chat.Turns[0].Parts = finished.turn.Parts
	chat.Turns[1].Parts = nil
	if _, used := mergeDSHCompletedTurns(chat, finished); used {
		t.Fatal("closed native owners did not become authoritative")
	}
}

func TestDSHSteeringHistoryReplacementOwnsMultipleNativeTurns(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	a := NewApp(s, &workspaceDSHRunner{}, "", "")
	t.Cleanup(func() { a.Close() })
	parts := []chatmodel.Part{{Role: "user", Kind: "text", Text: "root", ClientMessageID: "spool-app"}, {Role: "assistant", Kind: "text", Text: "first"}, {Role: "user", Kind: "text", Text: "steer"}, {Role: "assistant", Kind: "text", Text: "second"}}
	chat.Transcript.Parts = parts
	chat.Turns = []chatmodel.Turn{{ID: "root", NativeTurnID: "native-root", PartStart: 0, InputEnd: 1, PartEnd: 2, Parts: parts[:2]}, {ID: "steer", NativeTurnID: "native-steer", PartStart: 2, InputEnd: 3, PartEnd: 4, Parts: parts[2:]}}
	live := chatmodel.Turn{ID: "app", NativeTurnID: "native-root", NativeTurnIDs: []string{"native-root", "native-steer"}, InputEnd: 1, Parts: parts[:1]}
	a.seedLiveTurn(chat, live)
	a.liveMu.Lock()
	defer a.liveMu.Unlock()
	got, err := a.replaceDSHHistoryLocked(chat, live, "native-root")
	if err != nil || len(got.Parts) != 4 || got.InputEnd != 1 || len(a.liveTurns[chat.ID]) != 0 {
		t.Fatalf("owned native replacement failed: %+v %v", got, err)
	}
	live.NativeTurnIDs = []string{"native-root"}
	if _, err := a.replaceDSHHistoryLocked(chat, live, "native-root"); err == nil {
		t.Fatal("unowned following turn was adopted")
	}
}

func TestDSHSteeringSameTextAndDuplicateEvidence(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	runner := &workspaceDSHSteerer{workspaceDSHRunner: &workspaceDSHRunner{}}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { a.Close() })
	turn, err := s.BeginTurn(chat.ID, "root")
	if err != nil {
		t.Fatal(err)
	}
	a.live[chat.ID] = turn
	for range 2 {
		if err := a.steerTurn(t.Context(), chat, &queuedMessage{id: chatmodel.NewID(), input: messageInput{Message: "same", userID: chat.UserID}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(runner.requests) != 2 || runner.requests[0].ID == runner.requests[1].ID {
		t.Fatal("same text merged")
	}
	a.liveMu.Lock()
	defer a.liveMu.Unlock()
	for _, q := range runner.requests {
		for range 2 {
			if _, err := a.settleSteeringLocked(chat.ID, &turn, q.ID, "native-"+q.ID, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	if a.steeredLocked(chat.ID, turn.ID) != 2 {
		t.Fatal("duplicate evidence changed consumed count")
	}
}

func TestDSHSteeringAdmissionKeepsWorkflowAndMCPGates(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	a := NewApp(s, &workspaceDSHRunner{}, "", "")
	t.Cleanup(func() { a.Close() })
	if !dshSessionCapabilities().Steering {
		t.Fatal("steering capability absent")
	}
	if err := a.validateDSHInput(chat, messageInput{Message: "plain", Delivery: "steer"}, chatmodel.CodexOptions{}, t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := a.validateDSHInput(chat, messageInput{Message: "plain", Delivery: "steer", MCPServers: []string{"mcp"}}, chatmodel.CodexOptions{}, t.Context()); err == nil {
		t.Fatal("steer opened MCP")
	}
	chat.AutomationChat = true
	if err := a.validateDSHInput(chat, messageInput{Message: "plain", Delivery: "steer"}, chatmodel.CodexOptions{}, t.Context()); err == nil {
		t.Fatal("steer opened an unsupported workflow")
	}
	chat.AutomationChat = false
	runner := a.runner.(*workspaceDSHRunner)
	runner.state = &chatmodel.AgentState{Cleanup: "cleanup_unverified"}
	if err := a.validateDSHInput(chat, messageInput{Message: "plain"}, chatmodel.CodexOptions{}, t.Context()); err == nil {
		t.Fatal("unverified cleanup admitted a new native input")
	}
}
