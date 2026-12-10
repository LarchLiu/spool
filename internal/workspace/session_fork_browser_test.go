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
	chatmodel "spool/internal/model"
)

func TestNativeForkBrowser(t *testing.T) {
	chrome := os.Getenv("CHROME_BIN")
	if chrome == "" {
		t.Skip("set CHROME_BIN to exercise the native fork button")
	}
	for _, width := range []int{1440, 390} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			localSessionHomes(t)
			s := testStore(t)
			u := testUser(t, s, "alice")
			project := testProject(t, s, u)
			fixture := newAgentFixture(t, chatmodel.BackendClaude)
			if err := s.saveAgent(AgentInfo{Backend: chatmodel.BackendClaude, Enabled: true, Installed: true, Executable: fixture.Binary, Catalog: fixtureCatalog()}); err != nil {
				t.Fatal(err)
			}
			runner := newTestRunner(t)
			runner.ConfigureBinaries(agentBinaries(mustAgents(t, s)))
			app := NewApp(s, runner, "", "")
			chat, _ := s.CreateChat(u.ID, project.ID, chatmodel.BackendClaude)
			writer := &historyRunner{}
			for _, prompt := range []string{"First prompt", "Later prompt"} {
				_, err := writer.Run(t.Context(), agent.AgentRequest{Backend: chatmodel.BackendClaude, NativeSessionID: "11111111-1111-4111-8111-111111111111", WorkingDirectory: project.Path, Prompt: prompt}, func(agent.AgentEvent) error { return nil })
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := s.SetNativeSession(chat.ID, "11111111-1111-4111-8111-111111111111"); err != nil {
				t.Fatal(err)
			}
			chat, _ = s.Get(chat.ID)
			cookie, _ := loginRequest(t, app, "alice")
			probe, err := os.ReadFile("testdata/session-fork-browser.js")
			if err != nil {
				t.Fatal(err)
			}
			source, _ := json.Marshal(map[string]any{"id": chat.ID, "title": chat.Title, "width": width})
			reports := make(chan map[string]any, 1)
			var forkMu sync.Mutex
			forkID, forkRequests := "", 0
			driver := &browserDriver{profile: t.TempDir()}
			t.Cleanup(driver.close)
			output := filepath.Join("..", "..", "build", "artifacts", "native-fork")
			if err := os.MkdirAll(output, 0755); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/smoke/login":
					http.SetCookie(w, cookie)
					http.Redirect(w, r, "/", http.StatusFound)
				case "/smoke/probe.js":
					w.Header().Set("Content-Type", "text/javascript")
					fmt.Fprintf(w, "window.smokeSource=%s;\n%s", source, probe)
				case "/smoke/report":
					var report map[string]any
					if json.NewDecoder(r.Body).Decode(&report) == nil {
						reports <- report
					}
					w.WriteHeader(http.StatusNoContent)
				case "/smoke/fork":
					forkMu.Lock()
					defer forkMu.Unlock()
					apiJSON(w, 200, map[string]any{"id": forkID, "requests": forkRequests})
				case "/smoke/browser":
					var commands []browserCommand
					if json.NewDecoder(r.Body).Decode(&commands) != nil {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
					defer cancel()
					result, err := driver.run(ctx, commands)
					if err == nil && len(commands) == 1 && commands[0].Method == "Page.captureScreenshot" {
						var image struct{ Data string }
						err = json.Unmarshal(result, &image)
						if err == nil {
							pixels, decodeErr := base64.StdEncoding.DecodeString(image.Data)
							err = decodeErr
							if err == nil {
								err = os.WriteFile(filepath.Join(output, fmt.Sprintf("reply-%d.png", width)), pixels, 0644)
							}
						}
					}
					if err != nil {
						http.Error(w, err.Error(), 500)
					} else {
						w.WriteHeader(http.StatusNoContent)
					}
				case "/":
					recorder := httptest.NewRecorder()
					app.ServeHTTP(recorder, r)
					for key, values := range recorder.Header() {
						w.Header()[key] = values
					}
					w.Header().Del("Content-Length")
					w.Write(bytes.Replace(recorder.Body.Bytes(), []byte("</body>"), []byte(`<script>localStorage.setItem("spool.ui-preferences.v1",JSON.stringify({theme:"dark",language:"en"}));</script><script src="/smoke/probe.js"></script></body>`), 1))
				default:
					if r.Method == "POST" && r.URL.Path == "/api/chats/"+chat.ID+"/fork" {
						recorder := httptest.NewRecorder()
						app.ServeHTTP(recorder, r)
						var created chatmodel.Session
						_ = json.Unmarshal(recorder.Body.Bytes(), &created)
						forkMu.Lock()
						forkID = created.ID
						forkRequests++
						forkMu.Unlock()
						for key, values := range recorder.Header() {
							w.Header()[key] = values
						}
						w.WriteHeader(recorder.Code)
						w.Write(recorder.Body.Bytes())
						return
					}
					app.ServeHTTP(w, r)
				}
			}))
			t.Cleanup(func() { _ = app.Close(); server.Close() })
			log, err := os.Create(filepath.Join(output, fmt.Sprintf("browser-%d.log", width)))
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			command := exec.Command(chrome, "--headless", "--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--disable-component-update", "--disable-sync", "--disable-extensions", "--disable-breakpad", "--remote-debugging-port=0", "--user-data-dir="+driver.profile, server.URL+"/smoke/login")
			command.Stdout, command.Stderr = log, log
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			defer driver.stop(command)
			select {
			case report := <-reports:
				data, _ := json.MarshalIndent(report, "", "  ")
				os.WriteFile(filepath.Join(output, fmt.Sprintf("browser-%d.json", width)), data, 0644)
				if report["complete"] != true || report["error"] != nil {
					t.Fatalf("fork browser: %s", data)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("fork browser did not report; inspect", log.Name())
			}
		})
	}
}
