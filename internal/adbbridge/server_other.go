//go:build !darwin || ios

package adbbridge

import "context"

func (CLI) prepareServer(context.Context) error { return nil }
