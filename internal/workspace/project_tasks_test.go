package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	"spool/internal/model"
	"spool/internal/taskflow"
)

func TestServerDefaultBotsAreSharedAndSurviveRestart(t *testing.T) {
	root := t.TempDir()
	s, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s != nil {
			s.Close()
		}
	})
	bots, err := s.ManagedBots()
	if err != nil || len(bots) != 3 {
		t.Fatalf("server must have three Bots before any project exists: %+v %v", bots, err)
	}
	byRole := map[string]taskflow.Bot{}
	for _, b := range bots {
		if !b.AllProjects || b.Version != 1 || b.Owner != taskflow.BotAdministrator || b.TimeoutSeconds != 0 || len(b.Projects) != 0 || len(b.Roles) != 1 {
			t.Fatalf("invalid server default: %+v", b)
		}
		byRole[b.Roles[0]] = b
	}
	owner := testUser(t, s, "shared-bots-owner")
	member := testUser(t, s, "shared-bots-member")
	outsider := testUser(t, s, "shared-bots-outsider")
	configure := func() taskflow.ProjectConfig {
		t.Helper()
		project := testProject(t, s, owner, member)
		c, err := s.ConfigureProjectTasks(taskflow.ProjectConfig{Project: project.ID, Owner: owner.ID, Target: "refs/heads/dev"})
		if err != nil {
			t.Fatal(err)
		}
		if c.WorkBot != byRole["work"].ID || c.ReviewBot != byRole["review"].ID || c.MergeBot != byRole["merge"].ID {
			t.Fatalf("project duplicated default Bots: %+v", c)
		}
		store := &taskflow.Store{DB: s.db, Access: s}
		available, err := store.ProjectBots(member.ID, project.ID)
		if err != nil || len(available) != 3 {
			t.Fatalf("shared defaults missing from project selection: %+v %v", available, err)
		}
		for _, b := range available {
			if b.Prompt != "" {
				t.Fatal("global use disclosed restricted Prompt")
			}
		}
		if _, err = store.ProjectBots(outsider.ID, project.ID); err != taskflow.ErrNotFound {
			t.Fatalf("global Bot granted project access: %v", err)
		}
		return c
	}
	first, second := configure(), configure()
	if first.Project == second.Project {
		t.Fatal("expected independent projects")
	}
	work := byRole["work"]
	work.Name, work.Prompt = "Shared developer", "Updated server instructions"
	work, err = s.SaveManagedBot(work, false)
	if err != nil || work.Version != 2 || work.ID != first.WorkBot {
		t.Fatalf("default edit must retain identity: %+v %v", work, err)
	}
	store := &taskflow.Store{DB: s.db, Access: s}
	for _, c := range []taskflow.ProjectConfig{first, second} {
		resolution, err := store.ResolveBots(member.ID, c.Project, taskflow.ExecutionOptions{Delivery: "worktree_output", ReviewPolicy: "human"})
		if err != nil || resolution.Bots["work"].ID != work.ID || resolution.Bots["work"].Version != 2 {
			t.Fatalf("project did not resolve shared edit: %+v %v", resolution, err)
		}
	}
	frozen, err := store.Create(member.ID, first.Project, taskflow.CreateTask{RequestID: model.NewID(), Title: "Keep shared Bot snapshot", Delivery: "worktree_output"})
	if err != nil {
		t.Fatal(err)
	}
	work.Prompt, work.Disabled = "Changed after task acceptance", true
	work, err = s.SaveManagedBot(work, false)
	if err != nil {
		t.Fatal(err)
	}
	review := byRole["review"]
	review.Deleted = true
	if _, err = s.SaveManagedBot(review, false); err != nil {
		t.Fatal(err)
	}
	merge := byRole["merge"]
	merge.Archived = true
	if _, err = s.SaveManagedBot(merge, false); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	bots, err = s.ManagedBots()
	if err != nil || len(bots) != 2 {
		t.Fatalf("restart recreated deleted default or duplicated Bots: %+v %v", bots, err)
	}
	for _, b := range bots {
		if b.ID == work.ID && (!b.Disabled || b.Version != 3 || b.Prompt != work.Prompt || b.Name != work.Name) || b.ID == merge.ID && !b.Archived {
			t.Fatalf("restart overwrote default customization/status: %+v", b)
		}
	}
	versions, err := s.ManagedBotVersions(work.ID)
	if err != nil || len(versions) != 3 || versions[0].Version != 1 || versions[1].Prompt != "Updated server instructions" || versions[2].Prompt != work.Prompt {
		t.Fatalf("restart changed immutable history: %+v %v", versions, err)
	}
	store = &taskflow.Store{DB: s.db, Access: s}
	stored, err := store.Task(member.ID, first.Project, frozen.ID)
	if err != nil || stored.Spec.StageBots["work"].Version != 2 || stored.Spec.StageBots["work"].Name != "Shared developer" {
		t.Fatalf("shared edit changed accepted task: %+v %v", stored.Spec.StageBots, err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM taskflow_objects WHERE kind='bot'`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("projects/restart changed server library size: %d %v", count, err)
	}
	if _, err := store.Create(member.ID, second.Project, taskflow.CreateTask{RequestID: model.NewID(), Title: "Disabled shared Bot", Delivery: "worktree_output"}); err == nil {
		t.Fatal("disabled default was silently replaced or allowed to execute")
	}
}

func TestProjectTasksPreflightAndPlanningBeforeConfiguration(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "planning-owner")
	member := testUser(t, s, "planning-member")
	reader := testUser(t, s, "planning-reader")
	outsider := testUser(t, s, "planning-outsider")
	project := testProject(t, s, owner, member, reader)
	project.MemberOwnAccess[reader.ID] = "read-only"
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	testAgent(t, s)
	a := NewApp(s, &fakeRunner{}, "", "")
	defer a.Close()
	mc, mcs := loginRequest(t, a, member.Username)
	rc, rcs := loginRequest(t, a, reader.Username)
	xc, _ := loginRequest(t, a, outsider.Username)
	base := "/api/projects/" + project.ID
	resolve := base + "/bots/resolve?delivery=worktree_output&review_policy=human"
	board := "/api/project-plugins/" + project.ID + "/kanban"
	checkBoard := func(cookie *http.Cookie, canEdit bool) taskflow.Board {
		t.Helper()
		response := apiRequest(a, "GET", board, "", cookie, "")
		var result taskflow.Board
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil || result.CanEdit != canEdit {
			t.Fatalf("expected board can_edit=%t, got %d %s", canEdit, response.Code, response.Body.String())
		}
		return result
	}
	for _, path := range []string{base + "/task-config", resolve} {
		response := apiRequest(a, "GET", path, "", mc, "")
		if response.Code != 422 || !strings.Contains(response.Body.String(), "Ask a server administrator to configure task settings") {
			t.Fatalf("expected setup instructions for %s, got %d %s", path, response.Code, response.Body.String())
		}
		if hidden := apiRequest(a, "GET", path, "", xc, ""); hidden.Code != 404 || strings.Contains(hidden.Body.String(), "administrator") {
			t.Fatalf("preflight disclosed another project's configuration state: %d %s", hidden.Code, hidden.Body.String())
		}
	}
	checkBoard(mc, true)
	checkBoard(rc, false)
	caps := apiRequest(a, "GET", base+"/capabilities", "", mc, "")
	if caps.Code != 200 || !strings.Contains(caps.Body.String(), `"can_edit":true`) ||
		!strings.Contains(caps.Body.String(), `"can_execute":false`) ||
		!strings.Contains(caps.Body.String(), `"can_review":false`) ||
		!strings.Contains(caps.Body.String(), `"can_merge":false`) {
		t.Fatalf("planning bootstrap offered task authority: %d %s", caps.Code, caps.Body.String())
	}
	if denied := apiRequest(a, "POST", base+"/task-config", `{}`, mc, mcs); denied.Code != 403 {
		t.Fatalf("planning bootstrap allowed remote task configuration: %d %s", denied.Code, denied.Body.String())
	}
	itemBody := `{"title":"Plan before task setup","status":"ready"}`
	if response := apiRequest(a, "POST", board+"/items", itemBody, rc, rcs); response.Code != 403 {
		t.Fatalf("read-only member added an item: %d %s", response.Code, response.Body.String())
	}
	response := apiRequest(a, "POST", board+"/items", itemBody, mc, mcs)
	var item taskflow.Item
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &item) != nil || item.ID == "" || item.Status != "ready" {
		t.Fatalf("could not add an item before configuration: %d %s", response.Code, response.Body.String())
	}
	input := taskflow.CreateTask{RequestID: model.NewID(), Title: item.Title, Delivery: "worktree_output", Item: item.ID, SourceVersion: item.ContentVersion}
	payload, _ := json.Marshal(input)
	if response = apiRequest(a, "POST", base+"/tasks", string(payload), mc, mcs); response.Code != 422 || !strings.Contains(response.Body.String(), "Ask a server administrator to configure task settings") {
		t.Fatalf("planning access allowed task creation before setup: %d %s", response.Code, response.Body.String())
	}
	config, err := s.ConfigureProjectTasks(taskflow.ProjectConfig{Project: project.ID, Owner: owner.ID, WorkBot: "missing-assistant"})
	if err != nil {
		t.Fatal(err)
	}
	if result := checkBoard(mc, false); len(result.Items) != 1 || result.Items[0].ID != item.ID {
		t.Fatalf("task setup lost planning item: %+v", result.Items)
	}
	if response = apiRequest(a, "POST", board+"/items", itemBody, mc, mcs); response.Code != 403 {
		t.Fatalf("implicit planning access overrode explicit task config: %d %s", response.Code, response.Body.String())
	}
	if response = apiRequest(a, "GET", resolve, "", mc, ""); response.Code != 422 || !strings.Contains(response.Body.String(), "Choose an available assistant") {
		t.Fatalf("missing default assistant gave no recovery instructions: %d %s", response.Code, response.Body.String())
	}
	bots, err := s.ManagedBots()
	if err != nil {
		t.Fatal(err)
	}
	for _, bot := range bots {
		if len(bot.Roles) == 1 && bot.Roles[0] == "work" {
			config.WorkBot = bot.ID
		}
	}
	config.Grants = []taskflow.Grant{{User: member.ID, Edit: true}}
	config, err = s.ConfigureProjectTasks(config)
	if err != nil {
		t.Fatal(err)
	}
	response = apiRequest(a, "GET", resolve, "", mc, "")
	var resolution taskflow.BotResolution
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &resolution) != nil || resolution.ConfigVersion != config.Version || resolution.Bots["work"].ID != config.WorkBot {
		t.Fatalf("configured project failed preflight: %d %s", response.Code, response.Body.String())
	}
	input.ConfigVersion = resolution.ConfigVersion
	bot := resolution.Bots["work"]
	input.StageBots = map[string]taskflow.BotSelection{"work": {ID: bot.ID, Version: bot.Version}}
	for _, fromItem := range []bool{true, false} {
		if !fromItem {
			input.RequestID, input.Item, input.SourceVersion = model.NewID(), "", 0
		}
		payload, _ := json.Marshal(input)
		response = apiRequest(a, "POST", base+"/tasks", string(payload), mc, mcs)
		var task taskflow.Task
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &task) != nil || task.ID == "" || task.Item != input.Item || task.Spec.StageBots["work"].Version != bot.Version {
			t.Fatalf("failed to create task (fromItem=%t): %d %s", fromItem, response.Code, response.Body.String())
		}
	}
}

func TestProjectTaskExecutionReadiness(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "readiness-owner")
	gitProject := testProject(t, s, owner)
	report := testProject(t, s, owner)
	sessionFileGit(t, gitProject.Path, "init", "--initial-branch=main")
	sessionFileGit(t, gitProject.Path, "commit", "--allow-empty", "-m", "base")
	// Readiness is local; the configured remote need not be reachable now.
	sessionFileGit(t, gitProject.Path, "remote", "add", "origin", filepath.Join(t.TempDir(), "not-present"))
	save := func(c taskflow.ProjectConfig) taskflow.ProjectConfig {
		t.Helper()
		c, err := s.ConfigureProjectTasks(c)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	gitConfig := save(taskflow.ProjectConfig{Project: gitProject.ID, Owner: owner.ID})
	reportConfig := save(taskflow.ProjectConfig{Project: report.ID, Owner: owner.ID,
		Checks: []taskflow.CheckCommand{{ID: "required", Args: []string{"not-executed"}, Required: true}}})
	app := NewApp(s, &fakeRunner{}, "", "")
	defer app.Close()
	cookie, csrf := loginRequest(t, app, owner.Username)
	assertCapability := func(project Project, want bool) {
		t.Helper()
		response := apiRequest(app, "GET", "/api/projects/"+project.ID+"/capabilities", "", cookie, "")
		var capability struct {
			Execute bool `json:"can_execute"`
		}
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &capability) != nil || capability.Execute != want {
			t.Fatalf("want can_execute=%t: %d %s", want, response.Code, response.Body.String())
		}
	}
	assertRejected := func(project Project, delivery, completion, review, message string) {
		t.Helper()
		base := "/api/projects/" + project.ID
		query := "/bots/resolve?delivery=" + delivery + "&completion=" + completion + "&review_policy=" + review + "&auto_merge=false"
		response := apiRequest(app, "GET", base+query, "", cookie, "")
		if response.Code != 422 || !strings.Contains(response.Body.String(), message) {
			t.Fatalf("preflight must reject with %q: %d %s", message, response.Code, response.Body.String())
		}
		for _, execute := range []bool{false, true} {
			input := taskflow.CreateTask{RequestID: model.NewID(), Title: "Direct task", Delivery: delivery, Completion: completion, ReviewPolicy: review, Execute: execute}
			payload, _ := json.Marshal(input)
			response := apiRequest(app, "POST", base+"/tasks", string(payload), cookie, csrf)
			if response.Code != 422 || !strings.Contains(response.Body.String(), message) {
				t.Fatalf("direct task (execute=%t) must reject with %q: %d %s", execute, message, response.Code, response.Body.String())
			}
		}
		var count int
		if err := s.db.QueryRow(`SELECT (SELECT count(*) FROM project_tasks) + (SELECT count(*) FROM project_task_runs)`).Scan(&count); err != nil || count != 0 {
			t.Fatalf("rejected preparations persisted tasks/runs: %d %v", count, err)
		}
	}

	testAgent(t, s)
	assertCapability(gitProject, false)
	assertRejected(gitProject, "merge_branch", "manual", "human", "Configure remote, full upstream and target branch references")
	gitConfig.Remote, gitConfig.Upstream, gitConfig.Target = "origin", "refs/heads/main", "refs/heads/missing"
	gitConfig = save(gitConfig)
	assertRejected(gitProject, "merge_branch", "manual", "human", "Local target branch is unavailable")
	gitConfig.Target = "refs/heads/main"
	gitConfig = save(gitConfig)
	assertCapability(gitProject, true)
	assertRejected(gitProject, "merge_branch", "manual", "agent", "Agent review requires explicit automatic merge authorization")
	gitConfig.MergeBot = "missing-merge-bot"
	gitConfig = save(gitConfig)
	assertCapability(gitProject, true) // A manual report is still possible.
	assertRejected(gitProject, "merge_branch", "manual", "human", "Choose an available assistant")

	assertCapability(report, true)
	assertRejected(report, "worktree_output", "auto", "human", "Non-Git reports require human confirmation")
	claude, err := s.SaveManagedBot(taskflow.Bot{Name: "Without read-only support", Backend: model.BackendClaude, Roles: []string{"work"}, AllProjects: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	originalWork := reportConfig.WorkBot
	reportConfig.WorkBot = claude.ID
	reportConfig = save(reportConfig)
	assertCapability(report, false)
	assertRejected(report, "worktree_output", "manual", "human", "unsupported_bot_policy")
	reportConfig.WorkBot = originalWork
	reportConfig = save(reportConfig)
	if err := s.saveAgent(AgentInfo{Backend: model.BackendCodex, Enabled: false, Installed: true}); err != nil {
		t.Fatal(err)
	}
	assertCapability(report, false)
	assertRejected(report, "worktree_output", "manual", "human", "Selected Bot backend is unavailable")

	testAgent(t, s)
	base := "/api/projects/" + report.ID
	response := apiRequest(app, "GET", base+"/bots/resolve?delivery=worktree_output&review_policy=human&completion=manual", "", cookie, "")
	var resolution taskflow.BotResolution
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &resolution) != nil || resolution.ConfigVersion != reportConfig.Version || len(resolution.Bots) != 1 {
		t.Fatalf("non-Git manual report preflight failed: %d %s", response.Code, response.Body.String())
	}
	bot := resolution.Bots["work"]
	input := taskflow.CreateTask{RequestID: model.NewID(), Title: "Local report", Delivery: "worktree_output",
		ConfigVersion: resolution.ConfigVersion, Execute: true, StageBots: map[string]taskflow.BotSelection{"work": {ID: bot.ID, Version: bot.Version}}}
	payload, _ := json.Marshal(input)
	response = apiRequest(app, "POST", base+"/tasks", string(payload), cookie, csrf)
	var task taskflow.Task
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &task) != nil || task.Status != "queued" || task.Run == "" {
		t.Fatalf("prepared manual report did not queue: %d %s", response.Code, response.Body.String())
	}
}

func TestProjectTaskInitialBacklogRespectsCollectionLimit(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "collection-owner")
	flow := &taskflow.Store{DB: s.db, Access: s}
	for _, initial := range []int{49, 50} {
		t.Run(jsonNumber(initial), func(t *testing.T) {
			project := testProject(t, s, owner)
			var collections []taskflow.Collection
			for range initial {
				c, err := flow.SaveCollection(owner.ID, project.ID, taskflow.Collection{Name: "Planned collection"})
				if err != nil {
					t.Fatal(err)
				}
				collections = append(collections, c)
			}
			if _, err := s.ConfigureProjectTasks(taskflow.ProjectConfig{Project: project.ID, Owner: owner.ID}); err != nil {
				t.Fatalf("planning collection count %d blocked task configuration: %v", initial, err)
			}
			board, err := flow.Board(owner.ID, project.ID)
			if err != nil || len(board.Collections) != 50 {
				t.Fatalf("expected 50 collections, got %d: %v", len(board.Collections), err)
			}
			backlogs := 0
			byID := map[string]taskflow.Collection{}
			for _, c := range board.Collections {
				byID[c.ID] = c
				if c.Name == "Backlog" {
					backlogs++
				}
			}
			if backlogs != 50-initial {
				t.Fatalf("expected %d initial Backlog collections, got %d", 50-initial, backlogs)
			}
			for _, c := range collections {
				if saved := byID[c.ID]; saved.Name != c.Name || saved.Version != c.Version {
					t.Fatalf("configuration changed an existing collection: %+v", c)
				}
			}
			c := collections[0]
			if _, err := flow.SaveCollection(owner.ID, project.ID, taskflow.Collection{Name: "Overflow"}); err == nil {
				t.Fatal("save exceeded the collection limit")
			}
			if _, err := flow.CopyCollection(owner.ID, project.ID, c.ID, c.Version); err == nil {
				t.Fatal("copy exceeded the collection limit")
			}
			if _, err := flow.Import(owner.ID, project.ID, taskflow.PlanningExport{Schema: 1, Collections: []taskflow.Collection{{ID: "source", Name: "Overflow"}}}); err == nil {
				t.Fatal("import exceeded the collection limit")
			}
			c.Deleted = true
			if _, err := flow.SaveCollection(owner.ID, project.ID, c); err != nil {
				t.Fatal(err)
			}
			if _, err := flow.SaveCollection(owner.ID, project.ID, taskflow.Collection{Name: "Replacement"}); err != nil {
				t.Fatalf("deleted collection still consumes capacity: %v", err)
			}
		})
	}
}

func TestProjectTaskAdministrators(t *testing.T) {
	s := testStore(t)
	first := testUser(t, s, "first-admin")
	second := testUser(t, s, "second-admin")
	member := testUser(t, s, "ordinary-member")
	outsider := testUser(t, s, "outside-project")
	project := testProject(t, s, first, second, member)
	a := NewApp(s, &fakeRunner{}, "", "")
	defer a.Close()
	firstCookie, firstCSRF := loginRequest(t, a, first.Username)
	secondCookie, secondCSRF := loginRequest(t, a, second.Username)
	memberCookie, memberCSRF := loginRequest(t, a, member.Username)
	path := "/api/projects/" + project.ID

	write := func(method, route string, input any, cookie *http.Cookie, csrf string, status int) taskflow.ProjectConfig {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		response := apiRequest(a, method, path+route, string(body), cookie, csrf)
		if response.Code != status {
			t.Fatalf("%s %s = %d, want %d: %s", method, route, response.Code, status, response.Body.String())
		}
		var result taskflow.ProjectConfig
		if status == http.StatusOK && json.Unmarshal(response.Body.Bytes(), &result) != nil {
			t.Fatalf("invalid config: %s", response.Body.String())
		}
		return result
	}

	legacy := taskflow.ProjectConfig{Project: project.ID, Owner: first.ID, Target: "refs/heads/main"}
	write("POST", "/task-config", legacy, firstCookie, firstCSRF, http.StatusForbidden)
	for _, ids := range [][]string{{}, {first.ID, first.ID}, {first.ID, outsider.ID}} {
		invalid := legacy
		invalid.AdminIDs = ids
		if _, err := s.ConfigureProjectTasks(invalid); !errors.Is(err, taskflow.ErrPermission) {
			t.Fatalf("invalid admin list %v accepted: %v", ids, err)
		}
	}
	config, err := s.ConfigureProjectTasks(legacy)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟旧版本保存的配置对象，验证读取和首次更新时兼容单管理员字段。
	if _, err = s.db.Exec(`UPDATE taskflow_objects SET body=json_remove(body,'$.admin_ids') WHERE kind='project_config' AND id=?`, project.ID); err != nil {
		t.Fatal(err)
	}
	config.AdminIDs = nil
	write("POST", "/task-config", config, secondCookie, secondCSRF, http.StatusForbidden)
	config = write("POST", "/task-config", config, firstCookie, firstCSRF, http.StatusOK)
	if len(config.AdminIDs) != 1 || config.AdminIDs[0] != first.ID {
		t.Fatalf("legacy admin was not retained: %+v", config)
	}
	config.AdminIDs = []string{first.ID, second.ID}
	config, err = s.ConfigureProjectTasks(config)
	if err != nil {
		t.Fatal(err)
	}

	// 两名管理员能维护设置，但普通成员的细分授权不包含配置维护权限。
	config.Grants = []taskflow.Grant{{User: member.ID, Edit: true, Review: true, Branches: []string{config.Target}}}
	config = write("POST", "/task-config", config, firstCookie, firstCSRF, http.StatusOK)
	write("POST", "/task-config", config, memberCookie, memberCSRF, http.StatusForbidden)
	write("PUT", "/bots", config, memberCookie, memberCSRF, http.StatusForbidden)
	stale := config
	config.Owner, config.AdminIDs = member.ID, []string{member.ID}
	config.RunTimeoutSeconds = 45
	config = write("POST", "/task-config", config, secondCookie, secondCSRF, http.StatusOK)
	if config.Owner != first.ID || len(config.AdminIDs) != 2 || config.AdminIDs[1] != second.ID || config.RunTimeoutSeconds != 45 {
		t.Fatalf("chat write did not preserve administrators or save settings: %+v", config)
	}
	write("POST", "/task-config", stale, firstCookie, firstCSRF, http.StatusConflict)
	config = write("PUT", "/bots", map[string]any{"version": config.Version, "bot_bindings": nil}, firstCookie, firstCSRF, http.StatusOK)
	bindings := []taskflow.BotBinding{{Bot: config.WorkBot, Roles: []string{"work"}}}
	config = write("PUT", "/bots", map[string]any{"version": config.Version, "bot_bindings": bindings}, secondCookie, secondCSRF, http.StatusOK)

	flow := a.taskStore()
	for _, admin := range []User{first, second} {
		if !flow.CanEditPlanning(admin.ID, project.ID) || !flow.Allowed(admin.ID, project.ID, "review", "") || !flow.Allowed(admin.ID, project.ID, "merge", config.Target) {
			t.Fatalf("missing task privileges for %s", admin.Username)
		}
	}
	if _, err = s.SaveUser(UserInput{ID: first.ID, Username: first.Username, Nickname: first.Nickname, Disabled: true}); err != nil {
		t.Fatal(err)
	}
	if flow.Allowed(first.ID, project.ID, "review", "") || flow.CanEditPlanning(first.ID, project.ID) {
		t.Fatal("disabled administrator kept project privileges")
	}
	config.RunTimeoutSeconds = 0
	config = write("POST", "/task-config", config, secondCookie, secondCSRF, http.StatusOK)
	if len(config.AdminIDs) != 2 || config.RunTimeoutSeconds != 0 {
		t.Fatalf("inactive admin prevented editing or changed assigned list: %+v", config)
	}
	if _, err = s.ConfigureProjectTasks(config); !errors.Is(err, taskflow.ErrPermission) {
		t.Fatalf("local configuration accepted a disabled admin: %v", err)
	}
	config.AdminIDs = []string{member.ID}
	config, err = s.ConfigureProjectTasks(config)
	if err != nil || config.Owner != member.ID || config.IsAdmin(second.ID) {
		t.Fatalf("local admin could not replace the list: %+v %v", config, err)
	}
	write("POST", "/task-config", config, secondCookie, secondCSRF, http.StatusForbidden)
	write("POST", "/task-config", config, memberCookie, memberCSRF, http.StatusOK)
}

func TestProjectTasksHTTPPermissionsVersionsAndSessions(t *testing.T) {
	s := testStore(t)
	testAgent(t, s)
	owner := testUser(t, s, "task-owner")
	member := testUser(t, s, "task-member")
	outsider := testUser(t, s, "task-outsider")
	project := testProject(t, s, owner, member)
	sessionFileGit(t, project.Path, "init", "--initial-branch=dev")
	sessionFileGit(t, project.Path, "commit", "--allow-empty", "-m", "base")
	sessionFileGit(t, project.Path, "remote", "add", "origin", filepath.Join(t.TempDir(), "remote"))
	config, err := s.ConfigureProjectTasks(taskflow.ProjectConfig{Project: project.ID, Owner: owner.ID, Remote: "origin", Upstream: "refs/heads/dev", Target: "refs/heads/dev", Grants: []taskflow.Grant{{User: member.ID, Edit: true}}})
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &fakeRunner{}, "", "")
	defer a.Close()
	oc, ocs := loginRequest(t, a, owner.Username)
	mc, mcs := loginRequest(t, a, member.Username)
	xc, _ := loginRequest(t, a, outsider.Username)
	var exported taskflow.Bot
	exportResponse := apiRequest(a, "GET", "/api/bots/"+config.WorkBot+"/export", "", mc, "")
	if exportResponse.Code != 200 || json.Unmarshal(exportResponse.Body.Bytes(), &exported) != nil || exported.AllProjects || exported.Prompt != "" || len(exported.Projects) != 0 || len(exported.Grants) != 0 {
		t.Fatalf("Bot export retained sharing or restricted Prompt: %s", exportResponse.Body.String())
	}
	bot, err := s.SaveManagedBot(taskflow.Bot{Name: "Developer", Backend: "codex", Permission: "ask", Prompt: "private configuration", Roles: []string{"work", "review", "merge"}, Projects: []string{project.ID}}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, mutation := range []struct{ method, path string }{{"POST", "/api/bots"}, {"POST", "/api/bots/import"}, {"PATCH", "/api/bots/" + bot.ID}, {"DELETE", "/api/bots/" + bot.ID}} {
		for _, actor := range []struct {
			cookie *http.Cookie
			csrf   string
		}{{oc, ocs}, {mc, mcs}} {
			if response := apiRequest(a, mutation.method, mutation.path, `{}`, actor.cookie, actor.csrf); response.Code != 403 {
				t.Fatalf("Bot management escaped server settings: %s %s: %d %s", mutation.method, mutation.path, response.Code, response.Body.String())
			}
		}
	}
	if response := apiRequest(a, "GET", "/api/bots/"+bot.ID+"/capabilities", "", oc, ""); response.Code != 200 || !strings.Contains(response.Body.String(), `"maintain":false`) || !strings.Contains(response.Body.String(), `"share":false`) {
		t.Fatal("chat client offered Bot management", response.Body.String())
	}
	body := `{"request_id":"` + model.NewID() + `","title":"Implement behavior","stage_bots":{"work":{"id":"` + bot.ID + `"},"merge":{"id":"` + bot.ID + `"}}}`
	response := apiRequest(a, "POST", "/api/projects/"+project.ID+"/tasks", body, mc, mcs)
	if response.Code != 200 {
		t.Fatal(response.Body.String())
	}
	var task taskflow.Task
	json.Unmarshal(response.Body.Bytes(), &task)
	path := "/api/projects/" + project.ID + "/tasks/" + task.ID
	if strings.Contains(response.Body.String(), "private configuration") {
		t.Fatal("private bot prompt exposed")
	}
	if hidden := apiRequest(a, "GET", path, "", xc, ""); hidden.Code != 404 {
		t.Fatal("outsider read task")
	}
	denied := apiRequest(a, "POST", "/api/projects/"+project.ID+"/task-config", `{}`, mc, mcs)
	if denied.Code != 403 {
		t.Fatal("member changed authority")
	}
	revision := `{"action":"revise","version":` + jsonNumber(task.Version) + `,"title":"Revised","description":"new scope"}`
	response = apiRequest(a, "POST", path+"/actions", revision, mc, mcs)
	if response.Code != 200 {
		t.Fatal(response.Body.String())
	}
	if retry := apiRequest(a, "POST", path+"/actions", revision, mc, mcs); retry.Code != 200 {
		t.Fatal("identical action retry was not idempotent")
	}
	if stale := apiRequest(a, "POST", path+"/actions", strings.Replace(revision, "Revised", "Different", 1), mc, mcs); stale.Code != 409 {
		t.Fatal("different stale request overwrote requirements")
	}
	response = apiRequest(a, "GET", path+"/actions", "", mc, "")
	var actions taskflow.Page[taskflow.Action]
	if json.Unmarshal(response.Body.Bytes(), &actions) != nil || len(actions.Items) < 2 {
		t.Fatal(response.Body.String())
	}
	response = apiRequest(a, "GET", path+"/actions/"+actions.Items[0].ID, "", mc, "")
	if response.Code != 200 || strings.Contains(response.Body.String(), "private configuration") {
		t.Fatal("action lookup", response.Body.String())
	}
	if hidden := apiRequest(a, "GET", path+"/actions/"+actions.Items[0].ID, "", xc, ""); hidden.Code != 404 {
		t.Fatal("outsider read action")
	}
	chat, err := s.CreateChat(member.ID, project.ID, model.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	runs, _ := json.Marshal(taskflow.Run{ID: model.NewID(), Task: task.ID, Session: chat.ID, Kind: "work", Status: "completed"})
	var run taskflow.Run
	json.Unmarshal(runs, &run)
	if _, err = s.db.Exec(`INSERT INTO project_task_runs VALUES(?,?,?,?,?,?)`, run.ID, task.ID, chat.ID, "work", "completed", string(runs)); err != nil {
		t.Fatal(err)
	}
	current, _ := s.Get(chat.ID)
	if current.OriginKind != "project_task" || current.TaskID != task.ID || current.SessionRole != "work" {
		t.Fatalf("session provenance: %+v", current)
	}
	for _, action := range []string{"messages", "stop", "fork", "rename", "delete", "git"} {
		result := apiRequest(a, "POST", "/api/chats/"+chat.ID+"/"+action, `{}`, mc, mcs)
		if result.Code != 409 {
			t.Fatalf("task bypass %s: %d %s", action, result.Code, result.Body.String())
		}
	}
	if err := os.WriteFile(filepath.Join(project.Path, "report.txt"), []byte("finished"), 0600); err != nil {
		t.Fatal(err)
	}
	upload, err := validateAttachment("check.txt", "text/plain", []byte("passed"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.materializeAttachments(chat.ID, []uploadedAttachment{upload}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ path, size string }{
		{"file?path=report.txt&download=1", "8"},
		{"attachments?id=" + upload.ID, "6"},
	} {
		result := apiRequest(a, http.MethodHead, "/api/chats/"+chat.ID+"/"+test.path, "", mc, "")
		if result.Code != http.StatusOK || result.Header().Get("Content-Length") != test.size || result.Body.Len() != 0 {
			t.Fatalf("HEAD %s: %d, headers %v, body %q", test.path, result.Code, result.Header(), result.Body.String())
		}
	}
	response = apiRequest(a, "GET", path+"/history", "", mc, "")
	if response.Code != 200 || strings.Contains(response.Body.String(), "private configuration") {
		t.Fatal(response.Body.String())
	}
}
func jsonNumber(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestProjectTasksHTTPPaginationFiltersAndHiddenProjects(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "paging-owner")
	outsider := testUser(t, s, "paging-outsider")
	project := testProject(t, s, owner)
	_, err := s.ConfigureProjectTasks(taskflow.ProjectConfig{Project: project.ID, Owner: owner.ID, Remote: "origin", Upstream: "refs/heads/dev", Target: "refs/heads/dev"})
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &fakeRunner{}, "", "")
	defer a.Close()
	cookie, csrf := loginRequest(t, a, owner.Username)
	other, _ := loginRequest(t, a, outsider.Username)
	store := a.taskStore()
	for i := 0; i < 105; i++ {
		_, err = store.Create(owner.ID, project.ID, taskflow.CreateTask{RequestID: model.NewID(), Title: "Paged task " + jsonNumber(i)})
		if err != nil {
			t.Fatal(err)
		}
	}
	response := apiRequest(a, "GET", "/api/tasks?project="+project.ID, "", cookie, csrf)
	var first taskflow.Page[taskflow.Task]
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &first) != nil || len(first.Items) != 100 || first.Next == "" {
		t.Fatal("first page", response.Body.String())
	}
	response = apiRequest(a, "GET", "/api/tasks?project="+project.ID+"&after="+first.Next, "", cookie, csrf)
	var second taskflow.Page[taskflow.Task]
	json.Unmarshal(response.Body.Bytes(), &second)
	if len(second.Items) != 5 || second.Next != "" {
		t.Fatal("second page", response.Body.String())
	}
	response = apiRequest(a, "GET", "/api/tasks?project="+project.ID, "", other, "")
	var hidden taskflow.Page[taskflow.Task]
	json.Unmarshal(response.Body.Bytes(), &hidden)
	if len(hidden.Items) != 0 || hidden.Next != "" {
		t.Fatal("hidden resource leak", response.Body.String())
	}
	response = apiRequest(a, "GET", "/api/tasks/"+second.Items[0].ID, "", cookie, csrf)
	if response.Code != 200 {
		t.Fatal("global detail route", response.Body.String())
	}
	response = apiRequest(a, "GET", "/api/tasks?search=Paged%20task%20104", "", cookie, csrf)
	json.Unmarshal(response.Body.Bytes(), &second)
	if len(second.Items) != 1 {
		t.Fatal("filter applied after pagination", response.Body.String())
	}
}

type taskQuestionRunner struct {
	fakeRunner
	observed chan agent.AgentRequest
}

func callProjectTaskCodeMode(ctx context.Context, request agent.AgentRequest, name string, arguments any, dst any) error {
	if request.MCP == nil {
		return errors.New("Task Run did not receive Spool MCP")
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": arguments}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, request.MCP.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+request.MCP.Token)
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var result federationCodeModeResponse
	raw, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != 200 || json.Unmarshal(raw, &result) != nil || result.Result.IsError || len(result.Error) > 0 {
		return fmt.Errorf("task Run %s failed: %s (%v)", name, raw, err)
	}
	return json.Unmarshal(result.Result.Structured.Result, dst)
}

func (r *taskQuestionRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	r.observed <- request
	call := func(name string, arguments any, dst any) error {
		return callProjectTaskCodeMode(ctx, request, name, arguments, dst)
	}
	var directory codeModeSearchResult
	if err := call("search", map[string]any{}, &directory); err != nil {
		return agent.AgentResult{}, err
	}
	if directory.Total != 4 || len(directory.Capabilities) != 4 || directory.Capabilities[0].ID != "task_run.context" || directory.Capabilities[1].ID != "task_run.question" || directory.Capabilities[2].ID != "task_run.report" || directory.Capabilities[3].ID != "task_run.report_chunk" {
		return agent.AgentResult{}, fmt.Errorf("unexpected Run capability directory: %+v", directory)
	}
	var accepted bool
	if err := call("execute", map[string]string{"code": `
		const context = await api.call('task_run.context');
		if (context.role !== 'work' || context.task.spec.version !== 1) throw Error('incorrect frozen context');
		for (const id of ['asr.status', 'tasks.create', 'wiki.search', 'federation.servers', 'task_run.review_report']) {
			let denied = false;
			try { await api.call(id); } catch (_) { denied = true; }
			if (!denied) throw Error('unexpected capability ' + id);
		}
		const response = await api.call('task_run.question', {question:'Which behavior should the report explain?'});
		if (response.content.answer !== 'Explain the cancellation behavior') throw Error('wrong answer');
		const base = {report_id:'report-one', summary:'Answer incorporated'};
		for (const invalid of [{summary:null}, {feedback:null}, {acceptance_results:[null]}, {findings:{}}]) {
			let rejected = false;
			try { await api.call('task_run.report', {...base, ...invalid}); } catch (_) { rejected = true; }
			if (!rejected) throw Error('invalid report accepted');
		}
		const report = await api.call('task_run.report', {...base, acceptance_results:null, findings:null});
		const retry = await api.call('task_run.report', base);
		return report.accepted && retry.accepted;
	`}, &accepted); err != nil || !accepted {
		return agent.AgentResult{}, fmt.Errorf("task Run report not accepted: %v", err)
	}
	if emit != nil {
		if err := emit(agent.AgentEvent{Type: "model", Model: "fixture-model", ReasoningEffort: "high"}); err != nil {
			return agent.AgentResult{}, err
		}
	}
	return agent.AgentResult{Text: "Report ready", Model: "fixture-model", ReasoningEffort: "high"}, nil
}

func prepareRunningProjectTask(t *testing.T, a *App, owner User, project Project) (taskflow.Task, taskflow.Run, func(string, string) error) {
	t.Helper()
	s := a.store
	testAgent(t, s)
	_, err := s.ConfigureProjectTasks(taskflow.ProjectConfig{Project: project.ID, Owner: owner.ID, Remote: "origin", Upstream: "refs/heads/dev", Target: "refs/heads/dev"})
	if err != nil {
		t.Fatal(err)
	}
	store := a.taskStore()
	task, err := store.Create(owner.ID, project.ID, taskflow.CreateTask{RequestID: model.NewID(), Title: "Read-only report", Delivery: "worktree_output", Execute: true})
	if err != nil {
		t.Fatal(err)
	}
	runs, err := store.Runs(owner.ID, project.ID, task.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("expected one run: %+v, %v", runs, err)
	}
	run := runs[0]
	run.Status = "running"
	run.Workspace = project.Path
	task.Status = "running"
	task.Phase = "executing"
	task.ReadOnly = true
	task.Workspace = project.Path
	runBody, _ := json.Marshal(run)
	taskBody, _ := json.Marshal(task)
	if _, err = s.db.Exec(`UPDATE project_task_runs SET status='running',body=? WHERE id=?`, string(runBody), run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE project_tasks SET status='running',body=? WHERE id=?`, string(taskBody), task.ID); err != nil {
		t.Fatal(err)
	}
	return task, run, func(session, turn string) error {
		var body string
		if err := s.db.QueryRow(`SELECT body FROM project_task_runs WHERE id=?`, run.ID).Scan(&body); err != nil {
			return err
		}
		var bound taskflow.Run
		if err := json.Unmarshal([]byte(body), &bound); err != nil {
			return err
		}
		bound.Session, bound.Turn = session, turn
		encoded, _ := json.Marshal(bound)
		_, err := s.db.Exec(`UPDATE project_task_runs SET session_id=?,body=? WHERE id=?`, session, string(encoded), run.ID)
		return err
	}
}

