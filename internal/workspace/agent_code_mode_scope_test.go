package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestAgentCodeModeSeparatesLoginIngressAndSteering(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{})
	m := newFederationCodeModeFixture(t, f)
	other := f.identity
	_, other, err := f.a.store.login(other.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	private := f.identity
	private.privateDesktopIngress = true
	firstToken := m.config.Token
	for _, identity := range []authIdentity{other, private} {
		config, release, err := f.a.agentMCPGrant(t.Context(), identity, f.origin, m.turn)
		if err != nil || config == nil || config.Token == firstToken {
			t.Fatalf("another login or ingress reused the original grant: %v", err)
		}
		defer release()
	}
	if status := m.rpc(t.Context(), firstToken, "tools/list", nil).Code; status != http.StatusOK {
		t.Fatalf("expected an active grant, got %d", status)
	}
	f.a.suspendAgentMCPForSteer(f.origin, m.turn, "same", &f.identity, &f.identity)
	if status := m.rpc(t.Context(), firstToken, "tools/list", nil).Code; status != http.StatusOK {
		t.Fatalf("same login steering should retain its grant, got %d", status)
	}
	f.a.suspendAgentMCPForSteer(f.origin, m.turn, "first", &f.identity, &other)
	f.a.suspendAgentMCPForSteer(f.origin, m.turn, "second", &f.identity, &other)
	f.a.settleAgentMCPForSteer(f.origin, m.turn, "first", false)
	if status := m.rpc(t.Context(), firstToken, "tools/list", nil).Code; status != http.StatusUnauthorized {
		t.Fatalf("a second steer is still unresolved, got %d", status)
	}
	f.a.settleAgentMCPForSteer(f.origin, m.turn, "second", false)
	if status := m.rpc(t.Context(), firstToken, "tools/list", nil).Code; status != http.StatusOK {
		t.Fatalf("rejected steering should restore the grant, got %d", status)
	}
	f.a.suspendAgentMCPForSteer(f.origin, m.turn, "accepted", &f.identity, &other)
	f.a.settleAgentMCPForSteer(f.origin, m.turn, "accepted", true)
	if status := m.rpc(t.Context(), firstToken, "tools/list", nil).Code; status != http.StatusUnauthorized {
		t.Fatalf("accepted steering should end the grant, got %d", status)
	}
	m.release()
	config, release, err := f.a.agentMCPGrant(t.Context(), f.identity, f.origin, m.turn)
	if err != nil || config == nil || config.Token != firstToken {
		t.Fatalf("could not refresh same-origin grant: %v", err)
	}
	defer release()
	if err := f.a.store.logout(f.identity.TokenHash); err != nil {
		t.Fatal(err)
	}
	if status := m.rpc(t.Context(), firstToken, "tools/list", nil).Code; status != http.StatusUnauthorized {
		t.Fatalf("logout did not revoke grant, got %d", status)
	}
}

