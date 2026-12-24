//go:build linux

package netproxy

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/net/http/httpproxy"
)

func TestParseGSettingsString(t *testing.T) {
	for _, test := range []struct {
		input string
		want  string
		valid bool
	}{
		{`'proxy.example'`, "proxy.example", true},
		{`'proxy\\node'`, `proxy\node`, true},
		{`'proxy\'node'`, `proxy'node`, true},
		{`'line\nnext'`, "line\nnext", true},
		{`@s 'proxy.example'`, "proxy.example", true},
		{`'bad\x'`, "", false},
		{`'trailing' data`, "", false},
	} {
		got, err := parseGSettingsString(test.input)
		if (err == nil) != test.valid || got != test.want {
			t.Errorf("parseGSettingsString(%q) = %q, %v; want %q valid=%t", test.input, got, err, test.want, test.valid)
		}
	}
}

func TestParseGSettingsStringArray(t *testing.T) {
	got, err := parseGSettingsStringArray(`@as ['localhost', '.internal.example', '*.corp', '10.0.0.0/8', 'comma,host', 'it\'s.local']`)
	want := []string{"localhost", ".internal.example", "*.corp", "10.0.0.0/8", "comma,host", "it's.local"}
	if err != nil || strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("array = %#v, %v; want %#v", got, err, want)
	}
	for _, invalid := range []string{"", "['unterminated]", "[host]", "['a' 'b']", "['a',]"} {
		if _, err := parseGSettingsStringArray(invalid); err == nil {
			t.Errorf("accepted invalid array %q", invalid)
		}
	}
}

func TestReadGNOMESystemProxyWithFakeGSettings(t *testing.T) {
	command, state := installFakeGSettings(t)
	state("mode", "'manual'")
	state("ignore-hosts", `['example.internal', '*.corp', '192.168.0.0/16']`)
	state("http-host", "'proxy.example'")
	state("http-port", "8080")
	state("http-auth", "false")
	state("https-host", "''")
	state("https-port", "0")
	state("socks-host", "''")
	state("socks-port", "0")
	t.Setenv("XDG_CURRENT_DESKTOP", "GNOME:GNOME-Classic")
	proxy, err := readSystemProxy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if proxy.http != "http://proxy.example:8080" || proxy.https != proxy.http || proxy.excludeSimple {
		t.Fatalf("unexpected GNOME proxy: %#v", proxy)
	}
	wantExceptions := []string{".example.internal", ".corp", "192.168.0.0/16"}
	if strings.Join(proxy.exceptions, "\x00") != strings.Join(wantExceptions, "\x00") {
		t.Fatalf("exceptions = %#v; want %#v", proxy.exceptions, wantExceptions)
	}
	calls := strings.Join(command.calls(), "\n")
	for _, schema := range []string{"org.gnome.system.proxy", "org.gnome.system.proxy.http", "org.gnome.system.proxy.https", "org.gnome.system.proxy.socks"} {
		if !strings.Contains(calls, schema) {
			t.Errorf("settings did not cover %s", schema)
		}
	}
}

func TestReadGNOMESystemProxyDoesNotReadOutsideGNOME(t *testing.T) {
	command, _ := installFakeGSettings(t)
	for _, desktop := range []string{"", "KDE", "GNOME-Classic", "ubuntu:Unity"} {
		t.Setenv("XDG_CURRENT_DESKTOP", desktop)
		proxy, err := readSystemProxy(context.Background())
		if err != nil || (proxy.http != "" || proxy.https != "" || len(proxy.exceptions) != 0) {
			t.Errorf("desktop %q returned %#v, %v", desktop, proxy, err)
		}
	}
	if calls := command.calls(); len(calls) != 0 {
		t.Fatalf("read GNOME settings for a non-GNOME desktop: %#v", calls)
	}
}

