package workspace

import (
	"encoding/json"
	"testing"
)

func TestAgentDelegationDeliveryRequiresFullUnambiguousReceipt(t *testing.T) {
	t.Parallel()
	body := json.RawMessage(`{"task_id":"task","status":"completed","text":"done","updated_at":9007199254740993}`)
	for _, tc := range []struct {
		name, output string
		delivered    bool
	}{
		{"direct", string(body), true},
		{"nested", `{"items":[` + string(body) + `]}`, true},
		{"reordered", `{"text":"done","status":"completed","updated_at":9007199254740993,"task_id":"task"}`, true},
		{"discarded", `null`, false},
		{"partial", `{"task_id":"task","status":"completed"}`, false},
		{"string", `"` + `ignored` + `"`, false},
		{"rounded number", `{"task_id":"task","status":"completed","text":"done","updated_at":9007199254740992}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := agentTaskPeerRef{Server: localAgentServer, TaskID: "task"}
			state := &agentDelegationWait{pending: map[agentTaskPeerRef]agentMCPGrant{ref: {}}}
			d := &agentDelegationDelivery{}
			d.observe(state, remoteAgentOperation{Server: ref.Server, federationAgentPayload: federationAgentPayload{Operation: "task"}}, body)
			d.delivered(json.RawMessage(tc.output))
			if got := len(state.snapshot()) == 0; got != tc.delivered {
				t.Fatalf("delivery=%v, want %v", got, tc.delivered)
			}
		})
	}
	state := &agentDelegationWait{pending: map[agentTaskPeerRef]agentMCPGrant{}}
	d := &agentDelegationDelivery{}
	for _, server := range []string{"local", "peer"} {
		ref := agentTaskPeerRef{Server: server, TaskID: "task"}
		state.pending[ref] = agentMCPGrant{}
		d.observe(state, remoteAgentOperation{Server: server, federationAgentPayload: federationAgentPayload{Operation: "task"}}, body)
	}
	d.delivered(body)
	if len(state.snapshot()) != 2 {
		t.Fatal("ambiguous cross-server receipt was consumed")
	}
}

func TestAgentDelegationDeliveryRetainsEveryObservedReceipt(t *testing.T) {
	t.Parallel()
	first := json.RawMessage(`{"task_id":"task","status":"completed","text":"done","peer_messaging":true}`)
	latest := json.RawMessage(`{"task_id":"task","status":"completed","text":"done"}`)
	for _, output := range []json.RawMessage{first, latest} {
		ref := agentTaskPeerRef{Server: localAgentServer, TaskID: "task"}
		state := &agentDelegationWait{pending: map[agentTaskPeerRef]agentMCPGrant{ref: {}}}
		d := &agentDelegationDelivery{}
		for index, body := range []json.RawMessage{first, latest, latest} {
			operation := []string{"delegate", "task", "task"}[index]
			d.observe(state, remoteAgentOperation{Server: ref.Server, federationAgentPayload: federationAgentPayload{Operation: operation}}, body)
		}
		d.delivered(output)
		if len(state.snapshot()) != 0 {
			t.Fatalf("observed receipt was not delivered: %s", output)
		}
	}

	// 较早回执也必须保留跨服务器歧义，不能由后一次读取消除。
	state := &agentDelegationWait{pending: map[agentTaskPeerRef]agentMCPGrant{}}
	d := &agentDelegationDelivery{}
	for _, server := range []string{localAgentServer, "peer"} {
		ref := agentTaskPeerRef{Server: server, TaskID: "task"}
		state.pending[ref] = agentMCPGrant{}
		d.observe(state, remoteAgentOperation{Server: server, federationAgentPayload: federationAgentPayload{Operation: "delegate"}}, first)
	}
	d.observe(state, remoteAgentOperation{Server: localAgentServer, federationAgentPayload: federationAgentPayload{Operation: "task"}}, latest)
	d.delivered(first)
	if len(state.snapshot()) != 2 {
		t.Fatal("ambiguous earlier receipt was consumed")
	}
	d.delivered(latest)
	if remaining := state.snapshot(); len(remaining) != 1 {
		t.Fatalf("unambiguous latest receipt did not resolve only its task: %v", remaining)
	}
}
