package workspace

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestLocalStructuredWorkBudgetsRequiredChecks(t *testing.T) {
	t.Parallel()
	var checks []agentWorkCheckRequirement
	for _, id := range []string{"lint", "unit", "build", "integration", "race", "smoke"} {
		checks = append(checks, agentWorkCheckRequirement{ID: id, Description: strings.Repeat("x", 230), Sources: []string{"human_confirmed"}})
	}
	m, item, _, _ := workCandidateFixtureWithChecks(t, checks)
	args := map[string]any{"server": "local", "project": m.project, "agent": "codex", "message": strings.Repeat("a", 2900), "request_id": chatmodel.NewID(), "work": item.agentWorkAssignmentRef}
	if !m.execute(t, "delegate", args, nil).Result.IsError {
		t.Fatal("未在审批前拒绝含检查合同后超过 4 KiB 的委派")
	}
	args["message"] = "Review"
	m.execute(t, "delegate", args, func(approval chatmodel.ApprovalRequest) bool {
		if !strings.Contains(approval.Detail, string(mustJSON(t, checks))) {
			t.Fatal("确认详情与 Worker 的冻结检查合同不符")
		}
		return true
	}).data(t)
	m.a.turns.Wait()
}

func TestLocalStructuredWorkPinsContextAndReports(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 2), advance: make(chan struct{}, 2)}
	m := newLocalDelegationCapabilityFixture(t, runner)
	store, user := m.a.store, m.identity.User.ID
	if err := store.SaveDelegationPreferences(user, DelegationPreferences{AutoDelegate: true}); err != nil {
		t.Fatal(err)
	}
	call := func(config *agent.MCPServer, name string, args any) federationCodeModeResponse {
		t.Helper()
		body, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		response := testCodeModeCapability(t.Context(), m.a, config, "work."+name, body)
		var out federationCodeModeResponse
		if err := json.Unmarshal(response.Body.Bytes(), &out); err != nil || len(out.Result.Content) != 1 {
			t.Fatalf("work.%s: %s (%v)", name, response.Body, err)
		}
		return out
	}
	deny := func(out federationCodeModeResponse) {
		t.Helper()
		if !out.Result.IsError {
			t.Fatalf("unexpected success: %s", out.Result.Structured.Result)
		}
	}
	specInput := map[string]any{"goal": "Review status", "scope": "Source only", "acceptance": "Explain what changed", "input_excerpt": "invented excerpt"}
	deny(call(m.config, "save_spec", specInput))
	specInput["input_excerpt"] = "Review the remote project"
	var spec agentWorkSpec
	if err := json.Unmarshal(call(m.config, "save_spec", specInput).data(t), &spec); err != nil || spec.Revision != 1 || spec.InputTurn != m.turn {
		t.Fatalf("spec: %+v (%v)", spec, err)
	}
	other, err := store.CreateChat(user, m.project, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	otherFixture := newFederationCodeModeFixture(t, remoteFixture{a: m.a, identity: m.identity, project: m.project, origin: other.ID})
	deny(call(otherFixture.config, "read_spec", map[string]any{"work_id": spec.WorkID}))
	newItem := func(specRevision int, name string, dependencies ...string) agentWorkItem {
		t.Helper()
		args := map[string]any{"work_id": spec.WorkID, "spec_revision": specRevision, "deliverable": name, "required": true, "agent": "codex"}
		if len(dependencies) != 0 {
			args["dependency_report_ids"] = dependencies
		}
		var item agentWorkItem
		if err := json.Unmarshal(call(m.config, "save_item", args).data(t), &item); err != nil || item.ItemRevision != 1 {
			t.Fatalf("item: %+v (%v)", item, err)
		}
		return item
	}
	item := newItem(1, "Inspect the initial state")
	delegateArgs := func(item agentWorkItem) map[string]any {
		return map[string]any{"server": "local", "project": m.project, "agent": "codex", "message": "Analyze this item", "request_id": chatmodel.NewID(), "work": item.agentWorkAssignmentRef}
	}
	remoteArgs := delegateArgs(item)
	remoteArgs["server"] = chatmodel.NewID()
	deny(m.execute(t, "delegate", remoteArgs, nil))
	decline := m.execute(t, "delegate", delegateArgs(item), func(approval chatmodel.ApprovalRequest) bool {
		if !strings.Contains(approval.Detail, spec.Input) || !strings.Contains(approval.Detail, item.Deliverable) {
			t.Fatalf("confirmation omitted actual shared context: %s", approval.Detail)
		}
		return false
	})
	deny(decline)
	start := func(args map[string]any) (remoteAgentMCPTask, agent.AgentRequest) {
		t.Helper()
		var task remoteAgentMCPTask
		if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &task); err != nil || task.Status != "running" {
			t.Fatalf("delegation: %+v (%v)", task, err)
		}
		select {
		case req := <-runner.started:
			if req.MCP == nil || task.TurnID != req.TurnID || !strings.Contains(req.Prompt, "work.get_spec") || strings.Contains(req.Prompt, spec.Input) {
				t.Fatalf("unexpected work prompt or grant: %+v", req)
			}
			return task, req
		case <-time.After(3 * time.Second):
			t.Fatal("Worker did not start")
			return remoteAgentMCPTask{}, agent.AgentRequest{}
		}
	}
	first, req := start(delegateArgs(item))
	specInput["work_id"], specInput["revision"], specInput["goal"] = spec.WorkID, 1, "Revised goal"
	delete(specInput, "input_excerpt")
	call(m.config, "save_spec", specInput).data(t)
	deny(call(m.config, "save_spec", specInput))
	deny(m.execute(t, "delegate", delegateArgs(item), nil))
	status, body := childTaskMessageRPC(t, req.MCP, "execute", map[string]string{"code": `return await api.call("work.get_spec", {});`})
	var response federationCodeModeResponse
	if status != 200 || json.Unmarshal(body, &response) != nil {
		t.Fatalf("Worker MCP: %d %s", status, body)
	}
	var frozen agentWorkSpec
	if err := json.Unmarshal(response.data(t), &frozen); err != nil || !reflect.DeepEqual(frozen, spec) {
		t.Fatalf("Worker did not receive its frozen revision: %+v (%v)", frozen, err)
	}
	deny(call(req.MCP, "get_spec", map[string]any{"work_id": spec.WorkID}))
	deny(call(req.MCP, "save_item", map[string]any{}))
	deny(call(req.MCP, "submit_report", map[string]any{"status": "ready", "completed": "Draft", "remaining": "Checks"}))
	deny(call(req.MCP, "submit_report", map[string]any{"status": "ready", "completed": "Draft", "turn_id": first.TurnID}))
	var report agentWorkReport
	deny(call(req.MCP, "submit_report", map[string]any{"status": "ready", "completed": "Initial review"}))
	deny(call(req.MCP, "submit_report", map[string]any{"status": "no_work", "reason": "Already covered"}))
	if err := json.Unmarshal(call(req.MCP, "submit_report", map[string]any{"status": "ready", "completed": "Initial review", "checks": "Reviewed source", "candidate": "Review output v1", "evidence": "Findings in output"}).data(t), &report); err != nil ||
		report.Source != "worker_report" || report.TaskID != first.ID || report.TurnID != first.TurnID {
		t.Fatalf("report attribution: %+v (%v)", report, err)
	}
	call(req.MCP, "submit_report", map[string]any{"status": "blocked", "reason": "Need another input"}).data(t)
	args := map[string]any{"task_id": first.ID, "turn_id": first.TurnID, "limit": 1}
	var page struct {
		Items []agentWorkReport
		Next  int64
	}
	if err := json.Unmarshal(call(m.config, "reports", args).data(t), &page); err != nil || len(page.Items) != 1 || page.Items[0].Status != "blocked" || page.Next == 0 {
		t.Fatalf("report page: %+v (%v)", page, err)
	}
	unsharedID := page.Items[0].ID
	args["before"] = page.Next
	if err := json.Unmarshal(call(m.config, "reports", args).data(t), &page); err != nil || len(page.Items) != 1 || page.Items[0].ID != report.ID {
		t.Fatalf("older report page: %+v (%v)", page, err)
	}
	deny(call(otherFixture.config, "reports", args))
	second, secondReq := start(delegateArgs(newItem(2, "Check the follow-up", report.ID)))
	deny(call(secondReq.MCP, "get_dependency", map[string]any{"report_id": unsharedID}))
	var dependency agentWorkReport
	if err := json.Unmarshal(call(secondReq.MCP, "get_dependency", map[string]any{"report_id": report.ID}).data(t), &dependency); err != nil || dependency != report {
		t.Fatalf("wrong shared dependency: %+v (%v)", dependency, err)
	}
	raw, err := m.a.remoteAgentCalls(t.Context(), user, m.origin, true)
	var calls []remoteAgentCall
	if err != nil || json.Unmarshal(raw, &calls) != nil || len(calls) != 2 {
		t.Fatalf("call projection: %s (%v)", raw, err)
	}
	for _, c := range calls {
		if c.Task.Status != "running" || c.Task.ID == first.ID && (c.WorkReport == nil || c.WorkReport.ID != unsharedID) ||
			c.Task.ID == second.ID && c.WorkReport != nil {
			t.Fatalf("report altered execution state or was attached to another task: %+v", c)
		}
	}
	var executions struct{ Items []agentWorkExecutionRef }
	if err := json.Unmarshal(call(m.config, "executions", item.agentWorkAssignmentRef).data(t), &executions); err != nil ||
		len(executions.Items) != 1 || executions.Items[0] != (agentWorkExecutionRef{Server: localAgentServer, TaskID: first.ID, TurnID: first.TurnID, Conversation: first.Conversation}) {
		t.Fatalf("execution references: %+v (%v)", executions, err)
	}
	deny(call(req.MCP, "parent_summary", map[string]any{"task_id": first.ID, "turn_id": first.TurnID, "status": "progress", "completed": "Forged summary"}))
	deny(call(m.config, "parent_summary", map[string]any{"task_id": first.ID, "turn_id": chatmodel.NewID(), "status": "progress", "completed": "Wrong execution"}))
	var summary agentWorkReport
	if err := json.Unmarshal(call(m.config, "parent_summary", map[string]any{"task_id": first.ID, "turn_id": first.TurnID, "status": "progress", "completed": "Parent observation"}).data(t), &summary); err != nil || summary.Source != "parent_summary" || summary.EvidenceSource != "worker_claim" {
		t.Fatalf("summary attribution: %+v (%v)", summary, err)
	}
	var blockedPage struct{ Items []agentWorkReport }
	if err := json.Unmarshal(call(m.config, "reports", map[string]any{"task_id": first.ID, "turn_id": first.TurnID, "limit": 4}).data(t), &blockedPage); err != nil {
		t.Fatal(err)
	}
	for _, r := range blockedPage.Items {
		if r.ResolvedBy != "" {
			t.Fatalf("ordinary summary resolved a failure: %+v", r)
		}
	}
	carry := map[string]any{"item_id": item.ItemID, "from_item_revision": 1, "to_item_revision": 2, "report_id": report.ID, "reason": "Explicitly re-use historical source findings"}
	revisedInput := map[string]any{"work_id": spec.WorkID, "spec_revision": 2, "item_id": item.ItemID, "item_revision": 1, "deliverable": item.Deliverable, "required": true, "agent": "codex"}
	var revised agentWorkItem
	if err := json.Unmarshal(call(m.config, "save_item", revisedInput).data(t), &revised); err != nil || revised.ItemRevision != 2 {
		t.Fatalf("revised item: %+v (%v)", revised, err)
	}
	var carried agentWorkRelation
	if err := json.Unmarshal(call(m.config, "carry_forward", carry).data(t), &carried); err != nil || carried.FromSpec != 1 || carried.ToSpec != 2 || carried.Acceptance {
		t.Fatalf("explicit carry: %+v (%v)", carried, err)
	}
	carry["report_id"] = unsharedID
	deny(call(m.config, "carry_forward", carry))
	source := agentWorkExecutionRef{Server: "local", TaskID: first.ID, TurnID: first.TurnID}
	deny(call(m.config, "replace_execution", agentWorkReplaceInput{Source: source, Target: agentWorkExecutionRef{Server: "local", TaskID: second.ID, TurnID: second.TurnID}, Reason: "Unrelated item"}))
	deny(call(m.config, "replace_execution", agentWorkReplaceInput{Source: source, Target: agentWorkExecutionRef{Server: "local", TaskID: chatmodel.NewID(), TurnID: chatmodel.NewID()}, Reason: "Not admitted"}))
	third, _ := start(delegateArgs(revised))
	if _, err := store.db.Exec(`UPDATE agent_delegation_executions SET stop_state='unconfirmed',stop_attempt='original-stop',stop_reason='Still unknown' WHERE user_id=? AND origin_chat=? AND peer_id='local' AND task_id=? AND turn_id=?`, user, m.origin, first.ID, first.TurnID); err != nil {
		t.Fatal(err)
	}
	replace := agentWorkReplaceInput{Source: source, Target: agentWorkExecutionRef{Server: "local", TaskID: third.ID, TurnID: third.TurnID}, Reason: "New admitted execution replaces old item execution"}
	var relation agentWorkRelation
	if err := json.Unmarshal(call(m.config, "replace_execution", replace).data(t), &relation); err != nil || relation.StopObligation != "preserved" || relation.Acceptance {
		t.Fatalf("replacement: %+v (%v)", relation, err)
	}
	var retried agentWorkRelation
	if err := json.Unmarshal(call(m.config, "replace_execution", replace).data(t), &retried); err != nil || retried.ID != relation.ID {
		t.Fatalf("replacement retry: %+v (%v)", retried, err)
	}
	if err := json.Unmarshal(call(m.config, "reports", map[string]any{"task_id": first.ID, "turn_id": first.TurnID, "limit": 4}).data(t), &blockedPage); err != nil {
		t.Fatal(err)
	}
	for _, r := range blockedPage.Items {
		if r.ID == unsharedID && r.ResolvedBy != relation.ID || r.Status != "blocked" && r.ResolvedBy != "" {
			t.Fatalf("wrong report resolution: %+v", r)
		}
	}
	var stopState string
	if err := store.db.QueryRow(`SELECT stop_state FROM agent_delegation_executions WHERE user_id=? AND origin_chat=? AND peer_id='local' AND task_id=? AND turn_id=?`, user, m.origin, first.ID, first.TurnID).Scan(&stopState); err != nil || stopState != "unconfirmed" {
		t.Fatalf("replacement cleared old stop responsibility: %s (%v)", stopState, err)
	}
	if err := store.logout(m.identity.TokenHash); err != nil {
		t.Fatal(err)
	}
	deny(call(req.MCP, "get_spec", map[string]any{}))
	deny(call(req.MCP, "submit_report", map[string]any{"status": "progress", "completed": "After revocation"}))
	if err := m.a.Close(); err != nil {
		t.Fatal(err)
	}
	root := store.Root()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	app := NewApp(reopened, nil, "", "")
	t.Cleanup(func() { _ = app.Close() })
	raw, err = app.remoteAgentCalls(t.Context(), user, m.origin, true)
	if err != nil || json.Unmarshal(raw, &calls) != nil || len(calls) != 3 {
		t.Fatalf("reopened report projection: %s (%v)", raw, err)
	}
	for _, c := range calls {
		if c.Task.Status == "running" || c.Task.ID == first.ID && (c.WorkReport == nil || c.WorkReport.ID != summary.ID) {
			t.Fatalf("restart lost report facts or resumed execution: %+v", c)
		}
	}
}

