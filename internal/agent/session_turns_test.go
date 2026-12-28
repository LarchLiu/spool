package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	chatmodel "spool/internal/model"
)

func TestNativeSessionIndexAppendMatchesFullIndex(t *testing.T) {
	review, err := os.ReadFile("testdata/codex-review.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name    string
		backend chatmodel.Backend
		data    string
	}{
		{"codex-review", chatmodel.BackendCodex, string(review)},
		{"codex-legacy", chatmodel.BackendCodex, `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"preamble"}]}}
{"type":"session_meta","payload":{"title":"title","cwd":"/workspace"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"question"}]}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"reply"}]}}
`},
		{"claude-delayed", chatmodel.BackendClaude, `{"type":"custom-title","customTitle":"renamed"}
{"type":"user","uuid":"one","promptId":"first","cwd":"/new","message":{"content":"first question"}}
{"type":"user","uuid":"two","promptId":"second","cwd":"/current","message":{"content":"second question"}}
{"type":"assistant","uuid":"late","parentUuid":"one","cwd":"/old","message":{"model":"late-model","content":"first reply"}}
{"type":"assistant","uuid":"now","parentUuid":"two","message":{"content":"second reply"}}
`},
	} {
		t.Run(test.name, func(t *testing.T) {
			for end := 0; end <= len(test.data); end++ {
				if end > 0 && test.data[end-1] != '\n' {
					continue
				}
				prefix, err := IndexSessionReader(test.backend, strings.NewReader(test.data[:end]))
				if err != nil || !prefix.CanAppend(test.backend, int64(end)) {
					t.Fatalf("prefix %d: %v", end, err)
				}
				before, _ := IndexSessionReader(test.backend, strings.NewReader(test.data[:end]))
				for repeat := range 2 {
					appended, err := AppendSessionIndex(test.backend, prefix, strings.NewReader(test.data[end:]))
					full, fullErr := IndexSessionReader(test.backend, strings.NewReader(test.data))
					if err != nil || fullErr != nil || !reflect.DeepEqual(appended, full) || !reflect.DeepEqual(prefix, before) {
						t.Fatalf("append at %d (repeat %d) differs or mutates its prefix: %v %v", end, repeat, err, fullErr)
					}
				}
			}
			index, _ := IndexSessionReader(test.backend, strings.NewReader(""))
			for _, line := range strings.SplitAfter(test.data, "\n") {
				index, err = AppendSessionIndex(test.backend, index, strings.NewReader(line))
				if err != nil {
					t.Fatal(err)
				}
			}
			full, _ := IndexSessionReader(test.backend, strings.NewReader(test.data))
			if !reflect.DeepEqual(index, full) {
				t.Fatal("successive record appends differ from a full index")
			}
		})
	}
}

func TestNativeSessionIndexAppendRejectsUnterminatedRecords(t *testing.T) {
	for _, test := range []struct {
		backend chatmodel.Backend
		record  string
	}{
		{chatmodel.BackendCodex, `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"question"}]}}`},
		{chatmodel.BackendClaude, `{"type":"user","uuid":"one","message":{"content":"question"}}`},
	} {
		for _, end := range []int{len(test.record) / 2, len(test.record)} {
			prefix, err := IndexSessionReader(test.backend, strings.NewReader(test.record[:end]))
			if err != nil {
				t.Fatal(err)
			}
			if prefix.CanAppend(test.backend, int64(end)) {
				t.Fatalf("%s advertised an unterminated record as resumable at %d", test.backend, end)
			}
			if _, err := AppendSessionIndex(test.backend, prefix, strings.NewReader(test.record[end:]+"\n")); err == nil {
				t.Fatalf("%s accepted an unterminated prefix at %d", test.backend, end)
			}
		}
	}
}

func TestCodexInternalReviewUsesRootCompletionAndSettings(t *testing.T) {
	path := "testdata/codex-review.jsonl"
	turns, err := IndexSessionTurns(chatmodel.BackendCodex, path, 0)
	if err != nil || len(turns) != 1 {
		t.Fatalf("review boundaries: %+v %v", turns, err)
	}
	turn := turns[0]
	if turn.ID != "review-root" || !slices.Equal(turn.IDs, []string{"review-worker"}) || turn.Status != chatmodel.StatusCompleted || turn.Model != "session-model" || turn.ReasoningEffort != "xhigh" || !turn.HasUserInput() {
		t.Fatalf("review metadata: %+v", turn)
	}
	transcript, err := ReadSessionTurn(chatmodel.BackendCodex, path, turn)
	if err != nil || len(transcript.Parts) != 4 || transcript.Parts[0].Text != "Review the current code changes." || transcript.Parts[3].Text != "Review complete." || transcript.Parts[3].Model != "session-model" {
		t.Fatalf("review transcript: %+v %v", transcript, err)
	}
}

