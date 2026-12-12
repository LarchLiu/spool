package agent

import (
	"context"
	"errors"
	"testing"

	"spool/sdk/acp"
)

func TestACPRunnerFeaturesAndTrustedConfiguration(t *testing.T) {
	request, profile := acpFixture(t)
	profile.Env = append(profile.Env, "SPOOL_TEST_ACP_FEATURES=1")
	profile.SessionConfig = []acp.ConfigSetting{{ConfigID: "actual-speed-id", Value: acp.BooleanValue(false)}}
	request.Prompt = "features"
	runner := acpTestRunner(t, profile)
	first, events := runACPFixture(t, runner, request)
	if first.Text != "features" || first.ACPState == nil || len(first.ACPState.Plans) != 1 || first.ACPState.Plans[0].Type != "markdown" || first.ACPState.Usage.Used != 9007199254740993 || first.ACPState.Usage.Size != ^uint64(0) || first.ACPState.Usage.Cost.Amount.String() != "0.1234567890123456789" {
		t.Fatal(first)
	}
	if first.ACPState.Title == nil || *first.ACPState.Title != "Initial title" || len(first.ACPState.ConfigOptions) != 3 || first.ACPState.ConfigOptions[2].CurrentValue.Boolean {
		t.Fatal(first.ACPState)
	}
	states := 0
	for _, e := range events {
		if e.Type == "acp_state" {
			states++
			if e.Text != "" || e.Part != nil || e.ACPState == nil {
				t.Fatal(e)
			}
		}
	}
	if states < 6 {
		t.Fatal("missing live metadata", events)
	}
	if result, err := runner.SetSessionTitle(t.Context(), request.ChatID, "  Normalized  "); err != nil || result.Title != "Normalized" {
		t.Fatal(result, err)
	}
	if a, err := runner.AuthStatus(t.Context(), request.ChatID); err != nil || a.State != "authenticated" {
		t.Fatal(a, err)
	}
	request.NativeSessionID = first.SessionID
	second, _ := runACPFixture(t, runner, request)
	if second.SessionID != first.SessionID || second.ACPState.Title == nil || *second.ACPState.Title != "Normalized" {
		t.Fatal("metadata lost across reuse", second)
	}
	if fixtureCount(t, request, "session/set_config_option") != 1 || fixtureCount(t, request, "initialize") != 1 {
		t.Fatal("configuration reset or connection restarted")
	}
	for _, entry := range fixtureLog(t, request) {
		if entry["method"] == "initialize" {
			params, _ := entry["params"].(map[string]any)
			caps, _ := params["clientCapabilities"].(map[string]any)
			session, _ := caps["session"].(map[string]any)
			options, _ := session["configOptions"].(map[string]any)
			if caps["plan"] == nil || options["boolean"] == nil || caps["subagents"] != nil || session["rewind"] != nil || session["cursors"] != nil {
				t.Fatal("host capability declaration", caps)
			}
		}
	}
}
func TestACPRunnerFeaturesRecheckBeforePrompt(t *testing.T) {
	request, profile := acpFixture(t)
	profile.Env = append(profile.Env, "SPOOL_TEST_ACP_FEATURES=1")
	profile.SessionConfig = []acp.ConfigSetting{{ConfigID: "actual-speed-id", Value: acp.BooleanValue(false)}}
	runner := acpTestRunner(t, profile)
	denied := errors.New("transcript denied")
	request.BeforeTranscript = func(context.Context) error { return denied }
	_, err := runner.Run(t.Context(), request, nil)
	if !errors.Is(err, denied) || fixtureCount(t, request, "session/set_config_option") != 1 || fixtureCount(t, request, "session/prompt") != 0 {
		t.Fatal("configuration skipped authorization recheck", err)
	}
}
