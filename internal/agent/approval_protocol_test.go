package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	chatmodel "spool/internal/model"
)

func protocolResult(t *testing.T, protocol approvalProtocol, response chatmodel.ApprovalResponse, want string) {
	t.Helper()
	normalized, err := protocol.request.NormalizeResponse(response)
	if err != nil {
		t.Fatal(err)
	}
	got := protocol.result(normalized)
	if !reflect.DeepEqual(got, elicitationParams(t, want)) {
		data, _ := json.Marshal(got)
		t.Fatalf("result=%s want=%s", data, want)
	}
}

func assertApprovalReviewPaths(t *testing.T, request chatmodel.ApprovalRequest, want []string) {
	t.Helper()
	if !reflect.DeepEqual(request.ReviewPaths, want) {
		t.Errorf("review paths=%#v want=%#v", request.ReviewPaths, want)
	}
	data, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	request.ReviewPaths = nil
	public, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(public) {
		t.Fatalf("trusted review metadata leaked into JSON: %s", data)
	}
}

func TestCodexAdvertisedApprovalDecisionsRoundTripExactly(t *testing.T) {
	params := elicitationParams(t, `{"availableDecisions":["acceptForSession","accept","decline","cancel",{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":["git","fetch"]}},{"applyNetworkPolicyAmendment":{"network_policy_amendment":{"action":"deny","host":"example.com"}}}]}`)
	protocol, ok := codexApproval("item/commandExecution/requestApproval", params)
	if !ok || len(protocol.request.Decisions) != 6 {
		t.Fatal(protocol.request)
	}
	for i, decision := range protocol.request.Decisions {
		response, err := protocol.request.NormalizeResponse(chatmodel.ApprovalResponse{Decision: decision.ID})
		if err != nil {
			t.Fatal(err)
		}
		if got := protocol.result(response)["decision"]; !reflect.DeepEqual(got, params["availableDecisions"].([]any)[i]) {
			t.Fatalf("decision changed: %#v", got)
		}
	}
	limited, _ := codexApproval("item/commandExecution/requestApproval", elicitationParams(t, `{"availableDecisions":["acceptForSession","cancel"]}`))
	for _, response := range []chatmodel.ApprovalResponse{{Allow: true}, {Decision: "policy-999"}, {Decision: "persist-always"}} {
		if limited.request.ValidateResponse(response) == nil {
			t.Fatal("invented/unadvertised decision was accepted")
		}
	}
	protocol, _ = codexApproval("item/fileChange/requestApproval", map[string]any{"grantRoot": "/work"})
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "session"}, `{"decision":"acceptForSession"}`)
}

func TestCodexPermissionsOnlyReturnSelectedGrantsAndPreserveDenyEntries(t *testing.T) {
	params := elicitationParams(t, `{"permissions":{"network":{"enabled":true},"fileSystem":{"read":["/read"],"write":["/write"],"entries":[{"access":"read","path":{"type":"path","path":"/other"}},{"access":"deny","path":{"type":"path","path":"/other/secret"}}],"globScanMaxDepth":2}}}`)
	protocol := codexPermissionApproval(params)
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "session", Content: map[string]any{"permissions": []any{"grant-3"}, "strict_auto_review": true}}, `{"permissions":{"fileSystem":{"entries":[{"access":"read","path":{"type":"path","path":"/other"}},{"access":"deny","path":{"type":"path","path":"/other/secret"}}],"globScanMaxDepth":2}},"scope":"session","strictAutoReview":true}`)
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "allow", Content: map[string]any{"permissions": []any{}}}, `{"permissions":{},"scope":"turn"}`)
	protocolResult(t, protocol, chatmodel.ApprovalResponse{}, `{"permissions":{},"scope":"turn"}`)
	for _, content := range []map[string]any{{"permissions": []any{"/arbitrary"}}, {"permissions": []any{"grant-1", "grant-1"}}, {"scope": "session"}} {
		if protocol.request.ValidateResponse(chatmodel.ApprovalResponse{Decision: "allow", Content: content}) == nil {
			t.Fatal("permission expansion accepted", content)
		}
	}
}

func TestCodexUserInputSupportsChoicesOtherAndSecretAnswers(t *testing.T) {
	protocol, _ := codexApproval("item/tool/requestUserInput", elicitationParams(t, `{"questions":[{"id":"region","question":"Where?","options":[{"label":"EU","description":"European region"}],"isOther":true},{"id":"token","question":"Token?","isSecret":true}]}`))
	if protocol.request.Kind != "input" || !protocol.request.Fields[1].Secret || !protocol.request.Fields[0].AllowOther || protocol.request.Fields[0].Options[0].Description != "European region" {
		t.Fatal(protocol.request)
	}
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "allow", Content: map[string]any{"region": "APAC", "token": "secret-value"}}, `{"answers":{"region":{"answers":["APAC"]},"token":{"answers":["secret-value"]}}}`)
	if protocol.request.ValidateResponse(chatmodel.ApprovalResponse{Decision: "allow"}) == nil {
		t.Fatal("missing answers accepted")
	}
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "deny"}, `{"answers":{}}`)
}

