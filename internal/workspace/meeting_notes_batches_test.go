package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type longMeetingNotesRunner struct {
	meetingNotesRunner
	run func(context.Context, agent.AgentRequest, func(agent.AgentEvent) error) (agent.AgentResult, error)
}

func (r *longMeetingNotesRunner) Run(ctx context.Context, req agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	return r.run(ctx, req, emit)
}

func longMeetingNotesLines(n int) []string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %03d $draft @guest ", i) + strings.Repeat("界", 615)
	}
	return lines
}

func TestMeetingNotesLongRecording(t *testing.T) {
	for _, backend := range localAgentBackends {
		t.Run(string(backend), func(t *testing.T) {
			localSessionHomes(t)
			s := testStore(t)
			owner := testUser(t, s, "long-notes-owner")
			project := testProject(t, s, owner)
			lines := longMeetingNotesLines(70)
			input := meetingNotesTranscript
			id := ""
			if backend == chatmodel.BackendCodex {
				input = meetingNotesDialogue
				id = seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", "original transcript should remain private")
				if _, err := s.db.Exec(`INSERT INTO project_meeting_dialogue(meeting_id,status,speaker_count) VALUES(?,'complete',2);
					INSERT INTO project_meeting_dialogue_names(meeting_id,names) VALUES(?,'["Private display alias"]')`, id, id); err != nil {
					t.Fatal(err)
				}
				for i := len(lines) - 1; i >= 0; i-- {
					if _, err := s.db.Exec(`INSERT INTO project_meeting_dialogue_lines(meeting_id,idx,start_ms,end_ms,text,speaker,corrected_speaker) VALUES(?,?,?,?,?,1,2)`, id, len(lines)-i, (i+1)*1000, (i+1)*1000+500, lines[i]); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				id = seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", lines...)
			}
			if err := s.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true, Catalog: fixtureCatalog()}); err != nil {
				t.Fatal(err)
			}
			const final = `{"notes":"The early decision (00:01) was confirmed at 01:10.","task_suggestions":[{"title":"Review milestone","description":"Review it on Friday (01:10)."},{"title":"review  milestone","description":"Review it on Friday (01:10)."},{"title":"Publish minutes","description":"Publish the minutes (01:10)."}]}`
			var requests []agent.AgentRequest
			runner := &longMeetingNotesRunner{run: func(ctx context.Context, req agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
				requests = append(requests, req)
				if req.BeforeTranscript == nil {
					return agent.AgentResult{}, errors.New("missing authorization callback")
				}
				if err := req.BeforeTranscript(ctx); err != nil {
					return agent.AgentResult{}, err
				}
				if !req.EphemeralNotes {
					// Native history, rather than the live overlay or flat result, is
					// authoritative for the final answer.
					if err := emit(agent.AgentEvent{Type: "delta", Text: "Preparing synthesis."}); err != nil {
						return agent.AgentResult{}, err
					}
					result, err := writeMeetingNotesNativeResult(req, final, emit)
					result.Text = "Preparing synthesis." + final
					return result, err
				}
				if len(requests) == 1 {
					const progress = "Preparing the first summary."
					const final = `{"notes":"Early decision at 00:01.","task_suggestions":[{"title":"Review milestone","description":"Proposed at 00:01."}]}`
					for _, event := range []agent.AgentEvent{
						{Type: "delta", Text: progress, Part: &chatmodel.Part{ID: "commentary", Phase: "commentary"}},
						{Type: "delta", Text: final, Part: &chatmodel.Part{ID: "result"}},
						{Type: "message", Part: &chatmodel.Part{ID: "result", Phase: "final_answer"}},
					} {
						if err := emit(event); err != nil {
							return agent.AgentResult{}, err
						}
					}
					return agent.AgentResult{Text: progress + final}, nil
				}
				return agent.AgentResult{Text: `{"notes":"Confirmed at 01:10.","task_suggestions":[{"title":"Milestone review","description":"Agreed for Friday at 01:10."},{"title":"Publish minutes","description":"Agreed at 01:10."}]}`}, nil
			}}
			a := NewApp(s, runner, "", "")
			t.Cleanup(func() { _ = a.Close() })
			cookie, csrf := loginRequest(t, a, owner.Username)
			route := "/api/project-plugins/" + project.ID + "/meetings/" + id + "/notes"
			selection := fmt.Sprintf(`{"backend":%q,"model":"other-model","reasoning_effort":"high"}`, backend)
			link := decodeMeetingHTTP[meetingNotesLink](t, apiRequest(a, http.MethodPost, route, selection, cookie, csrf), http.StatusAccepted)
			a.turns.Wait()
			if len(requests) != 3 || len(s.Sessions()) != 1 || link.Input != input {
				t.Fatalf("got %d requests, %d chats, source %q", len(requests), len(s.Sessions()), link.Input)
			}
			seen := map[string]bool{}
			var all []meetingNotesSegment
			for i, req := range requests {
				if len(req.Prompt) > chatmodel.MaxMessageBytes || !req.NotesOnly || !req.StageReadOnly || !req.ReapAfterTurn || req.DialogueReview || req.Backend != backend || req.Model != "other-model" || req.ReasoningEffort != "high" || req.NativeSessionID != "" || req.NativeSessionPath != "" || req.MCP != nil || len(req.Files)+len(req.Attachments)+len(req.WritableDirectories) != 0 || seen[req.ChatID] {
					t.Fatalf("call %d exceeded its selection or isolation constraints", i)
				}
				seen[req.ChatID] = true
				if strings.Contains(req.Prompt, "Private display alias") || strings.Contains(req.Prompt, "original transcript should remain private") || strings.ContainsAny(req.Prompt, "$@") {
					t.Fatalf("call %d contains a display alias, unexpected source or unescaped mention", i)
				}
				if i == 2 {
					var merged struct{ Sections []meetingNotesSection }
					if err := json.Unmarshal([]byte(req.Prompt), &merged); err != nil || len(merged.Sections) != 2 || req.ChatID != link.ChatID || req.EphemeralNotes || req.BeforeTranscript == nil || merged.Sections[0].StartMs != 1000 || merged.Sections[1].EndMs != 70500 || !strings.Contains(merged.Sections[0].Notes, "00:01") || !strings.Contains(merged.Sections[1].Notes, "01:10") || len(merged.Sections[0].TaskSuggestions) != 1 || len(merged.Sections[1].TaskSuggestions) != 2 {
						t.Fatalf("missing evidence or final chat binding in synthesis: %+v, %v", merged, err)
					}
					continue
				}
				var fields map[string]json.RawMessage
				var segments []meetingNotesSegment
				if json.Unmarshal([]byte(req.Prompt), &fields) != nil || json.Unmarshal(fields[string(input)], &segments) != nil || len(segments) == 0 || !req.EphemeralNotes || req.ChatID == link.ChatID {
					t.Fatalf("call %d has the wrong evidence envelope or chat binding", i)
				}
				all = append(all, segments...)
			}
			if len(all) != len(lines) {
				t.Fatalf("sent %d of %d segments", len(all), len(lines))
			}
			speaker := "A <speaker>"
			if input == meetingNotesDialogue {
				speaker = "Speaker 2"
			}
			for i, segment := range all {
				if segment.StartMs != (i+1)*1000 || segment.EndMs != (i+1)*1000+500 || segment.Text != lines[i] || segment.Speaker != speaker {
					t.Fatalf("segment %d lost evidence, timing or speaker", i)
				}
			}
			reopened, err := OpenStore(s.Root())
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			fresh := NewApp(reopened, runner, "", "")
			defer fresh.Close()
			view := decodeMeetingHTTP[meetingNotesView](t, apiRequest(fresh, http.MethodGet, route, "", cookie, csrf), http.StatusOK)
			if !reflect.DeepEqual(view.meetingNotesLink, link) || view.Status != chatmodel.StatusCompleted || !strings.Contains(view.Notes, "01:10") || len(view.TaskSuggestions) != 2 || view.TaskSuggestions[1].Title != "Publish minutes" {
				t.Fatalf("unexpected merged review after reopen: %+v", view)
			}
			w := apiRequest(fresh, http.MethodGet, "/api/chats/"+link.ChatID, "", cookie, csrf)
			chat := decodeMeetingHTTP[chatmodel.Session](t, w, http.StatusOK)
			if len(chat.Turns) != 1 || !strings.Contains(w.Body.String(), "Publish minutes") {
				t.Fatalf("review chat did not retain the single final native turn")
			}
		})
	}
}

