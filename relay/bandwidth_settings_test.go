package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestBandwidthPolicyValidationAndAdminAPI(t *testing.T) {
	s := testBroker(t)
	for _, token := range []string{"", "wrong", randomID()} {
		if w := adminRequest(t, s, "GET", "/v1/bandwidth", token, ""); w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Fatalf("bandwidth authentication: %d", w.Code)
		}
	}
	for _, path := range []string{"/v1/bandwidth?", "/v1/bandwidth?token=x"} {
		if w := adminRequest(t, s, "GET", path, testAdminToken, ""); w.Code != http.StatusBadRequest {
			t.Fatalf("query accepted: %d", w.Code)
		}
	}
	for _, method := range []string{"PUT", "POST", "HEAD", "DELETE"} {
		if w := adminRequest(t, s, method, "/v1/bandwidth", testAdminToken, ""); w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET" {
			t.Fatalf("bandwidth method: %s: %d %q", method, w.Code, w.Header().Get("Allow"))
		}
	}
	public := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/v1/bandwidth", nil)
	r.Header.Set("Authorization", "Bearer "+testAdminToken)
	s.ServeHTTP(public, r)
	if public.Code != http.StatusNotFound {
		t.Fatal("public listener exposes bandwidth administration")
	}

	id := ServerID([]byte("policy server"))
	for _, body := range []string{
		`{"bandwidth":{"upload_mbps":-1}}`,
		`{"bandwidth":{"download_mbps":1000001}}`,
		`{"bandwidth":{"total_mbps":1e309}}`,
		`{"bandwidth":{"total_mbps":"1"}}`,
		`{"bandwidth":{"default_weight":-1}}`,
		`{"bandwidth":{"default_weight":101}}`,
		`{"bandwidth":{"default_weight":1.5}}`,
		`{"bandwidth":{"extra":1}}`,
		`{"bandwidth":{"servers":{"bad":{"weight":1}}}}`,
		`{"bandwidth":{"servers":{"` + id + `":{"weight":101}}}}`,
		`{"bandwidth":{"servers":{"` + id + `":{"download_mbps":-1}}}}`,
		`{"bandwidth":{"servers":{"` + id + `":{"extra":1}}}}`,
	} {
		w := adminRequest(t, s, "PUT", "/v1/settings", testAdminToken, body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("invalid policy returned %d: %s (%s)", w.Code, w.Body, body)
		}
	}
	for _, rate := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1, maxBandwidthMbps + 1} {
		if err := s.updateSettings(settingsInput{Bandwidth: &bandwidthPolicy{TotalMbps: rate}}); !errors.Is(err, errInvalidBandwidth) {
			t.Fatalf("invalid finite rate accepted: %g %v", rate, err)
		}
	}
	p := bandwidthPolicy{UploadMbps: maxBandwidthMbps, DefaultWeight: 0, Servers: map[string]bandwidthServerPolicy{id: {Weight: 0, UploadMbps: 1.25, DownloadMbps: 2.5}}}
	body, _ := json.Marshal(settingsInput{Bandwidth: &p})
	w := adminRequest(t, s, "PUT", "/v1/settings", testAdminToken, string(body))
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	var status settingsStatus
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Bandwidth.DefaultWeight != 1 || status.Bandwidth.Servers[id].Weight != 0 || status.Bandwidth.UploadMbps != maxBandwidthMbps {
		t.Fatalf("invalid normalized policy: %+v", status.Bandwidth)
	}
	// The status object must expose zero-valued contract keys as feature support.
	var raw map[string]json.RawMessage
	json.Unmarshal(w.Body.Bytes(), &raw)
	var policyRaw map[string]json.RawMessage
	json.Unmarshal(raw["bandwidth"], &policyRaw)
	for _, key := range []string{"upload_mbps", "download_mbps", "total_mbps", "default_weight", "servers"} {
		if _, ok := policyRaw[key]; !ok {
			t.Fatalf("status omitted %s", key)
		}
	}
	// An unrelated settings update must preserve the complete bandwidth object.
	if w := adminRequest(t, s, "PUT", "/v1/settings", testAdminToken, `{"trusted_proxies":[]}`); w.Code != 200 || !reflect.DeepEqual(s.settingsStatus().Bandwidth, status.Bandwidth) {
		t.Fatal("unrelated update changed bandwidth")
	}
}

