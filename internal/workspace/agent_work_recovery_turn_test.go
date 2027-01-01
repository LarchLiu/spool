package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

type recoveryTurnRun struct {
	request agent.AgentRequest
	ctx     context.Context
}

type recoveryTurnRunner struct {
	fakeRunner
	started chan recoveryTurnRun
	release chan struct{}
	reaping chan struct{}
	reap    chan struct{}
	cleanup func() error
}

func (r *recoveryTurnRunner) StopAndWait(context.Context, string) error {
	if r.cleanup != nil {
		return r.cleanup()
	}
	return nil
}

func (r *recoveryTurnRunner) Run(ctx context.Context, request agent.AgentRequest, _ func(agent.AgentEvent) error) (agent.AgentResult, error) {
	r.started <- recoveryTurnRun{request: request, ctx: ctx}
	select {
	case <-r.release:
		return agent.AgentResult{SessionID: "recovery-native-" + request.TurnID, Text: "完成获准的剩余项"}, nil
	case <-ctx.Done():
		if r.reaping != nil && request.Prompt == "旧执行" {
			close(r.reaping)
			<-r.reap
		}
		return agent.AgentResult{}, ctx.Err()
	}
}

func newRecoveryTurnFixture(t *testing.T, runner agent.AgentRunner) (*App, authIdentity, chatmodel.Session) {
	t.Helper()
	s := testStore(t)
	owner := testUser(t, s, "recovery-owner")
	project := testProject(t, s, owner)
	chat, err := s.CreateChat(owner.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	testAgent(t, s)
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	_, identity, err := s.login(owner.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	return a, identity, chat
}

func waitRecoveryRun(t *testing.T, runner *recoveryTurnRunner) recoveryTurnRun {
	t.Helper()
	select {
	case started := <-runner.started:
		return started
	case <-time.After(5 * time.Second):
		t.Fatal("新用户回合未开始")
		return recoveryTurnRun{}
	}
}

func TestWorkRecoveryUserTurnFreshIdentityAndAtomicAdmission(t *testing.T) {
	runner := &recoveryTurnRunner{started: make(chan recoveryTurnRun, 1), release: make(chan struct{})}
	a, owner, chat := newRecoveryTurnFixture(t, runner)
	// 当前合法协作者发起，而不是重用原聊天所有者或旧回合身份。
	actor := testUser(t, a.store, "recovery-actor")
	if _, err := a.store.db.Exec(`INSERT INTO project_members(project_id,user_id) VALUES(?,?)`, chat.ProjectID, actor.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.db.Exec(`INSERT INTO chat_collaborators(session_id,user_id) VALUES(?,?)`, chat.ID, actor.ID); err != nil {
		t.Fatal(err)
	}
	_, identity, err := a.store.login(actor.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	old, err := a.store.beginTurnBy(chat.ID, "旧输入", chat.Backend, "", nil, owner.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.store.FinishTurn(chat.ID, old.ID, agent.AgentResult{SessionID: "expired-native"}, context.Canceled, chatmodel.StatusStopped); err != nil {
		t.Fatal(err)
	}
	if err := a.store.SetNativeSessionPath(chat.ID, "expired-native", filepath.Join(t.TempDir(), "missing-history.jsonl")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	turn, err := a.startWorkRecoveryUserTurn(ctx, identity, chat.ID, "继续获准的剩余工作", func(tx *sql.Tx, turn chatmodel.Turn) error {
		var actor, native string
		var status chatmodel.SessionStatus
		if err := tx.QueryRow(`SELECT a.user_id,a.native_session_id,s.status FROM turn_actors a JOIN sessions s ON s.id=a.session_id WHERE a.session_id=? AND a.turn_id=?`, chat.ID, turn.ID).Scan(&actor, &native, &status); err != nil {
			return err
		}
		if actor != identity.User.ID || native != "" || status != chatmodel.StatusRunning {
			return errors.New("新身份与空原生来源没有原子准入")
		}
		_, err := tx.Exec(`UPDATE sessions SET title='已绑定恢复范围' WHERE id=?`, chat.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	started := waitRecoveryRun(t, runner)
	cancel()
	if turn.ID == old.ID || turn.UserID != identity.User.ID || turn.Prompt != "继续获准的剩余工作" ||
		started.request.NativeSessionID != "" || started.request.NativeSessionPath != "" || !started.request.FreshSession || started.ctx.Err() != nil {
		t.Fatal("没有创建独立合法用户回合", turn, started.request, started.ctx.Err())
	}
	current, _ := started.ctx.Value(agentIdentityKey{}).(authIdentity)
	if current.User.ID != identity.User.ID || current.TokenHash != identity.TokenHash || started.request.MCP == nil {
		t.Fatal("新回合未走真实身份及当前 Code Mode 授权")
	}
	latest, _ := a.store.getSession(chat.ID)
	if latest.Title != "已绑定恢复范围" {
		t.Fatal("恢复绑定未与新回合同事务提交")
	}
	close(runner.release)
}

func TestWorkRecoveryUserTurnRetainsCurrentSelectionAndPlanningPolicy(t *testing.T) {
	runner := &recoveryTurnRunner{started: make(chan recoveryTurnRun, 1), release: make(chan struct{})}
	a, identity, chat := newRecoveryTurnFixture(t, runner)
	if _, err := a.store.db.Exec(`UPDATE sessions SET backend=?,model='other-model',reasoning_effort='high',permission_mode='plan' WHERE id=?`, chatmodel.BackendClaude, chat.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.store.saveAgent(AgentInfo{Backend: chatmodel.BackendClaude, Enabled: true, Installed: true, Catalog: fixtureCatalog()}); err != nil {
		t.Fatal(err)
	}
	turn, err := a.startWorkRecoveryUserTurn(t.Context(), identity, chat.ID, "继续获准工作", func(*sql.Tx, chatmodel.Turn) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	started := waitRecoveryRun(t, runner)
	if turn.RequestedModel != "other-model" || turn.ReasoningEffort != "high" || turn.PermissionMode != "plan" || started.request.Model != "other-model" || started.request.PermissionMode != "plan" || started.request.MCP == nil {
		t.Fatal("新回合丢失当前模型或规划限制", turn, started.request)
	}
	a.agentMCP.mu.Lock()
	grant := *a.agentMCP.grants[tokenHash(started.request.MCP.Token)]
	a.agentMCP.mu.Unlock()
	if !grant.plan || a.agentMCP.writesAllowed(grant) || len(grant.workDelegations) != 0 || len(grant.attentionShares) != 0 {
		t.Fatal("恢复扩大了规划权限或复活旧授权")
	}
	close(runner.release)
}

func TestWorkRecoveryUserTurnCommitFailureDoesNotExecute(t *testing.T) {
	runner := &recoveryTurnRunner{started: make(chan recoveryTurnRun, 1), release: make(chan struct{})}
	a, identity, chat := newRecoveryTurnFixture(t, runner)
	if err := a.store.SetNativeSessionPath(chat.ID, "expired-native", filepath.Join(t.TempDir(), "missing.jsonl")); err != nil {
		t.Fatal(err)
	}
	denied := errors.New("生命周期 CAS 已变化")
	turn, err := a.startWorkRecoveryUserTurn(t.Context(), identity, chat.ID, "继续工作", func(tx *sql.Tx, turn chatmodel.Turn) error {
		if _, err := tx.Exec(`UPDATE sessions SET title='不应提交' WHERE id=?`, chat.ID); err != nil {
			return err
		}
		return denied
	})
	if !errors.Is(err, denied) || turn.ID != "" {
		t.Fatal(turn, err)
	}
	latest, _ := a.store.getSession(chat.ID)
	var actors int
	if err := a.store.db.QueryRow(`SELECT COUNT(*) FROM turn_actors WHERE session_id=?`, chat.ID).Scan(&actors); err != nil {
		t.Fatal(err)
	}
	if latest.Status != chat.Status || latest.Title != chat.Title || latest.NativeSessionID != "expired-native" || actors != 0 {
		t.Fatal("失败准入没有回滚新回合与原生来源", latest, actors)
	}
	select {
	case <-runner.started:
		t.Fatal("commit 失败仍执行 provider")
	default:
	}
}

func TestWorkRecoveryUserTurnRejectsStoppedButReapingParent(t *testing.T) {
	runner := &recoveryTurnRunner{started: make(chan recoveryTurnRun, 2), release: make(chan struct{}), reaping: make(chan struct{}), reap: make(chan struct{})}
	a, identity, chat := newRecoveryTurnFixture(t, runner)
	t.Cleanup(func() {
		for _, gate := range []chan struct{}{runner.release, runner.reap} {
			select {
			case <-gate:
			default:
				close(gate)
			}
		}
	})
	if err := a.startTurnWithInput(chat, messageInput{Message: "旧执行", userID: identity.User.ID, agentIdentity: &identity}, chatmodel.CodexOptions{}); err != nil {
		t.Fatal(err)
	}
	started := waitRecoveryRun(t, runner)
	a.turnMu.Lock()
	control := a.activeTurns[chat.ID]
	a.turnMu.Unlock()
	if _, err := a.stopTurn(chat, started.request.TurnID, identity.User.ID); err != nil {
		t.Fatal(err)
	}
	control.cancel()
	select {
	case <-runner.reaping:
	case <-time.After(5 * time.Second):
		t.Fatal("旧执行未进入回收阶段")
	}
	called := false
	_, err := a.startWorkRecoveryUserTurn(t.Context(), identity, chat.ID, "继续工作", func(*sql.Tx, chatmodel.Turn) error { called = true; return nil })
	if err == nil || called {
		t.Fatal("stopped 被当作进程退出证明")
	}
	// 普通聊天仍允许后续输入；其结束也不能隐藏被覆盖的旧回收控制。
	if err := a.startTurnWithInput(chat, messageInput{Message: "后续普通回合", userID: identity.User.ID, agentIdentity: &identity}, chatmodel.CodexOptions{}); err != nil {
		t.Fatal(err)
	}
	waitRecoveryRun(t, runner)
	a.turnMu.Lock()
	newer := a.activeTurns[chat.ID]
	a.turnMu.Unlock()
	close(runner.release)
	select {
	case <-newer.done:
	case <-time.After(5 * time.Second):
		t.Fatal("后续普通回合未结束")
	}
	_, err = a.startWorkRecoveryUserTurn(t.Context(), identity, chat.ID, "继续工作", func(*sql.Tx, chatmodel.Turn) error { called = true; return nil })
	if err == nil || called {
		t.Fatal("后续回合覆盖并隐藏了旧回收控制")
	}
	close(runner.reap)
	select {
	case <-control.done:
	case <-time.After(5 * time.Second):
		t.Fatal("旧执行未完成回收")
	}
	if _, err := a.startWorkRecoveryUserTurn(t.Context(), identity, chat.ID, "继续工作", func(*sql.Tx, chatmodel.Turn) error { return nil }); err != nil {
		t.Fatal(err)
	}
	waitRecoveryRun(t, runner)
}

func TestWorkRecoveryUserTurnRechecksSourceAndCleanup(t *testing.T) {
	for _, change := range []string{"logout", "membership", "backend", "model", "effort", "permission", "native", "cleanup", "new_turn"} {
		t.Run(change, func(t *testing.T) {
			runner := &recoveryTurnRunner{started: make(chan recoveryTurnRun, 1), release: make(chan struct{})}
			a, identity, chat := newRecoveryTurnFixture(t, runner)
			runner.cleanup = func() error {
				var err error
				switch change {
				case "logout":
					err = a.store.logout(identity.TokenHash)
				case "membership":
					_, err = a.store.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, chat.ProjectID, identity.User.ID)
				case "backend":
					_, err = a.store.db.Exec(`UPDATE sessions SET backend=? WHERE id=?`, chatmodel.BackendClaude, chat.ID)
				case "model":
					_, err = a.store.db.Exec(`UPDATE sessions SET model='other-model' WHERE id=?`, chat.ID)
				case "effort":
					_, err = a.store.db.Exec(`UPDATE sessions SET reasoning_effort='high' WHERE id=?`, chat.ID)
				case "permission":
					_, err = a.store.db.Exec(`UPDATE sessions SET permission_mode='auto' WHERE id=?`, chat.ID)
				case "native":
					_, err = a.store.db.Exec(`UPDATE sessions SET native_session_id='changed-source' WHERE id=?`, chat.ID)
				case "cleanup":
					err = errors.New("旧连接清理未核实")
				case "new_turn":
					_, err = a.store.BeginTurn(chat.ID, "新一代普通输入")
				}
				return err
			}
			called := false
			turn, err := a.startWorkRecoveryUserTurn(t.Context(), identity, chat.ID, "继续工作", func(*sql.Tx, chatmodel.Turn) error { called = true; return nil })
			if err == nil || turn.ID != "" || called {
				t.Fatal("变化后的来源仍准入", turn, err, called)
			}
			select {
			case <-runner.started:
				t.Fatal("拒绝后仍执行 provider")
			default:
			}
		})
	}
}

func TestWorkRecoveryUserTurnConcurrentAdmissionCannotReplaceNewTurn(t *testing.T) {
	runner := &recoveryTurnRunner{started: make(chan recoveryTurnRun, 2), release: make(chan struct{})}
	a, identity, chat := newRecoveryTurnFixture(t, runner)
	var wg sync.WaitGroup
	turns := make(chan chatmodel.Turn, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			turn, err := a.startWorkRecoveryUserTurn(t.Context(), identity, chat.ID, "继续工作", func(*sql.Tx, chatmodel.Turn) error { return nil })
			if err == nil {
				turns <- turn
			}
		}()
	}
	wg.Wait()
	close(turns)
	if len(turns) != 1 {
		t.Fatal("并发准入产生多回合", len(turns))
	}
	turn := <-turns
	started := waitRecoveryRun(t, runner)
	current, ok := a.store.runtimeTurn(chat.ID)
	if !ok || current.ID != turn.ID || started.request.TurnID != turn.ID {
		t.Fatal("迟到准入覆盖了当前新回合")
	}
	close(runner.release)
}

func TestWorkRecoveryUserTurnProductionACPFreshAfterContextLoss(t *testing.T) {
	intelligentUIAgentPrivateEnvironment(t)
	fixture := agentfixture.New(t)
	profile := agent.AntigravityProfile(fixture.Binary)
	profile.Args = []string{"--spool-acp-fixture"}
	profile.Env = []string{"HOME=" + fixture.Directory, "SPOOL_TEST_ACP_FEATURES=1", "SPOOL_TEST_ACP_RESUME=1"}
	profile.RemoveEnv = []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "DEEPSEEK_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS"}
	acpRunner, err := agent.NewACPRunner(profile)
	if err != nil {
		t.Fatal(err)
	}
	runner := agent.NewRunner(agent.NewCLIRunner(), acpRunner)
	s := testStore(t)
	chat := acpStoreChat(t, s)
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	_, identity, err := s.login("acp-owner", "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetNativeSessionPath(chat.ID, "expired-native", filepath.Join(t.TempDir(), "lost-native.db")); err != nil {
		t.Fatal(err)
	}
	turn, err := a.startWorkRecoveryUserTurn(t.Context(), identity, chat.ID, "first", func(*sql.Tx, chatmodel.Turn) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	result := waitLiveTurn(t, a, chat.ID, func(current chatmodel.Turn) bool {
		return current.ID == turn.ID && current.Status != chatmodel.StatusRunning
	})
	if result.Status != chatmodel.StatusCompleted || result.UserID != identity.User.ID {
		t.Fatal("ACP 未执行新的合法用户回合", result)
	}
	if agentfixture.Count(t, fixture.Directory, "session/new") != 1 || agentfixture.Count(t, fixture.Directory, "session/load") != 0 || agentfixture.Count(t, fixture.Directory, "session/resume") != 0 || agentfixture.Count(t, fixture.Directory, "session/prompt") != 1 {
		t.Fatal("ACP 恢复投给了旧会话或重复提交")
	}
}

func TestWorkRecoveryUserTurnProductionNativeFreshAfterContextLoss(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude} {
		t.Run(string(backend), func(t *testing.T) {
			intelligentUIAgentPrivateEnvironment(t)
			t.Setenv("SPOOL_TEST_NATIVE_SESSION", "process")
			fixture := newAgentFixture(t, backend)
			native := newTestRunner(t)
			native.ConfigureBinaries(map[chatmodel.Backend]string{backend: fixture.Binary})
			runner := agent.NewRunner(native, nil)
			a, identity, chat := newRecoveryTurnFixture(t, runner)
			if _, err := a.store.db.Exec(`UPDATE sessions SET backend=? WHERE id=?`, backend, chat.ID); err != nil {
				t.Fatal(err)
			}
			if err := a.store.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true, Executable: fixture.Binary, Catalog: fixtureCatalog()}); err != nil {
				t.Fatal(err)
			}
			chat.Backend = backend
			if err := a.startTurnWithInput(chat, messageInput{Message: "first", userID: identity.User.ID, agentIdentity: &identity}, chatmodel.CodexOptions{}); err != nil {
				t.Fatal(err)
			}
			waitLiveTurn(t, a, chat.ID, func(turn chatmodel.Turn) bool { return turn.Status == chatmodel.StatusCompleted })
			a.turnMu.Lock()
			control := a.activeTurns[chat.ID]
			a.turnMu.Unlock()
			if control != nil {
				<-control.done
			}
			before, _ := a.store.getSession(chat.ID)
			// 原生记录失效，不允许调用 resume 或读取历史作为恢复上下文。
			if err := a.store.SetNativeSessionPath(chat.ID, "expired-native", filepath.Join(t.TempDir(), "lost-history.jsonl")); err != nil {
				t.Fatal(err)
			}
			turn, err := a.startWorkRecoveryUserTurn(t.Context(), identity, chat.ID, "second", func(*sql.Tx, chatmodel.Turn) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			result := waitLiveTurn(t, a, chat.ID, func(current chatmodel.Turn) bool {
				return current.ID == turn.ID && current.Status != chatmodel.StatusRunning
			})
			if result.Status != chatmodel.StatusCompleted {
				t.Fatal(result.Error)
			}
			latest, _ := a.store.getSession(chat.ID)
			if latest.NativeSessionID == "" || latest.NativeSessionID == "expired-native" || latest.NativeSessionID == before.NativeSessionID {
				t.Fatal("没有产生新的原生会话", latest.NativeSessionID, before.NativeSessionID)
			}
			if backend == chatmodel.BackendCodex && fixtureCount(t, fixture, "thread/resume") != 0 {
				t.Fatal("新用户恢复回合错误恢复了旧原生会话")
			}
		})
	}
}

func TestWorkRecoveryUserTurnRejectsBoundAntigravitySource(t *testing.T) {
	for _, timing := range []string{"before", "during_cleanup"} {
		t.Run(timing, func(t *testing.T) {
			runner := &recoveryTurnRunner{started: make(chan recoveryTurnRun, 1), release: make(chan struct{})}
			a, identity, chat := newRecoveryTurnFixture(t, runner)
			if _, err := a.store.db.Exec(`UPDATE sessions SET backend=? WHERE id=?`, chatmodel.BackendAntigravity, chat.ID); err != nil {
				t.Fatal(err)
			}
			if err := a.store.saveAgent(AgentInfo{Backend: chatmodel.BackendAntigravity, Enabled: true, Installed: true}); err != nil {
				t.Fatal(err)
			}
			bind := func() error {
				_, err := a.store.db.Exec(`INSERT INTO antigravity_native_bindings VALUES(?,'old-native','missing','private','instance','identity','format','revision')`, chat.ID)
				return err
			}
			if timing == "before" {
				if err := bind(); err != nil {
					t.Fatal(err)
				}
			} else {
				runner.cleanup = bind
			}
			called := false
			_, err := a.startWorkRecoveryUserTurn(t.Context(), identity, chat.ID, "继续工作", func(*sql.Tx, chatmodel.Turn) error { called = true; return nil })
			if err == nil || called {
				t.Fatal("导入来源被擅自解除或准入", err)
			}
			var bindings, actors int
			a.store.db.QueryRow(`SELECT COUNT(*) FROM antigravity_native_bindings WHERE chat_id=?`, chat.ID).Scan(&bindings)
			a.store.db.QueryRow(`SELECT COUNT(*) FROM turn_actors WHERE session_id=?`, chat.ID).Scan(&actors)
			if bindings != 1 || actors != 0 {
				t.Fatal("失败准入丢失旧来源或留下新回合", bindings, actors)
			}
			select {
			case <-runner.started:
				t.Fatal("绑定来源拒绝后仍执行 provider")
			default:
			}
		})
	}
}

func TestWorkRecoveryUserTurnTaskMessagesRequireNewRemainingExecution(t *testing.T) {
	f := newWorkDelegationFixture(t)
	_, task := f.authorize(t)
	child := f.worker(t)
	record := agentWorkRecoveryRecord{ID: chatmodel.NewID(), WorkID: f.item.WorkID, SpecRevision: 1, Version: 1, TurnID: f.m.turn, State: "running", Remaining: []agentWorkItem{f.item}}
	body, _ := json.Marshal(record)
	if _, err := f.m.a.store.db.Exec(`INSERT INTO agent_work_recovery_requests VALUES(?,?,?,?,?,?,?,?,?)`, record.ID, f.m.identity.User.ID, f.m.origin, record.WorkID, chatmodel.NewID(), "scope-fixture", f.m.turn, record.State, string(body)); err != nil {
		t.Fatal(err)
	}
	life := agentWorkLifecycle{State: "active", Version: 1, TurnVersion: 1, TurnID: f.m.turn}
	body, _ = json.Marshal(life)
	if _, err := f.m.a.store.db.Exec(`INSERT INTO agent_work_lifecycle VALUES(?,?,?,?,?,?,?)`, f.m.identity.User.ID, f.m.origin, record.WorkID, 1, life.State, life.TurnID, string(body)); err != nil {
		t.Fatal(err)
	}
	send := map[string]any{"server": "local", "task_id": task.ID, "message": "只处理已获准剩余项"}
	f.m.execute(t, "send", send, allowFederationCodeMode).data(t)
	assertTaskMessageTexts(t, childTaskMessageTool(t, child.MCP, "inbox", map[string]any{}).data(t), "只处理已获准剩余项")
	for _, change := range []string{"old_parent", "outside_remaining", "paused"} {
		switch change {
		case "old_parent":
			if _, err := f.m.a.store.db.Exec(`UPDATE agent_delegation_executions SET origin_turn=? WHERE task_id=?`, chatmodel.NewID(), task.ID); err != nil {
				t.Fatal(err)
			}
		case "outside_remaining":
			if _, err := f.m.a.store.db.Exec(`UPDATE agent_delegation_executions SET origin_turn=? WHERE task_id=?`, f.m.turn, task.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := f.m.a.store.db.Exec(`UPDATE agent_work_recovery_requests SET body=json_set(body,'$.remaining',json('[]')) WHERE recovery_id=?`, record.ID); err != nil {
				t.Fatal(err)
			}
		case "paused":
			if _, err := f.m.a.store.db.Exec(`UPDATE agent_work_lifecycle SET state='paused',body=json_set(body,'$.state','paused') WHERE work_id=?`, record.WorkID); err != nil {
				t.Fatal(err)
			}
		}
		if !f.m.execute(t, "send", send, nil).Result.IsError {
			t.Fatal("恢复接管了旧/范围外/暂停执行", change)
		}
		childTaskMessageTool(t, child.MCP, "send", map[string]any{"message": change}).data(t)
		f.m.execute(t, "inbox", map[string]any{"server": "local", "task_id": task.ID}, nil).data(t)
	}
}

func TestWorkRecoveryUserTurnReceiptTerminalAndRestart(t *testing.T) {
	for _, state := range []string{"completed", "failed", "stopped", "interrupted", "restart", "paused", "ended", "commit_rejected"} {
		t.Run(state, func(t *testing.T) {
			runner := &recoveryTurnRunner{started: make(chan recoveryTurnRun, 1), release: make(chan struct{})}
			a, identity, chat := newRecoveryTurnFixture(t, runner)
			id := chatmodel.NewID()
			turn, err := a.startWorkRecoveryUserTurn(t.Context(), identity, chat.ID, "继续工作", func(tx *sql.Tx, turn chatmodel.Turn) error {
				record := agentWorkRecoveryRecord{ID: id, WorkID: chatmodel.NewID(), SpecRevision: 1, Version: 1, TurnID: turn.ID, State: "running"}
				body, _ := json.Marshal(record)
				_, err := tx.Exec(`INSERT INTO agent_work_recovery_requests VALUES(?,?,?,?,?,?,?,?,?)`, id, identity.User.ID, chat.ID, record.WorkID, chatmodel.NewID(), "terminal-fixture", turn.ID, "running", string(body))
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			waitRecoveryRun(t, runner)
			want := "interrupted"
			switch state {
			case "restart":
				err = a.store.SetInterrupted()
			case "paused", "ended":
				want = state
				_, err = a.store.db.Exec(`UPDATE agent_work_recovery_requests SET state=?,body=json_set(body,'$.state',?) WHERE recovery_id=?`, state, state, id)
				if err == nil {
					err = a.store.FinishTurn(chat.ID, turn.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted)
				}
			case "commit_rejected":
				want = "running"
				if _, err := a.store.db.Exec(`CREATE TRIGGER reject_recovery_finish BEFORE UPDATE ON agent_work_recovery_requests WHEN NEW.state='finished' BEGIN SELECT RAISE(ABORT,'receipt commit rejected'); END`); err != nil {
					t.Fatal(err)
				}
				if err := a.store.FinishTurn(chat.ID, turn.ID, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err == nil {
					t.Fatal("收据失败仍提交回合终态")
				}
				latest, _ := a.store.getSession(chat.ID)
				if latest.Status != chatmodel.StatusRunning {
					t.Fatal("回合与收据没有原子回滚", latest.Status)
				}
			default:
				if state == "completed" {
					want = "finished"
				}
				err = a.store.FinishTurn(chat.ID, turn.ID, agent.AgentResult{}, nil, chatmodel.SessionStatus(state))
			}
			if err != nil {
				t.Fatal(err)
			}
			var actual, saved, bound string
			if err := a.store.db.QueryRow(`SELECT state,json_extract(body,'$.state'),turn_id FROM agent_work_recovery_requests WHERE recovery_id=?`, id).Scan(&actual, &saved, &bound); err != nil {
				t.Fatal(err)
			}
			if actual != want || saved != want || bound != turn.ID {
				t.Fatal("收据终态或精确绑定不一致", actual, saved, bound, want)
			}
		})
	}
}

type recoveryDSHRunner struct {
	recoveryTurnRunner
	workspaceDSHRunner
}

func (r *recoveryDSHRunner) Binary(backend chatmodel.Backend) (string, error) {
	return r.recoveryTurnRunner.Binary(backend)
}

func (r *recoveryDSHRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	return r.recoveryTurnRunner.Run(ctx, request, emit)
}

func (*recoveryDSHRunner) DSHPreflight(context.Context, agent.AgentRequest) error { return nil }

func TestWorkRecoveryUserTurnDSHSourceBindingWithoutOldSession(t *testing.T) {
	for _, change := range []string{"same_source", "missing", "changed", "deleted_during_cleanup", "changed_during_cleanup", "home_changed_during_cleanup"} {
		t.Run(change, func(t *testing.T) {
			t.Setenv("DSH_HOME", t.TempDir())
			runner := &recoveryDSHRunner{recoveryTurnRunner: recoveryTurnRunner{started: make(chan recoveryTurnRun, 1), release: make(chan struct{})}}
			runner.workspaceDSHRunner.historyErr = errors.New("旧原生 session 已失效，不得查询")
			a, identity, chat := newRecoveryTurnFixture(t, runner)
			if _, err := a.store.db.Exec(`UPDATE sessions SET backend=?,native_session_id='expired-dsh-session',native_session_path='' WHERE id=?`, chatmodel.BackendDSH, chat.ID); err != nil {
				t.Fatal(err)
			}
			if err := a.store.saveAgent(AgentInfo{Backend: chatmodel.BackendDSH, Enabled: true, Installed: true}); err != nil {
				t.Fatal(err)
			}
			if change != "missing" {
				source := a.store.dshSourceEnvironment()
				if change == "changed" {
					source = "old-home-source"
				}
				if _, err := a.store.db.Exec(`INSERT INTO dsh_chat_bindings VALUES(?,?)`, chat.ID, source); err != nil {
					t.Fatal(err)
				}
			}
			runner.cleanup = func() error {
				var err error
				switch change {
				case "deleted_during_cleanup":
					_, err = a.store.db.Exec(`DELETE FROM dsh_chat_bindings WHERE chat_id=?`, chat.ID)
				case "changed_during_cleanup":
					_, err = a.store.db.Exec(`UPDATE dsh_chat_bindings SET source='different' WHERE chat_id=?`, chat.ID)
				case "home_changed_during_cleanup":
					t.Setenv("DSH_HOME", t.TempDir())
				}
				return err
			}
			called := false
			turn, err := a.startWorkRecoveryUserTurn(t.Context(), identity, chat.ID, "继续剩余工作", func(*sql.Tx, chatmodel.Turn) error { called = true; return nil })
			if change == "same_source" {
				if err != nil || !called {
					t.Fatal("同来源的原生上下文失效被整体拒绝", err)
				}
				run := waitRecoveryRun(t, &runner.recoveryTurnRunner)
				if run.request.NativeSessionID != "" || !run.request.FreshSession || turn.ID != run.request.TurnID {
					t.Fatal("同来源未创建合法 fresh 用户回合", run.request)
				}
				close(runner.release)
			} else {
				if err == nil || called || turn.ID != "" {
					t.Fatal("未知/改变的来源仍准入", change, turn, err)
				}
				select {
				case <-runner.started:
					t.Fatal("来源拒绝后仍执行 provider")
				default:
				}
			}
			runner.dshMu.Lock()
			reads := runner.reads
			runner.dshMu.Unlock()
			if reads != 0 {
				t.Fatal("恢复查询了已失效的旧原生上下文", reads)
			}
		})
	}
}
