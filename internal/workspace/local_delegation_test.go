package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	"spool/internal/kanban"
	chatmodel "spool/internal/model"
)

type localDelegationTestRunner struct {
	fakeRunner
	started chan agent.AgentRequest
	contexts chan context.Context
	first   chan struct{}
	second  chan struct{}
	reaping chan struct{}
	reap    chan struct{}
}

func (r *localDelegationTestRunner) Run(ctx context.Context, req agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if r.contexts != nil {
		r.contexts <- ctx
	}
	select {
	case r.started <- req:
	case <-ctx.Done():
		return agent.AgentResult{}, ctx.Err()
	}
	var text string
	switch {
	case strings.HasPrefix(req.Prompt, "Implement"):
		select {
		case <-r.first:
		case <-ctx.Done():
			if r.reaping != nil {
				close(r.reaping)
				<-r.reap
			}
			return agent.AgentResult{}, ctx.Err()
		}
		if err := os.WriteFile(filepath.Join(req.WorkingDirectory, "report.txt"), []byte("a generated report"), 0600); err != nil {
			return agent.AgentResult{}, err
		}
		text = "Implementation done"
	case strings.HasPrefix(req.Prompt, "Alternate"):
		select {
		case <-r.second:
		case <-ctx.Done():
			return agent.AgentResult{}, ctx.Err()
		}
		text = "Alternate done"
	case strings.HasPrefix(req.Prompt, "Continue"):
		select {
		case <-r.first:
		case <-ctx.Done():
			return agent.AgentResult{}, ctx.Err()
		}
		text = "Continuation done"
	case strings.HasPrefix(req.Prompt, "Review"):
		body, err := os.ReadFile(filepath.Join(req.WorkingDirectory, "report.txt"))
		if err != nil {
			return agent.AgentResult{}, err
		}
		text = "Review: " + string(body)
	}
	return agent.AgentResult{SessionID: req.ChatID, Parts: []chatmodel.Part{
		{Role: "assistant", Kind: "text", Phase: "commentary", Text: "private progress"},
		{Role: "assistant", Kind: "text", Phase: "final_answer", Text: text},
	}}, nil
}

func newLocalDelegationFixture(t *testing.T, runner agent.AgentRunner) federationCodeModeFixture {
	t.Helper()
	store := testStore(t)
	user := testUser(t, store, "delegation-user")
	p := testProject(t, store, user)
	chat, err := store.CreateChat(user.ID, p.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	testAgent(t, store)
	if err := store.saveAgent(AgentInfo{Backend: chatmodel.BackendClaude, Enabled: true, Installed: true}); err != nil {
		t.Fatal(err)
	}
	a := NewApp(store, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	_, identity, err := store.login(user.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	return newFederationCodeModeFixture(t, remoteFixture{a: a, identity: identity, project: p.ID, origin: chat.ID})
}

func newLocalDelegationCapabilityFixture(t *testing.T, runner agent.AgentRunner) federationCodeModeFixture {
	t.Helper()
	m := newLocalDelegationFixture(t, runner)
	m.direct = true
	return m
}

func (m federationCodeModeFixture) delegationRPC(t *testing.T, code string, approvals ...bool) federationCodeModeResponse {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- m.rpc(ctx, m.config.Token, "tools/call", map[string]any{"name": "execute", "arguments": map[string]string{"code": code}})
	}()
	joined := false
	defer func() {
		cancel()
		if !joined {
			<-done
		}
	}()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	answered := map[string]bool{}
	for {
		select {
		case resp := <-done:
			joined = true
			var output federationCodeModeResponse
			if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &output) != nil || len(output.Error) != 0 || len(output.Result.Content) != 1 || len(answered) != len(approvals) {
				t.Fatalf("unexpected delegation RPC: %d %s; approved %d/%d", resp.Code, resp.Body.String(), len(answered), len(approvals))
			}
			return output
		case <-ticker.C:
			m.a.liveMu.Lock()
			pending := m.a.live[m.origin].PendingApproval
			m.a.liveMu.Unlock()
			if pending == nil || answered[pending.ID] {
				continue
			}
			if len(answered) >= len(approvals) {
				t.Fatalf("unexpected approval: %s", pending.Detail)
			}
			chat, _ := m.a.store.getSession(m.origin)
			status, err := m.a.resolveChatApproval(chat, m.identity.User.ID, approvalInput{ID: pending.ID, TurnID: m.turn, Allow: approvals[len(answered)]})
			if status != http.StatusOK || err != nil {
				t.Fatalf("approval: %d %v", status, err)
			}
			answered[pending.ID] = true
		case <-ctx.Done():
			t.Fatal("delegation did not finish")
		}
	}
}

func TestLocalDelegationHasNoDeadlineAndKeepsCancellation(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"complete", "cancel", "close"} {
		t.Run(action, func(t *testing.T) {
			runner := &localDelegationTestRunner{
				started: make(chan agent.AgentRequest, 1), contexts: make(chan context.Context, 1), first: make(chan struct{}),
			}
			if action == "close" {
				runner.reaping, runner.reap = make(chan struct{}), make(chan struct{})
			}
			m := newLocalDelegationCapabilityFixture(t, runner)
			if runner.reap != nil {
				t.Cleanup(func() {
					select {
					case <-runner.reap:
					default:
						close(runner.reap)
					}
				})
			}
			var task remoteAgentMCPTask
			body := m.execute(t, "delegate", map[string]string{
				"server": localAgentServer, "project": m.project, "agent": "codex", "message": "Implement", "request_id": "unbounded-child",
			}, allowFederationCodeMode).data(t)
			if err := json.Unmarshal(body, &task); err != nil || task.Status != "running" {
				t.Fatalf("start: %s %v", body, err)
			}
			runCtx := waitDelegationSignal(t, runner.contexts)
			waitDelegationSignal(t, runner.started)
			if deadline, ok := runCtx.Deadline(); ok {
				t.Fatalf("child execution has an absolute deadline: %v", deadline)
			}
			// execute 已取消所属请求，子任务仍必须独立运行。
			if err := runCtx.Err(); err != nil {
				t.Fatalf("child stopped with its delegation request: %v", err)
			}
			wantStatus, wantText := "stopped", ""
			switch action {
			case "complete":
				close(runner.first)
				wantStatus, wantText = "completed", "Implementation done"
			case "cancel":
				m.execute(t, "cancel", map[string]string{"server": localAgentServer, "task_id": task.ID}, allowFederationCodeMode).data(t)
			case "close":
				done := make(chan error, 1)
				go func() { done <- m.a.Close() }()
				waitDelegationSignal(t, runner.reaping)
				select {
				case err := <-done:
					t.Fatalf("Close returned before the child was reaped: %v", err)
				default:
				}
				close(runner.reap)
				if err := waitDelegationSignal(t, done); err != nil {
					t.Fatal(err)
				}
			}
			m.a.turns.Wait()
			if action != "complete" && runCtx.Err() != context.Canceled {
				t.Fatalf("child was not canceled: %v", runCtx.Err())
			}
			for _, query := range []string{
				`SELECT body FROM federation_agent_tasks WHERE id=?`,
				`SELECT json_extract(body,'$.task') FROM federation_agent_calls WHERE json_extract(body,'$.task.task_id')=?`,
			} {
				var body string
				var saved remoteAgentTask
				if err := m.a.store.db.QueryRow(query, task.ID).Scan(&body); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal([]byte(body), &saved); err != nil || saved.Status != wantStatus || saved.Text != wantText {
					t.Fatalf("terminal receipt: %s %v", body, err)
				}
			}
		})
	}
}