func TestMCPElicitationPersistenceAndSchemaFallback(t *testing.T) {
	params := elicitationParams(t, `{"mode":"openai/form","requestedSchema":{"type":"object","properties":{"nested":{"type":"object","properties":{"name":{"type":"string","pattern":"^ok$"}},"required":["name"],"additionalProperties":false}},"required":["nested"],"additionalProperties":false},"_meta":{"persist":["session","always"]}}`)
	protocol, _ := codexApproval("mcpServer/elicitation/request", params)
	if !protocol.request.JSONForm || protocol.request.Unavailable != "" {
		t.Fatal(protocol.request)
	}
	content := map[string]any{"nested": map[string]any{"name": "ok"}}
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "persist-always", Content: content}, `{"action":"accept","content":{"nested":{"name":"ok"}},"_meta":{"persist":"always"}}`)
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "cancel"}, `{"action":"cancel","content":null}`)
	if protocol.request.ValidateResponse(chatmodel.ApprovalResponse{Decision: "allow", Content: map[string]any{"nested": map[string]any{"name": "bad"}}}) == nil {
		t.Fatal("nested constraints were ignored")
	}
	delete(params, "_meta")
	limited, _ := codexApproval("mcpServer/elicitation/request", params)
	if limited.request.ValidateResponse(chatmodel.ApprovalResponse{Decision: "persist-always", Content: content}) == nil {
		t.Fatal("unadvertised persistence accepted")
	}
	request := codexElicitation(elicitationParams(t, `{"mode":"form","requestedSchema":{"$ref":"file:///etc/passwd"}}`))
	if request.Unavailable == "" {
		t.Fatal("external schema read was permitted")
	}
}

func TestClaudePermissionSuggestionsInputEditsAndDenialFeedback(t *testing.T) {
	body := elicitationParams(t, `{"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"tool-1","input":{"command":"echo original"},"decision_reason":"\u001b[31mNeeds permission\u001b[0m","permission_suggestions":[{"type":"addRules","rules":[{"toolName":"Bash","ruleContent":"echo:*"}],"behavior":"allow","destination":"projectSettings"},{"type":"setMode","mode":"default","destination":"session"}]}`)
	protocol, _ := claudeApproval(body)
	if strings.Contains(protocol.request.Reason, "\x1b") || len(protocol.request.Decisions) != 5 {
		t.Fatal(protocol.request)
	}
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "suggestion-0", Content: map[string]any{"input": map[string]any{"command": "echo edited"}}}, `{"behavior":"allow","updatedInput":{"command":"echo edited"},"toolUseID":"tool-1","updatedPermissions":[{"type":"addRules","rules":[{"toolName":"Bash","ruleContent":"echo:*"}],"behavior":"allow","destination":"projectSettings"}]}`)
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "cancel", Feedback: "Use a read-only command"}, `{"behavior":"deny","interrupt":true,"message":"Use a read-only command","toolUseID":"tool-1"}`)
	body["suppress_always_allow_rule"] = true
	protocol, _ = claudeApproval(body)
	if len(protocol.request.Decisions) != 4 || protocol.request.ValidateResponse(chatmodel.ApprovalResponse{Decision: "suggestion-0"}) == nil {
		t.Fatal("suppressed persistent suggestion exposed")
	}
}

func TestClaudeClassifierHandoffRequiresAnExplicitOneTimeDecision(t *testing.T) {
	body := elicitationParams(t, `{"subtype":"can_use_tool","tool_name":"mcp__fixture__search","tool_use_id":"review-1","input":{"query":"admin.settings.get"},"decision_reason_type":"classifier","decision_reason":"Needs human review","requires_user_interaction":true,"default_to_no":true,"suppress_always_allow_rule":true,"permission_suggestions":[{"type":"addRules","rules":[{"toolName":"mcp__fixture__search"}],"behavior":"allow","destination":"session"},{"type":"addRules","rules":[{"toolName":"mcp__fixture__search"}],"behavior":"allow","destination":"projectSettings"}]}`)
	protocol, ok := claudeApproval(body)
	if !ok || protocol.request.Unavailable != "" || !protocol.request.DefaultToNo || len(protocol.request.Fields) != 0 ||
		!strings.Contains(protocol.request.Detail, "admin.settings.get") || !strings.Contains(protocol.request.Reason, "Needs human review") {
		t.Fatalf("wrong human review prompt: %#v", protocol.request)
	}
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "allow"}, `{"behavior":"allow","toolUseID":"review-1","updatedInput":{"query":"admin.settings.get"}}`)
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "deny", Feedback: "No"}, `{"behavior":"deny","toolUseID":"review-1","message":"No"}`)
	for _, response := range []chatmodel.ApprovalResponse{
		{Decision: "allow", Content: map[string]any{"input": map[string]any{"query": "other"}}},
		{Decision: "suggestion-0"},
		{Decision: "suggestion-1"},
	} {
		if protocol.request.ValidateResponse(response) == nil {
			t.Fatalf("one-time review accepted a different input or permission rule: %#v", response)
		}
	}
}

