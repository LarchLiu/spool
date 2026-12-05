package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	chatmodel "spool/internal/model"
)

// End the HTTP wait after the request is on the wire, without stopping the
// provider's turn. Its later answer must still belong to this message.
func detachedCodexSteer(t *testing.T) (*agentProcess, string, string) {
	t.Helper()
	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = reader.Close(); _ = writer.Close() })
	p := &agentProcess{stdin: writer, done: make(chan struct{}), sessionID: "thread"}
	p.beginSteering("", "turn")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	id := NewSteerID()
	finished := make(chan error, 1)
	go func() { finished <- p.steerCodex(ctx, id, AgentRequest{Prompt: "change course"}) }()
	var request map[string]any
	if err := json.NewDecoder(reader).Decode(&request); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-finished:
		if !errors.Is(err, ErrSteerPending) {
			t.Fatalf("written steering request = %v, want ErrSteerPending", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled HTTP wait did not return")
	}
	return p, stringValue(request["id"]), id
}

func TestCodexSteerKeepsLateAcknowledgementAfterCancellation(t *testing.T) {
	p, request, id := detachedCodexSteer(t)
	if !p.steerResponse(map[string]any{"id": request, "result": map[string]any{"turnId": "turn"}}) {
		t.Fatal("late acknowledgement was not handled")
	}
	taken, _ := p.codexSteerTaken(map[string]any{"clientId": id})
	if len(taken) != 1 || taken[0] != id {
		t.Fatalf("consumed messages = %q, want %s", taken, id)
	}
	if len(p.steerWaiters) != 0 || len(p.rejectedSteers()) != 0 {
		t.Fatal("accepted message retained a waiter or was rejected")
	}
}

func TestCodexSteerReportsLateRejectionToTheTurn(t *testing.T) {
	p, request, id := detachedCodexSteer(t)
	p.steerResponse(map[string]any{"id": request, "error": map[string]any{"message": "no active turn"}})
	rejected := p.rejectedSteers()
	if len(rejected) != 1 || rejected[0] != id || len(p.rejectedSteers()) != 0 {
		t.Fatalf("rejections = %q, want exactly one for %s", rejected, id)
	}
	if taken, _ := p.codexSteerTaken(map[string]any{"clientId": id}); len(taken) != 0 || len(p.steerWaiters) != 0 {
		t.Fatal("rejected message remained pending")
	}
}

func TestCodexSteerEndsOutstandingAcknowledgements(t *testing.T) {
	p, request, id := detachedCodexSteer(t)
	p.endSteering()
	p.steerResponse(map[string]any{"id": request, "result": map[string]any{}})
	if taken, _ := p.codexSteerTaken(map[string]any{"clientId": id}); len(p.steerWaiters) != 0 || len(taken) != 0 {
		t.Fatal("a reply after turn end revived an outstanding message")
	}
}

func TestCodexSteerAcknowledgementTimeout(t *testing.T) {
	for _, outcome := range []string{"accepted", "rejected"} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				reader, writer := io.Pipe()
				defer reader.Close()
				defer writer.Close()
				p := &agentProcess{stdin: writer, done: make(chan struct{}), sessionID: "thread"}
				p.beginSteering("", "turn")
				id := NewSteerID()
				finished := make(chan error, 1)
				start := time.Now()
				go func() { finished <- p.steerCodex(t.Context(), id, AgentRequest{Prompt: "change course"}) }()
				var request map[string]any
				if err := json.NewDecoder(reader).Decode(&request); err != nil {
					t.Fatal(err)
				}
				// The real production timer advances only after the request is
				// written and all goroutines are waiting inside the bubble.
				if err := <-finished; !errors.Is(err, ErrSteerPending) {
					t.Fatalf("timeout = %v, want ErrSteerPending", err)
				}
				if elapsed := time.Since(start); elapsed != 10*time.Second {
					t.Fatalf("acknowledgement timeout = %s, want 10s", elapsed)
				}
				response := map[string]any{"id": request["id"], "result": map[string]any{}}
				if outcome == "rejected" {
					response = map[string]any{"id": request["id"], "error": map[string]any{"message": "no active turn"}}
				}
				p.steerResponse(response)
				taken, _ := p.codexSteerTaken(map[string]any{"clientId": id})
				rejected := p.rejectedSteers()
				if outcome == "accepted" && (len(taken) != 1 || taken[0] != id || len(rejected) != 0) {
					t.Fatalf("late acceptance: taken=%q rejected=%q", taken, rejected)
				}
				if outcome == "rejected" && (len(rejected) != 1 || rejected[0] != id || len(taken) != 0) {
					t.Fatalf("late rejection: taken=%q rejected=%q", taken, rejected)
				}
				if len(p.steerWaiters) != 0 {
					t.Fatal("late response retained its waiter")
				}
			})
		})
	}
}

