package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type workMandateACPRunner struct{ *recoveryTurnRunner }

func (*workMandateACPRunner) SetChatHooks(string, agent.ACPChatHooks) error { return nil }
func (*workMandateACPRunner) Prepare(context.Context, agent.AgentRequest) (*agent.ACPStateSnapshot, error) {
	return nil, nil
}
func (r *workMandateACPRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if request.BeforeTranscript == nil {
		return agent.AgentResult{}, errors.New("ACP mandate omitted submission authority")
	}
	if err := request.BeforeTranscript(ctx); err != nil {
		return agent.AgentResult{}, err
	}
	return r.recoveryTurnRunner.Run(ctx, request, emit)
}

func workMandateSourceFixture(t *testing.T, sameProject ...bool) (workHumanFixture, agentWorkItem, agentWorkMandate, workMandateAuthority) {
	t.Helper()
	return workMandateSourceBackendFixture(t, chatmodel.BackendCodex, sameProject...)
}

func workMandateSourceBackendFixture(t *testing.T, backend chatmodel.Backend, sameProject ...bool) (workHumanFixture, agentWorkItem, agentWorkMandate, workMandateAuthority) {
	t.Helper()
	f, item := newWorkMandateHTTPFixture(t)
	if backend != chatmodel.BackendCodex {
		if _, err := f.m.a.store.db.Exec(`UPDATE sessions SET backend=?,permission_mode='' WHERE id=?`, backend, f.m.origin); err != nil {
			t.Fatal(err)
		}
		if err := f.m.a.store.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true}); err != nil {
			t.Fatal(err)
		}
	}
	if len(sameProject) != 0 && sameProject[0] {
		args := map[string]any{"work_id": item.WorkID, "spec_revision": item.SpecRevision, "deliverable": "Complete the same-project required child", "required": true, "agent": "codex"}
		if err := json.Unmarshal(callWorkTest(t, f.m, f.m.config, "save_item", args).data(t), &item); err != nil {
			t.Fatal(err)
		}
	}
	return authorizeWorkMandateSourceFixture(t, f, item)
}

func authorizeWorkMandateSourceFixture(t *testing.T, f workHumanFixture, item agentWorkItem) (workHumanFixture, agentWorkItem, agentWorkMandate, workMandateAuthority) {
	t.Helper()
	d := recoveryDetailsForTest(t, f, item.WorkID, 1)
	response := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, d))
	m := readWorkMandateForTest(t, f, response.Mandate.ID)
	finishRecoveryParentForTest(t, f)
	authority := workMandateAuthority{m.ID, m.Version, chatmodel.NewID(), m.UserID, m.OriginChat, m.WorkID, m.SpecRevision}
	if err := execInTransaction(f.m.a.store.db, func(tx *sql.Tx) error {
		event := agentWorkMandateEvent{ID: chatmodel.NewID(), MandateID: m.ID, Version: m.Version, SourceTurn: m.SourceTurn, Cause: "backend_interrupted", State: "claimed"}
		if err := writeWorkMandateEvent(t.Context(), tx, event); err != nil {
			return err
		}
		return writeWorkMandateAttempt(t.Context(), tx, agentWorkMandateAttempt{ID: authority.AttemptID, EventID: event.ID, MandateID: m.ID, Version: m.Version, SourceTurn: m.SourceTurn, State: "preparing", StartedAt: workRecoveryNow()})
	}); err != nil {
		t.Fatal(err)
	}
	return f, item, m, authority
}

func commitWorkMandateSourceForTest(t *testing.T, f workHumanFixture, m agentWorkMandate, authority workMandateAuthority) func(*sql.Tx, chatmodel.Turn) error {
	t.Helper()
	return func(tx *sql.Tx, turn chatmodel.Turn) error {
		attempt, err := readWorkJSON[agentWorkMandateAttempt](tx.QueryRow(`SELECT body FROM agent_work_mandate_attempts WHERE attempt_id=?`, authority.AttemptID))
		if err != nil {
			return err
		}
		attempt.State, attempt.TurnID = "running", turn.ID
		m.TurnID = turn.ID
		m.AttemptsUsed++
		if err = writeWorkMandateAttempt(t.Context(), tx, attempt); err != nil {
			return err
		}
		grant := agentMCPGrant{chat: authority.OriginChat, identity: authIdentity{User: User{ID: authority.UserID}}}
		life, err := readWorkLifecycle(t.Context(), tx, grant, authority.WorkID)
		if err != nil {
			return err
		}
		life.TurnID = turn.ID
		if err = writeWorkLifecycle(t.Context(), tx, grant, authority.WorkID, life); err != nil {
			return err
		}
		record := agentWorkRecoveryRecord{ID: chatmodel.NewID(), WorkID: authority.WorkID, SpecRevision: authority.SpecRevision, TurnID: turn.ID, State: "running", Version: life.TurnVersion, Mandate: &authority, Remaining: m.Scope.Items, Request: agentWorkHumanRequest{OriginChat: authority.OriginChat, WorkID: authority.WorkID, SpecRevision: authority.SpecRevision, RequestID: chatmodel.NewID(), RecoveryVersion: chatmodel.NewID()}}
		if err = writeWorkRecoveryRecord(t.Context(), tx, grant, record, true); err != nil {
			return err
		}
		return writeWorkMandate(t.Context(), tx, m)
	}
}

