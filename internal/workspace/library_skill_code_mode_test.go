package workspace

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"spool/internal/agent"
	"spool/internal/library"
	"spool/internal/model"
)

type librarySkillCodeModeRunner struct {
	fakeRunner
	chat         string
	roots        map[string]string
	calls        [][3]string
	beforeReturn func()
}

func (r *librarySkillCodeModeRunner) LibrarySkillDirectory(chat, id, revision string) (string, error) {
	r.calls = append(r.calls, [3]string{chat, id, revision})
	if r.beforeReturn != nil {
		r.beforeReturn()
	}
	if chat != r.chat || r.roots[id+":"+revision] == "" {
		return "", errors.New("not materialized")
	}
	return r.roots[id+":"+revision], nil
}

func (r *librarySkillCodeModeRunner) materialize(t *testing.T, entry library.Entry) string {
	t.Helper()
	root := t.TempDir()
	for _, file := range entry.Skill.Files {
		name := filepath.Join(root, filepath.FromSlash(file.Path))
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0600)
		if file.Executable {
			mode = 0700
		}
		if err := os.WriteFile(name, file.Content, mode); err != nil {
			t.Fatal(err)
		}
	}
	r.roots[entry.ID+":"+entry.Revision] = root
	return root
}

type librarySkillCodeModeFixture struct {
	store   *Store
	app     *App
	user    User
	project Project
	grant   agentMCPGrant
	runner  *librarySkillCodeModeRunner
	release func()
}

