package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func dshConfigTestPath(chat chatmodel.Session, catalog bool) string {
	if catalog {
		return "/api/agents/config?project_id=" + chat.ProjectID + "&backend=" + string(chat.Backend) + "&chat_id=" + chat.ID
	}
	return "/api/chats/" + chat.ID + "/agent"
}

func TestDSHHistoryConfigIndependentOfTranscriptAndPartialValues(t *testing.T) {
	for _, bodyError := range []string{"invalid native event", "DSH history limit exceeded"} {
		t.Run(bodyError, func(t *testing.T) {
			_, _, chat, runner, request := dshSessionsHarness(t)
			history := runner.histories[chat.NativeSessionID]
			history.ConfigOptions = dshHistoricalConfig()[2:]
			runner.histories[chat.NativeSessionID] = history
			runner.historyHook = func(context.Context, string) error {
				t.Error("configuration read requested transcript")
				return errors.New(bodyError)
			}
			for _, catalog := range []bool{false, true} {
				w := request("GET", dshConfigTestPath(chat, catalog), "")
				if w.Code != 200 {
					t.Fatal(w.Code, w.Body.String())
				}
				if catalog {
					var value agentConfigCatalog
					if json.Unmarshal(w.Body.Bytes(), &value) != nil || value.Source != "candidate" || len(value.ConfigOptions) != 2 || value.ConfigOptions[0].ID != "model" || len(value.ConfigOptions[0].Options) == 0 || len(value.HistoryConfigOptions) != 1 || value.HistoryConfigOptions[0].CurrentValue != "read-only" {
						t.Fatal("partial history replaced candidate schema", w.Body.String())
					}
					for _, option := range value.ConfigOptions {
						if option.CurrentValue != nil {
							t.Fatal("candidate leaked current value", w.Body.String())
						}
					}
				} else {
					var state chatmodel.AgentState
					if json.Unmarshal(w.Body.Bytes(), &state) != nil || state.Connected || len(state.ConfigOptions) != 1 || state.ConfigOptions[0].CurrentValue != "read-only" {
						t.Fatal(w.Body.String())
					}
				}
			}
			if runner.configCalls != 2 || runner.prepares != 0 || runner.configures != 0 {
				t.Fatal("read-only metadata activated native session")
			}
		})
	}
}

