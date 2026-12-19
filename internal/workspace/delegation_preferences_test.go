package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestDelegationPreferencesAPIAndUserIsolation(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	alice := testUser(t, s, "delegation-alice")
	bob := testUser(t, s, "delegation-bob")
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, alice.Username)
	if w := apiRequest(a, "GET", "/api/delegation-preferences", "", nil, ""); w.Code != 401 {
		t.Fatalf("unauthenticated preferences: %d %s", w.Code, w.Body.String())
	}
	var preferences DelegationPreferences
	w := apiRequest(a, "GET", "/api/delegation-preferences", "", cookie, csrf)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &preferences) != nil || preferences != (DelegationPreferences{}) {
		t.Fatalf("default preferences: %d %s", w.Code, w.Body.String())
	}
	for _, body := range []string{`{"auto_delegate":"true"}`, `{"auto_send":true,"user_id":"` + bob.ID + `"}`, `{"theme":"dark"}`} {
		if w := apiRequest(a, "POST", "/api/delegation-preferences", body, cookie, csrf); w.Code != 400 {
			t.Fatalf("invalid preferences: %d %s", w.Code, w.Body.String())
		}
	}
	if w := apiRequest(a, "POST", "/api/delegation-preferences", `{"auto_delegate":true}`, cookie, "invalid"); w.Code != 403 {
		t.Fatal("delegation preferences bypassed CSRF")
	}
	ui := UIPreferences{Theme: "dark", Language: "ja"}
	if err := s.SaveUIPreferences(alice.ID, ui); err != nil {
		t.Fatal(err)
	}
	body := `{"auto_delegate":true,"auto_send":true,"parent_review":true,"include_remote":true}`
	if w := apiRequest(a, "POST", "/api/delegation-preferences", body, cookie, csrf); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	other, err := OpenStore(s.Root())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	saved, err := other.DelegationPreferences(alice.ID)
	if err != nil || saved != (DelegationPreferences{true, true, true, true}) {
		t.Fatalf("persistent preferences: %+v %v", saved, err)
	}
	untouched, err := other.DelegationPreferences(bob.ID)
	if err != nil || untouched != (DelegationPreferences{}) {
		t.Fatalf("another user's preferences changed: %+v %v", untouched, err)
	}
	unchangedUI, err := other.UIPreferences(alice.ID)
	if err != nil || unchangedUI != ui {
		t.Fatalf("delegation preferences changed UI preferences: %+v %v", unchangedUI, err)
	}
	var me map[string]json.RawMessage
	w = apiRequest(a, "GET", "/api/me", "", cookie, csrf)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &me) != nil || string(me["delegation_preferences_api"]) != "true" {
		t.Fatalf("missing capability handshake: %d %s", w.Code, w.Body.String())
	}
}

func TestDelegationPreferencesAPIPartialUpdates(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	user := testUser(t, s, "delegation-partial")
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, user.Username)
	for _, step := range []struct {
		body string
		want DelegationPreferences
	}{
		{`{}`, DelegationPreferences{}},
		{`{"auto_delegate":true}`, DelegationPreferences{AutoDelegate: true}},
		{`{}`, DelegationPreferences{AutoDelegate: true}},
		// 仍兼容旧版携带完整快照的 POST 请求。
		{`{"auto_delegate":true,"auto_send":true,"parent_review":true,"include_remote":true}`, DelegationPreferences{true, true, true, true}},
		{`{"auto_send":false}`, DelegationPreferences{true, false, true, true}},
		{`{"auto_delegate":false,"include_remote":false}`, DelegationPreferences{ParentReview: true}},
		{`{"parent_review":false}`, DelegationPreferences{}},
		{`{}`, DelegationPreferences{}},
		{`{"parent_review":true}`, DelegationPreferences{ParentReview: true}},
	} {
		w := apiRequest(a, "POST", "/api/delegation-preferences", step.body, cookie, csrf)
		if w.Code != 200 {
			t.Fatalf("partial update %s: %d %s", step.body, w.Code, w.Body.String())
		}
		var fields map[string]bool
		var got DelegationPreferences
		if json.Unmarshal(w.Body.Bytes(), &fields) != nil || len(fields) != 4 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got != step.want {
			t.Fatalf("partial update %s did not return complete merged preferences: %s, want %+v", step.body, w.Body.String(), step.want)
		}
		w = apiRequest(a, "GET", "/api/delegation-preferences", "", cookie, csrf)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got != step.want {
			t.Fatalf("GET after partial update %s: %d %s, want %+v", step.body, w.Code, w.Body.String(), step.want)
		}
	}
}

