//go:build windows

package netproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const windowsInternetSettings = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

// 对应 WINHTTP_CURRENT_USER_IE_PROXY_CONFIG；BOOL 始终为 32 位，指针由 Go 对齐。
type windowsIEProxyConfig struct {
	autoDetect  uint32
	autoConfig  *uint16
	proxy       *uint16
	proxyBypass *uint16
}

var (
	windowsGetIEProxyConfig = windows.NewLazySystemDLL("winhttp.dll").NewProc("WinHttpGetIEProxyConfigForCurrentUser")
	windowsGlobalFree       = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalFree")
)

func readSystemProxy(ctx context.Context) (systemProxy, error) {
	if err := ctx.Err(); err != nil {
		return systemProxy{}, err
	}
	var config windowsIEProxyConfig
	defer freeWindowsProxyConfig(&config)
	ok, _, callErr := windowsGetIEProxyConfig.Call(uintptr(unsafe.Pointer(&config)))
	if ok == 0 {
		if errors.Is(callErr, windows.ERROR_FILE_NOT_FOUND) {
			return systemProxy{}, nil
		}
		return systemProxy{}, errors.New("read Windows current-user proxy settings failed")
	}

	// WinHTTP 返回当前活动连接的有效 WinINet 设置，避免仅根据裸注册表中的
	// ProxyEnable/AutoDetect 推断而忽略 Connections 内启用的 PAC 或 WPAD。
	proxy, err := parseWindowsProxyConfig(config.autoDetect != 0,
		windows.UTF16PtrToString(config.autoConfig),
		windows.UTF16PtrToString(config.proxy),
		windows.UTF16PtrToString(config.proxyBypass))
	if ctx.Err() != nil {
		return systemProxy{}, ctx.Err()
	}
	if err != nil {
		return systemProxy{}, fmt.Errorf("%w: %v", ErrSystemProxyConfig, err)
	}
	return proxy, nil
}

func freeWindowsProxyConfig(config *windowsIEProxyConfig) {
	for _, value := range []*uint16{config.proxy, config.proxyBypass, config.autoConfig} {
		if value != nil {
			_, _, _ = windowsGlobalFree.Call(uintptr(unsafe.Pointer(value)))
		}
	}
}

func parseWindowsProxyConfig(autoDetect bool, autoConfig, server, bypass string) (systemProxy, error) {
	// 即使同时存在静态代理，也不能私自忽略可能按 URL 决策的自动配置。
	if strings.TrimSpace(autoConfig) != "" {
		return systemProxy{}, errors.New("Windows automatic proxy configuration (PAC) is not supported")
	}
	if autoDetect {
		return systemProxy{}, errors.New("Windows automatic proxy discovery (WPAD) is not supported")
	}
	if strings.TrimSpace(server) == "" {
		return systemProxy{}, nil
	}
	proxy, err := parseWindowsProxyServer(server)
	if err != nil {
		return systemProxy{}, err
	}
	if err := parseWindowsProxyBypass(bypass, &proxy); err != nil {
		return systemProxy{}, err
	}
	return proxy, nil
}

func parseWindowsProxyServer(server string) (systemProxy, error) {
	server = strings.TrimSpace(server)
	if server == "" {
		return systemProxy{}, errors.New("Windows static proxy is enabled without a proxy server")
	}
	values := make(map[string]string)
	if !strings.Contains(server, "=") {
		values["http"], values["https"] = server, server
	} else {
		for _, entry := range strings.Split(server, ";") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			key, value, ok := strings.Cut(entry, "=")
			key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
			if !ok || key == "" || value == "" {
				return systemProxy{}, errors.New("Windows static proxy setting is malformed")
			}
			if key != "http" && key != "https" {
				return systemProxy{}, errors.New("Windows static proxy protocol is not supported")
			}
			if _, exists := values[key]; exists {
				return systemProxy{}, errors.New("Windows static proxy setting contains a duplicate protocol")
			}
			values[key] = value
		}
	}

	var result systemProxy
	var err error
	if value := values["http"]; value != "" {
		result.http, err = windowsProxyAddress(value)
		if err != nil {
			return systemProxy{}, err
		}
	}
	if value := values["https"]; value != "" {
		result.https, err = windowsProxyAddress(value)
		if err != nil {
			return systemProxy{}, err
		}
	}
	if result.http == "" && result.https == "" {
		return systemProxy{}, errors.New("Windows static proxy setting has no HTTP or HTTPS proxy")
	}
	return result, nil
}