func TestWorkMandateSourceTurnMCPUsesCurrentAuthorityWithoutLogin(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendAntigravity} {
		t.Run(string(backend), func(t *testing.T) {
			f, _, m, authority := workMandateSourceBackendFixture(t, backend)
			runner := recoveryRunnerForTest(t, f)
			if backend.IsACP() {
				f.m.a.runner = &workMandateACPRunner{recoveryTurnRunner: runner}
			}
			// Revoking every ordinary source cookie does not revoke the separate explicit Mandate.
			if _, err := f.m.a.store.db.Exec(`DELETE FROM auth_sessions WHERE user_id=?`, authority.UserID); err != nil {
				t.Fatal(err)
			}
			ctx, preparation, err := f.m.a.beginWorkMandatePreparation(t.Context(), authority)
			if err != nil {
				t.Fatal(err)
			}
			defer preparation.release()
			turn, err := f.m.a.startWorkMandateTurn(ctx, authority, "Continue only the explicitly authorized required work", commitWorkMandateSourceForTest(t, f, m, authority))
			if err != nil {
				t.Fatal(err)
			}
			started := waitRecoveryRun(t, runner)
			if started.request.MCP == nil || !started.request.FreshSession || !started.request.ReapAfterTurn || started.request.NativeSessionID != "" || started.request.NativeSessionPath != "" {
				t.Fatal("mandate did not start a fresh owned native connection", started.request)
			}
			if _, ok := started.ctx.Value(agentIdentityKey{}).(authIdentity); ok {
				t.Fatal("mandate impersonated a logged-in composer")
			}
			source, ok := started.ctx.Value(workMandateSourceKey{}).(workMandateSource)
			if !ok || source.authority != authority || source.turn != turn.ID || turn.ActorKind != "work_recovery" || turn.UserID != authority.UserID || turn.MandateAttemptID != authority.AttemptID {
				t.Fatal("new actor was not atomically bound to exact authority/attempt/turn", turn, source)
			}
			var kind, attempt string
			if err := f.m.a.store.db.QueryRow(`SELECT a.actor_kind,x.attempt_id FROM turn_actors a JOIN agent_work_mandate_turn_sources x ON x.origin_chat=a.session_id AND x.turn_id=a.turn_id WHERE a.session_id=? AND a.turn_id=?`, authority.OriginChat, turn.ID).Scan(&kind, &attempt); err != nil || kind != "work_recovery" || attempt != authority.AttemptID {
				t.Fatal("persistent actor binding missing", kind, attempt, err)
			}
			f.m.a.turnMu.Lock()
			count := f.m.a.runningTurns
			f.m.a.turnMu.Unlock()
			if count != 1 {
				t.Fatal("preparation-to-turn transfer double counted", count)
			}
			preparation.release()
			if started.ctx.Err() != nil {
				t.Fatal("preparation release canceled transferred ownership")
			}
			w := testCodeModeCapability(t.Context(), f.m.a, started.request.MCP, "work.read_spec", mustJSON(t, map[string]any{"work_id": m.WorkID}))
			var response federationCodeModeResponse
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil {
				t.Fatal("mandate MCP transport failed", w.Code, w.Body.String())
			}
			var spec agentWorkSpec
			if err = json.Unmarshal(response.data(t), &spec); err != nil || spec.WorkID != m.WorkID {
				t.Fatal("production work dispatcher rejected legitimate mandate", err, spec)
			}
			grant := delegationTestGrant(f.m.a, started.request.MCP)
			caps, err := f.m.a.codeModeCapabilities(grant)
			if err != nil {
				t.Fatal(err)
			}
			for _, cap := range caps {
				if cap.ID == "admin.settings.get" || cap.ID == "kanban.create" {
					t.Fatal("finite mandate exposed general capabilities", cap.ID)
				}
			}
			for _, denied := range []struct {
				id   string
				args any
			}{
				{"admin.settings.get", map[string]any{}},
				{"kanban.create", map[string]any{"title": "not authorized"}},
				{"wiki.skill", map[string]any{}},
				{"federation.projects", map[string]any{}},
				{"federation.review", map[string]any{}},
				{"work.save_spec", map[string]any{"goal": "expand", "scope": "outside", "acceptance": "none"}},
				{"work.save_item", map[string]any{"work_id": m.WorkID, "spec_revision": m.SpecRevision, "deliverable": "expand", "required": true, "agent": "codex"}},
				{"work.read_spec", map[string]any{"work_id": chatmodel.NewID()}},
				{"work.read_item", map[string]any{"item_id": chatmodel.NewID()}},
				{"federation.cancel", map[string]any{"server": "local", "task_id": chatmodel.NewID()}},
			} {
				if _, err := f.m.a.callCodeModeCapability(t.Context(), grant, denied.id, mustJSON(t, denied.args)); err == nil {
					t.Fatal("production dispatcher exceeded finite mandate", denied.id)
				}
			}
			var authCount int
			if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM auth_sessions WHERE user_id=?`, authority.UserID).Scan(&authCount); err != nil || authCount != 0 {
				t.Fatal("source created a fake login", authCount, err)
			}
			// Account revocation is checked by the real dispatcher, even while the process remains alive.
			if _, err := f.m.a.store.db.Exec(`UPDATE users SET disabled=1 WHERE id=?`, authority.UserID); err != nil {
				t.Fatal(err)
			}
			if _, err = f.m.a.callCodeModeCapability(t.Context(), grant, "work.read_spec", mustJSON(t, map[string]any{"work_id": m.WorkID})); err == nil {
				t.Fatal("disabled authorizer retained MCP authority")
			}
			if backend.IsACP() && started.request.BeforeTranscript(t.Context()) == nil {
				t.Fatal("ACP submission retained revoked authorizer authority")
			}
		})
	}
}

func TestWorkMandateSourceReportsStayWithinFrozenRequiredWork(t *testing.T) {
	f, item := newWorkMandateHTTPFixture(t)
	var other agentWorkSpec
	if err := json.Unmarshal(callWorkTest(t, f.m, f.m.config, "save_spec", map[string]any{"goal": "Other work", "scope": "Separate authorization", "acceptance": "Separate output", "input_excerpt": "Review the remote project"}).data(t), &other); err != nil {
		t.Fatal(err)
	}
	var excluded []agentWorkItem
	for _, target := range []struct {
		work     string
		required bool
	}{{other.WorkID, true}, {item.WorkID, false}} {
		var saved agentWorkItem
		if err := json.Unmarshal(callWorkTest(t, f.m, f.m.config, "save_item", map[string]any{"work_id": target.work, "spec_revision": 1, "agent": "codex", "required": target.required, "deliverable": "Not included in finite required work"}).data(t), &saved); err != nil {
			t.Fatal(err)
		}
		callWorkTest(t, f.m, f.m.config, "bind_parent", saved.agentWorkAssignmentRef).data(t)
		excluded = append(excluded, saved)
	}
	f, item, m, authority := authorizeWorkMandateSourceFixture(t, f, item)
	runner := recoveryRunnerForTest(t, f)
	ctx, preparation, err := f.m.a.beginWorkMandatePreparation(t.Context(), authority)
	if err != nil {
		t.Fatal(err)
	}
	defer preparation.release()
	turn, err := f.m.a.startWorkMandateTurn(ctx, authority, "Only the approved required work", commitWorkMandateSourceForTest(t, f, m, authority))
	if err != nil {
		t.Fatal(err)
	}
	run := waitRecoveryRun(t, runner)
	grant := delegationTestGrant(f.m.a, run.request.MCP)
	remoteWorkCall(t, f.m.a, run.request.MCP, "bind_parent", item.agentWorkAssignmentRef).data(t)
	// Preserve exact ownership for these report targets, as a multi-work parent
	// could have before finite authorization was introduced. Ownership alone
	// must not allow its restricted source to read or append outside the mandate.
	for _, saved := range excluded {
		if _, err := f.m.a.store.db.Exec(`INSERT INTO agent_work_parent_executions SELECT user_id,origin_chat,?,item_id,item_revision,json_set(body,'$.turn_id',?) FROM agent_work_parent_executions WHERE origin_chat=? AND turn_id=? AND item_id=?`, turn.ID, turn.ID, f.m.origin, f.m.turn, saved.ItemID); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"work.reports", "work.parent_summary"} {
		for _, saved := range append([]agentWorkItem{item}, excluded...) {
			args := map[string]any{"turn_id": turn.ID, "item_id": saved.ItemID}
			if id == "work.parent_summary" {
				args["completed"], args["status"] = "Unverified execution summary", "progress"
			}
			_, err := f.m.a.callCodeModeCapability(t.Context(), grant, id, mustJSON(t, args))
			if (err == nil) != (saved.ItemID == item.ItemID) {
				t.Fatal("report capability did not enforce exact frozen required work", id, saved.ItemID, err)
			}
		}
	}
}

func TestWorkMandateSourceRejectsWrongAttemptActorAndScope(t *testing.T) {
	f, _, m, authority := workMandateSourceFixture(t)
	if _, err := f.m.a.withWorkMandateOperation(t.Context(), authority, func(*sql.Tx, agentMCPGrant) (any, error) { return true, nil }); err != nil {
		t.Fatal("legitimate preparing source rejected", err)
	}
	for _, mutate := range []func(*workMandateAuthority){func(v *workMandateAuthority) { v.AttemptID = chatmodel.NewID() }, func(v *workMandateAuthority) { v.WorkID = chatmodel.NewID() }, func(v *workMandateAuthority) { v.OriginChat = chatmodel.NewID() }, func(v *workMandateAuthority) { v.Version++ }, func(v *workMandateAuthority) { v.UserID = chatmodel.NewID() }} {
		v := authority
		mutate(&v)
		if _, err := f.m.a.withWorkMandateOperation(t.Context(), v, func(*sql.Tx, agentMCPGrant) (any, error) { return true, nil }); err == nil {
			t.Fatal("forged source passed", v)
		}
	}
	ordinary, err := f.m.a.store.beginTurnBy(f.m.origin, "ordinary user", chatmodel.BackendCodex, "", nil, authority.UserID)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := f.m.a.store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = f.m.a.checkWorkMandateSourceTx(t.Context(), tx, authority, ordinary.ID, false); err == nil {
		t.Fatal("ordinary actor was promoted to mandate source")
	}
	if _, err = readWorkSpec(t.Context(), tx, agentMCPGrant{identity: f.m.identity, chat: f.m.origin, mandate: &authority}, chatmodel.NewID(), 0); err == nil {
		t.Fatal("mandate read outside frozen work", m.ID)
	}
}

func TestWorkMandateSourcePreparationOrdersUpdateAndCancellation(t *testing.T) {
	f, _, _, authority := workMandateSourceFixture(t)
	a := f.m.a
	ctx, p, err := a.beginWorkMandatePreparation(t.Context(), authority)
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{Store: a.store, app: a}
	if release, err := service.AcquireUpdate(); !errors.Is(err, ErrChatsRunning) {
		if release != nil {
			release()
		}
		t.Fatal("update crossed the first preparation window", err)
	}
	a.cancelWorkMandateControls(authority.MandateID)
	if ctx.Err() == nil {
		t.Fatal("exact mandate stop omitted preflight")
	}
	p.release()
	p.release()
	a.turnMu.Lock()
	running := a.runningTurns
	a.turnMu.Unlock()
	if running != 0 {
		t.Fatal("failed preparation leaked/double-released count", running)
	}
	release, err := service.AcquireUpdate()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, _, err = a.beginWorkMandatePreparation(context.Background(), authority); !errors.Is(err, ErrUpdateInProgress) {
		t.Fatal("preparation crossed acquired update", err)
	}
}

func TestWorkMandateSourceCommitFailureDoesNotRunOrConvertUserActor(t *testing.T) {
	f, _, _, authority := workMandateSourceFixture(t)
	runner := recoveryRunnerForTest(t, f)
	ctx, p, err := f.m.a.beginWorkMandatePreparation(t.Context(), authority)
	if err != nil {
		t.Fatal(err)
	}
	defer p.release()
	failure := errors.New("reject atomic mandate admission")
	if _, err = f.m.a.startWorkMandateTurn(ctx, authority, "remaining work", func(*sql.Tx, chatmodel.Turn) error { return failure }); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	select {
	case run := <-runner.started:
		t.Fatal("failed admission started native execution", run.request)
	default:
	}
	var actors int
	if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM turn_actors WHERE session_id=? AND actor_kind='work_recovery'`, authority.OriginChat).Scan(&actors); err != nil || actors != 0 {
		t.Fatal("failed transaction persisted an automatic actor", actors, err)
	}
	if err := f.m.a.store.FinishTurn(f.m.origin, f.m.turn, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
}

func TestWorkMandateSourceSignedRemoteDelegationAndRevokedOwnedCleanup(t *testing.T) {
	worker := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 2), advance: make(chan struct{}, 2)}
	m, spec, item := remoteWorkSetup(t, worker, agentWorkCheckRequirement{ID: "check", Description: "Inspect exact output", Sources: []string{"human_confirmed"}})
	testAgent(t, m.a.store)
	token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	m.identity = identity
	f := workHumanFixture{m: m, token: token}
	var parentItem agentWorkItem
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_item", map[string]any{"work_id": spec.WorkID, "spec_revision": spec.Revision, "deliverable": "Coordinate the approved remote work", "required": true, "agent": "codex"}).data(t), &parentItem); err != nil {
		t.Fatal(err)
	}
	remoteWorkCall(t, m.a, m.config, "bind_parent", parentItem.agentWorkAssignmentRef).data(t)
	details := recoveryDetailsForTest(t, f, spec.WorkID, spec.Revision)
	if details.AutoRecovery == nil || !details.AutoRecovery.CanAuthorize {
		t.Fatal("bound remote work is not authorizable", details.AutoRecovery, details.Spec)
	}
	response := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, details))
	mandate := readWorkMandateForTest(t, f, response.Mandate.ID)
	finishRecoveryParentForTest(t, f)
	authority := workMandateAuthority{mandate.ID, mandate.Version, chatmodel.NewID(), mandate.UserID, mandate.OriginChat, mandate.WorkID, mandate.SpecRevision}
	if err := execInTransaction(m.a.store.db, func(tx *sql.Tx) error {
		event := agentWorkMandateEvent{ID: chatmodel.NewID(), MandateID: mandate.ID, Version: mandate.Version, SourceTurn: mandate.SourceTurn, Cause: "backend_interrupted", State: "claimed"}
		if err := writeWorkMandateEvent(t.Context(), tx, event); err != nil {
			return err
		}
		return writeWorkMandateAttempt(t.Context(), tx, agentWorkMandateAttempt{ID: authority.AttemptID, EventID: event.ID, MandateID: mandate.ID, Version: mandate.Version, SourceTurn: mandate.SourceTurn, State: "preparing", StartedAt: workRecoveryNow()})
	}); err != nil {
		t.Fatal(err)
	}
	root := recoveryRunnerForTest(t, f)
	ctx, p, err := m.a.beginWorkMandatePreparation(t.Context(), authority)
	if err != nil {
		t.Fatal(err)
	}
	defer p.release()
	turn, err := m.a.startWorkMandateTurn(ctx, authority, "Complete only the approved remote item", commitWorkMandateSourceForTest(t, f, mandate, authority))
	if err != nil {
		t.Fatal(err)
	}
	started := waitRecoveryRun(t, root)
	m.config, m.turn = started.request.MCP, turn.ID
	var child agent.AgentRequest
	dial := m.a.federationDial
	m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		answer, err := dial(ctx, peer, body)
		var wire federationMessage
		if err != nil || json.Unmarshal(body, &wire) != nil || wire.Agent == nil || wire.Agent.WorkShare == nil {
			return answer, err
		}
		var bound int
		if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_delegation_executions WHERE origin_turn=?`, turn.ID).Scan(&bound); err != nil || bound != 0 {
			t.Fatal("early child read was not before the source journal", bound, err)
		}
		select {
		case child = <-worker.started:
		case <-time.After(5 * time.Second):
			t.Fatal("signed remote worker never started")
		}
		if out := remoteWorkCall(t, m.b, child.MCP, "get_spec", map[string]any{}); out.Result.IsError {
			t.Fatal("mandate early child read rejected before source receipt", out.Result.Content[0].Text)
		}
		return answer, err
	}
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", remoteWorkArgs(m, item), allowFederationCodeMode).data(t), &task); err != nil || task.TurnID == "" {
		t.Fatal("signed mandate delegation failed", task, err)
	}
	m.a.federationDial = dial
	if child.MCP == nil {
		t.Fatal("signed remote worker lost task source")
	}
	var stored remoteAgentTask
	var body string
	if err := m.b.store.db.QueryRow(`SELECT body FROM federation_agent_tasks WHERE id=?`, task.ID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(body), &stored); err != nil || !federationSecret(stored.CleanupRef) || stored.TurnID != task.TurnID {
		t.Fatal("no exact durable cleanup receipt", stored, err)
	}
	var targetLogins int
	if err := m.b.store.db.QueryRow(`SELECT COUNT(*) FROM auth_sessions auth JOIN federation_users f ON f.user_id=auth.user_id`).Scan(&targetLogins); err != nil || targetLogins != 0 {
		t.Fatal("mandate source forged a destination login", targetLogins, err)
	}
	childGrant := delegationTestGrant(m.b, child.MCP)
	if childGrant.messageTask == nil || childGrant.messageTask.sourceRef == "" {
		t.Fatal("remote child lost its typed source reference")
	}
	ref := childGrant.messageTask.sourceRef
	if _, err := m.a.store.db.Exec(`UPDATE federation_sources SET notified=-1 WHERE ref=?`, ref); err != nil {
		t.Fatal(err)
	}
	m.a.federationMaintain(t.Context())
	var activeRef bool
	if err := m.a.store.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM federation_sources WHERE ref=? AND revoked=0)`, ref).Scan(&activeRef); err != nil || !activeRef {
		t.Fatal("maintenance mistook a legitimate mandate for a logged-out source", activeRef, err)
	}
	if out := remoteWorkCall(t, m.b, child.MCP, "get_spec", map[string]any{}); out.Result.IsError {
		t.Fatal("legitimate remote child source rejected after maintenance", string(out.Result.Content[0].Text))
	}
	key, err := m.a.store.federationKey()
	if err != nil {
		t.Fatal(err)
	}
	incoming, err := federationPeer(m.b.store.db, key.ID())
	if err != nil {
		t.Fatal(err)
	}
	t.Run("replacement_control_is_not_cancelled", func(t *testing.T) {
		replacementContext, cancel := context.WithCancel(t.Context())
		defer cancel()
		m.b.turnMu.Lock()
		original := m.b.activeTurns[stored.Conversation]
		m.b.activeTurns[stored.Conversation] = &turnControl{id: chatmodel.NewID(), cancel: cancel}
		m.b.turnMu.Unlock()
		defer func() {
			m.b.turnMu.Lock()
			m.b.activeTurns[stored.Conversation] = original
			m.b.turnMu.Unlock()
		}()
		request := federationAgentPayload{Operation: federationWorkMandateCleanup, OriginChat: m.origin, TaskID: stored.ID, ExpectedTurnID: stored.TurnID, Text: "cancel"}
		if _, err := m.b.receiveWorkMandateCleanup(t.Context(), incoming, stored.CleanupRef, request); !errors.Is(err, errDelegationExecutionChanged) || replacementContext.Err() != nil {
			t.Fatal("exact owned cleanup canceled a replacement control", err, replacementContext.Err())
		}
	})
	t.Run("terminal_body_does_not_prove_retiring_exit", func(t *testing.T) {
		terminal := stored
		terminal.Status = "stopped"
		if _, err := m.b.store.db.Exec(`UPDATE federation_agent_tasks SET body=? WHERE id=?`, string(mustJSON(t, terminal)), stored.ID); err != nil {
			t.Fatal(err)
		}
		m.b.turnMu.Lock()
		original := m.b.activeTurns[stored.Conversation]
		delete(m.b.activeTurns, stored.Conversation)
		if m.b.retiringTurns == nil {
			m.b.retiringTurns = map[string]map[*turnControl]struct{}{}
		}
		m.b.retiringTurns[stored.Conversation] = map[*turnControl]struct{}{original: {}}
		m.b.turnMu.Unlock()
		defer func() {
			m.b.turnMu.Lock()
			delete(m.b.retiringTurns, stored.Conversation)
			m.b.activeTurns[stored.Conversation] = original
			m.b.turnMu.Unlock()
			if _, err := m.b.store.db.Exec(`UPDATE federation_agent_tasks SET body=? WHERE id=?`, body, stored.ID); err != nil {
				t.Error(err)
			}
		}()
		request := federationAgentPayload{Operation: federationWorkMandateCleanup, OriginChat: m.origin, TaskID: stored.ID, ExpectedTurnID: stored.TurnID, Text: "task"}
		answer, err := m.b.receiveWorkMandateCleanup(t.Context(), incoming, stored.CleanupRef, request)
		if err != nil || answer.ExecutionQuiescent {
			t.Fatal("retiring native execution was reported stopped", err, answer)
		}
		request.ExpectedTurnID = chatmodel.NewID()
		if _, err := m.b.receiveWorkMandateCleanup(t.Context(), incoming, stored.CleanupRef, request); err == nil {
			t.Fatal("receipt accepted another turn")
		}
	})
	// Revoke using the real protected user endpoint. Cleanup must still operate
	// through its admission receipt, not the now-revoked source or source cookie.
	workMandateHTTPResultForTest(t, f, workMandateRevokeInputForTest(f, spec.WorkID, response.Mandate))
	m.a.turnMu.Lock()
	control := m.a.activeTurns[m.origin]
	m.a.turnMu.Unlock()
	if control != nil {
		select {
		case <-control.done:
		case <-time.After(5 * time.Second):
			t.Fatal("revoked root failed to finish owned cleanup")
		}
	}
	var stopState string
	if err := m.a.store.db.QueryRow(`SELECT stop_state FROM agent_delegation_executions WHERE origin_chat=? AND origin_turn=? AND peer_id=? AND task_id=? AND turn_id=?`, m.origin, turn.ID, m.peer, task.ID, task.TurnID).Scan(&stopState); err != nil || stopState != "confirmed" {
		t.Fatal("revoked mandate did not retain cleanup-only authority", stopState, err)
	}
	var cleanupBody string
	if err := m.b.store.db.QueryRow(`SELECT body FROM federation_agent_tasks WHERE id=?`, task.ID).Scan(&cleanupBody); err != nil {
		t.Fatal(err)
	}
	var stopped remoteAgentTask
	if err := json.Unmarshal([]byte(cleanupBody), &stopped); err != nil || stopped.Status != "stopped" {
		t.Fatal("owned remote task was not stopped", stopped, err)
	}
	m.b.setWorkMandateTaskStopCause(&stopped)
	if stopped.StopCause != "parent_cleanup" {
		t.Fatal("cleanup was mislabeled as a user stop", stopped.StopCause)
	}
}

