package workspace

import (
	"context"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func savePromptReceipt(t *testing.T, s *Store, chat chatmodel.Session, turn, input, source, text string) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO turn_native_prompts(session_id,turn_id,input_id,source,digest) VALUES(?,?,?,?,?)`,
		chat.ID, turn, input, source, inputDigest([]chatmodel.Part{{Kind: "text", Text: text}})); err != nil {
		t.Fatal(err)
	}
}

func TestDelegationContinuationCodexHistoryProjectionAndRestart(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	reader := &responseHistory{turns: []agent.CodexHistoryTurn{{ID: "older", RootID: "older", Status: chatmodel.StatusCompleted}}}
	chat, _ := nativeCodexChat(t, s, reader)
	chat, _ = s.getSession(chat.ID)
	turn, err := s.BeginTurn(chat.ID, "original assignment")
	if err != nil {
		t.Fatal(err)
	}
	prompt := "[Spool system continuation input=internal]\nprivate instruction and JSON"
	savePromptReceipt(t, s, chat, turn.ID, "internal", delegationInputSource, prompt)
	reader.turns = append(reader.turns,
		agent.CodexHistoryTurn{ID: "first", RootID: "first", Status: chatmodel.StatusCompleted, Parts: []chatmodel.Part{{Role: "user", Kind: "text", Text: "original assignment"}, {Role: "assistant", Kind: "text", Phase: "final_answer", Text: "waiting"}}},
		agent.CodexHistoryTurn{ID: "last", RootID: "last", Status: chatmodel.StatusCompleted, Parts: []chatmodel.Part{{Role: "user", Kind: "text", Text: prompt}, {Role: "assistant", Kind: "text", Phase: "final_answer", Text: "done"}}})
	check := func(page chatmodel.Session) {
		t.Helper()
		last := page.Turns[len(page.Turns)-1]
		if len(last.Parts) != 2 || last.Parts[0].Role != "system" || last.Parts[0].Kind != "continuation" || last.Prompt != "" {
			t.Fatalf("continuation turn was not projected as system: %+v", last)
		}
		for _, part := range page.Transcript.Parts {
			if strings.Contains(part.Text, "private instruction") {
				t.Fatalf("system continuation prompt leaked: %+v", page.Transcript.Parts)
			}
		}
	}
	page, err := s.codexHistoryPageWithLimit(t.Context(), chat, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	check(page)

	reopened, err := OpenStore(s.root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reopened.codexHistory.close()
	reopened.codexHistory.reader = reader
	snapshot := reopened.codexHistorySession(chat, reader.turns[1:], "1", false)
	snapshot, err = reopened.projectNativePrompts(t.Context(), snapshot)
	if err != nil {
		t.Fatal(err)
	}
	check(snapshot)
}

func TestDelegationContinuationOnlyProjectsVerifiedReceiptOnce(t *testing.T) {
	t.Parallel()
	prompt := "[Spool system continuation input=internal]\nprivate JSON"
	receipt := nativePrompt{turn: "app", input: "internal", source: delegationInputSource, digest: inputDigest([]chatmodel.Part{{Kind: "text", Text: prompt}})}
	for _, tc := range []struct {
		name, text, source string
		wantSystem         bool
	}{
		{"valid receipt", prompt, delegationInputSource, true},
		{"ordinary source", prompt, "", false},
		{"altered body", prompt + " extra", delegationInputSource, false},
		{"missing prefix", "private JSON", delegationInputSource, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := receipt
			p.source = tc.source
			original := []chatmodel.Part{{Role: "user", Kind: "text", Text: tc.text, UserID: "user"}}
			turn := chatmodel.Turn{Parts: original}
			projectContinuationInputs(&turn, []nativePrompt{p}, map[string]bool{})
			if (turn.Parts[0].Role == "system") != tc.wantSystem {
				t.Fatal(turn.Parts)
			}
			if original[0].Role != "user" {
				t.Fatal("mutated native cache")
			}
			if tc.wantSystem && (turn.Parts[0].UserID != "" || strings.Contains(turn.Parts[0].Text, "JSON")) {
				t.Fatal("leaked system data", turn.Parts)
			}
		})
	}

	// 同一条收据跨回合最多匹配一次，防止重放文本被投影为系统续接。
	matched := map[string]bool{}
	first := chatmodel.Turn{Parts: []chatmodel.Part{{Role: "user", Kind: "text", Text: prompt}}}
	second := chatmodel.Turn{Parts: []chatmodel.Part{{Role: "user", Kind: "text", Text: prompt}}}
	projectContinuationInputs(&first, []nativePrompt{receipt}, matched)
	projectContinuationInputs(&second, []nativePrompt{receipt}, matched)
	if first.Parts[0].Role != "system" || second.Parts[0].Role != "user" {
		t.Fatalf("receipt matched more than once: first=%+v second=%+v", first.Parts, second.Parts)
	}
}

func TestDelegationContinuationAntigravityMultiPromptHandoffAndRestart(t *testing.T) {
	s, chat, path := nativeSyncChat(t)
	turn := nativeSyncBegin(t, s, chat, "original")
	for _, e := range []agent.ACPChatEvent{nativeSyncEvent(chat, turn, "step-13", "waiting"), nativeSyncEvent(chat, turn, "step-23", "done")} {
		if err := s.saveACPEvent(e); err != nil {
			t.Fatal(err)
		}
	}
	prompt := "[Spool system continuation input=internal]\nprivate JSON"
	savePromptReceipt(t, s, chat, turn.ID, "internal", delegationInputSource, prompt)
	nativeSyncWrite(t, path, map[int64][]byte{10: nativeAgyStep(19, "original"), 13: append(nativeAgyStep(20, "waiting"), 4<<3, 3), 20: nativeAgyStep(19, prompt), 23: append(nativeAgyStep(20, "done"), 4<<3, 3)})
	if err := s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	check := func(got chatmodel.Session) {
		t.Helper()
		if len(got.Turns) != 2 || got.Turns[1].ID != turn.ID || got.Turns[1].Reply != "waitingdone" || len(got.Turns[1].NativeTurnIDs) != 2 || got.NativeHistory.Status != "complete" {
			t.Fatalf("native handoff split application turn: %+v %+v", got.Turns, got.NativeHistory)
		}
		for _, p := range got.Transcript.Parts {
			if strings.Contains(p.Text, "private JSON") {
				t.Fatal("system body leaked")
			}
		}
		if got.Turns[1].Parts[2].Role != "system" {
			t.Fatal(got.Turns[1].Parts)
		}
	}
	got, _ := s.Get(chat.ID)
	check(got)
	if _, ok := s.runtimeTurn(chat.ID); ok {
		t.Fatal("native multi-prompt did not release runtime")
	}
	reopened, err := OpenStore(s.root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, _ = reopened.Get(chat.ID)
	check(got)
}

func TestDelegationContinuationForkCopiesReceiptsWithoutActorForgery(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := testUser(t, s, "fork-metadata")
	p := testProject(t, s, u)
	source, err := s.CreateChat(u.ID, p.ID, "codex")
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.BeginTurn(source.ID, "original")
	if err != nil {
		t.Fatal(err)
	}
	prompt := "[Spool system continuation input=internal]\nprivate JSON"
	savePromptReceipt(t, s, source, turn.ID, "internal", delegationInputSource, prompt)
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	target := source
	target.ID = chatmodel.NewID()
	target.NativeSessionID = "fork"
	if err = insertSession(tx, target); err != nil {
		t.Fatal(err)
	}
	if err = copyNativePrompts(tx, source.ID, target.ID); err != nil {
		t.Fatal(err)
	}
	records, err := nativePrompts(context.Background(), tx, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].input != "internal" || records[0].source != delegationInputSource {
		t.Fatalf("unexpected copied receipts: %+v", records)
	}
	var actorCount int
	if err = tx.QueryRow(`SELECT COUNT(*) FROM turn_actors WHERE session_id=?`, target.ID).Scan(&actorCount); err != nil {
		t.Fatal(err)
	}
	if actorCount != 0 {
		t.Fatalf("fork forged turn_actors rows: %d", actorCount)
	}
}