func windowsProxyAddress(address string) (string, error) {
	address = strings.TrimSpace(address)
	if address == "" || strings.ContainsAny(address, " \t\r\n;,@\\?#") {
		return "", errors.New("Windows static proxy address is invalid")
	}
	if !strings.Contains(address, "://") {
		address = "http://" + address
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("Windows static proxy address is invalid or unsupported")
	}
	host := u.Hostname()
	if strings.HasPrefix(u.Host, "[") && (net.ParseIP(host) == nil || !strings.Contains(host, ":")) || strings.Contains(host, ":") && !strings.HasPrefix(u.Host, "[") {
		return "", errors.New("Windows static proxy address is invalid")
	}
	if net.ParseIP(host) == nil {
		for _, char := range host {
			if char != '.' && char != '-' && char != '_' && !(char >= 'a' && char <= 'z') && !(char >= 'A' && char <= 'Z') && !(char >= '0' && char <= '9') {
				return "", errors.New("Windows static proxy address is invalid")
			}
		}
	}
	if port := u.Port(); port != "" {
		if number, err := strconv.Atoi(port); err != nil || number < 1 || number > 65535 {
			return "", errors.New("Windows static proxy port is invalid")
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return "", errors.New("Windows static proxy port is invalid")
	}
	// WinINet 的无端口 HTTP 代理默认使用 80；HTTPS 代理连接默认使用 443。
	return u.String(), nil
}

func parseWindowsProxyBypass(bypass string, proxy *systemProxy) error {
	for _, item := range strings.Split(bypass, ";") {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" {
			continue
		}
		if item == "<local>" {
			proxy.excludeSimple = true
			continue
		}
		// 共享匹配器只接受主机或 IP 的 glob；拒绝端口、URL 及未支持的宏，
		// 不把系统 bypass 混入环境 NO_PROXY，也不把未知语法误解成更宽的直连规则。
		if strings.ContainsAny(item, " \t\r\n/@?#<>\\,") {
			return errors.New("Windows proxy bypass entry is not supported")
		}
		if strings.ContainsAny(item, "[]:") {
			if strings.ContainsAny(item, "[]") && (!strings.HasPrefix(item, "[") || !strings.HasSuffix(item, "]")) {
				return errors.New("Windows proxy bypass IP literal is invalid")
			}
			ip := net.ParseIP(strings.TrimSuffix(strings.TrimPrefix(item, "["), "]"))
			if ip == nil {
				return errors.New("Windows proxy bypass entry with a port or pattern is not supported")
			}
			item = ip.String()
		}
		if strings.HasPrefix(item, ".") {
			// Windows 的主机 glob 不把前导点当作 NO_PROXY 后缀语法。
			return errors.New("Windows proxy bypass entry is not supported")
		}
		proxy.exceptions = append(proxy.exceptions, item)
	}
	return nil
}

type windowsProxyWatchSource struct {
	root registry.Key
	path string
}

func watchSystemProxy(ctx context.Context, changed chan<- struct{}) error {
	return watchWindowsProxySourcesWithNetwork(ctx, changed, []windowsProxyWatchSource{
		{registry.CURRENT_USER, windowsInternetSettings},
		{registry.LOCAL_MACHINE, windowsInternetSettings},
		{registry.LOCAL_MACHINE, `Software\Policies\Microsoft\Windows\CurrentVersion\Internet Settings`},
	}, &windowsProxyNetworkAPI{
		notifyInterface: windows.NotifyIpInterfaceChange,
		notifyRoute:     windows.NotifyRouteChange2,
		cancel:          windows.CancelMibChangeNotify2,
	})
}

// 测试可传入专用 HKCU 子项；生产只读订阅，不创建或修改用户设置。
func watchWindowsProxy(ctx context.Context, changed chan<- struct{}, settingsPath string) error {
	return watchWindowsProxySources(ctx, changed, []windowsProxyWatchSource{{registry.CURRENT_USER, settingsPath}})
}

type windowsProxyNetworkAPI struct {
	notifyInterface func(uint16, uintptr, unsafe.Pointer, bool, *windows.Handle) error
	notifyRoute     func(uint16, uintptr, unsafe.Pointer, bool, *windows.Handle) error
	cancel          func(windows.Handle) error
}

