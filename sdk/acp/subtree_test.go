package acp

import (
	"reflect"
	"testing"
)

func TestSessionRegistrySubtree(t *testing.T) {
	r := NewSessionRegistry(RegistryLimits{})
	if err := r.RegisterRoot("root", "/root", nil); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterRoot("other", "/other", nil); err != nil {
		t.Fatal(err)
	}
	mustApply(t, r, registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":"z","title":"Worker","state":{"state":"idle"}}`))
	mustApply(t, r, registryUpdate(t, "root", `{"sessionUpdate":"subagent_update","sessionId":"a"}`))
	mustApply(t, r, registryUpdate(t, "a", `{"sessionUpdate":"subagent_update","sessionId":"grand"}`))
	mustApply(t, r, registryUpdate(t, "z", `{"sessionUpdate":"session_message","messageId":"m","content":[{"type":"text","text":"body"}]}`))
	states, err := r.Subtree("root")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range states {
		ids = append(ids, s.SessionID)
	}
	if !reflect.DeepEqual(ids, []string{"root", "a", "grand", "z"}) {
		t.Fatal(ids)
	}
	*states[3].Title = "changed"
	(*states[3].Messages[0].Content)[0].Text = "changed"
	again, err := r.Subtree("root")
	if err != nil || *again[3].Title != "Worker" || (*again[3].Messages[0].Content)[0].Text != "body" {
		t.Fatal(again, err)
	}
	for _, id := range []string{"missing", "a"} {
		if _, err = r.Subtree(id); err == nil {
			t.Fatal("non-root accepted", id)
		}
	}
	if err = r.CheckMutation("z", "session/prompt"); err == nil {
		t.Fatal("enumeration changed control")
	}
	r.Disconnect()
	states, err = r.Subtree("root")
	if err != nil || states[3].Connected {
		t.Fatal(states, err)
	}
}