func TestLocalDelegationParallelThenReviewInSameParentTurn(t *testing.T) {
	t.Parallel()
	runner := &localDelegationTestRunner{started: make(chan agent.AgentRequest, 4), first: make(chan struct{}), second: make(chan struct{})}
	m := newLocalDelegationFixture(t, runner)
	board := m.a.kanbanStore()
	item, err := board.SaveThread(m.identity.User.ID, m.project, kanban.Thread{Title: "Shared requirement",
		Description: "Preserve the Kanban context\n" + strings.Repeat("Details. ", 3500) + "End."})
	if err != nil {
		t.Fatal(err)
	}
	unlinked, err := board.SaveThread(m.identity.User.ID, m.project, kanban.Thread{Title: "Unrelated card"})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := m.a.store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := linkKanbanThreads(t.Context(), tx, m.project, m.origin, []string{item.ID}); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := loginRequest(t, m.a, m.identity.User.Username)
	project, _ := m.a.store.Project(m.project)
	if err := os.WriteFile(filepath.Join(project.Path, "input.txt"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	directory := m.execute(t, "agents", map[string]string{"server": localAgentServer, "project": m.project}, nil).data(t)
	if !strings.Contains(string(directory), `"backend":"codex"`) || !strings.Contains(string(directory), `"backend":"claude"`) {
		t.Fatalf("local agent discovery: %s", directory)
	}
	implement := fmt.Sprintf(`await api.call("federation.delegate", {server:"local", project:%q, agent:"codex", message:"Implement", request_id:"local-impl"})`, m.project)
	response := m.delegationRPC(t, fmt.Sprintf(`const a = %s;
		const b = await api.call("federation.delegate", {server:"local",project:%q,agent:"claude",message:"Alternate",request_id:"local-alt"}); return [a,b];`, implement, m.project), true, true)
	var tasks []remoteAgentMCPTask
	if err := json.Unmarshal(response.data(t), &tasks); err != nil || len(tasks) != 2 || tasks[0].Status != "running" || tasks[1].Status != "running" {
		t.Fatalf("both children should have started: %+v (%v)", tasks, err)
	}
	var impl, alt agent.AgentRequest
	for range 2 {
		select {
		case req := <-runner.started:
			if req.Backend == chatmodel.BackendCodex {
				impl = req
			} else {
				alt = req
			}
		case <-time.After(3 * time.Second):
			t.Fatal("children did not overlap")
		}
	}
	if !strings.Contains(impl.SystemPrompt, item.ID) || !strings.Contains(alt.SystemPrompt, "Preserve the Kanban context") {
		t.Fatalf("delegated agents lost item context: %q %q", impl.SystemPrompt, alt.SystemPrompt)
	}
	if impl.MCP == nil || alt.MCP == nil || impl.WorkingDirectory != canonicalDirectory(project.Path) || alt.WorkingDirectory != impl.WorkingDirectory || impl.ChatID == alt.ChatID {
		t.Fatalf("both independent children should run in the project directory: %+v %+v", impl, alt)
	}
	if !strings.Contains(impl.SystemPrompt, `"description_truncated":true`) {
		t.Fatal("large inherited requirements must be previewed")
	}
	for _, config := range []*agent.MCPServer{impl.MCP, alt.MCP} {
		if childTaskMessageSchemas(t, config)["kanban.read"] == nil {
			t.Fatal("child cannot discover the linked-card reader")
		}
		for _, id := range []string{item.ID, unlinked.ID} {
			code := fmt.Sprintf(`return await api.call("kanban.read", {id:%q, field:"description", offset:%d, version:%d});`, id, len(item.Description)-len("End."), item.Version)
			status, body := childTaskMessageRPC(t, config, "execute", map[string]string{"code": code})
			var reply federationCodeModeResponse
			if status != http.StatusOK || json.Unmarshal(body, &reply) != nil || reply.Error != nil || reply.Result.IsError != (id == unlinked.ID) {
				t.Fatalf("unexpected linked-card result: %d %s", status, body)
			}
			if id == item.ID && !strings.Contains(string(reply.data(t)), "End.") {
				t.Fatal("child could not read beyond the inherited preview")
			}
		}
	}
	if again := m.delegationRPC(t, `return `+implement+`;`).data(t); !strings.Contains(string(again), tasks[0].ID) {
		t.Fatalf("retry lost original child: %s", again)
	}
	close(runner.first)
	poll := func(task string) json.RawMessage {
		return m.execute(t, "task", map[string]any{"server": localAgentServer, "task_id": task, "wait_seconds": 5}, nil).data(t)
	}
	if result := poll(tasks[0].ID); !strings.Contains(string(result), "Implementation done") || strings.Contains(string(result), "private progress") {
		t.Fatalf("wait did not return only the completed final answer: %s", result)
	}
	close(runner.second)
	if result := poll(tasks[1].ID); !strings.Contains(string(result), "Alternate done") {
		t.Fatalf("wait lost the second answer: %s", result)
	}
	var review remoteAgentMCPTask
	response = m.execute(t, "delegate", map[string]any{"server": "local", "project": m.project, "agent": "claude", "message": "Review", "request_id": "local-review", "wait_seconds": 5}, allowFederationCodeMode)
	if err := json.Unmarshal(response.data(t), &review); err != nil || review.Text != "Review: a generated report" {
		t.Fatalf("review did not receive shared workspace result: %+v %v", review, err)
	}
	select {
	case req := <-runner.started:
		if req.WorkingDirectory != impl.WorkingDirectory || req.ChatID == impl.ChatID || req.StageReadOnly {
			t.Fatalf("unexpected reviewer request: %+v", req)
		}
	default:
		t.Fatal("review unexpectedly missing")
	}
	if err := m.a.store.saveAgent(AgentInfo{Backend: chatmodel.BackendCodex}); err != nil {
		t.Fatal(err)
	}
	if again := m.delegationRPC(t, `return `+implement+`;`).data(t); !strings.Contains(string(again), tasks[0].ID) || !strings.Contains(string(again), "Implementation done") {
		t.Fatalf("disabled agent blocked recovery of completed receipt: %s", again)
	}
	if body, err := os.ReadFile(filepath.Join(project.Path, "report.txt")); err != nil || string(body) != "a generated report" {
		t.Fatalf("the project did not retain the uncommitted artifact: %q %v", body, err)
	}
	if _, err := os.Stat(filepath.Join(m.a.store.Root(), "delegation-workspaces")); !os.IsNotExist(err) {
		t.Fatalf("ordinary delegation created workspace copies: %v", err)
	}
	childPath := "/api/chats/" + tasks[0].Conversation
	w := apiRequest(m.a, "GET", childPath+"/file?path=report.txt&download=1", "", cookie, csrf)
	if w.Code != http.StatusOK || w.Body.String() != "a generated report" {
		t.Fatalf("download: %d %s", w.Code, w.Body.String())
	}
	if w := apiRequest(m.a, "POST", childPath+"/messages", `{"message":"work outside delegation"}`, cookie, csrf); w.Code != 409 {
		t.Fatalf("direct child turn was not blocked: %d %s", w.Code, w.Body.String())
	}
	w = apiRequest(m.a, "GET", childPath, "", cookie, csrf)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"can_edit":false`) || !strings.Contains(w.Body.String(), `"can_control":true`) {
		t.Fatalf("child inspection controls: %d %s", w.Code, w.Body.String())
	}
	calls := m.execute(t, "calls", map[string]string{}, nil).data(t)
	if !strings.Contains(string(calls), review.Conversation) || !strings.Contains(string(calls), "Implementation done") || strings.Contains(string(calls), "private progress") {
		t.Fatalf("receipt recovery: %s", calls)
	}
	if err := os.Symlink(writeSessionFile(t, t.TempDir(), "private.txt", "private data"), filepath.Join(impl.WorkingDirectory, "outside.txt")); err == nil {
		if w := apiRequest(m.a, "GET", childPath+"/file?path=outside.txt&download=1", "", cookie, csrf); w.Code == 200 {
			t.Fatal("child workspace exposed a symlink")
		}
	}
	other := testUser(t, m.a.store, "delegation-visitor")
	project.SharedChats = true
	project.Members = []string{m.identity.User.ID, other.ID}
	if _, err := m.a.store.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	visitor, visitorCSRF := loginRequest(t, m.a, other.Username)
	if w := apiRequest(m.a, "GET", childPath+"/file?path=report.txt&download=1", "", visitor, visitorCSRF); w.Code != 404 {
		t.Fatalf("shared project exposed a private child: %d %s", w.Code, w.Body.String())
	}
}

func TestFederationCodeModeMixesLocalProjectsAndRemoteChildren(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{text: "Remote answer"})
	testAgent(t, f.a.store)
	f.a.runner = &fakeRunner{text: "Local answer"}
	target := testProject(t, f.a.store, f.identity.User)
	other := testProject(t, f.a.store, f.identity.User)
	hidden := testProject(t, f.a.store)
	readOnly := testProject(t, f.a.store, f.identity.User)
	readOnly.MemberOwnAccess = map[string]string{f.identity.User.ID: "read-only"}
	if _, err := f.a.store.SaveProject(readOnly); err != nil {
		t.Fatal(err)
	}
	m := newFederationCodeModeFixture(t, f)
	if _, err := f.a.kanbanStore().SaveThread(f.identity.User.ID, target.ID, kanban.Thread{Title: "Unrelated target card #1"}); err != nil {
		t.Fatal(err)
	}
	projects := m.execute(t, "projects", map[string]string{"server": localAgentServer}, nil).data(t)
	if !strings.Contains(string(projects), target.ID) || strings.Contains(string(projects), hidden.ID) || strings.Contains(string(projects), target.Path) {
		t.Fatalf("invalid local project discovery: %s", projects)
	}
	input := func(project, request string) map[string]any {
		return map[string]any{"server": localAgentServer, "project": project, "agent": "codex", "message": "Check this project", "context": "The source discussion references #1.", "request_id": request, "wait_seconds": 3}
	}
	for _, project := range []Project{hidden, readOnly} {
		denied := m.execute(t, "delegate", input(project.ID, "not-allowed"), nil)
		if !denied.Result.IsError {
			t.Fatal("delegation bypassed target project creation permission")
		}
	}
	var local, second, remote remoteAgentMCPTask
	body := m.execute(t, "delegate", input(target.ID, "mixed-local"), allowFederationCodeMode).data(t)
	if err := json.Unmarshal(body, &local); err != nil || local.Project != target.ID || local.Text != "Local answer" {
		t.Fatalf("cross-project local task: %s, %v", body, err)
	}
	body = m.execute(t, "delegate", input(other.ID, "mixed-other"), allowFederationCodeMode).data(t)
	if err := json.Unmarshal(body, &second); err != nil || second.Project != other.ID || second.Text != "Local answer" {
		t.Fatalf("second project task: %s, %v", body, err)
	}
	for _, task := range []remoteAgentMCPTask{local, second} {
		child, ok := f.a.store.getSession(task.Conversation)
		if !ok || len(child.KanbanThreadIDs) != 0 {
			t.Fatalf("quoted source context was parsed against the target board: %+v", child.KanbanThreadIDs)
		}
	}
	invalid := input(other.ID, "invalid-handoff")
	invalid["conversation_id"] = local.Conversation
	if rejected := m.execute(t, "delegate", invalid, nil); !rejected.Result.IsError || !strings.Contains(rejected.Result.Content[0].Text, "workspace is unavailable") {
		t.Fatalf("cross-project handoff was not rejected: %+v", rejected.Result)
	}
	firstDir, err1 := delegatedTestDirectory(f.a.store, local.Conversation)
	secondDir, err2 := delegatedTestDirectory(f.a.store, second.Conversation)
	if err1 != nil || err2 != nil || firstDir == secondDir {
		t.Fatalf("different projects shared directories: %q %q, %v %v", firstDir, secondDir, err1, err2)
	}
	body = m.execute(t, "delegate", map[string]any{"server": f.peer, "project": f.project, "agent": "codex", "message": "Review remotely", "request_id": "mixed-remote", "wait_seconds": 3}, allowFederationCodeMode).data(t)
	if err := json.Unmarshal(body, &remote); err != nil || remote.Text != "Remote answer" {
		t.Fatalf("remote task via the same tool: %s, %v", body, err)
	}
	for server, task := range map[string]remoteAgentMCPTask{localAgentServer: local, f.peer: remote} {
		body = m.execute(t, "task", map[string]string{"server": server, "task_id": task.ID}, nil).data(t)
		if !strings.Contains(string(body), task.Text) {
			t.Fatalf("task refresh omitted final answer: %s", body)
		}
	}
	calls := m.execute(t, "calls", map[string]string{}, nil).data(t)
	if !strings.Contains(string(calls), remote.ID) || !strings.Contains(string(calls), local.ID) {
		t.Fatalf("mixed receipts missing: %s", calls)
	}
}

func TestLocalDelegationDeclinedDoesNotCreateChild(t *testing.T) {
	t.Parallel()
	m := newLocalDelegationCapabilityFixture(t, &fakeRunner{})
	response := m.execute(t, "delegate", map[string]string{"server": "local", "project": m.project, "agent": "codex", "message": "Implement", "request_id": "local-declined"}, func(chatmodel.ApprovalRequest) bool { return false })
	if !response.Result.IsError || !strings.Contains(response.Result.Content[0].Text, "declined") {
		t.Fatalf("decline: %+v", response.Result)
	}
	for _, table := range []string{"local_delegation_chats", "federation_agent_tasks", "federation_agent_calls"} {
		var count int
		if err := m.a.store.db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("decline mutated %s: %d %v", table, count, err)
		}
	}
}

func TestLocalDelegationContinuationKeepsHistoryAndWaitsBeyondRemoteHop(t *testing.T) {
	localSessionHomes(t)
	runner := &localDelegationTestRunner{started: make(chan agent.AgentRequest, 2), first: make(chan struct{})}
	m := newLocalDelegationCapabilityFixture(t, runner)
	cookie, csrf := loginRequest(t, m.a, m.identity.User.Username)
	var original, continued remoteAgentMCPTask
	start := func(request string, body map[string]any, out *remoteAgentMCPTask) {
		body["server"], body["project"], body["agent"], body["request_id"] = "local", m.project, "claude", request
		data := m.execute(t, "delegate", body, allowFederationCodeMode).data(t)
		if err := json.Unmarshal(data, out); err != nil || out.ID == "" {
			t.Fatalf("task response %s: %v", data, err)
		}
	}
	start("fixture-first", map[string]any{"message": "Initial assignment", "wait_seconds": 2}, &original)
	first := <-runner.started
	if original.Status != "completed" {
		t.Fatalf("unexpected first task: %+v", original)
	}
	path := writeWorktreeTranscript(t, "delegate-history", original.Conversation, first.WorkingDirectory)
	if err := m.a.store.setNativeSession(original.Conversation, original.Conversation, path, true); err != nil {
		t.Fatal(err)
	}
	start("fixture-next", map[string]any{"message": "Continue with the result", "conversation_id": original.Conversation}, &continued)
	second := <-runner.started
	if second.WorkingDirectory != first.WorkingDirectory || second.ChatID != first.ChatID || second.NativeSessionPath != path {
		t.Fatalf("continued task changed workspace or conversation: %+v", second)
	}
	resp := apiRequest(m.a, "GET", "/api/chats/"+original.Conversation, "", cookie, csrf)
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "worktree answer") || !strings.Contains(resp.Body.String(), "Continue with the result") {
		t.Fatalf("running continuation lost history: %d %s", resp.Code, resp.Body.String())
	}
	timer := time.AfterFunc(5500*time.Millisecond, func() { close(runner.first) })
	defer timer.Stop()
	result := m.execute(t, "task", map[string]any{"server": "local", "task_id": continued.ID, "wait_seconds": 8}, nil).data(t)
	if !strings.Contains(string(result), "Continuation done") {
		t.Fatalf("local wait returned before the task finished: %s", result)
	}
}

func TestLocalDelegationCannotResumeWhileSameConversationIsReaping(t *testing.T) {
	t.Parallel()
	runner := &localDelegationTestRunner{started: make(chan agent.AgentRequest, 2), first: make(chan struct{}), reaping: make(chan struct{}), reap: make(chan struct{})}
	m := newLocalDelegationCapabilityFixture(t, runner)
	t.Cleanup(func() {
		select {
		case <-runner.reap:
		default:
			close(runner.reap)
		}
	})
	cookie, csrf := loginRequest(t, m.a, m.identity.User.Username)
	args := map[string]string{"server": localAgentServer, "project": m.project, "agent": "codex", "message": "Implement", "request_id": "initial-child"}
	var task remoteAgentMCPTask
	if body := m.execute(t, "delegate", args, allowFederationCodeMode).data(t); json.Unmarshal(body, &task) != nil || task.Status != "running" {
		t.Fatalf("start: %s", body)
	}
	started := <-runner.started
	resp := apiRequest(m.a, "POST", "/api/chats/"+task.Conversation+"/stop", fmt.Sprintf(`{"turn_id":%q}`, started.TurnID), cookie, csrf)
	if resp.Code != 200 {
		t.Fatalf("stop: %d %s", resp.Code, resp.Body.String())
	}
	select {
	case <-runner.reaping:
	case <-time.After(3 * time.Second):
		t.Fatal("child runner did not start reaping")
	}
	args["message"], args["request_id"], args["conversation_id"] = "Follow up", "resumed-child", task.Conversation
	if result := m.execute(t, "delegate", args, allowFederationCodeMode); !result.Result.IsError || !strings.Contains(result.Result.Content[0].Text, "already has a running turn") {
		t.Fatalf("same conversation accepted before cleanup: %+v", result.Result)
	}
	close(runner.reap)
	m.a.turns.Wait()
	if body := m.execute(t, "delegate", args, allowFederationCodeMode).data(t); json.Unmarshal(body, &task) != nil || task.ID == "" || task.Status == "failed" {
		t.Fatalf("did not accept the same request again after cleanup: %s", body)
	}
	if req := <-runner.started; req.ChatID != started.ChatID || req.WorkingDirectory != started.WorkingDirectory {
		t.Fatalf("resumed a different conversation or directory: %+v", req)
	}
}

func (r *localDelegationTestRunner) DeleteSession(context.Context, agent.AgentRequest) error {
	return nil
}

func TestLocalDelegationParentDeletionWaitsAndKeepsWorkspace(t *testing.T) {
	t.Parallel()
	runner := &localDelegationTestRunner{started: make(chan agent.AgentRequest, 1), first: make(chan struct{}), reaping: make(chan struct{}), reap: make(chan struct{})}
	m := newLocalDelegationCapabilityFixture(t, runner)
	project, err := m.a.store.Project(m.project)
	if err != nil {
		t.Fatal(err)
	}
	worktree := setupDelegationWorktree(t, project, "keep-after-parent-delete")
	page, err := m.a.store.delegationWorkspacePage(t.Context(), project, "", 1)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("list worktrees: %+v %v", page, err)
	}
	cookie, csrf := loginRequest(t, m.a, m.identity.User.Username)
	var task remoteAgentMCPTask
	body := m.execute(t, "delegate", map[string]string{"server": "local", "project": m.project, "agent": "codex", "message": "Implement", "request_id": "local-deletion", "workspace_id": page.Items[0].ID}, allowFederationCodeMode).data(t)
	if err := json.Unmarshal(body, &task); err != nil || task.Status != "running" {
		t.Fatalf("start: %s %v", body, err)
	}
	run := <-runner.started
	if run.WorkingDirectory != worktree {
		t.Fatalf("child selected %q, want worktree %q", run.WorkingDirectory, worktree)
	}
	writeSessionFile(t, worktree, "data.txt", "keep this file")
	t.Cleanup(func() {
		select {
		case <-runner.reap:
		default:
			close(runner.reap)
		}
	})
	m.release()
	if err := m.a.store.FinishTurn(m.origin, m.turn, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- apiRequest(m.a, "POST", "/api/chats/"+m.origin+"/delete", "{}", cookie, csrf) }()
	select {
	case <-runner.reaping:
	case resp := <-done:
		t.Fatalf("deletion did not stop the child: %d %s", resp.Code, resp.Body.String())
	case <-time.After(3 * time.Second):
		t.Fatal("deletion did not cancel the running child")
	}
	if _, err := os.Stat(run.WorkingDirectory); err != nil {
		t.Fatalf("workspace removed while the runner was reaping: %v", err)
	}
	close(runner.reap)
	select {
	case resp := <-done:
		if resp.Code != http.StatusOK {
			t.Fatalf("delete: %d %s", resp.Code, resp.Body.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("delete did not finish after runner exited")
	}
	if got, err := os.ReadFile(filepath.Join(worktree, "data.txt")); err != nil || string(got) != "keep this file" {
		t.Fatalf("parent deletion did not preserve working files: %q %v", got, err)
	}
	if current, err := m.a.store.resolveDelegationWorkspace(t.Context(), project, page.Items[0].ID); err != nil || current.Directory != worktree {
		t.Fatalf("parent deletion did not preserve the registered worktree: %+v %v", current, err)
	}
	if _, ok := m.a.store.getSession(task.Conversation); ok {
		t.Fatal("child conversation survived deletion")
	}
	if _, ok := m.a.store.getSession(m.origin); ok {
		t.Fatal("parent conversation survived deletion")
	}
}

func TestLocalDelegationOwnersCanDeleteTheirOwnChildrenOfSharedChat(t *testing.T) {
	t.Parallel()
	runner := &localDelegationTestRunner{started: make(chan agent.AgentRequest, 2), first: make(chan struct{}), reaping: make(chan struct{}), reap: make(chan struct{})}
	m := newLocalDelegationCapabilityFixture(t, runner)
	t.Cleanup(func() {
		select {
		case <-runner.reap:
		default:
			close(runner.reap)
		}
	})
	other := testUser(t, m.a.store, "delegation-collaborator")
	project, _ := m.a.store.Project(m.project)
	project.SharedChats = true
	project.Members = []string{m.identity.User.ID, other.ID}
	if _, err := m.a.store.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	ownerCookie, ownerCSRF := loginRequest(t, m.a, m.identity.User.Username)
	otherCookie, otherCSRF := loginRequest(t, m.a, other.Username)
	_, otherIdentity, err := m.a.store.login(other.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	start := func(f federationCodeModeFixture, name, prompt string) remoteAgentMCPTask {
		t.Helper()
		body := f.execute(t, "delegate", map[string]string{"server": localAgentServer, "project": f.project, "agent": "codex", "message": prompt, "request_id": name}, allowFederationCodeMode).data(t)
		var task remoteAgentMCPTask
		if err := json.Unmarshal(body, &task); err != nil || task.ID == "" {
			t.Fatalf("delegate: %s %v", body, err)
		}
		f.release()
		if err := f.a.store.FinishTurn(f.origin, f.turn, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
			t.Fatal(err)
		}
		return task
	}
	first := start(m, "owner-task", "Initial")
	m.a.turns.Wait()
	second := start(newFederationCodeModeFixture(t, remoteFixture{a: m.a, identity: otherIdentity, project: m.project, origin: m.origin}), "collaborator-task", "Implement")
	<-runner.started
	<-runner.started
	parentPath := "/api/chats/" + m.origin + "/delete"
	childPath := "/api/chats/" + second.Conversation
	for _, response := range []*httptest.ResponseRecorder{
		apiRequest(m.a, "POST", parentPath, "{}", ownerCookie, ownerCSRF),
		apiRequest(m.a, "POST", parentPath, "{}", otherCookie, otherCSRF),
	} {
		if response.Code != http.StatusForbidden {
			t.Fatalf("a collaborator could remove another user's child: %d %s", response.Code, response.Body.String())
		}
	}
	if w := apiRequest(m.a, "POST", childPath+"/delete", "{}", ownerCookie, ownerCSRF); w.Code != http.StatusNotFound {
		t.Fatalf("parent owner could remove another user's child: %d %s", w.Code, w.Body.String())
	}
	if w := apiRequest(m.a, "GET", childPath, "", otherCookie, otherCSRF); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"can_delete":true`) || !strings.Contains(w.Body.String(), `"can_edit":false`) {
		t.Fatalf("child owner did not receive separate deletion capability: %d %s", w.Code, w.Body.String())
	}
	deleted := make(chan *httptest.ResponseRecorder, 1)
	go func() { deleted <- apiRequest(m.a, "POST", childPath+"/delete", "{}", otherCookie, otherCSRF) }()
	select {
	case <-runner.reaping:
	case w := <-deleted:
		t.Fatalf("delete returned before the runner reaped: %d %s", w.Code, w.Body.String())
	case <-time.After(3 * time.Second):
		t.Fatal("delete did not stop the runner")
	}
	close(runner.reap)
	select {
	case w := <-deleted:
		if w.Code != http.StatusOK {
			t.Fatalf("delete child: %d %s", w.Code, w.Body.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("child deletion did not finish")
	}
	var receipts int
	if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_calls WHERE peer_id=? AND request_id=?`, localAgentServer, second.RequestID).Scan(&receipts); err != nil || receipts != 0 {
		t.Fatalf("child deletion left its call receipt: %d %v", receipts, err)
	}
	if _, ok := m.a.store.getSession(first.Conversation); !ok {
		t.Fatal("child deletion touched a different user's conversation")
	}
	if w := apiRequest(m.a, "POST", parentPath, "{}", ownerCookie, ownerCSRF); w.Code != http.StatusOK {
		t.Fatalf("owner still could not delete shared parent: %d %s", w.Code, w.Body.String())
	}
}

func delegatedTestDirectory(store *Store, id string) (string, error) {
	var dir string
	err := store.db.QueryRow(`SELECT directory FROM session_workspaces WHERE session_id=?`, id).Scan(&dir)
	return dir, err
}

func TestLocalDelegationCLIUsesProjectPermissionsAndHumanApproval(t *testing.T) {
	localSessionHomes(t)
	codex := newAgentFixture(t, chatmodel.BackendCodex)
	claude := newAgentFixture(t, chatmodel.BackendClaude)
	runner := newTestRunner(t)
	runner.ConfigureBinaries(map[chatmodel.Backend]string{codex.Backend: codex.Binary, claude.Backend: claude.Binary})
	m := newLocalDelegationFixture(t, runner)
	if err := m.a.store.saveProjectPermissionMode(m.project, claude.Backend, "manual"); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := loginRequest(t, m.a, m.identity.User.Username)
	call := func(args map[string]any) remoteAgentMCPTask {
		t.Helper()
		args["server"], args["project"], args["wait_seconds"] = localAgentServer, m.project, 5
		data := m.execute(t, "delegate", args, func(approval chatmodel.ApprovalRequest) bool {
			want := "ask"
			if args["agent"] == claude.Backend {
				want = "manual"
			}
			if !strings.Contains(approval.Detail, fmt.Sprintf("permission mode: %q", want)) || !strings.Contains(approval.Detail, "Project directory") {
				t.Errorf("confirmation omitted native permissions or execution directory: %s", approval.Detail)
			}
			return true
		}).data(t)
		var task remoteAgentMCPTask
		if err := json.Unmarshal(data, &task); err != nil {
			t.Fatalf("delegate: %s %v", data, err)
		}
		return task
	}
	implementation := call(map[string]any{"agent": codex.Backend, "message": "Implement the change", "request_id": "native-impl"})
	if implementation.Status != "completed" || fixtureCount(t, codex, "turn/start") != 1 {
		t.Fatalf("Codex did not run an ordinary child turn: %+v", implementation)
	}
	review := call(map[string]any{"agent": claude.Backend, "message": "Review the change (permission-test)", "request_id": "native-review"})
	if review.Status != "awaiting_approval" || review.Conversation == implementation.Conversation {
		t.Fatalf("Claude did not reach native approval in its own conversation: %+v", review)
	}
	first, err := delegatedTestDirectory(m.a.store, implementation.Conversation)
	if second, nextErr := delegatedTestDirectory(m.a.store, review.Conversation); err != nil || nextErr != nil || second != first {
		t.Fatalf("CLI handoff did not use the same project directory: %q %q (%v, %v)", first, second, err, nextErr)
	}
	post := func(request federationAgentPayload) []byte {
		t.Helper()
		request.OriginChat, request.TaskID = m.origin, review.ID
		body, _ := json.Marshal(remoteAgentOperation{Server: localAgentServer, federationAgentPayload: request})
		response := apiRequest(m.a, http.MethodPost, "/api/federation/agents", string(body), cookie, csrf)
		if response.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", request.Operation, response.Code, response.Body.String())
		}
		return response.Body.Bytes()
	}
	var task remoteAgentTask
	if err := json.Unmarshal(post(federationAgentPayload{Operation: "task"}), &task); err != nil || task.Approval == nil || task.Status != "awaiting_approval" {
		t.Fatalf("Agent Calls did not expose the native approval: %+v %v", task, err)
	}
	post(federationAgentPayload{Operation: "approve", Approval: &approvalInput{ID: task.Approval.ID, TurnID: task.TurnID, Allow: true}})
	result := m.execute(t, "task", map[string]any{"server": localAgentServer, "task_id": review.ID, "wait_seconds": 5}, nil).data(t)
	if err := json.Unmarshal(result, &review); err != nil || review.Status != "completed" {
		t.Fatalf("human approval did not resume Claude: %s %v", result, err)
	}
	var usedProjectMode, approved bool
	for _, entry := range fixtureLog(t, claude) {
		if entry["method"] == "user" && entry["permission_mode"] == "manual" {
			usedProjectMode = true
		}
		if entry["method"] == "permission-reply" {
			reply, _ := json.Marshal(entry["value"])
			approved = strings.Contains(string(reply), `"behavior":"allow"`)
		}
	}
	if !usedProjectMode || !approved {
		t.Fatalf("provider did not use project permission and human decision: mode=%t, approved=%t", usedProjectMode, approved)
	}
}

func TestLocalDelegationRejectsPermissionChangedDuringConfirmation(t *testing.T) {
	t.Parallel()
	m := newLocalDelegationCapabilityFixture(t, &fakeRunner{})
	response := m.execute(t, "delegate", map[string]string{"server": "local", "project": m.project, "agent": "codex", "message": "Implement", "request_id": "changed-mode"}, func(approval chatmodel.ApprovalRequest) bool {
		if !strings.Contains(approval.Detail, `permission mode: "ask"`) {
			t.Errorf("did not show the original mode: %s", approval.Detail)
		}
		if err := m.a.store.saveProjectPermissionMode(m.project, chatmodel.BackendCodex, "fullAccess"); err != nil {
			t.Error(err)
		}
		return true
	})
	if !response.Result.IsError || !strings.Contains(response.Result.Content[0].Text, "permission mode changed") {
		t.Fatalf("approval started a task with a different mode: %+v", response.Result)
	}
	if _, err := os.Stat(filepath.Join(m.a.store.Root(), "delegation-workspaces")); !os.IsNotExist(err) {
		t.Fatalf("a changed mode left a workspace behind: %v", err)
	}
}

func TestLocalDelegationUnstartedContinuationRequiresFreshApprovalAndCanRetry(t *testing.T) {
	t.Parallel()
	runner := &localDelegationTestRunner{started: make(chan agent.AgentRequest, 3)}
	m := newLocalDelegationCapabilityFixture(t, runner)
	readTask := func(result federationCodeModeResponse) remoteAgentMCPTask {
		t.Helper()
		var task remoteAgentMCPTask
		if data := result.data(t); json.Unmarshal(data, &task) != nil || task.ID == "" {
			t.Fatalf("invalid task: %s", data)
		}
		return task
	}
	args := map[string]any{"server": localAgentServer, "project": m.project, "agent": "codex", "message": "Initial", "request_id": "initial-child", "wait_seconds": 3}
	original := readTask(m.execute(t, "delegate", args, allowFederationCodeMode))
	m.a.turns.Wait()
	<-runner.started
	args["request_id"], args["message"], args["conversation_id"], args["collaboration"] = "retry-continuation", "Follow up", original.Conversation, "retry-group"
	if _, err := m.a.store.db.Exec(`CREATE TEMP TRIGGER refuse_first_start BEFORE UPDATE OF state ON federation_agent_tasks
		WHEN NEW.state='running' AND NEW.request_id='retry-continuation' BEGIN SELECT RAISE(ABORT,'fixture refuses turn commit'); END`); err != nil {
		t.Fatal(err)
	}
	failed := readTask(m.execute(t, "delegate", args, allowFederationCodeMode))
	if failed.Status != "failed" || failed.Conversation != original.Conversation || !strings.Contains(failed.Error, "fixture refuses turn commit") || len(runner.started) != 0 {
		t.Fatalf("continuation was not refused before launch: %+v", failed)
	}
	var count int
	if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_collaborators WHERE task_id=?`, failed.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unstarted task occupied a collaboration slot: %d %v", count, err)
	}
	if _, err := m.a.store.db.Exec(`DROP TRIGGER refuse_first_start`); err != nil {
		t.Fatal(err)
	}
	args["message"] = "Different input"
	if result := m.execute(t, "delegate", args, nil); !result.Result.IsError || !strings.Contains(result.Result.Content[0].Text, "different input") {
		t.Fatalf("retry lost the original request fingerprint: %+v", result.Result)
	}
	args["message"] = "Follow up"
	if result := m.execute(t, "delegate", args, func(chatmodel.ApprovalRequest) bool { return false }); !result.Result.IsError || len(runner.started) != 0 {
		t.Fatalf("rejected approval still started the continuation: %+v", result.Result)
	}
	// 模拟旧版本未清理失败的协作绑定，再从新的父回合重试。
	m.release()
	if err := m.a.store.FinishTurn(m.origin, m.turn, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	if _, err := m.a.store.db.Exec(`INSERT INTO federation_agent_collaborators
		(server_id,request_id,task_id,origin_chat,origin_turn,user_id,login_hash,label,peer_generation,backend,project_id)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`, localAgentServer, failed.RequestID, failed.ID, m.origin, m.turn, m.identity.User.ID, m.identity.TokenHash, "retry-group", "", chatmodel.BackendCodex, m.project); err != nil {
		t.Fatal(err)
	}
	m = newFederationCodeModeFixture(t, m.remoteFixture)
	retried := readTask(m.execute(t, "delegate", args, allowFederationCodeMode))
	if retried.ID != failed.ID || retried.Conversation != original.Conversation || retried.Status != "completed" || len(runner.started) != 1 {
		t.Fatalf("confirmed retry did not start exactly once on the original conversation: %+v", retried)
	}
	var collaborationTurn string
	if err := m.a.store.db.QueryRow(`SELECT origin_turn FROM federation_agent_collaborators WHERE task_id=?`, retried.ID).Scan(&collaborationTurn); err != nil || collaborationTurn != m.turn {
		t.Fatalf("retry used obsolete collaboration scope: %s %v", collaborationTurn, err)
	}
	if replayed := readTask(m.execute(t, "delegate", args, nil)); replayed.ID != retried.ID || len(runner.started) != 1 {
		t.Fatalf("already-started continuation was not replayed: %+v", replayed)
	}
}

type localDelegationGuardRunner struct {
	*agent.CLIRunner
	beforeSubmit func() error
}

func (r *localDelegationGuardRunner) Run(ctx context.Context, req agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	guard := req.BeforeTranscript
	req.BeforeTranscript = func(ctx context.Context) error {
		if err := r.beforeSubmit(); err != nil {
			return err
		}
		return guard(ctx)
	}
	return r.CLIRunner.Run(ctx, req, emit)
}

func TestLocalDelegationRejectsTightenedPermissionsBeforeSendingPrompt(t *testing.T) {
	localSessionHomes(t)
	fixture := newAgentFixture(t, chatmodel.BackendCodex)
	runner := &localDelegationGuardRunner{CLIRunner: newTestRunner(t)}
	runner.ConfigureBinaries(map[chatmodel.Backend]string{fixture.Backend: fixture.Binary})
	m := newLocalDelegationCapabilityFixture(t, runner)
	if err := m.a.store.saveProjectPermissionMode(m.project, fixture.Backend, "fullAccess"); err != nil {
		t.Fatal(err)
	}
	runner.beforeSubmit = func() error { return m.a.store.saveProjectPermissionMode(m.project, fixture.Backend, "ask") }
	body := m.execute(t, "delegate", map[string]any{"server": localAgentServer, "project": m.project, "agent": fixture.Backend, "message": "Do not send", "request_id": "tightened-mode", "wait_seconds": 5}, func(approval chatmodel.ApprovalRequest) bool {
		if !strings.Contains(approval.Detail, `permission mode: "fullAccess"`) {
			t.Errorf("unexpected approval: %s", approval.Detail)
		}
		return true
	}).data(t)
	var task remoteAgentMCPTask
	if err := json.Unmarshal(body, &task); err != nil || task.Status != "failed" || !strings.Contains(task.Error, "permission mode changed") || fixtureCount(t, fixture, "turn/start") != 0 {
		t.Fatalf("provider submission was not blocked after the mode tightened: %s %v", body, err)
	}
}

func TestLocalDelegationAdmissionFailureDoesNotTouchProject(t *testing.T) {
	t.Parallel()
	m := newLocalDelegationCapabilityFixture(t, &fakeRunner{})
	project, err := m.a.store.Project(m.project)
	if err != nil {
		t.Fatal(err)
	}
	writeSessionFile(t, project.Path, "input.txt", "original file")
	if _, err := m.a.store.db.Exec(`CREATE TEMP TRIGGER refuse_delegation BEFORE INSERT ON local_delegation_chats
		BEGIN SELECT RAISE(ABORT,'fixture refuses late admission'); END`); err != nil {
		t.Fatal(err)
	}
	response := m.execute(t, "delegate", map[string]string{"server": "local", "project": m.project, "agent": "codex", "message": "Inspect", "request_id": "fixture-late-admission"}, allowFederationCodeMode)
	if !response.Result.IsError || !strings.Contains(response.Result.Content[0].Text, "fixture refuses late admission") {
		t.Fatalf("expected late admission error: %+v", response.Result)
	}
	if body, err := os.ReadFile(filepath.Join(project.Path, "input.txt")); err != nil || string(body) != "original file" {
		t.Fatalf("failed admission changed the project: %q %v", body, err)
	}
	var children int
	if err := m.a.store.db.QueryRow(`SELECT count(*) FROM local_delegation_chats WHERE origin_chat=?`, m.origin).Scan(&children); err != nil || children != 0 {
		t.Fatalf("failed admission retained a child: %d %v", children, err)
	}
}
