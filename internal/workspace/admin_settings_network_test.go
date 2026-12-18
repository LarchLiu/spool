package workspace

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/adbbridge"
	chatmodel "spool/internal/model"
	"spool/internal/tailnet"
	"spool/relay"
)

func adminSettingsWrite(t *testing.T, f adminCodeModeFixture, name string, fields map[string]any, revision bool) adminOperation {
	t.Helper()
	args := map[string]any{"request_id": chatmodel.NewID()}
	if revision {
		settings, err := f.service.adminSettings()
		if err != nil {
			t.Fatal(err)
		}
		args["revision"] = settings["revision"]
	}
	for key, value := range fields {
		args[key] = value
	}
	value, err := f.execute(t, name, args, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, false)
	if err != nil {
		t.Fatal(err)
	}
	operation := f.wait(t, adminOperationID(t, value))
	if operation.Status != "succeeded" {
		t.Fatalf("%s failed: %+v", name, operation)
	}
	return operation
}

func TestAdminSettingsWebAndTailscaleSwitchFlows(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	app := f.app
	private, _ := f.service.LocalWebURL()
	for _, enabled := range []bool{false, true} {
		adminSettingsWrite(t, f, "update", map[string]any{"patch": map[string]any{"web_enabled": enabled}}, true)
		if !f.service.Status().RestartRequired {
			t.Fatal("Web switch did not remain pending before apply")
		}
		adminSettingsWrite(t, f, "service.apply", map[string]any{"target": "web"}, true)
		value, err := f.call(t.Context(), "status", map[string]any{})
		if err != nil {
			t.Fatal(err)
		}
		web := value.(map[string]any)["web"].(map[string]any)
		if web["enabled"] != enabled || enabled && web["state"] != "listening" || !enabled && web["state"] != "disabled" || f.service.app != app {
			t.Fatalf("incorrect applied Web switch: %+v", web)
		}
		response, err := http.Get(private + "/healthz")
		if err != nil {
			t.Fatal("Web switch broke the private Desktop endpoint", err)
		}
		response.Body.Close()
		if response.StatusCode != 200 {
			t.Fatal("private Desktop endpoint stopped")
		}
	}
	var opened, closed atomic.Int32
	f.service.openTailnet = func(ctx context.Context, root string, options tailnet.Options, report func(tailnet.Status)) (tailnetConnection, error) {
		opened.Add(1)
		report(tailnet.Status{State: "NeedsLogin", AuthURL: "https://login.tailscale.com/a/settings-test"})
		<-ctx.Done()
		closed.Add(1)
		return nil, ctx.Err()
	}
	adminSettingsWrite(t, f, "update", map[string]any{"patch": map[string]any{"tsnet_enabled": true}}, true)
	if opened.Load() != 0 {
		t.Fatal("saving Tailscale enabled started the node before apply")
	}
	adminSettingsWrite(t, f, "service.apply", map[string]any{"target": "tsnet"}, true)
	waitTailnet(t, f.service, func(status ServiceStatus) bool { return status.TSNet.State == "NeedsLogin" })
	login := adminSettingsWrite(t, f, "tailscale.login", nil, true)
	if !strings.Contains(string(login.Result), "login.tailscale.com/a/settings-test") {
		t.Fatal("Tailscale enrollment link missing")
	}
	adminSettingsWrite(t, f, "update", map[string]any{"patch": map[string]any{"tsnet_enabled": false}}, true)
	adminSettingsWrite(t, f, "service.apply", map[string]any{"target": "tsnet"}, true)
	waitTailnet(t, f.service, func(status ServiceStatus) bool { return status.TSNet.State == "Disabled" && closed.Load() == 1 })
	if opened.Load() != 1 || closed.Load() != 1 || f.service.app != app {
		t.Fatal("Tailscale disable did not close its node independently")
	}
	f.service.openTailnet = func(ctx context.Context, root string, options tailnet.Options, report func(tailnet.Status)) (tailnetConnection, error) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		return &testTailnetConnection{listener: listener}, nil
	}
	adminSettingsWrite(t, f, "update", map[string]any{"patch": map[string]any{"tsnet_enabled": true, "tsnet_hostname": "remote-admin-host", "tsnet_port": 8443}}, true)
	adminSettingsWrite(t, f, "service.apply", map[string]any{"target": "tsnet"}, true)
	waitTailnet(t, f.service, func(status ServiceStatus) bool { return status.TSNet.State == "Running" })
	value, err := f.call(t.Context(), "status", map[string]any{})
	if err != nil || value.(map[string]any)["tailscale"].(map[string]any)["url"] != "https://spool.example.ts.net" {
		t.Fatalf("Tailscale accessible URL missing: %+v %v", value, err)
	}
	adminSettingsWrite(t, f, "update", map[string]any{"patch": map[string]any{"tsnet_enabled": false}}, true)
	adminSettingsWrite(t, f, "service.cancel", map[string]any{"target": "tsnet"}, true)
	settings, _ := f.service.Store.Settings()
	if !settings.TSNetEnabled || f.service.Status().RestartRequired {
		t.Fatal("cancel did not restore the active Tailscale setting")
	}
}

