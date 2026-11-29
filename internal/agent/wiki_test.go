package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	resources "spool"
	chatmodel "spool/internal/model"
)

func TestWikiSkillUsesOrdinaryTurnTransportWithoutInstalling(t *testing.T) {
	history, err := resources.BuiltinSkills().ReadFile("skills/business-wiki/references/version-history.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude} {
		t.Run(string(backend), func(t *testing.T) {
			request := newAgentFixture(t, backend)
			runner := newTestRunner(t)
			const command = "/wiki revise 面向产品负责人调整权限说明\n保留跨客户端差异"
			request.Prompt = command
			result, _ := runFixture(t, runner, request)
			request = nextFixtureTurn(request, result.SessionID)
			request.Prompt = "A separate ordinary question"
			runFixture(t, runner, request)
			var inputs []string
			for _, entry := range fixtureLog(t, request) {
				value, _ := entry["value"].(map[string]any)
				if backend == chatmodel.BackendCodex && entry["method"] == "turn/start" {
					params := value["params"].(map[string]any)
					input := params["input"].([]any)
					if len(input) != 1 {
						t.Fatalf("Wiki must not install or invoke a native skill: %#v", input)
					}
					inputs = append(inputs, input[0].(map[string]any)["text"].(string))
				}
				if backend == chatmodel.BackendClaude && entry["method"] == "user" {
					inputs = append(inputs, value["message"].(map[string]any)["content"].(string))
				}
			}
			if len(inputs) != 2 || !strings.Contains(inputs[0], "# Business Wiki Generator") || !strings.Contains(inputs[0], string(history)) || inputs[1] != request.Prompt {
				t.Fatalf("skill was missing or re-injected into unrelated turn: %#v", inputs)
			}
			if got := cleanUserText(inputs[0], false); got.Text != command || !genuineUserText(inputs[0]) {
				t.Fatalf("history must display only the original command: %#v", got)
			}
			if fixtureCount(t, request, "spawn") != 1 {
				t.Fatal("Wiki command must reuse the provider session")
			}
			for _, path := range []string{"AGENTS.md", ".agents/skills", ".codex/skills", ".claude/skills"} {
				if _, err := os.Stat(filepath.Join(request.WorkingDirectory, path)); !os.IsNotExist(err) {
					t.Fatalf("unexpected skill/config installation %s: %v", path, err)
				}
			}
		})
	}
}

func TestInvalidWikiTaskDoesNotStartCLI(t *testing.T) {
	request := newAgentFixture(t, chatmodel.BackendCodex)
	runner := newTestRunner(t)
	for _, prompt := range []string{"/wiki", "/wiki ask", "/wiki assess", "/wiki revise", "/wiki missing"} {
		request.Prompt = prompt
		if _, err := runner.Run(context.Background(), request, nil); err == nil {
			t.Fatalf("invalid task accepted: %q", prompt)
		}
	}
	if _, err := os.Stat(filepath.Join(request.WorkingDirectory, "fixture-log.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("validation started a CLI process: %v", err)
	}
}
