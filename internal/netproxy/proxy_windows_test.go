//go:build windows

package netproxy

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/net/http/httpproxy"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func TestParseWindowsProxyServer(t *testing.T) {
	for _, tc := range []struct {
		name, input, http, https string
	}{
		{"shared", "proxy.example:8080", "http://proxy.example:8080", "http://proxy.example:8080"},
		{"default port", "proxy.example", "http://proxy.example", "http://proxy.example"},
		{"IPv4", "127.0.0.1:7890", "http://127.0.0.1:7890", "http://127.0.0.1:7890"},
		{"IPv6", "[2001:db8::1]:8080", "http://[2001:db8::1]:8080", "http://[2001:db8::1]:8080"},
		{"IPv6 default port", "[2001:db8::1]", "http://[2001:db8::1]", "http://[2001:db8::1]"},
		{"per protocol", "http=proxy.example:8080;https=secure.example:8443", "http://proxy.example:8080", "http://secure.example:8443"},
		{"HTTP only", "http=proxy.example:8080", "http://proxy.example:8080", ""},
		{"HTTPS only", "https=proxy.example:8080", "", "http://proxy.example:8080"},
		{"HTTPS proxy connection", "https=https://secure.example:8443", "", "https://secure.example:8443"},
		{"whitespace and case", " HTTP = proxy.example:8080 ; HTTPS = secure.example:8443 ; ", "http://proxy.example:8080", "http://secure.example:8443"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseWindowsProxyServer(tc.input)
			if err != nil || got.http != tc.http || got.https != tc.https {
				t.Fatalf("parsed proxy = %#v, %v; want HTTP %q, HTTPS %q", got, err, tc.http, tc.https)
			}
		})
	}
}

func TestParseWindowsProxyServerRejectsUnsupportedAndMalformed(t *testing.T) {
	for _, input := range []string{
		"", " ", ";", "=proxy.example:8080", "http=", "http=proxy.example:8080;broken",
		"http=proxy.example:8080;http=other.example:8080", "http=proxy.example:8080;HTTP=other.example:8080",
		"socks=proxy.example:1080", "ftp=proxy.example:21", "http=proxy.example:8080;socks=other.example:1080",
		"proxy.example:8080;other.example:8080", "proxy.example:8080 other.example:8080",
		"http://user:private-password@proxy.example:8080", "socks5://proxy.example:1080",
		"socks5h://proxy.example:1080", "ftp://proxy.example:21", "http://proxy.example:8080/path",
		"http://proxy.example:8080/", "http://proxy.example:8080?", "http://proxy.example:8080#",
		"proxy.example:0", "proxy.example:65536", "proxy.example:-1", "proxy.example:",
		"proxy.example:not-a-port", ":8080", "http://", "http:proxy.example:8080",
		"2001:db8::1", "[not-an-ip]:8080", "[127.0.0.1]:8080", "proxy,example:8080", "proxy\\example:8080",
		"http://proxy.ex\nample:8080", "http=proxy.example:8080;https==invalid",
	} {
		t.Run(input, func(t *testing.T) {
			_, err := parseWindowsProxyServer(input)
			if err == nil {
				t.Fatal("unsupported or malformed proxy was accepted")
			}
			if strings.Contains(err.Error(), "private-password") || strings.Contains(err.Error(), "proxy.example") {
				t.Fatalf("proxy error exposed configuration: %v", err)
			}
		})
	}
}

func TestParseWindowsProxyConfigRejectsAutomaticConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, pac, server string
		autoDetect        bool
	}{
		{name: "PAC", pac: "https://private.example/config.pac"},
		{name: "PAC and static", pac: "https://private.example/config.pac", server: "proxy.example:8080"},
		{name: "WPAD", autoDetect: true},
		{name: "WPAD and static", server: "proxy.example:8080", autoDetect: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseWindowsProxyConfig(tc.autoDetect, tc.pac, tc.server, "")
			if err == nil {
				t.Fatal("automatic configuration was silently ignored")
			}
			if strings.Contains(err.Error(), "private.example") || strings.Contains(err.Error(), "proxy.example") {
				t.Fatalf("configuration leaked in error: %v", err)
			}
		})
	}
	proxy, err := parseWindowsProxyConfig(false, "", "", "<local>;stale.example")
	if err != nil || !reflect.DeepEqual(proxy, systemProxy{}) {
		t.Fatalf("disabled static proxy = %#v, %v", proxy, err)
	}
}