func TestDelegationPreferencesAPIConcurrentUpdatesAcrossStores(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	user := testUser(t, s, "delegation-concurrent")
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, user.Username)
	other, err := OpenStore(s.Root())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	b := NewApp(other, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = b.Close() })
	apps := []*App{a, b}
	fields := []string{"auto_delegate", "auto_send", "parent_review", "include_remote"}
	for round := 0; round < 12; round++ {
		enabled := round%2 == 0
		// 首轮并发创建缺失的设置行，后续各轮并发撤销或开启不同字段。
		if round != 0 {
			if err := s.SaveDelegationPreferences(user.ID, DelegationPreferences{!enabled, !enabled, !enabled, !enabled}); err != nil {
				t.Fatal(err)
			}
		}
		start := make(chan struct{})
		type result struct {
			field string
			code  int
			body  []byte
		}
		results := make(chan result, len(fields))
		for index, field := range fields {
			go func() {
				<-start
				body, _ := json.Marshal(map[string]bool{field: enabled})
				w := apiRequest(apps[index%len(apps)], "POST", "/api/delegation-preferences", string(body), cookie, csrf)
				results <- result{field, w.Code, w.Body.Bytes()}
			}()
		}
		close(start)
		for range fields {
			response := <-results
			var got map[string]bool
			if response.code != 200 || json.Unmarshal(response.body, &got) != nil || len(got) != 4 || got[response.field] != enabled {
				t.Errorf("round %d update %s: %d %s", round, response.field, response.code, response.body)
			}
		}
		if t.Failed() {
			t.FailNow()
		}
		want := DelegationPreferences{enabled, enabled, enabled, enabled}
		for _, app := range apps {
			var got DelegationPreferences
			w := apiRequest(app, "GET", "/api/delegation-preferences", "", cookie, csrf)
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got != want {
				t.Fatalf("round %d lost a concurrent partial update: %d %s, want %+v", round, w.Code, w.Body.String(), want)
			}
		}
	}
}

func TestDelegationPreferencesPolicyScope(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"delegate", "send", "parent_review"} {
		preferences := DelegationPreferences{AutoDelegate: operation == "delegate", AutoSend: operation == "send", ParentReview: operation == "parent_review"}
		if !preferences.Allows(operation, localAgentServer) || preferences.Allows(operation, "remote") || preferences.Allows(operation, "") {
			t.Fatalf("local-only policy: %s %+v", operation, preferences)
		}
		preferences.IncludeRemote = true
		if !preferences.Allows(operation, "remote") || preferences.Allows("cancel", localAgentServer) || preferences.Allows("approve", "remote") {
			t.Fatalf("explicit remote policy: %s %+v", operation, preferences)
		}
	}
	s := testStore(t)
	user := testUser(t, s, "policy-reader")
	if err := s.SaveDelegationPreferences(user.ID, DelegationPreferences{AutoSend: true}); err != nil {
		t.Fatal(err)
	}
	if err := checkDelegationPolicy(s.db.QueryRow, user.ID, "send", localAgentServer); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveDelegationPreferences(user.ID, DelegationPreferences{}); err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := checkDelegationPolicy(tx.QueryRow, user.ID, "send", localAgentServer); err == nil {
		t.Fatal("transaction policy ignored the latest saved settings")
	}
}