// 两种 IP Helper 通知具有相同的回调参数布局；不读取临时 row，也不在回调中
// 读取代理、等待锁或注销通知，回调仅设置一个非阻塞的自动复位事件。
var windowsProxyNetworkCallback = windows.NewCallback(func(callerContext unsafe.Pointer, _ unsafe.Pointer, _ uint32) uintptr {
	_ = windows.SetEvent(*(*windows.Handle)(callerContext))
	return 0
})

func subscribeWindowsProxyNetwork(api *windowsProxyNetworkAPI, event windows.Handle) (func() error, error) {
	// context 只包含原生句柄；KeepAlive 延长到全部 CancelMibChangeNotify2
	// 返回之后，该 API 会同步等待在途回调，因此事件随后才可以关闭。
	callbackContext := new(windows.Handle)
	*callbackContext = event
	var handles []windows.Handle
	stop := func() error {
		var result error
		for _, handle := range handles {
			result = errors.Join(result, api.cancel(handle))
		}
		runtime.KeepAlive(callbackContext)
		return result
	}
	for _, notify := range []func(uint16, uintptr, unsafe.Pointer, bool, *windows.Handle) error{api.notifyInterface, api.notifyRoute} {
		var handle windows.Handle
		if err := notify(windows.AF_UNSPEC, windowsProxyNetworkCallback, unsafe.Pointer(callbackContext), false, &handle); err != nil {
			return nil, errors.Join(fmt.Errorf("watch Windows proxy settings: subscribe to network changes: %w", err), stop())
		}
		handles = append(handles, handle)
	}
	return stop, nil
}

func watchWindowsProxySources(ctx context.Context, changed chan<- struct{}, sources []windowsProxyWatchSource) error {
	return watchWindowsProxySourcesWithNetwork(ctx, changed, sources, nil)
}

func watchWindowsProxySourcesWithNetwork(ctx context.Context, changed chan<- struct{}, sources []windowsProxyWatchSource, networkAPI *windowsProxyNetworkAPI) (result error) {
	if ctx.Err() != nil {
		return nil
	}
	changedEvent, err := windows.CreateEvent(nil, windows.CREATE_EVENT_MANUAL_RESET, 0, nil)
	if err != nil {
		return fmt.Errorf("watch Windows proxy settings: create change event: %w", err)
	}
	defer windows.CloseHandle(changedEvent)
	cancelEvent, err := windows.CreateEvent(nil, windows.CREATE_EVENT_MANUAL_RESET, 0, nil)
	if err != nil {
		return fmt.Errorf("watch Windows proxy settings: create cancellation event: %w", err)
	}
	defer windows.CloseHandle(cancelEvent)

	// AfterFunc 的 stop 不等待已经开始的回调；必须先 join 再关闭 cancelEvent。
	cancelCallbackDone := make(chan struct{})
	stopCancel := context.AfterFunc(ctx, func() {
		defer close(cancelCallbackDone)
		_ = windows.SetEvent(cancelEvent)
	})
	defer func() {
		if !stopCancel() {
			<-cancelCallbackDone
		}
	}()

	if len(sources) == 0 {
		return errors.New("watch Windows proxy settings: no registry sources")
	}
	waitEvents := []windows.Handle{cancelEvent, changedEvent}
	if networkAPI != nil {
		// 自动复位且独立于注册表事件：重武装注册表时不会清除网络变化，
		// LAN/VPN 切换即使没有任何设置写入，也会要求重新读取有效代理。
		networkEvent, err := windows.CreateEvent(nil, 0, 0, nil)
		if err != nil {
			return fmt.Errorf("watch Windows proxy settings: create network event: %w", err)
		}
		defer windows.CloseHandle(networkEvent)
		stopNetwork, err := subscribeWindowsProxyNetwork(networkAPI, networkEvent)
		if err != nil {
			return err
		}
		defer func() {
			result = errors.Join(result, stopNetwork())
		}()
		waitEvents = append(waitEvents, networkEvent)
	}
	for {
		if ctx.Err() != nil {
			return nil
		}
		if err := windows.ResetEvent(changedEvent); err != nil {
			return fmt.Errorf("watch Windows proxy settings: reset change event: %w", err)
		}
		keys, err := subscribeWindowsProxySources(sources, changedEvent)
		if err != nil {
			if errors.Is(err, windows.ERROR_KEY_DELETED) {
				continue
			}
			// 任一 hive 的 ACL 拒绝都会明确终止订阅；不能忽略机器策略、
			// 自动提权或创建缺失键来伪装成已成功监听。
			return err
		}
		// 所有来源首次订阅和每次 one-shot 重新武装之后才触发快照读取；
		// 间隙内的最终状态包含在这次读取中，之后的写入由已就绪事件覆盖。
		select {
		case changed <- struct{}{}:
		default:
		}
		for {
			index, waitErr := windows.WaitForMultipleObjects(waitEvents, false, windows.INFINITE)
			if ctx.Err() != nil || index == windows.WAIT_OBJECT_0 {
				closeWindowsProxyWatchKeys(keys)
				return nil
			}
			if waitErr != nil {
				closeWindowsProxyWatchKeys(keys)
				return fmt.Errorf("watch Windows proxy settings: wait for notification: %w", waitErr)
			}
			if len(waitEvents) == 3 && index == windows.WAIT_OBJECT_0+2 {
				select {
				case changed <- struct{}{}:
				default:
				}
				continue
			}
			closeWindowsProxyWatchKeys(keys)
			if index != windows.WAIT_OBJECT_0+1 {
				return errors.New("watch Windows proxy settings: unexpected notification result")
			}
			break
		}
		// 关闭全部旧等待后再重开，避免未触发来源上的重复 one-shot 订阅泄漏。
	}
}

