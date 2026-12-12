package acp_test

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"spool/sdk/acp"
)

// featurePeer 在同一真实 Connection 上发通知和响应，验证有序状态而非源码。
type featurePeer struct {
	client        *acp.Client
	frames        chan clientMessage
	write         *json.Encoder
	mu            sync.Mutex
	done          chan struct{}
	afterResponse func(clientMessage) *acp.Request
}

func newFeaturePeer(t *testing.T, setup func(*acp.Client), respond func(*featurePeer, clientMessage) any) *featurePeer {
	t.Helper()
	cr, pw := io.Pipe()
	pr, cw := io.Pipe()
	p := &featurePeer{client: &acp.Client{}, frames: make(chan clientMessage, 64), write: json.NewEncoder(pw), done: make(chan struct{})}
	if setup != nil {
		setup(p.client)
	}
	p.client.Connection = acp.NewConnection(cr, cw, p.client.NotificationHandler(acp.Handler{}), acp.Limits{})
	go func() {
		defer close(p.done)
		dec := json.NewDecoder(pr)
		for {
			var m clientMessage
			if dec.Decode(&m) != nil {
				return
			}
			p.frames <- m
			if len(m.ID) == 0 {
				continue
			}
			r := respond(p, m)
			p.mu.Lock()
			err := p.write.Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": r})
			if err == nil && p.afterResponse != nil {
				if notification := p.afterResponse(m); notification != nil {
					err = p.write.Encode(map[string]any{"jsonrpc": "2.0", "method": notification.Method, "params": notification.Params})
				}
			}
			p.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = p.client.Connection.Close()
		_ = pr.Close()
		_ = pw.Close()
		select {
		case <-p.done:
		case <-time.After(time.Second):
			t.Error("feature peer did not stop")
		}
	})
	return p
}
func (p *featurePeer) notify(method string, params any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.write.Encode(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}
func (p *featurePeer) next(t *testing.T, method string) clientMessage {
	t.Helper()
	select {
	case m := <-p.frames:
		if m.Method != method {
			t.Fatalf("got %s want %s", m.Method, method)
		}
		return m
	case <-time.After(time.Second):
		t.Fatal("no frame", method)
	}
	return clientMessage{}
}
func decodeMap(t *testing.T, b []byte) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}
func boolOption(v bool) acp.ConfigOption {
	return acp.ConfigOption{ID: "actual-fast-id", Name: "Fast", Category: "speed", Type: "boolean", CurrentValue: acp.BooleanValue(v)}
}