func TestWorkMandateSourceLocalDelegationAndRevokedOwnedCleanup(t *testing.T) {
	f, item, mandate, authority := workMandateSourceFixture(t, true)
	runner := recoveryRunnerForTest(t, f)
	ctx, preparation, err := f.m.a.beginWorkMandatePreparation(t.Context(), authority)
	if err != nil {
		t.Fatal(err)
	}
	defer preparation.release()
	turn, err := f.m.a.startWorkMandateTurn(ctx, authority, "Complete the approved local item", commitWorkMandateSourceForTest(t, f, mandate, authority))
	if err != nil {
		t.Fatal(err)
	}
	started := waitRecoveryRun(t, runner)
	f.m.config, f.m.turn = started.request.MCP, turn.ID
	var task remoteAgentMCPTask
	args := map[string]any{"server": localAgentServer, "project": item.Project, "agent": "codex", "message": "Inspect only this required item", "request_id": chatmodel.NewID(), "work": item.agentWorkAssignmentRef}
	if err := json.Unmarshal(f.m.execute(t, "delegate", args, allowFederationCodeMode).data(t), &task); err != nil || task.TurnID == "" {
		t.Fatal("local mandate delegation failed", task, err)
	}
	child := waitRecoveryRun(t, runner)
	if out := remoteWorkCall(t, f.m.a, child.request.MCP, "get_spec", map[string]any{}); out.Result.IsError {
		t.Fatal("local child source rejected without a login", out.Result.Content[0].Text)
	}
	f.m.a.turnMu.Lock()
	control := f.m.a.activeTurns[f.m.origin]
	f.m.a.turnMu.Unlock()
	workMandateHTTPResultForTest(t, f, workMandateRevokeInputForTest(f, mandate.WorkID, mandate.summary()))
	select {
	case <-control.done:
	case <-time.After(5 * time.Second):
		t.Fatal("revoked local root failed to finish exact owned cleanup")
	}
	var stop string
	if err := f.m.a.store.db.QueryRow(`SELECT stop_state FROM agent_delegation_executions WHERE origin_chat=? AND origin_turn=? AND peer_id='local' AND task_id=? AND turn_id=?`, f.m.origin, turn.ID, task.ID, task.TurnID).Scan(&stop); err != nil || stop != "confirmed" {
		t.Fatal("local cleanup did not survive mandate revocation", stop, err)
	}
}