func TestReadGNOMESystemProxyModesAndUnsupportedSettings(t *testing.T) {
	_, state := installFakeGSettings(t)
	t.Setenv("XDG_CURRENT_DESKTOP", "GNOME")
	for _, test := range []struct {
		name string
		mode string
		want string
	}{
		{"none", "'none'", ""},
		{"auto", "'auto'", "automatic proxy configuration (PAC) is not supported"},
		{"unknown", "'future'", "mode is not supported"},
	} {
		t.Run(test.name, func(t *testing.T) {
			state("mode", test.mode)
			proxy, err := readSystemProxy(context.Background())
			if test.want == "" {
				if err != nil || proxy.http != "" || proxy.https != "" || len(proxy.exceptions) != 0 {
					t.Fatalf("none mode = %#v, %v", proxy, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), "secret") {
				t.Fatalf("mode error = %v; want safe message containing %q", err, test.want)
			}
		})
	}
	state("mode", "'manual'")
	state("http-host", "'proxy.example'")
	state("http-port", "8080")
	state("http-auth", "true")
	if _, err := readSystemProxy(context.Background()); err == nil || !strings.Contains(err.Error(), "authentication is not supported") {
		t.Fatalf("HTTP authentication was silently accepted: %v", err)
	}
	state("http-auth", "false")
	state("http-host", "''")
	state("http-port", "0")
	state("https-host", "''")
	state("https-port", "0")
	state("socks-host", "'socks.example'")
	state("socks-port", "1080")
	if _, err := readSystemProxy(context.Background()); err == nil || !strings.Contains(err.Error(), "SOCKS system proxy fallback is not supported") {
		t.Fatalf("SOCKS-only configuration was silently accepted: %v", err)
	}
}

func TestNormalizeGNOMEExceptionsPreservesSuffixSemantics(t *testing.T) {
	for _, input := range []string{"example.com", ".example.com", "*.example.com"} {
		exception, err := normalizeGNOMEException(input)
		if err != nil {
			t.Fatal(err)
		}
		policy := newPolicy(&httpproxy.Config{}, systemProxy{https: "http://system:8080", exceptions: []string{exception}})
		for target, bypass := range map[string]bool{
			"https://example.com": true, "https://api.example.com": true,
			"https://notexample.com": false, "https://outside.test": false,
		} {
			parsed, _ := url.Parse(target)
			proxy, err := policy.resolve(parsed)
			if err != nil || (proxy == nil) != bypass {
				t.Errorf("exception %q target %q = %v, %v; bypass=%t", input, target, proxy, err, bypass)
			}
		}
	}
}

func TestReadGNOMESystemProxyRejectsUnrepresentableBypassRules(t *testing.T) {
	_, state := installFakeGSettings(t)
	t.Setenv("XDG_CURRENT_DESKTOP", "GNOME")
	state("mode", "'manual'")
	state("http-host", "'proxy.example'")
	state("http-port", "8080")
	for _, exception := range []string{"example.com:443", "[2001:db8::1]:443", "<local>", "10.*", "host[12]", "foo?bar", " example.com"} {
		state("ignore-hosts", fmt.Sprintf("['%s']", exception))
		if _, err := readSystemProxy(t.Context()); !errors.Is(err, ErrSystemProxyConfig) {
			t.Errorf("exception %q error = %v; want ErrSystemProxyConfig", exception, err)
		}
	}
}

func TestReadGNOMESystemProxyMissingGSettingsReportsUnavailable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("XDG_CURRENT_DESKTOP", "GNOME")
	if _, err := readSystemProxy(t.Context()); !errors.Is(err, errGNOMEUnavailable) {
		t.Fatalf("missing gsettings error = %v; want unavailable settings source", err)
	}
}

func TestReadGNOMESystemProxyRejectsMalformedEndpoint(t *testing.T) {
	_, state := installFakeGSettings(t)
	t.Setenv("XDG_CURRENT_DESKTOP", "GNOME")
	state("mode", "'manual'")
	state("http-host", `'bad\\host'`)
	state("http-port", "8080")
	if _, err := readSystemProxy(t.Context()); !errors.Is(err, ErrSystemProxyConfig) {
		t.Fatalf("malformed endpoint error = %v; want ErrSystemProxyConfig", err)
	}
}

func TestReadGNOMESystemProxyUnavailableBackendReportsTransientError(t *testing.T) {
	bin := t.TempDir()
	writeExecutable(t, filepath.Join(bin, "gsettings"), "#!/bin/sh\nprintf '%s\\n' 'unavailable-session-bus-with-secret-data' >&2\nexit 1\n")
	t.Setenv("PATH", bin)
	t.Setenv("XDG_CURRENT_DESKTOP", "GNOME")
	_, err := readSystemProxy(context.Background())
	if err == nil || errors.Is(err, ErrSystemProxyConfig) || strings.Contains(err.Error(), "secret-data") {
		t.Fatalf("unavailable session must report a safe transient read error: %v", err)
	}
}

func TestReadGSettingTimeoutAndOutputLimit(t *testing.T) {
	bin := t.TempDir()
	writeExecutable(t, filepath.Join(bin, "gsettings"), "#!/bin/sh\nexec /bin/sleep 10\n")
	t.Setenv("PATH", bin)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := readGSetting(ctx, "schema", "key"); err == nil || !strings.Contains(err.Error(), "timed out or was cancelled") {
		t.Fatalf("timeout error = %v", err)
	}

	writeExecutable(t, filepath.Join(bin, "gsettings"), "#!/bin/sh\nprintf '%070000d' 0\n")
	if _, err := readGSetting(context.Background(), "schema", "key"); err == nil || !strings.Contains(err.Error(), "output exceeded limit") {
		t.Fatalf("output bound error = %v", err)
	}
}

