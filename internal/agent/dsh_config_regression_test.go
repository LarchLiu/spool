package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	chatmodel "spool/internal/model"
)

const dshConfigRegressionCatalog = `{
  "default":{"provider":"fixture","model":"plain"},
  "groups":[
    {"id":"fixture","name":"Fixture","models":[
      {"id":"first","name":"First","reasoning":{"defaultEffort":"medium","efforts":[{"id":"medium","name":"Medium"},{"id":"high","name":"High"}]}},
      {"id":"second","name":"Second","reasoning":{"defaultEffort":"low","efforts":[{"id":"low","name":"Low"}]}},
      {"id":"plain","name":"Plain"}
    ]},
    {"id":"other","name":"Other","models":[
      {"id":"first","name":"Other first","reasoning":{"defaultEffort":"low","efforts":[{"id":"low","name":"Low"}]}}
    ]}
  ]
}`

// Reuse the transport fixture without changing its integration scenarios. The
// overrides publish different model schemas and the native session selection.
func newDSHConfigRegressionFixture(t *testing.T, current dshSelection) *dshFixture {
	t.Helper()
	f := newDSHFixture(t)
	original := f.server.Config.Handler
	f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var value any
		switch r.URL.Path {
		case "/api/models/catalog":
			value = json.RawMessage(dshConfigRegressionCatalog)
		case "/api/session/projections":
			value = map[string]any{"kind": "sequenced", "values": map[string]any{
				"permissions":    map[string]any{"currentValue": "workspace-write"},
				"modelSelection": map[string]any{"lastUsed": current},
			}}
		default:
			original.ServeHTTP(w, r)
			return
		}
		var envelope struct {
			RPCID   string `json:"rpcId"`
			Method  string `json:"method"`
			Payload struct {
				Args map[string]json.RawMessage `json:"args"`
			} `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&envelope); err != nil {
			t.Error(err)
			http.Error(w, "bad envelope", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.requests = append(f.requests, envelope.Method)
		f.args = append(f.args, envelope.Payload.Args)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": envelope.RPCID,
			"result": map[string]any{"ok": true, "value": value}})
	})
	return f
}

func dshConfigRegressionSettings(model, effort string) chatmodel.AgentConfigSettings {
	settings := chatmodel.AgentConfigSettings{}
	if model != "" {
		settings["model"], _ = json.Marshal(model)
	}
	if effort != "" {
		settings["reasoning_effort"], _ = json.Marshal(effort)
	}
	return settings
}

func dshConfigRegressionWrites(f *dshFixture) []map[string]json.RawMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	var writes []map[string]json.RawMessage
	for i, method := range f.requests {
		if method == "session/selectModel" || method == "permissionPresets/set" {
			var request map[string]json.RawMessage
			_ = json.Unmarshal(f.args[i]["request"], &request)
			writes = append(writes, request)
		}
	}
	return writes
}

func TestDSHConfigRegressionReconcilesInheritedEffort(t *testing.T) {
	for _, model := range []string{"second", "plain"} {
		t.Run(model, func(t *testing.T) {
			f := newDSHConfigRegressionFixture(t, dshSelection{Provider: "fixture", Model: "first", ReasoningEffort: "high"})
			defaults := dshConfigRegressionSettings(dshModelID("fixture", "first"), "high")
			explicit := dshConfigRegressionSettings(dshModelID("fixture", model), "")
			var reconciled []string
			options, err := dshConfigureSession(t.Context(), f.client(t), "native-config", AgentRequest{
				ConfigDefaults: defaults, ConfigOptions: explicit, prepareOnly: true,
				ReconcileConfig: func(_ context.Context, invalid []string) error {
					reconciled = append([]string{}, invalid...)
					if len(dshConfigRegressionWrites(f)) != 1 {
						t.Error("reconciled before native configuration succeeded")
					}
					return nil
				},
			})
			if err != nil || !reflect.DeepEqual(reconciled, []string{"reasoning_effort"}) {
				t.Fatalf("options=%+v invalid=%v err=%v", options, reconciled, err)
			}
			writes := dshConfigRegressionWrites(f)
			if len(writes) != 1 || string(writes[0]["model"]) != `"`+model+`"` || writes[0]["reasoningEffort"] != nil {
				t.Fatalf("writes=%v", writes)
			}
			if string(defaults["reasoning_effort"]) != `"high"` || len(explicit) != 1 {
				t.Fatal("configuration mutated caller settings")
			}
		})
	}
}

func TestDSHConfigRegressionRejectsExplicitInvalidEffortBeforeWrites(t *testing.T) {
	for _, raw := range []string{`"high"`, `"missing"`, `false`, `null`} {
		t.Run(raw, func(t *testing.T) {
			f := newDSHConfigRegressionFixture(t, dshSelection{Provider: "fixture", Model: "first", ReasoningEffort: "high"})
			settings := dshConfigRegressionSettings(dshModelID("fixture", "second"), "")
			settings["reasoning_effort"] = json.RawMessage(raw)
			settings["permission"] = json.RawMessage(`"read-only"`)
			_, err := dshConfigureSession(t.Context(), f.client(t), "native-config", AgentRequest{
				ConfigDefaults: dshConfigRegressionSettings(dshModelID("fixture", "first"), "high"),
				ConfigOptions:  settings, prepareOnly: true,
				ReconcileConfig: func(context.Context, []string) error {
					t.Error("invalid explicit setting was reconciled")
					return nil
				},
			})
			if err == nil || len(dshConfigRegressionWrites(f)) != 0 {
				t.Fatalf("writes=%v err=%v", dshConfigRegressionWrites(f), err)
			}
		})
	}
}

func TestDSHConfigRegressionTemporaryModelPreservesSavedEffort(t *testing.T) {
	for _, savedModel := range []string{"", dshModelID("fixture", "first"), dshModelID("fixture", "second")} {
		t.Run(savedModel, func(t *testing.T) {
			f := newDSHConfigRegressionFixture(t, dshSelection{Provider: "fixture", Model: "first", ReasoningEffort: "high"})
			var reconciled []string
			_, err := dshConfigureSession(t.Context(), f.client(t), "native-config", AgentRequest{
				ConfigDefaults: dshConfigRegressionSettings(savedModel, "high"),
				ConfigOptions:  dshConfigRegressionSettings(dshModelID("fixture", "plain"), ""),
				ReconcileConfig: func(_ context.Context, invalid []string) error {
					reconciled = invalid
					return nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			wantInvalid := savedModel == dshModelID("fixture", "second")
			if (len(reconciled) != 0) != wantInvalid {
				t.Fatalf("invalid=%v want invalid=%v", reconciled, wantInvalid)
			}
		})
	}
}

func TestDSHConfigRegressionKeepsNativeEffortForUnchangedModel(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(map[bool]string{false: "inherited", true: "explicit"}[explicit], func(t *testing.T) {
			f := newDSHConfigRegressionFixture(t, dshSelection{Provider: "fixture", Model: "first", ReasoningEffort: "high"})
			request := AgentRequest{}
			settings := dshConfigRegressionSettings(dshModelID("fixture", "first"), "")
			if explicit {
				request.ConfigOptions = settings
			} else {
				request.ConfigDefaults = settings
			}
			options, err := dshConfigureSession(t.Context(), f.client(t), "native-config", request)
			if err != nil || len(dshConfigRegressionWrites(f)) != 0 || options[1].CurrentValue != "high" {
				t.Fatalf("options=%+v writes=%v err=%v", options, dshConfigRegressionWrites(f), err)
			}
		})
	}
}

func TestDSHConfigRegressionModelChangeAndExplicitDefaultResetEffort(t *testing.T) {
	for _, target := range []dshSelection{{Provider: "fixture", Model: "second"}, {Provider: "other", Model: "first"}, {Provider: "fixture", Model: "first"}} {
		t.Run(target.Provider+"/"+target.Model, func(t *testing.T) {
			f := newDSHConfigRegressionFixture(t, dshSelection{Provider: "fixture", Model: "first", ReasoningEffort: "high"})
			settings := dshConfigRegressionSettings(dshModelID(target.Provider, target.Model), "")
			if target.Provider == "fixture" && target.Model == "first" {
				settings["reasoning_effort"] = json.RawMessage(`""`)
			}
			_, err := dshConfigureSession(t.Context(), f.client(t), "native-config", AgentRequest{ConfigOptions: settings})
			writes := dshConfigRegressionWrites(f)
			if err != nil || len(writes) != 1 || writes[0]["reasoningEffort"] != nil {
				t.Fatalf("writes=%v err=%v", writes, err)
			}
		})
	}
}

func TestDSHConfigRegressionReconciliationRequiresAdmission(t *testing.T) {
	f := newDSHConfigRegressionFixture(t, dshSelection{Provider: "fixture", Model: "first"})
	denied := errors.New("admission denied")
	_, err := dshConfigureSession(t.Context(), f.client(t), "native-config", AgentRequest{
		ConfigDefaults: dshConfigRegressionSettings(dshModelID("fixture", "first"), "high"),
		ConfigOptions:  dshConfigRegressionSettings(dshModelID("fixture", "plain"), ""), prepareOnly: true,
		BeforeTranscript: func(context.Context) error { return denied },
		ReconcileConfig: func(context.Context, []string) error {
			t.Error("reconciled after failed admission")
			return nil
		},
	})
	if !errors.Is(err, denied) {
		t.Fatalf("err=%v", err)
	}
}

func TestDSHConfigRegressionCatalogUsesDraftModel(t *testing.T) {
	for _, model := range []string{"", "first", "second", "plain"} {
		t.Run(model, func(t *testing.T) {
			f := newDSHConfigRegressionFixture(t, dshSelection{})
			r := f.runner(t)
			var settings chatmodel.AgentConfigSettings
			if model != "" {
				settings = dshConfigRegressionSettings(dshModelID("fixture", model), "high")
			}
			options, err := r.ConfigCatalog(t.Context(), f.cwd, settings)
			if err != nil {
				t.Fatal(err)
			}
			var efforts []string
			for _, option := range options {
				if option.CurrentValue != nil {
					t.Fatalf("candidate catalog published confirmed value: %+v", option)
				}
				if option.ID == "reasoning_effort" {
					for _, choice := range option.Options {
						efforts = append(efforts, choice.Value)
					}
				}
			}
			var want []string
			if model == "first" {
				want = []string{"", "medium", "high"}
			} else if model == "second" {
				want = []string{"", "low"}
			}
			if !reflect.DeepEqual(efforts, want) || len(dshConfigRegressionWrites(f)) != 0 {
				t.Fatalf("efforts=%v want=%v writes=%v", efforts, want, dshConfigRegressionWrites(f))
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, method := range f.requests {
				if strings.HasPrefix(method, "session/") {
					t.Fatalf("candidate catalog touched native session: %s", method)
				}
			}
		})
	}
}

func TestDSHConfigRegressionVerifiedDefaultStaysInternal(t *testing.T) {
	for _, preset := range []string{"read-only", "workspace-write", "", "missing", "custom", "auto"} {
		t.Run(preset, func(t *testing.T) {
			f := newDSHConfigRegressionFixture(t, dshSelection{})
			original := f.server.Config.Handler
			f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				if request.URL.Path != "/api/permissionPresets/catalog" {
					original.ServeHTTP(w, request)
					return
				}
				var envelope struct {
					RPCID string `json:"rpcId"`
				}
				if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
					t.Error(err)
					return
				}
				value := map[string]any{"defaultPreset": preset, "options": []any{
					map[string]any{"value": "read-only", "name": "Read"}, map[string]any{"value": "workspace-write", "name": "Write"},
					map[string]any{"value": "custom", "name": "Custom"}, map[string]any{"value": "auto", "name": "Auto"},
				}}
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": envelope.RPCID, "result": map[string]any{"ok": true, "value": value}})
			})
			r := &Runner{DSH: f.runner(t)}
			settings := dshConfigRegressionSettings(dshModelID("fixture", "second"), "high")
			options, permission, err := r.DSHConfigCatalogWithDefaults(t.Context(), f.cwd, settings)
			want := ""
			if preset == "read-only" || preset == "workspace-write" {
				want = preset
			}
			if err != nil || permission != want {
				t.Fatalf("permission=%q want=%q err=%v", permission, want, err)
			}
			public, err := r.DSHConfigCatalog(t.Context(), f.cwd, settings)
			if err != nil || !reflect.DeepEqual(public, options) {
				t.Fatalf("public catalog diverged: %+v %v", public, err)
			}
			for _, option := range public {
				if option.CurrentValue != nil {
					t.Fatalf("native default leaked into public current value: %+v", option)
				}
			}
			if len(dshConfigRegressionWrites(f)) != 0 {
				t.Fatal("catalog changed native settings")
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, method := range f.requests {
				if strings.HasPrefix(method, "session/") {
					t.Fatalf("catalog touched native session: %s", method)
				}
			}
		})
	}
}

func TestDSHConfigRegressionCatalogRejectsInvalidModel(t *testing.T) {
	f := newDSHConfigRegressionFixture(t, dshSelection{})
	r := f.runner(t)
	for _, raw := range []string{`"missing"`, `false`, `null`} {
		if _, err := r.ConfigCatalog(t.Context(), f.cwd, chatmodel.AgentConfigSettings{"model": json.RawMessage(raw)}); err == nil {
			t.Errorf("accepted invalid model %s", raw)
		}
	}
}

func TestDSHConfigRegressionReconciliationRequiresNativeSuccess(t *testing.T) {
	f := newDSHConfigRegressionFixture(t, dshSelection{Provider: "fixture", Model: "first"})
	original := f.server.Config.Handler
	f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/session/selectModel" {
			http.Error(w, "selection rejected", http.StatusConflict)
			return
		}
		original.ServeHTTP(w, r)
	})
	_, err := dshConfigureSession(t.Context(), f.client(t), "native-config", AgentRequest{
		ConfigDefaults: dshConfigRegressionSettings(dshModelID("fixture", "first"), "high"),
		ConfigOptions:  dshConfigRegressionSettings(dshModelID("fixture", "plain"), ""), prepareOnly: true,
		ReconcileConfig: func(context.Context, []string) error {
			t.Error("reconciled after failed native selection")
			return nil
		},
	})
	if err == nil {
		t.Fatal("native configuration failure was ignored")
	}
}

func TestDSHConfigRegressionExplicitEmptyClearsSavedOverride(t *testing.T) {
	f := newDSHConfigRegressionFixture(t, dshSelection{Provider: "fixture", Model: "first", ReasoningEffort: "high"})
	options, err := dshConfigureSession(t.Context(), f.client(t), "native-config", AgentRequest{
		ConfigDefaults: dshConfigRegressionSettings(dshModelID("fixture", "second"), "low"),
		ConfigOptions:  chatmodel.AgentConfigSettings{},
	})
	if err != nil || len(dshConfigRegressionWrites(f)) != 0 || options[1].CurrentValue != "high" {
		t.Fatalf("options=%+v writes=%v err=%v", options, dshConfigRegressionWrites(f), err)
	}
}

type dshConfigRegressionRoundTrip func(*http.Request) (*http.Response, error)

func (f dshConfigRegressionRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestDSHConfigRegressionHistoryRejectsInvalidPages(t *testing.T) {
	record := func(seq int64) dshRecord { return dshTestRecord(seq, "turn/start", `{"turn":0}`) }
	for _, test := range []struct {
		name    string
		cursor  int64
		opening []dshRecord
		page    []dshRecord
		more    bool
		want    string
	}{
		{name: "empty-page", cursor: 3, opening: []dshRecord{record(3)}, want: "did not advance"},
		{name: "overlap", cursor: 3, opening: []dshRecord{record(3)}, page: []dshRecord{record(3)}, want: "did not advance"},
		{name: "out-of-order", cursor: 3, opening: []dshRecord{record(3)}, page: []dshRecord{record(2), record(1)}, want: "did not advance"},
		{name: "duplicate", cursor: 3, opening: []dshRecord{record(3)}, page: []dshRecord{record(1), record(1)}, want: "did not advance"},
		{name: "negative", cursor: 3, opening: []dshRecord{record(3)}, page: []dshRecord{record(-1)}, want: "did not advance"},
		{name: "newer-than-snapshot", cursor: 3, opening: []dshRecord{record(4)}, want: "did not advance"},
		{name: "invalid-cursor", cursor: -2, want: "cursor is invalid"},
		{name: "unsafe-cursor", cursor: dshMaxSafeInteger + 1, want: "cursor is invalid"},
		{name: "no-starting-record", cursor: 3, want: "limit exceeded"},
		{name: "opening-limit", cursor: 100000, opening: make([]dshRecord, 100001), want: "limit exceeded"},
		{name: "page-limit", cursor: 3, opening: []dshRecord{record(3)}, page: make([]dshRecord, 100000), want: "limit exceeded"},
		{name: "no-progress-after-earliest", cursor: 3, opening: []dshRecord{record(3)}, page: []dshRecord{record(0)}, more: true, want: "did not advance"},
	} {
		t.Run(test.name, func(t *testing.T) {
			origin, _ := url.Parse("http://127.0.0.1")
			calls := 0
			c := &dshClient{ctx: t.Context(), origin: origin, http: &http.Client{Transport: dshConfigRegressionRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				var envelope struct {
					RPCID string `json:"rpcId"`
				}
				if err := json.NewDecoder(r.Body).Decode(&envelope); err != nil {
					return nil, err
				}
				page := test.page
				if calls > 1 {
					page = nil
				}
				body, err := json.Marshal(map[string]any{"type": "server-response", "rpcId": envelope.RPCID,
					"result": map[string]any{"ok": true, "value": map[string]any{"records": page, "hasMore": test.more}}})
				if err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
			})}}
			_, err := dshHistoryRecords(t.Context(), c, "native-history", dshFollowFrame{Cursor: test.cursor, Records: test.opening, HasMore: true})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("err=%v want %s", err, test.want)
			}
		})
	}
}

func TestDSHConfigRegressionHistoryAcceptsEmptySnapshot(t *testing.T) {
	c := &dshClient{ctx: t.Context()}
	records, err := dshHistoryRecords(t.Context(), c, "native-empty", dshFollowFrame{Cursor: -1})
	if err != nil || len(records) != 0 {
		t.Fatalf("empty records=%v err=%v", records, err)
	}
}

func TestDSHConfigRegressionHistoryClosesFollowBeforeFixedPages(t *testing.T) {
	f := newDSHFixture(t)
	id := "native-history"
	all := []dshRecord{
		dshTestRecord(0, "turn/start", `{"turn":0}`),
		dshTestRecord(1, "user/message", `{"id":"input","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"hello"}]}`),
		dshTestRecord(2, "assistant/message", `{"turn":0,"step":0,"message":{"id":"answer","role":"assistant","content":[{"type":"text","text":"done"}]}}`),
		dshTestRecord(3, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`),
	}
	cancelled := make(chan struct{})
	var closeCancelled sync.Once
	var pages atomic.Int32
	original := f.server.Config.Handler
	f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/models/catalog" || r.URL.Path == "/api/permissionPresets/catalog" {
			t.Error("body history requested optional catalog")
			http.Error(w, "optional catalog unavailable", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/api/session/projections" {
			var envelope struct {
				RPCID string `json:"rpcId"`
			}
			if err := json.NewDecoder(r.Body).Decode(&envelope); err != nil {
				t.Error(err)
				return
			}
			projection := map[string]any{"kind": "sequenced", "asOfSeq": 3, "values": map[string]any{
				"permissions": map[string]any{"currentValue": "read-only"},
				"modelSelection": map[string]any{
					"lastUsed": dshSelection{Provider: "fixture", Model: "first", ReasoningEffort: "high"},
					"next":     dshSelection{Provider: "fixture", Model: "second"},
				},
			}}
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": envelope.RPCID,
				"result": map[string]any{"ok": true, "value": projection}})
			return
		}
		if r.URL.Path == "/api/remote.mux" {
			socket, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			f.mu.Lock()
			f.sockets = append(f.sockets, socket)
			f.mu.Unlock()
			defer socket.CloseNow()
			for {
				_, body, err := socket.Read(r.Context())
				if err != nil {
					return
				}
				var frame struct{ Type, StreamID string }
				if json.Unmarshal(body, &frame) != nil {
					return
				}
				if frame.Type == "cancel" {
					closeCancelled.Do(func() { close(cancelled) })
				} else if frame.Type == "open" {
					f.send(dshFixtureStream{socket: socket, id: frame.StreamID}, dshFollowFrame{
						Type: "snapshot", Header: dshHeader{ID: id, Version: 4, CWD: f.cwd},
						Cursor: 3, Records: all[2:], HasMore: true,
					})
				}
			}
		}
		if r.URL.Path != "/api/session/events" {
			original.ServeHTTP(w, r)
			return
		}
		var envelope struct {
			RPCID   string `json:"rpcId"`
			Payload struct {
				Args struct {
					Request struct {
						ThroughSeq int64 `json:"throughSeq"`
						BeforeSeq  int64 `json:"beforeSeq"`
					} `json:"request"`
				} `json:"args"`
			} `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&envelope); err != nil {
			t.Error(err)
			return
		}
		// HTTP and the mux can arrive in either order; cancellation must already
		// have been sent and must not depend on finishing this page request.
		select {
		case <-cancelled:
		case <-time.After(3 * time.Second):
			t.Error("history follow remained active while fetching a page")
			http.Error(w, "follow still active", http.StatusConflict)
			return
		}
		page := pages.Add(1) - 1
		if page > 1 {
			t.Error("unexpected extra history page")
			http.Error(w, "extra page", http.StatusBadRequest)
			return
		}
		if envelope.Payload.Args.Request.ThroughSeq != 3 || envelope.Payload.Args.Request.BeforeSeq != int64(2-page) {
			t.Errorf("page %d request=%+v", page, envelope.Payload.Args.Request)
		}
		index := 1 - int(page)
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": envelope.RPCID,
			"result": map[string]any{"ok": true, "value": map[string]any{"records": all[index : index+1], "hasMore": index > 0}}})
	})
	c := f.client(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	history, err := dshHistory(ctx, c, id)
	if err != nil || history.Status != "available" || len(history.Turns) != 1 || len(history.Parts) != 2 || pages.Load() != 2 {
		t.Fatalf("history=%+v pages=%d err=%v", history, pages.Load(), err)
	}
	c.mu.Lock()
	active := len(c.streams)
	c.mu.Unlock()
	if active != 0 {
		t.Fatalf("history left %d streams active", active)
	}
	values := map[string]any{}
	for _, option := range history.ConfigOptions {
		values[option.ID] = option.CurrentValue
	}
	if values["model"] != dshModelID("fixture", "first") || values["reasoning_effort"] != "high" || values["permission"] != "read-only" {
		t.Fatalf("history used next/default configuration: %v", values)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, method := range f.requests {
		if method == "session/selectModel" || method == "permissionPresets/set" || method == "session/create" || method == "session/prompt" {
			t.Fatalf("history wrote native configuration: %s", method)
		}
	}
}

func TestDSHHistoryConfigurationDoesNotInventDefaults(t *testing.T) {
	var models dshCatalog
	if err := json.Unmarshal([]byte(dshConfigRegressionCatalog), &models); err != nil {
		t.Fatal(err)
	}
	var projection dshProjection
	projection.Values.ModelSelection.Next = &dshSelection{Provider: "fixture", Model: "second", ReasoningEffort: "low"}
	if options := dshHistoryConfigOptions(models, dshPermissionCatalog{}, projection); len(options) != 0 {
		t.Fatalf("missing historical values became current defaults: %+v", options)
	}
	projection.Values.ModelSelection.LastUsed = &dshSelection{Provider: "fixture", Model: "first"}
	options := dshHistoryConfigOptions(models, dshPermissionCatalog{}, projection)
	if len(options) != 2 || options[0].CurrentValue != dshModelID("fixture", "first") || options[1].CurrentValue != "" {
		t.Fatalf("missing historical effort became today's default: %+v", options)
	}
}
