//go:build darwin

package agent

import "os/exec"

func configureDSHCommand(cmd *exec.Cmd) (agentProcessControl, error) {
	configureAgentEnvironment(cmd)
	return configureAgentGroupCommand(cmd)
}
