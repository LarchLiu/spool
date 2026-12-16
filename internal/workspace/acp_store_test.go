package workspace

import (
	"errors"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

func acpStoreChat(t *testing.T, s *Store) chatmodel.Session {
	t.Helper()
	t.Setenv("GEMINI_HOME", t.TempDir())
	return acpMetadataChat(t, s)
}

// 仅构造私有 Store 的元信息，不修改进程环境。只读测试使用 TestMain 隔离的空 provider home；
// 需要可变原生历史的测试仍使用 acpStoreChat 或自己的私有 native helper。
func acpMetadataChat(t *testing.T, s *Store) chatmodel.Session {
	t.Helper()
	u := testUser(t, s, "acp-owner")
	p := testProject(t, s, u)
	if err := s.saveAgent(AgentInfo{Backend: chatmodel.BackendAntigravity, Enabled: true, Installed: true}); err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateChat(u.ID, p.ID, chatmodel.BackendAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	return chat
}
func TestACPHistoryPersistsOpaqueSessionAndLateEntities(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	chat := acpStoreChat(t, s)
	turn, err := s.BeginTurn(chat.ID, "exact user input")
	if err != nil {
		t.Fatal(err)
	}
	root := "session:/opaque-root"
	event := agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: root, SessionID: root, Generation: "generation-one", TurnID: turn.ID, EntityID: "message-one", Event: agent.AgentEvent{Type: "delta", Part: &chatmodel.Part{ID: "canonical-message", Role: "assistant", Kind: "text", Text: "first "}}}
	if err = s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{SessionID: root}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	next, err := s.BeginTurn(chat.ID, "next input")
	if err != nil {
		t.Fatal(err)
	}
	event.TurnID = ""
	event.Event.Part.Text = "late"
	if err = s.saveACPEvent(event); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishTurn(chat.ID, next.ID, agent.AgentResult{SessionID: root}, errors.New("stopped"), chatmodel.StatusFailed); err != nil {
		t.Fatal(err)
	}
	live, liveOK := s.Get(chat.ID)
	if !liveOK || len(live.Turns) != 2 || live.Turns[0].Prompt != "exact user input" || live.Turns[0].Reply != "first late" || live.Turns[1].Reply != "" {
		t.Fatal("transient ownership lost", live)
	}
	assertNoStoredHistoryBodyTables(t, s)
	path := s.root
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	got, ok := s.Get(chat.ID)
	if !ok {
		t.Fatal("history unavailable")
	}
	if got.NativeSessionID != root || len(got.Turns) != 0 || len(got.Transcript.Parts) != 0 || got.History == nil || got.History.Error == "" {
		t.Fatal("restarted store restored a body or hid missing native history", got)
	}
	assertNoStoredHistoryBodyTables(t, s)
}
func TestACPConfigSnapshotSynchronizesLegacyChoices(t *testing.T) {
	s := testStore(t)
	chat := acpStoreChat(t, s)
	state := &chatmodel.AgentState{ConfigOptions: []chatmodel.AgentConfigOption{
		{ID: "actual-model-id", Type: "select", Category: "model", CurrentValue: "model-one"},
		{ID: "actual-thought-id", Type: "select", Category: "thought_level", CurrentValue: "high"},
	}}
	if err := s.setACPState(chat.ID, "root", state); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(chat.ID)
	if got.Model != "model-one" || got.ReasoningEffort != "high" {
		t.Fatal("prepared choices did not reach compatibility state", got.Model, got.ReasoningEffort)
	}
	turn, err := s.BeginTurn(chat.ID, "input")
	if err != nil {
		t.Fatal(err)
	}
	e := agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: "root", SessionID: "root", Generation: "generation", State: &agent.ACPStateSnapshot{Connected: true, ConfigOptions: []acp.ConfigOption{{ID: "new-model-id", Type: "select", Category: "model", CurrentValue: acp.SelectValue("model-two")}}}}
	if err := s.saveACPEvent(e); err != nil {
		t.Fatal(err)
	}
	e.SessionID = "child"
	e.State.ConfigOptions[0].CurrentValue = acp.SelectValue("child-model")
	if err := s.saveACPEvent(e); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(chat.ID)
	if got.Model != "model-two" || got.ReasoningEffort != "" {
		t.Fatal("root snapshot retained stale thought level or adopted child model", got.Model, got.ReasoningEffort)
	}
	if err := s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{Model: "model-two"}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(chat.ID)
	if got.ReasoningEffort != "" || got.Turns[0].ReasoningEffort != "" {
		t.Fatal("finish resurrected obsolete thought level", got.ReasoningEffort, got.Turns[0].ReasoningEffort)
	}
}

func TestACPHistoryReplayClearAndObsoleteGeneration(t *testing.T) {
	s := testStore(t)
	chat := acpStoreChat(t, s)
	turn, err := s.BeginTurn(chat.ID, "prompt")
	if err != nil {
		t.Fatal(err)
	}
	e := agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: "root", SessionID: "root", Generation: "old", TurnID: turn.ID, EntityID: "message", Event: agent.AgentEvent{Part: &chatmodel.Part{ID: "part", Role: "assistant", Kind: "text", Text: "body"}}}
	if err = s.saveACPEvent(e); err != nil {
		t.Fatal(err)
	}
	e.Replay = true
	e.Generation = "new"
	e.Event.Part.ID = "new-part"
	if err = s.saveACPEvent(e); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(chat.ID)
	if got.Turns[0].Reply != "body" {
		t.Fatal("replay duplicated body")
	}
	e.Replay = false
	e.Event.Part.Replace = true
	e.Event.Part.Text = ""
	if err = s.saveACPEvent(e); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(chat.ID)
	if got.Turns[0].Reply != "" || got.Transcript.Parts[1].ID != "part" {
		t.Fatal("clear or canonical identity lost")
	}
	e.Generation = "old"
	e.Event.Part.Text = "obsolete"
	if err = s.saveACPEvent(e); !errors.Is(err, errACPGeneration) {
		t.Fatalf("old generation accepted: %v", err)
	}
	if err = s.SetInterrupted(); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(chat.ID)
	if got.Turns[0].Status != chatmodel.StatusInterrupted || got.AgentState.Connected {
		t.Fatal("restart invented completed or connected state")
	}
}
