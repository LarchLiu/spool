package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestDSHSubagentsInstalledLifecycle(t *testing.T) {
	binary := strings.TrimSpace(os.Getenv("SPOOL_DSH_TEST_BIN"))
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for isolated real rc.3 subagent verification")
	}
	root := t.TempDir()
	for _, name := range []string{"home", "dsh", "xdg", "workspace"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for key, value := range map[string]string{"HOME": "home", "USERPROFILE": "home", "DSH_HOME": "dsh", "XDG_CONFIG_HOME": "xdg"} {
		t.Setenv(key, filepath.Join(root, value))
	}
	for _, key := range []string{"DEEPSEEK_API_KEY", "DEEPSEEK_AUTH_TOKEN", "OPENAI_API_KEY", "ANTHROPIC_API_KEY"} {
		t.Setenv(key, "")
	}
	var mu sync.Mutex
	calls := map[string]int{}
	childAStarted, childBStarted := make(chan struct{}, 1), make(chan struct{}, 1)
	answer := make(chan struct{})
	var delegatedQuestionRejected bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return
		}
		var payload struct {
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if json.Unmarshal(body, &payload) != nil {
			http.Error(w, "bad model fixture request", 400)
			return
		}
		tag := ""
		for _, message := range payload.Messages {
			if message.Role != "user" {
				continue
			}
			var blocks []struct{ Type, Text string }
			if json.Unmarshal(message.Content, &blocks) != nil {
				continue
			}
			for _, block := range blocks {
				if strings.Contains(block.Text, "\nCHILD:A\n") {
					tag = "CHILD:A"
				} else if strings.Contains(block.Text, "\nCHILD:B\n") {
					tag = "CHILD:B"
				}
				switch block.Text {
				case "ROOT:A", "ROOT:B", "CHILD:A", "CHILD:B":
					tag = block.Text
				}
			}
		}
		mu.Lock()
		step := calls[tag]
		calls[tag]++
		mu.Unlock()
		switch tag {
		case "ROOT:A", "ROOT:B":
			if step == 0 {
				label := strings.TrimPrefix(tag, "ROOT:")
				writeAnthropicSSE(w, "spawn-"+label, []map[string]any{{"type": "tool_use", "id": "spawn-" + label, "name": "subagent", "input": map[string]any{"name": "worker-" + strings.ToLower(label), "description": "isolated worker " + label, "prompt": "CHILD:" + label}}}, "tool_use")
			} else if tag == "ROOT:A" && step == 1 {
				writeAnthropicSSE(w, "parent-question", []map[string]any{{"type": "tool_use", "id": "parent-question", "name": "ask_user_question", "input": map[string]any{"questions": []any{map[string]any{"id": "q", "question": "Choose parent fixture value", "options": []any{map[string]any{"label": "One"}, map[string]any{"label": "Two"}}}}}}}, "tool_use")
			} else {
				writeAnthropicSSE(w, "root-reply", []map[string]any{{"type": "text", "text": "ROOT_REPLY_ONLY"}}, "end_turn")
			}
		case "CHILD:A":
			if step == 0 {
				writeAnthropicSSE(w, "child-question", []map[string]any{{"type": "tool_use", "id": "child-question", "name": "ask_user_question", "input": map[string]any{"questions": []any{map[string]any{"id": "q", "question": "Choose child fixture value", "options": []any{map[string]any{"label": "One"}, map[string]any{"label": "Two"}}}}}}}, "tool_use")
			} else {
				mu.Lock()
				delegatedQuestionRejected = delegatedQuestionRejected || strings.Contains(string(body), "human interaction is unavailable while the calling agent is owned")
				mu.Unlock()
				select {
				case childAStarted <- struct{}{}:
				default:
				}
				select {
				case <-answer:
				case <-req.Context().Done():
					return
				}
				writeAnthropicSSE(w, "child-result", []map[string]any{{"type": "text", "text": "CHILD_OUTPUT_A"}}, "end_turn")
			}
		case "CHILD:B":
			select {
			case childBStarted <- struct{}{}:
			default:
			}
			<-req.Context().Done()
		default:
			writeAnthropicSSE(w, "fixture-default", []map[string]any{{"type": "text", "text": "fixture idle"}}, "end_turn")
		}
	}))
	defer provider.Close()
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")
	r := NewDSHRunner()
	r.ConfigureDSH(binary, "")
	defer func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	qA := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: filepath.Join(root, "workspace"), Prompt: "ROOT:A"}
	qB := qA
	qB.ChatID = chatmodel.NewID()
	qB.Prompt = "ROOT:B"
	stateA, err := r.Prepare(ctx, qA)
	if err != nil {
		t.Fatal(err)
	}
	qA.NativeSessionID = stateA.NativeSessionID
	stateB, err := r.Prepare(ctx, qB)
	if err != nil {
		t.Fatal(err)
	}
	qB.NativeSessionID = stateB.NativeSessionID
	questions := make(chan chatmodel.ApprovalRequest, 4)
	qA.Approve = func(callCtx context.Context, form chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		if strings.Contains(form.Title, "Subagent") {
			t.Error("rc.3 must reject direct child questions before Remote dispatch")
		}
		select {
		case questions <- form:
		case <-callCtx.Done():
			return chatmodel.ApprovalResponse{}, callCtx.Err()
		}
		select {
		case <-answer:
		case <-callCtx.Done():
			return chatmodel.ApprovalResponse{}, callCtx.Err()
		}
		return chatmodel.ApprovalResponse{Decision: "submit", Content: map[string]any{"0": "One"}}, nil
	}
	qB.Approve = func(context.Context, chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		t.Error("child A interaction leaked into B")
		return chatmodel.ApprovalResponse{Decision: "deny"}, nil
	}
	type completed struct {
		result AgentResult
		err    error
	}
	doneA, doneB := make(chan completed, 1), make(chan completed, 1)
	var eventsMu sync.Mutex
	var eventsA []AgentEvent
	go func() {
		result, err := r.Run(ctx, qA, func(event AgentEvent) error {
			eventsMu.Lock()
			eventsA = append(eventsA, event)
			eventsMu.Unlock()
			return nil
		})
		doneA <- completed{result, err}
	}()
	go func() { result, err := r.Run(ctx, qB, nil); doneB <- completed{result, err} }()
	var form chatmodel.ApprovalRequest
	select {
	case form = <-questions:
	case final := <-doneA:
		t.Fatalf("A ended before child interaction: result=%+v err=%v", final.result, final.err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if form.Kind != "elicitation" || strings.Contains(form.Title, "Subagent") {
		t.Fatalf("parent question routed incorrectly: %+v", form)
	}
	select {
	case <-childAStarted:
	case final := <-doneA:
		t.Fatalf("A ended before child started: %+v %v", final.result, final.err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	mu.Lock()
	rejected := delegatedQuestionRejected
	mu.Unlock()
	if !rejected {
		t.Fatal("rc.3 child question rejection was not preserved")
	}
	select {
	case <-childBStarted:
	case final := <-doneB:
		t.Fatalf("B ended before child started: %+v %v", final.result, final.err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	treeA, err := r.Subagents(ctx, qA)
	if err != nil || len(treeA.Subagents) != 1 {
		t.Fatalf("tree A=%+v err=%v", treeA, err)
	}
	treeB, err := r.Subagents(ctx, qB)
	if err != nil || len(treeB.Subagents) != 1 {
		t.Fatalf("tree B=%+v err=%v", treeB, err)
	}
	childA, childB := treeA.Subagents[0], treeB.Subagents[0]
	if childA.ID == childB.ID || !childB.Running || !childA.CanSelectModel {
		t.Fatalf("children A=%+v B=%+v", childA, childB)
	}
	if _, err := r.InterruptSubagent(ctx, qA, childB.ID); !errors.Is(err, ErrDSHSubagentUnauthorized) {
		t.Fatalf("cross-chat interrupt=%v", err)
	}
	if _, err := r.SelectSubagentModel(ctx, qB, childA.ID, "deepseek", "deepseek-flash", ""); !errors.Is(err, ErrDSHSubagentUnauthorized) {
		t.Fatalf("cross-chat selection=%v", err)
	}
	if len(treeA.Models) == 0 {
		t.Fatal("missing child model catalog")
	}
	choice := treeA.Models[len(treeA.Models)-1]
	rootBefore := r.Snapshot(qA.ChatID)
	selected, err := r.SelectSubagentModel(ctx, qA, childA.ID, choice.Provider, choice.Model, "")
	if err != nil || selected.Selected.Model != choice.Model {
		t.Fatalf("independent selection=%+v err=%v", selected, err)
	}
	if snapshot := r.Snapshot(qA.ChatID); rootBefore == nil || snapshot == nil || !reflect.DeepEqual(snapshot.ConfigOptions, rootBefore.ConfigOptions) {
		t.Fatal("root config changed during child selection")
	}
	select {
	case final := <-doneA:
		t.Fatalf("parent completed while child waited: %+v %v", final.result, final.err)
	default:
	}
	stopped, err := r.InterruptSubagent(ctx, qB, childB.ID)
	if err != nil || !stopped.Accepted || !stopped.Stopped {
		t.Fatalf("interrupt B=%+v err=%v", stopped, err)
	}
	stillA, err := r.Subagents(ctx, qA)
	if err != nil || len(stillA.Subagents) != 1 || !stillA.Subagents[0].Running {
		t.Fatalf("unrelated child A affected: %+v %v", stillA, err)
	}
	close(answer)
	var finalA completed
	select {
	case finalA = <-doneA:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if finalA.err != nil || strings.Contains(finalA.result.Text, "CHILD_OUTPUT_A") {
		t.Fatalf("A result=%+v err=%v", finalA.result, finalA.err)
	}
	foundTask := false
	for _, part := range finalA.result.Parts {
		if part.Native != nil && part.Native.Kind == "task" && part.Native.Task != nil && part.Native.Task.ID == childA.ID {
			foundTask = true
			if part.Native.Task.Summary != "CHILD_OUTPUT_A" {
				t.Fatalf("task=%+v", part.Native.Task)
			}
		}
	}
	if !foundTask {
		t.Fatal("real child output did not reach task card")
	}
	select {
	case final := <-doneB:
		if final.err != nil {
			t.Fatalf("B final=%v", final.err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	eventsMu.Lock()
	defer eventsMu.Unlock()
	for _, event := range eventsA {
		if event.Part != nil && event.Part.Role == "assistant" && event.Part.Kind == "text" && strings.Contains(event.Part.Text, "CHILD_OUTPUT_A") {
			t.Fatal("child body emitted as root reply")
		}
	}
	t.Log("real rc.3 native spawn, delegated-question rejection, parent question routing, task output, model selection and confirmed isolated interruption verified")
}