func TestDconfSignalTouchesProxy(t *testing.T) {
	for _, test := range []struct {
		name   string
		signal *dbus.Signal
		want   bool
	}{
		{"proxy root key", notifySignal("/system/proxy/", "mode"), true},
		{"http child key", notifySignal("/system/proxy/http/", "host"), true},
		{"proxy directory", notifySignal("/system/", "proxy"), true},
		{"sibling prefix", notifySignal("/system/proxy-other/", "mode"), false},
		{"unrelated path", notifySignal("/system/network/", "host"), false},
		{"wrong object", &dbus.Signal{Name: "ca.desrt.dconf.Writer.Notify", Path: "/other/writer", Body: []any{"/system/proxy/", []string{"mode"}, "tag"}}, false},
		{"wrong interface", &dbus.Signal{Name: "org.example.Writer.Notify", Path: "/ca/desrt/dconf/user", Body: []any{"/system/proxy/", []string{"mode"}, "tag"}}, false},
		{"bad signature", &dbus.Signal{Name: "ca.desrt.dconf.Writer.Notify", Path: "/ca/desrt/dconf/user", Body: []any{"/system/proxy/", "mode", "tag"}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := dconfSignalTouchesProxy(test.signal); got != test.want {
				t.Fatalf("dconfSignalTouchesProxy() = %t; want %t", got, test.want)
			}
		})
	}
}

func notifySignal(prefix, key string) *dbus.Signal {
	return &dbus.Signal{Name: "ca.desrt.dconf.Writer.Notify", Path: "/ca/desrt/dconf/user", Body: []any{prefix, []string{key}, "tag"}}
}

func TestWatchGNOMESystemProxyUsesConfirmedDconfSubscriptionAndCloses(t *testing.T) {
	bus := newFakeDconfBus(t)
	t.Setenv("XDG_CURRENT_DESKTOP", "GNOME")
	t.Setenv("GSETTINGS_BACKEND", "dconf")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+bus.path)
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("PATH", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changed := make(chan struct{}, 8)
	done := make(chan error, 1)
	go func() { done <- watchSystemProxy(ctx, changed) }()

	select {
	case <-bus.matchAdded:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("watcher did not complete the D-Bus AddMatch call")
	}
	select {
	case <-changed:
		t.Fatal("watcher sent the initial refresh before AddMatch was acknowledged")
	case <-time.After(30 * time.Millisecond):
	}
	close(bus.allowMatch)
	select {
	case <-changed:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("watcher did not send the initial refresh after AddMatch")
	}
	bus.sendNotify(t, "/system/network/", "host")
	select {
	case <-changed:
		t.Fatal("unrelated dconf notification requested a refresh")
	case <-time.After(50 * time.Millisecond):
	}
	bus.sendNotify(t, "/system/proxy/http/", "host")
	select {
	case <-changed:
	case <-time.After(2 * time.Second):
		t.Fatal("proxy dconf notification did not request a refresh")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not stop after cancellation")
	}
	select {
	case <-bus.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not close the D-Bus connection on cancellation")
	}
}

func TestWatchGNOMESystemProxyBusDisconnectReturns(t *testing.T) {
	bus := newFakeDconfBus(t)
	t.Setenv("XDG_CURRENT_DESKTOP", "GNOME")
	t.Setenv("GSETTINGS_BACKEND", "dconf")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+bus.path)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changed := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() { done <- watchSystemProxy(ctx, changed) }()
	select {
	case <-bus.matchAdded:
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not subscribe")
	}
	close(bus.allowMatch)
	select {
	case <-changed:
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not announce initial state")
	}
	bus.conn.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("bus disconnect did not report a transient error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("bus disconnect left the watcher blocked")
	}
}

func TestWatchGNOMESystemProxyNonDconfBackendIsRejected(t *testing.T) {
	t.Setenv("XDG_CURRENT_DESKTOP", "GNOME")
	t.Setenv("GSETTINGS_BACKEND", "keyfile")
	if err := watchSystemProxy(context.Background(), make(chan struct{}, 1)); err == nil || !strings.Contains(err.Error(), "custom GSettings backend is not supported") {
		t.Fatalf("custom backend watch error = %v", err)
	}
}

