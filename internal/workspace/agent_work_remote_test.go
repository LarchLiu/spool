package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// 大部分边界直接走生产 dispatcher，复用真实授权、确认、联邦签名与独立数据库。
func remoteWorkCall(t *testing.T, app *App, config *agent.MCPServer, op string, args any) federationCodeModeResponse {
	t.Helper()
	body, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	response := testCodeModeCapability(t.Context(), app, config, "work."+op, body)
	var out federationCodeModeResponse
	if json.Unmarshal(response.Body.Bytes(), &out) != nil || len(out.Result.Content) != 1 {
		t.Fatalf("work.%s: %s", op, response.Body)
	}
	return out
}

func remoteWorkSetup(t *testing.T, runner agent.AgentRunner, checks ...agentWorkCheckRequirement) (federationCodeModeFixture, agentWorkSpec, agentWorkItem) {
	t.Helper()
	m := newFederationCodeModeFixture(t, remoteFixtureForTest(t, runner))
	m.direct = true
	if err := m.a.store.SaveDelegationPreferences(m.identity.User.ID, DelegationPreferences{AutoDelegate: true, IncludeRemote: true}); err != nil {
		t.Fatal(err)
	}
	var spec agentWorkSpec
	input := map[string]any{
		"goal": "Review the status", "scope": "Read the source", "acceptance": "Describe the result", "constraints": "Do not modify files", "input_excerpt": "Review the remote project",
	}
	if len(checks) != 0 {
		input["required_checks"] = checks
	}
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_spec", input).data(t), &spec); err != nil {
		t.Fatal(err)
	}
	var item agentWorkItem
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_item", map[string]any{
		"work_id": spec.WorkID, "spec_revision": spec.Revision, "deliverable": "Inspect the status", "required": true,
		"server": m.peer, "project_id": m.project, "agent": "codex",
	}).data(t), &item); err != nil || item.Server != m.peer || item.Project != m.project {
		t.Fatalf("remote item: %+v %v", item, err)
	}
	return m, spec, item
}

func remoteWorkArgs(m federationCodeModeFixture, item agentWorkItem) map[string]any {
	return map[string]any{"server": m.peer, "project": m.project, "agent": "codex", "message": "Review this item", "request_id": chatmodel.NewID(), "work": item.agentWorkAssignmentRef}
}

