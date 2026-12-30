package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestParentReviewAutomaticallyContinuesAndAuditsNativeDecision(t *testing.T) {
	t.Parallel()
	for _, remote := range []bool{false, true} {
		for _, decision := range []string{"allow", "deny"} {
			t.Run(map[bool]string{false: "local", true: "remote"}[remote]+" "+decision, func(t *testing.T) {
				f := newDelegationWaitFixture(t, chatmodel.BackendClaude, remote)
				f.runner.childApproval, f.runner.nativeReview, f.runner.parentReviewDecision = true, true, decision
				if err := f.a.store.SaveDelegationPreferences(f.identity.User.ID, DelegationPreferences{ParentReview: true, IncludeRemote: remote}); err != nil {
					t.Fatal(err)
				}
				close(f.runner.childRelease)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := f.start(t, ctx)
				child := waitDelegationSignal(t, f.runner.childStarted)
				first := waitDelegationSignal(t, f.runner.continued)
				if !strings.Contains(first.Prompt, `"review_approval_id":`) {
					t.Fatalf("native request did not wake the parent: %s", first.Prompt)
				}
				second := waitDelegationSignal(t, f.runner.continued)
				if second.TurnID != first.TurnID || strings.Contains(second.Prompt, `"review_approval_id":`) {
					t.Fatal("review lost same-turn terminal delivery")
				}
				if err := waitDelegationSignal(t, done); err != nil {
					t.Fatal(err)
				}
				if decision == "deny" && !strings.Contains(second.Prompt, "native operation denied") {
					t.Fatal(second.Prompt)
				}
				store := f.a.store
				if remote {
					// 远端 fixture 的 runner 使用同一实例；审计保存在子执行宿主。
					if child.ChatID == f.chat.ID {
						t.Fatal("child was not independent")
					}
				} else {
					var source, backend, kind string
					if err := store.db.QueryRow(`SELECT source,agent,kind FROM turn_actions WHERE session_id=? AND source='agent'`, child.ChatID).Scan(&source, &backend, &kind); err != nil {
						t.Fatal(err)
					}
					if source != "agent" || backend != "claude" || kind != map[string]string{"allow": "approve", "deny": "deny"}[decision] {
						t.Fatalf("incorrect reviewer audit: %s %s %s", source, backend, kind)
					}
				}
			})
		}
	}
}

