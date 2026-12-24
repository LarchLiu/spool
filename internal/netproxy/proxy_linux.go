//go:build linux

package netproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	gsettingsReadTimeout = 2 * time.Second
	gsettingsOutputLimit = 64 << 10
	dbusCallTimeout      = 3 * time.Second
)

var errGNOMEUnavailable = errors.New("GNOME system proxy settings are unavailable")

func readSystemProxy(ctx context.Context) (systemProxy, error) {
	if !isGNOMEDesktop() {
		return systemProxy{}, nil
	}
	if _, err := exec.LookPath("gsettings"); err != nil {
		return systemProxy{}, errGNOMEUnavailable
	}
	mode, err := readGSetting(ctx, "org.gnome.system.proxy", "mode")
	if err != nil {
		return systemProxy{}, err
	}
	mode, err = parseGSettingsString(mode)
	if err != nil {
		return systemProxy{}, fmt.Errorf("%w: GNOME system proxy mode is invalid", ErrSystemProxyConfig)
	}
	switch mode {
	case "none":
		return systemProxy{}, nil
	case "auto":
		return systemProxy{}, fmt.Errorf("%w: GNOME automatic proxy configuration (PAC) is not supported", ErrSystemProxyConfig)
	case "manual":
		return readGNOMEManualProxy(ctx)
	default:
		return systemProxy{}, fmt.Errorf("%w: GNOME system proxy mode is not supported", ErrSystemProxyConfig)
	}
}

func readGNOMEManualProxy(ctx context.Context) (systemProxy, error) {
	ignoreHosts, err := readGSetting(ctx, "org.gnome.system.proxy", "ignore-hosts")
	if err != nil {
		return systemProxy{}, err
	}
	exceptions, err := parseGSettingsStringArray(ignoreHosts)
	if err != nil {
		return systemProxy{}, fmt.Errorf("%w: GNOME system proxy bypass list is invalid", ErrSystemProxyConfig)
	}
	httpProxy, err := readGNOMEEndpoint(ctx, "org.gnome.system.proxy.http")
	if err != nil {
		return systemProxy{}, err
	}
	httpsProxy, err := readGNOMEEndpoint(ctx, "org.gnome.system.proxy.https")
	if err != nil {
		return systemProxy{}, err
	}
	// GNOME 为未单独配置的 HTTPS 连接复用 HTTP 代理，而非静默直连。
	if httpsProxy == "" {
		httpsProxy = httpProxy
	}
	if httpProxy != "" {
		authentication, err := readGSetting(ctx, "org.gnome.system.proxy.http", "use-authentication")
		if err != nil {
			return systemProxy{}, err
		}
		usesAuthentication, err := strconv.ParseBool(authentication)
		if err != nil {
			return systemProxy{}, fmt.Errorf("%w: GNOME HTTP proxy authentication setting is invalid", ErrSystemProxyConfig)
		}
		if usesAuthentication {
			return systemProxy{}, fmt.Errorf("%w: GNOME HTTP proxy authentication is not supported", ErrSystemProxyConfig)
		}
	}
	socksProxy, err := readGNOMEEndpoint(ctx, "org.gnome.system.proxy.socks")
	if err != nil {
		return systemProxy{}, err
	}
	if socksProxy != "" && (httpProxy == "" || httpsProxy == "") {
		return systemProxy{}, fmt.Errorf("%w: GNOME SOCKS system proxy fallback is not supported", ErrSystemProxyConfig)
	}
	if httpProxy == "" && httpsProxy == "" {
		return systemProxy{}, nil
	}

	proxy := systemProxy{http: httpProxy, https: httpsProxy}
	for _, exception := range exceptions {
		exception, err = normalizeGNOMEException(exception)
		if err != nil {
			return systemProxy{}, err
		}
		if exception != "" {
			proxy.exceptions = append(proxy.exceptions, exception)
		}
	}
	return proxy, nil
}

func normalizeGNOMEException(exception string) (string, error) {
	exception = strings.TrimRight(exception, " \t\r\n")
	if exception == "" {
		return "", nil
	}
	if ip := net.ParseIP(exception); ip != nil {
		return ip.String(), nil
	}
	if _, network, err := net.ParseCIDR(exception); err == nil {
		return network.String(), nil
	}
	// GSimpleProxyResolver 的三种域名写法都匹配域名本身及其子域。
	// 共享匹配器仅匹配主机，无法准确表达其他 glob 或带端口的 bypass 规则。
	exception = strings.TrimPrefix(exception, "*.")
	exception = strings.TrimPrefix(exception, ".")
	if exception == "" || strings.ContainsAny(exception, " \t\r\n*?/[]:@#<>\\%,") {
		return "", fmt.Errorf("%w: GNOME system proxy bypass entry is not supported", ErrSystemProxyConfig)
	}
	return "." + exception, nil
}

