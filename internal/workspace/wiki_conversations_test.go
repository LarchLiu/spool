package workspace

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spool/internal/asr"
	chatmodel "spool/internal/model"
)

func TestWikiConversationUsesHostSessionsAndValidatesContext(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := testUser(t, s, "wiki-ask")
	p := testProject(t, s, u)
	testAgent(t, s)
	directory := filepath.Join(p.Path, "docs/business-wiki")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "index.md"), []byte("# Project Wiki"), 0600); err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{text: "## Answer\n\n**Ready** [Overview](index.md)"}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	a.asr = asr.New(filepath.Join(s.Root(), "asr"), nil)
	a.asr.SetTranscriber(&stubTranscriber{res: asr.Result{Text: "/goal is part of the question"}})
	a.asr.SetEnabled(true)
	cookie, csrf := loginRequest(t, a, u.Username)
	base := "/api/project-plugins/" + p.ID + "/wiki/"
	get := apiRequest(a, http.MethodGet, base+"agents?account="+u.ID, "", cookie, csrf)
	if get.Code != 200 || !strings.Contains(get.Body.String(), `"can_ask":true`) {
		t.Fatalf("agents: %d %s", get.Code, get.Body)
	}
	if len(s.Sessions()) != 0 {
		t.Fatal("Opening the question window created a chat")
	}
	permission := apiRequest(a, http.MethodGet, base+"permissions?account="+u.ID+"&project_id=wrong&backend=codex", "", cookie, csrf)
	if permission.Code != 200 || !strings.Contains(permission.Body.String(), `"ask"`) {
		t.Fatalf("scoped permission discovery: %d %s", permission.Code, permission.Body)
	}
	created := apiRequest(a, http.MethodPost, base+"conversations?account="+u.ID, `{"backend":"codex"}`, cookie, csrf)
	var chat chatmodel.Session
	if created.Code != 201 || json.Unmarshal(created.Body.Bytes(), &chat) != nil || chat.ProjectID != p.ID || chat.ProjectPlugin != "wiki" {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	endpoint := base + "conversations/" + chat.ID
	for _, input := range []string{`{"question":""}`, `{"question":"Explain","document":"../secret.md"}`, `{"question":"Explain","revision":"unknown"}`} {
		got := apiRequest(a, http.MethodPost, endpoint+"/messages?account="+u.ID, input, cookie, csrf)
		if got.Code < 400 {
			t.Fatalf("invalid input accepted: %s => %d", input, got.Code)
		}
	}
	// JavaScript and Java count these as 16,000 units, not UTF-8 bytes or runes.
	question := strings.Repeat("问", 15998) + "😀"
	body, err := json.Marshal(map[string]any{"question": question, "document": "index.md", "model": "fixture-model", "reasoning_effort": "high", "permission_mode": "ask", "files": []map[string]string{{"name": "requirements.md", "media_type": "text/plain", "data": base64.StdEncoding.EncodeToString([]byte("Member may read"))}}})
	if err != nil {
		t.Fatal(err)
	}
	overlong, err := json.Marshal(map[string]string{"question": question + "a"})
	if err != nil {
		t.Fatal(err)
	}
	messages := endpoint + "/messages?account=" + u.ID
	if got := apiRequest(a, http.MethodPost, messages, string(overlong), cookie, csrf); got.Code != 400 {
		t.Fatalf("overlong question: %d %s", got.Code, got.Body)
	}
	posted := apiRequest(a, http.MethodPost, messages, string(body), cookie, csrf)
	if posted.Code != 202 {
		t.Fatalf("question: %d %s", posted.Code, posted.Body)
	}
	waitChat(t, s, chat.ID)
	var upload bytes.Buffer
	writer := multipart.NewWriter(&upload)
	for field, value := range map[string]string{"message": question, "model": "fixture-model", "reasoning_effort": "high", "permission_mode": "ask"} {
		if err := writer.WriteField(field, value); err != nil {
			t.Fatal(err)
		}
	}
	file, err := writer.CreateFormFile("files", "design.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("Read the attached design")); err != nil {
		t.Fatal(err)
	}
	clip, err := writer.CreateFormFile("voice", "voice.wav")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := clip.Write(sampleVoiceWAV(1)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	r := localRequest("POST", endpoint+"/messages?account="+u.ID+"&document=index.md", &upload)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	r.Header.Set("X-CSRF-Token", csrf)
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 202 {
		t.Fatalf("multipart question: %d %s", w.Code, w.Body)
	}
	waitChat(t, s, chat.ID)
	runner.mu.Lock()
	if len(runner.requests) != 2 {
		runner.mu.Unlock()
		t.Fatal("Expected two questions in the host runner")
	}
	for _, request := range runner.requests {
		if request.Model != "fixture-model" || request.ReasoningEffort != "high" || request.PermissionMode != "ask" || len(request.Attachments) != 1 {
			runner.mu.Unlock()
			t.Fatalf("composer options or attachments lost: %#v", request)
		}
	}
	requests := append([]string(nil), runner.requests[0].Prompt, runner.requests[1].Prompt)
	runner.mu.Unlock()
	if !strings.HasSuffix(requests[1], "\n/goal is part of the question") {
		t.Fatal("the voice transcript did not remain part of the fixed Wiki question")
	}
	for _, prompt := range requests {
		if !strings.HasPrefix(prompt, "/wiki ask ") || !strings.Contains(prompt, `"document":"index.md"`) || !strings.Contains(prompt, "Do not modify source") {
			t.Fatalf("missing scoped ask context: %s", prompt)
		}
	}
	if len(s.Sessions()) != 1 {
		t.Fatal("Follow-up created a different conversation")
	}
	got := apiRequest(a, http.MethodGet, endpoint+"?account="+u.ID, "", cookie, csrf)
	if got.Code != 200 || !strings.Contains(got.Body.String(), "Answer") || !strings.Contains(got.Body.String(), `"project_plugin":"wiki"`) {
		t.Fatalf("conversation: %d %s", got.Code, got.Body)
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 {
		t.Fatalf("Questions wrote Wiki artifacts: %v %v", entries, err)
	}
	regular, err := s.CreateChat(u.ID, p.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/navigation", "/api/chats?project_id=" + p.ID} {
		got := apiRequest(a, http.MethodGet, path, "", cookie, csrf)
		if got.Code != 200 || strings.Contains(got.Body.String(), chat.ID) || !strings.Contains(got.Body.String(), regular.ID) {
			t.Fatalf("main conversation list %s: %d %s", path, got.Code, got.Body)
		}
	}
	if sessionMetadata(chat).ProjectPlugin != "wiki" {
		t.Fatal("Metadata dropped the plugin marker")
	}
}

func TestWikiQuestionJSONMatchesChatDecoder(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, contentType, body string
		status                  int
	}{
		{"requires JSON", "text/plain", `{"question":"Explain"}`, 415},
		{"unknown field", "application/json", `{"question":"Explain","typo":true}`, 400},
		{"unknown attachment field", "application/json", `{"question":"Explain","files":[{"name":"example.txt","data":"YQ==","typo":true}]}`, 400},
		{"trailing object", "application/json", `{"question":"Explain"} {}`, 400},
		{"trailing garbage", "application/json", `{"question":"Explain"} invalid`, 400},
		{"body size cap", "application/json", `{"question":"` + strings.Repeat("a", maxWikiQuestionJSONBytes) + `"}`, 413},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/messages", strings.NewReader(test.body))
			r.Header.Set("Content-Type", test.contentType)
			w := httptest.NewRecorder()
			if _, _, _, ok := readWikiQuestion(w, r); ok || w.Code != test.status {
				t.Fatalf("got %d %s, want %d", w.Code, w.Body, test.status)
			}
		})
	}
}