func TestWindowsProxyBypassAndEnvironmentPrecedence(t *testing.T) {
	proxy, err := parseWindowsProxyConfig(false, "", "proxy.example:8080", "<LOCAL>;*.internal;10.*;exact.example;[2001:db8::1];printer")
	if err != nil {
		t.Fatal(err)
	}
	wantExceptions := []string{"*.internal", "10.*", "exact.example", "2001:db8::1", "printer"}
	if !proxy.excludeSimple || !reflect.DeepEqual(proxy.exceptions, wantExceptions) {
		t.Fatalf("bypass parsed as %#v", proxy)
	}
	for _, tc := range []struct {
		name, target, want string
		config             httpproxy.Config
	}{
		{"simple host", "https://printer", "", httpproxy.Config{}},
		{"simple hostname with port", "http://fileserver:8000", "", httpproxy.Config{}},
		{"local does not mean IPv6", "http://[2001:db8::2]", "http://proxy.example:8080", httpproxy.Config{}},
		{"local does not mean IPv4", "http://192.168.1.20", "http://proxy.example:8080", httpproxy.Config{}},
		{"glob", "https://api.internal", "", httpproxy.Config{}},
		{"IP glob", "http://10.20.30.40", "", httpproxy.Config{}},
		{"exact hostname", "https://exact.example", "", httpproxy.Config{}},
		{"IPv6 literal", "https://[2001:db8::1]", "", httpproxy.Config{}},
		{"IPv6 equivalent spelling", "https://[2001:db8:0:0:0:0:0:1]", "", httpproxy.Config{}},
		{"not an implicit suffix", "https://sub.exact.example", "http://proxy.example:8080", httpproxy.Config{}},
		{"environment overrides bypass", "https://api.internal", "http://environment.example:8000", httpproxy.Config{HTTPSProxy: "http://environment.example:8000"}},
		{"environment overrides local", "http://printer", "http://environment.example:8000", httpproxy.Config{HTTPProxy: "http://environment.example:8000"}},
		{"mixed scheme environment", "http://api.internal", "", httpproxy.Config{HTTPSProxy: "http://environment.example:8000"}},
		{"environment NO_PROXY retained", "https://outside.example", "", httpproxy.Config{NoProxy: "outside.example"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target, err := url.Parse(tc.target)
			if err != nil {
				t.Fatal(err)
			}
			got, err := newPolicy(&tc.config, proxy).resolve(target)
			value := ""
			if got != nil {
				value = got.String()
			}
			if err != nil || value != tc.want {
				t.Fatalf("resolved proxy = %q, %v; want %q", value, err, tc.want)
			}
		})
	}
}

func TestWindowsProxyBypassRejectsUnrepresentableEntries(t *testing.T) {
	for _, bypass := range []string{
		"<-loopback>", "<unknown>", "http://private.example", "private.example:443",
		"*.private.example:443", ".private.example", "10.0.0.0/8", "[invalid]",
		"[2001:db8::1]:443", "private.example,path", "private.example?", "private[12].example",
	} {
		t.Run(bypass, func(t *testing.T) {
			_, err := parseWindowsProxyConfig(false, "", "proxy.example:8080", bypass)
			if err == nil {
				t.Fatal("unrepresentable bypass was accepted")
			}
			if strings.Contains(err.Error(), "private") {
				t.Fatalf("bypass error exposed configuration: %v", err)
			}
		})
	}
}