func TestRemoteStructuredWorkSnapshotReportsAndRevocation(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 2), advance: make(chan struct{}, 2)}
	m, spec, item := remoteWorkSetup(t, runner)
	args := remoteWorkArgs(m, item)
	if out := m.execute(t, "delegate", args, func(approval chatmodel.ApprovalRequest) bool {
		if !strings.Contains(approval.Detail, spec.Input) || !strings.Contains(approval.Detail, spec.Constraints) {
			t.Fatalf("share confirmation omitted original scope: %s", approval.Detail)
		}
		return false
	}); !out.Result.IsError {
		t.Fatal("declined share started")
	}
	select {
	case <-runner.started:
		t.Fatal("declined share reached target")
	default:
	}
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &task); err != nil || task.TurnID == "" {
		t.Fatalf("remote work: %+v %v", task, err)
	}
	var req agent.AgentRequest
	select {
	case req = <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not start")
	}
	if req.MCP == nil || !strings.Contains(req.Prompt, "work.get_spec") || strings.Contains(req.Prompt, spec.Input) {
		t.Fatalf("unexpected work prompt: %+v", req)
	}
	var frozen struct {
		Spec    agentWorkSpec
		Source  remoteWorkSource
		ShareID string `json:"share_id"`
	}
	if err := json.Unmarshal(remoteWorkCall(t, m.b, req.MCP, "get_spec", map[string]any{}).data(t), &frozen); err != nil || !reflect.DeepEqual(frozen.Spec, spec) || frozen.Source.Project != spec.Project || frozen.ShareID == "" {
		t.Fatalf("frozen work: %+v %v", frozen, err)
	}
	if out := remoteWorkCall(t, m.b, req.MCP, "get_dependency", map[string]any{"report_id": chatmodel.NewID()}); !out.Result.IsError {
		t.Fatal("unshared dependency readable")
	}
	if out := remoteWorkCall(t, m.b, req.MCP, "submit_report", map[string]any{"status": "progress", "completed": "Claim", "task_id": task.ID}); !out.Result.IsError {
		t.Fatal("worker could supply execution identity")
	}
	for _, content := range []agentWorkReportContent{{Status: "progress", Completed: "Checked source"}, {Status: "blocked", Reason: "Need input"}, {Status: "waiting", Reason: "Declaration, not a paused turn"}} {
		remoteWorkCall(t, m.b, req.MCP, "submit_report", content).data(t)
	}
	m.execute(t, "task", map[string]any{"server": m.peer, "task_id": task.ID}, nil).data(t)
	var page struct{ Items []agentWorkReport }
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "reports", map[string]any{"server": m.peer, "task_id": task.ID, "turn_id": task.TurnID, "limit": 1}).data(t), &page); err != nil || len(page.Items) != 1 || page.Items[0].Status != "waiting" || page.Items[0].WaitingState != "declaration_only" || page.Items[0].Source != "worker_report" || page.Items[0].Server != m.peer || page.Items[0].EvidenceSource != "worker_claim" || page.Items[0].ShareID != frozen.ShareID {
		t.Fatalf("source report projection: %+v %v", page, err)
	}
	// 说明改变后相同 request_id 只能恢复旧快照，不能覆盖或重新执行。
	remoteWorkCall(t, m.a, m.config, "save_spec", map[string]any{"work_id": spec.WorkID, "revision": spec.Revision, "goal": "Changed goal", "scope": spec.Scope, "acceptance": spec.Acceptance}).data(t)
	var replay remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", args, nil).data(t), &replay); err != nil || replay.ID != task.ID {
		t.Fatalf("retry changed execution: %+v %v", replay, err)
	}
	select {
	case <-runner.started:
		t.Fatal("snapshot retry executed twice")
	default:
	}
	if out := m.execute(t, "delegate", map[string]any{"server": m.peer, "project": m.project, "agent": "codex", "message": "Continue normally", "request_id": chatmodel.NewID(), "conversation_id": task.Conversation}, nil); !out.Result.IsError {
		t.Fatal("ordinary continuation reused shared work")
	}
	if err := m.a.store.logout(m.identity.TokenHash); err != nil {
		t.Fatal(err)
	}
	if out := remoteWorkCall(t, m.b, req.MCP, "get_spec", map[string]any{}); !out.Result.IsError {
		t.Fatal("source logout left work readable")
	}
}

