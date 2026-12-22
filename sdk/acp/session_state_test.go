package acp

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func registryUpdate(t *testing.T, outer, update string) SessionUpdate {
	t.Helper()
	return SessionUpdate{SessionID: outer, Update: json.RawMessage(update)}
}

func mustApply(t *testing.T, registry *SessionRegistry, update SessionUpdate) SessionSnapshot {
	t.Helper()
	snapshot, err := registry.Apply(update)
	if err != nil {
		t.Fatalf("Apply(%s): %v", string(update.Update), err)
	}
	return snapshot
}

func mustSnapshot(t *testing.T, registry *SessionRegistry, id string) SessionSnapshot {
	t.Helper()
	snapshot, err := registry.Snapshot(id)
	if err != nil {
		t.Fatalf("Snapshot(%q): %v", id, err)
	}
	return snapshot
}

func TestSessionRegistryPartialAndTree(t *testing.T) {
	registry := NewSessionRegistry(RegistryLimits{MaxDepth: 3})
	if err := registry.RegisterRoot("root", "/workspace", nil); err != nil {
		t.Fatal(err)
	}
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","title":"worker","description":"first","cwd":"/child","additionalDirectories":["/tmp/a"],"capabilities":{"cancel":{}},"state":{"state":"working"},"_meta":{"source":"test"}}`))
	child := mustSnapshot(t, registry, "child")
	if child.ParentID != "root" || child.CWD != "/child" || child.Title == nil || *child.Title != "worker" || child.State == nil || child.State.State != "working" {
		t.Fatalf("unexpected child snapshot: %#v", child)
	}
	if child.Capabilities == nil || child.Capabilities.Cancel == nil || len(child.AdditionalDirectories) != 1 {
		t.Fatalf("child capabilities/directories were not retained: %#v", child)
	}

	beforeRevision := child.Revision
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","cwd":null,"additionalDirectories":null,"capabilities":null}`))
	child = mustSnapshot(t, registry, "child")
	if child.Revision != beforeRevision+1 || child.Title == nil || *child.Title != "worker" || child.CWD != "" || child.Capabilities != nil || child.State == nil {
		t.Fatalf("omitted/null partial semantics failed: %#v", child)
	}

	mustApply(t, registry, registryUpdate(t, "child", `{"sessionUpdate":"subagent_update","sessionId":"grandchild","cwd":"/grand"}`))
	grandchild := mustSnapshot(t, registry, "grandchild")
	if grandchild.ParentID != "child" || grandchild.CWD != "/grand" {
		t.Fatalf("unexpected grandchild: %#v", grandchild)
	}
	for _, update := range []SessionUpdate{
		registryUpdate(t, "unknown", `{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"text","text":"x"}}`),
		registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":"root"}`),
		registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":"grandchild"}`),
	} {
		if _, err := registry.Apply(update); err == nil {
			t.Fatalf("expected topology rejection for %s", update.SessionID)
		}
	}
	if err := registry.RegisterRoot("another", "/another", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Apply(registryUpdate(t, "another", `{"sessionUpdate":"subagent_update","sessionId":"child"}`)); err == nil {
		t.Fatal("expected reparent rejection")
	}
	if _, err := registry.Apply(registryUpdate(t, "grandchild", `{"sessionUpdate":"subagent_update","sessionId":"deep"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Apply(registryUpdate(t, "deep", `{"sessionUpdate":"subagent_update","sessionId":"too-deep"}`)); err == nil {
		t.Fatal("expected depth rejection")
	}
}

func TestSessionRegistryClosedRootStillAcceptsTitleMetadata(t *testing.T) {
	r := NewSessionRegistry(RegistryLimits{})
	if err := r.RegisterRoot("root", "/fixture", nil); err != nil {
		t.Fatal(err)
	}
	if err := r.MarkClosed("root"); err != nil {
		t.Fatal(err)
	}
	if err := r.CheckMutation("root", "session/set_title"); err != nil {
		t.Fatal(err)
	}
	s := mustApply(t, r, registryUpdate(t, "root", `{"sessionUpdate":"session_info_update","title":"stored"}`))
	if s.Title == nil || *s.Title != "stored" {
		t.Fatal(s)
	}
	if r.CheckMutation("root", "session/prompt") == nil {
		t.Fatal("closed root allowed prompt")
	}
}

func TestSessionRegistrySnapshotPreservesFlatSelectOptions(t *testing.T) {
	r := NewSessionRegistry(RegistryLimits{})
	option := ConfigOption{ID: "speed", Name: "Speed", Type: "select", CurrentValue: SelectValue("slow"), Options: &SelectOptions{Values: []SelectOption{{Value: "slow", Name: "Slow"}, {Value: "fast", Name: "Fast"}}}}
	if err := r.RegisterRoot("root", "/fixture", []ConfigOption{option}); err != nil {
		t.Fatal(err)
	}
	s := mustSnapshot(t, r, "root")
	b, err := json.Marshal(s.ConfigOptions)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []ConfigOption
	if err = json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded) != 1 || !decoded[0].Accepts(SelectValue("fast")) {
		t.Fatal("snapshot lost flat select options", string(b))
	}
}

func TestSessionRegistryReplayNewNestedChildDoesNotGrant(t *testing.T) {
	r := NewSessionRegistry(RegistryLimits{})
	if err := r.RegisterRoot("root", "/fixture", nil); err != nil {
		t.Fatal(err)
	}
	if err := r.BeginReplay("root"); err != nil {
		t.Fatal(err)
	}
	mustApply(t, r, registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":"new-child","capabilities":{"cancel":{}},"state":{"state":"running"}}`))
	mustApply(t, r, registryUpdate(t, "new-child", `{"sessionUpdate":"subagent_update","sessionId":"new-grandchild","capabilities":{"cancel":{}},"state":{"state":"running"}}`))
	for _, id := range []string{"new-child", "new-grandchild"} {
		s := mustSnapshot(t, r, id)
		if s.Capabilities != nil || s.State != nil || r.CheckMutation(id, "session/cancel") == nil {
			t.Fatal("historical child restored control", id, s)
		}
	}
	if err := r.EndReplay("root"); err != nil {
		t.Fatal(err)
	}
	mustApply(t, r, registryUpdate(t, "new-child", `{"sessionUpdate":"subagent_update","sessionId":"new-grandchild","capabilities":{"cancel":{}}}`))
	if err := r.CheckMutation("new-grandchild", "session/cancel"); err != nil {
		t.Fatal(err)
	}
}

func TestSessionRegistryMessagesAndMetadata(t *testing.T) {
	registry := NewSessionRegistry(RegistryLimits{})
	if err := registry.RegisterRoot("root", "/", nil); err != nil {
		t.Fatal(err)
	}
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"session_message","messageId":"m","senderSessionId":"peer","content":[{"type":"text","text":"hello"}],"_meta":{"a":1}}`))
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"session_message","messageId":"m","recipientSessionId":null,"_meta":{"b":2}}`))
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"text","text":"ignored"}}`))
	messageSnapshot := mustSnapshot(t, registry, "root")
	if len(messageSnapshot.Messages) != 1 || messageSnapshot.Messages[0].Content == nil || len(*messageSnapshot.Messages[0].Content) != 1 || (*messageSnapshot.Messages[0].Content)[0].Text != "hello" || string(messageSnapshot.Messages[0].Meta) != `{"b":2}` {
		t.Fatalf("ordinary message chunk should not enter history: %#v", messageSnapshot.Messages)
	}
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"session_message_chunk","messageId":"m","content":{"type":"text","text":" world"},"_meta":{"late":true}}`))
	messageSnapshot = mustSnapshot(t, registry, "root")
	if messageSnapshot.Messages[0].Content == nil || len(*messageSnapshot.Messages[0].Content) != 2 || (*messageSnapshot.Messages[0].Content)[1].Text != " world" || string(messageSnapshot.Messages[0].Meta) != `{"late":true}` {
		t.Fatalf("session message chunk append failed: %#v", messageSnapshot.Messages)
	}
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"session_message","messageId":"m","content":null}`))
	messageSnapshot = mustSnapshot(t, registry, "root")
	if messageSnapshot.Messages[0].Content != nil {
		t.Fatalf("session message null should clear content: %#v", messageSnapshot.Messages)
	}
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"session_message_chunk","messageId":"m2","content":{"type":"text","text":"new"}}`))
	messageSnapshot = mustSnapshot(t, registry, "root")
	if len(messageSnapshot.Messages) != 2 || messageSnapshot.Messages[1].Content == nil || len(*messageSnapshot.Messages[1].Content) != 1 {
		t.Fatalf("session message chunk should create message: %#v", messageSnapshot.Messages)
	}
}