type steeredTurn struct {
	id      string
	result  AgentResult
	request AgentRequest
	events  []AgentEvent
}

// steerDuringTurn runs one fixture turn and steers it once it is under way.
func steerDuringTurn(t *testing.T, backend chatmodel.Backend, prompt string) steeredTurn {
	t.Helper()
	turn := steeredTurn{id: NewSteerID(), request: newAgentFixture(t, backend)}
	turn.request.Prompt, turn.request.TurnID = prompt, "current-turn"
	runner := newTestRunner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	steered := make(chan error, 1)
	sent := false
	var err error
	turn.result, err = runner.Run(ctx, turn.request, func(event AgentEvent) error {
		turn.events = append(turn.events, event)
		if sent || (event.Type != "turn" && event.Type != "delta") {
			return nil
		}
		sent = true
		if err := runner.Steer(ctx, SteerRequest{ChatID: turn.request.ChatID, TurnID: "previous-turn", Prompt: "stale steering"}); !errors.Is(err, ErrNoActiveTurn) {
			return errors.New("the running provider accepted steering for a different application turn")
		}
		// The turn's own reader delivers the provider's reply to this call.
		go func() {
			steered <- runner.Steer(ctx, SteerRequest{ID: turn.id, ChatID: turn.request.ChatID, TurnID: turn.request.TurnID, Prompt: "change course"})
		}()
		return nil
	})
	if err != nil {
		t.Fatalf("turn failed: %v", err)
	}
	if !sent {
		t.Fatal("turn finished before it could be steered")
	}
	want := error(nil)
	if backend == chatmodel.BackendClaude {
		want = ErrSteerPending
	}
	if err := <-steered; !errors.Is(err, want) {
		t.Fatalf("steer acknowledgement = %v, want %v", err, want)
	}
	if err := runner.Steer(ctx, SteerRequest{ChatID: turn.request.ChatID, Prompt: "too late"}); !errors.Is(err, ErrNoActiveTurn) {
		t.Fatalf("steering a finished turn = %v, want ErrNoActiveTurn", err)
	}
	return turn
}

func (turn steeredTurn) logged(t *testing.T) map[string]any {
	t.Helper()
	for _, entry := range fixtureLog(t, turn.request) {
		if entry["method"] == "steer" {
			value, _ := entry["value"].(map[string]any)
			return value
		}
	}
	t.Fatal("provider never received the steering message")
	return nil
}

// settled returns the reply text streamed before the one event of the given
// type that tells what became of the message.
func (turn steeredTurn) settled(t *testing.T, kind string) string {
	t.Helper()
	var settled []AgentEvent
	before, text := "", ""
	for _, event := range turn.events {
		switch event.Type {
		case "delta":
			text += event.Text
		case "steered", "unsteered":
			settled, before = append(settled, event), text
		}
	}
	if len(settled) != 1 || settled[0].Type != kind || settled[0].SteerID != turn.id {
		t.Fatalf("events = %#v, want one %s for %s", settled, kind, turn.id)
	}
	if want := map[string]int{"steered": 1}[kind]; turn.result.Steered != want {
		t.Fatalf("result counts %d messages taken, want %d", turn.result.Steered, want)
	}
	return before
}

func TestCodexSteerJoinsTheRunningTurn(t *testing.T) {
	turn := steerDuringTurn(t, chatmodel.BackendCodex, "steer-wait")
	steer := turn.logged(t)
	params, _ := steer["params"].(map[string]any)
	input, _ := params["input"].([]any)
	if len(input) == 0 {
		t.Fatalf("turn/steer carried no input: %#v", steer)
	}
	first, _ := input[0].(map[string]any)
	if steer["method"] != "turn/steer" || params["expectedTurnId"] != turn.result.TurnID || params["threadId"] != turn.result.SessionID || params["clientUserMessageId"] != turn.id || first["text"] != "change course" {
		t.Fatalf("unexpected turn/steer request: %#v", steer)
	}
	if turn.result.Text != "Hello world" {
		t.Fatalf("steering changed the reply: %q", turn.result.Text)
	}
	turn.settled(t, "steered")
}

// Codex need not name the client message on the item that carries it.
func TestCodexSteerIsRecognizedByItsText(t *testing.T) {
	turn := steerDuringTurn(t, chatmodel.BackendCodex, "steer-wait steer-unnamed")
	turn.settled(t, "steered")
}

