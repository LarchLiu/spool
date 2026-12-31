package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func startAttentionExecution(t *testing.T, remote bool) (federationCodeModeFixture, *App, agent.AgentRequest, *agentTaskMessageTestRunner) {
	t.Helper()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	var m federationCodeModeFixture
	var worker *App
	if remote {
		m = newFederationCodeModeFixture(t, remoteFixtureForTest(t, runner))
		worker = m.b
	} else {
		m = newLocalDelegationCapabilityFixture(t, runner)
		m.peer, worker = localAgentServer, m.a
	}
	m.direct = true
	m.execute(t, "delegate", map[string]any{"server": m.peer, "project": m.project, "agent": "codex", "message": "Check Attention delivery", "request_id": chatmodel.NewID()}, allowFederationCodeMode).data(t)
	request := waitDelegationSignal(t, runner.started)
	if request.MCP == nil || remote && !delegationTestGrant(worker, request.MCP).messageTask.attentionBridge {
		t.Fatal("missing Attention bridge")
	}
	return m, worker, request, runner
}

func TestAttentionExecuteAtomicDelivery(t *testing.T) {
	for _, location := range []string{"local", "remote"} {
		t.Run(location, func(t *testing.T) {
			m, worker, request, runner := startAttentionExecution(t, location == "remote")
			grant := delegationTestGrant(worker, request.MCP)
			var batch []agentAttention
			var calls []string
			for _, text := range []string{"First", "Second"} {
				v, err := worker.callCodeModeCapability(t.Context(), grant, "attention.ask", mustJSON(t, agentAttentionAsk{RequestID: chatmodel.NewID(), Question: text, Recipient: attentionUser}))
				if err != nil {
					t.Fatal(err)
				}
				target := agentAttentionTarget{ID: v.(agentAttention).ID, TaskID: grant.messageTask.task, TurnID: grant.turn}
				v, err = m.a.respondAgentAttention(t.Context(), m.identity, m.origin, nil, agentAttentionRespond{Server: m.peer, agentAttentionTarget: target, Text: text})
				if err != nil {
					t.Fatal(err)
				}
				batch = append(batch, v.(agentAttention))
				calls = append(calls, `await api.call("attention.wait", `+string(mustJSON(t, target))+`)`)
			}
			assertUnread := func() {
				t.Helper()
				for _, item := range batch {
					if answer := storedAttention(t, m.a, item.ID).Answer; answer.ReadAt != 0 || answer.DeliveredAt != 0 {
						t.Fatalf("partial delivery after failure: %+v", answer)
					}
				}
			}
			bad := batch[1]
			bad.ParentTurn = chatmodel.NewID()
			wrongAnswer := *bad.Answer
			wrongAnswer.Revision++
			stale := batch[1]
			stale.Answer = &wrongAnswer
			for _, second := range []agentAttention{bad, stale, batch[0]} {
				if _, err := worker.markAttentionAnswersDelivered(t.Context(), grant, []agentAttention{batch[0], second}, false); err == nil {
					t.Fatal("invalid batch was accepted")
				}
				assertUnread()
			}
			if location == "remote" {
				dial := worker.federationDial
				var operations []string
				worker.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
					var msg federationMessage
					if json.Unmarshal(body, &msg) == nil && msg.Agent != nil && msg.Agent.Attention != nil {
						operations = append(operations, msg.Agent.Attention.Operation)
						if msg.Agent.Attention.Batch != nil {
							return nil, errors.New("legacy host refused unknown field")
						}
					}
					return dial(ctx, peer, body)
				}
				if _, err := worker.markAttentionAnswersDelivered(t.Context(), grant, batch, false); err == nil || len(operations) != 1 || operations[0] != "delivered-batch" {
					t.Fatalf("batch fell back to single deliveries: %v %v", operations, err)
				}
				assertUnread()
				worker.federationDial = dial
			}
			// 在真实 execute 中让第二次 UPDATE 失败，检查第一份收据也随事务回滚。
			if _, err := m.a.store.db.Exec(`CREATE TRIGGER fail_second_receipt BEFORE UPDATE ON agent_attentions
				WHEN EXISTS (SELECT 1 FROM agent_attentions WHERE json_extract(body,'$.answer.read_at') IS NOT NULL)
				BEGIN SELECT RAISE(ABORT,'second receipt failed'); END`); err != nil {
				t.Fatal(err)
			}
			rpc := federationCodeModeFixture{remoteFixture: remoteFixture{a: worker}}
			code := `const a = ` + calls[0] + `; const b = ` + calls[1] + `; return [a,b,a];`
			execute := func() federationCodeModeResponse {
				t.Helper()
				response := rpc.rpc(t.Context(), request.MCP.Token, "tools/call", map[string]any{"name": "execute", "arguments": map[string]string{"code": code}})
				var output federationCodeModeResponse
				if err := json.Unmarshal(response.Body.Bytes(), &output); err != nil {
					t.Fatal(err)
				}
				return output
			}
			if output := execute(); !output.Result.IsError || !strings.Contains(string(mustJSON(t, output)), "second receipt failed") {
				t.Fatalf("missing write failure: %+v", output)
			}
			assertUnread()
			if _, err := m.a.store.db.Exec(`DROP TRIGGER fail_second_receipt`); err != nil {
				t.Fatal(err)
			}
			var returned []agentAttention
			if err := json.Unmarshal(execute().data(t), &returned); err != nil || len(returned) != 3 {
				t.Fatalf("missing complete delivery: %+v %v", returned, err)
			}
			retry, err := worker.markAttentionAnswersDelivered(t.Context(), grant, batch, false)
			if err != nil {
				t.Fatal(err)
			}
			for i, item := range returned {
				stored := storedAttention(t, m.a, batch[i%2].ID)
				if !sameAttentionAnswer(item, stored) || item.Answer.ReadAt == 0 || item.Answer.DeliveredAt == 0 || *item.Answer != *stored.Answer || *item.Answer != *retry[i%2].Answer {
					t.Fatalf("receipt or idempotent replay mismatch: %+v %+v", item.Answer, stored.Answer)
				}
			}
			runner.advance <- struct{}{}
		})
	}
}

