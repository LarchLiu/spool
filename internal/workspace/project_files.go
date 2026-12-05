package workspace

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	chatmodel "spool/internal/model"
	"spool/internal/office"
)

const maxFilePreviewBytes = 512 * 1024
const maxDirectoryEntries = 2000

type projectFileEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"`
	Size int64  `json:"size,omitempty"`
}

func protectedProjectPath(path string) bool {
	for _, name := range strings.Split(filepath.ToSlash(path), "/") {
		name = strings.ToLower(name)
		switch name {
		case ".git", ".spool", ".codex", ".claude", ".ssh", ".aws", ".gnupg", ".npmrc", ".netrc", ".pypirc", ".git-credentials":
			return true
		}
		if name == ".env" || strings.HasPrefix(name, ".env.") || strings.HasPrefix(name, ".spool-upload-") {
			return true
		}
	}
	return false
}

func isWindowsDrivePath(path string) bool {
	return len(path) >= 3 && (path[0] >= 'A' && path[0] <= 'Z' || path[0] >= 'a' && path[0] <= 'z') &&
		path[1] == ':' && (path[2] == '/' || path[2] == '\\')
}

// Markdown can carry a Windows drive path in URL-path form (/C:/...).
// Interpret it on the filesystem host, not on a potentially remote client.
func fileReadPath(path string) string {
	if runtime.GOOS == "windows" && strings.HasPrefix(path, "/") && isWindowsDrivePath(path[1:]) {
		return path[1:]
	}
	return path
}

// protectedServicePath accepts an absolute path (resolve symlinks separately).
// Compare ancestor directory identities as well as path spelling: EvalSymlinks
// need not normalize case or Unicode on case-insensitive filesystems.
func (s *Store) protectedServicePath(path string) bool {
	root := s.Root() // Absolute and symlink-resolved by OpenStore.
	if !filepath.IsAbs(root) || !filepath.IsAbs(path) {
		return false
	}
	path = filepath.Clean(path)
	sep := string(filepath.Separator)
	if path == root || strings.HasPrefix(path, strings.TrimSuffix(root, sep)+sep) {
		return true
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return false
	}
	for dir := path; ; dir = filepath.Dir(dir) {
		if info, err := os.Lstat(dir); err == nil && os.SameFile(rootInfo, info) {
			return true
		}
		if dir == filepath.Dir(dir) {
			return false
		}
	}
}

func (s *Store) openProjectRoot(directory string) (*os.Root, error) {
	if s.protectedServicePath(directory) {
		return nil, os.ErrPermission
	}
	resolved, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return nil, err
	}
	if resolved != directory && s.protectedServicePath(resolved) {
		return nil, os.ErrPermission
	}
	root, err := os.OpenRoot(resolved)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	if err = s.checkOpenProjectPath(resolved, opened); err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

// Check the pinned object before reading or writing. os.Root prevents escapes
// from the project, but its boundary alone does not exclude an in-project data
// directory if a symlink changes between validation and the open.
func (s *Store) checkOpenProjectPath(path string, opened os.FileInfo) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(info, opened) {
		return os.ErrPermission
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if resolved != path || s.protectedServicePath(resolved) {
		return os.ErrPermission
	}
	return nil
}

// Absolute Markdown paths are converted, never served as URLs. Keep the
// requested relative name for UI links and return the resolved target for checks.
func (s *Store) projectFilePath(root, path string) (name, target string, err error) {
	var resolved string
	if strings.ContainsAny(path, "\x00\r\n") {
		return "", "", os.ErrPermission
	}
	if filepath.IsAbs(path) {
		if s.protectedServicePath(path) {
			return "", "", os.ErrPermission
		}
		// macOS commonly records /var or /tmp while the project uses /private/.
		resolved, err = filepath.EvalSymlinks(path)
		if err != nil {
			return "", "", err
		}
		path, err = filepath.Rel(root, resolved)
		if err != nil {
			return "", "", os.ErrPermission
		}
	}
	if path == "" {
		path = "."
	}
	path = filepath.Clean(path)
	if !filepath.IsLocal(path) || protectedProjectPath(path) {
		return "", "", os.ErrPermission
	}
	if resolved == "" {
		requested := filepath.Join(root, path)
		resolved, err = filepath.EvalSymlinks(requested)
		if err != nil {
			if s.protectedServicePath(requested) {
				return "", "", os.ErrPermission
			}
			return "", "", err
		}
		if requested != resolved && s.protectedServicePath(requested) {
			return "", "", os.ErrPermission
		}
	}
	relative, err := filepath.Rel(root, resolved)
	if err != nil || !filepath.IsLocal(relative) || protectedProjectPath(relative) || s.protectedServicePath(resolved) {
		return "", "", os.ErrPermission
	}
	return path, relative, nil
}

