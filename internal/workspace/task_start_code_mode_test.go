package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"spool/internal/i18n"
	"spool/internal/model"
	"spool/internal/taskflow"
)

type taskStartCodeModeFixture struct {
	federationCodeModeFixture
	actor    User
	project  Project
	defaults taskflow.ProjectConfig
	flow     *taskflow.Store
	cookie   *http.Cookie
}

func newTaskStartCodeModeFixture(t *testing.T, reviewPolicy string) taskStartCodeModeFixture {
	t.Helper()
	return newTaskStartCodeModeFixtureForProject(t, reviewPolicy, true)
}

func newTaskStartCodeModeFixtureForProject(t *testing.T, reviewPolicy string, git bool) taskStartCodeModeFixture {
	t.Helper()
	localSessionHomes(t)
	s := testStore(t)
	actor := testUser(t, s, "task-start-actor")
	project := testProject(t, s, actor)
	if git {
		sessionFileGit(t, project.Path, "init", "--initial-branch=main")
		sessionFileGit(t, project.Path, "commit", "--allow-empty", "-m", "base")
		// Preflight uses local refs; the worker never fetches in this fixture.
		sessionFileGit(t, project.Path, "remote", "add", "origin", filepath.Join(t.TempDir(), "not-present"))
	}
	config, err := s.ConfigureProjectTasks(taskflow.ProjectConfig{
		Project: project.ID, Owner: actor.ID, Remote: "origin", Upstream: "refs/heads/main", Target: "refs/heads/main",
		ReviewPolicy: reviewPolicy, MaxReviewCycles: 5, RunTimeoutSeconds: 75,
		Checks: []taskflow.CheckCommand{{ID: "verify", Args: []string{"not-executed"}, Required: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	testAgent(t, s)
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	flow := a.taskStore()
	// Wire the real engine without serving it so queued runs stay pending.
	a.projectTasks = taskflow.NewEngine(flow, projectTaskHost{a})
	chat, err := s.CreateChat(actor.ID, project.ID, model.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	token, identity, err := s.login(actor.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.beginTurnBy(chat.ID, "Start selected board drafts", model.BackendCodex, "", nil, actor.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.seedLiveTurn(chat, turn)
	mcp, release, err := a.agentMCPGrant(t.Context(), identity, chat.ID, turn.ID)
	if err != nil || mcp == nil {
		t.Fatalf("could not grant Code Mode: %v", err)
	}
	t.Cleanup(release)
	return taskStartCodeModeFixture{
		federationCodeModeFixture: federationCodeModeFixture{
			remoteFixture: remoteFixture{a: a, identity: identity, origin: chat.ID}, config: mcp, turn: turn.ID,
		},
		actor: actor, project: project, defaults: config, flow: flow, cookie: &http.Cookie{Name: authCookie, Value: token},
	}
}

func (f taskStartCodeModeFixture) execute(t *testing.T, code string, answer func(model.ApprovalRequest)) federationCodeModeResponse {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	done := make(chan struct{})
	var response *httptest.ResponseRecorder
	go func() {
		defer close(done)
		response = f.rpc(ctx, f.config.Token, "tools/call", map[string]any{
			"name": "execute", "arguments": map[string]string{"code": code},
		})
	}()
	defer func() { cancel(); <-done }()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	answered := false
	for {
		select {
		case <-done:
			var result federationCodeModeResponse
			if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil || len(result.Error) != 0 || len(result.Result.Content) != 1 {
				t.Fatalf("invalid Code Mode response: %d %s", response.Code, response.Body.String())
			}
			if answer != nil && !answered {
				t.Fatalf("tasks.start returned before requesting approval: %s", result.Result.Content[0].Text)
			}
			return result
		case <-tick.C:
			f.a.liveMu.Lock()
			pending := f.a.live[f.origin].PendingApproval
			f.a.liveMu.Unlock()
			if pending != nil && !answered {
				if answer == nil {
					t.Fatalf("unexpected approval request: %+v", pending)
				}
				answer(*pending)
				answered = true
			}
		case <-ctx.Done():
			t.Fatalf("Code Mode invocation timed out: %v", ctx.Err())
		}
	}
}

func (f taskStartCodeModeFixture) respond(t *testing.T, pending model.ApprovalRequest, decision string, content map[string]any, cookie *http.Cookie, csrf string, want int) {
	t.Helper()
	body, err := json.Marshal(approvalInput{ID: pending.ID, TurnID: f.turn, Decision: decision, Content: content})
	if err != nil {
		t.Fatal(err)
	}
	res := apiRequest(f.a, "POST", "/api/chats/"+f.origin+"/approvals", string(body), cookie, csrf)
	if res.Code != want {
		t.Fatalf("approval response: got HTTP %d, want %d: %s", res.Code, want, res.Body.String())
	}
}

func (f taskStartCodeModeFixture) saveItem(t *testing.T, project Project, item taskflow.Item) taskflow.Item {
	t.Helper()
	item, err := f.flow.SaveItem(f.actor.ID, project.ID, item)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func (f taskStartCodeModeFixture) card(t *testing.T, project Project, title, status string) taskflow.Item {
	t.Helper()
	return f.saveItem(t, project, taskflow.Item{Title: title, Status: status, Description: "Implement " + title, Acceptance: "Verify " + title})
}

func taskStartCodeModeArgs(t *testing.T, cards ...taskflow.Item) string {
	t.Helper()
	type ref struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	refs := make([]ref, 0, len(cards))
	for _, card := range cards {
		refs = append(refs, ref{card.ID, card.Version})
	}
	body, err := json.Marshal(map[string]any{"items": refs})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func (f taskStartCodeModeFixture) start(t *testing.T, answer func(model.ApprovalRequest), cards ...taskflow.Item) federationCodeModeResponse {
	t.Helper()
	return f.execute(t, `return await api.call("tasks.start", `+taskStartCodeModeArgs(t, cards...)+`);`, answer)
}

func assertTaskStartCodeModeOptions(t *testing.T, req model.ApprovalRequest, cards ...taskflow.Item) {
	t.Helper()
	want := make(map[string]bool, len(cards))
	for _, card := range cards {
		want[card.ID] = true
	}
	for _, field := range req.Fields {
		if field.Name != "items" {
			continue
		}
		if req.Kind != "permission" || field.Type != "array" || !field.Required || field.Default != nil || field.AllowOther || len(field.Options) != len(want) {
			t.Fatalf("expected a scoped permission form with no preselected cards: %+v", req)
		}
		for _, option := range field.Options {
			if !want[option.Value] || option.Label == "" {
				t.Fatalf("unexpected or repeated card option: %+v", option)
			}
			delete(want, option.Value)
		}
		return
	}
	t.Fatalf("approval has no items field: %+v", req)
}

func assertTaskStartDetailTranslations(t *testing.T, req model.ApprovalRequest) {
	t.Helper()
	if len(req.DetailI18n) == 0 || len(req.DetailI18n) != len(strings.Split(req.Detail, "\n")) {
		t.Fatalf("missing structured approval detail: %+v", req)
	}
	for _, language := range []string{"en", "zh-CN", "ja"} {
		var lines []string
		for _, message := range req.DetailI18n {
			pairs := make([]string, 0, len(message.Args)*2)
			for key, value := range message.Args {
				pairs = append(pairs, key, value)
			}
			if text := i18n.Translate(language, message.Key, pairs...); text == message.Key || strings.ContainsAny(text, "{}") {
				t.Fatalf("approval detail not fully translated for %s: %q", language, text)
			} else {
				lines = append(lines, text)
			}
		}
		if localized := strings.Join(lines, "\n"); (language == "en") != (localized == req.Detail) {
			t.Fatalf("unexpected approval detail for %s: %q", language, localized)
		}
	}
}

type taskStartCodeModeItemResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Task   string `json:"task_id"`
	Run    string `json:"run_id"`
	Reason string `json:"reason"`
}

func taskStartCodeModeResults(t *testing.T, output federationCodeModeResponse, wantCount int) map[string]taskStartCodeModeItemResult {
	t.Helper()
	var result struct {
		Items []taskStartCodeModeItemResult `json:"items"`
	}
	if body := output.data(t); json.Unmarshal(body, &result) != nil || len(result.Items) != wantCount {
		t.Fatalf("expected %d item results: %s", wantCount, body)
	}
	items := make(map[string]taskStartCodeModeItemResult, len(result.Items))
	for _, item := range result.Items {
		if _, exists := items[item.ID]; item.ID == "" || exists {
			t.Fatalf("missing or duplicate item ID in %+v", result.Items)
		}
		items[item.ID] = item
	}
	return items
}

func assertTaskStartSkipped(t *testing.T, result map[string]taskStartCodeModeItemResult, item taskflow.Item, reason string) {
	t.Helper()
	want := taskStartCodeModeItemResult{ID: item.ID, Status: "skipped", Reason: reason}
	if got := result[item.ID]; got != want {
		t.Fatalf("%s: want %+v, got %+v", item.Title, want, got)
	}
}

func (f taskStartCodeModeFixture) assertTaskCount(t *testing.T, want int) {
	t.Helper()
	tasks, err := f.flow.Tasks(f.actor.ID, "")
	if err != nil || len(tasks) != want {
		t.Fatalf("expected %d stored tasks across projects, got %+v (%v)", want, tasks, err)
	}
}

func (f taskStartCodeModeFixture) assertQueued(t *testing.T, result taskStartCodeModeItemResult, source taskflow.Item) taskflow.Task {
	t.Helper()
	if result.ID != source.ID || result.Status != "queued" || result.Reason != "" || !model.ValidID(result.Task) || !model.ValidID(result.Run) {
		t.Fatalf("expected a queued task and run for %s: %+v", source.ID, result)
	}
	task, err := f.flow.Task(f.actor.ID, f.project.ID, result.Task)
	if err != nil || task.Project != f.project.ID || task.Owner != f.actor.ID || task.Run != result.Run || task.Status != "queued" ||
		task.Item != source.ID || task.SourceVersion != source.ContentVersion {
		t.Fatalf("queued task is not linked to the approved source revision: %+v (%v)", task, err)
	}
	spec := task.Spec
	if spec.Title != source.Title || spec.Description != source.Description || spec.Acceptance != source.Acceptance ||
		spec.Delivery != "merge_branch" || spec.Completion != "manual" || spec.ReviewPolicy != f.defaults.ReviewPolicy ||
		spec.Remote != f.defaults.Remote || spec.Upstream != f.defaults.Upstream || spec.Target != f.defaults.Target ||
		spec.MaxReviewCycles != f.defaults.MaxReviewCycles || spec.RunTimeoutSeconds != f.defaults.RunTimeoutSeconds || !reflect.DeepEqual(spec.Checks, f.defaults.Checks) {
		t.Fatalf("task did not freeze approved requirements and configured defaults: %+v", spec)
	}
	wantBots := map[string]string{"work": f.defaults.WorkBot, "merge": f.defaults.MergeBot}
	if f.defaults.ReviewPolicy == "agent" {
		wantBots["review"] = f.defaults.ReviewBot
	}
	if len(spec.StageBots) != len(wantBots) {
		t.Fatalf("unexpected task Bot snapshots: %+v", spec.StageBots)
	}
	for role, id := range wantBots {
		if bot := spec.StageBots[role]; bot.ID != id || bot.Version < 1 {
			t.Fatalf("missing frozen %s Bot: %+v", role, bot)
		}
	}
	runs, err := f.flow.Runs(f.actor.ID, f.project.ID, task.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != result.Run || runs[0].Kind != "work" || runs[0].Status != "pending" ||
		runs[0].SpecVersion != spec.Version || runs[0].Session != "" || !reflect.DeepEqual(runs[0].Bot, spec.StageBots["work"]) {
		t.Fatalf("queue did not persist an unclaimed run with the frozen spec: %+v (%v)", runs, err)
	}
	return task
}

func TestTaskStartCodeModeQueuesOnlyApprovedCurrentProjectCards(t *testing.T) {
	f := newTaskStartCodeModeFixture(t, "human")
	collaborator := testUser(t, f.a.store, "task-start-controller")
	project := f.project
	project.SharedChats = true
	project.Members = append(project.Members, collaborator.ID)
	project.MemberAccess = map[string]string{collaborator.ID: "control"}
	if _, err := f.a.store.SaveProject(project); err != nil || !f.a.store.CanControlChat(collaborator.ID, f.origin) {
		t.Fatalf("test collaborator must be able to control the shared chat: %v", err)
	}
	otherCookie, otherCSRF := loginRequest(t, f.a, collaborator.Username)
	otherProject := testProject(t, f.a.store, f.actor)
	foreign := f.card(t, otherProject, "Another project's ready card", "ready")
	draft := f.card(t, f.project, "Selected draft", "draft")
	draft.Priority = "P1"
	// Board edits may advance the item version without changing its content revision.
	draft = f.saveItem(t, f.project, draft)
	ready := f.card(t, f.project, "Selected ready card", "ready")
	unselected := f.card(t, f.project, "Leave as draft", "draft")
	stale := f.card(t, f.project, "Changed while awaiting approval", "ready")
	response := f.start(t, func(pending model.ApprovalRequest) {
		assertTaskStartCodeModeOptions(t, pending, draft, ready, unselected, stale)
		assertTaskStartDetailTranslations(t, pending)
		if len(pending.Fields) != 1 {
			t.Fatalf("human review should ask only which cards to start: %+v", pending.Fields)
		}
		f.assertTaskCount(t, 0)
		selection := map[string]any{"items": []string{draft.ID, ready.ID, stale.ID}}
		f.respond(t, pending, "allow", selection, otherCookie, otherCSRF, http.StatusForbidden)
		f.respond(t, pending, "allow", nil, f.cookie, f.identity.CSRF, http.StatusBadRequest)
		f.respond(t, pending, "allow", map[string]any{"items": []string{}}, f.cookie, f.identity.CSRF, http.StatusBadRequest)
		f.respond(t, pending, "allow", map[string]any{"items": []string{foreign.ID}}, f.cookie, f.identity.CSRF, http.StatusBadRequest)
		f.assertTaskCount(t, 0)
		changed := stale
		changed.Priority = "P2" // Change the card version while leaving the content revision intact.
		f.saveItem(t, f.project, changed)
		f.respond(t, pending, "allow", selection, f.cookie, f.identity.CSRF, http.StatusOK)
	}, draft, ready, unselected, stale, foreign)
	result := taskStartCodeModeResults(t, response, 5)
	for _, card := range []taskflow.Item{draft, ready} {
		if task := f.assertQueued(t, result[card.ID], card); task.Spec.AutoMergeBy != "" {
			t.Fatalf("human review unexpectedly enabled auto-merge: %+v", task.Spec)
		}
	}
	assertTaskStartSkipped(t, result, unselected, "not_selected")
	assertTaskStartSkipped(t, result, stale, "changed")
	assertTaskStartSkipped(t, result, foreign, "not_found")
	f.assertTaskCount(t, 2)

	replayed := taskStartCodeModeResults(t, f.start(t, nil, draft, ready), 2)
	assertTaskStartSkipped(t, replayed, draft, "already_linked")
	assertTaskStartSkipped(t, replayed, ready, "already_linked")
	f.assertTaskCount(t, 2)
	for _, card := range []taskflow.Item{draft, ready} {
		f.assertQueued(t, result[card.ID], card)
	}
}

func TestTaskStartCodeModeDenialAndIneligibleCardsDoNotQueue(t *testing.T) {
	f := newTaskStartCodeModeFixture(t, "human")
	eligible := f.card(t, f.project, "Declined card", "ready")
	denied := f.start(t, func(pending model.ApprovalRequest) {
		assertTaskStartCodeModeOptions(t, pending, eligible)
		f.respond(t, pending, "deny", nil, f.cookie, f.identity.CSRF, http.StatusOK)
	}, eligible)
	if !denied.Result.IsError {
		t.Fatal("denied batch reported success")
	}
	archived := f.saveItem(t, f.project, taskflow.Item{Title: "Archived card", Description: "Description", Acceptance: "Acceptance", Archived: true})
	noDescription := f.saveItem(t, f.project, taskflow.Item{Title: "Missing description", Description: " \n ", Acceptance: "Acceptance"})
	noAcceptance := f.saveItem(t, f.project, taskflow.Item{Title: "Missing acceptance", Description: "Description", Acceptance: " \t "})
	stale := eligible
	stale.Description = "Updated before the call"
	f.saveItem(t, f.project, stale)
	result := taskStartCodeModeResults(t, f.start(t, nil, archived, noDescription, noAcceptance, eligible), 4)
	assertTaskStartSkipped(t, result, archived, "ineligible")
	assertTaskStartSkipped(t, result, noDescription, "missing_requirements")
	assertTaskStartSkipped(t, result, noAcceptance, "missing_requirements")
	assertTaskStartSkipped(t, result, eligible, "changed")
	f.assertTaskCount(t, 0)
}

func TestTaskStartCodeModeAgentReviewRequiresExplicitAutoMerge(t *testing.T) {
	f := newTaskStartCodeModeFixture(t, "agent")
	card := f.card(t, f.project, "Agent-reviewed draft", "draft")
	response := f.start(t, func(pending model.ApprovalRequest) {
		assertTaskStartCodeModeOptions(t, pending, card)
		var autoMerge model.ApprovalField
		for _, field := range pending.Fields {
			if field.Name == "auto_merge" {
				autoMerge = field
				break
			}
		}
		if autoMerge.Type != "boolean" || !autoMerge.Required || autoMerge.Default != nil {
			t.Fatalf("auto-merge must be a required boolean without a default: %+v", pending.Fields)
		}
		content := map[string]any{"items": []string{card.ID}}
		f.respond(t, pending, "allow", content, f.cookie, f.identity.CSRF, http.StatusBadRequest)
		content["auto_merge"] = false
		f.respond(t, pending, "allow", content, f.cookie, f.identity.CSRF, http.StatusBadRequest)
		f.assertTaskCount(t, 0)
		content["auto_merge"] = true
		f.respond(t, pending, "allow", content, f.cookie, f.identity.CSRF, http.StatusOK)
	}, card)
	result := taskStartCodeModeResults(t, response, 1)
	if task := f.assertQueued(t, result[card.ID], card); task.Spec.AutoMergeBy != f.actor.ID {
		t.Fatalf("task did not record the actor's explicit automatic merge authorization: %+v", task.Spec)
	}
	f.assertTaskCount(t, 1)
}

func TestTaskStartCodeModeWorktreeOutputUsesHumanConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name string
		git  bool
	}{{"git", true}, {"non-git", false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTaskStartCodeModeFixtureForProject(t, "agent", tc.git)
			card := f.card(t, f.project, "Prepare an investigation report", "ready")
			if !tc.git {
				// Existing callers still select merge delivery and cannot queue on non-Git projects.
				if res := f.start(t, nil, card); !res.Result.IsError {
					t.Fatal("omitted delivery unexpectedly queued non-Git work")
				}
			}
			code := `const args = ` + taskStartCodeModeArgs(t, card) + `;
				args.delivery = 'worktree_output'; return await api.call('tasks.start', args);`
			mode, delivery := taskflow.WorkspaceGit, "Report or artifact in a Git worktree (no merge)"
			if !tc.git {
				mode, delivery = taskflow.WorkspaceReadOnly, "Read-only report (no file changes or merge)"
			}
			result := f.execute(t, code, func(pending model.ApprovalRequest) {
				assertTaskStartCodeModeOptions(t, pending, card)
				if len(pending.Fields) != 1 || !strings.Contains(pending.Detail, delivery) ||
					!strings.Contains(pending.Detail, "Human confirmation") || !strings.Contains(pending.Detail, "Development Bot") ||
					strings.Contains(pending.Detail, "Target branch") || strings.Contains(pending.Detail, "Review Bot") || strings.Contains(pending.Detail, "Merge Bot") ||
					strings.Contains(pending.Detail, `permissions "readOnly"`) != !tc.git {
					t.Fatalf("report approval misrepresents the delivery: %+v", pending)
				}
				assertTaskStartDetailTranslations(t, pending)
				f.assertTaskCount(t, 0)
				selection := map[string]any{"items": []string{card.ID}, "auto_merge": true}
				f.respond(t, pending, "allow", selection, f.cookie, f.identity.CSRF, http.StatusBadRequest)
				delete(selection, "auto_merge")
				f.respond(t, pending, "allow", selection, f.cookie, f.identity.CSRF, http.StatusOK)
			})
			queued := taskStartCodeModeResults(t, result, 1)[card.ID]
			task, err := f.flow.Task(f.actor.ID, f.project.ID, queued.Task)
			if err != nil || queued.Status != "queued" || task.Status != "queued" || task.Run != queued.Run || task.Item != card.ID || task.SourceVersion != card.ContentVersion {
				t.Fatalf("report task did not queue the selected card: %+v (%v)", task, err)
			}
			spec := task.Spec
			if spec.Delivery != "worktree_output" || spec.WorkspaceMode != mode || spec.Completion != "manual" || spec.ReviewPolicy != "human" || spec.AutoMergeBy != "" ||
				len(spec.StageBots) != 1 || spec.StageBots["work"].ID != f.defaults.WorkBot || spec.Description != card.Description || spec.Acceptance != card.Acceptance {
				t.Fatalf("report task did not freeze human-confirmed delivery: %+v", spec)
			}
			f.assertTaskCount(t, 1)
		})
	}
}

func TestTaskStartCodeModeRechecksLocalVisibilityInsideQueueTransaction(t *testing.T) {
	f := newTaskStartCodeModeFixture(t, "human")
	card := f.card(t, f.project, "Approved card", "ready")
	s := f.a.store
	f.a.agentMCP.mu.Lock()
	grant := *f.a.agentMCP.grants[tokenHash(f.config.Token)]
	f.a.agentMCP.mu.Unlock()
	// Change only local visibility after preflight, from inside the transaction
	// which admits the task. A preflight-only check would still queue this card.
	auth := f.a.codeModeTaskWriteAuthorization(t.Context(), grant, f.project.ID, &f.project.Path)
	check := auth.Check
	auth.Check = func(ctx context.Context, tx *sql.Tx) error {
		for _, stmt := range []struct {
			sql  string
			args []any
		}{
			{`UPDATE projects SET shared_chats=1 WHERE id=?`, []any{f.project.ID}},
			{`UPDATE project_local_sharing SET enabled=1 WHERE project_id=?`, []any{f.project.ID}},
			{`INSERT INTO local_sessions(session_id,visible,directory) VALUES(?,1,?)`, []any{f.origin, f.project.Path}},
		} {
			if _, err := tx.ExecContext(ctx, stmt.sql, stmt.args...); err != nil {
				return err
			}
		}
		if err := check(ctx, tx); err != nil {
			return fmt.Errorf("visible local chat failed the guard: %v", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE local_sessions SET visible=0 WHERE session_id=?`, f.origin); err != nil {
			return err
		}
		return check(ctx, tx)
	}
	_, err := f.flow.CreateFromPlanningItem(t.Context(), f.actor.ID, f.project.ID, taskflow.CreateTask{
		RequestID: model.NewID(), Item: card.ID, Execute: true, ConfigVersion: f.defaults.Version,
	}, card.Version, taskflow.WorkspaceGit, auth)
	if !errors.Is(err, taskflow.ErrPermission) {
		t.Fatalf("invisible local session admitted a task: %v", err)
	}
	f.assertTaskCount(t, 0)
	if !s.CanAccessChat(f.actor.ID, f.origin) {
		t.Fatal("failed queue did not roll back the transaction")
	}
}

func TestTaskStartCodeModeDoesNotQueueIfReportWorkspaceChangesDuringApproval(t *testing.T) {
	f := newTaskStartCodeModeFixtureForProject(t, "human", false)
	card := f.card(t, f.project, "Prepare a read-only report", "ready")
	code := `const args = ` + taskStartCodeModeArgs(t, card) + `; args.delivery = 'worktree_output'; return await api.call('tasks.start', args);`
	output := f.execute(t, code, func(pending model.ApprovalRequest) {
		if !strings.Contains(pending.Detail, "Read-only report") {
			t.Fatalf("expected a non-Git report approval: %s", pending.Detail)
		}
		sessionFileGit(t, f.project.Path, "init", "--initial-branch=main")
		f.respond(t, pending, "allow", map[string]any{"items": []string{card.ID}}, f.cookie, f.identity.CSRF, http.StatusOK)
	})
	assertTaskStartSkipped(t, taskStartCodeModeResults(t, output, 1), card, "changed")
	f.assertTaskCount(t, 0)
}

func TestTaskStartCodeModeRejectsInvalidBatches(t *testing.T) {
	f := newTaskStartCodeModeFixture(t, "human")
	var cards []taskflow.Item
	for i := range 6 {
		cards = append(cards, f.card(t, f.project, fmt.Sprintf("Draft %d", i+1), "draft"))
	}
	secondVersion := cards[0]
	secondVersion.Version++
	for _, tc := range []struct {
		name  string
		cards []taskflow.Item
	}{
		{"empty", nil},
		{"duplicate ID with different versions", []taskflow.Item{cards[0], secondVersion}},
		{"over limit", cards},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if response := f.start(t, nil, tc.cards...); !response.Result.IsError {
				t.Fatal("invalid batch was accepted")
			}
		})
	}
	f.assertTaskCount(t, 0)
}
