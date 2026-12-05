package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	"spool/internal/asr"
	chatmodel "spool/internal/model"
)

const meetingCodeModeTranscript = "TRANSCRIPT_SENTINEL_do_not_return_to_caller"
const meetingCodeModeDialogue = "DIALOGUE_SENTINEL_do_not_return_to_caller"

type meetingCodeModeFixture struct{ federationCodeModeFixture }

func newMeetingCodeModeFixture(t *testing.T, a *App, user User, project Project, backend chatmodel.Backend, requested, observed string) meetingCodeModeFixture {
	t.Helper()
	chat, err := a.store.CreateChat(user.ID, project.ID, backend)
	if err != nil {
		t.Fatal(err)
	}
	_, identity, err := a.store.login(user.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	turn, err := a.store.beginTurnBy(chat.ID, "Check the meeting", backend, "", nil, user.ID, chatmodel.CodexOptions{Model: requested})
	if err != nil {
		t.Fatal(err)
	}
	// Model and effort can arrive after the user submits the turn. Do not
	// make the persisted session defaults agree with the live observations.
	turn.Model, turn.ReasoningEffort = observed, "high"
	if backend == chatmodel.BackendCodex {
		turn.MeetingReceiver = "https://api.openai.com/v1"
	}
	a.seedLiveTurn(chat, turn)
	config, release, err := a.agentMCPGrant(t.Context(), identity, chat.ID, turn.ID)
	if err != nil || config == nil {
		t.Fatalf("could not grant meeting Code Mode: %v", err)
	}
	t.Cleanup(release)
	return meetingCodeModeFixture{federationCodeModeFixture{
		remoteFixture: remoteFixture{a: a, identity: identity, origin: chat.ID},
		config:        config, turn: turn.ID, release: release,
	}}
}

func (m meetingCodeModeFixture) invoke(t *testing.T, operation string, args any, decide func(chatmodel.ApprovalRequest) bool) federationCodeModeResponse {
	t.Helper()
	argJSON, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	code := fmt.Sprintf(`return await api.call(%q, %s);`, "meetings."+operation, argJSON)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	done := make(chan struct{})
	var result federationCodeModeResponse
	var badResponse string
	go func() {
		defer close(done)
		res := m.rpc(ctx, m.config.Token, "tools/call", map[string]any{"name": "execute", "arguments": map[string]string{"code": code}})
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &result) != nil || len(result.Error) != 0 || len(result.Result.Content) != 1 {
			badResponse = fmt.Sprintf("%d %s", res.Code, res.Body.String())
		}
	}()
	defer func() { cancel(); <-done }()

	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	answered := false
	for {
		select {
		case <-done:
			if badResponse != "" {
				t.Fatalf("invalid response for %s: %s", operation, badResponse)
			}
			if decide != nil && !answered {
				t.Fatalf("%s finished without requesting approval: %s", operation, result.Result.Content[0].Text)
			}
			if text := result.Result.Content[0].Text; strings.Contains(text, meetingCodeModeTranscript) || strings.Contains(text, meetingCodeModeDialogue) {
				t.Fatalf("%s exposed raw meeting evidence: %s", operation, text)
			}
			return result
		case <-tick.C:
			m.a.liveMu.Lock()
			pending := m.a.live[m.origin].PendingApproval
			m.a.liveMu.Unlock()
			if pending == nil || answered {
				continue
			}
			if decide == nil || pending.Kind != "permission" {
				t.Fatalf("unexpected approval for %s: %+v", operation, pending)
			}
			approvalJSON, err := json.Marshal(pending)
			if err != nil || strings.Contains(string(approvalJSON), meetingCodeModeTranscript) || strings.Contains(string(approvalJSON), meetingCodeModeDialogue) {
				t.Fatalf("approval exposed raw meeting evidence: %s, %v", approvalJSON, err)
			}
			chat, ok := m.a.store.getSession(m.origin)
			if !ok {
				t.Fatal("parent chat disappeared")
			}
			status, err := m.a.resolveChatApproval(chat, m.identity.User.ID, approvalInput{ID: pending.ID, TurnID: m.turn, Allow: decide(*pending)})
			if err != nil || status != http.StatusOK {
				t.Fatalf("could not answer %s approval: %d %v", operation, status, err)
			}
			answered = true
		case <-ctx.Done():
			t.Fatalf("%s did not complete: %v", operation, ctx.Err())
		}
	}
}