func subscribeWindowsProxySources(sources []windowsProxyWatchSource, event windows.Handle) ([]registry.Key, error) {
	var keys []registry.Key
	subscribed := false
	defer func() {
		if !subscribed {
			closeWindowsProxyWatchKeys(keys)
		}
	}()
	for index, source := range sources {
		separator := strings.LastIndexByte(source.path, '\\')
		if separator < 0 {
			return nil, errors.New("watch Windows proxy settings: invalid registry key path")
		}
		parentPath := source.path[:separator]
		parent, actualParentPath, err := openWindowsProxyWatchKey(source.root, parentPath)
		if err != nil {
			return nil, fmt.Errorf("watch Windows proxy settings: open source %d parent: %w", index+1, err)
		}
		keys = append(keys, parent)
		// 父项只监听直接子项增删；缺失父项时才扩大为祖先子树，避免对
		// CurrentVersion 下无关设置的普通值写入做全树订阅。
		watchParentSubtree := !strings.EqualFold(actualParentPath, parentPath)
		if err := windows.RegNotifyChangeKeyValue(windows.Handle(parent), watchParentSubtree, windows.REG_NOTIFY_CHANGE_NAME|windows.REG_NOTIFY_THREAD_AGNOSTIC, event, true); err != nil {
			return nil, fmt.Errorf("watch Windows proxy settings: subscribe source %d parent: %w", index+1, err)
		}
		// 必须先武装父项再检查目标是否存在，否则检查和注册之间创建的
		// Internet Settings 可能永远没有值变更订阅。
		settings, err := registry.OpenKey(source.root, source.path, registry.NOTIFY)
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("watch Windows proxy settings: open source %d: %w", index+1, err)
		}
		keys = append(keys, settings)
		const filter = windows.REG_NOTIFY_CHANGE_NAME | windows.REG_NOTIFY_CHANGE_LAST_SET | windows.REG_NOTIFY_THREAD_AGNOSTIC
		if err := windows.RegNotifyChangeKeyValue(windows.Handle(settings), true, filter, event, true); err != nil {
			return nil, fmt.Errorf("watch Windows proxy settings: subscribe source %d: %w", index+1, err)
		}
	}
	subscribed = true
	return keys, nil
}

func closeWindowsProxyWatchKeys(keys []registry.Key) {
	for _, key := range keys {
		_ = key.Close()
	}
}

func openWindowsProxyWatchKey(root registry.Key, path string) (registry.Key, string, error) {
	for {
		key, err := registry.OpenKey(root, path, registry.NOTIFY)
		if err == nil {
			return key, path, nil
		}
		if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) && !errors.Is(err, windows.ERROR_PATH_NOT_FOUND) && !errors.Is(err, windows.ERROR_KEY_DELETED) {
			return 0, "", err
		}
		// 缺键时监听最近的现存祖先及子树，无需创建真实 Internet Settings。
		index := strings.LastIndexByte(path, '\\')
		if index < 0 {
			if path == "" {
				return 0, "", err
			}
			path = ""
		} else {
			path = path[:index]
		}
	}
}
