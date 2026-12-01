package agent

import (
	"context"
	"os"
	"path/filepath"
	chatmodel "spool/internal/model"
	"testing"
	"time"
)

func TestTaskReviewerUsesAcknowledgedReadOnlyPolicyAndDeveloperPrompt(t *testing.T) {
	request := newAgentFixture(t, chatmodel.BackendCodex)
	request.StageReadOnly = true
	request.SystemPrompt = "Review the fixed artifact independently"
	request.PermissionMode = "fullAccess"
	runner := newTestRunner(t)
	runFixture(t, runner, request)
	sawThread, sawTurn := false, false
	for _, entry := range fixtureLog(t, request) {
		value, _ := entry["value"].(map[string]any)
		params, _ := value["params"].(map[string]any)
		if entry["method"] == "thread/start" {
			sawThread = true
			if params["developerInstructions"] != request.SystemPrompt || params["approvalPolicy"] != "never" || params["sandbox"] != "read-only" {
				t.Fatalf("review thread policy: %#v", params)
			}
		}
		if entry["method"] == "turn/start" {
			sawTurn = true
			policy, _ := params["sandboxPolicy"].(map[string]any)
			if params["approvalPolicy"] != "never" || policy["type"] != "readOnly" {
				t.Fatalf("review turn policy: %#v", params)
			}
		}
	}
	if !sawThread || !sawTurn {
		t.Fatal("review did not execute with native policy")
	}
}
func TestTaskReviewerRejectsUnsupportedBackendBeforeSending(t *testing.T) {
	request := newAgentFixture(t, chatmodel.BackendClaude)
	request.StageReadOnly = true
	runner := newTestRunner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := runner.Run(ctx, request, func(AgentEvent) error { return nil }); err == nil {
		t.Fatal("pretended to enforce unsupported policy")
	}
	if _, err := os.Stat(filepath.Join(request.WorkingDirectory, "fixture-log.jsonl")); !os.IsNotExist(err) {
		t.Fatal("unsupported reviewer process started")
	}
}
