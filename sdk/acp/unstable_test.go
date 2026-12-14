package acp_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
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
func TestUnstableRewindMissingUpdateRejectsUnsolicited(t *testing.T) {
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
	before := p.client.Unstable.CursorSnapshot("root")
	request := acp.Request{Method: "session/update", Params: json.RawMessage(`{"sessionId":"root","update":{"sessionUpdate":"session_rewound","cursorId":"target"}}`)}
	if err := p.client.HandleNotification(t.Context(), request); err == nil {
		t.Fatal("accepted unsolicited rewind after pending request ended")
	}
	if len(h.called) != 0 || !reflect.DeepEqual(before, p.client.Unstable.CursorSnapshot("root")) {
		t.Fatal("unsolicited rewind changed local history or cursors")
	}
}
func TestUnstableRewindRequiresPendingLiveCursor(t *testing.T) {
	for _, condition := range []string{"unsolicited", "wrong-cursor", "wrong-session", "cleared-capabilities", "revoked-rewind", "missing-anchor", "replay", "closed", "disconnected", "cancelled"} {
		t.Run(condition, func(t *testing.T) {
			h := &historyFixture{}
			client := &acp.Client{Registry: acp.NewSessionRegistry(acp.RegistryLimits{})}
			client.Capabilities.Session = &acp.ClientSessionCapabilities{UnstableCursors: &acp.Capability{}, UnstableRewind: &acp.Capability{}}
			unstable := acp.NewUnstableClient(client, h)
			for _, session := range []string{"root", "other"} {
				if err := client.Registry.RegisterRoot(session, "/fixture", nil); err != nil {
					t.Fatal(err)
				}
				applyUnstable(t, client, session, `{"sessionUpdate":"cursor_update","cursorId":"target","capabilities":{"rewind":{}},"anchor":{"type":"agent_message","messageId":"kept","position":"after"}}`)
			}
			applyUnstable(t, client, "root", `{"sessionUpdate":"cursor_update","cursorId":"other-cursor","capabilities":{"rewind":{}},"anchor":{"type":"agent_message","messageId":"removed","position":"after"}}`)
			p := newRegressionPeer(t, client, acp.Handler{}, acp.Limits{})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			returned := make(chan error, 1)
			var pending clientMessage
			if condition != "unsolicited" {
				go func() { returned <- unstable.Rewind(ctx, "root", "target") }()
				pending = p.next(t, "session/rewind")
			}
			session, cursor := "root", "target"
			switch condition {
			case "wrong-cursor":
				cursor = "other-cursor"
			case "wrong-session":
				session = "other"
			case "cleared-capabilities":
				applyUnstable(t, client, "root", `{"sessionUpdate":"cursor_update","cursorId":"target","capabilities":null}`)
			case "revoked-rewind":
				applyUnstable(t, client, "root", `{"sessionUpdate":"cursor_update","cursorId":"target","capabilities":{"fork":{}}}`)
			case "missing-anchor":
				applyUnstable(t, client, "root", `{"sessionUpdate":"cursor_update","cursorId":"target","anchor":null}`)
			case "replay":
				if err := client.Registry.BeginReplay("root"); err != nil {
					t.Fatal(err)
				}
			case "closed":
				if err := client.Registry.MarkClosed("root"); err != nil {
					t.Fatal(err)
				}
			case "disconnected":
				client.Registry.Disconnect()
			case "cancelled":
				cancel()
				if err := regressionReceive(t, returned); !errors.Is(err, context.Canceled) {
					t.Fatal("rewind did not cancel", err)
				}
			}
			cursorSnapshot := func() []acp.UnstableCursor {
				cursors := unstable.CursorSnapshot(session)
				slices.SortFunc(cursors, func(a, b acp.UnstableCursor) int { return strings.Compare(a.CursorID, b.CursorID) })
				return cursors
			}
			before := cursorSnapshot()
			registryBefore, err := client.Registry.Snapshot(session)
			if err != nil {
				t.Fatal(err)
			}
			params, err := json.Marshal(acp.SessionUpdate{SessionID: session, Update: json.RawMessage(`{"sessionUpdate":"session_rewound","cursorId":"` + cursor + `"}`)})
			if err != nil {
				t.Fatal(err)
			}
			if err := client.HandleNotification(t.Context(), acp.Request{Method: "session/update", Params: params}); err == nil {
				t.Fatal("accepted rewind without pending/live rewind capability")
			}
			h.mu.Lock()
			calls := len(h.called)
			h.mu.Unlock()
			registryAfter, err := client.Registry.Snapshot(session)
			if err != nil || calls != 0 || !reflect.DeepEqual(before, cursorSnapshot()) || !reflect.DeepEqual(registryBefore, registryAfter) {
				t.Fatal("rejected rewind mutated history, cursors or registry", calls, err)
			}
			if condition != "unsolicited" && condition != "cancelled" {
				p.reply(t, pending, struct{}{}, nil)
				if err := regressionReceive(t, returned); err == nil {
					t.Fatal("rejected rewind update satisfied pending request")
				}
			}
		})
	}
}

