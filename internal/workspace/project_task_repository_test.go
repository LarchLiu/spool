package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestProjectTaskRepository(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "repository-owner")
	p := testProject(t, s, owner)
	remote := t.TempDir()
	sessionFileGit(t, remote, "init", "-b", "integration")
	sessionFileGit(t, remote, "commit", "--allow-empty", "-m", "initial")
	sessionFileGit(t, p.Path, "clone", "--origin", "team", remote, ".")
	sessionFileGit(t, p.Path, "branch", "-m", "local-target")
	// This branch exists on the remote but has never been fetched by the project.
	sessionFileGit(t, remote, "branch", "release/new")
	info, err := s.ProjectTaskRepository(context.Background(), p.ID, "")
	if err != nil || !info.Repository || !slices.Equal(info.Remotes, []string{"team"}) || !slices.Equal(info.Branches, []string{"refs/heads/local-target"}) || !slices.Equal(info.RemoteBranches, []string{"refs/heads/integration", "refs/heads/release/new"}) {
		t.Fatalf("repository choices: %+v %v", info, err)
	}
	if info.Defaults != (TaskRepositoryDefaults{Remote: "team", Upstream: "refs/heads/integration", Target: "refs/heads/local-target"}) || info.Warning != "" {
		t.Fatalf("tracking defaults: %+v", info)
	}
	if output := sessionFileGit(t, p.Path, "branch", "--show-current"); strings.TrimSpace(output) != "local-target" {
		t.Fatalf("listing branches changed HEAD: %s", output)
	}
	for _, input := range []string{"missing", "--upload-pack=unexpected", remote} {
		unknown, err := s.ProjectTaskRepository(context.Background(), p.ID, input)
		if err != nil || unknown.Warning != "Configured remote is unavailable" || len(unknown.RemoteBranches) != 0 || len(unknown.Remotes) != 1 {
			t.Fatalf("unknown remote was used as a Git argument: %+v %v", unknown, err)
		}
	}
	sessionFileGit(t, p.Path, "remote", "set-url", "team", remote+"/missing")
	info, err = s.ProjectTaskRepository(context.Background(), p.ID, "team")
	if err != nil || info.Warning == "" || !slices.Equal(info.RemoteBranches, []string{"refs/heads/integration"}) {
		t.Fatalf("offline repository should retain fetched choices: %+v %v", info, err)
	}
	sessionFileGit(t, p.Path, "checkout", "--detach")
	info, err = s.ProjectTaskRepository(context.Background(), p.ID, "team")
	if err != nil || info.Defaults.Target != "" || len(info.Branches) != 1 {
		t.Fatalf("detached HEAD must not invent a target: %+v %v", info, err)
	}
}

func TestTaskRepositoryDefaultsWithoutTracking(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "git-defaults-owner")
	p := testProject(t, s, owner)
	remote := t.TempDir()
	sessionFileGit(t, remote, "init", "-b", "integration")
	sessionFileGit(t, remote, "commit", "--allow-empty", "-m", "initial")
	sessionFileGit(t, p.Path, "clone", "--origin", "team", remote, ".")
	sessionFileGit(t, p.Path, "switch", "-c", "local-target")
	// 本地初始化不得通过列表查询猜测上游或依赖远程可用。
	sessionFileGit(t, p.Path, "remote", "set-url", "team", remote+"/missing")
	token, _, err := s.login(owner.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{Store: s}
	if err := service.InitializeDesktopTaskProjects(t.Context(), token, p.ID); err != nil {
		t.Fatal(err)
	}
	config, err := s.ProjectTaskConfig(p.ID)
	if err != nil || config.Remote != "team" || config.Target != "refs/heads/local-target" || config.Upstream != "" {
		t.Fatalf("local defaults: %+v, %v", config, err)
	}
	info, err := s.ProjectTaskRepository(t.Context(), p.ID, "")
	if err != nil || info.Defaults.Remote != config.Remote || info.Defaults.Target != config.Target || info.Warning == "" {
		t.Fatalf("settings did not use the same local defaults: %+v, %v", info, err)
	}
}

func TestProjectTaskRepositoryAccessAndNonGit(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "git-choices-owner")
	outsider := testUser(t, s, "git-choices-outsider")
	p := testProject(t, s, owner)
	a := NewApp(s, &fakeRunner{}, "", "")
	defer a.Close()
	path := "/api/projects/" + p.ID + "/task-repository"
	if response := apiRequest(a, http.MethodGet, path, "", nil, ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous repository access: %d", response.Code)
	}
	cookie, csrf := loginRequest(t, a, outsider.Username)
	if response := apiRequest(a, http.MethodGet, path, "", cookie, csrf); response.Code != http.StatusNotFound {
		t.Fatalf("outsider repository access: %d", response.Code)
	}
	cookie, csrf = loginRequest(t, a, owner.Username)
	response := apiRequest(a, http.MethodGet, path, "", cookie, csrf)
	var info TaskRepositoryInfo
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &info) != nil || info.Repository || info.Remotes == nil || info.Branches == nil || info.RemoteBranches == nil || info.Defaults != (TaskRepositoryDefaults{}) {
		t.Fatalf("non-Git project acquired fictional defaults: %d %s", response.Code, response.Body.String())
	}
}
