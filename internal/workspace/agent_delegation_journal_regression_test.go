package workspace

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"

	chatmodel "spool/internal/model"
)

func newDelegationJournalRegressionFixture(t *testing.T) (*App, agentTaskPeerRef, agentDelegationOwnedTask, remoteAgentTask) {
	t.Helper()
	store := testStore(t)
	user := testUser(t, store, "delegation-journal-regression")
	project := testProject(t, store, user)
	chat, err := store.CreateChat(user.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp(store, nil, "", "")
	t.Cleanup(func() { _ = app.Close() })
	grant := agentMCPGrant{identity: authIdentity{User: user}, chat: chat.ID, turn: chatmodel.NewID()}
	ref := agentTaskPeerRef{Server: chatmodel.NewID(), TaskID: chatmodel.NewID()}
	task := remoteAgentTask{ID: ref.TaskID, RequestID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Conversation: chatmodel.NewID(), Status: "running", Backend: chatmodel.BackendCodex}
	if bound, err := store.bindDelegationExecution(ref, grant, task); err != nil || !bound {
		t.Fatalf("bind execution: %t %v", bound, err)
	}
	if err := app.saveRemoteAgentCall(user.ID, ref.Server, chat.ID, task.RequestID, "journal regression", task); err != nil {
		t.Fatal(err)
	}
	return app, ref, agentDelegationOwnedTask{grant: grant, turn: task.TurnID, status: task.Status}, task
}

func delegationJournalRegressionCalls(t *testing.T, app *App, owner agentDelegationOwnedTask) []remoteAgentCall {
	t.Helper()
	raw, err := app.remoteAgentCalls(t.Context(), owner.grant.identity.User.ID, owner.grant.chat, true)
	var calls []remoteAgentCall
	if err != nil || json.Unmarshal(raw, &calls) != nil {
		t.Fatalf("project calls: %s %v", raw, err)
	}
	return calls
}

func TestAgentDelegationJournalKeepsReplacedExecution(t *testing.T) {
	t.Parallel()
	for _, issue := range []string{"unreachable", "cleanup_unconfirmed"} {
		t.Run(issue, func(t *testing.T) {
			app, ref, owner, task := newDelegationJournalRegressionFixture(t)
			app.turnMu.Lock()
			app.activeTurns = map[string]*turnControl{owner.grant.chat: {id: owner.grant.turn, cancel: func() {}}}
			app.turnMu.Unlock()
			if err := app.store.recordDelegationQueryIssue(ref, owner, "execution_changed"); err != nil {
				t.Fatal(err)
			}
			if issue == "cleanup_unconfirmed" {
				attempt := chatmodel.NewID()
				if err := app.store.recordDelegationStop(ref, owner, attempt, "requested", ""); err != nil {
					t.Fatal(err)
				}
				if err := app.store.recordDelegationStop(ref, owner, attempt, "unconfirmed", "execution_changed"); err != nil {
					t.Fatal(err)
				}
			}
			replacement := task
			replacement.TurnID, replacement.Status, replacement.Text = chatmodel.NewID(), "completed", "replacement output"
			replacement.Approval = &chatmodel.ApprovalRequest{ID: chatmodel.NewID()}
			if err := app.saveRemoteAgentCall(owner.grant.identity.User.ID, ref.Server, owner.grant.chat, task.RequestID, "journal regression", replacement); err != nil {
				t.Fatal(err)
			}
			if err := app.recordManualDelegationObservation(t.Context(), owner.grant.identity.User.ID, owner.grant.chat, ref.Server, replacement); err != nil {
				t.Fatal(err)
			}
			calls := delegationJournalRegressionCalls(t, app, owner)
			if len(calls) != 2 || calls[0].Task.TurnID != replacement.TurnID || calls[0].ExecutionIssue != "" {
				t.Fatalf("replacement receipt corrupted: %+v", calls)
			}
			original := calls[1]
			if original.Task.ID != task.ID || original.Task.TurnID != task.TurnID || original.Task.Status != "running" || original.ExecutionIssue != issue || !original.HistoryOnly {
				t.Fatalf("original execution obligation disappeared: %+v", original)
			}
			if original.Task.Text != "" || original.Task.Approval != nil || original.Task.Conversation != "" || original.WorkReport != nil {
				t.Fatalf("replacement execution data leaked into original snapshot: %+v", original)
			}
			var executions int
			if err := app.store.db.QueryRow(`SELECT COUNT(*) FROM agent_delegation_executions`).Scan(&executions); err != nil || executions != 1 {
				t.Fatalf("projection admitted a replacement execution: %d %v", executions, err)
			}
			var empty []remoteAgentCall
			if err := app.projectDelegationExecutionIssues(t.Context(), owner.grant.identity.User.ID, owner.grant.chat, &empty); err != nil || len(empty) != 1 || empty[0].Task.TurnID != task.TurnID {
				t.Fatalf("missing receipt hid journal obligation: %+v %v", empty, err)
			}
		})
	}
}

func TestAgentDelegationJournalManualOrphanVerification(t *testing.T) {
	t.Parallel()
	app, ref, owner, task := newDelegationJournalRegressionFixture(t)
	app.turnMu.Lock()
	app.activeTurns = map[string]*turnControl{owner.grant.chat: {id: owner.grant.turn, cancel: func() {}}}
	app.turnMu.Unlock()
	// 父回合结束前的自动或人工查询，都不足以核实父回合授权失效后
	// 哪些执行仍在运行。
	if err := app.store.recordDelegationObservation(t.Context(), owner.grant.identity.User.ID, owner.grant.chat, ref.Server, task); err != nil {
		t.Fatal(err)
	}
	if err := app.recordManualDelegationObservation(t.Context(), owner.grant.identity.User.ID, owner.grant.chat, ref.Server, task); err != nil {
		t.Fatal(err)
	}
	app.turnMu.Lock()
	delete(app.activeTurns, owner.grant.chat)
	app.turnMu.Unlock()
	assertIssue := func(want string) {
		t.Helper()
		calls := delegationJournalRegressionCalls(t, app, owner)
		if len(calls) != 1 || calls[0].ExecutionIssue != want || calls[0].Task.TurnID != task.TurnID {
			t.Fatalf("execution issue = %+v, want %q", calls, want)
		}
	}
	assertIssue("unreachable")
	if err := app.store.recordDelegationQueryIssue(ref, owner, "transport_unavailable"); err != nil {
		t.Fatal(err)
	}
	wrong := task
	wrong.TurnID = chatmodel.NewID()
	if err := app.recordManualDelegationObservation(t.Context(), owner.grant.identity.User.ID, owner.grant.chat, ref.Server, wrong); err != nil {
		t.Fatal(err)
	}
	assertIssue("unreachable")
	task.Status = "awaiting_approval"
	task.Approval = &chatmodel.ApprovalRequest{ID: chatmodel.NewID(), Title: "Human approval"}
	if err := app.saveRemoteAgentCall(owner.grant.identity.User.ID, ref.Server, owner.grant.chat, task.RequestID, "journal regression", task); err != nil {
		t.Fatal(err)
	}
	if err := app.recordManualDelegationObservation(t.Context(), owner.grant.identity.User.ID, owner.grant.chat, ref.Server, task); err != nil {
		t.Fatal(err)
	}
	assertIssue("")
	if calls := delegationJournalRegressionCalls(t, app, owner); calls[0].HistoryOnly || calls[0].Task.Approval == nil || calls[0].Task.Approval.ID != task.Approval.ID {
		t.Fatalf("verified human approval was not retained: %+v", calls)
	}
	app.agentMCP.mu.Lock()
	grants := len(app.agentMCP.grants)
	app.agentMCP.mu.Unlock()
	if grants != 0 {
		t.Fatal("manual verification restored a parent grant")
	}
	if err := app.store.recordDelegationQueryIssue(ref, owner, "transport_unavailable"); err != nil {
		t.Fatal(err)
	}
	if err := app.store.recordDelegationObservation(t.Context(), owner.grant.identity.User.ID, owner.grant.chat, ref.Server, task); err != nil {
		t.Fatal(err)
	}
	assertIssue("unreachable")
	attempt := chatmodel.NewID()
	if err := app.store.recordDelegationStop(ref, owner, attempt, "requested", ""); err != nil {
		t.Fatal(err)
	}
	if err := app.recordManualDelegationObservation(t.Context(), owner.grant.identity.User.ID, owner.grant.chat, ref.Server, task); err != nil {
		t.Fatal(err)
	}
	assertIssue("cleanup_unconfirmed")
}

func TestAgentDelegationJournalStaleCleanupDoesNotReopenSettledExecution(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"completed", "failed", "stopped", "confirmed"} {
		t.Run(status, func(t *testing.T) {
			app, ref, owner, task := newDelegationJournalRegressionFixture(t)
			attempt := chatmodel.NewID()
			if status == "confirmed" {
				if err := app.store.recordDelegationStop(ref, owner, attempt, "requested", ""); err != nil {
					t.Fatal(err)
				}
				if err := app.store.recordDelegationStop(ref, owner, attempt, "confirmed", ""); err != nil {
					t.Fatal(err)
				}
			} else {
				// interrupted 不能确认原生执行已终止；后续核实的精确终态
				// 仍必须解除义务，且不能再退回未解决状态。
				task.Status = "interrupted"
				if err := app.store.recordDelegationObservation(t.Context(), owner.grant.identity.User.ID, owner.grant.chat, ref.Server, task); err != nil {
					t.Fatal(err)
				}
				task.Status = status
				if err := app.store.recordDelegationObservation(t.Context(), owner.grant.identity.User.ID, owner.grant.chat, ref.Server, task); err != nil {
					t.Fatal(err)
				}
			}
			// 故意保留过期的所有权快照，且不提供登录或有效授权。
			if err := app.stopOwnedAgentDelegation(t.Context(), ref, owner); err != nil {
				t.Fatalf("settled execution attempted renewed cleanup authority: %v", err)
			}
			if err := app.store.recordDelegationStop(ref, owner, chatmodel.NewID(), "requested", ""); err != nil {
				t.Fatal(err)
			}
			if err := app.store.recordDelegationStop(ref, owner, attempt, "unconfirmed", "verification_failed"); err != nil {
				t.Fatal(err)
			}
			var lastStatus, stopState string
			if err := app.store.db.QueryRow(`SELECT last_status,stop_state FROM agent_delegation_executions`).Scan(&lastStatus, &stopState); err != nil {
				t.Fatal(err)
			}
			if status == "confirmed" && stopState != "confirmed" || status != "confirmed" && (lastStatus != status || stopState != "") {
				t.Fatalf("settled execution reopened: status=%s stop=%s", lastStatus, stopState)
			}
		})
	}
}

