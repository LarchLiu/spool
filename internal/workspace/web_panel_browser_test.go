package workspace

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestWebPanelSecurityPolicy(t *testing.T) {
	app := NewApp(testStore(t), &fakeRunner{}, "", "")
	t.Cleanup(func() { app.Close() })
	response := httptest.NewRecorder()
	app.ServeHTTP(response, localRequest(http.MethodGet, "/", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("workspace response: %d", response.Code)
	}
	directives := map[string]string{}
	for directive := range strings.SplitSeq(response.Header().Get("Content-Security-Policy"), ";") {
		name, sources, _ := strings.Cut(strings.TrimSpace(directive), " ")
		directives[name] = sources
	}
	if directives["frame-src"] != "'self' http: https:" {
		t.Fatalf("Web panel must be allowed to load HTTP(S) frames: %q", directives["frame-src"])
	}
	for name, want := range map[string]string{
		"default-src":     "'self'",
		"script-src":      "'self'",
		"frame-ancestors": "'none'",
		"form-action":     "'self'",
	} {
		if directives[name] != want {
			t.Errorf("workspace %s = %q, want %q", name, directives[name], want)
		}
	}
	if response.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatal("the workspace itself must still reject framing")
	}
	if response.Header().Get("Permissions-Policy") != "microphone=(self)" || response.Header().Get("Feature-Policy") != "microphone 'self'" {
		t.Fatal("workspace must not delegate its microphone permission to external frames")
	}
}

// Build frontend/ first. Use the real workspace response, policy, login and
// sidebar; a second server represents an unrelated site without network access.
func TestWebPanelBrowser(t *testing.T) {
	if os.Getenv("SPOOL_WEB_PANEL_BROWSER") != "1" {
		t.Skip("set SPOOL_WEB_PANEL_BROWSER=1 for the production Web panel browser check")
	}
	store := testStore(t)
	user := testUser(t, store, "web-panel-fixture")
	testProject(t, store, user)
	app := NewApp(store, &fakeRunner{}, "", "")
	t.Cleanup(func() { app.Close() })
	server := httptest.NewServer(app)
	t.Cleanup(server.Close)
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/blocked" {
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
			fmt.Fprint(w, "<!doctype html><h1>External only</h1>")
			return
		}
		fmt.Fprint(w, `<!doctype html><h1>External Web panel</h1><button onclick="this.textContent='Page state retained'">Change page state</button><p id="isolation"></p><script>try{parent.document.body;document.querySelector('#isolation').textContent='Workspace exposed'}catch{document.querySelector('#isolation').textContent='Workspace isolated'}</script>`)
	}))
	t.Cleanup(external.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "bun", "--install=fallback", "testdata/web-panel-browser.mjs", server.URL, external.URL, user.Username)
	command.Env = os.Environ()
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("production Web panel browser: %v\n%s", err, output)
	}
	t.Log(string(output))
}
