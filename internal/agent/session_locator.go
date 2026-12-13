package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	chatmodel "spool/internal/model"
)

var errNativeSessionAddress = errors.New("native session is not addressable")

// FindSessionTranscript locates a native transcript, retaining support for legacy
// paths and renamed transcripts. Callers that need to establish project ownership
// should inspect the returned file rather than treating its filename as evidence.
func FindSessionTranscript(backend chatmodel.Backend, nativeID, workingDirectory string) (string, error) {
	if !backend.Native() || strings.TrimSpace(nativeID) == "" {
		return "", errNativeSessionAddress
	}
	if info, err := os.Stat(nativeID); err == nil && info.Mode().IsRegular() {
		return nativeID, nil
	}
	if path, err := ResolveSessionTranscriptPath(backend, nativeID); err == nil && filepath.IsAbs(nativeID) {
		return path, nil
	}
	if !nativeSessionName(nativeID) {
		return "", os.ErrNotExist
	}
	root, err := SessionTranscriptRoot(backend)
	if err != nil {
		return "", err
	}
	if path := findNativeFile(root, nativeID, backend, workingDirectory); path != "" {
		return path, nil
	}
	return "", os.ErrNotExist
}

// SessionTranscriptRoot returns the configured provider's native history directory.
func SessionTranscriptRoot(backend chatmodel.Backend) (string, error) {
	if !backend.Native() {
		return "", errNativeSessionAddress
	}
	home, err := nativeSessionHome(backend)
	if err != nil {
		return "", err
	}
	if backend == chatmodel.BackendClaude {
		return filepath.Join(home, "projects"), nil
	}
	return filepath.Join(home, "sessions"), nil
}

func nativeSessionName(id string) bool {
	return strings.TrimSpace(id) != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\:\x00\r\n")
}

func findNativeFile(root, nativeID string, backend chatmodel.Backend, workingDirectory string) string {
	if backend == chatmodel.BackendClaude {
		if path := findClaudeFileInDirectory(root, nativeID, workingDirectory); path != "" {
			return path
		}
		// Preserve the preferred filename for legacy short paths without cwd
		// metadata. The strict directory API never uses this fallback.
		if dir := transcriptDirectory(workingDirectory); dir != "" {
			if encoded := claudeEncodedDirectory(dir); len(encoded) <= 200 {
				if path := claudeProjectTranscript(root, encoded, nativeID); path != "" {
					return path
				}
			}
		}
	}
	var found string
	_ = visitStandardSessionTranscripts(root, backend, nativeID, func(path string) bool {
		found = path
		return false
	})
	if found != "" {
		return found
	}
	// Preserve the broad legacy search for historical layouts and renamed
	// files. Always finish filename lookup before opening unrelated history.
	if backend == chatmodel.BackendClaude {
		found = walkSessionTranscripts(root, backend, func(path string) bool {
			return IsStandardSessionTranscript(backend, nativeID, path)
		})
	}
	if found == "" {
		found = walkSessionTranscripts(root, backend, func(path string) bool {
			_, err := inspectSessionTranscript(backend, nativeID, path, true)
			return err == nil
		})
	}
	return found
}

