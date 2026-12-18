package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func setupDelegationWorktree(t *testing.T, project Project, name string) string {
	t.Helper()
	if _, err := os.Stat(filepath.Join(project.Path, ".git")); os.IsNotExist(err) {
		sessionFileGit(t, project.Path, "init")
		writeSessionFile(t, project.Path, "tracked.txt", "original\n")
		sessionFileGit(t, project.Path, "add", "tracked.txt")
		sessionFileGit(t, project.Path, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "initial")
	}
	dir := filepath.Join(t.TempDir(), name)
	sessionFileGit(t, project.Path, "worktree", "add", "-b", name, dir)
	return canonicalDirectory(dir)
}

func TestDelegationWorkspaceListingDistinguishesEmptyFromGitFailure(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	project := testProject(t, s)
	ctx := t.Context()
	assertEmpty := func() {
		t.Helper()
		page, err := s.delegationWorkspacePage(ctx, project, "", 0)
		if err != nil || page.Items == nil || len(page.Items) != 0 || page.Next != "" {
			t.Fatalf("empty workspace page expected: %+v (%v)", page, err)
		}
	}
	assertEmpty() // 普通目录不必是 Git worktree。
	sessionFileGit(t, project.Path, "init")
	assertEmpty() // 尚无初始提交时，也能正确返回没有其他工作区。
	// 保留 .git 标记，但让 Git 无法打开工作区。
	if err := os.Remove(filepath.Join(project.Path, ".git", "HEAD")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.delegationWorkspacePage(ctx, project, "", 0); !errors.Is(err, errDelegationWorktreeListing) {
		t.Fatalf("Git failure was treated as an empty workspace page: %v", err)
	}
}

func TestDelegationWorkspaceListingPropagatesInternalTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell to simulate a stalled Git operation")
	}
	s := testStore(t)
	project := testProject(t, s)
	sessionFileGit(t, project.Path, "init")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexec /bin/sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx := t.Context()
	_, err := s.delegationWorkspacePage(ctx, project, "", 0)
	if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Fatalf("Git's internal timeout should not look like an empty workspace page: %v (caller context: %v)", err, ctx.Err())
	}
}

func TestLocalDelegationSelectsAndKeepsExistingWorktree(t *testing.T) {
	localSessionHomes(t)
	runner := &localDelegationTestRunner{started: make(chan agent.AgentRequest, 4), first: make(chan struct{})}
	close(runner.first)
	m := newLocalDelegationFixture(t, runner)
	project, _ := m.a.store.Project(m.project)
	dir := setupDelegationWorktree(t, project, "review-checkout")
	private := testProject(t, m.a.store)
	setupDelegationWorktree(t, private, "private-checkout")
	params := map[string]string{"server": localAgentServer, "project": project.ID}
	body := m.execute(t, "workspaces", params, nil).data(t)
	var page delegationWorkspacePage
	if err := json.Unmarshal(body, &page); err != nil || len(page.Items) != 1 || page.Items[0].Name != "review-checkout" || strings.Contains(string(body), dir) {
		t.Fatalf("unexpected workspace catalog: %s (%v)", body, err)
	}
	selected := page.Items[0].ID
	params["project"] = private.ID
	if r := m.execute(t, "workspaces", params, nil); !r.Result.IsError {
		t.Fatal("workspace catalog exposed a project the caller cannot access")
	}
	delegate := func(request, backend, message, workspace, conversation string, approve bool) federationCodeModeResponse {
		t.Helper()
		input := map[string]any{"server": localAgentServer, "project": project.ID, "agent": backend, "request_id": request, "message": message, "wait_seconds": 5}
		if workspace != "" {
			input["workspace_id"] = workspace
		}
		if conversation != "" {
			input["conversation_id"] = conversation
		}
		if approve {
			return m.execute(t, "delegate", input, allowFederationCodeMode)
		}
		return m.execute(t, "delegate", input, nil)
	}
	var implementation, review, continuation remoteAgentMCPTask
	body = delegate("wt-implementation", "codex", "Implement", selected, "", true).data(t)
	if err := json.Unmarshal(body, &implementation); err != nil || implementation.WorkspaceID != selected || implementation.Status != "completed" {
		t.Fatalf("implementation: %s (%v)", body, err)
	}
	body = delegate("wt-review", "claude", "Review", selected, "", true).data(t)
	if err := json.Unmarshal(body, &review); err != nil || review.WorkspaceID != selected || review.Text != "Review: a generated report" || review.Conversation == implementation.Conversation {
		t.Fatalf("review: %s (%v)", body, err)
	}
	body = delegate("wt-continue", "claude", "Continue", "", review.Conversation, true).data(t)
	if err := json.Unmarshal(body, &continuation); err != nil || continuation.WorkspaceID != selected || continuation.Conversation != review.Conversation || continuation.Status != "completed" {
		t.Fatalf("continue: %s (%v)", body, err)
	}
	for range 3 {
		if req := <-runner.started; req.WorkingDirectory != dir {
			t.Fatalf("provider was launched in %q, want %q", req.WorkingDirectory, dir)
		}
	}
	if current, err := m.a.store.resolveDelegationWorkspace(t.Context(), project, selected); err != nil || current.Directory != dir {
		t.Fatalf("task completion did not preserve the registered worktree: %+v %v", current, err)
	}
	if _, err := os.Stat(filepath.Join(project.Path, "report.txt")); !os.IsNotExist(err) {
		t.Fatalf("explicit worktree changed the default project directory: %v", err)
	}
	cookie, csrf := loginRequest(t, m.a, m.identity.User.Username)
	resp := apiRequest(m.a, "GET", "/api/chats/"+review.Conversation+"/git", "", cookie, csrf)
	var status workspaceGitView
	if err := json.Unmarshal(resp.Body.Bytes(), &status); resp.Code != http.StatusOK || err != nil || status.Writable || !strings.Contains(resp.Body.String(), "report.txt") {
		t.Fatalf("child Git view: %d %s (%v)", resp.Code, resp.Body.String(), err)
	}
	if rejected := delegate("invalid-path", "codex", "Implement", dir, "", false); !rejected.Result.IsError {
		t.Fatal("accepted an absolute path instead of an opaque ID")
	}
	sessionFileGit(t, project.Path, "worktree", "remove", "--force", dir)
	for _, conversation := range []string{"", review.Conversation} {
		if rejected := delegate("missing-wt", "claude", "Review", selected, conversation, false); !rejected.Result.IsError {
			t.Fatal("a removed worktree fell back to another directory")
		}
	}
}

func TestLocalDelegationRejectsDirectoryReplacementAfterApproval(t *testing.T) {
	t.Parallel()
	m := newLocalDelegationFixture(t, &fakeRunner{})
	project, _ := m.a.store.Project(m.project)
	response := m.execute(t, "delegate", map[string]string{"server": "local", "project": m.project, "agent": "codex", "message": "Implement", "request_id": "replaced-dir"}, func(chatmodel.ApprovalRequest) bool {
		old := filepath.Join(t.TempDir(), "old-directory")
		if err := os.Rename(project.Path, old); err != nil {
			t.Error(err)
			return false
		}
		if err := os.Mkdir(project.Path, 0700); err != nil {
			t.Error(err)
			return false
		}
		return true
	})
	if !response.Result.IsError || !strings.Contains(response.Result.Content[0].Text, "workspace is unavailable") {
		t.Fatalf("changed directory inherited confirmation: %+v", response.Result)
	}
}
