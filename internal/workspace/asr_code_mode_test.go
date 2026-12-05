package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"spool/internal/asr"
	chatmodel "spool/internal/model"
)

func TestASRCodeModeRequiresExactPrivateListenerAndNativeSession(t *testing.T) {
	store := testStore(t)
	app := NewApp(store, &fakeRunner{}, "", "")
	owner := testUser(t, store, "owner")
	other := testUser(t, store, "other")
	project := testProject(t, store, owner, other)
	chat, err := store.CreateChat(owner.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	ownerToken, _, err := store.login(owner.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	otherOwnerLogin, _, err := store.login(owner.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	otherToken, _, err := store.login(other.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{Store: store}
	app.desktopCodeMode = &service.desktopCodeModeHost
	app.asr = asr.New(t.TempDir(), nil)
	app.beginASRRepair = service.beginCodeModeASRRepair
	service.ConfigureDesktopCodeMode("fixture", func(context.Context, string, DesktopCodeModeChange) bool { return false }, nil)
	service.SetDesktopCodeModeSession(ownerToken)
	private, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = private.Close() })
	otherListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = otherListener.Close() })
	server := &http.Server{
		BaseContext: privateDesktopBaseContext(private),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			identity, err := app.identity(r)
			if err != nil {
				http.Error(w, "login required", http.StatusUnauthorized)
				return
			}
			if len(app.asrCodeModeCapabilities(agentMCPGrant{identity: identity, chat: chat.ID, ctx: r.Context()})) == 0 {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusOK)
		}),
	}
	done := make(chan struct{}, 2)
	for _, listener := range []net.Listener{private, otherListener} {
		go func() { _ = server.Serve(listener); done <- struct{}{} }()
	}
	t.Cleanup(func() { _ = server.Close(); <-done; <-done })
	for _, tc := range []struct {
		name, token, forwarded string
		listener               net.Listener
		want                   int
	}{
		{"native session", ownerToken, "", private, http.StatusOK},
		{"network listener on loopback", ownerToken, "", otherListener, http.StatusForbidden},
		{"forwarded private listener", ownerToken, "for=192.0.2.12", private, http.StatusForbidden},
		{"different session for same user", otherOwnerLogin, "", private, http.StatusForbidden},
		{"different user", otherToken, "", private, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+tc.listener.Addr().String(), nil)
			if err != nil {
				t.Fatal(err)
			}
			req.AddCookie(&http.Cookie{Name: authCookie, Value: tc.token})
			if tc.forwarded != "" {
				req.Header.Set("Forwarded", tc.forwarded)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != tc.want {
				t.Fatalf("got %d, want %d", res.StatusCode, tc.want)
			}
		})
	}
	req := localRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: authCookie, Value: ownerToken})
	identity, err := app.identity(req.WithContext(privateDesktopBaseContext(private)(private)))
	if err != nil {
		t.Fatal(err)
	}
	identity.User.SourceServerID = "federated-peer"
	if app.canUseDesktopCodeMode(identity) {
		t.Fatal("federated identity acquired host authority")
	}
}