func readGNOMEEndpoint(ctx context.Context, schema string) (string, error) {
	rawHost, err := readGSetting(ctx, schema, "host")
	if err != nil {
		return "", err
	}
	rawPort, err := readGSetting(ctx, schema, "port")
	if err != nil {
		return "", err
	}
	host, err := parseGSettingsString(rawHost)
	if err != nil {
		return "", fmt.Errorf("%w: GNOME system proxy host setting is invalid", ErrSystemProxyConfig)
	}
	// GNOME 仅在 host 非空且 port 非零时启用该协议的代理。
	if host == "" || rawPort == "0" {
		return "", nil
	}
	address, err := systemProxyAddress(host, rawPort)
	if err != nil {
		return "", fmt.Errorf("%w: GNOME system proxy host or port is invalid", ErrSystemProxyConfig)
	}
	return address, nil
}

func readGSetting(ctx context.Context, schema, key string) (string, error) {
	readCtx, cancel := context.WithTimeout(ctx, gsettingsReadTimeout)
	defer cancel()
	command := exec.CommandContext(readCtx, "gsettings", "get", schema, key)
	command.Stderr = io.Discard
	command.WaitDelay = 200 * time.Millisecond
	stdout, err := command.StdoutPipe()
	if err != nil {
		return "", errGNOMEUnavailable
	}
	if err := command.Start(); err != nil {
		return "", errGNOMEUnavailable
	}
	pipeClosed := make(chan struct{})
	closePipe := context.AfterFunc(readCtx, func() {
		stdout.Close()
		close(pipeClosed)
	})
	defer func() {
		if !closePipe() {
			<-pipeClosed
		}
	}()
	output, readErr := io.ReadAll(io.LimitReader(stdout, gsettingsOutputLimit+1))
	if readErr != nil || len(output) > gsettingsOutputLimit {
		// 先停止进程，再 Wait，防止超长输出或读错误时卡在仍运行的子进程上。
		cancel()
	}
	waitErr := command.Wait()
	if len(output) > gsettingsOutputLimit {
		return "", errors.New("read GNOME system proxy settings: output exceeded limit")
	}
	if readCtx.Err() != nil {
		return "", errors.New("read GNOME system proxy settings: command timed out or was cancelled")
	}
	if readErr != nil {
		return "", errors.New("read GNOME system proxy settings: could not read output")
	}
	if waitErr != nil {
		return "", errGNOMEUnavailable
	}
	return strings.TrimSpace(string(output)), nil
}

func parseGSettingsString(value string) (string, error) {
	value = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(value), "@s "))
	parsed, rest, err := parseGSettingsQuoted(value)
	if err != nil || strings.TrimSpace(rest) != "" {
		return "", errors.New("invalid GVariant string")
	}
	return parsed, nil
}

func parseGSettingsQuoted(value string) (string, string, error) {
	if len(value) < 2 || value[0] != '\'' && value[0] != '"' {
		return "", "", errors.New("invalid GVariant string")
	}
	quote := value[0]
	value = value[1:]
	var result strings.Builder
	for len(value) > 0 {
		if value[0] == quote {
			return result.String(), value[1:], nil
		}
		character, _, rest, err := strconv.UnquoteChar(value, quote)
		if err != nil {
			return "", "", errors.New("invalid GVariant string")
		}
		result.WriteRune(character)
		value = rest
	}
	return "", "", errors.New("invalid GVariant string")
}

func parseGSettingsStringArray(value string) ([]string, error) {
	value = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(value), "@as "))
	if len(value) < 2 || value[0] != '[' || value[len(value)-1] != ']' {
		return nil, errors.New("invalid GVariant string array")
	}
	value = strings.TrimSpace(value[1 : len(value)-1])
	var entries []string
	for value != "" {
		entry, rest, err := parseGSettingsQuoted(value)
		if err != nil {
			return nil, errors.New("invalid GVariant string array")
		}
		entries = append(entries, entry)
		value = strings.TrimSpace(rest)
		if value == "" {
			break
		}
		if value[0] != ',' || strings.TrimSpace(value[1:]) == "" {
			return nil, errors.New("invalid GVariant string array")
		}
		value = strings.TrimSpace(value[1:])
	}
	return entries, nil
}

func isGNOMEDesktop() bool {
	for _, desktop := range strings.Split(os.Getenv("XDG_CURRENT_DESKTOP"), ":") {
		if strings.EqualFold(strings.TrimSpace(desktop), "GNOME") {
			return true
		}
	}
	return false
}