func TestWatchGNOMESystemProxyHeadlessDoesNotRequireGSettings(t *testing.T) {
	t.Setenv("XDG_CURRENT_DESKTOP", "")
	t.Setenv("PATH", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := watchSystemProxy(ctx, make(chan struct{}, 1)); err != nil {
		t.Fatalf("headless watch failed without gsettings: %v", err)
	}
}

func TestSystemProxyExceptionsApplyOnlyToSystemFallback(t *testing.T) {
	for _, test := range []struct {
		name      string
		exception string
		target    string
		bypass    bool
	}{
		{"plain domain suffix", ".example.internal", "https://api.example.internal", true},
		{"wildcard", "*.corp", "https://api.corp", true},
		{"CIDR", "192.168.0.0/16", "https://192.168.1.2", true},
		{"unmatched", ".example.internal", "https://outside.test", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := &httpproxy.Config{}
			policy := newPolicy(config, systemProxy{http: "http://system:8080", https: "http://system:8080", exceptions: []string{test.exception}})
			parsed, _ := url.Parse(test.target)
			proxy, err := policy.resolve(parsed)
			if err != nil || (proxy == nil) != test.bypass {
				t.Fatalf("system bypass for %s = %v, %v; bypass=%t", test.target, proxy, err, test.bypass)
			}
			config.HTTPProxy, config.HTTPSProxy = "http://environment:80", "http://environment:80"
			policy = newPolicy(config, systemProxy{http: "http://system:8080", https: "http://system:8080", exceptions: []string{test.exception}})
			proxy, err = policy.resolve(parsed)
			if err != nil || proxy == nil || proxy.Host != "environment:80" {
				t.Fatalf("system bypass affected explicit environment proxy: %v, %v", proxy, err)
			}
		})
	}
}

func TestGSettingsFakeCallsAreBounded(t *testing.T) {
	command, state := installFakeGSettings(t)
	state("mode", "'none'")
	t.Setenv("XDG_CURRENT_DESKTOP", "GNOME")
	if _, err := readSystemProxy(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(command.calls()) > 10 {
		t.Fatalf("unexpected number of GSettings calls: %d", len(command.calls()))
	}
}

type fakeGSettings struct{ callsPath string }

func (fake *fakeGSettings) calls() []string {
	contents, err := os.ReadFile(fake.callsPath)
	if err != nil {
		return nil
	}
	return strings.Fields(string(contents))
}

func installFakeGSettings(t *testing.T) (*fakeGSettings, func(string, string)) {
	t.Helper()
	bin := t.TempDir()
	stateDir := t.TempDir()
	fake := &fakeGSettings{callsPath: filepath.Join(stateDir, "calls")}
	stateFile := filepath.Join(stateDir, "values")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s %%s %%s\n' "$1" "$2" "${3-}" >> %q
[ "$1" = get ] || exit 2
case "$3" in
  mode) key=mode ;;
  ignore-hosts) key=ignore-hosts ;;
  use-authentication) key=http-auth ;;
  host) case "$2" in *proxy.http) key=http-host ;; *proxy.https) key=https-host ;; *proxy.socks) key=socks-host ;; esac ;;
  port) case "$2" in *proxy.http) key=http-port ;; *proxy.https) key=https-port ;; *proxy.socks) key=socks-port ;; esac ;;
  *) exit 3 ;;
esac
while IFS= read -r line; do
  case "$line" in "$key"=*) printf '%%s\n' "${line#*=}"; exit 0 ;; esac