func decodeMeetingCodeMode[T any](t *testing.T, res federationCodeModeResponse) T {
	t.Helper()
	var value T
	body := res.data(t)
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatalf("invalid meeting result: %s (%v)", body, err)
	}
	return value
}

func meetingCodeModeExec(t *testing.T, s *Store, query string, args ...any) {
	t.Helper()
	if _, err := s.db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func assertNoMeetingCodeModeJob(t *testing.T, s *Store, id string) {
	t.Helper()
	var notesChatID string
	var dialogue bool
	err := s.db.QueryRowContext(t.Context(), `SELECT COALESCE(notes_chat_id,''), EXISTS(SELECT 1 FROM project_meeting_dialogue WHERE meeting_id=?) FROM project_meetings WHERE id=?`, id, id).Scan(&notesChatID, &dialogue)
	if err != nil || notesChatID != "" || dialogue {
		t.Fatalf("generation was reserved before approval: notes chat %q, dialogue %t, error %v", notesChatID, dialogue, err)
	}
}

type meetingCodeModeSummaryResult struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	CreatedAt  int64  `json:"created_at"`
	DurationMs int    `json:"duration_ms"`
	UploadedMs int    `json:"uploaded_ms"`
	Stale      bool   `json:"stale"`
	CanManage  *bool  `json:"can_manage"`
}

type meetingCodeModeStatusResult struct {
	Meeting              meetingCodeModeSummaryResult `json:"meeting"`
	DialogueStatus       string                       `json:"dialogue_status"`
	DialogueReviewStatus string                       `json:"dialogue_review_status"`
	NotesStatus          string                       `json:"notes_status"`
	NotesChatID          string                       `json:"notes_chat_id"`
	Notes                string                       `json:"notes"`
	TaskSuggestions      []meetingTaskSuggestion      `json:"task_suggestions"`
}

