package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// Replace only the native transport. Wiki admission, actor recording,
// consumption, full history replacement and HTTP presentation remain real.
type dshWikiHistoryRunner struct {
	*dshWorkflowTestRunner
	started  chan agent.AgentRequest
	steers   chan agent.SteerRequest
	consumed chan struct{}
	finish   chan struct{}
}

func (r *dshWikiHistoryRunner) Run(ctx context.Context, q agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if err := q.BeforeTranscript(ctx); err != nil {
		return agent.AgentResult{}, err
	}
	const session, turn, native = "wiki:history/session", "wiki:history/turn", "wiki:history/root-input"
	r.dshMu.Lock()
	r.state = &chatmodel.AgentState{Status: "ready", Connected: true, NativeSessionID: session}
	r.history = agent.DSHHistory{SessionID: session, WorkingDirectory: q.WorkingDirectory, Status: "available", Version: "4:3:projection:4",
		Parts: []chatmodel.Part{
			{ID: "root", Role: "user", Kind: "text", Text: q.Prompt, InputID: native, NativeInputID: native, ClientMessageID: "spool-" + q.TurnID, NativeTurnID: turn},
			{ID: "answer", Role: "assistant", Kind: "text", Text: "Snapshot answer", NativeTurnID: turn},
		},
		Turns: []chatmodel.Turn{{ID: turn, NativeTurnID: turn, NativePromptID: native, Status: chatmodel.StatusRunning, PartStart: 0, InputEnd: 1, PartEnd: 2}},
	}
	r.dshMu.Unlock()
	emitHistory := func() error {
		history, err := r.DSHHistory(ctx, session)
		if err != nil {
			return err
		}
		return emit(agent.AgentEvent{Type: "history", TurnID: turn, History: &history})
	}
	for _, event := range []agent.AgentEvent{{Type: "session", SessionID: session, WorkingDirectory: q.WorkingDirectory}, {Type: "turn", TurnID: turn}} {
		if err := emit(event); err != nil {
			return agent.AgentResult{}, err
		}
	}
	if err := emitHistory(); err != nil {
		return agent.AgentResult{}, err
	}
	r.started <- q
	for {
		select {
		case steer := <-r.steers:
			nativeID := "wiki:history/steer-input"
			part := chatmodel.Part{ID: "steer", Role: "user", Kind: "text", Text: steer.Prompt, InputID: steer.ID, NativeInputID: nativeID, ClientMessageID: "spool-steer-" + steer.ID, NativeTurnID: turn}
			r.dshMu.Lock()
			r.history.Parts = append(r.history.Parts, part)
			r.history.Turns[0].PartEnd = len(r.history.Parts)
			r.history.Version = "4:4:projection:4"
			r.dshMu.Unlock()
			// The native consumed event carries its item ID, independently of
			// the application request ID used in the durable history echo.
			part.InputID = nativeID
			if err := emit(agent.AgentEvent{Type: "steered", SteerID: steer.ID, Part: &part}); err != nil {
				return agent.AgentResult{}, err
			}
			if err := emitHistory(); err != nil {
				return agent.AgentResult{}, err
			}
			r.consumed <- struct{}{}
		case <-r.finish:
			r.dshMu.Lock()
			r.history.Turns[0].Status = chatmodel.StatusCompleted
			r.history.Version = "4:5:projection:4"
			r.dshMu.Unlock()
			if err := emitHistory(); err != nil {
				return agent.AgentResult{}, err
			}
			return agent.AgentResult{SessionID: session, TurnID: turn, NativeTurnIDs: []string{turn}, Text: "Snapshot answer"}, nil
		case <-ctx.Done():
			return agent.AgentResult{SessionID: session, TurnID: turn}, ctx.Err()
		}
	}
}

