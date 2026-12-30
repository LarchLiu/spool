package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestDelegationWithoutOptionalMCPKeepsSuccessfulResult(t *testing.T) {
	s := testStore(t)
	a := NewApp(s, &fakeRunner{text: "Completed without optional MCP"}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	ctx := context.WithValue(t.Context(), agentTaskMessagesKey{}, agentTaskMessageScope{peer: localAgentServer})
	result, err := a.runAgentWithDelegations(ctx, agent.AgentRequest{Backend: chatmodel.BackendCodex}, nil)
	if err != nil || result.Text != "Completed without optional MCP" {
		t.Fatalf("optional MCP changed the execution result: %+v %v", result, err)
	}
}

func TestParentAttentionDeliveryUsesEncodedByteBudget(t *testing.T) {
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	m := newLocalDelegationCapabilityFixture(t, runner)
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{
		"server": localAgentServer, "project": m.project, "agent": "codex", "message": "Check Attention batch size", "request_id": chatmodel.NewID(),
	}, allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	request := waitDelegationSignal(t, runner.started)
	for range attentionLimit {
		var item agentAttention
		response := testCodeModeCapability(t.Context(), m.a, request.MCP, "attention.ask", mustJSON(t, agentAttentionAsk{
			RequestID: chatmodel.NewID(), Question: strings.Repeat("\x01", 1024), Recipient: attentionUser,
			Options: []string{strings.Repeat("\x02", 160), strings.Repeat("\x03", 160), strings.Repeat("\x04", 160), strings.Repeat("\x05", 160)},
		}))
		if err := json.Unmarshal(codeModeResultData(t, response), &item); err != nil {
			t.Fatal(err)
		}
		if _, err := m.a.respondAgentAttention(t.Context(), m.identity, m.origin, nil, agentAttentionRespond{
			agentAttentionTarget: agentAttentionTarget{ID: item.ID, TaskID: item.TaskID, TurnID: item.TurnID}, Text: strings.Repeat("\x06", 1024),
		}); err != nil {
			t.Fatal(err)
		}
	}
	state := &agentDelegationWait{store: m.a.store}
	state.observe(delegationTestGrant(m.a, m.config), localAgentServer, remoteAgentTask{ID: task.ID, TurnID: task.TurnID, Status: "running"}, true)
	seen := make(map[string]bool)
	batches := 0
	for {
		items, err := m.a.deliverParentAttention(t.Context(), state)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) == 0 {
			break
		}
		batches++
		if len(mustJSON(t, items)) > 32<<10 {
			t.Fatal("Attention batch exceeded its encoded byte budget")
		}
		for _, item := range items {
			if seen[item.ID] {
				t.Fatal("Attention was delivered twice")
			}
			seen[item.ID] = true
		}
		if err := m.a.markParentAttentionsDelivered(t.Context(), state, items); err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != attentionLimit || batches < 2 {
		t.Fatalf("Attention batches lost pending records: seen=%d batches=%d", len(seen), batches)
	}
	runner.advance <- struct{}{}
}

func TestLocalAttentionAnswerWaitAndAck(t *testing.T) {
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	m := newLocalDelegationCapabilityFixture(t, runner)
	args := map[string]any{"server": localAgentServer, "project": m.project, "agent": "codex", "message": "Ask a bounded question", "request_id": chatmodel.NewID()}
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &task); err != nil || task.ID == "" {
		t.Fatalf("delegation: %+v (%v)", task, err)
	}
	var request agent.AgentRequest
	select {
	case request = <-runner.started:
	case <-t.Context().Done():
		t.Fatal("worker did not start")
	}
	if request.MCP == nil || request.TurnID != task.TurnID {
		t.Fatalf("worker grant: %+v", request)
	}
	askResult := testCodeModeCapability(t.Context(), m.a, request.MCP, "attention.ask", mustJSON(t, map[string]any{
		"request_id": chatmodel.NewID(), "question": "Which bounded path should I use?", "recipient": attentionUser, "wait": true,
	}))
	var asked agentAttention
	if err := json.Unmarshal(codeModeResultData(t, askResult), &asked); err != nil || asked.State != attentionOpen || asked.TaskID != task.ID {
		t.Fatalf("asked attention: %+v (%v)", asked, err)
	}
	crossTask := testCodeModeCapability(t.Context(), m.a, request.MCP, "attention.wait", mustJSON(t, agentAttentionWaitInput{
		agentAttentionTarget: agentAttentionTarget{ID: asked.ID, TaskID: chatmodel.NewID(), TurnID: asked.TurnID}, TimeoutSeconds: 1,
	}))
	var crossTaskResponse federationCodeModeResponse
	if err := json.Unmarshal(crossTask.Body.Bytes(), &crossTaskResponse); err != nil || !crossTaskResponse.Result.IsError {
		t.Fatalf("Worker read another task's Attention: %s (%v)", crossTask.Body.String(), err)
	}
	answerBody := mustJSON(t, map[string]any{
		"server": localAgentServer, "attention_id": asked.ID, "task_id": asked.TaskID, "turn_id": asked.TurnID, "text": "Use the bounded path",
	})
	answerRequest := httptest.NewRequest("POST", "/api/federation/attention", strings.NewReader(string(answerBody))).WithContext(t.Context())
	answerRequest.Header.Set("Content-Type", "application/json")
	answerResponse := httptest.NewRecorder()
	m.a.agentAttentionResponse(answerResponse, answerRequest, m.identity)
	if answerResponse.Code != http.StatusOK {
		t.Fatalf("answer HTTP response: %d %s", answerResponse.Code, answerResponse.Body.String())
	}
	var answered agentAttention
	if err := json.Unmarshal(answerResponse.Body.Bytes(), &answered); err != nil || answered.State != attentionReady {
		t.Fatalf("answer state: %+v (%v)", answered, err)
	}
	waitResult := testCodeModeCapability(t.Context(), m.a, request.MCP, "attention.wait", mustJSON(t, agentAttentionWaitInput{
		agentAttentionTarget: agentAttentionTarget{ID: asked.ID, TaskID: asked.TaskID, TurnID: asked.TurnID}, TimeoutSeconds: 1,
	}))
	var waited agentAttention
	if err := json.Unmarshal(codeModeResultData(t, waitResult), &waited); err != nil || waited.Answer == nil || waited.Answer.ReadAt == 0 {
		t.Fatalf("wait result: %+v (%v)", waited, err)
	}
	ackResult := testCodeModeCapability(t.Context(), m.a, request.MCP, "attention.ack", mustJSON(t, map[string]any{
		"attention_id": asked.ID, "task_id": asked.TaskID, "turn_id": asked.TurnID, "answer_revision": waited.Answer.Revision,
	}))
	var acked agentAttention
	if err := json.Unmarshal(codeModeResultData(t, ackResult), &acked); err != nil || acked.State != attentionAcked || acked.Answer.ProcessedAt == 0 {
		t.Fatalf("ack result: %+v (%v)", acked, err)
	}
	select {
	case runner.advance <- struct{}{}:
	default:
	}
}

