//go:build darwin && !ios

package netproxy

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
)

type macSystemConfigurationAPI struct {
	cfStringCreate      func(uintptr, *byte, uint32) uintptr
	cfArrayCreate       func(uintptr, *uintptr, int64, uintptr) uintptr
	cfRelease           func(uintptr)
	runLoopGetCurrent   func() uintptr
	runLoopAddSource    func(uintptr, uintptr, uintptr)
	runLoopRemoveSource func(uintptr, uintptr, uintptr)
	runLoopRunInMode    func(uintptr, float64, bool) int32
	runLoopStop         func(uintptr)
	runLoopWakeUp       func(uintptr)
	runLoopSourceCreate func(uintptr, int64, *macRunLoopSourceContext) uintptr
	runLoopSourceSignal func(uintptr)

	createProxyKey func(uintptr) uintptr
	storeCreate    func(uintptr, uintptr, uintptr, uintptr) uintptr
	setKeys        func(uintptr, uintptr, uintptr) bool
	createSource   func(uintptr, uintptr, int64) uintptr
	arrayCallbacks uintptr
}

// 对应 CFRunLoopSourceContext；info 仅保存原生 run loop 地址，不保留 Go 指针。
type macRunLoopSourceContext struct {
	version                                int64
	info, retain, release, copyDescription uintptr
	equal, hash, schedule, cancel, perform uintptr
}

var (
	macAPIOnce sync.Once
	macAPI     macSystemConfigurationAPI
	macAPIErr  error

	macCallbacksMu sync.Mutex
	macCallbacks   = make(map[uintptr]chan<- struct{})
	macCallbackFn  = purego.NewCallback(func(store, _, _ uintptr) {
		macCallbacksMu.Lock()
		if changed := macCallbacks[store]; changed != nil {
			select {
			case changed <- struct{}{}:
			default:
			}
		}
		macCallbacksMu.Unlock()
	})
	macStopCallbackFn = purego.NewCallback(func(loop uintptr) {
		macAPI.runLoopStop(loop)
	})
)

func loadMacSystemConfigurationAPI() (macSystemConfigurationAPI, error) {
	macAPIOnce.Do(func() {
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			macAPIErr = fmt.Errorf("load CoreFoundation for system proxy notifications: %w", err)
			return
		}
		sc, err := purego.Dlopen("/System/Library/Frameworks/SystemConfiguration.framework/SystemConfiguration", purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			_ = purego.Dlclose(cf)
			macAPIErr = fmt.Errorf("load SystemConfiguration for system proxy notifications: %w", err)
			return
		}
		// 成功加载后保持到进程退出，避免静态回调引用已卸载的函数。
		defer func() {
			if macAPIErr != nil {
				macAPI = macSystemConfigurationAPI{}
				_ = purego.Dlclose(sc)
				_ = purego.Dlclose(cf)
			}
		}()
		callbacks, err := purego.Dlsym(cf, "kCFTypeArrayCallBacks")
		if err != nil {
			macAPIErr = fmt.Errorf("load CoreFoundation array callbacks: %w", err)
			return
		}
		macAPI.arrayCallbacks = callbacks
		for _, binding := range []struct {
			library uintptr
			name    string
			target  any
		}{
			{cf, "CFStringCreateWithCString", &macAPI.cfStringCreate},
			{cf, "CFArrayCreate", &macAPI.cfArrayCreate},
			{cf, "CFRelease", &macAPI.cfRelease},
			{cf, "CFRunLoopGetCurrent", &macAPI.runLoopGetCurrent},
			{cf, "CFRunLoopAddSource", &macAPI.runLoopAddSource},
			{cf, "CFRunLoopRemoveSource", &macAPI.runLoopRemoveSource},
			{cf, "CFRunLoopRunInMode", &macAPI.runLoopRunInMode},
			{cf, "CFRunLoopStop", &macAPI.runLoopStop},
			{cf, "CFRunLoopWakeUp", &macAPI.runLoopWakeUp},
			{cf, "CFRunLoopSourceCreate", &macAPI.runLoopSourceCreate},
			{cf, "CFRunLoopSourceSignal", &macAPI.runLoopSourceSignal},
			{sc, "SCDynamicStoreKeyCreateProxies", &macAPI.createProxyKey},
			{sc, "SCDynamicStoreSetNotificationKeys", &macAPI.setKeys},
			{sc, "SCDynamicStoreCreateRunLoopSource", &macAPI.createSource},
			{sc, "SCDynamicStoreCreate", &macAPI.storeCreate},
		} {
			address, err := purego.Dlsym(binding.library, binding.name)
			if err != nil {
				macAPIErr = fmt.Errorf("load macOS system proxy notification API %s: %w", binding.name, err)
				return
			}
			purego.RegisterFunc(binding.target, address)
		}
	})
	return macAPI, macAPIErr
}

