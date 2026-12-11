package main

import (
	"context"
	"errors"
	"log"
	"reflect"
	"time"

	"github.com/egoist/mygo"
)

var errDesktopIPCPanic = errors.New("Desktop operation failed")

// 方法名只取自静态注册的 Go 类型，不记录页面传入的未知方法或插件名称。
var desktopIPCMethods = func() map[string]bool {
	methods := map[string]bool{}
	for service, target := range map[string]reflect.Type{
		"DesktopSettings":   reflect.TypeOf((*desktopSettings)(nil)),
		"DesktopServers":    reflect.TypeOf((*desktopServerSettings)(nil)),
		"DesktopScreenshot": reflect.TypeOf((*desktopScreenshot)(nil)),
	} {
		for i := 0; i < target.NumMethod(); i++ {
			methods[service+"."+target.Method(i).Name] = true
		}
	}
	return methods
}()

func desktopIPCDiagnostics(logger *log.Logger) mygo.Middleware {
	return func(ctx context.Context, call mygo.CallInfo, next func(context.Context) (any, error)) (value any, err error) {
		if !desktopIPCMethods[call.Method] {
			return next(ctx)
		}
		started := time.Now()
		defer func() {
			panicked := recover() != nil
			if panicked {
				// 不让上游 recover 打印原始 panic 和含源码路径的堆栈。
				value, err = nil, errDesktopIPCPanic
			}
			logDesktopIPC(logger, call.Method, time.Since(started), err, panicked)
		}()
		// 不读 Args/result，不改变 context、期限、授权或方法执行次数。
		return next(ctx)
	}
}

func logDesktopIPC(logger *log.Logger, method string, elapsed time.Duration, err error, panicked bool) {
	// 自定义错误或日志输出器故障也不能改变操作结果，或触发上游泄露 panic。
	defer func() { _ = recover() }()
	if logger == nil || !desktopIPCMethods[method] {
		return
	}
	outcome := "success"
	switch {
	case panicked:
		outcome = "panic"
	case errors.Is(err, context.Canceled):
		outcome = "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		outcome = "timeout"
	case err != nil:
		outcome = "failed"
	}
	// 设置页面定期轮询；保留慢调用和所有失败，不同步落盘每个快速成功快照。
	if outcome == "success" && elapsed < 500*time.Millisecond &&
		(method == "DesktopSettings.Snapshot" || method == "DesktopServers.Snapshot") {
		return
	}
	logger.Printf("event=desktop_ipc_completed method=%s duration_ms=%.3f outcome=%s",
		method, float64(elapsed)/float64(time.Millisecond), outcome)
}