func TestWindowsProxyWatchInitialSubtreeRearmAndCancellation(t *testing.T) {
	path, key := windowsProxyTestKey(t)
	changed, stop := startWindowsProxyWatch(t, path)
	awaitWindowsProxyChange(t, changed)

	if err := key.SetStringValue("ProxyServer", "test.invalid:8080"); err != nil {
		t.Fatal(err)
	}
	awaitWindowsProxyChange(t, changed)

	connections, _, err := registry.CreateKey(key, "Connections", registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = connections.Close()
		if err := registry.DeleteKey(key, "Connections"); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	awaitWindowsProxyChange(t, changed)
	for i := 0; i < 4; i++ {
		if err := connections.SetDWordValue("Revision", uint32(i+1)); err != nil {
			t.Fatal(err)
		}
		awaitWindowsProxyChange(t, changed)
	}

	// 调用方只保留一个脏标记；不消费期间写入不能阻塞取消或无限排队。
	for i := 0; i < 100; i++ {
		if err := key.SetDWordValue("Burst", uint32(i)); err != nil {
			t.Fatal(err)
		}
	}
	awaitWindowsProxyChange(t, changed)
	stop()
}

func TestWindowsProxyWatchMissingKeyCreationAndRecreation(t *testing.T) {
	path, key := windowsProxyTestKey(t)
	changed, stop := startWindowsProxyWatch(t, path+`\Missing\Internet Settings`)
	awaitWindowsProxyChange(t, changed)
	child, _, err := registry.CreateKey(key, `Missing\Internet Settings`, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = child.Close()
		_ = registry.DeleteKey(key, `Missing\Internet Settings`)
		_ = registry.DeleteKey(key, "Missing")
	})
	t.Cleanup(stop)
	awaitWindowsProxyChange(t, changed)
	if err := child.SetDWordValue("ProxyEnable", 1); err != nil {
		t.Fatal(err)
	}
	awaitWindowsProxyChange(t, changed)
	if err := child.Close(); err != nil {
		t.Fatal(err)
	}
	if err := registry.DeleteKey(key, `Missing\Internet Settings`); err != nil {
		t.Fatal(err)
	}
	awaitWindowsProxyChange(t, changed)
	child, _, err = registry.CreateKey(key, `Missing\Internet Settings`, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	awaitWindowsProxyChange(t, changed)
	if err := child.SetDWordValue("ProxyEnable", 0); err != nil {
		t.Fatal(err)
	}
	awaitWindowsProxyChange(t, changed)
	stop()
}

func TestWindowsProxyWatchCancelledBeforeSubscription(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	changed := make(chan struct{}, 1)
	if err := watchWindowsProxy(ctx, changed, ""); err != nil || len(changed) != 0 {
		t.Fatalf("cancelled watch returned %v with %d notifications", err, len(changed))
	}
	if _, err := readSystemProxy(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled read = %v; want context.Canceled", err)
	}
}

func TestWindowsProxyWatchMultipleSourcesMergeNotifications(t *testing.T) {
	var sources []windowsProxyWatchSource
	var keys []registry.Key
	for i := 0; i < 3; i++ {
		path, key := windowsProxyTestKey(t)
		// 测试只替换 hive/path；生产使用同一订阅路径覆盖 HKCU、HKLM 和机器策略。
		sources = append(sources, windowsProxyWatchSource{registry.CURRENT_USER, path})
		keys = append(keys, key)
	}
	changed, stop := startWindowsProxySourcesWatch(t, sources)
	awaitWindowsProxyChange(t, changed)
	for round := 0; round < 3; round++ {
		for _, key := range keys {
			if err := key.SetDWordValue("ProxyRevision", uint32(round+1)); err != nil {
				t.Fatal(err)
			}
			awaitWindowsProxyChange(t, changed)
		}
	}
	stop()
}

func TestWindowsProxyWatchSourceAccessDeniedFailsWithoutInitialNotification(t *testing.T) {
	allowedPath, _ := windowsProxyTestKey(t)
	deniedPath, deniedKey := windowsProxyTestKey(t)
	handle := windows.Handle(deniedKey)
	original, err := windows.GetSecurityInfo(handle, windows.SE_REGISTRY_KEY, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	originalDACL, _, err := original.DACL()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// 使用更改 ACL 之前打开的自有句柄恢复；绝不触及真实代理或机器策略。
		if err := windows.SetSecurityInfo(handle, windows.SE_REGISTRY_KEY, windows.DACL_SECURITY_INFORMATION, nil, nil, originalDACL, nil); err != nil {
			t.Error(err)
		}
	})
	denied, err := windows.SecurityDescriptorFromString("D:P(D;;0x10;;;WD)(A;;KA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	deniedDACL, _, err := denied.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetSecurityInfo(handle, windows.SE_REGISTRY_KEY, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, deniedDACL, nil); err != nil {
		t.Fatal(err)
	}
	changed := make(chan struct{}, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = watchWindowsProxySources(ctx, changed, []windowsProxyWatchSource{
		{registry.CURRENT_USER, allowedPath},
		{registry.CURRENT_USER, deniedPath},
	})
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("denied subscription returned %v; want ERROR_ACCESS_DENIED", err)
	}
	if len(changed) != 0 {
		t.Fatal("partial subscriptions published an initial notification")
	}
}

