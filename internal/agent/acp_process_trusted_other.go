//go:build !darwin

package agent

import "os/exec"

func configureTrustedACPCommand(cmd *exec.Cmd, profile ACPProfile) (agentProcessControl, error) {
	return configureOwnedAgentCommand(cmd)
}