func TestDelegationPolicyDispatcherAndTitleReceipts(t *testing.T) {
	t.Parallel()
	for _, location := range []string{"local", "remote"} {
		t.Run(location, func(t *testing.T) {
			runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 2), advance: make(chan struct{})}
			var m federationCodeModeFixture
			if location == "local" {
				m = newLocalDelegationCapabilityFixture(t, runner)
			} else {
				m = newFederationCodeModeFixture(t, remoteFixtureForTest(t, runner))
				m.direct = true
				observeAgentExchanges(m.remoteFixture, func(body []byte) error {
					var outgoing struct {
						Agent map[string]json.RawMessage `json:"agent"`
					}
					if err := json.Unmarshal(body, &outgoing); err != nil {
						return err
					}
					if _, exists := outgoing.Agent["title"]; exists {
						return errors.New("host task title leaked into the signed federation payload")
					}
					return nil
				})
			}
			server := m.peer
			if location == "local" {
				server = localAgentServer
			}
			preferences := DelegationPreferences{}
			if location == "remote" {
				preferences.AutoDelegate = true
			}
			if err := m.a.store.SaveDelegationPreferences(m.identity.User.ID, preferences); err != nil {
				t.Fatal(err)
			}
			title := strings.Repeat("界", 80)
			args := map[string]any{"server": server, "project": m.project, "agent": "codex", "message": "Explicit assigned task", "request_id": chatmodel.NewID(), "title": title}
			if response := m.execute(t, "delegate", args, func(chatmodel.ApprovalRequest) bool { return false }); !response.Result.IsError {
				t.Fatal("disabled policy delegated without approval")
			}
			preferences.AutoDelegate, preferences.IncludeRemote = true, location == "remote"
			if err := m.a.store.SaveDelegationPreferences(m.identity.User.ID, preferences); err != nil {
				t.Fatal(err)
			}
			var task remoteAgentMCPTask
			if body := m.execute(t, "delegate", args, nil).data(t); json.Unmarshal(body, &task) != nil || task.Status != "running" {
				t.Fatalf("automatic delegation: %s", body)
			}
			req := waitDelegationSignal(t, runner.started)
			if req.MCP == nil {
				t.Fatal("delegated child lost its scoped grant")
			}
			delete(args, "title")
			var replay remoteAgentMCPTask
			if body := m.execute(t, "delegate", args, nil).data(t); json.Unmarshal(body, &replay) != nil || replay.ID != task.ID {
				t.Fatalf("title-less retry lost task identity: %s", body)
			}
			m.execute(t, "task", map[string]any{"server": server, "task_id": task.ID}, nil).data(t)
			var receipt string
			if err := m.a.store.db.QueryRow(`SELECT body FROM federation_agent_calls WHERE user_id=? AND peer_id=? AND request_id=?`, m.identity.User.ID, server, args["request_id"]).Scan(&receipt); err != nil {
				t.Fatal(err)
			}
			var call remoteAgentCall
			if err := json.Unmarshal([]byte(receipt), &call); err != nil || call.Title != title || call.Task.ID != task.ID {
				t.Fatalf("title lost during retry/refresh: %s %v", receipt, err)
			}
			send := map[string]any{"server": server, "task_id": task.ID, "message": "Only explicit follow-up text"}
			if response := m.execute(t, "send", send, func(chatmodel.ApprovalRequest) bool { return false }); !response.Result.IsError {
				t.Fatal("auto_delegate enabled automatic sending")
			}
			preferences.AutoSend = true
			if err := m.a.store.SaveDelegationPreferences(m.identity.User.ID, preferences); err != nil {
				t.Fatal(err)
			}
			m.execute(t, "send", send, nil).data(t)
			var actions, invalid int
			if err := m.a.store.db.QueryRow(`SELECT COUNT(*),COALESCE(SUM(agent<>'' OR user_id<>?),0) FROM turn_actions WHERE session_id=? AND turn_id=? AND source='policy'`, m.identity.User.ID, m.origin, m.turn).Scan(&actions, &invalid); err != nil || actions < 2 || invalid != 0 {
				t.Fatalf("policy audit is missing or impersonates a human/agent: actions=%d invalid=%d %v", actions, invalid, err)
			}
			parent, ok := m.a.store.getSession(m.origin)
			if !ok {
				t.Fatal("parent session disappeared")
			}
			liveActions := 0
			for _, turn := range m.a.snapshotForViewer(parent, m.identity.User.ID).Turns {
				for _, action := range turn.Actions {
					if action.Source == "policy" {
						liveActions++
						if action.Agent != "" || action.UserID != m.identity.User.ID {
							t.Fatalf("running policy action impersonated an actor: %+v", action)
						}
					}
				}
			}
			if liveActions != actions {
				t.Fatalf("running snapshot lost policy actions: live=%d saved=%d", liveActions, actions)
			}
			target := m.a
			if location == "remote" {
				target = m.b
			}
			var count int
			var message string
			if err := target.store.db.QueryRow(`SELECT COUNT(*),COALESCE(MAX(message),'') FROM federation_agent_task_messages WHERE task_id=? AND direction=?`, task.ID, agentTaskToChild).Scan(&count, &message); err != nil || count != 1 || message != send["message"] {
				t.Fatalf("explicit message storage: count=%d message=%q %v", count, message, err)
			}
			for _, invalidTitle := range []any{strings.Repeat("界", 81), 123} {
				invalidArgs := map[string]any{"server": server, "project": m.project, "agent": "codex", "message": "Invalid title", "request_id": chatmodel.NewID(), "title": invalidTitle}
				if response := m.execute(t, "delegate", invalidArgs, nil); !response.Result.IsError {
					t.Fatal("dispatcher accepted an invalid title")
				}
			}
			m.a.restrictAgentMCPWrites(m.config, m.turn)
			if response := m.execute(t, "send", send, nil); !response.Result.IsError {
				t.Fatal("automatic sending bypassed plan-mode grant restrictions")
			}
			args["request_id"] = chatmodel.NewID()
			if response := m.execute(t, "delegate", args, nil); !response.Result.IsError {
				t.Fatal("automatic delegation bypassed plan-mode grant restrictions")
			}
			close(runner.advance)
			target.turns.Wait()
		})
	}
}

