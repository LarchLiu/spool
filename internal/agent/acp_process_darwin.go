//go:build darwin

package agent

import (
	"errors"
	"os/exec"

	chatmodel "spool/internal/model"
)

func configureTrustedACPCommand(cmd *exec.Cmd, profile ACPProfile) (agentProcessControl, error) {
	if !profile.trustedProcessGroup || profile.Backend != chatmodel.BackendAntigravity {
		return agentProcessControl{}, errors.New("ACP trusted process-group policy is unavailable")
	}
	return configureAgentGroupCommand(cmd)
}
