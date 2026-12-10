package workspace

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func nativeClaudeForkSource(t *testing.T, prompts []string) (*Store, *App, chatmodel.Session) {
	t.Helper()
	localSessionHomes(t)
	s := testStore(t)
	u := testUser(t, s, "native-fork")
	project := testProject(t, s, u)
	fixture := newAgentFixture(t, chatmodel.BackendClaude)
	if err := s.saveAgent(AgentInfo{Backend: chatmodel.BackendClaude, Enabled: true, Installed: true, Executable: fixture.Binary}); err != nil {
		t.Fatal(err)
	}
	runner := newTestRunner(t)
	runner.ConfigureBinaries(agentBinaries(mustAgents(t, s)))
	app := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = app.Close() })
	chat, err := s.CreateChat(u.ID, project.ID, chatmodel.BackendClaude)
	if err != nil {
		t.Fatal(err)
	}
	writer := &historyRunner{}
	request := agent.AgentRequest{Backend: chatmodel.BackendClaude, WorkingDirectory: project.Path, NativeSessionID: "11111111-1111-4111-8111-111111111111"}
	for _, prompt := range prompts {
		request.Prompt = prompt
		if _, err := writer.Run(t.Context(), request, func(agent.AgentEvent) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetNativeSession(chat.ID, request.NativeSessionID); err != nil {
		t.Fatal(err)
	}
	chat, _ = s.Get(chat.ID)
	if len(chat.Turns) != len(prompts) {
		t.Fatalf("source history: %+v", chat.Turns)
	}
	return s, app, chat
}

func nativeForkInputActor(t *testing.T, s *Store, chat chatmodel.Session, turn chatmodel.Turn, input string) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO turn_actors(session_id,turn_id,user_id,native_session_id,native_turn_id,started_at) VALUES(?,?,?,?,?,0)`, chat.ID, "local-"+input, chat.UserID, chat.NativeSessionID, turn.NativeTurnID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO turn_input_actors(session_id,turn_id,input_id,native_input_id,user_id,digest,occurrence,consumed) VALUES(?,?,?,?,?,?,1,1)`, chat.ID, "local-"+input, input, turn.NativeTurnID, chat.UserID, inputDigest(turn.Parts[:1])); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeNativeForkPreservesSteeringReceipts(t *testing.T) {
	const prefix, body = "Injected Kanban context #1\n\nUser message:\n", "please check #1"
	s, app, source := nativeClaudeForkSource(t, []string{prefix + body, prefix + body, prefix + body})
	before, err := os.ReadFile(source.NativeSessionPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{0, 2} {
		input := source.Turns[i].NativeTurnID
		nativeForkInputActor(t, s, source, source.Turns[i], input)
		tx, err := s.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := recordKanbanSteeringContext(tx, source.ID, input, prefix); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	input := source.Turns[0].NativeTurnID
	voiceID := saveVoiceFixture(t, s, source.ID, source.UserID, storedVoiceRecord{
		turnID: "local-" + input, inputID: input, nativeID: input,
		transcript: body, digest: inputDigest([]chatmodel.Part{{Kind: "text", Text: body}}), occurrence: 1,
	}, sampleVoiceWAV(1))
	chat, _ := s.Get(source.ID)
	if chat.Turns[0].Prompt != body || chat.Turns[1].Prompt != prefix+body || chat.Turns[0].Parts[0].Voice == nil {
		t.Fatalf("source display: %+v", chat.Turns)
	}
	for range 2 {
		fork, err := app.forkNativeChat(t.Context(), chat, chatmodel.CodexOptions{}, chat.UserID, chat.Turns[1].ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(fork.Turns) != 2 || fork.Turns[0].Prompt != body || fork.Turns[1].Prompt != prefix+body {
			t.Fatalf("fork must strip only the confirmed receipt, including inherited receipts: %+v", fork.Turns)
		}
		voice := fork.Turns[0].Parts[0].Voice
		if voice == nil || voice.ID == voiceID || voice.URL != voiceURL(fork.ID, voice.ID) {
			t.Fatalf("stripping the host prefix must not lose the forked voice: %+v", voice)
		}
		voiceID = voice.ID
		chat = fork
	}
	after, err := os.ReadFile(source.NativeSessionPath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("fork changed source history", err)
	}
}

func TestClaudeNativeForkPreservesDuplicateVoice(t *testing.T) {
	for _, voiceAt := range []int{0, 1} {
		t.Run([]string{"retained", "excluded"}[voiceAt], func(t *testing.T) {
			const words = "spoken words"
			s, app, source := nativeClaudeForkSource(t, []string{words, words})
			turn := source.Turns[voiceAt]
			input := "voice-input"
			nativeForkInputActor(t, s, source, turn, input)
			wav := sampleVoiceWAV(1)
			voiceID := saveVoiceFixture(t, s, source.ID, source.UserID, storedVoiceRecord{
				turnID: "local-" + input, inputID: input, nativeID: turn.NativeTurnID,
				transcript: words, digest: inputDigest(turn.Parts[:1]), occurrence: 1,
			}, wav)
			chat, _ := s.Get(source.ID)
			if chat.Turns[voiceAt].Parts[0].Voice == nil || chat.Turns[voiceAt].Parts[0].InputID != input {
				t.Fatal("source must have an attributed voice input")
			}
			fork, err := app.forkNativeChat(t.Context(), chat, chatmodel.CodexOptions{}, chat.UserID, chat.Turns[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(fork.Turns) != 1 {
				t.Fatalf("wrong fork boundary: %+v", fork.Turns)
			}
			voice := fork.Turns[0].Parts[0].Voice
			if voiceAt == 1 {
				if voice != nil {
					t.Fatal("excluded duplicate input's voice moved into the retained turn")
				}
				return
			}
			if voice == nil || voice.ID == voiceID || voice.URL != voiceURL(fork.ID, voice.ID) {
				t.Fatalf("retained voice is missing or not independent: %+v", voice)
			}
			if err := s.removeDeletedSession(chat); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(s.voiceRoot(), fork.ID, voice.ID+".wav"))
			if err != nil || !bytes.Equal(data, wav) {
				t.Fatal("fork audio must survive source deletion", err)
			}
		})
	}
}

func TestNativeForkFromReplyUsesAuthorizedSourceBoundary(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude} {
		t.Run(string(backend), func(t *testing.T) {
			localSessionHomes(t)
			s := testStore(t)
			u, bob := testUser(t, s, "alice"), testUser(t, s, "bob")
			project := testProject(t, s, u, bob)
			fixture := newAgentFixture(t, backend)
			if err := s.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true, Executable: fixture.Binary, Catalog: fixtureCatalog()}); err != nil {
				t.Fatal(err)
			}
			runner := newTestRunner(t)
			runner.ConfigureBinaries(agentBinaries(mustAgents(t, s)))
			app := NewApp(s, runner, "", "")
			t.Cleanup(func() { _ = app.Close() })
			chat, err := s.CreateChat(u.ID, project.ID, backend)
			if err != nil {
				t.Fatal(err)
			}
			writer := &historyRunner{}
			request := agent.AgentRequest{Backend: backend, WorkingDirectory: project.Path, Prompt: "First prompt", Model: "test-model"}
			if backend == chatmodel.BackendClaude {
				request.NativeSessionID = "11111111-1111-4111-8111-111111111111"
			}
			for _, prompt := range []string{"First prompt", "Later prompt"} {
				request.Prompt = prompt
				result, err := writer.Run(t.Context(), request, func(agent.AgentEvent) error { return nil })
				if err != nil {
					t.Fatal(err)
				}
				request.NativeSessionID = result.SessionID
			}
			if err := s.SetNativeSession(chat.ID, request.NativeSessionID); err != nil {
				t.Fatal(err)
			}
			chat, _ = s.Get(chat.ID)
			if len(chat.Turns) != 2 {
				t.Fatalf("missing source history: %+v", chat)
			}
			before, _ := os.ReadFile(chat.NativeSessionPath)
			cookie, csrf := loginRequest(t, app, "alice")
			bobCookie, bobCSRF := loginRequest(t, app, "bob")
			path := "/api/chats/" + chat.ID + "/fork"
			payload, _ := json.Marshal(map[string]string{"backend": string(backend), "turn_id": chat.Turns[0].ID})
			if response := apiRequest(app, "POST", path, string(payload), bobCookie, bobCSRF); response.Code != 404 {
				t.Fatal("another member forked an uncontrolled chat", response.Code)
			}
			for _, invalid := range []string{"unknown-turn", historyTurnID("another-chat", chat.Turns[0].NativeTurnID)} {
				body, _ := json.Marshal(map[string]string{"backend": string(backend), "turn_id": invalid})
				if response := apiRequest(app, "POST", path, string(body), cookie, csrf); response.Code != 409 {
					t.Fatal("invalid source boundary accepted", response.Code, response.Body.String())
				}
			}
			response := apiRequest(app, "POST", path, string(payload), cookie, csrf)
			if response.Code != 201 {
				t.Fatal(response.Code, response.Body.String())
			}
			var created chatmodel.Session
			if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
				t.Fatal(err)
			}
			fork, ok := s.Get(created.ID)
			if !ok || fork.ID == chat.ID || fork.NativeSessionID == chat.NativeSessionID || fork.ProjectID != project.ID || fork.Backend != backend || fork.PermissionMode != chat.PermissionMode {
				t.Fatalf("invalid native fork: %+v", fork)
			}
			after, _ := os.ReadFile(chat.NativeSessionPath)
			if !bytes.Equal(before, after) {
				t.Fatal("fork modified source history")
			}
			if backend == chatmodel.BackendClaude {
				if len(fork.Turns) != 1 || fork.Turns[0].Prompt != "First prompt" || fork.Turns[0].Reply != "Reply from claude: First prompt" {
					t.Fatalf("fork included later context: %+v", fork.Turns)
				}
			} else {
				if fixtureCount(t, fixture, "thread/fork") != 1 || fixtureCount(t, fixture, "turn/start") != 0 {
					t.Fatal("fork did not use the native no-inference operation")
				}
				for _, entry := range fixtureLog(t, fixture) {
					if entry["method"] == "thread/fork" && entry["value"].(map[string]any)["params"].(map[string]any)["lastTurnId"] != chat.Turns[0].NativeTurnID {
						t.Fatal("fork used the wrong native turn")
					}
				}
			}
		})
	}
}
