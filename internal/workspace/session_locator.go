package workspace

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type transcriptLocator struct {
	path, hint string
}

func (s *Store) transcriptLocator(chat chatmodel.Session) (transcriptLocator, error) {
	loc := transcriptLocator{path: chat.NativeSessionPath}
	err := s.db.QueryRow(`SELECT s.native_session_path,COALESCE(h.directory,'') FROM sessions s LEFT JOIN session_transcript_hints h ON h.session_id=s.id AND h.backend=s.backend AND h.native_session_id=s.native_session_id WHERE s.id=? AND s.backend=? AND s.native_session_id=?`, chat.ID, chat.Backend, chat.NativeSessionID).Scan(&loc.path, &loc.hint)
	if errors.Is(err, sql.ErrNoRows) && !chat.LocalSession {
		err = nil
	}
	return loc, err
}

// The hint participates in the CAS too: a reader that started before a new
// provider announcement must not write back a result based on the old hint.
const transcriptHintSQL = `COALESCE((SELECT directory FROM session_transcript_hints WHERE session_id=sessions.id AND backend=sessions.backend AND native_session_id=sessions.native_session_id),'')`

func (s *Store) nativeTranscriptPath(chat chatmodel.Session) (string, error) {
	return s.refreshTranscriptPath(chat, true)
}

func (s *Store) refreshTranscriptPath(chat chatmodel.Session, allowLegacySearch bool) (string, error) {
	file, err := s.openNativeTranscript(context.Background(), chat, allowLegacySearch)
	if err != nil {
		return "", err
	}
	defer file.Close()
	return file.Path(), nil
}

func (s *Store) openNativeTranscript(ctx context.Context, chat chatmodel.Session, allowLegacySearch bool) (*agent.SessionTranscript, error) {
	for range 3 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		loc, err := s.transcriptLocator(chat)
		if err != nil {
			return nil, err
		}
		var file *agent.SessionTranscript
		if chat.LocalSession {
			file, err = s.openSharedTranscript(ctx, chat, loc)
		} else if path, resolveErr := s.resolveTranscript(chat, loc, allowLegacySearch); resolveErr == nil {
			file, err = agent.OpenSessionTranscript(chat.Backend, path)
		} else {
			err = resolveErr
		}
		if err != nil {
			return nil, err
		}
		path := file.Path()
		if path == loc.path || chat.NativeSessionID == "" {
			return file, nil
		}
		result, err := s.db.ExecContext(ctx, `UPDATE sessions SET native_session_path=? WHERE id=? AND backend=? AND native_session_id=? AND native_session_path=? AND `+transcriptHintSQL+`=?`, path, chat.ID, chat.Backend, chat.NativeSessionID, loc.path, loc.hint)
		if err != nil {
			// The transcript is already usable. A later read can repair the cache.
			return file, nil
		}
		if n, _ := result.RowsAffected(); n == 1 {
			return file, nil
		}
		if next, err := s.transcriptLocator(chat); err != nil || next == loc {
			// The caller can still read its private snapshot of a switched session.
			if !chat.LocalSession {
				return file, nil
			}
			_ = file.Close()
			return nil, os.ErrNotExist
		}
		_ = file.Close()
	}
	return nil, errHistoryChanged
}

func (s *Store) resolveTranscript(chat chatmodel.Session, loc transcriptLocator, allowLegacySearch bool) (string, error) {
	var saved os.FileInfo
	if loc.path != "" {
		var err error
		if resolved, resolveErr := agent.ResolveSessionTranscriptPath(chat.Backend, loc.path); resolveErr == nil {
			loc.path = resolved
		}
		saved, err = os.Stat(loc.path)
		if err != nil || !saved.Mode().IsRegular() {
			s.historyCache.forget(chat.Backend, loc.path)
			saved = nil
		}
	}
	if chat.NativeSessionID == "" {
		if saved != nil && !chat.LocalSession {
			return loc.path, nil
		}
		return "", os.ErrNotExist
	}

	if chat.Backend == chatmodel.BackendCodex && saved != nil && agent.IsStandardSessionTranscript(chat.Backend, chat.NativeSessionID, loc.path) {
		return loc.path, nil
	}
	directory, err := s.sessionDirectory(chat)
	if err != nil {
		return "", err
	}
	paths, err := agent.ListStandardSessionTranscripts(chat.Backend, chat.NativeSessionID)
	if err != nil && saved == nil {
		return "", err
	}
	if chat.Backend == chatmodel.BackendClaude {
		if path := preferredClaudeTranscript(chat.NativeSessionID, loc, directory, paths); path != "" {
			return path, nil
		}
	} else if len(paths) > 0 {
		return paths[0], nil
	}
	if saved != nil {
		return loc.path, nil
	}
	if len(paths) > 0 {
		return paths[0], nil
	}
	if !allowLegacySearch {
		return "", os.ErrNotExist
	}
	return agent.FindSessionTranscript(chat.Backend, chat.NativeSessionID, directory)
}