func TestDSHHistoryConfigRevalidatesAccessAndSource(t *testing.T) {
	for _, phase := range []string{"before-native", "before-response"} {
		for _, kind := range []string{"logout", "expired-auth", "disabled-user", "removed-member", "changed-home", "changed-binding", "changed-native-session", "changed-directory", "automation"} {
			for _, catalog := range []bool{false, true} {
				name := phase + "/" + kind + "/agent"
				if catalog {
					name = phase + "/" + kind + "/catalog"
				}
				t.Run(name, func(t *testing.T) {
					s, _, chat, runner, request := dshSessionsHarness(t)
					history := runner.histories[chat.NativeSessionID]
					history.ConfigOptions = dshHistoricalConfig()
					runner.histories[chat.NativeSessionID] = history
					exec := func(query string, args ...any) {
						t.Helper()
						if _, err := s.db.Exec(query, args...); err != nil {
							t.Fatal(err)
						}
					}
					mutate := func(agent.AgentRequest) {
						switch kind {
						case "logout":
							exec(`DELETE FROM auth_sessions WHERE user_id=?`, chat.UserID)
						case "expired-auth":
							exec(`UPDATE auth_sessions SET expires_at=0 WHERE user_id=?`, chat.UserID)
						case "disabled-user":
							exec(`UPDATE users SET disabled=1 WHERE id=?`, chat.UserID)
						case "removed-member":
							exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, chat.ProjectID, chat.UserID)
						case "changed-home":
							t.Setenv("DSH_HOME", t.TempDir())
						case "changed-binding":
							exec(`DELETE FROM dsh_chat_bindings WHERE chat_id=?`, chat.ID)
						case "changed-native-session":
							exec(`UPDATE sessions SET native_session_id='new-source' WHERE id=?`, chat.ID)
						case "changed-directory":
							exec(`INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, chat.ID, t.TempDir())
						case "automation":
							exec(`INSERT INTO automation_chats(session_id,project_id) VALUES(?,?)`, chat.ID, chat.ProjectID)
						}
					}
					if phase == "before-native" {
						runner.configHook = func(_ context.Context, q agent.AgentRequest) error { mutate(q); return nil }
					} else {
						runner.configAfter = mutate
					}
					w := request("GET", dshConfigTestPath(chat, catalog), "")
					want := http.StatusConflict
					if kind == "logout" || kind == "expired-auth" || kind == "disabled-user" || kind == "removed-member" {
						want = http.StatusForbidden
					}
					if w.Code != want || strings.Contains(w.Body.String(), "history-model") || strings.Contains(w.Body.String(), "private-current") {
						t.Fatal("stale authorization/source exposed configuration", w.Code, w.Body.String())
					}
					if runner.configCalls != map[string]int{"before-native": 0, "before-response": 1}[phase] {
						t.Fatal("native guard ran too late", runner.configCalls)
					}
				})
			}
		}
	}
}

func TestDSHHistoryConfigLateReadPrefersConnectedSnapshot(t *testing.T) {
	for _, catalog := range []bool{false, true} {
		t.Run(map[bool]string{false: "agent", true: "catalog"}[catalog], func(t *testing.T) {
			_, _, chat, runner, request := dshSessionsHarness(t)
			history := runner.histories[chat.NativeSessionID]
			history.ConfigOptions = dshHistoricalConfig()
			runner.histories[chat.NativeSessionID] = history
			started, release := make(chan struct{}), make(chan struct{})
			runner.configHook = func(ctx context.Context, _ agent.AgentRequest) error {
				close(started)
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			result := make(chan *httptest.ResponseRecorder, 1)
			go func() { result <- request("GET", dshConfigTestPath(chat, catalog), "") }()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				close(release)
				t.Fatal("metadata did not start")
			}
			runner.dshMu.Lock()
			runner.state = &chatmodel.AgentState{Status: "ready", Connected: true, Capabilities: chatmodel.AgentCapabilities{Config: true}, ConfigOptions: []chatmodel.AgentConfigOption{{ID: "model", Name: "Model", Category: "model", Type: "select", CurrentValue: "live-model", Options: []chatmodel.AgentConfigChoice{{Value: "live-model", Name: "Live"}}}}}
			runner.dshMu.Unlock()
			close(release)
			w := <-result
			if w.Code != 200 || !strings.Contains(w.Body.String(), "live-model") || strings.Contains(w.Body.String(), "history-model") {
				t.Fatal("late history reverted connected snapshot", w.Code, w.Body.String())
			}
			if catalog {
				var value agentConfigCatalog
				_ = json.Unmarshal(w.Body.Bytes(), &value)
				if value.Source != "confirmed" || len(value.HistoryConfigOptions) != 0 {
					t.Fatal(w.Body.String())
				}
			} else {
				var value chatmodel.AgentState
				_ = json.Unmarshal(w.Body.Bytes(), &value)
				if !value.Connected || value.Status != "ready" {
					t.Fatal(w.Body.String())
				}
			}
		})
	}
}

func TestDSHHistoryConfigDeadlineAndFallback(t *testing.T) {
	for _, catalog := range []bool{false, true} {
		t.Run(map[bool]string{false: "agent", true: "catalog"}[catalog], func(t *testing.T) {
			_, app, chat, runner, request := dshSessionsHarness(t)
			runner.catalogHook = func(ctx context.Context) error {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > dshConfigReadTimeout || time.Until(deadline) <= 0 {
					t.Error("catalog is not bounded")
				}
				return nil
			}
			runner.configHook = func(ctx context.Context, _ agent.AgentRequest) error {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > dshConfigReadTimeout || time.Until(deadline) <= 0 {
					t.Error("metadata is not bounded")
				}
				return errors.New("optional metadata unavailable")
			}
			w := request("GET", dshConfigTestPath(chat, catalog), "")
			if w.Code != 200 || strings.Contains(w.Body.String(), "history-model") {
				t.Fatal("optional failure broke status/catalog", w.Code, w.Body.String())
			}
			runner.configHook = func(ctx context.Context, _ agent.AgentRequest) error { <-ctx.Done(); return ctx.Err() }
			started := time.Now()
			w = request("GET", dshConfigTestPath(chat, catalog), "")
			if w.Code != 200 || time.Since(started) > dshConfigReadTimeout+2*time.Second || strings.Contains(w.Body.String(), "history-model") {
				t.Fatal("internal deadline broke bounded fallback", w.Code, w.Body.String())
			}
			cookie, _ := loginRequest(t, app, "dsh-owner")
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
			defer cancel()
			runner.configHook = func(callCtx context.Context, _ agent.AgentRequest) error {
				deadline, _ := callCtx.Deadline()
				parent, _ := ctx.Deadline()
				if !deadline.Equal(parent) {
					t.Error("parent deadline was extended")
				}
				<-callCtx.Done()
				return callCtx.Err()
			}
			r := localRequest("GET", dshConfigTestPath(chat, catalog), nil).WithContext(ctx)
			r.AddCookie(cookie)
			r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
			w = httptest.NewRecorder()
			app.ServeHTTP(w, r)
			if w.Code != http.StatusGatewayTimeout || strings.Contains(w.Body.String(), "history-model") {
				t.Fatal("canceled read returned metadata", w.Code, w.Body.String())
			}
		})
	}
}