func TestSessionRegistryPlansUsageAndConfig(t *testing.T) {
	registry := NewSessionRegistry(RegistryLimits{MaxPlans: 2})
	if err := registry.RegisterRoot("root", "/", nil); err != nil {
		t.Fatal(err)
	}
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"plan_update","plan":{"type":"markdown","planId":"z","content":"later"}}`))
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"plan_update","plan":{"type":"items","planId":"a","entries":[]}}`))
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"plan_update","plan":{"type":"markdown","planId":"z","content":"replaced"}}`))
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"plan_removed","planId":"missing"}`))
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"plan","entries":[{"content":"legacy","priority":"high","status":"pending"}]}`))
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"usage_update","used":4,"size":9,"cost":{"amount": "1.5","currency":"USD"}}`))
	snapshot := mustSnapshot(t, registry, "root")
	if len(snapshot.Plans) != 2 || snapshot.Plans[0].PlanID != "a" || snapshot.Plans[1].PlanID != "z" || snapshot.Plans[1].Content != "replaced" {
		t.Fatalf("plans were not replaced/sorted: %#v", snapshot.Plans)
	}
	if len(snapshot.LegacyPlan) != 1 || snapshot.Plans[0].PlanID == "" || snapshot.Usage == nil || snapshot.Usage.Used != 4 {
		t.Fatalf("legacy/usage projection failed: %#v", snapshot)
	}
	options := []ConfigOption{{ID: "mode", Name: "Mode", Type: "select", CurrentValue: SelectValue("fast"), Options: &SelectOptions{Values: []SelectOption{{Value: "fast", Name: "Fast"}}}}}
	if err := registry.SetConfig("root", options); err != nil {
		t.Fatal(err)
	}
	snapshot = mustSnapshot(t, registry, "root")
	if len(snapshot.ConfigOptions) != 1 || snapshot.ConfigOptions[0].ID != "mode" || snapshot.ConfigOptions[0].CurrentValue.String != "fast" || snapshot.ConfigOptions[0].Options == nil || len(snapshot.ConfigOptions[0].Options.Values) != 1 || snapshot.ConfigOptions[0].Options.Values[0].Value != "fast" {
		t.Fatalf("config options mismatch: %#v", snapshot.ConfigOptions)
	}
}

