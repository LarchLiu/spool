package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestRemoteAttentionSignedDeliveryAndAck(t *testing.T) {
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	f := remoteFixtureForTest(t, runner)
	m := newFederationCodeModeFixture(t, f)
	m.direct = true
	var task remoteAgentTask
	if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{"server": f.peer, "project": f.project, "agent": "codex", "message": "Ask a bounded question", "request_id": chatmodel.NewID()}, allowFederationCodeMode).data(t), &task); err != nil || !task.AttentionBridge {
		t.Fatalf("Attention protocol was not negotiated: %+v %v", task, err)
	}
	request := waitDelegationSignal(t, runner.started)
	ask := agentAttentionAsk{RequestID: chatmodel.NewID(), Question: "Which existing path should I use?", Recipient: attentionParent, Options: []string{"Keep current", "Return work"}, Wait: true}
	var item agentAttention
	if err := json.Unmarshal(codeModeResultData(t, testCodeModeCapability(t.Context(), f.b, request.MCP, "attention.ask", mustJSON(t, ask))), &item); err != nil || item.Server != f.peer || item.TaskID != task.ID || item.TurnID != task.TurnID || item.ParentTurn != m.turn {
		t.Fatalf("wrong remote ownership: %+v %v", item, err)
	}
	var repeated agentAttention
	if err := json.Unmarshal(codeModeResultData(t, testCodeModeCapability(t.Context(), f.b, request.MCP, "attention.ask", mustJSON(t, ask))), &repeated); err != nil || repeated.ID != item.ID {
		t.Fatalf("ask retry created another question: %+v %v", repeated, err)
	}
	parent := delegationTestGrant(f.a, m.config)
	state := &agentDelegationWait{store: f.a.store}
	state.observe(parent, f.peer, task, true)
	questions, err := f.a.deliverParentAttention(t.Context(), state)
	if err != nil || len(questions) != 1 || questions[0].ID != item.ID {
		t.Fatalf("remote question did not reach the parent wait loop: %+v %v", questions, err)
	}
	target := agentAttentionTarget{ID: item.ID, TaskID: item.TaskID, TurnID: item.TurnID}
	cross := target
	cross.TurnID = chatmodel.NewID()
	failed := testCodeModeCapability(t.Context(), f.b, request.MCP, "attention.wait", mustJSON(t, agentAttentionWaitInput{agentAttentionTarget: cross, TimeoutSeconds: 1}))
	var rejected federationCodeModeResponse
	if err := json.Unmarshal(failed.Body.Bytes(), &rejected); err != nil || !rejected.Result.IsError {
		t.Fatalf("cross-turn request accepted: %s %v", failed.Body.String(), err)
	}
	if _, err := f.a.respondAgentAttention(t.Context(), f.identity, f.origin, &parent, agentAttentionRespond{Server: f.peer, agentAttentionTarget: target, Text: "new input"}); err == nil {
		t.Fatal("parent free text bypassed ordinary message confirmation")
	}
	answered := testCodeModeCapability(t.Context(), f.a, m.config, "attention.respond", mustJSON(t, agentAttentionRespond{Server: f.peer, agentAttentionTarget: target, Option: 2}))
	var answer agentAttention
	if err := json.Unmarshal(codeModeResultData(t, answered), &answer); err != nil || answer.Answer == nil || answer.Answer.Text != "Return work" || answer.Answer.By != attentionParent || answer.Answer.ReadAt != 0 {
		t.Fatalf("wrong bounded answer: %+v %v", answer, err)
	}
	// 主宿主保存事实，Worker 宿主不复制父聊天或 Attention 数据表。
	var count int
	if err := f.b.store.db.QueryRow(`SELECT COUNT(*) FROM agent_attentions`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("remote host duplicated parent facts: %d %v", count, err)
	}
	workerRPC := federationCodeModeFixture{remoteFixture: remoteFixture{a: f.b}, config: request.MCP}
	for _, complete := range []bool{false, true} {
		code := `const answer = await api.call("attention.wait", ` + string(mustJSON(t, agentAttentionWaitInput{agentAttentionTarget: target, TimeoutSeconds: 1})) + `); return answer.answer.text;`
		if complete {
			code = strings.Replace(code, "return answer.answer.text;", "return {answer};", 1)
		}
		response := workerRPC.rpc(t.Context(), request.MCP.Token, "tools/call", map[string]any{"name": "execute", "arguments": map[string]string{"code": code}})
		var output federationCodeModeResponse
		if err := json.Unmarshal(response.Body.Bytes(), &output); err != nil || output.Result.IsError {
			t.Fatalf("remote script failed: %s %v", response.Body.String(), err)
		}
		stored := storedAttention(t, f.a, item.ID)
		if (stored.Answer.ReadAt != 0) != complete {
			t.Fatalf("wrong remote delivery receipt: %+v", stored)
		}
	}
	acked := testCodeModeCapability(t.Context(), f.b, request.MCP, "attention.ack", mustJSON(t, agentAttentionAckInput{agentAttentionTarget: target, AnswerRevision: 1}))
	if err := json.Unmarshal(codeModeResultData(t, acked), &answer); err != nil || answer.State != attentionAcked || answer.Answer.ProcessedAt == 0 {
		t.Fatalf("remote consumption not confirmed: %+v %v", answer, err)
	}
	runner.advance <- struct{}{}
}