func TestRemoteStructuredWorkStrictLegacyFallback(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 2), advance: make(chan struct{}, 2)}
	m, spec, item := remoteWorkSetup(t, runner)
	dial := m.a.federationDial
	key, err := m.b.store.federationKey()
	if err != nil {
		t.Fatal(err)
	}
	m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		var request federationMessage
		if err := json.Unmarshal(body, &request); err != nil {
			return nil, err
		}
		if request.Agent != nil {
			var wire struct {
				Agent map[string]json.RawMessage `json:"agent"`
			}
			if err := json.Unmarshal(body, &wire); err != nil {
				return nil, err
			}
			if _, present := wire.Agent["work_share"]; present {
				t.Error("legacy strict target received unknown work_share")
			}
			if _, present := wire.Agent["context_incomplete"]; present {
				t.Error("legacy strict target received unknown context_incomplete")
			}
			for _, field := range []string{"attention_bridge", "attention", "approval_id", "work_delegations", "delegation_limit"} {
				if _, present := wire.Agent[field]; present {
					t.Errorf("legacy strict target received unknown %s", field)
				}
			}
			if request.Agent.Operation == federationWorkCapability || request.Agent.Operation == federationAttentionCapability {
				return (federationMessage{Version: request.Version, From: request.To, To: request.From, Action: request.Action, Nonce: request.Nonce, SentAt: time.Now().UnixMilli(), Active: true, Response: true, Agent: &federationAgentPayload{Operation: request.Agent.Operation, Error: federationUnknownOperation}}).encode(key)
			}
		}
		return dial(ctx, peer, body)
	}
	args := remoteWorkArgs(m, item)
	var task struct {
		remoteAgentMCPTask
		ContextIncomplete bool `json:"context_incomplete"`
	}
	if err := json.Unmarshal(m.execute(t, "delegate", args, func(approval chatmodel.ApprovalRequest) bool {
		if !strings.Contains(approval.Title, "context incomplete") || !strings.Contains(approval.Detail, spec.Input) || !strings.Contains(approval.Detail, spec.Constraints) {
			t.Fatalf("fallback approval: %+v", approval)
		}
		return true
	}).data(t), &task); err != nil || !task.ContextIncomplete || task.AttentionBridge {
		t.Fatalf("fallback omitted marker or negotiated unsupported Attention: %+v %v", task, err)
	}
	var req agent.AgentRequest
	select {
	case req = <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("fallback worker did not start")
	}
	if !strings.Contains(req.Prompt, spec.Input) || !strings.Contains(req.Prompt, spec.Constraints) || !strings.Contains(req.Prompt, "Context incomplete") || strings.Contains(req.Prompt, "work.get_spec") {
		t.Fatalf("wrong fallback context: %s", req.Prompt)
	}
	if out := remoteWorkCall(t, m.b, req.MCP, "submit_report", map[string]any{"status": "progress", "completed": "Claim"}); !out.Result.IsError {
		t.Fatal("legacy fallback fabricated direct report")
	}
	var report agentWorkReport
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "parent_summary", map[string]any{"server": m.peer, "task_id": task.ID, "turn_id": task.TurnID, "status": "progress", "completed": "Parent observed progress"}).data(t), &report); err != nil || report.Source != "parent_summary" || report.ShareID == "" || report.ShareRevision != 1 || report.Server != m.peer {
		t.Fatalf("fallback parent summary: %+v %v", report, err)
	}
	body, err := m.a.remoteAgentCalls(t.Context(), m.identity.User.ID, m.origin, true)
	var calls []remoteAgentCall
	if err != nil || json.Unmarshal(body, &calls) != nil || len(calls) != 1 || !calls[0].ContextIncomplete || calls[0].WorkReport == nil || calls[0].WorkReport.Source != "parent_summary" {
		t.Fatalf("fallback UI projection: %s %v", body, err)
	}
}

