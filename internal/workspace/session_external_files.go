package workspace

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"spool/internal/i18n"
	chatmodel "spool/internal/model"
)

func sessionReferencesFile(chat chatmodel.Session, path string) bool {
	var reference func(any) bool
	reference = func(value any) bool {
		switch value := value.(type) {
		case string:
			// Tool arguments can carry a literal filename containing Markdown syntax.
			return filepath.ToSlash(fileReadPath(value)) == filepath.ToSlash(path) || textReferencesFile(value, path)
		case []any:
			for _, item := range value {
				if reference(item) {
					return true
				}
			}
		case map[string]any:
			for _, item := range value {
				if reference(item) {
					return true
				}
			}
		}
		return false
	}
	for _, part := range chat.Transcript.Parts {
		if part.Role == "user" && (part.Kind == "context" || part.Kind == "image") && part.FilePath == path && part.Name == filepath.Base(path) {
			return true
		}
		if part.Role != "assistant" && part.Role != "tool" {
			continue
		}
		var structured any
		if json.Unmarshal([]byte(part.Text), &structured) != nil {
			if textReferencesFile(part.Text, path) {
				return true
			}
			continue
		}
		if reference(structured) {
			return true
		}
	}
	return false
}

func sessionUserAttachment(chat chatmodel.Session, path string) bool {
	for _, part := range chat.Transcript.Parts {
		if part.Role == "user" && (part.Kind == "context" || part.Kind == "image") && part.FilePath == path && part.Name == filepath.Base(path) {
			return true
		}
	}
	return false
}

// External access grants one referenced regular file, never its parent folder.
// An explicit user attachment grants that file independently of the project's
// agent-output switch. Chat membership is checked before reaching this route.
func (a *App) externalSessionFile(w http.ResponseWriter, r *http.Request, chat chatmodel.Session, directory string) bool {
	path := fileReadPath(r.URL.Query().Get("path"))
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
		return false
	}
	resolved := canonicalDirectory(path)
	if a.store.protectedServicePath(path) || a.store.protectedServicePath(resolved) {
		projectFileError(w, os.ErrPermission)
		return true
	}
	snapshot := a.snapshot(chat)
	attached := sessionUserAttachment(snapshot, path)
	if root := canonicalDirectory(directory); !attached && root != "" && resolved != "" && directoryWithin(resolved, root) {
		return false
	}
	project, err := a.store.Project(chat.ProjectID)
	if err != nil {
		return false
	}
	// An agent's reference counts only where the project allows external files.
	referenced := attached || project.AllowExternalFiles && sessionReferencesFile(snapshot, path)
	// External links can belong to a page that is not in the browsing window.
	// Only when the loaded turns cannot settle this explicit file read is the
	// authoritative rollout inspected; opening history and tool details still
	// use native paging.
	if !referenced {
		complete, checked, err := a.readFullNativeSnapshot(r.Context(), chat)
		if err != nil {
			// Neither granting nor denying is known to be right.
			log.Printf("event=session_file_history_unavailable chat=%q error=%q", chat.ID, chatmodel.Clip(err.Error(), 240))
			apiError(w, 503, "Native session history is unavailable")
			return true
		}
		if checked {
			attached = sessionUserAttachment(complete, path)
			referenced = attached || project.AllowExternalFiles && sessionReferencesFile(complete, path)
			snapshot = complete
		}
	}
	if !attached && !project.AllowExternalFiles {
		return false
	}
	if protectedProjectPath(path) || protectedProjectPath(resolved) || !referenced {
		projectFileError(w, os.ErrPermission)
		return true
	}
	for _, variable := range []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR", "GEMINI_HOME"} {
		if home := canonicalDirectory(os.Getenv(variable)); home != "" && directoryWithin(resolved, home) {
			projectFileError(w, os.ErrPermission)
			return true
		}
	}
	if userHome, err := os.UserHomeDir(); err == nil {
		if geminiHome := canonicalDirectory(filepath.Join(userHome, ".gemini")); geminiHome != "" && directoryWithin(resolved, geminiHome) {
			projectFileError(w, os.ErrPermission)
			return true
		}
	}
	if chat.NativeSessionPath != "" && resolved == canonicalDirectory(chat.NativeSessionPath) {
		projectFileError(w, os.ErrPermission)
		return true
	}
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) && attached && a.archivedUserImageResponse(w, r, snapshot, path) {
			return true
		}
		sessionFileReadError(w, err)
		return true
	}
	if !info.Mode().IsRegular() || resolved == "" {
		projectFileError(w, os.ErrPermission)
		return true
	}
	if !attached {
		projects, err := a.store.Projects()
		if err != nil {
			projectFileError(w, os.ErrPermission)
			return true
		}
		mappings := localSessionProjects(projects)
		match := matchLocalSessionProject(filepath.Dir(resolved), mappings)
		if match.ID != "" && match.ID != chat.ProjectID {
			projectFileError(w, os.ErrPermission)
			return true
		}
		_, common := gitWorkspace(filepath.Dir(resolved))
		for _, mapping := range mappings {
			// Agent references retain project boundaries; explicit attachments
			// grant only the individual file deliberately shared by the user.
			if mapping.project.ID != chat.ProjectID && match.ID == "" && (directoryWithin(resolved, mapping.path) || (common != "" && common == mapping.common && mapping.path == mapping.root)) {
				projectFileError(w, os.ErrPermission)
				return true
			}
		}
	}
	// A selected file can be readable while its parent directory cannot be
	// opened (for example, a macOS app container). Open only the authorized file
	// and verify its identity instead of requiring directory access.
	f, err := os.Open(resolved)
	if err != nil {
		sessionFileReadError(w, err)
		return true
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		projectFileError(w, os.ErrPermission)
		return true
	}
	a.serveOpenFile(w, r, f, opened, filepath.ToSlash(path), true)
	return true
}

// Filesystem permission failures need a different recovery from project-policy
// denials. In particular, macOS may allow metadata reads but deny file contents
// from another app's container until the user selects that file in a native dialog.
func sessionFileReadError(w http.ResponseWriter, err error) {
	if os.IsPermission(err) {
		apiJSON(w, http.StatusForbidden, map[string]string{
			"code":  "file_read_denied",
			"error": i18n.Translate(w.Header().Get("Content-Language"), "The operating system denied Spool access to this file."),
		})
		return
	}
	projectFileError(w, err)
}
