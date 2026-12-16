package agent

import (
	"os/exec"
	"runtime"
)

func configureACPProfileCommand(cmd *exec.Cmd, profile ACPProfile) (agentProcessControl, error) {
	if runtime.GOOS == "darwin" && profile.trustedProcessGroup {
		return configureTrustedACPCommand(cmd, profile)
	}
	return configureOwnedAgentCommand(cmd)
}
