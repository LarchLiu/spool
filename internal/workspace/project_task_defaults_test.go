package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"spool/internal/taskflow"
)

func TestInitializeDesktopTaskProjects(t *testing.T) {
	store := testStore(t)
	service := &Service{Store: store}
	account := testUser(t, store, "desktop-admin")
	member := testUser(t, store, "task-editor")
	reader := testUser(t, store, "task-reader")
	gitProject := testProject(t, store, account, member, reader)
	gitProject.MemberOwnAccess[reader.ID] = "read-only"
	gitProject, err := store.SaveProject(gitProject)
	if err != nil {
		t.Fatal(err)
	}
	report := testProject(t, store, account)
	outside := testProject(t, store, member)
	archived := testProject(t, store, account)
	archived.Archived = true
	if _, err := store.SaveProject(archived); err != nil {
		t.Fatal(err)
	}
	configured := testProject(t, store, account, member)
	if _, err := store.ConfigureProjectTasks(taskflow.ProjectConfig{Project: configured.ID, AdminIDs: []string{member.ID}, Target: "refs/heads/unchanged"}); err != nil {
		t.Fatal(err)
	}
	remote := t.TempDir()
	sessionFileGit(t, remote, "init", "-b", "integration")
	sessionFileGit(t, remote, "commit", "--allow-empty", "-m", "initial")
	sessionFileGit(t, gitProject.Path, "clone", "--origin", "upstream-repo", remote, ".")
	sessionFileGit(t, gitProject.Path, "branch", "-m", "desktop-target")
	assertUnconfigured := func(projects ...Project) {
		t.Helper()
		for _, project := range projects {
			if _, err := store.ProjectTaskConfig(project.ID); !errors.Is(err, taskflow.ErrNotConfigured) {
				t.Fatalf("expected unconfigured project %s: %v", project.ID, err)
			}
		}
	}
	for _, token := range []string{"", "invalid-session"} {
		if err := service.InitializeDesktopTaskProjects(context.Background(), token, ""); err != nil {
			t.Fatal(err)
		}
		assertUnconfigured(gitProject, report, outside, archived)
	}
	testAgent(t, store)
	app := NewApp(store, &fakeRunner{}, "", "")
	defer app.Close()
	readerCookie, _ := loginRequest(t, app, reader.Username)
	if err := service.InitializeDesktopTaskProjects(t.Context(), readerCookie.Value, ""); err != nil {
		t.Fatal(err)
	}
	assertUnconfigured(gitProject, report)
	cookie, _ := loginRequest(t, app, account.Username)
	// 保存单个项目只会为当前项目补齐设置。
	if err := service.InitializeDesktopTaskProjects(t.Context(), cookie.Value, gitProject.ID); err != nil {
		t.Fatal(err)
	}
	assertUnconfigured(report)
	for range 2 {
		if err := service.InitializeDesktopTaskProjects(context.Background(), cookie.Value, ""); err != nil {
			t.Fatal(err)
		}
	}
	response := apiRequest(app, "GET", "/api/projects/"+gitProject.ID+"/bots/resolve?delivery=worktree_output&review_policy=human", "", cookie, "")
	var resolution taskflow.BotResolution
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &resolution) != nil || resolution.ConfigVersion != 1 || resolution.Bots["work"].ID == "" {
		t.Fatalf("未打开设置时，新建任务预检未通过：HTTP %d %s", response.Code, response.Body.String())
	}
	for _, project := range []Project{gitProject, report} {
		config, err := store.ProjectTaskConfig(project.ID)
		if err != nil || config.Version != 1 || len(config.AdminIDs) != 1 || !config.IsAdmin(account.ID) || config.WorkBot == "" {
			t.Fatalf("defaults not saved once: %+v %v", config, err)
		}
		if project.ID == gitProject.ID {
			if config.Remote != "upstream-repo" || config.Upstream != "refs/heads/integration" || config.Target != "refs/heads/desktop-target" {
				t.Fatalf("tracking branch settings not preserved: %+v", config)
			}
		} else if config.Remote != "" || config.Upstream != "" || config.Target != "" {
			t.Fatalf("guessed Git configuration for a report project: %+v", config)
		}
	}
	flow := &taskflow.Store{DB: store.db, Access: store}
	if !flow.CanEditPlanning(member.ID, gitProject.ID) || flow.CanEditPlanning(reader.ID, gitProject.ID) || flow.Allowed(member.ID, gitProject.ID, "review", "") {
		t.Fatal("automatic initialization changed the existing editor/reader distinction")
	}
	if saved, err := store.ProjectTaskConfig(configured.ID); err != nil || saved.Version != 1 || !saved.IsAdmin(member.ID) || saved.IsAdmin(account.ID) || saved.Target != "refs/heads/unchanged" {
		t.Fatalf("existing settings were altered: %+v %v", saved, err)
	}
	assertUnconfigured(outside, archived)
}