func TestRemoteStructuredWorkRequiredChecksNegotiation(t *testing.T) {
	t.Parallel()
	check := agentWorkCheckRequirement{ID: "tests", Description: "Read the exact native test output", Sources: []string{"agent_observed"}}
	for _, scenario := range []string{"supported", "legacy_v1", "legacy_v1_without_checks", "explicit_unsupported", "invalid_response", "builtin_verifier", "content_review", "isolated_test", "isolated_command"} {
		t.Run(scenario, func(t *testing.T) {
			runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1)}
			checks := []agentWorkCheckRequirement{check}
			if scenario == "builtin_verifier" {
				checks[0].Verifier, checks[0].Sources = workGitTreeVerifier, []string{"host_verified"}
			}
			if scenario == "content_review" {
				checks[0] = independentContentRequirement()
			}
			if scenario == "isolated_test" {
				checks[0] = workJSTestRequirement()
			}
			if scenario == "isolated_command" {
				checks[0] = workCommandRequirement()
			}
			if scenario == "legacy_v1_without_checks" {
				checks = nil
			}
			m, spec, item := remoteWorkSetup(t, runner, checks...)
			dial := m.a.federationDial
			key, err := m.b.store.federationKey()
			if err != nil {
				t.Fatal(err)
			}
			probes := 0
			structured := false
			m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var request federationMessage
				if err := json.Unmarshal(body, &request); err != nil {
					return nil, err
				}
				if request.Agent != nil && request.Agent.Operation == federationWorkChecksV2 {
					// 此矩阵刻意模拟不支持高级合同的旧端，明确拒绝独立 v2 探测。
					answer := federationAgentPayload{Operation: request.Agent.Operation, Error: federationUnknownOperation}
					return (federationMessage{Version: request.Version, From: request.To, To: request.From, Action: request.Action, Nonce: request.Nonce, SentAt: time.Now().UnixMilli(), Active: true, Response: true, Agent: &answer}).encode(key)
				}
				if request.Agent != nil && request.Agent.Operation == federationWorkRequiredChecks {
					probes++
					// An extension probe must not itself send any new fields to the old decoder.
					if !reflect.DeepEqual(*request.Agent, federationAgentPayload{Operation: federationWorkRequiredChecks}) {
						t.Errorf("extension probe contains new fields: %+v", request.Agent)
					}
					if scenario != "supported" {
						answer := federationAgentPayload{Operation: request.Agent.Operation, Error: federationUnknownOperation}
						if scenario == "explicit_unsupported" {
							answer.Error = ""
							answer.Result = json.RawMessage(`{"version":1,"read":true,"report":false}`)
						} else if scenario == "invalid_response" {
							answer.Error = ""
							answer.Result = json.RawMessage(`true`)
						}
						return (federationMessage{Version: request.Version, From: request.To, To: request.From, Action: request.Action, Nonce: request.Nonce, SentAt: time.Now().UnixMilli(), Active: true, Response: true, Agent: &answer}).encode(key)
					}
				}
				if request.Agent != nil && request.Agent.WorkShare != nil {
					structured = true
					if scenario != "supported" && scenario != "legacy_v1_without_checks" {
						t.Error("old work-sharing-v1 target received unknown required_checks via work_share")
					}
					if !reflect.DeepEqual(request.Agent.WorkShare.Spec.RequiredChecks, checks) {
						t.Error("structured wire dropped the check contract")
					}
					if scenario == "supported" {
						peer := FederationPeer{ID: request.Agent.WorkShare.Source.Server}
						if err := validateRemoteWorkShare(*request.Agent, peer); err != nil {
							t.Errorf("有效的 v1 分享被拒绝: %v", err)
						}
						altered := *request.Agent
						share := *altered.WorkShare
						altered.WorkShare = &share
						for _, extended := range []agentWorkCheckRequirement{independentContentRequirement(), workJSTestRequirement(), workCommandRequirement()} {
							share.Spec.RequiredChecks = []agentWorkCheckRequirement{extended}
							if validateRemoteWorkShare(altered, peer) == nil {
								t.Errorf("未协商的 %s 合同进入远端结构化分享", extended.Verifier)
							}
						}
					}
					if scenario == "legacy_v1_without_checks" {
						var legacySpec struct {
							WorkID      string `json:"work_id"`
							Revision    int    `json:"revision"`
							Project     string `json:"project_id"`
							Goal        string `json:"goal"`
							Scope       string `json:"scope"`
							Acceptance  string `json:"acceptance"`
							Constraints string `json:"constraints"`
							InputTurn   string `json:"input_turn_id"`
							Input       string `json:"input_excerpt"`
						}
						body, _ := json.Marshal(request.Agent.WorkShare.Spec)
						decoder := json.NewDecoder(strings.NewReader(string(body)))
						decoder.DisallowUnknownFields()
						if err := decoder.Decode(&legacySpec); err != nil {
							t.Errorf("strict v1 decoder rejected default spec: %v", err)
						}
					}
				}
				return dial(ctx, peer, body)
			}
			var decide func(chatmodel.ApprovalRequest) bool
			if scenario != "invalid_response" {
				decide = func(approval chatmodel.ApprovalRequest) bool {
					if len(checks) != 0 && !strings.Contains(approval.Detail, checks[0].Description) {
						t.Fatal("sharing approval lost the required check contract")
					}
					return true
				}
			}
			out := m.execute(t, "delegate", remoteWorkArgs(m, item), decide)
			if scenario == "invalid_response" {
				if !out.Result.IsError || structured {
					t.Fatal("invalid capability response silently downgraded")
				}
				select {
				case <-runner.started:
					t.Fatal("invalid capability response started a worker")
				default:
				}
				return
			}
			var task struct {
				remoteAgentMCPTask
				ContextIncomplete bool `json:"context_incomplete"`
			}
			if err := json.Unmarshal(out.data(t), &task); err != nil {
				t.Fatal(err)
			}
			wantFallback := scenario == "legacy_v1" || scenario == "explicit_unsupported" || scenario == "builtin_verifier" || scenario == "content_review" || scenario == "isolated_test" || scenario == "isolated_command"
			wantProbes := 1
			if len(checks) == 0 || scenario == "builtin_verifier" || scenario == "content_review" || scenario == "isolated_test" || scenario == "isolated_command" {
				wantProbes = 0
			}
			if structured == wantFallback || task.ContextIncomplete != wantFallback || probes != wantProbes {
				t.Fatalf("negotiation misrepresented support: structured=%t probes=%d task=%+v", structured, probes, task)
			}
			var request agent.AgentRequest
			select {
			case request = <-runner.started:
			case <-time.After(3 * time.Second):
				t.Fatal("negotiated worker did not start")
			}
			if wantFallback {
				contract, _ := json.Marshal(checks)
				quotedContract, _ := json.Marshal(`"required_checks":` + string(contract))
				if !strings.Contains(request.Prompt, strings.Trim(string(quotedContract), `"`)) || !strings.Contains(request.Prompt, "Context incomplete") || strings.Contains(request.Prompt, "work.get_spec") {
					t.Fatalf("legacy fallback lost the contract or claimed support: %s", request.Prompt)
				}
				if !remoteWorkCall(t, m.b, request.MCP, "submit_report", agentWorkReportContent{Status: "progress", Completed: "Claim"}).Result.IsError {
					t.Fatal("fallback claimed direct structured reporting support")
				}
			} else {
				var frozen struct{ Spec agentWorkSpec }
				if err := json.Unmarshal(remoteWorkCall(t, m.b, request.MCP, "get_spec", map[string]any{}).data(t), &frozen); err != nil || !reflect.DeepEqual(frozen.Spec, spec) {
					t.Fatalf("structured target lost the exact check contract: %+v (%v)", frozen, err)
				}
			}
		})
	}
}

