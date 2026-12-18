package workspace

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

func TestAntigravityReplyForkModesBeforePagination(t *testing.T) {
	t.Parallel()
	for _, subagents := range []bool{false, true} {
		for _, replies := range []bool{false, true} {
			history := agent.AntigravityHistory{Status: "complete", InvokedSubagents: subagents, Turns: []chatmodel.Turn{
				{ID: "earlier", Reply: "one", ForkMessageID: "step-3"},
				{ID: "tail", Reply: "two", ForkMessageID: "step-17"},
				{ID: "failed-retry", Error: "failed before replying"},
			}}
			setAntigravityForkModes(&history, chatmodel.AgentCapabilities{Fork: true, ForkFromReply: replies})
			want := ""
			if replies && !subagents {
				want = "reply"
			}
			if history.Turns[0].ForkMode != want || history.Turns[1].ForkMode != "session" || history.Turns[2].ForkMode != "" {
				t.Fatal(history.Turns)
			}
			history.Status = "partial"
			setAntigravityForkModes(&history, chatmodel.AgentCapabilities{Fork: true, ForkFromReply: true})
			for _, turn := range history.Turns {
				if turn.ForkMode != "" {
					t.Fatal("partial history advertised a position", turn)
				}
			}
		}
	}
}

func TestAntigravityBackgroundCommandsKeepReplyAndSessionForkModes(t *testing.T) {
	s, _, _, source, path := nativeAgyStore(t, 2)
	if err := s.saveAgent(AgentInfo{Backend: source.Backend, Enabled: true, Installed: true, Executable: "fixture-agy", Version: "1.5.30", Capabilities: &chatmodel.AgentCapabilities{Fork: true, ForkFromReply: true}}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, idx := range []int{2, 12} {
		task := append(nativeAgyField(1, []byte(fmt.Sprintf("native-source/task-%d", idx))), nativeAgyField(7, []byte("Background command"))...)
		payload := append(nativeAgyField(140, nativeAgyField(2, nativeAgyField(1, []byte("command result")))), nativeAgyField(148, task)...)
		if _, err := db.Exec(`INSERT INTO steps VALUES(?,?)`, idx, payload); err != nil {
			t.Fatal(err)
		}
	}
	chat, err := s.readAntigravityHistory(t.Context(), source)
	if err != nil || chat.NativeHistory == nil || chat.NativeHistory.Status != "complete" || chat.NativeHistory.SkippedSteps != 0 || len(chat.Turns) != 2 {
		t.Fatalf("background commands broke native history: history=%+v turns=%d err=%v", chat.NativeHistory, len(chat.Turns), err)
	}
	if chat.Turns[0].ForkMode != "reply" || chat.Turns[1].ForkMode != "session" {
		t.Fatalf("background commands hid fork actions: earlier=%q tail=%q", chat.Turns[0].ForkMode, chat.Turns[1].ForkMode)
	}
}

func TestAntigravityDisconnectedReplyForkUsesCurrentProbe(t *testing.T) {
	s, _, _, source, _ := nativeAgyStore(t, 2)
	for _, tc := range []struct {
		name                               string
		connected, savedReply, probedReply bool
		want                               string
	}{
		{name: "disconnected snapshot before AIR adapter", probedReply: true, want: "reply"},
		{name: "disconnected snapshot after downgrade", savedReply: true},
		{name: "connected old CLI", connected: true, probedReply: true},
		{name: "connected new CLI", connected: true, savedReply: true, want: "reply"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.saveAgent(AgentInfo{Backend: source.Backend, Enabled: true, Installed: true, Executable: "fixture-agy", Capabilities: &chatmodel.AgentCapabilities{Fork: true, ForkFromReply: tc.probedReply}}); err != nil {
				t.Fatal(err)
			}
			state := &chatmodel.AgentState{Status: "disconnected", Connected: tc.connected, Capabilities: chatmodel.AgentCapabilities{Fork: true, ForkFromReply: tc.savedReply}}
			if tc.connected {
				state.Status = "ready"
			}
			if err := s.setACPState(source.ID, source.NativeSessionID, state); err != nil {
				t.Fatal(err)
			}
			chat, ok := s.Get(source.ID)
			if !ok || len(chat.Turns) != 2 || chat.Turns[0].ForkMode != tc.want || chat.Turns[1].ForkMode != "session" {
				t.Fatalf("reply fork did not use the appropriate CLI capability: found=%v state=%+v turns=%+v", ok, chat.AgentState, chat.Turns)
			}
		})
	}
}

