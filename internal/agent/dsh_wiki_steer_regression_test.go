package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestDSHWikiSteerReportsPreSendRejection(t *testing.T) {
	for _, rejectAt := range []int32{1, 2} {
		t.Run(string(rune('0'+rejectAt)), func(t *testing.T) {
			m := newDSHSteerFixture(t)
			r := m.f.runner(t)
			q, done, events := m.start(t, r)
			var checks atomic.Int32
			denied := errors.New("Wiki snapshot or access changed")
			id := NewSteerID()
			err := r.Steer(t.Context(), SteerRequest{ID: id, ChatID: q.ChatID, TurnID: q.TurnID, Prompt: `{"question":"follow-up","snapshot":{}}`, DSHWikiSnapshot: true,
				BeforeSend: func(_ context.Context) error {
					if checks.Add(1) == rejectAt {
						return denied
					}
					return nil
				}})
			if !errors.Is(err, denied) {
				t.Fatalf("pre-send rejection reported as admission: %v", err)
			}
			select {
			case request := <-m.steers:
				t.Fatalf("rejected input reached native RPC: %s", request)
			default:
			}
			r.mu.Lock()
			_, retained := r.chats[q.ChatID].run.inputs["spool-steer-"+id]
			r.mu.Unlock()
			if retained {
				t.Fatal("pre-send rejection retained a replayable ledger entry")
			}
			m.finish(q.NativeSessionID, false, false)
			select {
			case result := <-done:
				if result.err != nil {
					t.Fatal(result.err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("root turn did not complete after rejection")
			}
			for len(events) > 0 {
				if event := <-events; event.SteerID == id {
					t.Fatalf("rejected input emitted asynchronous settlement: %+v", event)
				}
			}
		})
	}
}

func TestDSHWikiSteerUsesBoundedSnapshotBudget(t *testing.T) {
	m := newDSHSteerFixture(t)
	r := m.f.runner(t)
	q, done, _ := m.start(t, r)
	body, err := json.Marshal(struct {
		Question string `json:"question"`
		Snapshot string `json:"snapshot"`
	}{strings.Repeat("<", 16000), strings.Repeat("s", 64<<10-2)})
	if err != nil {
		t.Fatal(err)
	}
	if len(body) <= chatmodel.MaxMessageBytes || len(body) > MaxDSHWikiSteerBytes {
		t.Fatalf("fixture does not exercise the Wiki-only budget: %d", len(body))
	}
	request := SteerRequest{ID: NewSteerID(), ChatID: q.ChatID, TurnID: q.TurnID, Prompt: string(body)}
	if err := r.Steer(t.Context(), request); err == nil || errors.Is(err, ErrSteerPending) {
		t.Fatalf("ordinary input bypassed its 128 KiB budget: %v", err)
	}
	request.DSHWikiSnapshot = true
	if err := r.Steer(t.Context(), request); err == nil || errors.Is(err, ErrSteerPending) {
		t.Fatalf("Wiki payload without a trusted guard was accepted: %v", err)
	}
	request.BeforeSend = func(context.Context) error { return nil }
	if err := r.Steer(t.Context(), request); !errors.Is(err, ErrSteerPending) {
		t.Fatalf("valid Wiki payload rejected: %v", err)
	}
	select {
	case <-m.steers:
	case <-time.After(5 * time.Second):
		t.Fatal("Wiki payload did not reach native RPC")
	}
	request.ID, request.Prompt = NewSteerID(), strings.Repeat("x", MaxDSHWikiSteerBytes+1)
	if err := r.Steer(t.Context(), request); err == nil || errors.Is(err, ErrSteerPending) {
		t.Fatalf("oversized Wiki payload accepted: %v", err)
	}
	m.finish(q.NativeSessionID, false, false)
	select {
	case result := <-done:
		if result.err != nil {
			t.Fatal(result.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Wiki turn did not complete")
	}
}

func TestDSHWikiActiveConfigReadsNativeSession(t *testing.T) {
	m := newDSHSteerFixture(t)
	var changed atomic.Bool
	m.f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/session/projections" || !changed.Load() {
			m.serve(w, request)
			return
		}
		body, _ := io.ReadAll(request.Body)
		var envelope struct {
			RPCID string `json:"rpcId"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil {
			t.Error(err)
		}
		value := map[string]any{"kind": "sequenced", "asOfSeq": 0, "values": map[string]any{
			"permissions":    map[string]any{"currentValue": "read-only"},
			"modelSelection": map[string]any{"next": map[string]any{"provider": "fixture", "model": "first", "reasoningEffort": "high"}},
		}}
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": envelope.RPCID, "result": map[string]any{"ok": true, "value": value}})
	})
	r := m.f.runner(t)
	q, done, _ := m.start(t, r)
	before := r.Snapshot(q.ChatID)
	changed.Store(true)
	state, err := r.ActiveConfig(t.Context(), q.ChatID, q.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]any{}
	for _, option := range state.ConfigOptions {
		values[option.ID] = option.CurrentValue
	}
	if state.NativeSessionID != q.NativeSessionID || values["permission"] != "read-only" || values["reasoning_effort"] != "high" {
		t.Fatalf("native configuration change was not observed: %+v", state)
	}
	cached, _ := json.Marshal(before.ConfigOptions)
	current, _ := json.Marshal(r.Snapshot(q.ChatID).ConfigOptions)
	if string(cached) != string(current) {
		t.Fatal("read-only verification rewrote the bound cached configuration")
	}
	if _, err := r.ActiveConfig(t.Context(), q.ChatID, "different-turn"); !errors.Is(err, ErrNoActiveTurn) {
		t.Fatalf("configuration read crossed the application turn: %v", err)
	}
	m.finish(q.NativeSessionID, false, false)
	select {
	case result := <-done:
		if result.err != nil {
			t.Fatal(result.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("root turn did not complete")
	}
}
