package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"spool/internal/i18n"
	chatmodel "spool/internal/model"
	"spool/internal/wiki"
)

// This registry is the host seam for built-in project plugins. Modules own their
// routes and payloads; the host supplies only an authorized project and identity.
type projectPlugin struct {
	id     string
	read   func(*App, http.ResponseWriter, *http.Request, Project, string)
	source bool
}

var projectPlugins = []projectPlugin{{id: "wiki", read: readWikiPlugin, source: true}}

func (a *App) projectPluginRoute(w http.ResponseWriter, r *http.Request, identity authIdentity, route string) {
	user := identity.User.ID
	parts := strings.Split(strings.TrimPrefix(route, "/api/project-plugins/"), "/")
	if len(parts) < 2 || !chatmodel.ValidID(parts[0]) || !a.store.CanAccessProject(user, parts[0]) {
		apiError(w, 404, "Project plugin is unavailable")
		return
	}
	project, err := a.store.Project(parts[0])
	if err == nil && parts[1] == "meetings" {
		w.Header().Set("Cache-Control", "no-store")
		if account := r.URL.Query().Get("account"); account != "" && account != user {
			apiError(w, http.StatusForbidden, "This window belongs to another account")
			return
		}
		if len(parts) >= 4 && parts[3] == "notes" && chatmodel.ValidID(parts[2]) {
			switch {
			case len(parts) == 4:
				a.meetingNotes(w, r, identity.User.ID, project.ID, parts[2])
				return
			case len(parts) == 5 && parts[4] == "agents":
				a.meetingNotesAgents(w, r, identity.User.ID, project.ID, parts[2])
				return
			case len(parts) == 5 && parts[4] == "drafts":
				a.meetingDraft(w, r, user, project.ID, parts[2])
				return
			}
		}
		if len(parts) == 4 && chatmodel.ValidID(parts[2]) {
			switch parts[3] {
			case "dialogue":
				a.meetingDialogue(w, r, user, project.ID, parts[2])
				return
			case "dialogue-review":
				a.meetingDialogueReview(w, r, user, project.ID, parts[2])
				return
			}
		}
		a.handleProjectMeetings(w, r, identity, project, parts[2:])
		return
	}
	if err == nil && parts[1] == "kanban" {
		if account := r.URL.Query().Get("account"); account != "" && account != user {
			apiError(w, 403, "This window belongs to another account")
			return
		}
		a.kanbanRoute(w, r, user, project.ID, parts[2:])
		return
	}
	if err == nil {
		for _, module := range projectPlugins {
			if module.id == parts[1] {
				w.Header().Set("Cache-Control", "no-store")
				if account := r.URL.Query().Get("account"); account != "" && account != user {
					apiError(w, 403, "This window belongs to another account. Open Wiki again.")
					return
				}
				if module.id == "wiki" && len(parts) >= 3 && (parts[2] == "conversations" || parts[2] == "agents" || parts[2] == "permissions") {
					a.wikiConversationRoute(w, r, identity, project, parts[2:])
					return
				}
				if r.Method != http.MethodGet {
					break
				}
				if len(parts) == 3 {
					if module.source && parts[2] == "source" {
						a.serveProjectFiles(w, r, project.Path, "file", nil)
						return
					}
					break
				}
				if len(parts) != 2 {
					break
				}
				module.read(a, w, r, project, user)
				return
			}
		}
	}
	apiError(w, 404, "Project plugin is unavailable")
}

func (s *Store) loadProjectWiki(project Project, revision string) (wiki.Bundle, error) {
	root, err := s.openProjectRoot(project.Path)
	if err != nil {
		return wiki.Bundle{}, wiki.ErrInvalid
	}
	defer root.Close()
	return wiki.LoadFromRoot(root, revision, func(path string) bool {
		return !s.protectedServicePath(filepath.Join(root.Name(), wiki.Directory, filepath.FromSlash(path)))
	})
}

func readWikiPlugin(a *App, w http.ResponseWriter, r *http.Request, project Project, user string) {
	bundle, err := a.store.loadProjectWiki(project, r.URL.Query().Get("revision"))
	if err != nil {
		status := http.StatusConflict
		switch {
		case errors.Is(err, wiki.ErrRevision):
			apiJSON(w, http.StatusNotFound, map[string]string{
				"code":  "wiki_revision_unavailable",
				"error": i18n.Translate(w.Header().Get("Content-Language"), err.Error()),
			})
			return
		case errors.Is(err, wiki.ErrResponseTooLarge):
			status = http.StatusRequestEntityTooLarge
		}
		apiError(w, status, err.Error())
		return
	}
	payload := struct {
		wiki.Bundle
		ProjectID   string `json:"project_id"`
		ProjectName string `json:"project_name"`
		AccountID   string `json:"account_id"`
	}{bundle, project.ID, project.Name, user}
	// Match apiJSON's escaping and trailing newline. Check the complete wire
	// body before committing headers; do not encode the successful response twice.
	var body wikiJSONBody
	if err := json.NewEncoder(&body).Encode(payload); err != nil {
		if errors.Is(err, wiki.ErrResponseTooLarge) {
			apiError(w, http.StatusRequestEntityTooLarge, err.Error())
		} else {
			apiError(w, http.StatusConflict, wiki.ErrInvalid.Error())
		}
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body.Bytes())
}

type wikiJSONBody struct{ bytes.Buffer }

func (b *wikiJSONBody) Write(p []byte) (int, error) {
	if len(p) > wiki.MaxResponseBytes-b.Len() {
		return 0, wiki.ErrResponseTooLarge
	}
	return b.Buffer.Write(p)
}
