package agent

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestACPSubagentsIdleDoesNotBreakSessionStream(t *testing.T) {
	log := &acpObservedLog{}
	p, _ := observedProcess(t, ACPChatHooks{OnEvent: log.emit})
	front := observedTurn(p, nil)
	subagentUpdate(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"running"}}`)
	subagentUpdate(t, p, "child", `{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"text","text":"fixture-"}}`)
	subagentUpdate(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"idle"}}`)
	if err := p.observer.wait(t.Context(), front); err != nil {
		t.Fatal(err)
	}
	front.cancel()
	front.pending.Wait()
	front.finish()
	subagentUpdate(t, p, "child", `{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"text","text":"secret"}}`)
	found := false
	for _, e := range log.snapshot() {
		if e.Event.Type == "delta" {
			found = true
			if e.Event.Text != "[redacted]" {
				t.Fatal("idle broke session redaction", e)
			}
		}
	}
	if !found {
		t.Fatal("background continuation wasn't delivered")
	}
}

func TestACPRunnerSubagentsRunReturnPreservesSessionRedaction(t *testing.T) {
	request, profile := acpFixture(t)
	request.Prompt = "subagents-split-background"
	profile.Env = append(profile.Env, "FIXTURE_TOKEN=fixture-secret")
	runner := acpTestRunner(t, profile)
	log := &acpObservedLog{}
	finished := make(chan struct{})
	if err := runner.SetChatHooks(request.ChatID, ACPChatHooks{OnEvent: func(ctx context.Context, e ACPChatEvent) error {
		_ = log.emit(ctx, e)
		if e.SessionID == "child" && e.Event.Type == "acp_state" && e.State.WorkState.State == "idle" {
			close(finished)
		}
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	result, _ := runACPFixture(t, runner, request)
	if result.Text != "[redacted]" {
		t.Fatal(result)
	}
	releaseACPBackground(t, request)
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("background continuation wasn't completed")
	}
	for _, e := range log.snapshot() {
		if strings.Contains(e.Event.Text, "fixture-") || strings.Contains(e.Event.Text, "secret") {
			t.Fatal("Run return broke session redaction", e)
		}
	}
	if result.Text != "[redacted]" {
		t.Fatal("returned result mutated")
	}
}
