package appupdate

import (
	"context"
	"time"
)

// 安装器在 full/delta 发布前调用 Err，同步检查授权而非依赖轮询时机。
// Err 始终返回标准 context 错误，具体撤权原因保存在 cancel cause 中。
type installContext struct {
	context.Context
	guard  func() error
	cancel context.CancelCauseFunc
}

func (c *installContext) Err() error {
	if err := c.Context.Err(); err != nil {
		return err
	}
	if err := c.guard(); err != nil {
		c.cancel(err)
	}
	return c.Context.Err()
}

func guardedInstallContext(parent context.Context, guard func() error) (context.Context, func()) {
	if guard == nil {
		return parent, func() {}
	}
	ctx, cancel := context.WithCancelCause(parent)
	guarded := &installContext{Context: ctx, guard: guard, cancel: cancel}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if guarded.Err() != nil {
					return
				}
			}
		}
	}()
	return guarded, func() { cancel(context.Canceled); <-done }
}
