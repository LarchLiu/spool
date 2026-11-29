package wiki

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func put(t *testing.T, root, name string, value any) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	var data []byte
	if text, ok := value.(string); ok {
		data = []byte(text)
	} else {
		var err error
		data, err = json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
}
func snapshot(t *testing.T, root, id, parent, text string) {
	t.Helper()
	digest := sha256.Sum256([]byte(text))
	files := map[string]string{"index.md": hex.EncodeToString(digest[:])}
	prefix := Directory + "/.wiki-history/revisions/" + id + "/"
	put(t, root, prefix+"revision.json", Revision{ID: id, ParentID: parent, Validation: "passed", Kind: "update", SourceSHA: "abc", Files: files})
	put(t, root, prefix+"state.json", State{Status: "complete", RevisionID: id, SourceSHA: "abc", GeneratedFiles: []string{"index.md"}})
	put(t, root, prefix+"files/index.md", text)
	put(t, root, prefix+"changes.md", "# Changes\n"+id)
}
func TestPublishedSnapshotAndHistory(t *testing.T) {
	root := t.TempDir()
	snapshot(t, root, "old", "", "# Earlier\nold")
	snapshot(t, root, "latest", "old", "# Current\nnew")
	// Working files are deliberately incomplete. Readers only follow the pointer.
	put(t, root, Directory+"/.business-wiki-state.json", State{Status: "in_progress", RevisionID: "latest"})
	put(t, root, Directory+"/index.md", "# Unpublished")
	b, err := Load(root, "")
	if err != nil || b.Status != "published" || !b.Updating || len(b.Revisions) != 2 || b.Documents[0].Title != "Current" {
		t.Fatalf("bundle %+v: %v", b, err)
	}
	b, err = Load(root, "old")
	if err != nil || b.Documents[0].Title != "Earlier" || b.Revision.ID != "old" {
		t.Fatalf("old %+v: %v", b, err)
	}
	snapshot(t, root, "staging", "latest", "# Never published")
	if _, err = Load(root, "staging"); !errors.Is(err, ErrRevision) {
		t.Fatalf("unpublished revision: %v", err)
	}
	put(t, root, Directory+"/.wiki-history/revisions/latest/files/index.md", "# Corrupted")
	if _, err = Load(root, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("tampered snapshot: %v", err)
	}
}

func TestRevisionRequestsHistoryPreservesUserRequestsAcrossRevisions(t *testing.T) {
	root := t.TempDir()
	const content = "# Roles\nExisting, verified content"
	snapshot(t, root, "first", "", content)
	snapshot(t, root, "update", "first", content)
	snapshot(t, root, "followup", "update", content)
	first := RevisionRequest{Text: "/wiki revise 按产品负责人视角改写\n保留源码依据", Status: "applied", Resolution: "已调整表达，保留证据。", Files: []string{"index.md"}}
	second := RevisionRequest{Text: "选第二种。\n只调整术语，角色规则保持原样。", Context: "助手：1. 合并角色；2. 保留角色，仅调整术语。", MessageRef: "message-2", ReceivedAt: "2026-11-29T10:30:00Z", Status: "applied", Resolution: "现有术语已符合要求，产物未变化。", Files: []string{}}
	writeRevisionContext := func(id string, revisionContext RevisionContext) {
		t.Helper()
		name := Directory + "/.wiki-history/revisions/" + id + "/revision.json"
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		var r Revision
		if err := json.Unmarshal(data, &r); err != nil {
			t.Fatal(err)
		}
		r.Kind, r.RevisionContext = "revise", &revisionContext
		put(t, root, name, r)
	}
	writeRevisionContext("first", RevisionContext{ID: "revision-task-1", Requests: []RevisionRequest{first}})
	writeRevisionContext("followup", RevisionContext{ID: "revision-task-1", PreviousRevisionID: "first", Requests: []RevisionRequest{first, second}})
	put(t, root, Directory+"/.business-wiki-state.json", State{Status: "complete", RevisionID: "followup"})
	b, err := Load(root, "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Revision.Kind != "revise" || b.Revision.RevisionContext.PreviousRevisionID != "first" || len(b.Revisions) != 3 || b.Revisions[1].RevisionContext != nil {
		t.Fatalf("revision task grouping or earlier revision lost: %+v", b)
	}
	// The same API representation carries every original message in order, even
	// when the revision has no document changes and an update intervened.
	encoded, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Revision struct {
			Kind    string           `json:"kind"`
			Context *RevisionContext `json:"revision_context"`
		} `json:"revision"`
	}
	if err := json.Unmarshal(encoded, &contract); err != nil || contract.Revision.Kind != "revise" || contract.Revision.Context == nil || contract.Revision.Context.ID != "revision-task-1" {
		t.Fatalf("revision request API contract lost: %s: %v", encoded, err)
	}
	var transported Bundle
	if err := json.Unmarshal(encoded, &transported); err != nil || !reflect.DeepEqual(transported.Revisions[0].RevisionContext.Requests, []RevisionRequest{first, second}) {
		t.Fatalf("request text/context lost in transport: %s: %v", encoded, err)
	}
	old, err := Load(root, "first")
	if err != nil || !reflect.DeepEqual(old.Revision.RevisionContext.Requests, []RevisionRequest{first}) || old.Documents[0].Content != b.Documents[0].Content {
		t.Fatalf("old requests changed or record-only revision became unreadable: %+v %v", old, err)
	}
}
func TestMissingLegacyAndInitialGeneration(t *testing.T) {
	root := t.TempDir()
	b, err := Load(root, "")
	if err != nil || b.Status != "missing" {
		t.Fatalf("missing: %+v %v", b, err)
	}
	put(t, root, Directory+"/index.md", "# Legacy")
	b, err = Load(root, "")
	if err != nil || b.Status != "unversioned" || b.Documents[0].Title != "Legacy" {
		t.Fatalf("legacy: %+v %v", b, err)
	}
	put(t, root, Directory+"/.business-wiki-state.json", State{Status: "in_progress"})
	b, err = Load(root, "")
	if err != nil || b.Status != "missing" || !b.Updating || len(b.Documents) != 0 {
		t.Fatalf("initial: %+v %v", b, err)
	}
}