func TestClaudeNativeInteractionDoesNotOfferGenericApproval(t *testing.T) {
	for _, test := range []struct {
		name, extra string
	}{
		{"unknown-interaction", `"decision_reason_type":"other"`},
		{"classifier-without-handoff", `"decision_reason_type":"classifier"`},
		{"browser", `"decision_reason_type":"classifier","default_to_no":true,"suppress_always_allow_rule":true,"tool_kind":"browser"`},
		{"mcp-skill", `"decision_reason_type":"classifier","default_to_no":true,"suppress_always_allow_rule":true,"tool_kind":"mcp_skill"`},
		{"server-prompt", `"decision_reason_type":"classifier","default_to_no":true,"suppress_always_allow_rule":true,"server_prompt":"verification"`},
		{"truncated-input", `"decision_reason_type":"classifier","default_to_no":true,"suppress_always_allow_rule":true`},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := elicitationParams(t, `{"subtype":"can_use_tool","tool_name":"mcp__fixture__tool","tool_use_id":"native-1","input":{},"requires_user_interaction":true,`+test.extra+`}`)
			if test.name == "truncated-input" {
				body["input"] = map[string]any{"query": strings.Repeat("a", 16*1024)}
			}
			protocol, ok := claudeApproval(body)
			if !ok || protocol.request.Unavailable == "" || protocol.request.ValidateResponse(chatmodel.ApprovalResponse{Decision: "allow"}) == nil {
				t.Fatalf("native interaction appeared actionable: %#v", protocol.request)
			}
			protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "deny"}, `{"behavior":"deny","toolUseID":"native-1","message":"The user declined this operation."}`)
		})
	}
}

func TestClaudeQuestionsAndElicitation(t *testing.T) {
	protocol, _ := claudeApproval(elicitationParams(t, `{"subtype":"can_use_tool","tool_name":"AskUserQuestion","tool_use_id":"q1","input":{"questions":[{"question":"Features?","multiSelect":true,"options":[{"label":"A"},{"label":"B"}]},{"question":"Count?","kind":"number","min":1,"max":5}]}}`))
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "allow", Content: map[string]any{"Features?": []any{"A", "custom"}, "Count?": float64(3)}}, `{"behavior":"allow","toolUseID":"q1","updatedInput":{"questions":[{"question":"Features?","multiSelect":true,"options":[{"label":"A"},{"label":"B"}]},{"question":"Count?","kind":"number","min":1,"max":5}],"answers":{"Features?":"A, custom","Count?":"3"}}}`)
	protocol, _ = claudeApproval(elicitationParams(t, `{"subtype":"elicitation","mcp_server_name":"forms","message":"Choose","requested_schema":{"type":"object","properties":{"a":{"type":"boolean"},"z":{"type":"string"}}},"property_order":["z","a"]}`))
	if protocol.request.Fields[0].Name != "z" {
		t.Fatal("property order lost")
	}
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "cancel"}, `{"action":"cancel","content":null}`)
}

func TestClaudeOnlyDeclaresDialogsItCanComplete(t *testing.T) {
	kinds := claudeInitializeRequest()["supportedDialogKinds"].([]string)
	for _, kind := range kinds {
		payload := map[string]any{}
		if kind == "auto_mode_outside_reads" {
			payload = elicitationParams(t, `{"options":[{"value":"allow_once","label":"Once"},{"value":"ask_again","label":"Ask again"}]}`)
		}
		if strings.HasPrefix(kind, "mcp_") && kind != "mcp_elicitation_waiting" {
			payload = elicitationParams(t, `{"serverName":"test","params":{"mode":"form","requestedSchema":{}}}`)
		}
		protocol, ok := claudeDialog(map[string]any{"dialog_kind": kind, "payload": payload})
		if !ok {
			t.Fatalf("declared dialog not implemented: %s", kind)
		}
		for _, decision := range protocol.request.Decisions {
			if _, err := protocol.request.NormalizeResponse(chatmodel.ApprovalResponse{Decision: decision.ID}); err != nil {
				t.Fatalf("%s: %v", kind, err)
			}
		}
	}
	protocol, _ := claudeDialog(elicitationParams(t, `{"dialog_kind":"refusal_fallback_prompt","payload":{"originalModel":"a","fallbackModel":"b"}}`))
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "retry_fallback"}, `{"behavior":"completed","result":"retry_fallback"}`)
	writer := &approvalWriter{}
	p := &agentProcess{ctx: context.Background(), stdin: writer}
	if err := p.handleClaudeApproval(context.Background(), elicitationParams(t, `{"request_id":"other","request":{"subtype":"request_user_dialog","dialog_kind":"unknown-native-dialog"}}`), nil, nil, nil); err != nil || writer.Len() != 0 {
		t.Fatal("unknown dialog falsely dismissed", writer.String(), err)
	}
}