func TestAgentDelegationJournalMandateStopRequiresExactExitProof(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"completed", "failed", "stopped"} {
		t.Run(status, func(t *testing.T) {
			app, ref, owner, task := newDelegationJournalRegressionFixture(t)
			owner.grant.mandate = &workMandateAuthority{MandateID: chatmodel.NewID()}
			if _, err := app.store.db.Exec(`INSERT INTO agent_work_mandate_delegation_cleanup VALUES(?,?,?,?,?,?,?,?)`, owner.grant.identity.User.ID, owner.grant.chat, owner.grant.turn, ref.Server, task.ID, task.TurnID, "generation", "receipt"); err != nil {
				t.Fatal(err)
			}
			attempt := chatmodel.NewID()
			if err := app.store.recordDelegationStop(ref, owner, attempt, "requested", ""); err != nil {
				t.Fatal(err)
			}
			if err := app.store.recordDelegationStop(ref, owner, attempt, "unconfirmed", "timeout"); err != nil {
				t.Fatal(err)
			}
			assertStop := func(want string) {
				t.Helper()
				var state, reason string
				if err := app.store.db.QueryRow(`SELECT stop_state,stop_reason FROM agent_delegation_executions`).Scan(&state, &reason); err != nil {
					t.Fatal(err)
				}
				settled, err := app.store.delegationExecutionSettled(t.Context(), ref, owner)
				if state != want || settled != (want == "confirmed") || err != nil || want == "unconfirmed" && reason != "timeout" || want == "confirmed" && reason != "" {
					t.Fatalf("stop lost exact exit requirement: %s %s settled=%t err=%v", state, reason, settled, err)
				}
			}
			task.Status = status
			// 普通自动或人工终态观察发生在 retiring/native 清理期间，不是退出证明。
			for _, manual := range []bool{false, true} {
				if err := app.store.recordDelegationObservation(t.Context(), owner.grant.identity.User.ID, owner.grant.chat, ref.Server, task, manual); err != nil {
					t.Fatal(err)
				}
				assertStop("unconfirmed")
			}
			proof := task
			proof.ExecutionQuiescent = true
			proof.TurnID = chatmodel.NewID()
			if err := app.store.recordDelegationObservation(t.Context(), owner.grant.identity.User.ID, owner.grant.chat, ref.Server, proof); err != nil {
				t.Fatal(err)
			}
			assertStop("unconfirmed")
			proof.TurnID, proof.Status = task.TurnID, "interrupted"
			if err := app.store.recordDelegationObservation(t.Context(), owner.grant.identity.User.ID, owner.grant.chat, ref.Server, proof); err != nil {
				t.Fatal(err)
			}
			assertStop("unconfirmed")
			proof.Status = task.Status
			if err := app.store.recordDelegationObservation(t.Context(), owner.grant.identity.User.ID, owner.grant.chat, ref.Server, proof); err != nil {
				t.Fatal(err)
			}
			assertStop("confirmed")
			task.Status = "running"
			if err := app.store.recordDelegationObservation(t.Context(), owner.grant.identity.User.ID, owner.grant.chat, ref.Server, task); err != nil {
				t.Fatal(err)
			}
			if err := app.store.recordDelegationStop(ref, owner, attempt, "unconfirmed", "late_failure"); err != nil {
				t.Fatal(err)
			}
			assertStop("confirmed")
		})
	}
}