func TestSessionRegistryLimitsAreAtomic(t *testing.T) {
	registry := NewSessionRegistry(RegistryLimits{MaxSessions: 2, MaxMessages: 1, MaxBytes: 2048})
	if err := registry.RegisterRoot("root", "/", nil); err != nil {
		t.Fatal(err)
	}
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"session_message","messageId":"one","content":[]}`))
	before := mustSnapshot(t, registry, "root")
	if _, err := registry.Apply(registryUpdate(t, "root", `{"sessionUpdate":"session_message","messageId":"two","content":[]}`)); err == nil {
		t.Fatal("expected message limit rejection")
	}
	after := mustSnapshot(t, registry, "root")
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("failed update partially committed: before=%#v after=%#v", before, after)
	}
	if _, err := registry.Apply(registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","title":"too much"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Apply(registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":"third"}`)); err == nil {
		t.Fatal("expected session limit rejection")
	}
}

func TestSessionRegistrySnapshotCloneAndReset(t *testing.T) {
	registry := NewSessionRegistry(RegistryLimits{})
	if err := registry.RegisterRoot("root", "/", nil); err != nil {
		t.Fatal(err)
	}
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","capabilities":{"cancel":{}},"state":{"state":"working"},"additionalDirectories":["/a"],"_meta":{"x":[1]}}`))
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"session_message","messageId":"m","content":[{"type":"text","text":"x","raw":{"nested":true}}],"_meta":{"x":[1]}}`))
	snapshot := mustSnapshot(t, registry, "child")
	snapshot.AdditionalDirectories[0] = "/mutated"
	snapshot.Capabilities.Cancel.Meta = json.RawMessage(`{"mutated":true}`)
	snapshot.Meta[0] = 'z'
	rootSnapshot := mustSnapshot(t, registry, "root")
	rootSnapshot.Messages[0].Content = nil
	rootSnapshot.Messages[0].Meta[0] = 'z'
	child := mustSnapshot(t, registry, "child")
	if child.AdditionalDirectories[0] != "/a" || string(child.Meta) != `{"x":[1]}` {
		t.Fatal("child snapshot was not deeply cloned")
	}
	if child.Capabilities == nil || string(child.Capabilities.Cancel.Meta) == `{"mutated":true}` {
		t.Fatal("capability snapshot was not deeply cloned")
	}
	rootSnapshot = mustSnapshot(t, registry, "root")
	if rootSnapshot.Messages[0].Content == nil || string(rootSnapshot.Messages[0].Meta) != `{"x":[1]}` {
		t.Fatal("message snapshot was not deeply cloned")
	}
	if err := registry.ResetSession("root"); err != nil {
		t.Fatal(err)
	}
	child = mustSnapshot(t, registry, "child")
	if child.Capabilities != nil || child.State != nil || len(child.Messages) != 0 {
		t.Fatalf("reset changed the wrong fields: %#v", child)
	}
	if err := registry.ResetSession("missing"); err == nil {
		t.Fatal("expected missing reset rejection")
	}
}

func TestSessionRegistryMutationsReplayAndDisconnect(t *testing.T) {
	registry := NewSessionRegistry(RegistryLimits{})
	if err := registry.RegisterRoot("root", "/", nil); err != nil {
		t.Fatal(err)
	}
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":"child"}`))
	if err := registry.CheckMutation("root", "session/prompt"); err != nil {
		t.Fatal(err)
	}
	if err := registry.CheckMutation("child", "session/prompt"); err == nil {
		t.Fatal("expected child prompt mutation rejection")
	}
	if err := registry.CheckMutation("child", "session/cancel"); err == nil {
		t.Fatal("expected cancel rejection without capability")
	}
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","capabilities":{"cancel":{}}}`))
	if err := registry.CheckMutation("child", "session/cancel"); err != nil {
		t.Fatal(err)
	}
	if err := registry.MarkClosed("root"); err != nil {
		t.Fatal(err)
	}
	if err := registry.CheckMutation("root", "session/prompt"); err == nil {
		t.Fatal("expected inactive root prompt rejection")
	}
	if err := registry.CheckMutation("root", "session/resume"); err != nil {
		t.Fatal(err)
	}
	if err := registry.EndReplay("root"); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Apply(registryUpdate(t, "child", `{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"text","text":"history"}}`)); err != nil {
		t.Fatal(err)
	}
	if err := registry.ResetSession("root"); err != nil {
		t.Fatal(err)
	}
	if err := registry.CheckMutation("child", "session/cancel"); err == nil {
		t.Fatal("reset must remove child control capability")
	}
	if err := registry.CheckMutation("missing", "session/cancel"); err == nil {
		t.Fatal("expected unknown mutation rejection")
	}
	registry.Disconnect()
	if err := registry.CheckMutation("root", "session/prompt"); err == nil {
		t.Fatal("expected disconnected mutation rejection")
	}
	if _, err := registry.Apply(registryUpdate(t, "root", `{"sessionUpdate":"agent_message_chunk","messageId":"later","content":{"type":"text","text":"x"}}`)); err == nil {
		t.Fatal("expected disconnected update rejection")
	}
	root := mustSnapshot(t, registry, "root")
	if root.Connected || root.State != nil {
		t.Fatalf("disconnect inferred state: %#v", root)
	}
}