func newLibrarySkillCodeModeFixture(t *testing.T, prompt string) *librarySkillCodeModeFixture {
	t.Helper()
	s := testStore(t)
	u := testUser(t, s, "library-code-mode")
	p := testProject(t, s, u)
	// Use the existing enabled-profile fixture path with a fake runner; no
	// native process, skill discovery or developer provider home is needed.
	backend := model.BackendAntigravity
	if err := s.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true}); err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateChat(u.ID, p.ID, backend)
	if err != nil {
		t.Fatal(err)
	}
	_, identity, err := s.login(u.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	runner := &librarySkillCodeModeRunner{chat: chat.ID, roots: map[string]string{}}
	a := &App{store: s, runner: runner}
	turn, err := s.beginTurnBy(chat.ID, prompt, backend, "", nil, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.live = map[string]model.Turn{chat.ID: turn}
	config, release, err := a.agentMCPGrant(t.Context(), identity, chat.ID, turn.ID)
	if err != nil || config == nil {
		t.Fatalf("activate ACP MCP grant: %v", err)
	}
	t.Cleanup(a.closeAgentMCP)
	t.Cleanup(release)
	a.agentMCP.mu.Lock()
	grant := *a.agentMCP.grants[tokenHash(config.Token)]
	a.agentMCP.mu.Unlock()
	return &librarySkillCodeModeFixture{store: s, app: a, user: u, project: p, grant: grant, runner: runner, release: release}
}

func (f *librarySkillCodeModeFixture) prompt(text string) {
	f.app.liveMu.Lock()
	turn := f.app.live[f.grant.chat]
	turn.Prompt = text
	f.app.live[f.grant.chat] = turn
	f.app.liveMu.Unlock()
}

func librarySkillCodeModeEntry(name string, invocable bool, files ...library.File) library.Entry {
	markdown := fmt.Sprintf("---\nname: %s\ndescription: Safe metadata for %s\nuser-invocable: %t\n---\nPRIVATE-INSTRUCTIONS-%s\n", name, name, invocable, name)
	return library.Entry{Kind: library.KindSkill, Enabled: true, Skill: &library.Skill{Files: append([]library.File{{Path: "SKILL.md", Content: []byte(markdown)}}, files...)}}
}

func executeLibrarySkillCodeMode(t *testing.T, f *librarySkillCodeModeFixture, code string, target any) json.RawMessage {
	t.Helper()
	input, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.app.executeCodeMode(t.Context(), f.grant, input)
	if err != nil {
		t.Fatal(err)
	}
	if len(result) > 32<<10 {
		t.Fatalf("unbounded MCP result: %d bytes", len(result))
	}
	if err := json.Unmarshal(result, target); err != nil {
		t.Fatalf("decode %s: %v", result, err)
	}
	return result
}

func librarySkillCodeModeArgs(entry library.Entry, file string) string {
	args := map[string]any{"id": entry.ID, "revision": entry.Revision}
	if file != "" {
		args["file"] = file
	}
	encoded, _ := json.Marshal(args)
	return string(encoded)
}

func TestLibrarySkillCodeModeBoundAndExplicitOnDemand(t *testing.T) {
	t.Parallel()
	f := newLibrarySkillCodeModeFixture(t, "work")
	items := bindLibraryForTest(t, f.store, f.project.ID,
		librarySkillCodeModeEntry("bound", false, library.File{Path: "scripts/run.sh", Content: []byte("#!/bin/sh\nexit 7\n"), Executable: true}),
		runtimeMCPEntry("private-mcp"))
	bound := items[0]
	explicit, err := f.store.SaveLibraryItem(librarySkillCodeModeEntry("selected", true))
	if err != nil {
		t.Fatal(err)
	}
	unselected, err := f.store.SaveLibraryItem(librarySkillCodeModeEntry("hidden", true))
	if err != nil {
		t.Fatal(err)
	}
	f.runner.materialize(t, bound)
	f.runner.materialize(t, explicit)
	f.prompt("/library:" + explicit.ID + " use the skill")

	found, err := f.app.searchCodeMode(f.grant, json.RawMessage(`{"menu":"library","include_schema":true}`))
	if err != nil || found.Total != 2 {
		t.Fatalf("discover: %+v %v", found, err)
	}
	for _, capability := range found.Capabilities {
		if capability.Access != "read" || capability.Menu != codeModeLibrarySkillsMenu {
			t.Fatalf("capability metadata: %+v", capability)
		}
	}
	var listed codeModeLibrarySkillsResult
	raw := executeLibrarySkillCodeMode(t, f, `return await api.call('library.skills', {});`, &listed)
	if listed.Total != 2 || len(listed.Skills) != 2 || listed.Skills[0].ID != bound.ID || listed.Skills[0].UserInvocable || listed.Skills[1].ID != explicit.ID {
		t.Fatalf("current project and selection metadata: %+v", listed)
	}
	for _, secret := range []string{"PRIVATE-INSTRUCTIONS", "exit 7", "private-mcp", "private-env", "directory", unselected.ID} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("list pre-sent private resources: %s", raw)
		}
	}
	if len(f.runner.calls) != 0 {
		t.Fatal("listing materialized a skill")
	}

	var result struct {
		Bound, Selected, Script codeModeLibrarySkillResult
		HiddenDenied            bool
	}
	executeLibrarySkillCodeMode(t, f, fmt.Sprintf(`
		const bound = await api.call('library.skill', %s);
		const selected = await api.call('library.skill', %s);
		const script = await api.call('library.skill', %s);
		let hiddenDenied = false;
		try { await api.call('library.skill', %s); } catch (_) { hiddenDenied = true; }
		return {bound, selected, script, hiddenDenied};`,
		librarySkillCodeModeArgs(bound, ""), librarySkillCodeModeArgs(explicit, ""), librarySkillCodeModeArgs(bound, "scripts/run.sh"), librarySkillCodeModeArgs(unselected, "")), &result)
	if result.Bound.File != "SKILL.md" || !strings.Contains(result.Bound.Content, "PRIVATE-INSTRUCTIONS-bound") || result.Selected.ID != explicit.ID || !result.HiddenDenied {
		t.Fatalf("on-demand resources: %+v", result)
	}
	if !result.Script.Executable || result.Script.Content != "#!/bin/sh\nexit 7\n" || result.Script.Encoding != "utf8" || result.Script.Directory != f.runner.roots[bound.ID+":"+bound.Revision] {
		t.Fatalf("script metadata/directory: %+v", result.Script)
	}
	if result.Script.Scope != codeModeLibrarySkillScope || len(f.runner.calls) != 3 {
		t.Fatal("permission scope or authorized directory lookup missing")
	}
	for _, call := range f.runner.calls {
		if call[0] != f.grant.chat || call[1] != bound.ID && call[1] != explicit.ID || call[2] != bound.Revision && call[2] != explicit.Revision {
			t.Fatalf("untrusted directory arguments: %v", call)
		}
	}
	// A different live prompt immediately drops the previously explicit skill.
	f.prompt("continue without selecting a skill")
	var after struct {
		Total  int
		Denied bool
	}
	executeLibrarySkillCodeMode(t, f, fmt.Sprintf(`const list = await api.call('library.skills', {}); let denied = false; try { await api.call('library.skill', %s); } catch (_) { denied = true; } return {total: list.total, denied};`, librarySkillCodeModeArgs(explicit, "")), &after)
	if after.Total != 1 || !after.Denied {
		t.Fatalf("reused stale turn prompt: %+v", after)
	}
}