func TestCodexUserEventAndResponseEchoesKeepRepeatedInputs(t *testing.T) {
	for _, eventFirst := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "rollout.jsonl")
		response := map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "Repeated request"}}}}
		event := map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "UserMessage", "id": "native-input", "content": []any{map[string]any{"type": "text", "text": "Repeated request"}}}}}
		var records []map[string]any
		for range 2 {
			if eventFirst {
				records = append(records, event, response)
			} else {
				records = append(records, response, event)
			}
		}
		writeTitleRecords(t, path, records...)
		transcript, err := ParseSessionTranscript("codex", path)
		if err != nil || len(transcript.Parts) != 2 {
			t.Fatalf("event-first=%v repeated user inputs: %+v %v", eventFirst, transcript, err)
		}
	}
}

func TestCodexUserEchoDoesNotTransferIdentityAcrossRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	response := func(id, role, text string) map[string]any {
		return map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "id": id, "role": role, "content": []any{map[string]any{"type": "text", "text": text}}}}
	}
	event := func(id string) map[string]any {
		return map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{
			"type": "UserMessage", "id": "native-" + id, "client_id": id, "content": []any{map[string]any{"type": "text", "text": "same request"}},
		}}}
	}
	writeTitleRecords(t, path, response("ordinary", "user", "same request"), response("reply", "assistant", "hello"), event("unpaired"),
		response("response-id", "user", "same request"), event("steer"))
	transcript, err := ParseSessionTranscript("codex", path)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, part := range transcript.Parts {
		if part.Role == "user" {
			ids = append(ids, part.NativeInputID)
		}
	}
	if !slices.Equal(ids, []string{"ordinary", "steer"}) {
		t.Fatalf("duplicate prose took an unrelated input's identity: %q", ids)
	}
}

func TestCodexUserImageIsShownOnceWhateverRecordNamesIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	// The response item carries what the model was sent; the event names the
	// file the user attached.
	response := map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []any{
		map[string]any{"type": "input_text", "text": "<image name=[Image #1]>"},
		map[string]any{"type": "input_image", "image_url": "data:image/png;base64,AAAA"},
		map[string]any{"type": "input_text", "text": "</image>"},
		map[string]any{"type": "input_text", "text": "What is in this screenshot?"}}}}
	event := map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "UserMessage", "id": "native-input", "content": []any{
		map[string]any{"type": "text", "text": "What is in this screenshot?"},
		map[string]any{"type": "localImage", "path": "/work/shot.png"}}}}}
	writeTitleRecords(t, path, response, event)
	transcript, err := ParseSessionTranscript("codex", path)
	images, texts := 0, 0
	for _, part := range transcript.Parts {
		if part.Kind == "image" {
			images++
		} else if part.Kind == "text" && part.Text == "What is in this screenshot?" {
			texts++
		}
	}
	if err != nil || images != 1 || texts != 1 || len(transcript.Parts) != 2 {
		t.Fatalf("image message repeated: %+v %v", transcript.Parts, err)
	}
}