func TestSessionRegistryReplayAndRemoveMessages(t *testing.T) {
	registry := NewSessionRegistry(RegistryLimits{})
	if err := registry.RegisterRoot("root", "/", nil); err != nil {
		t.Fatal(err)
	}
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","capabilities":{"cancel":{}},"state":{"state":"working"}}`))
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"session_message","messageId":"keep","content":[]}`))
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"session_message","messageId":"remove","content":[]}`))
	if err := registry.ResetSession("root"); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Apply(registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","capabilities":{"cancel":{}},"state":{"state":"working"}}`)); err != nil {
		t.Fatal(err)
	}
	child := mustSnapshot(t, registry, "child")
	if child.Capabilities != nil || child.State != nil {
		t.Fatal("replay update restored child authority")
	}
	if err := registry.EndReplay("root"); err != nil {
		t.Fatal(err)
	}
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","capabilities":{"cancel":{}}}`))
	child = mustSnapshot(t, registry, "child")
	if child.Capabilities == nil || child.Capabilities.Cancel == nil {
		t.Fatal("live update did not restore child capability after replay")
	}
	if err := registry.RemoveMessages("child", []string{"keep"}); err != nil {
		t.Fatal(err)
	}
	root := mustSnapshot(t, registry, "root")
	if len(root.Messages) != 2 {
		t.Fatal("RemoveMessages removed messages from the wrong session")
	}
	if err := registry.RemoveMessages("root", []string{"remove"}); err != nil {
		t.Fatal(err)
	}
	root = mustSnapshot(t, registry, "root")
	if len(root.Messages) != 1 || root.Messages[0].MessageID != "keep" {
		t.Fatalf("RemoveMessages did not delete requested message: %#v", root.Messages)
	}
	if err := registry.RemoveMessages("missing", []string{"x"}); err == nil {
		t.Fatal("expected RemoveMessages unknown session rejection")
	}
}