func TestRejectsIncompletePublishedRevisionRequests(t *testing.T) {
	for _, revisionContext := range []RevisionContext{
		{ID: "round-1"},
		{ID: "../outside", Requests: []RevisionRequest{{Text: "adjust", Status: "applied", Resolution: "Adjusted"}}},
		{ID: "round-1", Requests: []RevisionRequest{{Text: "adjust", Status: "pending", Resolution: "Waiting"}}},
		{ID: "round-1", Requests: []RevisionRequest{{Text: "adjust", Status: "applied", Resolution: "Adjusted", Files: []string{"../secret.md"}}}},
	} {
		root := t.TempDir()
		snapshot(t, root, "latest", "", "# Current")
		digest := sha256.Sum256([]byte("# Current"))
		put(t, root, Directory+"/.wiki-history/revisions/latest/revision.json", Revision{ID: "latest", Validation: "passed", SourceSHA: "abc", RevisionContext: &revisionContext, Files: map[string]string{"index.md": hex.EncodeToString(digest[:])}})
		put(t, root, Directory+"/.business-wiki-state.json", State{Status: "complete", RevisionID: "latest"})
		if _, err := Load(root, ""); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid published revision requests accepted: %+v: %v", revisionContext, err)
		}
	}
}
func TestRejectsUnsafeArtifactPaths(t *testing.T) {
	for _, name := range []string{"../secret.md", "/secret.md", "domains\\secret.md", ".wiki-history/private.md"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			put(t, root, Directory+"/.business-wiki-state.json", State{GeneratedFiles: []string{name}})
			if _, err := Load(root, ""); !errors.Is(err, ErrInvalid) {
				t.Fatalf("unsafe path: %v", err)
			}
		})
	}
	t.Run("symlink", func(t *testing.T) {
		root := t.TempDir()
		put(t, root, "secret.md", "private")
		put(t, root, Directory+"/.business-wiki-state.json", State{GeneratedFiles: []string{"index.md"}})
		if err := os.Symlink(filepath.Join(root, "secret.md"), filepath.Join(root, Directory, "index.md")); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(root, ""); !errors.Is(err, ErrInvalid) {
			t.Fatalf("symlink: %v", err)
		}
	})
}

