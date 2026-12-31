package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func workCheckFixture(t *testing.T) (federationCodeModeFixture, agentWorkCandidate, agentWorkCheckInput) {
	t.Helper()
	m, _, ref, directory := workCandidateFixture(t)
	writeSessionFile(t, directory, "artifact.txt", "Artifact")
	candidate := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"artifact.txt"}})
	code := 0
	setWorkCheckParts(t, m, []chatmodel.Part{
		{ID: "native-check", Kind: "tool_use", Role: "assistant", Name: "shell", Text: "make test", Native: &chatmodel.ToolNative{Status: chatmodel.ToolCompleted, ExitCode: &code}},
		{ID: "native-check", Kind: "tool_result", Role: "tool", Text: "Private native output: PASS", Native: &chatmodel.ToolNative{Status: chatmodel.ToolCompleted}},
	})
	var page struct{ Items []workCheckTool }
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "check_tools", map[string]any{"candidate_id": candidate.ID}).data(t), &page); err != nil || len(page.Items) != 1 {
		t.Fatalf("exact live native output was not discoverable: %+v (%v)", page, err)
	}
	return m, candidate, agentWorkCheckInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), ToolRef: page.Items[0].Ref, ToolVersion: page.Items[0].Version}
}

func setWorkCheckParts(t *testing.T, m federationCodeModeFixture, parts []chatmodel.Part) {
	t.Helper()
	m.a.liveMu.Lock()
	turn := m.a.live[m.origin]
	turn.Parts = append([]chatmodel.Part(nil), parts...)
	m.a.live[m.origin] = turn
	m.a.liveMu.Unlock()
	if err := m.a.store.SaveRunningTurn(m.origin, turn); err != nil {
		t.Fatal(err)
	}
}

func workCheckRPC(t *testing.T, m federationCodeModeFixture, code string) federationCodeModeResponse {
	t.Helper()
	response := m.rpc(t.Context(), m.config.Token, "tools/call", map[string]any{"name": "execute", "arguments": map[string]string{"code": code}})
	var out federationCodeModeResponse
	if err := json.Unmarshal(response.Body.Bytes(), &out); err != nil || len(out.Result.Content) != 1 {
		t.Fatalf("check RPC: %s (%v)", response.Body, err)
	}
	return out
}

