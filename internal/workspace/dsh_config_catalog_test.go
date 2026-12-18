package workspace

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type draftDSHRunner struct {
	workspaceDSHRunner
	catalogDraft chatmodel.AgentConfigSettings
	prepared     agent.AgentRequest
	invalid      []string
}

func (r *draftDSHRunner) DSHConfigCatalog(_ context.Context, _ string, settings ...chatmodel.AgentConfigSettings) ([]chatmodel.AgentConfigOption, error) {
	model := "alpha"
	if len(settings) > 0 {
		r.catalogDraft = settings[0]
		if raw := settings[0]["model"]; raw != nil {
			_ = json.Unmarshal(raw, &model)
		}
	}
	options := []chatmodel.AgentConfigOption{{ID: "model", Name: "Model", Category: "model", Type: "select", CurrentValue: model,
		Options: []chatmodel.AgentConfigChoice{{Value: "alpha", Name: "Alpha"}, {Value: "beta", Name: "Beta"}, {Value: "plain", Name: "Plain"}}}}
	if model != "plain" {
		options = append(options, chatmodel.AgentConfigOption{ID: "reasoning_effort", Name: "Reasoning", Category: "thought_level", Type: "select", CurrentValue: model + "-effort",
			Options: []chatmodel.AgentConfigChoice{{Value: "", Name: "Default"}, {Value: model + "-effort", Name: model + " reasoning"}}})
	}
	return options, nil
}

func (r *draftDSHRunner) DSHConfigure(ctx context.Context, request agent.AgentRequest) (*chatmodel.AgentState, error) {
	r.prepared = request
	if request.ReconcileConfig != nil {
		callback := request.ReconcileConfig
		request.ReconcileConfig = func(ctx context.Context, _ []string) error { return callback(ctx, r.invalid) }
	}
	return r.workspaceDSHRunner.DSHConfigure(ctx, request)
}

func TestDSHCatalogDraftModelKeepsSourceScopeAndDoesNotPrepare(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	runner := &draftDSHRunner{}
	app := NewApp(s, runner, "", "")
	t.Cleanup(func() { app.Close() })
	cookie, _ := loginRequest(t, app, "dsh-owner")
	path := "/api/agents/config?project_id=" + chat.ProjectID + "&backend=" + string(chat.Backend)
	get := func(suffix string, status int) agentConfigCatalog {
		t.Helper()
		r := localRequest("GET", path+suffix, nil)
		r.AddCookie(cookie)
		r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var result agentConfigCatalog
		if status == 200 && json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal(w.Body.String())
		}
		return result
	}
	first := get("", 200)
	for _, model := range []string{"beta", "plain"} {
		encoded, _ := json.Marshal(chatmodel.AgentConfigSettings{"model": json.RawMessage(`"` + model + `"`), "reasoning_effort": json.RawMessage(`"obsolete"`)})
		catalog := get("&config_options="+url.QueryEscape(string(encoded)), 200)
		if catalog.Scope != first.Scope || catalog.Source != "candidate" || catalog.ConfigOptions[0].CurrentValue != nil {
			t.Fatalf("draft changed source identity: %+v", catalog)
		}
		if model == "beta" && catalog.ConfigOptions[1].Options[1].Value != "beta-effort" {
			t.Fatal(catalog)
		}
		if model == "plain" && len(catalog.ConfigOptions) != 1 {
			t.Fatal(catalog)
		}
		// 已连接会话不能覆盖按草稿请求的候选目录。
		runner.state = &chatmodel.AgentState{Connected: true, ConfigOptions: first.ConfigOptions}
		catalog = get("&chat_id="+chat.ID+"&config_options="+url.QueryEscape(string(encoded)), 200)
		if catalog.Source != "candidate" || len(catalog.ConfigOptions) != map[string]int{"beta": 2, "plain": 1}[model] {
			t.Fatal(catalog)
		}
	}
	for _, malformed := range []string{`{`, `[]`, `{"model":7}`, `{"model":{}}`} {
		get("&config_options="+url.QueryEscape(malformed), 400)
	}
	if runner.prepares != 0 || runner.reads != 0 {
		t.Fatal("catalog activated a native session")
	}
}

func TestDSHConfigurePreservesDefaultsAndPersistsReconciledEffort(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	saved := chatmodel.AgentConfigSettings{"model": json.RawMessage(`"alpha"`), "reasoning_effort": json.RawMessage(`"alpha-effort"`)}
	if err := s.saveAgentConfigChoices(chat.ID, saved); err != nil {
		t.Fatal(err)
	}
	runner := &draftDSHRunner{invalid: []string{"reasoning_effort"}}
	app := NewApp(s, runner, "", "")
	t.Cleanup(func() { app.Close() })
	cookie, csrf := loginRequest(t, app, "dsh-owner")
	r := localRequest("POST", "/api/chats/"+chat.ID+"/agent/config", strings.NewReader(`{"config_options":{"model":"beta"}}`))
	r.AddCookie(cookie)
	r.Header.Set("X-CSRF-Token", csrf)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if runner.configures != 1 || runner.prepares != 0 || len(runner.prepared.ConfigOptions) != 1 || len(runner.prepared.ConfigDefaults) != 2 || runner.prepared.ReconcileConfig == nil {
		t.Fatalf("lost explicit/default boundary: %+v", runner.prepared)
	}
	got, err := s.agentConfigChoices(chat.ID)
	if err != nil || len(got) != 1 || string(got["model"]) != `"beta"` {
		t.Fatalf("saved=%v err=%v", got, err)
	}
}