func TestAntigravityReplyForkHTTPNativeAndLocal(t *testing.T) {
	for _, local := range []bool{false, true} {
		for _, mode := range []string{"reply", "alias", "session", "old-reply", "missing"} {
			t.Run(fmt.Sprintf("local=%v/%s", local, mode), func(t *testing.T) {
				version := "1.5.30"
				if mode == "old-reply" {
					version = "1.5.27"
				}
				s, a, user, project, source, _, fixture := localAgyApp(t, 65, "SPOOL_TEST_ACP_FORK_ID=fork-child", "SPOOL_TEST_ACP_AGENT_VERSION="+version)
				if err := s.saveAgent(AgentInfo{Backend: source.Backend, Enabled: true, Installed: true, Executable: fixture.Binary, Version: version, Capabilities: &chatmodel.AgentCapabilities{Fork: true, ForkFromReply: agent.AntigravityReplyForkSupported(version)}}); err != nil {
					t.Fatal(err)
				}
				if !local {
					bound, err := s.bindAntigravityHistory(t.Context(), user.ID, project.ID, source.ID, source.NativeHistory.Version, nil)
					if err != nil {
						t.Fatal(err)
					}
					source = bound
				}
				request := localAgyRequest(t, a, "agy-history-owner")
				history, err := s.readAntigravityHistory(t.Context(), source)
				if err != nil || len(history.Turns) != 65 {
					t.Fatal(len(history.Turns), err)
				}
				if history.Turns[64].ForkMode != "session" {
					t.Fatal("tail is not available", history.AgentState, history.Turns[64])
				}
				wantMode := "reply"
				if mode == "old-reply" {
					wantMode = ""
				}
				if history.Turns[0].ForkMode != wantMode {
					t.Fatal("reply capability", history.Turns[0])
				}
				// The selected reply is outside the ordinary latest window.
				selected := history.Turns[0].ID
				if mode == "alias" {
					selected = chatmodel.NewID()
					native, err := agent.StatAntigravityHistory(t.Context(), source.NativeSessionPath)
					if err != nil {
						t.Fatal(err)
					}
					if _, err = s.db.Exec(`INSERT INTO acp_turn_metadata(chat_id,id,started_at,status) VALUES(?,?,1,'completed')`, source.ID, selected); err != nil {
						t.Fatal(err)
					}
					if _, err = s.db.Exec(`INSERT INTO acp_native_turns(chat_id,turn_id,native_id,identity,before_step) VALUES(?,?,?,?,-1)`, source.ID, selected, source.NativeSessionID, native.Identity); err != nil {
						t.Fatal(err)
					}
					if _, err = s.db.Exec(`INSERT INTO acp_native_messages(chat_id,turn_id,native_id,generation,step) VALUES(?,?,?,'original-live',3)`, source.ID, selected, source.NativeSessionID); err != nil {
						t.Fatal(err)
					}
				}
				body := map[string]string{"backend": string(source.Backend)}
				count := 1
				if mode == "session" {
					count = 65
				} else {
					body["turn_id"] = selected
				}
				if mode == "missing" {
					body["turn_id"] = "not-a-reply"
				}
				nativeAgyFixture(t, os.Getenv("GEMINI_HOME"), "fork-child", project.Path, count)
				data, _ := json.Marshal(body)
				w := request("POST", "/api/chats/"+source.ID+"/fork", string(data))
				if mode == "old-reply" || mode == "missing" {
					if w.Code != 409 || localAgyCount(t, fixture.Directory, "session/fork") != 0 {
						t.Fatal(w.Code, w.Body.String())
					}
					return
				}
				if w.Code != 201 {
					t.Fatal(w.Code, w.Body.String())
				}
				var fork chatmodel.Session
				if err = json.Unmarshal(w.Body.Bytes(), &fork); err != nil {
					t.Fatal(err)
				}
				if fork.ID == source.ID || fork.LocalSession || fork.NativeSessionID != "" || fork.UserID != user.ID {
					t.Fatal("independent fork leaked native_session_id or lost metadata", fork)
				}
				got, ok := s.Get(fork.ID)
				if !ok || got.NativeSessionID != "fork-child" || len(got.Turns) != count || got.NativeSessionPath == source.NativeSessionPath {
					t.Fatal("fork does not read its own history", got)
				}
				if got.Turns[len(got.Turns)-1].ForkMode != "session" {
					t.Fatal("fork lost its supported controls", got.AgentState)
				}
				if localAgyCount(t, fixture.Directory, "session/prompt") != 0 || localAgyCount(t, fixture.Directory, "session/new") != 0 {
					t.Fatal("fork submitted model input")
				}
				found := false
				for _, entry := range agentfixture.Log(t, fixture.Directory) {
					if entry["method"] != "session/fork" {
						continue
					}
					found = true
					params := entry["params"].(map[string]any)
					if mode == "session" {
						if _, ok := params["_meta"]; ok {
							t.Fatal("tail fork carried an anchor", params)
						}
					} else {
						want := map[string]any{"jetbrains": map[string]any{"air": map[string]any{"fork": map[string]any{"version": float64(1), "messageId": "step-3"}}}}
						if !reflect.DeepEqual(params["_meta"], want) {
							t.Fatal("wrong reply anchor", params)
						}
					}
				}
				if !found {
					t.Fatal("missing remote fork")
				}
				original, ok := s.Get(source.ID)
				if !ok || original.NativeSessionID != source.NativeSessionID || original.LocalSession != local || len(original.Turns) != 65 {
					t.Fatal("source changed", original)
				}
			})
		}
	}
}