func TestProjectTaskHostBindsSessionAndQuestionKeepsRequirementVersion(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "task-question-owner")
	viewer := testUser(t, s, "task-question-viewer")
	project := testProject(t, s, owner, viewer)
	project.SharedChats = true
	project.MemberAccess = map[string]string{viewer.ID: "read-only"}
	project, err := s.SaveProject(project)
	if err != nil {
		t.Fatal(err)
	}
	runner := &taskQuestionRunner{observed: make(chan agent.AgentRequest, 1)}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { a.Close() })
	task, run, bind := prepareRunningProjectTask(t, a, owner, project)
	cookie, csrf := loginRequest(t, a, owner.Username)
	viewerCookie, viewerCSRF := loginRequest(t, a, viewer.Username)
	store := a.taskStore()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- (projectTaskHost{a}).Execute(ctx, task, run, bind) }()
	select {
	case request := <-runner.observed:
		if !request.StageReadOnly || !request.ReapAfterTurn || request.SystemPrompt == "" || request.WorkingDirectory != project.Path {
			t.Fatalf("stage binding missing: %+v", request)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var chatID string
	var turn model.Turn
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
polling:
	for {
		select {
		case <-deadline.C:
			t.Fatal("question did not become pending")
		case <-ticker.C:
			_ = s.db.QueryRow(`SELECT session_id FROM project_task_runs WHERE id=?`, run.ID).Scan(&chatID)
			if chat, ok := s.Get(chatID); ok {
				snapshot := a.snapshot(chat)
				for _, candidate := range snapshot.Turns {
					if candidate.PendingApproval != nil {
						turn = candidate
						break polling
					}
				}
			}
		}
	}
	if turn.PendingApproval.Kind != "input" {
		t.Fatalf("task question did not use the shared input form: %+v", turn.PendingApproval)
	}
	current, _ := store.Task(owner.ID, project.ID, task.ID)
	if current.Phase != "waiting_input" || current.Spec.Version != 1 {
		t.Fatalf("question revised requirements: %+v", current)
	}
	response := apiRequest(a, "GET", "/api/tasks?status=awaiting_me&assignee="+owner.ID, "", cookie, csrf)
	var pending taskflow.Page[taskflow.Task]
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &pending) != nil || len(pending.Items) != 1 || pending.Items[0].ID != task.ID {
		t.Fatal("pending question omitted from actionable tasks", response.Body.String())
	}
	response = apiRequest(a, "GET", "/api/tasks/summary", "", cookie, csrf)
	var summary map[string]int
	if json.Unmarshal(response.Body.Bytes(), &summary) != nil || summary["active"] != 1 || summary["awaiting_me"] != 1 {
		t.Fatal("pending question counter", response.Body.String())
	}
	for _, viewer := range []struct {
		cookie     *http.Cookie
		canControl bool
	}{{cookie, true}, {viewerCookie, false}} {
		response = apiRequest(a, "GET", "/api/tasks/"+task.ID+"/execution", "", viewer.cookie, "")
		var execution struct{ Session model.Session }
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &execution) != nil || strings.Contains(response.Body.String(), turn.PendingApproval.ID) != viewer.canControl || execution.Session.CanControl == nil || *execution.Session.CanControl != viewer.canControl {
			t.Fatalf("execution (want control %v): %d %s", viewer.canControl, response.Code, response.Body.String())
		}
	}
	answerBody := func(text string) string {
		body, _ := json.Marshal(map[string]any{"id": turn.PendingApproval.ID, "turn_id": turn.ID, "decision": "submit", "content": map[string]any{"answer": text}})
		return string(body)
	}
	answer := answerBody("Explain the cancellation behavior")
	answerPath := "/api/chats/" + chatID + "/approvals"
	if denied := apiRequest(a, "POST", answerPath, answer, viewerCookie, viewerCSRF); denied.Code != http.StatusNotFound {
		t.Fatalf("read-only viewer answered: %d %s", denied.Code, denied.Body.String())
	}
	// The plain answer fits, but the normalized response with JSON escaping does not.
	tooLong := strings.Repeat("<", 12<<10)
	response = apiRequest(a, "POST", answerPath, answerBody(tooLong), cookie, csrf)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "JSON-encoded") {
		t.Fatalf("expected a retryable response validation error: %d %s", response.Code, response.Body.String())
	}
	chat, _ := s.Get(chatID)
	var stillPending bool
	for _, after := range a.snapshot(chat).Turns {
		if after.ID == turn.ID && after.PendingApproval != nil && after.PendingApproval.ID == turn.PendingApproval.ID && len(after.Actions) == len(turn.Actions) {
			stillPending = true
		}
	}
	if !stillPending {
		t.Fatal("invalid answer consumed or audited the pending question")
	}
	response = apiRequest(a, "POST", answerPath, answer, cookie, csrf)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	runs, err := store.Runs(owner.ID, project.ID, task.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("expected one run: %+v, %v", runs, err)
	}
	if runs[0].Execution == nil || runs[0].Execution.Model != "fixture-model" || !runs[0].Execution.ReadOnly || runs[0].Report == nil {
		t.Fatalf("missing host evidence: %+v", runs[0])
	}
	current, _ = store.Task(owner.ID, project.ID, task.ID)
	if current.Spec.Version != 1 || current.Spec.AutoMergeBy != "" {
		t.Fatal("answer changed approval scope")
	}
}