func TestClaudeNativeTurnsUsePromptAndParentChains(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claude.jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(f)
	add := func(typ, id, parent, prompt string, content any, extra map[string]any) {
		t.Helper()
		record := map[string]any{"type": typ, "uuid": id, "parentUuid": parent, "promptId": prompt, "timestamp": "2026-10-28T00:00:00Z", "message": map[string]any{"role": typ, "content": content, "model": "claude-test"}}
		for k, v := range extra {
			record[k] = v
		}
		if err := enc.Encode(record); err != nil {
			t.Fatal(err)
		}
	}
	add("user", "u1", "", "p1", "first", nil)
	add("assistant", "a1", "u1", "", []any{map[string]any{"type": "tool_use", "id": "call-1", "name": "Read", "input": map[string]any{"file_path": "x"}}}, nil)
	add("user", "t1", "a1", "p1", []any{map[string]any{"type": "tool_result", "tool_use_id": "call-1", "content": "tool output"}}, nil)
	add("user", "interrupted", "t1", "p1", "[Request interrupted by user for tool use]", nil)
	add("user", "u2", "t1", "p2", "second", nil)
	add("assistant", "late1", "t1", "", []any{map[string]any{"type": "text", "text": "late first reply"}}, nil)
	add("user", "summary", "u2", "p2", "This session is being continued from a previous conversation", map[string]any{"isCompactSummary": true})
	add("user", "side", "u2", "side", "side conversation", map[string]any{"isSidechain": true})
	add("assistant", "a2", "u2", "", []any{map[string]any{"type": "text", "text": "second reply"}}, nil)
	add("user", "u3", "a2", "", "legacy third", nil)
	add("assistant", "a3", "u3", "", []any{map[string]any{"type": "text", "text": "third reply"}}, nil)
	f.Close()
	turns, err := IndexSessionTurns(chatmodel.BackendClaude, path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 3 || turns[0].PromptID != "p1" || turns[1].PromptID != "p2" || turns[2].ID != "u3" {
		t.Fatalf("wrong native groups: %+v", turns)
	}
	for i, turn := range turns {
		transcript, err := ReadSessionTurn(chatmodel.BackendClaude, path, turn)
		if err != nil {
			t.Fatal(err)
		}
		var text strings.Builder
		for _, part := range transcript.Parts {
			text.WriteString(part.Text + "\n")
		}
		want := []string{"late first reply", "second reply", "third reply"}[i]
		if !strings.Contains(text.String(), want) || strings.Contains(text.String(), "side conversation") || strings.Contains(text.String(), "Request interrupted") || strings.Contains(text.String(), "continued from") {
			t.Fatalf("wrong group %d: %s", i, text.String())
		}
		if i == 0 && strings.Contains(text.String(), "second") {
			t.Fatal("a delayed parent-linked message swallowed a newer prompt")
		}
	}
}

func TestClaudeBackgroundPromptsPreserveParentHistory(t *testing.T) {
	t.Parallel()
	path := "testdata/claude-background-history.jsonl"
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	wantDirectory := ""
	if filepath.IsAbs("/second") {
		wantDirectory = "/second"
	}
	index, err := IndexSessionTo(chatmodel.BackendClaude, path, 0, 0)
	if err != nil || len(index.Turns) != 4 || index.Directory != wantDirectory {
		t.Fatalf("background updates changed user turns or directory: %+v, %v", index, err)
	}
	wantIDs := []string{"first-input", "second-input", "third-input", "fourth-input"}
	wantTexts := [][]string{
		{"Continue the delegated work", "Delegated tasks are running", "review.md", "Review delivered", "Review and corrections received", "Implementation and review completed", "Final checks passed"},
		{"An independent request", "Independent answer"},
		{"A real follow-up on the notification prompt", "Follow-up answer"},
		{"Continue after changing the model", "Answer after model change"},
	}
	var indexedAssistantIDs []string
	for i, turn := range index.Turns {
		if turn.ID != wantIDs[i] || !turn.HasUserInput() || turn.Status != chatmodel.StatusCompleted {
			t.Fatalf("wrong user turn %d: %+v", i, turn)
		}
		transcript, err := ReadSessionTurn(chatmodel.BackendClaude, path, turn)
		if err != nil || len(transcript.Parts) != len(wantTexts[i]) {
			t.Fatalf("turn %d lost its background work: %+v, %v", i, transcript.Parts, err)
		}
		for j, part := range transcript.Parts {
			if !strings.Contains(part.Text, wantTexts[i][j]) {
				t.Fatalf("turn %d part %d: %+v", i, j, part)
			}
			if part.Role == "user" && (j != 0 || part.InputID != turn.ID) {
				t.Fatalf("background notice became user input: %+v", part)
			}
			if part.Role == "assistant" && part.Kind == "text" {
				indexedAssistantIDs = append(indexedAssistantIDs, part.ID)
			}
		}
	}
	if index.Turns[0].FinishedAt != nativeTimestamp("2026-12-19T00:00:12Z") || index.Turns[1].FinishedAt != nativeTimestamp("2026-12-19T00:00:03Z") || index.Turns[2].FinishedAt != nativeTimestamp("2026-12-19T00:00:14Z") {
		t.Fatalf("background updates or local controls changed unrelated timing: %+v", index.Turns)
	}
	full, err := ParseSessionTranscript(chatmodel.BackendClaude, path)
	if err != nil {
		t.Fatal(err)
	}
	var fullAssistantIDs []string
	for _, part := range full.Parts {
		if part.Role == "assistant" && part.Kind == "text" {
			fullAssistantIDs = append(fullAssistantIDs, part.ID)
		}
	}
	slices.Sort(indexedAssistantIDs)
	slices.Sort(fullAssistantIDs)
	if !slices.Equal(indexedAssistantIDs, fullAssistantIDs) {
		t.Fatalf("history lost or duplicated assistant text: indexed=%q full=%q", indexedAssistantIDs, fullAssistantIDs)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatal("history display modified the native file")
	}
}

func TestClaudeBackgroundPromptRequiresAnOwnedParent(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, parent string
		extra        map[string]any
	}{
		{name: "missing parent", parent: "unavailable"},
		{name: "excluded parent", parent: "model-caveat"},
		{name: "sidechain", parent: "first-answer", extra: map[string]any{"isSidechain": true}},
		{name: "transcript only", parent: "first-answer", extra: map[string]any{"isVisibleInTranscriptOnly": true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "claude.jsonl")
			notice := map[string]any{"type": "user", "uuid": "notice", "parentUuid": test.parent, "promptId": "background", "message": map[string]any{"content": "<task-notification>Done</task-notification>"}}
			for key, value := range test.extra {
				notice[key] = value
			}
			writeTitleRecords(t, path,
				map[string]any{"type": "user", "uuid": "first-input", "promptId": "first", "message": map[string]any{"content": "Request"}},
				map[string]any{"type": "assistant", "uuid": "first-answer", "parentUuid": "first-input", "message": map[string]any{"content": "Answer", "stop_reason": "end_turn"}},
				map[string]any{"type": "user", "uuid": "model-caveat", "parentUuid": "first-answer", "promptId": "model", "isMeta": true, "message": map[string]any{"content": "<local-command-caveat>Local command</local-command-caveat>"}},
				notice,
				map[string]any{"type": "assistant", "uuid": "unrelated", "parentUuid": "notice", "promptId": "background", "message": map[string]any{"content": "Unrelated result", "stop_reason": "end_turn"}},
			)
			turns, err := IndexSessionTurns(chatmodel.BackendClaude, path, 0)
			if err != nil || len(turns) != 1 {
				t.Fatalf("unowned notice created a user turn: %+v, %v", turns, err)
			}
			transcript, err := ReadSessionTurn(chatmodel.BackendClaude, path, turns[0])
			if err != nil || len(transcript.Parts) != 2 || transcript.Parts[1].Text != "Answer" {
				t.Fatalf("unowned result attached to the current user: %+v, %v", transcript.Parts, err)
			}
		})
	}
}

