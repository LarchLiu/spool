package workspace

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"strings"
	"testing"
	"time"
)

func requestADBPairing(f *adbBridgeFixture, cookie *http.Cookie, csrf, device string, sequence int) (int, []byte) {
	w := apiRequest(f.app, "POST", "/api/adb/pairings", fmt.Sprintf(`{"device":%q,"sequence":%d}`, device, sequence), cookie, csrf)
	return w.Code, w.Body.Bytes()
}

func createADBPairing(t *testing.T, f *adbBridgeFixture, cookie *http.Cookie, csrf, device string, sequence int) adbPairing {
	t.Helper()
	status, body := requestADBPairing(f, cookie, csrf, device, sequence)
	var pairing adbPairing
	if status != 200 || json.Unmarshal(body, &pairing) != nil || pairing.ID == "" || !strings.HasPrefix(pairing.Service, "spool-") ||
		pairing.RemainingMS <= 0 || pairing.RemainingMS > adbPairingLifetime.Milliseconds() || pairing.QR != "" || strings.Contains(string(body), `"password"`) {
		t.Fatalf("create invitation: status=%d, id=%q, remaining=%d", status, pairing.ID, pairing.RemainingMS)
	}
	return pairing
}

func TestADBPairingInvitationsFollowAccountAndServer(t *testing.T) {
	t.Parallel()
	f := newADBBridgeFixture(t)
	f.enable(true)
	f.user("alice", true)
	f.user("bob", true)
	phone, phoneCSRF := loginRequest(t, f.app, "alice")
	desktop, desktopCSRF := loginRequest(t, f.app, "alice")
	bob, _ := loginRequest(t, f.app, "bob")
	desktopStream := realtimeConnect(t, f.server, desktop, desktopCSRF, true)
	realtimeReady(t, desktopStream)
	pairing := createADBPairing(t, f, phone, phoneCSRF, "Pixel test", 1)
	message := realtimeUntil(t, desktopStream, func(m realtimeMessage) bool { return m.Type == "adb_pairings" })
	var invitations []adbPairing
	if json.Unmarshal(message.Data, &invitations) != nil || len(invitations) != 1 || invitations[0].ID != pairing.ID ||
		invitations[0].RemainingMS <= 0 || invitations[0].RemainingMS > pairing.RemainingMS || strings.Contains(string(message.Data), `"password"`) {
		t.Fatal("the other login did not receive its invitation")
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(invitations[0].QR, "data:image/png;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = png.Decode(strings.NewReader(string(data))); err != nil {
		t.Fatal(err)
	}
	for _, cookie := range []*http.Cookie{bob, nil} {
		w := apiRequest(f.app, "GET", "/api/adb/pairings", "", cookie, "")
		if cookie == nil && w.Code != 401 || cookie != nil && strings.TrimSpace(w.Body.String()) != "[]" {
			t.Fatalf("another identity saw invitations (%d)", w.Code)
		}
	}
	other := NewApp(f.store, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = other.Close() })
	if w := apiRequest(other, "GET", "/api/adb/pairings", "", desktop, ""); strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatal("invitation leaked to another server")
	}
	if w := apiRequest(f.app, "POST", "/api/adb/pairings/"+pairing.ID, `{}`, desktop, desktopCSRF); w.Code != 404 {
		t.Fatal("another login cancelled the phone request")
	}
	// 即使扫码页面知道邀请 ID，也只有发起登录能够消费它。
	f.open(desktop).withInvitation(desktopCSRF, pairing.ID).expectError("invitation_expired")
	client := f.open(phone).withInvitation(phoneCSRF, pairing.ID)
	client.expect("ready")
	client.expect("paired")
	client.expectClosed()
	message = realtimeUntil(t, desktopStream, func(m realtimeMessage) bool { return m.Type == "adb_pairings" })
	if string(message.Data) != "[]" {
		t.Fatal("consumption did not close the QR on other clients")
	}
	f.open(phone).withInvitation(phoneCSRF, pairing.ID).expectError("invitation_expired")
	codes := f.adb.pairings()
	if len(codes) != 1 || len(codes[0]) != 12 {
		t.Fatal("host ADB did not use the server credential exactly once")
	}
	manual := f.open(phone)
	manual.say(adbBridgeHello{Type: "pair", CSRF: phoneCSRF, Code: codes[0]})
	manual.expectError("invalid")
}

func (c *adbBridgeClient) withInvitation(csrf, invitation string) *adbBridgeClient {
	c.say(adbBridgeHello{Type: "pair_invitation", CSRF: csrf, Invitation: invitation, Code: "012345"})
	return c
}

