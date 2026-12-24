package workspace

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"spool/internal/builtinskills"
)

func TestIntelligentUISkillCodeModeReturnsBundledInstructions(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := testUser(t, s, "iui-skill")
	p := testProject(t, s, u)
	grant := codeModeProjectTestGrant(t, s, u, p)
	a := &App{store: s}

	found, err := a.searchCodeMode(grant, json.RawMessage(`{"query":"intelligent-ui","include_schema":true}`))
	if err != nil || found.Total != 1 {
		t.Fatalf("discovering intelligent-ui.skill: %+v, %v", found, err)
	}
	entry := found.Capabilities[0]
	if entry.ID != "intelligent-ui.skill" || entry.Menu != codeModeIntelligentUIMenu || entry.Access != "read" {
		t.Fatalf("unexpected capability: %+v", entry)
	}
	if err := validateCodeModeArguments(json.RawMessage(`{}`), entry.InputSchema); err != nil {
		t.Fatalf("empty object args rejected: %v", err)
	}
	if err := validateCodeModeArguments(json.RawMessage(`{"extra":true}`), entry.InputSchema); err == nil {
		t.Fatal("unexpected extra argument accepted")
	}

	out, err := a.intelligentUISkillCodeModeCapability(grant).Call(t.Context(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("direct call failed: %v", err)
	}
	encoded, err := json.Marshal(out)
	if err != nil || len(encoded) > 64<<10 {
		t.Fatalf("intelligent-ui.skill bridge response is %d bytes (limit 64 KiB): %v", len(encoded), err)
	}

	code, err := json.Marshal(map[string]string{"code": `return await api.call("intelligent-ui.skill", {});`})
	if err != nil {
		t.Fatal(err)
	}
	result, err := a.executeCodeMode(t.Context(), grant, code)
	if err != nil {
		t.Fatalf("executeCodeMode failed: %v", err)
	}
	var got codeModeIntelligentUISkill
	if err := json.Unmarshal(result, &got); err != nil {
		t.Fatal(err)
	}
	bundled, err := builtinskills.IntelligentUIInstructions()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got.Instructions, bundled) {
		t.Fatal("execute did not return the bundled intelligent-ui instructions")
	}
}

func TestIntelligentUISkillCodeModePlanAllowedAndDelegatedExcluded(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := testUser(t, s, "iui-plan")
	p := testProject(t, s, u)
	grant := codeModeProjectTestGrant(t, s, u, p)
	a := &App{store: s}

	plan := grant
	plan.plan = true
	found, err := a.searchCodeMode(plan, json.RawMessage(`{"query":"intelligent-ui.skill"}`))
	if err != nil || found.Total != 1 || found.Capabilities[0].ID != "intelligent-ui.skill" {
		t.Fatalf("intelligent-ui.skill should remain available in plan mode: %+v, %v", found, err)
	}
	code, err := json.Marshal(map[string]string{"code": `return Boolean((await api.call("intelligent-ui.skill", {})).instructions);`})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := a.executeCodeMode(t.Context(), plan, code); err != nil || string(result) != "true" {
		t.Fatalf("plan mode execute failed: %s, %v", result, err)
	}

	delegated := grant
	delegated.messageTask = &agentTaskMessageScope{}
	if got, _ := a.searchCodeMode(delegated, json.RawMessage(`{"query":"intelligent-ui.skill"}`)); got.Total != 0 {
		t.Fatalf("delegated task should not discover intelligent-ui.skill: %+v", got)
	}
	if _, err := a.intelligentUISkillCodeModeCapability(delegated).Call(t.Context(), json.RawMessage(`{}`)); err == nil {
		t.Fatal("delegated task should not be able to invoke intelligent-ui.skill")
	}
}

func TestIntelligentUIWorkerOnlyCSP(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	fs := fstest.MapFS{
		"index.html":                             &fstest.MapFile{Data: []byte("<html></html>")},
		"assets/app-123.js":                      &fstest.MapFile{Data: []byte("console.log(1)")},
		"assets/intelligent-ui.worker-abc123.js": &fstest.MapFile{Data: []byte("self.postMessage({type:'ready'})")},
	}
	a := &App{store: s, assets: http.FileServerFS(fs)}

	check := func(path string, wantWasm bool) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+path, nil)
		req.RemoteAddr = "127.0.0.1:12345"
		rec := httptest.NewRecorder()
		a.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", path, rec.Code)
		}
		csp := rec.Header().Get("Content-Security-Policy")
		hasWasm := strings.Contains(csp, "script-src 'self' 'wasm-unsafe-eval'")
		if hasWasm != wantWasm {
			t.Fatalf("%s CSP mismatch: wantWasm=%v, got %q", path, wantWasm, csp)
		}
		if !wantWasm && !strings.Contains(csp, "script-src 'self';") {
			t.Fatalf("%s must keep strict script-src 'self'; got %q", path, csp)
		}
	}

	check("/", false)
	check("/assets/app-123.js", false)
	check("/assets/intelligent-ui.worker-abc123.js", true)
}