func TestAttentionDeliveryRequiresCompleteSuccessfulScriptReturn(t *testing.T) {
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	m := newLocalDelegationCapabilityFixture(t, runner)
	result := m.execute(t, "delegate", map[string]any{
		"server": localAgentServer, "project": m.project, "agent": "codex", "message": "Check Attention receipt delivery", "request_id": chatmodel.NewID(),
	}, allowFederationCodeMode)
	var task remoteAgentMCPTask
	if err := json.Unmarshal(result.data(t), &task); err != nil || task.ID == "" {
		t.Fatalf("delegate result: %+v (%v)", task, err)
	}
	var request agent.AgentRequest
	select {
	case request = <-runner.started:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not start")
	}
	if request.MCP == nil {
		t.Fatal("worker MCP grant missing")
	}
	for _, test := range []struct {
		name      string
		code      string
		wantRead  bool
		wantError bool
	}{
		{name: "full return", wantRead: true, code: `return answer;`},
		{name: "nested full return", wantRead: true, code: `return {items: [answer]};`},
		{name: "discarded answer", code: `return answer.answer.text;`},
		{name: "stringified answer", code: `return JSON.stringify(answer);`},
		{name: "partial answer", code: `return {attention_id: answer.attention_id, answer: answer.answer};`},
		{name: "script throws", wantError: true, code: `throw new Error("after internal read");`},
		{name: "cyclic result", wantError: true, code: `const result = {answer}; result.self = result; return result;`},
		{name: "bigint result", wantError: true, code: `return {answer, invalid: 1n};`},
	} {
		t.Run(test.name, func(t *testing.T) {
			askArgs := mustJSON(t, agentAttentionAsk{RequestID: chatmodel.NewID(), Question: "Choose a safe bounded response", Recipient: attentionUser})
			askResponse := testCodeModeCapability(t.Context(), m.a, request.MCP, "attention.ask", askArgs)
			var item agentAttention
			if err := json.Unmarshal(codeModeResultData(t, askResponse), &item); err != nil || item.State != attentionOpen {
				t.Fatalf("Attention ask: %+v (%v)", item, err)
			}
			if _, err := m.a.respondAgentAttention(t.Context(), m.identity, m.origin, nil, agentAttentionRespond{
				Server: localAgentServer, agentAttentionTarget: agentAttentionTarget{ID: item.ID, TaskID: item.TaskID, TurnID: item.TurnID}, Text: "Use the safe response",
			}); err != nil {
				t.Fatal(err)
			}
			args := mustJSON(t, agentAttentionWaitInput{agentAttentionTarget: agentAttentionTarget{ID: item.ID, TaskID: item.TaskID, TurnID: item.TurnID}, TimeoutSeconds: 1})
			code := `const answer = await api.call("attention.wait", ` + string(args) + `); ` + test.code
			response := m.rpc(t.Context(), request.MCP.Token, "tools/call", map[string]any{
				"name": "execute", "arguments": map[string]string{"code": code},
			})
			var output federationCodeModeResponse
			if err := json.Unmarshal(response.Body.Bytes(), &output); err != nil || output.Result.IsError != test.wantError {
				t.Fatalf("script outcome: %s (%v)", response.Body.String(), err)
			}
			if test.wantRead && !strings.Contains(string(output.Result.Structured.Result), `"read_at":`) {
				t.Fatalf("complete successful result omitted read receipt: %s", response.Body.String())
			}
			var stored string
			if err := m.a.store.db.QueryRowContext(t.Context(), `SELECT body FROM agent_attentions WHERE id=?`, item.ID).Scan(&stored); err != nil {
				t.Fatal(err)
			}
			var returned agentAttention
			if err := json.Unmarshal([]byte(stored), &returned); err != nil || returned.Answer == nil || (returned.Answer.DeliveredAt != 0) != test.wantRead || (returned.Answer.ReadAt != 0) != test.wantRead {
				t.Fatalf("incorrect persistent delivery receipt: %+v (%v)", returned, err)
			}
		})
	}
	select {
	case runner.advance <- struct{}{}:
	default:
	}
}