func TestASRCodeModeRepairRequiresNativeApprovalAndCurrentBinding(t *testing.T) {
	store := testStore(t)
	app := NewApp(store, &fakeRunner{}, "", "")
	owner := testUser(t, store, "owner")
	project := testProject(t, store, owner)
	chat, err := store.CreateChat(owner.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	token, id, err := store.login(owner.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	id.privateDesktopIngress = true
	turn, err := store.beginTurnBy(chat.ID, "Repair ASR", chatmodel.BackendCodex, "ask", nil, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	app.live[chat.ID] = turn
	config, release, err := app.agentMCPGrant(t.Context(), id, chat.ID, turn.ID)
	if err != nil || config == nil {
		t.Fatalf("no Code Mode grant: %v", err)
	}
	defer release()
	t.Cleanup(func() { _ = app.Close() })
	app.agentMCP.mu.Lock()
	grant := *app.agentMCP.grants[tokenHash(config.Token)]
	app.agentMCP.mu.Unlock()
	service := &Service{Store: store}
	app.desktopCodeMode = &service.desktopCodeModeHost
	root := t.TempDir()
	app.asr = asr.New(root, nil)
	if !app.asr.DialogueOnlineInstallAvailable() {
		t.Skip("this host has no online ASR packages")
	}
	binary := "sherpa-onnx-offline"
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	for _, name := range []string{filepath.Join("bin", binary), "models/sensevoice-small-int8/model.int8.onnx", "models/sensevoice-small-int8/tokens.txt"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("synthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var installed atomic.Int32
	app.beginASRRepair = func(ctx context.Context, got *App, identity authIdentity, commit desktopCodeModeCommit) error {
		if got != app || identity.TokenHash != tokenHash(token) || ctx.Err() != nil {
			return errors.New("incorrect authorized installer binding")
		}
		return commit(func() error { installed.Add(1); return nil })
	}
	var prompts atomic.Int32
	bind := func(confirm func() bool) []codeModeCapability {
		service.ConfigureDesktopCodeMode("fixture", func(_ context.Context, hash string, change DesktopCodeModeChange) bool {
			if hash != tokenHash(token) || !change.RepairMeetingTranscription {
				return false
			}
			prompts.Add(1)
			return confirm()
		}, nil)
		service.SetDesktopCodeModeSession(token)
		return app.asrCodeModeCapabilities(grant)
	}
	caps := bind(func() bool { return false })
	if len(caps) != 2 || caps[0].ID != "asr.status" || caps[1].ID != "asr.request_repair" {
		t.Fatalf("unexpected ASR capabilities: %+v", caps)
	}
	args := json.RawMessage(`{}`)
	got, err := caps[0].Call(t.Context(), args)
	status, ok := got.(asrCodeModeStatus)
	body, _ := json.Marshal(got)
	if err != nil || !ok || !status.Installed || !status.RepairAvailable || status.MeetingTranscriptionInstalled || strings.Contains(string(body), root) {
		t.Fatalf("unexpected ASR status: %s, %v", body, err)
	}
	if _, err := caps[1].Call(t.Context(), json.RawMessage(`{"path":"local-dir"}`)); err == nil || prompts.Load() != 0 {
		t.Fatal("invalid request reached the native prompt")
	}
	if _, err := caps[1].Call(t.Context(), args); err == nil || prompts.Load() != 1 || installed.Load() != 0 {
		t.Fatal("repair did not require approval")
	}
	caps = bind(func() bool {
		service.SetDesktopCodeModeSession("")
		service.SetDesktopCodeModeSession(token)
		return true
	})
	if _, err := caps[1].Call(t.Context(), args); !errors.Is(err, errDesktopCodeModeDenied) || installed.Load() != 0 {
		t.Fatalf("repair accepted confirmation from an expired binding: %v", err)
	}
	caps = bind(func() bool { return true })
	if _, err := caps[1].Call(t.Context(), args); err != nil || installed.Load() != 1 {
		t.Fatalf("repair did not reach its installer after approval: %v", err)
	}

	// Exercise the actual service path with an already-canceled installation
	// context: the worker publishes a failure without downloading anything.
	installCtx, stop := context.WithCancel(t.Context())
	stop()
	service.ctx, service.app, service.asr = installCtx, app, app.asr
	app.beginASRRepair = func(ctx context.Context, got *App, identity authIdentity, commit desktopCodeModeCommit) error {
		return service.beginCodeModeASRRepair(ctx, got, identity, func(reserve func() error) error {
			// A foreign steer arriving after native approval must prevent the
			// actual reservation, even once the service/manager are ready.
			app.suspendAgentMCPForSteer(chat.ID, turn.ID, "foreign-steer", &id, nil)
			return commit(reserve)
		})
	}
	if _, err := caps[1].Call(t.Context(), args); !errors.Is(err, errDesktopCodeModeDenied) || app.asr.BaseStatus().Installing {
		t.Fatalf("foreign steer did not prevent a confirmed repair from starting: %v", err)
	}
	app.settleAgentMCPForSteer(chat.ID, turn.ID, "foreign-steer", false)
	app.beginASRRepair = service.beginCodeModeASRRepair
	if _, err := caps[1].Call(t.Context(), args); err != nil {
		t.Fatalf("approved repair did not schedule a service worker: %v", err)
	}
	service.workers.Wait()
	got, err = caps[0].Call(t.Context(), args)
	status, ok = got.(asrCodeModeStatus)
	if err != nil || !ok || status.Installing || status.RepairError == "" {
		t.Fatalf("status did not report completion with an error: %+v, %v", got, err)
	}
	if err := store.logout(id.TokenHash); err != nil {
		t.Fatal(err)
	}
	if _, err := caps[0].Call(t.Context(), args); !errors.Is(err, errDesktopCodeModeDenied) {
		t.Fatalf("stale grant still read host status: %v", err)
	}
}