func (s *Store) openSharedTranscript(ctx context.Context, chat chatmodel.Session, loc transcriptLocator) (*agent.SessionTranscript, error) {
	if chat.NativeSessionID == "" {
		return nil, os.ErrNotExist
	}
	projects, err := s.Projects()
	if err != nil {
		return nil, err
	}
	mappings := localSessionProjects(projects)
	open := func(path string) *agent.SessionTranscript {
		file, err := agent.OpenSessionTranscript(chat.Backend, path)
		if err != nil {
			if os.IsNotExist(err) {
				s.historyCache.forget(chat.Backend, path)
			}
			return nil
		}
		// The exact opened file must identify the thread and published project.
		cwd, err := file.Inspect(ctx, chat.NativeSessionID)
		if err == nil && cwd != "" {
			p := matchLocalSessionProject(canonicalDirectory(cwd), mappings)
			if p.ID == chat.ProjectID && !p.Archived && p.SharedChats && p.SharedLocalChats {
				return file
			}
		}
		_ = file.Close()
		return nil
	}
	preferred, err := agent.ResolveSessionTranscriptPath(chat.Backend, loc.path)
	if err == nil {
		if file := open(preferred); file != nil {
			return file, nil
		}
	} else if os.IsNotExist(err) {
		s.historyCache.forget(chat.Backend, loc.path)
	}
	// Independently validate the alternate representation, even if discovery
	// originally published a nonstandard filename.
	if loc.path != "" && chat.Backend == chatmodel.BackendCodex {
		plain := agent.LogicalSessionTranscriptPath(chat.Backend, loc.path)
		for _, path := range []string{plain, plain + ".zst"} {
			if path != preferred {
				if file := open(path); file != nil {
					return file, nil
				}
			}
		}
	}
	paths, err := agent.ListStandardSessionTranscripts(chat.Backend, chat.NativeSessionID)
	if err != nil {
		return nil, err
	}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if path != preferred && path != loc.path {
			if file := open(path); file != nil {
				return file, nil
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// A global legacy match is not proof that discovery published this file.
	return nil, os.ErrNotExist
}

// A provider can report its launch directory even after moving to a linked
// checkout. Among files with evidence that they belong to this workspace, the
// most recently written one wins; an init hint breaks ties, not freshness.
func preferredClaudeTranscript(native string, loc transcriptLocator, directory string, paths []string) string {
	normalize := func(path string) string {
		if resolved := canonicalDirectory(path); resolved != "" {
			return resolved
		}
		return path
	}
	directory, hint := normalize(directory), normalize(loc.hint)
	_, common := gitWorkspace(directory)
	_, hintCommon := gitWorkspace(hint)
	var best string
	var bestInfo os.FileInfo
	bestRank := 0
	consider := func(path string) {
		cwd, err := agent.InspectSessionTranscript(chatmodel.BackendClaude, native, path)
		if err != nil || cwd == "" {
			return
		}
		cwd = normalize(cwd)
		_, cwdCommon := gitWorkspace(cwd)
		rank := 0
		switch {
		case cwd == hint:
			rank = 4
		case path == loc.path:
			rank = 3
		case cwd == directory:
			rank = 2
		case directoryWithin(cwd, directory) || directoryWithin(cwd, hint), cwdCommon != "" && (cwdCommon == common || cwdCommon == hintCommon):
			rank = 1
		default:
			return
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return
		}
		if bestInfo == nil || info.ModTime().After(bestInfo.ModTime()) || info.ModTime().Equal(bestInfo.ModTime()) && rank > bestRank {
			best, bestInfo, bestRank = path, info, rank
		}
	}
	// Accept only the actual file under the reported directory, not a renamed
	// backup already saved in the database when a native filename is available.
	if filepath.IsAbs(loc.path) && agent.IsStandardSessionTranscript(chatmodel.BackendClaude, native, loc.path) {
		consider(loc.path)
	}
	for _, path := range paths {
		if path != loc.path {
			consider(path)
		}
	}
	return best
}
