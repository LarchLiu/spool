package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

func TestACPMCPPerTurnTokensAndProductionDispatcher(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	chat := acpMetadataChat(t, s)
	a := NewApp(s, &publicACPRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	_, identity, err := s.login("acp-owner", "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.beginTurnBy(chat.ID, "first", chat.Backend, "", nil, identity.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.liveMu.Lock()
	a.live[chat.ID] = turn
	a.liveMu.Unlock()
	first, err := a.prepareACPMCP(t.Context(), identity, chat.ID, turn.ID)
	if err != nil || first == nil {
		t.Fatalf("lease=%v err=%v", first, err)
	}
	defer first.close()
	transport := federationCodeModeFixture{remoteFixture: remoteFixture{a: a}}
	if response := transport.rpc(t.Context(), first.config.Token, "initialize", map[string]any{}); response.Code != 200 {
		t.Fatal(response.Body.String())
	}
	call := map[string]any{"name": "execute", "arguments": map[string]string{"code": `return await api.call("federation.projects", {query:""});`}}
	if response := transport.rpc(t.Context(), first.config.Token, "tools/call", call); response.Code != http.StatusUnauthorized {
		t.Fatal("preparation activated business grant", response.Body.String())
	}
	if err = first.activate(); err != nil {
		t.Fatal(err)
	}
	response := transport.rpc(t.Context(), first.config.Token, "tools/call", call)
	var result federationCodeModeResponse
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil || len(result.Error) != 0 || result.Result.IsError {
		t.Fatal("production guest/dispatcher failed", response.Body.String())
	}
	a.agentMCP.mu.Lock()
	old := *first.grant
	a.agentMCP.mu.Unlock()
	if _, err = a.callCodeModeCapability(t.Context(), old, "federation.projects", json.RawMessage(`{"query":"","unexpected":true}`)); err == nil {
		t.Fatal("production schema accepted unknown field")
	}
	first.restrict()
	if a.agentMCP.writesAllowed(old) {
		t.Fatal("restriction granted writes")
	}
	first.close()
	if response := transport.rpc(t.Context(), first.config.Token, "tools/call", call); response.Code != http.StatusUnauthorized {
		t.Fatal("old bearer remained active", response.Body.String())
	}
	if _, err = a.agentMCP.currentGrant(old); err == nil {
		t.Fatal("cached old grant remained active")
	}
	if err = s.FinishTurn(chat.ID, turn.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	next, err := s.beginTurnBy(chat.ID, "second", chat.Backend, "", nil, identity.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.liveMu.Lock()
	a.live[chat.ID] = next
	a.liveMu.Unlock()
	second, err := a.prepareACPMCP(t.Context(), identity, chat.ID, next.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer second.close()
	if first.config.Token == second.config.Token {
		t.Fatal("bearer reused across ACP turns")
	}
	if err = second.activate(); err != nil {
		t.Fatal(err)
	}
	if response := transport.rpc(t.Context(), first.config.Token, "initialize", map[string]any{}); response.Code != http.StatusUnauthorized {
		t.Fatal("next turn revived old bearer")
	}
	if err = s.logout(identity.TokenHash); err != nil {
		t.Fatal(err)
	}
	if response := transport.rpc(t.Context(), second.config.Token, "tools/call", call); response.Code != http.StatusUnauthorized {
		t.Fatal("revoked source retained business access", response.Body.String())
	}
}

type snapshotACPRunner struct {
	publicACPRunner
	state *agent.ACPStateSnapshot
}

func (r *snapshotACPRunner) SessionSnapshot(string) (*agent.ACPStateSnapshot, error) {
	return r.state, nil
}

func TestACPMCPActivationUsesCurrentConfigSnapshot(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"plan", "review", "edit"} {
		t.Run(mode, func(t *testing.T) {
			s := testStore(t)
			chat := acpMetadataChat(t, s)
			runner := &snapshotACPRunner{}
			a := NewApp(s, runner, "", "")
			t.Cleanup(func() { _ = a.Close() })
			_, identity, err := s.login("acp-owner", "test-password-2026")
			if err != nil {
				t.Fatal(err)
			}
			turn, err := s.beginTurnBy(chat.ID, "current mode", chat.Backend, "", nil, identity.User.ID)
			if err != nil {
				t.Fatal(err)
			}
			a.liveMu.Lock()
			a.live[chat.ID] = turn
			a.liveMu.Unlock()
			lease, err := a.prepareACPMCP(t.Context(), identity, chat.ID, turn.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer lease.close()
			// 模拟 session/new 的默认或 session/resume 恢复模式；没有显式应用 callback。
			runner.state = &agent.ACPStateSnapshot{Connected: true, ConfigOptions: []acp.ConfigOption{{ID: "actual-mode-id", Category: "mode", Type: "select", CurrentValue: acp.SelectValue(mode)}}}
			if err := lease.activate(); err != nil {
				t.Fatal(err)
			}
			a.agentMCP.mu.Lock()
			grant := *lease.grant
			a.agentMCP.mu.Unlock()
			if _, err := a.callCodeModeCapability(t.Context(), grant, "federation.projects", json.RawMessage(`{"query":""}`)); err != nil {
				t.Fatal("current grant lost read access", err)
			}
			_, err = a.callCodeModeCapability(t.Context(), grant, "kanban.create", json.RawMessage(`{"title":"Current mode write"}`))
			if (err == nil) != (mode == "edit") {
				t.Fatalf("production write dispatch for %s: %v", mode, err)
			}
			if mode != "edit" {
				// 后来的可写模式不能复活已经降权的 bearer。
				runner.state.ConfigOptions[0].CurrentValue = acp.SelectValue("edit")
				if err := lease.activate(); err != nil {
					t.Fatal(err)
				}
				if _, err := a.callCodeModeCapability(t.Context(), grant, "kanban.create", json.RawMessage(`{"title":"Must stay read-only"}`)); err == nil {
					t.Fatal("writable mode restored restricted grant")
				}
			}
		})
	}
}

func waitACPBackgroundApproval(t *testing.T, a *App, chat string) *pendingApproval {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		a.liveMu.Lock()
		var pending *pendingApproval
		for _, held := range a.approvals {
			if held.chatID == chat && held.acpGeneration != "" {
				pending = held
				break
			}
		}
		a.liveMu.Unlock()
		if pending != nil {
			return pending
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("background approval did not appear")
		}
	}
}

func TestACPBackgroundApprovalActorAuditAndOneShot(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	chat := acpMetadataChat(t, s)
	a := NewApp(s, &publicACPRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	_, identity, err := s.login("acp-owner", "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	if err = a.installACPChat(chat.ID, identity); err != nil {
		t.Fatal(err)
	}
	a.runner.(*publicACPRunner).Prepare(t.Context(), agent.AgentRequest{ChatID: chat.ID})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type answer struct {
		response chatmodel.ApprovalResponse
		err      error
	}
	done := make(chan answer, 1)
	go func() {
		response, err := a.requestACPBackgroundApproval(ctx, agent.ACPPermissionRequest{ChatID: chat.ID, Generation: "generation", Request: chatmodel.ApprovalRequest{Title: "Child write", Detail: "private preview", Reason: "private reason"}})
		done <- answer{response, err}
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("approval did not stop")
		}
	})
	pending := waitACPBackgroundApproval(t, a, chat.ID)
	latest, _ := s.Get(chat.ID)
	if len(latest.Turns) != 0 {
		t.Fatal("background approval fabricated a user turn")
	}
	if own := a.snapshotForViewer(latest, identity.User.ID); own.AgentState.PendingApproval == nil {
		t.Fatal("originator cannot see background approval")
	}
	if other := a.snapshotForViewer(latest, "other-user"); other.AgentState.PendingApproval != nil {
		t.Fatal("private approval leaked to other viewer")
	}
	if status, _ := a.resolveChatApproval(latest, identity.User.ID, approvalInput{ID: pending.request.ID, TurnID: "another-turn", Allow: true}); status != 409 {
		t.Fatal("background request accepted a turn identity", status)
	}
	if status, _ := a.resolveChatApproval(latest, identity.User.ID, approvalInput{ID: pending.request.ID, Decision: "invented"}); status != 400 {
		t.Fatal("invalid decision consumed approval", status)
	}
	if status, err := a.resolveChatApproval(latest, identity.User.ID, approvalInput{ID: pending.request.ID, Allow: true}); status != 200 || err != nil {
		t.Fatal(status, err)
	}
	if status, _ := a.resolveChatApproval(latest, identity.User.ID, approvalInput{ID: pending.request.ID, Allow: true}); status != 409 {
		t.Fatal("decision consumed more than once")
	}
	select {
	case answer := <-done:
		if answer.err != nil || !answer.response.Allow {
			t.Fatal(answer)
		}
		done <- answer
	case <-time.After(3 * time.Second):
		t.Fatal("decision not delivered")
	}
	var kind, summary string
	if err = s.db.QueryRow(`SELECT kind,summary FROM acp_approval_actions WHERE chat_id=? AND approval_id=?`, chat.ID, pending.request.ID).Scan(&kind, &summary); err != nil || kind != "approve" || summary != "Child write" || strings.Contains(summary, "private") {
		t.Fatal("invalid private-safe audit", kind, summary, err)
	}
}

func TestACPBackgroundApprovalCancelledOnRevocationGenerationAndStop(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"logout", "disable", "generation", "stop"} {
		t.Run(scenario, func(t *testing.T) {
			s := testStore(t)
			chat := acpMetadataChat(t, s)
			a := NewApp(s, &publicACPRunner{}, "", "")
			t.Cleanup(func() { _ = a.Close() })
			_, identity, err := s.login("acp-owner", "test-password-2026")
			if err != nil {
				t.Fatal(err)
			}
			if err = a.installACPChat(chat.ID, identity); err != nil {
				t.Fatal(err)
			}
			a.runner.(*publicACPRunner).Prepare(t.Context(), agent.AgentRequest{ChatID: chat.ID})
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() {
				_, err := a.requestACPBackgroundApproval(ctx, agent.ACPPermissionRequest{ChatID: chat.ID, Generation: "generation", Request: chatmodel.ApprovalRequest{Title: "Pending"}})
				done <- err
			}()
			t.Cleanup(func() {
				cancel()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Error("approval leaked")
				}
			})
			pending := waitACPBackgroundApproval(t, a, chat.ID)
			switch scenario {
			case "logout":
				err = s.logout(identity.TokenHash)
			case "disable":
				err = s.ConfigureAgent(chat.Backend, false, "")
			case "generation":
				err = s.saveACPEvent(agent.ACPChatEvent{ChatID: chat.ID, RootSessionID: "opaque:/root", SessionID: "opaque:/root", Generation: "new-generation"})
			case "stop":
				cancel()
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				done <- err
			case <-time.After(3 * time.Second):
				t.Fatal("revocation did not cancel pending approval")
			}
			latest, _ := s.Get(chat.ID)
			if status, _ := a.resolveChatApproval(latest, identity.User.ID, approvalInput{ID: pending.request.ID, Allow: true}); status == 200 {
				t.Fatal("stale approval was accepted")
			}
			var count int
			if err = s.db.QueryRow(`SELECT COUNT(*) FROM acp_approval_actions WHERE chat_id=?`, chat.ID).Scan(&count); err != nil || count != 0 {
				t.Fatal("cancelled approval recorded an answer", count, err)
			}
		})
	}
}