func TestAdminSettingsADBStatesAndDetach(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	manager := adbbridge.NewWith(nil)
	f.service.adb, f.app.adb = manager, manager
	checkState := func(want string) map[string]any {
		t.Helper()
		value, err := f.call(t.Context(), "adb.status", map[string]any{})
		if err != nil {
			t.Fatal(err)
		}
		status := value.(map[string]any)
		if status["state"] != want {
			t.Fatalf("ADB state=%+v, want %s", status, want)
		}
		body, _ := json.Marshal(status)
		if strings.Contains(string(body), f.service.Store.Root()) {
			t.Fatal("ADB state leaked a local path")
		}
		return status
	}
	checkState("disabled")
	adminSettingsWrite(t, f, "adb.set", map[string]any{"enabled": true}, false)
	checkState("adb_missing")
	host := &hostADB{}
	manager = adbbridge.NewWith(host)
	f.service.adb, f.app.adb = manager, manager
	checkState("ready")
	u := testUser(t, f.service.Store, "phone-owner")
	if _, err := f.service.Store.SaveUser(UserInput{ID: u.ID, Username: u.Username, Nickname: u.Nickname, ADBBridge: true}); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := loginRequest(t, f.app, u.Username)
	server := httptest.NewServer(f.app)
	t.Cleanup(server.Close)
	bridge := &adbBridgeFixture{t: t, app: f.app, store: f.service.Store, adb: host, server: server}
	device := bridge.attach(cookie, csrf, "usb-phone")
	serial := device.online()
	status := checkState("devices_attached")
	devices := status["devices"].([]map[string]string)
	if len(devices) != 1 || devices[0]["serial"] != serial || devices[0]["owner_id"] != u.ID || devices[0]["transport"] != "usb" {
		t.Fatalf("ADB device projection missing: %+v", status)
	}
	adminSettingsWrite(t, f, "adb.set", map[string]any{"enabled": false}, false)
	device.expectError("revoked")
	deadline := time.Now().Add(time.Second)
	for len(manager.Devices()) > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(manager.Devices()) > 0 || len(host.devices()) > 0 {
		t.Fatal("ADB disable did not detach shared devices")
	}
	checkState("disabled")
}

func TestAdminSettingsWebProxyDetectionFlow(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	proxy := detectionProxy(t, f.service, nil)
	appliedWebProxyOrigin(t, f.service, proxy.URL)
	f.service.webProxyTransport = proxy.Client().Transport
	adminSettingsWrite(t, f, "web.detect_proxy", nil, true)
	settings, err := f.service.Store.Settings()
	if err != nil || settings.WebDetectedOrigin != proxy.URL || settings.WebDetectedProxy != "127.0.0.1/32" {
		t.Fatalf("approved proxy detection did not update the applied peer: %+v %v", settings, err)
	}
	if f.service.Status().RestartRequired {
		t.Fatal("proxy detection unnecessarily required applying the entry again")
	}
}

