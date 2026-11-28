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
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// Run against freshly built frontend assets with CHROME_BIN set. All provider
// homes, project data, browser profiles and processes belong to this test run.
func TestWikiCommandsBrowser(t *testing.T) {
	chrome := os.Getenv("CHROME_BIN")
	if chrome == "" {
		t.Skip("set CHROME_BIN to run the Wiki command browser check")
	}
	for _, test := range []struct {
		width   int
		locale  string
		backend chatmodel.Backend
	}{{1440, "en", chatmodel.BackendClaude}, {390, "zh-CN", chatmodel.BackendCodex}} {
		t.Run(fmt.Sprintf("%s-%d", test.backend, test.width), func(t *testing.T) {
			localSessionHomes(t)
			s := testStore(t)
			u := testUser(t, s, "wiki-reader")
			p := testProject(t, s, u)
			fixture := newAgentFixture(t, test.backend)
			runner := newTestRunner(t)
			runner.ConfigureBinaries(map[chatmodel.Backend]string{test.backend: fixture.Binary})
			var catalog chatmodel.CodexCatalog
			var err error
			if test.backend == chatmodel.BackendClaude {
				catalog, err = agent.DiscoverClaudeModels(t.Context(), fixture.Binary)
			} else {
				catalog, err = runner.CodexModels(t.Context())
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := s.saveAgent(AgentInfo{Backend: test.backend, Enabled: true, Installed: true, Catalog: catalog}); err != nil {
				t.Fatal(err)
			}
			a := NewApp(s, runner, "", "")
			chat, err := s.CreateChat(u.ID, p.ID, test.backend)
			if err != nil {
				t.Fatal(err)
			}
			cookie, _ := loginRequest(t, a, "wiki-reader")
			probe, err := os.ReadFile("testdata/wiki-commands-browser.js")
			if err != nil {
				t.Fatal(err)
			}
			reports := make(chan map[string]any, 1)
			profile := t.TempDir()
			driver := &browserDriver{profile: profile}
			t.Cleanup(driver.close)
			output := filepath.Join("..", "..", "build", "artifacts", "wiki-commands")
			if err := os.MkdirAll(output, 0755); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/smoke/viewport", "/smoke/capture":
					ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
					defer cancel()
					command := browserCommand{Method: "Emulation.setDeviceMetricsOverride", Params: map[string]any{"width": test.width, "height": 900, "deviceScaleFactor": 1, "mobile": false}}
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
								scene := "submenu"
								if r.URL.Query().Get("scene") == "root" {
									scene = "root"
								}
								err = os.WriteFile(filepath.Join(output, fmt.Sprintf("%s-%d.png", scene, test.width)), data, 0644)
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
					fmt.Fprintf(w, "window.smokeWidth=%d; window.smokeLocale=%q;\n", test.width, test.locale)
					w.Write(probe)
				case "/smoke/preferences.js":
					w.Header().Set("Content-Type", "text/javascript")
					fmt.Fprintf(w, `localStorage.setItem("spool.ui-preferences.v1",JSON.stringify({theme:"dark",language:%q}));`, test.locale)
				case "/smoke/report":
					var report map[string]any
					if json.NewDecoder(r.Body).Decode(&report) == nil {
						reports <- report
					}
					w.WriteHeader(204)
				case "/":
					recorder := httptest.NewRecorder()
					a.ServeHTTP(recorder, r)
					for key, values := range recorder.Header() {
						w.Header()[key] = values
					}
					w.Header().Del("Content-Length")
					body := bytes.Replace(recorder.Body.Bytes(), []byte("<head>"), []byte(`<head><script src="/smoke/preferences.js"></script>`), 1)
					w.Write(bytes.Replace(body, []byte("</body>"), []byte(`<script src="/smoke/probe.js"></script></body>`), 1))
				default:
					a.ServeHTTP(w, r)
				}
			}))
			t.Cleanup(func() { a.Close(); server.Close() })
			log, err := os.Create(filepath.Join(output, fmt.Sprintf("browser-%d.log", test.width)))
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			command := exec.Command(chrome, "--headless", "--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--disable-component-update", "--disable-sync", "--disable-extensions", "--disable-breakpad", "--remote-debugging-port=0", "--user-data-dir="+profile, fmt.Sprintf("--window-size=%d,900", test.width), server.URL+"/smoke/login")
			command.Stdout, command.Stderr = log, log
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { command.Process.Kill(); command.Wait() }()
			select {
			case report := <-reports:
				data, _ := json.MarshalIndent(report, "", "  ")
				os.WriteFile(filepath.Join(output, fmt.Sprintf("browser-%d.json", test.width)), data, 0644)
				if report["complete"] != true || report["error"] != nil {
					t.Fatalf("%s", data)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("Wiki browser check timed out")
			}
		})
	}
}
