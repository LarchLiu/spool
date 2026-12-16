package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAgentBackendIdentityAndOptions(t *testing.T) {
	for _, id := range []Backend{BackendCodex, BackendClaude, BackendDSH, BackendAntigravity, "acp:custom-agent"} {
		if !id.Valid() {
			t.Fatalf("valid identity rejected: %q", id)
		}
	}
	for _, id := range []Backend{"", "agy", "acp:", "acp:../../bin", "acp:Agent", "acp:space name"} {
		if id.Valid() {
			t.Fatalf("invalid identity accepted: %q", id)
		}
	}
	if BackendAntigravity.Native() || Backend("acp:other").Label() == "Codex" {
		t.Fatal("ACP became native")
	}
	if DefaultPermissionMode(BackendAntigravity) != "" || ValidatePermissionMode(BackendAntigravity, "ask") == nil {
		t.Fatal("native permission mode leaked into ACP")
	}
	if BackendDSH.Native() || BackendDSH.IsACP() || !BackendDSH.HasAgentConfig() || DefaultPermissionMode(BackendDSH) != "" || BackendDSH.Label() != "DeepSeek Harness" {
		t.Fatal("DSH transport identity was confused with a CLI or ACP backend")
	}
	stateJSON, err := json.Marshal(AgentState{NativeSessionID: "private-session"})
	if err != nil || strings.Contains(string(stateJSON), "private-session") {
		t.Fatal("private DSH binding was exposed", string(stateJSON), err)
	}
	options := CodexOptions{Model: "模型 α", ReasoningEffort: "思考级别", ConfigOptions: AgentConfigSettings{"speed": json.RawMessage("false")}}
	if err := ValidateAgentConfigOptions(options); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCodexOptions(options); err == nil {
		t.Fatal("native accepted dynamic configuration options")
	}
	for _, raw := range []string{"null", "1", "{}", "[]"} {
		options.ConfigOptions["speed"] = json.RawMessage(raw)
		if ValidateAgentConfigOptions(options) == nil {
			t.Fatalf("bad option accepted: %s", raw)
		}
	}
}