func callWorkTest(t *testing.T, m federationCodeModeFixture, config *agent.MCPServer, name string, args any) federationCodeModeResponse {
	t.Helper()
	body, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	response := testCodeModeCapability(t.Context(), m.a, config, "work."+name, body)
	var out federationCodeModeResponse
	if err := json.Unmarshal(response.Body.Bytes(), &out); err != nil || len(out.Result.Content) != 1 {
		t.Fatalf("work.%s: %s (%v)", name, response.Body, err)
	}
	return out
}

func TestWorkParentBindingUsesRealTurnAndReportClaims(t *testing.T) {
	t.Parallel()
	m := newLocalDelegationCapabilityFixture(t, &agentTaskMessageTestRunner{})
	call := func(name string, args any) federationCodeModeResponse {
		return callWorkTest(t, m, m.config, name, args)
	}
	var spec agentWorkSpec
	if err := json.Unmarshal(call("save_spec", map[string]any{"goal": "Direct implementation", "scope": "Current project", "acceptance": "Explain changes", "input_excerpt": "Review the remote project"}).data(t), &spec); err != nil {
		t.Fatal(err)
	}
	var item agentWorkItem
	if err := json.Unmarshal(call("save_item", map[string]any{"work_id": spec.WorkID, "spec_revision": 1, "deliverable": "Parent implementation", "required": true, "agent": "codex"}).data(t), &item); err != nil {
		t.Fatal(err)
	}
	var ref agentWorkExecutionRef
	if err := json.Unmarshal(call("bind_parent", item.agentWorkAssignmentRef).data(t), &ref); err != nil || ref.TaskID != "" || ref.TurnID != m.turn || ref.Conversation != m.origin || ref.ItemID != item.ItemID {
		t.Fatalf("parent binding: %+v (%v)", ref, err)
	}
	var executions struct{ Items []agentWorkExecutionRef }
	if err := json.Unmarshal(call("executions", item.agentWorkAssignmentRef).data(t), &executions); err != nil || len(executions.Items) != 1 || executions.Items[0] != ref {
		t.Fatalf("parent execution refs: %+v (%v)", executions, err)
	}
	var tasks int
	if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_tasks WHERE origin_chat=?`, m.origin).Scan(&tasks); err != nil || tasks != 0 {
		t.Fatalf("parent binding invented a child: %d (%v)", tasks, err)
	}
	args := map[string]any{"turn_id": m.turn, "item_id": item.ItemID, "status": "waiting", "reason": "Awaiting observable external input"}
	var report agentWorkReport
	if err := json.Unmarshal(call("parent_summary", args).data(t), &report); err != nil || report.Source != "parent_summary" || report.EvidenceSource != "worker_claim" || report.WaitingState != "declaration_only" || report.TaskID != "" {
		t.Fatalf("parent waiting declaration: %+v (%v)", report, err)
	}
	args["source"] = "worker_report"
	if !call("parent_summary", args).Result.IsError {
		t.Fatal("parent supplied a forged report source")
	}
	delete(args, "source")
	args["turn_id"] = chatmodel.NewID()
	if !call("parent_summary", args).Result.IsError {
		t.Fatal("parent bound summary to an invented turn")
	}
	args["turn_id"], args["status"], args["reason"], args["evidence"] = m.turn, "no_work", "Already covered", "Exact source confirms this item needs no action"
	call("parent_summary", args).data(t)
	m.a.restrictAgentMCPWrites(m.config, m.turn)
	if !call("parent_summary", args).Result.IsError || !call("bind_parent", item.agentWorkAssignmentRef).Result.IsError {
		t.Fatal("planning mode still allowed parent work mutations")
	}
}

func TestWorkLocalCrossProjectPinsTargetWithoutExpandingAccess(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	m := newLocalDelegationCapabilityFixture(t, runner)
	call := func(config *agent.MCPServer, name string, args any) federationCodeModeResponse {
		return callWorkTest(t, m, config, name, args)
	}
	var spec agentWorkSpec
	if err := json.Unmarshal(call(m.config, "save_spec", map[string]any{"goal": "Cross project investigation", "scope": "Authorized target only", "acceptance": "Report findings", "input_excerpt": "Review the remote project"}).data(t), &spec); err != nil {
		t.Fatal(err)
	}
	target := testProject(t, m.a.store, m.identity.User)
	args := map[string]any{"work_id": spec.WorkID, "spec_revision": 1, "deliverable": "Inspect target", "required": true, "agent": "codex", "server": "local", "project_id": target.ID}
	var item agentWorkItem
	if err := json.Unmarshal(call(m.config, "save_item", args).data(t), &item); err != nil || item.Project != target.ID || item.Server != "local" || spec.Project != m.project {
		t.Fatalf("target was not pinned separately from owner: %+v (%v)", item, err)
	}
	args["project_id"] = chatmodel.NewID()
	if !call(m.config, "save_item", args).Result.IsError {
		t.Fatal("unknown target project gained access")
	}
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{"server": "local", "project": target.ID, "agent": "codex", "message": "Inspect the authorized target", "request_id": chatmodel.NewID(), "work": item.agentWorkAssignmentRef}, allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	var req agent.AgentRequest
	select {
	case req = <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("cross-project worker did not start")
	}
	var frozen agentWorkItem
	if err := json.Unmarshal(call(req.MCP, "get_item", map[string]any{}).data(t), &frozen); err != nil || frozen.Project != target.ID {
		t.Fatalf("worker received incorrect target: %+v (%v)", frozen, err)
	}
	summary := map[string]any{"task_id": task.ID, "turn_id": task.TurnID, "status": "progress", "completed": "Observed target response"}
	call(m.config, "parent_summary", summary).data(t)
	if _, err := m.a.store.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, target.ID, m.identity.User.ID); err != nil {
		t.Fatal(err)
	}
	if !call(m.config, "parent_summary", summary).Result.IsError || !call(m.config, "reports", map[string]any{"task_id": task.ID, "turn_id": task.TurnID}).Result.IsError {
		t.Fatal("parent container access bypassed revoked target access")
	}
	call(m.config, "read_spec", map[string]any{"work_id": spec.WorkID}).data(t)
}
