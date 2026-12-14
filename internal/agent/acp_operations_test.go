package agent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	chatmodel "spool/internal/model"
)

// Protocol-only helper in an owned test process. Business admission and history
// handling remain the production runner/SDK, not a duplicate fixture policy.
func TestACPOperationsAgentHelper(t *testing.T) {
	if os.Getenv("SPOOL_TEST_ACP_OPERATIONS_HELPER") != "1" {
		return
	}
	log, err := os.OpenFile(filepath.Join(os.Getenv("HOME"), "operations.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(2)
	}
	defer log.Close()
	encoder := json.NewEncoder(os.Stdout)
	response := func(id json.RawMessage, result any) {
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	}
	update := func(value any) {
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "root:/opaque", "update": value}})
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil {
			os.Exit(3)
		}
		_, _ = log.Write(append(append([]byte(nil), scanner.Bytes()...), '\n'))
		switch request.Method {
		case "initialize":
			response(request.ID, map[string]any{"protocolVersion": 1, "agentInfo": map[string]any{"name": "agy-fixture", "version": os.Getenv("SPOOL_TEST_ACP_AGENT_VERSION")}, "agentCapabilities": map[string]any{"loadSession": true, "sessionCapabilities": map[string]any{"title": map[string]any{}, "fork": map[string]any{}}}, "authMethods": []any{}})
		case "session/new":
			response(request.ID, map[string]any{"sessionId": "root:/opaque", "configOptions": []any{}})
		case "session/load":
			update(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "replayed", "content": map[string]any{"type": "text", "text": "private parent history"}})
			response(request.ID, map[string]any{"configOptions": []any{}})
		case "session/set_title":
			response(request.ID, map[string]any{"title": "Normalized title"})
		case "session/fork":
			response(request.ID, map[string]any{"sessionId": "fork:/new opaque", "configOptions": []any{}})
		default:
			_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32601, "message": "unexpected fixture operation"}})
		}
	}
	os.Exit(0)
}

func acpOperationsFixture(t *testing.T, env ...string) (AgentRequest, ACPProfile) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	profile := AntigravityProfile(binary)
	profile.Args = []string{"-test.run=^TestACPOperationsAgentHelper$"}
	profile.Env = append([]string{"HOME=" + directory, "SPOOL_TEST_ACP_OPERATIONS_HELPER=1", "GORACE=" + os.Getenv("GORACE") + " atexit_sleep_ms=0"}, env...)
	return AgentRequest{ChatID: chatmodel.NewID(), Backend: profile.Backend, WorkingDirectory: directory}, profile
}

func operationsMethods(t *testing.T, request AgentRequest) []string {
	t.Helper()
	file, err := os.Open(filepath.Join(request.WorkingDirectory, "operations.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	methods := []string{}
	for scanner.Scan() {
		var frame struct{ Method string }
		if err = json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			t.Fatal(err)
		}
		methods = append(methods, frame.Method)
	}
	return methods
}

func TestACPOperationsRenameAndFullForkWithoutPrompt(t *testing.T) {
	request, profile := acpOperationsFixture(t)
	runner := acpTestRunner(t, profile)
	state, err := runner.RenameACP(t.Context(), request, "requested")
	if err != nil || state == nil || state.Title == nil || *state.Title != "Normalized title" {
		t.Fatal(state, err)
	}
	request.NativeSessionID = state.SessionID
	if _, err = runner.ForkACP(t.Context(), request); !errors.Is(err, ErrACPOperationConflict) {
		t.Fatal("fork replaced a live parent", err)
	}
	if err = NewRunner(NewCLIRunner(), runner).StopAndWait(t.Context(), request.ChatID); err != nil {
		t.Fatal(err)
	}
	fork, err := runner.ForkACP(t.Context(), request)
	if err != nil || fork.ID != "fork:/new opaque" || fork.Path != "" {
		t.Fatal(fork, err)
	}
	if got := operationsMethods(t, request); !reflect.DeepEqual(got, []string{"initialize", "session/new", "session/set_title", "initialize", "session/load", "session/fork"}) {
		t.Fatal("operation submitted input or used parent connection", got)
	}
	if _, err = runner.existingProcess(request.ChatID); err == nil {
		t.Fatal("fork left a parallel owned session alive")
	}
	request.TurnID = "middle-turn"
	if _, err = runner.ForkACP(t.Context(), request); err == nil {
		t.Fatal("middle-turn fork accepted")
	}
}

func TestACPOperationsAntigravityAIRReplyForkVersionAndWire(t *testing.T) {
	for _, version := range []string{"1.5.28", "1.5.30", "1.5.27", "", "unknown", "1.5.28-beta.1"} {
		t.Run(version, func(t *testing.T) {
			request, profile := acpOperationsFixture(t, "SPOOL_TEST_ACP_AGENT_VERSION="+version)
			request.NativeSessionID, request.ForkThroughTurn = "root:/opaque", "step-13"
			runner := acpTestRunner(t, profile)
			fork, err := runner.ForkACP(t.Context(), request)
			supported := version == "1.5.28" || version == "1.5.30"
			if supported && (err != nil || fork.ID == "") {
				t.Fatal(fork, err)
			}
			if !supported && !errors.Is(err, ErrACPReplyForkUnavailable) {
				t.Fatal("unsafe version accepted", err)
			}
			data, err := os.ReadFile(filepath.Join(request.WorkingDirectory, "operations.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, line := range bytes.Split(data, []byte("\n")) {
				var frame struct {
					Method string
					Params map[string]json.RawMessage
				}
				if json.Unmarshal(line, &frame) != nil || frame.Method != "session/fork" {
					continue
				}
				found = true
				var got any
				if json.Unmarshal(frame.Params["_meta"], &got) != nil {
					t.Fatal("missing AIR fork anchor")
				}
				want := map[string]any{"jetbrains": map[string]any{"air": map[string]any{"fork": map[string]any{"version": float64(1), "messageId": "step-13"}}}}
				if !reflect.DeepEqual(got, want) {
					t.Fatal(got)
				}
				if len(frame.Params["cursorId"]) != 0 {
					t.Fatal("AIR anchor was treated as a cursor")
				}
			}
			if found != supported {
				t.Fatal("version gate did not guard remote fork", found)
			}
			if !supported {
				request.ForkThroughTurn = ""
				if _, err := runner.ForkACP(t.Context(), request); err != nil {
					t.Fatal("tail fork requires no version", err)
				}
			}
		})
	}
}