func TestDamagedAncestorDoesNotHideReadableVersions(t *testing.T) {
	for _, damage := range []string{"missing", "malformed", "wrong-revision", "invalid-files", "cycle"} {
		t.Run(damage, func(t *testing.T) {
			root := t.TempDir()
			snapshot(t, root, "oldest", "", "# Oldest")
			snapshot(t, root, "broken", "oldest", "# Broken")
			snapshot(t, root, "previous", "broken", "# Previous")
			snapshot(t, root, "latest", "previous", "# Latest")
			put(t, root, Directory+"/.business-wiki-state.json", State{Status: "complete", RevisionID: "latest"})
			name := Directory + "/.wiki-history/revisions/broken/revision.json"
			switch damage {
			case "missing":
				if err := os.Remove(filepath.Join(root, name)); err != nil {
					t.Fatal(err)
				}
			case "malformed":
				put(t, root, name, "not JSON")
			case "wrong-revision":
				put(t, root, name, Revision{ID: "unrelated", ParentID: "oldest", Validation: "passed", Files: map[string]string{"index.md": strings.Repeat("a", 64)}})
			case "invalid-files":
				put(t, root, name, Revision{ID: "broken", ParentID: "oldest", Validation: "passed", Files: map[string]string{"index.md": "not-a-digest"}})
			case "cycle":
				snapshot(t, root, "broken", "latest", "# Broken")
			}
			for _, tt := range []struct{ requested, id, title string }{{"", "latest", "Latest"}, {"previous", "previous", "Previous"}} {
				b, err := Load(root, tt.requested)
				if err != nil || b.Revision == nil || b.Revision.ID != tt.id || len(b.Documents) != 1 || b.Documents[0].Title != tt.title ||
					!b.HistoryIncomplete || len(b.Revisions) != 2 || b.Revisions[0].ID != "latest" || b.Revisions[1].ID != "previous" {
					t.Fatalf("read %q with partial history: %+v: %v", tt.requested, b, err)
				}
			}
			if _, err := Load(root, "broken"); !errors.Is(err, ErrInvalid) {
				t.Fatalf("direct request for broken revision: %v", err)
			}
			if _, err := Load(root, "oldest"); !errors.Is(err, ErrRevision) {
				t.Fatalf("revision beyond the gap is not known to be published: %v", err)
			}
			if err := os.Remove(filepath.Join(root, Directory, ".wiki-history/revisions/latest/revision.json")); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(root, ""); !errors.Is(err, ErrInvalid) {
				t.Fatalf("damage to the published head is not recoverable: %v", err)
			}
		})
	}
}

func TestSelectedSnapshotRequiresReadableChanges(t *testing.T) {
	for _, damage := range []string{"missing", "oversized", "not-a-file", "not-utf8"} {
		t.Run(damage, func(t *testing.T) {
			root := t.TempDir()
			snapshot(t, root, "old", "", "# Old")
			snapshot(t, root, "latest", "old", "# Latest")
			put(t, root, Directory+"/.business-wiki-state.json", State{Status: "complete", RevisionID: "latest"})
			breakChanges := func(id string) {
				t.Helper()
				name := Directory + "/.wiki-history/revisions/" + id + "/changes.md"
				absolute := filepath.Join(root, name)
				if err := os.Remove(absolute); err != nil {
					t.Fatal(err)
				}
				switch damage {
				case "oversized":
					put(t, root, name, strings.Repeat("x", maxFile+1))
				case "not-a-file":
					if err := os.Mkdir(absolute, 0700); err != nil {
						t.Fatal(err)
					}
				case "not-utf8":
					put(t, root, name, "\xff")
				}
			}
			breakChanges("old")
			if _, err := Load(root, "old"); !errors.Is(err, ErrInvalid) {
				t.Fatalf("selected old snapshot accepted damaged changes: %v", err)
			}
			if b, err := Load(root, ""); err != nil || b.Changes != "# Changes\nlatest" {
				t.Fatalf("damage to unselected snapshot changes affected the latest: %q, %v", b.Changes, err)
			}
			breakChanges("latest")
			if _, err := Load(root, ""); !errors.Is(err, ErrInvalid) {
				t.Fatalf("latest snapshot accepted damaged changes: %v", err)
			}
		})
	}
}

func TestUnverifiedImportRemainsReadableWithOriginalNullState(t *testing.T) {
	root := t.TempDir()
	const content = "# Imported"
	prefix := Directory + "/.wiki-history/revisions/imported/"
	snapshot(t, root, "imported", "", content)
	digest := sha256.Sum256([]byte(content))
	put(t, root, prefix+"revision.json", Revision{ID: "imported", Kind: "import", Validation: "unverified", Files: map[string]string{"index.md": hex.EncodeToString(digest[:])}})
	put(t, root, prefix+"state.json", "null")
	put(t, root, Directory+"/.business-wiki-state.json", State{Status: "complete", RevisionID: "imported"})
	if b, err := Load(root, ""); err != nil || b.Status != "unverified" || b.Changes != "# Changes\nimported" || b.State.RevisionID != "" {
		t.Fatalf("legacy import or its original state not readable: %+v %v", b, err)
	}
}

func TestPublishedHistoryIsBoundedWithoutHidingLatest(t *testing.T) {
	root := t.TempDir()
	parent := ""
	for i := 0; i < 102; i++ {
		id := fmt.Sprintf("revision-%03d", i)
		snapshot(t, root, id, parent, "# Version")
		parent = id
	}
	put(t, root, Directory+"/.business-wiki-state.json", State{Status: "complete", RevisionID: parent})
	b, err := Load(root, "")
	if err != nil || b.Revision.ID != parent || len(b.Revisions) != 100 {
		t.Fatalf("bounded history: %d %v", len(b.Revisions), err)
	}
}