func TestRemoteStructuredWorkRequiredChecksSupportLossRejectsRetry(t *testing.T) {
	t.Parallel()
	m, _, item := remoteWorkSetup(t, &fakeRunner{}, agentWorkCheckRequirement{ID: "tests", Description: "Inspect the result", Sources: []string{"agent_observed"}})
	args := remoteWorkArgs(m, item)
	dial := m.a.federationDial
	m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		var request federationMessage
		if json.Unmarshal(body, &request) == nil && request.Agent != nil && request.Agent.WorkShare != nil {
			return nil, errors.New("delegation receipt unavailable")
		}
		return dial(ctx, peer, body)
	}
	if !m.execute(t, "delegate", args, allowFederationCodeMode).Result.IsError {
		t.Fatal("expected unresolved approved sharing")
	}
	key, err := m.b.store.federationKey()
	if err != nil {
		t.Fatal(err)
	}
	m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		var request federationMessage
		if err := json.Unmarshal(body, &request); err != nil {
			return nil, err
		}
		if request.Agent != nil && request.Agent.Operation == federationWorkRequiredChecks {
			return (federationMessage{Version: request.Version, From: request.To, To: request.From, Action: request.Action, Nonce: request.Nonce, SentAt: time.Now().UnixMilli(), Active: true, Response: true, Agent: &federationAgentPayload{Operation: request.Agent.Operation, Error: federationUnknownOperation}}).encode(key)
		}
		return dial(ctx, peer, body)
	}
	out := m.execute(t, "delegate", args, nil)
	if !out.Result.IsError || !strings.Contains(out.Result.Content[0].Text, "required checks") {
		t.Fatalf("approved contract was silently downgraded: %+v", out)
	}
	var count int
	if err := m.b.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_tasks`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rejected retry reached target: %d (%v)", count, err)
	}
}

func TestRemoteStructuredWorkFirstReadBeforeSourceReceipt(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	m, spec, item := remoteWorkSetup(t, runner)
	dial := m.a.federationDial
	readBeforeReceipt := false
	m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		answer, err := dial(ctx, peer, body)
		var wire federationMessage
		if err != nil || json.Unmarshal(body, &wire) != nil || wire.Agent == nil || wire.Agent.WorkShare == nil {
			return answer, err
		}
		var bound int
		if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_remote_shares WHERE task_id<>''`).Scan(&bound); err != nil || bound != 0 {
			t.Fatalf("first read was not before the source receipt: %d %v", bound, err)
		}
		var req agent.AgentRequest
		select {
		case req = <-runner.started:
		case <-time.After(3 * time.Second):
			t.Fatal("first-read worker did not start")
		}
		var frozen struct{ Spec agentWorkSpec }
		if err := json.Unmarshal(remoteWorkCall(t, m.b, req.MCP, "get_spec", map[string]any{}).data(t), &frozen); err != nil || !reflect.DeepEqual(frozen.Spec, spec) {
			t.Fatalf("first read before receipt failed: %+v %v", frozen, err)
		}
		remoteWorkCall(t, m.b, req.MCP, "submit_report", agentWorkReportContent{Status: "progress", Completed: "Read before source receipt"}).data(t)
		readBeforeReceipt = true
		return answer, err
	}
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", remoteWorkArgs(m, item), allowFederationCodeMode).data(t), &task); err != nil || !readBeforeReceipt || task.TurnID == "" {
		t.Fatalf("first read did not complete in the admitted execution: %+v %t %v", task, readBeforeReceipt, err)
	}
	var page struct{ Items []agentWorkReport }
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "reports", map[string]any{"server": m.peer, "task_id": task.ID, "turn_id": task.TurnID}).data(t), &page); err != nil || len(page.Items) != 1 || page.Items[0].Completed != "Read before source receipt" {
		t.Fatalf("early report was not bound to the exact execution: %+v %v", page, err)
	}
}