func TestAttentionInputWindowAndDecisionBoundaries(t *testing.T) {
	for _, remote := range []bool{false, true} {
		name := localAgentServer
		if remote {
			name = "remote"
		}
		t.Run(name, func(t *testing.T) {
			runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
			var m federationCodeModeFixture
			var worker *App
			if remote {
				f := remoteFixtureForTest(t, runner)
				m, worker = newFederationCodeModeFixture(t, f), f.b
			} else {
				m = newLocalDelegationCapabilityFixture(t, runner)
				m.peer, worker = localAgentServer, m.a
			}
			m.direct = true
			var task remoteAgentMCPTask
			if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{"server": m.peer, "project": m.project, "agent": "codex", "message": "Check bounded question channels", "request_id": chatmodel.NewID()}, allowFederationCodeMode).data(t), &task); err != nil {
				t.Fatal(err)
			}
			request := waitDelegationSignal(t, runner.started)
			grant := delegationTestGrant(worker, request.MCP)
			ask := agentAttentionAsk{RequestID: chatmodel.NewID(), Question: "Which existing result should remain?", Recipient: attentionUser, Wait: true}
			// 真实原生输入入口占用通道时，不能再生成一套 Attention；取消后才可重新提问。
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() {
				_, err := worker.requestScopedApproval(ctx, task.Conversation, task.TurnID, grant.identity.User.ID, chatmodel.ApprovalRequest{Kind: "input", Title: "Native question"})
				done <- err
			}()
			waitLiveTurn(t, worker, task.Conversation, func(turn chatmodel.Turn) bool { return turn.PendingApproval != nil })
			if _, err := worker.callCodeModeCapability(t.Context(), grant, "attention.ask", mustJSON(t, ask)); !errors.Is(err, errAttentionInputPending) {
				t.Fatalf("duplicate input channel accepted: %v", err)
			}
			cancel()
			if err := waitDelegationSignal(t, done); !errors.Is(err, context.Canceled) {
				t.Fatalf("native input cancellation: %v", err)
			}
			value, err := worker.callCodeModeCapability(t.Context(), grant, "attention.ask", mustJSON(t, ask))
			if err != nil {
				t.Fatal(err)
			}
			item := value.(agentAttention)
			if _, err := worker.requestScopedApproval(t.Context(), task.Conversation, task.TurnID, grant.identity.User.ID, chatmodel.ApprovalRequest{Kind: "input", Title: "Another native question"}); !errors.Is(err, errAttentionInputPending) {
				t.Fatalf("Attention did not fence native input: %v", err)
			}
			// 权限审批仍走原通道，绝不从 Attention 的答复获得放行。
			ctx, cancel = context.WithCancel(t.Context())
			go func() {
				_, err := worker.requestScopedApproval(ctx, task.Conversation, task.TurnID, grant.identity.User.ID, chatmodel.ApprovalRequest{Title: "Permission request"})
				done <- err
			}()
			turn := waitLiveTurn(t, worker, task.Conversation, func(turn chatmodel.Turn) bool { return turn.PendingApproval != nil })
			if turn.PendingApproval.Title != "Permission request" {
				t.Fatal("Attention replaced permission approval")
			}
			cancel()
			waitDelegationSignal(t, done)
			// 使用生产计时循环的小窗口，不清 grant，也不把到期记为已读取/处理。
			ctx, cancel = context.WithTimeout(t.Context(), 2*time.Second)
			if remote {
				value, err = worker.awaitRemoteWorkerAttentionWithin(ctx, grant, 25*time.Millisecond)
			} else {
				value, err = worker.awaitLocalWorkerAttention(ctx, grant, 25*time.Millisecond)
			}
			cancel()
			if err != nil || value.(*agentAttention) != nil {
				t.Fatalf("waiting window did not release: %v %v", value, err)
			}
			stored := storedAttention(t, m.a, item.ID)
			if stored.State != attentionReturn || stored.Reason != "waiting_window_released" || stored.Answer != nil {
				t.Fatalf("window release forged consumption: %+v", stored)
			}
			target := agentAttentionTarget{ID: item.ID, TaskID: item.TaskID, TurnID: item.TurnID}
			if _, err := m.a.respondAgentAttention(t.Context(), m.identity, m.origin, nil, agentAttentionRespond{Server: m.peer, agentAttentionTarget: target, Text: "late answer"}); err == nil {
				t.Fatal("released question accepted a late answer")
			}
			ask.RequestID, ask.Recipient, ask.Options, ask.Wait = chatmodel.NewID(), attentionParent, []string{"Keep current", "Return work"}, false
			value, err = worker.callCodeModeCapability(t.Context(), grant, "attention.ask", mustJSON(t, ask))
			if err != nil {
				t.Fatal(err)
			}
			item = value.(agentAttention)
			target = agentAttentionTarget{ID: item.ID, TaskID: item.TaskID, TurnID: item.TurnID}
			parent := delegationTestGrant(m.a, m.config)
			answer, err := m.a.respondAgentAttention(t.Context(), m.identity, m.origin, &parent, agentAttentionRespond{Server: m.peer, agentAttentionTarget: target, Option: 2})
			if err != nil {
				t.Fatal(err)
			}
			answered := answer.(agentAttention)
			if len(answered.Decisions) != 1 || answered.Decisions[0].Source != "agent" || answered.Decisions[0].UserID != m.identity.User.ID || answered.Decisions[0].Backend != chatmodel.BackendCodex {
				t.Fatalf("wrong decision source audit: %+v", answered.Decisions)
			}
			// 同样的重试不增加审计，也不冒充第二次用户点击。
			if _, err := m.a.respondAgentAttention(t.Context(), m.identity, m.origin, &parent, agentAttentionRespond{Server: m.peer, agentAttentionTarget: target, Option: 2}); err != nil {
				t.Fatal(err)
			}
			if len(storedAttention(t, m.a, item.ID).Decisions) != 1 {
				t.Fatal("idempotent response duplicated audit")
			}
			if remote {
				calls := []remoteAgentCall{{Server: m.peer, Task: remoteAgentTask{ID: task.ID, TurnID: task.TurnID, AttentionBridge: true, Status: "running"}, ExecutionIssue: "unreachable"}}
				if err := m.a.projectAgentAttentions(t.Context(), m.identity.User.ID, m.origin, &calls); err != nil {
					t.Fatal(err)
				}
				if len(calls[0].Attentions) != 2 || calls[0].Attentions[1].State != attentionReady {
					t.Fatalf("unknown execution forged expiry: %+v", calls)
				}
				body, err := remoteAgentMCPCalls(mustJSON(t, calls), federationAgentPayload{})
				if err != nil || !strings.Contains(string(body), item.ID) {
					t.Fatalf("MCP calls lost Attention facts: %s %v", body, err)
				}
			}
			runner.advance <- struct{}{}
		})
	}
}