func TestMeetingNotesSectionStreamBudget(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		extra     agent.AgentEvent
		wantError bool
	}{
		{"mirrored text", agent.AgentEvent{}, false},
		{"large reasoning", agent.AgentEvent{Type: "part", Part: &chatmodel.Part{Kind: "thinking", Text: strings.Repeat("r", 50*1024)}}, true},
		{"large message metadata", agent.AgentEvent{Type: "message", Part: &chatmodel.Part{ID: "answer", Phase: strings.Repeat("p", 50*1024)}}, true},
		{"large retraction metadata", agent.AgentEvent{Type: "retract", RetractedIDs: []string{strings.Repeat("i", 50*1024)}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const final = `{"notes":"Finished","task_suggestions":[]}`
			progress := strings.Repeat("c", 80*1024)
			runner := &longMeetingNotesRunner{run: func(_ context.Context, _ agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
				for _, event := range []agent.AgentEvent{
					{Type: "delta", Text: progress, Part: &chatmodel.Part{ID: "discard", Text: progress}},
					{Type: "retract", RetractedIDs: []string{"discard"}},
					{Type: "delta", Text: "Earlier summary", Part: &chatmodel.Part{ID: "before-thought"}},
					{Type: "part", Part: &chatmodel.Part{Kind: "thinking", Text: "considering"}},
					tc.extra,
					{Type: "delta", Text: final, Part: &chatmodel.Part{ID: "answer", Text: final}},
				} {
					if err := emit(event); err != nil {
						return agent.AgentResult{}, err
					}
				}
				return agent.AgentResult{Text: progress + final}, nil
			}}
			a := &App{runner: runner}
			got, err := a.runMeetingNotesSection(t.Context(), agent.AgentRequest{})
			if tc.wantError {
				if !errors.Is(err, errMeetingNotesSection) {
					t.Fatalf("over-budget cumulative stream was accepted: got %d bytes, error %v", len(got), err)
				}
			} else if err != nil || got != final {
				t.Fatalf("mirrored text consumed the budget twice, or leaked discarded text: got %d bytes, error %v", len(got), err)
			}
		})
	}
}