func TestAntigravityForkModeEdgeCasesAndTransientReplies(t *testing.T) {
	// A trailing native turn with ForkMessageID but no visible reply prevents
	// earlier turns from claiming "session" (which omits turn_id).
	for _, subagents := range []bool{false, true} {
		history := agent.AntigravityHistory{Status: "complete", InvokedSubagents: subagents, Turns: []chatmodel.Turn{
			{ID: "answered", Reply: "one", ForkMessageID: "step-3"},
			{ID: "tool-only", ForkMessageID: "step-9", Parts: []chatmodel.Part{
				{Role: "assistant", Kind: "text", Text: "Checking"},
				{Role: "assistant", Kind: "tool_use", Name: "run_command"},
			}},
		}}
		setAntigravityForkModes(&history, chatmodel.AgentCapabilities{Fork: true, ForkFromReply: true})
		wantFirst := "reply"
		if subagents {
			wantFirst = ""
		}
		if history.Turns[0].ForkMode != wantFirst || history.Turns[1].ForkMode != "" {
			t.Fatalf("subagents=%v: unexpected modes %+v", subagents, history.Turns)
		}
	}

	// Running turns with unphased text have no reply footer; only final_answer is visible.
	runningUnphased := chatmodel.Turn{ID: "run", Status: chatmodel.StatusRunning, Parts: []chatmodel.Part{
		{Role: "assistant", Kind: "text", Text: "streaming draft"},
	}}
	if acpForkReplyVisible(runningUnphased) {
		t.Fatal("running unphased text should not be treated as a visible reply footer")
	}
	runningFinal := chatmodel.Turn{ID: "run-final", Status: chatmodel.StatusRunning, Parts: []chatmodel.Part{
		{Role: "assistant", Kind: "text", Phase: "final_answer", Text: "done"},
	}}
	if !acpForkReplyVisible(runningFinal) {
		t.Fatal("running final_answer should match reply footer visibility")
	}

	// Task progress parts summarize as Kind="task" and do not hide prior unphased text.
	taskPart := chatmodel.Part{
		ID: "task-1", Role: "assistant", Kind: "tool_use", Name: "Subagent",
		Native: &chatmodel.ToolNative{Status: chatmodel.ToolCompleted, Task: &chatmodel.TaskProgress{ID: "child-1", Summary: "done"}},
	}
	summary := summarizeTool(taskPart)
	if summary == nil || summary.Kind != "task" {
		t.Fatalf("expected task tool summary, got %+v", summary)
	}
	taskPart.Tool = summary
	withTaskAfterReply := chatmodel.Turn{ID: "task-turn", Status: chatmodel.StatusCompleted, Parts: []chatmodel.Part{
		{Role: "assistant", Kind: "text", Text: "Answer before task"},
		taskPart,
	}}
	if !acpForkReplyVisible(withTaskAfterReply) {
		t.Fatal("task progress after unphased text should keep reply visible")
	}

	// Appending an unpersisted transient turn must neither strip the native tail's
	// fork mode nor advertise "session" on the unpersisted transient turn.
	s, _, _, _, source, _, fixture := localAgyApp(t, 1, "SPOOL_TEST_ACP_AGENT_VERSION=1.5.30")
	if err := s.saveAgent(AgentInfo{Backend: source.Backend, Enabled: true, Installed: true, Executable: fixture.Binary, Version: "1.5.30", Capabilities: &chatmodel.AgentCapabilities{Fork: true, ForkFromReply: true}}); err != nil {
		t.Fatal(err)
	}
	chat, err := s.readAntigravityHistory(t.Context(), source)
	if err != nil || len(chat.Turns) != 1 || chat.Turns[0].ForkMode != "session" {
		t.Fatalf("expected native tail session fork mode, got turns=%+v err=%v", chat.Turns, err)
	}
	s.mu.Lock()
	s.acpMemory[source.ID] = &acpMemoryHistory{
		turns: map[string]chatmodel.Turn{
			"transient-1": {ID: "transient-1", Status: chatmodel.StatusCompleted, StartedAt: 999999, Reply: "Not on disk yet", Parts: []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "Not on disk yet"}}},
		},
	}
	s.mu.Unlock()
	merged, err := s.withACPTransient(t.Context(), chat)
	if err != nil || len(merged.Turns) != 2 {
		t.Fatalf("expected native + transient turn, got %+v err=%v", merged.Turns, err)
	}
	if merged.Turns[0].ForkMode != "session" || merged.Turns[1].ForkMode != "" {
		t.Fatalf("transient turn corrupted fork modes: native=%q transient=%q", merged.Turns[0].ForkMode, merged.Turns[1].ForkMode)
	}
}

