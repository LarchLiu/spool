package workspace

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

type TaskRepositoryDefaults struct {
	Remote   string `json:"remote"`
	Upstream string `json:"upstream"`
	Target   string `json:"target"`
}

// TaskRepositoryInfo exposes names and refs, never remote URLs or credentials.
type TaskRepositoryInfo struct {
	Repository     bool                   `json:"repository"`
	Remotes        []string               `json:"remotes"`
	Branches       []string               `json:"branches"`
	Remote         string                 `json:"remote"`
	RemoteBranches []string               `json:"remote_branches"`
	Defaults       TaskRepositoryDefaults `json:"defaults"`
	Warning        string                 `json:"warning,omitempty"`
}

func emptyTaskRepositoryInfo() TaskRepositoryInfo {
	return TaskRepositoryInfo{Remotes: []string{}, Branches: []string{}, RemoteBranches: []string{}}
}

// readLocalTaskRepository 只读取本地远程名称和引用，不会联系远程仓库。
func readLocalTaskRepository(ctx context.Context, path string) (TaskRepositoryInfo, []string, error) {
	info := emptyTaskRepositoryInfo()
	if err := ctx.Err(); err != nil {
		return info, nil, err
	}
	if _, common := gitWorkspace(path); common == "" {
		return info, nil, nil
	}
	info.Repository = true
	run := func(args ...string) ([]byte, error) { return readWorkspaceGit(ctx, path, 4*1024*1024, args...) }
	body, err := run("remote")
	if err != nil {
		return info, nil, fmt.Errorf("Git repository information is unavailable")
	}
	for _, name := range strings.Fields(string(body)) {
		if !strings.HasPrefix(name, "-") {
			info.Remotes = append(info.Remotes, name)
		}
	}
	sort.Strings(info.Remotes)
	body, err = run("for-each-ref", "--format=%(refname)%00%(symref)%00%(upstream:remotename)%00%(upstream:remoteref)", "refs/heads/", "refs/remotes/")
	if err != nil {
		return info, nil, fmt.Errorf("Git repository information is unavailable")
	}
	refs := strings.Split(strings.TrimSpace(string(body)), "\n")
	head, _ := run("symbolic-ref", "--quiet", "HEAD")
	if err := ctx.Err(); err != nil {
		return info, nil, err
	}
	current := strings.TrimSpace(string(head))
	for _, line := range refs {
		parts := strings.Split(line, "\x00")
		if len(parts) != 4 || !strings.HasPrefix(parts[0], "refs/heads/") {
			continue
		}
		info.Branches = append(info.Branches, parts[0])
		if parts[0] == current {
			info.Defaults.Target = current
			if slices.Contains(info.Remotes, parts[2]) && strings.HasPrefix(parts[3], "refs/heads/") {
				info.Defaults.Remote, info.Defaults.Upstream = parts[2], parts[3]
			}
		}
	}
	if info.Defaults.Remote == "" && len(info.Remotes) == 1 {
		info.Defaults.Remote = info.Remotes[0]
	}
	return info, refs, nil
}

func (s *Store) ProjectTaskRepository(ctx context.Context, project, remote string) (TaskRepositoryInfo, error) {
	p, err := s.Project(project)
	if err != nil {
		return emptyTaskRepositoryInfo(), err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	info, refs, err := readLocalTaskRepository(ctx, p.Path)
	if err != nil || !info.Repository {
		return info, err
	}
	if remote == "" {
		remote = info.Defaults.Remote
	} else if !slices.Contains(info.Remotes, remote) {
		info.Remote, info.Warning = remote, "Configured remote is unavailable"
		return info, nil
	}
	info.Remote = remote
	if remote == "" {
		return info, ctx.Err()
	}
	known := map[string]bool{}
	remoteHead := ""
	for _, line := range refs {
		parts := strings.Split(line, "\x00")
		prefix := "refs/remotes/" + remote + "/"
		if len(parts) != 4 || !strings.HasPrefix(parts[0], prefix) {
			continue
		}
		if parts[1] != "" {
			if parts[0] == prefix+"HEAD" && strings.HasPrefix(parts[1], prefix) {
				remoteHead = "refs/heads/" + strings.TrimPrefix(parts[1], prefix)
			}
			continue
		}
		known["refs/heads/"+strings.TrimPrefix(parts[0], prefix)] = true
	}
	// Read remote refs without fetching, switching branches, or changing the worktree.
	body, err := readWorkspaceGit(ctx, p.Path, 4*1024*1024, "ls-remote", "--heads", "--", remote)
	if err == nil {
		known = map[string]bool{}
		for _, line := range strings.Split(string(body), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && strings.HasPrefix(fields[1], "refs/heads/") {
				known[fields[1]] = true
			}
		}
	} else {
		if ctx.Err() != nil {
			return info, ctx.Err()
		}
		info.Warning = "Remote branches could not be refreshed. Showing locally known branches."
	}
	for branch := range known {
		info.RemoteBranches = append(info.RemoteBranches, branch)
	}
	sort.Strings(info.RemoteBranches)
	if remote != info.Defaults.Remote {
		info.Defaults.Upstream = ""
	}
	info.Defaults.Remote = remote
	if info.Defaults.Upstream == "" {
		if known[info.Defaults.Target] {
			info.Defaults.Upstream = info.Defaults.Target
		} else if known[remoteHead] {
			info.Defaults.Upstream = remoteHead
		}
	}
	return info, nil
}
