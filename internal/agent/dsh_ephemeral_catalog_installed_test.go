package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

// 仅使用 run root 内的 profile／凭据和回环提供方，不读取真实用户存储。
func TestDSHEphemeralInstalledWorkflowCatalog(t *testing.T) {
	binary := strings.TrimSpace(os.Getenv("SPOOL_DSH_TEST_BIN"))
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for isolated rc.3 catalog verification")
	}
	root := t.TempDir()
	home := filepath.Join(root, "home")
	profile := filepath.Join(home, "profiles", "web")
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("DSH_HOME", home)
	t.Setenv("WORKFLOW_FIXTURE_KEY", "")
	t.Setenv("OTHER_FIXTURE_KEY", "must-not-use")
	t.Setenv("DEEPSEEK_API_KEY", "")
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		if req.Header.Get("x-api-key") != "fixture-key" {
			t.Errorf("wrong native selected credential")
		}
		writeAnthropicSSE(w, "fixture", []map[string]any{{"type": "text", "text": "catalog-native-output"}}, "end_turn")
	}))
	defer provider.Close()
	manifest := `{"private":true,"dsh":{"profile":{"bundles":["@deepseek-ai/dsh-base"]}}}`
	if err := os.WriteFile(filepath.Join(profile, "package.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	model := func(id string) map[string]any {
		return map[string]any{"id": id, "name": id, "reasoningEfforts": map[string]string{"off": "off", "high": "high"}}
	}
	patch := []any{
		map[string]any{"id": "agent-default-model", "config": map[string]any{"provider": "fixture-gateway", "model": "omega", "reasoningEffort": "high"}},
		map[string]any{"id": "llm-pi-ai", "config": map[string]any{"providers": map[string]any{
			"fixture-gateway": map[string]any{"apiKeyEnv": "WORKFLOW_FIXTURE_KEY", "api": "anthropic-messages", "baseURL": provider.URL, "models": []any{model("alpha"), model("omega")}},
			"fixture-other":   map[string]any{"apiKeyEnv": "OTHER_FIXTURE_KEY", "api": "anthropic-messages", "baseURL": provider.URL, "models": []any{model("other")}},
		}}},
	}
	body, _ := json.Marshal(patch)
	patchPath := filepath.Join(profile, "cordis.patch.yml")
	if err := os.WriteFile(patchPath, body, 0600); err != nil {
		t.Fatal(err)
	}
	r := NewDSHRunner()
	r.ConfigureDSH(binary, home)
	shared := &dshHost{}
	r.host = shared
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	q := AgentRequest{Backend: chatmodel.BackendDSH, WorkingDirectory: root}
	missing, err := r.DSHWorkflowConfigCatalog(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if missing.Ready || missing.SourceFingerprint == "" || !strings.HasPrefix(missing.Source, "dsh:rc.3:") || missing.Reason != "selected_provider_not_authorized" || len(missing.ConfigOptions) < 1 || len(missing.ConfigOptions[0].Options) < 3 || calls.Load() != 0 {
		t.Fatalf("missing credential removed candidates or invoked inference: %+v calls=%d", missing, calls.Load())
	}
	if _, err := os.Stat(filepath.Join(home, ".credentials.yaml")); !os.IsNotExist(err) {
		t.Fatalf("missing native store was created: %v", err)
	}
	t.Setenv("WORKFLOW_FIXTURE_KEY", "fixture-key")
	catalog, err := r.DSHWorkflowConfigCatalog(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if !catalog.Ready || string(catalog.Resolved["model"]) != `"[\"fixture-gateway\",\"omega\"]"` || string(catalog.Resolved["reasoning_effort"]) != `"high"` || catalog.Scope != missing.Scope || catalog.SourceFingerprint != missing.SourceFingerprint || catalog.Fingerprint != missing.Fingerprint {
		t.Fatalf("native default or stable identity mismatch: %+v missing=%+v", catalog, missing)
	}
	other := q
	other.ConfigOptions = chatmodel.AgentConfigSettings{"model": json.RawMessage(`"[\"fixture-other\",\"other\"]"`)}
	otherCatalog, err := r.DSHWorkflowConfigCatalog(ctx, other)
	if err != nil || !otherCatalog.Ready || otherCatalog.Scope != catalog.Scope || otherCatalog.SourceFingerprint != catalog.SourceFingerprint || otherCatalog.Fingerprint == catalog.Fingerprint {
		t.Fatalf("selected alternative: %+v %v", otherCatalog, err)
	}
	selected := q
	selected.ConfigOptions = chatmodel.AgentConfigSettings{"model": json.RawMessage(`"[\"fixture-gateway\",\"alpha\"]"`)}
	selectedCatalog, err := r.DSHWorkflowConfigCatalog(ctx, selected)
	if err != nil || selectedCatalog.Scope != catalog.Scope || selectedCatalog.SourceFingerprint != catalog.SourceFingerprint || selectedCatalog.Fingerprint == catalog.Fingerprint {
		t.Fatalf("model draft identity: %+v %v", selectedCatalog, err)
	}
	q.SummaryOnly, q.Prompt, q.SystemPrompt = true, "private-summary", "Only summarize."
	q.ConfigOptions = catalog.Resolved
	q.DSHWorkflowExpectedFingerprint = catalog.Fingerprint
	result, err := r.runDSHEphemeral(ctx, q, nil)
	if err != nil || result.Text != "catalog-native-output" || result.SessionID != "" || calls.Load() != 1 {
		t.Fatalf("resolved execution: %+v calls=%d err=%v", result, calls.Load(), err)
	}
	q.DSHWorkflowExpectedFingerprint = selectedCatalog.Fingerprint
	if _, err := r.runDSHEphemeral(ctx, q, nil); err == nil || !strings.Contains(err.Error(), "workflow_configuration_changed") || calls.Load() != 1 {
		t.Fatalf("obsolete generation reached inference: %v calls=%d", err, calls.Load())
	}
	q.DSHWorkflowExpectedFingerprint = ""
	// 原生 credential ref 胜过空环境；正常凭据替换不更改配置 scope／fingerprint。
	t.Setenv("WORKFLOW_FIXTURE_KEY", "")
	credentials := filepath.Join(home, ".credentials.yaml")
	stored := "version: 1\nrefs:\n  WORKFLOW_FIXTURE_KEY: fixture-key\n"
	if err := os.WriteFile(credentials, []byte(stored), 0600); err != nil {
		t.Fatal(err)
	}
	storedCatalog, err := r.DSHWorkflowConfigCatalog(ctx, q)
	if err != nil || !storedCatalog.Ready || storedCatalog.Scope != catalog.Scope || storedCatalog.SourceFingerprint != catalog.SourceFingerprint || storedCatalog.Fingerprint != catalog.Fingerprint {
		t.Fatalf("native credential ref: %+v %v", storedCatalog, err)
	}
	if got, err := os.ReadFile(credentials); err != nil || string(got) != stored {
		t.Fatalf("read-only credential init changed file: %v", err)
	}
	// 同一安装、home、工作目录和模型的 endpoint 变更必须改变来源代际。
	changedPatch := strings.ReplaceAll(string(body), provider.URL, provider.URL+"/changed")
	if err := os.WriteFile(patchPath, []byte(changedPatch), 0600); err != nil {
		t.Fatal(err)
	}
	changedCatalog, err := r.DSHWorkflowConfigCatalog(ctx, q)
	if err != nil || changedCatalog.Scope != catalog.Scope || changedCatalog.SourceFingerprint == catalog.SourceFingerprint || changedCatalog.Fingerprint == catalog.Fingerprint {
		t.Fatalf("routing change did not invalidate configuration: %+v %v", changedCatalog, err)
	}
	q.DSHWorkflowExpectedFingerprint = catalog.Fingerprint
	if _, err := r.runDSHEphemeral(ctx, q, nil); err == nil || !strings.Contains(err.Error(), "workflow_configuration_changed") || calls.Load() != 1 {
		t.Fatalf("obsolete route received meeting input: %v calls=%d", err, calls.Load())
	}
	q.DSHWorkflowExpectedFingerprint = ""
	legacy := "WORKFLOW_FIXTURE_KEY: do-not-migrate\n"
	if err := os.WriteFile(credentials, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.DSHWorkflowConfigCatalog(ctx, q); err == nil {
		t.Fatal("legacy credentials accepted")
	}
	if got, err := os.ReadFile(credentials); err != nil || string(got) != legacy {
		t.Fatalf("legacy credentials migrated: %v", err)
	}
	if r.host != shared || r.refs != 0 || calls.Load() != 1 {
		t.Fatal("catalog acquired shared Host or submitted inference")
	}
}