// FindStandardSessionTranscript searches only for standard filenames. Unlike
// FindSessionTranscript, it never samples other transcripts for a renamed copy.
func FindStandardSessionTranscript(backend chatmodel.Backend, nativeID, workingDirectory string) (string, error) {
	root, err := SessionTranscriptRoot(backend)
	if err != nil {
		return "", err
	}
	if !nativeSessionName(nativeID) {
		return "", os.ErrNotExist
	}
	if backend == chatmodel.BackendClaude {
		if path := findClaudeFileInDirectory(root, nativeID, workingDirectory); path != "" {
			return path, nil
		}
	}
	var found string
	err = visitStandardSessionTranscripts(root, backend, nativeID, func(path string) bool {
		found = path
		return false
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", os.ErrNotExist
	}
	return found, nil
}

// ListStandardSessionTranscripts returns all standard filename candidates in
// the provider's session root, in directory order, without reading their contents.
// A filename match alone establishes neither transcript identity nor project ownership.
func ListStandardSessionTranscripts(backend chatmodel.Backend, nativeID string) ([]string, error) {
	root, err := SessionTranscriptRoot(backend)
	if err != nil {
		return nil, err
	}
	if !nativeSessionName(nativeID) {
		return nil, os.ErrNotExist
	}
	var paths []string
	err = visitStandardSessionTranscripts(root, backend, nativeID, func(path string) bool {
		paths = append(paths, path)
		return true
	})
	return paths, err
}

func visitStandardSessionTranscripts(root string, backend chatmodel.Backend, nativeID string, visit func(string) bool) error {
	if backend == chatmodel.BackendClaude {
		projects, err := os.ReadDir(root)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, project := range projects {
			if !project.IsDir() {
				continue
			}
			if path := claudeProjectTranscript(root, project.Name(), nativeID); path != "" && !visit(path) {
				break
			}
		}
		return nil
	}
	// Codex rollout names include a timestamp. Check directory entries rather
	// than opening transcript bodies, including sessions in old date folders.
	walkSessionTranscripts(root, backend, func(path string) bool {
		return IsStandardSessionTranscript(backend, nativeID, path) && !visit(path)
	})
	return nil
}

func walkSessionTranscripts(root string, backend chatmodel.Backend, match func(string) bool) string {
	var found string
	forPath := root
	if info, err := os.Lstat(root); err == nil && info.Mode()&os.ModeSymlink != 0 {
		// The provider's configured root can be relocated; project folders and
		// individual transcripts under it are not followed through symlinks.
		if forPath, err = filepath.EvalSymlinks(root); err != nil {
			return ""
		}
	}
	_ = filepath.WalkDir(forPath, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if backend == chatmodel.BackendClaude && entry.IsDir() && entry.Name() == "subagents" {
			return filepath.SkipDir
		}
		if !entry.Type().IsRegular() || !(strings.HasSuffix(entry.Name(), ".jsonl") || backend == chatmodel.BackendCodex && strings.HasSuffix(entry.Name(), ".jsonl.zst")) {
			return nil
		}
		if forPath != root {
			path = filepath.Join(root, strings.TrimPrefix(path, forPath))
		}
		if match(path) {
			found = path
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// FindClaudeSessionTranscriptInDirectory checks the native filename only in the
// reported project's encoded directory (or its hashed candidates). Because the
// encoding is lossy, the transcript must independently record the same cwd.
func FindClaudeSessionTranscriptInDirectory(nativeID, directory string) (string, error) {
	root, err := SessionTranscriptRoot(chatmodel.BackendClaude)
	if err != nil {
		return "", err
	}
	if path := findClaudeFileInDirectory(root, nativeID, directory); path != "" {
		return path, nil
	}
	return "", os.ErrNotExist
}

func findClaudeFileInDirectory(root, nativeID, directory string) string {
	directory = transcriptDirectory(directory)
	if directory == "" || !nativeSessionName(nativeID) {
		return ""
	}
	directories := []string{directory}
	if resolved, err := filepath.EvalSymlinks(directory); err == nil && !claudePathEqual(directory, resolved) {
		directories = append(directories, resolved)
	}
	for _, dir := range directories {
		encoded := claudeEncodedDirectory(dir)
		projects := []string{encoded}
		if len(encoded) > 200 {
			// Claude hashes long paths; hash formats vary. Check the actual cwd
			// instead of trusting the potentially shared truncated prefix.
			projects = nil
			entries, _ := os.ReadDir(root)
			for _, entry := range entries {
				if entry.IsDir() && claudeDirectoryPrefix(entry.Name(), encoded[:200]+"-") {
					projects = append(projects, entry.Name())
				}
			}
		}
		for _, project := range projects {
			if path := claudeProjectTranscript(root, project, nativeID); path != "" {
				cwd, err := InspectSessionTranscript(chatmodel.BackendClaude, nativeID, path)
				if err == nil && sameTranscriptDirectory(dir, cwd) {
					return path
				}
			}
		}
	}
	return ""
}

func claudeProjectTranscript(root, project, nativeID string) string {
	folder := filepath.Join(root, project)
	if info, err := os.Lstat(folder); err != nil || !info.IsDir() {
		return ""
	}
	path := filepath.Join(folder, nativeID+".jsonl")
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		return path
	}
	return ""
}

func transcriptDirectory(path string) string {
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
		return ""
	}
	return filepath.Clean(path)
}

func sameTranscriptDirectory(want, recorded string) bool {
	if recorded == "" {
		return false
	}
	if claudePathEqual(want, recorded) {
		return true
	}
	a, errA := filepath.EvalSymlinks(want)
	b, errB := filepath.EvalSymlinks(recorded)
	return errA == nil && errB == nil && claudePathEqual(a, b)
}

// IsStandardSessionTranscript tests the basename only, without filesystem I/O.
func IsStandardSessionTranscript(backend chatmodel.Backend, nativeID, path string) bool {
	if !backend.Native() || !nativeSessionName(nativeID) {
		return false
	}
	name := filepath.Base(path)
	if backend == chatmodel.BackendCodex {
		name = strings.TrimSuffix(name, ".zst")
	}
	return name == nativeID+".jsonl" || backend == chatmodel.BackendCodex && strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, "-"+nativeID+".jsonl")
}

// InspectSessionTranscript checks a known regular file independently of the
// provider's configured home. It returns the recorded cwd (empty if not known),
// or os.ErrNotExist when bounded metadata cannot identify the native session.
func InspectSessionTranscript(backend chatmodel.Backend, nativeID, path string) (string, error) {
	return inspectSessionTranscript(backend, nativeID, path, false)
}

func inspectSessionTranscript(backend chatmodel.Backend, nativeID, path string, identityOnly bool) (string, error) {
	if !backend.Native() || !nativeSessionName(nativeID) {
		return "", errNativeSessionAddress
	}
	file, err := OpenSessionTranscript(backend, path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	return file.inspect(context.Background(), nativeID, identityOnly)
}

func (t *SessionTranscript) Inspect(ctx context.Context, nativeID string) (string, error) {
	return t.inspect(ctx, nativeID, false)
}

func (t *SessionTranscript) inspect(ctx context.Context, nativeID string, identityOnly bool) (string, error) {
	if !t.backend.Native() || !nativeSessionName(nativeID) {
		return "", errNativeSessionAddress
	}
	if !t.compressed {
		return inspectTranscriptFile(t.backend, nativeID, transcriptContextReaderAt{ctx, t.file}, t.info.Size(), identityOnly, nil)
	}
	var cwd string
	err := t.WithDecodedRecords(ctx, func(input io.Reader) error {
		// Codex puts its session identity in the header. Do not inflate the
		// rest of a cold rollout just to establish which project owns it.
		var err error
		cwd, err = inspectTranscriptFile(t.backend, nativeID, nil, 0, identityOnly, input)
		return err
	})
	return cwd, err
}

const (
	transcriptSampleBytes  = 64 * 1024
	transcriptMaxHeadBytes = 4 * 1024 * 1024
)

type transcriptIdentity struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
}

type claudeTranscriptMetadata struct {
	Type      string `json:"type"`
	Session   string `json:"sessionId"`
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
	Relocated string `json:"relocatedCwd"`
	Sidechain bool   `json:"isSidechain"`
}

type codexTranscriptMetadata struct {
	transcriptIdentity
	Type    string             `json:"type"`
	Payload transcriptIdentity `json:"payload"`
}

func firstNonempty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func inspectTranscriptFile(backend chatmodel.Backend, nativeID string, file io.ReaderAt, size int64, identityOnly bool, stream io.Reader) (string, error) {
	matched, wrong := false, false
	cwd := ""
	visit := func(line []byte, truncated bool) bool {
		var id, directory string
		if backend == chatmodel.BackendCodex {
			var record codexTranscriptMetadata
			if truncated {
				fields := map[string]*string{"type": &record.Type, "id": &record.ID, "session_id": &record.SessionID, "cwd": &record.Cwd}
				payload := map[string]*string{"id": &record.Payload.ID, "session_id": &record.Payload.SessionID, "cwd": &record.Payload.Cwd}
				if !readTranscriptPrefix(line, fields, payload, nil) {
					return false
				}
			} else {
				// Older records can carry top-level identity independent of payload.
				var typeErr *json.UnmarshalTypeError
				if err := json.Unmarshal(line, &record); err != nil && (!errors.As(err, &typeErr) || typeErr.Field != "payload") {
					return false
				}
			}
			if record.Type != "session_meta" {
				return false
			}
			id = firstNonempty(record.Payload.ID, record.Payload.SessionID, record.ID, record.SessionID)
			directory = firstNonempty(record.Payload.Cwd, record.Cwd)
		} else {
			var record claudeTranscriptMetadata
			// Claude has arbitrary payloads in some records. Read only its
			// top-level metadata, independent of the shape of those payloads.
			if truncated {
				fields := map[string]*string{"type": &record.Type, "sessionId": &record.Session, "session_id": &record.SessionID, "cwd": &record.Cwd, "relocatedCwd": &record.Relocated}
				if !readTranscriptPrefix(line, fields, nil, &record.Sidechain) {
					return false
				}
			} else if json.Unmarshal(line, &record) != nil {
				return false
			}
			if record.Sidechain {
				return false
			}
			id = firstNonempty(record.Session, record.SessionID)
			switch record.Type {
			case "relocated":
				directory = record.Relocated
			case "user", "assistant":
				directory = record.Cwd
			default:
				if id != "" {
					directory = record.Cwd
				}
			}
		}
		if id != "" && id != nativeID {
			wrong = true
			return true
		}
		matched = matched || id != ""
		if matched {
			if dir := transcriptDirectory(directory); dir != "" {
				cwd = dir
			}
		}
		return matched && (identityOnly || backend == chatmodel.BackendCodex)
	}

	if stream != nil {
		limited := &io.LimitedReader{R: stream, N: transcriptMaxHeadBytes}
		if _, _, err := sampleTranscriptRecords(limited, 0, transcriptSampleBytes, func() bool { return limited.N > 0 }, visit); err != nil {
			return "", err
		}
		if wrong || !matched {
			return "", os.ErrNotExist
		}
		return cwd, nil
	}

	// Typically read only a short prefix. Permit a single longer line crossing
	// that boundary: Claude writes cwd and sessionId after the message, which
	// can contain an embedded image. The bounded suffix below independently
	// recovers complete records following a larger-than-budget first line.
	high := min(size, transcriptMaxHeadBytes)
	consumed, stop, err := sampleTranscriptRecords(io.NewSectionReader(file, 0, high), 0, transcriptSampleBytes, func() bool { return high == size }, visit)
	if err != nil {
		return "", err
	}
	if !stop && consumed < size {
		start := max(consumed, size-transcriptSampleBytes)
		var previous [1]byte
		if start > 0 {
			if _, err := file.ReadAt(previous[:], start-1); err != nil {
				return "", err
			}
		}
		// Align to a complete record before parsing the suffix.
		if start > 0 && previous[0] != '\n' {
			r := bufio.NewReader(io.NewSectionReader(file, start, size-start))
			partial, err := r.ReadBytes('\n')
			if err != nil && err != io.EOF {
				return "", err
			}
			start += int64(len(partial))
		}
		if _, _, err := sampleTranscriptRecords(io.NewSectionReader(file, start, size-start), start, size, func() bool { return true }, visit); err != nil {
			return "", err
		}
	}
	if wrong || !matched {
		return "", os.ErrNotExist
	}
	return cwd, nil
}

func sampleTranscriptRecords(input io.Reader, start, lineStartLimit int64, endsAtEOF func() bool, visit func([]byte, bool) bool) (int64, bool, error) {
	reader := bufio.NewReader(input)
	for start < lineStartLimit {
		line, err := reader.ReadBytes('\n')
		start += int64(len(line))
		if err != nil && err != io.EOF {
			return start, false, err
		}
		if len(line) > 0 && visit(line, err == io.EOF && !endsAtEOF()) {
			return start, true, nil
		}
		if err == io.EOF {
			break
		}
	}
	return start, false, nil
}

// Preserve already-read identity fields when a complete body will not fit the
// head budget. The JSON tokenizer distinguishes object fields from quotations
// and nested message data. A malformed prefix is not a positive match.
func readTranscriptPrefix(line []byte, fields, payload map[string]*string, sidechain *bool) bool {
	err := readTranscriptFields(jsontext.NewDecoder(bytes.NewReader(line)), fields, payload, sidechain)
	return err == nil || errors.Is(err, io.ErrUnexpectedEOF)
}

func readTranscriptFields(d *jsontext.Decoder, fields, payload map[string]*string, sidechain *bool) error {
	start, err := d.ReadToken()
	if err != nil {
		return err
	}
	if start.Kind() != '{' {
		return errors.New("transcript metadata is not an object")
	}
	for d.PeekKind() != '}' {
		key, err := d.ReadToken()
		if err != nil {
			return err
		}
		name := key.String()
		kind := d.PeekKind()
		switch {
		case fields[name] != nil && kind == '"':
			var value jsontext.Token
			value, err = d.ReadToken()
			if err == nil {
				*fields[name] = value.String()
			}
		case name == "payload" && payload != nil && kind == '{':
			err = readTranscriptFields(d, payload, nil, nil)
		case name == "isSidechain" && sidechain != nil && (kind == 't' || kind == 'f'):
			var value jsontext.Token
			value, err = d.ReadToken()
			if err == nil {
				*sidechain = value.Bool()
			}
		default:
			err = d.SkipValue()
		}
		if err != nil {
			return err
		}
	}
	_, err = d.ReadToken()
	return err
}
