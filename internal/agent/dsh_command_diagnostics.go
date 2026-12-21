package agent

import (
	"context"
	"errors"
	"os"
)

// 仅输出固定诊断词条；上游错误可能包含路径、凭据或原生会话内容。
func dshCommandDiscoveryReason(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, os.ErrPermission):
		return "filesystem_permission_denied"
	case errors.Is(err, os.ErrNotExist):
		return "filesystem_source_missing"
	}
	var remote *dshRemoteError
	if errors.As(err, &remote) {
		switch remote.Code {
		case "session/not-found", "gateway/internal", "gateway/cancelled", "gateway/timeout":
			return "native_rpc:" + remote.Code
		default:
			return "native_rpc_failed"
		}
	}
	// 完整匹配本地固定错误，不能以 DSH 前缀放行动态错误文本。
	switch err.Error() {
	case "invalid DSH chat",
		"invalid DSH session ID",
		"DSH command directory does not accept input",
		"DSH command source differs from the authorized chat",
		"DSH command source binding changed",
		"DSH command directory is unavailable",
		"DSH command directory has invalid or conflicting names",
		"DSH command idle state is unknown",
		"DSH command directory source history changed",
		"DSH session already has pending work",
		"DSH chat is busy",
		"DSH metadata source is unknown",
		"DSH metadata source is not an ordinary current-format session",
		"DSH session is archived",
		"DSH passive session source is unavailable or requires migration",
		"DSH session belongs to a different working directory or origin",
		"DSH projected working directory is invalid",
		"DSH projected working directory differs from the authorized source",
		"DSH session directory is incomplete",
		"DSH session directory has invalid identities",
		"DSH session directory contains a migration-required or unknown format; no migration was performed",
		"DSH session directory has an invalid working directory",
		"DSH archive directory is incomplete",
		"DSH archive directory has invalid identities",
		"DSH Skill directory is unavailable",
		"DSH Skill directory has invalid or conflicting names",
		"DSH mux disconnected",
		"DSH stream buffer exceeded",
		"DSH connection closed",
		"DSH request failed; its result may be unconfirmed",
		"DSH metadata source generation changed; operation was not replayed":
		return err.Error()
	default:
		return "unclassified_failure"
	}
}