func TestWorkMandateSourceNativeApprovalRejectsExpiredGenerationAndCancellation(t *testing.T) {
	for _, change := range []string{"generation", "revoke", "cancel"} {
		t.Run(change, func(t *testing.T) {
			f, _, mandate, authority := workMandateSourceFixture(t)
			runner := recoveryRunnerForTest(t, f)
			ctx, preparation, err := f.m.a.beginWorkMandatePreparation(t.Context(), authority)
			if err != nil {
				t.Fatal(err)
			}
			defer preparation.release()
			turn, err := f.m.a.startWorkMandateTurn(ctx, authority, "Remain within the approved scope", commitWorkMandateSourceForTest(t, f, mandate, authority))
			if err != nil {
				t.Fatal(err)
			}
			started := waitRecoveryRun(t, runner)
			approvalContext, cancel := context.WithCancel(started.ctx)
			result := make(chan error, 1)
			done := make(chan struct{})
			go func() {
				defer close(done)
				response, err := f.m.a.requestScopedApproval(approvalContext, f.m.origin, turn.ID, authority.UserID, chatmodel.ApprovalRequest{Kind: "permission", Title: "Native write needs an actual human"})
				if err == nil && response.Allow {
					err = errors.New("invalid native authorization was consumed")
				}
				result <- err
			}()
			defer func() { cancel(); <-done }()
			timer := time.NewTimer(5 * time.Second)
			defer timer.Stop()
			tick := time.NewTicker(5 * time.Millisecond)
			defer tick.Stop()
			var pending *pendingApproval
		wait:
			for {
				select {
				case <-tick.C:
					f.m.a.liveMu.Lock()
					if current := f.m.a.live[f.m.origin]; current.PendingApproval != nil {
						pending = f.m.a.approvals[current.PendingApproval.ID]
					}
					f.m.a.liveMu.Unlock()
					if pending != nil {
						break wait
					}
				case err := <-result:
					t.Fatal("native approval did not remain pending", err)
				case <-timer.C:
					t.Fatal("native approval never became visible")
				}
			}
			if change == "generation" {
				_, err = f.m.a.store.db.Exec(`UPDATE agent_work_mandates SET version=version+1,body=json_set(body,'$.version',version+1) WHERE mandate_id=?`, mandate.ID)
				if err != nil {
					t.Fatal(err)
				}
			} else if change == "revoke" {
				workMandateHTTPResultForTest(t, f, workMandateRevokeInputForTest(f, mandate.WorkID, mandate.summary()))
			} else {
				cancel()
			}
			chat, _ := f.m.a.store.getSession(f.m.origin)
			status, err := f.m.a.resolveChatApproval(chat, authority.UserID, approvalInput{ID: pending.request.ID, TurnID: turn.ID, Allow: true})
			if status != http.StatusConflict || err == nil {
				t.Fatal("native approval consumed stale authority", status, err)
			}
			f.m.a.liveMu.Lock()
			decided := pending.decided
			f.m.a.liveMu.Unlock()
			if decided {
				t.Fatal("stale native approval was marked decided")
			}
			cancel()
			select {
			case err := <-result:
				if err == nil {
					t.Fatal("native approval returned without invalid-source error")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("native approval survived cancellation")
			}
		})
	}
}

func TestWorkMandateSourceExecutionDeadlineRecordsBudgetStop(t *testing.T) {
	f, _, mandate, authority := workMandateSourceFixture(t)
	runner := recoveryRunnerForTest(t, f)
	ctx, preparation, err := f.m.a.beginWorkMandatePreparation(t.Context(), authority)
	if err != nil {
		t.Fatal(err)
	}
	defer preparation.release()
	notifications := (&Service{Store: f.m.a.store}).SubscribeDesktopNotifications()
	defer notifications.Close()
	budget, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, workMandateExecutionContextKey{}, budget)
	turn, err := f.m.a.startWorkMandateTurn(ctx, authority, "Only finite authorized work", commitWorkMandateSourceForTest(t, f, mandate, authority))
	if err != nil {
		t.Fatal(err)
	}
	started := waitRecoveryRun(t, runner)
	if err := f.m.a.workMandateExecutionStop(started.ctx, f.m.origin, turn.ID); err != nil {
		t.Fatal("live host context was treated as a provider timeout", err)
	}
	f.m.a.turnMu.Lock()
	control := f.m.a.activeTurns[f.m.origin]
	f.m.a.turnMu.Unlock()
	select {
	case <-control.done:
	case <-time.After(6 * time.Second):
		t.Fatal("execution budget did not stop the exact root")
	}
checkNotifications:
	for {
		select {
		case event := <-notifications.Events():
			if event.job.turnID == turn.ID && (event.job.kind == "completed" || event.job.kind == "failed") {
				t.Fatal("automatic attempt sent a duplicate ordinary result push", event.job.kind)
			}
		default:
			break checkNotifications
		}
	}
	var cause string
	if err := f.m.a.store.db.QueryRow(`SELECT cause FROM agent_work_mandate_interruptions WHERE origin_chat=? AND turn_id=?`, f.m.origin, turn.ID).Scan(&cause); err != nil || cause != "budget_stop" {
		t.Fatal("execution deadline lost its persistent budget cause", cause, err)
	}
	var pending int
	if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_mandate_events WHERE mandate_id=? AND source_turn=? AND state='pending'`, mandate.ID, turn.ID).Scan(&pending); err != nil || pending != 0 {
		t.Fatal("budget stop scheduled automatic recovery", pending, err)
	}
}

func TestWorkMandateSourceHumanSteerRevokesAndStartsSeparateUserTurn(t *testing.T) {
	f, _, mandate, authority := workMandateSourceFixture(t)
	runner := recoveryRunnerForTest(t, f)
	ctx, preparation, err := f.m.a.beginWorkMandatePreparation(t.Context(), authority)
	if err != nil {
		t.Fatal(err)
	}
	defer preparation.release()
	turn, err := f.m.a.startWorkMandateTurn(ctx, authority, "Approved finite scope", commitWorkMandateSourceForTest(t, f, mandate, authority))
	if err != nil {
		t.Fatal(err)
	}
	started := waitRecoveryRun(t, runner)
	chat, _ := f.m.a.store.getSession(f.m.origin)
	humanText := "Human takes over with an unrelated task"
	delivered, err := f.m.a.deliverWhileRunning(t.Context(), chat, messageInput{Message: humanText, Delivery: "steer", userID: authority.UserID, agentIdentity: &f.m.identity}, chatmodel.CodexOptions{})
	if err != nil || !delivered || started.ctx.Err() == nil {
		t.Fatal("human steer did not revoke and cancel automatic ownership", delivered, err, started.ctx.Err())
	}
	ordinary := waitRecoveryRun(t, runner)
	if ordinary.request.Prompt != humanText {
		t.Fatal("human input did not start a separate turn", ordinary.request.Prompt)
	}
	if _, ok := ordinary.ctx.Value(workMandateSourceKey{}).(workMandateSource); ok {
		t.Fatal("human takeover inherited automatic authority")
	}
	latest := readWorkMandateForTest(t, f, mandate.ID)
	if latest.State != "revoked" || latest.Version != mandate.Version+1 || latest.Reason != "human_takeover" {
		t.Fatal("human takeover was not durable", latest)
	}
	var kind string
	if err := f.m.a.store.db.QueryRow(`SELECT actor_kind FROM turn_actors WHERE session_id=? AND turn_id<>? ORDER BY started_at DESC,turn_id DESC LIMIT 1`, f.m.origin, turn.ID).Scan(&kind); err != nil || kind != "user" {
		t.Fatal("takeover promoted a human actor to automated", kind, err)
	}
	if _, err := f.m.a.withWorkMandateOperation(t.Context(), authority, func(*sql.Tx, agentMCPGrant) (any, error) { return true, nil }); err == nil {
		t.Fatal("old event revived revoked background scope")
	}
}