func watchSystemProxy(ctx context.Context, changed chan<- struct{}) error {
	if !isGNOMEDesktop() {
		<-ctx.Done()
		return nil
	}
	if backend := os.Getenv("GSETTINGS_BACKEND"); backend != "" && backend != "dconf" {
		return errors.New("watch GNOME system proxy settings: custom GSettings backend is not supported")
	}
	conn, err := connectGNOMESessionBus(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	signals := make(chan *dbus.Signal, 32)
	conn.Signal(signals)
	callCtx, cancel := context.WithTimeout(ctx, dbusCallTimeout)
	defer cancel()
	// dconf 的 Notify 递归覆盖子路径；AddMatch 回复是可确认的订阅就绪屏障。
	// 官方协议见 GNOME/dconf 的 service/ca.desrt.dconf.xml 与 engine/dconf-engine.c。
	if err := conn.AddMatchSignalContext(callCtx,
		dbus.WithMatchInterface("ca.desrt.dconf.Writer"),
		dbus.WithMatchMember("Notify"),
		dbus.WithMatchPathNamespace(dbus.ObjectPath("/ca/desrt/dconf")),
		dbus.WithMatchArgPath(0, "/system/proxy/"),
	); err != nil {
		return errors.New("watch GNOME system proxy settings: could not subscribe to dconf notifications")
	}
	signalProxyChange(ctx, changed)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-conn.Context().Done():
			if ctx.Err() != nil {
				return nil
			}
			return errors.New("watch GNOME system proxy settings: session bus connection stopped")
		case signal, ok := <-signals:
			if !ok {
				return errors.New("watch GNOME system proxy settings: session bus connection stopped")
			}
			if dconfSignalTouchesProxy(signal) {
				signalProxyChange(ctx, changed)
			}
		}
	}
}

func connectGNOMESessionBus(ctx context.Context) (*dbus.Conn, error) {
	address := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	if address == "" && os.Getenv("XDG_RUNTIME_DIR") != "" {
		address = "unix:path=" + filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "bus")
	}
	// 不自动启动总线或读取其他桌面会话文件；只连接当前会话的本地 Unix 地址。
	var socket string
	for _, candidate := range strings.Split(address, ";") {
		parameters, ok := strings.CutPrefix(candidate, "unix:")
		if !ok {
			continue
		}
		for _, parameter := range strings.Split(parameters, ",") {
			key, value, ok := strings.Cut(parameter, "=")
			if !ok || key != "path" && key != "abstract" {
				continue
			}
			decoded, err := url.PathUnescape(value)
			if err != nil || decoded == "" || strings.ContainsRune(decoded, 0) {
				continue
			}
			socket = decoded
			if key == "abstract" {
				socket = "\x00" + socket
			}
			break
		}
		if socket != "" {
			break
		}
	}
	if socket == "" {
		return nil, errors.New("watch GNOME system proxy settings: no local session bus is available")
	}
	connectCtx, cancel := context.WithTimeout(ctx, dbusCallTimeout)
	defer cancel()
	raw, err := (&net.Dialer{}).DialContext(connectCtx, "unix", socket)
	if err != nil {
		return nil, errors.New("watch GNOME system proxy settings: session bus is unavailable")
	}
	deadline, _ := connectCtx.Deadline()
	_ = raw.SetDeadline(deadline)
	conn, err := dbus.NewConn(raw, dbus.WithContext(ctx))
	if err != nil {
		raw.Close()
		return nil, errors.New("watch GNOME system proxy settings: session bus connection failed")
	}
	if err := conn.Auth([]dbus.Auth{dbus.AuthExternal(strconv.Itoa(os.Geteuid()))}); err != nil {
		conn.Close()
		return nil, errors.New("watch GNOME system proxy settings: session bus authentication failed")
	}
	if err := conn.Hello(); err != nil {
		conn.Close()
		return nil, errors.New("watch GNOME system proxy settings: session bus greeting failed")
	}
	_ = raw.SetDeadline(time.Time{})
	return conn, nil
}

func dconfSignalTouchesProxy(signal *dbus.Signal) bool {
	if signal == nil || signal.Name != "ca.desrt.dconf.Writer.Notify" || !strings.HasPrefix(string(signal.Path), "/ca/desrt/dconf/") || len(signal.Body) != 3 {
		return false
	}
	prefix, ok := signal.Body[0].(string)
	if !ok || !strings.HasPrefix(prefix, "/") {
		return false
	}
	changes, ok := signal.Body[1].([]string)
	if !ok {
		return false
	}
	if _, ok := signal.Body[2].(string); !ok {
		return false
	}
	for _, change := range changes {
		path := strings.TrimSuffix(prefix+change, "/")
		if path == "" || path == "/system" || path == "/system/proxy" || strings.HasPrefix(path, "/system/proxy/") {
			return true
		}
	}
	return false
}

func signalProxyChange(ctx context.Context, changed chan<- struct{}) {
	select {
	case changed <- struct{}{}:
	case <-ctx.Done():
	default:
	}
}
