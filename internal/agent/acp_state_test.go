package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"spool/internal/library"
	"spool/sdk/acp"
)

func stateProcess(t *testing.T) *acpProcess {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	p := &acpProcess{ctx: ctx, cancel: cancel, profile: ACPProfile{Backend: "acp:state", Env: []string{"FIXTURE_TOKEN=fixture-secret"}}, initialized: true}
	p.client.Registry = acp.NewSessionRegistry(acp.RegistryLimits{})
	if err := p.client.Registry.RegisterRoot("root", "/fixture", nil); err != nil {
		t.Fatal(err)
	}
	if err := p.bindSession(acp.NewSessionResult{SessionID: "root"}); err != nil {
		t.Fatal(err)
	}
	return p
}
func applyState(t *testing.T, p *acpProcess, session, raw string) error {
	t.Helper()
	b, err := json.Marshal(acp.SessionUpdate{SessionID: session, Update: json.RawMessage(raw)})
	if err != nil {
		t.Fatal(err)
	}
	r := acp.Request{Method: "session/update", Params: b}
	if err = p.client.HandleNotification(t.Context(), r); err != nil {
		return err
	}
	return p.notification(t.Context(), r)
}
func TestACPStatePlansUsageAndIdleUpdates(t *testing.T) {
	p := stateProcess(t)
	var events []AgentEvent
	turn := newACPTurn(p.ctx, p.cancel, AgentRequest{}, func(e AgentEvent) error { events = append(events, e); return nil }, p)
	p.active = turn
	for _, raw := range []string{
		`{"sessionUpdate":"plan_update","plan":{"type":"items","planId":"p","entries":[{"content":"fixture-secret task","priority":"high","status":"pending"}]}}`,
		`{"sessionUpdate":"plan_update","plan":{"type":"items","planId":"q","entries":[]}}`,
		`{"sessionUpdate":"plan_update","plan":{"type":"markdown","planId":"p","content":"fixture-secret markdown","path":"/fixture/plan.md"}}`,
		`{"sessionUpdate":"plan","entries":[{"content":"legacy","priority":"low","status":"completed"}]}`,
		`{"sessionUpdate":"usage_update","used":18446744073709551615,"size":18446744073709551615,"cost":{"amount":0.1234567890123456789,"currency":"USD"}}`,
		`{"sessionUpdate":"session_info_update","title":"fixture-secret title","updatedAt":"2026-12-12"}`,
	} {
		if err := applyState(t, p, "root", raw); err != nil {
			t.Fatal(err)
		}
	}
	s := turn.snapshot()
	if len(s.ACPState.Plans) != 2 || s.ACPState.Plans[0].Type != "markdown" || s.ACPState.Usage.Used != ^uint64(0) || s.ACPState.Usage.Cost.Amount.String() != "0.1234567890123456789" {
		t.Fatal(s.ACPState)
	}
	b, err := json.Marshal(s.ACPState)
	if err != nil || strings.Contains(string(b), "fixture-secret") {
		t.Fatal(string(b), err)
	}
	if len(events) != 6 || events[0].Type != "acp_state" || events[0].Text != "" || events[0].Part != nil {
		t.Fatal(events)
	}
	events[0].ACPState.Plans[0].Entries[0].Content = "mutated"
	s.ACPState.Plans[0].Content = "changed"
	if turn.snapshot().ACPState.Plans[0].Content == "changed" {
		t.Fatal("mutable turn snapshot")
	}
	if err := applyState(t, p, "root", `{"sessionUpdate":"plan_removed","planId":"p"}`); err != nil {
		t.Fatal(err)
	}
	if got := turn.snapshot().ACPState.Plans; len(got) != 1 || got[0].PlanID != "q" {
		t.Fatal(got)
	}
	count := len(events)
	p.active = nil
	if err := applyState(t, p, "root", `{"sessionUpdate":"session_info_update","title":null}`); err != nil {
		t.Fatal(err)
	}
	if len(events) != count || p.state.Title != nil {
		t.Fatal("idle update used previous callback", p.state)
	}
	if err := applyState(t, p, "root", `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"background"}}`); err == nil {
		t.Fatal("background output was attributed to a turn")
	}
	if err := applyState(t, p, "unknown", `{"sessionUpdate":"usage_update","used":1,"size":2}`); err == nil {
		t.Fatal("unknown session accepted")
	}
}
func TestACPStateConfigAndPublicJSON(t *testing.T) {
	p := stateProcess(t)
	if err := applyState(t, p, "root", `{"sessionUpdate":"config_option_update","configOptions":[{"id":"fast","name":"Fast","category":"speed","type":"boolean","currentValue":false},{"id":"model","name":"Model","category":"model","type":"select","currentValue":"fixture-secret model","options":[{"value":"fixture-secret model","name":"Model"}]}]}`); err != nil {
		t.Fatal(err)
	}
	turn := newACPTurn(p.ctx, p.cancel, AgentRequest{}, func(AgentEvent) error { return nil }, p)
	if turn.result.Model != "[redacted] model" || turn.result.ACPState.ConfigOptions[0].CurrentValue.Boolean {
		t.Fatal(turn.result)
	}
	for _, v := range []any{AgentEvent{Type: "model", Model: "native", ACPState: p.state}, AgentResult{Model: "native", ACPState: p.state}} {
		b, err := json.Marshal(v)
		if err != nil || strings.Contains(string(b), "ACPState") || strings.Contains(string(b), "ConfigOptions") || strings.Contains(string(b), "fixture-secret") {
			t.Fatal(string(b), err)
		}
	}
	clone := cloneACPState(p.state)
	clone.ConfigOptions[1].Options.Values[0].Name = "changed"
	if p.state.ConfigOptions[1].Options.Values[0].Name == "changed" {
		t.Fatal("mutable config snapshot")
	}
	b, err := json.Marshal(clone.ConfigOptions)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []acp.ConfigOption
	if err = json.Unmarshal(b, &decoded); err != nil || !decoded[1].Accepts(acp.SelectValue("[redacted] model")) {
		t.Fatal(string(b), err)
	}
}
func TestACPStateConfigurationDescriptionsRedactCompleteCredentials(t *testing.T) {
	p := stateProcess(t)
	t.Setenv("SPOOL_TEST_INHERITED_TOKEN", "inherited-credential")
	env, err := acpEnvironment(p.profile, "fixture", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p.profile.Env = env
	resources := library.Runtime{MCPs: []library.Entry{{MCP: &library.MCPConfig{
		Transport: "http", URL: "https://example.invalid/mcp?credential=query%20credential%2Fv1",
		Headers: map[string]string{"X-Arbitrary": "header-credential", "Authorization": "Bearer bearer-credential", "X-Basic": "Basic basic-credential"},
		Env:     map[string]string{"ORDINARY_NAME": "mcp-env-credential"},
	}}}}
	secrets := []string{"fixture-secret", "inherited-credential", "application-credential", "header-credential", "Bearer bearer-credential", "bearer-credential", "Basic basic-credential", "basic-credential", "mcp-env-credential", "query credential/v1", "query+credential%2Fv1", "credential=query%20credential%2Fv1"}
	protected := protectedACPValues(p.profile, MCPServer{Token: "application-credential"}, resources)
	for _, secret := range secrets {
		if !slices.Contains(protected, secret) {
			t.Fatalf("credential collection omitted %q", secret)
		}
	}
	p.protected, err = mergeACPProtection([]string{"previous-credential"}, protected)
	if err != nil {
		t.Fatal(err)
	}
	secrets = append(secrets, "previous-credential")
	description := "Configuration help: " + strings.Join(secrets, " | ")
	want := "Configuration help: " + strings.TrimSuffix(strings.Repeat("[redacted] | ", len(secrets)), " | ")
	options := []acp.ConfigOption{
		{ID: "fast", Name: "Fast", Description: description, Type: "boolean", CurrentValue: acp.BooleanValue(false)},
		{ID: "flat", Name: "Flat", Description: description, Type: "select", CurrentValue: acp.SelectValue("one"), Options: &acp.SelectOptions{Values: []acp.SelectOption{{Value: "one", Name: "One"}}}},
		{ID: "grouped", Name: "Grouped", Description: description, Type: "select", CurrentValue: acp.SelectValue("two"), Options: &acp.SelectOptions{Groups: []acp.SelectGroup{{Group: "models", Name: "Models", Options: []acp.SelectOption{{Value: "two", Name: "Two"}}}}}},
		{ID: "empty", Name: "Empty", Type: "boolean", CurrentValue: acp.BooleanValue(true)},
	}
	assertState := func(label string, state *ACPStateSnapshot) {
		t.Helper()
		if state == nil || len(state.ConfigOptions) != len(options) {
			t.Fatalf("%s lost configuration options", label)
		}
		public := PublicAgentState(state)
		for i := range options {
			expected := want
			if i == len(options)-1 {
				expected = ""
			}
			if state.ConfigOptions[i].Description != expected || public.ConfigOptions[i].Description != expected {
				t.Fatalf("%s option %s did not redact its help text", label, options[i].ID)
			}
		}
		for _, value := range []any{state, public} {
			body, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range secrets {
				if strings.Contains(string(body), secret) {
					t.Fatalf("%s serialized state leaked %q", label, secret)
				}
			}
		}
		if public.ConfigOptions[0].CurrentValue != false || public.ConfigOptions[2].Options[0].Group != "Models" {
			t.Fatalf("%s changed boolean or grouped selection semantics", label)
		}
	}
	// 初始会话响应和之后的完整配置更新使用相同的投影。
	if err := p.client.Registry.SetConfig("root", options); err != nil {
		t.Fatal(err)
	}
	if err := p.bindSession(acp.NewSessionResult{SessionID: "root"}); err != nil {
		t.Fatal(err)
	}
	assertState("initial session", p.state)
	var events []AgentEvent
	turn := newACPTurn(p.ctx, p.cancel, AgentRequest{}, func(e AgentEvent) error { events = append(events, e); return nil }, p)
	p.active = turn
	update, err := json.Marshal(map[string]any{"sessionUpdate": "config_option_update", "configOptions": options})
	if err != nil {
		t.Fatal(err)
	}
	if err := applyState(t, p, "root", string(update)); err != nil {
		t.Fatal(err)
	}
	assertState("updated session", p.state)
	assertState("turn result", turn.snapshot().ACPState)
	stateEvents := 0
	for _, event := range events {
		if event.Type == "acp_state" {
			stateEvents++
			assertState("state event", event.ACPState)
		}
	}
	if stateEvents != 1 {
		t.Fatalf("configuration update published %d state events", stateEvents)
	}
	raw, err := p.client.Registry.Snapshot("root")
	if err != nil || raw.ConfigOptions[0].Description != description || options[0].Description != description {
		t.Fatal("redaction mutated the SDK configuration", err)
	}
}

func TestACPStateProfileConfigIsolation(t *testing.T) {
	profile := ACPProfile{Backend: "acp:state", Executable: "fixture", SessionConfig: []acp.ConfigSetting{{ConfigID: "speed", Value: acp.BooleanValue(false)}}}
	r, err := NewACPRunner(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	profile.SessionConfig[0].Value.Boolean = true
	configured, err := r.profile(profile.Backend)
	if err != nil {
		t.Fatal(err)
	}
	if configured.SessionConfig[0].Value.Boolean || sameACPProfile(profile, configured) {
		t.Fatal("profile defaults not isolated")
	}
	for _, bad := range [][]acp.ConfigSetting{{{ConfigID: "x", Value: acp.ConfigValue{}}}, {{ConfigID: "x", Value: acp.BooleanValue(false)}, {ConfigID: "x", Value: acp.BooleanValue(true)}}} {
		profile.SessionConfig = bad
		if r.ConfigureProfiles([]ACPProfile{profile}) == nil {
			t.Fatal("invalid configuration accepted")
		}
	}
	if _, err := r.SessionSnapshot("missing"); err == nil {
		t.Fatal("snapshot started an agent")
	}
	if _, err := r.AuthStatus(t.Context(), "missing"); err == nil {
		t.Fatal("query started an agent")
	}
	if _, err := r.SetSessionTitle(t.Context(), "missing", "title"); err == nil {
		t.Fatal("title started an agent")
	}
}

func TestACPStateTrustedQueryErrors(t *testing.T) {
	for _, method := range []string{"session/set_title", "auth/status"} {
		t.Run(method, func(t *testing.T) {
			p := stateProcess(t)
			const token = "mcp-query-secret-0123456789"
			const account = "fixture-private@example.invalid"
			const loginURL = "https://auth.example.invalid/private-login"
			p.protected = protectedACPValues(p.profile, MCPServer{Token: token})
			p.stderr.buffer.limit = maxStderrBytes
			p.client.InitializeResult.AgentCapabilities.Auth.Status = &acp.Capability{}
			p.client.InitializeResult.AgentCapabilities.SessionCapabilities.Title = &acp.Capability{}
			if _, err := p.stderr.Write([]byte("authorization=" + token + "; provider=fixture-secret")); err != nil {
				t.Fatal(err)
			}
			cr, pw := io.Pipe()
			pr, cw := io.Pipe()
			p.connection = acp.NewConnection(cr, cw, p.client.NotificationHandler(acp.Handler{Notification: p.notification}), acp.Limits{})
			p.client.Connection = p.connection
			done := make(chan struct{})
			go func() {
				defer close(done)
				var message struct {
					ID json.RawMessage `json:"id"`
				}
				if json.NewDecoder(pr).Decode(&message) != nil {
					return
				}
				_ = json.NewEncoder(pw).Encode(map[string]any{
					"jsonrpc": "2.0", "id": message.ID,
					"error": acp.RPCError{Code: -32000, Message: token + "; fixture-secret; " + account + "; " + loginURL},
				})
			}()
			t.Cleanup(func() {
				_ = p.connection.Close()
				_ = pr.Close()
				_ = pw.Close()
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Error("query error peer did not stop")
				}
			})
			r := &ACPRunner{chats: map[string]*acpChat{"chat": {process: p}}}
			var err error
			if method == "session/set_title" {
				_, err = r.SetSessionTitle(t.Context(), "chat", "title")
			} else {
				_, err = r.AuthStatus(t.Context(), "chat")
			}
			var rpcError *acp.RPCError
			if err == nil || !errors.As(err, &rpcError) || rpcError.Code != -32000 {
				t.Fatal("query lost its RPC error chain", err)
			}
			for _, secret := range []string{token, "fixture-secret"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatal("query diagnostic leaked a credential")
				}
			}
			if method == "auth/status" {
				if err.Error() != "ACP auth status query failed" {
					t.Fatal("auth diagnostic included private account details")
				}
				for _, private := range []string{account, loginURL} {
					if strings.Contains(err.Error(), private) {
						t.Fatal("auth diagnostic leaked private data")
					}
				}
			} else if !strings.Contains(err.Error(), "stderr:") || !strings.Contains(err.Error(), "[redacted]") {
				t.Fatal("title diagnostic lost its sanitized context")
			}
			snapshot, snapshotErr := r.SessionSnapshot("chat")
			body, marshalErr := json.Marshal(snapshot)
			if snapshotErr != nil || marshalErr != nil || strings.Contains(string(body), account) || strings.Contains(string(body), loginURL) {
				t.Fatal("query error polluted session state")
			}
			// 凭据横跨最终截断点时，必须先脱敏，不能泄露可见的前半段。
			cause := errors.New(strings.Repeat("x", maxStderrBytes-8) + token)
			clipped := p.internalError(cause)
			if !errors.Is(clipped, cause) || strings.Contains(clipped.Error(), token[:8]) {
				t.Fatal("diagnostic clipped a credential before redaction")
			}
			p.stderr.buffer.Reset()
			p.stderr.buffer.limit = len("authorization=") + 8
			if _, writeErr := p.stderr.Write([]byte("authorization=" + token)); writeErr != nil {
				t.Fatal(writeErr)
			}
			if truncated := p.internalError(errors.New("query failed")); strings.Contains(truncated.Error(), token[:8]) || !strings.Contains(truncated.Error(), "[redacted]") {
				t.Fatal("bounded stderr leaked a credential prefix")
			}
		})
	}
}