func TestLegacyCodexApprovalKeepsSessionAndInterruptSemantics(t *testing.T) {
	protocol, _ := codexApproval("execCommandApproval", elicitationParams(t, `{"command":["ls"],"conversationId":"thread-1"}`))
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "session"}, `{"decision":"approved_for_session"}`)
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "deny", Feedback: "No network"}, `{"decision":{"denied":{"rejection":"No network"}}}`)
	protocolResult(t, protocol, chatmodel.ApprovalResponse{Decision: "cancel"}, `{"decision":"abort"}`)
}

func TestClaudeDialogAcrossPipeRetractsOnlyAfterSettlement(t *testing.T) {
	request := newAgentFixture(t, chatmodel.BackendClaude)
	request.Prompt = "refusal-dialog"
	request.Approve = func(_ context.Context, approval chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		if approval.Title != "Choose how to continue" {
			t.Errorf("wrong dialog: %#v", approval)
		}
		return chatmodel.ApprovalResponse{Decision: "retry_fallback"}, nil
	}
	result, events := runFixture(t, newTestRunner(t), request)
	if strings.Contains(result.Text, "Retracted refusal") {
		t.Fatal("retracted message survived", result.Text)
	}
	seen := false
	for _, event := range events {
		if event.Type == "retract" && reflect.DeepEqual(event.RetractedIDs, []string{"refused-message"}) {
			seen = true
		}
	}
	if !seen || fixtureCount(t, request, "dialog-reply") != 1 {
		t.Fatal("dialog did not settle and retract through the CLI pipe")
	}
}

func TestClaudeApprovalReviewPathsOnlyUseExplicitNativeFileInputs(t *testing.T) {
	for _, test := range []struct {
		name, body string
		paths      []string
	}{
		{"read", `{"tool_name":"Read","input":{"file_path":"/work/read.go"}}`, []string{"/work/read.go"}},
		{"write", `{"tool_name":"Write","input":{"file_path":"write.go","content":"new"}}`, []string{"write.go"}},
		{"edit", `{"tool_name":"Edit","input":{"file_path":"edit.go","old_string":"a","new_string":"b"}}`, []string{"edit.go"}},
		{"multi-edit", `{"tool_name":"MultiEdit","input":{"file_path":"multi.go","edits":[]}}`, []string{"multi.go"}},
		{"glob", `{"tool_name":"Glob","input":{"path":"src","pattern":"*.go"}}`, nil},
		{"grep", `{"tool_name":"Grep","input":{"path":"/work/src","pattern":"TODO"}}`, nil},
		{"original-path", `{"tool_name":"Read","input":{"file_path":"./src/../file with spaces.go "}}`, []string{"./src/../file with spaces.go "}},
		{"classifier-handoff", `{"tool_name":"Read","input":{"file_path":"src/read.go"},"decision_reason_type":"classifier","requires_user_interaction":true,"default_to_no":true,"suppress_always_allow_rule":true}`, []string{"src/read.go"}},
		{"missing-file-path", `{"tool_name":"Read","input":{},"blocked_path":"/work/fallback.go"}`, nil},
		{"empty-file-path", `{"tool_name":"Write","input":{"file_path":""}}`, nil},
		{"blank-file-path", `{"tool_name":"Edit","input":{"file_path":" \t"}}`, nil},
		{"invalid-file-path", `{"tool_name":"MultiEdit","input":{"file_path":["src/a.go"]}}`, nil},
		{"missing-glob-path", `{"tool_name":"Glob","input":{"pattern":"*.go"},"blocked_path":"/work"}`, nil},
		{"missing-grep-path", `{"tool_name":"Grep","input":{"pattern":"TODO","file_path":"src"}}`, nil},
		{"blank-search-path", `{"tool_name":"Grep","input":{"path":" \n"}}`, nil},
		{"invalid-search-path", `{"tool_name":"Glob","input":{"path":42}}`, nil},
		{"shell", `{"tool_name":"Bash","title":"Read","input":{"command":"cat src/a.go","file_path":"src/a.go","path":"src"},"blocked_path":"src/a.go"}`, nil},
		{"unknown-tool", `{"tool_name":"CustomRead","title":"Read","input":{"file_path":"src/a.go"}}`, nil},
		{"mcp-tool", `{"tool_name":"mcp__fixture__Read","title":"Read","input":{"file_path":"src/a.go"}}`, nil},
		{"native-interaction", `{"tool_name":"Read","input":{"file_path":"src/a.go"},"requires_user_interaction":true}`, nil},
		{"special-tool-kind", `{"tool_name":"Read","input":{"file_path":"src/a.go"},"tool_kind":"mcp_skill"}`, nil},
		{"server-prompt", `{"tool_name":"Read","input":{"file_path":"src/a.go"},"server_prompt":"credentials"}`, nil},
		{"question", `{"tool_name":"AskUserQuestion","input":{"file_path":"src/a.go","questions":[{"question":"Token?","isSecret":true}]}}`, nil},
		{"elicitation", `{"subtype":"elicitation","tool_name":"Read","input":{"file_path":"src/a.go"},"requested_schema":{}}`, nil},
		{"login", `{"subtype":"elicitation","mode":"url","url":"https://example.com/authorize","input":{"file_path":"src/a.go"}}`, nil},
		{"permission-elevation", `{"tool_name":"RequestPermissions","input":{"file_path":"src/a.go"}}`, nil},
		{"enter-plan", `{"tool_name":"EnterPlanMode","input":{"file_path":"src/a.go"}}`, nil},
		{"exit-plan", `{"tool_name":"ExitPlanMode","input":{"file_path":"src/a.go"}}`, nil},
		{"forged-metadata", `{"tool_name":"Bash","ReviewPaths":["src/a.go"],"review_paths":["src/a.go"],"input":{"ReviewPaths":["src/a.go"]}}`, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := elicitationParams(t, test.body)
			if body["subtype"] == nil {
				body["subtype"] = "can_use_tool"
			}
			body["tool_use_id"] = "native-tool"
			protocol, ok := claudeApproval(body)
			if !ok {
				t.Fatal("native request was not recognized")
			}
			assertApprovalReviewPaths(t, protocol.request, test.paths)
		})
	}
}

