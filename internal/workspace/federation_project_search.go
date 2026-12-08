package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	chatmodel "spool/internal/model"
)

const (
	federationProjectSearchWorkers    = 4
	federationProjectSearchTimeout    = 25 * time.Second
	federationProjectDirectoryTimeout = 10 * time.Second
	federationProjectDirectoryPages   = 64
	federationProjectSearchIssueLimit = 20
)

type federationProjectTarget struct {
	Server     string `json:"server"`
	ServerName string `json:"server_name"`
	ID         string `json:"id"`
	Name       string `json:"name"`
}

type federationProjectMatch struct {
	federationProjectTarget
	CanCreate bool                     `json:"can_create"`
	Summary   *chatmodel.EntitySummary `json:"summary,omitempty"`
	Match     string                   `json:"match,omitempty"`
}

func (p federationProjectMatch) key() string {
	if p.Match == "exact" {
		return "0:" + p.Server + ":" + p.ID
	}
	return "1:" + p.Server + ":" + p.ID
}

type federationProjectSearchIssue struct {
	Server     string `json:"server"`
	ServerName string `json:"server_name"`
	Reason     string `json:"reason"`
}

type federationProjectSearchResult struct {
	Items      []federationProjectMatch       `json:"items"`
	Next       string                         `json:"next"`
	Complete   bool                           `json:"complete"`
	IssueCount int                            `json:"issue_count,omitempty"`
	Issues     []federationProjectSearchIssue `json:"issues,omitempty"`
	Resolution string                         `json:"resolution,omitempty"`
	Selection  *federationProjectTarget       `json:"selection,omitempty"`
}

type federationProjectDirectory struct {
	federationCodeModeServer
	generation string
	ready      bool
}

func (a *App) searchFederationProjects(ctx context.Context, grant agentMCPGrant, request remoteAgentOperation) (json.RawMessage, error) {
	if err := a.authorizeFederationCodeMode(grant, "projects"); err != nil {
		return nil, err
	}
	query := strings.TrimSpace(request.Query)
	if len(request.Query) > 256 || len(request.Before) > 256 {
		return nil, errors.New("Project name or directory cursor is too long")
	}
	if request.Server != "" && request.Server != localAgentServer && !chatmodel.ValidID(request.Server) {
		return nil, errFederationDenied
	}
	if request.Query != "" && query == "" {
		return nil, errors.New("Project name search requires a non-blank query")
	}

	user := grant.identity.User.ID
	directories, err := a.federationProjectDirectories(user, request.Server)
	if err != nil {
		return nil, err
	}
	if request.Server != "" && request.Server != localAgentServer && len(directories) == 0 {
		return nil, errFederationDenied
	}

	// 只访问已授权的直接对端。项目名在主宿主匹配，不在网络上传递查询词。
	searchCtx, cancel := context.WithTimeout(ctx, federationProjectSearchTimeout)
	defer cancel()
	type directoryResult struct {
		items  []federationProjectMatch
		reason string
	}
	results := make([]directoryResult, len(directories))
	var workers sync.WaitGroup
	workerCount := min(federationProjectSearchWorkers, len(directories))
	for worker := range workerCount {
		workers.Go(func() {
			for i := worker; i < len(directories); i += workerCount {
				directory := directories[i]
				if !directory.ready {
					results[i].reason = "route_unavailable"
					continue
				}
				pageCtx, stop := context.WithTimeout(searchCtx, federationProjectDirectoryTimeout)
				matches, err := a.readFederationProjectDirectory(pageCtx, grant, directory.federationCodeModeServer, query, "")
				switch {
				case pageCtx.Err() != nil:
					results[i].items, results[i].reason = matches, "timeout"
				case err != nil:
					results[i].items, results[i].reason = matches, "directory_unavailable"
				default:
					results[i].items = matches
				}
				stop()
			}
		})
	}
	workers.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := a.authorizeFederationCodeMode(grant, "projects"); err != nil {
		return nil, err
	}

	var items []federationProjectMatch
	if request.Server == "" || request.Server == localAgentServer {
		projects, err := a.store.UserProjects(user)
		if err != nil {
			return nil, err
		}
		items = appendProjectMatches(items, federationCodeModeServer{ID: localAgentServer, Name: "Local"}, projects, query)
	}
	current, err := a.federationProjectDirectories(user, request.Server)
	if err != nil {
		return nil, err
	}
	// Compare both directions against the current authorized scope. A newly
	// available peer may have another exact match, even if all old reads worked.
	byID := make(map[string]federationProjectDirectory, len(current))
	for _, directory := range current {
		byID[directory.ID] = directory
	}
	result := federationProjectSearchResult{Complete: true}
	issue := func(directory federationProjectDirectory, reason string) {
		result.Complete = false
		result.IssueCount++
		if directory.ID != "" && len(result.Issues) < federationProjectSearchIssueLimit {
			result.Issues = append(result.Issues, federationProjectSearchIssue{directory.ID, directory.Name, reason})
		}
	}
	for i, directory := range directories {
		latest, allowed := byID[directory.ID]
		// Never return metadata for a directory outside the current scope.
		if !allowed {
			issue(federationProjectDirectory{}, "")
			continue
		}
		delete(byID, directory.ID)
		entry := results[i]
		if latest.generation != directory.generation || latest.ready != directory.ready {
			entry.reason = "route_changed"
		} else {
			items = append(items, entry.items...)
		}
		if entry.reason != "" {
			issue(latest, entry.reason)
		}
	}
	for _, directory := range current {
		if _, added := byID[directory.ID]; added {
			issue(directory, "directory_added")
		}
	}
	if query != "" {
		var exact *federationProjectMatch
		count := 0
		for i := range items {
			if items[i].Match == "exact" {
				exact, count = &items[i], count+1
			}
		}
		switch {
		case !result.Complete:
			result.Resolution = "incomplete"
		case count > 1:
			result.Resolution = "ambiguous"
		case count == 1 && exact.CanCreate:
			selection := exact.federationProjectTarget
			result.Resolution, result.Selection = "unique", &selection
		case count == 1:
			result.Resolution = "read_only"
		case len(items) != 0:
			result.Resolution = "fuzzy"
		default:
			result.Resolution = "not_found"
		}
	}
	// 去掉空页的壳，为完整性、目标和失败信息留出真实的 JSON 字节数。
	result.Items = []federationProjectMatch{}
	envelope, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	const emptyPage = `{"items":[],"next":""}`
	page, err := federationCodeModePageWithin(items, request.federationAgentPayload, federationProjectMatch.key, nil,
		federationCodeModeMaxResult-len(envelope)+len(emptyPage))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(page, &result); err != nil {
		return nil, err
	}
	return marshalFederationCodeMode(result)
}

