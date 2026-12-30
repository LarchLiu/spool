package workspace

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestFederationCallsBoundsUnresolvedExecutionPages(t *testing.T) {
	t.Parallel()
	m := newLocalDelegationCapabilityFixture(t, &fakeRunner{})
	store, server := m.a.store, chatmodel.NewID()
	grant := agentMCPGrant{identity: m.identity, chat: m.origin, turn: m.turn}
	expected := map[string]bool{}
	var old remoteAgentMCPCall
	for i := range 80 {
		task := remoteAgentTask{ID: chatmodel.NewID(), RequestID: chatmodel.NewID(), TurnID: chatmodel.NewID(),
			Conversation: chatmodel.NewID(), Project: m.project, Backend: chatmodel.BackendCodex, Status: "completed",
			Text: strings.Repeat("answer \"\n", 1024), Error: strings.Repeat("error \"\n", 256),
			Model: strings.Repeat("m", 512), Effort: strings.Repeat("e", 128),
			ConfigOptions: chatmodel.AgentConfigSettings{"large": json.RawMessage(`"` + strings.Repeat("x", 64<<10) + `"`)}}
		ref := agentTaskPeerRef{Server: server, TaskID: task.ID}
		bind := func(task remoteAgentTask) {
			t.Helper()
			if bound, err := store.bindDelegationExecution(ref, grant, task); err != nil || !bound {
				t.Fatalf("bind: %t %v", bound, err)
			}
			if err := store.recordDelegationQueryIssue(ref, agentDelegationOwnedTask{grant: grant, turn: task.TurnID}, "unreachable"); err != nil {
				t.Fatal(err)
			}
			expected[remoteAgentMCPCallCursor(remoteAgentMCPCall{Server: server, Task: remoteAgentTaskContext(task, 0, 0)})] = true
		}
		bind(task)
		if i == 0 {
			previous := task
			previous.TurnID, previous.Status = chatmodel.NewID(), "running"
			bind(previous)
			old = remoteAgentMCPCall{Server: server, Task: remoteAgentTaskContext(previous, 0, 0)}
		}
		if err := m.a.saveRemoteAgentCall(m.identity.User.ID, server, m.origin, task.RequestID, "private prompt", task); err != nil {
			t.Fatal(err)
		}
	}
	full, err := m.a.remoteAgentCalls(t.Context(), m.identity.User.ID, m.origin, true)
	var display []remoteAgentCall
	if err != nil || json.Unmarshal(full, &display) != nil || len(display) != len(expected) {
		t.Fatalf("display lost unresolved executions: %d (%v)", len(display), err)
	}
	seen := map[string]bool{}
	check := func(body json.RawMessage, items []remoteAgentMCPCall) {
		t.Helper()
		if len(body) >= federationCodeModeMaxResult || len(items) == 0 || strings.Contains(string(body), "private prompt") || strings.Contains(string(body), "config_options") {
			t.Fatalf("unbounded or incomplete page: %d bytes, %d items", len(body), len(items))
		}
		for _, call := range items {
			key := remoteAgentMCPCallCursor(call)
			if !expected[key] || seen[key] {
				t.Fatalf("missing identity or duplicate execution: %+v", call)
			}
			seen[key] = true
			if key == remoteAgentMCPCallCursor(old) && (!call.HistoryOnly || call.ExecutionIssue != "unreachable" || call.Task.Text != "") {
				t.Fatalf("older execution inherited a replacement's data: %+v", call)
			}
		}
	}
	body := m.execute(t, "calls", map[string]any{}, nil).data(t)
	var initial []remoteAgentMCPCall
	if json.Unmarshal(body, &initial) != nil || len(initial) > recentAgentCallsLimit {
		t.Fatalf("default calls array changed: %s", body)
	}
	check(body, initial)
	next := initial[len(initial)-1].Next
	if next == "" {
		t.Fatal("default array omitted its continuation")
	}
	last := next
	for next != "" {
		body = m.execute(t, "calls", map[string]any{"before": next, "limit": 50}, nil).data(t)
		var page struct {
			Items []remoteAgentMCPCall `json:"items"`
			Next  string               `json:"next"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			t.Fatal(err)
		}
		check(body, page.Items)
		last, next = remoteAgentMCPCallCursor(page.Items[len(page.Items)-1]), page.Next
	}
	if len(seen) != len(expected) {
		t.Fatalf("pagination lost executions: %d of %d", len(seen), len(expected))
	}
	end := m.execute(t, "calls", map[string]any{"before": last}, nil).data(t)
	var empty struct {
		Items []remoteAgentMCPCall `json:"items"`
		Next  string               `json:"next"`
	}
	if json.Unmarshal(end, &empty) != nil || len(empty.Items) != 0 || empty.Next != "" {
		t.Fatalf("terminal cursor did not end: %s", end)
	}
	// 游标按身份键排序，不依赖偏移量或仍存在的锚点。
	anchor := initial[len(initial)-1]
	filtered := []remoteAgentCall{}
	for _, call := range display {
		if remoteAgentMCPCallCursor(remoteAgentMCPCall{Server: call.Server, Task: remoteAgentTaskContext(call.Task, 0, 0)}) != remoteAgentMCPCallCursor(anchor) {
			filtered = append(filtered, call)
		}
	}
	raw, _ := json.Marshal(filtered)
	body, err = remoteAgentMCPCalls(raw, federationAgentPayload{Before: anchor.Next, Limit: 1})
	if err != nil || json.Unmarshal(body, &empty) != nil || len(empty.Items) != 1 || remoteAgentMCPCallCursor(empty.Items[0]) <= anchor.Next {
		t.Fatalf("missing cursor anchor broke continuation: %s (%v)", body, err)
	}
	if out := m.execute(t, "calls", map[string]any{"before": "not-a-cursor"}, nil); !out.Result.IsError {
		t.Fatal("invalid cursor accepted")
	}
}

func TestProjectlessReportsCapabilityReadsOrdinaryLocalDelegation(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	m := newLocalDelegationCapabilityFixture(t, runner)
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{"server": "local", "project": m.project, "agent": "codex", "message": "Inspect", "request_id": chatmodel.NewID()}, allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	var req agent.AgentRequest
	select {
	case req = <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("ordinary Worker did not start")
	}
	out := testCodeModeCapability(t.Context(), m.a, req.MCP, "work.submit_report", json.RawMessage(`{"status":"progress","completed":"Worker claim"}`))
	var response federationCodeModeResponse
	if json.Unmarshal(out.Body.Bytes(), &response) != nil || response.Result.IsError {
		t.Fatalf("ordinary Worker report failed: %s", out.Body)
	}
	m.a.agentMCP.mu.Lock()
	grant := *m.a.agentMCP.grants[tokenHash(m.config.Token)]
	m.a.agentMCP.mu.Unlock()
	chat, _ := m.a.store.getSession(m.origin)
	// 仅验证无项目会话的能力投影，不引入 NULL-project 聊天的新权限模型。
	chat.ProjectID = ""
	reportsFor := func(g agentMCPGrant) codeModeCapability {
		var reports codeModeCapability
		for _, capability := range m.a.parentWorkCapabilities(g, chat) {
			switch capability.ID {
			case "work.reports":
				reports = capability
			case "work.parent_summary": // 普通委派也可保存精确执行的父转述。
			default:
				t.Fatalf("projectless chat exposed structured work creation: %s", capability.ID)
			}
		}
		if reports.Call == nil {
			t.Fatal("reports still require structured work creation")
		}
		return reports
	}
	args, _ := json.Marshal(map[string]string{"task_id": task.ID, "turn_id": task.TurnID})
	value, err := reportsFor(grant).Call(t.Context(), args)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(value)
	var page struct{ Items []agentWorkReport }
	if json.Unmarshal(body, &page) != nil || len(page.Items) != 1 || page.Items[0].Completed != "Worker claim" {
		t.Fatalf("ordinary report not readable: %s", body)
	}
	out = testCodeModeCapability(t.Context(), m.a, m.config, "work.reports", args)
	if json.Unmarshal(out.Body.Bytes(), &response) != nil || response.Result.IsError {
		t.Fatalf("reports dispatcher failed: %s", out.Body)
	}
	grant.chat = chatmodel.NewID()
	if _, err := reportsFor(grant).Call(t.Context(), args); err == nil {
		t.Fatal("reports bypassed parent ownership")
	}
}

func TestFederationAgentTaskPropagatesOperationalErrors(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	user := testUser(t, store, "task-error-owner")
	project := testProject(t, store, user)
	chat, err := store.CreateChat(user.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp(store, nil, "", "")
	t.Cleanup(func() { _ = app.Close() })
	peer, origin := chatmodel.NewID(), chatmodel.NewID()
	task := remoteAgentTask{ID: chatmodel.NewID(), RequestID: chatmodel.NewID(), Conversation: chat.ID, Status: "completed"}
	body, _ := json.Marshal(task)
	if _, err := store.db.Exec(`INSERT INTO federation_agent_tasks VALUES(?,?,?,?,?,?,?,?,?,?,?)`, task.ID, peer, user.ID, origin, "", task.RequestID, "", chat.ID, task.Status, string(body), 1); err != nil {
		t.Fatal(err)
	}
	query := func(id, subject, owner string) error {
		_, err := app.federationAgentTask(peer, subject, owner, federationAgentPayload{TaskID: id, OriginChat: origin}, nil)
		return err
	}
	for _, err := range []error{query(chatmodel.NewID(), user.ID, user.ID), query(task.ID, "another-subject", user.ID), query(task.ID, user.ID, "another-user")} {
		if !errors.Is(err, errRemoteTaskAccess) {
			t.Fatalf("missing or unauthorized task not denied: %v", err)
		}
	}
	for _, table := range []string{"federation_agent_tasks", "project_members"} {
		t.Run(table, func(t *testing.T) {
			if _, err := store.db.Exec(`ALTER TABLE ` + table + ` RENAME TO task_error_fixture`); err != nil {
				t.Fatal(err)
			}
			restored := false
			t.Cleanup(func() {
				if !restored {
					_, _ = store.db.Exec(`ALTER TABLE task_error_fixture RENAME TO ` + table)
				}
			})
			if err := query(task.ID, user.ID, user.ID); err == nil || errors.Is(err, errRemoteTaskAccess) {
				t.Fatalf("operational query error became permanent access refusal: %v", err)
			}
			if _, err := store.db.Exec(`ALTER TABLE task_error_fixture RENAME TO ` + table); err != nil {
				t.Fatal(err)
			}
			restored = true
			if err := query(task.ID, user.ID, user.ID); err != nil {
				t.Fatalf("recovery could not retry after database repair: %v", err)
			}
		})
	}
	if _, err := store.db.Exec(`UPDATE federation_agent_tasks SET body='{' WHERE id=?`, task.ID); err != nil {
		t.Fatal(err)
	}
	if err := query(task.ID, user.ID, user.ID); err == nil || errors.Is(err, errRemoteTaskAccess) {
		t.Fatalf("corrupt receipt became access refusal: %v", err)
	}
}