func TestClaudePlainCaveatAndPrivateMetaPreambleDoNotBindPreviousTurn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		content string
	}{
		{name: "plain-local-command-caveat", content: localCommandCaveat},
		{name: "private-meta-context", content: "PRIVATE P2 CONTEXT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "claude.jsonl")
			writeTitleRecords(t, path,
				map[string]any{"type": "user", "uuid": "u1", "promptId": "p1", "timestamp": "2026-12-19T00:00:00Z", "message": map[string]any{"role": "user", "content": "First"}},
				map[string]any{"type": "assistant", "uuid": "a1", "parentUuid": "u1", "timestamp": "2026-12-19T00:00:01Z", "message": map[string]any{"role": "assistant", "content": "First answer", "stop_reason": "end_turn"}},
				map[string]any{"type": "user", "uuid": "meta-p2", "parentUuid": "a1", "promptId": "p2", "isMeta": true, "timestamp": "2026-12-19T00:00:05Z", "message": map[string]any{"role": "user", "content": tc.content}},
				map[string]any{"type": "user", "uuid": "model-cmd", "parentUuid": "meta-p2", "promptId": "p2", "timestamp": "2026-12-19T00:00:06Z", "message": map[string]any{"role": "user", "content": "<command-name>/model</command-name>"}},
				map[string]any{"type": "user", "uuid": "u2", "parentUuid": "model-cmd", "promptId": "p2", "timestamp": "2026-12-19T00:00:07Z", "message": map[string]any{"role": "user", "content": "Second"}},
				map[string]any{"type": "assistant", "uuid": "a2", "parentUuid": "u2", "timestamp": "2026-12-19T00:00:08Z", "message": map[string]any{"role": "assistant", "content": "Second answer", "stop_reason": "end_turn"}},
			)
			turns, err := IndexSessionTurns(chatmodel.BackendClaude, path, 0)
			if err != nil || len(turns) != 2 {
				t.Fatalf("unexpected turns: %+v %v", turns, err)
			}
			if turns[0].FinishedAt != nativeTimestamp("2026-12-19T00:00:01Z") {
				t.Fatalf("next prompt meta preamble polluted previous turn timing: %+v", turns[0])
			}
		})
	}
}