func (a *App) projectFileRoute(w http.ResponseWriter, r *http.Request, user, route string) {
	parts := strings.Split(strings.TrimPrefix(route, "/api/projects/"), "/")
	if len(parts) != 2 || !chatmodel.ValidID(parts[0]) || !a.store.CanAccessProject(user, parts[0]) {
		apiError(w, 404, "Project files are unavailable")
		return
	}
	if parts[1] == "upload" && r.Method == http.MethodPost {
		if !a.store.CanUploadProject(user, parts[0]) {
			apiError(w, 403, "File upload permission is disabled")
			return
		}
	} else if (parts[1] != "files" && parts[1] != "file" && parts[1] != "git") || (r.Method != "GET" && r.Method != "HEAD" && !(parts[1] == "git" && r.Method == "POST")) {
		apiError(w, 404, "Project files are unavailable")
		return
	}
	project, err := a.store.Project(parts[0])
	if err != nil {
		apiError(w, 404, "Project files are unavailable")
		return
	}
	if parts[1] == "upload" {
		projects, err := a.store.Projects()
		if err != nil {
			apiError(w, 500, "Project files are unavailable")
			return
		}
		mappings := localSessionProjects(projects)
		a.serveProjectUpload(w, r, project.Path, func(path string) bool {
			return matchLocalSessionProject(path, mappings).ID == project.ID
		})
		return
	}
	if parts[1] == "git" {
		writable := a.store.CanCreateChat(user, project.ID)
		if r.Method == "POST" && !writable {
			apiError(w, 403, "Project is read-only")
			return
		}
		projects, err := a.store.Projects()
		if err != nil {
			apiError(w, 500, "Project files are unavailable")
			return
		}
		mappings := localSessionProjects(projects)
		a.serveWorkspaceGit(w, r, project.Path, writable, func(path string) bool {
			return matchLocalSessionProject(path, mappings).ID == project.ID
		})
		return
	}
	a.serveProjectFiles(w, r, project.Path, parts[1], nil)
}

