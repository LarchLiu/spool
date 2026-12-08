package workspace

import (
	"errors"
	"net/http"
	"strings"

	"spool/internal/kanban"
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
		filtered := []kanban.Item{}
		q := r.URL.Query()
		for _, item := range value.Items {
			if q.Get("item") != "" && item.ID != q.Get("item") {
				continue
			}
			if q.Get("search") != "" && !strings.Contains(strings.ToLower(item.Title+" "+item.Description), strings.ToLower(q.Get("search"))) {
				continue
			}
			if q.Get("priority") != "" && item.Priority != q.Get("priority") {
				continue
			}
			if q.Get("assignee") != "" && item.Assignee != q.Get("assignee") {
				continue
			}
			if q.Get("collections") != "" {
				found := false
				for _, ref := range item.Collections {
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
				for _, ref := range item.Collections {
					found = found || ref == q.Get("collection")
				}
				if !found {
					continue
				}
			}
			filtered = append(filtered, item)
		}
		value.Items = filtered
		page := kanban.Paginate(value.Items, r.URL.Query().Get("after"), 100, func(i kanban.Item) string { return i.ID })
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
		var input kanban.ExtractItems
		if !decodeJSON(w, r, &input) {
			return
		}
		value, err := s.ExtractItems(user, project, input)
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
		var v kanban.Item
		if !decodeJSON(w, r, &v) {
			return
		}
		value, err := s.SaveItem(user, project, v)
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
