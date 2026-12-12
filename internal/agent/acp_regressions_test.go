package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

func acpEventTurn(t *testing.T, profile ACPProfile) (*acpProcess, *acpTurn, *[]AgentEvent) {
	t.Helper()
	p := &acpProcess{session: acp.NewSessionResult{SessionID: "session"}, profile: profile}
	events := &[]AgentEvent{}
	turn := newACPTurn(t.Context(), func() {}, AgentRequest{}, func(event AgentEvent) error {
		*events = append(*events, event)
		return nil
	}, p)
	p.active = turn
	return p, turn, events
}

func acpTestUpdate(t *testing.T, turn *acpTurn, update any) {
	t.Helper()
	body, err := json.Marshal(update)
	if err != nil {
		t.Fatal(err)
	}
	if err := turn.update(body); err != nil {
		t.Fatal(err)
	}
}

func acpTextUpdate(text, kind, id string) acp.MessageChunk {
	return acp.MessageChunk{SessionUpdate: kind, MessageID: id, Content: acp.ContentBlock{Type: "text", Text: text}}
}

func TestACPRunnerExecutableUsesHostRelativePath(t *testing.T) {
	request, profile := acpFixture(t)
	root := t.TempDir()
	host, project := filepath.Join(root, "host"), filepath.Join(root, "project")
	for _, directory := range []string{host, project} {
		if err := os.MkdirAll(filepath.Join(directory, "bin"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	trusted := filepath.Join(host, "bin", "acp")
	body, err := os.ReadFile(profile.Executable)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trusted, body, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "bin", "acp"), []byte("#!/bin/sh\nexit 99\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(host)
	profile.Executable = "./bin/acp"
	request.WorkingDirectory = project
	runner := acpTestRunner(t, profile)
	request.Binary, err = runner.Binary(request.Backend)
	if err != nil || request.Binary != trusted {
		t.Fatal("executable was not fixed to host path", request.Binary, err)
	}
	result, _ := runACPFixture(t, runner, request)
	if result.Text != "Hello hello tail" {
		t.Fatal("project executable displaced trusted program", result)
	}
}

func TestACPRunnerExecutableUsesEffectiveProfilePATH(t *testing.T) {
	request, profile := acpFixture(t)
	profile.Env = append(profile.Env, "PATH="+filepath.Dir(profile.Executable)+string(os.PathListSeparator)+os.Getenv("PATH"))
	profile.Executable = filepath.Base(profile.Executable)
	runner := acpTestRunner(t, profile)
	binary, err := runner.Binary(request.Backend)
	if err != nil || !filepath.IsAbs(binary) {
		t.Fatal(binary, err)
	}
	request.Binary = binary
	runACPFixture(t, runner, request)
}

func TestACPRunnerStopAtSuccessfulTranscriptCheckNeverSendsPrompt(t *testing.T) {
	request, profile := acpFixture(t)
	runner := acpTestRunner(t, profile)
	request.BeforeTranscript = func(context.Context) error {
		runner.Stop(request.ChatID)
		return nil
	}
	_, err := runner.Run(t.Context(), request, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if fixtureCount(t, request, "session/prompt") != 0 || fixtureCount(t, request, "session/cancel") != 0 {
		t.Fatal("stopped, unsubmitted turn reached the agent")
	}
}

func TestACPStreamRedactionAcrossEveryChunkBoundary(t *testing.T) {
	secret := "credential-中文-sensitive-value"
	for _, kind := range []string{"agent_message_chunk", "agent_thought_chunk"} {
		for split := 1; split < len(secret); split++ {
			// JSON 文本不能拆开 Unicode 编码；以有效字符串边界生成 chunk。
			if !utf8.ValidString(secret[:split]) {
				continue
			}
			_, turn, events := acpEventTurn(t, ACPProfile{Env: []string{"PROVIDER_API_KEY=" + secret}})
			acpTestUpdate(t, turn, acpTextUpdate("before "+secret[:split], kind, ""))
			acpTestUpdate(t, turn, acpTextUpdate(secret[split:]+" after", kind, ""))
			turn.finish()
			var live strings.Builder
			for _, event := range *events {
				if event.Part != nil {
					live.WriteString(event.Part.Text)
				}
			}
			if got := live.String(); got != "before [redacted] after" {
				t.Fatalf("%s split %d leaked live text: %q", kind, split, got)
			}
			if got := turn.snapshot().Parts[0].Text; got != live.String() {
				t.Fatal("snapshot differs from redacted event stream", got, live.String())
			}
		}
	}
}

func TestACPStreamRedactionWaitsForLongerOverlappingCredential(t *testing.T) {
	_, turn, events := acpEventTurn(t, ACPProfile{Env: []string{"PROVIDER_API_KEY=abcdef", "PROVIDER_PASSWORD=abc"}})
	acpTestUpdate(t, turn, acpTextUpdate("before abc", "agent_message_chunk", ""))
	if len(*events) != 1 || (*events)[0].Text != "before " {
		t.Fatal("short credential was emitted before resolving longer prefix", *events)
	}
	acpTestUpdate(t, turn, acpTextUpdate("def after", "agent_message_chunk", ""))
	turn.finish()
	if got := turn.snapshot().Text; got != "before [redacted] after" {
		t.Fatal("long credential suffix escaped redaction", got)
	}
}

func TestACPStreamRedactionFlushesOnlyMaskedResiduals(t *testing.T) {
	for _, boundary := range []string{"end", "tool", "thinking"} {
		_, turn, events := acpEventTurn(t, ACPProfile{Env: []string{"PROVIDER_API_KEY=protected-token"}})
		acpTestUpdate(t, turn, acpTextUpdate("safe protected-", "agent_message_chunk", ""))
		if len(*events) != 1 || (*events)[0].Text != "safe " {
			t.Fatal("ordinary text was buffered or a protected prefix leaked", *events)
		}
		switch boundary {
		case "tool":
			acpTestUpdate(t, turn, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tool", "title": "tool"})
		case "thinking":
			acpTestUpdate(t, turn, acpTextUpdate("thought", "agent_thought_chunk", ""))
		}
		turn.finish()
		if result := turn.snapshot(); result.Text != "safe [redacted]" || result.Parts[0].Text != result.Text {
			t.Fatal(boundary, result)
		}
		if len(*events) < 2 || (*events)[1].Text != "[redacted]" {
			t.Fatal("residual was not masked before the segment boundary", boundary, *events)
		}
	}
}

func TestACPRunnerInheritedCredentialsAreRedactedLiveAndInDiagnostics(t *testing.T) {
	secret := "inherited-provider-credential"
	t.Setenv("SPOOL_TEST_PROVIDER_API_KEY", secret)
	request, profile := acpFixture(t)
	request.MCP = &MCPServer{URL: "http://127.0.0.1:1/mcp", Token: strings.Repeat("m", 43)}
	request.Prompt = "split-secrets"
	runner := acpTestRunner(t, profile)
	result, events := runACPFixture(t, runner, request)
	var live strings.Builder
	for _, event := range events {
		if event.Type == "delta" {
			live.WriteString(event.Text)
		}
	}
	if result.Text != "[redacted][redacted]" || live.String() != result.Text {
		t.Fatal("inherited or MCP credential reached live output", result.Text, live.String())
	}
	request.Prompt = "inherited-secret-error"
	_, err := runner.Run(t.Context(), request, nil)
	if err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "[redacted]") || !strings.Contains(err.Error(), "stderr:") {
		t.Fatal("inherited credential reached diagnostics", err)
	}
}

func acpPermissionMessage(t *testing.T, call acp.ToolCall) acp.Request {
	t.Helper()
	body, err := json.Marshal(acp.PermissionParams{SessionID: "session", ToolCall: call,
		Options: []acp.PermissionOption{{OptionID: "once", Name: "Allow once", Kind: "allow_once"}}})
	if err != nil {
		t.Fatal(err)
	}
	return acp.Request{Method: "session/request_permission", Params: body}
}

func TestACPPreparedPermissionCannotOverwriteLaterToolUpdate(t *testing.T) {
	p, turn, _ := acpEventTurn(t, ACPProfile{})
	acpTestUpdate(t, turn, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tool", "title": "tool", "status": "in_progress", "rawInput": "initial"})
	var approval chatmodel.ApprovalRequest
	turn.request.Approve = func(_ context.Context, value chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		approval = value
		return chatmodel.ApprovalResponse{Decision: "once"}, nil
	}
	pending := "pending"
	prepared := p.prepareRequest(t.Context(), acpPermissionMessage(t, acp.ToolCall{ToolCallID: "tool", Status: &pending, RawInput: json.RawMessage(`"permission-input"`)}))
	acpTestUpdate(t, turn, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tool", "status": "completed", "rawInput": "new-input"})
	value, rpcErr := prepared.Run()
	prepared.Done()
	call := turn.tools["tool"]
	if rpcErr != nil || value.(acp.PermissionResult).Outcome.Outcome != "selected" || *call.Status != "completed" || string(call.RawInput) != `"new-input"` {
		t.Fatal("old permission overwrote subsequent tool state", value, rpcErr, call)
	}
	if !strings.Contains(approval.Detail, "permission-input") || strings.Contains(approval.Detail, "new-input") {
		t.Fatal("approval did not capture ordered request-time details", approval)
	}
}

func TestACPPermissionSizeAndTurnBudgetCheckedBeforePublication(t *testing.T) {
	for _, reason := range []string{"detail", "budget", "merged-detail"} {
		p, turn, events := acpEventTurn(t, ACPProfile{})
		title := "tool"
		call := acp.ToolCall{ToolCallID: "tool", Title: &title}
		switch reason {
		case "detail":
			call.RawInput = json.RawMessage(`"` + strings.Repeat("x", 24*1024) + `"`)
		case "budget":
			turn.outputBytes = acpTurnOutputLimit - 1
		case "merged-detail":
			acpTestUpdate(t, turn, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tool", "title": "tool", "rawInput": strings.Repeat("x", 24*1024)})
		}
		before, count := turn.snapshot(), len(*events)
		prepared := p.prepareRequest(t.Context(), acpPermissionMessage(t, call))
		_, rpcErr := prepared.Run()
		prepared.Done()
		after := turn.snapshot()
		if rpcErr == nil || turn.failure() == nil || len(*events) != count || len(after.Parts) != len(before.Parts) {
			t.Fatal("invalid permission was stored or published", reason, rpcErr, after)
		}
		if reason != "merged-detail" && len(turn.tools) != 0 {
			t.Fatal("oversized permission retained tool data", reason)
		}
	}
}

func TestACPPermissionsAndUpdatesShareOutputBudget(t *testing.T) {
	p, turn, _ := acpEventTurn(t, ACPProfile{})
	title := "tool"
	message := acpPermissionMessage(t, acp.ToolCall{ToolCallID: "tool", Title: &title})
	turn.outputBytes = acpTurnOutputLimit - len(message.Params)
	prepared := p.prepareRequest(t.Context(), message)
	_, rpcErr := prepared.Run()
	prepared.Done()
	if rpcErr != nil || turn.outputBytes != acpTurnOutputLimit {
		t.Fatal("permission was not charged to turn output", rpcErr, turn.outputBytes)
	}
	if err := turn.update(json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"overflow"}}`)); err == nil {
		t.Fatal("normal output bypassed permission budget")
	}
}

func TestACPToolResultUpdatesUseReplacePartEvents(t *testing.T) {
	_, turn, events := acpEventTurn(t, ACPProfile{})
	acpTestUpdate(t, turn, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tool", "title": "tool", "rawInput": "input", "rawOutput": "first"})
	acpTestUpdate(t, turn, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tool", "status": "completed", "rawOutput": "second"})
	var results []AgentEvent
	for _, event := range *events {
		if event.Part != nil && event.Part.Kind == "tool_result" {
			results = append(results, event)
			if event.Type != "part" || !event.Part.Replace {
				t.Fatal("result update used tool-call semantics", event)
			}
		}
	}
	if len(results) != 2 || results[0].Part.Text != `"first"` || results[1].Part.Text != `"second"` {
		t.Fatal(results)
	}
	for _, part := range turn.snapshot().Parts {
		if part.Kind == "tool_use" && part.Text != `"input"` || part.Kind == "tool_result" && part.Text != `"second"` {
			t.Fatal("tool input/result was corrupted", part)
		}
	}
}

func TestACPToolUpdatePublishesCompleteInvocation(t *testing.T) {
	_, turn, events := acpEventTurn(t, ACPProfile{})
	acpTestUpdate(t, turn, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tool", "title": "old", "rawInput": "old"})
	acpTestUpdate(t, turn, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tool", "title": "new", "rawInput": "new", "status": "completed"})
	var update *chatmodel.Part
	for _, event := range *events {
		if event.Type == "tool" {
			update = event.Part
		}
	}
	if update == nil || !update.Replace || update.Name != "new" || update.Text != `"new"` || update.Native.Status != chatmodel.ToolCompleted {
		t.Fatal("tool invocation update did not declare complete replacement", update)
	}
}

func TestACPInitialModelIsPublishedBeforeText(t *testing.T) {
	_, turn, events := acpEventTurn(t, ACPProfile{})
	turn.readConfig([]json.RawMessage{json.RawMessage(`{"category":"model","currentValue":"initial-model"}`), json.RawMessage(`{"category":"thought_level","currentValue":"off"}`)})
	if err := turn.publishConfig(); err != nil {
		t.Fatal(err)
	}
	acpTestUpdate(t, turn, acpTextUpdate("answer", "agent_message_chunk", ""))
	if len(*events) != 2 || (*events)[0].Type != "model" || (*events)[0].Model != "initial-model" || (*events)[0].ReasoningEffort != "off" || (*events)[1].Type != "delta" {
		t.Fatal("model metadata was not published before live text", *events)
	}
}

func TestACPAnonymousTextAndThoughtPreserveInterleavedOrder(t *testing.T) {
	for _, kind := range []string{"agent_message_chunk", "agent_thought_chunk"} {
		_, turn, _ := acpEventTurn(t, ACPProfile{})
		acpTestUpdate(t, turn, acpTextUpdate("before", kind, ""))
		acpTestUpdate(t, turn, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tool", "title": "tool"})
		acpTestUpdate(t, turn, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tool", "status": "completed", "rawOutput": "result"})
		acpTestUpdate(t, turn, acpTextUpdate("after", kind, ""))
		acpTestUpdate(t, turn, acpTextUpdate(" tail", kind, ""))
		parts := turn.snapshot().Parts
		if len(parts) != 4 || parts[0].Text != "before" || parts[1].Kind != "tool_use" || parts[2].Kind != "tool_result" || parts[3].Text != "after tail" || parts[0].ID == parts[3].ID {
			t.Fatal("anonymous output moved before the tool", kind, parts)
		}
	}
}

func TestACPExplicitMessageIDKeepsStableIdentity(t *testing.T) {
	_, turn, events := acpEventTurn(t, ACPProfile{})
	acpTestUpdate(t, turn, acpTextUpdate("one", "agent_message_chunk", "native"))
	acpTestUpdate(t, turn, acpTextUpdate("thought", "agent_thought_chunk", "thought"))
	acpTestUpdate(t, turn, acpTextUpdate("two", "agent_message_chunk", "native"))
	if (*events)[0].Part.ID != (*events)[2].Part.ID || turn.snapshot().Parts[0].Text != "onetwo" {
		t.Fatal("explicit message identity was discarded", *events)
	}
}

func TestACPConfigurationUpdatesDuringSessionBindingAreRetained(t *testing.T) {
	p, _, _ := acpEventTurn(t, ACPProfile{})
	p.session, p.active, p.creatingSession = acp.NewSessionResult{}, nil, true
	for _, model := range []string{"first", "latest"} {
		body, _ := json.Marshal(acp.SessionUpdate{SessionID: "session", Update: json.RawMessage(`{"sessionUpdate":"config_option_update","configOptions":[{"category":"model","currentValue":"` + model + `"}]}`)})
		if err := p.notification(t.Context(), acp.Request{Method: "session/update", Params: body}); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.bindSession(acp.NewSessionResult{SessionID: "session", ConfigOptions: []json.RawMessage{json.RawMessage(`{"category":"model","currentValue":"stale"}`)}}); err != nil {
		t.Fatal(err)
	}
	turn := newACPTurn(t.Context(), func() {}, AgentRequest{}, func(AgentEvent) error { return nil }, p)
	if turn.snapshot().Model != "latest" || p.creatingSession || len(p.pendingConfig) != 0 {
		t.Fatal("session binding lost ordered configuration", turn.snapshot())
	}
	body, _ := json.Marshal(acp.SessionUpdate{SessionID: "unknown", Update: json.RawMessage(`{"sessionUpdate":"config_option_update","configOptions":[]}`)})
	if err := p.notification(t.Context(), acp.Request{Method: "session/update", Params: body}); err == nil {
		t.Fatal("idle configuration for unknown session was silently accepted")
	}
}

func TestACPRunnerReplacementDoesNotHideCleanupFailure(t *testing.T) {
	profile := ACPProfile{Backend: "acp:cleanup", Executable: "/bin/sh"}
	runner := acpTestRunner(t, profile)
	request := AgentRequest{Backend: profile.Backend, ChatID: chatmodel.NewID(), Prompt: "hello", WorkingDirectory: t.TempDir()}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan struct{})
	close(done)
	failure := errors.New("could not reap owned worker")
	runner.chats[request.ChatID] = &acpChat{process: &acpProcess{ctx: ctx, cancel: func() {}, done: done, cleanupErr: failure}}
	_, err := runner.Run(t.Context(), request, nil)
	if !errors.Is(err, failure) {
		t.Fatal("replacement hid incomplete owned-process cleanup", err)
	}
	if len(runner.chats) != 0 {
		t.Fatal("replacement started after cleanup failed")
	}
}

func TestACPRunnerImmediateNewSessionConfigUpdate(t *testing.T) {
	request, profile := acpFixture(t)
	profile.Env = append(profile.Env, "SPOOL_TEST_ACP_CONFIG_UPDATE=1")
	runner := acpTestRunner(t, profile)
	first, _ := runACPFixture(t, runner, request)
	if first.Model != "latest-model" || first.ReasoningEffort != "" {
		t.Fatal("notification immediately following new session was lost", first)
	}
	request.NativeSessionID = first.SessionID
	second, _ := runACPFixture(t, runner, request)
	if second.Model != first.Model || second.ReasoningEffort != "" {
		t.Fatal("latest configuration was not retained for reuse", second)
	}
}

func TestACPConfigurationSnapshotClearsRemovedCategories(t *testing.T) {
	_, turn, events := acpEventTurn(t, ACPProfile{})
	acpTestUpdate(t, turn, map[string]any{"sessionUpdate": "config_option_update", "configOptions": []any{map[string]any{"category": "model", "currentValue": "old"}, map[string]any{"category": "thought_level", "currentValue": "high"}}})
	acpTestUpdate(t, turn, map[string]any{"sessionUpdate": "config_option_update", "configOptions": []any{map[string]any{"category": "model", "currentValue": "new"}}})
	if result := turn.snapshot(); result.Model != "new" || result.ReasoningEffort != "" || (*events)[1].ReasoningEffort != "" {
		t.Fatal("removed thought level remained in live/final configuration", result, *events)
	}
	acpTestUpdate(t, turn, map[string]any{"sessionUpdate": "config_option_update", "configOptions": []any{}})
	if result := turn.snapshot(); result.Model != "" || result.ReasoningEffort != "" {
		t.Fatal("empty configuration did not clear projected fields", result)
	}
}

func TestACPStructuredJSONSecretsAreRedactedBeforeSerialization(t *testing.T) {
	for _, secret := range []string{`pa"ss`, `back\\slash`, "<credential>&", "key\nwith\tcontrol", "秘密credential"} {
		p, turn, events := acpEventTurn(t, ACPProfile{Env: []string{"PROVIDER_PASSWORD=" + secret}})
		input, _ := json.Marshal(map[string]any{secret: []any{map[string]any{"credential": secret}, "safe"}, "number": json.Number("9007199254740993")})
		output, _ := json.Marshal(map[string]any{"credential": secret})
		title := "tool"
		call := acp.ToolCall{ToolCallID: "tool", Title: &title, RawInput: input, RawOutput: output}
		acpTestUpdate(t, turn, map[string]any{"sessionUpdate": "tool_call", "toolCallId": call.ToolCallID, "title": title, "rawInput": call.RawInput, "rawOutput": call.RawOutput})
		var approval chatmodel.ApprovalRequest
		turn.request.Approve = func(_ context.Context, value chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
			approval = value
			return chatmodel.ApprovalResponse{Decision: "once"}, nil
		}
		prepared := p.prepareRequest(t.Context(), acpPermissionMessage(t, call))
		_, rpcErr := prepared.Run()
		prepared.Done()
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		check := func(body string) {
			t.Helper()
			var value any
			if err := json.Unmarshal([]byte(body), &value); err != nil {
				t.Fatal("redaction damaged structured JSON", body, err)
			}
			decoded, _ := json.Marshal(value)
			encodedSecret, _ := json.Marshal(secret)
			if strings.Contains(string(decoded), string(encodedSecret)) || !strings.Contains(body, "[redacted]") {
				t.Fatal("encoded secret remained reversible", secret, body)
			}
		}
		check(approval.Detail)
		for _, event := range *events {
			if event.Part != nil && (event.Part.Kind == "tool_use" || event.Part.Kind == "tool_result") {
				check(event.Part.Text)
			}
		}
		for _, part := range turn.snapshot().Parts {
			check(part.Text)
			if part.Kind == "tool_use" && !strings.Contains(part.Text, "9007199254740993") {
				t.Fatal("JSON redaction lost numeric precision", part.Text)
			}
		}
	}
}

func TestACPFinishMaterializesAllToolPartsWhenEventsAreRejected(t *testing.T) {
	_, turn, _ := acpEventTurn(t, ACPProfile{})
	for _, id := range []string{"first", "second"} {
		acpTestUpdate(t, turn, map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "title": "tool", "status": "in_progress"})
	}
	turn.emit = func(AgentEvent) error { return context.Canceled }
	turn.finish()
	result := turn.snapshot()
	if len(result.Parts) != 4 || !result.PartsFinal {
		t.Fatal("failed event delivery interrupted final snapshot", result)
	}
	for _, part := range result.Parts {
		if part.Native == nil || part.Native.Status != chatmodel.ToolFailed {
			t.Fatal("final snapshot retained running tools", part)
		}
	}
	if !errors.Is(turn.failure(), context.Canceled) {
		t.Fatal("event failure was not reported", turn.failure())
	}
}

func TestACPRunnerEveryTerminalReasonSettlesUnfinishedTools(t *testing.T) {
	for _, reason := range []string{"end_turn", "cancelled", "refusal", "max_tokens", "max_turn_requests", "unknown"} {
		t.Run(reason, func(t *testing.T) {
			request, profile := acpFixture(t)
			request.Prompt = "unfinished:" + reason
			runner := acpTestRunner(t, profile)
			result, err := runner.Run(t.Context(), request, nil)
			if (err == nil) != (reason == "end_turn") {
				t.Fatal("terminal error changed", reason, err)
			}
			if len(result.Parts) != 2 || slices.ContainsFunc(result.Parts, func(part chatmodel.Part) bool {
				return part.Native == nil || part.Native.Status != chatmodel.ToolFailed
			}) {
				t.Fatal("terminal prompt left running tool", reason, result.Parts)
			}
		})
	}
}