func TestAntigravityForkUnprobedLocalAndEmptyRootState(t *testing.T) {
	// Unprobed LocalSession with empty root_id failure state forks cleanly and stays
	// not_prepared when no global capabilities are known yet.
	s, a, _, project, source, _, fixture := localAgyApp(t, 2, "SPOOL_TEST_ACP_FORK_ID=fork-unprobed", "SPOOL_TEST_ACP_AGENT_VERSION=1.5.30")
	// Clear global capabilities to simulate before first discovery completes.
	if err := s.saveAgent(AgentInfo{Backend: source.Backend, Enabled: true, Installed: true, Executable: fixture.Binary}); err != nil {
		t.Fatal(err)
	}
	// Simulate an earlier failed prepare writing an empty root_id row.
	if err := s.setACPState(source.ID, "", &chatmodel.AgentState{Status: "unavailable", Error: "temporary failure"}); err != nil {
		t.Fatal(err)
	}
	nativeAgyFixture(t, os.Getenv("GEMINI_HOME"), "fork-unprobed", project.Path, 2)
	request := localAgyRequest(t, a, "agy-history-owner")
	w := request("POST", "/api/chats/"+source.ID+"/fork", `{"backend":"acp:antigravity"}`)
	if w.Code != 201 {
		t.Fatalf("expected local fork with empty root_id to succeed, got %d %s", w.Code, w.Body.String())
	}
	var fork chatmodel.Session
	if err := json.Unmarshal(w.Body.Bytes(), &fork); err != nil {
		t.Fatal(err)
	}
	if fork.AgentState == nil || fork.AgentState.Status != "not_prepared" {
		t.Fatalf("expected unnegotiated fork to remain not_prepared, got %+v", fork.AgentState)
	}
	// Once global discovery finishes, reading the forked session picks up the new capabilities.
	if err := s.saveAgent(AgentInfo{Backend: source.Backend, Enabled: true, Installed: true, Executable: fixture.Binary, Version: "1.5.30", Capabilities: &chatmodel.AgentCapabilities{Fork: true, ForkFromReply: true}}); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Get(fork.ID)
	if !ok || len(got.Turns) != 2 || got.Turns[0].ForkMode != "reply" || got.Turns[1].ForkMode != "session" {
		t.Fatalf("expected forked session to pick up probed capabilities, got state=%+v turns=%+v", got.AgentState, got.Turns)
	}
}