func TestUnstableReplayedRewindDoesNotApplyHistory(t *testing.T) {
	for _, method := range []string{"session/load", "session/resume"} {
		t.Run(method, func(t *testing.T) {
			h := &historyFixture{}
			client := &acp.Client{Registry: acp.NewSessionRegistry(acp.RegistryLimits{})}
			client.Capabilities.Session = &acp.ClientSessionCapabilities{UnstableCursors: &acp.Capability{}, UnstableRewind: &acp.Capability{}}
			client.InitializeResult.AgentCapabilities.LoadSession = true
			client.InitializeResult.AgentCapabilities.SessionCapabilities.Resume = &acp.Capability{}
			unstable := acp.NewUnstableClient(client, h)
			if err := client.Registry.RegisterRoot(clientSessionID, "/fixture", nil); err != nil {
				t.Fatal(err)
			}
			p := newRegressionPeer(t, client, acp.Handler{}, acp.Limits{})
			returned := make(chan error, 1)
			go func() { returned <- callMCPSession(t.Context(), client, method, nil) }()
			p.next(t, method)
			p.notify(t, "session/update", acp.SessionUpdate{SessionID: clientSessionID, Update: json.RawMessage(`{"sessionUpdate":"cursor_update","cursorId":"target","capabilities":{"rewind":{}},"anchor":{"type":"agent_message","messageId":"kept","position":"after"}}`)})
			p.notify(t, "session/update", acp.SessionUpdate{SessionID: clientSessionID, Update: json.RawMessage(`{"sessionUpdate":"session_rewound","cursorId":"target"}`)})
			if err := regressionReceive(t, returned); err == nil {
				t.Fatal("replayed rewind did not fail lifecycle")
			}
			h.mu.Lock()
			calls := len(h.called)
			h.mu.Unlock()
			cursors := unstable.CursorSnapshot(clientSessionID)
			if calls != 0 || len(cursors) != 1 || cursors[0].Capabilities != nil || cursors[0].Anchor == nil {
				t.Fatal("replayed rewind changed history or removed replayed descriptor", calls, cursors)
			}
		})
	}
}

func TestUnstableDuplicateRewindDoesNotApplyTwice(t *testing.T) {
	h := &historyFixture{}
	client := &acp.Client{Registry: acp.NewSessionRegistry(acp.RegistryLimits{})}
	client.Capabilities.Session = &acp.ClientSessionCapabilities{UnstableCursors: &acp.Capability{}, UnstableRewind: &acp.Capability{}}
	unstable := acp.NewUnstableClient(client, h)
	if err := client.Registry.RegisterRoot("root", "/fixture", nil); err != nil {
		t.Fatal(err)
	}
	grant := `{"sessionUpdate":"cursor_update","cursorId":"target","capabilities":{"rewind":{}},"anchor":{"type":"agent_message","messageId":"kept","position":"after"}}`
	applyUnstable(t, client, "root", grant)
	p := newRegressionPeer(t, client, acp.Handler{}, acp.Limits{})
	returned := make(chan error, 1)
	go func() { returned <- unstable.Rewind(t.Context(), "root", "target") }()
	pending := p.next(t, "session/rewind")
	applyUnstable(t, client, "root", `{"sessionUpdate":"session_rewound","cursorId":"target"}`)
	applyUnstable(t, client, "root", grant)
	request := acp.Request{Method: "session/update", Params: json.RawMessage(`{"sessionId":"root","update":{"sessionUpdate":"session_rewound","cursorId":"target"}}`)}
	if err := client.HandleNotification(t.Context(), request); err == nil {
		t.Fatal("accepted duplicate rewind update with renewed cursor")
	}
	p.reply(t, pending, struct{}{}, nil)
	if err := regressionReceive(t, returned); err != nil {
		t.Fatal("original applied rewind failed", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.called) != 1 || len(unstable.CursorSnapshot("root")) != 1 {
		t.Fatal("duplicate rewind applied history twice or removed renewed cursor", h.called)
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

func TestUnstableForkPreservesExtensionMetadata(t *testing.T) {
	p := newFeaturePeer(t, func(c *acp.Client) { acp.NewUnstableClient(c, nil) }, func(_ *featurePeer, m clientMessage) any { return acp.NewSessionResult{SessionID: "forked"} })
	p.client.InitializeResult.AgentCapabilities.SessionCapabilities.UnstableFork = &acp.Capability{}
	meta := json.RawMessage(`{"jetbrains":{"air":{"fork":{"version":1,"messageId":"step-7"}}}}`)
	if _, err := p.client.Unstable.Fork(t.Context(), acp.UnstableForkParams{SessionID: "root", CWD: "/fixture", Meta: meta}); err != nil {
		t.Fatal(err)
	}
	frame := decodeMap(t, p.next(t, "session/fork").Params)
	var got any
	if json.Unmarshal(frame["_meta"], &got) != nil {
		t.Fatal(frame)
	}
	var want any
	_ = json.Unmarshal(meta, &want)
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	if _, ok := frame["cursorId"]; ok {
		t.Fatal("metadata manufactured a cursor")
	}
}
