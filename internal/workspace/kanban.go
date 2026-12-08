package workspace

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"spool/internal/kanban"
	chatmodel "spool/internal/model"
)

func (a *App) kanbanStore() *kanban.Store {
	return &kanban.Store{DB: a.store.db, Access: a.store, Changed: func() { a.store.changes.publish(changeNavigation) }}
}

func kanbanResponse(w http.ResponseWriter, value any, err error) {
	if err != nil {
		status := http.StatusUnprocessableEntity
		if errors.Is(err, kanban.ErrNotFound) {
			status = 404
		}
		if errors.Is(err, kanban.ErrPermission) {
			status = 403
		}
		if errors.Is(err, kanban.ErrConflict) {
			status = 409
		}
		apiError(w, status, err.Error())
		return
	}
	apiJSON(w, 200, value)
}

func (a *App) kanbanRoute(w http.ResponseWriter, r *http.Request, user, project string, parts []string) {
	s := a.kanbanStore()
	if len(parts) == 2 && parts[0] == "items" && r.Method == http.MethodGet {
		thread, err := s.PlanningThread(r.Context(), user, project, parts[1])
		kanbanResponse(w, thread, err)
		return
	}
	if len(parts) == 3 && parts[0] == "items" && parts[2] == "chats" {
		if r.Method == "GET" {
			a.kanbanThreadChats(w, r, user, project, parts[1])
			return
		}
		if r.Method == "POST" {
			var input struct {
				Backend chatmodel.Backend `json:"backend"`
			}
			if !decodeJSON(w, r, &input) {
				return
			}
			if input.Backend == "" {
				input.Backend = chatmodel.BackendCodex
				agents, _ := a.store.Agents()
				for _, agent := range agents {
					if agent.Enabled && agent.Installed {
						input.Backend = agent.Backend
						break
					}
				}
			}
			value, err := a.store.CreateKanbanChat(user, project, input.Backend, parts[1])
			if err == nil {
				a.store.setChatCapabilities(&value, user)
			}
			kanbanResponse(w, value, err)
			return
		}
	}
	if len(parts) == 1 && parts[0] == "export" && r.Method == "GET" {
		value, err := s.Export(user, project)
		if err == nil && r.URL.Query().Get("format") == "markdown" {
			kanbanResponse(w, map[string]string{"markdown": kanban.MarkdownExport(value)}, nil)
		} else {
			kanbanResponse(w, value, err)
		}
		return
	}
	if len(parts) == 0 && r.Method == "GET" {
		value, err := s.Board(user, project)
		filtered := []kanban.Thread{}
		q := r.URL.Query()
		for _, thread := range value.Items {
			if q.Get("active") == "true" && (thread.Archived || thread.Status == "done" || thread.Status == "canceled") {
				continue
			}
			if q.Get("item") != "" && thread.ID != q.Get("item") {
				continue
			}
			if q.Get("search") != "" && !strings.Contains(strings.ToLower(fmt.Sprintf("#%d %s %s", thread.Number, thread.Title, thread.Description)), strings.ToLower(q.Get("search"))) {
				continue
			}
			if q.Get("priority") != "" && thread.Priority != q.Get("priority") {
				continue
			}
			if q.Get("assignee") != "" && thread.Assignee != q.Get("assignee") {
				continue
			}
			if q.Get("collections") != "" {
				found := false
				for _, ref := range thread.Collections {
					for _, filter := range strings.Split(q.Get("collections"), ",") {
						found = found || ref == filter
					}
				}
				if !found {
					continue
				}
			}
			if q.Get("collection") != "" {
				found := false
				for _, ref := range thread.Collections {
					found = found || ref == q.Get("collection")
				}
				if !found {
					continue
				}
			}
			filtered = append(filtered, thread)
		}
		value.Items = filtered
		page := kanban.Paginate(value.Items, r.URL.Query().Get("after"), 100, func(i kanban.Thread) string { return i.ID })
		value.Items = page.Items
		kanbanResponse(w, struct {
			kanban.Board
			Next string `json:"next_cursor"`
		}{value, page.Next}, err)
		return
	}
	if len(parts) != 1 || r.Method != "POST" {
		apiError(w, 404, "Planning resource is unavailable")
		return
	}
	switch parts[0] {
	case "extract-items":
		var input kanban.ExtractThreads
		if !decodeJSON(w, r, &input) {
			return
		}
		value, err := s.ExtractThreads(user, project, input)
		kanbanResponse(w, value, err)
	case "copy-collection":
		var input struct {
			ID      string `json:"id"`
			Version int    `json:"version"`
		}
		if !decodeJSON(w, r, &input) {
			return
		}
		value, err := s.CopyCollection(user, project, input.ID, input.Version)
		kanbanResponse(w, value, err)
	case "import":
		var v kanban.PlanningExport
		if !decodeJSONLimit(w, r, &v, 8*1024*1024) {
			return
		}
		value, err := s.Import(user, project, v)
		kanbanResponse(w, value, err)
	case "items":
		var v kanban.Thread
		if !decodeJSON(w, r, &v) {
			return
		}
		value, err := s.SaveThread(user, project, v)
		kanbanResponse(w, value, err)
	case "collections":
		var v kanban.Collection
		if !decodeJSON(w, r, &v) {
			return
		}
		value, err := s.SaveCollection(user, project, v)
		kanbanResponse(w, value, err)
	case "views":
		var v kanban.View
		if !decodeJSON(w, r, &v) {
			return
		}
		value, err := s.SaveView(user, project, v)
		kanbanResponse(w, value, err)
	default:
		apiError(w, 404, "Planning resource is unavailable")
	}
}