func TestWikiQuestionAcceptsAndroidEscapedBase64AtUploadLimit(t *testing.T) {
	t.Parallel()
	// 0xff uses almost exclusively '/' in base64. Android may escape each slash.
	data := bytes.Repeat([]byte{0xff}, maxAttachmentBytes)
	encoded := strings.ReplaceAll(base64.StdEncoding.EncodeToString(data), "/", `\/`)
	part := `{"name":"fixture.bin","media_type":"application/octet-stream","id":"local-id","size":1,"excerpt":"preview","data":"` + encoded + `"}`
	for _, test := range []struct {
		name, extra string
		want        bool
	}{
		{"full decoded budget", "", true},
		{"decoded budget exceeded", `,{"name":"one.txt","data":"YQ=="}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			readers := []io.Reader{strings.NewReader(`{"question":"Explain","files":[`)}
			for i := range maxUploadBytes / maxAttachmentBytes {
				if i > 0 {
					readers = append(readers, strings.NewReader(","))
				}
				readers = append(readers, strings.NewReader(part))
			}
			readers = append(readers, strings.NewReader(test.extra+` ]}`))
			r := httptest.NewRequest(http.MethodPost, "/messages", io.MultiReader(readers...))
			r.Header.Set("Content-Type", "application/json; charset=utf-8")
			w := httptest.NewRecorder()
			input, _, _, ok := readWikiQuestion(w, r)
			if ok != test.want || !ok && w.Code != 400 {
				t.Fatalf("success=%v, status=%d: %s", ok, w.Code, w.Body)
			}
			if ok {
				if len(input.files) != 4 {
					t.Fatalf("expected four files, got %d", len(input.files))
				}
				for _, file := range input.files {
					if file.Size != maxAttachmentBytes || file.ID == "local-id" || !bytes.Equal(file.Data, data) {
						t.Fatal("host did not derive attachment metadata from decoded bytes")
					}
				}
			}
		})
	}
}

func TestWikiConversationHistoryUsesHostPaging(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	s.codexHistory.reader = &fakeCodexHistory{legacy: true} // Use the file fixture rather than real Codex.
	u := testUser(t, s, "wiki-history")
	p := testProject(t, s, u)
	chat, err := s.createProjectPluginChat(u.ID, p.ID, chatmodel.BackendCodex, "wiki")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "native.jsonl")
	appendNativeTurns(t, path, 0, 4, 18)
	if err := s.SetNativeSessionPath(chat.ID, "wiki-native", path); err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, u.Username)
	endpoint := "/api/project-plugins/" + p.ID + "/wiki/conversations/" + chat.ID
	get := func(path string) chatmodel.Session {
		t.Helper()
		w := apiRequest(a, http.MethodGet, path, "", cookie, csrf)
		var page chatmodel.Session
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || page.History == nil || page.ProjectID != p.ID || page.ProjectPlugin != "wiki" {
			t.Fatalf("invalid Wiki page for %s: HTTP %d", path, w.Code)
		}
		return page
	}
	tail := get(endpoint + "?account=" + u.ID)
	if !tail.History.HasMore || tail.History.Before == "" || len(tail.Turns) != 2 || tail.Transcript.Parts[tail.Turns[0].PartStart].Text != "prompt-002" {
		t.Fatalf("Wiki detail did not return the latest page with a cursor: history=%+v, %d turns", tail.History, len(tail.Turns))
	}
	page := get(endpoint + "/history?account=" + u.ID + "&before=" + url.QueryEscape(tail.History.Before))
	if page.History.HasMore || len(page.Turns) != 2 || page.Transcript.Parts[page.Turns[0].PartStart].Text != "prompt-000" || page.Transcript.Parts[page.Turns[1].PartStart].Text != "prompt-001" {
		t.Fatal("Wiki history did not return the older page with correctly rebased parts")
	}
	if w := apiRequest(a, http.MethodGet, endpoint+"/history?before=missing", "", cookie, csrf); w.Code != 400 {
		t.Fatalf("invalid Wiki history cursor: %d %s", w.Code, w.Body)
	}
}

func TestWikiConversationMarkerPersistsAcrossAgentSwitchAndDeletion(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "claude"))
	s := testStore(t)
	u := testUser(t, s, "wiki-switch")
	p := testProject(t, s, u)
	testAgent(t, s)
	if err := s.saveAgent(AgentInfo{Backend: chatmodel.BackendClaude, Enabled: true, Installed: true}); err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &historyRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, u.Username)
	chat, err := s.createProjectPluginChat(u.ID, p.ID, chatmodel.BackendCodex, "wiki")
	if err != nil {
		t.Fatal(err)
	}
	response := apiRequest(a, "POST", "/api/chats/"+chat.ID+"/messages", `{"message":"Explain this Wiki"}`, cookie, csrf)
	if response.Code != 202 {
		t.Fatalf("first question: %d %s", response.Code, response.Body)
	}
	waitChat(t, s, chat.ID)
	response = apiRequest(a, "POST", "/api/chats/"+chat.ID+"/messages", `{"message":"Continue","backend":"claude"}`, cookie, csrf)
	var converted chatmodel.Session
	if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &converted) != nil || converted.ID == chat.ID || converted.ProjectPlugin != "wiki" {
		t.Fatalf("converted question: %d %s", response.Code, response.Body)
	}
	waitChat(t, s, converted.ID)
	reopened, err := OpenStore(s.Root())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if navigation, err := reopened.UserNavigation(u.ID); err != nil || len(navigation.Chats) != 0 {
		t.Fatalf("reopened Wiki sessions entered navigation: %+v %v", navigation.Chats, err)
	}
	for _, id := range []string{chat.ID, converted.ID} {
		saved, ok := reopened.Get(id)
		if !ok || saved.ProjectPlugin != "wiki" || !reopened.CanControlChat(u.ID, id) {
			t.Fatalf("reopened Wiki session: %+v", saved)
		}
		if err := reopened.removeDeletedSession(saved); err != nil {
			t.Fatalf("delete Wiki session: %v", err)
		}
	}
	var markers int
	if err := reopened.db.QueryRow(`SELECT count(*) FROM project_plugin_chats`).Scan(&markers); err != nil || markers != 0 {
		t.Fatalf("orphaned plugin markers: %d %v", markers, err)
	}
	if navigation, err := reopened.UserNavigation(u.ID); err != nil || len(navigation.Chats) != 0 {
		t.Fatalf("Wiki sessions entered navigation: %+v %v", navigation.Chats, err)
	}
}

func TestWikiConversationEnforcesAccountProjectOwnershipAndCSRF(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := testUser(t, s, "wiki-owner")
	other := testUser(t, s, "wiki-member")
	p := testProject(t, s, u, other)
	p.SharedChats = true
	var err error
	p, err = s.SaveProject(p)
	if err != nil {
		t.Fatal(err)
	}
	second := testProject(t, s, u)
	testAgent(t, s)
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, u.Username)
	chat, err := s.createProjectPluginChat(u.ID, p.ID, chatmodel.BackendCodex, "wiki")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := s.CreateChat(u.ID, second.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	regular, err := s.CreateChat(u.ID, p.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/project-plugins/" + p.ID + "/wiki/"
	for _, test := range []struct {
		method, path, body, token string
		status                    int
	}{
		{"GET", base + "agents?account=" + other.ID, "", csrf, 403},
		{"GET", base + "conversations/" + foreign.ID, "", csrf, 404},
		{"GET", "/api/project-plugins/" + second.ID + "/wiki/conversations/" + chat.ID + "/history", "", csrf, 404},
		{"GET", base + "conversations/" + regular.ID + "/history", "", csrf, 404},
		{"GET", base + "conversations/" + chat.ID + "/history?account=" + other.ID, "", csrf, 403},
		{"GET", base + "permissions?backend=codex&chat_id=" + regular.ID, "", csrf, 404},
		{"GET", base + "permissions?backend=codex&chat_id=" + chat.ID, "", csrf, 200},
		{"POST", base + "conversations?account=" + other.ID, `{"backend":"codex"}`, csrf, 403},
		{"POST", base + "conversations", `{"backend":"codex"}`, "invalid", 403},
		{"POST", base + "conversations/" + chat.ID + "/delete", `{}`, csrf, 404},
	} {
		got := apiRequest(a, test.method, test.path, test.body, cookie, test.token)
		if got.Code != test.status {
			t.Errorf("%s %s: %d %s", test.method, test.path, got.Code, got.Body)
		}
	}
	member, token := loginRequest(t, a, other.Username)
	for _, viewer := range []string{u.ID, other.ID} {
		want := 0
		if viewer == u.ID {
			want = 2 // Both ordinary chats stay listed for the owner.
		} else {
			want = 1 // The same-project ordinary chat is shared with this member.
		}
		navigation, err := s.UserNavigation(viewer)
		if err != nil || len(navigation.Chats) != want {
			t.Fatalf("shared Wiki navigation for %s: %+v %v", viewer, navigation.Chats, err)
		}
		for _, listed := range navigation.Chats {
			if listed.ID == chat.ID {
				t.Fatalf("Wiki chat listed in navigation for %s", viewer)
			}
		}
	}
	for _, path := range []string{"conversations/" + chat.ID, "conversations/" + chat.ID + "/history", "permissions?backend=codex&chat_id=" + chat.ID} {
		got := apiRequest(a, "GET", base+path, "", member, token)
		if got.Code != 404 {
			t.Fatalf("shared chat exposed in reader: %s: %d", path, got.Code)
		}
	}
	p.MemberOwnAccess = map[string]string{other.ID: "read-only"}
	if _, err = s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	got := apiRequest(a, "GET", base+"agents", "", member, token)
	if got.Code != 200 || !strings.Contains(got.Body.String(), `"can_ask":false`) {
		t.Fatalf("readonly catalog: %d %s", got.Code, got.Body)
	}
	got = apiRequest(a, "POST", base+"conversations", `{"backend":"codex"}`, member, token)
	if got.Code != 403 {
		t.Fatalf("readonly create: %d %s", got.Code, got.Body)
	}
}