func TestClaudeSkillInvocationKeepsItsHistoryBeforeAContinuation(t *testing.T) {
	const envelope = "<command-message>gh</command-message>\n<command-name>/gh</command-name>\n<command-args>看一下最新版本</command-args>"
	for _, blocks := range []bool{false, true} {
		t.Run(fmt.Sprint("blocks=", blocks), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "claude.jsonl")
			var content any = envelope
			if blocks {
				var values []any
				for _, field := range strings.Split(envelope, "\n") {
					values = append(values, map[string]any{"type": "text", "text": field})
				}
				content = values
			}
			writeTitleRecords(t, path,
				map[string]any{"type": "user", "uuid": "skill-input", "message": map[string]any{"content": content}},
				map[string]any{"type": "user", "uuid": "skill-body", "parentUuid": "skill-input", "isMeta": true, "message": map[string]any{"content": "Base directory for this skill: /skills/gh\nPrivate skill instructions"}},
				map[string]any{"type": "assistant", "uuid": "query", "parentUuid": "skill-body", "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "release-query", "name": "Bash", "input": map[string]any{"command": "gh release view"}}}}},
				map[string]any{"type": "user", "uuid": "result", "parentUuid": "query", "message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "release-query", "content": "Approval required"}}}},
				map[string]any{"type": "assistant", "uuid": "first-answer", "parentUuid": "result", "message": map[string]any{"content": "First release answer", "stop_reason": "end_turn"}},
				map[string]any{"type": "user", "uuid": "continue", "parentUuid": "first-answer", "message": map[string]any{"content": "继续吧"}},
				map[string]any{"type": "assistant", "uuid": "last-answer", "parentUuid": "continue", "message": map[string]any{"content": "Confirmed release answer", "stop_reason": "end_turn"}},
			)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			turns, err := IndexSessionTurns(chatmodel.BackendClaude, path, 0)
			if err != nil || len(turns) != 2 || turns[0].ID != "skill-input" || turns[1].ID != "continue" || !turns[0].HasUserInput() {
				t.Fatalf("skill-started turn disappeared: %+v, %v", turns, err)
			}
			first, err := ReadSessionTurn(chatmodel.BackendClaude, path, turns[0])
			if err != nil || len(first.Parts) != 4 || first.Parts[0].Text != "/gh 看一下最新版本" || first.Parts[1].Name != "Bash" || first.Parts[2].Text != "Approval required" || first.Parts[3].Text != "First release answer" {
				t.Fatalf("skill invocation/activity/answer lost: %+v, %v", first, err)
			}
			last, err := ReadSessionTurn(chatmodel.BackendClaude, path, turns[1])
			if err != nil || len(last.Parts) != 2 || last.Parts[0].Text != "继续吧" || last.Parts[1].Text != "Confirmed release answer" {
				t.Fatalf("continuation swallowed the skill turn: %+v, %v", last, err)
			}
			if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
				t.Fatal("display modified the native history")
			}
		})
	}
}

func TestClaudeSessionDirectoryIgnoresDelayedEarlierTurnReplies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claude.jsonl")
	first, latest := filepath.Join(t.TempDir(), "first"), filepath.Join(t.TempDir(), "latest")
	writeTitleRecords(t, path,
		map[string]any{"type": "user", "uuid": "first-input", "cwd": first, "message": map[string]any{"content": "First request"}},
		map[string]any{"type": "assistant", "uuid": "first-answer", "parentUuid": "first-input", "cwd": first, "message": map[string]any{"content": "First answer"}},
		map[string]any{"type": "user", "uuid": "latest-input", "parentUuid": "first-answer", "cwd": latest, "message": map[string]any{"content": "Latest request"}},
		map[string]any{"type": "assistant", "uuid": "delayed", "parentUuid": "first-input", "cwd": first, "message": map[string]any{"content": "Delayed earlier answer"}},
	)
	index, err := IndexSessionTo(chatmodel.BackendClaude, path, 0, 0)
	if err != nil || len(index.Turns) != 2 || index.Directory != latest {
		t.Fatalf("delayed earlier reply restored the old directory: %+v, %v", index, err)
	}
}