func TestDelegationPolicyLocalReservationRechecksAuthorization(t *testing.T) {
	t.Parallel()
	m := newLocalDelegationCapabilityFixture(t, &fakeRunner{})
	user := m.identity.User
	project := testProject(t, m.a.store, user)
	workspace, err := m.a.store.resolveDelegationWorkspace(t.Context(), project, "")
	if err != nil {
		t.Fatal(err)
	}
	m.a.agentMCP.mu.Lock()
	grant := *m.a.agentMCP.grants[tokenHash(m.config.Token)]
	grant.steers = nil
	m.a.agentMCP.mu.Unlock()
	for _, revoke := range []string{"policy", "project", "grant"} {
		t.Run(revoke, func(t *testing.T) {
			preferences := DelegationPreferences{AutoDelegate: revoke != "policy"}
			if err := m.a.store.SaveDelegationPreferences(user.ID, preferences); err != nil {
				t.Fatal(err)
			}
			if revoke == "project" {
				if _, err := m.a.store.db.Exec(`UPDATE project_member_own_access SET access='read-only' WHERE project_id=? AND user_id=?`, project.ID, user.ID); err != nil {
					t.Fatal(err)
				}
				defer func() {
					_, _ = m.a.store.db.Exec(`UPDATE project_member_own_access SET access='create' WHERE project_id=? AND user_id=?`, project.ID, user.ID)
				}()
				args := map[string]any{"server": localAgentServer, "project": project.ID, "agent": "codex", "message": "Explicit assigned task", "request_id": chatmodel.NewID()}
				if response := m.execute(t, "delegate", args, nil); !response.Result.IsError {
					t.Fatal("automatic delegation bypassed target project creation permission")
				}
			}
			if revoke == "grant" {
				m.a.restrictAgentMCPWrites(m.config, m.turn)
			}
			// 模拟已经选中策略后才发生撤销，检查真正持有 Store 事务的提交路径。
			in := localDelegationInput{Project: project.ID, Backend: chatmodel.BackendCodex, Message: "Explicit assigned task", RequestID: chatmodel.NewID(), autoApproved: true}
			if _, _, err := m.a.reserveLocalDelegation(t.Context(), grant, project, in, "reservation-fingerprint", workspace, remoteAgentTask{}); err == nil {
				t.Fatal("revoked automatic delegation reservation committed")
			}
			var tasks, actions, children int
			if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_tasks WHERE peer_id=? AND subject=?`, localAgentServer, user.ID).Scan(&tasks); err != nil {
				t.Fatal(err)
			}
			if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM local_delegation_chats WHERE user_id=?`, user.ID).Scan(&children); err != nil {
				t.Fatal(err)
			}
			if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM turn_actions WHERE session_id=? AND source='policy'`, m.origin).Scan(&actions); err != nil || tasks != 0 || children != 0 || actions != 0 {
				t.Fatalf("rejected reservation left durable state: tasks=%d children=%d actions=%d %v", tasks, children, actions, err)
			}
		})
	}
}

func TestDelegationPolicyLocalSendRechecksAuthorization(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{})}
	m := newLocalDelegationCapabilityFixture(t, runner)
	user := m.identity.User.ID
	if err := m.a.store.SaveDelegationPreferences(user, DelegationPreferences{AutoDelegate: true, AutoSend: true}); err != nil {
		t.Fatal(err)
	}
	var task remoteAgentMCPTask
	args := map[string]any{"server": localAgentServer, "project": m.project, "agent": "codex", "message": "Explicit assigned task", "request_id": chatmodel.NewID()}
	if body := m.execute(t, "delegate", args, nil).data(t); json.Unmarshal(body, &task) != nil {
		t.Fatalf("automatic task: %s", body)
	}
	waitDelegationSignal(t, runner.started)
	m.a.agentMCP.mu.Lock()
	grant := *m.a.agentMCP.grants[tokenHash(m.config.Token)]
	grant.steers = nil
	m.a.agentMCP.mu.Unlock()
	scope := agentTaskMessageScope{task: task.ID, peer: localAgentServer, subject: user, parent: m.origin, user: user}
	request := federationAgentPayload{Operation: "send", OriginChat: m.origin, OriginTurn: m.turn, TaskID: task.ID, Message: "Must not commit"}
	for _, revoke := range []string{"policy", "project", "grant"} {
		t.Run(revoke, func(t *testing.T) {
			if err := m.a.store.SaveDelegationPreferences(user, DelegationPreferences{AutoSend: revoke != "policy"}); err != nil {
				t.Fatal(err)
			}
			if revoke == "project" {
				if _, err := m.a.store.db.Exec(`UPDATE project_member_own_access SET access='read-only' WHERE project_id=? AND user_id=?`, m.project, user); err != nil {
					t.Fatal(err)
				}
				defer func() {
					_, _ = m.a.store.db.Exec(`UPDATE project_member_own_access SET access='create' WHERE project_id=? AND user_id=?`, m.project, user)
				}()
			}
			if revoke == "grant" {
				m.a.restrictAgentMCPWrites(m.config, m.turn)
			}
			if _, err := m.a.parentAgentTaskMessageOperation(t.Context(), scope, request, func(tx *sql.Tx) error {
				return m.a.checkDelegationParentTx(t.Context(), tx, grant)
			}, &grant, true); err == nil {
				t.Fatal("revoked automatic task message committed")
			}
			var messages, actions int
			if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM federation_agent_task_messages WHERE task_id=?`, task.ID).Scan(&messages); err != nil {
				t.Fatal(err)
			}
			if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM turn_actions WHERE session_id=? AND source='policy'`, m.origin).Scan(&actions); err != nil || messages != 0 || actions != 1 {
				t.Fatalf("rejected send left durable message/audit: messages=%d actions=%d %v", messages, actions, err)
			}
		})
	}
	close(runner.advance)
	m.a.turns.Wait()
}

func TestDelegationPolicyRemoteRetryRechecksSettings(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{})
	m := newFederationCodeModeFixture(t, f)
	m.direct = true
	if err := f.a.store.SaveDelegationPreferences(f.identity.User.ID, DelegationPreferences{AutoDelegate: true, IncludeRemote: true}); err != nil {
		t.Fatal(err)
	}
	dial := f.a.federationDial
	attempts := 0
	f.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		if !isFederationCodeModeDelegation(body) {
			return dial(ctx, peer, body)
		}
		attempts++
		if err := f.a.store.SaveDelegationPreferences(f.identity.User.ID, DelegationPreferences{}); err != nil {
			t.Error(err)
		}
		return nil, errors.New("first response was not received")
	}
	args := map[string]any{"server": f.peer, "project": f.project, "agent": "codex", "message": "Explicit task", "request_id": chatmodel.NewID()}
	if response := m.execute(t, "delegate", args, nil); !response.Result.IsError || attempts != 1 {
		t.Fatalf("disabled policy allowed retry: attempts=%d response=%+v", attempts, response)
	}
}
