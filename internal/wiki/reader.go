// Package wiki implements the bundled Wiki reader module. It only reads project
// artifacts; authentication, project selection and windows belong to the host.
package wiki

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const Directory = "docs/business-wiki"
const maxFile = 2 << 20
const maxArtifactBytes = 16 << 20
const maxFiles = 256

// MaxResponseBytes matches the Android transport's limit for an API body.
const MaxResponseBytes = 16 << 20

var ErrInvalid = errors.New("Wiki artifacts are incomplete or damaged")
var ErrRevision = errors.New("Wiki version is unavailable")
var ErrResponseTooLarge = errors.New("Wiki response is too large")
var identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,95}$`)
var fileDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)

type State struct {
	Status         string   `json:"status"`
	RevisionID     string   `json:"revision_id"`
	SourceSHA      string   `json:"source_sha"`
	SourceDirty    bool     `json:"source_dirty"`
	UpdatedAt      string   `json:"updated_at"`
	GeneratedFiles []string `json:"generated_files"`
}

type Revision struct {
	ID              string            `json:"revision_id"`
	ParentID        string            `json:"parent_revision_id"`
	Kind            string            `json:"kind"`
	CreatedAt       string            `json:"created_at"`
	SourceSHA       string            `json:"source_sha"`
	Dirty           bool              `json:"source_dirty"`
	Validation      string            `json:"validation"`
	Summary         string            `json:"summary"`
	Files           map[string]string `json:"files,omitempty"`
	RevisionContext *RevisionContext  `json:"revision_context,omitempty"`
}

// RevisionContext keeps the ordered user requests with the immutable version they
// produced. Text and clarification context are data, never executable prompts.
type RevisionContext struct {
	ID                 string            `json:"id"`
	PreviousRevisionID string            `json:"previous_revision_id"`
	Requests           []RevisionRequest `json:"requests"`
}

type RevisionRequest struct {
	Text       string   `json:"text"`
	MessageRef string   `json:"message_ref"`
	ReceivedAt string   `json:"received_at"`
	Context    string   `json:"context"`
	Status     string   `json:"status"`
	Resolution string   `json:"resolution"`
	Files      []string `json:"files"`
}

type Document struct {
	Path    string `json:"path"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

type Bundle struct {
	Status            string          `json:"status"`
	Updating          bool            `json:"updating"`
	State             State           `json:"state"`
	Revision          *Revision       `json:"revision"`
	Revisions         []Revision      `json:"revisions"`
	HistoryIncomplete bool            `json:"history_incomplete,omitempty"`
	Documents         []Document      `json:"documents"`
	Graph             json.RawMessage `json:"graph"`
	Changes           string          `json:"changes"`
}

func safePath(p string) bool {
	return fs.ValidPath(p) && !strings.ContainsAny(p, "\\\x00\r\n") &&
		p != ".business-wiki-state.json" && !strings.HasPrefix(p, ".wiki-history/")
}

// read checks every component for symlinks and confines the actual open with
// os.Root, even if the tree changes between the checks and the open.
func read(root *os.Root, name string) ([]byte, error) {
	if !fs.ValidPath(name) || strings.Contains(name, "\\") {
		return nil, ErrInvalid
	}
	parts := strings.Split(name, "/")
	for i := 1; i < len(parts); i++ {
		info, err := root.Lstat(strings.Join(parts[:i], "/"))
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, ErrInvalid
		}
	}
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || before.Size() > maxFile {
		return nil, ErrInvalid
	}
	f, err := root.OpenFile(name, os.O_RDONLY|openArtifactFlags, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile || !os.SameFile(before, info) {
		return nil, ErrInvalid
	}
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil || len(b) > maxFile || !utf8.Valid(b) {
		return nil, ErrInvalid
	}
	return b, nil
}

