package workspace

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	chatmodel "spool/internal/model"
	"spool/internal/wiki"
)

func TestProjectFilesRequireMembershipAndStayInsideProject(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	alice, bob := testUser(t, s, "alice"), testUser(t, s, "bob")
	p := testProject(t, s, alice)
	write := func(name, text string) {
		t.Helper()
		path := filepath.Join(p.Path, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("docs/development-plan.md", "# Plan\n\nThe actual local file.\n")
	write(".env.local", "SECRET=never-return-this")
	write(".spool/spool.sqlite", "private database")
	write("binary.bin", "a\x00b")
	write("page.html", "<script>alert(1)</script>")
	write("large.txt", strings.Repeat("x", maxFilePreviewBytes+20))
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("outside-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(p.Path, "escape.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(p.Path, ".env.local"), filepath.Join(p.Path, "alias.txt")); err != nil {
		t.Fatal(err)
	}
	rootAlias := filepath.Join(t.TempDir(), "project-alias")
	if err := os.Symlink(p.Path, rootAlias); err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &fakeRunner{}, "", "")
	cookie, csrf := loginRequest(t, a, alice.Username)
	other, _ := loginRequest(t, a, bob.Username)
	endpoint := func(kind, path string) string {
		return "/api/projects/" + p.ID + "/" + kind + "?" + url.Values{"path": {path}}.Encode()
	}
	for name, request := range map[string]struct {
		path   string
		cookie *http.Cookie
		want   int
	}{
		"unauthenticated":   {endpoint("files", ""), nil, 401},
		"non-member":        {endpoint("files", ""), other, 404},
		"traversal":         {endpoint("file", "../secret.txt"), cookie, 403},
		"absolute outside":  {endpoint("file", outside), cookie, 403},
		"symlink escape":    {endpoint("file", "escape.txt"), cookie, 403},
		"protected alias":   {endpoint("file", "alias.txt"), cookie, 403},
		"environment":       {endpoint("file", ".env.local"), cookie, 403},
		"database":          {endpoint("file", ".spool/spool.sqlite"), cookie, 403},
		"missing":           {endpoint("file", "missing.md"), cookie, 404},
		"directory preview": {endpoint("file", "docs"), cookie, 400},
		"file listing":      {endpoint("files", "binary.bin"), cookie, 400},
	} {
		t.Run(name, func(t *testing.T) {
			w := apiRequest(a, "GET", request.path, "", request.cookie, "")
			if w.Code != request.want || strings.Contains(w.Body.String(), "outside-secret") || strings.Contains(w.Body.String(), "never-return-this") {
				t.Fatalf("response %d: %s", w.Code, w.Body.String())
			}
		})
	}
	w := apiRequest(a, "GET", endpoint("files", ""), "", cookie, "")
	var listing struct {
		Entries []projectFileEntry `json:"entries"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listing); err != nil || w.Code != 200 {
		t.Fatalf("listing: %d %s", w.Code, w.Body.String())
	}
	if len(listing.Entries) != 4 || listing.Entries[0].Kind != "directory" || listing.Entries[0].Path != "docs" {
		t.Fatalf("unexpected listing: %+v", listing)
	}
	for _, path := range []string{"docs/development-plan.md", filepath.Join(p.Path, "docs/development-plan.md"), filepath.Join(rootAlias, "docs/development-plan.md")} {
		w = apiRequest(a, "GET", endpoint("file", path), "", cookie, "")
		var file struct{ Path, Kind, Content string }
		if err := json.Unmarshal(w.Body.Bytes(), &file); err != nil || w.Code != 200 || file.Path != "docs/development-plan.md" || file.Kind != "text" || !strings.Contains(file.Content, "actual local file") {
			t.Fatalf("preview: %d %s", w.Code, w.Body.String())
		}
	}
	w = apiRequest(a, "GET", endpoint("file", "binary.bin"), "", cookie, "")
	if !strings.Contains(w.Body.String(), `"kind":"binary"`) {
		t.Fatal(w.Body.String())
	}
	w = apiRequest(a, "GET", endpoint("file", "large.txt"), "", cookie, "")
	if !strings.Contains(w.Body.String(), `"truncated":true`) || w.Body.Len() > maxFilePreviewBytes+500 {
		t.Fatal("preview limit not applied")
	}
	write("unicode.txt", strings.Repeat("x", maxFilePreviewBytes-1)+"\u4e2d\u6587")
	w = apiRequest(a, "GET", endpoint("file", "unicode.txt"), "", cookie, "")
	var unicodeFile struct {
		Kind      string
		Content   string
		Truncated bool
	}
	if err := json.Unmarshal(w.Body.Bytes(), &unicodeFile); err != nil || unicodeFile.Kind != "text" || !unicodeFile.Truncated || len(unicodeFile.Content) != maxFilePreviewBytes-1 {
		t.Fatal("UTF-8 preview boundary is invalid")
	}
	w = apiRequest(a, "GET", endpoint("file", "page.html")+"&download=1", "", cookie, "")
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") || w.Header().Get("Content-Type") != "application/octet-stream" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unsafe download: %d %v", w.Code, w.Header())
	}
	w = apiRequest(a, "GET", endpoint("file", "page.html")+"&image=1", "", cookie, "")
	if w.Code != 400 {
		t.Fatalf("HTML served inline: %d", w.Code)
	}
	w = apiRequest(a, "POST", endpoint("file", "docs/development-plan.md"), `{}`, cookie, csrf)
	if w.Code != 404 {
		t.Fatalf("file API unexpectedly permits mutations: %d", w.Code)
	}
	const pdf = "%PDF-1.4\n1 0 obj<</Type/Catalog>>endobj\n%%EOF"
	write("report.pdf", pdf)
	w = apiRequest(a, "GET", endpoint("file", "report.pdf"), "", cookie, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"kind":"binary"`) || !strings.Contains(w.Body.String(), `"media_type":"application/pdf"`) {
		t.Fatalf("PDF metadata: %d %s", w.Code, w.Body.String())
	}
	w = apiRequest(a, "GET", endpoint("file", "report.pdf")+"&preview=1", "", cookie, "")
	if w.Code != 200 || w.Body.String() != pdf || w.Header().Get("Content-Type") != "application/pdf" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "inline;") || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("PDF inline preview: %d %v", w.Code, w.Header())
	}
	if policy := w.Header().Get("Content-Security-Policy"); strings.Contains(policy, "sandbox") || !strings.Contains(policy, "object-src 'self'") || !strings.Contains(policy, "default-src 'none'") || !strings.Contains(policy, "frame-ancestors 'self'") {
		t.Fatalf("PDF viewer policy: %s", policy)
	}
	if w.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatal("PDF cannot be embedded by its own file sidebar")
	}
	rangeRequest := localRequest("GET", endpoint("file", "report.pdf")+"&preview=1", nil)
	rangeRequest.AddCookie(cookie)
	rangeRequest.Header.Set("Range", "bytes=0-7")
	rangeResponse := httptest.NewRecorder()
	a.ServeHTTP(rangeResponse, rangeRequest)
	if rangeResponse.Code != http.StatusPartialContent || rangeResponse.Body.String() != "%PDF-1.4" {
		t.Fatalf("PDF range request: %d %s", rangeResponse.Code, rangeResponse.Body.String())
	}
	w = apiRequest(a, "GET", endpoint("file", "report.pdf")+"&preview=1", "", other, "")
	if w.Code != 404 {
		t.Fatalf("PDF preview bypassed membership: %d", w.Code)
	}
	for _, path := range []string{"page.html", "docs/development-plan.md", ".env.local", "escape.txt"} {
		w = apiRequest(a, "GET", endpoint("file", path)+"&preview=1", "", cookie, "")
		if w.Code < 400 {
			t.Errorf("non-PDF preview allowed for %s: %d", path, w.Code)
		}
	}
	p.Archived = true
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	w = apiRequest(a, "GET", endpoint("files", ""), "", cookie, "")
	if w.Code != 404 {
		t.Fatal("archived project still readable")
	}
}