type taskReportRunner struct {
	fakeRunner
	body   []byte
	staged func() error
}

func encodeTaskReportFixtureChunk(text string) string {
	const block = 128
	for _, char := range []string{"s", "f", "r"} {
		pattern := strings.Repeat(char, block)
		for i := strings.Index(text, pattern); i >= 0; i = strings.Index(text, pattern) {
			end := i + block
			for end < len(text) && text[end] == char[0] {
				end++
			}
			text = text[:i] + fmt.Sprintf("~%s%d~", char, end-i) + text[end:]
		}
	}
	return text
}

func (r *taskReportRunner) Run(ctx context.Context, request agent.AgentRequest, _ func(agent.AgentEvent) error) (agent.AgentResult, error) {
	execute := func(code string, dst any) error {
		return callProjectTaskCodeMode(ctx, request, "execute", map[string]string{"code": code}, dst)
	}
	const size = 24 << 10
	count := 0
	for start := 0; start < len(r.body); start += size {
		// Generate the fixture's repeated text in the guest rather than parsing
		// a large source literal. The expanded data still crosses the bridge.
		args, _ := json.Marshal(map[string]any{"upload_id": "result-upload", "index": count,
			"data": encodeTaskReportFixtureChunk(string(r.body[start:min(start+size, len(r.body))]))})
		code := `const args = ` + string(args) + `;
			args.data = args.data.replace(/~([sfr])(\d+)~/g, (_, char, count) => char.repeat(Number(count)));
			return (await api.call('task_run.report_chunk', args)).next_index;`
		count++
		var next int
		if err := execute(code, &next); err != nil || next != count {
			return agent.AgentResult{}, fmt.Errorf("report chunks not staged: index %d, %v", next, err)
		}
	}
	if err := r.staged(); err != nil {
		return agent.AgentResult{}, err
	}
	var accepted bool
	if err := execute(fmt.Sprintf(`
		const upload_id = 'result-upload';
		const chunk_count = %d;
		for (const [name, args] of [
			['report_chunk', {upload_id, index:chunk_count, data:' '}],
			['report', {upload_id, chunk_count:chunk_count-1}],
		]) {
			let rejected = false;
			try { await api.call('task_run.' + name, args); } catch (_) { rejected = true; }
			if (!rejected) throw Error('invalid ' + name + ' accepted');
		}
		for (let i = 0; i < 2; i++) {
			const result = await api.call('task_run.report', {upload_id, chunk_count});
			if (!result.accepted) return false;
		}
		try {
			await api.call('task_run.report', {report_id:'other-result', summary:'Different result'});
		} catch (_) {
			return true;
		}
		return false;
	`, count), &accepted); err != nil || !accepted {
		return agent.AgentResult{}, fmt.Errorf("report upload not finalized: %v", err)
	}
	return agent.AgentResult{Text: "Report ready"}, nil
}