func TestCodexSteerMatchingKeepsIdenticalInputsIndependent(t *testing.T) {
	for _, client := range []string{"bob", "carol", "unrelated", ""} {
		t.Run("client="+client, func(t *testing.T) {
			p := &agentProcess{steerPending: []pendingSteer{{id: "bob", text: "same message"}, {id: "carol", text: "same message"}}}
			item := map[string]any{"clientId": client, "content": []any{map[string]any{"type": "text", "text": "same message"}}}
			want, remaining := []string{client}, []string{"bob", "carol"}
			switch client {
			case "bob", "":
				want, remaining = []string{"bob"}, []string{"carol"}
			case "carol":
				remaining = []string{"bob"}
			case "unrelated":
				want = nil
			}
			if got, _ := p.codexSteerTaken(item); !slices.Equal(got, want) {
				t.Fatalf("consumed inputs = %q, want %q", got, want)
			}
			for _, id := range remaining {
				if got, _ := p.codexSteerTaken(map[string]any{"clientId": id}); !slices.Equal(got, []string{id}) {
					t.Fatalf("remaining input %q was consumed by another message: %q", id, got)
				}
			}
			if len(p.steerPending) != 0 {
				t.Fatal("consumed inputs remained pending")
			}
		})
	}
}

func TestCodexSteerEventsOnlyAliasIndividualInputs(t *testing.T) {
	for _, test := range []struct {
		name       string
		clientID   string
		texts, ids []string
		nativeID   string
	}{
		{"individual", "bob", []string{"Bob steers"}, []string{"bob"}, "native-input"},
		{"combined", "", []string{"Carol steers", "Bob steers"}, []string{"carol", "bob"}, ""},
		{"partially recognized", "", []string{"Bob steers", "Another input"}, []string{"bob"}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			const turnID = "turn-one"
			p := &agentProcess{initialized: true, sessionID: "thread", ctx: ctx, stdin: &approvalWriter{}, messages: make(chan map[string]any, 8)}
			p.messages <- map[string]any{"id": float64(1), "result": map[string]any{"turn": map[string]any{"id": turnID}}}
			var content []any
			for _, text := range test.texts {
				content = append(content, map[string]any{"type": "text", "text": text})
			}
			item := map[string]any{"id": "native-input", "type": "userMessage", "clientId": test.clientID, "content": content}
			for _, method := range []string{"item/started", "item/completed"} {
				p.messages <- map[string]any{"method": method, "params": map[string]any{"threadId": "thread", "turnId": turnID, "item": item}}
			}
			p.messages <- map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": "thread", "turnId": turnID, "itemId": "reply", "delta": "Done"}}
			p.messages <- map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "thread", "turn": map[string]any{"id": turnID, "status": "completed"}}}
			var events []AgentEvent
			result, err, reusable := p.runCodex(ctx, AgentRequest{Prompt: "Start"}, func(event AgentEvent) error {
				if event.Type == "turn" {
					p.steerMu.Lock()
					p.steerPending = []pendingSteer{{id: "bob", text: "Bob steers"}, {id: "carol", text: "Carol steers"}}
					p.steerMu.Unlock()
				}
				if event.Type == "steered" {
					events = append(events, event)
				}
				return nil
			})
			if err != nil || !reusable || result.Steered != len(test.ids) || len(events) != len(test.ids) {
				t.Fatalf("steer events=%+v result=%+v reusable=%v error=%v", events, result, reusable, err)
			}
			for i, event := range events {
				if event.SteerID != test.ids[i] || event.Part == nil || event.Part.InputID != test.nativeID {
					t.Fatalf("wrong input alias: %+v, part=%+v", event, event.Part)
				}
			}
		})
	}
}

func TestClaudeSteerJoinsTheRunningTurn(t *testing.T) {
	turn := steerDuringTurn(t, chatmodel.BackendClaude, "steer-wait")
	steer := turn.logged(t)
	if steer["type"] != "user" || steer["priority"] != "next" || steer["uuid"] != turn.id || nestedString(steer, "message", "content") != "change course" {
		t.Fatalf("unexpected steering message: %#v", steer)
	}
	if turn.result.Text != "Hello world" {
		t.Fatalf("steering changed the reply: %q", turn.result.Text)
	}
	turn.settled(t, "steered")
}

// Claude Code can give a queued message up without any turn taking it.
func TestClaudeSteerThatNoTurnTakesIsReported(t *testing.T) {
	turn := steerDuringTurn(t, chatmodel.BackendClaude, "steer-wait steer-cancelled")
	turn.settled(t, "unsteered")
	if turn.result.Text != "Hello world" {
		t.Fatalf("a cancelled message changed the reply: %q", turn.result.Text)
	}
}

