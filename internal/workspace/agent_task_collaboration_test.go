package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type testCollaborationPeer struct {
	Server string `json:"server"`
	TaskID string `json:"task_id"`
}

type testCollaborationChild struct {
	ref           testCollaborationPeer
	req           agent.AgentRequest
	input         map[string]any
	peerMessaging *bool
	app           *App // direct capability calls in business boundary tests
}

func delegateCollaborationChild(t *testing.T, m federationCodeModeFixture, runner *agentTaskMessageTestRunner, server, project, label string) testCollaborationChild {
	t.Helper()
	in := map[string]any{
		"server": server, "project": project, "agent": "codex", "request_id": chatmodel.NewID(),
		"message": "Review the assigned work",
	}
	if label != "" {
		in["collaboration"] = label
	}
	body := m.execute(t, "delegate", in, allowFederationCodeMode).data(t)
	var task struct {
		remoteAgentMCPTask
		PeerMessaging *bool `json:"peer_messaging"`
	}
	if err := json.Unmarshal(body, &task); err != nil || task.Status != "running" || !chatmodel.ValidID(task.ID) {
		t.Fatalf("expected a running child: %s (%v)", body, err)
	}
	select {
	case req := <-runner.started:
		if req.MCP == nil || req.ChatID != task.Conversation || !chatmodel.ValidID(req.TurnID) {
			t.Fatalf("delegation %s did not start with its own task grant", task.ID)
		}
		child := testCollaborationChild{ref: testCollaborationPeer{server, task.ID}, req: req, input: in, peerMessaging: task.PeerMessaging}
		if m.direct {
			child.app = m.a
			if server != localAgentServer {
				child.app = m.b
			}
		}
		return child
	case <-time.After(3 * time.Second):
		t.Fatal("delegated child did not start")
		return testCollaborationChild{}
	}
}

