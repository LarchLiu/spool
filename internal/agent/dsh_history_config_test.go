package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"
)

func TestDSHHistoryConfigDeadlineIncludesHostAdmission(t *testing.T) {
	for _, catalog := range []bool{false, true} {
		t.Run(map[bool]string{false: "history", true: "catalog"}[catalog], func(t *testing.T) {
			r := NewDSHRunner()
			r.gate.Lock()
			var unlock sync.Once
			defer unlock.Do(r.gate.Unlock)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
			defer cancel()
			cwd := t.TempDir()
			result := make(chan error, 1)
			go func() {
				if catalog {
					_, err := r.ConfigCatalog(ctx, cwd)
					result <- err
				} else {
					_, err := r.HistoryConfig(ctx, AgentRequest{NativeSessionID: "native-history", WorkingDirectory: cwd})
					result <- err
				}
			}()
			select {
			case err := <-result:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal("host admission ignored deadline", err)
				}
			case <-time.After(time.Second):
				unlock.Do(r.gate.Unlock)
				<-result
				t.Fatal("metadata blocked behind another host operation")
			}
			if r.refs != 0 || r.host != nil {
				t.Fatal("canceled admission acquired native resources")
			}
		})
	}
}

func TestDSHHistoryConfigReadsOnlyMetadataAndPreservesRetiredValues(t *testing.T) {
	for _, failedCatalog := range []string{"", "models/catalog", "permissionPresets/catalog"} {
		t.Run(map[string]string{"": "healthy", "models/catalog": "models-unavailable", "permissionPresets/catalog": "permissions-unavailable"}[failedCatalog], func(t *testing.T) {
			f := newDSHFixture(t)
			original := f.server.Config.Handler
			var mu sync.Mutex
			calls := []string{}
			f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/connect" || r.URL.Path == "/api/remote.mux" {
					original.ServeHTTP(w, r)
					return
				}
				var envelope struct {
					RPCID  string `json:"rpcId"`
					Method string `json:"method"`
				}
				if json.NewDecoder(r.Body).Decode(&envelope) != nil {
					t.Error("invalid RPC envelope")
					return
				}
				mu.Lock()
				calls = append(calls, envelope.Method)
				mu.Unlock()
				if envelope.Method == failedCatalog {
					http.Error(w, "optional catalog unavailable", http.StatusServiceUnavailable)
					return
				}
				var value any
				switch envelope.Method {
				case "session/projections":
					value = map[string]any{"kind": "sequenced", "asOfSeq": 2, "values": map[string]any{"workingDirectory": f.cwd, "modelSelection": map[string]any{"lastUsed": dshSelection{Provider: "retired", Model: "old-model", ReasoningEffort: "ultra"}, "next": dshSelection{Provider: "fixture", Model: "second"}}, "permissions": map[string]any{"currentValue": "custom"}}}
				case "models/catalog":
					value = json.RawMessage(dshConfigRegressionCatalog)
				case "permissionPresets/catalog":
					value = map[string]any{"options": []any{map[string]any{"value": "read-only", "name": "Read only"}}, "defaultPreset": "read-only"}
				default:
					t.Error("configuration read requested body or native mutation", envelope.Method)
					http.Error(w, "transcript unavailable", 500)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": envelope.RPCID, "result": map[string]any{"ok": true, "value": value}})
			})
			r := f.runner(t)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			checks := 0
			options, err := r.HistoryConfig(ctx, AgentRequest{NativeSessionID: "native-retired", WorkingDirectory: f.cwd, BeforeTranscript: func(context.Context) error { checks++; return nil }})
			if err != nil {
				t.Fatal(err)
			}
			values := map[string]any{}
			for _, option := range options {
				values[option.ID] = option.CurrentValue
			}
			if values["model"] != dshModelID("retired", "old-model") || values["reasoning_effort"] != "ultra" || values["permission"] != "custom" || checks != 3 {
				t.Fatal("lost historical metadata", values, checks)
			}
			mu.Lock()
			defer mu.Unlock()
			for _, method := range calls {
				if method != "session/projections" && method != "models/catalog" && method != "permissionPresets/catalog" {
					t.Fatal("unexpected native request", calls)
				}
			}
			r.host.client.mu.Lock()
			active := len(r.host.client.streams)
			r.host.client.mu.Unlock()
			if active != 0 || r.refs != 0 {
				t.Fatal("metadata retained stream or host reference", active, r.refs)
			}
		})
	}
}

func TestDSHHistoryConfigRejectsUnverifiedSourceAndRevokedRead(t *testing.T) {
	for _, kind := range []string{"missing-sequence", "wrong-directory", "requires-migration", "revoked-after-read"} {
		t.Run(kind, func(t *testing.T) {
			f := newDSHFixture(t)
			original := f.server.Config.Handler
			f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/session/projections" {
					original.ServeHTTP(w, r)
					return
				}
				var envelope struct {
					RPCID string `json:"rpcId"`
				}
				_ = json.NewDecoder(r.Body).Decode(&envelope)
				value := map[string]any{"kind": "sequenced", "asOfSeq": 0, "values": map[string]any{"workingDirectory": f.cwd, "permissions": map[string]any{"currentValue": "read-only"}}}
				switch kind {
				case "missing-sequence":
					delete(value, "asOfSeq")
				case "wrong-directory":
					value["values"] = map[string]any{"workingDirectory": t.TempDir()}
				case "requires-migration":
					value["kind"] = "legacy"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": envelope.RPCID, "result": map[string]any{"ok": true, "value": value}})
			})
			r := f.runner(t)
			checks := 0
			options, err := r.HistoryConfig(t.Context(), AgentRequest{NativeSessionID: "native-unverified", WorkingDirectory: f.cwd, BeforeTranscript: func(context.Context) error {
				checks++
				if kind == "revoked-after-read" && checks == 3 {
					return errors.New("read revoked")
				}
				return nil
			}})
			if err == nil || len(options) != 0 {
				t.Fatal("unverified/revoked metadata returned", options, err)
			}
		})
	}
}