func revision(readFile func(string) ([]byte, error), id string) (Revision, error) {
	var r Revision
	if !identifier.MatchString(id) {
		return r, ErrInvalid
	}
	b, err := readFile(".wiki-history/revisions/" + id + "/revision.json")
	if err != nil || json.Unmarshal(b, &r) != nil || r.ID != id || len(r.Files) == 0 || len(r.Files) > maxFiles ||
		(r.ParentID != "" && !identifier.MatchString(r.ParentID)) ||
		(r.Validation != "passed" && !(r.Kind == "import" && r.Validation == "unverified")) {
		return r, ErrInvalid
	}
	for p, digest := range r.Files {
		if !safePath(p) || !fileDigest.MatchString(digest) {
			return r, ErrInvalid
		}
	}
	if c := r.RevisionContext; c != nil {
		if !identifier.MatchString(c.ID) || len(c.Requests) == 0 || (c.PreviousRevisionID != "" && !identifier.MatchString(c.PreviousRevisionID)) {
			return r, ErrInvalid
		}
		for _, request := range c.Requests {
			if strings.TrimSpace(request.Text) == "" || strings.TrimSpace(request.Resolution) == "" {
				return r, ErrInvalid
			}
			switch request.Status {
			case "applied", "partial", "not_applied", "superseded":
			default:
				return r, ErrInvalid
			}
			for _, file := range request.Files {
				if !safePath(file) {
					return r, ErrInvalid
				}
			}
		}
	}
	return r, nil
}

// Load returns one coherent snapshot. A nonempty requested version must belong
// to the published parent chain. Unpublished staging directories are never read.
func Load(projectDirectory, requested string) (Bundle, error) {
	bundle := emptyBundle()
	project, err := os.OpenRoot(projectDirectory)
	if err != nil {
		return bundle, ErrInvalid
	}
	defer project.Close()
	return LoadFromRoot(project, requested, nil)
}

func emptyBundle() Bundle {
	return Bundle{Status: "missing", Documents: []Document{}, Revisions: []Revision{}, Graph: json.RawMessage("null")}
}