func TestLibrarySkillCodeModeChunksBinaryAndBoundedFiles(t *testing.T) {
	t.Parallel()
	f := newLibrarySkillCodeModeFixture(t, "read resources")
	text := strings.Repeat("a", 4095) + "世" + strings.Repeat("界", 1000)
	binary := []byte(strings.Repeat("\x00\xff\x01", 2000))
	files := []library.File{{Path: "references/large.txt", Content: []byte(text)}, {Path: "assets/blob.bin", Content: binary}}
	for i := range 20 {
		files = append(files, library.File{Path: fmt.Sprintf("references/%02d.txt", i), Content: []byte("PRIVATE-RESOURCE")})
	}
	entry := bindLibraryForTest(t, f.store, f.project.ID, librarySkillCodeModeEntry("chunked", true, files...))[0]
	f.runner.materialize(t, entry)
	var result struct {
		Text, Binary, Markdown   codeModeLibrarySkillResult
		JoinedText, JoinedBinary string
		Paths                    []string
		MidRuneDenied            bool
	}
	executeLibrarySkillCodeMode(t, f, fmt.Sprintf(`
		const base = %s;
		const text = await api.call('library.skill', {...base, file: 'references/large.txt'});
		let joinedText = text.content, next = text.next_offset;
		while (next !== null) { const r = await api.call('library.skill', {...base, file: 'references/large.txt', offset: next}); joinedText += r.content; next = r.next_offset; }
		const binary = await api.call('library.skill', {...base, file: 'assets/blob.bin'});
		let joinedBinary = binary.content, binaryNext = binary.next_offset;
		// Keep independently padded base64 chunks separate for decoding in Go.
		while (binaryNext !== null) { const r = await api.call('library.skill', {...base, file: 'assets/blob.bin', offset: binaryNext}); joinedBinary += '|' + r.content; binaryNext = r.next_offset; }
		const markdown = await api.call('library.skill', base);
		let paths = markdown.files.map(f => f.path), filesNext = markdown.next_files_offset;
		while (filesNext !== null) { const r = await api.call('library.skill', {...base, files_offset: filesNext}); paths.push(...r.files.map(f => f.path)); filesNext = r.next_files_offset; }
		let midRuneDenied = false;
		try { await api.call('library.skill', {...base, file: 'references/large.txt', offset: 4096}); } catch (_) { midRuneDenied = true; }
		return {text, binary, markdown, joinedText, joinedBinary, paths, midRuneDenied};`, librarySkillCodeModeArgs(entry, "")), &result)
	if result.Text.NextOffset == nil || *result.Text.NextOffset != 4095 || len(result.Text.Content) > codeModeLibrarySkillChunkBytes || !utf8.ValidString(result.Text.Content) || result.JoinedText != text || !result.MidRuneDenied {
		t.Fatal("UTF-8 chunk boundaries or continuation failed")
	}
	decoded := []byte{}
	for _, chunk := range strings.Split(result.JoinedBinary, "|") {
		data, err := base64.StdEncoding.DecodeString(chunk)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) > codeModeLibrarySkillChunkBytes {
			t.Fatal("binary chunk exceeds raw byte bound")
		}
		decoded = append(decoded, data...)
	}
	if string(decoded) != string(binary) || result.Binary.Encoding != "base64" || result.Binary.NextOffset == nil || *result.Binary.NextOffset != 4096 {
		t.Fatal("binary resource or raw-byte offsets changed")
	}
	if len(result.Markdown.Files) != codeModeLibrarySkillPageSize || result.Markdown.NextFilesOffset == nil || len(result.Paths) != len(entry.Skill.Files) {
		t.Fatal("file tree was not bounded/paginated")
	}
}