func TestParentReviewHumanTakeoverRejectsLateAndForgedDecisions(t *testing.T) {
	t.Parallel()
	f := newDelegationWaitFixture(t, chatmodel.BackendCodex, false)
	f.runner.childApproval, f.runner.nativeReview = true, true
	f.runner.continuationGate = make(chan struct{})
	if err := f.a.store.SaveDelegationPreferences(f.identity.User.ID, DelegationPreferences{ParentReview: true}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.start(t, ctx)
	child := waitDelegationSignal(t, f.runner.childStarted)
	waitDelegationSignal(t, f.runner.continued)
	f.a.liveMu.Lock()
	live := f.a.live[child.ChatID]
	f.a.liveMu.Unlock()
	if live.PendingApproval == nil {
		t.Fatal("native approval missing")
	}
	id := live.PendingApproval.ID
	f.a.agentMCP.mu.Lock()
	var grant agentMCPGrant
	for _, g := range f.a.agentMCP.grants {
		if g.chat == f.chat.ID && g.messageTask == nil {
			grant = *g
			grant.steers = nil
			break
		}
	}
	f.a.agentMCP.mu.Unlock()
	call := func(task, approval, decision string) error {
		args, _ := json.Marshal(map[string]any{"server": localAgentServer, "task_id": task, "approval_id": approval, "decision": decision})
		_, err := f.a.callCodeModeCapability(ctx, grant, "federation.review", args)
		return err
	}
	selfArgs, _ := json.Marshal(map[string]any{"server": localAgentServer, "task_id": f.runner.tasks[0].ID, "approval_id": id, "decision": "allow"})
	if _, err := f.a.callCodeModeCapability(ctx, delegationTestGrant(f.a, child.MCP), "federation.review", selfArgs); err == nil {
		t.Fatal("child agent approved itself")
	}
	if call(chatmodel.NewID(), id, "allow") == nil || call(f.runner.tasks[0].ID, chatmodel.NewID(), "allow") == nil || call(f.runner.tasks[0].ID, id, "session") == nil {
		t.Fatal("forged task, pending ID, or persistent decision accepted")
	}
	chat, _ := f.a.store.getSession(child.ChatID)
	status, err := f.a.resolveChatApproval(chat, f.identity.User.ID, approvalInput{ID: id, TurnID: live.ID, Decision: "human"})
	if status != 200 || err != nil {
		t.Fatalf("takeover: %d %v", status, err)
	}
	if call(f.runner.tasks[0].ID, id, "allow") == nil {
		t.Fatal("late agent decision overrode human takeover")
	}
	status, err = f.a.resolveChatApproval(chat, f.identity.User.ID, approvalInput{ID: id, TurnID: live.ID, Allow: true})
	if status != 200 || err != nil {
		t.Fatalf("human decision: %d %v", status, err)
	}
	if call(f.runner.tasks[0].ID, id, "deny") == nil {
		t.Fatal("consumed native approval was reusable")
	}
	close(f.runner.childRelease)
	close(f.runner.continuationGate)
	if err := waitDelegationSignal(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestParentReviewDisablingHandsOffAndStoppingCancelsOwnedChild(t *testing.T) {
	t.Parallel()
	for _, stop := range []bool{false, true} {
		t.Run(map[bool]string{false: "disable", true: "stop"}[stop], func(t *testing.T) {
			f := newDelegationWaitFixture(t, chatmodel.BackendCodex, false)
			f.runner.childApproval, f.runner.nativeReview = true, true
			f.runner.continuationGate = make(chan struct{})
			if err := f.a.store.SaveDelegationPreferences(f.identity.User.ID, DelegationPreferences{ParentReview: true}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := f.start(t, ctx)
			child := waitDelegationSignal(t, f.runner.childStarted)
			waitDelegationSignal(t, f.runner.continued)
			f.a.liveMu.Lock()
			live := f.a.live[child.ChatID]
			pending := f.a.approvals[live.PendingApproval.ID]
			f.a.liveMu.Unlock()
			if stop {
				cancel()
				if err := waitDelegationSignal(t, done); !errors.Is(err, context.Canceled) {
					t.Fatalf("parent stop: %v", err)
				}
				// 父 Stop 必须等待本回合实际准入的 child 终止，不能留下旧审批。
				if f.a.turnRunning(child.ChatID) {
					t.Fatal("parent stop returned before its owned child ended")
				}
				finished, ok := f.a.store.runtimeTurn(child.ChatID)
				if !ok || finished.ID != child.TurnID || finished.Status != chatmodel.StatusStopped || finished.PendingApproval != nil {
					t.Fatalf("stopped child retained native approval: %+v", finished)
				}
				body, err := f.a.remoteAgentAuthorized(t.Context(), f.identity, f.chat.ID, "", remoteAgentOperation{Server: localAgentServer,
					federationAgentPayload: federationAgentPayload{Operation: "task", TaskID: f.runner.tasks[0].ID}}, nil)
				var task remoteAgentTask
				if err != nil || json.Unmarshal(body, &task) != nil || task.Status != "stopped" || task.TurnID != child.TurnID {
					t.Fatalf("child stop receipt was not confirmed: %s %v", body, err)
				}
				f.a.turns.Wait()
				return
			} else {
				if err := f.a.store.SaveDelegationPreferences(f.identity.User.ID, DelegationPreferences{}); err != nil {
					t.Fatal(err)
				}
				f.a.refreshLocalParentReview(pending)
			}
			f.a.liveMu.Lock()
			live = f.a.live[child.ChatID]
			f.a.liveMu.Unlock()
			if live.Status != chatmodel.StatusRunning || live.PendingApproval == nil || live.PendingApproval.ReviewState != "human" {
				t.Fatalf("child was stopped or retained inaccessible review: %+v", live)
			}
			chat, _ := f.a.store.getSession(child.ChatID)
			status, err := f.a.resolveChatApproval(chat, f.identity.User.ID, approvalInput{ID: live.PendingApproval.ID, TurnID: live.ID, Allow: true})
			if status != 200 || err != nil {
				t.Fatalf("manual fallback: %d %v", status, err)
			}
			close(f.runner.childRelease)
			close(f.runner.continuationGate)
			if err := waitDelegationSignal(t, done); err != nil {
				t.Fatal(err)
			}
			f.a.turns.Wait()
		})
	}
}

func TestRemoteParentReviewPolicyRevocationDoesNotRenewHeartbeat(t *testing.T) {
	t.Parallel()
	for _, policy := range []string{"parent_review", "include_remote"} {
		t.Run(policy, func(t *testing.T) {
			runner := &delegationWaitRunner{
				parentReturned: make(chan struct{}), childStarted: make(chan agent.AgentRequest, 4),
				childRelease: make(chan struct{}), continued: make(chan agent.AgentRequest, 4),
				childApproval: true, nativeReview: true, continuationGate: make(chan struct{}),
			}
			f := remoteFixtureForTest(t, runner)
			chat, _ := f.a.store.getSession(f.origin)
			f.a.runner = runner
			runner.app, runner.parent, runner.server, runner.project = f.a, chat.ID, f.peer, f.project
			preferences := DelegationPreferences{ParentReview: true, IncludeRemote: true}
			if err := f.a.store.SaveDelegationPreferences(f.identity.User.ID, preferences); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := (delegationWaitFixture{f.a, runner, chat, f.identity}).start(t, ctx)
			child := waitDelegationSignal(t, runner.childStarted)
			parent := waitDelegationSignal(t, runner.continued)
			grant := delegationTestGrant(f.a, parent.MCP)
			f.b.liveMu.Lock()
			live := f.b.live[child.ChatID]
			pending := f.b.approvals[live.PendingApproval.ID]
			f.b.liveMu.Unlock()
			if pending == nil || live.PendingApproval.ReviewState != "parent" {
				t.Fatal("remote native review missing")
			}
			args, _ := json.Marshal(map[string]any{"server": f.peer, "task_id": runner.tasks[0].ID})
			checked := time.Now().Add(-2 * time.Minute)
			f.b.liveMu.Lock()
			pending.reviewChecked = checked
			f.b.liveMu.Unlock()
			if _, err := f.a.callCodeModeCapability(ctx, grant, "federation.task", args); err != nil {
				t.Fatal(err)
			}
			f.b.liveMu.Lock()
			renewed := pending.reviewChecked.After(checked)
			f.b.liveMu.Unlock()
			if !renewed {
				t.Fatal("active parent review did not renew its heartbeat")
			}
			if policy == "parent_review" {
				preferences.ParentReview = false
			} else {
				preferences.IncludeRemote = false
			}
			if err := f.a.store.SaveDelegationPreferences(f.identity.User.ID, preferences); err != nil {
				t.Fatal(err)
			}
			checked = time.Now().Add(-2 * time.Minute)
			f.b.liveMu.Lock()
			pending.reviewChecked = checked
			f.b.liveMu.Unlock()
			for range 2 {
				if _, err := f.a.callCodeModeCapability(ctx, grant, "federation.task", args); err != nil {
					t.Fatalf("ordinary task read failed after policy revocation: %v", err)
				}
				f.b.liveMu.Lock()
				renewed := !pending.reviewChecked.Equal(checked)
				f.b.liveMu.Unlock()
				if renewed {
					t.Fatal("task polling renewed revoked remote review")
				}
			}
			f.b.liveMu.Lock()
			pending.reviewChecked = time.Now().Add(-4 * time.Minute)
			f.b.liveMu.Unlock()
			f.b.refreshLocalParentReview(pending)
			f.b.liveMu.Lock()
			live = f.b.live[child.ChatID]
			f.b.liveMu.Unlock()
			if live.Status != chatmodel.StatusRunning || live.PendingApproval == nil || live.PendingApproval.ReviewState != "human" {
				t.Fatalf("remote review did not expire to a live human approval: %+v", live)
			}
			childChat, _ := f.b.store.getSession(child.ChatID)
			status, err := f.b.resolveChatApproval(childChat, pending.review.user, approvalInput{ID: live.PendingApproval.ID, TurnID: live.ID, Allow: true})
			if status != 200 || err != nil {
				t.Fatalf("human fallback: %d %v", status, err)
			}
			close(runner.childRelease)
			close(runner.continuationGate)
			if err := waitDelegationSignal(t, done); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestParentReviewRejectsUnknownSensitiveAndEscapingNativePaths(t *testing.T) {
	t.Parallel()
	f := newDelegationWaitFixture(t, chatmodel.BackendCodex, false)
	chat, _ := f.a.store.getSession(f.chat.ID)
	directory, err := f.a.store.sessionDirectory(chat)
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	for name, target := range map[string]string{
		"outside-link":       outside,
		"dangling-file":      filepath.Join(outside, "new.txt"),
		"dangling-directory": filepath.Join(outside, "new-directory"),
		"dangling-inside":    filepath.Join(directory, "not-created.txt"),
	} {
		if err := os.Symlink(target, filepath.Join(directory, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{
		"", "../escape", ".env", ".git/config", "outside-link/file", "dangling-file", "dangling-directory/new/file.txt", "dangling-inside", "*.txt",
		".gemini/settings.json", "nested/.DSH/config.yml", ".agents/skills/new.md",
	} {
		if f.a.reviewableNativeRequest(chat.ID, chatmodel.ApprovalRequest{ReviewPaths: []string{path}}) {
			t.Fatalf("unsafe/unknown path accepted: %s", path)
		}
	}
	if !f.a.reviewableNativeRequest(chat.ID, chatmodel.ApprovalRequest{ReviewPaths: []string{"new/file.txt"}}) {
		t.Fatal("owned ordinary file was not reviewable")
	}
	if f.a.reviewableNativeRequest(chat.ID, chatmodel.ApprovalRequest{Title: "Read", Kind: "input", ReviewPaths: []string{"file.txt"}}) {
		t.Fatal("user question became reviewable")
	}
}