func (c testCollaborationChild) call(t *testing.T, op string, args any) federationCodeModeResponse {
	t.Helper()
	if c.app != nil {
		body, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		response := testCodeModeCapability(ctx, c.app, c.req.MCP, "federation."+op, body)
		var result federationCodeModeResponse
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	return childTaskMessageTool(t, c.req.MCP, op, args)
}

func (c testCollaborationChild) send(t *testing.T, to testCollaborationChild, message string) federationCodeModeResponse {
	t.Helper()
	return c.call(t, "send", map[string]any{"to": to.ref, "message": message})
}

func (c testCollaborationChild) assertPeers(t *testing.T, want ...testCollaborationChild) {
	t.Helper()
	body := c.call(t, "peers", map[string]any{}).data(t)
	var page struct {
		Items []testCollaborationPeer `json:"items"`
	}
	if err := json.Unmarshal(body, &page); err != nil || len(page.Items) != len(want) {
		t.Fatalf("child %s did not discover exactly %d peer(s): %s (%v)", c.ref.TaskID, len(want), body, err)
	}
	refs := make(map[testCollaborationPeer]bool, len(page.Items))
	for _, item := range page.Items {
		refs[item] = true
	}
	for _, peer := range want {
		if !refs[peer.ref] {
			t.Fatalf("child %s did not discover %v: %s", c.ref.TaskID, peer.ref, body)
		}
	}
}

func assertCollaborationSenders(t *testing.T, body json.RawMessage, want ...testCollaborationPeer) {
	t.Helper()
	var page struct {
		Items []struct {
			Sender testCollaborationPeer `json:"sender"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &page); err != nil || len(page.Items) != len(want) {
		t.Fatalf("expected sender(s) %v, got %s (%v)", want, body, err)
	}
	for i, item := range page.Items {
		if item.Sender != want[i] {
			t.Fatalf("expected sender %v, got %v in %s", want[i], item.Sender, body)
		}
	}
}

func TestAgentTaskCollaborationViaMCP(t *testing.T) {
	t.Parallel()
	for _, location := range []string{"local", "signed_remote"} {
		t.Run(location, func(t *testing.T) {
			runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1)}
			var m federationCodeModeFixture
			var blockOutbound atomic.Bool
			if location == "local" {
				m = newLocalDelegationFixture(t, runner)
			} else {
				f := remoteFixtureForTest(t, runner)
				f.a.runner = runner
				testAgent(t, f.a.store)
				if mustFederationPeer(t, f.a.store, f.peer).Accept {
					t.Fatal("fixture must not accept inbound access from the remote host")
				}
				dial := f.a.federationDial
				f.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
					if blockOutbound.Load() {
						return nil, errors.New("outbound route unavailable")
					}
					return dial(ctx, peer, body)
				}
				m = newFederationCodeModeFixture(t, f)
			}
			root, ok := m.a.store.getSession(m.origin)
			if !ok {
				t.Fatal("parent chat not found")
			}
			oppositeServer, oppositeProject := localAgentServer, root.ProjectID
			if location == "signed_remote" {
				oppositeServer, oppositeProject = m.peer, m.project
			}
			left := delegateCollaborationChild(t, m, runner, localAgentServer, root.ProjectID, "")
			right := delegateCollaborationChild(t, m, runner, oppositeServer, oppositeProject, "")
			labeled := delegateCollaborationChild(t, m, runner, localAgentServer, root.ProjectID, "review")
			labeledPeer := delegateCollaborationChild(t, m, runner, oppositeServer, oppositeProject, "review")
			if left.peerMessaging == nil || !*left.peerMessaging || right.peerMessaging == nil || !*right.peerMessaging {
				t.Fatal("new delegations did not report negotiated peer messaging")
			}
			left.assertPeers(t, right)
			right.assertPeers(t, left)
			labeled.assertPeers(t, labeledPeer)
			labeledPeer.assertPeers(t, labeled)

			if resp := right.send(t, labeled, "not in my group"); !resp.Result.IsError {
				t.Fatal("cross-label message was accepted")
			}
			if resp := labeled.send(t, right, "not in my group either"); !resp.Result.IsError {
				t.Fatal("cross-label message was accepted in the other direction")
			}
			if location == "signed_remote" {
				wrongHost := right
				wrongHost.ref.Server = localAgentServer
				if resp := left.send(t, wrongHost, "legitimate task ID, wrong server"); !resp.Result.IsError {
					t.Fatal("send accepted an incomplete match of the recipient reference")
				}
			}
			labeled.send(t, labeledPeer, "explicit group message").data(t)
			labeledBody := labeledPeer.call(t, "inbox", map[string]string{"channel": "peers"}).data(t)
			assertTaskMessageTexts(t, labeledBody, "explicit group message")
			assertCollaborationSenders(t, labeledBody, labeled.ref)
			assertTaskMessageTexts(t, labeled.call(t, "inbox", map[string]string{"channel": "peers"}).data(t))
			if resp := right.call(t, "delegate", map[string]string{"server": right.ref.Server}); !resp.Result.IsError {
				t.Fatal("collaboration granted delegation authority to a child")
			}

			parentTarget := map[string]string{"server": right.ref.Server, "task_id": right.ref.TaskID}
			for _, text := range []string{"parent one", "parent two"} {
				m.execute(t, "send", map[string]string{"server": right.ref.Server, "task_id": right.ref.TaskID, "message": text}, allowFederationCodeMode).data(t)
			}
			// Delivering to a remote task must not require a live connection from
			// the parent's host to the child host; the queue belongs to the parent.
			blockOutbound.Store(true)
			queued := left.send(t, right, "peer one")
			blockOutbound.Store(false)
			queued.data(t)
			left.send(t, right, "peer two").data(t)
			right.send(t, left, "peer reply").data(t)
			right.call(t, "send", map[string]string{"message": "to parent only"}).data(t)
			assertTaskMessageTexts(t, m.execute(t, "inbox", parentTarget, nil).data(t), "to parent only")
			reply := left.call(t, "inbox", map[string]string{"channel": "peers"}).data(t)
			assertTaskMessageTexts(t, reply, "peer reply")
			assertCollaborationSenders(t, reply, right.ref)
			assertTaskMessageTexts(t, left.call(t, "inbox", map[string]any{}).data(t))

			parentPage := assertTaskMessageTexts(t, right.call(t, "inbox", map[string]any{"limit": 1}).data(t), "parent one")
			peersBody := right.call(t, "inbox", map[string]any{"channel": "peers", "limit": 1}).data(t)
			peersPage := assertTaskMessageTexts(t, peersBody, "peer one")
			assertCollaborationSenders(t, peersBody, left.ref)
			if !parentPage.HasMore || !peersPage.HasMore {
				t.Fatal("both channels should have a separate next page")
			}
			assertTaskMessageTexts(t, right.call(t, "inbox", map[string]string{"after": parentPage.After}).data(t), "parent two")
			peersBody = right.call(t, "inbox", map[string]string{"channel": "peers", "after": peersPage.After}).data(t)
			last := assertTaskMessageTexts(t, peersBody, "peer two")
			assertCollaborationSenders(t, peersBody, left.ref)
			assertTaskMessageTexts(t, right.call(t, "inbox", map[string]string{"channel": "peers", "before": last.Before}).data(t), "peer one")
			assertTaskMessageTexts(t, right.call(t, "inbox", map[string]string{"channel": "peers", "after": last.After}).data(t))

			cookie, csrf := loginRequest(t, m.a, m.identity.User.Username)
			stop := apiRequest(m.a, http.MethodPost, "/api/chats/"+left.req.ChatID+"/stop", `{"turn_id":"`+left.req.TurnID+`"}`, cookie, csrf)
			if stop.Code != http.StatusOK {
				t.Fatalf("could not stop child: HTTP %d %s", stop.Code, stop.Body.String())
			}
			if resp := right.send(t, left, "after stop"); !resp.Result.IsError {
				t.Fatal("message to a stopped local task was accepted")
			}
			if status, _ := childTaskMessageRPC(t, left.req.MCP, "search", map[string]any{}); status != http.StatusUnauthorized {
				t.Fatalf("stopped child retained its grant: HTTP %d", status)
			}
			if location == "signed_remote" {
				// Stop on the child's host without refreshing the parent's receipt.
				// A stale running receipt must not let the stopped child read its queue.
				chat, ok := m.b.store.getSession(labeledPeer.req.ChatID)
				if !ok {
					t.Fatal("remote child chat not found")
				}
				if _, err := m.b.stopTurn(chat, labeledPeer.req.TurnID, chat.UserID); err != nil {
					t.Fatal(err)
				}
				status, _ := childTaskMessageRPC(t, labeledPeer.req.MCP, "execute", map[string]string{"code": `return await api.call("federation.inbox", {channel:"peers"});`})
				if status != http.StatusUnauthorized {
					t.Fatalf("stopped remote child could access its inbox: HTTP %d", status)
				}
			}
			if err := m.a.store.logout(m.identity.TokenHash); err != nil {
				t.Fatal(err)
			}
			status, body := childTaskMessageRPC(t, right.req.MCP, "execute", map[string]string{"code": `return await api.call("federation.inbox", {channel:"peers"});`})
			var output federationCodeModeResponse
			if status != http.StatusUnauthorized && (status != http.StatusOK || json.Unmarshal(body, &output) != nil || !output.Result.IsError) {
				t.Fatalf("live child retained access to peer messages after source login revocation: HTTP %d %s", status, body)
			}
		})
	}
}

func TestAgentTaskCollaborationIsolatesParentChatsTurnsAndUsers(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1)}
	first := newLocalDelegationFixture(t, runner)
	first.direct = true
	ownerChild := delegateCollaborationChild(t, first, runner, localAgentServer, first.project, "review")
	ownerPeer := delegateCollaborationChild(t, first, runner, localAgentServer, first.project, "review")
	otherChat, err := first.a.store.CreateChat(first.identity.User.ID, first.project, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	otherRoot := first.remoteFixture
	otherRoot.origin = otherChat.ID
	otherParent := newFederationCodeModeFixture(t, otherRoot)
	otherChatChild := delegateCollaborationChild(t, otherParent, runner, localAgentServer, first.project, "review")
	otherChatChild.assertPeers(t)
	if resp := otherChatChild.send(t, ownerChild, "same label in a different chat"); !resp.Result.IsError {
		t.Fatal("a child sent across parent chats")
	}
	other := testUser(t, first.a.store, "collaboration-user")
	project, err := first.a.store.Project(first.project)
	if err != nil {
		t.Fatal(err)
	}
	project.SharedChats = true
	project.Members = []string{first.identity.User.ID, other.ID}
	if _, err := first.a.store.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	_, otherIdentity, err := first.a.store.login(other.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}

	second := nextCollaborationTurn(t, first, first.identity)
	retryBody := second.execute(t, "delegate", ownerChild.input, nil).data(t)
	var retry remoteAgentMCPTask
	if err := json.Unmarshal(retryBody, &retry); err != nil || retry.ID != ownerChild.ref.TaskID {
		t.Fatalf("same request in a later turn did not recover its original task: %s (%v)", retryBody, err)
	}
	ownerChild.input["collaboration"] = "different-label"
	if resp := second.execute(t, "delegate", ownerChild.input, nil); !resp.Result.IsError {
		t.Fatal("a retry changed the original request's collaboration label")
	}
	laterChild := delegateCollaborationChild(t, second, runner, localAgentServer, second.project, "review")
	ownerChild.assertPeers(t, ownerPeer)
	laterChild.assertPeers(t)
	if resp := laterChild.send(t, ownerChild, "different parent turn"); !resp.Result.IsError {
		t.Fatal("a child sent across parent turns")
	}
	// Finishing the parent turn prevents new group membership, not communication
	// among children from that turn which are still running.
	ownerChild.send(t, ownerPeer, "older group still active").data(t)
	assertTaskMessageTexts(t, ownerPeer.call(t, "inbox", map[string]string{"channel": "peers"}).data(t), "older group still active")

	third := nextCollaborationTurn(t, second, otherIdentity)
	otherChild := delegateCollaborationChild(t, third, runner, localAgentServer, third.project, "review")
	otherChild.assertPeers(t)
	if resp := otherChild.send(t, laterChild, "another user's task"); !resp.Result.IsError {
		t.Fatal("a child sent to a different user's task in the shared chat")
	}
	if resp := laterChild.send(t, otherChild, "reverse cross-user send"); !resp.Result.IsError {
		t.Fatal("an earlier child sent to a different user in the shared chat")
	}
	assertTaskMessageTexts(t, otherChild.call(t, "inbox", map[string]string{"channel": "peers"}).data(t))
	assertTaskMessageTexts(t, laterChild.call(t, "inbox", map[string]string{"channel": "peers"}).data(t))
}

func nextCollaborationTurn(t *testing.T, previous federationCodeModeFixture, identity authIdentity) federationCodeModeFixture {
	t.Helper()
	previous.release()
	if err := previous.a.store.finishTurn(previous.origin, previous.turn, agent.AgentResult{}, nil, chatmodel.StatusCompleted, ""); err != nil {
		t.Fatal(err)
	}
	f := previous.remoteFixture
	f.identity = identity
	next := newFederationCodeModeFixture(t, f)
	next.direct = previous.direct
	return next
}

func TestAgentTaskCollaborationRecoversWithoutReauthorizingGroup(t *testing.T) {
	t.Parallel()
	for _, test := range []string{"later_turn", "relogin", "peer_generation"} {
		t.Run(test, func(t *testing.T) {
			runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 4)}
			f := remoteFixtureForTest(t, runner)
			first := newFederationCodeModeFixture(t, f)
			first.direct = true
			var lost atomic.Bool
			var unconfirmedChat string
			observeAgentExchanges(f, func(body []byte) error {
				var message federationMessage
				if lost.Load() && json.Unmarshal(body, &message) == nil && message.Agent != nil && (isFederationCollaborationDelegate(message.Agent.Operation) || message.Agent.Operation == "delegate") {
					return errors.New("fixture response lost after remote acceptance")
				}
				return nil
			})
			// Start one confirmed member to detect attempted reuse of the old group.
			confirmed := delegateCollaborationChild(t, first, runner, f.peer, f.project, "review")
			in := map[string]any{
				"server": f.peer, "project": f.project, "agent": "codex", "message": "Unconfirmed task", "request_id": chatmodel.NewID(), "collaboration": "review",
			}
			lost.Store(true)
			if r := first.execute(t, "delegate", in, allowFederationCodeMode); !r.Result.IsError || !strings.Contains(r.Result.Content[0].Text, in["request_id"].(string)) {
				t.Fatalf("missing recovery guidance after lost replies: %+v", r)
			}
			lost.Store(false)
			select {
			case req := <-runner.started:
				unconfirmedChat = req.ChatID
			case <-time.After(3 * time.Second):
				t.Fatal("lost replies were not for an actual task")
			}
			identity := f.identity
			if test == "relogin" {
				if err := f.a.store.logout(identity.TokenHash); err != nil {
					t.Fatal(err)
				}
				var err error
				_, identity, err = f.a.store.login(identity.User.Username, "test-password-2026")
				if err != nil {
					t.Fatal(err)
				}
			} else if test == "peer_generation" {
				peer := mustFederationPeer(t, f.a.store, f.peer)
				peer.Name = "Same destination, harmless configuration update"
				if err := f.a.store.UpdateFederationPeer(peer); err != nil {
					t.Fatal(err)
				}
			}
			second := nextCollaborationTurn(t, first, identity)
			decode := func(body json.RawMessage, wantTask, wantChat string, wantMessaging bool) {
				t.Helper()
				var out struct {
					remoteAgentMCPTask
					PeerMessaging *bool `json:"peer_messaging"`
				}
				if err := json.Unmarshal(body, &out); err != nil || !chatmodel.ValidID(out.ID) || wantTask != "" && out.ID != wantTask ||
					out.Conversation != wantChat || out.PeerMessaging == nil || *out.PeerMessaging != wantMessaging {
					t.Fatalf("recovery did not preserve the prior task and peer-messaging scope: %s (%v)", body, err)
				}
			}
			decode(second.execute(t, "delegate", confirmed.input, allowFederationCodeMode).data(t), confirmed.ref.TaskID, confirmed.req.ChatID, test == "later_turn")
			recovered := second.execute(t, "delegate", in, allowFederationCodeMode).data(t)
			decode(recovered, "", unconfirmedChat, false)
			var result remoteAgentMCPTask
			if err := json.Unmarshal(recovered, &result); err != nil {
				t.Fatal(err)
			}
			// The recovered reference is durable, including for the ordinary
			// parent panel, but changing the request or its group still fails.
			calls := second.execute(t, "calls", map[string]any{}, nil).data(t)
			if !strings.Contains(string(calls), result.ID) {
				t.Fatalf("no durable recovered receipt: %s", calls)
			}
			for field, value := range map[string]string{"message": "Changed input", "collaboration": "new-group"} {
				changed := maps.Clone(in)
				changed[field] = value
				if r := second.execute(t, "delegate", changed, allowFederationCodeMode); !r.Result.IsError {
					t.Fatalf("recovery accepted changed %s", field)
				}
			}
			newChild := delegateCollaborationChild(t, second, runner, f.peer, f.project, "review")
			newChild.assertPeers(t)
			select {
			case req := <-runner.started:
				t.Fatalf("recovery started another task: %+v", req)
			default:
			}
			if test == "later_turn" {
				project, err := f.b.store.Project(f.project)
				if err != nil {
					t.Fatal(err)
				}
				project.Archived = true
				if _, err := f.b.store.SaveProject(project); err != nil {
					t.Fatal(err)
				}
				if r := second.execute(t, "delegate", confirmed.input, allowFederationCodeMode); !r.Result.IsError {
					t.Fatal("recovery returned a task after current target access was withdrawn")
				}
			}
		})
	}
}

func assertRemoteCollaborationReservation(t *testing.T, f remoteFixture, request string, want bool) {
	t.Helper()
	var exists bool
	if err := f.a.store.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM federation_agent_collaborators WHERE server_id=? AND user_id=? AND request_id=?)`, f.peer, f.identity.User.ID, request).Scan(&exists); err != nil || exists != want {
		t.Fatalf("collaboration reservation for %s: found %v, want %v (%v)", request, exists, want, err)
	}
}

func TestAgentTaskCollaborationReservationOutcomes(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 2)}
	f := remoteFixtureForTest(t, runner)
	m := newFederationCodeModeFixture(t, f)
	m.direct = true
	request := func() map[string]any {
		return map[string]any{"server": f.peer, "project": f.project, "agent": "codex", "message": "Task request", "request_id": chatmodel.NewID()}
	}
	f.b.turnMu.Lock()
	f.b.updating = true
	f.b.turnMu.Unlock()
	// More than the group limit's worth of definite refusals cannot prevent an
	// unrelated approved delegation with the same parent turn and group.
	for i := 0; i <= agentCollaborationMaxTasks; i++ {
		in := request()
		if r := m.execute(t, "delegate", in, allowFederationCodeMode); !r.Result.IsError || strings.Contains(r.Result.Content[0].Text, "collaboration group has reached") {
			t.Fatalf("definite rejections exhausted the collaboration group at %d: %+v", i, r)
		}
		assertRemoteCollaborationReservation(t, f, in["request_id"].(string), false)
	}
	f.b.turnMu.Lock()
	f.b.updating = false
	f.b.turnMu.Unlock()
	child := delegateCollaborationChild(t, m, runner, f.peer, f.project, "")
	busy := request()
	busy["conversation_id"] = child.req.ChatID
	var refused remoteAgentMCPTask
	body := m.execute(t, "delegate", busy, allowFederationCodeMode).data(t)
	if err := json.Unmarshal(body, &refused); err != nil || refused.Status != "failed" {
		t.Fatalf("busy child did not return an unstarted receipt: %s (%v)", body, err)
	}
	assertRemoteCollaborationReservation(t, f, busy["request_id"].(string), false)

	dial := f.a.federationDial
	var calls atomic.Int32
	f.a.federationDial = func(ctx context.Context, peer FederationPeer, wire []byte) ([]byte, error) {
		var req federationMessage
		if err := json.Unmarshal(wire, &req); err == nil && req.Agent != nil {
			switch req.Agent.Operation {
			case federationAgentCollaborativeDelegate:
				// An unsigned transport error with the exact legacy string does
				// not permit downgrading the approved operation.
				return nil, errors.New(federationUnknownOperation)
			case "delegate":
				calls.Add(1)
			}
		}
		return dial(ctx, peer, wire)
	}
	uncertain := request()
	if r := m.execute(t, "delegate", uncertain, allowFederationCodeMode); !r.Result.IsError || calls.Load() != 0 {
		t.Fatalf("an unverified unknown-operation response caused fallback: %+v", r)
	}
	assertRemoteCollaborationReservation(t, f, uncertain["request_id"].(string), true)
	f.a.federationDial = dial
	later := nextCollaborationTurn(t, m, f.identity)
	if r := later.execute(t, "delegate", uncertain, allowFederationCodeMode); !r.Result.IsError || !strings.Contains(r.Result.Content[0].Text, errRemoteAgentPriorNotFound.Error()) {
		t.Fatalf("later turn started a task instead of only attempting recovery: %+v", r)
	}
	select {
	case req := <-runner.started:
		t.Fatalf("unstarted retry in another turn executed: %+v", req)
	default:
	}
}

