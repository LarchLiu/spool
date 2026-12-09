package workspace

import (
	"bytes"
	"context"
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

	"github.com/coder/websocket"

	chatmodel "spool/internal/model"
)

// One browser path through messaging, reconnect and revocation. Permission
// matrices and message isolation are covered by backend tests.
func TestRealtimeBrowser(t *testing.T) {
	chrome := os.Getenv("CHROME_BIN")
	if chrome == "" {
		t.Skip("set CHROME_BIN to run the real-browser WebSocket smoke")
	}
	for _, width := range []int{1440, 390} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			localSessionHomes(t)
			s := testStore(t)
			alice, bob := testUser(t, s, "alice"), testUser(t, s, "bob")
			project := testProject(t, s, alice, bob)
			project.SharedChats = true
			if _, err := s.SaveProject(project); err != nil {
				t.Fatal(err)
			}
			testAgent(t, s)
			chat, err := s.CreateChat(bob.ID, project.ID, chatmodel.BackendCodex)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.Exec(`UPDATE sessions SET title='Shared chat' WHERE id=?`, chat.ID); err != nil {
				t.Fatal(err)
			}
			a := NewApp(s, &fakeRunner{}, "", "")
			cookie, _ := loginRequest(t, a, alice.Username)
			bobCookie, bobCSRF := loginRequest(t, a, bob.Username)
			probe, err := os.ReadFile("testdata/realtime-browser.js")
			if err != nil {
				t.Fatal(err)
			}
			reports := make(chan map[string]any, 1)
			var peer *websocket.Conn
			var actionMu sync.Mutex
			driver := &browserDriver{profile: t.TempDir()}
			output := filepath.Join("..", "..", "build", "artifacts", "realtime")
			if err := os.MkdirAll(output, 0755); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/smoke/browser":
					var commands []browserCommand
					if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&commands); err != nil ||
						len(commands) != 1 || commands[0].Method != "Emulation.setDeviceMetricsOverride" {
						http.Error(w, "invalid viewport command", http.StatusBadRequest)
						return
					}
					ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
					defer cancel()
					result, err := driver.run(ctx, commands)
					if err != nil {
						http.Error(w, err.Error(), http.StatusInternalServerError)
					} else {
						w.Header().Set("Content-Type", "application/json")
						w.Write(result)
					}
					return
				case "/smoke/login":
					http.SetCookie(w, cookie)
					http.Redirect(w, r, "/?chat="+chat.ID, http.StatusFound)
					return
				case "/smoke/probe.js":
					w.Header().Set("Content-Type", "text/javascript")
					fmt.Fprintf(w, "window.smokeWidth = %d; window.smokeChat = %q;\n", width, chat.ID)
					w.Write(probe)
					return
				case "/smoke/report":
					var report map[string]any
					if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&report); err != nil {
						http.Error(w, "invalid browser report", http.StatusBadRequest)
						return
					}
					select {
					case reports <- report:
					case <-r.Context().Done():
					}
					w.WriteHeader(http.StatusNoContent)
					return
				case "/smoke/action":
					actionMu.Lock()
					defer actionMu.Unlock()
					ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
					defer cancel()
					var err error
					switch step := r.URL.Query().Get("step"); step {
					case "message", "after-reconnect":
						text := "Hello from Bob <script>not executable</script>"
						if step == "after-reconnect" {
							text = "After reconnect"
						}
						body, _ := json.Marshal(realtimeInput{Type: "direct_message", RequestID: chatmodel.NewID(), To: alice.ID, Text: text, Visible: true})
						err = peer.Write(ctx, websocket.MessageText, body)
					case "received":
						for {
							var data []byte
							_, data, err = peer.Read(ctx)
							if err != nil {
								break
							}
							var event realtimeMessage
							if err = json.Unmarshal(data, &event); err != nil {
								break
							}
							if event.Type == "direct_message" {
								var message directMessage
								if err = json.Unmarshal(event.Data, &message); err != nil {
									break
								}
								if message.From == alice.ID && message.To == bob.ID && message.Text == "Browser reply" {
									break
								}
							}
						}
					case "rename":
						_, err = s.db.Exec(`UPDATE sessions SET title='Renamed after reconnect',updated_at=updated_at+1 WHERE id=?`, chat.ID)
						s.notify(err, changeNavigation)
					case "revoke":
						project.Members = []string{bob.ID}
						_, err = s.SaveProject(project)
					default:
						http.Error(w, "unknown action", http.StatusBadRequest)
						return
					}
					if err != nil {
						http.Error(w, err.Error(), http.StatusInternalServerError)
					} else {
						w.WriteHeader(http.StatusNoContent)
					}
					return
				case "/":
					recorder := httptest.NewRecorder()
					a.ServeHTTP(recorder, r)
					for key, value := range recorder.Header() {
						w.Header()[key] = value
					}
					w.Header().Del("Content-Length")
					w.Write(bytes.Replace(recorder.Body.Bytes(), []byte("</body>"), []byte(`<script src="/smoke/probe.js"></script></body>`), 1))
					return
				}
				a.ServeHTTP(w, r)
			}))
			t.Cleanup(func() {
				actionMu.Lock()
				if peer != nil {
					peer.CloseNow()
				}
				actionMu.Unlock()
				a.Close()
				server.Close()
			})
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			peer, _, err = websocket.Dial(ctx, server.URL+"/api/events", &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {bobCookie.String()}, "Origin": {server.URL}}})
			if err != nil {
				t.Fatal(err)
			}
			hello, _ := json.Marshal(realtimeInput{Type: "hello", CSRF: bobCSRF, Visible: true})
			if err := peer.Write(ctx, websocket.MessageText, hello); err != nil {
				t.Fatal(err)
			}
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
			var report map[string]any
			select {
			case report = <-reports:
			case <-time.After(30 * time.Second):
				ctx, done := context.WithTimeout(t.Context(), 5*time.Second)
				state, err := driver.run(ctx, []browserCommand{{Method: "Runtime.evaluate", Params: map[string]any{
					"expression": "JSON.stringify({url: location.href, ready: document.readyState, report: window.smokeReport, socket: window.workspaceSocket?.readyState})", "returnByValue": true,
				}}})
				done()
				if err == nil {
					os.WriteFile(filepath.Join(output, fmt.Sprintf("browser-%d-state.json", width)), state, 0644)
					t.Logf("browser state: %s", state)
				}
				t.Fatal("browser did not report; inspect", log.Name())
			}
			data, _ := json.MarshalIndent(report, "", "  ")
			os.WriteFile(filepath.Join(output, fmt.Sprintf("browser-%d.json", width)), data, 0644)
			if report["error"] != nil {
				t.Fatalf("browser probe failed: %s", data)
			}
			if report["viewportWidth"] != float64(width) {
				t.Errorf("viewport width = %v, want %d", report["viewportWidth"], width)
			}
			for _, check := range []string{"connected", "received", "sent", "reconnected", "receivedAfterReconnect", "revoked"} {
				if report[check] != true {
					t.Errorf("%s failed: %s", check, data)
				}
			}
		})
	}
}