func TestAdminSettingsRelayPairingDeviceLifecycle(t *testing.T) {
	t.Setenv("SPOOL_RELAY_REGISTRATION_TOKEN", "")
	f := newAdminCodeModeFixture(t)
	broker, token := testRelayBroker(t)
	public := httptest.NewServer(broker)
	t.Cleanup(public.Close)
	adminSettingsWrite(t, f, "update", map[string]any{"patch": map[string]any{"relay_url": public.URL, "relay_lan_port": reserveRelayPort(t, f.service)}}, true)
	adminSettingsWrite(t, f, "relay.register", map[string]any{"registration_token": token}, true)
	adminSettingsWrite(t, f, "update", map[string]any{"patch": map[string]any{"relay_enabled": true}}, true)
	adminSettingsWrite(t, f, "service.apply", map[string]any{"target": "relay"}, true)
	waitTailnet(t, f.service, func(status ServiceStatus) bool { return status.Relay.State == "connected" })
	create := func() (relay.Pairing, string) {
		t.Helper()
		op := adminSettingsWrite(t, f, "relay.pairing.create", nil, false)
		var result struct {
			InvitationID string `json:"invitation_id"`
		}
		if json.Unmarshal(op.Result, &result) != nil || result.InvitationID == "" || strings.Contains(string(op.Result), `"code"`) {
			t.Fatal("pairing code persisted in operation history")
		}
		value, err := f.call(t.Context(), "relay.pairing.get", map[string]any{"invitation_id": result.InvitationID})
		if err != nil {
			t.Fatal(err)
		}
		p, err := relay.ParsePairing(value.(map[string]any)["code"].(string))
		if err != nil || p.ExpiresAt <= time.Now().Unix() {
			t.Fatal("invalid short-lived pairing code", err)
		}
		if _, err := f.service.getAdminRelayPairing("another-administrator", result.InvitationID); err == nil {
			t.Fatal("another administrator recovered a private invitation")
		}
		return p, result.InvitationID
	}
	p, invitation := create()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	client := func(p relay.Pairing, pairing bool) *http.Client {
		t.Helper()
		config, err := relay.DeviceTLSConfig(p, key.Seed(), pairing)
		if err != nil {
			t.Fatal(err)
		}
		address := f.service.relay.lan.Addr().String()
		transport := &http.Transport{DialTLSContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&tls.Dialer{Config: config}).DialContext(ctx, network, address)
		}}
		t.Cleanup(transport.CloseIdleConnections)
		return &http.Client{Transport: transport, Timeout: 2 * time.Second}
	}
	bootstrap := client(p, true)
	if state, err := relay.PairDevice(t.Context(), bootstrap, p, "My phone"); err != nil || state != "pending" {
		t.Fatal("phone could not request pairing", state, err)
	}
	value, err := f.call(t.Context(), "relay.devices.list", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := value.(adminRelayDevices)
	if len(snapshot.Pending) != 1 || len(snapshot.Devices) != 0 || snapshot.Pending[0].ID != relay.DeviceFingerprint(key.Public().(ed25519.PublicKey)) {
		t.Fatalf("pending device missing: %+v", snapshot)
	}
	body, _ := json.Marshal(snapshot)
	if strings.Contains(string(body), `"key"`) || strings.Contains(string(body), `"admission"`) {
		t.Fatal("device list included credentials or raw keys")
	}
	request := snapshot.Pending[0]
	adminSettingsWrite(t, f, "relay.devices.decide", map[string]any{"pairing_request_id": request.RequestID, "device_id": request.ID, "approve": false}, false)
	if _, err := f.call(t.Context(), "relay.pairing.get", map[string]any{"invitation_id": invitation}); err == nil {
		t.Fatal("rejected invitation stayed readable")
	}
	p, invitation = create()
	bootstrap = client(p, true)
	if _, err := relay.PairDevice(t.Context(), bootstrap, p, "My phone"); err != nil {
		t.Fatal(err)
	}
	value, _ = f.call(t.Context(), "relay.devices.list", map[string]any{})
	request = value.(adminRelayDevices).Pending[0]
	adminSettingsWrite(t, f, "relay.devices.decide", map[string]any{"pairing_request_id": request.RequestID, "device_id": request.ID, "approve": true}, false)
	if state, err := relay.PairDevice(t.Context(), bootstrap, p, "My phone"); err != nil || state != "approved" {
		t.Fatal("phone did not receive administrator approval", state, err)
	}
	value, _ = f.call(t.Context(), "relay.devices.list", map[string]any{})
	if snapshot := value.(adminRelayDevices); len(snapshot.Devices) != 1 || len(snapshot.Pending) != 0 {
		t.Fatalf("paired device missing: %+v", snapshot)
	}
	paired := client(p, false)
	response, err := paired.Get(relay.Origin(p.ID()) + "/api/me")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 401 {
		t.Fatal("device pairing bypassed account login")
	}
	adminSettingsWrite(t, f, "relay.devices.revoke", map[string]any{"device_id": request.ID}, false)
	if response, err := paired.Get(relay.Origin(p.ID()) + "/api/me"); err == nil {
		response.Body.Close()
		t.Fatal("revoked paired device remained connected")
	}
	_, invitation = create()
	adminSettingsWrite(t, f, "relay.pairing.cancel", map[string]any{"invitation_id": invitation}, false)
	if _, err := f.call(t.Context(), "relay.pairing.get", map[string]any{"invitation_id": invitation}); err == nil {
		t.Fatal("canceled invitation stayed readable")
	}
	value, _ = f.call(t.Context(), "relay.devices.list", map[string]any{})
	if snapshot := value.(adminRelayDevices); len(snapshot.Devices) != 0 || len(snapshot.Pending) != 0 {
		t.Fatalf("revoked device still listed: %+v", snapshot)
	}
}