func TestAgentCallsCountsOnlyAuthorizedReceiptsTowardRecentLimit(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{})
	allowed := testProject(t, f.a.store, f.identity.User)
	archived := testProject(t, f.a.store, f.identity.User)
	allowedChat, err := f.a.store.CreateChat(f.identity.User.ID, allowed.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	archivedChat, err := f.a.store.CreateChat(f.identity.User.ID, archived.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	archived.Archived = true
	if _, err := f.a.store.SaveProject(archived); err != nil {
		t.Fatal(err)
	}
	makeReceipt := func(peer, chat, request string, stamp int) {
		t.Helper()
		task := remoteAgentTask{ID: chatmodel.NewID(), RequestID: request, Conversation: chat, Status: "completed", Text: "task result"}
		if err := f.a.saveRemoteAgentCall(f.identity.User.ID, peer, f.origin, request, "Task instructions", task); err != nil {
			t.Fatal(err)
		}
		_, err := f.a.store.db.Exec(`UPDATE federation_agent_calls SET updated_at=? WHERE user_id=? AND peer_id=? AND request_id=?`, stamp, f.identity.User.ID, peer, request)
		if err != nil {
			t.Fatal(err)
		}
	}
	const visible = 25
	for i := 0; i < visible; i++ {
		makeReceipt(localAgentServer, allowedChat.ID, fmt.Sprintf("allowed-%02d", i), i)
	}
	remoteID := chatmodel.NewID()
	makeReceipt(f.peer, remoteID, "remote", visible)
	// Tie timestamps across multiple pages of unviewable receipts.
	for i := 0; i < 42; i++ {
		makeReceipt(localAgentServer, archivedChat.ID, fmt.Sprintf("hidden-%02d", i), visible+1)
	}
	body, err := f.a.remoteAgent(t.Context(), f.identity, f.origin, "", remoteAgentOperation{federationAgentPayload: federationAgentPayload{Operation: "calls"}})
	var calls []remoteAgentCall
	if err != nil || json.Unmarshal(body, &calls) != nil || len(calls) != 20 || calls[0].Task.Conversation != remoteID || calls[1].RequestID != "allowed-24" || calls[19].RequestID != "allowed-06" {
		t.Fatalf("inaccessible local calls displaced authorized recent receipts: %s (%v)", body, err)
	}
	for _, call := range calls[1:] {
		if call.Task.Conversation != allowedChat.ID {
			t.Fatalf("receipt disclosed an inaccessible local child: %+v", call)
		}
	}
}

func TestAgentTaskCollaborationFallsBackForLegacyRemote(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1)}
	f := remoteFixtureForTest(t, runner)
	sourceKey, err := f.a.store.federationKey()
	if err != nil {
		t.Fatal(err)
	}
	targetKey, err := f.b.store.federationKey()
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the real TLS unknown-operation path (including ticket
	// redemption), as if the target did not know the new delegate operation.
	dial := f.a.federationDial
	f.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		var request federationMessage
		if err := json.Unmarshal(body, &request); err != nil || request.Agent == nil || request.Agent.Operation != federationAgentCollaborativeDelegate && request.Agent.Operation != federationAttentionCapability {
			return dial(ctx, peer, body)
		}
		operation := request.Agent.Operation
		request.Agent.Operation, request.Agent.AttentionBridge = "legacy-unknown-test-operation", false
		wire, err := request.encode(sourceKey)
		if err != nil {
			return nil, err
		}
		result, err := dial(ctx, peer, wire)
		if err != nil {
			return nil, err
		}
		var response federationMessage
		if err := json.Unmarshal(result, &response); err != nil || response.Agent == nil || response.Agent.Error != federationUnknownOperation || !response.signedBy(peer) {
			return nil, errors.New("legacy endpoint did not return a signed unknown-operation response")
		}
		response.Agent.Operation = operation
		return response.encode(targetKey)
	}
	f.a.runner = runner
	testAgent(t, f.a.store)
	m := newFederationCodeModeFixture(t, f)
	m.direct = true
	localProject, ok := f.a.store.getSession(f.origin)
	if !ok {
		t.Fatal("parent chat not found")
	}
	local := delegateCollaborationChild(t, m, runner, localAgentServer, localProject.ProjectID, "")
	required := map[string]any{"server": f.peer, "project": f.project, "agent": "codex", "message": "Needs siblings", "request_id": chatmodel.NewID(), "collaboration": "review"}
	if r := m.execute(t, "delegate", required, allowFederationCodeMode); !r.Result.IsError || !strings.Contains(r.Result.Content[0].Text, "peer-messaging") {
		t.Fatalf("legacy server did not explicitly reject required collaboration: %+v", r)
	}
	select {
	case req := <-runner.started:
		t.Fatalf("required collaboration silently ran without peers: %+v", req)
	default:
	}
	legacy := delegateCollaborationChild(t, m, runner, f.peer, f.project, "")
	assertRemoteCollaborationReservation(t, f, required["request_id"].(string), false)
	assertRemoteCollaborationReservation(t, f, legacy.input["request_id"].(string), false)
	if legacy.peerMessaging == nil || *legacy.peerMessaging {
		t.Fatal("fallback delegation did not report that peer messaging is unavailable")
	}
	local.assertPeers(t)
	schemas := childTaskMessageSchemas(t, legacy.req.MCP)
	if len(schemas) != 2 || schemas["federation.send"] == nil || schemas["federation.inbox"] == nil || schemas["federation.send"]["to"] != nil || schemas["federation.inbox"]["channel"] != nil {
		t.Fatalf("legacy delegation unexpectedly negotiated collaboration: %+v", schemas)
	}
	if resp := local.send(t, legacy, "not a collaborator"); !resp.Result.IsError {
		t.Fatal("legacy task accepted a peer message")
	}
	if resp := legacy.send(t, local, "not a collaborator either"); !resp.Result.IsError {
		t.Fatal("legacy task could send a peer message")
	}
	if resp := legacy.call(t, "inbox", map[string]string{"channel": "peers"}); !resp.Result.IsError {
		t.Fatal("legacy task could read a peer inbox")
	}
	m.execute(t, "send", map[string]string{"server": legacy.ref.Server, "task_id": legacy.ref.TaskID, "message": "from parent"}, allowFederationCodeMode).data(t)
	assertTaskMessageTexts(t, legacy.call(t, "inbox", map[string]any{}).data(t), "from parent")
	legacy.call(t, "send", map[string]string{"message": "from legacy child"}).data(t)
	assertTaskMessageTexts(t, m.execute(t, "inbox", legacy.ref, nil).data(t), "from legacy child")
}
