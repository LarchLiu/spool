package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"spool/internal/agent"
	"spool/internal/kanban"
	chatmodel "spool/internal/model"
)

func TestKanbanChatReferencesInjectContextAndAggregate(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "claude"))
	s := testStore(t)
	owner, viewer := testUser(t, s, "kanban-owner"), testUser(t, s, "kanban-viewer")
	p := testProject(t, s, owner, viewer)
	p.SharedChats = true
	p.MemberOwnAccess = map[string]string{viewer.ID: "read-only"}
	p.MemberAccess = map[string]string{viewer.ID: "read-only"}
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	testAgent(t, s)
	runner := &historyRunner{}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	board := a.kanbanStore()
	first, err := board.SaveThread(owner.ID, p.ID, kanban.Thread{Title: "Fix login", Description: "Preserve session", Acceptance: "Reload succeeds", Status: "ready"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := board.SaveThread(owner.ID, p.ID, kanban.Thread{Title: "Add tests", Status: "draft"})
	if err != nil {
		t.Fatal(err)
	}
	cookie, csrf := loginRequest(t, a, owner.Username)
	base := "/api/project-plugins/" + p.ID + "/kanban/items/" + first.ID + "/chats"
	response := apiRequest(a, "POST", base, `{"backend":"codex"}`, cookie, csrf)
	var linked chatmodel.Session
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &linked) != nil || !slices.Equal(linked.KanbanThreadIDs, []string{first.ID}) || linked.ProjectPlugin != "" || linked.AutomationChat {
		t.Fatalf("create: %d %s", response.Code, response.Body.String())
	}
	// The initial thread context is present even when the user doesn't type #1.
	response = apiRequest(a, "POST", "/api/chats/"+linked.ID+"/messages", `{"message":"Implement this","permission_mode":"ask"}`, cookie, csrf)
	if response.Code != 202 {
		t.Fatalf("send linked: %d %s", response.Code, response.Body.String())
	}
	a.turns.Wait()
	normal, err := s.CreateChat(owner.ID, p.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	for index, message := range []string{"解决#1，参考 #2 和 #1。", "Continue"} {
		selection := []string(nil)
		if index == 0 {
			selection = []string{first.ID, second.ID}
		}
		input, _ := json.Marshal(map[string]any{"message": message, "kanban_item_ids": selection})
		response = apiRequest(a, "POST", "/api/chats/"+normal.ID+"/messages", string(input), cookie, csrf)
		if response.Code != 202 {
			t.Fatalf("send: %d %s", response.Code, response.Body.String())
		}
		a.turns.Wait()
	}
	runner.mu.Lock()
	requests := append([]agent.AgentRequest(nil), runner.requests...)
	runner.mu.Unlock()
	if len(requests) != 3 {
		t.Fatalf("requests: %d", len(requests))
	}
	for i, request := range requests {
		for _, value := range []string{first.ID, "Fix login", "Preserve session", "Reload succeeds"} {
			if !strings.Contains(request.SystemPrompt, value) {
				t.Errorf("request %d missing %q: %s", i, value, request.SystemPrompt)
			}
		}
		if i > 0 && !strings.Contains(request.SystemPrompt, "Add tests") {
			t.Errorf("request %d missing second item", i)
		}
	}
	if requests[0].Prompt != "Implement this" || requests[1].Prompt != "解决#1，参考 #2 和 #1。" || requests[0].PermissionMode != "ask" {
		t.Fatalf("ordinary prompt/permissions changed: %+v", requests)
	}
	loaded, ok := s.getSession(normal.ID)
	if !ok || len(loaded.KanbanThreadIDs) != 2 || !slices.Contains(loaded.KanbanThreadIDs, second.ID) {
		t.Fatalf("metadata: %+v", loaded)
	}
	response = apiRequest(a, "GET", base, "", cookie, csrf)
	var chats kanban.Page[chatmodel.Session]
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &chats) != nil || len(chats.Items) != 2 {
		t.Fatalf("related chats: %d %s", response.Code, response.Body.String())
	}
	fork, err := s.createFork(context.Background(), normal.ID, chatmodel.BackendClaude, chatmodel.CodexOptions{}, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	fork, ok = s.getSession(fork.ID)
	if !ok || len(fork.KanbanThreadIDs) != 2 {
		t.Fatalf("fork lost associations: %+v", fork)
	}
	viewerCookie, viewerCSRF := loginRequest(t, a, viewer.Username)
	if response = apiRequest(a, "POST", base, `{}`, viewerCookie, viewerCSRF); response.Code != http.StatusForbidden {
		t.Fatalf("readonly create: %d %s", response.Code, response.Body.String())
	}
	if response = apiRequest(a, "GET", base, "", viewerCookie, viewerCSRF); response.Code != 200 {
		t.Fatalf("readonly view: %d %s", response.Code, response.Body.String())
	}
	outsider := testUser(t, s, "kanban-outsider")
	outsiderCookie, outsiderCSRF := loginRequest(t, a, outsider.Username)
	response = apiRequest(a, "GET", base, "", outsiderCookie, outsiderCSRF)
	if response.Code != 404 {
		t.Fatalf("nonmember chats leaked: %d %s", response.Code, response.Body.String())
	}

}

func TestKanbanContextBoundsEncodedPreviewsAndKeepsEveryCard(t *testing.T) {
	t.Parallel()
	items := make([]kanban.Thread, maxChatKanbanThreads)
	for i := range items {
		items[i] = kanban.Thread{ID: chatmodel.NewID(), Number: i + 1, Title: strings.Repeat("<", 640),
			Description: strings.Repeat("界\x00&", 6500), Acceptance: strings.Repeat("🙂<", 6500), Status: "ready", Priority: "P2"}
	}
	prompt := kanbanContext(items)
	if len(prompt) > kanbanContextBudget || !utf8.ValidString(prompt) || !strings.Contains(prompt, "kanban.read") {
		t.Fatalf("invalid or oversized prompt: %d bytes", len(prompt))
	}
	lines := strings.Split(strings.TrimSuffix(prompt, "\n"), "\n")
	if len(lines) != len(items)+1 {
		t.Fatalf("some item references were dropped: got %d lines", len(lines))
	}
	for i, line := range lines[1:] {
		var preview kanbanPromptThread
		if err := json.Unmarshal([]byte(line), &preview); err != nil {
			t.Fatal(err)
		}
		thread := items[i]
		if preview.ID != thread.ID || preview.Number != thread.Number || preview.Status != thread.Status || preview.Priority != thread.Priority {
			t.Fatalf("incorrect reference: %+v", preview)
		}
		if !preview.TitleTruncated || !preview.DescriptionTruncated || !preview.AcceptanceTruncated ||
			preview.Title == "" || preview.Description == "" || preview.Acceptance == "" ||
			!strings.HasPrefix(thread.Title, preview.Title) || !strings.HasPrefix(thread.Description, preview.Description) || !strings.HasPrefix(thread.Acceptance, preview.Acceptance) {
			t.Fatalf("invalid preview: %+v", preview)
		}
	}
}

func TestKanbanReferencesRejectUnavailableWithoutStartingTurn(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	owner := testUser(t, s, "kanban-invalid")
	p := testProject(t, s, owner)
	a := NewApp(s, &fakeRunner{text: "Unexpected"}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	testAgent(t, s)
	thread, err := a.kanbanStore().SaveThread(owner.ID, p.ID, kanban.Thread{Title: "Deleted"})
	if err != nil {
		t.Fatal(err)
	}
	thread.Deleted = true
	if _, err := a.kanbanStore().SaveThread(owner.ID, p.ID, thread); err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateChat(owner.ID, p.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	cookie, csrf := loginRequest(t, a, owner.Username)
	for _, id := range []string{thread.ID, "missing-item"} {
		body, _ := json.Marshal(map[string]any{"message": "Use #1", "kanban_item_ids": []string{id}})
		response := apiRequest(a, "POST", "/api/chats/"+chat.ID+"/messages", string(body), cookie, csrf)
		if response.Code != 422 {
			t.Fatalf("invalid reference: %d %s", response.Code, response.Body.String())
		}
	}
	saved, _ := s.Get(chat.ID)
	if len(saved.Turns) != 0 || len(saved.KanbanThreadIDs) != 0 || saved.Status != chatmodel.StatusReady {
		t.Fatalf("invalid reference mutated chat: %+v", saved)
	}
	other := testProject(t, s, owner)
	if _, err := s.CreateKanbanChat(owner.ID, other.ID, chatmodel.BackendCodex, thread.ID); err == nil {
		t.Fatal("cross-project item accepted")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(s.Root())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	var number int
	if err := reopened.db.QueryRow(`SELECT number FROM kanban_item_numbers WHERE project_id=? AND item_id=?`, p.ID, thread.ID).Scan(&number); err != nil || number != 1 {
		t.Fatalf("number after reopen: %d %v", number, err)
	}
}

func TestKanbanActiveNavigationFilters(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	owner := testUser(t, s, "kanban-active")
	p := testProject(t, s, owner)
	a := NewApp(s, &fakeRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	board := a.kanbanStore()
	for _, status := range []string{"draft", "ready", "running", "review", "done", "canceled", "archived", "deleted"} {
		thread, err := board.SaveThread(owner.ID, p.ID, kanban.Thread{Title: status})
		if err != nil {
			t.Fatal(err)
		}
		if status == "archived" {
			thread.Archived = true
		} else if status == "deleted" {
			thread.Deleted = true
		} else {
			thread.Status = status
		}
		if _, err = board.SaveThread(owner.ID, p.ID, thread); err != nil {
			t.Fatal(err)
		}
	}
	cookie, csrf := loginRequest(t, a, owner.Username)
	response := apiRequest(a, "GET", "/api/project-plugins/"+p.ID+"/kanban?active=true", "", cookie, csrf)
	var result kanban.Board
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil || len(result.Items) != 4 {
		t.Fatalf("active: %d %s", response.Code, response.Body.String())
	}
	for _, thread := range result.Items {
		if thread.Number < 1 || thread.Number > 4 {
			t.Fatalf("inactive item: %+v", thread)
		}
	}
}

func TestKanbanSteeringPreservesUserMessageAndAssociations(t *testing.T) {
	t.Parallel()
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude} {
		t.Run(string(backend), func(t *testing.T) {
			f := newQueueFixture(t, backend)
			thread, err := f.app.kanbanStore().SaveThread(f.chat.UserID, f.chat.ProjectID, kanban.Thread{Title: "Steered requirement", Description: "Latest item context", Acceptance: "Verified"})
			if err != nil {
				t.Fatal(err)
			}
			f.run(t, "steer-wait")
			f.post(t, "messages", map[string]any{"message": "Please use #1", "delivery": "steer", "kanban_item_ids": []string{thread.ID}}, 202)
			done := f.settled(t, 1)
			if !slices.Contains(messageTexts(done), "user:Please use #1") {
				t.Fatalf("original steer changed: %q", messageTexts(done))
			}
			for _, part := range done.Transcript.Parts {
				if part.Role == "user" && strings.Contains(part.Text, "reference data") {
					t.Fatal("injected context leaked into the displayed user message")
				}
			}
			session, _ := f.store.getSession(f.chat.ID)
			if !slices.Contains(session.KanbanThreadIDs, thread.ID) {
				t.Fatalf("consumed steer lost link: %+v", session.KanbanThreadIDs)
			}
			found := false
			for _, entry := range fixtureLog(t, f.request) {
				if entry["method"] == "steer" || entry["method"] == "user" {
					body, _ := json.Marshal(entry)
					if strings.Contains(string(body), "Latest item context") {
						found = true
					}
				}
			}
			if !found {
				t.Fatal("provider did not receive reference context")
			}
		})
	}
}

func TestKanbanSteeringHistoryUsesConsumedNativeIdentity(t *testing.T) {
	for _, kind := range []string{"claude", "codex client", "codex native alias", "codex legacy", "codex ID-less"} {
		t.Run(kind, func(t *testing.T) {
			backend := chatmodel.BackendCodex
			if kind == "claude" {
				backend = chatmodel.BackendClaude
			}
			s := testStore(t)
			user := testUser(t, s, "kanban-steer-history")
			project := testProject(t, s, user)
			chat, err := s.CreateChat(user.ID, project.ID, backend)
			if err != nil {
				t.Fatal(err)
			}
			const prefix, body = "Injected Kanban context #1\n\nUser message:\n", "please check #1"
			const nativeTurn, consumedID, pendingID = "parent-input", "steer-uuid", "pending-uuid"
			raw := prefix + body
			turn, err := s.BeginTurn(chat.ID, raw)
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{consumedID, pendingID} {
				parts := []chatmodel.Part{{Role: "user", Kind: "text", Text: body, InputID: id}}
				if err := s.recordInputActor(chat.ID, turn.ID, id, user.ID, parts); err != nil {
					t.Fatal(err)
				}
				tx, err := s.db.Begin()
				if err != nil {
					t.Fatal(err)
				}
				if err := recordKanbanSteeringContext(tx, chat.ID, id, prefix); err != nil {
					tx.Rollback()
					t.Fatal(err)
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
			}
			nativeInput := ""
			if kind == "codex native alias" {
				nativeInput = "provider-item"
			}
			if err := s.settleInputActor(chat.ID, consumedID, nativeInput, true, 1); err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.Exec(`UPDATE turn_actors SET native_turn_id=? WHERE session_id=? AND turn_id=?`, nativeTurn, chat.ID, turn.ID); err != nil {
				t.Fatal(err)
			}

			// Use a native file rather than a live-turn projection: all three
			// inputs are byte-identical in the provider history.
			path := filepath.Join(t.TempDir(), "native.jsonl")
			file, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			enc := json.NewEncoder(file)
			write := func(record map[string]any) {
				t.Helper()
				if err := enc.Encode(record); err != nil {
					t.Fatal(err)
				}
			}
			codexEvent := func(payload map[string]any) { write(map[string]any{"type": "event_msg", "payload": payload}) }
			if backend == chatmodel.BackendCodex {
				codexEvent(map[string]any{"type": "task_started", "turn_id": nativeTurn})
			}
			for _, id := range []string{nativeTurn, consumedID, pendingID} {
				if backend == chatmodel.BackendClaude {
					write(map[string]any{"type": "user", "uuid": id, "promptId": "prompt-" + id, "message": map[string]any{"role": "user", "content": raw}})
					continue
				}
				write(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": raw}}}})
				if kind == "codex ID-less" {
					continue
				}
				if kind == "codex legacy" {
					codexEvent(map[string]any{"type": "user_message", "message": raw, "client_id": id})
					continue
				}
				thread := map[string]any{"type": "UserMessage", "id": "native-" + id, "client_id": id, "content": []any{map[string]any{"type": "text", "text": raw}}}
				if id == consumedID && nativeInput != "" {
					delete(thread, "client_id")
					thread["id"] = nativeInput
				}
				codexEvent(map[string]any{"type": "item_completed", "item": thread})
			}
			if backend == chatmodel.BackendCodex {
				codexEvent(map[string]any{"type": "task_complete", "turn_id": nativeTurn})
			}
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
			t.Setenv("CODEX_HOME", t.TempDir())
			t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
			chat.NativeSessionID = chatmodel.NewID()
			if err := s.SetNativeSessionPath(chat.ID, chat.NativeSessionID, path); err != nil {
				t.Fatal(err)
			}
			chat.NativeSessionPath = path
			snapshot, err := s.readNativeHistory(t.Context(), chat, false)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.attributeTurns(&snapshot); err != nil {
				t.Fatal(err)
			}
			want := []string{"user:" + raw, "user:" + body, "user:" + raw}
			if kind == "codex ID-less" {
				want[1] = "user:" + raw
			}
			var got []string
			for _, part := range snapshot.Transcript.Parts {
				if part.Role == "user" && part.Kind == "text" {
					got = append(got, "user:"+part.Text)
				}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("native display = %q; want %q", got, want)
			}
			var combined strings.Builder
			for _, historyTurn := range snapshot.Turns {
				combined.WriteString(historyTurn.Prompt)
			}
			if wantPrompt := raw + strings.TrimPrefix(want[1], "user:") + raw; combined.String() != wantPrompt {
				t.Fatalf("turn prompts = %q; want %q", combined.String(), wantPrompt)
			}
		})
	}
}

func TestKanbanReferenceLimitRollsBackAllNewLinks(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	owner := testUser(t, s, "kanban-limit")
	p := testProject(t, s, owner)
	board := &kanban.Store{DB: s.db, Access: s}
	var ids []string
	for range maxChatKanbanThreads + 1 {
		thread, err := board.SaveThread(owner.ID, p.ID, kanban.Thread{Title: "Requirement"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, thread.ID)
	}
	chat, err := s.CreateChat(owner.ID, p.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err = linkKanbanThreads(t.Context(), tx, p.ID, chat.ID, ids[:maxChatKanbanThreads]); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = s.validateKanbanReferences(t.Context(), p.ID, chat.ID, []string{ids[20]}); err == nil {
		t.Fatal("cumulative limit accepted")
	}
	saved, _ := s.getSession(chat.ID)
	if len(saved.KanbanThreadIDs) != maxChatKanbanThreads {
		t.Fatalf("failed validation changed links: %v", saved.KanbanThreadIDs)
	}
}
