package agent

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	chatmodel "spool/internal/model"
)

// SessionDeleter permanently removes provider-owned session history.
type SessionDeleter interface {
	DeleteSession(context.Context, AgentRequest) error
}

func (r *CLIRunner) DeleteSession(ctx context.Context, request AgentRequest) error {
	if !chatmodel.ValidID(request.NativeSessionID) {
		return errors.New("invalid session deletion")
	}
	switch request.Backend {
	case chatmodel.BackendCodex:
		binary := request.Binary
		if binary == "" {
			var err error
			binary, err = r.Binary(request.Backend)
			if err != nil {
				return err
			}
		}
		history := &CodexHistory{Binary: binary}
		defer history.Close()
		_, err := history.call(ctx, "thread/delete", map[string]any{"threadId": request.NativeSessionID})
		return err
	case chatmodel.BackendClaude:
		return deleteClaudeSession(ctx, request.NativeSessionID, request.NativeSessionPath)
	default:
		return errors.New("unsupported agent backend")
	}
}

func deleteClaudeSession(ctx context.Context, id, path string) error {
	if _, err := uuid.Parse(id); err != nil || len(id) != 36 {
		return errors.New("invalid Claude session ID")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	rootPath, err := SessionTranscriptRoot(chatmodel.BackendClaude)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return err
	}
	defer root.Close()
	if path != "" {
		project, name, ok := claudeDeletionTarget(rootPath, path)
		if !ok {
			return errors.New("Claude session transcript is outside its projects directory")
		}
		// Never fall back to another copy when an explicitly selected one is
		// missing or no longer matches the session.
		return removeClaudeTranscript(ctx, root, id, project, name, true)
	}

	// Without a selected path, retain the provider's first nonempty named
	// transcript behavior, without descending into session or subagent folders.
	dirs, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		if err := removeClaudeTranscript(ctx, root, id, dir.Name(), id+".jsonl", false); !os.IsNotExist(err) {
			return err
		}
	}
	return os.ErrNotExist
}

func claudeDeletionTarget(root, path string) (project, name string, ok bool) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\x00\r\n") {
		return "", "", false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		// A discovered path may use the real spelling of a relocated projects
		// root. Resolve only the configured root, never the transcript itself.
		real, resolveErr := filepath.EvalSymlinks(root)
		if resolveErr != nil {
			return "", "", false
		}
		rel, err = filepath.Rel(real, path)
	}
	project, name = filepath.Dir(rel), filepath.Base(rel)
	return project, name, err == nil && filepath.IsLocal(rel) && project != "." && filepath.Dir(project) == "." && strings.HasSuffix(name, ".jsonl")
}

func removeClaudeTranscript(ctx context.Context, root *os.Root, id, project, name string, verify bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := root.Lstat(project)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return os.ErrNotExist
	}
	folder, err := root.OpenRoot(project)
	if err != nil {
		return err
	}
	defer folder.Close()
	opened, err := folder.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(info, opened) {
		return os.ErrNotExist
	}
	info, err = folder.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return os.ErrNotExist
	}
	if verify {
		file, err := folder.Open(name)
		if err != nil {
			return err
		}
		opened, err := file.Stat()
		if err == nil && (!os.SameFile(info, opened) || !opened.Mode().IsRegular()) {
			err = os.ErrNotExist
		}
		if err == nil {
			_, err = inspectTranscriptFile(chatmodel.BackendClaude, id, file, opened.Size(), true, nil)
		}
		file.Close()
		if err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := folder.Lstat(name)
	if err != nil {
		return err
	}
	if !os.SameFile(info, current) {
		return os.ErrNotExist
	}
	if err := folder.Remove(name); err != nil {
		return err
	}
	if name != id+".jsonl" {
		// For a renamed copy, a native file in this same folder still owns
		// the UUID sidecar directory. Do not touch that other transcript.
		if _, err := folder.Lstat(id + ".jsonl"); !os.IsNotExist(err) {
			return err
		}
	}
	return folder.RemoveAll(id)
}