func TestBandwidthPolicyOverrideCountAndLargeStore(t *testing.T) {
	s := testBroker(t)
	p := bandwidthPolicy{TotalMbps: 10, DefaultWeight: 5, Servers: map[string]bandwidthServerPolicy{}}
	for i := 0; i < maxBandwidthServers; i++ {
		p.Servers[ServerID([]byte(fmt.Sprintf("override-%d", i)))] = bandwidthServerPolicy{UploadMbps: 123.125, DownloadMbps: maxBandwidthMbps}
	}
	body, _ := json.Marshal(settingsInput{Bandwidth: &p})
	if len(body) <= 16384 {
		t.Fatal("fixture did not exercise the expanded settings-only body limit")
	}
	if w := adminRequest(t, s, "PUT", "/v1/settings", testAdminToken, string(body)); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	loaded, err := NewServer(s.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer loaded.Close()
	if got := loaded.settingsStatus().Bandwidth; !reflect.DeepEqual(got, p) {
		t.Fatalf("large policy did not restore: %d overrides", len(got.Servers))
	}
	p.Servers[ServerID([]byte("one too many"))] = bandwidthServerPolicy{}
	body, _ = json.Marshal(settingsInput{Bandwidth: &p})
	if w := adminRequest(t, s, "PUT", "/v1/settings", testAdminToken, string(body)); w.Code != http.StatusBadRequest {
		t.Fatal("override limit not enforced", w.Code)
	}
	if len(s.settingsStatus().Bandwidth.Servers) != maxBandwidthServers {
		t.Fatal("failed update changed stored policy")
	}
}

func TestBandwidthSettingsLegacyCompatibilityAndRestore(t *testing.T) {
	for version := 1; version <= 5; version++ {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			s := testBroker(t)
			path := filepath.Join(s.opts.DataDir, "settings.json")
			if err := os.WriteFile(path, []byte(fmt.Sprintf(`{"version":%d,"trusted_proxies":[]}`, version)), 0600); err != nil {
				t.Fatal(err)
			}
			loaded, err := NewServer(s.opts)
			if err != nil {
				t.Fatal(err)
			}
			defer loaded.Close()
			if got := loaded.settingsStatus().Bandwidth; !got.empty() || got.DefaultWeight != 1 || got.Servers == nil {
				t.Fatalf("legacy defaults: %+v", got)
			}
			if err := loaded.updateSettings(settingsInput{}); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			// Decode using exactly the old v4 schema, not the new embedded type.
			var legacy struct {
				Version        int        `json:"version"`
				AdminOrigin    string     `json:"admin_origin"`
				TrustedProxies []string   `json:"trusted_proxies"`
				DetectedProxy  string     `json:"detected_proxy"`
				DetectedOrigin string     `json:"detected_origin"`
				DetectedAt     *time.Time `json:"detected_at,omitempty"`
			}
			decoder := json.NewDecoder(bytes.NewReader(data))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&legacy); err != nil || legacy.Version != 4 {
				t.Fatalf("unused bandwidth broke v4 compatibility: %s %v", data, err)
			}
		})
	}
	s := testBroker(t)
	id := ServerID([]byte("restored"))
	p := bandwidthPolicy{TotalMbps: 1.25, DefaultWeight: 7, Servers: map[string]bandwidthServerPolicy{id: {Weight: 0, UploadMbps: 0.5}}}
	if err := s.updateSettings(settingsInput{Bandwidth: &p}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.opts.DataDir, "settings.json")
	data, _ := os.ReadFile(path)
	var saved map[string]json.RawMessage
	json.Unmarshal(data, &saved)
	if string(saved["version"]) != "6" || saved["bandwidth"] == nil {
		t.Fatalf("not a version 6 store: %s", data)
	}
	loaded, err := NewServer(s.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer loaded.Close()
	if got := loaded.settingsStatus().Bandwidth; !reflect.DeepEqual(got, p) {
		t.Fatalf("policy not restored: %+v", got)
	}
	r := loaded.bandwidth.enqueue(id, 0, 1)
	<-r.ready
	if r.server.weight != 7 {
		t.Fatal("zero override weight did not inherit restored default")
	}
	loaded.bandwidth.finish(r, 1)
	if w := adminRequest(t, loaded, "PUT", "/v1/settings", testAdminToken, `{"bandwidth":{}}`); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	data, _ = os.ReadFile(path)
	// Unmarshal into a fresh map: absent keys must really be absent on disk.
	saved = nil
	json.Unmarshal(data, &saved)
	if string(saved["version"]) != "4" || saved["bandwidth"] != nil || !loaded.settingsStatus().Bandwidth.empty() {
		t.Fatalf("clear did not restore legacy format: %s", data)
	}
	// A selected offline FCM route retains v5 after clearing only bandwidth.
	loaded.mu.Lock()
	next := loaded.settings
	next.FCMEgressServer = id
	err = loaded.saveSettingsLocked(next)
	loaded.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	if !strings.Contains(string(data), `"version": 5`) || strings.Contains(string(data), `"bandwidth"`) {
		t.Fatalf("cleared bandwidth broke v5 route: %s", data)
	}
}

