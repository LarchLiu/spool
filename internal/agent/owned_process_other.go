//go:build !linux && !windows

package agent

import (
	"errors"
	"os/exec"
	"runtime"
)

func configureOwnedAgentCommand(cmd *exec.Cmd) (agentProcessControl, error) {
	// Darwin 的进程表可能隐藏 SIP 程序的继承环境，且不支持 NOTE_TRACK。
	// 若未观测到的祖先进程已经退出，就无法安全识别其 detached 后代。
	// 在 cmd.Start 前拒绝启动，不能将进程组或最佳努力清理冒充所有权约束。
	return agentProcessControl{}, errors.New("Agent owned process cleanup is unavailable on " + runtime.GOOS + "; refusing to start an uncontained process")
}