func TestProjectTaskCodeModeChunkedReportPreservesStorageLimit(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "task-chunk-owner")
	project := testProject(t, s, owner)
	report := taskflow.Report{
		ID: "result-one", Summary: strings.Repeat("s", 128<<10), Feedback: strings.Repeat("f", 64<<10),
		Findings: make([]taskflow.Finding, 8), // Nil acceptance results marshal as null, even for a large report.
	}
	for i := range report.Findings {
		report.Findings[i] = taskflow.Finding{Severity: "info", Reason: strings.Repeat("r", 8192)}
	}
	body, _ := json.Marshal(report)
	last := &report.Findings[len(report.Findings)-1]
	last.Reason = last.Reason[:len(last.Reason)-(len(body)-taskflow.MaxReportBytes)]
	body, _ = json.Marshal(report)
	if len(body) != taskflow.MaxReportBytes {
		t.Fatalf("fixture does not exercise storage limit: %d bytes", len(body))
	}
	runner := &taskReportRunner{body: body}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { a.Close() })
	task, run, bind := prepareRunningProjectTask(t, a, owner, project)
	store := a.taskStore()
	runner.staged = func() error {
		runs, err := store.Runs(owner.ID, project.ID, task.ID)
		if err != nil || len(runs) != 1 || runs[0].Report != nil {
			return fmt.Errorf("staging chunks wrote a Run report before finalization: %v", err)
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := (projectTaskHost{a}).Execute(ctx, task, run, bind); err != nil {
		t.Fatal(err)
	}
	runs, err := store.Runs(owner.ID, project.ID, task.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != run.ID || runs[0].Report == nil {
		t.Fatalf("missing bound report: %v", err)
	}
	stored, _ := json.Marshal(runs[0].Report)
	if !bytes.Equal(stored, body) {
		t.Fatalf("stored report differs from %d-byte submission (got %d bytes)", len(body), len(stored))
	}
	actions, err := store.Actions(owner.ID, project.ID, task.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var submits int
	for _, action := range actions {
		if action.Kind == "result.submitted" {
			submits++
		}
	}
	if submits != 1 {
		t.Fatalf("expected one submission action across staging and retry, got %d", submits)
	}
}

func TestProjectTaskGitRedactsRemoteURLFromFailure(t *testing.T) {
	directory := t.TempDir()
	sessionFileGit(t, directory, "init", "-q")
	for _, remote := range []string{
		"https://fixture-user:fixture-secret@example.invalid/repo.git",
		"HTTPS://fixture-secret@example.invalid/repo.git",
		"ssh://fixture-user:fixture-secret@example.invalid/repo.git",
	} {
		_, err := projectTaskGit(t.Context(), directory, "remote", "get-url", remote)
		if err == nil || !strings.Contains(err.Error(), "[redacted]@example.invalid/repo.git") || strings.Contains(err.Error(), "fixture-secret") || strings.Contains(err.Error(), "fixture-user") {
			t.Fatalf("Git error did not redact user info: %v", err)
		}
	}
	out := new(gitOperationOutput)
	_, _ = out.Write([]byte("error: safe diagnostic\nfatal: https://fixture-secret" + strings.Repeat("x", gitOperationOutputLimit) + "@example.invalid/\n"))
	if diagnostic := out.diagnostic(errors.New("git failed")); diagnostic != "error: safe diagnostic" {
		t.Fatal("truncated diagnostics must discard the incomplete last line")
	}
}

type taskCancellationRunner struct {
	fakeRunner
	started  chan struct{}
	canceled chan struct{}
	release  chan struct{}
}

func (r *taskCancellationRunner) Run(ctx context.Context, _ agent.AgentRequest, _ func(agent.AgentEvent) error) (agent.AgentResult, error) {
	close(r.started)
	<-ctx.Done()
	close(r.canceled)
	<-r.release
	return agent.AgentResult{}, ctx.Err()
}

func TestProjectTaskCancellationWaitsForBoundTurn(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "task-cancel-owner")
	project := testProject(t, s, owner)
	runner := &taskCancellationRunner{started: make(chan struct{}), canceled: make(chan struct{}), release: make(chan struct{})}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { a.Close() })
	release := func() {
		select {
		case <-runner.release:
		default:
			close(runner.release)
		}
	}
	defer release()
	task, run, bind := prepareRunningProjectTask(t, a, owner, project)
	limit, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	ctx, cancel := context.WithCancel(limit)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- (projectTaskHost{a}).Execute(ctx, task, run, bind) }()
	select {
	case <-runner.started:
	case <-limit.Done():
		t.Fatal("provider did not start")
	}
	cancel()
	select {
	case <-runner.canceled:
	case <-limit.Done():
		t.Fatal("task cancellation did not reach its turn")
	}
	select {
	case err := <-done:
		t.Fatalf("returned before provider cleanup: %v", err)
	default:
	}
	release()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v", err)
		}
	case <-limit.Done():
		t.Fatal("task did not finish after provider cleanup")
	}
	runs, _ := a.taskStore().Runs(owner.ID, project.ID, task.ID)
	turn, ok := s.runtimeTurn(runs[0].Session)
	if !ok || turn.ID != runs[0].Turn || turn.Status != model.StatusStopped {
		t.Fatalf("bound turn did not persist as stopped: %+v", turn)
	}
}