func TestPendingAttentionProjectsOutsideRecentCallsWindow(t *testing.T) {
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	m := newLocalDelegationCapabilityFixture(t, runner)
	requestID := chatmodel.NewID()
	result := m.execute(t, "delegate", map[string]any{
		"server": localAgentServer, "project": m.project, "agent": "codex", "message": "Keep this call visible", "request_id": requestID,
	}, allowFederationCodeMode)
	var task remoteAgentMCPTask
	if err := json.Unmarshal(result.data(t), &task); err != nil || task.ID == "" {
		t.Fatalf("delegate result: %+v (%v)", task, err)
	}
	var request agent.AgentRequest
	select {
	case request = <-runner.started:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not start")
	}
	askedResponse := testCodeModeCapability(t.Context(), m.a, request.MCP, "attention.ask", mustJSON(t, agentAttentionAsk{
		RequestID: chatmodel.NewID(), Question: "Which path should remain visible?", Recipient: attentionUser,
	}))
	var asked agentAttention
	if err := json.Unmarshal(codeModeResultData(t, askedResponse), &asked); err != nil || asked.State != attentionOpen {
		t.Fatalf("attention ask: %+v (%v)", asked, err)
	}
	// 保持真实执行活跃；原生响应退出不代表等待中的应用执行完成。
	// 旧测试提前释放 runner，会把 Attention 过期与查询交错，不能证明窗口语义。
	// Make this call older than twenty completed calls, the UI's recent window.
	if _, err := m.a.store.db.Exec(`UPDATE federation_agent_calls SET updated_at=1 WHERE user_id=? AND origin_chat=? AND request_id=?`, m.identity.User.ID, m.origin, requestID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < recentAgentCallsLimit+1; i++ {
		fakeRequest := chatmodel.NewID()
		fakeTask := remoteAgentTask{ID: chatmodel.NewID(), RequestID: fakeRequest, TurnID: chatmodel.NewID(), Conversation: m.origin, Project: m.project, Backend: chatmodel.BackendCodex, Status: "completed"}
		if err := saveRemoteAgentCall(m.a.store.db, m.identity.User.ID, localAgentServer, m.origin, fakeRequest, "recent call", fakeTask); err != nil {
			t.Fatal(err)
		}
		if _, err := m.a.store.db.Exec(`UPDATE federation_agent_calls SET updated_at=? WHERE user_id=? AND origin_chat=? AND request_id=?`, int64(i+2), m.identity.User.ID, m.origin, fakeRequest); err != nil {
			t.Fatal(err)
		}
	}
	body, err := m.a.remoteAgentCalls(t.Context(), m.identity.User.ID, m.origin, false)
	if err != nil {
		t.Fatal(err)
	}
	var calls []remoteAgentCall
	if err := json.Unmarshal(body, &calls); err != nil {
		t.Fatal(err)
	}
	for _, call := range calls {
		if call.Task.ID == task.ID {
			if len(call.Attentions) != 1 || call.Attentions[0].ID != asked.ID {
				t.Fatalf("old call lost its pending Attention: %+v", call.Attentions)
			}
			return
		}
	}
	t.Fatalf("old call with pending Attention was not projected: %s", body)
}

func TestParentAttentionEscalationSurvivesOldDeliveryBatch(t *testing.T) {
	f := newDelegationWaitFixture(t, chatmodel.BackendCodex, false)
	f.runner.continuationGate = make(chan struct{})
	var question agentAttention
	var rounds atomic.Int32
	f.runner.prepareParent = func(ctx context.Context, request agent.AgentRequest) error {
		if request.InputID == "" || !strings.Contains(request.Prompt, "attention_id") {
			return nil
		}
		if rounds.Add(1) == 1 {
			var items []agentDelegationResult
			index := strings.LastIndex(request.Prompt, "\n[")
			if index < 0 {
				return errors.New("missing Attention results")
			}
			if err := json.Unmarshal([]byte(request.Prompt[index+1:]), &items); err != nil {
				return err
			}
			if len(items) == 0 || len(items[0].Attentions) != 1 {
				return errors.New("missing exact Attention")
			}
			item := items[0].Attentions[0]
			args, err := json.Marshal(agentAttentionRespond{
				agentAttentionTarget: agentAttentionTarget{ID: item.ID, TaskID: item.TaskID, TurnID: item.TurnID}, Escalate: true,
			})
			if err != nil {
				return err
			}
			_, err = f.a.callCodeModeCapability(ctx, delegationTestGrant(f.a, request.MCP), "attention.respond", args)
			return err
		}
		return nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.start(t, ctx)
	worker := waitDelegationSignal(t, f.runner.childStarted)
	waitDelegationSignal(t, f.runner.parentReturned)
	asked := testCodeModeCapability(t.Context(), f.a, worker.MCP, "attention.ask", mustJSON(t, agentAttentionAsk{
		RequestID: chatmodel.NewID(), Question: "Which authorized path should I use?", Recipient: attentionParent, Options: []string{"Keep scope", "Return work"},
	}))
	if err := json.Unmarshal(codeModeResultData(t, asked), &question); err != nil {
		t.Fatal(err)
	}
	first := waitDelegationSignal(t, f.runner.continued)
	if !strings.Contains(first.Prompt, question.ID) || !strings.Contains(first.Prompt, `"recipient":"parent_agent"`) {
		t.Fatalf("missing parent question: %s", first.Prompt)
	}
	stored := storedAttention(t, f.a, question.ID)
	if stored.Recipient != attentionUser || stored.ParentDeliveredAt != 0 {
		t.Fatalf("old delivery swallowed the escalation: %+v", stored)
	}
	close(f.runner.continuationGate)
	second := waitDelegationSignal(t, f.runner.continued)
	if !strings.Contains(second.Prompt, question.ID) || !strings.Contains(second.Prompt, `"recipient":"user_required"`) {
		t.Fatalf("human escalation was not delivered: %s", second.Prompt)
	}
	close(f.runner.childRelease)
	if err := waitDelegationSignal(t, done); err != nil {
		t.Fatal(err)
	}
	if rounds.Load() != 2 {
		t.Fatalf("question delivery repeated %d times", rounds.Load())
	}
}

func TestParentAttentionFailedContinuationHasNoDeliveryReceipt(t *testing.T) {
	f := newDelegationWaitFixture(t, chatmodel.BackendCodex, false)
	f.runner.prepareParent = func(_ context.Context, request agent.AgentRequest) error {
		if request.InputID != "" {
			return errors.New("parent provider failed before input")
		}
		return nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.start(t, ctx)
	worker := waitDelegationSignal(t, f.runner.childStarted)
	waitDelegationSignal(t, f.runner.parentReturned)
	asked := testCodeModeCapability(t.Context(), f.a, worker.MCP, "attention.ask", mustJSON(t, agentAttentionAsk{
		RequestID: chatmodel.NewID(), Question: "Please decide within the existing scope", Recipient: attentionParent, Options: []string{"Keep scope", "Return work"},
	}))
	var question agentAttention
	if err := json.Unmarshal(codeModeResultData(t, asked), &question); err != nil {
		t.Fatal(err)
	}
	if err := waitDelegationSignal(t, done); err == nil {
		t.Fatal("parent provider failure was hidden")
	}
	waitAttentionExecutions(t, f.a)
	if stored := storedAttention(t, f.a, question.ID); stored.ParentDeliveredAt != 0 {
		t.Fatalf("failed continuation incorrectly recorded delivery: %+v", stored)
	}
}

func TestAttentionResumeDeliveryBoundaries(t *testing.T) {
	for _, scenario := range []struct {
		name       string
		noNative   bool
		noAck      bool
		newNative  bool
		resumeErr  error
		wantState  string
		wantReason string
		wantRuns   int32
		wantRead   bool
	}{
		{name: "provider fails before input", resumeErr: errors.New("provider rejected input"), wantState: attentionExpiry, wantReason: "execution_inactive", wantRuns: 2},
		{name: "native session unavailable", noNative: true, wantState: attentionReturn, wantReason: "native_resume_unavailable", wantRuns: 1},
		{name: "provider replaces native session", newNative: true, wantState: attentionExpiry, wantReason: "execution_inactive", wantRuns: 2},
		{name: "only one acknowledgment reminder", noAck: true, wantState: attentionReturn, wantReason: "answer_unacknowledged", wantRuns: 3, wantRead: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			for _, remote := range []bool{false, true} {
				name := localAgentServer
				if remote {
					name = "remote"
				}
				t.Run(name, func(t *testing.T) {
					runner := &agentAttentionLifecycleRunner{
						asked: make(chan agentAttention, 1), target: make(chan agentAttentionTarget, 1), releaseFirst: make(chan struct{}),
						resumed: make(chan agent.AgentRequest, 2), acked: make(chan error, 1),
						noNative: scenario.noNative, noAck: scenario.noAck, newNative: scenario.newNative, resumeError: scenario.resumeErr,
					}
					var m federationCodeModeFixture
					var worker *App
					if remote {
						f := remoteFixtureForTest(t, runner)
						m, worker = newFederationCodeModeFixture(t, f), f.b
					} else {
						m = newLocalDelegationCapabilityFixture(t, runner)
						m.peer, worker = localAgentServer, m.a
					}
					m.direct, runner.app = true, worker
					m.execute(t, "delegate", map[string]any{
						"server": m.peer, "project": m.project, "agent": "codex", "message": "Check bounded attention continuation", "request_id": chatmodel.NewID(),
					}, allowFederationCodeMode).data(t)
					asked := waitDelegationSignal(t, runner.asked)
					if _, err := m.a.respondAgentAttention(t.Context(), m.identity, m.origin, nil, agentAttentionRespond{
						Server: m.peer, agentAttentionTarget: agentAttentionTarget{ID: asked.ID, TaskID: asked.TaskID, TurnID: asked.TurnID}, Text: "Keep the bounded scope",
					}); err != nil {
						t.Fatal(err)
					}
					close(runner.releaseFirst)
					waitAttentionExecutions(t, worker)
					if remote {
						if _, err := m.a.remoteAgentAuthorized(t.Context(), m.identity, m.origin, "", remoteAgentOperation{Server: m.peer, singleTaskRead: true, federationAgentPayload: federationAgentPayload{Operation: "task", TaskID: asked.TaskID}}, nil); err != nil {
							t.Fatal(err)
						}
					}
					stored := storedAttention(t, m.a, asked.ID)
					if stored.State != scenario.wantState || stored.Reason != scenario.wantReason || runner.runs.Load() != scenario.wantRuns ||
						stored.Answer == nil || (stored.Answer.ReadAt != 0) != scenario.wantRead || (stored.Answer.DeliveredAt != 0) != scenario.wantRead {
						t.Fatalf("unexpected resume outcome: %+v; runs=%d", stored, runner.runs.Load())
					}
					if scenario.wantRead && (stored.SystemResumes != 2 || stored.ReminderAt == 0) {
						t.Fatalf("missing single reminder receipt: %+v", stored)
					}
				})
			}
		})
	}
}

func TestAttentionWaitingStopsAndRejectsLateAnswers(t *testing.T) {
	for _, action := range []string{"cancel", "revoke login", "expire login", "close host", "restart host"} {
		t.Run(action, func(t *testing.T) {
			runner := &agentAttentionLifecycleRunner{
				asked: make(chan agentAttention, 1), target: make(chan agentAttentionTarget, 1), releaseFirst: make(chan struct{}),
				resumed: make(chan agent.AgentRequest, 1), acked: make(chan error, 1), firstExited: make(chan struct{}),
			}
			m := newLocalDelegationCapabilityFixture(t, runner)
			runner.app = m.a
			m.execute(t, "delegate", map[string]any{
				"server": localAgentServer, "project": m.project, "agent": "codex", "message": "Wait for an exact answer", "request_id": chatmodel.NewID(),
			}, allowFederationCodeMode).data(t)
			asked := waitDelegationSignal(t, runner.asked)
			close(runner.releaseFirst)
			waitDelegationSignal(t, runner.firstExited)
			switch action {
			case "cancel":
				m.execute(t, "cancel", map[string]string{"server": localAgentServer, "task_id": asked.TaskID}, allowFederationCodeMode).data(t)
			case "revoke login":
				if _, err := m.a.store.db.Exec(`DELETE FROM auth_sessions WHERE token_hash=?`, m.identity.TokenHash); err != nil {
					t.Fatal(err)
				}
			case "expire login":
				if _, err := m.a.store.db.Exec(`UPDATE auth_sessions SET expires_at=0 WHERE token_hash=?`, m.identity.TokenHash); err != nil {
					t.Fatal(err)
				}
			case "close host", "restart host":
				if err := m.a.Close(); err != nil {
					t.Fatal(err)
				}
			}
			waitAttentionExecutions(t, m.a)
			stored := storedAttention(t, m.a, asked.ID)
			if stored.State != attentionExpiry || stored.Answer != nil || runner.runs.Load() != 1 {
				t.Fatalf("stopped execution was revived: %+v; runs=%d", stored, runner.runs.Load())
			}
			responder := m.a
			if action == "restart host" {
				responder = NewApp(m.a.store, &fakeRunner{}, "", "")
				t.Cleanup(func() { _ = responder.Close() })
				body, err := responder.remoteAgentCalls(t.Context(), m.identity.User.ID, m.origin, false)
				if err != nil || !strings.Contains(string(body), `"state":"expired"`) {
					t.Fatalf("restart lost the expired question: %s (%v)", body, err)
				}
			}
			if _, err := responder.respondAgentAttention(t.Context(), m.identity, m.origin, nil, agentAttentionRespond{
				Server: localAgentServer, agentAttentionTarget: agentAttentionTarget{ID: asked.ID, TaskID: asked.TaskID, TurnID: asked.TurnID}, Text: "Late answer",
			}); err == nil {
				t.Fatal("late answer revived a stopped execution")
			}
		})
	}
}

func waitAttentionExecutions(t *testing.T, a *App) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		a.turns.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		// 先停止并等待拥有的任务，不把失败路径的等待 goroutine 留在清理之后。
		_ = a.Close()
		<-done
		t.Fatal("Attention execution did not finish")
	}
}