func TestClaudeInterruptionStatusUsesStructuredNotice(t *testing.T) {
	for _, test := range []struct {
		name    string
		content any
		stopped bool
	}{
		{name: "user interruption", content: "[Request interrupted by user]", stopped: true},
		{name: "tool interruption", content: "[Request interrupted by user for tool use]", stopped: true},
		{name: "literal prefix", content: "[Request interrupted by user] is an example."},
		{name: "unknown notice", content: "[Request interrupted example]"},
		{name: "request after notice", content: "[Request interrupted by user]\nTry again"},
		{name: "request in next block", content: []any{map[string]any{"type": "text", "text": "[Request interrupted by user]"}, map[string]any{"type": "text", "text": "Try again"}}},
		{name: "notice before attachment", content: "[Request interrupted by user]\n\n" + attachedFilesMarker + "\n- \"notes.txt\": \"/tmp/notes.txt\"\n"},
		{name: "notice before image", content: []any{map[string]any{"type": "text", "text": "[Request interrupted by user]"}, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": "aGVsbG8="}}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var data strings.Builder
			encoder := json.NewEncoder(&data)
			for _, record := range []map[string]any{
				{"type": "user", "uuid": "prior", "message": map[string]any{"content": "Prior request"}},
				{"type": "assistant", "uuid": "prior-answer", "parentUuid": "prior", "message": map[string]any{"stop_reason": "end_turn", "content": "Prior answer"}},
				{"type": "user", "uuid": "current", "parentUuid": "prior-answer", "message": map[string]any{"content": test.content}},
				{"type": "assistant", "uuid": "answer", "parentUuid": "current", "message": map[string]any{"stop_reason": "end_turn", "content": "Answer"}},
			} {
				if err := encoder.Encode(record); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(t.TempDir(), "claude.jsonl")
			if err := os.WriteFile(path, []byte(data.String()), 0600); err != nil {
				t.Fatal(err)
			}
			turns, err := IndexSessionTurns(chatmodel.BackendClaude, path, 0)
			wantTurns, wantStatus := 2, chatmodel.StatusCompleted
			if test.stopped {
				wantTurns, wantStatus = 1, chatmodel.StatusStopped
			}
			if err != nil || len(turns) != wantTurns || turns[len(turns)-1].Status != wantStatus {
				t.Fatalf("wrong interruption classification/status: %+v, %v", turns, err)
			}
		})
	}
}

func TestNativeImagePayloadSurvivesNormalization(t *testing.T) {
	url := "data:image/png;base64,aGVsbG8="
	codex := codexTranscriptParts(map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_image", "image_url": url}}}, "")
	claude := claudeTranscriptParts("user", []any{map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": "aGVsbG8="}}}, "")
	if len(codex) != 1 || len(claude) != 1 || codex[0].ImageURL != url || claude[0].ImageURL != url {
		t.Fatal("native image bytes lost")
	}
	if nativeImageURL("file:///private/secret.png") != "" || nativeImageURL("https://example.com/a.png") != "" || nativeImageURL("data:image/svg+xml;base64,eA==") != "" {
		t.Fatal("unsafe image URL exposed")
	}
	large := "data:image/png;base64," + strings.Repeat("eA==", 2*1024*1024)
	if nativeImageURL(large) != large {
		t.Fatal("large native image payload was discarded")
	}
}

func TestNativeTurnsPreserveOversizedRecordsAndFollowingTurns(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude} {
		t.Run(string(backend), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "large.jsonl")
			file, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			encoder := json.NewEncoder(file)
			large := strings.Repeat("x", 25*1024*1024)
			reply := strings.Repeat("y", 700_000)
			for i, text := range []string{large, reply, "next question", "next answer"} {
				role := "user"
				if i%2 == 1 {
					role = "assistant"
				}
				var record map[string]any
				if backend == chatmodel.BackendCodex {
					record = map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": role, "content": []any{map[string]any{"type": "text", "text": text}}}}
				} else {
					record = map[string]any{"type": role, "uuid": []string{"u1", "a1", "u2", "a2"}[i], "parentUuid": []string{"", "u1", "a1", "u2"}[i], "message": map[string]any{"role": role, "content": text}}
				}
				if err := encoder.Encode(record); err != nil {
					t.Fatal(err)
				}
			}
			file.Close()
			turns, err := IndexSessionTurns(backend, path, 0)
			if err != nil || len(turns) != 2 {
				t.Fatalf("oversized input lost a turn boundary: turns=%d error=%v", len(turns), err)
			}
			for i, turn := range turns {
				transcript, err := ReadSessionTurn(backend, path, turn)
				wantInput, wantReply := large, reply
				if i == 1 {
					wantInput, wantReply = "next question", "next answer"
				}
				if err != nil || transcript.Cut || len(transcript.Parts) != 2 || transcript.Parts[0].Text != wantInput || transcript.Parts[1].Text != wantReply {
					t.Fatalf("turn %d was not parsed completely: parts=%d error=%v", i, len(transcript.Parts), err)
				}
			}
		})
	}
}

func TestClaudeToolUseDoesNotCompleteTurnOrCountBackgroundTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claude.jsonl")
	records := []map[string]any{
		{"type": "user", "uuid": "user", "promptId": "prompt", "timestamp": "2026-10-28T00:00:00Z", "message": map[string]any{"content": "work"}},
		{"type": "assistant", "uuid": "tool", "parentUuid": "user", "perTurnEffort": "high", "timestamp": "2026-10-28T00:00:03Z", "message": map[string]any{"stop_reason": "tool_use", "model": "claude-test", "content": []any{map[string]any{"type": "tool_use", "name": "Read", "id": "call", "input": map[string]any{}}}}},
		{"type": "progress", "parentUuid": "tool", "timestamp": "2026-10-28T01:00:00Z"},
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	encoder := json.NewEncoder(f)
	for _, record := range records {
		if err := encoder.Encode(record); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()
	turns, err := IndexSessionTurns(chatmodel.BackendClaude, path, 0)
	if err != nil || len(turns) != 1 || turns[0].Status != chatmodel.StatusRunning || turns[0].FinishedAt-turns[0].StartedAt != 3000 || turns[0].ReasoningEffort != "high" {
		t.Fatalf("wrong incomplete turn metadata: %+v, %v", turns, err)
	}
}

func TestClaudeLocalModelCommandBeforeUserPromptDoesNotHijackTurnOrPriorDuration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claude.jsonl")
	writeTitleRecords(t, path,
		map[string]any{"type": "user", "uuid": "u1", "promptId": "p1", "timestamp": "2026-12-09T02:30:48.017Z", "message": map[string]any{"role": "user", "content": "First request"}},
		map[string]any{"type": "assistant", "uuid": "a1", "parentUuid": "u1", "timestamp": "2026-12-09T02:31:18.017Z", "message": map[string]any{"role": "assistant", "model": "claude-test", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "First reply"}}}},
		map[string]any{"type": "user", "uuid": "caveat", "parentUuid": "a1", "promptId": "p2", "isMeta": true, "timestamp": "2026-12-09T02:46:48.392Z", "message": map[string]any{"role": "user", "content": "<local-command-caveat>The command below was run directly in Claude Code.</local-command-caveat>"}},
		map[string]any{"type": "user", "uuid": "model-cmd", "parentUuid": "caveat", "promptId": "p2", "timestamp": "2026-12-09T02:46:48.392Z", "message": map[string]any{"role": "user", "content": "<command-name>/model</command-name>\n            <command-message>model</command-message>\n            <command-args>default</command-args>"}},
		map[string]any{"type": "user", "uuid": "model-out", "parentUuid": "model-cmd", "promptId": "p2", "timestamp": "2026-12-09T02:46:48.392Z", "message": map[string]any{"role": "user", "content": "<local-command-stdout>Set model to `claude-test`</local-command-stdout>"}},
		map[string]any{"type": "user", "uuid": "u2", "parentUuid": "model-out", "promptId": "p2", "timestamp": "2026-12-09T02:46:48.441Z", "message": map[string]any{"role": "user", "content": "commit 当前改动"}},
		map[string]any{"type": "assistant", "uuid": "a2", "parentUuid": "u2", "timestamp": "2026-12-09T02:47:26.441Z", "message": map[string]any{"role": "assistant", "model": "claude-test", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "Committed."}}}},
	)
	turns, err := IndexSessionTurns(chatmodel.BackendClaude, path, 0)
	if err != nil || len(turns) != 2 {
		t.Fatalf("unexpected turns: %+v, %v", turns, err)
	}
	if turns[0].ID != "u1" || turns[0].FinishedAt != nativeTimestamp("2026-12-09T02:31:18.017Z") {
		t.Fatalf("local /model preamble polluted previous turn timing: %+v", turns[0])
	}
	if turns[1].ID != "u2" || turns[1].PromptID != "p2" || turns[1].StartedAt != nativeTimestamp("2026-12-09T02:46:48.441Z") {
		t.Fatalf("local /model preamble hijacked next turn identity: %+v", turns[1])
	}
	first, err := ReadSessionTurn(chatmodel.BackendClaude, path, turns[0])
	if err != nil || len(first.Parts) != 2 || first.Parts[0].Text != "First request" || first.Parts[1].Text != "First reply" {
		t.Fatalf("previous turn leaked local command parts: %+v, %v", first, err)
	}
	second, err := ReadSessionTurn(chatmodel.BackendClaude, path, turns[1])
	if err != nil || len(second.Parts) != 2 || second.Parts[0].Role != "user" || second.Parts[0].Text != "commit 当前改动" || second.Parts[1].Text != "Committed." {
		t.Fatalf("second turn exposed model setting or shifted user message: %+v, %v", second, err)
	}
}