func TestCodexApprovalReviewPathsOnlyUseExplicitNativeFileTargets(t *testing.T) {
	for _, test := range []struct {
		name, method, params string
		paths                []string
	}{
		{"patch-map", "applyPatchApproval", `{"fileChanges":{"src/z.go":{"type":"delete","content":"old"},"src/a.go":{"type":"add","content":"new"}}}`, []string{"src/a.go", "src/z.go"}},
		{"patch-original-path", "applyPatchApproval", `{"fileChanges":{"./src/../file with spaces.go ":{"type":"update","unified_diff":""}}}`, []string{"./src/../file with spaces.go "}},
		{"patch-native-map", "applyPatchApproval", `{"fileChanges":{"src/z.go":{"delete":{"content":"old"}},"src/a.go":{"add":{"content":"new"}},"src/b.go":{"update":{"unified_diff":"@@ -1 +1 @@\n-a\n+b","move_path":null}}}}`, []string{"src/a.go", "src/b.go", "src/z.go"}},
		{"patch-native-move", "applyPatchApproval", `{"fileChanges":{"src/a.go":{"update":{"unified_diff":"","move_path":".env"}},"src/b.go":{"update":{"unified_diff":"","move_path":"../outside.go"}}}}`, []string{"../outside.go", ".env", "src/a.go", "src/b.go"}},
		{"patch-flat-move", "applyPatchApproval", `{"fileChanges":{"src/a.go":{"type":"update","unified_diff":"","move_path":"src/b.go"}}}`, []string{"src/a.go", "src/b.go"}},
		{"patch-deduplicated-move", "applyPatchApproval", `{"fileChanges":{"src/a.go":{"update":{"unified_diff":"","move_path":"src/b.go"}},"src/b.go":{"delete":{"content":"old"}}}}`, []string{"src/a.go", "src/b.go"}},
		{"patch-unknown-change", "applyPatchApproval", `{"fileChanges":{"src/a.go":{"type":"update","unified_diff":""},"src/b.go":{"type":"future","target":".env"}}}`, nil},
		{"patch-nil-change", "applyPatchApproval", `{"fileChanges":{"src/a.go":{"type":"update","unified_diff":""},"src/b.go":null}}`, nil},
		{"patch-string-change", "applyPatchApproval", `{"fileChanges":{"src/a.go":"opaque patch"}}`, nil},
		{"patch-incomplete-change", "applyPatchApproval", `{"fileChanges":{"src/a.go":{"update":{"move_path":".env"}}}}`, nil},
		{"patch-multiple-kinds", "applyPatchApproval", `{"fileChanges":{"src/a.go":{"add":{"content":"new"},"update":{"unified_diff":"","move_path":".env"}}}}`, nil},
		{"patch-unknown-field", "applyPatchApproval", `{"fileChanges":{"src/a.go":{"update":{"unified_diff":"","destination":".env"}}}}`, nil},
		{"patch-invalid-move", "applyPatchApproval", `{"fileChanges":{"src/a.go":{"update":{"unified_diff":"","move_path":[".env"]}}}}`, nil},
		{"patch-empty-move", "applyPatchApproval", `{"fileChanges":{"src/a.go":{"update":{"unified_diff":"","move_path":""}}}}`, nil},
		{"patch-blank-move", "applyPatchApproval", `{"fileChanges":{"src/a.go":{"type":"update","unified_diff":"","move_path":" \t"}}}`, nil},
		{"patch-move-on-add", "applyPatchApproval", `{"fileChanges":{"src/a.go":{"type":"add","content":"new","move_path":".env"}}}`, nil},
		{"missing-patch-map", "applyPatchApproval", `{"cwd":"/work","grantRoot":"/work","reason":"Write src/a.go"}`, nil},
		{"empty-patch-map", "applyPatchApproval", `{"fileChanges":{}}`, nil},
		{"invalid-patch-map", "applyPatchApproval", `{"fileChanges":[{"path":"src/a.go"}]}`, nil},
		{"partial-invalid-patch-map", "applyPatchApproval", `{"fileChanges":{"src/a.go":{"type":"update"},"":{"type":"add"}}}`, nil},
		{"blank-patch-target", "applyPatchApproval", `{"fileChanges":{" \t":{"type":"add"}}}`, nil},
		{"grant-root", "item/fileChange/requestApproval", `{"grantRoot":"/work/src"}`, nil},
		{"grant-root-with-unbound-changes", "item/fileChange/requestApproval", `{"grantRoot":"/work/src","fileChanges":{"src/a.go":{"update":{"unified_diff":"","move_path":".env"}}}}`, nil},
		{"missing-grant-root", "item/fileChange/requestApproval", `{"cwd":"/work","fileChanges":{"src/a.go":{}}}`, nil},
		{"empty-grant-root", "item/fileChange/requestApproval", `{"grantRoot":""}`, nil},
		{"blank-grant-root", "item/fileChange/requestApproval", `{"grantRoot":" \n"}`, nil},
		{"invalid-grant-root", "item/fileChange/requestApproval", `{"grantRoot":["/work"]}`, nil},
		{"legacy-shell", "execCommandApproval", `{"command":["cat","src/a.go"],"cwd":"/work","grantRoot":"/work","fileChanges":{"src/a.go":{}}}`, nil},
		{"shell", "item/commandExecution/requestApproval", `{"command":"cat src/a.go","cwd":"/work","grantRoot":"/work","fileChanges":{"src/a.go":{}}}`, nil},
		{"permissions", "item/permissions/requestApproval", `{"grantRoot":"/work","permissions":{"fileSystem":{"read":["/work"],"write":["/work"]}}}`, nil},
		{"questions", "item/tool/requestUserInput", `{"grantRoot":"/work","questions":[{"id":"token","question":"Token?","isSecret":true}]}`, nil},
		{"elicitation", "mcpServer/elicitation/request", `{"grantRoot":"/work","requestedSchema":{}}`, nil},
		{"login", "mcpServer/elicitation/request", `{"grantRoot":"/work","mode":"url","url":"https://example.com/authorize"}`, nil},
		{"forged-metadata", "execCommandApproval", `{"ReviewPaths":["/work"],"review_paths":["/work"],"title":"Workspace file changes"}`, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			protocol, ok := codexApproval(test.method, elicitationParams(t, test.params))
			if !ok {
				t.Fatal("native request was not recognized")
			}
			assertApprovalReviewPaths(t, protocol.request, test.paths)
		})
	}
	protocol, ok := codexApproval("item/unknown/requestApproval", elicitationParams(t, `{"grantRoot":"/work","fileChanges":{"src/a.go":{}}}`))
	if ok || len(protocol.request.ReviewPaths) != 0 {
		t.Fatal("unknown method declared review paths", protocol.request)
	}
}