func storedAttention(t *testing.T, a *App, id string) agentAttention {
	t.Helper()
	var body string
	if err := a.store.db.QueryRowContext(t.Context(), `SELECT body FROM agent_attentions WHERE id=?`, id).Scan(&body); err != nil {
		t.Fatal(err)
	}
	var item agentAttention
	if err := json.Unmarshal([]byte(body), &item); err != nil {
		t.Fatal(err)
	}
	return item
}

func mustJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func codeModeResultData(t *testing.T, response any) json.RawMessage {
	t.Helper()
	recorder, ok := response.(*httptest.ResponseRecorder)
	if !ok {
		t.Fatalf("unexpected response %T", response)
	}
	var output federationCodeModeResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &output); err != nil {
		t.Fatal(err)
	}
	if output.Result.IsError {
		t.Fatalf("attention call failed: %s", recorder.Body.String())
	}
	return output.Result.Structured.Result
}

type agentAttentionLifecycleRunner struct {
	fakeRunner
	app          *App
	runs         atomic.Int32
	asked        chan agentAttention
	target       chan agentAttentionTarget
	releaseFirst chan struct{}
	resumed      chan agent.AgentRequest
	acked        chan error
	resumeError  error
	noNative     bool
	noAck        bool
	newNative    bool
	firstExited  chan struct{}
}

