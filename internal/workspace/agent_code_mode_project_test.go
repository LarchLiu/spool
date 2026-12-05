package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"spool/internal/model"
	"spool/internal/taskflow"
	"spool/internal/wiki"
)

func codeModeProjectTestGrant(t *testing.T, s *Store, user User, project Project) agentMCPGrant {
	t.Helper()
	chat, err := s.CreateChat(user.ID, project.ID, model.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	_, identity, err := s.login(user.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	return agentMCPGrant{chat: chat.ID, identity: identity, ctx: t.Context()}
}

func activateCodeModeProjectTestGrant(t *testing.T, a *App, grant agentMCPGrant) agentMCPGrant {
	t.Helper()
	turn, err := a.store.beginTurnBy(grant.chat, "Review the project board", model.BackendCodex, "ask", nil, grant.identity.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.live = map[string]model.Turn{grant.chat: turn}
	config, release, err := a.agentMCPGrant(t.Context(), grant.identity, grant.chat, turn.ID)
	if err != nil || config == nil {
		t.Fatalf("activate project chat MCP: %v", err)
	}
	t.Cleanup(a.closeAgentMCP)
	t.Cleanup(release)
	a.agentMCP.mu.Lock()
	defer a.agentMCP.mu.Unlock()
	return *a.agentMCP.grants[tokenHash(config.Token)]
}

func projectCapabilityMap(a *App, grant agentMCPGrant) map[string]codeModeCapability {
	caps := map[string]codeModeCapability{}
	for _, cap := range a.projectCodeModeCapabilities(grant) {
		caps[cap.ID] = cap
	}
	return caps
}

func TestProjectCodeModeWikiReadsPublishedSnapshots(t *testing.T) {
	s := testStore(t)
	u := testUser(t, s, "code-mode-wiki")
	p := testProject(t, s, u)
	grant := codeModeProjectTestGrant(t, s, u, p)
	a := &App{store: s}
	write := func(path string, data []byte) {
		t.Helper()
		name := filepath.Join(p.Path, wiki.Directory, path)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeJSON := func(path string, value any) {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		write(path, raw)
	}
	publish := func(id, parent, body string) {
		t.Helper()
		prefix := ".wiki-history/revisions/" + id + "/"
		write(prefix+"files/guide.md", []byte(body))
		write(prefix+"changes.md", []byte("# Changes"))
		writeJSON(prefix+"revision.json", wiki.Revision{ID: id, ParentID: parent, Validation: "passed", Files: map[string]string{"guide.md": fmt.Sprintf("%x", sha256.Sum256([]byte(body)))}})
		writeJSON(prefix+"state.json", wiki.State{Status: "complete", RevisionID: id, GeneratedFiles: []string{"guide.md"}})
	}
	body := "# Guide\nFind this term: ORCHARD.\n" + strings.Repeat("果", 3200)
	publish("prior", "", "# Guide\nHistorical content")
	publish("current", "prior", body)
	publish("staged", "current", "# Guide\nUnpublished")
	writeJSON(".business-wiki-state.json", wiki.State{Status: "in_progress", RevisionID: "current"})
	write("guide.md", []byte("# Unpublished working copy"))

	caps := projectCapabilityMap(a, grant)
	if caps["wiki.search"].Access != "read" || caps["wiki.read"].Access != "read" || caps["wiki.update"].Call != nil {
		t.Fatalf("Wiki discovery contains unexpected capabilities: %v", caps)
	}
	search, err := caps["wiki.search"].Call(t.Context(), json.RawMessage(`{"query":"orchard"}`))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(search)
	if err != nil {
		t.Fatal(err)
	}
	var matches struct {
		Revision string            `json:"revision"`
		Hits     []codeModeWikiHit `json:"hits"`
	}
	if err := json.Unmarshal(encoded, &matches); err != nil || matches.Revision != "current" || len(matches.Hits) != 1 || matches.Hits[0].Path != "guide.md" {
		t.Fatalf("published search result: %s, %v", encoded, err)
	}
	read := func(args string) (map[string]any, error) {
		t.Helper()
		v, err := caps["wiki.read"].Call(t.Context(), json.RawMessage(args))
		if err != nil {
			return nil, err
		}
		return v.(map[string]any), nil
	}
	offset := 0
	var combined strings.Builder
	for {
		args := fmt.Sprintf(`{"path":"guide.md","revision":"current","offset":%d}`, offset)
		part, err := read(args)
		if err != nil || part["revision"] != "current" || !utf8.ValidString(part["content"].(string)) {
			t.Fatalf("reading published content: %+v, %v", part, err)
		}
		combined.WriteString(part["content"].(string))
		next, ok := part["next_offset"].(int)
		if !ok {
			break
		}
		if next <= offset || next != combined.Len() {
			t.Fatalf("read offset did not advance correctly: %d to %d", offset, next)
		}
		offset = next
	}
	if combined.String() != body {
		t.Fatal("chunks did not reconstruct the published document")
	}
	if historical, err := read(`{"path":"guide.md","revision":"prior"}`); err != nil || historical["content"] != "# Guide\nHistorical content" {
		t.Fatalf("expected historical content, got %+v, %v", historical, err)
	}
	if _, err := read(`{"path":"guide.md","revision":"staged"}`); !errors.Is(err, wiki.ErrRevision) {
		t.Fatalf("staged revision exposed: %v", err)
	}
	for _, args := range []string{`{"path":"../guide.md"}`, `{"path":"guide.md","project_id":"other"}`} {
		if _, err := read(args); err == nil {
			t.Fatalf("Wiki accepted unsupported arguments %s", args)
		}
	}
}

func TestProjectCodeModeWikiLegacyContinuationPinsContent(t *testing.T) {
	s := testStore(t)
	u := testUser(t, s, "code-mode-legacy-wiki")
	p := testProject(t, s, u)
	grant := codeModeProjectTestGrant(t, s, u, p)
	caps := projectCapabilityMap(&App{store: s}, grant)
	root := filepath.Join(p.Path, wiki.Directory)
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "guide.md"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(args string) (map[string]any, error) {
		t.Helper()
		v, err := caps["wiki.read"].Call(t.Context(), json.RawMessage(args))
		if err != nil {
			return nil, err
		}
		return v.(map[string]any), nil
	}
	body := "# Guide\n" + strings.Repeat("果", 1500)
	write(body)
	first, err := read(`{"path":"guide.md"}`)
	if err != nil || first["status"] != "unversioned" {
		t.Fatalf("first legacy read: %+v, %v", first, err)
	}
	revision, offset := first["revision"].(string), first["next_offset"].(int)
	if revision == "" || offset <= 0 {
		t.Fatalf("legacy continuation unavailable: revision %q, offset %d", revision, offset)
	}
	v, err := caps["wiki.search"].Call(t.Context(), json.RawMessage(`{"query":"guide"}`))
	if err != nil {
		t.Fatal(err)
	}
	var search struct{ Revision string }
	encoded, _ := json.Marshal(v)
	if err := json.Unmarshal(encoded, &search); err != nil || search.Revision != revision {
		t.Fatalf("search did not return the same revision: %s, %v", encoded, err)
	}
	if _, err := read(fmt.Sprintf(`{"path":"guide.md","offset":%d}`, offset)); !errors.Is(err, wiki.ErrRevision) {
		t.Fatalf("unpinned legacy continuation: %v", err)
	}
	args := fmt.Sprintf(`{"path":"guide.md","offset":%d,"revision":%q}`, offset, revision)
	second, err := read(args)
	if err != nil || first["content"].(string)+second["content"].(string) != body {
		t.Fatalf("unchanged continuation failed: %v", err)
	}
	// Keep the size and UTF-8 byte boundaries unchanged; an offset alone
	// would still look valid after these contents change.
	write(strings.ReplaceAll(body, "果", "花"))
	if _, err := read(args); !errors.Is(err, wiki.ErrRevision) {
		t.Fatalf("changed legacy continuation was not rejected: %v", err)
	}
	if fresh, err := read(`{"path":"guide.md"}`); err != nil || fresh["revision"] == revision {
		t.Fatalf("fresh read did not pick up the edit: revision %v, %v", fresh["revision"], err)
	}
}

func TestProjectCodeModeKanbanTasks(t *testing.T) {
	s := testStore(t)
	u := testUser(t, s, "code-mode-board")
	p, other := testProject(t, s, u), testProject(t, s, u)
	grant := codeModeProjectTestGrant(t, s, u, p)
	a := &App{store: s}
	grant = activateCodeModeProjectTestGrant(t, a, grant)
	store := a.taskStore()
	caps := projectCapabilityMap(a, grant)
	if caps["tasks.list"].Access != "read" || caps["tasks.create"].Access != "write" || caps["tasks.update"].Access != "write" {
		t.Fatalf("Kanban discovery contains unexpected capabilities: %v", caps)
	}
	call := func(id, args string) (any, error) {
		t.Helper()
		return caps[id].Call(t.Context(), json.RawMessage(args))
	}
	created, err := call("tasks.create", `{"title":"Review outline"}`)
	if err != nil {
		t.Fatal(err)
	}
	ref := created.(codeModeTaskRef)
	if !model.ValidID(ref.ID) || ref.Version != 1 {
		t.Fatalf("unexpected new card ref: %+v", ref)
	}
	// Simulate the existing Kanban editor modifying fields omitted from the
	// Code Mode contract, then make a partial update from Code Mode.
	item, err := store.SaveItem(u.ID, p.ID, taskflow.Item{ID: ref.ID, Version: ref.Version, Title: "Review outline", Acceptance: "Use the newest draft", Assignee: u.ID, Labels: []string{"docs"}, Priority: "P2"})
	if err != nil {
		t.Fatal(err)
	}
	update := func(id string, version int, fields string) (any, error) {
		return call("tasks.update", fmt.Sprintf(`{"id":%q,"version":%d,%s}`, id, version, fields))
	}
	updated, err := update(ref.ID, item.Version, `"status":"ready","description":"From code mode"`)
	if err != nil || updated.(codeModeTaskRef).Version != item.Version+1 {
		t.Fatalf("updating card: %+v, %v", updated, err)
	}
	if _, err := update(ref.ID, item.Version, `"title":"Stale update"`); !errors.Is(err, taskflow.ErrConflict) {
		t.Fatalf("stale update should conflict, got %v", err)
	}
	if _, err := update(ref.ID, item.Version+1, `"status":"running"`); err == nil {
		t.Fatal("planning update allowed an execution transition")
	}
	if _, err := call("tasks.create", `{"title":"Attempt execution","execute":true}`); err == nil {
		t.Fatal("creation accepted execution fields")
	}
	if _, err := call("tasks.create", `{"title":"Already completed","status":"done"}`); err == nil {
		t.Fatal("creation accepted an invalid initial status")
	}
	if _, err := call("tasks.create", `{"status":"draft"}`); err == nil {
		t.Fatal("creation accepted a missing title")
	}
	foreign, err := store.SaveItem(u.ID, other.ID, taskflow.Item{Title: "Other project"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := update(foreign.ID, foreign.Version, `"title":"Cross-project update"`); !errors.Is(err, taskflow.ErrNotFound) {
		t.Fatalf("cross-project write should be unavailable, got %v", err)
	}
	if _, err := call("tasks.create", `{"title":"A second card","status":"ready"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveItem(u.ID, p.ID, taskflow.Item{Title: "Deleted card", Deleted: true}); err != nil {
		t.Fatal(err)
	}
	v, err := call("tasks.list", `{"limit":1}`)
	if err != nil {
		t.Fatal(err)
	}
	page := v.(taskflow.Page[codeModeTaskCard])
	if len(page.Items) != 1 || page.Next != page.Items[0].ID {
		t.Fatalf("first page is not bounded: %+v", page)
	}
	v, err = call("tasks.list", fmt.Sprintf(`{"limit":1,"after":%q}`, page.Next))
	if err != nil {
		t.Fatal(err)
	}
	next := v.(taskflow.Page[codeModeTaskCard])
	if len(next.Items) != 1 || next.Next != "" || next.Items[0].ID == page.Items[0].ID {
		t.Fatalf("incorrect next page: %+v", next)
	}
	board, err := store.Board(u.ID, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, card := range board.Items {
		if card.ID == ref.ID {
			item = card
		}
	}
	if len(board.Tasks) != 0 || len(board.Items) != 2 || item.Version != ref.Version+2 || item.Status != "ready" || item.Description != "From code mode" || item.Assignee != u.ID || len(item.Labels) != 1 || item.Acceptance != "Use the newest draft" {
		t.Fatalf("board item update changed unrelated data: %+v (%+v)", item, board)
	}

	if _, err := s.ConfigureProjectTasks(taskflow.ProjectConfig{Project: p.ID, Owner: u.ID}); err != nil {
		t.Fatal(err)
	}
	task, err := store.Create(u.ID, p.ID, taskflow.CreateTask{RequestID: model.NewID(), Title: item.Title, Acceptance: item.Acceptance, Delivery: "worktree_output", Item: item.ID, SourceVersion: item.ContentVersion, Execute: true})
	if err != nil {
		t.Fatal(err)
	}
	v, err = call("tasks.list", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	page = v.(taskflow.Page[codeModeTaskCard])
	var linked codeModeTaskCard
	for _, card := range page.Items {
		if card.ID == item.ID {
			linked = card
		}
	}
	if linked.Status != "running" || !linked.LinkedExecution {
		t.Fatalf("linked board status not projected: %+v", linked)
	}
	if _, err := update(item.ID, item.Version, `"status":"done"`); err == nil {
		t.Fatal("Code Mode changed the status of a linked execution")
	}
	if _, err := update(item.ID, item.Version, `"acceptance":"Review the updated outline"`); err != nil {
		t.Fatalf("Code Mode could not update linked card acceptance: %v", err)
	}
	v, err = call("tasks.list", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, card := range v.(taskflow.Page[codeModeTaskCard]).Items {
		if card.ID == item.ID && (card.Status != "ready" || !card.LinkedExecution || card.Version != item.Version+1 || card.Acceptance != "Review the updated outline") {
			t.Fatalf("updated card did not preserve the pending source-change state: %+v", card)
		}
	}
	if persisted, err := store.Task(u.ID, p.ID, task.ID); err != nil || persisted.Status != "queued" || persisted.Spec.Title != item.Title || persisted.Spec.Acceptance != item.Acceptance {
		t.Fatalf("planning update changed frozen execution: %+v, %v", persisted, err)
	}
}

func TestProjectCodeModeTaskEditsRecheckPermissionsInsideWriteTransaction(t *testing.T) {
	for _, tc := range []struct {
		name   string
		revoke func(context.Context, *sql.Tx, Project, agentMCPGrant) error
	}{
		{"membership", func(ctx context.Context, tx *sql.Tx, p Project, grant agentMCPGrant) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM project_members WHERE project_id=? AND user_id=?`, p.ID, grant.identity.User.ID)
			return err
		}},
		{"board ACL", func(ctx context.Context, tx *sql.Tx, p Project, grant agentMCPGrant) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO taskflow_objects(kind,id,project_id,version,body) VALUES('project_config',?,?,1,'{}')`, p.ID, p.ID)
			return err
		}},
		{"source login", func(ctx context.Context, tx *sql.Tx, p Project, grant agentMCPGrant) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM auth_sessions WHERE token_hash=?`, grant.identity.TokenHash)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			user := testUser(t, s, "code-mode-board-revocation")
			project := testProject(t, s, user)
			a := &App{store: s}
			grant := activateCodeModeProjectTestGrant(t, a, codeModeProjectTestGrant(t, s, user, project))
			store := a.taskStore()
			card, err := store.SaveItem(user.ID, project.ID, taskflow.Item{Title: "Unchanged draft"})
			if err != nil {
				t.Fatal(err)
			}
			auth := a.codeModeTaskWriteAuthorization(t.Context(), grant, project.ID, nil)
			check := auth.Check
			// Inject the authoritative change after any preflight and confirm the
			// write consults the board state in its own transaction.
			auth.Check = func(ctx context.Context, tx *sql.Tx) error {
				if err := check(ctx, tx); err != nil {
					return fmt.Errorf("baseline transaction must allow edit: %v", err)
				}
				if err := tc.revoke(ctx, tx, project, grant); err != nil {
					return err
				}
				return check(ctx, tx)
			}
			if _, err := createCodeModeTask(t.Context(), store, user.ID, project.ID, json.RawMessage(`{"title":"New draft"}`), auth); !errors.Is(err, taskflow.ErrPermission) {
				t.Fatalf("create ignored the updated permission: %v", err)
			}
			patch := json.RawMessage(fmt.Sprintf(`{"id":%q,"version":%d,"title":"Patched"}`, card.ID, card.Version))
			if _, err := updateCodeModeTask(t.Context(), store, user.ID, project.ID, patch, auth); !errors.Is(err, taskflow.ErrPermission) {
				t.Fatalf("update ignored the updated permission: %v", err)
			}
			board, err := store.Board(user.ID, project.ID)
			if err != nil || len(board.Items) != 1 || board.Items[0].Title != card.Title || board.Items[0].Version != card.Version {
				t.Fatalf("rejected write changed persisted cards: %+v (%v)", board.Items, err)
			}
		})
	}
}

func TestProjectCodeModeFeatureDraftContract(t *testing.T) {
	s := testStore(t)
	u := testUser(t, s, "code-mode-execute")
	p := testProject(t, s, u)
	grant := codeModeProjectTestGrant(t, s, u, p)
	a := &App{store: s}
	grant = activateCodeModeProjectTestGrant(t, a, grant)
	if _, err := s.ConfigureProjectTasks(taskflow.ProjectConfig{Project: p.ID, Owner: u.ID}); err != nil {
		t.Fatal(err)
	}
	execute := func(script string, dst any) {
		t.Helper()
		code, err := json.Marshal(map[string]string{"code": script})
		if err != nil {
			t.Fatal(err)
		}
		result, err := a.executeCodeMode(t.Context(), grant, code)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(result, dst); err != nil {
			t.Fatalf("decoding Code Mode result %s: %v", result, err)
		}
	}
	var actual struct {
		Rejected int                             `json:"rejected"`
		Created  codeModeTaskRef                 `json:"created"`
		Edited   codeModeTaskRef                 `json:"edited"`
		Before   taskflow.Page[codeModeTaskCard] `json:"before"`
		After    taskflow.Page[codeModeTaskCard] `json:"after"`
	}
	execute(`
		let rejected = 0;
		async function checkRejected(id, args) {
			try { await api.call(id, args); } catch (_) { rejected++; }
		}
		const tooManyBytes = "果".repeat(2731);
		for (const args of [{Title: "Wrong casing"}, {title: "Unknown field", project_id: "other"}, {title: null},
			{title: "Wrong type", acceptance: 1}, {title: "Too many characters", acceptance: "a".repeat(8193)},
			{title: "Too many bytes", acceptance: tooManyBytes}, {title: "Attempt execution", execute: true}]) {
			await checkRejected("tasks.create", args);
		}
		const created = await api.call("tasks.create", {
			title: "Export selected cards", description: "Export only the selected cards as CSV.",
			acceptance: "- The CSV contains the selected cards.", priority: "P1"
		});
		const before = await api.call("tasks.list", {limit: 1});
		await checkRejected("tasks.update", {...created, acceptance: null});
		await checkRejected("tasks.update", {...created, acceptance: tooManyBytes});
		const updated = await api.call("tasks.update", {...created, acceptance: "- " + "a".repeat(253) + "果".repeat(2645) + "bb"});
		const edited = await api.call("tasks.update", {...updated, title: "Export selected cards as CSV"});
		const after = await api.call("tasks.list", {limit: 1});
		return {rejected, created, edited, before, after};`, &actual)
	if actual.Rejected != 9 || actual.Created.Version != 1 || actual.Edited.ID != actual.Created.ID || actual.Edited.Version != 3 {
		t.Fatalf("invalid schema or update results: %+v", actual)
	}
	if len(actual.Before.Items) != 1 || actual.Before.Next != "" {
		t.Fatalf("expected one feature draft: %+v", actual.Before)
	}
	before := actual.Before.Items[0]
	description := "Export only the selected cards as CSV."
	if before.codeModeTaskRef != actual.Created || before.Status != "draft" || before.Title != "Export selected cards" || before.Description != description ||
		before.Priority != "P1" || before.Acceptance != "- The CSV contains the selected cards." || before.AcceptanceTruncated || before.LinkedExecution {
		t.Fatalf("unexpected new feature draft: %+v", before)
	}
	if len(actual.After.Items) != 1 || actual.After.Next != "" {
		t.Fatalf("expected the edited feature draft: %+v", actual.After)
	}
	after := actual.After.Items[0]
	prefix := "- " + strings.Repeat("a", 253)
	if after.codeModeTaskRef != actual.Edited || after.Acceptance != prefix || !after.AcceptanceTruncated || !utf8.ValidString(after.Acceptance) {
		t.Fatalf("invalid acceptance preview after edit: %+v", after)
	}
	checkBoard := func(version int, wantAcceptance string) {
		t.Helper()
		board, err := a.taskStore().Board(u.ID, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(board.Items) != 1 || len(board.Tasks) != 0 {
			t.Fatalf("expected exactly one planning item and no executions, got %d items and %d tasks", len(board.Items), len(board.Tasks))
		}
		item := board.Items[0]
		if item.ID != actual.Created.ID || item.Version != version || item.ContentVersion != version || item.Title != "Export selected cards as CSV" ||
			item.Description != description || item.Priority != "P1" || item.Status != "draft" || item.Task != "" || item.Acceptance != wantAcceptance {
			t.Fatalf("unexpected saved draft at version %d: %+v", version, item)
		}
	}
	checkBoard(3, prefix+strings.Repeat("果", 2645)+"bb")
	var cleared codeModeTaskRef
	execute(fmt.Sprintf(`return await api.call("tasks.update", {id: %q, version: %d, acceptance: ""});`, actual.Edited.ID, actual.Edited.Version), &cleared)
	if cleared.ID != actual.Created.ID || cleared.Version != 4 {
		t.Fatalf("unexpected cleared card ref: %+v", cleared)
	}
	checkBoard(4, "")
}

func TestProjectCodeModeTaskListBoundsEscapedText(t *testing.T) {
	s := testStore(t)
	u := testUser(t, s, "code-mode-large-page")
	p := testProject(t, s, u)
	grant := codeModeProjectTestGrant(t, s, u, p)
	a := &App{store: s}
	preview := strings.Repeat("<", 256)
	for range 10 {
		if _, err := a.taskStore().SaveItem(u.ID, p.ID, taskflow.Item{
			Title: strings.Repeat("<", 640), Description: preview, Acceptance: preview,
		}); err != nil {
			t.Fatal(err)
		}
	}
	list := projectCapabilityMap(a, grant)["tasks.list"].Call
	seen := map[string]bool{}
	for cursor := ""; ; {
		v, err := list(t.Context(), json.RawMessage(fmt.Sprintf(`{"after":%q}`, cursor)))
		if err != nil {
			t.Fatal(err)
		}
		page := v.(taskflow.Page[codeModeTaskCard])
		encoded, err := json.Marshal(page)
		if err != nil || len(encoded) > 64<<10 || len(page.Items) == 0 {
			t.Fatalf("invalid list page: %d cards, %d JSON bytes, %v", len(page.Items), len(encoded), err)
		}
		for _, card := range page.Items {
			if seen[card.ID] || card.Description != preview || card.DescriptionTruncated || card.Acceptance != preview || card.AcceptanceTruncated {
				t.Fatalf("duplicate card or incorrectly truncated description/acceptance: %+v", card)
			}
			seen[card.ID] = true
		}
		if page.Next == "" {
			break
		}
		if page.Next != page.Items[len(page.Items)-1].ID || page.Next <= cursor {
			t.Fatalf("list cursor did not advance: %q to %q", cursor, page.Next)
		}
		cursor = page.Next
	}
	if len(seen) != 10 {
		t.Fatalf("expected all 10 cards across pages, got %d", len(seen))
	}
}

func TestProjectCodeModeFiltersCardsAndReadsVersionedRequirements(t *testing.T) {
	s := testStore(t)
	u := testUser(t, s, "code-mode-read-drafts")
	p := testProject(t, s, u)
	other := testProject(t, s, u)
	grant := codeModeProjectTestGrant(t, s, u, p)
	a := &App{store: s}
	store := a.taskStore()
	cards := []taskflow.Item{{Title: "Draft", Description: strings.Repeat("需求。", 800), Acceptance: "验证。"},
		{Title: "Ready", Status: "ready"}, {Title: "Archived", Archived: true}, {Title: "Deleted", Deleted: true}}
	for i, card := range cards {
		var err error
		cards[i], err = store.SaveItem(u.ID, p.ID, card)
		if err != nil {
			t.Fatal(err)
		}
	}
	foreign, err := store.SaveItem(u.ID, other.ID, taskflow.Item{Title: "Foreign draft"})
	if err != nil {
		t.Fatal(err)
	}
	caps := projectCapabilityMap(a, grant)
	for _, filter := range []struct {
		status    string
		card      taskflow.Item
		truncated bool
	}{{"draft", cards[0], true}, {"ready", cards[1], false}} {
		value, err := caps["tasks.list"].Call(t.Context(), json.RawMessage(fmt.Sprintf(`{"status":%q,"limit":1}`, filter.status)))
		if err != nil {
			t.Fatal(err)
		}
		page := value.(taskflow.Page[codeModeTaskCard])
		if len(page.Items) != 1 || page.Items[0].ID != filter.card.ID || page.Next != "" || page.Items[0].DescriptionTruncated != filter.truncated {
			t.Fatalf("unexpected %s page: %+v", filter.status, page)
		}
	}
	card := cards[0]
	read := caps["tasks.read"].Call
	if _, err := read(t.Context(), json.RawMessage(fmt.Sprintf(`{"id":%q}`, foreign.ID))); !errors.Is(err, taskflow.ErrNotFound) {
		t.Fatalf("cross-project read returned %v", err)
	}
	value, err := read(t.Context(), json.RawMessage(fmt.Sprintf(`{"id":%q,"version":%d}`, card.ID, card.Version)))
	if err != nil {
		t.Fatal(err)
	}
	first := value.(map[string]any)
	next := first["next_offset"].(int)
	more := fmt.Sprintf(`{"id":%q,"version":%d,"offset":%d}`, card.ID, card.Version, next)
	value, err = read(t.Context(), json.RawMessage(more))
	if err != nil || first["text"].(string)+value.(map[string]any)["text"].(string) != card.Description {
		t.Fatalf("description paging lost data: %v", err)
	}
	card.Acceptance = "Updated acceptance criteria"
	if _, err := store.SaveItem(u.ID, p.ID, card); err != nil {
		t.Fatal(err)
	}
	if _, err := read(t.Context(), json.RawMessage(more)); !errors.Is(err, taskflow.ErrConflict) {
		t.Fatalf("stale read cursor returned %v", err)
	}
}

func TestProjectCodeModeChecksCurrentProjectPermissions(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "code-mode-owner")
	member := testUser(t, s, "code-mode-member")
	p := testProject(t, s, owner, member)
	grant := codeModeProjectTestGrant(t, s, member, p)
	a := &App{store: s}
	caps := projectCapabilityMap(a, grant)
	if caps["tasks.create"].Call == nil {
		t.Fatal("member should initially be able to edit unconfigured planning")
	}
	if result, err := a.searchCodeMode(grant, json.RawMessage(`{"query":"看板"}`)); err != nil || result.Total != 4 {
		t.Fatalf("could not discover Kanban with Chinese search: %+v, %v", result, err)
	}
	feature, err := a.searchCodeMode(grant, json.RawMessage(`{"query":"feature draft","limit":1,"include_schema":true}`))
	if err != nil || len(feature.Capabilities) != 1 || feature.Capabilities[0].ID != "tasks.create" {
		t.Fatalf("could not discover feature draft creation: %+v, %v", feature, err)
	}
	fields := feature.Capabilities[0].InputSchema["properties"].(map[string]any)
	if fields["status"].(map[string]any)["default"] != "draft" || fields["acceptance"].(map[string]any)["type"] != "string" {
		t.Fatalf("feature draft schema did not advertise default status or acceptance criteria: %+v", fields)
	}
	plan := grant
	plan.plan = true
	if result, err := a.searchCodeMode(plan, json.RawMessage(`{"query":"看板"}`)); err != nil || result.Total != 2 || result.Capabilities[0].ID != "tasks.list" || result.Capabilities[1].ID != "tasks.read" {
		t.Fatalf("Plan mode should discover only Kanban reads: %+v, %v", result, err)
	}
	if _, err := s.ConfigureProjectTasks(taskflow.ProjectConfig{Project: p.ID, Owner: owner.ID}); err != nil {
		t.Fatal(err)
	}
	restricted := projectCapabilityMap(a, grant)
	if restricted["tasks.create"].Call != nil || restricted["tasks.update"].Call != nil || restricted["tasks.list"].Call == nil || restricted["wiki.read"].Call == nil {
		t.Fatalf("discovery ignored the new board ACL: %v", restricted)
	}
	if _, err := caps["tasks.create"].Call(t.Context(), json.RawMessage(`{"title":"No longer allowed"}`)); !errors.Is(err, taskflow.ErrPermission) {
		t.Fatalf("stale capability ignored the new board ACL: %v", err)
	}
	plugin, err := s.createProjectPluginChat(member.ID, p.ID, model.BackendCodex, "wiki")
	if err != nil {
		t.Fatal(err)
	}
	pluginGrant := grant
	pluginGrant.chat = plugin.ID
	if len(a.projectCodeModeCapabilities(pluginGrant)) != 0 {
		t.Fatal("plugin session discovered ordinary project operations")
	}
	p.Members = []string{owner.ID}
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	if len(a.projectCodeModeCapabilities(grant)) != 0 {
		t.Fatal("removed project member still has capabilities")
	}
	for id, args := range map[string]string{"wiki.read": `{"path":"guide.md"}`, "tasks.list": `{}`} {
		if _, err := restricted[id].Call(t.Context(), json.RawMessage(args)); !errors.Is(err, taskflow.ErrPermission) {
			t.Fatalf("%s stale capability ignored revoked membership: %v", id, err)
		}
	}
}