func TestLibrarySkillCodeModeStrictSchemaAndPaths(t *testing.T) {
	t.Parallel()
	f := newLibrarySkillCodeModeFixture(t, "read")
	entry := bindLibraryForTest(t, f.store, f.project.ID, librarySkillCodeModeEntry("safe", true))[0]
	f.runner.materialize(t, entry)
	var failures []bool
	for _, start := range []int{0, 16} {
		var batch []bool
		executeLibrarySkillCodeMode(t, f, fmt.Sprintf(`const base = %s; const calls = [
		['library.skills', {project: 'other'}], ['library.skills', {limit: 9}], ['library.skills', {offset: -1}], ['library.skills', {limit: null}],
		['library.skill', {id: base.id}], ['library.skill', {...base, revision: 'stale'}], ['library.skill', {...base, directory: '/tmp'}],
		['library.skill', {...base, offset: 0.5}], ['library.skill', {...base, offset: -1}], ['library.skill', {...base, offset: 100000}], ['library.skill', {...base, file: null}],
		...['/etc/passwd', '../SKILL.md', 'references/../../SKILL.md', './SKILL.md', 'C:\\private', 'scripts\\run.sh', 'SKILL.md\u0000', 'file://SKILL.md', '.', 'missing.txt'].map(file => ['library.skill', {...base, file}])
	]; const denied = []; for (const [id, args] of calls.slice(%d, %d)) { try { await api.call(id, args); denied.push(false); } catch (_) { denied.push(true); } } return denied;`, librarySkillCodeModeArgs(entry, ""), start, start+16), &batch)
		failures = append(failures, batch...)
	}
	if len(failures) != 21 {
		t.Fatalf("unexpected rejection matrix size: %d", len(failures))
	}
	for i, denied := range failures {
		if !denied {
			t.Fatalf("unsafe input %d accepted", i)
		}
	}
	if len(f.runner.calls) != 0 {
		t.Fatal("invalid inputs reached materialized roots")
	}
}

func TestLibrarySkillCodeModeRevisionRefreshAndUnavailable(t *testing.T) {
	t.Parallel()
	f := newLibrarySkillCodeModeFixture(t, "read")
	entry := bindLibraryForTest(t, f.store, f.project.ID, librarySkillCodeModeEntry("revised", true))[0]
	f.runner.materialize(t, entry)
	old := entry
	entry.Skill.Files[0].Content = append(entry.Skill.Files[0].Content, []byte("NEW-REVISION")...)
	var err error
	entry, err = f.store.SaveLibraryItem(entry)
	if err != nil {
		t.Fatal(err)
	}
	if old.Revision == entry.Revision {
		t.Fatal("revision did not change")
	}
	f.runner.materialize(t, entry)
	var result struct {
		Revision    string
		StaleDenied bool
		Content     string
	}
	executeLibrarySkillCodeMode(t, f, fmt.Sprintf(`const list = await api.call('library.skills', {}); let staleDenied = false; try { await api.call('library.skill', %s); } catch (_) { staleDenied = true; } const current = await api.call('library.skill', {id: list.skills[0].id, revision: list.skills[0].revision}); return {revision: current.revision, staleDenied, content: current.content};`, librarySkillCodeModeArgs(old, "")), &result)
	if !result.StaleDenied || result.Revision != entry.Revision || !strings.Contains(result.Content, "NEW-REVISION") || len(f.runner.calls) != 1 {
		t.Fatal("stale revision exposed content or root")
	}
	entry.Enabled = false
	if _, err := f.store.SaveLibraryItem(entry); err != nil {
		t.Fatal(err)
	}
	var disabled struct {
		Total  int
		Denied bool
	}
	code := fmt.Sprintf(`const list = await api.call('library.skills', {}); let denied = false; try { await api.call('library.skill', %s); } catch (_) { denied = true; } return {total: list.total, denied};`, librarySkillCodeModeArgs(entry, ""))
	executeLibrarySkillCodeMode(t, f, code, &disabled)
	if disabled.Total != 0 || !disabled.Denied {
		t.Fatal("disabled skill remains authorized")
	}
	// Production deletion requires unbinding. Keep the skill authorized through
	// the live explicit selection so this checks deletion, not just unbinding.
	project := f.project
	project.LibraryBindings = &library.Bindings{MCPs: []string{}, Skills: []string{}}
	if _, err := f.store.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	entry.Enabled = true
	entry, err = f.store.SaveLibraryItem(entry)
	if err != nil {
		t.Fatal(err)
	}
	f.prompt("/library:" + entry.ID + " read")
	executeLibrarySkillCodeMode(t, f, code, &disabled)
	if disabled.Total != 1 || disabled.Denied {
		t.Fatal("explicit skill was unavailable before deletion")
	}
	if err := f.store.DeleteLibraryItem(entry.ID); err != nil {
		t.Fatal(err)
	}
	var deleted []bool
	executeLibrarySkillCodeMode(t, f, fmt.Sprintf(`const denied = []; for (const [id, args] of [['library.skills', {}], ['library.skill', %s]]) { try { await api.call(id, args); denied.push(false); } catch (_) { denied.push(true); } } return denied;`, librarySkillCodeModeArgs(entry, "")), &deleted)
	if len(deleted) != 2 || !deleted[0] || !deleted[1] {
		t.Fatal("deleted explicit skill remains authorized")
	}
}

