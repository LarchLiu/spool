package main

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

	"github.com/egoist/mygo"
	"spool/internal/issues"
)

func TestSmokeStartupDoesNotProbeHostAccountsOrDefaultSession(t *testing.T) {
	p := &panel{}
	p.isolateSmokeStartup()
	if !p.sessionsEphemeral || p.smokeSession == nil || !p.smokeSession.IsEphemeral() || p.smokeSession == mygo.DefaultSession() {
		t.Fatal("smoke did not initialize an isolated native session")
	}
	if p.privateWebViewOptions().Page.Session != p.smokeSession || p.desktopServerSession(desktopServer{ID: localDesktopServer}) != p.smokeSession {
		t.Fatal("private settings/dialog and local chat do not share the smoke session")
	}
	remote := p.desktopServerSession(desktopServer{ID: "smoke-remote", Address: "https://smoke.invalid"})
	if !remote.IsEphemeral() || remote == mygo.DefaultSession() || remote == p.smokeSession {
		t.Fatal("remote smoke page may read another session")
	}
	if p.notificationCookies == nil {
		t.Fatal("smoke may fall back to the system cookie store")
	}
	cookies, err := p.desktopSessionCookies("http://127.0.0.1:1")
	if err != nil || len(cookies) != 0 {
		t.Fatalf("anonymous smoke must not read native cookies: %v", err)
	}
	if p.github.status.State != issues.CLIMissing || !p.github.disabled {
		t.Fatal("smoke has no read-only GitHub fixture")
	}
	// 没有 service/window 仍可调用启动刷新，证明不会取真实命令或进入原生 UI。
	p.refreshGitHubCLI()
	p.github.refresh(func(context.Context, string, string, ...string) ([]byte, error) {
		t.Error("smoke ran a GitHub command")
		return nil, nil
	}, func(func()) { t.Error("smoke queued a GitHub refresh") })
	chat := &desktopServerChat{}
	p.prepareDesktopChatSession(localDesktopServer, chat)
	if !chat.sessionReady || chat.sessionPreparing {
		t.Fatal("smoke attempted cookie migration instead of starting anonymously")
	}
	if p.github.pending || p.loginItem().OpenAtLogin() {
		t.Fatal("smoke started a host account/startup probe")
	}
	if err := p.loginItem().SetOpenAtLogin(true); err == nil {
		t.Fatal("smoke may register a real login item")
	}
	ordinary := &panel{}
	if ordinary.privateWebViewOptions().Page.Session != nil {
		t.Fatal("ordinary desktop session changed")
	}
}

func TestPersonalizationSmokeRequiresReleaseIsolation(t *testing.T) {
	for _, test := range []struct {
		report, history string
		enabled, valid  bool
	}{
		{valid: true},
		{enabled: true},
		{report: "probe.json", valid: true},
		{report: "probe.json", enabled: true, valid: true},
		{report: "probe.json", history: "history.json", enabled: true},
	} {
		if err := validatePersonalizationSmoke(test.report, test.enabled, test.history); (err == nil) != test.valid {
			t.Fatalf("unexpected personalization smoke flag validation: %+v: %v", test, err)
		}
	}
}

func TestPersonalizationSmokeSnapshotIsOptIn(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		raw, err := json.Marshal(settingsSnapshot{PersonalizationSmoke: enabled})
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		value, exists := fields["personalization_smoke"]
		if exists != enabled || (enabled && value != true) {
			t.Fatal("personalization smoke flag must be omitted unless explicitly enabled")
		}
	}
}

func TestSmokeReleaseHistoryFixture(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	for _, body := range []string{`{`, `{}`, `{"current_version":"1.0.0","target_version":"2.0.0","releases":[]}`} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadSmokeReleaseHistory(path); err == nil {
			t.Fatal("invalid smoke fixture accepted:", body)
		}
	}
	if err := os.WriteFile(path, []byte(`{"current_version":"1.0.0","target_version":"2.0.0","releases":[{"version":"2.0.0"},{"version":"1.1.0"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	history, err := loadSmokeReleaseHistory(path)
	if err != nil || history.CurrentVersion != "1.0.0" || len(history.Releases) != 2 {
		t.Fatalf("smoke fixture lost release history: %+v, %v", history, err)
	}
}

func TestReleaseProbeChecksHealthAndEmbeddedPWA(t *testing.T) {
	var broken, missingVersion atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			w.Write([]byte(`{"ok":true}`))
		case "/":
			if !broken.Load() {
				w.Write([]byte("<title>Spool · Chat</title>"))
			}
		case "/manifest.webmanifest":
			w.Write([]byte(`{"name":"Spool"}`))
		case "/api/version":
			if missingVersion.Load() {
				http.NotFound(w, r)
			} else {
				w.Write([]byte(`{"version":"9.8.7"}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	address := strings.TrimPrefix(server.URL, "http://")
	if err := probeWeb(context.Background(), address); err != nil {
		t.Fatal(err)
	}
	missingVersion.Store(true)
	if err := probeWeb(context.Background(), address); err == nil {
		t.Fatal("missing current version passed release probe")
	}
	missingVersion.Store(false)
	broken.Store(true)
	if err := probeWeb(context.Background(), address); err == nil {
		t.Fatal("empty embedded frontend passed release probe")
	}
}