func TestClaudeDirectorySearchesKeepHumanApprovalWithSensitiveChildren(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"main.go", ".env", "credentials.json"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("private fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"Grep", "Glob"} {
		t.Run(tool, func(t *testing.T) {
			input := map[string]any{"path": root, "pattern": "*"}
			writer := &approvalWriter{}
			p := &agentProcess{ctx: context.Background(), stdin: writer, messages: make(chan map[string]any)}
			calls := 0
			p.approve = func(_ context.Context, request chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
				calls++
				assertApprovalReviewPaths(t, request, nil)
				if request.Unavailable != "" || len(request.Fields) != 1 {
					t.Errorf("human search approval became unavailable: %#v", request)
				}
				return chatmodel.ApprovalResponse{Decision: "allow"}, nil
			}
			value := map[string]any{"request_id": "search", "request": map[string]any{
				"subtype": "can_use_tool", "tool_name": tool, "tool_use_id": "search-tool", "input": input,
			}}
			if err := p.handleClaudeApproval(context.Background(), value, nil, nil, nil); err != nil {
				t.Fatal(err)
			}
			reply := elicitationParams(t, writer.String())["response"].(map[string]any)["response"].(map[string]any)
			if calls != 1 || reply["behavior"] != "allow" || !reflect.DeepEqual(reply["updatedInput"], input) {
				t.Fatalf("human search reply changed: %#v (calls=%d)", reply, calls)
			}
		})
	}
}

