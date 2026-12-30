package workspace

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type agentTaskMessageTestRunner struct {
	fakeRunner
	started chan agent.AgentRequest
	advance chan struct{}
}

func (r *agentTaskMessageTestRunner) Run(ctx context.Context, req agent.AgentRequest, _ func(agent.AgentEvent) error) (agent.AgentResult, error) {
	select {
	case r.started <- req:
	case <-ctx.Done():
		return agent.AgentResult{}, ctx.Err()
	}
	select {
	case <-r.advance:
		return agent.AgentResult{Text: "Result independent of messages"}, nil
	case <-ctx.Done():
		return agent.AgentResult{}, ctx.Err()
	}
}

func childTaskMessageRPC(t *testing.T, config *agent.MCPServer, tool string, arguments any) (int, []byte) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": arguments}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, config.URL, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+config.Token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	result, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, result
}

func childTaskMessageTool(t *testing.T, config *agent.MCPServer, op string, arguments any) federationCodeModeResponse {
	t.Helper()
	encoded, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	code := fmt.Sprintf(`return await api.call(%q, %s);`, "federation."+op, encoded)
	status, body := childTaskMessageRPC(t, config, "execute", map[string]string{"code": code})
	var output federationCodeModeResponse
	if status != http.StatusOK || json.Unmarshal(body, &output) != nil || len(output.Result.Content) != 1 || output.Error != nil {
		t.Fatalf("unexpected child tool response: %d %s", status, body)
	}
	return output
}

func childTaskMessageSchemas(t *testing.T, config *agent.MCPServer) map[string]map[string]any {
	t.Helper()
	status, body := childTaskMessageRPC(t, config, "search", map[string]any{"include_schema": true})
	var search codeModeSearchResult
	var reply federationCodeModeResponse
	if status != http.StatusOK || json.Unmarshal(body, &reply) != nil || json.Unmarshal(reply.data(t), &search) != nil {
		t.Fatalf("invalid child capability search: %d %s", status, body)
	}
	out := make(map[string]map[string]any, len(search.Capabilities))
	for _, item := range search.Capabilities {
		properties, ok := item.InputSchema["properties"].(map[string]any)
		if !ok || out[item.ID] != nil || properties["server"] != nil || properties["task_id"] != nil && !strings.HasPrefix(item.ID, "attention.") {
			t.Fatalf("invalid or unrestricted child capability: %+v", item)
		}
		out[item.ID] = properties
	}
	return out
}