func TestBandwidthSettingsRejectInvalidStores(t *testing.T) {
	id := ServerID([]byte("invalid store"))
	for _, data := range []string{
		`{"version":5,"bandwidth":{"total_mbps":1}}`,
		`{"version":6,"bandwidth":{"total_mbps":-1}}`,
		`{"version":6,"bandwidth":{"default_weight":101}}`,
		`{"version":6,"bandwidth":{"extra":1}}`,
		`{"version":6,"bandwidth":{"servers":{"` + id + `":{"extra":1}}}}`,
		`{"version":7}`,
	} {
		s := testBroker(t)
		if err := os.WriteFile(filepath.Join(s.opts.DataDir, "settings.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if loaded, err := NewServer(s.opts); err == nil {
			loaded.Close()
			t.Fatal("invalid store accepted", data)
		}
	}
}

func TestBandwidthSettingsPersistBeforeHotApply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testBroker(t)
		p := bandwidthPolicy{TotalMbps: 0.000008}
		if err := s.updateSettings(settingsInput{Bandwidth: &p}); err != nil {
			t.Fatal(err)
		}
		c := newBandwidthConn(s.bandwidth, ServerID([]byte("hot apply")), t.Context(), &bandwidthTestConn{writer: io.Discard})
		if _, err := c.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err := c.Write([]byte("x")); done <- err }()
		synctest.Wait()
		path := filepath.Join(s.opts.DataDir, "settings.json")
		if err := os.Rename(path, path+".saved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		w := adminRequest(t, s, "PUT", "/v1/settings", testAdminToken, `{"bandwidth":{}}`)
		if w.Code != http.StatusInternalServerError || s.settingsStatus().Bandwidth.TotalMbps != p.TotalMbps {
			t.Fatal("failed storage applied bandwidth", w.Code, w.Body)
		}
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("failed persistence released waiting transfer")
		default:
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".saved", path); err != nil {
			t.Fatal(err)
		}
		if w := adminRequest(t, s, "PUT", "/v1/settings", testAdminToken, `{"bandwidth":{}}`); w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body)
		}
		if err := <-done; err != nil {
			t.Fatal("hot disable did not unblock existing connection", err)
		}
	})
}

func TestBandwidthPushAndEgressAreUnmetered(t *testing.T) {
	sender := &testPushSender{}
	broker, host, _ := pushTestHost(t, sender)
	if err := broker.updateSettings(settingsInput{Bandwidth: &bandwidthPolicy{TotalMbps: 0.000008}}); err != nil {
		t.Fatal(err)
	}
	c := newBandwidthConn(broker.bandwidth, host.Identity.ID(), t.Context(), &bandwidthTestConn{writer: io.Discard})
	if _, err := c.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := host.Push(ctx, pushTestMessage()); err != nil {
		t.Fatal("push was held behind tenant bandwidth", err)
	}
	// Even if a future egress caller uses the shared wrapping entry point, FCM
	// bytes must neither consume the exhausted budget nor appear in live totals.
	pair := &relayPair{id: "p", host: &registeredHost{id: host.Identity.ID()}, ctx: ctx, egress: &egressRoute{}}
	wrapped := broker.traffic.wrap(pair, &bandwidthTestConn{writer: io.Discard})
	if n, err := wrapped.Write(make([]byte, 128<<10)); n != 128<<10 || err != nil {
		t.Fatalf("FCM egress throttled: %d %v", n, err)
	}
	status := broker.bandwidthStatus()
	if status.UploadMbps > 8.0/1_000_000 || status.DownloadMbps != 0 || status.WaitingServers != 0 {
		t.Fatalf("FCM polluted tenant live traffic: %+v", status)
	}
}

