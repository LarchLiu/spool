package workspace

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"spool/internal/agent"
	"spool/internal/kanban"
	"spool/internal/library"
	chatmodel "spool/internal/model"
)

// Opt-in check of the rendered menu and execution, using owned provider homes
// and browser profiles. Build the embedded frontend before running it.
func TestSlashCommandsBrowser(t *testing.T) {
	testSlashCommandsBrowser(t, false)
}

// Keep the Library flow independent of the longer native-command smoke.
func TestSlashLibraryBrowser(t *testing.T) {
	testSlashCommandsBrowser(t, true)
}

// A browser-owned gate keeps the first Library turn running without sleeps or
// another model submission; execution still uses the standard native mock CLI.
// Catalog discovery is inherited and never waits for the gate.
type slashLibraryBrowserRunner struct {
	*agent.CLIRunner
	release <-chan struct{}
}

func (r *slashLibraryBrowserRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	select {
	case <-r.release:
		return r.CLIRunner.Run(ctx, request, emit)
	case <-ctx.Done():
		return agent.AgentResult{}, ctx.Err()
	}
}

func testSlashCommandsBrowser(t *testing.T, libraryOnly bool) {
	chrome := os.Getenv("CHROME_BIN")
	if chrome == "" {
		t.Skip("set CHROME_BIN to run the slash command browser check")
	}
	for _, width := range []int{1440, 390} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			localSessionHomes(t)
			s := testStore(t)
			u := testUser(t, s, "alice")
			p := testProject(t, s, u)
			var libraryProbe map[string]string
			if libraryOnly {
				bound := bindLibraryForTest(t, s, p.ID, runtimeMCPEntry("Project tools"))[0]
				extra := saveLibraryMCP(t, s, "Library tools")
				skill, err := s.SaveLibraryItem(library.Entry{Kind: library.KindSkill, Enabled: true, Skill: &library.Skill{Files: []library.File{{
					Path: "SKILL.md", Content: []byte("---\nname: library-browser-inspect\ndescription: Inspect with a reusable Library Skill\n---\nInspect the current project.\n"),
				}}}})
				if err != nil {
					t.Fatal(err)
				}
				other, err := s.CreateChat(u.ID, p.ID, chatmodel.BackendClaude)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.db.Exec(`UPDATE sessions SET title='Library other chat' WHERE id=?`, other.ID); err != nil {
					t.Fatal(err)
				}
				libraryProbe = map[string]string{"defaultID": bound.ID, "extraID": extra.ID, "skillID": skill.ID, "skillName": skill.Name, "otherChatID": other.ID}
			}
			fixture := newAgentFixture(t, chatmodel.BackendClaude)
			if libraryOnly {
				if err := os.WriteFile(filepath.Join(fixture.WorkingDirectory, "fixture-native-mcps"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			skills := []map[string]any{
				{"name": "inspect", "path": filepath.Join(fixture.WorkingDirectory, "skills", "inspect", "SKILL.md"), "enabled": true, "scope": "repo", "description": "Inspect a project", "interface": map[string]any{"displayName": "Inspect project", "shortDescription": "Check project health"}},
				{"name": "docs", "path": filepath.Join(fixture.WorkingDirectory, "skills", "docs", "SKILL.md"), "enabled": true, "scope": "user", "description": "Write and edit documentation", "interface": map[string]any{"displayName": "Documentation"}},
			}
			for _, extra := range []struct{ name, display, description, plugin string }{
				{"blender", "Box Blender", "Build, render, and export 3D models with Blender", ""},
				{"excel", "Excel Live Control", "Control an open or active Microsoft Excel workbook", "Spreadsheets"},
				{"pdf", "PDF", "Read, create, inspect, render, and verify PDF files", "PDF"},
				{"slides", "Presentations", "Create, read, and edit PowerPoint or Google Slides decks", "Presentations"},
				{"skill-creator", "Skill Creator", "Create new skills and improve existing skills", ""},
			} {
				skills = append(skills, map[string]any{"name": extra.name, "path": filepath.Join(fixture.WorkingDirectory, "skills", extra.name, "SKILL.md"), "enabled": true, "scope": "user", "pluginId": extra.plugin, "description": extra.description, "interface": map[string]any{"displayName": extra.display}})
			}
			skillData, _ := json.Marshal(skills)
			if err := os.WriteFile(filepath.Join(fixture.WorkingDirectory, "fixture-skills.json"), skillData, 0600); err != nil {
				t.Fatal(err)
			}
			runner := newTestRunner(t)
			runner.ConfigureBinaries(map[chatmodel.Backend]string{chatmodel.BackendCodex: fixture.Binary, chatmodel.BackendClaude: fixture.Binary})
			for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude} {
				var catalog chatmodel.CodexCatalog
				var err error
				if backend == chatmodel.BackendClaude {
					catalog, err = agent.DiscoverClaudeModels(t.Context(), fixture.Binary)
				} else {
					catalog, err = runner.CodexModels(t.Context())
				}
				if err != nil {
					t.Fatal(err)
				}
				if err := s.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true, Catalog: catalog}); err != nil {
					t.Fatal(err)
				}
			}
			release := make(chan struct{})
			var releaseOnce sync.Once
			releaseTurn := func() { releaseOnce.Do(func() { close(release) }) }
			catalogReady := make(chan struct{})
			var catalogOnce sync.Once
			releaseCatalog := func() { catalogOnce.Do(func() { close(catalogReady) }) }
			var appRunner agent.AgentRunner = runner
			if libraryOnly {
				appRunner = &slashLibraryBrowserRunner{CLIRunner: runner, release: release}
			}
			a := NewApp(s, appRunner, "", "")
			if libraryOnly {
				thread, err := a.kanbanStore().SaveThread(u.ID, p.ID, kanban.Thread{Title: "Prefix thread", Status: "ready"})
				if err != nil {
					t.Fatal(err)
				}
				libraryProbe["threadID"] = thread.ID
				libraryProbe["threadNumber"] = fmt.Sprint(thread.Number)
				for _, entry := range []struct{ key, title string }{
					{"secondThread", "Thread two"},
					{"longThread", "A very long thread title that must keep its removal button visible even in a narrow composer"},
				} {
					thread, err := a.kanbanStore().SaveThread(u.ID, p.ID, kanban.Thread{Title: entry.title, Status: "ready"})
					if err != nil {
						t.Fatal(err)
					}
					libraryProbe[entry.key+"Number"] = fmt.Sprint(thread.Number)
					libraryProbe[entry.key+"Title"] = entry.title
				}
			}
			chat, err := s.CreateChat(u.ID, p.ID, chatmodel.BackendClaude)
			if err != nil {
				t.Fatal(err)
			}
			if libraryOnly {
				libraryProbe["chatID"] = chat.ID
				if _, err := s.db.Exec(`UPDATE sessions SET title='Library primary chat' WHERE id=?`, chat.ID); err != nil {
					t.Fatal(err)
				}
			}
			if !libraryOnly {
				// A real native conversion exercises the source badges through the
				// same history API the browser uses, without submitting inference.
				originRunner := &historyRunner{}
				emit := func(agent.AgentEvent) error { return nil }
				old, err := originRunner.Run(t.Context(), agent.AgentRequest{Backend: "codex", Model: "original-codex", WorkingDirectory: p.Path, Prompt: "Origin check question"}, emit)
				if err != nil {
					t.Fatal(err)
				}
				source, err := agent.FindSessionTranscript("codex", old.SessionID, p.Path)
				if err != nil {
					t.Fatal(err)
				}
				converted, err := agent.ConvertSession("codex", "claude", source, p.Path, "")
				if err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(converted.Path)
				if err != nil {
					t.Fatal(err)
				}
				lines := bytes.SplitN(data, []byte("\n"), 2)
				var legacy, first map[string]any
				_ = json.Unmarshal(lines[0], &legacy)
				_ = json.Unmarshal(lines[0], &first)
				delete(legacy, "spool_origin")
				legacy["uuid"] = "11111111-1111-4111-8111-111111111111"
				legacy["message"] = map[string]any{"role": "user", "content": "Earlier Codex input without reply"}
				first["parentUuid"] = legacy["uuid"]
				var prefixed bytes.Buffer
				_ = json.NewEncoder(&prefixed).Encode(legacy)
				_ = json.NewEncoder(&prefixed).Encode(first)
				prefixed.Write(lines[1])
				if err := os.WriteFile(converted.Path, prefixed.Bytes(), 0600); err != nil {
					t.Fatal(err)
				}
				_, err = originRunner.Run(t.Context(), agent.AgentRequest{Backend: "claude", Model: "original-claude", WorkingDirectory: p.Path, Prompt: "Follow up in Claude", NativeSessionID: converted.ID, NativeSessionPath: converted.Path}, emit)
				if err != nil {
					t.Fatal(err)
				}
				originChat, err := s.CreateChat(u.ID, p.ID, "claude")
				if err != nil {
					t.Fatal(err)
				}
				if err := s.SetNativeSessionPath(originChat.ID, converted.ID, converted.Path); err != nil {
					t.Fatal(err)
				}
				if _, err := s.db.Exec(`UPDATE sessions SET title='Origin check question' WHERE id=?`, originChat.ID); err != nil {
					t.Fatal(err)
				}
			}
			cookie, _ := loginRequest(t, a, "alice")
			probe, err := os.ReadFile("testdata/slash-commands-browser.js")
			if err != nil {
				t.Fatal(err)
			}
			reports := make(chan map[string]any, 1)
			profile := t.TempDir()
			driver := &browserDriver{profile: profile}
			t.Cleanup(driver.close)
			output := filepath.Join("..", "..", "build", "artifacts", "slash-commands")
			if libraryOnly {
				output = filepath.Join("..", "..", "build", "artifacts", "slash-library-browser")
			}
			if err := os.MkdirAll(output, 0755); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/smoke/agents":
					releaseCatalog()
					w.WriteHeader(http.StatusNoContent)
				case "/api/agents":
					// Resolve the deep-linked chat before delivering the initial
					// agent catalog, so network order cannot hide a selection reset.
					if !libraryOnly {
						select {
						case <-catalogReady:
						case <-r.Context().Done():
							return
						}
					}
					a.ServeHTTP(w, r)
				case "/smoke/release":
					releaseTurn()
					w.WriteHeader(http.StatusNoContent)
				case "/smoke/viewport", "/smoke/capture":
					ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
					defer cancel()
					command := browserCommand{Method: "Emulation.setDeviceMetricsOverride", Params: map[string]any{"width": width, "height": 1000, "deviceScaleFactor": 1, "mobile": false}}
					if r.URL.Path == "/smoke/capture" {
						command = browserCommand{Method: "Page.captureScreenshot", Params: map[string]any{"format": "png"}}
					}
					result, err := driver.run(ctx, []browserCommand{command})
					if err == nil && r.URL.Path == "/smoke/capture" {
						var image struct{ Data string }
						err = json.Unmarshal(result, &image)
						if err == nil {
							var data []byte
							data, err = base64.StdEncoding.DecodeString(image.Data)
							if err == nil {
								prefix := "commands"
								if r.URL.Query().Get("agent") == "claude" {
									prefix = "claude-commands"
								} else if r.URL.Query().Get("agent") == "claude-review-progress" {
									prefix = "claude-review-progress"
								} else if r.URL.Query().Get("agent") == "converted-origin" {
									prefix = "converted-origin"
								} else if name := r.URL.Query().Get("agent"); name == "claude-subagents" || name == "codex-subagents" || name == "library-mcps" || name == "thread-mcp-chips" {
									prefix = name
								}
								err = os.WriteFile(filepath.Join(output, fmt.Sprintf("%s-%d.png", prefix, width)), data, 0644)
							}
						}
					}
					if err != nil {
						http.Error(w, err.Error(), 500)
					} else {
						w.WriteHeader(204)
					}
				case "/smoke/login":
					http.SetCookie(w, cookie)
					http.Redirect(w, r, "/?chat="+chat.ID, http.StatusFound)
				case "/smoke/probe.js":
					w.Header().Set("Content-Type", "text/javascript")
					fmt.Fprintf(w, "window.smokeWidth=%d;\n", width)
					if libraryOnly {
						config, _ := json.Marshal(libraryProbe)
						fmt.Fprintf(w, "window.smokeLibrary=%s;\n", config)
					}
					w.Write(probe)
				case "/smoke/report":
					var report map[string]any
					if json.NewDecoder(r.Body).Decode(&report) == nil {
						reports <- report
					}
					w.WriteHeader(http.StatusNoContent)
				case "/":
					recorder := httptest.NewRecorder()
					a.ServeHTTP(recorder, r)
					for key, values := range recorder.Header() {
						w.Header()[key] = values
					}
					w.Header().Del("Content-Length")
					w.Write(bytes.Replace(recorder.Body.Bytes(), []byte("</body>"), []byte(`<script>localStorage.setItem("spool.ui-preferences.v1",JSON.stringify({theme:"dark",language:"en"}));</script><script src="/smoke/probe.js"></script></body>`), 1))
				default:
					a.ServeHTTP(w, r)
				}
			}))
			t.Cleanup(func() { releaseCatalog(); releaseTurn(); a.Close(); server.Close() })
			log, err := os.Create(filepath.Join(output, fmt.Sprintf("browser-%d.log", width)))
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			command := exec.Command(chrome, "--headless", "--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--disable-component-update", "--disable-sync", "--disable-extensions", "--disable-breakpad", "--remote-debugging-port=0", "--user-data-dir="+profile, fmt.Sprintf("--window-size=%d,1000", width), server.URL+"/smoke/login")
			command.Stdout, command.Stderr = log, log
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			defer driver.stop(command)
			select {
			case report := <-reports:
				data, _ := json.MarshalIndent(report, "", "  ")
				os.WriteFile(filepath.Join(output, fmt.Sprintf("browser-%d.json", width)), data, 0644)
				if report["error"] != nil || report["complete"] != true {
					for _, entry := range fixtureLog(t, fixture) {
						t.Logf("fixture method: %s", entry["method"])
					}
					t.Fatalf("%s", data)
				}
				if libraryOnly {
					for _, name := range []string{"libraryDefaults", "libraryMultiSelect", "libraryEmpty", "libraryRestore", "libraryDraftPreserved", "libraryChatIsolation", "libraryRefresh", "librarySkillPresentation", "librarySkillSelection", "librarySkillExecution", "libraryRunningSelection", "libraryNoQueuedSlash", "libraryNoExtraTurns", "libraryNativeMCPSkill", "libraryDraftCreationFrozen", "librarySlashDraftEntry", "librarySlashThreadExclusive", "threadDraftCompletion", "threadChipsLayout", "libraryRunningCommands", "libraryCommandsQueued", "libraryCtrlEnterQueuesCommand", "libraryRunningThreadMenu", "libraryIdleMenuRestored", "libraryBounds", "noBrowserErrors"} {
						if report[name] != true {
							t.Errorf("%s failed: %s", name, data)
						}
					}
					users := 0
					for _, entry := range fixtureLog(t, fixture) {
						if entry["method"] != "user" {
							continue
						}
						users++
						message := entry["value"].(map[string]any)["message"].(map[string]any)
						want := "/spool-library-" + libraryProbe["skillID"] + ":library-browser-inspect Library browser execution"
						if message["content"] != want {
							t.Errorf("Library Skill did not reach the mock native agent: got %#v, want %q", message["content"], want)
						}
					}
					if users != 1 {
						t.Errorf("selection or slash command unexpectedly submitted inference: %d mock user messages", users)
					}
					return
				}
				for _, name := range []string{"cachedCatalog", "keyboard", "agentSwitch", "bounds", "nativeExecution", "settingsSynced", "noTurns", "draftExecution", "skillList", "skillSelection", "skillExecution", "noBrowserErrors", "claudeList", "claudePresentation", "codexPresentation", "claudeSkillSelection", "claudeSkillExecution", "claudeReviewSelection", "codexReviewSelection", "claudeReviewProgress", "claudeReviewReport", "convertedOrigins"} {
					if report[name] != true {
						t.Errorf("%s failed: %s", name, data)
					}
				}
				for _, name := range []string{"claudeSubagents", "codexSubagents", "claudeRunningCommands", "codexRunningCommands"} {
					if report[name] != true {
						t.Errorf("%s failed: %s", name, data)
					}
				}
				found, claudeSkillFound := false, false
				for _, entry := range fixtureLog(t, fixture) {
					if entry["method"] == "user" {
						value := entry["value"].(map[string]any)
						message, _ := value["message"].(map[string]any)
						if message["content"] == "/project:check Check Claude browser selection" {
							claudeSkillFound = true
						}
					}
					if entry["method"] != "turn/start" {
						continue
					}
					value := entry["value"].(map[string]any)
					input := value["params"].(map[string]any)["input"].([]any)
					if len(input) == 1 && input[0].(map[string]any)["text"] == "subagent-live wait-progress" {
						continue
					}
					if len(input) != 2 || input[0].(map[string]any)["text"] != "Check browser selection" {
						t.Fatalf("unexpected skill turn: %#v", input)
					}
					skill := input[1].(map[string]any)
					if skill["type"] != "skill" || skill["name"] != "inspect" || skill["path"] != skills[0]["path"] {
						t.Fatalf("skill selection did not reach native input: %#v", skill)
					}
					found = true
				}
				if !found {
					t.Fatal("browser did not invoke a native Codex skill")
				}
				if !claudeSkillFound {
					t.Fatal("browser did not invoke a native Claude skill")
				}
			case <-time.After(45 * time.Second):
				t.Fatal("slash command browser check timed out")
			}
		})
	}
}