func TestScopedCodeModeApprovalRequiresOriginatingActor(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{})
	m := newFederationCodeModeFixture(t, f)
	collaborator := testUser(t, f.a.store, "other-controller")
	chat, _ := f.a.store.getSession(f.origin)
	project, err := f.a.store.Project(chat.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	project.SharedChats = true
	project.Members = []string{f.identity.User.ID, collaborator.ID}
	project.MemberAccess = map[string]string{collaborator.ID: "control"}
	if _, err := f.a.store.SaveProject(project); err != nil || !f.a.store.CanControlChat(collaborator.ID, chat.ID) {
		t.Fatalf("test collaborator must be able to control the shared chat: %v", err)
	}
	viewerCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	stream := newStreamRecorder()
	streamDone := make(chan struct{})
	go func() {
		defer close(streamDone)
		f.a.chatStream(stream, httptest.NewRequestWithContext(viewerCtx, http.MethodGet, "/events", nil), collaborator.ID, chat.ID)
	}()
	defer func() { cancel(); <-streamDone }()
	select {
	case frame := <-stream.writes:
		if !strings.HasPrefix(string(frame), "event: snapshot\n") {
			t.Fatalf("expected stream snapshot, got %s", frame)
		}
	case <-viewerCtx.Done():
		t.Fatal("no stream snapshot")
	}
	input := map[string]any{"server": f.peer, "project": f.project, "agent": "codex", "message": "Summarize the outline", "request_id": chatmodel.NewID()}
	result := m.execute(t, "delegate", input, func(pending chatmodel.ApprovalRequest) bool {
		waiting := false
		for !waiting {
			select {
			case frame := <-stream.writes:
				if strings.Contains(string(frame), `"pending_approval"`) {
					t.Fatal("shared stream sent a scoped form instead of waiting status")
				}
				waiting = strings.Contains(string(frame), `"approval_waiting":true`)
			case <-viewerCtx.Done():
				t.Fatal("shared stream did not show the waiting status")
			}
		}
		for _, viewer := range []string{f.identity.User.ID, collaborator.ID} {
			owner := viewer == f.identity.User.ID
			w := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, "/api/chats/"+chat.ID, nil)
			f.a.chatAction(w, request, authIdentity{User: User{ID: viewer}}, chat, "", time.Now())
			var out chatmodel.Session
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Turns) == 0 {
				t.Fatalf("invalid chat snapshot: %d %s", w.Code, w.Body.String())
			}
			turn := out.Turns[len(out.Turns)-1]
			if (turn.PendingApproval != nil) != owner || turn.ApprovalWaiting == owner {
				t.Fatalf("unexpected approval visibility for owner=%v: %+v", owner, turn)
			}
			job := pushJob{chatID: chat.ID, turnID: m.turn, approvalID: pending.ID, approvalActor: f.identity.User.ID, kind: "approval"}
			if f.a.canReceivePush(viewer, job) != owner || f.a.desktopNotificationRecipient(viewer, job) != owner {
				t.Fatalf("unexpected approval notification eligibility for owner=%v", owner)
			}
		}
		status, err := f.a.resolveChatApproval(chat, collaborator.ID, approvalInput{ID: pending.ID, TurnID: m.turn, Allow: true})
		if status != http.StatusForbidden || err == nil {
			t.Fatalf("another controller could approve the request: %d, %v", status, err)
		}
		return false
	})
	if !result.Result.IsError {
		t.Fatal("denied delegation ran")
	}
}

func TestCodeModePlanningRestrictionAppliesToCallsAndDiscovery(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{})
	m := newFederationCodeModeFixture(t, f)
	f.a.restrictAgentMCPWrites(m.config, m.turn)
	search := m.rpc(t.Context(), m.config.Token, "tools/call", map[string]any{"name": "search", "arguments": map[string]any{"query": "federation.delegate"}})
	var response federationCodeModeResponse
	var directory codeModeSearchResult
	if search.Code != 200 || json.Unmarshal(search.Body.Bytes(), &response) != nil || json.Unmarshal(response.Result.Structured.Result, &directory) != nil || directory.Total != 0 {
		t.Fatalf("plan-mode search offered delegation: %s", search.Body.String())
	}
	if result := m.execute(t, "delegate", map[string]any{}, nil); !result.Result.IsError {
		t.Fatal("plan-mode execution did not refuse delegation")
	}
	m.execute(t, "projects", map[string]string{"server": f.peer}, nil).data(t)
}