func TestBandwidthNativeAndWebShareGlobalBudget(t *testing.T) {
	upload := bytes.Repeat([]byte{'u'}, 8<<10)
	download := bytes.Repeat([]byte{'d'}, 32<<10)
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(body, upload) {
			t.Errorf("shared bandwidth upload: %d bytes, %v", len(body), err)
			http.Error(w, "invalid upload", http.StatusBadRequest)
			return
		}
		w.Write(download)
	})
	broker, host, public, webAddress := webFixture(t, true, app)
	pair := Pairing{Version: 2, RelayURL: public.URL, PublicKey: host.Identity.PublicKey(), AccessToken: host.Identity.AccessToken}
	dialer, err := NewDialer(t.Context(), pair, public.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer dialer.Close()
	transport := &http.Transport{DialTLSContext: dialer.DialTLSContext}
	defer transport.CloseIdleConnections()
	native := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	if err := broker.updateSettings(settingsInput{Bandwidth: &bandwidthPolicy{TotalMbps: 0.4}}); err != nil {
		t.Fatal(err)
	}
	var copies sync.WaitGroup
	start := make(chan struct{})
	for _, path := range []struct {
		client *http.Client
		url    string
	}{{native, Origin(pair.ID()) + "/file"}, {public.Client(), webAddress + "file"}} {
		copies.Add(1)
		go func() {
			defer copies.Done()
			<-start
			response, err := path.client.Post(path.url, "application/octet-stream", bytes.NewReader(upload))
			if err != nil {
				t.Error(err)
				return
			}
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			if err != nil || response.StatusCode != http.StatusOK || !bytes.Equal(body, download) {
				t.Errorf("shared bandwidth response: status %d, bytes %d, %v", response.StatusCode, len(body), err)
			}
		}()
	}
	began := time.Now()
	close(start)
	copies.Wait()
	// With either forwarding path bypassing the shared total bucket, concurrent
	// copies take about 0.8s. Together their payload alone needs over 1.58s,
	// allowing the 50ms startup burst; leave ample wall-clock tolerance.
	if elapsed := time.Since(began); elapsed < 1450*time.Millisecond {
		t.Fatalf("native/Web did not share the global budget: %s", elapsed)
	}
	status := broker.bandwidthStatus()
	if status.ActiveServers != 1 || len(status.Servers) != 1 || status.Servers[0].ServerID != pair.ID() || status.UploadMbps+status.DownloadMbps == 0 {
		t.Fatalf("native/Web not aggregated into live Server ID: %+v", status)
	}
}

func TestBandwidthAdminLiveStatusAndNames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testBroker(t)
		id := ServerID([]byte("live named server"))
		s.mu.Lock()
		s.registrations["live"] = registrationRecord{Registration: Registration{ID: "live", ServerID: id, Name: "current"}}
		revoked := time.Now()
		s.registrations["history"] = registrationRecord{Registration: Registration{ID: "history", ServerID: id, Name: "history", CreatedAt: time.Now().Add(time.Hour), RevokedAt: &revoked}}
		s.mu.Unlock()
		c := newBandwidthConn(s.bandwidth, id, t.Context(), &bandwidthTestConn{reader: bytes.NewReader([]byte("download")), writer: io.Discard})
		c.Write([]byte("upload"))
		c.Read(make([]byte, 8))
		w := adminRequest(t, s, "GET", "/v1/bandwidth", testAdminToken, "")
		var status bandwidthStatus
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &status) != nil || len(status.Servers) != 1 {
			t.Fatal(w.Code, w.Body)
		}
		if status.Servers[0].Name != "current" || status.Servers[0].ServerID != id || status.UploadMbps != 6*8.0/1_000_000 || status.DownloadMbps != 8*8.0/1_000_000 {
			t.Fatalf("unlimited live traffic: %+v", status)
		}
		// A pending data byte is real demand even before it has any throughput.
		if err := s.updateSettings(settingsInput{Bandwidth: &bandwidthPolicy{TotalMbps: 0.000008}}); err != nil {
			t.Fatal(err)
		}
		c.Write([]byte("x"))
		done := make(chan error, 1)
		go func() { _, err := c.Write([]byte("x")); done <- err }()
		synctest.Wait()
		w = adminRequest(t, s, "GET", "/v1/bandwidth", testAdminToken, "")
		json.Unmarshal(w.Body.Bytes(), &status)
		if status.WaitingServers != 1 || status.ActiveServers != 1 || status.Servers[0].WaitingUpload != 1 || status.Servers[0].WaitingDownload != 0 {
			t.Fatalf("waiting demand: %s", w.Body)
		}
		c.Close()
		<-done
		time.Sleep(bandwidthWindow)
		w = adminRequest(t, s, "GET", "/v1/bandwidth", testAdminToken, "")
		json.Unmarshal(w.Body.Bytes(), &status)
		if status.ActiveServers != 0 || status.UploadMbps != 0 || status.DownloadMbps != 0 || status.Servers == nil {
			t.Fatalf("idle API: %s", w.Body)
		}
	})
}
