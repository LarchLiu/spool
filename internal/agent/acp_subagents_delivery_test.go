package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestACPSubagentsWaitDrainsAcceptedFinalDelivery(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "cancelled"}[cancelled], func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			p, _ := observedProcess(t, ACPChatHooks{OnEvent: func(_ context.Context, e ACPChatEvent) error {
				if e.SessionID == "child" && e.Event.Type == "acp_state" && e.State.WorkState.State == "idle" {
					close(entered)
					<-release
				}
				return nil
			}})
			front := observedTurn(p, nil)
			subagentUpdate(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"running"}}`)
			updated := make(chan error, 1)
			go func() {
				updated <- applyState(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"idle","stopReason":"end_turn"}}`)
			}()
			<-entered
			waiting := make(chan error, 1)
			go func() { waiting <- p.observer.wait(t.Context(), front) }()
			if cancelled {
				p.mu.Lock()
				p.observer.mu.Lock()
				p.observer.detachLocked(front)
				p.observer.mu.Unlock()
				front.cancel()
				p.mu.Unlock()
			} else {
				select {
				case err := <-waiting:
					t.Fatal("detached before admitted delivery finished", err)
				case <-time.After(10 * time.Millisecond):
				}
			}
			close(release)
			if err := <-updated; err != nil {
				t.Fatal(err)
			}
			if err := <-waiting; err != nil {
				t.Fatal(err)
			}
			front.cancel()
			front.pending.Wait()
			front.finish()
			found := false
			for _, part := range front.snapshot().Parts {
				if part.Native != nil && part.Native.Task != nil {
					found = true
					if part.Native.Status != chatmodel.ToolCompleted || part.Native.Task.WorkState != "idle" {
						t.Fatal("last admitted state wasn't materialized", part)
					}
				}
			}
			if !found {
				t.Fatal("final task was lost")
			}
		})
	}
}

func TestACPSubagentsMetadataDoesNotBreakRedaction(t *testing.T) {
	log := &acpObservedLog{}
	p, _ := observedProcess(t, ACPChatHooks{OnEvent: log.emit})
	front := observedTurn(p, nil)
	for _, raw := range []string{
		`{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"text","text":"fixture-"}}`,
		`{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"idle"}}`,
		`{"sessionUpdate":"plan_update","plan":{"type":"markdown","planId":"p","content":"plan"}}`,
		`{"sessionUpdate":"session_message_chunk","messageId":"inter","content":{"type":"text","text":"message"}}`,
		`{"sessionUpdate":"config_option_update","configOptions":[]}`,
		`{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"text","text":"secret"}}`,
	} {
		subagentUpdate(t, p, "root", raw)
	}
	if err := p.observer.wait(t.Context(), front); err != nil {
		t.Fatal(err)
	}
	front.cancel()
	front.pending.Wait()
	front.finish()
	if front.snapshot().Text != "[redacted]" {
		t.Fatal("metadata broke foreground stream", front.snapshot().Text)
	}
	for _, e := range log.snapshot() {
		if strings.Contains(e.Event.Text, "secret") || (e.Event.Part != nil && strings.Contains(e.Event.Part.Text, "fixture-")) {
			t.Fatal("observer leaked a credential fragment", e)
		}
	}
}

func TestACPSubagentsInitialTaskDeliveryCannotOverwriteNewerState(t *testing.T) {
	log := &acpObservedLog{}
	p, _ := observedProcess(t, ACPChatHooks{OnEvent: log.emit})
	subagentUpdate(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"running"}}`)
	front := observedTurn(p, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	var states []string
	front.emit = func(e AgentEvent) error {
		if e.Part != nil && e.Part.Native != nil && e.Part.Native.Task != nil {
			states = append(states, e.Part.Native.Task.WorkState)
			if len(states) == 1 {
				close(entered)
				<-release
			}
		}
		return nil
	}
	initial := make(chan error, 1)
	go func() { initial <- p.observer.frontTasks(front) }()
	<-entered
	updated := make(chan error, 1)
	go func() {
		updated <- applyState(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"idle","stopReason":"end_turn"}}`)
	}()
	select {
	case err := <-updated:
		t.Fatal("new state overtook initial callback", err)
	case <-time.After(10 * time.Millisecond):
	}
	close(release)
	if err := <-initial; err != nil {
		t.Fatal(err)
	}
	if err := <-updated; err != nil {
		t.Fatal(err)
	}
	if len(states) != 2 || states[0] != "running" || states[1] != "idle" {
		t.Fatal(states)
	}
	front.cancel()
	front.pending.Wait()
}
