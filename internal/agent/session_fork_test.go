package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestNativeCodexForkThroughTurn(t *testing.T) {
	request := newAgentFixture(t, chatmodel.BackendCodex)
	request.NativeSessionID, request.ForkThroughTurn = "native-session-123", "earlier-native-turn"
	if _, err := newTestRunner(t).ForkNativeSession(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	for _, entry := range fixtureLog(t, request) {
		if entry["method"] == "thread/fork" {
			params := entry["value"].(map[string]any)["params"].(map[string]any)
			if params["threadId"] != request.NativeSessionID || params["lastTurnId"] != request.ForkThroughTurn {
				t.Fatalf("wrong native fork boundary: %+v", params)
			}
		}
	}
	if fixtureCount(t, request, "turn/start") != 0 {
		t.Fatal("fork started inference")
	}
}

func TestCodexForkNativeSmoke(t *testing.T) {
	binary := os.Getenv("SPOOL_CODEX_LIST_SMOKE")
	if binary == "" {
		t.Skip("set SPOOL_CODEX_LIST_SMOKE to exercise the installed native fork API")
	}
	home, directory := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", home)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	writer, err := startAgentProcess(ctx, AgentRequest{Backend: chatmodel.BackendCodex, Binary: binary, WorkingDirectory: directory})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); <-writer.done }()
	if err := writer.initializeCodex(ctx); err != nil {
		t.Fatal(err)
	}
	started, err := writer.codexRPC(ctx, "thread/start", map[string]any{"cwd": directory, "approvalPolicy": "on-request", "sandbox": "workspace-write"})
	if err != nil {
		t.Fatal(err)
	}
	id := nestedString(started, "thread", "id")
	for _, command := range []string{"printf first", "printf later"} {
		if _, err := writer.codexRPC(ctx, "thread/shellCommand", map[string]any{"threadId": id, "command": command}); err != nil {
			t.Fatal(err)
		}
		for {
			event, err := writer.read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if event["method"] == "turn/completed" {
				break
			}
		}
	}
	history := &CodexHistory{Binary: binary}
	defer history.Close()
	info, err := history.Thread(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	turns, err := history.Turns(ctx, id, "", 10)
	if err != nil || len(turns.Turns) != 2 {
		t.Fatalf("source native turns: %+v %v", turns, err)
	}
	before, _ := os.ReadFile(info.Path)
	fork, err := newTestRunner(t).ForkNativeSession(ctx, AgentRequest{Backend: chatmodel.BackendCodex, Binary: binary, WorkingDirectory: directory, NativeSessionID: id, ForkThroughTurn: turns.Turns[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	page, err := history.Turns(ctx, fork.ID, "", 10)
	if err != nil || len(page.Turns) != 1 {
		t.Fatalf("fork native turns: %+v %v", page, err)
	}
	after, _ := os.ReadFile(info.Path)
	if !bytes.Equal(before, after) {
		t.Fatal("native fork changed the original rollout")
	}
}

func TestClaudeForkPreservesNativeContextAndIndependentIdentities(t *testing.T) {
	home, directory := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	converted, err := writeClaudeCarry(home, directory, []carryItem{
		{Kind: "user", Text: "First prompt"}, {Kind: "assistant", Text: "First answer"},
		{Kind: "user", Text: "Later prompt"}, {Kind: "assistant", Text: "Later answer"},
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(converted.Path)
	index, err := IndexSessionTurns(chatmodel.BackendClaude, converted.Path, 0)
	if err != nil || len(index) != 2 {
		t.Fatalf("index: %v %v", index, err)
	}
	runner := newTestRunner(t)
	for _, through := range []string{"", index[0].ID} {
		request := AgentRequest{Backend: chatmodel.BackendClaude, NativeSessionID: converted.ID, NativeSessionPath: converted.Path, WorkingDirectory: directory, ForkThroughTurn: through}
		fork, err := runner.ForkNativeSession(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		if fork.ID == converted.ID || filepath.Dir(fork.Path) != filepath.Dir(converted.Path) || fork.InputIDs[index[0].ID] == "" || fork.InputIDs[index[0].ID] == index[0].ID {
			t.Fatalf("fork identity: %+v", fork)
		}
		after, _ := os.ReadFile(converted.Path)
		if !bytes.Equal(before, after) {
			t.Fatal("fork changed source")
		}
		transcript, err := ParseSessionTranscript(chatmodel.BackendClaude, fork.Path)
		if err != nil {
			t.Fatal(err)
		}
		want := 4
		if through != "" {
			want = 2
		}
		if len(transcript.Parts) != want || transcript.Parts[0].Text != "First prompt" || transcript.Parts[1].Text != "First answer" {
			t.Fatalf("wrong fork context: %+v", transcript.Parts)
		}
		stat, err := os.Stat(fork.Path)
		if err != nil || stat.Mode().Perm() != 0600 {
			t.Fatal("fork history is not private", err)
		}
		entries, err := (ClaudeSessionLister{}).ListSessions(t.Context(), ListSessionsOptions{})
		if err != nil || len(entries) < 2 {
			t.Fatal("fork is not listed by native session discovery", err)
		}
	}
	request := AgentRequest{Backend: chatmodel.BackendClaude, NativeSessionID: converted.ID, NativeSessionPath: converted.Path, WorkingDirectory: directory, ForkThroughTurn: "unknown-turn"}
	files, _ := os.ReadDir(filepath.Dir(converted.Path))
	if _, err := runner.ForkNativeSession(t.Context(), request); err == nil {
		t.Fatal("unknown fork boundary accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	request.ForkThroughTurn = ""
	if _, err := runner.ForkNativeSession(ctx, request); err == nil {
		t.Fatal("cancelled fork accepted")
	}
	after, _ := os.ReadDir(filepath.Dir(converted.Path))
	if len(after) != len(files) {
		t.Fatal("failed fork left a native history file")
	}
}

func writeClaudeForkFixture(t *testing.T, records ...map[string]any) AgentRequest {
	t.Helper()
	home, directory := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	converted, err := writeClaudeCarry(home, directory, []carryItem{{Kind: "user", Text: "Fixture"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range records {
		if record["sessionId"] == nil {
			record["sessionId"] = converted.ID
		}
		record["cwd"] = directory
		if record["timestamp"] == nil {
			record["timestamp"] = "2026-10-28T00:00:00Z"
		}
	}
	if err := os.Truncate(converted.Path, 0); err != nil {
		t.Fatal(err)
	}
	writeTitleRecords(t, converted.Path, records...)
	return AgentRequest{Backend: chatmodel.BackendClaude, NativeSessionID: converted.ID, NativeSessionPath: converted.Path, WorkingDirectory: directory}
}

func readClaudeForkRecords(t *testing.T, path string) []map[string]any {
	t.Helper()
	input, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	var records []map[string]any
	if err := readJSONLines(input, func(line []byte) error {
		var record map[string]any
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.UseNumber()
		if err := decoder.Decode(&record); err != nil {
			return err
		}
		records = append(records, record)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return records
}

func TestClaudeForkPreservesExactNativeNumbers(t *testing.T) {
	request := writeClaudeForkFixture(t,
		map[string]any{"type": "user", "uuid": "input", "message": map[string]any{"content": "Run the tool"}},
		map[string]any{"type": "assistant", "uuid": "call", "parentUuid": "input", "message": map[string]any{"content": []any{map[string]any{
			"type": "tool_use", "id": "native-tool", "name": "BigNumbers", "input": map[string]any{
				"integer": json.Number("9007199254740993"), "negative": json.Number("-9007199254740993"), "decimal": json.Number("1.2300000000000000001"), "exponent": json.Number("1.234567890123456789e+90"),
			},
		}}}},
		map[string]any{"type": "user", "uuid": "result", "parentUuid": "call", "message": map[string]any{"content": []any{map[string]any{
			"type": "tool_result", "tool_use_id": "native-tool", "content": json.Number("18446744073709551615"),
		}}}},
		map[string]any{"type": "assistant", "uuid": "answer", "parentUuid": "result", "message": map[string]any{"content": "Done", "stop_reason": "end_turn"}},
		map[string]any{"type": "data-flow-records", "snapshot": true, "v": 1, "records": []any{map[string]any{"counter": json.Number("9007199254740993")}}},
	)
	before, _ := os.ReadFile(request.NativeSessionPath)
	fork, err := forkClaudeSession(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	records := readClaudeForkRecords(t, fork.Path)
	tool := records[1]["message"].(map[string]any)["content"].([]any)[0].(map[string]any)
	input := tool["input"].(map[string]any)
	for key, want := range map[string]string{"integer": "9007199254740993", "negative": "-9007199254740993", "decimal": "1.2300000000000000001", "exponent": "1.234567890123456789e+90"} {
		if got := input[key]; got != json.Number(want) {
			t.Errorf("native %s changed: %v, want %s", key, got, want)
		}
	}
	result := records[2]["message"].(map[string]any)["content"].([]any)[0].(map[string]any)
	if tool["id"] != "native-tool" || result["tool_use_id"] != "native-tool" || result["content"] != json.Number("18446744073709551615") {
		t.Fatalf("native tool result changed: %+v", result)
	}
	flow := records[4]["records"].([]any)[0].(map[string]any)
	if flow["counter"] != json.Number("9007199254740993") {
		t.Fatalf("metadata number changed: %+v", flow)
	}
	if after, _ := os.ReadFile(request.NativeSessionPath); !bytes.Equal(before, after) {
		t.Fatal("fork modified its source")
	}
}

func TestClaudeForkRemapsMetadataAndExcludesUncopiedReferences(t *testing.T) {
	request := writeClaudeForkFixture(t,
		map[string]any{"type": "user", "uuid": "u1", "promptId": "p1", "message": map[string]any{"content": "First"}},
		map[string]any{"type": "progress", "uuid": "progress", "parentUuid": "u1"},
		map[string]any{"type": "assistant", "uuid": "a1", "parentUuid": "progress", "message": map[string]any{"content": "Answer", "stop_reason": "end_turn"}},
		map[string]any{"type": "user", "uuid": "u2", "promptId": "p2", "parentUuid": "a1", "message": map[string]any{"content": "Later"}},
		map[string]any{"type": "assistant", "uuid": "side", "parentUuid": "a1", "isSidechain": true, "message": map[string]any{"content": "Side answer"}},
		map[string]any{"type": "history-suppression", "cause": "fork_inherit", "vetoedAgainstAccountUuid": "u1", "messageUuids": []any{"u1", "a1", "u2", "side", "progress", "missing"}},
		map[string]any{"type": "content-replacement", "uuid": "replacement-record", "replacements": []any{
			map[string]any{"uuid": "a1", "content": []any{map[string]any{"type": "text", "text": "replacement", "uuid": "u2", "counter": json.Number("9007199254740993")}}},
			map[string]any{"messageUuid": "u1", "content": "First replacement"},
			map[string]any{"messageUuid": "u2", "content": "Later replacement"},
			map[string]any{"uuid": "side", "content": "Side replacement"},
			map[string]any{"uuid": "progress", "content": "Progress replacement"},
			map[string]any{"uuid": "missing", "content": "Missing replacement"},
		}},
	)
	request.ForkThroughTurn = "u1"
	fork, err := forkClaudeSession(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	records := readClaudeForkRecords(t, fork.Path)
	if records[1]["parentUuid"] != fork.InputIDs["u1"] || fork.InputIDs["progress"] != "" || fork.InputIDs["u2"] != "" {
		t.Fatalf("fork retained an uncopied identity or lost progress parent: %+v", fork)
	}
	var suppression, replacement map[string]any
	for _, record := range records {
		switch record["type"] {
		case "history-suppression":
			suppression = record
		case "content-replacement":
			replacement = record
		}
	}
	if suppression == nil || suppression["sessionId"] != fork.ID || suppression["vetoedAgainstAccountUuid"] != "u1" || !slices.Equal(suppression["messageUuids"].([]any), []any{fork.InputIDs["u1"], fork.InputIDs["a1"]}) {
		t.Fatalf("suppression references changed incorrectly: %+v", suppression)
	}
	if replacement == nil || replacement["sessionId"] != fork.ID {
		t.Fatalf("replacement metadata missing: %+v", replacement)
	}
	values := replacement["replacements"].([]any)
	if len(values) != 2 || values[0].(map[string]any)["uuid"] != fork.InputIDs["a1"] || values[1].(map[string]any)["messageUuid"] != fork.InputIDs["u1"] {
		t.Fatalf("uncopied replacement targets survived: %+v", values)
	}
	content := values[0].(map[string]any)["content"].([]any)[0].(map[string]any)
	if content["uuid"] != "u2" || content["counter"] != json.Number("9007199254740993") {
		t.Fatalf("replacement content was rewritten: %+v", content)
	}
}

func TestClaudeForkExcludesLaterPromptPreambleBeforeDelayedReply(t *testing.T) {
	request := writeClaudeForkFixture(t,
		map[string]any{"type": "user", "uuid": "u1", "promptId": "p1", "message": map[string]any{"content": "First"}},
		map[string]any{"type": "assistant", "uuid": "a1", "parentUuid": "u1", "message": map[string]any{"content": "First answer", "stop_reason": "end_turn"}},
		map[string]any{"type": "user", "uuid": "preamble", "parentUuid": "a1", "promptId": "p2", "isMeta": true, "message": map[string]any{"content": "PRIVATE P2 CONTEXT"}},
		map[string]any{"type": "attachment", "uuid": "preamble-attachment", "parentUuid": "preamble", "attachment": map[string]any{"type": "context", "text": "PRIVATE P2 ATTACHMENT"}},
		map[string]any{"type": "user", "uuid": "u2", "parentUuid": "preamble-attachment", "promptId": "p2", "message": map[string]any{"content": "Later prompt"}},
		map[string]any{"type": "assistant", "uuid": "late1", "parentUuid": "a1", "message": map[string]any{"content": "Delayed first reply", "stop_reason": "end_turn"}},
		map[string]any{"type": "assistant", "uuid": "a2", "parentUuid": "u2", "message": map[string]any{"content": "Later answer", "stop_reason": "end_turn"}},
	)
	request.ForkThroughTurn = "u1"
	fork, err := forkClaudeSession(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, record := range readClaudeForkRecords(t, fork.Path) {
		if origin, ok := record["forkedFrom"].(map[string]any); ok {
			ids = append(ids, stringValue(origin["messageUuid"]))
		}
	}
	if !slices.Equal(ids, []string{"u1", "a1", "late1"}) {
		t.Fatalf("later prompt context leaked into earlier fork: %q", ids)
	}
	for _, excluded := range []string{"preamble", "preamble-attachment", "u2", "a2"} {
		if fork.InputIDs[excluded] != "" {
			t.Fatalf("uncopied %s has a fork identity", excluded)
		}
	}
}

func TestClaudeForkPreservesBackgroundContinuationAndExcludesLaterTurns(t *testing.T) {
	body, err := os.ReadFile("testdata/claude-background-history.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(body)), "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}
	request := writeClaudeForkFixture(t, records...)
	request.ForkThroughTurn = "first-input"
	fork, err := forkClaudeSession(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, record := range readClaudeForkRecords(t, fork.Path) {
		if origin, ok := record["forkedFrom"].(map[string]any); ok {
			ids = append(ids, stringValue(origin["messageUuid"]))
		}
	}
	want := []string{
		"first-input", "started", "task-notice", "review-tool", "review-result",
		"agent-notice", "review-progress", "compact-summary", "final-report",
		"last-notice", "last-update",
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("fork through background turn lost or misowned records: got=%q want=%q", ids, want)
	}
	for _, excluded := range []string{"second-input", "second-answer", "third-input", "third-answer", "model-caveat", "model-command", "model-output", "fourth-input", "fourth-answer"} {
		if fork.InputIDs[excluded] != "" {
			t.Fatalf("later record %s leaked into fork", excluded)
		}
	}
}

func TestClaudeForkAcceptsHistoricalStoppedAndUnfinishedTurns(t *testing.T) {
	for _, interrupted := range []bool{false, true} {
		t.Run(fmt.Sprint("interrupted=", interrupted), func(t *testing.T) {
			records := []map[string]any{
				{"type": "user", "uuid": "input", "message": map[string]any{"content": "Stopped request"}},
				{"type": "assistant", "uuid": "call", "parentUuid": "input", "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "pending-tool", "name": "Read", "input": map[string]any{"file_path": "notes"}}}, "stop_reason": "tool_use"}},
			}
			if interrupted {
				records = append(records, map[string]any{"type": "user", "uuid": "interruption", "parentUuid": "call", "message": map[string]any{"content": "[Request interrupted by user]"}})
			}
			request := writeClaudeForkFixture(t, records...)
			for _, through := range []string{"", "input"} {
				request.ForkThroughTurn = through
				fork, err := forkClaudeSession(t.Context(), request)
				if err != nil {
					t.Fatalf("historical turn rejected: %v", err)
				}
				if got := readClaudeForkRecords(t, fork.Path); len(got) != len(records)+1 || fork.InputIDs["call"] == "" {
					t.Fatalf("historical native context lost: %+v", got)
				}
			}
		})
	}
}

// 同步抽样存活堆，区分逐条处理与累积整份正文，不引入监控协程或真实提供方。
type claudeForkHeapContext struct {
	context.Context
	checks int
	peak   uint64
}

func (c *claudeForkHeapContext) Err() error {
	c.checks++
	if c.checks%128 == 0 {
		runtime.GC()
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		c.peak = max(c.peak, stats.HeapAlloc)
	}
	return c.Context.Err()
}

func TestClaudeForkStreamsLargeSession(t *testing.T) {
	request := writeClaudeForkFixture(t, map[string]any{"type": "user", "uuid": "input", "message": map[string]any{"content": "Large history"}})
	file, err := os.OpenFile(request.NativeSessionPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	const count, bodyBytes = 32, 768 << 10
	body := strings.Repeat("x", bodyBytes)
	encoder := json.NewEncoder(file)
	parent := "input"
	for i := range count {
		id := fmt.Sprintf("reply-%d", i)
		if err := encoder.Encode(map[string]any{"type": "assistant", "uuid": id, "parentUuid": parent, "sessionId": request.NativeSessionID, "message": map[string]any{"content": body, "stop_reason": "end_turn"}}); err != nil {
			file.Close()
			t.Fatal(err)
		}
		parent = id
	}
	file.Close()
	runtime.GC()
	var baseline runtime.MemStats
	runtime.ReadMemStats(&baseline)
	ctx := &claudeForkHeapContext{Context: t.Context()}
	fork, err := forkClaudeSession(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if ctx.peak == 0 || ctx.peak > baseline.HeapAlloc+count*bodyBytes/2 {
		t.Fatalf("fork retained session bodies: baseline=%d peak=%d", baseline.HeapAlloc, ctx.peak)
	}
	input, err := os.Open(fork.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	copied := 0
	if err := readJSONLines(input, func(line []byte) error {
		var record struct {
			Type    string `json:"type"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal(line, &record); err != nil {
			return err
		}
		if record.Type == "assistant" {
			copied++
			if len(record.Message.Content) != bodyBytes {
				t.Errorf("large native message truncated: %d", len(record.Message.Content))
			}
		}
		return nil
	}); err != nil || copied != count {
		t.Fatalf("large history copy: %d messages, %v", copied, err)
	}
}

func TestClaudeForkPreservesCompactionAndProvenance(t *testing.T) {
	request := writeClaudeForkFixture(t,
		map[string]any{"type": "user", "uuid": "u1", "promptId": "p1", "message": map[string]any{"content": "Old prompt"}},
		map[string]any{"type": "assistant", "uuid": "a1", "parentUuid": "u1", "requestSessionId": "request-origin", "message": map[string]any{"content": "Old reply", "stop_reason": "end_turn"}},
		map[string]any{"type": "data-flow-records", "snapshot": true, "records": []any{map[string]any{"source": "native-flow"}}},
		map[string]any{"type": "system", "uuid": "compact", "subtype": "compact_boundary", "compactMetadata": map[string]any{
			"preTokens": json.Number("9007199254740993"), "runningTurnSends": []any{"u1"},
			"preservedMessages": map[string]any{"anchorUuid": "summary", "uuids": []any{"u1", "a1", "external"}, "allUuids": []any{"u1", "a1"}},
			"preservedSegment":  map[string]any{"anchorUuid": "summary", "headUuid": "u1", "tailUuid": "a1"},
		}},
		map[string]any{"type": "user", "uuid": "summary", "parentUuid": "compact", "isCompactSummary": true, "message": map[string]any{"content": "Compacted context"}},
		map[string]any{"type": "assistant", "uuid": "answer", "parentUuid": "summary", "forkedFrom": map[string]any{"sessionId": "earliest-origin", "messageUuid": "old-answer"}, "message": map[string]any{"content": "After compaction", "stop_reason": "end_turn"}},
		map[string]any{"type": "attachment", "uuid": "announcement", "parentUuid": "answer", "logicalParentUuid": "a1", "attachment": map[string]any{"type": "deferred_tools_record", "source_uuid": "u1", "nameOnlyAnnouncements": []any{"a1", "external"}}},
		map[string]any{"type": "system", "uuid": "refusal", "parentUuid": "announcement", "subtype": "model_refusal_fallback"},
		map[string]any{"type": "derived-from", "sessions": []any{map[string]any{"type": "claude_code_session", "id": "existing-origin", "via": "fork"}}},
		map[string]any{"type": "data-flow-records", "agentId": "side-agent", "records": []any{map[string]any{"source": "private-side-flow"}}},
	)
	fork, err := forkClaudeSession(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	byOriginal := map[string]map[string]any{}
	var derived map[string]any
	incomplete := 0
	for _, record := range readClaudeForkRecords(t, fork.Path) {
		if origin, ok := record["forkedFrom"].(map[string]any); ok {
			if origin["sessionId"] != request.NativeSessionID {
				t.Fatalf("fork provenance does not identify the immediate source: %+v", origin)
			}
			byOriginal[stringValue(origin["messageUuid"])] = record
		}
		if record["type"] == "derived-from" {
			derived = record
		}
		if record["type"] == "data-flow-incomplete" {
			incomplete++
		}
		if record["agentId"] != nil {
			t.Fatalf("subagent data flow copied: %+v", record)
		}
	}
	compact := byOriginal["compact"]["compactMetadata"].(map[string]any)
	preserved := compact["preservedMessages"].(map[string]any)
	segment := compact["preservedSegment"].(map[string]any)
	if compact["preTokens"] != json.Number("9007199254740993") || compact["runningTurnSends"] != nil || preserved["anchorUuid"] != fork.InputIDs["summary"] || !slices.Equal(preserved["uuids"].([]any), []any{fork.InputIDs["u1"], fork.InputIDs["a1"], "external"}) || segment["headUuid"] != fork.InputIDs["u1"] || segment["tailUuid"] != fork.InputIDs["a1"] {
		t.Fatalf("native compaction semantics changed: %+v", compact)
	}
	attachment := byOriginal["announcement"]["attachment"].(map[string]any)
	if attachment["source_uuid"] != fork.InputIDs["u1"] || !slices.Equal(attachment["nameOnlyAnnouncements"].([]any), []any{fork.InputIDs["a1"]}) || byOriginal["announcement"]["logicalParentUuid"] != fork.InputIDs["a1"] {
		t.Fatalf("attachment references changed incorrectly: %+v", byOriginal["announcement"])
	}
	if byOriginal["a1"]["requestSessionId"] != "request-origin" || byOriginal["answer"]["requestSessionId"] != "earliest-origin" || byOriginal["u1"]["requestSessionId"] != nil || byOriginal["refusal"]["neutralizedByFork"] != true || incomplete != 1 {
		t.Fatalf("request provenance or uncovered compaction lost: %+v, incomplete=%d", byOriginal, incomplete)
	}
	if derived == nil {
		t.Fatal("fork ancestry missing")
	}
	var ancestry []string
	for _, value := range derived["sessions"].([]any) {
		ancestry = append(ancestry, stringValue(value.(map[string]any)["id"]))
	}
	if !slices.Equal(ancestry, []string{"existing-origin", request.NativeSessionID, "request-origin", "earliest-origin"}) {
		t.Fatalf("request ancestry changed: %q", ancestry)
	}
}

func TestClaudeForkExcludedCompactionDoesNotTaintDataFlow(t *testing.T) {
	request := writeClaudeForkFixture(t,
		map[string]any{"type": "user", "uuid": "u1", "message": map[string]any{"content": "First"}},
		map[string]any{"type": "assistant", "uuid": "a1", "parentUuid": "u1", "message": map[string]any{"content": "First answer", "stop_reason": "end_turn"}},
		map[string]any{"type": "data-flow-records", "snapshot": true, "records": []any{}},
		map[string]any{"type": "user", "uuid": "u2", "parentUuid": "a1", "message": map[string]any{"content": "Later"}},
		map[string]any{"type": "system", "uuid": "compact", "parentUuid": "u2", "subtype": "compact_boundary"},
		map[string]any{"type": "assistant", "uuid": "a2", "parentUuid": "u2", "message": map[string]any{"content": "Later answer", "stop_reason": "end_turn"}},
	)
	request.ForkThroughTurn = "u1"
	fork, err := forkClaudeSession(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range readClaudeForkRecords(t, fork.Path) {
		if record["type"] == "data-flow-incomplete" {
			t.Fatalf("excluded future compaction tainted forked data flow: %+v", record)
		}
	}
}

type claudeForkWriteCancelContext struct {
	context.Context
	cancel context.CancelFunc
	source string
}

func (c *claudeForkWriteCancelContext) Err() error {
	entries, _ := os.ReadDir(filepath.Dir(c.source))
	for _, entry := range entries {
		if entry.Name() != filepath.Base(c.source) {
			if info, err := entry.Info(); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
				c.cancel()
			}
		}
	}
	return c.Context.Err()
}

func TestClaudeForkCleansPartialOutputOnCancellation(t *testing.T) {
	request := writeClaudeForkFixture(t,
		map[string]any{"type": "user", "uuid": "input", "message": map[string]any{"content": "First"}},
		map[string]any{"type": "assistant", "uuid": "answer", "parentUuid": "input", "message": map[string]any{"content": "First answer", "stop_reason": "end_turn"}},
	)
	before, _ := os.ReadFile(request.NativeSessionPath)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := forkClaudeSession(&claudeForkWriteCancelContext{Context: ctx, cancel: cancel, source: request.NativeSessionPath}, request); !errors.Is(err, context.Canceled) {
		t.Fatalf("partial write did not honor cancellation: %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(request.NativeSessionPath))
	if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(request.NativeSessionPath) {
		t.Fatalf("partial native output survived: %v, %v", entries, err)
	}
	if after, _ := os.ReadFile(request.NativeSessionPath); !bytes.Equal(before, after) {
		t.Fatal("cancelled fork modified its source")
	}
}

func TestClaudeForkSDKContextParity(t *testing.T) {
	sdk := os.Getenv("SPOOL_CLAUDE_SDK_MJS")
	if sdk == "" {
		t.Skip("set SPOOL_CLAUDE_SDK_MJS to compare native fork contexts")
	}
	home, directory := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	converted, err := writeClaudeCarry(home, directory, []carryItem{
		{Kind: "user", Text: "Before tools"},
		{Kind: "call", Shell: "cat notes.txt", Result: "Native tool result", Done: true},
		{Kind: "assistant", Text: "First answer"},
		{Kind: "user", Text: "Later prompt"}, {Kind: "assistant", Text: "Later answer"},
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	index, err := IndexSessionTurns(chatmodel.BackendClaude, converted.Path, 0)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(converted.Path)
	var boundary string
	for _, line := range bytes.Split(raw[:index[0].End], []byte("\n")) {
		var record map[string]any
		if json.Unmarshal(line, &record) == nil && record["type"] == "assistant" {
			boundary = stringValue(record["uuid"])
		}
	}
	for _, through := range []string{"", index[0].ID} {
		fork, err := newTestRunner(t).ForkNativeSession(t.Context(), AgentRequest{Backend: chatmodel.BackendClaude, NativeSessionID: converted.ID, NativeSessionPath: converted.Path, WorkingDirectory: directory, ForkThroughTurn: through})
		if err != nil {
			t.Fatal(err)
		}
		message := ""
		if through != "" {
			message = boundary
		}
		output, err := exec.CommandContext(t.Context(), "bun", "../../tools/claude-session-fork-oracle.mjs", sdk, converted.ID, fork.ID, directory, message).CombinedOutput()
		if err != nil {
			t.Fatalf("SDK fork parity: %v %s", err, strings.TrimSpace(string(output)))
		}
	}
}

func TestClaudeForkSDKCompactionParity(t *testing.T) {
	sdk := os.Getenv("SPOOL_CLAUDE_SDK_MJS")
	if sdk == "" {
		t.Skip("set SPOOL_CLAUDE_SDK_MJS to compare native compaction forks")
	}
	home, directory := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	converted, err := writeClaudeCarry(home, directory, []carryItem{{Kind: "user", Text: "Old prompt"}, {Kind: "assistant", Text: "Old reply"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(converted.Path)
	var preserved []any
	for _, line := range bytes.Split(body, []byte("\n")) {
		var record map[string]any
		if json.Unmarshal(line, &record) == nil && record["uuid"] != nil {
			preserved = append(preserved, record["uuid"])
		}
	}
	boundary, summary, reply := "55555555-5555-4555-8555-555555555555", "66666666-6666-4666-8666-666666666666", "77777777-7777-4777-8777-777777777777"
	file, err := os.OpenFile(converted.Path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []map[string]any{
		{"type": "system", "uuid": boundary, "parentUuid": nil, "subtype": "compact_boundary", "compactMetadata": map[string]any{"trigger": "auto", "preTokens": 100, "preservedMessages": map[string]any{"anchorUuid": summary, "uuids": preserved, "allUuids": preserved}}},
		{"type": "user", "uuid": summary, "parentUuid": boundary, "isCompactSummary": true, "message": map[string]any{"role": "user", "content": "Compact summary"}},
		{"type": "assistant", "uuid": reply, "parentUuid": summary, "message": map[string]any{"role": "assistant", "model": "claude-test", "content": []any{map[string]any{"type": "text", "text": "After compaction"}}, "stop_reason": "end_turn"}},
	} {
		record["sessionId"], record["timestamp"] = converted.ID, time.Now().UTC().Format(time.RFC3339Nano)
		if err := json.NewEncoder(file).Encode(record); err != nil {
			file.Close()
			t.Fatal(err)
		}
	}
	file.Close()
	index, err := IndexSessionTurns(chatmodel.BackendClaude, converted.Path, 0)
	if err != nil || len(index) == 0 {
		t.Fatal("compaction history missing", err)
	}
	fork, err := newTestRunner(t).ForkNativeSession(t.Context(), AgentRequest{Backend: chatmodel.BackendClaude, NativeSessionID: converted.ID, NativeSessionPath: converted.Path, WorkingDirectory: directory, ForkThroughTurn: index[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	if output, err := exec.CommandContext(t.Context(), "bun", "../../tools/claude-session-fork-oracle.mjs", sdk, converted.ID, fork.ID, directory, reply).CombinedOutput(); err != nil {
		t.Fatalf("SDK compaction fork parity: %v %s", err, output)
	}
}