func TestADBPairingExpiryRevocationAndCSRF(t *testing.T) {
	t.Parallel()
	f := newADBBridgeFixture(t)
	f.enable(true)
	alice := f.user("alice", true)
	phone, csrf := loginRequest(t, f.app, "alice")
	desktop, _ := loginRequest(t, f.app, "alice")
	if status, _ := requestADBPairing(f, phone, "", "phone", 1); status != 403 {
		t.Fatalf("missing CSRF: %d", status)
	}
	for i, scenario := range []string{"expired", "dismissed", "host-revoked", "grant-revoked", "signed-out"} {
		pairing := createADBPairing(t, f, phone, csrf, "Pixel test", i+1)
		switch scenario {
		case "expired":
			f.app.adbPairingMu.Lock()
			for key, value := range f.app.adbPairings {
				if value.ID == pairing.ID {
					value.expiresAt = time.Now().Add(-time.Second)
					f.app.adbPairings[key] = value
				}
			}
			f.app.adbPairingMu.Unlock()
		case "dismissed":
			if w := apiRequest(f.app, "POST", "/api/adb/pairings/"+pairing.ID, `{}`, phone, csrf); w.Code != 200 {
				t.Fatalf("dismiss: %d", w.Code)
			}
		case "host-revoked":
			f.enable(false)
			f.enable(true)
		case "grant-revoked":
			f.grant(alice, false)
			f.grant(alice, true)
			phone, csrf = loginRequest(t, f.app, "alice")
			desktop, _ = loginRequest(t, f.app, "alice")
		case "signed-out":
			if err := f.store.logout(tokenHash(phone.Value)); err != nil {
				t.Fatal(err)
			}
		}
		// 在任何快照清理之前尝试消费，确保真正的配对入口独立校验。
		if scenario == "signed-out" {
			f.refuses(phone, f.server.URL, 401, scenario)
		} else {
			f.open(phone).withInvitation(csrf, pairing.ID).expectError("invitation_expired")
		}
		if w := apiRequest(f.app, "GET", "/api/adb/pairings", "", desktop, ""); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Fatalf("%s kept invitation (status %d)", scenario, w.Code)
		}
	}
	if len(f.adb.pairings()) != 0 {
		t.Fatal("invalid invitation reached host ADB")
	}
}

func TestADBPairingLateCreationCannotReplaceOrReviveANewerInvitation(t *testing.T) {
	t.Parallel()
	f := newADBBridgeFixture(t)
	f.enable(true)
	f.user("alice", true)
	phone, csrf := loginRequest(t, f.app, "alice")
	status := func(sequence, want int) {
		t.Helper()
		if got, _ := requestADBPairing(f, phone, csrf, "phone", sequence); got != want {
			t.Fatalf("create sequence %d: got %d, want %d", sequence, got, want)
		}
	}
	newer := createADBPairing(t, f, phone, csrf, "phone", 3)
	status(1, http.StatusConflict)
	status(3, http.StatusConflict)
	w := apiRequest(f.app, "GET", "/api/adb/pairings", "", phone, "")
	var visible []adbPairing
	if json.Unmarshal(w.Body.Bytes(), &visible) != nil || len(visible) != 1 || visible[0].ID != newer.ID {
		t.Fatal("late create replaced the current invitation")
	}
	if w := apiRequest(f.app, "POST", "/api/adb/pairings/"+newer.ID, `{}`, phone, csrf); w.Code != 200 {
		t.Fatalf("dismiss: %d", w.Code)
	}
	status(2, http.StatusConflict)
	status(4, http.StatusOK)
}

func TestADBPairingSnapshotDoesNotDeleteAnInvitationFromTheNewHostEpoch(t *testing.T) {
	t.Parallel()
	f := newADBBridgeFixture(t)
	f.enable(true)
	f.user("alice", true)
	phone, csrf := loginRequest(t, f.app, "alice")
	id, err := f.store.authenticate(phone.Value)
	if err != nil {
		t.Fatal(err)
	}
	createADBPairing(t, f, phone, csrf, "old", 1)
	f.app.adbPairingMu.Lock()
	done := make(chan []adbPairing, 1)
	go func() { done <- f.app.adbPairingSnapshot(id) }()
	f.enable(false)
	f.enable(true)
	_, epoch := f.app.adbBridgeAccess()
	key := adbPairingDevice{owner: id.User.ID, target: "new"}
	f.app.adbPairings[key] = adbPairing{ID: "new", QR: "fixture", session: id.TokenHash,
		userEpoch: id.adbEpoch, hostEpoch: epoch, sequence: 2, expiresAt: time.Now().Add(adbPairingLifetime)}
	f.app.adbPairingMu.Unlock()
	if snapshot := <-done; len(snapshot) != 1 || snapshot[0].ID != "new" {
		t.Fatal("snapshot did not preserve the invitation from the new host epoch")
	}
}

func TestADBPairingQuotaIsPerAccountAndIgnoresSignedOutCreators(t *testing.T) {
	t.Parallel()
	f := newADBBridgeFixture(t)
	f.enable(true)
	f.user("alice", true)
	f.user("bob", true)
	alice, csrf := loginRequest(t, f.app, "alice")
	bob, bobCSRF := loginRequest(t, f.app, "bob")
	for i := range adbPairingPerAccount {
		createADBPairing(t, f, alice, csrf, fmt.Sprintf("phone-%d", i), 1)
	}
	if got, _ := requestADBPairing(f, alice, csrf, "extra", 1); got != http.StatusTooManyRequests {
		t.Fatalf("per-account quota: got %d", got)
	}
	createADBPairing(t, f, alice, csrf, "phone-0", 2)
	createADBPairing(t, f, bob, bobCSRF, "phone-0", 1)
	if err := f.store.logout(tokenHash(alice.Value)); err != nil {
		t.Fatal(err)
	}
	// 另一账号进行创建时，不依赖前一账号打开工作区清理旧记录。
	createADBPairing(t, f, bob, bobCSRF, "phone-1", 1)
	f.app.adbPairingMu.Lock()
	left := len(f.app.adbPairings)
	f.app.adbPairingMu.Unlock()
	if left != 2 {
		t.Fatalf("expected only Bob's two invitations; found %d records", left)
	}
}
