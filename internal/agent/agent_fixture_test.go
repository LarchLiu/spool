package agent

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

func newAgentFixture(t *testing.T, backend chatmodel.Backend) AgentRequest {
	t.Helper()
	fixture := agentfixture.New(t)
	return AgentRequest{ChatID: fixture.ID, Backend: backend, Binary: fixture.Binary, WorkingDirectory: fixture.Directory, Prompt: "Hello"}
}
func fixtureLog(t *testing.T, request AgentRequest) []map[string]any {
	t.Helper()
	return agentfixture.Log(t, request.WorkingDirectory)
}
func fixtureCount(t *testing.T, request AgentRequest, method string) int {
	t.Helper()
	return agentfixture.Count(t, request.WorkingDirectory, method)
}
func fixtureCatalog() chatmodel.CodexCatalog { return agentfixture.Catalog() }

func TestAgentHelperProcess(t *testing.T) {
	if os.Getenv("SPOOL_TEST_AGENT") == "1" {
		if i := slices.Index(os.Args, "--append-system-prompt-file"); i >= 0 {
			if i+1 >= len(os.Args) || !filepath.IsAbs(os.Args[i+1]) {
				t.Fatal("Claude appending requires an absolute prompt file path")
			}
			text, err := os.ReadFile(os.Args[i+1])
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(text)
			if err := os.WriteFile("fixture-append-prompt.sha256", digest[:], 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	agentfixture.Run(t)
}

func newTestRunner(t *testing.T) *CLIRunner {
	t.Helper()
	runner := NewCLIRunner()
	t.Cleanup(func() { _ = runner.Close() })
	return runner
}

func nextFixtureTurn(request AgentRequest, session string) AgentRequest {
	request.NativeSessionID = session
	return request
}

func runFixture(t *testing.T, runner *CLIRunner, request AgentRequest) (AgentResult, []AgentEvent) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var events []AgentEvent
	result, err := runner.Run(ctx, request, func(event AgentEvent) error { events = append(events, event); return nil })
	if err != nil {
		t.Fatalf("fixture failed: %v (result=%#v)", err, result)
	}
	return result, events
}