func TestMeetingCodeModeSearchAndStatusAreProjectScoped(t *testing.T) {
	localSessionHomes(t)
	s := testStore(t)
	owner := testUser(t, s, "meeting-code-owner")
	member := testUser(t, s, "meeting-code-member")
	project := testProject(t, s, owner, member)
	other := testProject(t, s, owner)
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	m := newMeetingCodeModeFixture(t, a, owner, project, chatmodel.BackendCodex, "", "test-model")
	own := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", meetingCodeModeTranscript)
	shared := seedMeetingForNotes(t, s, member.ID, project.ID, meetingComplete, "done", meetingCodeModeTranscript)
	outside := seedMeetingForNotes(t, s, owner.ID, other.ID, meetingComplete, "done", meetingCodeModeTranscript)
	unmatched := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", "Roadmap appears only in the transcript")
	stamp := time.Now().UnixMilli()
	meetingCodeModeExec(t, s, `UPDATE project_meetings SET title='Résumé Straße Roadmap', created_at=?, duration_ms=60000 WHERE id IN (?,?,?)`, stamp, own, shared, outside)
	meetingCodeModeExec(t, s, `INSERT INTO project_meeting_dialogue(meeting_id,status,speaker_count,review_pending) VALUES(?,'complete',2,1)`, own)
	meetingCodeModeExec(t, s, `INSERT INTO project_meeting_dialogue_lines(meeting_id,idx,start_ms,end_ms,text,speaker) VALUES(?,1,1000,2000,?,1)`, own, meetingCodeModeDialogue)

	type page struct {
		Meetings   []meetingCodeModeSummaryResult `json:"meetings"`
		NextCursor string                         `json:"next_cursor"`
	}
	first := decodeMeetingCodeMode[page](t, m.invoke(t, "search", map[string]any{"query": "RÉSUMÉ STRASSE", "limit": 1}, nil))
	if len(first.Meetings) != 1 || first.NextCursor != first.Meetings[0].ID {
		t.Fatalf("first search page should have one meeting and its cursor: %+v", first)
	}
	second := decodeMeetingCodeMode[page](t, m.invoke(t, "search", map[string]any{"query": "RÉSUMÉ STRASSE", "limit": 1, "after": first.NextCursor}, nil))
	if len(second.Meetings) != 1 || second.NextCursor != "" {
		t.Fatalf("second search page should have one meeting and no next cursor: %+v", second)
	}
	got := map[string]meetingCodeModeSummaryResult{first.Meetings[0].ID: first.Meetings[0], second.Meetings[0].ID: second.Meetings[0]}
	for id, canManage := range map[string]bool{own: true, shared: false} {
		v, ok := got[id]
		if !ok || v.Title != "Résumé Straße Roadmap" || v.Status != meetingComplete || v.CreatedAt != stamp || v.DurationMs != 60_000 || v.CanManage == nil || *v.CanManage != canManage {
			t.Fatalf("missing or incorrect in-project summary for %s: %+v", id, v)
		}
	}
	all := decodeMeetingCodeMode[page](t, m.invoke(t, "search", map[string]any{}, nil))
	if len(all.Meetings) != 3 || all.NextCursor != "" {
		t.Fatalf("search without a query should list only this project's meetings: %+v", all)
	}
	for _, item := range all.Meetings {
		if item.ID != own && item.ID != shared && item.ID != unmatched {
			t.Fatalf("unfiltered search returned an out-of-project meeting: %+v", item)
		}
	}
	for _, limit := range []int{0, 11} {
		if !m.invoke(t, "search", map[string]any{"limit": limit}, nil).Result.IsError {
			t.Fatalf("search accepted out-of-range limit %d", limit)
		}
	}
	if !m.invoke(t, "search", map[string]any{"after": outside}, nil).Result.IsError {
		t.Fatal("search accepted a cursor from another project")
	}
	read := decodeMeetingCodeMode[meetingCodeModeStatusResult](t, m.invoke(t, "status", map[string]any{"meeting_id": own, "include_results": true}, nil))
	if read.Meeting.ID != own || read.Meeting.Status != meetingComplete || read.DialogueStatus != "complete" || read.DialogueReviewStatus != "pending" || read.NotesChatID != "" || read.Notes != "" || len(read.TaskSuggestions) != 0 {
		t.Fatalf("status did not report the current dialogue and review: %+v", read)
	}
	if !m.invoke(t, "status", map[string]any{"meeting_id": outside, "include_results": true}, nil).Result.IsError {
		t.Fatal("status accepted a meeting in another project accessible to the actor")
	}
	meetingCodeModeExec(t, s, `UPDATE project_meetings SET status=?,activity_at=?,uploaded_ms=4000 WHERE id=?`, meetingRecording, time.Now().Add(-time.Hour).UnixMilli(), unmatched)
	stale := decodeMeetingCodeMode[meetingCodeModeStatusResult](t, m.invoke(t, "status", map[string]string{"meeting_id": unmatched}, nil))
	pageDetail, err := s.getMeeting(t.Context(), owner.ID, project.ID, unmatched)
	if err != nil || !stale.Meeting.Stale || stale.Meeting.Stale != pageDetail.Stale || stale.Meeting.Status != pageDetail.Status || stale.Meeting.UploadedMs != 4000 || stale.Meeting.UploadedMs != pageDetail.UploadedMs {
		t.Fatalf("status lost meeting page recording state: %+v vs %+v (%v)", stale.Meeting, pageDetail.meetingSummary, err)
	}
}