func TestProjectTaskCancellationWhileBindingNeverStartsProvider(t *testing.T) {
	for _, bindFails := range []bool{false, true} {
		name := "context canceled"
		if bindFails {
			name = "binding rejected"
		}
		t.Run(name, func(t *testing.T) {
			s := testStore(t)
			owner := testUser(t, s, "task-bind-owner")
			project := testProject(t, s, owner)
			runner := &fakeRunner{}
			a := NewApp(s, runner, "", "")
			t.Cleanup(func() { a.Close() })
			task, run, bind := prepareRunningProjectTask(t, a, owner, project)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var chatID, turnID string
			var want error = context.Canceled
			if bindFails {
				want = errors.New("cannot bind turn")
			}
			err := (projectTaskHost{a}).Execute(ctx, task, run, func(session, turn string) error {
				chatID, turnID = session, turn
				if bindFails {
					return want
				}
				cancel()
				return bind(session, turn)
			})
			if !errors.Is(err, want) || len(runner.requests) != 0 {
				t.Fatalf("unbound or canceled execution reached the provider: %v, %d requests", err, len(runner.requests))
			}
			turn, ok := s.runtimeTurn(chatID)
			if !ok || turn.ID != turnID || turn.Status != model.StatusStopped {
				t.Fatalf("canceled startup left a running turn: %+v", turn)
			}
		})
	}
}
