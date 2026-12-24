//go:build !darwin && !windows && !linux

package netproxy

import "context"

func readSystemProxy(context.Context) (systemProxy, error) {
	return systemProxy{}, nil
}

func watchSystemProxy(ctx context.Context, _ chan<- struct{}) error {
	<-ctx.Done()
	return nil
}
