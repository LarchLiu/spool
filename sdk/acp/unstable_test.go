package acp_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"spool/sdk/acp"
)

type historyFixture struct {
	mu     sync.Mutex
	called []string
	fail   bool
}

func (h *historyFixture) ApplyRewind(_ context.Context, session string, c acp.UnstableCursor) ([]acp.UnstableCursorAnchor, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.called = append(h.called, session+":"+c.CursorID)
	if h.fail {
		return nil, errors.New("private fixture history error")
	}
	return []acp.UnstableCursorAnchor{{Type: "agent_message", MessageID: "removed"}}, nil
}
func applyUnstable(t *testing.T, c *acp.Client, session, update string) {
	t.Helper()
	b, _ := json.Marshal(acp.SessionUpdate{SessionID: session, Update: json.RawMessage(update)})
	if err := c.HandleNotification(t.Context(), acp.Request{Method: "session/update", Params: b}); err != nil {
		t.Fatal(err)
	}
}
func TestUnstableCapabilitiesRequireHistory(t *testing.T) {
	p := newClientPeer(t, nil)
	p.client.Capabilities.Session = &acp.ClientSessionCapabilities{UnstableCursors: &acp.Capability{}, UnstableRewind: &acp.Capability{}}
	acp.NewUnstableClient(p.client, nil)
	if p.client.Initialize(t.Context()) == nil {
		t.Fatal("rewind advertised without handler/history")
	}
	select {
	case m := <-p.frames:
		t.Fatal("invalid initialization sent", m)
	default:
	}
}
func TestUnstableQuotaAndOptions(t *testing.T) {
	p := newFeaturePeer(t, func(c *acp.Client) { acp.NewUnstableClient(c, nil) }, func(_ *featurePeer, m clientMessage) any {
		switch m.Method {
		case "quota/status":
			return json.RawMessage(`{"pools":[{"poolId":"pool","url":"https://example.invalid/account","state":"future","meters":[{"meterId":"tokens","used":0,"remaining":null,"status":"future"}]}]}`)
		case "session/options":
			return acp.SessionLifecycleResult{}
		default:
			return map[string]any{}
		}
	})
	ctx := t.Context()
	u := p.client.Unstable
	if _, err := u.QuotaStatus(ctx); err == nil {
		t.Fatal("quota lacked gate")
	}
	p.client.InitializeResult.AgentCapabilities.UnstableQuota = &acp.Capability{}
	r, err := u.QuotaStatus(ctx)
	if err != nil || r.Pools[0].Meters[0].Used == nil || r.Pools[0].Meters[0].Used.String() != "0" || r.Pools[0].Meters[0].Remaining != nil {
		t.Fatal(r, err)
	}
	if len(decodeMap(t, p.next(t, "quota/status").Params)) != 0 {
		t.Fatal("quota created a session")
	}
	copy := u.QuotaSnapshot()
	copy.Pools[0].PoolID = "changed"
	if u.QuotaSnapshot().Pools[0].PoolID != "pool" {
		t.Fatal("mutable quota snapshot")
	}
	p.client.InitializeResult.AgentCapabilities.SessionCapabilities.UnstableOptions = &acp.Capability{}
	if _, err = u.SessionOptions(ctx, acp.UnstableSessionOptionsParams{CWD: "/fixture"}); err != nil {
		t.Fatal(err)
	}
	m := decodeMap(t, p.next(t, "session/options").Params)
	if len(m) != 1 || len(m["cwd"]) == 0 {
		t.Fatal("options emitted unused fields", m)
	}
	select {
	case m := <-p.frames:
		t.Fatal("query sent side-effect RPC", m)
	default:
	}
}
func TestUnstableRewindOrdersHistoryAndInvalidates(t *testing.T) {
	h := &historyFixture{}
	p := newFeaturePeer(t, func(c *acp.Client) {
		c.Registry = acp.NewSessionRegistry(acp.RegistryLimits{})
		c.Capabilities.Session = &acp.ClientSessionCapabilities{UnstableCursors: &acp.Capability{}, UnstableRewind: &acp.Capability{}}
		acp.NewUnstableClient(c, h)
	}, func(p *featurePeer, m clientMessage) any {
		if m.Method == "session/rewind" {
			var v acp.UnstableRewindParams
			_ = json.Unmarshal(m.Params, &v)
			_ = p.notify("session/update", map[string]any{"sessionId": v.SessionID, "update": map[string]any{"sessionUpdate": "session_rewound", "cursorId": v.CursorID}})
		}
		return map[string]any{}
	})
	if err := p.client.Registry.RegisterRoot("root", "/fixture", nil); err != nil {
		t.Fatal(err)
	}
	applyUnstable(t, p.client, "root", `{"sessionUpdate":"cursor_update","cursorId":"target","capabilities":{"rewind":{}},"anchor":{"type":"agent_message","messageId":"kept","position":"after"}}`)
	applyUnstable(t, p.client, "root", `{"sessionUpdate":"cursor_update","cursorId":"deleted","capabilities":{"rewind":{}},"anchor":{"type":"agent_message","messageId":"removed","position":"before"}}`)
	applyUnstable(t, p.client, "root", `{"sessionUpdate":"cursor_update","cursorId":"retained","anchor":{"type":"agent_message","messageId":"kept","position":"before"}}`)
	if err := p.client.Unstable.Rewind(t.Context(), "root", "target"); err != nil {
		t.Fatal(err)
	}
	p.next(t, "session/rewind")
	if !reflect.DeepEqual(h.called, []string{"root:target"}) {
		t.Fatal(h.called)
	}
	cursors := p.client.Unstable.CursorSnapshot("root")
	if len(cursors) != 1 || cursors[0].CursorID != "retained" {
		t.Fatal(cursors)
	}
	if err := p.client.Unstable.Rewind(t.Context(), "root", "target"); err == nil {
		t.Fatal("invalidated cursor accepted")
	}
	if err := p.client.Unstable.Rewind(t.Context(), "other", "retained"); err == nil {
		t.Fatal("cross-session cursor accepted")
	}
	p.client.Unstable.ResetSession("root")
	if len(p.client.Unstable.CursorSnapshot("root")) != 0 {
		t.Fatal("reset retained cursors")
	}
}
func TestUnstableRewindMissingUpdateAndAgentInitiated(t *testing.T) {
	h := &historyFixture{}
	p := newFeaturePeer(t, func(c *acp.Client) {
		c.Registry = acp.NewSessionRegistry(acp.RegistryLimits{})
		c.Capabilities.Session = &acp.ClientSessionCapabilities{UnstableCursors: &acp.Capability{}, UnstableRewind: &acp.Capability{}}
		acp.NewUnstableClient(c, h)
	}, func(_ *featurePeer, _ clientMessage) any { return map[string]any{} })
	_ = p.client.Registry.RegisterRoot("root", "/fixture", nil)
	applyUnstable(t, p.client, "root", `{"sessionUpdate":"cursor_update","cursorId":"target","capabilities":{"rewind":{}},"anchor":{"type":"agent_message","messageId":"kept","position":"after"}}`)
	if err := p.client.Unstable.Rewind(t.Context(), "root", "target"); err == nil {
		t.Fatal("success without rewind update")
	}
	p.next(t, "session/rewind")
	applyUnstable(t, p.client, "root", `{"sessionUpdate":"cursor_update","cursorId":"target","capabilities":null}`)
	applyUnstable(t, p.client, "root", `{"sessionUpdate":"session_rewound","cursorId":"target"}`)
	if len(h.called) != 1 {
		t.Fatal("agent-initiated rewind not applied")
	}
}
func TestUnstableHistoryFailureDoesNotReportSuccess(t *testing.T) {
	h := &historyFixture{fail: true}
	p := newFeaturePeer(t, func(c *acp.Client) {
		c.Registry = acp.NewSessionRegistry(acp.RegistryLimits{})
		c.Capabilities.Session = &acp.ClientSessionCapabilities{UnstableCursors: &acp.Capability{}, UnstableRewind: &acp.Capability{}}
		acp.NewUnstableClient(c, h)
	}, func(p *featurePeer, m clientMessage) any {
		if m.Method == "session/rewind" {
			_ = p.notify("session/update", acp.SessionUpdate{SessionID: "root", Update: json.RawMessage(`{"sessionUpdate":"session_rewound","cursorId":"target"}`)})
		}
		return map[string]any{}
	})
	if err := p.client.Registry.RegisterRoot("root", "/fixture", nil); err != nil {
		t.Fatal(err)
	}
	applyUnstable(t, p.client, "root", `{"sessionUpdate":"cursor_update","cursorId":"target","capabilities":{"rewind":{}},"anchor":{"type":"agent_message","messageId":"kept","position":"after"}}`)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := p.client.Unstable.Rewind(ctx, "root", "target"); err == nil || strings.Contains(err.Error(), "private fixture") {
		t.Fatal("history failure lost or leaked", err)
	}
	p.next(t, "session/rewind")
	select {
	case <-p.client.Connection.Done():
	default:
		t.Fatal("failed ordered history update did not disconnect")
	}
}

func TestUnstableForkIsExplicitNewSession(t *testing.T) {
	p := newFeaturePeer(t, func(c *acp.Client) {
		c.Registry = acp.NewSessionRegistry(acp.RegistryLimits{})
		acp.NewUnstableClient(c, nil)
	}, func(_ *featurePeer, m clientMessage) any { return acp.NewSessionResult{SessionID: "forked"} })
	_ = p.client.Registry.RegisterRoot("root", "/fixture", nil)
	p.client.InitializeResult.AgentCapabilities.SessionCapabilities.UnstableFork = &acp.Capability{}
	r, err := p.client.Unstable.Fork(t.Context(), acp.UnstableForkParams{SessionID: "root", CWD: "/fixture"})
	if err != nil || r.SessionID != "forked" {
		t.Fatal(r, err)
	}
	m := decodeMap(t, p.next(t, "session/fork").Params)
	if len(m["cursorId"]) != 0 || len(m["mcpServers"]) != 0 {
		t.Fatal(m)
	}
	if _, err = p.client.Registry.Snapshot("forked"); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-p.frames:
		t.Fatal("fork sent implicit follow-up", m)
	default:
	}
}