func TestAgentCodeModeMCPControlHandshakeAndMetadata(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{})
	m := federationCodeModeFixture{remoteFixture: f}
	config, err := f.a.prepareInactiveAgentMCP(f.identity, f.origin)
	if err != nil || config == nil {
		t.Fatalf("prepare MCP: %v", err)
	}
	tools := m.rpc(t.Context(), config.Token, "tools/list", nil)
	var listing struct {
		Result struct{ Tools []map[string]json.RawMessage }
	}
	if tools.Code != 200 || json.Unmarshal(tools.Body.Bytes(), &listing) != nil || len(listing.Result.Tools) != 2 {
		t.Fatalf("inactive tool listing: %d %s", tools.Code, tools.Body.String())
	}
	for _, tool := range listing.Result.Tools {
		if string(tool["annotations"]) == "null" {
			t.Fatal("MCP annotations must be an object or omitted")
		}
	}
	params := map[string]any{"name": "search", "arguments": map[string]any{}, "_meta": map[string]any{"progressToken": 1}}
	if status := m.rpc(t.Context(), config.Token, "tools/call", params).Code; status != http.StatusUnauthorized {
		t.Fatalf("inactive tool call = %d", status)
	}
	m = newFederationCodeModeFixture(t, f)
	if *m.config != *config {
		t.Fatal("first conversational turn changed MCP configuration")
	}
	response := m.rpc(t.Context(), config.Token, "tools/call", params)
	var decoded federationCodeModeResponse
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &decoded) != nil || len(decoded.Error) != 0 || decoded.Result.IsError || len(decoded.Result.Structured.Result) == 0 {
		t.Fatalf("standard MCP metadata was not accepted: %d %s", response.Code, response.Body.String())
	}
}

func TestScopedChatApprovalsWaitAndKeepInvalidFormOpen(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{})
	m := newFederationCodeModeFixture(t, f)
	chat, _ := f.a.store.getSession(f.origin)
	actor := f.identity.User.ID
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request := func(title string, check func(chatmodel.ApprovalResponse) error) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := f.a.requestValidatedScopedApproval(ctx, chat.ID, m.turn, actor, chatmodel.ApprovalRequest{Kind: "permission", Title: title, Detail: "private-preview"}, check)
			done <- err
		}()
		return done
	}
	wait := func(title string) string {
		t.Helper()
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			f.a.liveMu.Lock()
			pending := f.a.live[chat.ID].PendingApproval
			f.a.liveMu.Unlock()
			if pending != nil && pending.Title == title {
				return pending.ID
			}
			select {
			case <-ticker.C:
			case <-ctx.Done():
				t.Fatalf("no form for %s", title)
			}
		}
	}
	first := request("First", func(response chatmodel.ApprovalResponse) error {
		if response.Allow {
			return errors.New("This test form only allows declining")
		}
		return nil
	})
	id := wait("First")
	second := request("Second", nil)
	input := approvalInput{ID: id, TurnID: m.turn, Allow: true}
	if status, _ := f.a.resolveChatApproval(chat, actor, input); status != 400 || wait("First") != id {
		t.Fatalf("invalid submission consumed the first form: %d", status)
	}
	input.Allow = false
	if status, err := f.a.resolveChatApproval(chat, actor, input); status != 200 || err != nil {
		t.Fatalf("decline first form: %d %v", status, err)
	}
	input.ID, input.Allow = wait("Second"), true
	if status, err := f.a.resolveChatApproval(chat, actor, input); status != 200 || err != nil {
		t.Fatalf("approve second form: %d %v", status, err)
	}
	for _, done := range []<-chan error{first, second} {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	f.a.liveMu.Lock()
	actions := f.a.live[chat.ID].Actions
	f.a.liveMu.Unlock()
	if len(actions) != 2 || strings.Contains(actions[0].Summary+actions[1].Summary, "private-preview") {
		t.Fatalf("invalid audit actions: %+v", actions)
	}
}

func TestAgentCodeModeClosingCancelsDetachedRequest(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{})
	m := newFederationCodeModeFixture(t, f)
	f.a.agentMCP.mu.Lock()
	grant := *f.a.agentMCP.grants[tokenHash(m.config.Token)]
	f.a.agentMCP.mu.Unlock()
	f.a.closeAgentMCP()
	if grant.ctx.Err() != context.Canceled {
		t.Fatal("closing the listener did not cancel existing grant snapshots")
	}
}
