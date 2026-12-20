package workspace

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// 使用真实 rc.3 目录和会议 HTTP 边界，不读取用户 provider home 或发送推理请求。
func TestMeetingWorkflowInstalledCandidateContract(t *testing.T) {
	binary := strings.TrimSpace(os.Getenv("SPOOL_DSH_TEST_BIN"))
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for isolated installed meeting catalog verification")
	}
	home := t.TempDir()
	profile := filepath.Join(home, "profiles", "web")
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("DSH_HOME", home)
	t.Setenv("MEETING_NATIVE_FIXTURE_KEY", "fixture-only")
	var inferenceCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inferenceCalls.Add(1)
		http.Error(w, "inference is forbidden during configuration discovery", http.StatusForbidden)
	}))
	defer provider.Close()
	if err := os.WriteFile(filepath.Join(profile, "package.json"), []byte(`{"private":true,"dsh":{"profile":{"bundles":["@deepseek-ai/dsh-base"]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	patch := []any{
		map[string]any{"id": "agent-default-model", "config": map[string]any{"provider": "meeting-gateway", "model": "summary", "reasoningEffort": "high"}},
		map[string]any{"id": "llm-pi-ai", "config": map[string]any{"providers": map[string]any{"meeting-gateway": map[string]any{
			"apiKeyEnv": "MEETING_NATIVE_FIXTURE_KEY", "api": "anthropic-messages", "baseURL": provider.URL,
			"models": []any{
				map[string]any{"id": "summary", "name": "Summary", "reasoningEfforts": map[string]string{"high": "high"}},
				map[string]any{"id": "alternate", "name": "Alternate", "reasoningEfforts": map[string]string{"high": "high"}},
			},
		}}}},
	}
	body, err := json.Marshal(patch)
	if err != nil {
		t.Fatal(err)
	}
	patchPath := filepath.Join(profile, "cordis.patch.yml")
	if err := os.WriteFile(patchPath, body, 0600); err != nil {
		t.Fatal(err)
	}
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	id := seedMeetingForNotes(t, s, chat.UserID, chat.ProjectID, meetingComplete, "done", "Meeting facts")
	runner := agent.NewRunner(nil, nil)
	runner.ConfigureDSH(binary, home)
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, "dsh-owner")
	path := "/api/project-plugins/" + chat.ProjectID + "/meetings/" + id + "/notes/agents"
	get := func(query string) meetingWorkflowConfigCatalog {
		t.Helper()
		response := dshWorkflowAPIRequest(a, http.MethodGet, path+query, "", cookie, csrf)
		var out struct {
			Agents []meetingNotesAgentEntry `json:"agents"`
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &out) != nil {
			t.Fatalf("native meeting directory: %d %s", response.Code, response.Body)
		}
		for _, entry := range out.Agents {
			if entry.Backend != chatmodel.BackendDSH {
				continue
			}
			if entry.ConfigCatalog == nil || entry.ConfigCatalog.Source != "candidate" || !entry.ConfigCatalog.Ready || entry.ConfigCatalog.Scope == "" {
				t.Fatalf("native directory does not satisfy the public contract: %+v", entry)
			}
			for _, option := range entry.ConfigCatalog.ConfigOptions {
				if option.CurrentValue != nil {
					t.Fatalf("native current value leaked into candidate schema: %+v", option)
				}
			}
			return *entry.ConfigCatalog
		}
		t.Fatalf("installed DSH disappeared from the meeting directory: %s", response.Body)
		return meetingWorkflowConfigCatalog{}
	}
	defaults := get("")
	query := "?workflow=notes&config_options=" + url.QueryEscape(`{"model":"[\"meeting-gateway\",\"alternate\"]","reasoning_effort":"high"}`)
	selected := get(query)
	if selected.Scope != defaults.Scope {
		t.Fatal("native model selection changed the source generation")
	}
	if err := os.WriteFile(patchPath, []byte(strings.ReplaceAll(string(body), provider.URL, provider.URL+"/changed")), 0600); err != nil {
		t.Fatal(err)
	}
	changed := get(query)
	if changed.Scope == selected.Scope || !meetingConfigsEqual(changed.Dependencies, selected.Dependencies) {
		t.Fatal("native route change did not invalidate an otherwise valid draft")
	}
	if inferenceCalls.Load() != 0 {
		t.Fatal("meeting configuration discovery sent inference requests")
	}
}