func (r *dshWikiHistoryRunner) Steer(ctx context.Context, q agent.SteerRequest) error {
	if err := q.BeforeSend(ctx); err != nil {
		return err
	}
	select {
	case r.steers <- q:
		return agent.ErrSteerPending
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestDSHWikiHistoryHTTPRestoresRootAndConsumedSteer(t *testing.T) {
	s := testStore(t)
	ordinary := dshWorkspaceChat(t, s)
	project, err := s.Project(ordinary.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(project.Path, "docs", "business-wiki")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "index.md"), []byte("# Facts\n\nPRIVATE-SNAPSHOT-REFERENCE"), 0600); err != nil {
		t.Fatal(err)
	}
	r := &dshWikiHistoryRunner{dshWorkflowTestRunner: newDSHWorkflowTestRunner(""), started: make(chan agent.AgentRequest, 1), steers: make(chan agent.SteerRequest, 1), consumed: make(chan struct{}, 1), finish: make(chan struct{})}
	a := NewApp(s, r, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, "dsh-owner")
	base := "/api/project-plugins/" + project.ID + "/wiki/conversations"
	created := dshWorkflowAPIRequest(a, http.MethodPost, base, `{"backend":"deepseek-harness"}`, cookie, csrf)
	var chat chatmodel.Session
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &chat) != nil {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	// A question may itself be JSON. Restore exactly once, without interpreting
	// the user's own question as another trusted snapshot envelope.
	questions := []string{`{"question":"keep literal JSON","snapshot":{}}`, "/wiki update is still question data"}
	post := func(question, delivery string) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"question": question, "document": "index.md", "delivery": delivery, "client_message_id": "wiki-" + delivery})
		response := dshWorkflowAPIRequest(a, http.MethodPost, base+"/"+chat.ID+"/messages", string(body), cookie, csrf)
		if response.Code != http.StatusAccepted {
			t.Fatalf("post %q: %d %s", delivery, response.Code, response.Body)
		}
	}
	post(questions[0], "")
	waitCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case <-r.started:
	case <-waitCtx.Done():
		t.Fatal(waitCtx.Err())
	}
	post(questions[1], "steer")
	select {
	case <-r.consumed:
	case <-waitCtx.Done():
		t.Fatal(waitCtx.Err())
	}
	assertHistory := func() {
		t.Helper()
		response := dshWorkflowAPIRequest(a, http.MethodGet, base+"/"+chat.ID+"/history", "", cookie, csrf)
		if response.Code != http.StatusOK {
			t.Fatalf("history: %d %s", response.Code, response.Body)
		}
		if strings.Contains(response.Body.String(), "PRIVATE-SNAPSHOT-REFERENCE") {
			t.Fatalf("snapshot leaked into the reader history: %s", response.Body)
		}
		loaded, ok := s.Get(chat.ID)
		if !ok || len(loaded.Turns) != 1 {
			t.Fatalf("native history unavailable: %+v", loaded)
		}
		var users []chatmodel.Part
		for _, part := range loaded.Transcript.Parts {
			if part.Role == "user" {
				users = append(users, part)
			}
		}
		if len(users) != 2 || users[0].Text != questions[0] || users[1].Text != questions[1] || users[1].ClientMessageID != "wiki-steer" || users[1].UserID != chat.UserID {
			t.Fatalf("original questions or consumed actor lost: %+v", users)
		}
		if loaded.Turns[0].Prompt != strings.Join(questions, "") {
			t.Fatalf("turn prompt retained the snapshot: %q", loaded.Turns[0].Prompt)
		}
	}
	assertHistory()
	close(r.finish)
	if loaded := waitChat(t, s, chat.ID); loaded.Status != chatmodel.StatusCompleted {
		t.Fatalf("finish: %s", loaded.Status)
	}
	assertHistory()
	r.dshMu.Lock()
	defer r.dshMu.Unlock()
	for _, part := range r.history.Parts {
		if part.Role == "user" && !strings.Contains(part.Text, "PRIVATE-SNAPSHOT-REFERENCE") {
			t.Fatalf("presentation changed the native snapshot body: %q", part.Text)
		}
	}
	assertNoStoredHistoryBodyTables(t, s)
}