func TestRemoteStructuredWorkBudgetAndMissingCriticalInput(t *testing.T) {
	t.Parallel()
	m, _, item := remoteWorkSetup(t, &fakeRunner{})
	args := remoteWorkArgs(m, item)
	args["context"] = strings.Repeat("x", 3500)
	if out := m.execute(t, "delegate", args, nil); !out.Result.IsError {
		t.Fatal("structured share bypassed combined 4 KiB budget")
	}
	if _, err := remoteWorkFallback(remoteWorkShare{Spec: agentWorkSpec{Goal: "goal", Scope: "scope", Acceptance: "acceptance"}, Item: agentWorkItem{Deliverable: "task"}}); err == nil {
		t.Fatal("fallback without critical original input was allowed")
	}
	var count int
	if err := m.b.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_tasks`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("refused share reached target: %d %v", count, err)
	}
}

func TestRemoteStructuredWorkAutoWaitImportsFinalReport(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	m, _, item := remoteWorkSetup(t, runner)
	var task remoteAgentTask
	if err := json.Unmarshal(m.execute(t, "delegate", remoteWorkArgs(m, item), allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	state := &agentDelegationWait{store: m.a.store}
	state.observe(delegationTestGrant(m.a, m.config), m.peer, task, true)
	req := waitDelegationSignal(t, runner.started)
	for range 2 {
		remoteWorkCall(t, m.b, req.MCP, "submit_report", agentWorkReportContent{Status: "progress", Completed: "Checked source"}).data(t)
	}
	var report agentWorkReport
	if err := json.Unmarshal(remoteWorkCall(t, m.b, req.MCP, "submit_report", agentWorkReportContent{Status: "no_work", Reason: "No changes", Evidence: "Already covered"}).data(t), &report); err != nil {
		t.Fatal(err)
	}
	runner.advance <- struct{}{}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	results, err := m.a.awaitAgentDelegations(ctx, state)
	if err != nil || len(results) != 1 || results[0].Task.Status != "completed" {
		t.Fatalf("自动等待没有交付终态：%+v %v", results, err)
	}
	body, err := m.a.remoteAgentCalls(ctx, m.identity.User.ID, m.origin, true)
	var calls []remoteAgentCall
	if err != nil || json.Unmarshal(body, &calls) != nil || len(calls) != 1 || !calls[0].ContinuationBlocked || calls[0].WorkReport == nil || calls[0].WorkReport.ID != report.ID {
		t.Fatalf("结构化任务终态缺少最新报告或错误开放续接：%s %v", body, err)
	}
}

func TestRemoteStructuredWorkStatusSurvivesReportFailure(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1)}
	m, _, item := remoteWorkSetup(t, runner)
	var task remoteAgentTask
	if err := json.Unmarshal(m.execute(t, "delegate", remoteWorkArgs(m, item), allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	dial := m.a.federationDial
	var refreshes atomic.Int32
	m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		var wire federationMessage
		if json.Unmarshal(body, &wire) == nil && wire.Agent != nil && wire.Agent.Operation == federationWorkReports {
			refreshes.Add(1)
			return nil, errors.New("report endpoint unavailable")
		}
		return dial(ctx, peer, body)
	}
	fields := map[string]any{"server": m.peer, "task_id": task.ID}
	var observed remoteAgentTask
	if err := json.Unmarshal(m.execute(t, "task", fields, nil).data(t), &observed); err != nil || observed.ID != task.ID || observed.Status != "running" {
		t.Fatalf("report failure replaced execution status: %+v %v", observed, err)
	}
	if out := remoteWorkCall(t, m.a, m.config, "reports", map[string]any{"server": m.peer, "task_id": task.ID, "turn_id": task.TurnID}); !out.Result.IsError {
		t.Fatal("explicit report read silently hid the refresh failure")
	}
	m.a.agentMCP.mu.Lock()
	grant := *m.a.agentMCP.grants[tokenHash(m.config.Token)]
	m.a.agentMCP.mu.Unlock()
	ref := agentTaskPeerRef{Server: m.peer, TaskID: task.ID}
	refreshes.Store(0)
	defer func() {
		if n := refreshes.Load(); n != 0 {
			t.Errorf("执行状态轮询和取消不应访问报告端点，实际访问 %d 次", n)
		}
	}()
	if _, err := m.a.queryAgentDelegation(t.Context(), ref, grant, 0); err != nil {
		t.Fatalf("wait status read depended on reports: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := m.a.stopOwnedAgentDelegation(ctx, ref, agentDelegationOwnedTask{grant: grant, turn: task.TurnID, status: "running"}); err != nil {
		t.Fatalf("report failure prevented execution cleanup: %v", err)
	}
}

func TestRemoteStructuredWorkRetryFences(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"generation", "migration", "later_turn", "lost_receipt"} {
		t.Run(scenario, func(t *testing.T) {
			m, _, item := remoteWorkSetup(t, &fakeRunner{})
			args := remoteWorkArgs(m, item)
			dial := m.a.federationDial
			m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var wire federationMessage
				if json.Unmarshal(body, &wire) == nil && wire.Agent != nil && wire.Agent.WorkShare != nil {
					if scenario == "lost_receipt" {
						if _, err := dial(ctx, peer, body); err != nil {
							return nil, err
						}
					}
					return nil, errors.New("delegation receipt unavailable")
				}
				return dial(ctx, peer, body)
			}
			if out := m.execute(t, "delegate", args, allowFederationCodeMode); !out.Result.IsError {
				t.Fatal("test did not leave an unresolved share")
			}
			m.a.federationDial = dial
			switch scenario {
			case "generation":
				peer, err := federationPeer(m.a.store.db, m.peer)
				if err != nil {
					t.Fatal(err)
				}
				if err := m.a.store.UpdateFederationPeer(peer); err != nil {
					t.Fatal(err)
				}
			case "migration":
				if _, err := m.a.store.db.Exec(`ALTER TABLE agent_work_remote_shares DROP COLUMN peer_generation`); err != nil {
					t.Fatal(err)
				}
				if err := migrateRemoteWorkShareSchema(m.a.store.db); err != nil {
					t.Fatal(err)
				}
			case "later_turn", "lost_receipt":
				m = nextCollaborationTurn(t, m, m.identity)
			}
			out := m.execute(t, "delegate", args, nil)
			want := 0
			if scenario == "lost_receipt" {
				want = 1
				var task remoteAgentTask
				if err := json.Unmarshal(out.data(t), &task); err != nil || task.TurnID == "" {
					t.Fatalf("did not recover the admitted execution: %+v %v", task, err)
				}
				var parentTurn string
				if err := m.a.store.db.QueryRow(`SELECT origin_turn FROM agent_delegation_executions WHERE task_id=?`, task.ID).Scan(&parentTurn); err != nil || parentTurn == m.turn {
					t.Fatalf("recovery transferred parent ownership: %q %v", parentTurn, err)
				}
			} else if !out.Result.IsError {
				t.Fatal("retry bypassed the approval or parent-turn fence")
			}
			var count int
			if err := m.b.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_tasks`).Scan(&count); err != nil || count != want {
				t.Fatalf("retry created an unexpected execution: %d want %d (%v)", count, want, err)
			}
		})
	}
}