func TestRemoteStructuredAttentionUsesExactParentWithoutSiblings(t *testing.T) {
	for _, invalidation := range []string{"later parent", "source login", "peer generation"} {
		t.Run(invalidation, func(t *testing.T) {
			runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
			m, _, work := remoteWorkSetup(t, runner)
			args := remoteWorkArgs(m, work)
			var task remoteAgentTask
			if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &task); err != nil || !task.AttentionBridge || task.CollaborationTurn != "" {
				t.Fatalf("structured Attention was not independently negotiated: %+v %v", task, err)
			}
			request := waitDelegationSignal(t, runner.started)
			worker := delegationTestGrant(m.b, request.MCP)
			if !worker.messageTask.structuredWork || worker.messageTask.attentionTurn != m.turn || worker.messageTask.allowsPeerMessages() {
				t.Fatalf("Attention changed the sibling scope: %+v", worker.messageTask)
			}
			var members int
			if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_collaborators WHERE origin_chat=?`, m.origin).Scan(&members); err != nil || members != 0 {
				t.Fatalf("structured work joined sibling collaboration: %d %v", members, err)
			}
			ask := agentAttentionAsk{RequestID: chatmodel.NewID(), Question: "Which existing result should remain?", Recipient: attentionParent, Options: []string{"Keep current", "Return work"}, Wait: true}
			var item agentAttention
			if err := json.Unmarshal(codeModeResultData(t, testCodeModeCapability(t.Context(), m.b, request.MCP, "attention.ask", mustJSON(t, ask))), &item); err != nil || item.ParentTurn != m.turn || item.TaskID != task.ID || item.TurnID != task.TurnID {
				t.Fatalf("structured question lost exact ownership: %+v %v", item, err)
			}
			parent := delegationTestGrant(m.a, m.config)
			state := &agentDelegationWait{store: m.a.store}
			state.observe(parent, m.peer, task, true)
			questions, err := m.a.deliverParentAttention(t.Context(), state)
			if err != nil || len(questions) != 1 || questions[0].ID != item.ID {
				t.Fatalf("parent wait did not receive structured Attention: %+v %v", questions, err)
			}
			target := agentAttentionTarget{ID: item.ID, TaskID: task.ID, TurnID: task.TurnID}
			wrongParent := worker
			scope := *worker.messageTask
			scope.attentionTurn = chatmodel.NewID()
			wrongParent.messageTask = &scope
			wrongCtx, stopWrong := context.WithTimeout(t.Context(), time.Second)
			_, wrongErr := m.b.childRemoteAttention(wrongCtx, wrongParent, remoteAttentionRequest{Operation: "wait", Target: &target}, 0)
			stopWrong()
			if wrongErr == nil {
				t.Fatal("signed worker request accepted a different parent execution")
			}
			codeModeResultData(t, testCodeModeCapability(t.Context(), m.a, m.config, "attention.respond", mustJSON(t, agentAttentionRespond{Server: m.peer, agentAttentionTarget: target, Option: 1})))
			var answered agentAttention
			if err := json.Unmarshal(codeModeResultData(t, testCodeModeCapability(t.Context(), m.b, request.MCP, "attention.wait", mustJSON(t, agentAttentionWaitInput{agentAttentionTarget: target}))), &answered); err != nil || answered.Answer == nil || answered.Answer.Text != "Keep current" || answered.Answer.ReadAt == 0 {
				t.Fatalf("structured answer was not delivered: %+v %v", answered, err)
			}
			codeModeResultData(t, testCodeModeCapability(t.Context(), m.b, request.MCP, "attention.ack", mustJSON(t, agentAttentionAckInput{agentAttentionTarget: target, AnswerRevision: 1})))
			if storedAttention(t, m.a, item.ID).State != attentionAcked {
				t.Fatal("structured answer was not acknowledged")
			}
			ask.RequestID = chatmodel.NewID()
			if err := json.Unmarshal(codeModeResultData(t, testCodeModeCapability(t.Context(), m.b, request.MCP, "attention.ask", mustJSON(t, ask))), &item); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := m.b.awaitRemoteWorkerAttention(ctx, worker); done <- err }()
			switch invalidation {
			case "later parent":
				m = nextCollaborationTurn(t, m, m.identity)
				var recovered remoteAgentTask
				if err := json.Unmarshal(m.execute(t, "delegate", args, nil).data(t), &recovered); err != nil || recovered.ID != task.ID || recovered.TurnID != task.TurnID {
					t.Fatalf("recovery replaced the execution: %+v %v", recovered, err)
				}
			case "source login":
				err = m.a.store.logout(m.identity.TokenHash)
			case "peer generation":
				_, err = m.a.store.db.Exec(`UPDATE federation_peers SET generation=? WHERE id=?`, chatmodel.NewID(), m.peer)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := waitDelegationSignal(t, done); err == nil {
				t.Fatal("structured wait survived loss of original parent authority")
			}
			target.ID = item.ID
			if _, err := m.a.respondAgentAttention(t.Context(), m.identity, m.origin, nil, agentAttentionRespond{Server: m.peer, agentAttentionTarget: target, Option: 1}); err == nil {
				t.Fatal("recovery or revocation reconstructed the original Attention grant")
			}
			if storedAttention(t, m.a, item.ID).Answer != nil {
				t.Fatal("invalid authority recorded an answer")
			}
			runner.advance <- struct{}{}
			waitAttentionExecutions(t, m.b)
		})
	}
}

func TestRemoteAttentionHumanAnswerAndRelease(t *testing.T) {
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	f := remoteFixtureForTest(t, runner)
	m := newFederationCodeModeFixture(t, f)
	m.direct = true
	var task remoteAgentTask
	if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{"server": f.peer, "project": f.project, "agent": "codex", "message": "Wait for a user decision", "request_id": chatmodel.NewID()}, allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	request := waitDelegationSignal(t, runner.started)
	var item agentAttention
	if err := json.Unmarshal(codeModeResultData(t, testCodeModeCapability(t.Context(), f.b, request.MCP, "attention.ask", mustJSON(t, agentAttentionAsk{RequestID: chatmodel.NewID(), Question: "Which result should remain?", Recipient: attentionUser, Wait: true}))), &item); err != nil {
		t.Fatal(err)
	}
	target := agentAttentionTarget{ID: item.ID, TaskID: item.TaskID, TurnID: item.TurnID}
	parent := delegationTestGrant(f.a, m.config)
	if _, err := f.a.respondAgentAttention(t.Context(), f.identity, f.origin, &parent, agentAttentionRespond{Server: f.peer, agentAttentionTarget: target, Option: 1}); err == nil {
		t.Fatal("parent answered a user-required remote question")
	}
	body := mustJSON(t, agentAttentionRespond{Server: f.peer, agentAttentionTarget: target, Text: "Keep the existing result"})
	httpRequest := httptest.NewRequest(http.MethodPost, "/api/federation/attention", strings.NewReader(string(body)))
	httpRequest.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	f.a.agentAttentionResponse(response, httpRequest, f.identity)
	if response.Code != http.StatusOK {
		t.Fatalf("remote human answer: %d %s", response.Code, response.Body.String())
	}
	worker := delegationTestGrant(f.b, request.MCP)
	next, err := f.b.childRemoteAttention(t.Context(), worker, remoteAttentionRequest{Operation: "next"}, 0)
	var ready remoteAttentionNext
	if err != nil || json.Unmarshal(next, &ready) != nil || ready.Item == nil || ready.Item.ID != item.ID {
		t.Fatalf("answer not available to the exact remote execution: %s %v", next, err)
	}
	if _, err := f.b.childRemoteAttention(t.Context(), worker, remoteAttentionRequest{Operation: "next", Release: true}, 0); err != nil {
		t.Fatal(err)
	}
	stored := storedAttention(t, f.a, item.ID)
	if stored.State != attentionReturn || stored.Reason != "waiting_window_released" || stored.Answer.ReadAt != 0 {
		t.Fatalf("resource release forged a delivery: %+v", stored)
	}
	if _, err := f.a.respondAgentAttention(t.Context(), f.identity, f.origin, nil, agentAttentionRespond{Server: f.peer, agentAttentionTarget: target, Text: "late answer"}); err == nil {
		t.Fatal("released remote question accepted a late answer")
	}
	runner.advance <- struct{}{}
}

func TestRemoteAttentionOldProtocolOmitsNewFields(t *testing.T) {
	for _, mode := range []string{"ordinary", "structured"} {
		t.Run(mode, func(t *testing.T) {
			var m federationCodeModeFixture
			var args map[string]any
			if mode == "structured" {
				var work agentWorkItem
				m, _, work = remoteWorkSetup(t, &fakeRunner{text: "legacy result"})
				args = remoteWorkArgs(m, work)
			} else {
				m = newFederationCodeModeFixture(t, remoteFixtureForTest(t, &fakeRunner{text: "legacy result"}))
				m.direct = true
				args = map[string]any{"server": m.peer, "project": m.project, "agent": "codex", "message": "Use legacy delegation", "request_id": chatmodel.NewID()}
			}
			dial := m.a.federationDial
			key, err := m.b.store.federationKey()
			if err != nil {
				t.Fatal(err)
			}
			var sent, probed bool
			m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var message federationMessage
				if err := json.Unmarshal(body, &message); err != nil {
					return nil, err
				}
				if message.Agent != nil && message.Agent.Operation == federationAttentionCapability {
					probed = true
					return (federationMessage{Version: message.Version, From: message.To, To: message.From, Action: message.Action, Nonce: message.Nonce, SentAt: time.Now().UnixMilli(), Active: true, Response: true, Agent: &federationAgentPayload{Operation: message.Agent.Operation, Error: federationUnknownOperation}}).encode(key)
				}
				if message.Agent != nil && (isFederationCollaborationDelegate(message.Agent.Operation) || message.Agent.WorkShare != nil) {
					sent = true
					if strings.Contains(string(body), `"attention_bridge"`) || strings.Contains(string(body), `"attention":`) {
						t.Error("new fields leaked to an old server")
					}
				}
				return dial(ctx, peer, body)
			}
			var task remoteAgentTask
			if err := json.Unmarshal(m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &task); err != nil || !sent || !probed || task.AttentionBridge {
				t.Fatalf("old protocol did not degrade explicitly: %+v %v", task, err)
			}
			waitAttentionExecutions(t, m.b)
		})
	}
}

func TestRemoteAttentionRevocationInterruptsWait(t *testing.T) {
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	f := remoteFixtureForTest(t, runner)
	m := newFederationCodeModeFixture(t, f)
	m.direct = true
	m.execute(t, "delegate", map[string]any{"server": f.peer, "project": f.project, "agent": "codex", "message": "Wait without retaining a guest", "request_id": chatmodel.NewID()}, allowFederationCodeMode).data(t)
	request := waitDelegationSignal(t, runner.started)
	var item agentAttention
	if err := json.Unmarshal(codeModeResultData(t, testCodeModeCapability(t.Context(), f.b, request.MCP, "attention.ask", mustJSON(t, agentAttentionAsk{RequestID: chatmodel.NewID(), Question: "Wait for the user?", Recipient: attentionUser, Wait: true}))), &item); err != nil {
		t.Fatal(err)
	}
	grant := delegationTestGrant(f.b, request.MCP)
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() { _, err := f.b.awaitRemoteWorkerAttention(ctx, grant); done <- err }()
	f.a.store.logout(f.identity.TokenHash)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("revoked source login did not stop remote waiting")
		}
	case <-ctx.Done():
		t.Fatal("remote wait ignored source revocation")
	}
	if _, err := f.a.respondAgentAttention(t.Context(), f.identity, f.origin, nil, agentAttentionRespond{Server: f.peer, agentAttentionTarget: agentAttentionTarget{ID: item.ID, TaskID: item.TaskID, TurnID: item.TurnID}, Text: "late answer"}); err == nil {
		t.Fatal("revoked execution accepted a late answer")
	}
	runner.advance <- struct{}{}
}