// A message that arrives after the last model request of a turn is answered
// in a further turn, whose output still belongs to this run.
func TestClaudeSteerAfterTheLastRequestKeepsTheFollowingTurn(t *testing.T) {
	turn := steerDuringTurn(t, chatmodel.BackendClaude, "steer-late")
	if turn.result.Text != "Hello world Steered" {
		t.Fatalf("lost the turn that answered the steering message: %q", turn.result.Text)
	}
	if before := turn.settled(t, "steered"); before != "Hello world" {
		t.Fatalf("the message was placed after %q, want it between the two answers", before)
	}
}

func TestSteerWithoutARunningTurn(t *testing.T) {
	runner := newTestRunner(t)
	if err := runner.Steer(context.Background(), SteerRequest{ChatID: "missing", Prompt: "hello"}); !errors.Is(err, ErrNoActiveTurn) {
		t.Fatalf("got %v, want ErrNoActiveTurn", err)
	}
}

// Claude Code records a message sent during a turn as a queued command of
// that turn. It stays one turn, with the message where the model saw it.
func TestClaudeHistoryKeepsSteeringMessages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claude.jsonl")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	encoder := json.NewEncoder(file)
	previous := ""
	add := func(typ string, fields map[string]any) {
		t.Helper()
		id := NewSteerID()
		record := map[string]any{"type": typ, "uuid": id, "parentUuid": previous, "timestamp": "2026-11-16T00:00:00Z"}
		for key, value := range fields {
			record[key] = value
		}
		if err := encoder.Encode(record); err != nil {
			t.Fatal(err)
		}
		previous = id
	}
	message := func(role string, content any) map[string]any {
		return map[string]any{"message": map[string]any{"role": role, "content": content, "model": "claude-test"}}
	}
	queued := func(prompt any, fields map[string]any) map[string]any {
		attachment := map[string]any{"type": "queued_command", "prompt": prompt, "commandMode": "prompt", "origin": map[string]any{"kind": "human"}}
		for key, value := range fields {
			attachment[key] = value
		}
		return map[string]any{"attachment": attachment, "timestamp": "2026-11-16T00:00:05Z"}
	}
	add("user", message("user", "first"))
	add("assistant", message("assistant", []any{map[string]any{"type": "tool_use", "id": "call-1", "name": "Read", "input": map[string]any{"file_path": "x"}}}))
	add("user", message("user", []any{map[string]any{"type": "tool_result", "tool_use_id": "call-1", "content": "tool output"}}))
	add("attachment", queued("change course", nil))
	add("attachment", queued([]any{map[string]any{"type": "text", "text": "and look at this"}, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": "aGk="}}}, nil))
	// A message from stdin may carry no origin at all.
	add("attachment", queued("from stdin", map[string]any{"origin": nil}))
	add("attachment", queued("<task-notification>done</task-notification>", map[string]any{"commandMode": "task-notification", "origin": map[string]any{"kind": "task-notification"}}))
	add("attachment", queued("a reply from another agent", map[string]any{"origin": map[string]any{"kind": "peer"}}))
	add("attachment", queued("an intent the client forwarded", map[string]any{"isMeta": true, "origin": map[string]any{"kind": "unclassified"}}))
	add("attachment", map[string]any{"attachment": map[string]any{"type": "todo_reminder", "prompt": "not a message"}})
	add("attachment", map[string]any{"isSidechain": true, "attachment": queued("said to a subagent", nil)["attachment"]})
	add("assistant", message("assistant", []any{map[string]any{"type": "text", "text": "done"}}))
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	turns, err := IndexSessionTurns(chatmodel.BackendClaude, path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 1 {
		t.Fatalf("a steering message split its turn: %+v", turns)
	}
	transcript, err := ReadSessionTurn(chatmodel.BackendClaude, path, turns[0])
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, part := range transcript.Parts {
		got = append(got, part.Role+":"+part.Kind+":"+part.Text)
		if part.Role == "user" && part.Text != "first" && part.Timestamp != time.Date(2026, 11, 16, 0, 0, 5, 0, time.UTC).UnixMilli() {
			t.Fatalf("steering message %q lost the time it was sent: %d", part.Text, part.Timestamp)
		}
	}
	want := []string{
		"user:text:first",
		"assistant:tool_use:{\n  \"file_path\": \"x\"\n}",
		"tool:tool_result:tool output",
		"user:text:change course",
		"user:text:and look at this",
		"user:image:[image]",
		"user:text:from stdin",
		"assistant:text:done",
	}
	if len(got) != len(want) {
		t.Fatalf("parts = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("part %d = %q, want %q (all: %q)", i, got[i], want[i], got)
		}
	}
}
