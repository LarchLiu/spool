package workspace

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

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestDSHInstalledGoalHTTP(t *testing.T) {
	binary := os.Getenv("SPOOL_DSH_TEST_BIN")
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for isolated installed goal HTTP check")
	}
	root := t.TempDir()
	for _, name := range []string{"home", "dsh", "xdg"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for key, value := range map[string]string{"HOME": "home", "USERPROFILE": "home", "DSH_HOME": "dsh", "XDG_CONFIG_HOME": "xdg"} {
		t.Setenv(key, filepath.Join(root, value))
	}
	for _, key := range []string{"DEEPSEEK_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "DEEPSEEK_AUTH_TOKEN"} {
		t.Setenv(key, "")
	}
	var modelCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		modelCalls.Add(1)
		http.Error(w, "model calls disabled", 403)
	}))
	defer provider.Close()
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	runner := agent.NewRunner(nil, nil)
	runner.ConfigureDSH(binary, "")
	app := NewApp(s, runner, "", "")
	defer app.Close()
	cookie, csrf := loginRequest(t, app, "dsh-owner")
	server := httptest.NewServer(app)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	request := func(method, path, body string, status int, out any) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1, dsh-goal-v1")
		response, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != status {
			var failure any
			_ = json.NewDecoder(response.Body).Decode(&failure)
			t.Fatalf("%s %s status=%d failure=%v", method, path, response.StatusCode, failure)
		}
		if out != nil {
			if err := json.NewDecoder(response.Body).Decode(out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var state chatmodel.AgentState
	request("POST", "/api/chats/"+chat.ID+"/agent", `{}`, 200, &state)
	var directory struct {
		Commands []chatmodel.SlashCommand `json:"commands"`
	}
	request("GET", "/api/permissions?backend=deepseek-harness&project_id="+chat.ProjectID+"&chat_id="+chat.ID, "", 200, &directory)
	command, found := chatmodel.FindSlashCommand(directory.Commands, "goal")
	if !found || command.ArgumentPolicy != "goal_control" || command.ExecutionMode != "operation" {
		t.Fatal("real goal producer not discovered", directory)
	}
	var accepted struct {
		Operation chatmodel.CommandOperation `json:"operation"`
	}
	request("POST", "/api/chats/"+chat.ID+"/commands", `{"command":"/goal","execution_mode":"operation"}`, 202, &accepted)
	if accepted.Operation.Kind != "goal" || !chatmodel.ValidID(accepted.Operation.ID) {
		t.Fatal(accepted)
	}
	for {
		var snapshot chatmodel.Session
		request("GET", "/api/chats/"+chat.ID, "", 200, &snapshot)
		if len(snapshot.CommandResults) > 0 {
			result := snapshot.CommandResults[len(snapshot.CommandResults)-1]
			if result.ID != accepted.Operation.ID || result.Kind != "goal" || result.Status != "completed" || result.HistoryStatus != "confirmed" || len(snapshot.Turns) != 0 {
				t.Fatal(result)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("real goal HTTP operation did not settle", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	request("POST", "/api/chats/"+chat.ID+"/commands", `{"command":"/goal objective","execution_mode":"operation"}`, 400, nil)
	request("POST", "/api/chats/"+chat.ID+"/goal", `{"action":"clear"}`, 409, nil)
	if modelCalls.Load() != 0 {
		t.Fatal("HTTP short controls invoked a model", modelCalls.Load())
	}
	t.Log("real pinned rc.3 Spool HTTP discovery → 202 goal operation → authoritative terminal; no model/Turn/local-goal fallback")
}