func TestLibrarySkillCodeModeExplicitNonInvocableRejected(t *testing.T) {
	t.Parallel()
	f := newLibrarySkillCodeModeFixture(t, "read")
	entry := bindLibraryForTest(t, f.store, f.project.ID, librarySkillCodeModeEntry("not-invocable", false))[0]
	f.runner.materialize(t, entry)
	// Project binding is allowed, but explicit selection must use ChatLibrary's
	// existing policy even if the same skill is already project-bound.
	f.prompt("/library:" + entry.ID + " use it")
	var denied []bool
	executeLibrarySkillCodeMode(t, f, fmt.Sprintf(`const denied = []; for (const [id, args] of [['library.skills', {}], ['library.skill', %s]]) { try { await api.call(id, args); denied.push(false); } catch (_) { denied.push(true); } } return denied;`, librarySkillCodeModeArgs(entry, "")), &denied)
	if len(denied) != 2 || !denied[0] || !denied[1] || len(f.runner.calls) != 0 {
		t.Fatal("explicit non-invocable skill bypassed production selection policy")
	}
}

func TestLibrarySkillCodeModeRevocationAndTurnEnd(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"grant", "turn", "project", "binding", "revision", "prompt", "materialization"} {
		t.Run(kind, func(t *testing.T) {
			f := newLibrarySkillCodeModeFixture(t, "read")
			entry := bindLibraryForTest(t, f.store, f.project.ID, librarySkillCodeModeEntry("revocable", true))[0]
			f.runner.materialize(t, entry)
			// Exercise revalidation after the runner call, not just before dispatch.
			f.runner.beforeReturn = func() {
				f.runner.beforeReturn = nil
				switch kind {
				case "grant":
					f.release()
				case "turn":
					if err := f.store.finishTurn(f.grant.chat, f.grant.turn, agent.AgentResult{}, nil, model.StatusCompleted, ""); err != nil {
						t.Fatal(err)
					}
				case "project":
					owner := testUser(t, f.store, "new-owner")
					project := f.project
					project.Members = []string{owner.ID}
					if _, err := f.store.SaveProject(project); err != nil {
						t.Fatal(err)
					}
				case "binding":
					project := f.project
					project.LibraryBindings = &library.Bindings{MCPs: []string{}, Skills: []string{}}
					if _, err := f.store.SaveProject(project); err != nil {
						t.Fatal(err)
					}
				case "revision":
					entry.Skill.Files[0].Content = append(entry.Skill.Files[0].Content, 'x')
					if _, err := f.store.SaveLibraryItem(entry); err != nil {
						t.Fatal(err)
					}
				case "prompt":
					f.prompt("/library:missing invalid selection")
				case "materialization":
					delete(f.runner.roots, entry.ID+":"+entry.Revision)
				}
			}
			code, err := json.Marshal(map[string]string{"code": fmt.Sprintf(`try { await api.call('library.skill', %s); return false; } catch (_) { return true; }`, librarySkillCodeModeArgs(entry, ""))})
			if err != nil {
				t.Fatal(err)
			}
			result, err := f.app.executeCodeMode(t.Context(), f.grant, code)
			if kind == "grant" && err != nil {
				return // Revocation can also cancel the entire guest.
			}
			if err != nil || string(result) != "true" {
				t.Fatalf("%s revalidation published stale instructions or a directory: %s, %v", kind, result, err)
			}
		})
	}
}