func (r *agentAttentionLifecycleRunner) call(ctx context.Context, request agent.AgentRequest, id string, input any) (agentAttention, error) {
	if request.MCP == nil {
		return agentAttention{}, errors.New("missing worker MCP grant")
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		return agentAttention{}, err
	}
	r.app.agentMCP.mu.Lock()
	current := r.app.agentMCP.grants[tokenHash(request.MCP.Token)]
	if current == nil {
		r.app.agentMCP.mu.Unlock()
		return agentAttention{}, errors.New("worker grant expired")
	}
	grant := *current
	grant.steers = nil
	r.app.agentMCP.mu.Unlock()
	value, err := r.app.callCodeModeCapability(ctx, grant, id, encoded)
	if err != nil {
		return agentAttention{}, err
	}
	item, ok := value.(agentAttention)
	if !ok {
		return agentAttention{}, errors.New("unexpected Attention response")
	}
	return item, nil
}

func (r *agentAttentionLifecycleRunner) Run(ctx context.Context, request agent.AgentRequest, _ func(agent.AgentEvent) error) (agent.AgentResult, error) {
	switch r.runs.Add(1) {
	case 1:
		if r.firstExited != nil {
			defer close(r.firstExited)
		}
		item, err := r.call(ctx, request, "attention.ask", agentAttentionAsk{
			RequestID: chatmodel.NewID(), Question: "Choose the exact bounded approach", Recipient: attentionUser, Wait: true,
		})
		if err != nil {
			return agent.AgentResult{}, err
		}
		r.asked <- item
		select {
		case <-r.releaseFirst:
		case <-ctx.Done():
			return agent.AgentResult{}, ctx.Err()
		}
		nativeID := "attention-native-session"
		if r.noNative {
			nativeID = ""
		}
		return agent.AgentResult{SessionID: nativeID, Text: "Waiting for the answer"}, nil
	case 2, 3:
		r.resumed <- request
		if r.resumeError != nil {
			return agent.AgentResult{}, r.resumeError
		}
		if r.newNative {
			return agent.AgentResult{SessionID: "another-native-session"}, nil
		}
		if r.noAck {
			return agent.AgentResult{SessionID: request.NativeSessionID}, nil
		}
		var target agentAttentionTarget
		select {
		case target = <-r.target:
		case <-ctx.Done():
			return agent.AgentResult{}, ctx.Err()
		}
		item, err := r.call(ctx, request, "attention.wait", agentAttentionWaitInput{
			agentAttentionTarget: target, TimeoutSeconds: 1,
		})
		if err == nil && item.ID != target.ID {
			return agent.AgentResult{}, errors.New("Attention wait returned another question")
		}
		if err == nil && (item.Answer.DeliveredAt != 0 || item.Answer.ReadAt != 0) {
			return agent.AgentResult{}, errors.New("resume was marked read before the runner returned or acknowledged")
		}
		if err == nil {
			_, err = r.call(ctx, request, "attention.ack", agentAttentionAckInput{
				agentAttentionTarget: agentAttentionTarget{ID: item.ID, TaskID: item.TaskID, TurnID: item.TurnID}, AnswerRevision: item.Answer.Revision,
			})
		}
		r.acked <- err
		if err != nil {
			return agent.AgentResult{}, err
		}
		return agent.AgentResult{SessionID: request.NativeSessionID, Text: "Completed after the answer"}, nil
	default:
		return agent.AgentResult{}, errors.New("unexpected extra native run")
	}
}

