package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

func serveBrowserSmokePreferences(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/javascript")
	_, _ = w.Write([]byte(`localStorage.setItem("spool.ui-preferences.v1",JSON.stringify({theme:"dark",language:"en"}));`))
}

// A synchronous same-origin script sets the fixture language before application
// modules run, while preserving the production CSP prohibition on inline scripts.
func browserSmokePage(page []byte) []byte {
	page = bytes.Replace(page, []byte("<head>"), []byte(`<head><script src="/smoke/preferences.js"></script>`), 1)
	return bytes.Replace(page, []byte("</body>"), []byte(`<script src="/smoke/probe.js"></script></body>`), 1)
}

type browserCommand struct {
	Method string         `json:"method"`
	Params map[string]any `json:"params"`
}

type browserDriver struct {
	profile    string
	targetID   string
	mu         sync.Mutex
	connection *websocket.Conn
	nextID     int
}

func (driver *browserDriver) close() {
	driver.mu.Lock()
	defer driver.mu.Unlock()
	if driver.connection != nil {
		driver.connection.CloseNow()
	}
}

// Let Chrome stop its renderer and profile writers before TempDir removes the
// profile. Killing only the browser process can leave those children running.
func (driver *browserDriver) stop(command *exec.Cmd) {
	done := make(chan struct{})
	go func() { _ = command.Wait(); close(done) }()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_, _ = driver.run(ctx, []browserCommand{{Method: "Browser.close"}})
	cancel()
	driver.close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = command.Process.Kill()
		<-done
	}
}

func browserPage(ctx context.Context, profile, targetID string) (string, error) {
	port, err := os.ReadFile(filepath.Join(profile, "DevToolsActivePort"))
	if err != nil {
		return "", err
	}
	address := "http://127.0.0.1:" + strings.SplitN(string(port), "\n", 2)[0]
	request, err := http.NewRequestWithContext(ctx, "GET", address+"/json/list", nil)
	if err != nil {
		return "", err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	var targets []struct {
		ID   string `json:"id"`
		Type string `json:"type"`
		URL  string `json:"webSocketDebuggerUrl"`
	}
	if err = json.NewDecoder(response.Body).Decode(&targets); err != nil {
		return "", err
	}
	var target string
	for _, entry := range targets {
		if entry.Type == "page" && (targetID == "" || entry.ID == targetID) {
			target = entry.URL
			break
		}
	}
	if target == "" {
		return "", fmt.Errorf("browser page target unavailable")
	}
	return target, nil
}

// Keep the CDP session alive across requests so viewport overrides survive until
// explicitly cleared. Real input exercises pointer capture and hit testing.
func (driver *browserDriver) run(ctx context.Context, commands []browserCommand) (json.RawMessage, error) {
	driver.mu.Lock()
	defer driver.mu.Unlock()
	if driver.connection == nil {
		target, err := browserPage(ctx, driver.profile, driver.targetID)
		if err != nil {
			return nil, err
		}
		connection, _, err := websocket.Dial(ctx, target, nil)
		if err != nil {
			return nil, err
		}
		connection.SetReadLimit(8 << 20)
		driver.connection = connection
	}
	connection := driver.connection
	var result json.RawMessage
	for _, command := range commands {
		driver.nextID++
		id := driver.nextID
		data, err := json.Marshal(map[string]any{"id": id, "method": command.Method, "params": command.Params})
		if err != nil {
			return nil, err
		}
		if err = connection.Write(ctx, websocket.MessageText, data); err != nil {
			return nil, err
		}
		for {
			_, data, err = connection.Read(ctx)
			if err != nil {
				return nil, err
			}
			var reply struct {
				ID     int             `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  json.RawMessage `json:"error"`
			}
			if err = json.Unmarshal(data, &reply); err != nil {
				return nil, err
			}
			if reply.ID != id {
				continue
			}
			if len(reply.Error) > 0 {
				return nil, fmt.Errorf("%s: %s", command.Method, reply.Error)
			}
			result = reply.Result
			break
		}
	}
	return result, nil
}
