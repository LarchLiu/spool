package workspace

import (
	"context"

	chatmodel "spool/internal/model"
)

type agentInputError struct{ err error }

func (e agentInputError) Error() string { return e.err.Error() }
func (e agentInputError) Unwrap() error { return e.err }

// 按协议执行输入限制，共享配置能力不代表共享协议。
func (a *App) validateAgentInput(chat chatmodel.Session, input messageInput, options chatmodel.CodexOptions, parents ...context.Context) error {
	if chat.Backend == chatmodel.BackendDSH {
		return a.validateDSHInput(chat, input, options, parents...)
	}
	return a.validateACPInput(chat, input, options)
}