func TestAntigravityForkPreflightBlocksOrphanRemoteFork(t *testing.T) {
	s, a, user, project, source, _, fixture := localAgyApp(t, 2, "SPOOL_TEST_ACP_FORK_ID=fork-orphan", "SPOOL_TEST_ACP_AGENT_VERSION=1.5.30")
	bound, err := s.bindAntigravityHistory(t.Context(), user.ID, project.ID, source.ID, source.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Corrupt root_id on the non-local bound chat to simulate mismatched acp_chat_state.
	if _, err = s.db.Exec(`UPDATE acp_chat_state SET root_id='other-root' WHERE chat_id=?`, bound.ID); err != nil {
		t.Fatal(err)
	}
	request := localAgyRequest(t, a, "agy-history-owner")
	w := request("POST", "/api/chats/"+bound.ID+"/fork", `{"backend":"acp:antigravity"}`)
	if w.Code != 409 || localAgyCount(t, fixture.Directory, "session/fork") != 0 {
		t.Fatalf("expected preflight 409 with zero remote forks, got %d %s count=%d", w.Code, w.Body.String(), localAgyCount(t, fixture.Directory, "session/fork"))
	}
}

func TestAntigravityForkMissingReplyDoesNotMisreportSubagents(t *testing.T) {
	s, a, _, _, source, _, fixture := localAgyApp(t, 2, "SPOOL_TEST_ACP_AGENT_VERSION=1.5.30")
	if err := s.saveAgent(AgentInfo{Backend: source.Backend, Enabled: true, Installed: true, Executable: fixture.Binary, Version: "1.5.30", Capabilities: &chatmodel.AgentCapabilities{Fork: true, ForkFromReply: true}}); err != nil {
		t.Fatal(err)
	}
	request := localAgyRequest(t, a, "agy-history-owner")
	w := request("POST", "/api/chats/"+source.ID+"/fork", `{"backend":"acp:antigravity","turn_id":"missing-turn"}`)
	if w.Code != 409 || strings.Contains(strings.ToLower(w.Body.String()), "subagent") {
		t.Fatalf("missing reply should return 409 without misleading subagent message, got %d %s", w.Code, w.Body.String())
	}
}

func TestAntigravityChatStreamPushesForkModeUpdateOnAgentDiscovery(t *testing.T) {
	s, a, user, project, source, _, fixture := localAgyApp(t, 3, "SPOOL_TEST_ACP_AGENT_VERSION=1.5.30")
	bound, err := s.bindAntigravityHistory(t.Context(), user.ID, project.ID, source.ID, source.NativeHistory.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Start with Fork only (no ForkFromReply yet).
	if err := s.saveAgent(AgentInfo{Backend: bound.Backend, Enabled: true, Installed: true, Executable: fixture.Binary, Version: "1.5.27", Capabilities: &chatmodel.AgentCapabilities{Fork: true, ForkFromReply: false}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE acp_chat_state SET body='{"status":"not_prepared","config_options":[]}' WHERE chat_id=?`, bound.ID); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(a)
	defer server.Close()
	cookie, _ := loginRequest(t, a, "agy-history-owner")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/chats/"+bound.ID+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	req.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("unexpected SSE status %d", resp.StatusCode)
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	readEvent := func() (string, string) {
		var event, data string
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				if event != "" || data != "" {
					return event, data
				}
				continue
			}
			if strings.HasPrefix(line, "event: ") {
				event = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") {
				data = strings.TrimPrefix(line, "data: ")
			}
		}
		t.Fatalf("stream ended early: %v", scanner.Err())
		return "", ""
	}
	event, data := readEvent()
	if event != "snapshot" {
		t.Fatalf("expected snapshot first, got %s", event)
	}
	var initial chatmodel.Session
	if err := json.Unmarshal([]byte(data), &initial); err != nil {
		t.Fatal(err)
	}
	if len(initial.Turns) != 3 || initial.Turns[0].ForkMode != "" || initial.Turns[2].ForkMode != "session" {
		t.Fatalf("unexpected initial fork modes: %+v", initial.Turns)
	}
	// Background agent discovery now enables ForkFromReply without changing chat.UpdatedAt.
	if err := s.saveAgent(AgentInfo{Backend: bound.Backend, Enabled: true, Installed: true, Executable: fixture.Binary, Version: "1.5.30", Capabilities: &chatmodel.AgentCapabilities{Fork: true, ForkFromReply: true}}); err != nil {
		t.Fatal(err)
	}
	for {
		event, data = readEvent()
		if event != "turn" {
			continue
		}
		var frame struct {
			Turns []chatmodel.Turn `json:"turns"`
		}
		if err := json.Unmarshal([]byte(data), &frame); err != nil {
			t.Fatal(err)
		}
		if len(frame.Turns) == 3 && frame.Turns[0].ForkMode == "reply" && frame.Turns[1].ForkMode == "reply" && frame.Turns[2].ForkMode == "session" {
			break
		}
		t.Fatalf("turn frame did not carry updated fork modes: %+v", frame.Turns)
	}
}

func TestAntigravityLocalForkRechecksCreateControlAndSource(t *testing.T) {
	s, a, user, project, source, path, fixture := localAgyApp(t, 2, "SPOOL_TEST_ACP_FORK_ID=fork-child", "SPOOL_TEST_ACP_AGENT_VERSION=1.5.30")
	request := localAgyRequest(t, a, "agy-history-owner")
	// A user can read/control the local source but cannot create a private fork.
	if _, err := s.db.Exec(`INSERT INTO project_member_own_access(project_id,user_id,access) VALUES(?,?,'read-only') ON CONFLICT(project_id,user_id) DO UPDATE SET access=excluded.access`, project.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	w := request("POST", "/api/chats/"+source.ID+"/fork", `{}`)
	if w.Code != 403 {
		t.Fatal("create permission not enforced", w.Code, w.Body.String())
	}
	if _, err := s.db.Exec(`DELETE FROM project_member_own_access WHERE project_id=? AND user_id=?`, project.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO project_member_access(project_id,user_id,access) VALUES(?,?,'read-only') ON CONFLICT(project_id,user_id) DO UPDATE SET access=excluded.access`, project.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	w = request("POST", "/api/chats/"+source.ID+"/fork", `{}`)
	if w.Code != 403 {
		t.Fatal("source control not enforced", w.Code, w.Body.String())
	}
	if _, err := s.db.Exec(`DELETE FROM project_member_access WHERE project_id=? AND user_id=?`, project.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".removed"); err != nil {
		t.Fatal(err)
	}
	w = request("POST", "/api/chats/"+source.ID+"/fork", `{}`)
	if w.Code < 400 || localAgyCount(t, fixture.Directory, "session/fork") != 0 {
		t.Fatal("missing source forked", w.Code, w.Body.String())
	}
}