// 内存 peer 只验证生产 SDK／宿主投影，不代替 owned 进程 Run 验收。
func TestACPStateTrustedSettingsAndQueries(t *testing.T) {
	p := stateProcess(t)
	p.client.Capabilities = acp.ClientCapabilities{Plan: &acp.Capability{}, Session: &acp.ClientSessionCapabilities{ConfigOptions: &acp.ConfigOptionsCapabilities{Boolean: &acp.Capability{}}}}
	p.client.InitializeResult.AgentCapabilities.Auth.Status = &acp.Capability{}
	p.client.InitializeResult.AgentCapabilities.SessionCapabilities.Title = &acp.Capability{}
	cr, pw := io.Pipe()
	pr, cw := io.Pipe()
	p.connection = acp.NewConnection(cr, cw, p.client.NotificationHandler(acp.Handler{Notification: p.notification}), acp.Limits{})
	p.client.Connection = p.connection
	var mu sync.Mutex
	var frames []struct {
		method string
		params map[string]json.RawMessage
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		dec, enc := json.NewDecoder(pr), json.NewEncoder(pw)
		for {
			var m struct {
				ID     json.RawMessage            `json:"id"`
				Method string                     `json:"method"`
				Params map[string]json.RawMessage `json:"params"`
			}
			if dec.Decode(&m) != nil {
				return
			}
			mu.Lock()
			frames = append(frames, struct {
				method string
				params map[string]json.RawMessage
			}{m.Method, m.Params})
			mu.Unlock()
			var result any = map[string]any{}
			switch m.Method {
			case "session/set_config_option":
				result = acp.SetSessionConfigOptionResult{ConfigOptions: []acp.ConfigOption{{ID: "speed-id", Name: "Fast", Type: "boolean", Category: "speed", CurrentValue: acp.BooleanValue(false)}}}
			case "session/set_title":
				result = acp.SetSessionTitleResult{Title: "Normalized"}
			case "auth/status":
				result = acp.AuthStatusResult{State: "authenticated", Accounts: []acp.AuthAccount{{Label: "private-account"}}}
			}
			if enc.Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result}) != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = p.connection.Close()
		_ = pr.Close()
		_ = pw.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("state peer did not stop")
		}
	})
	if err := p.client.Registry.SetConfig("root", []acp.ConfigOption{{ID: "speed-id", Name: "Fast", Type: "boolean", Category: "speed", CurrentValue: acp.BooleanValue(true)}}); err != nil {
		t.Fatal(err)
	}
	if err := p.applySessionConfig(t.Context(), []acp.ConfigSetting{{ConfigID: "speed-id", Value: acp.BooleanValue(false)}}, AgentRequest{}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	m := frames[0]
	mu.Unlock()
	if m.method != "session/set_config_option" || string(m.params["value"]) != "false" || string(m.params["type"]) != `"boolean"` {
		t.Fatal(m)
	}
	r := &ACPRunner{chats: map[string]*acpChat{"chat": {process: p}}}
	if result, err := r.SetSessionTitle(t.Context(), "chat", "requested"); err != nil || result.Title != "Normalized" {
		t.Fatal(result, err)
	}
	if a, err := r.AuthStatus(t.Context(), "chat"); err != nil || a.State != "authenticated" {
		t.Fatal(a, err)
	}
	s, err := r.SessionSnapshot("chat")
	if err != nil || s.Title == nil || *s.Title != "Normalized" {
		t.Fatal(s, err)
	}
	b, _ := json.Marshal(s)
	if strings.Contains(string(b), "private-account") {
		t.Fatal("auth account leaked into state")
	}
	mu.Lock()
	before := len(frames)
	mu.Unlock()
	if err := p.applySessionConfig(t.Context(), nil, AgentRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := p.applySessionConfig(t.Context(), []acp.ConfigSetting{{ConfigID: "invented", Value: acp.BooleanValue(false)}}, AgentRequest{}); err == nil {
		t.Fatal("invented config accepted")
	}
	mu.Lock()
	if len(frames) != before {
		t.Fatal("unsupported config sent")
	}
	mu.Unlock()
	if !reflect.DeepEqual(s.ConfigOptions, p.state.ConfigOptions) {
		t.Fatal("full config response not retained")
	}
}
