package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	chatmodel "spool/internal/model"
)

type delegationWorkspace struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Directory string `json:"-"`
}

type delegationWorkspacePage struct {
	Items []delegationWorkspace `json:"items"`
	Next  string                `json:"next,omitempty"`
}

var (
	errDelegationWorkspaceUnavailable = errors.New("The selected workspace is unavailable in this project")
	errDelegationWorktreeListing      = errors.New("Could not list the project's Git worktrees")
)

func (s *Store) defaultDelegationWorkspace(project Project) (delegationWorkspace, error) {
	if !filepath.IsAbs(project.Path) {
		return delegationWorkspace{}, errDelegationWorkspaceUnavailable
	}
	dir := canonicalDirectory(project.Path)
	if dir == "" || s.protectedServicePath(dir) {
		return delegationWorkspace{}, errDelegationWorkspaceUnavailable
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return delegationWorkspace{}, errDelegationWorkspaceUnavailable
	}
	return delegationWorkspace{Name: "Project directory", Directory: dir}, nil
}

// Discover existing linked checkouts only. A path received from a caller is
// never used as a filesystem lookup, and checkout paths are not sent to peers.
func (s *Store) delegationWorktrees(ctx context.Context, project Project, base delegationWorkspace) ([]delegationWorkspace, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, common := gitWorkspace(base.Directory)
	if root == "" || s.protectedServicePath(common) {
		return nil, nil
	}
	if common == "" {
		// 已有 .git 标记，但无法解析其元数据。
		return nil, errDelegationWorktreeListing
	}
	checkouts, err := listRegisteredWorktrees(ctx, base.Directory)
	if err != nil {
		// 返回明确的枚举错误，但不暴露 Git stderr 或本机路径。
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("%w: %w", errDelegationWorktreeListing, err)
		}
		return nil, errDelegationWorktreeListing
	}
	relative, err := filepath.Rel(root, base.Directory)
	if err != nil || !filepath.IsLocal(relative) {
		return nil, errDelegationWorkspaceUnavailable
	}
	projects, err := s.Projects()
	if err != nil {
		return nil, err
	}
	mappings := localSessionProjects(projects)
	seen := map[string]bool{base.Directory: true}
	var items []delegationWorkspace
	for _, checkout := range checkouts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if checkoutRoot, checkoutCommon := gitWorkspace(checkout); !sameCleanPath(checkoutRoot, checkout) || !sameCleanPath(checkoutCommon, common) {
			continue
		}
		path := canonicalDirectory(filepath.Join(checkout, relative))
		if path == "" || seen[path] || !directoryWithin(path, checkout) || s.protectedServicePath(path) || matchLocalSessionProject(path, mappings).ID != project.ID {
			continue
		}
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			continue
		}
		seen[path] = true
		key := sha256.Sum256([]byte(project.ID + "\x00" + path))
		name := filepath.Base(checkout)
		if _, branch, _ := workspaceGitState(path); branch != "" && branch != name {
			name = branch + " (" + name + ")"
		}
		items = append(items, delegationWorkspace{ID: hex.EncodeToString(key[:16]), Name: chatmodel.Clip(name, 256), Directory: path})
	}
	return items, ctx.Err()
}

func (s *Store) delegationWorkspacePage(ctx context.Context, project Project, before string, limit int) (delegationWorkspacePage, error) {
	page := delegationWorkspacePage{Items: []delegationWorkspace{}}
	if before != "" && !validDelegationWorkspaceID(before) {
		return page, errors.New("Invalid workspace page cursor")
	}
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, 50)
	base, err := s.defaultDelegationWorkspace(project)
	if err != nil {
		return page, err
	}
	items, err := s.delegationWorktrees(ctx, project, base)
	if err != nil {
		return page, err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	for _, item := range items {
		if item.ID <= before {
			continue
		}
		if len(page.Items) == limit {
			page.Next = page.Items[len(page.Items)-1].ID
			break
		}
		page.Items = append(page.Items, item)
	}
	return page, nil
}

func validDelegationWorkspaceID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (s *Store) resolveDelegationWorkspace(ctx context.Context, project Project, workspaceID string) (delegationWorkspace, error) {
	if workspaceID == "" {
		return s.defaultDelegationWorkspace(project)
	}
	if !validDelegationWorkspaceID(workspaceID) {
		return delegationWorkspace{}, errDelegationWorkspaceUnavailable
	}
	return s.findDelegationWorktree(ctx, project, func(item delegationWorkspace) bool { return item.ID == workspaceID })
}

func (s *Store) delegationWorkspaceForDirectory(ctx context.Context, project Project, directory string) (delegationWorkspace, error) {
	base, err := s.defaultDelegationWorkspace(project)
	if err != nil || directory == "" || base.Directory == filepath.Clean(directory) {
		return base, err
	}
	return s.findDelegationWorktree(ctx, project, func(item delegationWorkspace) bool { return item.Directory == filepath.Clean(directory) })
}

func (s *Store) findDelegationWorktree(ctx context.Context, project Project, matches func(delegationWorkspace) bool) (delegationWorkspace, error) {
	base, err := s.defaultDelegationWorkspace(project)
	if err != nil {
		return delegationWorkspace{}, err
	}
	items, err := s.delegationWorktrees(ctx, project, base)
	if err != nil {
		return delegationWorkspace{}, err
	}
	for _, item := range items {
		if matches(item) {
			return item, nil
		}
	}
	return delegationWorkspace{}, errDelegationWorkspaceUnavailable
}

func sameCleanPath(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if ca == cb {
		return true
	}
	ea, errA := filepath.EvalSymlinks(ca)
	eb, errB := filepath.EvalSymlinks(cb)
	if errA == nil && errB == nil {
		return filepath.Clean(ea) == filepath.Clean(eb)
	}
	return false
}
