//go:build darwin

package agent

import "os/exec"

func configureDSHCommand(cmd *exec.Cmd) (acpProcessControl, error) {
	configureAgentEnvironment(cmd)
	return configureAgentGroupCommand(cmd)
}