func TestExistingSharedProjectKeepsCustomServiceDataPrivate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const data = "runtime files"
	storePath := filepath.Join(dir, data)
	if err := os.Mkdir(storePath, 0700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(t.TempDir(), "configured-data")
	if err := os.Symlink(storePath, configPath); err != nil {
		t.Fatal(err)
	}
	s, err := openTestStore(configPath)
	if err != nil {
		t.Fatal(err)
	}
	u := testUser(t, s, "shared-reader")
	p, err := s.SaveProject(Project{Name: "Shared project", Path: dir, Members: []string{u.ID}, SharedChats: true, MemberUpload: map[string]bool{u.ID: true}})
	if err != nil {
		s.Close()
		t.Fatal(err)
	}
	// Projects provisioned before the guard remain registered and usable.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(configPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if s.Root() != canonicalDirectory(storePath) {
		t.Fatalf("configured data path resolved to %q", s.Root())
	}
	private := filepath.Join(data, "meeting-audio", "fixture.wav")
	writeSessionFile(t, p.Path, private, "private fixture\n")
	public := filepath.Join(data+"-examples", "meeting-audio", "fixture.wav")
	writeSessionFile(t, p.Path, public, "shareable example\n")
	if err := os.Symlink(data, filepath.Join(p.Path, "data-alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(data+"-examples", "meeting-audio"), filepath.Join(p.Path, "public-alias")); err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateChat(u.ID, p.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &fakeRunner{}, "", "")
	cookie, csrf := loginRequest(t, a, u.Username)
	project := "/api/projects/" + p.ID
	session := "/api/chats/" + chat.ID
	wikiSource := "/api/project-plugins/" + p.ID + "/wiki/source"
	query := func(path string) string { return "?" + url.Values{"path": {filepath.ToSlash(path)}}.Encode() }
	assertResponse := func(w *httptest.ResponseRecorder, status int, body string) {
		t.Helper()
		if w.Code != status || !strings.Contains(w.Body.String(), body) || strings.Contains(w.Body.String(), "private fixture") {
			t.Fatalf("response %d: %s, wanted status %d and %q", w.Code, w.Body.String(), status, body)
		}
	}
	for uploadName, base := range map[string]string{"project.txt": project, "session.txt": session} {
		w := apiRequest(a, http.MethodGet, base+"/files", "", cookie, "")
		assertResponse(w, 200, `"name":"runtime files-examples"`)
		if strings.Contains(w.Body.String(), `"name":"runtime files"`) || strings.Contains(w.Body.String(), `"name":"data-alias"`) {
			t.Fatalf("private directory in listing: %s", w.Body.String())
		}
		for _, path := range []string{data, "data-alias", filepath.Join(data, "meeting-audio")} {
			assertResponse(apiRequest(a, http.MethodGet, base+"/files"+query(path), "", cookie, ""), 403, "protected")
			assertResponse(projectUploadRequest(t, a, base+"/upload"+query(path), "blocked.txt", "upload", cookie, csrf), 403, "protected")
		}
		assertResponse(apiRequest(a, http.MethodGet, base+"/file"+query(public)+"&download=1", "", cookie, ""), 200, "shareable example")
		assertResponse(apiRequest(a, http.MethodGet, base+"/file"+query(filepath.Join("public-alias", "fixture.wav")), "", cookie, ""), 200, "shareable example")
		assertResponse(projectUploadRequest(t, a, base+"/upload"+query(data+"-examples"), uploadName, "upload", cookie, csrf), 201, data+"-examples")
	}
	for _, endpoint := range []string{project + "/file", session + "/file", wikiSource} {
		for _, path := range []string{private, filepath.Join("data-alias", "meeting-audio", "fixture.wav"), filepath.Join(p.Path, private), filepath.Join(configPath, "meeting-audio", "fixture.wav")} {
			assertResponse(apiRequest(a, http.MethodGet, endpoint+query(path)+"&download=1", "", cookie, ""), 403, "protected")
		}
	}
	variant := filepath.Join(strings.ToUpper(storePath), "meeting-audio", "fixture.wav")
	if _, err := os.Stat(variant); err == nil {
		assertResponse(apiRequest(a, http.MethodGet, project+"/file"+query(variant)+"&download=1", "", cookie, ""), 403, "protected")
	}

	body, _, err := s.descriptionContext(DescriptionTarget{Kind: "project", Target: p.ID})
	if err != nil || strings.Contains(string(body), `"runtime files"`) || strings.Contains(string(body), `"data-alias"`) || !strings.Contains(string(body), data+"-examples") {
		t.Fatalf("project evidence: %s (%v)", body, err)
	}

	// Git can read untracked files and mutate them; it shares the same boundary.
	sessionFileGit(t, p.Path, "init", "-b", "dev")
	for _, base := range []string{project, session} {
		w := apiRequest(a, http.MethodGet, base+"/git", "", cookie, "")
		assertResponse(w, 200, filepath.ToSlash(public))
		if strings.Contains(w.Body.String(), filepath.ToSlash(private)) {
			t.Fatalf("private recording in Git listing: %s", w.Body.String())
		}
		assertResponse(apiRequest(a, http.MethodGet, base+"/git"+query(private)+"&view=diff", "", cookie, ""), 403, "protected")
		op, err := json.Marshal(workspaceGitOperation{Action: "stage", Paths: []string{filepath.ToSlash(private)}, Branch: "dev"})
		if err != nil {
			t.Fatal(err)
		}
		assertResponse(apiRequest(a, http.MethodPost, base+"/git", string(op), cookie, csrf), 403, "accessible changed file")
	}
	if staged := sessionFileGit(t, p.Path, "ls-files", "--cached"); staged != "" {
		t.Fatalf("Git staged private files: %q", staged)
	}

	inside, err := s.SaveProject(Project{Name: "Existing nested project", Path: filepath.Join(s.Root(), "meeting-audio"), Members: []string{u.ID}})
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/files", "/git", "/file" + query("fixture.wav")} {
		assertResponse(apiRequest(a, http.MethodGet, "/api/projects/"+inside.ID+route, "", cookie, ""), 403, "protected")
	}
}

func TestProjectWikiOmitsCustomServiceDataWithinArtifactDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeSessionFile(t, dir, wiki.Directory+"/public.md", "# Published document")
	writeSessionFile(t, dir, wiki.Directory+"/domains/private.md", "# Private service data")
	s, err := openTestStore(filepath.Join(dir, wiki.Directory, "domains"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	user := testUser(t, s, "wiki-reader")
	project, err := s.SaveProject(Project{Name: "Project Wiki", Path: dir, Members: []string{user.ID}})
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &fakeRunner{}, "", "")
	cookie, _ := loginRequest(t, a, user.Username)
	w := apiRequest(a, http.MethodGet, "/api/project-plugins/"+project.ID+"/wiki", "", cookie, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Published document") || strings.Contains(w.Body.String(), "Private service data") || strings.Contains(w.Body.String(), "private.md") {
		t.Fatalf("Wiki response %d: %s", w.Code, w.Body.String())
	}
}
