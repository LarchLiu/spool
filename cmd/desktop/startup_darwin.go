//go:build darwin && !ios

package main

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
)

const (
	darwinSMNotRegistered    = 0
	darwinSMEnabled          = 1
	darwinSMRequiresApproval = 2
)

var (
	darwinStartupOnce             sync.Once
	darwinSelNew                  objc.SEL
	darwinSelDrain                objc.SEL
	darwinSelMainBundle           objc.SEL
	darwinSelBundlePath           objc.SEL
	darwinSelUTF8String           objc.SEL
	darwinSelMainAppService       objc.SEL
	darwinSelStatus               objc.SEL
	darwinSelRegisterError        objc.SEL
	darwinSelUnregisterError      objc.SEL
	darwinSelLocalizedDescription objc.SEL
)

func initDarwinStartup() {
	darwinStartupOnce.Do(func() {
		_, _ = purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		_, _ = purego.Dlopen("/System/Library/Frameworks/ServiceManagement.framework/ServiceManagement", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		darwinSelNew = objc.RegisterName("new")
		darwinSelDrain = objc.RegisterName("drain")
		darwinSelMainBundle = objc.RegisterName("mainBundle")
		darwinSelBundlePath = objc.RegisterName("bundlePath")
		darwinSelUTF8String = objc.RegisterName("UTF8String")
		darwinSelMainAppService = objc.RegisterName("mainAppService")
		darwinSelStatus = objc.RegisterName("status")
		darwinSelRegisterError = objc.RegisterName("registerAndReturnError:")
		darwinSelUnregisterError = objc.RegisterName("unregisterAndReturnError:")
		darwinSelLocalizedDescription = objc.RegisterName("localizedDescription")
	})
}

func withDarwinAutoreleasePool(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(darwinSelNew)
	defer pool.Send(darwinSelDrain)
	fn()
}

func darwinNSString(str objc.ID) string {
	if str == 0 {
		return ""
	}
	return objc.Send[string](str, darwinSelUTF8String)
}

func darwinBundlePath() (string, error) {
	bundle := objc.ID(objc.GetClass("NSBundle")).Send(darwinSelMainBundle)
	if bundle == 0 {
		return "", errors.New("mygo: starting at login needs an app bundle; run the app with mygo dev or build it with mygo build")
	}
	path := darwinNSString(bundle.Send(darwinSelBundlePath))
	if !strings.HasSuffix(path, ".app") {
		return "", errors.New("mygo: starting at login needs an app bundle; run the app with mygo dev or build it with mygo build")
	}
	return path, nil
}

func darwinMainAppService() objc.ID {
	cls := objc.GetClass("SMAppService")
	if cls == 0 {
		return 0
	}
	return objc.ID(cls).Send(darwinSelMainAppService)
}

// macOS 13+ 的 SMAppService 通过同步 XPC 查询 backgroundtaskmanagementd，耗时可达数秒。
// mygo.App.OpenAtLogin/SetOpenAtLogin 会强制切回原生主线程，因此此处在调用线程直接访问
// Foundation 与 ServiceManagement。macOS 12 由工厂选用带主线程标记的 MyGo 后端。
type darwinLoginItem struct{}

func defaultDesktopLoginItem() desktopLoginItem {
	initDarwinStartup()
	if objc.GetClass("SMAppService") == 0 {
		return mainThreadLoginItem{mygo.App}
	}
	return darwinLoginItem{}
}

func (darwinLoginItem) OpenAtLogin() bool {
	initDarwinStartup()
	var ok bool
	withDarwinAutoreleasePool(func() {
		if _, err := darwinBundlePath(); err != nil {
			return
		}
		svc := darwinMainAppService()
		if svc != 0 {
			ok = objc.Send[int](svc, darwinSelStatus) == darwinSMEnabled
		}
	})
	return ok
}

func (darwinLoginItem) SetOpenAtLogin(open bool) error {
	initDarwinStartup()
	var err error
	withDarwinAutoreleasePool(func() {
		if _, err = darwinBundlePath(); err != nil {
			return
		}
		svc := darwinMainAppService()
		if svc == 0 {
			err = errors.New("SMAppService is unavailable")
			return
		}
		if !open && objc.Send[int](svc, darwinSelStatus) == darwinSMNotRegistered {
			return
		}
		sel := darwinSelUnregisterError
		if open {
			sel = darwinSelRegisterError
		}
		var nserr objc.ID
		if !objc.Send[bool](svc, sel, unsafe.Pointer(&nserr)) {
			message := ""
			if nserr != 0 {
				message = darwinNSString(nserr.Send(darwinSelLocalizedDescription))
			}
			if message == "" {
				message = "login item update failed"
			}
			err = fmt.Errorf("mygo: %s", message)
			return
		}
		if open && objc.Send[int](svc, darwinSelStatus) == darwinSMRequiresApproval {
			err = fmt.Errorf("mygo: allow %s to open at login in System Settings > General > Login Items", mygo.App.Name())
		}
	})
	return err
}