func TestAttentionListRecoversTruncatedCallsWithinExecution(t *testing.T) {
	for _, remote := range []bool{false, true} {
		name := localAgentServer
		if remote {
			name = "remote"
		}
		t.Run(name, func(t *testing.T) {
			runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
			var m federationCodeModeFixture
			var worker *App
			if remote {
				f := remoteFixtureForTest(t, runner)
				m, worker = newFederationCodeModeFixture(t, f), f.b
			} else {
				m = newLocalDelegationCapabilityFixture(t, runner)
				m.peer, worker = localAgentServer, m.a
			}
			m.direct = true
			var task remoteAgentMCPTask
			if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{"server": m.peer, "project": m.project, "agent": "codex", "message": "Check complete question recovery", "request_id": chatmodel.NewID()}, allowFederationCodeMode).data(t), &task); err != nil {
				t.Fatal(err)
			}
			request := waitDelegationSignal(t, runner.started)
			for range attentionLimit {
				var item agentAttention
				response := testCodeModeCapability(t.Context(), worker, request.MCP, "attention.ask", mustJSON(t, agentAttentionAsk{
					RequestID: chatmodel.NewID(), Question: strings.Repeat("\x01", 1024), Recipient: attentionUser,
					Options: []string{strings.Repeat("\x02", 160), strings.Repeat("\x03", 160)},
				}))
				if err := json.Unmarshal(codeModeResultData(t, response), &item); err != nil {
					t.Fatal(err)
				}
				if _, err := m.a.respondAgentAttention(t.Context(), m.identity, m.origin, nil, agentAttentionRespond{
					Server: m.peer, agentAttentionTarget: agentAttentionTarget{ID: item.ID, TaskID: item.TaskID, TurnID: item.TurnID}, Text: strings.Repeat("\x04", 1024),
				}); err != nil {
					t.Fatal(err)
				}
			}
			var calls []remoteAgentMCPCall
			if err := json.Unmarshal(m.execute(t, "calls", map[string]any{}, nil).data(t), &calls); err != nil || len(calls) != 1 || !calls[0].AttentionsTruncated {
				t.Fatalf("fixture did not truncate Calls: %+v %v", calls, err)
			}
			// 只读计划模式仍可恢复完整事实，但不能借此回答或吞掉投递。
			m.a.restrictAgentMCPWrites(m.config, m.turn)
			in := agentAttentionListInput{Server: m.peer, TaskID: task.ID, TurnID: task.TurnID}
			seen := map[string]bool{}
			for range attentionLimit {
				body := codeModeResultData(t, testCodeModeCapability(t.Context(), m.a, m.config, "attention.list", mustJSON(t, in)))
				items, next := federationTestPage[agentAttention](t, body)
				if len(body) > 32<<10 {
					t.Fatal("Attention page exceeded its encoded byte budget")
				}
				for _, item := range items {
					if seen[item.ID] || item.TaskID != task.ID || item.TurnID != task.TurnID || item.Server != m.peer || item.ParentDeliveredAt != 0 ||
						item.Question != strings.Repeat("\x01", 1024) || item.Answer == nil || item.Answer.Text != strings.Repeat("\x04", 1024) {
						t.Fatalf("missing, repeated or altered question: %+v", item)
					}
					seen[item.ID] = true
				}
				in.Before = next
				if next == "" {
					break
				}
			}
			if len(seen) != attentionLimit || in.Before != "" {
				t.Fatalf("questions lost across pages: %d, next=%q", len(seen), in.Before)
			}
			for _, field := range []string{"server", "task_id", "turn_id", "before"} {
				args := map[string]any{"server": m.peer, "task_id": task.ID, "turn_id": task.TurnID}
				args[field] = chatmodel.NewID()
				if field == "before" {
					args[field] = "invalid/cursor"
				}
				if !strings.Contains(testCodeModeCapability(t.Context(), m.a, m.config, "attention.list", mustJSON(t, args)).Body.String(), `"isError":true`) {
					t.Fatalf("accepted unrelated execution or invalid cursor: %s", field)
				}
			}
			if !strings.Contains(testCodeModeCapability(t.Context(), worker, request.MCP, "attention.list", mustJSON(t, in)).Body.String(), `"isError":true`) {
				t.Fatal("Worker received parent Attention reads")
			}
			parent, _ := m.a.store.getSession(m.origin)
			otherChat, err := m.a.store.CreateChat(m.identity.User.ID, parent.ProjectID, chatmodel.BackendCodex)
			if err != nil {
				t.Fatal(err)
			}
			other := m.remoteFixture
			other.origin = otherChat.ID
			otherParent := newFederationCodeModeFixture(t, other)
			if !strings.Contains(testCodeModeCapability(t.Context(), m.a, otherParent.config, "attention.list", mustJSON(t, in)).Body.String(), `"isError":true`) {
				t.Fatal("Another parent conversation received this execution's Attention records")
			}
			if err := m.a.store.logout(m.identity.TokenHash); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(testCodeModeCapability(t.Context(), m.a, m.config, "attention.list", mustJSON(t, in)).Body.String(), `"isError":true`) {
				t.Fatal("revoked login retained Attention reads")
			}
			runner.advance <- struct{}{}
		})
	}
}