func TestDesktopTaskInitializationRechecksSnapshot(t *testing.T) {
	store := testStore(t)
	account := testUser(t, store, "snapshot-account")
	member := testUser(t, store, "snapshot-member")
	project := testProject(t, store, account, member)
	token, identity, err := store.login(account.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	projects, err := store.desktopTaskProjects(ctx, account.ID, project.ID)
	if err != nil || len(projects) != 1 {
		t.Fatalf("expected project candidate: %v, %v", projects, err)
	}
	previous := projects[0]
	defaults := TaskRepositoryDefaults{Remote: "old-remote", Upstream: "refs/heads/old-upstream", Target: "refs/heads/old-target"}
	assertUnconfigured := func() {
		t.Helper()
		if _, err := store.ProjectTaskConfig(project.ID); !errors.Is(err, taskflow.ErrNotConfigured) {
			t.Fatalf("stale data configured the project: %v", err)
		}
	}
	project.Path = t.TempDir()
	if _, err := store.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	if err := store.initializeDesktopTaskProject(ctx, previous, account.ID, identity.TokenHash, defaults); err != nil {
		t.Fatal(err)
	}
	assertUnconfigured()

	current := desktopTaskProject{project.ID, project.Path}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := store.initializeDesktopTaskProject(cancelled, current, account.ID, identity.TokenHash, defaults); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled initialization: %v", err)
	}
	assertUnconfigured()

	project.MemberOwnAccess[account.ID] = "read-only"
	if _, err := store.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	if err := store.initializeDesktopTaskProject(ctx, current, account.ID, identity.TokenHash, defaults); err != nil {
		t.Fatal(err)
	}
	assertUnconfigured()
	project.MemberOwnAccess[account.ID] = "create"
	if _, err := store.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	if err := store.logout(tokenHash(token)); err != nil {
		t.Fatal(err)
	}
	if err := store.initializeDesktopTaskProject(ctx, current, account.ID, identity.TokenHash, defaults); err != nil {
		t.Fatal(err)
	}
	assertUnconfigured()

	service := &Service{Store: store}
	newToken, newIdentity, err := store.login(member.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.InitializeDesktopTaskProjects(ctx, newToken, project.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.initializeDesktopTaskProject(ctx, current, member.ID, newIdentity.TokenHash, defaults); err != nil {
		t.Fatal(err)
	}
	saved, err := store.ProjectTaskConfig(project.ID)
	if err != nil || saved.Version != 1 || !saved.IsAdmin(member.ID) || saved.IsAdmin(account.ID) || saved.Remote != "" {
		t.Fatalf("new project/session defaults: %+v, %v", saved, err)
	}
	manual := taskflow.ProjectConfig{Project: project.ID, AdminIDs: []string{account.ID}, Target: "refs/heads/manual"}
	if _, err := store.ConfigureProjectTasks(manual); !errors.Is(err, taskflow.ErrConflict) {
		t.Fatalf("manual first save should get the retryable version conflict: %v", err)
	}
	manual.Version = saved.Version
	if updated, err := store.ConfigureProjectTasks(manual); err != nil || updated.Version != 2 || !updated.IsAdmin(account.ID) || updated.Target != manual.Target {
		t.Fatalf("manual retry: %+v, %v", updated, err)
	}
}