func watchSystemProxy(ctx context.Context, changed chan<- struct{}) error {
	if ctx.Err() != nil {
		return nil
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	api, err := loadMacSystemConfigurationAPI()
	if err != nil {
		return err
	}
	nameBytes := append([]byte("Spool system proxy watcher"), 0)
	name := api.cfStringCreate(0, &nameBytes[0], 0x08000100)
	if name == 0 {
		return errors.New("create macOS proxy notification name")
	}
	defer api.cfRelease(name)
	store := api.storeCreate(0, name, macCallbackFn, 0)
	if store == 0 {
		return errors.New("create macOS system proxy notification subscription")
	}
	defer api.cfRelease(store)
	key := api.createProxyKey(0)
	if key == 0 {
		return errors.New("create macOS system proxy notification key")
	}
	defer api.cfRelease(key)
	keys := api.cfArrayCreate(0, &key, 1, api.arrayCallbacks)
	if keys == 0 {
		return errors.New("create macOS system proxy notification keys")
	}
	defer api.cfRelease(keys)
	if !api.setKeys(store, keys, 0) {
		return errors.New("subscribe to macOS system proxy changes")
	}
	source := api.createSource(0, store, 0)
	if source == 0 {
		return errors.New("create macOS system proxy run loop source")
	}
	defer api.cfRelease(source)
	loop := api.runLoopGetCurrent()
	if loop == 0 {
		return errors.New("get macOS system proxy run loop")
	}
	// 独立 mode 不处理所属 OS 线程上可能遗留的其他 run loop source。
	modeBytes := append([]byte("SpoolProxyWatcherMode"), 0)
	mode := api.cfStringCreate(0, &modeBytes[0], 0x08000100)
	if mode == 0 {
		return errors.New("create macOS system proxy run loop mode")
	}
	defer api.cfRelease(mode)
	stopContext := macRunLoopSourceContext{info: loop, perform: macStopCallbackFn}
	stopSource := api.runLoopSourceCreate(0, 0, &stopContext)
	if stopSource == 0 {
		return errors.New("create macOS system proxy cancellation source")
	}
	defer api.cfRelease(stopSource)
	macCallbacksMu.Lock()
	macCallbacks[store] = changed
	macCallbacksMu.Unlock()
	defer func() {
		macCallbacksMu.Lock()
		delete(macCallbacks, store)
		macCallbacksMu.Unlock()
	}()
	api.runLoopAddSource(loop, source, mode)
	defer api.runLoopRemoveSource(loop, source, mode)
	api.runLoopAddSource(loop, stopSource, mode)
	defer api.runLoopRemoveSource(loop, stopSource, mode)

	cancelDone := make(chan struct{})
	stopCancel := context.AfterFunc(ctx, func() {
		defer close(cancelDone)
		// 先 signal 再运行也不会丢失取消；perform 会在 run loop 内执行 stop。
		api.runLoopSourceSignal(stopSource)
		api.runLoopWakeUp(loop)
	})
	defer func() {
		if !stopCancel() {
			<-cancelDone
		}
	}()
	// 订阅就绪后再读取一次，覆盖初始读取与订阅之间的配置变更。
	select {
	case changed <- struct{}{}:
	default:
	}
	// 没有周期唤醒或设置轮询；取消通过独立的原生 source 唤醒 run loop。
	api.runLoopRunInMode(mode, 1e10, false)
	if ctx.Err() != nil {
		return nil
	}
	return errors.New("macOS system proxy notification run loop stopped unexpectedly")
}