func TestLibrarySkillCodeModeCatalogPaginationAndLargeResource(t *testing.T) {
	t.Parallel()
	f := newLibrarySkillCodeModeFixture(t, "read catalog")
	entries := []library.Entry{}
	for i := range 10 {
		entry := librarySkillCodeModeEntry(fmt.Sprintf("catalog-%c", 'a'+i), true)
		if i == 0 {
			entry.Skill.Files = append(entry.Skill.Files, library.File{Path: "assets/large.bin", Content: []byte(strings.Repeat("\x00\xff", 1<<19))})
		}
		entries = append(entries, entry)
	}
	saved := bindLibraryForTest(t, f.store, f.project.ID, entries...)
	f.runner.materialize(t, saved[0])
	var result struct {
		First, Rest, Empty codeModeLibrarySkillsResult
		Read               codeModeLibrarySkillResult
	}
	executeLibrarySkillCodeMode(t, f, fmt.Sprintf(`const first = await api.call('library.skills', {}); const rest = await api.call('library.skills', {offset: first.next_offset}); const empty = await api.call('library.skills', {offset: 512}); const read = await api.call('library.skill', %s); return {first, rest, empty, read};`, librarySkillCodeModeArgs(saved[0], "assets/large.bin")), &result)
	if len(result.First.Skills) != 8 || result.First.NextOffset == nil || *result.First.NextOffset != 8 || len(result.Rest.Skills) != 2 || result.Rest.NextOffset != nil || len(result.Empty.Skills) != 0 || result.Empty.Total != 10 {
		t.Fatal("skill catalog did not preserve bounded pagination")
	}
	if result.Read.Size != 1<<20 || result.Read.NextOffset == nil || *result.Read.NextOffset != codeModeLibrarySkillChunkBytes || len(result.Read.Content) != base64.StdEncoding.EncodedLen(codeModeLibrarySkillChunkBytes) {
		t.Fatal("large snapshot was returned whole instead of a bounded chunk")
	}
}

func TestLibrarySkillCodeModeRegistrationRequiresOrdinaryActiveACP(t *testing.T) {
	t.Parallel()
	f := newLibrarySkillCodeModeFixture(t, "read")
	entry := bindLibraryForTest(t, f.store, f.project.ID, librarySkillCodeModeEntry("ordinary", true))[0]
	f.runner.materialize(t, entry)
	var allowed bool
	executeLibrarySkillCodeMode(t, f, `const r = await api.call('library.skills', {}); return r.total === 1;`, &allowed)
	if !allowed {
		t.Fatal("ordinary active ACP did not register skills")
	}
	inactive := f.grant
	inactive.token, inactive.turn = "", ""
	if len(f.app.librarySkillCodeModeCapabilities(inactive)) != 0 {
		t.Fatal("internal pre-turn checks registered skills")
	}
	f.app.runner = &fakeRunner{}
	if len(f.app.librarySkillCodeModeCapabilities(f.grant)) != 0 {
		t.Fatal("runner without materialization registered skills")
	}
	f.app.runner = f.runner
	for _, backend := range []model.Backend{model.BackendCodex, model.BackendClaude} {
		f.app.liveMu.Lock()
		turn := f.app.live[f.grant.chat]
		turn.Backend = backend
		f.app.live[f.grant.chat] = turn
		f.app.liveMu.Unlock()
		if len(f.app.librarySkillCodeModeCapabilities(f.grant)) != 0 {
			t.Fatalf("native %s turn registered ACP skills", backend)
		}
	}
}