func TestSharedRemoteDependencyRechecksWorkerAccess(t *testing.T) {
	t.Parallel()
	for _, destination := range []string{"local", "remote"} {
		t.Run(destination, func(t *testing.T) {
			runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 2)}
			m, spec, item := remoteWorkSetup(t, runner)
			childApp := m.a
			parent, _ := m.a.store.Get(m.origin)
			server, project := localAgentServer, parent.ProjectID
			if destination == "remote" {
				childApp = m.b
				var targetUser User
				if err := m.b.store.db.QueryRow(`SELECT user_id FROM federation_users LIMIT 1`).Scan(&targetUser.ID); err != nil {
					t.Fatal(err)
				}
				server, project = m.peer, testProject(t, m.b.store, targetUser).ID
				peers, err := m.b.store.FederationPeers()
				if err != nil || len(peers) != 1 {
					t.Fatalf("target trust fixture: %+v %v", peers, err)
				}
				peer := peers[0]
				peer.Projects = append(peer.Projects, FederationProject{ID: project, Access: "control", OwnAccess: "create"})
				if err := m.b.store.UpdateFederationPeer(peer); err != nil {
					t.Fatal(err)
				}
			} else {
				m.a.runner = runner
				testAgent(t, m.a.store)
			}
			var first remoteAgentTask
			if err := json.Unmarshal(m.execute(t, "delegate", remoteWorkArgs(m, item), allowFederationCodeMode).data(t), &first); err != nil {
				t.Fatal(err)
			}
			var req agent.AgentRequest
			select {
			case req = <-runner.started:
			case <-time.After(3 * time.Second):
				t.Fatal("dependency worker did not start")
			}
			var report agentWorkReport
			if err := json.Unmarshal(remoteWorkCall(t, m.b, req.MCP, "submit_report", agentWorkReportContent{Status: "progress", Completed: "Shared source claim"}).data(t), &report); err != nil {
				t.Fatal(err)
			}
			m.execute(t, "task", map[string]any{"server": m.peer, "task_id": first.ID}, nil).data(t)
			var dependent agentWorkItem
			if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_item", map[string]any{
				"work_id": spec.WorkID, "spec_revision": spec.Revision, "deliverable": "Read the dependency", "required": true,
				"server": server, "project_id": project, "agent": "codex", "dependency_report_ids": []string{report.ID},
			}).data(t), &dependent); err != nil {
				t.Fatal(err)
			}
			var second remoteAgentTask
			if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{"server": server, "project": project, "agent": "codex", "message": "Read shared work", "request_id": chatmodel.NewID(), "work": dependent.agentWorkAssignmentRef}, allowFederationCodeMode).data(t), &second); err != nil {
				t.Fatal(err)
			}
			select {
			case req = <-runner.started:
			case <-time.After(3 * time.Second):
				t.Fatal("dependent worker did not start")
			}
			remoteWorkCall(t, childApp, req.MCP, "get_dependency", map[string]any{"report_id": report.ID}).data(t)
			if _, err := m.b.store.db.Exec(`DELETE FROM project_members WHERE project_id=?`, item.Project); err != nil {
				t.Fatal(err)
			}
			// 依赖该报告的执行仍可读取；撤销的只是原始依赖项目的访问权限。
			m.execute(t, "task", map[string]any{"server": server, "task_id": second.ID}, nil).data(t)
			if out := remoteWorkCall(t, childApp, req.MCP, "get_dependency", map[string]any{"report_id": report.ID}); !out.Result.IsError {
				t.Fatal("worker read a dependency after its original target revoked access")
			}
		})
	}
}