func TestClaudeNewPromptPreambleSystemOutputAndEffortDoNotPollutePreviousTurn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claude.jsonl")
	writeTitleRecords(t, path,
		map[string]any{"type": "user", "uuid": "u1", "promptId": "p1", "timestamp": "2026-12-09T02:30:48.017Z", "message": map[string]any{"role": "user", "content": "First request"}},
		map[string]any{"type": "assistant", "uuid": "a1", "parentUuid": "u1", "perTurnEffort": "medium", "timestamp": "2026-12-09T02:31:18.017Z", "message": map[string]any{"role": "assistant", "model": "claude-test", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "First reply"}}}},
		map[string]any{"type": "user", "uuid": "cost-cmd", "parentUuid": "a1", "promptId": "p2", "perTurnEffort": "max", "timestamp": "2026-12-09T02:46:48.392Z", "message": map[string]any{"role": "user", "content": "<command-name>/cost</command-name>\n            <command-message>cost</command-message>\n            <command-args></command-args>"}},
		map[string]any{"type": "system", "subtype": "local_command", "uuid": "cost-out", "parentUuid": "cost-cmd", "promptId": "p2", "timestamp": "2026-12-09T02:46:48.395Z", "content": "<local-command-stdout>Total cost: $0.12</local-command-stdout>"},
		map[string]any{"type": "user", "uuid": "u2", "parentUuid": "cost-out", "promptId": "p2", "timestamp": "2026-12-09T02:46:48.441Z", "message": map[string]any{"role": "user", "content": "Second request"}},
		map[string]any{"type": "assistant", "uuid": "a2", "parentUuid": "u2", "timestamp": "2026-12-09T02:47:10.441Z", "message": map[string]any{"role": "assistant", "model": "claude-test", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "Second reply"}}}},
	)
	turns, err := IndexSessionTurns(chatmodel.BackendClaude, path, 0)
	if err != nil || len(turns) != 2 {
		t.Fatalf("unexpected turns: %+v, %v", turns, err)
	}
	if turns[0].ID != "u1" || turns[0].FinishedAt != nativeTimestamp("2026-12-09T02:31:18.017Z") || turns[0].ReasoningEffort != "medium" {
		t.Fatalf("new prompt preamble polluted previous turn metadata: %+v", turns[0])
	}
	if turns[1].ID != "u2" || turns[1].PromptID != "p2" {
		t.Fatalf("control command /cost hijacked next turn: %+v", turns[1])
	}
	first, err := ReadSessionTurn(chatmodel.BackendClaude, path, turns[0])
	if err != nil || len(first.Parts) != 2 || first.Parts[1].Text != "First reply" {
		t.Fatalf("previous turn leaked new prompt system local_command output: %+v, %v", first, err)
	}
	second, err := ReadSessionTurn(chatmodel.BackendClaude, path, turns[1])
	if err != nil || len(second.Parts) != 2 || second.Parts[0].Text != "Second request" || second.Parts[1].Text != "Second reply" {
		t.Fatalf("second turn did not keep its user prompt and reply: %+v, %v", second, err)
	}
}