func TestWindowsProxyWatchRepeatedCancellation(t *testing.T) {
	path, _ := windowsProxyTestKey(t)
	for i := 0; i < 32; i++ {
		changed, stop := startWindowsProxyWatch(t, path)
		awaitWindowsProxyChange(t, changed)
		stop()
	}
}

func TestWindowsProxyNetworkAndRegistryNotifications(t *testing.T) {
	path, key := windowsProxyTestKey(t)
	fake := &windowsProxyNetworkFake{}
	changed, stop := startWindowsProxySourcesWithNetwork(t, []windowsProxyWatchSource{{registry.CURRENT_USER, path}}, fake.api())
	awaitWindowsProxyChange(t, changed)
	for round := 0; round < 3; round++ {
		for index := 0; index < 2; index++ {
			if err := fake.signal(index); err != nil {
				t.Fatal(err)
			}
			awaitWindowsProxyChange(t, changed)
		}
		if err := key.SetDWordValue("ProxyRevision", uint32(round+1)); err != nil {
			t.Fatal(err)
		}
		awaitWindowsProxyChange(t, changed)
	}
	stop()
	if got := fake.cancelled(); got != 2 {
		t.Fatalf("cancelled network subscriptions = %d; want 2", got)
	}
}

func TestWindowsProxyNetworkWaitsForRegistrationAndCancellation(t *testing.T) {
	path, _ := windowsProxyTestKey(t)
	routeEntered := make(chan struct{})
	routeReady := make(chan struct{})
	cancelEntered := make(chan struct{}, 2)
	cancelReady := make(chan struct{})
	fake := &windowsProxyNetworkFake{routeEntered: routeEntered, routeReady: routeReady, cancelEntered: cancelEntered, cancelReady: cancelReady}
	ctx, cancel := context.WithCancel(context.Background())
	changed := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- watchWindowsProxySourcesWithNetwork(ctx, changed, []windowsProxyWatchSource{{registry.CURRENT_USER, path}}, fake.api())
	}()
	var routeOnce, cancelOnce sync.Once
	joined := false
	t.Cleanup(func() {
		routeOnce.Do(func() { close(routeReady) })
		cancelOnce.Do(func() { close(cancelReady) })
		cancel()
		if !joined {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("network watch did not finish test cleanup")
			}
		}
	})
	select {
	case <-routeEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("route registration was not reached")
	}
	select {
	case <-changed:
		t.Fatal("initial event arrived before network subscription was ready")
	default:
	}
	routeOnce.Do(func() { close(routeReady) })
	awaitWindowsProxyChange(t, changed)
	cancel()
	select {
	case <-cancelEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("network cancellation was not reached")
	}
	select {
	case err := <-done:
		joined = true
		t.Fatalf("watch returned before native cancellation joined: %v", err)
	default:
	}
	// 模拟注销期间仍在途的原生回调；句柄和 context 必须保留至 join 返回。
	if err := fake.signal(0); err != nil {
		t.Fatal(err)
	}
	cancelOnce.Do(func() { close(cancelReady) })
	select {
	case err := <-done:
		joined = true
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch did not join network cancellation")
	}
	if got := fake.cancelled(); got != 2 {
		t.Fatalf("cancelled network subscriptions = %d; want 2", got)
	}
}

func TestWindowsProxyNetworkPartialRegistrationFailureCleansUp(t *testing.T) {
	path, _ := windowsProxyTestKey(t)
	registrationErr := errors.New("test route subscription failure")
	fake := &windowsProxyNetworkFake{routeErr: registrationErr}
	changed := make(chan struct{}, 1)
	err := watchWindowsProxySourcesWithNetwork(context.Background(), changed, []windowsProxyWatchSource{{registry.CURRENT_USER, path}}, fake.api())
	if !errors.Is(err, registrationErr) {
		t.Fatalf("subscription error = %v; want route failure", err)
	}
	if got := fake.cancelled(); got != 1 {
		t.Fatalf("cancelled partial subscriptions = %d; want 1", got)
	}
	if len(changed) != 0 {
		t.Fatal("failed network registration published an initial event")
	}
}

