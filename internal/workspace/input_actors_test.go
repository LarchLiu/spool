package workspace

import (
	"reflect"
	"slices"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestInputActorsMatchConsumedOrderAndStayInTheirSession(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	alice, bob, carol := testUser(t, store, "alice"), testUser(t, store, "bob"), testUser(t, store, "carol")
	project := testProject(t, store, alice)
	chat, err := store.CreateChat(alice.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := store.BeginTurn(chat.ID, "same message")
	if err != nil {
		t.Fatal(err)
	}
	nativeSession := chatmodel.NewID()
	if err := store.setTurnNativeSession(chat.ID, turn.ID, nativeSession, ""); err != nil {
		t.Fatal(err)
	}
	turn.NativeTurnID = "native-parent"
	if err := store.SaveRunningTurn(chat.ID, turn); err != nil {
		t.Fatal(err)
	}
	app := &App{store: store, steering: map[string]*turnSteering{chat.ID: {turn: turn.ID}}}
	register := func(id string, user User) *steeringMessage {
		t.Helper()
		input := messageInput{Message: "same message", userID: user.ID}
		parts := steeringParts(input, nil, turn.StartedAt+1)
		parts[0].InputID = id
		if err := store.recordInputActor(chat.ID, turn.ID, id, user.ID, parts); err != nil {
			t.Fatal(err)
		}
		steer := &steeringMessage{id: id, parts: parts, entry: &queuedMessage{input: input}}
		app.steering[chat.ID].pending = append(app.steering[chat.ID].pending, steer)
		return steer
	}
	settle := func(id, native string, taken bool) {
		t.Helper()
		if _, err := app.settleSteeringLocked(chat.ID, &turn, id, native, taken); err != nil {
			t.Fatal(err)
		}
	}
	// Registration order and consumed order differ, and the first pending
	// copy is rejected. Neither may shift the identities of equal messages.
	register("rejected", alice)
	register("carol-input", carol)
	register("bob-input", bob)
	settle("rejected", "", false)
	settle("bob-input", "provider-bob", true)
	settle("carol-input", "provider-carol", true)
	queued := app.queuedMessages(chat.ID)
	if len(queued) != 1 || queued[0].UserID != alice.ID {
		t.Fatalf("rejected steer lost its sender in the queue: %+v", queued)
	}
	var rejected int
	if err := store.db.QueryRow(`SELECT count(*) FROM turn_input_actors WHERE input_id='rejected'`).Scan(&rejected); err != nil || rejected != 0 {
		t.Fatalf("unseen steer retained identity metadata: %d, %v", rejected, err)
	}
	// A late HTTP failure cannot erase an input the provider already consumed.
	app.discardSteeringActor(chat.ID, "bob-input")
	if err := store.SaveRunningTurn(chat.ID, turn); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishTurn(chat.ID, turn.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	history := func(native string, ids bool) chatmodel.Session {
		value := chatmodel.Session{ID: chat.ID, UserID: alice.ID, NativeSessionID: native}
		for i, id := range []string{"initial", "provider-bob", "provider-carol"} {
			part := chatmodel.Part{Role: "user", Kind: "text", Text: "same message"}
			if ids {
				part.InputID = id
			}
			value.Transcript.Parts = append(value.Transcript.Parts, part, chatmodel.Part{Role: "assistant", Kind: "text", Text: "reply"})
			if i == 2 {
				value.Turns = []chatmodel.Turn{{ID: "history-turn", NativeTurnID: "native-parent", Parts: slices.Clone(value.Transcript.Parts), PartEnd: 6}}
			}
		}
		return value
	}
	for _, ids := range []bool{false, true} {
		value := history(nativeSession, ids)
		shared := value.Turns[0].Parts
		if err := store.attributeTurns(&value); err != nil {
			t.Fatal(err)
		}
		got := []string{value.Transcript.Parts[0].UserID, value.Transcript.Parts[2].UserID, value.Transcript.Parts[4].UserID}
		if !reflect.DeepEqual(got, []string{"", bob.ID, carol.ID}) || value.Turns[0].UserID != alice.ID {
			t.Fatalf("IDs=%v: duplicate messages changed senders: %+v", ids, value)
		}
		if shared[2].UserID != "" || value.Turns[0].Parts[2].UserID != bob.ID {
			t.Fatal("attribution must update response parts without mutating shared parts")
		}
		// Native IDs and text alike must remain scoped to this chat/session.
		for _, other := range []chatmodel.Session{history("another-native-session", ids), history(nativeSession, ids)} {
			if other.NativeSessionID == nativeSession {
				other.ID = "another-chat"
			}
			if err := store.attributeTurns(&other); err != nil {
				t.Fatal(err)
			}
			if other.Transcript.Parts[2].UserID != "" || other.Transcript.Parts[4].UserID != "" {
				t.Fatal("input actors leaked across chat or provider-session boundaries")
			}
		}
	}
	// A historical combined item may have been saved as an alias for both
	// inputs. It must not override either sender's scoped consumed order.
	if _, err := store.db.Exec(`UPDATE turn_input_actors SET native_input_id='shared-native' WHERE session_id=?`, chat.ID); err != nil {
		t.Fatal(err)
	}
	value := history(nativeSession, true)
	value.Transcript.Parts[2].InputID, value.Transcript.Parts[4].InputID = "shared-native", "shared-native"
	value.Turns[0].Parts = slices.Clone(value.Transcript.Parts)
	if err := store.attributeTurns(&value); err != nil {
		t.Fatal(err)
	}
	if value.Transcript.Parts[2].UserID != bob.ID || value.Transcript.Parts[4].UserID != carol.ID {
		t.Fatalf("ambiguous native alias changed input senders: %+v", value.Transcript.Parts)
	}
	loaded, ok := store.Get(chat.ID)
	if !ok || !slices.Contains(participantIDs(loaded), bob.ID) || !slices.Contains(participantIDs(loaded), carol.ID) {
		t.Fatalf("steer senders missing from participants: %+v", loaded.Participants)
	}
	profiles, err := store.userProfiles(alice.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range []User{bob, carol} {
		if !slices.ContainsFunc(profiles.People, func(profile UserProfile) bool { return profile.ID == user.ID }) {
			t.Fatalf("steer sender missing from authorized profiles: %+v", profiles.People)
		}
	}
}

func TestCodexHistoryAttributesGroupedSteeringInputs(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, itemID, otherText  string
		child, mixed, alias      bool
		single, unrelated, whole bool
		otherOccurrence          int
		want                     bool
	}{
		{name: "shared native input", itemID: "grouped-item", want: true},
		{name: "shared old alias", itemID: "grouped-item", alias: true, want: true},
		{name: "ID-less child", child: true, want: true},
		{name: "single ID-less steer in child", child: true, single: true, want: true},
		{name: "ID-less steer outside actor's grouped response", child: true, single: true, unrelated: true},
		{name: "identical text counts opener in another native turn", child: true, otherText: "repeat", otherOccurrence: 3, want: true},
		{name: "duplicate digest and occurrence are ambiguous", child: true, otherText: "repeat", otherOccurrence: 2},
		{name: "whole and split both match", itemID: "grouped-item", whole: true},
		{name: "mixed content remains grouped", itemID: "grouped-item", mixed: true, alias: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := testStore(t)
			alice, bob, carol := testUser(t, store, "alice"), testUser(t, store, "bob"), testUser(t, store, "carol")
			project := testProject(t, store, alice)
			chat, err := store.CreateChat(alice.ID, project.ID, chatmodel.BackendCodex)
			if err != nil {
				t.Fatal(err)
			}
			part := func(text, id string) chatmodel.Part {
				return chatmodel.Part{Role: "user", Kind: "text", Text: text, InputID: id, Timestamp: 12}
			}
			turn, err := store.BeginTurn(chat.ID, "repeat")
			if err != nil {
				t.Fatal(err)
			}
			turn.NativeTurnID = "root"
			chat.NativeSessionID = "native-session"
			if err := store.setTurnNativeSession(chat.ID, turn.ID, chat.NativeSessionID, ""); err != nil {
				t.Fatal(err)
			}
			if err := store.SaveRunningTurn(chat.ID, turn); err != nil {
				t.Fatal(err)
			}
			otherText, otherOccurrence := test.otherText, test.otherOccurrence
			if otherText == "" {
				otherText, otherOccurrence = "Carol's steer", 1
			}
			if test.whole {
				whole := []chatmodel.Part{part("repeat\n"+otherText, "whole")}
				if err := store.recordInputActor(chat.ID, turn.ID, "whole", alice.ID, whole); err != nil {
					t.Fatal(err)
				}
				if err := store.settleInputActor(chat.ID, "whole", "", true, 1); err != nil {
					t.Fatal(err)
				}
			}
			for _, actor := range []struct {
				id, user, text string
				occurrence     int
			}{
				{"bob-input", bob.ID, "repeat", 2},
				{"carol-input", carol.ID, otherText, otherOccurrence},
			} {
				if err := store.recordInputActor(chat.ID, turn.ID, actor.id, actor.user, []chatmodel.Part{part(actor.text, actor.id)}); err != nil {
					t.Fatal(err)
				}
				alias := ""
				if test.alias && (actor.id == "bob-input" || !test.mixed) {
					alias = test.itemID
				}
				if err := store.settleInputActor(chat.ID, actor.id, alias, true, actor.occurrence); err != nil {
					t.Fatal(err)
				}
			}
			reply := chatmodel.Part{Role: "assistant", Kind: "text", Text: "native reply"}
			root := agent.CodexHistoryTurn{ID: "root", Parts: []chatmodel.Part{part("repeat", ""), reply}}
			steers := []chatmodel.Part{part("repeat", test.itemID), part(otherText, test.itemID)}
			if test.single {
				steers = steers[:1]
			}
			if test.unrelated {
				root.ID = "unrelated-root"
			}
			if test.mixed {
				steers = append(steers, chatmodel.Part{Role: "user", Kind: "image", Text: "[image]", InputID: test.itemID, Timestamp: 12})
			}
			var native []agent.CodexHistoryTurn
			steerStart := 2
			if test.child {
				steerStart = 1 // Native history groups the root and child's opening inputs before the reply.
				native = []agent.CodexHistoryTurn{{ID: "child", RootID: root.ID, Parts: steers}, root}
			} else {
				root.Parts = append(root.Parts, steers...)
				native = []agent.CodexHistoryTurn{root}
			}
			loaded := store.codexHistorySession(chat, native, "", false)
			if err := store.attributeTurns(&loaded); err != nil {
				t.Fatal(err)
			}
			if loaded.Transcript.Source != "codex-native" || len(loaded.Turns) != 1 || loaded.Turns[0].UserID != alice.ID || loaded.Transcript.Parts[0].UserID != "" {
				t.Fatalf("unexpected native history: %+v", loaded)
			}
			if test.child && test.want && loaded.Transcript.Parts[0].InputID == "" {
				t.Fatal("adjacent ID-less opener would merge into the first attributed steer")
			}
			actors := []struct{ user, id string }{{bob.ID, "bob-input"}, {carol.ID, "carol-input"}}
			for i, actor := range actors[:min(len(steers), len(actors))] {
				want := steers[i]
				want.NativeTurnID = "root"
				if test.child {
					want.NativeTurnID = "child"
				}
				if test.want {
					want.UserID, want.InputID = actor.user, actor.id
				}
				if got := loaded.Transcript.Parts[steerStart+i]; !reflect.DeepEqual(got, want) || !reflect.DeepEqual(got, loaded.Turns[0].Parts[steerStart+i]) {
					t.Fatalf("steer %d = %+v, want %+v", i, got, want)
				}
				if steers[i].UserID != "" || steers[i].InputID != test.itemID {
					t.Fatalf("provider cache was mutated: %+v", steers)
				}
			}
		})
	}
}

func TestRecoveryDropsOnlyUnconsumedInputActors(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	alice, bob, carol := testUser(t, store, "alice"), testUser(t, store, "bob"), testUser(t, store, "carol")
	project := testProject(t, store, alice, bob, carol)
	chats := make(map[string]chatmodel.Session)
	for _, terminal := range []bool{false, true} {
		chat, err := store.CreateChat(alice.ID, project.ID, chatmodel.BackendCodex)
		if err != nil {
			t.Fatal(err)
		}
		turn, err := store.BeginTurn(chat.ID, "initial")
		if err != nil {
			t.Fatal(err)
		}
		for _, input := range []struct{ id, user string }{{"consumed", bob.ID}, {"awaiting-ack", carol.ID}} {
			parts := []chatmodel.Part{{Role: "user", Kind: "text", Text: input.id}}
			if err := store.recordInputActor(chat.ID, turn.ID, input.id, input.user, parts); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.settleInputActor(chat.ID, "consumed", "native-input", true, 1); err != nil {
			t.Fatal(err)
		}
		if terminal {
			if err := store.FinishTurn(chat.ID, turn.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
				t.Fatal(err)
			}
		}
		before, _ := store.getSession(chat.ID)
		if !slices.Contains(participantIDs(before), carol.ID) || !slices.Contains(participantIDs(before), bob.ID) {
			t.Fatalf("pending and consumed steer senders must be visible before recovery: %+v", before.Participants)
		}
		chats[chat.ID] = before
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	// Service startup recovers the database after taking the runtime lease.
	service, err := OpenAdministration(root)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	for id, before := range chats {
		after, _ := service.Store.getSession(id)
		wantStatus := before.Status
		if wantStatus == chatmodel.StatusRunning {
			wantStatus = chatmodel.StatusInterrupted
		}
		if after.Status != wantStatus || after.UpdatedAt <= before.UpdatedAt || slices.Contains(participantIDs(after), carol.ID) || !slices.Contains(participantIDs(after), bob.ID) {
			t.Fatalf("recovered status=%s participants=%+v revision=%d, previous revision=%d", after.Status, after.Participants, after.UpdatedAt, before.UpdatedAt)
		}
	}
	profiles, err := service.Store.userProfiles(alice.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(profiles.People, func(p UserProfile) bool { return p.ID == carol.ID }) || !slices.ContainsFunc(profiles.People, func(p UserProfile) bool { return p.ID == bob.ID }) {
		t.Fatalf("recovered profiles: %+v", profiles.People)
	}
}

func TestInputActorChangesPublishParticipantsAtANewRevision(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	alice, bob := testUser(t, store, "alice"), testUser(t, store, "bob")
	project := testProject(t, store, alice, bob)
	chat, err := store.CreateChat(alice.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := store.BeginTurn(chat.ID, "initial")
	if err != nil {
		t.Fatal(err)
	}
	before, _ := store.getSession(chat.ID)
	sub := store.changes.subscribe()
	defer sub.close()
	check := func(changed, participant bool) {
		t.Helper()
		after, ok := store.getSession(chat.ID)
		if !ok || slices.Contains(participantIDs(after), bob.ID) != participant {
			t.Fatalf("unexpected participants: %+v", after.Participants)
		}
		if changed && after.UpdatedAt <= before.UpdatedAt || !changed && after.UpdatedAt != before.UpdatedAt {
			t.Fatalf("participant revision: before=%d after=%d changed=%v", before.UpdatedAt, after.UpdatedAt, changed)
		}
		if got := sub.take(); changed && got != changeNavigation || !changed && got != 0 {
			t.Fatalf("participant notification: got=%v changed=%v", got, changed)
		}
		before = after
	}
	parts := []chatmodel.Part{{Role: "user", Kind: "text", Text: "Bob steers"}}
	if err := store.recordInputActor(chat.ID, "missing-turn", "invalid", bob.ID, parts); err == nil {
		t.Fatal("input without a parent turn was accepted")
	}
	check(false, false)
	if err := store.recordInputActor(chat.ID, turn.ID, "rejected", bob.ID, parts); err != nil {
		t.Fatal(err)
	}
	check(true, true)
	if err := store.settleInputActor(chat.ID, "rejected", "", false, 0); err != nil {
		t.Fatal(err)
	}
	check(true, false)
	if err := store.settleInputActor(chat.ID, "rejected", "", false, 0); err != nil {
		t.Fatal(err)
	}
	check(false, false)
	if err := store.recordInputActor(chat.ID, turn.ID, "consumed", bob.ID, parts); err != nil {
		t.Fatal(err)
	}
	check(true, true)
	if err := store.settleInputActor(chat.ID, "consumed", "native-input", true, 1); err != nil {
		t.Fatal(err)
	}
	check(false, true)
	if err := store.settleInputActor(chat.ID, "consumed", "", false, 0); err != nil {
		t.Fatal(err)
	}
	check(false, true)
}