func TestClaudeFileApprovalRequiresCompleteDisplayedInputForParentReview(t *testing.T) {
	for _, tool := range []string{"Write", "MultiEdit"} {
		for _, size := range []int{16*1024 - 1, 16 * 1024, 16*1024 + 1} {
			for _, classifier := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%d/classifier=%t", tool, size, classifier), func(t *testing.T) {
					input := map[string]any{"file_path": "src/a.go", "content": ""}
					setText := func(text string) { input["content"] = text }
					if tool == "MultiEdit" {
						delete(input, "content")
						edit := map[string]any{"old_string": "old", "new_string": ""}
						input["edits"] = []any{edit}
						setText = func(text string) { edit["new_string"] = text }
					}
					empty, err := json.MarshalIndent(input, "", "  ")
					if err != nil {
						t.Fatal(err)
					}
					setText(strings.Repeat("x", size-len(empty)-len("hidden-tail")) + "hidden-tail")
					full, err := json.MarshalIndent(input, "", "  ")
					if err != nil || len(full) != size {
						t.Fatalf("bad input fixture: size=%d err=%v", len(full), err)
					}
					body := map[string]any{"subtype": "can_use_tool", "tool_name": tool, "tool_use_id": "write-tool", "input": input,
						"blocked_path": "src/a.go"}
					if classifier {
						body["decision_reason_type"], body["default_to_no"], body["suppress_always_allow_rule"] = "classifier", true, true
					}
					writer := &approvalWriter{}
					p := &agentProcess{ctx: context.Background(), stdin: writer, messages: make(chan map[string]any)}
					calls := 0
					p.approve = func(_ context.Context, request chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
						calls++
						var paths []string
						if size <= 16*1024 {
							paths = []string{"src/a.go"}
						}
						assertApprovalReviewPaths(t, request, paths)
						if request.Unavailable != "" || strings.HasPrefix(request.Detail, string(full)) != (size <= 16*1024) {
							t.Errorf("wrong displayed input or human availability: %#v", request)
						}
						if !classifier && (len(request.Fields) != 1 || !reflect.DeepEqual(request.Fields[0].Default, input)) {
							t.Errorf("human editor lost full input: %#v", request.Fields)
						}
						return chatmodel.ApprovalResponse{Decision: "allow"}, nil
					}
					if err := p.handleClaudeApproval(context.Background(), map[string]any{"request_id": "write", "request": body}, nil, nil, nil); err != nil {
						t.Fatal(err)
					}
					reply := elicitationParams(t, writer.String())["response"].(map[string]any)["response"].(map[string]any)
					if calls != 1 || reply["behavior"] != "allow" || !reflect.DeepEqual(reply["updatedInput"], input) {
						t.Fatalf("human write reply lost original input: %#v (calls=%d)", reply, calls)
					}
				})
			}
		}
	}
}

func TestCodexPatchApprovalRequiresCompleteDisplayedChangesForParentReview(t *testing.T) {
	for _, size := range []int{16*1024 - 1, 16 * 1024, 16*1024 + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			change := map[string]any{"unified_diff": "", "move_path": "src/b.go"}
			changes := map[string]any{"src/a.go": map[string]any{"update": change}}
			empty, err := json.MarshalIndent(changes, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			change["unified_diff"] = strings.Repeat("x", size-len(empty)-len("hidden-tail")) + "hidden-tail"
			full, err := json.MarshalIndent(changes, "", "  ")
			if err != nil || len(full) != size {
				t.Fatalf("bad patch fixture: size=%d err=%v", len(full), err)
			}
			writer := &approvalWriter{}
			p := &agentProcess{ctx: context.Background(), stdin: writer, messages: make(chan map[string]any)}
			calls := 0
			p.approve = func(_ context.Context, request chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
				calls++
				var paths []string
				if size <= 16*1024 {
					paths = []string{"src/a.go", "src/b.go"}
				}
				assertApprovalReviewPaths(t, request, paths)
				if request.Unavailable != "" || strings.HasPrefix(request.Detail, string(full)) != (size <= 16*1024) {
					t.Errorf("wrong displayed patch or human availability: %#v", request)
				}
				return chatmodel.ApprovalResponse{Decision: "allow"}, nil
			}
			value := map[string]any{"id": float64(23), "method": "applyPatchApproval", "params": map[string]any{
				"conversationId": "thread-1", "cwd": "/work", "fileChanges": changes,
			}}
			if err := p.handleCodexApproval(context.Background(), value, "thread-1", "turn-1"); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || !reflect.DeepEqual(elicitationParams(t, writer.String()), elicitationParams(t, `{"id":23,"result":{"decision":"approved"}}`)) {
				t.Fatalf("human patch reply changed: %s (calls=%d)", writer.String(), calls)
			}
		})
	}
}

