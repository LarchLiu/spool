//go:build ios

package netproxy

import "context"

// iOS 不提供桌面版 SystemConfiguration 代理变更订阅接口。
func watchSystemProxy(ctx context.Context, _ chan<- struct{}) error {
	<-ctx.Done()
	return nil
}