func (a *App) serveProjectFiles(w http.ResponseWriter, r *http.Request, directory, operation string, allowed func(string) bool) {
	root, err := a.store.openProjectRoot(directory)
	if err != nil {
		projectFileError(w, err)
		return
	}
	defer root.Close()
	path, target, err := a.store.projectFilePath(root.Name(), fileReadPath(r.URL.Query().Get("path")))
	if err != nil {
		projectFileError(w, err)
		return
	}
	resolved := filepath.Join(root.Name(), target)
	if allowed != nil && !allowed(resolved) {
		projectFileError(w, os.ErrPermission)
		return
	}
	initial, err := root.Stat(target)
	if err != nil {
		projectFileError(w, err)
		return
	}
	if !initial.IsDir() && !initial.Mode().IsRegular() {
		apiError(w, 400, "Choose a regular file")
		return
	}
	f, err := root.Open(target)
	if err != nil {
		projectFileError(w, err)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		projectFileError(w, err)
		return
	}
	if err = a.store.checkOpenProjectPath(resolved, info); err != nil {
		projectFileError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if operation == "files" {
		if !info.IsDir() {
			apiError(w, 400, "Choose a directory")
			return
		}
		entries, err := f.ReadDir(maxDirectoryEntries + 1)
		if err != nil && err != io.EOF {
			projectFileError(w, err)
			return
		}
		truncated := len(entries) > maxDirectoryEntries
		if truncated {
			entries = entries[:maxDirectoryEntries]
		}
		// The parent was checked above and symlink entries are never listed,
		// so only a direct child with the data directory's identity is private.
		dataDir, _ := os.Stat(a.store.Root())
		files := make([]projectFileEntry, 0, len(entries))
		for _, entry := range entries {
			relative := filepath.Join(path, entry.Name())
			actual := filepath.Join(resolved, entry.Name())
			if protectedProjectPath(relative) || entry.Type()&os.ModeSymlink != 0 ||
				allowed != nil && !allowed(actual) {
				continue
			}
			stat, err := entry.Info()
			if err != nil || (!stat.IsDir() && !stat.Mode().IsRegular()) || dataDir != nil && os.SameFile(dataDir, stat) {
				continue
			}
			kind := "file"
			if stat.IsDir() {
				kind = "directory"
			}
			files = append(files, projectFileEntry{Name: entry.Name(), Path: filepath.ToSlash(relative), Kind: kind, Size: stat.Size()})
		}
		sort.Slice(files, func(i, j int) bool {
			if files[i].Kind != files[j].Kind {
				return files[i].Kind == "directory"
			}
			return files[i].Name < files[j].Name
		})
		apiJSON(w, 200, map[string]any{"path": filepath.ToSlash(path), "entries": files, "truncated": truncated})
		return
	}
	a.serveOpenFile(w, r, f, info, filepath.ToSlash(path), false)
}

// Both project files and individual session references use the same preview
// and download formats after their own authorization and open checks.
func (a *App) serveOpenFile(w http.ResponseWriter, r *http.Request, f *os.File, info os.FileInfo, path string, external bool) {
	w.Header().Set("Cache-Control", "no-store")
	if !info.Mode().IsRegular() {
		apiError(w, 400, "Choose a regular file")
		return
	}
	if r.URL.Query().Get("office") == "1" {
		index, row := 0, 0
		for name, target := range map[string]*int{"sheet": &index, "row": &row} {
			if value := r.URL.Query().Get(name); value != "" {
				parsed, err := strconv.Atoi(value)
				if err != nil || parsed < 0 {
					apiError(w, 400, "Invalid worksheet or row")
					return
				}
				*target = parsed
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		preview, err := office.Preview(ctx, f, info.Size(), info.Name(), index, row)
		if err != nil {
			apiError(w, 400, err.Error())
			return
		}
		apiJSON(w, 200, preview)
		return
	}
	if r.URL.Query().Get("download") == "1" || r.URL.Query().Get("image") == "1" || r.URL.Query().Get("preview") == "1" {
		disposition, mediaType := "attachment", "application/octet-stream"
		if r.URL.Query().Get("download") != "1" {
			header := make([]byte, 512)
			n, _ := f.Read(header)
			mediaType = http.DetectContentType(header[:n])
			if r.URL.Query().Get("preview") == "1" && mediaType != "application/pdf" {
				apiError(w, 400, "This file cannot be previewed as a PDF")
				return
			}
			if r.URL.Query().Get("preview") != "1" && !safeProjectImage(mediaType) {
				apiError(w, 400, "This file cannot be previewed as an image")
				return
			}
			disposition = "inline"
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				projectFileError(w, err)
				return
			}
		}
		if r.URL.Query().Get("image") == "1" && disposition == "inline" {
			serveImageContent(w, r, info.Name(), mediaType, info.ModTime(), f)
			return
		}
		w.Header().Set("Content-Type", mediaType)
		w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": info.Name()}))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		policy := "sandbox; default-src 'none'"
		if disposition == "inline" && mediaType == "application/pdf" {
			// Browser PDF viewers use an embedded native document. CSP sandbox
			// disables that viewer; retain a strict policy with same-origin embeds.
			policy = "default-src 'none'; object-src 'self'; frame-ancestors 'self'; base-uri 'none'; form-action 'none'"
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		}
		w.Header().Set("Content-Security-Policy", policy)
		http.ServeContent(w, r, info.Name(), info.ModTime(), f)
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFilePreviewBytes+1))
	if err != nil {
		projectFileError(w, err)
		return
	}
	truncated := len(data) > maxFilePreviewBytes
	if truncated {
		data = data[:maxFilePreviewBytes]
		// Drop only a partial trailing rune, not invalid bytes inside a binary file.
		start := len(data) - 1
		for start > 0 && len(data)-start < utf8.UTFMax && !utf8.RuneStart(data[start]) {
			start--
		}
		if !utf8.FullRune(data[start:]) {
			data = data[:start]
		}
	}
	mediaType := http.DetectContentType(data)
	kind := "binary"
	var content *string
	if safeProjectImage(mediaType) {
		apiJSON(w, 200, imageFileMetadata(r, path, info.Name(), mediaType, info.Size(), external))
		return
	} else if mediaType != "application/pdf" && utf8.Valid(data) && !strings.ContainsRune(string(data), 0) {
		kind = "text"
		text := string(data)
		content = &text
	}
	apiJSON(w, 200, map[string]any{"path": path, "name": info.Name(), "size": info.Size(), "kind": kind, "media_type": mediaType, "content": content, "truncated": truncated, "external": external})
}

func safeProjectImage(mediaType string) bool {
	return mediaType == "image/png" || mediaType == "image/jpeg" || mediaType == "image/gif" || mediaType == "image/webp"
}

func projectFileError(w http.ResponseWriter, err error) {
	if os.IsPermission(err) || strings.Contains(fmt.Sprint(err), "escapes from parent") {
		apiError(w, 403, "This file is outside the project or is protected")
	} else {
		apiError(w, 404, "File not found")
	}
}