done < %q
exit 0
`, fake.callsPath, stateFile)
	writeExecutable(t, filepath.Join(bin, "gsettings"), script)
	t.Setenv("PATH", bin)
	values := map[string]string{"ignore-hosts": "@as []", "http-host": "''", "http-port": "0", "http-auth": "false", "https-host": "''", "https-port": "0", "socks-host": "''", "socks-port": "0"}
	state := func(key, value string) {
		t.Helper()
		values[key] = value
		var contents strings.Builder
		for key, value := range values {
			fmt.Fprintf(&contents, "%s=%s\n", key, value)
		}
		if err := os.WriteFile(stateFile, []byte(contents.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return fake, state
}

func writeExecutable(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o700); err != nil {
		t.Fatal(err)
	}
}

type fakeDconfBus struct {
	path       string
	listener   *net.UnixListener
	matchAdded chan struct{}
	allowMatch chan struct{}
	closed     chan struct{}
	conn       net.Conn
}

func newFakeDconfBus(t *testing.T) *fakeDconfBus {
	t.Helper()
	directory := os.Getenv("SPOOL_RUN_ROOT")
	if directory == "" {
		directory = t.TempDir()
	}
	// 使用相对地址避免长 run 路径超过 Unix socket 的平台长度限制。
	// 测试修改进程环境，保持串行；socket 仍位于当前 run 的私有目录。
	t.Chdir(directory)
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: "d", Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	bus := &fakeDconfBus{path: listener.Addr().String(), listener: listener, matchAdded: make(chan struct{}), allowMatch: make(chan struct{}), closed: make(chan struct{})}
	t.Cleanup(func() {
		listener.Close()
		select {
		case <-bus.allowMatch:
		default:
			close(bus.allowMatch)
		}
		select {
		case <-bus.closed:
		case <-time.After(2 * time.Second):
			t.Error("private D-Bus fixture did not stop")
		}
	})
	go bus.serve(t)
	return bus
}

func (bus *fakeDconfBus) serve(t *testing.T) {
	defer close(bus.closed)
	conn, err := bus.listener.AcceptUnix()
	if err != nil {
		return
	}
	bus.conn = conn
	defer conn.Close()
	t.Cleanup(func() { conn.Close() })
	if err := serveDBusAuth(conn); err != nil {
		t.Errorf("private D-Bus auth: %v", err)
		return
	}
	for {
		message, err := dbus.DecodeMessage(conn)
		if err != nil {
			return
		}
		if message.Type != dbus.TypeMethodCall {
			continue
		}
		member, _ := message.Headers[dbus.FieldMember].Value().(string)
		body := []any(nil)
		if member == "Hello" {
			body = []any{":1.88"}
		}
		if member == "AddMatch" {
			close(bus.matchAdded)
			<-bus.allowMatch
		}
		if err := writeDBusReply(conn, message.Serial(), body...); err != nil {
			return
		}
	}
}

func serveDBusAuth(conn net.Conn) error {
	var nul [1]byte
	if _, err := io.ReadFull(conn, nul[:]); err != nil || nul[0] != 0 {
		return fmt.Errorf("invalid initial D-Bus auth byte")
	}
	line, err := readAuthLine(conn)
	if err != nil || line != "AUTH" {
		return fmt.Errorf("unexpected initial D-Bus auth request")
	}
	if _, err := io.WriteString(conn, "REJECTED EXTERNAL\r\n"); err != nil {
		return err
	}
	line, err = readAuthLine(conn)
	if err != nil || line != "AUTH EXTERNAL" {
		return fmt.Errorf("unexpected D-Bus external auth request")
	}
	if _, err := io.WriteString(conn, "OK 0123456789abcdef0123456789abcdef\r\n"); err != nil {
		return err
	}
	line, err = readAuthLine(conn)
	if err != nil || line != "BEGIN" {
		return fmt.Errorf("unexpected D-Bus auth begin")
	}
	return nil
}

func readAuthLine(reader io.Reader) (string, error) {
	var line strings.Builder
	var character [1]byte
	for line.Len() < 4096 {
		if _, err := io.ReadFull(reader, character[:]); err != nil {
			return "", err
		}
		if character[0] == '\n' {
			return strings.TrimSuffix(line.String(), "\r"), nil
		}
		line.WriteByte(character[0])
	}
	return "", fmt.Errorf("D-Bus auth line exceeded limit")
}

func writeDBusReply(writer io.Writer, serial uint32, body ...any) error {
	message := &dbus.Message{Type: dbus.TypeMethodReply, Headers: map[dbus.HeaderField]dbus.Variant{dbus.FieldReplySerial: dbus.MakeVariant(serial)}, Body: body}
	if len(body) != 0 {
		message.Headers[dbus.FieldSignature] = dbus.MakeVariant(dbus.SignatureOf(body...))
	}
	return message.EncodeTo(writer, binary.LittleEndian)
}

func (bus *fakeDconfBus) sendNotify(t *testing.T, prefix, key string) {
	t.Helper()
	message := &dbus.Message{Type: dbus.TypeSignal, Headers: map[dbus.HeaderField]dbus.Variant{
		dbus.FieldPath:      dbus.MakeVariant(dbus.ObjectPath("/ca/desrt/dconf/user")),
		dbus.FieldInterface: dbus.MakeVariant("ca.desrt.dconf.Writer"),
		dbus.FieldMember:    dbus.MakeVariant("Notify"),
		dbus.FieldSignature: dbus.MakeVariant(dbus.SignatureOf(prefix, []string{key}, "tag")),
	}, Body: []any{prefix, []string{key}, "tag"}}
	if err := message.EncodeTo(bus.conn, binary.LittleEndian); err != nil {
		t.Fatal(err)
	}
}