func TestAgentDelegationJournalSchemaMigrationPreservesOldExecution(t *testing.T) {
	t.Parallel()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "journal.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`CREATE TABLE agent_delegation_executions(
		user_id TEXT NOT NULL,origin_chat TEXT NOT NULL,origin_turn TEXT NOT NULL,peer_id TEXT NOT NULL,task_id TEXT NOT NULL,turn_id TEXT NOT NULL,
		last_status TEXT NOT NULL,verified_at INTEGER NOT NULL,query_issue TEXT NOT NULL DEFAULT '',
		stop_attempt TEXT NOT NULL DEFAULT '',stop_state TEXT NOT NULL DEFAULT '',stop_reason TEXT NOT NULL DEFAULT '',stop_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY(user_id,origin_chat,peer_id,task_id,turn_id));
		INSERT INTO agent_delegation_executions(user_id,origin_chat,origin_turn,peer_id,task_id,turn_id,last_status,verified_at,stop_state)
		VALUES('user','origin','parent','server','task','turn','running',1,'requested')`)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrateDelegationExecutionSchema(db); err != nil {
			t.Fatal(err)
		}
	}
	var turn, status, stop string
	var orphanVerifiedAt int64
	if err := db.QueryRow(`SELECT turn_id,last_status,stop_state,orphan_verified_at FROM agent_delegation_executions`).Scan(&turn, &status, &stop, &orphanVerifiedAt); err != nil {
		t.Fatal(err)
	}
	if turn != "turn" || status != "running" || stop != "requested" || orphanVerifiedAt != 0 {
		t.Fatalf("migration changed execution facts or verified an orphan: %s %s %s %d", turn, status, stop, orphanVerifiedAt)
	}
	// 旧普通委派没有后台清理收据，升级不能要求旧服务器新增退出字段。
	if _, err := db.Exec(workMandateSourceSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE agent_delegation_executions SET stop_attempt='old-attempt'`); err != nil {
		t.Fatal(err)
	}
	if err := updateDelegationExecution(t.Context(), db, "user", "origin", "server", remoteAgentTask{ID: "task", TurnID: "turn", Status: "completed"}, true); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT stop_state FROM agent_delegation_executions`).Scan(&stop); err != nil || stop != "confirmed" {
		t.Fatal("migration broke legacy exact terminal stop confirmation", stop, err)
	}
}
