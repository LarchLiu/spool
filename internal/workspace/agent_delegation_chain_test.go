package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type delegationChainRunner struct {
	*delegationWaitRunner
	runs int
}

func (r *delegationChainRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if request.ChatID != r.parent {
		return agent.AgentResult{SessionID: request.ChatID, Text: "child done", Parts: []chatmodel.Part{{Role: "assistant", Kind: "text", Phase: "final_answer", Text: "child done"}}}, nil
	}
	if request.BeforeTranscript != nil {
		if err := request.BeforeTranscript(ctx); err != nil {
			return agent.AgentResult{}, err
		}
	}
	r.runs++
	text := "parent final report"
	if r.runs <= 18 {
		args, _ := json.Marshal(map[string]any{"server": localAgentServer, "project": r.project, "agent": "codex", "message": "child work", "request_id": fmt.Sprintf("chain-round-%02d", r.runs)})
		// 业务边界直接走生产 dispatcher；未返回工具正文，宿主应继续兜底交付。
		if _, err := r.app.callCodeModeCapability(ctx, delegationTestGrant(r.app, request.MCP), "federation.delegate", args); err != nil {
			return agent.AgentResult{}, err
		}
		text = "delegated another correction"
	}
	part := chatmodel.Part{ID: fmt.Sprintf("answer-%d", r.runs), Role: "assistant", Kind: "text", Phase: "final_answer", Text: text}
	if err := emit(agent.AgentEvent{Type: "delta", Text: text, Part: &part}); err != nil {
		return agent.AgentResult{}, err
	}
	return agent.AgentResult{SessionID: "parent-native", Text: text}, nil
}

func TestAgentDelegationContinuationDoesNotStopAfterSixteenHandoffs(t *testing.T) {
	t.Parallel()
	f := newDelegationWaitFixture(t, chatmodel.BackendCodex, false)
	runner := &delegationChainRunner{delegationWaitRunner: f.runner}
	f.a.runner = runner
	if err := f.a.store.SaveDelegationPreferences(f.identity.User.ID, DelegationPreferences{AutoDelegate: true}); err != nil {
		t.Fatal(err)
	}
	// 连续 18 次生产委派比单次信号慢；race 全包并发时仍留出有界的测试预算。
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), agentIdentityKey{}, f.identity), time.Minute)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := f.a.runTurn(ctx, f.chat.ID, "delegate and report", nil); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatalf("delegation chain did not finish: %v", ctx.Err())
	}
	if runner.runs != 19 {
		t.Fatalf("parent stopped after %d calls", runner.runs)
	}
	var terminal int
	if err := f.a.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_tasks WHERE origin_chat=? AND state='completed'`, f.chat.ID).Scan(&terminal); err != nil {
		t.Fatal(err)
	}
	if terminal != 18 {
		t.Fatalf("lost child results: %d", terminal)
	}
}