func TestMeetingCodeModeRejectsUnauthorizedGeneration(t *testing.T) {
	localSessionHomes(t)
	s := testStore(t)
	owner := testUser(t, s, "meeting-code-owner")
	member := testUser(t, s, "meeting-code-member")
	project := testProject(t, s, owner, member)
	other := testProject(t, s, owner)
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	testAgent(t, s)
	installMeetingCodeModeDialogueFixture(t, a)
	m := newMeetingCodeModeFixture(t, a, owner, project, chatmodel.BackendCodex, "test-model", "")
	observer := newMeetingCodeModeFixture(t, a, member, project, chatmodel.BackendCodex, "test-model", "")
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", meetingCodeModeTranscript)
	outside := seedMeetingForNotes(t, s, owner.ID, other.ID, meetingComplete, "done", meetingCodeModeTranscript)
	meetingCodeModeExec(t, s, `UPDATE project_meetings SET duration_ms=60000,uploaded_ms=60000 WHERE id IN (?,?)`, id, outside)

	for _, operation := range []string{"generate_dialogue", "generate_notes"} {
		t.Run(operation, func(t *testing.T) {
			args := map[string]any{"meeting_id": id}
			if operation == "generate_dialogue" {
				args["speaker_count"] = 2
			}
			if !observer.invoke(t, operation, args, nil).Result.IsError {
				t.Fatal("project member who does not own the meeting started generation")
			}
			args["meeting_id"] = outside
			if !m.invoke(t, operation, args, nil).Result.IsError {
				t.Fatal("owner started generation for a meeting in another project")
			}
			args["meeting_id"] = id
			for key, value := range map[string]string{"backend": "codex", "model": "test-model", "reasoning_effort": "high", "project": project.ID, "project_id": project.ID} {
				args[key] = value
				if !m.invoke(t, operation, args, nil).Result.IsError {
					t.Errorf("%s accepted caller-supplied %s", operation, key)
				}
				delete(args, key)
			}
		})
	}

	// Plan filtering must apply to discovery and to direct invocation.
	a.restrictAgentMCPWrites(m.config, m.turn)
	res := m.rpc(t.Context(), m.config.Token, "tools/call", map[string]any{"name": "search", "arguments": map[string]any{"query": "meetings"}})
	var response federationCodeModeResponse
	var directory codeModeSearchResult
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &response) != nil || json.Unmarshal(response.Result.Structured.Result, &directory) != nil {
		t.Fatalf("invalid plan-mode discovery response: %s", res.Body.String())
	}
	found := map[string]string{}
	for _, cap := range directory.Capabilities {
		if strings.HasPrefix(cap.ID, "meetings.") {
			found[cap.ID] = cap.Access
		}
	}
	if len(found) != 2 || found["meetings.search"] != "read" || found["meetings.status"] != "read" {
		t.Fatalf("wrong plan-mode meeting discovery: %v", found)
	}
	if !m.invoke(t, "generate_notes", map[string]any{"meeting_id": id}, nil).Result.IsError ||
		!m.invoke(t, "generate_dialogue", map[string]any{"meeting_id": id, "speaker_count": 2}, nil).Result.IsError {
		t.Fatal("plan mode started meeting generation")
	}
	decodeMeetingCodeMode[meetingCodeModeStatusResult](t, m.invoke(t, "status", map[string]any{"meeting_id": id}, nil))
	assertNoMeetingCodeModeJob(t, s, id)
	assertNoMeetingCodeModeJob(t, s, outside)
}

