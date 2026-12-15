package agent

import (
	"os"
	"testing"

	"spool/internal/testutil/agentfixture"
)

func TestMain(m *testing.M) {
	os.Exit(agentfixture.Main(m.Run))
}