func TestFeatureCapabilitiesAndPartial(t *testing.T) {
	b, err := json.Marshal(acp.ClientCapabilities{})
	if err != nil || string(b) != "{}" {
		t.Fatal(string(b), err)
	}
	b, err = json.Marshal(acp.ClientCapabilities{Plan: &acp.Capability{}, Session: &acp.ClientSessionCapabilities{ConfigOptions: &acp.ConfigOptionsCapabilities{Boolean: &acp.Capability{}}}})
	if err != nil {
		t.Fatal(err)
	}
	m := decodeMap(t, b)
	if string(m["plan"]) != "{}" || len(m["subagents"]) != 0 || !strings.Contains(string(m["session"]), `"boolean":{}`) {
		t.Fatal(string(b))
	}
	var u acp.SubagentUpdate
	if err = json.Unmarshal([]byte(`{"sessionUpdate":"subagent_update","sessionId":"child","title":null,"description":"","capabilities":{},"state":{"state":"future","extra":7}}`), &u); err != nil {
		t.Fatal(err)
	}
	if !u.Title.Set || !u.Title.Null || !u.Description.Set || u.Description.Null || u.CWD.Set || u.State.Value.State != "future" {
		t.Fatal(u)
	}
	b, err = json.Marshal(u)
	if err != nil {
		t.Fatal(err)
	}
	m = decodeMap(t, b)
	if string(m["title"]) != "null" || string(m["description"]) != `""` || len(m["cwd"]) != 0 || !strings.Contains(string(m["state"]), `"extra":7`) {
		t.Fatal(string(b))
	}
	var f acp.Field[bool]
	if err = json.Unmarshal([]byte("false"), &f); err != nil || !f.Set || f.Null || f.Value {
		t.Fatal(f, err)
	}
}
func TestFeatureConfigAndUpdates(t *testing.T) {
	var grouped acp.ConfigOption
	if err := json.Unmarshal([]byte(`{"id":"speed-choice","name":"Speed","type":"select","category":"speed","currentValue":"slow","options":[{"group":"speed","name":"Speed","options":[{"value":"slow","name":"Slow"},{"value":"fast","name":"Fast"}]}]}`), &grouped); err != nil {
		t.Fatal(err)
	}
	if !grouped.Accepts(acp.SelectValue("fast")) || grouped.Accepts(acp.SelectValue("invented")) || grouped.Accepts(acp.BooleanValue(true)) {
		t.Fatal(grouped)
	}
	for _, bad := range []string{`{"id":"x","name":"X","type":"boolean"}`, `{"id":"x","name":"X","type":"select","currentValue":true,"options":[]}`, `{"id":"x","name":"X","type":"boolean","currentValue":null}`} {
		if json.Unmarshal([]byte(bad), &grouped) == nil {
			t.Fatal("accepted invalid config", bad)
		}
	}
	for _, bad := range []string{`{"sessionUpdate":"usage_update","size":3}`, `{"sessionUpdate":"plan_update","plan":{"type":"items","planId":"p"}}`, `{"sessionUpdate":"plan_update","plan":{"type":"markdown","planId":"p","content":null}}`, `{"sessionUpdate":"config_option_update","configOptions":null}`} {
		if _, err := acp.DecodeUpdate([]byte(bad)); err == nil {
			t.Fatal("accepted invalid update", bad)
		}
	}
	v, err := acp.DecodeUpdate([]byte(`{"sessionUpdate":"usage_update","used":18446744073709551615,"size":18446744073709551615,"cost":{"amount":0.1234567890123456789,"currency":"USD"}}`))
	if err != nil {
		t.Fatal(err)
	}
	usage := v.(*acp.UsageUpdate)
	if usage.Used != ^uint64(0) || usage.Cost.Amount.String() != "0.1234567890123456789" {
		t.Fatal(usage)
	}
	v, err = acp.DecodeUpdate([]byte(`{"sessionUpdate":"future","anything":{"a":1}}`))
	if err != nil || v.(acp.UnknownUpdate).Kind != "future" {
		t.Fatal(v, err)
	}
	var content acp.ContentBlock
	if err = json.Unmarshal([]byte(`{"type":"image","data":"fixture","mimeType":"image/png"}`), &content); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(content)
	if err != nil || !strings.Contains(string(b), `"mimeType":"image/png"`) {
		t.Fatal(string(b), err)
	}
}
func TestFeatureClientSettersAndQueries(t *testing.T) {
	p := newFeaturePeer(t, func(c *acp.Client) {
		c.Registry = acp.NewSessionRegistry(acp.RegistryLimits{})
		c.Capabilities.Session = &acp.ClientSessionCapabilities{ConfigOptions: &acp.ConfigOptionsCapabilities{Boolean: &acp.Capability{}}}
	}, func(p *featurePeer, m clientMessage) any {
		switch m.Method {
		case "initialize":
			return map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"auth": map[string]any{"status": map[string]any{}, "logout": map[string]any{}}, "loadSession": true, "sessionCapabilities": map[string]any{"title": map[string]any{}, "list": map[string]any{}, "resume": map[string]any{}, "close": map[string]any{}, "delete": map[string]any{}}}}
		case "session/new":
			_ = p.notify("session/update", map[string]any{"sessionId": "root", "update": map[string]any{"sessionUpdate": "session_info_update", "title": "early"}})
			return acp.NewSessionResult{SessionID: "root"}
		case "session/set_config_option":
			return acp.SetSessionConfigOptionResult{ConfigOptions: []acp.ConfigOption{boolOption(false)}}
		case "session/set_title":
			return acp.SetSessionTitleResult{Title: "Normalized"}
		case "auth/status":
			return acp.AuthStatusResult{State: "future", Accounts: []acp.AuthAccount{{Label: "display-only"}}}
		case "session/list":
			return acp.ListSessionsResult{Sessions: []acp.SessionInfo{{SessionID: "root", CWD: "/fixture"}}}
		default:
			return map[string]any{}
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := p.client.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	p.next(t, "initialize")
	s, err := p.client.NewSession(ctx, "/fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	p.next(t, "session/new")
	snap, err := p.client.Registry.Snapshot(s.SessionID)
	if err != nil || snap.Title == nil || *snap.Title != "early" || snap.CWD != "/fixture" {
		t.Fatal(snap, err)
	}
	if err = p.client.Registry.SetConfig("root", []acp.ConfigOption{boolOption(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err = p.client.SetSessionConfigOption(ctx, "root", "actual-fast-id", acp.BooleanValue(false)); err != nil {
		t.Fatal(err)
	}
	m := decodeMap(t, p.next(t, "session/set_config_option").Params)
	if string(m["type"]) != `"boolean"` || string(m["value"]) != "false" {
		t.Fatal(m)
	}
	r, err := p.client.SetSessionTitle(ctx, "root", "  requested  ")
	if err != nil || r.Title != "Normalized" {
		t.Fatal(r, err)
	}
	p.next(t, "session/set_title")
	a, err := p.client.AuthStatus(ctx)
	if err != nil || a.State != "future" {
		t.Fatal(a, err)
	}
	m = decodeMap(t, p.next(t, "auth/status").Params)
	if len(m) != 0 {
		t.Fatal(m)
	}
	if _, err = p.client.ListSessions(ctx, acp.ListSessionsParams{}); err != nil {
		t.Fatal(err)
	}
	if len(decodeMap(t, p.next(t, "session/list").Params)) != 0 {
		t.Fatal("query sent default fields")
	}
	if _, err = p.client.LoadSession(ctx, acp.LoadSessionParams{SessionID: "root", CWD: "/fixture"}); err != nil {
		t.Fatal(err)
	}
	m = decodeMap(t, p.next(t, "session/load").Params)
	if string(m["mcpServers"]) != "[]" {
		t.Fatal(m)
	}
	if _, err = p.client.ResumeSession(ctx, acp.ResumeSessionParams{SessionID: "root", CWD: "/fixture"}); err != nil {
		t.Fatal(err)
	}
	m = decodeMap(t, p.next(t, "session/resume").Params)
	if len(m["mcpServers"]) != 0 {
		t.Fatal(m)
	}
	for _, call := range []struct {
		method string
		fn     func() error
	}{{"session/close", func() error { return p.client.CloseSession(ctx, "root") }}, {"session/delete", func() error { return p.client.DeleteSession(ctx, "root") }}, {"auth/logout", func() error { return p.client.Logout(ctx) }}} {
		if err = call.fn(); err != nil {
			t.Fatal(err)
		}
		p.next(t, call.method)
	}
}
func TestFeatureClientGatesDoNotSend(t *testing.T) {
	peer := newClientPeer(t, nil)
	ctx := t.Context()
	for _, fn := range []func() error{func() error { _, e := peer.client.AuthStatus(ctx); return e }, func() error { return peer.client.Logout(ctx) }, func() error { _, e := peer.client.SetSessionTitle(ctx, "root", "title"); return e }, func() error {
		_, e := peer.client.SetSessionConfigOption(ctx, "root", "x", acp.BooleanValue(false))
		return e
	}, func() error { _, e := peer.client.ListSessions(ctx, acp.ListSessionsParams{}); return e }, func() error { _, e := peer.client.LoadSession(ctx, acp.LoadSessionParams{SessionID: "root"}); return e }, func() error {
		_, e := peer.client.ResumeSession(ctx, acp.ResumeSessionParams{SessionID: "root"})
		return e
	}, func() error { return peer.client.CloseSession(ctx, "root") }, func() error { return peer.client.DeleteSession(ctx, "root") }} {
		if fn() == nil {
			t.Fatal("missing capability gate")
		}
	}
	peer.client.Capabilities.Subagents = &acp.Capability{}
	if peer.client.Initialize(ctx) == nil {
		t.Fatal("subagents enabled without registry")
	}
	select {
	case m := <-peer.frames:
		t.Fatal("unsupported call sent", m)
	default:
	}
}
func TestFeatureBackgroundChildUpdatesAfterPrompt(t *testing.T) {
	p := newFeaturePeer(t, func(c *acp.Client) {
		c.Registry = acp.NewSessionRegistry(acp.RegistryLimits{})
		c.Capabilities.Subagents = &acp.Capability{}
	}, func(p *featurePeer, m clientMessage) any {
		switch m.Method {
		case "initialize":
			return acp.InitializeResult{ProtocolVersion: 1}
		case "session/new":
			return acp.NewSessionResult{SessionID: "root"}
		case "session/prompt":
			_ = p.notify("session/update", acp.SessionUpdate{SessionID: "root", Update: json.RawMessage(`{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"running"}}`)})
			return acp.PromptResult{StopReason: acp.EndTurn}
		default:
			return map[string]any{}
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := p.client.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	p.next(t, "initialize")
	if _, err := p.client.NewSession(ctx, "/fixture", nil); err != nil {
		t.Fatal(err)
	}
	p.next(t, "session/new")
	if _, err := p.client.Prompt(ctx, "root", "work"); err != nil {
		t.Fatal(err)
	}
	p.next(t, "session/prompt")
	if err := p.notify("session/update", acp.SessionUpdate{SessionID: "child", Update: json.RawMessage(`{"sessionUpdate":"session_message_chunk","messageId":"m","content":{"type":"text","text":"background"}}`)}); err != nil {
		t.Fatal(err)
	}
	if err := p.client.Connection.Call(ctx, "barrier", struct{}{}, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	p.next(t, "barrier")
	s, err := p.client.Registry.Snapshot("child")
	if err != nil || s.State == nil || s.State.State != "running" || len(s.Messages) != 1 {
		t.Fatal(s, err)
	}
}

func TestFeatureSelectSetterPreservesOldWireShape(t *testing.T) {
	p := newFeaturePeer(t, nil, func(_ *featurePeer, m clientMessage) any {
		return acp.SetSessionConfigOptionResult{ConfigOptions: []acp.ConfigOption{}}
	})
	if _, err := p.client.SetSessionConfigOption(t.Context(), "root", "real-speed-id", acp.SelectValue("fast")); err != nil {
		t.Fatal(err)
	}
	m := decodeMap(t, p.next(t, "session/set_config_option").Params)
	if len(m["type"]) != 0 || string(m["value"]) != `"fast"` || string(m["configId"]) != `"real-speed-id"` {
		t.Fatal(m)
	}
}

func TestFeatureChildMutationsDoNotSend(t *testing.T) {
	p := newFeaturePeer(t, func(c *acp.Client) {
		c.Registry = acp.NewSessionRegistry(acp.RegistryLimits{})
		c.Capabilities.Subagents = &acp.Capability{}
	}, func(_ *featurePeer, _ clientMessage) any { return map[string]any{} })
	if err := p.client.Registry.RegisterRoot("root", "/fixture", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := p.client.Registry.Apply(acp.SessionUpdate{SessionID: "root", Update: json.RawMessage(`{"sessionUpdate":"subagent_update","sessionId":"child","capabilities":{"cancel":{}}}`)}); err != nil {
		t.Fatal(err)
	}
	p.client.InitializeResult.AgentCapabilities.LoadSession = true
	p.client.InitializeResult.AgentCapabilities.SessionCapabilities = acp.SessionCapabilities{Title: &acp.Capability{}, Resume: &acp.Capability{}, Close: &acp.Capability{}, Delete: &acp.Capability{}}
	for _, fn := range []func() error{func() error { _, e := p.client.Prompt(t.Context(), "child", "not allowed"); return e }, func() error { _, e := p.client.SetSessionTitle(t.Context(), "child", "title"); return e }, func() error {
		_, e := p.client.SetSessionConfigOption(t.Context(), "child", "x", acp.SelectValue("x"))
		return e
	}, func() error {
		_, e := p.client.LoadSession(t.Context(), acp.LoadSessionParams{SessionID: "child"})
		return e
	}, func() error {
		_, e := p.client.ResumeSession(t.Context(), acp.ResumeSessionParams{SessionID: "child"})
		return e
	}, func() error { return p.client.CloseSession(t.Context(), "child") }, func() error { return p.client.DeleteSession(t.Context(), "child") }} {
		if fn() == nil {
			t.Fatal("child mutation accepted")
		}
	}
	select {
	case m := <-p.frames:
		t.Fatal("child mutation sent", m)
	default:
	}
	if err := p.client.Cancel(t.Context(), "child"); err != nil {
		t.Fatal(err)
	}
	p.next(t, "session/cancel")
	if _, err := p.client.Registry.Apply(acp.SessionUpdate{SessionID: "root", Update: json.RawMessage(`{"sessionUpdate":"subagent_update","sessionId":"child","capabilities":null}`)}); err != nil {
		t.Fatal(err)
	}
	if p.client.Cancel(t.Context(), "child") == nil {
		t.Fatal("stale child capability accepted")
	}
}

func TestFeatureResponseStateDoesNotOverwriteLaterNotification(t *testing.T) {
	p := newFeaturePeer(t, func(c *acp.Client) {
		c.Registry = acp.NewSessionRegistry(acp.RegistryLimits{})
		c.Capabilities.Session = &acp.ClientSessionCapabilities{ConfigOptions: &acp.ConfigOptionsCapabilities{Boolean: &acp.Capability{}}}
	}, func(p *featurePeer, m clientMessage) any {
		switch m.Method {
		case "session/new":
			p.afterResponse = func(m clientMessage) *acp.Request {
				if m.Method != "session/new" {
					return nil
				}
				b, _ := json.Marshal(acp.SessionUpdate{SessionID: "root", Update: json.RawMessage(`{"sessionUpdate":"session_info_update","title":"later"}`)})
				return &acp.Request{Method: "session/update", Params: b}
			}
			return acp.NewSessionResult{SessionID: "root"}
		case "session/set_title":
			p.afterResponse = func(m clientMessage) *acp.Request {
				if m.Method != "session/set_title" {
					return nil
				}
				b, _ := json.Marshal(acp.SessionUpdate{SessionID: "root", Update: json.RawMessage(`{"sessionUpdate":"session_info_update","title":"latest"}`)})
				return &acp.Request{Method: "session/update", Params: b}
			}
			return acp.SetSessionTitleResult{Title: "stored"}
		case "session/set_config_option":
			p.afterResponse = func(m clientMessage) *acp.Request {
				if m.Method != "session/set_config_option" {
					return nil
				}
				b, _ := json.Marshal(acp.SessionUpdate{SessionID: "root", Update: json.RawMessage(`{"sessionUpdate":"config_option_update","configOptions":[{"id":"actual-fast-id","name":"Fast","category":"speed","type":"boolean","currentValue":true}]}`)})
				return &acp.Request{Method: "session/update", Params: b}
			}
			return acp.SetSessionConfigOptionResult{ConfigOptions: []acp.ConfigOption{boolOption(false)}}
		case "auth/status":
			p.afterResponse = func(m clientMessage) *acp.Request {
				if m.Method != "auth/status" {
					return nil
				}
				return &acp.Request{Method: "auth/status_update", Params: json.RawMessage(`{"state":"authenticated"}`)}
			}
			return acp.AuthStatusResult{State: "unknown"}
		default:
			return map[string]any{}
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	barrier := func() {
		t.Helper()
		if err := p.client.Connection.Call(ctx, "barrier", struct{}{}, &struct{}{}); err != nil {
			t.Fatal(err)
		}
		p.next(t, "barrier")
	}
	if _, err := p.client.NewSession(ctx, "/fixture", nil); err != nil {
		t.Fatal(err)
	}
	p.next(t, "session/new")
	barrier()
	s, err := p.client.Registry.Snapshot("root")
	if err != nil || s.Title == nil || *s.Title != "later" {
		t.Fatal(s, err)
	}
	p.client.InitializeResult.AgentCapabilities.SessionCapabilities.Title = &acp.Capability{}
	if _, err := p.client.SetSessionTitle(ctx, "root", "requested"); err != nil {
		t.Fatal(err)
	}
	p.next(t, "session/set_title")
	barrier()
	s, _ = p.client.Registry.Snapshot("root")
	if s.Title == nil || *s.Title != "latest" {
		t.Fatal("response overwrote later title", s)
	}
	if err := p.client.Registry.SetConfig("root", []acp.ConfigOption{boolOption(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.client.SetSessionConfigOption(ctx, "root", "actual-fast-id", acp.BooleanValue(false)); err != nil {
		t.Fatal(err)
	}
	p.next(t, "session/set_config_option")
	barrier()
	s, _ = p.client.Registry.Snapshot("root")
	if len(s.ConfigOptions) != 1 || !s.ConfigOptions[0].CurrentValue.Boolean {
		t.Fatal("response overwrote later config", s)
	}
	p.client.InitializeResult.AgentCapabilities.Auth.Status = &acp.Capability{}
	if _, err := p.client.AuthStatus(ctx); err != nil {
		t.Fatal(err)
	}
	p.next(t, "auth/status")
	barrier()
	if p.client.AuthenticationSnapshot().State != "authenticated" {
		t.Fatal("response overwrote later auth")
	}
}

func TestFeatureAuthNotificationsWholeSnapshot(t *testing.T) {
	c := &acp.Client{}
	for _, raw := range []string{`{"state":"authenticated","accounts":[{"label":"A","active":false,"email":"fixture@example.invalid"}]}`, `{"state":"unknown"}`} {
		if err := c.HandleNotification(t.Context(), acp.Request{Method: "auth/status_update", Params: json.RawMessage(raw)}); err != nil {
			t.Fatal(err)
		}
		got := c.AuthenticationSnapshot()
		var want acp.AuthStatusResult
		_ = json.Unmarshal([]byte(raw), &want)
		if !reflect.DeepEqual(*got, want) {
			t.Fatal(got, want)
		}
	}
	c.Disconnect()
	if c.AuthenticationSnapshot() != nil {
		t.Fatal("disconnect retained auth")
	}
}