func TestLocalAttentionResumesTheSameApplicationTurn(t *testing.T) {
	runner := &agentAttentionLifecycleRunner{
		asked: make(chan agentAttention, 1), target: make(chan agentAttentionTarget, 1), releaseFirst: make(chan struct{}),
		resumed: make(chan agent.AgentRequest, 1), acked: make(chan error, 1),
	}
	m := newLocalDelegationCapabilityFixture(t, runner)
	runner.app = m.a
	result := m.execute(t, "delegate", map[string]any{
		"server": localAgentServer, "project": m.project, "agent": "codex", "message": "Ask and wait for a bounded answer", "request_id": chatmodel.NewID(),
	}, allowFederationCodeMode)
	var task remoteAgentMCPTask
	if err := json.Unmarshal(result.data(t), &task); err != nil || task.ID == "" {
		t.Fatalf("delegate result: %+v (%v)", task, err)
	}
	var asked agentAttention
	select {
	case asked = <-runner.asked:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not ask its question")
	}
	if asked.State != attentionOpen || asked.TaskID != task.ID || asked.TurnID != task.TurnID {
		t.Fatalf("question is not bound to the exact Worker execution: %+v", asked)
	}
	_, err := m.a.respondAgentAttention(t.Context(), m.identity, m.origin, nil, agentAttentionRespond{
		Server: localAgentServer, agentAttentionTarget: agentAttentionTarget{ID: asked.ID, TaskID: asked.TaskID, TurnID: asked.TurnID}, Text: "Use the bounded approach",
	})
	if err != nil {
		t.Fatal(err)
	}
	runner.target <- agentAttentionTarget{ID: asked.ID, TaskID: asked.TaskID, TurnID: asked.TurnID}
	close(runner.releaseFirst)
	var resumed agent.AgentRequest
	select {
	case resumed = <-runner.resumed:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not resume the same application turn")
	}
	if resumed.TurnID != task.TurnID || resumed.NativeSessionID != "attention-native-session" ||
		!strings.Contains(resumed.Prompt, asked.ID) || !strings.Contains(resumed.Prompt, "Use the bounded approach") {
		t.Fatalf("resume changed the application/native turn or lost the answer: turn=%s native=%s prompt=%s", resumed.TurnID, resumed.NativeSessionID, resumed.Prompt)
	}
	select {
	case err := <-runner.acked:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not acknowledge the answer")
	}
	var stored agentAttention
	var body string
	if err := m.a.store.db.QueryRowContext(t.Context(), `SELECT body FROM agent_attentions WHERE id=?`, asked.ID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(body), &stored); err != nil || stored.State != attentionAcked || stored.Answer == nil || stored.Answer.ProcessedAt == 0 {
		t.Fatalf("worker did not persist the exact answer acknowledgment: %+v (%v)", stored, err)
	}
}