func TestAgentTaskMessagesViaMCP(t *testing.T) {
	t.Parallel()
	for _, location := range []string{"local", "signed_remote"} {
		t.Run(location, func(t *testing.T) {
			runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 2), advance: make(chan struct{}, 2)}
			var m federationCodeModeFixture
			if location == "local" {
				m = newLocalDelegationFixture(t, runner)
			} else {
				m = newFederationCodeModeFixture(t, remoteFixtureForTest(t, runner))
			}
			server := m.peer
			if location == "local" {
				server = localAgentServer
			}
			delegate := func(conversation string) (remoteAgentMCPTask, agent.AgentRequest) {
				t.Helper()
				in := map[string]any{"server": server, "project": m.project, "agent": "codex", "message": "Summarize the assigned work", "request_id": chatmodel.NewID()}
				if conversation != "" {
					in["conversation_id"] = conversation
				}
				var task remoteAgentMCPTask
				if err := json.Unmarshal(m.execute(t, "delegate", in, allowFederationCodeMode).data(t), &task); err != nil || task.Status != "running" {
					t.Fatalf("delegation: %+v (%v)", task, err)
				}
				select {
				case req := <-runner.started:
					if req.MCP == nil || req.ChatID != task.Conversation || !chatmodel.ValidID(req.TurnID) {
						t.Fatalf("child missing a dedicated task credential: %+v", req)
					}
					return task, req
				case <-time.After(3 * time.Second):
					t.Fatal("runner did not start")
					return remoteAgentMCPTask{}, agent.AgentRequest{}
				}
			}
			task, req := delegate("")
			schemas := childTaskMessageSchemas(t, req.MCP)
			sendSchema, hasSend := schemas["federation.send"]
			inboxSchema, hasInbox := schemas["federation.inbox"]
			peersSchema, hasPeers := schemas["federation.peers"]
			_, hasReport := schemas["work.submit_report"]
			if hasReport != (location == "local") {
				t.Fatalf("direct reports must only be available to local workers: %+v", schemas)
			}
			if hasReport {
				delete(schemas, "work.submit_report")
			}
			hasAttention := schemas["attention.ask"] != nil && schemas["attention.wait"] != nil && schemas["attention.ack"] != nil
			if !hasAttention {
				t.Fatalf("negotiated workers must have the scoped Attention capabilities: %+v", schemas)
			}
			if hasAttention {
				delete(schemas, "attention.ask")
				delete(schemas, "attention.wait")
				delete(schemas, "attention.ack")
			}
			if len(schemas) != 3 || !hasSend || !hasInbox || !hasPeers || len(peersSchema) != 0 || inboxSchema["channel"] == nil {
				t.Fatalf("unexpected collaboration-capable child schemas: %+v", schemas)
			}
			to, _ := sendSchema["to"].(map[string]any)
			properties, _ := to["properties"].(map[string]any)
			if to["type"] != "object" || len(properties) != 2 || properties["server"] == nil || properties["task_id"] == nil {
				t.Fatalf("child send schema did not describe a scoped recipient: %+v", to)
			}
			for _, test := range []struct {
				op   string
				args map[string]string
			}{
				{"delegate", map[string]string{"server": server}},
				{"send", map[string]string{"message": "not a direct cross-target message", "server": server}},
				{"inbox", map[string]string{"task_id": task.ID}},
			} {
				if resp := childTaskMessageTool(t, req.MCP, test.op, test.args); !resp.Result.IsError {
					t.Fatalf("child escaped its task scope: %s", test.op)
				}
			}
			parent := map[string]any{"server": server, "task_id": task.ID}
			text := "Clarify only the assigned detail\nKeep it brief."
			send := map[string]any{"server": server, "task_id": task.ID, "message": text}
			if resp := m.execute(t, "send", send, func(approval chatmodel.ApprovalRequest) bool {
				if !strings.Contains(approval.Detail, fmt.Sprintf("%q", text)) || !strings.Contains(approval.Detail, task.ID) || !strings.Contains(approval.Detail, server) {
					t.Fatalf("approval did not show exact message and destination: %s", approval.Detail)
				}
				return false
			}); !resp.Result.IsError {
				t.Fatal("declining the parent prompt sent a message")
			}
			assertTaskMessageTexts(t, childTaskMessageTool(t, req.MCP, "inbox", map[string]any{}).data(t))
			m.execute(t, "send", send, allowFederationCodeMode).data(t)
			assertTaskMessageTexts(t, childTaskMessageTool(t, req.MCP, "inbox", map[string]any{}).data(t), text)
			childTaskMessageTool(t, req.MCP, "send", map[string]string{"message": "Scoped partial result"}).data(t)
			page := assertTaskMessageTexts(t, m.execute(t, "inbox", parent, nil).data(t), "Scoped partial result")
			assertTaskMessageTexts(t, m.execute(t, "inbox", map[string]any{"server": server, "task_id": task.ID, "after": page.After}, nil).data(t))
			// No raw HTTP/client operation can replace the parent model's confirmation.
			if _, err := m.a.remoteAgent(t.Context(), m.identity, m.origin, m.turn, remoteAgentOperation{Server: server, federationAgentPayload: federationAgentPayload{Operation: "send", TaskID: task.ID, Message: "bypass"}}); err == nil {
				t.Fatal("unsigned-by-grant parent API reached the message operation")
			}
			if location == "signed_remote" {
				// A valid ticket and signature for the wrong root must still be rejected
				// by the target, even if the source-side receipt check is bypassed here.
				root, _ := m.a.store.getSession(m.origin)
				other, err := m.a.store.CreateChat(m.identity.User.ID, root.ProjectID, chatmodel.BackendCodex)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := m.a.remoteAgentAuthorized(t.Context(), m.identity, other.ID, m.turn, remoteAgentOperation{Server: server, federationAgentPayload: federationAgentPayload{Operation: "inbox", TaskID: task.ID}}, func(string) error { return nil }); err == nil || err.Error() != errAgentTaskMessageAccess.Error() {
					t.Fatalf("wrong remote root was not rejected by target: %v", err)
				}
			}
			runner.advance <- struct{}{}
			var finished remoteAgentMCPTask
			if err := json.Unmarshal(m.execute(t, "task", map[string]any{"server": server, "task_id": task.ID, "wait_seconds": 5}, nil).data(t), &finished); err != nil || finished.Status != "completed" || finished.Text != "Result independent of messages" {
				t.Fatalf("message operations altered the task result or lifecycle: %+v (%v)", finished, err)
			}
			assertTaskMessageTexts(t, m.execute(t, "inbox", parent, nil).data(t), "Scoped partial result")
			next, nextReq := delegate(task.Conversation)
			if next.ID == task.ID || nextReq.MCP.Token == req.MCP.Token {
				t.Fatal("continuation reused the old task scope")
			}
			assertTaskMessageTexts(t, childTaskMessageTool(t, nextReq.MCP, "inbox", map[string]any{}).data(t))
			if status, body := childTaskMessageRPC(t, req.MCP, "search", map[string]any{}); status != http.StatusUnauthorized {
				t.Fatalf("old grant retained access after continuation: %d %s", status, body)
			}
			host := m.a
			if location == "signed_remote" {
				host = m.b
			}
			// Even a stale running receipt must not authorize a different turn
			// in the same continuing conversation.
			if _, err := host.store.db.Exec(`UPDATE federation_agent_tasks SET state='running' WHERE id=?`, task.ID); err != nil {
				t.Fatal(err)
			}
			if resp := m.execute(t, "send", send, allowFederationCodeMode); !resp.Result.IsError {
				t.Fatal("old task accepted messages intended for the new turn")
			}
			if location == "local" {
				if err := m.a.store.logout(m.identity.TokenHash); err != nil {
					t.Fatal(err)
				}
			} else {
				source, err := m.a.store.FederationIdentity()
				if err != nil {
					t.Fatal(err)
				}
				peer := mustFederationPeer(t, m.b.store, source.ID)
				peer.Name = "Updated source policy"
				if err := m.b.store.UpdateFederationPeer(peer); err != nil {
					t.Fatal(err)
				}
			}
			if status, body := childTaskMessageRPC(t, nextReq.MCP, "search", map[string]any{}); status != http.StatusUnauthorized {
				t.Fatalf("live child grant survived revocation of its source authority: %d %s", status, body)
			}
			runner.advance <- struct{}{}
		})
	}
}