func TestClaudeMetaOrTranscriptOnlyInterruptionDoesNotStopTurn(t *testing.T) {
	for _, flag := range []string{"isMeta", "isVisibleInTranscriptOnly"} {
		t.Run(flag, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "claude.jsonl")
			interrupted := map[string]any{"type": "user", "uuid": "meta-int", "parentUuid": "a1", "promptId": "p1", flag: true, "timestamp": "2026-12-09T02:35:00.000Z", "message": map[string]any{"role": "user", "content": "[Request interrupted by user]"}}
			writeTitleRecords(t, path,
				map[string]any{"type": "user", "uuid": "u1", "promptId": "p1", "timestamp": "2026-12-09T02:30:00.000Z", "message": map[string]any{"role": "user", "content": "Work"}},
				map[string]any{"type": "assistant", "uuid": "a1", "parentUuid": "u1", "timestamp": "2026-12-09T02:31:00.000Z", "message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": "Done"}},
				interrupted,
			)
			turns, err := IndexSessionTurns(chatmodel.BackendClaude, path, 0)
			if err != nil || len(turns) != 1 || turns[0].Status != chatmodel.StatusCompleted || turns[0].FinishedAt != nativeTimestamp("2026-12-09T02:31:00.000Z") {
				t.Fatalf("%s interruption changed turn status or duration: %+v, %v", flag, turns, err)
			}
		})
	}
}
