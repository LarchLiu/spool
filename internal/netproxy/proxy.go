// Package netproxy owns Spool's process-wide outbound HTTP proxy policy.
package netproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync/atomic"

	"golang.org/x/net/http/httpproxy"
)

// ErrSystemProxyConfig 表示已成功读取但无法安全执行的系统配置，不是临时读取故障。
var ErrSystemProxyConfig = errors.New("unsupported or invalid system proxy configuration")

type systemProxy struct {
	http, https   string
	exceptions    []string
	excludeSimple bool
}

type Policy struct {
	resolve     func(*url.URL) (*url.URL, error)
	config      httpproxy.Config
	system      systemProxy
	unavailable error
}

type Options struct {
	Enabled        bool
	UseSystemProxy bool
	ProxyURL       string
	NoProxy        string
}

func (o Options) Validate() error {
	raw := strings.TrimSpace(o.ProxyURL)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") || (u.Path != "" && u.Path != "/") || strings.ContainsAny(raw, " \t\r\n") {
		return fmt.Errorf("Proxy URL must be an http(s) or socks5(h) URL without a path, query or fragment.")
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return fmt.Errorf("Proxy URL must be an http(s) or socks5(h) URL without a path, query or fragment.")
	}
	if port := u.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return fmt.Errorf("Proxy URL port must be between 1 and 65535.")
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return fmt.Errorf("Proxy URL port must be between 1 and 65535.")
	}
	return nil
}

var activeProxy atomic.Pointer[Policy]

func init() {
	activeProxy.Store(newPolicy(environmentConfig(), systemProxy{}))
	// Install before HTTP users (including the signed update source) start.
	// The transport stays immutable; requests read an atomic policy snapshot.
	http.DefaultTransport.(*http.Transport).Proxy = Proxy
}

func environmentConfig() *httpproxy.Config {
	config := httpproxy.FromEnvironment()
	all := os.Getenv("ALL_PROXY")
	if all == "" {
		all = os.Getenv("all_proxy")
	}
	if config.HTTPProxy == "" {
		config.HTTPProxy = all
	}
	if config.HTTPSProxy == "" {
		config.HTTPSProxy = all
	}
	return config
}

// Prepare resolves the selected proxy mode without changing the active policy.
func Prepare(ctx context.Context, options Options) (*Policy, error) {
	return prepare(ctx, options, readSystemProxy)
}

func prepare(ctx context.Context, options Options, readSystem func(context.Context) (systemProxy, error)) (*Policy, error) {
	if err := options.Validate(); err != nil {
		return nil, err
	}
	if !options.Enabled {
		return newPolicy(&httpproxy.Config{}, systemProxy{}), nil
	}
	config := environmentConfig()
	if options.UseSystemProxy {
		proxy, err := readSystem(ctx)
		if err != nil {
			return nil, err
		}
		return newPolicy(config, proxy), nil
	}
	if address := strings.TrimSpace(options.ProxyURL); address != "" {
		config.HTTPProxy, config.HTTPSProxy = address, address
		config.CGI = false
	}
	if bypass := strings.TrimSpace(options.NoProxy); bypass != "" {
		config.NoProxy = bypass
	}
	return newPolicy(config, systemProxy{}), nil
}

func newPolicy(config *httpproxy.Config, proxy systemProxy) *Policy {
	merged := *config
	if merged.HTTPProxy == "" {
		merged.HTTPProxy = proxy.http
	}
	if merged.HTTPSProxy == "" {
		merged.HTTPSProxy = proxy.https
	}
	resolve := merged.ProxyFunc()
	commandSystem := systemProxy{}
	if config.HTTPProxy == "" && proxy.http != "" || config.HTTPSProxy == "" && proxy.https != "" {
		commandSystem = proxy
	}
	return &Policy{config: merged, system: commandSystem, resolve: func(target *url.URL) (*url.URL, error) {
		host := strings.ToLower(strings.TrimSuffix(target.Hostname(), "."))
		ip := net.ParseIP(host)
		if host == "localhost" || strings.HasSuffix(host, ".localhost") || ip != nil && ip.IsLoopback() {
			return nil, nil
		}
		// 系统 bypass 只作用于系统代理回退，不改变显式环境代理及其 NO_PROXY。
		usesSystem := target.Scheme == "http" && config.HTTPProxy == "" || target.Scheme == "https" && config.HTTPSProxy == ""
		if usesSystem {
			if proxy.excludeSimple && !strings.Contains(target.Hostname(), ".") && ip == nil {
				return nil, nil
			}
			for _, exception := range proxy.exceptions {
				if matchesException(host, exception) {
					return nil, nil
				}
			}
		}
		return resolve(target)
	}}
}