func (a *App) federationProjectDirectories(user, server string) ([]federationProjectDirectory, error) {
	if server == localAgentServer {
		return nil, nil
	}
	peers, err := a.store.FederationPeers()
	if err != nil {
		return nil, err
	}
	var directories []federationProjectDirectory
	for _, peer := range peers {
		if !peer.allows(user) || peer.Transport == "" || server != "" && server != peer.ID {
			continue
		}
		directories = append(directories, federationProjectDirectory{
			federationCodeModeServer: federationCodeModeServer{ID: peer.ID, Name: chatmodel.Clip(peer.Name, 120)},
			generation:               peer.generation, ready: a.federationCodeModeRoute(peer, user),
		})
	}
	return directories, nil
}

func appendProjectMatches(items []federationProjectMatch, server federationCodeModeServer, projects []Project, query string) []federationProjectMatch {
	foldedQuery := strings.ToLower(query)
	for _, project := range projects {
		if project.Archived || !chatmodel.ValidID(project.ID) {
			continue
		}
		name := strings.TrimSpace(project.Name)
		match := ""
		if query != "" {
			switch {
			case strings.EqualFold(name, query):
				match = "exact"
			case strings.Contains(strings.ToLower(name), foldedQuery):
				match = "fuzzy"
			default:
				continue
			}
		}
		item := federationProjectMatch{
			federationProjectTarget: federationProjectTarget{Server: server.ID, ServerName: server.Name, ID: project.ID, Name: chatmodel.Clip(name, 120)},
			CanCreate:               project.CanCreate != nil && *project.CanCreate, Match: match,
		}
		if project.Summary != nil {
			summary := *project.Summary
			summary.Text, _ = clipCodeModeJSONText(summary.Text, 4<<10)
			item.Summary = &summary
		}
		items = append(items, item)
	}
	return items
}

// 审批卡从已授权的目录取项目名，不信任模型提供的显示文字。
// 旧端目录不可用时仍可显示项目 ID；实际执行继续在目标处验权。
func (a *App) remoteAgentProjectName(ctx context.Context, grant agentMCPGrant, server, id string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	matches, err := a.readFederationProjectDirectory(ctx, grant, federationCodeModeServer{ID: server}, "", id)
	if err != nil || len(matches) == 0 || a.authorizeFederationCodeMode(grant, "projects") != nil {
		return ""
	}
	return matches[0].Name
}

func (a *App) readFederationProjectDirectory(ctx context.Context, grant agentMCPGrant, server federationCodeModeServer, query, stopAtID string) ([]federationProjectMatch, error) {
	var items []federationProjectMatch
	request := remoteAgentOperation{Server: server.ID, federationAgentPayload: federationAgentPayload{Operation: "projects", Limit: 50}}
	for range federationProjectDirectoryPages {
		if err := ctx.Err(); err != nil {
			return items, err
		}
		body, err := a.callAgentCodeModeTarget(ctx, grant, request)
		if err != nil {
			return items, err
		}
		var page struct {
			Items []Project `json:"items"`
			Next  string    `json:"next"`
		}
		if err := json.Unmarshal(body, &page); err != nil || page.Items == nil {
			return nil, errors.New("Invalid project directory response")
		}
		for _, project := range page.Items {
			if !chatmodel.ValidID(project.ID) || project.ID <= request.Before {
				return nil, errors.New("Invalid project directory order")
			}
			request.Before = project.ID
			if stopAtID != "" {
				if project.ID == stopAtID {
					return appendProjectMatches(nil, server, []Project{project}, ""), nil
				}
				if project.ID > stopAtID {
					return nil, nil
				}
			}
		}
		if stopAtID == "" {
			items = appendProjectMatches(items, server, page.Items, query)
		}
		if page.Next == "" {
			return items, nil
		}
		if len(page.Items) == 0 || page.Next != request.Before {
			return nil, errors.New("Invalid project directory continuation")
		}
	}
	return items, errors.New("Project directory exceeds the search page limit")
}