// LoadFromRoot also lets the project host exclude a private subtree that lies
// within the published Wiki directory. Checks use Wiki-relative paths.
func LoadFromRoot(project *os.Root, requested string, allowed func(string) bool) (Bundle, error) {
	bundle := emptyBundle()
	if allowed != nil && !allowed(".") {
		return bundle, ErrInvalid
	}
	for _, p := range []string{"docs", Directory} {
		info, err := project.Lstat(p)
		if errors.Is(err, os.ErrNotExist) && requested == "" {
			return bundle, nil
		}
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return bundle, ErrInvalid
		}
	}
	root, err := project.OpenRoot(Directory)
	if err != nil {
		return bundle, ErrInvalid
	}
	defer root.Close()
	readFile := func(name string) ([]byte, error) {
		if allowed != nil && !allowed(name) {
			return nil, ErrInvalid
		}
		return read(root, name)
	}
	var state State
	b, stateErr := readFile(".business-wiki-state.json")
	if stateErr == nil {
		if json.Unmarshal(b, &state) != nil {
			return bundle, ErrInvalid
		}
	} else if !errors.Is(stateErr, os.ErrNotExist) {
		return bundle, ErrInvalid
	}
	bundle.Updating = state.Status == "in_progress"
	prefix := ""
	files := state.GeneratedFiles
	var selected Revision
	if state.RevisionID != "" {
		seen := map[string]bool{}
		for id := state.RevisionID; id != "" && len(seen) < 100; {
			seen[id] = true
			r, err := revision(readFile, id)
			if err != nil || seen[r.ParentID] {
				if id == state.RevisionID || id == requested {
					return bundle, ErrInvalid
				}
				// Keep the verified prefix, but never infer links beyond the gap.
				bundle.HistoryIncomplete = true
				break
			}
			if id == requested || requested == "" && id == state.RevisionID {
				selected = r
			}
			r.Files = nil
			bundle.Revisions = append(bundle.Revisions, r)
			id = r.ParentID
		}
		if selected.ID == "" {
			return bundle, ErrRevision
		}
		prefix = ".wiki-history/revisions/" + selected.ID + "/"
		state = State{} // The snapshot state never inherits fields from the live pointer.
		b, err = readFile(prefix + "state.json")
		if err != nil || json.Unmarshal(b, &state) != nil {
			return bundle, ErrInvalid
		}
		files = nil
		for p := range selected.Files {
			files = append(files, p)
		}
		bundle.Status = "published"
		if selected.Kind == "import" && selected.Validation == "unverified" {
			bundle.Status = "unverified"
		} else {
			if state.Status != "complete" || state.RevisionID != selected.ID ||
				state.SourceSHA != selected.SourceSHA || state.SourceDirty != selected.Dirty || len(files) != len(state.GeneratedFiles) {
				return bundle, ErrInvalid
			}
			seenFiles := map[string]bool{}
			for _, p := range state.GeneratedFiles {
				if _, ok := selected.Files[p]; !ok || seenFiles[p] {
					return bundle, ErrInvalid
				}
				seenFiles[p] = true
			}
		}
		b, err = readFile(prefix + "changes.md")
		if err != nil {
			return bundle, ErrInvalid
		}
		bundle.Changes = string(b)
		prefix += "files/"
	} else {
		if requested != "" {
			return bundle, ErrRevision
		}
		// Never expose half-written files from an initial generation.
		if bundle.Updating {
			bundle.State = state
			return bundle, nil
		}
		bundle.Status = "unversioned"
		if len(files) == 0 {
			files, err = legacyFiles(root, allowed)
			if err != nil {
				return bundle, ErrInvalid
			}
		}
	}
	if len(files) > maxFiles {
		return bundle, ErrInvalid
	}
	sort.Strings(files)
	total := 0
	for _, p := range files {
		if !safePath(p) {
			if prefix == "" && p == ".business-wiki-state.json" {
				continue // Old skill listed its own state among generated files.
			}
			return bundle, ErrInvalid
		}
		b, err := readFile(prefix + p)
		if err != nil {
			return bundle, ErrInvalid
		}
		total += len(b)
		if total > maxArtifactBytes {
			return bundle, ErrResponseTooLarge
		}
		if selected.ID != "" {
			digest := sha256.Sum256(b)
			if hex.EncodeToString(digest[:]) != selected.Files[p] {
				return bundle, ErrInvalid
			}
		}
		if strings.HasSuffix(p, ".md") {
			title := strings.TrimSuffix(path.Base(p), ".md")
			for _, line := range strings.Split(string(b), "\n") {
				if strings.HasPrefix(line, "# ") {
					title = strings.TrimSpace(strings.TrimPrefix(line, "# "))
					break
				}
			}
			bundle.Documents = append(bundle.Documents, Document{p, title, string(b)})
		} else if p == "impact-graph.json" {
			if !json.Valid(b) {
				return bundle, ErrInvalid
			}
			bundle.Graph = append(json.RawMessage(nil), b...)
		}
	}
	bundle.State = state
	if selected.ID != "" {
		selected.Files = nil
		bundle.Revision = &selected
	}
	if len(bundle.Documents) == 0 && !bundle.Updating {
		bundle.Status = "missing"
	}
	return bundle, nil
}

func legacyFiles(root *os.Root, allowed func(string) bool) ([]string, error) {
	var files []string
	for _, dir := range []string{".", "domains", "flows", "diagrams"} {
		if allowed != nil && !allowed(dir) {
			continue
		}
		info, err := root.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, ErrInvalid
		}
		f, err := root.OpenFile(dir, os.O_RDONLY|openDirectoryFlags, 0)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		opened, err := f.Stat()
		if err != nil || !opened.IsDir() || !os.SameFile(info, opened) {
			f.Close()
			return nil, ErrInvalid
		}
		entries, err := f.ReadDir(maxFiles + 1)
		f.Close()
		if err != nil && err != io.EOF || len(entries) > maxFiles {
			return nil, ErrInvalid
		}
		for _, e := range entries {
			if e.Type().IsRegular() && (strings.HasSuffix(e.Name(), ".md") || dir == "." && e.Name() == "impact-graph.json") {
				files = append(files, filepath.ToSlash(filepath.Join(dir, e.Name())))
			}
		}
	}
	return files, nil
}