func checkReadCount(t *testing.T, m federationCodeModeFixture) int {
	t.Helper()
	var count int
	if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_check_reads`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestWorkCheckOnlyCompleteSuccessfulReturnCreatesReceipt(t *testing.T) {
	t.Parallel()
	m, candidate, in := workCheckFixture(t)
	args, _ := json.Marshal(in)
	call := fmt.Sprintf(`await api.call("work.read_check", %s)`, args)
	for _, script := range []string{
		`const read = ` + call + `; return {check_read_id: read.check_read_id};`,
		`const read = ` + call + `; return JSON.stringify(read);`,
		`const read = ` + call + `; delete read.output; return read;`,
		`const read = ` + call + `; read.output = read.output.slice(0, 8); return read;`,
		call + `; return {discarded: true};`,
	} {
		workCheckRPC(t, m, script).data(t)
		if checkReadCount(t, m) != 0 {
			t.Fatalf("partial/internal return created a receipt: %s", script)
		}
	}
	for _, script := range []string{
		call + `; throw new Error("after read");`,
		`const read = ` + call + `; return {read, invalid: 1n};`,
		`const read = ` + call + `; return {read, tooLarge: "x".repeat(600000)};`,
	} {
		if !workCheckRPC(t, m, script).Result.IsError || checkReadCount(t, m) != 0 {
			t.Fatal("failed/oversized result recorded a receipt")
		}
	}
	var returned struct{ Read agentWorkCheckRead }
	if err := json.Unmarshal(workCheckRPC(t, m, `return {read: `+call+`};`).data(t), &returned); err != nil {
		t.Fatal(err)
	}
	read := returned.Read
	if read.Source != "agent_observed" || read.ReadState != "delivered" || read.ReadAt == 0 || read.ReadBy != m.identity.User.ID || read.ReadTurn != m.turn ||
		read.ReadAgent != chatmodel.BackendCodex || read.SourceAgent != chatmodel.BackendCodex || read.SourceChat != m.origin || read.Request != in ||
		read.Verification != "unverified" || read.Reason != "candidate_check_binding_unverified" || read.Status != "completed" || read.ExitCode == nil || *read.ExitCode != 0 || !strings.Contains(read.Output, "Private native output") {
		t.Fatalf("complete return lost real read identity or invented verification: %+v", read)
	}
	if checkReadCount(t, m) != 1 {
		t.Fatal("complete return did not persist exactly one receipt")
	}
	var stored string
	if err := m.a.store.db.QueryRow(`SELECT body FROM agent_work_check_reads WHERE check_read_id=?`, read.ID).Scan(&stored); err != nil || strings.Contains(stored, "Private native output") || strings.Contains(stored, "make test") {
		t.Fatalf("read receipt archived raw native history: %s (%v)", stored, err)
	}
	var retry agentWorkCheckRead
	if err := json.Unmarshal(workCheckRPC(t, m, `return `+call+`;`).data(t), &retry); err != nil || retry.ID != read.ID || retry.ReadAt != read.ReadAt || checkReadCount(t, m) != 1 {
		t.Fatalf("retry rewrote first delivery: %+v (%v)", retry, err)
	}
	// 读取持久收据不依赖原生输出仍存在。
	setWorkCheckParts(t, m, nil)
	var page struct{ Items []agentWorkCheckRead }
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "check_reads", map[string]any{"candidate_id": candidate.ID}).data(t), &page); err != nil || len(page.Items) != 1 || page.Items[0].ID != read.ID || page.Items[0].Output != "" || page.Items[0].ToolName != "" {
		t.Fatalf("historical receipt required native history or exposed output: %+v (%v)", page, err)
	}
}

func TestWorkCheckRejectsIncompleteAmbiguousAndStaleNativeFacts(t *testing.T) {
	t.Parallel()
	m, candidate, original := workCheckFixture(t)
	for _, parts := range [][]chatmodel.Part{
		{{ID: "native-check", Kind: "tool_result", Role: "user", Text: "PASS", Native: &chatmodel.ToolNative{Status: "completed"}}},
		{{ID: "native-check", Kind: "tool_result", Role: "tool", Text: "PASS"}},
		{{ID: "native-check", Kind: "tool_result", Role: "tool", Text: "PASS", Native: &chatmodel.ToolNative{Status: "running"}}},
		{{ID: "native-check", Kind: "tool_result", Role: "tool", Text: "PASS", Cut: 1, Native: &chatmodel.ToolNative{Status: "completed"}}},
		{{ID: "native-check", Kind: "tool_result", Role: "tool", Text: "[ACP terminal output is unavailable]", Native: &chatmodel.ToolNative{Status: "completed", OutputIncomplete: true}}},
		{{ID: "native-check", Kind: "tool_result", Role: "tool", Text: strings.Repeat("x", (32<<10)+1), Native: &chatmodel.ToolNative{Status: "completed"}}},
		{{ID: "native-check", Kind: "tool_result", Role: "tool", Text: "PASS", Images: []string{"image"}, Native: &chatmodel.ToolNative{Status: "completed"}}},
		{{ID: "native-check", Kind: "tool_result", Role: "tool", Text: "PASS", Native: &chatmodel.ToolNative{Status: "completed"}}, {ID: "native-check", Kind: "tool_result", Role: "tool", Text: "FAIL", Native: &chatmodel.ToolNative{Status: "failed"}}},
	} {
		setWorkCheckParts(t, m, parts)
		if !remoteWorkCall(t, m.a, m.config, "read_check", original).Result.IsError || checkReadCount(t, m) != 0 {
			t.Fatal("untrusted, incomplete or ambiguous result was read")
		}
	}
	// 文本完全相同而原生退出码变化时，UI 文本版本不会变，证据指纹必须改变。
	failed := 1
	setWorkCheckParts(t, m, []chatmodel.Part{
		{ID: "native-check", Kind: "tool_use", Role: "assistant", Name: "shell", Text: "make test", Native: &chatmodel.ToolNative{Status: "completed", ExitCode: &failed}},
		{ID: "native-check", Kind: "tool_result", Role: "tool", Text: "Private native output: PASS", Native: &chatmodel.ToolNative{Status: "completed"}},
	})
	if !remoteWorkCall(t, m.a, m.config, "read_check", original).Result.IsError {
		t.Fatal("text-only version accepted changed structured facts")
	}
	var tools struct{ Items []workCheckTool }
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "check_tools", map[string]any{"candidate_id": candidate.ID}).data(t), &tools); err != nil || len(tools.Items) != 1 || tools.Items[0].Version == original.ToolVersion {
		t.Fatalf("native metadata was not fingerprinted: %+v (%v)", tools, err)
	}
	original.ToolVersion = tools.Items[0].Version
	var read agentWorkCheckRead
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "read_check", original).data(t), &read); err != nil || read.ExitCode == nil || *read.ExitCode != 1 || read.Verification != "unverified" {
		t.Fatalf("reported nonzero exit was hidden: %+v (%v)", read, err)
	}
	in := original
	in.ToolRef = "other-ref"
	if !remoteWorkCall(t, m.a, m.config, "read_check", in).Result.IsError {
		t.Fatal("request reuse changed source")
	}
	for _, field := range []string{"source", "reported_status", "reported_exit_code", "read_at", "source_chat"} {
		args := map[string]any{"candidate_id": original.CandidateID, "request_id": chatmodel.NewID(), "tool_ref": original.ToolRef, "tool_version": original.ToolVersion, field: "host_verified"}
		if !remoteWorkCall(t, m.a, m.config, "read_check", args).Result.IsError {
			t.Fatalf("caller forged native receipt field %s", field)
		}
	}
}

func TestWorkCheckAcceptsNativeRunningToTerminalResults(t *testing.T) {
	t.Parallel()
	m, candidate, _ := workCheckFixture(t)
	for _, test := range []struct {
		call, result string
		incomplete   bool
		want         int
	}{
		{chatmodel.ToolRunning, chatmodel.ToolCompleted, false, 1},
		{chatmodel.ToolRunning, chatmodel.ToolFailed, false, 1},
		{chatmodel.ToolCompleted, chatmodel.ToolFailed, false, 0},
		{chatmodel.ToolFailed, chatmodel.ToolCompleted, false, 0},
		{chatmodel.ToolDeclined, chatmodel.ToolCompleted, false, 0},
		{chatmodel.ToolRunning, chatmodel.ToolRunning, false, 0},
		{chatmodel.ToolRunning, chatmodel.ToolCompleted, true, 0},
	} {
		t.Run(test.call+"_"+test.result+fmt.Sprint(test.incomplete), func(t *testing.T) {
			setWorkCheckParts(t, m, []chatmodel.Part{
				{ID: "dsh-check", Kind: "tool_use", Role: "assistant", Name: "shell", Text: "make test", Native: &chatmodel.ToolNative{Status: test.call}},
				{ID: "dsh-check", Kind: "tool_result", Role: "tool", Text: "Native result", Native: &chatmodel.ToolNative{Status: test.result, OutputIncomplete: test.incomplete}},
			})
			var page struct{ Items []workCheckTool }
			if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "check_tools", map[string]any{"candidate_id": candidate.ID}).data(t), &page); err != nil || len(page.Items) != test.want {
				t.Fatalf("native transition: %+v (%v)", page, err)
			}
			if test.want != 0 {
				var read agentWorkCheckRead
				tool := page.Items[0]
				in := agentWorkCheckInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), ToolRef: tool.Ref, ToolVersion: tool.Version}
				if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "read_check", in).data(t), &read); err != nil || read.Status != test.result || read.Output != "Native result" || read.Source != "agent_observed" {
					t.Fatalf("terminal provider facts were not delivered: %+v (%v)", read, err)
				}
			}
		})
	}
}

func TestWorkCheckNativeMappingSurvivesRuntimeExpiryAndRestart(t *testing.T) {
	t.Parallel()
	m, candidate, _ := workCheckFixture(t)
	const session = "check-native-session"
	path := writeSessionFile(t, t.TempDir(), "rollout.jsonl", "{}\n")
	reader := &responseHistory{turns: []agent.CodexHistoryTurn{
		{ID: "first-check", RootID: "check-root", Status: chatmodel.StatusCompleted, Parts: []chatmodel.Part{
			{ID: "reused-check", Role: "assistant", Kind: "tool_use", Name: "shell", Native: &chatmodel.ToolNative{Status: chatmodel.ToolRunning}},
			{ID: "reused-check", Role: "tool", Kind: "tool_result", Text: "First result", Native: &chatmodel.ToolNative{Status: chatmodel.ToolCompleted}},
		}},
		{ID: "continued-check", RootID: "check-root", Status: chatmodel.StatusCompleted, Parts: []chatmodel.Part{
			{ID: "reused-check", Role: "assistant", Kind: "tool_use", Name: "shell", Native: &chatmodel.ToolNative{Status: chatmodel.ToolRunning}},
			{ID: "reused-check", Role: "tool", Kind: "tool_result", Text: "Continuation failure", Native: &chatmodel.ToolNative{Status: chatmodel.ToolFailed}},
		}},
		{ID: "check-root", RootID: "check-root", Status: chatmodel.StatusCompleted},
	}}
	if err := m.a.store.SetNativeSessionPath(m.origin, session, path); err != nil {
		t.Fatal(err)
	}
	m.a.store.codexHistory.reader = reader
	if err := m.a.store.FinishTurn(m.origin, m.turn, agent.AgentResult{SessionID: session, TurnID: "first-check"}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	m.release()
	// No completed/live overlay may rewrite history-* into the original application ID.
	m.a.liveMu.Lock()
	delete(m.a.live, m.origin)
	delete(m.a.completed, m.origin)
	m.a.liveMu.Unlock()
	m.a.store.runtimeMu.Lock()
	delete(m.a.store.runtimeTurns, m.origin)
	m.a.store.runtimeMu.Unlock()
	m = newFederationCodeModeFixture(t, m.remoteFixture)
	for _, restart := range []bool{false, true} {
		if restart {
			root := m.a.store.Root()
			if err := m.a.store.FinishTurn(m.origin, m.turn, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
				t.Fatal(err)
			}
			m.release()
			if err := m.a.Close(); err != nil {
				t.Fatal(err)
			}
			if err := m.a.store.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := OpenStore(root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = reopened.Close() })
			reopened.codexHistory.reader = reader
			app := NewApp(reopened, nil, "", "")
			t.Cleanup(func() { _ = app.Close() })
			m = newFederationCodeModeFixture(t, remoteFixture{a: app, identity: m.identity, project: m.project, origin: m.origin})
		}
		metadata, _ := m.a.store.getSession(m.origin)
		native, err := m.a.store.readHistoryContext(t.Context(), metadata)
		if err != nil {
			t.Fatal(err)
		}
		current, _ := m.a.store.runtimeTurn(m.origin)
		m.a.seedLiveTurn(native, current)
		var page struct{ Items []workCheckTool }
		if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "check_tools", map[string]any{"candidate_id": candidate.ID}).data(t), &page); err != nil || len(page.Items) != 2 || page.Items[0].NativeTurn == page.Items[1].NativeTurn {
			t.Fatalf("durable grouped native mapping (restart=%t): %+v (%v)", restart, page, err)
		}
		for _, tool := range page.Items {
			var read agentWorkCheckRead
			in := agentWorkCheckInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), ToolRef: tool.Ref, ToolVersion: tool.Version}
			if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "read_check", in).data(t), &read); err != nil || read.SourceTurn != tool.NativeTurn || read.Execution.TurnID != candidate.Request.Execution.TurnID || read.Output == "" {
				t.Fatalf("exact application/native ownership (restart=%t): %+v (%v)", restart, read, err)
			}
		}
		chat, ok := m.a.store.Get(m.origin)
		if !ok || len(chat.Turns) == 0 || chat.Turns[0].ID != historyTurnID(m.origin, "check-root") {
			t.Fatalf("inspection changed global history IDs: %+v", chat.Turns)
		}
		if restart {
			if _, err := m.a.store.db.Exec(`UPDATE turn_actors SET native_session_id=?,native_turn_id='continued-check' WHERE session_id=? AND turn_id=?`, session, m.origin, m.turn); err != nil {
				t.Fatal(err)
			}
			if !remoteWorkCall(t, m.a, m.config, "check_tools", map[string]any{"candidate_id": candidate.ID}).Result.IsError {
				t.Fatal("different applications sharing grouped native aliases were not rejected")
			}
		}
	}
}

func TestWorkCheckRejectsAmbiguousOrWrongNativeMapping(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"session", "duplicate_actor", "duplicate_turn"} {
		t.Run(change, func(t *testing.T) {
			m, candidate, _ := workCheckFixture(t)
			m.a.liveMu.Lock()
			turn := m.a.live[m.origin]
			turn.NativeTurnID = "check-native"
			m.a.live[m.origin] = turn
			m.a.liveMu.Unlock()
			if err := m.a.store.SaveRunningTurn(m.origin, turn); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "session":
				_, err := m.a.store.db.Exec(`UPDATE turn_actors SET native_session_id='wrong-session' WHERE session_id=? AND turn_id=?`, m.origin, m.turn)
				if err != nil {
					t.Fatal(err)
				}
			case "duplicate_actor":
				_, err := m.a.store.db.Exec(`INSERT INTO turn_actors(session_id,turn_id,user_id,native_turn_id,started_at) VALUES(?,?,?,?,?)`, m.origin, chatmodel.NewID(), m.identity.User.ID, "check-native", time.Now().UnixMilli())
				if err != nil {
					t.Fatal(err)
				}
			case "duplicate_turn":
				m.a.liveMu.Lock()
				m.a.liveTurns[m.origin] = []chatmodel.Turn{{ID: historyTurnID(m.origin, "check-native"), NativeTurnID: "check-native"}}
				m.a.liveMu.Unlock()
			}
			if !remoteWorkCall(t, m.a, m.config, "check_tools", map[string]any{"candidate_id": candidate.ID}).Result.IsError || checkReadCount(t, m) != 0 {
				t.Fatal("ambiguous or wrong-session mapping exposed native checks")
			}
		})
	}
}

func draftWorkCheck(t *testing.T, m federationCodeModeFixture, in agentWorkCheckInput) (context.Context, agentMCPGrant, *agentWorkCheckDelivery, agentWorkCheckRead) {
	t.Helper()
	m.a.agentMCP.mu.Lock()
	grant := *m.a.agentMCP.grants[tokenHash(m.config.Token)]
	m.a.agentMCP.mu.Unlock()
	delivery := &agentWorkCheckDelivery{}
	ctx := context.WithValue(t.Context(), agentWorkCheckDeliveryKey{}, delivery)
	args, _ := json.Marshal(in)
	value, err := m.a.callCodeModeCapability(ctx, grant, "work.read_check", args)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, grant, delivery, value.(agentWorkCheckRead)
}

func TestWorkCheckDeliveryRevalidatesScopeAndAllReadsAtomically(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"metadata", "session", "native_binding", "revision", "membership", "grant", "batch"} {
		t.Run(change, func(t *testing.T) {
			m, candidate, in := workCheckFixture(t)
			ctx, grant, delivery, read := draftWorkCheck(t, m, in)
			body, _ := json.Marshal(read)
			switch change {
			case "metadata":
				setWorkCheckParts(t, m, []chatmodel.Part{{ID: "native-check", Kind: "tool_result", Role: "tool", Text: "Private native output: PASS", Native: &chatmodel.ToolNative{Status: "failed"}}})
			case "session":
				if _, err := m.a.store.db.Exec(`UPDATE sessions SET native_session_id='changed-native-session' WHERE id=?`, m.origin); err != nil {
					t.Fatal(err)
				}
			case "native_binding":
				if _, err := m.a.store.db.Exec(`UPDATE turn_actors SET native_turn_id='changed-native-turn' WHERE session_id=? AND turn_id=?`, m.origin, m.turn); err != nil {
					t.Fatal(err)
				}
			case "revision":
				remoteWorkCall(t, m.a, m.config, "save_spec", map[string]any{"work_id": candidate.WorkID, "revision": candidate.SpecRevision, "goal": "New", "scope": "New", "acceptance": "New"}).data(t)
			case "membership":
				if _, err := m.a.store.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, m.project, m.identity.User.ID); err != nil {
					t.Fatal(err)
				}
			case "grant":
				m.release()
			case "batch":
				other := read
				other.ID, other.Request.RequestID, other.Fingerprint = chatmodel.NewID(), chatmodel.NewID(), strings.Repeat("0", 64)
				delivery.observe("work.read_check", other)
				body, _ = json.Marshal([]agentWorkCheckRead{read, other})
			}
			if _, err := delivery.delivered(ctx, m.a, grant, body); err == nil || checkReadCount(t, m) != 0 {
				t.Fatal("invalidated or partially valid return created a receipt")
			}
		})
	}
}

func TestWorkCheckUsesTheOwnedWorkerNativeSource(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	m := newLocalDelegationCapabilityFixture(t, runner)
	var spec agentWorkSpec
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_spec", map[string]any{"goal": "Review", "scope": "Artifacts", "acceptance": "Explain checks", "input_excerpt": "Review the remote project"}).data(t), &spec); err != nil {
		t.Fatal(err)
	}
	var item agentWorkItem
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_item", map[string]any{"work_id": spec.WorkID, "spec_revision": spec.Revision, "deliverable": "Review", "required": true, "agent": "codex"}).data(t), &item); err != nil {
		t.Fatal(err)
	}
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{"server": "local", "project": m.project, "agent": "codex", "message": "Review artifact", "request_id": chatmodel.NewID(), "work": item.agentWorkAssignmentRef}, allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	var request agent.AgentRequest
	select {
	case request = <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("Worker did not start")
	}
	writeSessionFile(t, request.WorkingDirectory, "artifact.txt", "Worker artifact")
	ref := agentWorkExecutionRef{Server: "local", TaskID: task.ID, TurnID: task.TurnID}
	candidate := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"artifact.txt"}})
	failed := 2
	worker := m
	worker.origin = task.Conversation
	setWorkCheckParts(t, worker, []chatmodel.Part{{ID: "same-tool-id", Kind: "tool_result", Role: "tool", Text: "Worker failure", Native: &chatmodel.ToolNative{Status: "failed", ExitCode: &failed}}})
	setWorkCheckParts(t, m, []chatmodel.Part{{ID: "same-tool-id", Kind: "tool_result", Role: "tool", Text: "Parent success", Native: &chatmodel.ToolNative{Status: "completed"}}})
	var tools struct{ Items []workCheckTool }
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "check_tools", map[string]any{"candidate_id": candidate.ID}).data(t), &tools); err != nil || len(tools.Items) != 1 {
		t.Fatalf("Worker native tools: %+v (%v)", tools, err)
	}
	in := agentWorkCheckInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), ToolRef: tools.Items[0].Ref, ToolVersion: tools.Items[0].Version}
	var read agentWorkCheckRead
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "read_check", in).data(t), &read); err != nil || read.SourceChat != task.Conversation || read.Output != "Worker failure" || read.Status != "failed" || read.ExitCode == nil || *read.ExitCode != 2 || read.Execution != ref || read.Source != "agent_observed" {
		t.Fatalf("wrong native execution or failure facts: %+v (%v)", read, err)
	}
	if !remoteWorkCall(t, m.a, request.MCP, "read_check", in).Result.IsError || !remoteWorkCall(t, m.a, request.MCP, "check_reads", map[string]any{"candidate_id": candidate.ID}).Result.IsError {
		t.Fatal("Worker gained parent native evidence authority")
	}
	remoteWorkCall(t, m.a, m.config, "bind_parent", item.agentWorkAssignmentRef).data(t)
	parentCandidate := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: agentWorkExecutionRef{Server: "local", TurnID: m.turn, ItemID: item.ItemID}, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"artifact.txt"}})
	in.CandidateID, in.RequestID = parentCandidate.ID, chatmodel.NewID()
	if !remoteWorkCall(t, m.a, m.config, "read_check", in).Result.IsError {
		t.Fatal("Worker's source reference attached to the parent's candidate")
	}
	if _, err := m.a.store.db.Exec(`UPDATE projects SET archived=1 WHERE id=?`, m.project); err != nil {
		t.Fatal(err)
	}
	if !remoteWorkCall(t, m.a, m.config, "check_reads", map[string]any{"candidate_id": candidate.ID}).Result.IsError || checkReadCount(t, m) != 1 {
		t.Fatal("archived project exposed or deleted receipt history")
	}
}

func TestWorkCheckReceiptLimitAndCleanRestart(t *testing.T) {
	t.Parallel()
	m, candidate, in := workCheckFixture(t)
	var first agentWorkCheckRead
	for i := range 32 {
		in.RequestID = chatmodel.NewID()
		var read agentWorkCheckRead
		if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "read_check", in).data(t), &read); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = read
		}
	}
	in.RequestID = chatmodel.NewID()
	if !remoteWorkCall(t, m.a, m.config, "read_check", in).Result.IsError || checkReadCount(t, m) != 32 {
		t.Fatal("receipt limit allowed partial or excess records")
	}
	var retry agentWorkCheckRead
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "read_check", first.Request).data(t), &retry); err != nil || retry.ID != first.ID || retry.ReadAt != first.ReadAt {
		t.Fatalf("full receipt budget rejected a prior request: %+v (%v)", retry, err)
	}
	root := m.a.store.Root()
	if err := m.a.store.FinishTurn(m.origin, m.turn, agent.AgentResult{}, context.Canceled, chatmodel.StatusStopped); err != nil {
		t.Fatal(err)
	}
	m.release()
	if err := m.a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := m.a.store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	app := NewApp(reopened, nil, "", "")
	t.Cleanup(func() { _ = app.Close() })
	if !remoteWorkCall(t, app, m.config, "check_reads", map[string]any{"candidate_id": candidate.ID}).Result.IsError {
		t.Fatal("restart restored an old native evidence grant")
	}
	fresh := newFederationCodeModeFixture(t, remoteFixture{a: app, identity: m.identity, project: m.project, origin: m.origin})
	var page struct{ Items []agentWorkCheckRead }
	if err := json.Unmarshal(remoteWorkCall(t, app, fresh.config, "check_reads", map[string]any{"candidate_id": candidate.ID}).data(t), &page); err != nil || len(page.Items) != 2 || page.Items[0].ID != first.ID || page.Items[0].Output != "" {
		t.Fatalf("restart lost receipt history or copied native output: %+v (%v)", page, err)
	}
}

func TestWorkCheckPagingKeepsNativeOwnersAndHistoricalRevisions(t *testing.T) {
	t.Parallel()
	m, candidate, _ := workCheckFixture(t)
	parts := []chatmodel.Part{}
	for i := range 10 {
		parts = append(parts, chatmodel.Part{ID: "reused-id", NativeTurnID: fmt.Sprintf("native-%d", i), Kind: "tool_result", Role: "tool", Text: fmt.Sprintf("Output %d", i), Native: &chatmodel.ToolNative{Status: "failed"}})
	}
	setWorkCheckParts(t, m, parts)
	var page struct {
		Items []workCheckTool
		Next  string
	}
	args := map[string]any{"candidate_id": candidate.ID}
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "check_tools", args).data(t), &page); err != nil || len(page.Items) != 8 || page.Next == "" {
		t.Fatalf("tool page not bounded: %+v (%v)", page, err)
	}
	first := page.Items[0]
	args["after"] = page.Next
	page.Items, page.Next = nil, ""
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "check_tools", args).data(t), &page); err != nil || len(page.Items) != 2 || page.Next != "" || page.Items[0].NativeTurn == first.NativeTurn {
		t.Fatalf("native owner or cursor was lost: %+v (%v)", page, err)
	}
	for _, tool := range append([]workCheckTool{first}, page.Items...) {
		remoteWorkCall(t, m.a, m.config, "read_check", agentWorkCheckInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), ToolRef: tool.Ref, ToolVersion: tool.Version}).data(t)
	}
	var reads struct {
		Items []agentWorkCheckRead
		Next  int64
	}
	args = map[string]any{"candidate_id": candidate.ID}
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "check_reads", args).data(t), &reads); err != nil || len(reads.Items) != 2 || reads.Next == 0 {
		t.Fatalf("receipt page not bounded: %+v (%v)", reads, err)
	}
	args["after"] = reads.Next
	reads.Items, reads.Next = nil, 0
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "check_reads", args).data(t), &reads); err != nil || len(reads.Items) != 1 || reads.Next != 0 {
		t.Fatalf("receipt cursor skipped history: %+v (%v)", reads, err)
	}
	remoteWorkCall(t, m.a, m.config, "save_spec", map[string]any{"work_id": candidate.WorkID, "revision": candidate.SpecRevision, "goal": "New", "scope": "New", "acceptance": "New"}).data(t)
	remoteWorkCall(t, m.a, m.config, "check_reads", args).data(t)
	if !remoteWorkCall(t, m.a, m.config, "check_tools", map[string]any{"candidate_id": candidate.ID}).Result.IsError {
		t.Fatal("old revision exposed new native inspection")
	}
}
