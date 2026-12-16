package workspace

import (
	"context"
	"net"
)

type privateDesktopIngressKey struct{}

// The private entry and externally supplied listeners can share an http.Server.
// A request's Host, forwarding headers and peer address cannot prove which entry
// accepted the connection.
func privateDesktopBaseContext(private net.Listener) func(net.Listener) context.Context {
	return func(listener net.Listener) context.Context {
		// 启动同步包装不改变入口身份，仍按底层监听器对象区分 Desktop 与外部入口。
		if ready, ok := listener.(*httpReadyListener); ok {
			listener = ready.Listener
		}
		ctx := context.Background()
		if listener == private {
			return context.WithValue(ctx, privateDesktopIngressKey{}, true)
		}
		return ctx
	}
}