func installMeetingCodeModeDialogueFixture(t *testing.T, a *App) {
	t.Helper()
	root := t.TempDir()
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	// These files advertise short dialogue support; the test only queues the
	// job, and the worker that runs inference is deliberately not started.
	for _, name := range []string{
		"bin/sherpa-onnx-offline" + exe, "dialogue/bin/sherpa-onnx-offline-speaker-diarization" + exe,
		"models/sensevoice-small-int8/model.int8.onnx", "models/sensevoice-small-int8/tokens.txt",
		"dialogue/segmentation.onnx", "dialogue/embedding.onnx",
	} {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a.asr = asr.New(root, nil)
	a.asr.SetEnabled(true)
}

func TestMeetingCodeModeDialogueWaitsForApprovalAndQueuesDurably(t *testing.T) {
	localSessionHomes(t)
	s := testStore(t)
	owner := testUser(t, s, "meeting-code-owner")
	project := testProject(t, s, owner)
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	testAgent(t, s)
	installMeetingCodeModeDialogueFixture(t, a)
	m := newMeetingCodeModeFixture(t, a, owner, project, chatmodel.BackendCodex, "other-model", "test-model")
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", meetingCodeModeTranscript)
	meetingCodeModeExec(t, s, `UPDATE project_meetings SET duration_ms=60000,uploaded_ms=60000 WHERE id=?`, id)
	args := map[string]any{"meeting_id": id, "speaker_count": 2, "speaker_names": []string{"主持人", "Guest"}}
	if !m.invoke(t, "generate_dialogue", args, func(chatmodel.ApprovalRequest) bool {
		assertNoMeetingCodeModeJob(t, s, id)
		return false
	}).Result.IsError {
		t.Fatal("declined dialogue request succeeded")
	}
	assertNoMeetingCodeModeJob(t, s, id)
	if !m.invoke(t, "generate_dialogue", args, func(chatmodel.ApprovalRequest) bool {
		meetingCodeModeExec(t, s, `UPDATE project_meetings SET title='Renamed during confirmation' WHERE id=?`, id)
		return true
	}).Result.IsError {
		t.Fatal("dialogue used approval for a meeting whose displayed title changed")
	}
	assertNoMeetingCodeModeJob(t, s, id)
	out := decodeMeetingCodeMode[struct {
		Status string `json:"status"`
	}](t, m.invoke(t, "generate_dialogue", args, func(pending chatmodel.ApprovalRequest) bool {
		assertNoMeetingCodeModeJob(t, s, id)
		if len(pending.DetailI18n) == 0 || !strings.Contains(pending.Detail, "text can still contain names") || !strings.Contains(pending.Detail, "segment IDs") || !strings.Contains(pending.Detail, "主持人") {
			t.Fatalf("dialogue confirmation did not disclose the actual model input: %+v", pending)
		}
		return true
	}))
	if out.Status != "pending" {
		t.Fatalf("approved dialogue was not queued: %+v", out)
	}
	if m.invoke(t, "generate_dialogue", args, nil).Result.IsError {
		t.Fatal("matching dialogue job was not reused without confirmation")
	}
	if !m.invoke(t, "generate_dialogue", map[string]any{"meeting_id": id, "speaker_count": 3}, nil).Result.IsError {
		t.Fatal("a conflicting dialogue request was accepted")
	}
	m.release()

	// A fresh worker can claim the approved job after the parent grant ends.
	reopened, err := OpenStore(s.Root())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	job, err := reopened.claimMeetingDialogue(t.Context())
	if err != nil || job.id != id || job.speakers != 2 {
		t.Fatalf("dialogue job was not persisted: %+v, %v", job, err)
	}
	var backend, model, effort, names, receiver string
	if err := reopened.db.QueryRowContext(t.Context(), `SELECT backend,model,reasoning_effort,request_names,meeting_receiver FROM project_meeting_dialogue WHERE meeting_id=?`, id).Scan(&backend, &model, &effort, &names, &receiver); err != nil {
		t.Fatal(err)
	}
	var speakers []string
	if err := json.Unmarshal([]byte(names), &speakers); err != nil || len(speakers) != 2 || speakers[0] != "主持人" || speakers[1] != "Guest" || backend != "codex" || model != "other-model" || effort != "high" || receiver != "https://api.openai.com/v1" {
		t.Fatalf("wrong persisted dialogue settings: %s %q %q receiver %q names %s (%v)", backend, model, effort, receiver, names, err)
	}
}

type meetingCodeModeNotesLinkResult struct {
	ChatID  string `json:"notes_chat_id"`
	Created *bool  `json:"created"`
}

func TestMeetingCodeModeNotesInheritLiveTurnAndProtectResults(t *testing.T) {
	for _, tc := range []struct {
		name      string
		backend   chatmodel.Backend
		requested string
		observed  string
		wantModel string
	}{
		{"explicit selection wins over observation", chatmodel.BackendCodex, "other-model", "test-model", "other-model"},
		{"use observed model without explicit selection", chatmodel.BackendClaude, "", "unlisted-observed-model", "unlisted-observed-model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			localSessionHomes(t)
			s := testStore(t)
			owner := testUser(t, s, "meeting-code-owner")
			member := testUser(t, s, "meeting-code-member")
			project := testProject(t, s, owner, member)
			if err := s.saveAgent(AgentInfo{Backend: tc.backend, Enabled: true, Installed: true, Catalog: fixtureCatalog()}); err != nil {
				t.Fatal(err)
			}
			id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", meetingCodeModeTranscript)
			runner := &meetingNotesRunner{started: make(chan agent.AgentRequest, 2), release: make(chan struct{})}
			a := NewApp(s, runner, "", "")
			t.Cleanup(func() { _ = a.Close() })
			m := newMeetingCodeModeFixture(t, a, owner, project, tc.backend, tc.requested, tc.observed)
			meetingCodeModeExec(t, s, `INSERT INTO chat_collaborators(session_id,user_id) VALUES(?,?)`, m.origin, member.ID)
			if !s.CanControlChat(member.ID, m.origin) {
				t.Fatal("fixture collaborator cannot control the parent chat")
			}
			args := map[string]string{"meeting_id": id}
			approve := func(pending chatmodel.ApprovalRequest) bool {
				if len(pending.DetailI18n) == 0 || !strings.Contains(pending.Detail, "names manually assigned to speakers there may be sent") || !strings.Contains(pending.Detail, "suggested tasks are not saved to the board") {
					t.Fatalf("notes confirmation did not disclose the actual model input: %+v", pending)
				}
				if tc.backend == chatmodel.BackendCodex && !strings.Contains(pending.Detail, "https://api.openai.com/v1") {
					t.Fatal("Codex approval did not disclose the pinned receiver")
				}
				assertNoMeetingCodeModeJob(t, s, id)
				select {
				case <-runner.started:
					t.Fatal("native worker started before approval")
				default:
				}
				chat, ok := s.getSession(m.origin)
				if !ok {
					t.Fatal("parent chat disappeared")
				}
				status, err := a.resolveChatApproval(chat, member.ID, approvalInput{ID: pending.ID, TurnID: m.turn, Allow: true})
				if status != http.StatusForbidden || err == nil {
					t.Fatalf("someone other than the originating actor could approve: %d, %v", status, err)
				}
				return true
			}
			if !m.invoke(t, "generate_notes", args, func(chatmodel.ApprovalRequest) bool {
				assertNoMeetingCodeModeJob(t, s, id)
				return false
			}).Result.IsError {
				t.Fatal("declined notes request succeeded")
			}
			assertNoMeetingCodeModeJob(t, s, id)
			link := decodeMeetingCodeMode[meetingCodeModeNotesLinkResult](t, m.invoke(t, "generate_notes", args, approve))
			if link.ChatID == "" || link.ChatID == m.origin || link.Created == nil || !*link.Created {
				t.Fatalf("approved notes generation did not link a new chat: %+v", link)
			}
			existing := decodeMeetingCodeMode[meetingCodeModeNotesLinkResult](t, m.invoke(t, "generate_notes", args, nil))
			if existing.ChatID != link.ChatID || existing.Created == nil || *existing.Created {
				t.Fatalf("duplicate notes generation did not return the existing chat: %+v", existing)
			}
			retry := map[string]string{"meeting_id": id, "retry_chat_id": link.ChatID}
			reused := decodeMeetingCodeMode[meetingCodeModeNotesLinkResult](t, m.invoke(t, "generate_notes", retry, nil))
			if reused.ChatID != link.ChatID || reused.Created == nil || *reused.Created {
				t.Fatalf("retry of a running notes chat did not reuse the pending work: %+v", reused)
			}
			m.release()
			select {
			case req := <-runner.started:
				if req.ChatID != link.ChatID || req.Backend != tc.backend || req.Model != tc.wantModel || req.ReasoningEffort != "high" {
					t.Fatalf("notes worker did not inherit the originating turn: chat=%q backend=%q model=%q effort=%q", req.ChatID, req.Backend, req.Model, req.ReasoningEffort)
				}
				if !req.NotesOnly || !req.StageReadOnly || !req.ReapAfterTurn || req.MCP != nil || req.NativeSessionID != "" || req.WorkingDirectory == "" || req.WorkingDirectory == project.Path || len(req.WritableDirectories) != 0 {
					t.Fatal("notes worker inherited the parent chat's tools, session or project directory")
				}
				if tc.backend == chatmodel.BackendCodex && req.MeetingReceiver != "https://api.openai.com/v1" {
					t.Fatal("worker did not retain the confirmed Codex receiver")
				}
				if !strings.Contains(req.Prompt, meetingCodeModeTranscript) {
					t.Fatal("the isolated notes worker did not receive the transcript")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("approved notes worker did not run")
			}
			close(runner.release)
			if chat := waitChat(t, s, link.ChatID); chat.Status != chatmodel.StatusCompleted || chat.ProjectPlugin != meetingNotesPlugin {
				t.Fatalf("notes did not complete independently of the revoked parent grant: status=%s plugin=%s", chat.Status, chat.ProjectPlugin)
			}
			a.turns.Wait()
			if len(runner.started) != 0 {
				t.Fatal("denial or duplicate invocation started another notes worker")
			}

			reader := newMeetingCodeModeFixture(t, a, owner, project, tc.backend, tc.requested, tc.observed)
			successfulRetry := decodeMeetingCodeMode[meetingCodeModeNotesLinkResult](t, reader.invoke(t, "generate_notes", retry, nil))
			if successfulRetry.ChatID != link.ChatID || successfulRetry.Created == nil || *successfulRetry.Created {
				t.Fatalf("retry of completed notes did not reuse the result: %+v", successfulRetry)
			}
			status := decodeMeetingCodeMode[meetingCodeModeStatusResult](t, reader.invoke(t, "status", args, nil))
			if status.NotesStatus != string(chatmodel.StatusCompleted) || status.NotesChatID != link.ChatID || status.Notes != "" || len(status.TaskSuggestions) != 0 {
				t.Fatalf("status should show the owner's notes link but no results unless requested: %+v", status)
			}
			includeResults := map[string]any{"meeting_id": id, "include_results": true}
			assertReadable := func(m meetingCodeModeFixture) {
				t.Helper()
				got := decodeMeetingCodeMode[meetingCodeModeStatusResult](t, m.invoke(t, "status", includeResults, nil))
				if got.NotesChatID != link.ChatID || got.NotesStatus != string(chatmodel.StatusCompleted) || got.Notes != "The team agreed to review the milestone at 00:01." || len(got.TaskSuggestions) != 1 || got.TaskSuggestions[0].Title != "Review milestone" {
					t.Fatalf("readable native results are missing: %+v", got)
				}
			}
			assertReadable(reader)
			observer := newMeetingCodeModeFixture(t, a, member, project, tc.backend, tc.requested, tc.observed)
			private := observer.invoke(t, "status", includeResults, nil)
			redacted := decodeMeetingCodeMode[meetingCodeModeStatusResult](t, private)
			if redacted.Meeting.ID != id || strings.Contains(string(private.Result.Structured.Result), link.ChatID) || redacted.Notes != "" || len(redacted.TaskSuggestions) != 0 {
				t.Fatalf("meeting status leaked results from a private notes chat: %+v", redacted)
			}
			meetingCodeModeExec(t, s, `INSERT INTO chat_collaborators(session_id,user_id) VALUES(?,?)`, link.ChatID, member.ID)
			assertReadable(observer)
		})
	}
}

func TestMeetingCodeModeRejectsUnverifiedCodexReceiverWithoutApproval(t *testing.T) {
	localSessionHomes(t)
	s := testStore(t)
	owner := testUser(t, s, "meeting-unverified-receiver")
	project := testProject(t, s, owner)
	testAgent(t, s)
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	installMeetingCodeModeDialogueFixture(t, a)
	m := newMeetingCodeModeFixture(t, a, owner, project, chatmodel.BackendCodex, "test-model", "")
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", meetingCodeModeTranscript)
	meetingCodeModeExec(t, s, `UPDATE project_meetings SET duration_ms=60000,uploaded_ms=60000 WHERE id=?`, id)
	a.liveMu.Lock()
	turn := a.live[m.origin]
	turn.MeetingReceiver = ""
	a.live[m.origin] = turn
	a.liveMu.Unlock()
	for _, operation := range []struct {
		name string
		args map[string]any
	}{
		{"generate_notes", map[string]any{"meeting_id": id}},
		{"generate_dialogue", map[string]any{"meeting_id": id, "speaker_count": 2}},
	} {
		result := m.invoke(t, operation.name, operation.args, nil)
		if !result.Result.IsError || !strings.Contains(result.Result.Content[0].Text, "Generate from the meeting page") {
			t.Fatalf("%s did not safely decline an unverified receiver: %s", operation.name, result.Result.Content[0].Text)
		}
	}
	assertNoMeetingCodeModeJob(t, s, id)
}

func TestMeetingSubmissionRechecksSourceInsideTransaction(t *testing.T) {
	for _, change := range []struct{ name, query string }{
		{"lost chat access", `DELETE FROM chat_collaborators WHERE session_id=? AND user_id=?`},
		{"local chat not visible", `INSERT INTO local_sessions(session_id,directory,visible) VALUES(?,'/hidden',0)`},
		{"source stopped", `UPDATE sessions SET status='stopped' WHERE id=?`},
	} {
		t.Run(change.name, func(t *testing.T) {
			localSessionHomes(t)
			s := testStore(t)
			actor := testUser(t, s, "meeting-transaction-actor")
			other := testUser(t, s, "meeting-transaction-chat-owner")
			project := testProject(t, s, actor, other)
			a := NewApp(s, &fakeRunner{}, "", "")
			t.Cleanup(func() { _ = a.Close() })
			m := newMeetingCodeModeFixture(t, a, actor, project, chatmodel.BackendCodex, "test-model", "")
			if change.name == "lost chat access" {
				meetingCodeModeExec(t, s, `UPDATE sessions SET user_id=? WHERE id=?`, other.ID, m.origin)
				meetingCodeModeExec(t, s, `UPDATE projects SET shared_chats=0 WHERE id=?`, project.ID)
				meetingCodeModeExec(t, s, `INSERT INTO chat_collaborators(session_id,user_id) VALUES(?,?)`, m.origin, actor.ID)
			}
			a.agentMCP.mu.Lock()
			grant := *a.agentMCP.grants[tokenHash(m.config.Token)]
			a.agentMCP.mu.Unlock()
			selection, err := a.codeModeMeetingSelection(grant, project.ID)
			if err != nil {
				t.Fatal(err)
			}
			id := seedMeetingForNotes(t, s, actor.ID, project.ID, meetingComplete, "done", meetingCodeModeTranscript)
			approval := &meetingChatApproval{app: a, grant: grant, selection: selection}
			_, err = a.codeModeManagedMeeting(t.Context(), grant, project.ID, id, func(tx *sql.Tx, row meetingRow) error {
				approval.meeting = meetingCodeModeSummary(row)
				return approval.check(t.Context(), tx, project.ID, row)
			})
			if err != nil {
				t.Fatalf("fixture source is not allowed: %v", err)
			}
			args := []any{m.origin}
			if change.name == "lost chat access" {
				args = append(args, actor.ID)
			}
			meetingCodeModeExec(t, s, change.query, args...)
			if _, _, err := a.startMeetingNotes(t.Context(), actor.ID, project.ID, id, meetingNotesRequest{Backend: selection.backend, Options: &selection.options, approval: approval}); !errors.Is(err, errMeetingForbidden) {
				t.Fatalf("notes admitted with a stale source approval: %v", err)
			}
			if _, err := a.queueMeetingDialogue(t.Context(), actor.ID, project.ID, id, meetingDialogueRequest{Backend: selection.backend, SpeakerCount: 2, approval: approval}); !errors.Is(err, errMeetingForbidden) {
				t.Fatalf("dialogue admitted with a stale source approval: %v", err)
			}
			assertNoMeetingCodeModeJob(t, s, id)
		})
	}
}

func TestMeetingCodeModeNotesRetryRequiresCurrentLinkAndApproval(t *testing.T) {
	localSessionHomes(t)
	s := testStore(t)
	owner := testUser(t, s, "meeting-code-owner")
	project := testProject(t, s, owner)
	testAgent(t, s)
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", meetingCodeModeTranscript)
	runner := &meetingNotesRunner{started: make(chan agent.AgentRequest, 2), release: make(chan struct{}), runErr: errors.New("synthetic native failure")}
	close(runner.release)
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	m := newMeetingCodeModeFixture(t, a, owner, project, chatmodel.BackendCodex, "test-model", "")
	approve := func(chatmodel.ApprovalRequest) bool { return true }
	first := decodeMeetingCodeMode[meetingCodeModeNotesLinkResult](t, m.invoke(t, "generate_notes", map[string]string{"meeting_id": id}, approve))
	if chat := waitChat(t, s, first.ChatID); chat.Status != chatmodel.StatusFailed {
		t.Fatalf("fixture did not produce a failed notes attempt: %s", chat.Status)
	}
	if !m.invoke(t, "generate_notes", map[string]string{"meeting_id": id, "retry_chat_id": chatmodel.NewID()}, nil).Result.IsError {
		t.Fatal("retry accepted a chat other than the current failed attempt")
	}
	args := map[string]string{"meeting_id": id, "retry_chat_id": first.ChatID}
	assertCurrentLink := func() {
		t.Helper()
		var current string
		err := s.db.QueryRowContext(t.Context(), `SELECT notes_chat_id FROM project_meetings WHERE id=?`, id).Scan(&current)
		if err != nil || current != first.ChatID || len(runner.started) != 1 {
			t.Fatalf("retry replaced the failed link or launched another worker before approval: %q, %v", current, err)
		}
	}
	if !m.invoke(t, "generate_notes", args, func(chatmodel.ApprovalRequest) bool {
		assertCurrentLink()
		return false
	}).Result.IsError {
		t.Fatal("declined retry succeeded")
	}
	assertCurrentLink()
	retry := decodeMeetingCodeMode[meetingCodeModeNotesLinkResult](t, m.invoke(t, "generate_notes", args, func(chatmodel.ApprovalRequest) bool {
		assertCurrentLink()
		return true
	}))
	if retry.ChatID == "" || retry.ChatID == first.ChatID || retry.Created == nil || !*retry.Created {
		t.Fatalf("approved retry did not create a replacement attempt: %+v", retry)
	}
	if chat := waitChat(t, s, retry.ChatID); chat.Status != chatmodel.StatusFailed || len(runner.started) != 2 {
		t.Fatalf("approved retry did not launch exactly one additional worker: %s", chat.Status)
	}
	if !m.invoke(t, "generate_notes", args, nil).Result.IsError {
		t.Fatal("the previous attempt remained a valid retry target")
	}
}