func matchesException(host, exception string) bool {
	exception = strings.ToLower(strings.TrimSpace(exception))
	if expectedIP := net.ParseIP(exception); expectedIP != nil {
		return expectedIP.Equal(net.ParseIP(host))
	}
	if _, block, err := net.ParseCIDR(exception); err == nil {
		return block.Contains(net.ParseIP(host))
	}
	if strings.HasPrefix(exception, ".") {
		return host == exception[1:] || strings.HasSuffix(host, exception)
	}
	matched, _ := path.Match(exception, host)
	return matched
}

// Activate applies a prepared policy to subsequent built-in HTTP requests and
// Environment calls. Existing connections and subprocesses are untouched.
func Activate(policy *Policy) {
	activeProxy.Store(policy)
	http.DefaultTransport.(*http.Transport).CloseIdleConnections()
}

// ActivateIfChanged 仅在策略发生变化时更新，避免重复通知导致空闲连接反复关闭。
func ActivateIfChanged(policy *Policy) bool {
	for {
		current := activeProxy.Load()
		if current.same(policy) {
			return false
		}
		if activeProxy.CompareAndSwap(current, policy) {
			http.DefaultTransport.(*http.Transport).CloseIdleConnections()
			return true
		}
	}
}

// WatchSystemProxy 订阅系统代理变更，并在订阅期间同步调用 notify。
// 返回前会等待平台监听、子进程和原生回调全部退出。
func WatchSystemProxy(ctx context.Context, notify func()) error {
	return watchSystemProxyWith(ctx, watchSystemProxy, notify)
}

func watchSystemProxyWith(ctx context.Context, watch func(context.Context, chan<- struct{}) error, notify func()) error {
	if notify == nil {
		return fmt.Errorf("system proxy notification callback is required")
	}
	changed := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- watch(ctx, changed)
	}()
	for {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			// 必须等待原生监听释放资源后，所属 Service worker 才能退出。
			return <-done
		case _, ok := <-changed:
			if !ok {
				return <-done
			}
			notify()
		}
	}
}

func (p *Policy) same(other *Policy) bool {
	if p == nil || other == nil || p.config != other.config ||
		p.system.http != other.system.http || p.system.https != other.system.https ||
		p.system.excludeSimple != other.system.excludeSimple ||
		strings.Join(p.system.exceptions, "\x00") != strings.Join(other.system.exceptions, "\x00") {
		return false
	}
	return (p.unavailable == nil) == (other.unavailable == nil)
}

// Reject keeps local operations available while shared HTTP clients and new
// network-capable subprocesses report the unavailable policy. Activating a
// successfully prepared policy restores normal request handling.
func Reject(err error) {
	Activate(&Policy{unavailable: err, resolve: func(target *url.URL) (*url.URL, error) {
		if loopback(target.Hostname()) {
			return nil, nil
		}
		return nil, err
	}})
}

func loopback(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	ip := net.ParseIP(host)
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || ip != nil && ip.IsLoopback()
}

func Proxy(req *http.Request) (*url.URL, error) {
	return Resolve(req.URL)
}

// Resolve is also used by the embedded Tailscale SDK's proxy hook.
func Resolve(target *url.URL) (*url.URL, error) {
	return activeProxy.Load().resolve(target)
}

func systemProxyAddress(host, port string) (string, error) {
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 || host == "" || strings.ContainsAny(host, " \t\r\n/@?#\\%") {
		return "", fmt.Errorf("invalid system proxy host or port")
	}
	if strings.ContainsAny(host, "[]") {
		if !strings.HasPrefix(host, "[") || !strings.HasSuffix(host, "]") {
			return "", fmt.Errorf("invalid system proxy host or port")
		}
		host = host[1 : len(host)-1]
		if !strings.Contains(host, ":") || net.ParseIP(host) == nil {
			return "", fmt.Errorf("invalid system proxy host or port")
		}
	}
	if strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return "", fmt.Errorf("invalid system proxy host or port")
	}
	address := "http://" + net.JoinHostPort(host, port)
	parsed, err := url.Parse(address)
	if err != nil || parsed.Hostname() != host || parsed.Port() != port {
		return "", fmt.Errorf("invalid system proxy host or port")
	}
	return address, nil
}