func TestApprovalReviewPathsCannotBeSetThroughJSON(t *testing.T) {
	var request chatmodel.ApprovalRequest
	if err := json.Unmarshal([]byte(`{"title":"Read","ReviewPaths":["src/a.go"],"review_paths":["src/a.go"]}`), &request); err != nil {
		t.Fatal(err)
	}
	assertApprovalReviewPaths(t, request, nil)
}

func TestNativeFileApprovalReviewPathsReachHandlerWithoutChangingReplies(t *testing.T) {
	for _, test := range []struct {
		name, value, allowReply, denyReply string
		claude                             bool
		paths                              []string
	}{
		{"claude", `{"request_id":"native-request","request":{"subtype":"can_use_tool","tool_name":"Edit","tool_use_id":"native-tool","input":{"file_path":"src/a.go","old_string":"a","new_string":"b"}}}`, `{"type":"control_response","response":{"subtype":"success","request_id":"native-request","response":{"behavior":"allow","toolUseID":"native-tool","updatedInput":{"file_path":"src/a.go","old_string":"a","new_string":"b"}}}}`, `{"type":"control_response","response":{"subtype":"success","request_id":"native-request","response":{"behavior":"deny","toolUseID":"native-tool","message":"No"}}}`, true, []string{"src/a.go"}},
		{"codex-patch", `{"id":23,"method":"applyPatchApproval","params":{"conversationId":"thread-1","fileChanges":{"src/a.go":{"update":{"unified_diff":"","move_path":null}}}}}`, `{"id":23,"result":{"decision":"approved"}}`, `{"id":23,"result":{"decision":{"denied":{"rejection":"No"}}}}`, false, []string{"src/a.go"}},
		{"codex-move", `{"id":23,"method":"applyPatchApproval","params":{"conversationId":"thread-1","fileChanges":{"src/a.go":{"update":{"unified_diff":"","move_path":".env"}}}}}`, `{"id":23,"result":{"decision":"approved"}}`, `{"id":23,"result":{"decision":{"denied":{"rejection":"No"}}}}`, false, []string{".env", "src/a.go"}},
		{"codex-incomplete-patch", `{"id":23,"method":"applyPatchApproval","params":{"conversationId":"thread-1","fileChanges":{"src/a.go":{"update":{"unified_diff":""}},"src/b.go":null}}}`, `{"id":23,"result":{"decision":"approved"}}`, `{"id":23,"result":{"decision":{"denied":{"rejection":"No"}}}}`, false, nil},
		{"codex-file-change", `{"id":"native-request","method":"item/fileChange/requestApproval","params":{"threadId":"thread-1","turnId":"turn-1","grantRoot":"/work/src","availableDecisions":["accept","decline"]}}`, `{"id":"native-request","result":{"decision":"accept"}}`, `{"id":"native-request","result":{"decision":"decline"}}`, false, nil},
	} {
		for _, decision := range []string{"allow", "deny"} {
			t.Run(test.name+"/"+decision, func(t *testing.T) {
				writer := &approvalWriter{}
				calls := 0
				var captured chatmodel.ApprovalRequest
				p := &agentProcess{ctx: context.Background(), stdin: writer, messages: make(chan map[string]any)}
				p.approve = func(_ context.Context, request chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
					calls++
					captured = request
					response := chatmodel.ApprovalResponse{Decision: decision}
					if request.Feedback {
						response.Feedback = "No"
					}
					return response, nil
				}
				value := elicitationParams(t, test.value)
				var err error
				if test.claude {
					err = p.handleClaudeApproval(context.Background(), value, nil, nil, nil)
				} else {
					err = p.handleCodexApproval(context.Background(), value, "thread-1", "turn-1")
				}
				if err != nil {
					t.Fatal(err)
				}
				want := test.allowReply
				if decision == "deny" {
					want = test.denyReply
				}
				if calls != 1 || !reflect.DeepEqual(elicitationParams(t, writer.String()), elicitationParams(t, want)) {
					t.Fatalf("wrong native reply: %s (calls=%d)", writer.String(), calls)
				}
				assertApprovalReviewPaths(t, captured, test.paths)
			})
		}
	}
}