func TestWindowsProxyRegistryFailureCancelsNetworkSubscriptions(t *testing.T) {
	fake := &windowsProxyNetworkFake{}
	changed := make(chan struct{}, 1)
	err := watchWindowsProxySourcesWithNetwork(context.Background(), changed, []windowsProxyWatchSource{{registry.CURRENT_USER, "invalid"}}, fake.api())
	if err == nil || fake.cancelled() != 2 {
		t.Fatalf("registry failure = %v; cancelled network subscriptions = %d", err, fake.cancelled())
	}
	if len(changed) != 0 {
		t.Fatal("failed registry subscription published an initial event")
	}
}

type windowsProxyNetworkRegistration struct {
	callback uintptr
	context  unsafe.Pointer
}

type windowsProxyNetworkFake struct {
	mu            sync.Mutex
	registrations []windowsProxyNetworkRegistration
	cancelCount   int
	routeErr      error
	routeEntered  chan struct{}
	routeReady    chan struct{}
	cancelEntered chan struct{}
	cancelReady   chan struct{}
}

func (f *windowsProxyNetworkFake) api() *windowsProxyNetworkAPI {
	return &windowsProxyNetworkAPI{
		notifyInterface: f.register,
		notifyRoute: func(family uint16, callback uintptr, callerContext unsafe.Pointer, initial bool, handle *windows.Handle) error {
			if f.routeEntered != nil {
				close(f.routeEntered)
				<-f.routeReady
			}
			if f.routeErr != nil {
				return f.routeErr
			}
			return f.register(family, callback, callerContext, initial, handle)
		},
		cancel: func(handle windows.Handle) error {
			if f.cancelEntered != nil {
				f.cancelEntered <- struct{}{}
				<-f.cancelReady
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if handle < 1 || int(handle) > len(f.registrations) {
				return errors.New("test received an invalid network notification handle")
			}
			f.cancelCount++
			return nil
		},
	}
}

func (f *windowsProxyNetworkFake) register(family uint16, callback uintptr, callerContext unsafe.Pointer, initial bool, handle *windows.Handle) error {
	if family != windows.AF_UNSPEC || initial || callerContext == nil {
		return errors.New("unexpected network notification parameters")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.registrations = append(f.registrations, windowsProxyNetworkRegistration{callback, callerContext})
	*handle = windows.Handle(len(f.registrations))
	return nil
}

func (f *windowsProxyNetworkFake) signal(index int) error {
	f.mu.Lock()
	registration := f.registrations[index]
	f.mu.Unlock()
	// 执行生产回调的原生入口，不触发或修改机器的真实网络配置。
	_, _, _ = syscall.SyscallN(registration.callback, uintptr(registration.context), 0, 0)
	return nil
}

func (f *windowsProxyNetworkFake) cancelled() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cancelCount
}

func windowsProxyTestKey(t *testing.T) (string, registry.Key) {
	t.Helper()
	// 仅创建本测试拥有的 HKCU 专用项，绝不写真实 Internet Settings。
	path := fmt.Sprintf(`Software\SpoolProxyTest-%d-%d`, os.Getpid(), time.Now().UnixNano())
	key, existed, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	if existed {
		_ = key.Close()
		t.Fatal("test registry key unexpectedly exists")
	}
	t.Cleanup(func() {
		_ = key.Close()
		if err := registry.DeleteKey(registry.CURRENT_USER, path); err != nil {
			t.Error(err)
		}
	})
	return path, key
}

func startWindowsProxyWatch(t *testing.T, path string) (<-chan struct{}, func()) {
	t.Helper()
	return startWindowsProxySourcesWatch(t, []windowsProxyWatchSource{{registry.CURRENT_USER, path}})
}

func startWindowsProxySourcesWatch(t *testing.T, sources []windowsProxyWatchSource) (<-chan struct{}, func()) {
	t.Helper()
	return startWindowsProxySourcesWithNetwork(t, sources, nil)
}

func startWindowsProxySourcesWithNetwork(t *testing.T, sources []windowsProxyWatchSource, api *windowsProxyNetworkAPI) (<-chan struct{}, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	changed := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() { done <- watchWindowsProxySourcesWithNetwork(ctx, changed, sources, api) }()
	stopped := false
	stop := func() {
		t.Helper()
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("watch returned on cancellation: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("watch did not synchronously finish cancellation")
		}
	}
	t.Cleanup(stop)
	return changed, stop
}

func awaitWindowsProxyChange(t *testing.T, changed <-chan struct{}) {
	t.Helper()
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("missing Windows registry change notification")
	}
}