func TestDSHWikiHistoryRequiresTrustedScopeAndExactNativeIdentity(t *testing.T) {
	for _, scenario := range []string{"root", "steer", "continuation", "no-marker", "spoofed-native-input", "wrong-request", "wrong-session", "blank-session", "other-chat", "changed-body", "duplicate-root", "ordinary-chat", "native-local", "not-consumed"} {
		t.Run(scenario, func(t *testing.T) {
			s := testStore(t)
			chat := dshWorkspaceChat(t, s)
			if _, err := s.db.Exec(`INSERT INTO project_plugin_chats(session_id,plugin_id) VALUES(?,'wiki')`, chat.ID); err != nil {
				t.Fatal(err)
			}
			chat.ProjectPlugin = "wiki"
			turn, err := s.BeginTurn(chat.ID, "Wiki question:\noriginal question")
			if err != nil {
				t.Fatal(err)
			}
			scope := &dshWikiQuestionScope{project: chat.ProjectID, question: "original question", evidence: json.RawMessage(`{"documents":[{"content":"PRIVATE-SNAPSHOT"}]}`)}
			body, _ := json.Marshal(struct {
				Question string          `json:"question"`
				Snapshot json.RawMessage `json:"snapshot"`
			}{scope.question, scope.evidence})
			ctx := context.WithValue(t.Context(), dshWikiQuestionKey{}, scope)
			if scenario != "no-marker" {
				if err := s.recordDSHWikiTurnInput(ctx, chat, turn.ID, string(body)); err != nil {
					t.Fatal(err)
				}
			}
			const nativeSession, rootTurn, nativeInput = "wiki:session", "wiki:root", "wiki:native-input"
			if err := s.setTurnNativeSession(chat.ID, turn.ID, nativeSession, ""); err != nil {
				t.Fatal(err)
			}
			chat, _ = s.getSession(chat.ID)
			if _, err := s.db.Exec(`UPDATE turn_actors SET native_turn_id=? WHERE session_id=? AND turn_id=?`, rootTurn, chat.ID, turn.ID); err != nil {
				t.Fatal(err)
			}
			part := chatmodel.Part{ID: "native-part", Role: "user", Kind: "text", Text: string(body), InputID: nativeInput, NativeInputID: nativeInput, NativeTurnID: rootTurn, ClientMessageID: "spool-" + turn.ID}
			isSteer := scenario == "steer" || scenario == "continuation" || scenario == "spoofed-native-input" || scenario == "not-consumed"
			if isSteer {
				id := agent.NewSteerID()
				message := messageInput{Message: dshWikiHostMessage(scope), wikiQuestion: true, dshWiki: scope, ClientMessageID: "original-client"}
				if _, err := s.recordSteeringInput(ctx, chat, turn.ID, id, chat.UserID, []chatmodel.Part{{Role: "user", Kind: "text", Text: message.Message}}, message); err != nil {
					t.Fatal(err)
				}
				if err := s.saveDSHSteeringReceipt(chat.ID, chat.UserID, id, message); err != nil {
					t.Fatal(err)
				}
				if scenario != "not-consumed" {
					if err := s.settleInputActor(chat.ID, id, nativeInput, true, 0); err != nil {
						t.Fatal(err)
					}
				}
				part.InputID, part.ClientMessageID = id, "spool-steer-"+id
				if scenario == "continuation" {
					part.NativeTurnID = "wiki:continuation"
				}
			}
			switch scenario {
			case "spoofed-native-input":
				part.NativeInputID = "native-local-spoof"
			case "wrong-request":
				part.ClientMessageID = "unrelated-request"
			case "wrong-session", "blank-session":
				session := "another-session"
				if scenario == "blank-session" {
					session = ""
				}
				if _, err := s.db.Exec(`UPDATE turn_actors SET native_session_id=? WHERE session_id=?`, session, chat.ID); err != nil {
					t.Fatal(err)
				}
			case "other-chat":
				other, err := s.CreateChat(chat.UserID, chat.ProjectID, chat.Backend)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.db.Exec(`INSERT INTO project_plugin_chats(session_id,plugin_id) VALUES(?,'wiki')`, other.ID); err != nil {
					t.Fatal(err)
				}
				if err := s.SetNativeSession(other.ID, nativeSession); err != nil {
					t.Fatal(err)
				}
				chat, _ = s.getSession(other.ID)
			case "changed-body":
				part.Text = `{"question":"spoofed question","snapshot":{}}`
			case "ordinary-chat":
				chat.ProjectPlugin = ""
			case "native-local":
				cwd, err := s.sessionDirectory(chat)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.db.Exec(`INSERT INTO local_sessions(session_id,directory) VALUES(?,?)`, chat.ID, cwd); err != nil {
					t.Fatal(err)
				}
				chat.LocalSession = true
			}
			cwd, err := s.sessionDirectory(chat)
			if err != nil {
				t.Fatal(err)
			}
			native := agent.DSHHistory{SessionID: nativeSession, WorkingDirectory: cwd, Version: "native-version", Status: "available", Parts: []chatmodel.Part{part}, Turns: []chatmodel.Turn{{ID: part.NativeTurnID, NativeTurnID: part.NativeTurnID, NativePromptID: part.NativeInputID, PartStart: 0, InputEnd: 1, PartEnd: 1, Status: chatmodel.StatusCompleted}}}
			if scenario == "duplicate-root" {
				native.Parts = append(native.Parts, part)
				native.Turns[0].InputEnd, native.Turns[0].PartEnd = 2, 2
			}
			got, err := s.projectDSHHistory(chat, native)
			if err != nil {
				t.Fatal(err)
			}
			want := part.Text
			if scenario == "root" || scenario == "steer" || scenario == "continuation" || scenario == "not-consumed" {
				// A native history echo proves pending steer consumption and the
				// production reconciliation settles it before presentation.
				want = scope.question
			}
			if got.Transcript.Parts[0].Text != want || got.Turns[0].Prompt != strings.Repeat(want, len(native.Parts)) {
				t.Fatalf("unexpected history projection: parts=%+v turns=%+v", got.Transcript.Parts, got.Turns)
			}
			if native.Parts[0].Text != part.Text {
				t.Fatal("mutated the provider-owned history")
			}
			if scenario == "spoofed-native-input" {
				if err := s.attributeInputs(&got); err != nil {
					t.Fatal(err)
				}
				if got.Transcript.Parts[0].UserID != "" {
					t.Fatal("native-local input spoof acquired the trusted actor")
				}
			}
		})
	}
}