func TestMeetingNotesLongBudget(t *testing.T) {
	localSessionHomes(t)
	s := testStore(t)
	owner := testUser(t, s, "long-notes-budget")
	project := testProject(t, s, owner)
	lines := make([]string, meetingNotesMaxBatches)
	for i := range lines {
		// Two lines cannot fit a section, but each line fits intact.
		lines[i] = strings.Repeat("界", chatmodel.MaxMessageBytes/4)
	}
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", lines...)
	if err := s.saveAgent(AgentInfo{Backend: chatmodel.BackendCodex, Enabled: true, Installed: true}); err != nil {
		t.Fatal(err)
	}
	// An escape-heavy compact reply that still fits after JSON escaping and
	// adding the timestamp fields to every section.
	notes := strings.Repeat("$@<&界\\\"\n", 118)
	reply, err := json.Marshal(struct {
		Notes string                  `json:"notes"`
		Tasks []meetingTaskSuggestion `json:"task_suggestions"`
	}{notes, []meetingTaskSuggestion{{Title: "Pay $5", Description: "Notify @oncall"}}})
	if err != nil {
		t.Fatal(err)
	}
	var synthesis string
	var sectionCalls int
	var sectionDeadline, finalDeadline time.Duration
	runner := &longMeetingNotesRunner{run: func(ctx context.Context, req agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
		if err := req.BeforeTranscript(ctx); err != nil {
			return agent.AgentResult{}, err
		}
		deadline, _ := ctx.Deadline()
		if req.EphemeralNotes {
			sectionCalls++
			sectionDeadline = time.Until(deadline)
			var budget int
			_, tail, _ := strings.Cut(req.SystemPrompt, "Keep the compact JSON within ")
			_, err := fmt.Sscanf(tail, "%d", &budget)
			if err != nil || !strings.Contains(tail, "count $, @") || len(meetingNotesMentionEscapes.Replace(string(reply))) > budget {
				return agent.AgentResult{}, fmt.Errorf("fixture reply does not fit the advertised encoded budget")
			}
			return agent.AgentResult{Text: string(reply)}, nil
		}
		finalDeadline = time.Until(deadline)
		synthesis = req.Prompt
		return writeMeetingNotesNativeResult(req, fixtureMeetingNotesReply, emit)
	}}
	a := NewApp(s, runner, "", "")
	defer a.Close()
	link, _, err := a.startMeetingNotes(t.Context(), owner.ID, project.ID, id, meetingNotesRequest{Backend: chatmodel.BackendCodex})
	if err != nil {
		t.Fatal(err)
	}
	a.turns.Wait()
	if sectionCalls != meetingNotesMaxBatches || sectionDeadline <= 3*time.Minute || sectionDeadline > meetingNotesBatchTimeout || finalDeadline < meetingNotesMaxBatches*meetingNotesBatchTimeout || finalDeadline > meetingNotesLongTimeout(meetingNotesMaxBatches) {
		t.Fatalf("sections=%d, per-section time=%v, remaining final time=%v", sectionCalls, sectionDeadline, finalDeadline)
	}
	var merged struct{ Sections []meetingNotesSection }
	if len(synthesis) > chatmodel.MaxMessageBytes || strings.ContainsAny(synthesis, "$@<>&") || json.Unmarshal([]byte(synthesis), &merged) != nil || len(merged.Sections) != meetingNotesMaxBatches {
		t.Fatalf("synthesis did not fit the byte budget with valid escaped JSON: %d bytes, %d sections", len(synthesis), len(merged.Sections))
	}
	for _, section := range merged.Sections {
		if section.Notes != strings.TrimSpace(notes) || len(section.TaskSuggestions) != 1 || section.TaskSuggestions[0].Description != "Notify @oncall" {
			t.Fatal("synthesis did not preserve section contents through escaping")
		}
	}
	if chat, ok := s.getSession(link.ChatID); !ok || chat.Status != chatmodel.StatusCompleted {
		t.Fatalf("max-batch synthesis did not complete: %v, %q", ok, chat.Status)
	}
}

