package agent

import (
	"context"
	"sync"
)

// 只并发查找目录元信息，不读取无关节点的正文、状态或模型。
// 找到目标后重新核验祖先链的父目录与 Host 地址，缓存和搜索结果都不是授权。
func dshVerifySubagentTarget(ctx context.Context, c *dshClient, rootID, targetID string) (DSHSubagent, error) {
	type link struct {
		parent string
		entry  dshCatalogEntry
	}
	type branch struct {
		id   string
		path []link
	}
	type result struct {
		branch  branch
		entries []dshCatalogEntry
		err     error
	}
	verify := func(path []link) (DSHSubagent, error) {
		for _, edge := range path {
			entries, _, err := dshReadSubagentProjection(ctx, c, edge.parent)
			if err != nil {
				return DSHSubagent{}, err
			}
			matches := 0
			for _, entry := range entries {
				if entry.ID == edge.entry.ID {
					if entry.Mode != edge.entry.Mode {
						return DSHSubagent{}, ErrDSHSubagentUnauthorized
					}
					matches++
				}
			}
			if matches != 1 {
				return DSHSubagent{}, ErrDSHSubagentUnauthorized
			}
			if _, _, err := dshVerifySubagentPage(ctx, c, edge.parent, edge.entry.ID, edge.entry.Mode); err != nil {
				return DSHSubagent{}, err
			}
		}
		edge := path[len(path)-1]
		state, err := dshReadSubagentState(ctx, c, targetID)
		if err != nil {
			return DSHSubagent{}, err
		}
		if _, _, err := dshReadSubagentProjection(ctx, c, targetID); err != nil {
			return DSHSubagent{}, err
		}
		return DSHSubagent{ID: targetID, ParentID: edge.parent, RootID: rootID, Depth: len(path),
			Mode: edge.entry.Mode, Name: edge.entry.Name, Label: edge.entry.Label, CreatedAt: edge.entry.CreatedAt,
			Active: state.Active, Running: state.Running || dshQueueHasWork(state.Queue) || len(state.PendingInput) != 0,
			CanInterrupt: true, cursor: state.Cursor}, nil
	}
	if !validDSHID(rootID) || !validDSHID(targetID) || rootID == targetID {
		return DSHSubagent{}, ErrDSHSubagentUnauthorized
	}
	frontier := []branch{{id: rootID}}
	visited := map[string]bool{rootID: true}
	for depth := 1; depth <= dshSubagentMaxDepth && len(frontier) != 0; depth++ {
		searchCtx, cancel := context.WithCancel(ctx)
		jobs := make(chan branch, len(frontier))
		results := make(chan result, len(frontier))
		for _, item := range frontier {
			jobs <- item
		}
		close(jobs)
		var wg sync.WaitGroup
		for range min(8, len(frontier)) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for item := range jobs {
					if searchCtx.Err() != nil {
						return
					}
					entries, _, err := dshReadSubagentProjection(searchCtx, c, item.id)
					results <- result{branch: item, entries: entries, err: err}
				}
			}()
		}
		var next []branch
		var found []link
		var searchErr error
	search:
		for range frontier {
			select {
			case <-ctx.Done():
				searchErr = ctx.Err()
				break search
			case item := <-results:
				if item.err != nil {
					if item.branch.id == rootID {
						searchErr = item.err
						break search
					}
					continue
				}
				for _, entry := range item.entries {
					if entry.Mode != "continuable" && entry.Mode != "one-shot" {
						continue
					}
					path := append(append([]link{}, item.branch.path...), link{parent: item.branch.id, entry: entry})
					if entry.ID == targetID {
						found = path
						break search
					}
					if !visited[entry.ID] {
						visited[entry.ID] = true
						next = append(next, branch{id: entry.ID, path: path})
					}
				}
			}
		}
		cancel()
		wg.Wait()
		if searchErr != nil {
			return DSHSubagent{}, searchErr
		}
		if found != nil {
			return verify(found)
		}
		frontier = next
	}
	return DSHSubagent{}, ErrDSHSubagentUnauthorized
}
