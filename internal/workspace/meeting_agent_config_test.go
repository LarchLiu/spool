package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestMeetingAgentConfigStrictRequests(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		valid        bool
	}{
		{"choice", `{"provider-choice":"provider/model","native-thinking":"native-effort"}`, true},
		{"boolean", `{"enabled":false}`, true},
		{"empty", `{}`, true},
		{"duplicate", `{"model":"one","model":"two"}`, false},
		{"null", `null`, false},
		{"null value", `{"model":null}`, false},
		{"object", `{"model":{}}`, false},
		{"number", `{"model":1}`, false},
		{"array", `[]`, false},
		{"too large", `{"model":"` + strings.Repeat("x", 8193) + `"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, workflow := range []string{"notes", "dialogue"} {
				prefix := `{"backend":"deepseek-harness","config_options":`
				if workflow == "dialogue" {
					prefix = `{"speaker_count":2,"backend":"deepseek-harness","config_options":`
				}
				req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(prefix+tc.config+`}`))
				w := httptest.NewRecorder()
				var valid bool
				if workflow == "notes" {
					_, valid = decodeMeetingNotesRequest(w, req)
				} else {
					_, valid = decodeMeetingDialogueRequest(w, req)
				}
				if valid != tc.valid {
					t.Fatalf("%s config validity=%v, want %v", workflow, valid, tc.valid)
				}
			}
		})
	}
	for _, body := range []string{
		`{"speaker_count":2,"backend":"deepseek-harness","Config_Options":{}}`,
		`{"speaker_count":2,"backend":"deepseek-harness","config_options":{},"config_options":{}}`,
		`{"speaker_count":2,"backend":"deepseek-harness","config_options":{},"permission":"bypass"}`,
		`{"speaker_count":2,"backend":"codex","config_options":{"model":"test"}}`,
	} {
		if _, ok := decodeMeetingDialogueRequest(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))); ok {
			t.Fatalf("invalid dialogue accepted: %s", body)
		}
	}
	long := `["configured-provider","` + strings.Repeat("model-", 90) + `"]`
	encoded, _ := json.Marshal(long)
	for _, body := range []string{
		`{"backend":"deepseek-harness","model":` + string(encoded) + `}`,
		`{"backend":"deepseek-harness","speaker_count":2,"model":` + string(encoded) + `}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		var ok bool
		if strings.Contains(body, "speaker_count") {
			_, ok = decodeMeetingDialogueRequest(httptest.NewRecorder(), req)
		} else {
			_, ok = decodeMeetingNotesRequest(httptest.NewRecorder(), req)
		}
		if !ok {
			t.Fatal("native model identity inherited CLI length restrictions")
		}
	}
}

func TestMeetingNotesFullConfigIdentityAndReceipt(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	id := seedMeetingForNotes(t, s, chat.UserID, chat.ProjectID, meetingComplete, "done", "Meeting facts")
	r := newDSHWorkflowTestRunner(fixtureMeetingNotesReply)
	a := NewApp(s, r, "", "")
	t.Cleanup(func() { _ = a.Close() })
	var username string
	if err := s.db.QueryRow(`SELECT username FROM users WHERE id=?`, chat.UserID).Scan(&username); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := loginRequest(t, a, username)
	path := "/api/project-plugins/" + chat.ProjectID + "/meetings/" + id + "/notes"
	body := `{"backend":"deepseek-harness","config_options":{"native-thinking":"native-effort","provider-choice":"provider/model"}}`
	response := dshWorkflowAPIRequest(a, http.MethodPost, path, body, cookie, csrf)
	var link meetingNotesLink
	if response.Code != http.StatusAccepted || json.Unmarshal(response.Body.Bytes(), &link) != nil {
		t.Fatalf("admit: %d %s", response.Code, response.Body)
	}
	if string(link.ConfigOptions["provider-choice"]) != `"provider/model"` {
		t.Fatalf("receipt lost config: %+v", link)
	}
	if finished := waitChat(t, s, link.ChatID); finished.Status != chatmodel.StatusCompleted {
		t.Fatalf("status %s", finished.Status)
	}
	q := <-r.calls
	if q.Model != "" || q.ReasoningEffort != "" || q.DSHWorkflowExpectedFingerprint == "" || !meetingConfigsEqual(q.ConfigOptions, link.ConfigOptions) {
		t.Fatalf("execution lost configuration: %+v", q)
	}
	// JSON 顺序不是请求身份；不同 provider 即使旧 model／effort 为空也不能匹配。
	same := `{"config_options":{"provider-choice":"provider/model","native-thinking":"native-effort"},"backend":"deepseek-harness"}`
	if got := dshWorkflowAPIRequest(a, http.MethodPost, path, same, cookie, csrf); got.Code != http.StatusOK {
		t.Fatalf("same request: %d %s", got.Code, got.Body)
	}
	changed := strings.ReplaceAll(same, "provider/model", "other-provider/model")
	if got := dshWorkflowAPIRequest(a, http.MethodPost, path, changed, cookie, csrf); got.Code != http.StatusConflict {
		t.Fatalf("different request matched: %d %s", got.Code, got.Body)
	}
	read := dshWorkflowAPIRequest(a, http.MethodGet, path, "", cookie, csrf)
	var view meetingNotesView
	if read.Code != http.StatusOK || json.Unmarshal(read.Body.Bytes(), &view) != nil || !meetingConfigsEqual(view.ConfigOptions, link.ConfigOptions) {
		t.Fatalf("read lost choice: %d %s", read.Code, read.Body)
	}
}

func TestMeetingWorkflowCatalogSeparatesDefaultReadinessAndCandidateChoices(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	id := seedMeetingForNotes(t, s, chat.UserID, chat.ProjectID, meetingComplete, "done", "Meeting facts")
	r := newDSHWorkflowTestRunner("unused")
	generation := "original-source-generation"
	nativeOptions, _ := r.DSHConfigCatalog(t.Context(), "")
	r.workflowCatalog = func(ctx context.Context, q agent.AgentRequest) (agent.DSHWorkflowCatalog, error) {
		return agent.DSHWorkflowCatalog{Source: "dsh:rc.3:" + strings.Repeat("a", 64), Scope: "stable-configured-source",
			SourceFingerprint: generation, ConfigOptions: nativeOptions, Resolved: q.ConfigOptions,
			Fingerprint: generation + meetingConfigJSON(q.ConfigOptions), Ready: len(q.ConfigOptions) > 0, Reason: "default credentials unavailable"}, nil
	}
	a := NewApp(s, r, "", "")
	t.Cleanup(func() { _ = a.Close() })
	var username string
	if err := s.db.QueryRow(`SELECT username FROM users WHERE id=?`, chat.UserID).Scan(&username); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := loginRequest(t, a, username)
	path := "/api/project-plugins/" + chat.ProjectID + "/meetings/" + id + "/notes/agents"
	get := func(query string) meetingNotesAgentEntry {
		t.Helper()
		response := dshWorkflowAPIRequest(a, http.MethodGet, path+query, "", cookie, csrf)
		var out struct {
			Agents []meetingNotesAgentEntry `json:"agents"`
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &out) != nil {
			t.Fatalf("directory: %d %s", response.Code, response.Body)
		}
		for _, entry := range out.Agents {
			if entry.Backend == chatmodel.BackendDSH {
				if entry.ConfigCatalog == nil || entry.ConfigCatalog.Source != "candidate" || entry.ConfigCatalog.Scope == "" {
					t.Fatalf("native identity was not mapped to a public candidate: %+v", entry.ConfigCatalog)
				}
				for _, option := range entry.ConfigCatalog.ConfigOptions {
					if option.CurrentValue != nil || option.Name == "" {
						t.Fatalf("candidate violates the shared client schema: %+v", option)
					}
				}
				return entry
			}
		}
		t.Fatal("default credential failure erased configured candidates")
		return meetingNotesAgentEntry{}
	}
	defaults := get("")
	if defaults.Workflows.Notes || defaults.DynamicWorkflows == nil || !defaults.DynamicWorkflows.Notes || defaults.ConfigCatalog.Ready || len(defaults.ConfigCatalog.ConfigOptions) == 0 || defaults.Workflows.Configuration != "default" || len(defaults.Catalog.Models) != 0 {
		t.Fatalf("default/candidate conflated: %+v", defaults)
	}
	selected := get("?workflow=notes&config_options=" + url.QueryEscape(`{"provider-choice":"provider/model"}`))
	if selected.Workflows.Notes || !selected.ConfigCatalog.Ready || string(selected.ConfigCatalog.Dependencies["provider-choice"]) != `"provider/model"` || selected.ConfigCatalog.Scope != defaults.ConfigCatalog.Scope {
		t.Fatalf("selected readiness or stable scope lost: %+v", selected)
	}
	dialogue := get("?workflow=dialogue&config_options=" + url.QueryEscape(`{"provider-choice":"provider/model"}`))
	if dialogue.ConfigCatalog.Scope == selected.ConfigCatalog.Scope || !dialogue.ConfigCatalog.Ready {
		t.Fatal("workflow identity or dialogue readiness lost")
	}
	generation = "changed-endpoint-generation"
	refreshed := get("?workflow=notes&config_options=" + url.QueryEscape(`{"provider-choice":"provider/model"}`))
	if refreshed.ConfigCatalog.Scope == selected.ConfigCatalog.Scope || !meetingConfigsEqual(refreshed.ConfigCatalog.Dependencies, selected.ConfigCatalog.Dependencies) || !refreshed.ConfigCatalog.Ready {
		t.Fatal("source changes must invalidate drafts even when dependencies remain valid")
	}
	for _, option := range nativeOptions {
		if option.CurrentValue == nil {
			t.Fatal("public catalog mutated the internal native selection")
		}
	}
	if len(r.calls) != 0 {
		t.Fatal("directory sent meeting input")
	}
}

func TestMeetingDialogueFullConfigQueueAndState(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	id := seedMeetingForNotes(t, s, chat.UserID, chat.ProjectID, meetingComplete, "done", "Meeting facts")
	if _, err := s.db.Exec(`UPDATE project_meetings SET duration_ms=60000,uploaded_ms=60000 WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	r := newDSHWorkflowTestRunner(`{"corrections":[]}`)
	a := NewApp(s, r, "", "")
	t.Cleanup(func() { _ = a.Close() })
	installMeetingCodeModeDialogueFixture(t, a)
	var username string
	if err := s.db.QueryRow(`SELECT username FROM users WHERE id=?`, chat.UserID).Scan(&username); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := loginRequest(t, a, username)
	path := "/api/project-plugins/" + chat.ProjectID + "/meetings/" + id + "/dialogue"
	body := `{"backend":"deepseek-harness","speaker_count":2,"config_options":{"native-thinking":"native-effort","provider-choice":"provider/model"}}`
	if response := dshWorkflowAPIRequest(a, http.MethodPost, path, body, cookie, csrf); response.Code != http.StatusAccepted {
		t.Fatalf("queue: %d %s", response.Code, response.Body)
	}
	same := `{"backend":"deepseek-harness","speaker_count":2,"config_options":{"provider-choice":"provider/model","native-thinking":"native-effort"}}`
	if response := dshWorkflowAPIRequest(a, http.MethodPost, path, same, cookie, csrf); response.Code != http.StatusAccepted {
		t.Fatalf("idempotent queue: %d %s", response.Code, response.Body)
	}
	if response := dshWorkflowAPIRequest(a, http.MethodPost, path, strings.ReplaceAll(same, "provider/model", "other-provider/model"), cookie, csrf); response.Code != http.StatusConflict {
		t.Fatalf("different configuration reused request: %d %s", response.Code, response.Body)
	}
	read := dshWorkflowAPIRequest(a, http.MethodGet, path, "", cookie, csrf)
	var view meetingDialogueView
	if read.Code != http.StatusOK || json.Unmarshal(read.Body.Bytes(), &view) != nil || view.Backend != chatmodel.BackendDSH || string(view.ConfigOptions["provider-choice"]) != `"provider/model"` {
		t.Fatalf("state lost selection: %d %s", read.Code, read.Body)
	}
	if _, err := s.db.Exec(`UPDATE project_meeting_dialogue SET status='complete',revision=1,review_pending=1 WHERE meeting_id=?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO project_meeting_dialogue_lines(meeting_id,idx,start_ms,end_ms,text,speaker) VALUES(?,1,0,100,'Source text',1)`, id); err != nil {
		t.Fatal(err)
	}
	if worked, err := a.runPendingMeetingDialogueReview(t.Context()); !worked || err != nil {
		t.Fatalf("review: %v %v", worked, err)
	}
	q := <-r.calls
	if !q.DialogueReview || q.DSHWorkflowExpectedFingerprint == "" || !meetingConfigsEqual(q.ConfigOptions, view.ConfigOptions) || !strings.HasSuffix(q.WorkingDirectory, "meeting-notes") {
		t.Fatalf("review lost configuration or logical cwd: %+v", q)
	}
}

func TestMeetingDialogueDefaultChangeRejectsInterruptedCheckpoints(t *testing.T) {
	f := newDialogueReviewFixture(t, meetingDialogueReviewBatchLines+1)
	f.exec(t, `UPDATE project_meeting_dialogue SET backend='deepseek-harness',model='',reasoning_effort='' WHERE meeting_id=?`, f.id)
	if err := f.s.saveAgent(AgentInfo{Backend: chatmodel.BackendDSH, Enabled: true, Installed: true}); err != nil {
		t.Fatal(err)
	}
	r := newDSHWorkflowTestRunner(`{"corrections":[]}`)
	generation := "original-default"
	r.workflowCatalog = func(ctx context.Context, q agent.AgentRequest) (agent.DSHWorkflowCatalog, error) {
		options, _ := r.DSHConfigCatalog(ctx, q.WorkingDirectory)
		return agent.DSHWorkflowCatalog{Source: "dsh:rc.3:" + strings.Repeat("a", 64), Scope: "stable-source", SourceFingerprint: generation,
			ConfigOptions: options, Resolved: q.ConfigOptions, Fingerprint: generation, Ready: true}, nil
	}
	a := NewApp(f.s, r, "", "")
	t.Cleanup(func() { _ = a.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	r.beforeInput = func() {
		calls++
		if calls == 2 {
			cancel()
		}
	}
	if worked, err := a.runPendingMeetingDialogueReview(ctx); !worked || err != nil {
		t.Fatalf("interrupted run: %v %v", worked, err)
	}
	if f.checkpointCount(t) != 1 {
		t.Fatal("interruption did not retain one verified checkpoint")
	}
	generation = "changed-default"
	r.beforeInput = nil
	if worked, err := a.runPendingMeetingDialogueReview(t.Context()); worked || !errors.Is(err, errMeetingNotesSelection) {
		t.Fatalf("mixed default resumed: %v %v", worked, err)
	}
	if f.checkpointCount(t) != 0 || f.corrected(t, 1).Valid {
		t.Fatal("changed default published or retained old checkpoints")
	}
	if out := f.status(t, a, f.owner.ID); out.Status != "failed" {
		t.Fatalf("changed default status: %+v", out)
	}
}
