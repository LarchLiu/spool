package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spool/internal/wiki"
)

func TestProjectPluginAuthorizationAndReadOnlyWiki(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := testUser(t, s, "wiki-member")
	other := testUser(t, s, "wiki-other")
	p := testProject(t, s, u)
	p.MemberOwnAccess = map[string]string{u.ID: "read-only"}
	var err error
	p, err = s.SaveProject(p)
	if err != nil {
		t.Fatal(err)
	}
	if s.CanCreateChat(u.ID, p.ID) {
		t.Fatal("fixture must be read-only")
	}
	if err := os.WriteFile(filepath.Join(p.Path, "source.go"), []byte("package example"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(p.Path, "docs/business-wiki"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Path, "docs/business-wiki/index.md"), []byte("# Project Wiki"), 0600); err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, newTestRunner(t), "", "")
	cookie, csrf := loginRequest(t, a, u.Username)
	route := "/api/project-plugins/" + p.ID + "/wiki"
	got := apiRequest(a, "GET", route+"?account="+u.ID, "", cookie, csrf)
	if got.Code != 200 || got.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("read: %d %s", got.Code, got.Body.String())
	}
	var value struct {
		ProjectID string `json:"project_id"`
		AccountID string `json:"account_id"`
		Documents []struct {
			Title string `json:"title"`
		} `json:"documents"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &value); err != nil || value.ProjectID != p.ID || value.AccountID != u.ID || len(value.Documents) != 1 || value.Documents[0].Title != "Project Wiki" {
		t.Fatalf("payload %+v: %v", value, err)
	}
	for _, tt := range []struct {
		method, path string
		code         int
	}{{"GET", route + "?account=" + other.ID, 403}, {"POST", route, 404}, {"GET", "/api/project-plugins/" + p.ID + "/unknown", 404}} {
		if got := apiRequest(a, tt.method, tt.path, "", cookie, csrf); got.Code != tt.code {
			t.Errorf("%s %s: %d %s", tt.method, tt.path, got.Code, got.Body.String())
		}
	}
	source := apiRequest(a, "GET", route+"/source?path=source.go&account="+u.ID, "", cookie, csrf)
	if source.Code != 200 {
		t.Fatalf("source: %d %s", source.Code, source.Body.String())
	}
	if got := apiRequest(a, "GET", route+"/source?path=source.go&account="+other.ID, "", cookie, csrf); got.Code != 403 {
		t.Fatalf("source account boundary: %d", got.Code)
	}
	outsider, token := loginRequest(t, a, other.Username)
	const missingRevision = "wiki_revision_unavailable"
	missingRoute := route + "?revision=hidden"
	if got := apiRequest(a, "GET", missingRoute, "", cookie, csrf); got.Code != 404 || !strings.Contains(got.Body.String(), `"code":"`+missingRevision+`"`) {
		t.Fatalf("authorized missing revision: %d %s", got.Code, got.Body.String())
	}
	if got := apiRequest(a, "GET", missingRoute, "", outsider, token); got.Code != 404 || strings.Contains(got.Body.String(), missingRevision) {
		t.Fatalf("outsider: %d %s", got.Code, got.Body.String())
	}
	if got := apiRequest(a, "GET", route, "", nil, ""); got.Code != 401 {
		t.Fatalf("anonymous: %d", got.Code)
	}
	// Reading does not create state, revisions or agent tasks.
	entries, err := os.ReadDir(filepath.Join(p.Path, "docs/business-wiki"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("reader wrote files: %v %v", entries, err)
	}
}

func TestProjectPluginWikiLimitsEncodedResponse(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := testUser(t, s, "wiki-size")
	p := testProject(t, s, u)
	a := NewApp(s, newTestRunner(t), "", "")
	cookie, csrf := loginRequest(t, a, u.Username)
	route := "/api/project-plugins/" + p.ID + "/wiki"
	const limit = 16 << 20 // Same limit as Android's native HTTP response reader.
	root := filepath.Join(p.Path, wiki.Directory)
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeJSON := func(name string, value any) {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		write(name, data)
	}
	request := func(status int, suffix string) []byte {
		t.Helper()
		got := apiRequest(a, http.MethodGet, route+suffix, "", cookie, csrf)
		data := got.Body.Bytes()
		if got.Code != status || got.Header().Get("Content-Type") != "application/json; charset=utf-8" || got.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected response: HTTP %d, %s, %d bytes", got.Code, got.Header(), len(data))
		}
		if status == http.StatusRequestEntityTooLarge && string(data) != "{\"error\":\"Wiki response is too large\"}\n" {
			t.Fatalf("size error was not a short JSON response: %d bytes", len(data))
		}
		return data
	}
	// Three text artifacts below the per-file and raw totals. '<' is escaped to
	// six wire bytes by apiJSON, unlike the ASCII documents in the old limit.
	state := wiki.State{Status: "complete", RevisionID: "latest", SourceSHA: "test"}
	files := map[string]string{}
	contents := []string{strings.Repeat("<", 1<<20), strings.Repeat("<", 1<<20), strings.Repeat("<", 1<<19)}
	for i, content := range contents {
		name := fmt.Sprintf("part-%d.md", i)
		state.GeneratedFiles = append(state.GeneratedFiles, name)
		digest := sha256.Sum256([]byte(content))
		files[name] = hex.EncodeToString(digest[:])
	}
	latest := ".wiki-history/revisions/latest/"
	prior := ".wiki-history/revisions/prior/"
	for _, dir := range []string{latest + "files", prior} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for i, name := range state.GeneratedFiles {
		write(latest+"files/"+name, []byte(contents[i]))
	}
	writeJSON(".business-wiki-state.json", wiki.State{Status: "complete", RevisionID: "latest"})
	writeJSON(latest+"state.json", state)
	writeJSON(latest+"revision.json", wiki.Revision{ID: "latest", ParentID: "prior", Kind: "update", Validation: "passed", SourceSHA: "test", Files: files})
	ancestor := wiki.Revision{ID: "prior", Kind: "update", Validation: "passed", Files: files, Summary: "Older version"}
	writeJSON(prior+"revision.json", ancestor)
	write(latest+"changes.md", []byte("# Changes\n"))

	withoutPadding := request(http.StatusOK, "")
	if len(withoutPadding) >= limit || !bytes.Contains(withoutPadding, []byte("\\u003c")) || withoutPadding[len(withoutPadding)-1] != '\n' {
		t.Fatal("Wiki response no longer follows apiJSON encoding")
	}
	padding := strings.Repeat("x", limit-len(withoutPadding))
	write(latest+"changes.md", []byte("# Changes\n"+padding))
	if boundary := request(http.StatusOK, ""); len(boundary) != limit {
		t.Fatalf("at the Android limit: got %d bytes, want %d", len(boundary), limit)
	}

	// Adding a single byte to changes, or to a previously published version's
	// metadata, pushes the same document snapshot past the wire limit.
	write(latest+"changes.md", []byte("# Changes\n"+padding+"!"))
	request(http.StatusRequestEntityTooLarge, "")
	write(latest+"changes.md", []byte("# Changes\n"+padding))
	ancestor.Summary += "!"
	writeJSON(prior+"revision.json", ancestor)
	request(http.StatusRequestEntityTooLarge, "?revision=latest")

	// A broken ancestor yields a readable snapshot and a warning, while opening
	// that exact version still produces the ordinary short corruption error.
	if err := os.Remove(filepath.Join(root, prior+"revision.json")); err != nil {
		t.Fatal(err)
	}
	var degraded struct {
		HistoryIncomplete bool `json:"history_incomplete"`
		Revisions         []struct {
			ID string `json:"revision_id"`
		} `json:"revisions"`
	}
	if err := json.Unmarshal(request(http.StatusOK, ""), &degraded); err != nil || !degraded.HistoryIncomplete || len(degraded.Revisions) != 1 || degraded.Revisions[0].ID != "latest" {
		t.Fatalf("degraded history response: %+v %v", degraded, err)
	}
	if damaged := request(http.StatusConflict, "?revision=prior"); string(damaged) != "{\"error\":\"Wiki artifacts are incomplete or damaged\"}\n" {
		t.Fatalf("damaged revision response: %s", damaged)
	}
}