func TestAttentionCallsRetainBoundedCompleteFacts(t *testing.T) {
	call := remoteAgentCall{Server: "local", Task: remoteAgentTask{ID: chatmodel.NewID(), TurnID: chatmodel.NewID()}}
	for i := 0; i < attentionLimit; i++ {
		call.Attentions = append(call.Attentions, agentAttention{ID: chatmodel.NewID(), Server: "local", TaskID: call.Task.ID, TurnID: call.Task.TurnID, Question: strings.Repeat("\x01", 1024), Options: []string{strings.Repeat("\x02", 160), strings.Repeat("\x03", 160)}, Answer: &agentAttentionAnswer{Revision: 1, Text: strings.Repeat("\x04", 1024)}})
	}
	body, err := remoteAgentMCPCalls(mustJSON(t, []remoteAgentCall{call}), federationAgentPayload{})
	if err != nil || len(body) > federationCodeModeMaxResult {
		t.Fatalf("unbounded calls: %d %v", len(body), err)
	}
	var items []remoteAgentMCPCall
	if json.Unmarshal(body, &items) != nil || len(items) != 1 || !items[0].AttentionsTruncated || len(items[0].Attentions) == 0 {
		t.Fatalf("missing explicit truncation: %s", body)
	}
	if items[0].Attentions[0].Question != call.Attentions[0].Question || items[0].Attentions[0].Answer.Text != call.Attentions[0].Answer.Text {
		t.Fatal("calls silently changed answer evidence")
	}
}