func assertTaskMessageTexts(t *testing.T, data json.RawMessage, want ...string) agentTaskMessagePage {
	t.Helper()
	var page agentTaskMessagePage
	if err := json.Unmarshal(data, &page); err != nil || len(page.Items) != len(want) {
		t.Fatalf("expected messages %q, got %s (%v)", want, data, err)
	}
	for i, item := range page.Items {
		if item.Message != want[i] || item.Cursor == "" || item.CreatedAt == 0 {
			t.Fatalf("expected messages %q, got %s", want, data)
		}
	}
	return page
}

func TestAgentTaskMessagesPaginationAndLimits(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := testUser(t, s, "task-message-user")
	project := testProject(t, s, u)
	chat, err := s.CreateChat(u.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	insertTask := func(tx *sql.Tx) string {
		t.Helper()
		id := chatmodel.NewID()
		if _, err := tx.ExecContext(ctx, `INSERT INTO federation_agent_tasks VALUES(?,?,?,?,?,?,?,?,?,?,?)`, id, localAgentServer, u.ID, chat.ID, "", id, "", chat.ID, "running", "{}", 0); err != nil {
			t.Fatal(err)
		}
		return id
	}
	task := insertTask(tx)
	for i := range agentTaskMessageMaxCount {
		if _, err := sendAgentTaskMessage(ctx, tx, task, agentTaskToChild, fmt.Sprint(i+1)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sendAgentTaskMessage(ctx, tx, task, agentTaskToChild, "over count"); err == nil {
		t.Fatal("message count limit not enforced")
	}
	text := strings.Repeat("\x01", agentTaskMessageMaxBytes) // six encoded bytes per text byte
	for range agentTaskMessageMaxTotal / agentTaskMessageMaxBytes {
		if _, err := sendAgentTaskMessage(ctx, tx, task, agentTaskToParent, text); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sendAgentTaskMessage(ctx, tx, task, agentTaskToParent, "over bytes"); err == nil {
		t.Fatal("message byte limit not enforced")
	}
	read := func(direction int, in agentTaskMessageInput) (agentTaskMessagePage, json.RawMessage) {
		t.Helper()
		page, err := readAgentTaskMessages(ctx, tx, task, direction, in)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(page)
		if err != nil || len(data) > agentTaskMessagePageMax {
			t.Fatalf("unbounded page: %d bytes (%v)", len(data), err)
		}
		return page, data
	}
	page, data := read(agentTaskToChild, agentTaskMessageInput{Limit: 2})
	assertTaskMessageTexts(t, data, "1", "2")
	if page.Before != "1" || page.After != "2" || !page.HasMore {
		t.Fatalf("wrong initial page: %+v", page)
	}
	page, data = read(agentTaskToChild, agentTaskMessageInput{After: page.After, Limit: 2})
	assertTaskMessageTexts(t, data, "3", "4")
	page, data = read(agentTaskToChild, agentTaskMessageInput{Before: page.Before, Limit: 2})
	assertTaskMessageTexts(t, data, "1", "2")
	if page.HasMore {
		t.Fatal("earliest backward page incorrectly reported more")
	}
	page, data = read(agentTaskToParent, agentTaskMessageInput{})
	assertTaskMessageTexts(t, data, text, text)
	if !page.HasMore || page.After != "2" {
		t.Fatal("encoded budget did not produce a usable cursor")
	}
	for _, in := range []agentTaskMessageInput{{Before: "1", After: "2"}, {Before: "01"}, {After: "33"}, {Limit: 9}} {
		if in.validate(false) == nil {
			t.Fatalf("invalid pagination accepted: %+v", in)
		}
	}
	if (agentTaskMessageInput{Message: strings.Repeat("界", agentTaskMessageMaxBytes/3+1)}).validate(true) == nil {
		t.Fatal("message size checked characters rather than bytes")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM federation_agent_tasks WHERE id=?`, task); err != nil {
		t.Fatal(err)
	}
	_, data = read(agentTaskToParent, agentTaskMessageInput{})
	assertTaskMessageTexts(t, data)
}