func TestSessionRegistryToolReferencesAndUnknownUpdates(t *testing.T) {
	registry := NewSessionRegistry(RegistryLimits{})
	if err := registry.RegisterRoot("root", "/", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Apply(registryUpdate(t, "root", `{"sessionUpdate":"tool_call","toolCallId":"call","content":[{"type":"session","sessionId":"missing"}]}`)); err == nil {
		t.Fatal("expected unknown session tool reference rejection")
	}
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":"child"}`))
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"tool_call","toolCallId":"call","content":[{"type":"session","sessionId":"child"}]}`))
	mustApply(t, registry, registryUpdate(t, "root", `{"sessionUpdate":"future_update","value":"bounded"}`))
	if _, err := registry.Apply(registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":""}`)); err == nil {
		t.Fatal("expected invalid session id rejection")
	}
	if !errors.Is(nil, nil) {
		t.Fatal("stdlib errors import sanity")
	}
}

func TestSessionRegistryAvailableCommandsUpdate(t *testing.T) {
	r := NewSessionRegistry(RegistryLimits{})
	if err := r.RegisterRoot("root", "/fixture", nil); err != nil {
		t.Fatal(err)
	}
	initial := mustSnapshot(t, r, "root")
	if initial.AvailableCommandsKnown || len(initial.AvailableCommands) != 0 {
		t.Fatalf("expected unknown empty commands initially, got %#v", initial)
	}

	s := mustApply(t, r, registryUpdate(t, "root", `{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"usage","description":"Show usage"},{"name":"plan","description":"Plan work","input":{"hint":"task to plan","_meta":{"kind":"text"}},"_meta":{"source":"builtin"}}]}`))
	if !s.AvailableCommandsKnown || len(s.AvailableCommands) != 2 {
		t.Fatalf("unexpected commands snapshot: %#v", s)
	}
	if s.AvailableCommands[0].Name != "usage" || s.AvailableCommands[0].Input != nil {
		t.Fatalf("unexpected first command: %#v", s.AvailableCommands[0])
	}
	if s.AvailableCommands[1].Name != "plan" || s.AvailableCommands[1].Input == nil || s.AvailableCommands[1].Input.Hint != "task to plan" {
		t.Fatalf("unexpected second command: %#v", s.AvailableCommands[1])
	}

	// Mutating snapshot must not mutate registry state.
	s.AvailableCommands[1].Input.Hint = "mutated"
	s.AvailableCommands[1].Meta[0] = 'X'
	again := mustSnapshot(t, r, "root")
	if again.AvailableCommands[1].Input.Hint != "task to plan" || string(again.AvailableCommands[1].Meta) != `{"source":"builtin"}` {
		t.Fatalf("snapshot mutation leaked into registry: %#v", again.AvailableCommands[1])
	}

	// Empty array clears commands while keeping AvailableCommandsKnown true.
	cleared := mustApply(t, r, registryUpdate(t, "root", `{"sessionUpdate":"available_commands_update","availableCommands":[]}`))
	if !cleared.AvailableCommandsKnown || cleared.AvailableCommands == nil || len(cleared.AvailableCommands) != 0 {
		t.Fatalf("expected known empty commands after clear, got %#v", cleared)
	}

	// Invalid updates must be rejected without mutating existing state.
	for _, raw := range []string{
		`{"sessionUpdate":"available_commands_update"}`,
		`{"sessionUpdate":"available_commands_update","availableCommands":null}`,
		`{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"","description":"empty"}]}`,
		`{"sessionUpdate":"available_commands_update","availableCommands":[{"description":"missing name"}]}`,
	} {
		if _, err := r.Apply(registryUpdate(t, "root", raw)); err == nil {
			t.Fatalf("expected error for invalid update %s", raw)
		}
	}
}