func TestMeetingNotesLongEvidenceCap(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	owner := testUser(t, s, "long-notes-cap")
	project := testProject(t, s, owner)
	lines := make([]string, meetingNotesMaxBatches+1)
	line := strings.Repeat("界", chatmodel.MaxMessageBytes/4)
	for i := range lines {
		lines[i] = line
	}
	id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", lines...)
	a := NewApp(s, &meetingNotesRunner{}, "", "")
	defer a.Close()
	if _, _, err := a.startMeetingNotes(t.Context(), owner.ID, project.ID, id, meetingNotesRequest{Backend: chatmodel.BackendCodex}); !errors.Is(err, errMeetingNotesTooLong) || len(s.Sessions()) != 0 {
		t.Fatalf("over-limit input was admitted: %v", err)
	}
}

func TestMeetingNotesLongFailureStopAndRetry(t *testing.T) {
	for _, mode := range []string{"revoked", "revoked at synthesis", "invalid section", "oversized section", "invalid synthesis", "stopped"} {
		t.Run(mode, func(t *testing.T) {
			localSessionHomes(t)
			s := testStore(t)
			owner := testUser(t, s, "long-notes-retry")
			project := testProject(t, s, owner)
			id := seedMeetingForNotes(t, s, owner.ID, project.ID, meetingComplete, "done", longMeetingNotesLines(70)...)
			for _, backend := range localAgentBackends {
				if err := s.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true, Catalog: fixtureCatalog()}); err != nil {
					t.Fatal(err)
				}
			}
			started := make(chan struct{})
			release := make(chan struct{})
			count := 0
			var authorization error
			synthesisInputs := 0
			runner := &longMeetingNotesRunner{run: func(ctx context.Context, req agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
				count++
				first := req.Backend == chatmodel.BackendCodex
				position := 2
				if mode == "revoked at synthesis" {
					position = 3
				}
				if first && count == position {
					close(started)
					select {
					case <-ctx.Done():
						return agent.AgentResult{}, ctx.Err()
					case <-release:
					}
				}
				if req.BeforeTranscript == nil {
					return agent.AgentResult{}, errors.New("missing authorization callback")
				}
				if err := req.BeforeTranscript(ctx); err != nil {
					authorization = err
					return agent.AgentResult{}, err
				}
				if !req.EphemeralNotes {
					synthesisInputs++
					if first && mode == "invalid synthesis" {
						// A valid-looking live answer must not hide an invalid native
						// final answer (as selected from the native answer phases).
						if err := emit(agent.AgentEvent{Type: "delta", Text: fixtureMeetingNotesReply, Part: &chatmodel.Part{ID: "final", Phase: "final_answer"}}); err != nil {
							return agent.AgentResult{}, err
						}
						result, err := writeMeetingNotesNativeResult(req, `{"notes":"Missing description","task_suggestions":[{"title":"Follow up","description":null}]}`, emit)
						result.Text = fixtureMeetingNotesReply
						return result, err
					}
					return writeMeetingNotesNativeResult(req, fixtureMeetingNotesReply, emit)
				}
				if first && count == 2 {
					switch mode {
					case "invalid section":
						return agent.AgentResult{Text: `{"notes":"Incomplete","task_suggestions":[{"title":" ","description":"Bad draft"}]}`}, nil
					case "oversized section":
						return agent.AgentResult{Text: strings.Repeat("x", meetingNotesMaxSectionBytes+1)}, nil
					}
				}
				return agent.AgentResult{Text: fixtureMeetingNotesReply}, nil
			}}
			a := NewApp(s, runner, "", "")
			t.Cleanup(func() { _ = a.Close() })
			cookie, csrf := loginRequest(t, a, owner.Username)
			route := "/api/project-plugins/" + project.ID + "/meetings/" + id + "/notes"
			post := func(body string, status int) meetingNotesLink {
				t.Helper()
				return decodeMeetingHTTP[meetingNotesLink](t, apiRequest(a, http.MethodPost, route, body, cookie, csrf), status)
			}
			notifications := s.notifications.subscribe("", false)
			defer notifications.Close()
			first := post(`{"backend":"codex"}`, http.StatusAccepted)
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("second section did not start")
			}
			running := decodeMeetingHTTP[meetingNotesView](t, apiRequest(a, http.MethodGet, route, "", cookie, csrf), http.StatusOK)
			if running.Status != chatmodel.StatusRunning || running.Notes != "" || len(running.TaskSuggestions) != 0 {
				t.Fatalf("partial work became visible: %+v", running)
			}
			if duplicate := post(`{"backend":"codex"}`, http.StatusOK); !reflect.DeepEqual(duplicate, first) {
				t.Fatal("duplicate created another attempt")
			}
			want := chatmodel.StatusFailed
			switch mode {
			case "revoked", "revoked at synthesis":
				if _, err := s.db.Exec(`UPDATE users SET disabled=1 WHERE id=?`, owner.ID); err != nil {
					t.Fatal(err)
				}
			case "stopped":
				want = chatmodel.StatusStopped
				turn, ok := s.runtimeTurn(first.ChatID)
				if !ok {
					t.Fatal("visible notes turn missing")
				}
				stop := "/api/chats/" + first.ChatID + "/stop"
				expectMeetingHTTP(t, apiRequest(a, http.MethodPost, stop, fmt.Sprintf(`{"turn_id":%q}`, turn.ID), cookie, csrf), http.StatusOK)
			}
			close(release)
			a.turns.Wait()
			if mode == "revoked" || mode == "revoked at synthesis" {
				if !errors.Is(authorization, errMeetingForbidden) {
					t.Fatalf("authorization recheck returned %v", authorization)
				}
				if _, err := s.db.Exec(`UPDATE users SET disabled=0 WHERE id=?`, owner.ID); err != nil {
					t.Fatal(err)
				}
			}
			wantCount, wantInputs := 2, 0
			if mode == "revoked at synthesis" || mode == "invalid synthesis" {
				wantCount = 3
			}
			if mode == "invalid synthesis" {
				wantInputs = 1
				chat := decodeMeetingHTTP[chatmodel.Session](t, apiRequest(a, http.MethodGet, "/api/chats/"+first.ChatID, "", cookie, csrf), http.StatusOK)
				if chat.Status != want || len(chat.Turns) != 1 || chat.Turns[0].Status != want {
					t.Fatalf("chat status=%q, turns=%d", chat.Status, len(chat.Turns))
				}
				select {
				case event := <-notifications.Events():
					if event.job.chatID != first.ChatID || event.job.kind != "failed" {
						t.Fatalf("wrong notification for invalid synthesis: %+v", event.job)
					}
				default:
					t.Fatal("missing failure notification")
				}
			}
			view := decodeMeetingHTTP[meetingNotesView](t, apiRequest(a, http.MethodGet, route, "", cookie, csrf), http.StatusOK)
			if count != wantCount || synthesisInputs != wantInputs || len(s.Sessions()) != 1 || view.Status != want || view.Notes != "" || len(view.TaskSuggestions) != 0 {
				t.Fatalf("unfinished attempt sent unexpected synthesis or became reviewable: count=%d, inputs=%d, view=%+v", count, synthesisInputs, view)
			}
			retry := post(fmt.Sprintf(`{"backend":"claude","retry_chat_id":%q}`, first.ChatID), http.StatusAccepted)
			a.turns.Wait()
			view = decodeMeetingHTTP[meetingNotesView](t, apiRequest(a, http.MethodGet, route, "", cookie, csrf), http.StatusOK)
			if count != wantCount+3 || synthesisInputs != wantInputs+1 || len(s.Sessions()) != 2 || retry.ChatID == first.ChatID || !reflect.DeepEqual(view.meetingNotesLink, retry) || view.Status != chatmodel.StatusCompleted || len(view.TaskSuggestions) != 1 {
				t.Fatalf("retry did not regenerate both sections and publish one result: count=%d, view=%+v", count, view)
			}
		})
	}
}