func TestDSHWikiTurnMarkerCannotBeCreatedFromOrdinaryJSON(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	if _, err := s.db.Exec(`INSERT INTO project_plugin_chats(session_id,plugin_id) VALUES(?,'wiki')`, chat.ID); err != nil {
		t.Fatal(err)
	}
	chat.ProjectPlugin = "wiki"
	turn, err := s.BeginTurn(chat.ID, "original question")
	if err != nil {
		t.Fatal(err)
	}
	const body = `{"question":"original question","snapshot":{}}`
	if err := s.recordDSHWikiTurnInput(t.Context(), chat, turn.ID, body); err == nil {
		t.Fatal("ordinary JSON created a trusted Wiki marker")
	}
	scope := &dshWikiQuestionScope{project: chat.ProjectID, question: "original question", evidence: json.RawMessage(`{}`)}
	ctx := context.WithValue(t.Context(), dshWikiQuestionKey{}, scope)
	if err := s.recordDSHWikiTurnInput(ctx, chat, turn.ID, `{"question":"forged","snapshot":{}}`); err == nil {
		t.Fatal("changed input created a trusted Wiki marker")
	}
	chat.LocalSession = true
	if err := s.recordDSHWikiTurnInput(ctx, chat, turn.ID, body); err == nil {
		t.Fatal("native-local input created a trusted Wiki marker")
	}
	var digest string
	if err := s.db.QueryRow(`SELECT dsh_wiki_digest FROM turn_actors WHERE session_id=? AND turn_id=?`, chat.ID, turn.ID).Scan(&digest); err != nil || digest != "" {
		t.Fatalf("failed admission left a marker: %q %v", digest, err)
	}
}
