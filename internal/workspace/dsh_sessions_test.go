package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"spool/internal/agent"
	"spool/internal/asr"
	chatmodel "spool/internal/model"
)

type workspaceDSHSessionsRunner struct {
	workspaceDSHRunner
	mu              sync.Mutex
	histories       map[string]agent.DSHHistory
	archived        map[string]bool
	forks           []agent.AgentRequest
	forkErr         error
	validationErr   error
	historyHook     func(context.Context, string) error
	configHook      func(context.Context, agent.AgentRequest) error
	configAfter     func(agent.AgentRequest)
	configCalls     int
	catalogHook     func(context.Context) error
	validateHook    func(context.Context, agent.AgentRequest) error
	archiveIDsErr   error
	archiveIDsHook  func(context.Context) error
	listCalls       int
	archiveIDsCalls int
}

func (r *workspaceDSHSessionsRunner) DSHHistory(ctx context.Context, id string) (agent.DSHHistory, error) {
	if r.historyHook != nil {
		if err := r.historyHook(ctx, id); err != nil {
			return agent.DSHHistory{}, err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	h, ok := r.histories[id]
	if !ok {
		return agent.DSHHistory{}, errors.New("missing session")
	}
	h.Parts = ownedParts(h.Parts)
	h.Turns = append([]chatmodel.Turn{}, h.Turns...)
	return h, nil
}
func (r *workspaceDSHSessionsRunner) DSHConfigCatalog(ctx context.Context, cwd string, draft ...chatmodel.AgentConfigSettings) ([]chatmodel.AgentConfigOption, error) {
	if r.catalogHook != nil {
		if err := r.catalogHook(ctx); err != nil {
			return nil, err
		}
	}
	return r.workspaceDSHRunner.DSHConfigCatalog(ctx, cwd, draft...)
}

func (r *workspaceDSHSessionsRunner) DSHHistoryConfig(ctx context.Context, q agent.AgentRequest) ([]chatmodel.AgentConfigOption, error) {
	if r.configHook != nil {
		if err := r.configHook(ctx, q); err != nil {
			return nil, err
		}
	}
	if err := q.BeforeTranscript(ctx); err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.configCalls++
	h, ok := r.histories[q.NativeSessionID]
	r.mu.Unlock()
	if !ok || h.WorkingDirectory != q.WorkingDirectory {
		return nil, errDSHSourceChanged
	}
	if r.configAfter != nil {
		r.configAfter(q)
	}
	if err := q.BeforeTranscript(ctx); err != nil {
		return nil, err
	}
	return append([]chatmodel.AgentConfigOption{}, h.ConfigOptions...), nil
}

func (r *workspaceDSHSessionsRunner) DSHValidateSession(ctx context.Context, q agent.AgentRequest) error {
	if err := q.BeforeTranscript(ctx); err != nil {
		return err
	}
	if r.validateHook != nil {
		if err := r.validateHook(ctx, q); err != nil {
			return err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.validationErr != nil {
		return r.validationErr
	}
	h, ok := r.histories[q.NativeSessionID]
	if !ok || h.WorkingDirectory != q.WorkingDirectory {
		return errDSHSourceChanged
	}
	return nil
}

func (r *workspaceDSHSessionsRunner) DSHArchivedSessionIDs(ctx context.Context) ([]string, error) {
	if r.archiveIDsHook != nil {
		if err := r.archiveIDsHook(ctx); err != nil {
			return nil, err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.archiveIDsCalls++
	if r.archiveIDsErr != nil {
		return nil, r.archiveIDsErr
	}
	ids := []string{}
	for id, archived := range r.archived {
		if archived {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (r *workspaceDSHSessionsRunner) DSHListSessions(_ context.Context, _ agent.ListSessionsOptions) ([]agent.LocalSession, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listCalls++
	rows := []agent.LocalSession{}
	for id, h := range r.histories {
		rows = append(rows, agent.LocalSession{ID: id, Directory: h.WorkingDirectory, Title: h.Title, TitleAuthoritative: true, Generation: h.Version, Backend: chatmodel.BackendDSH, UpdatedAt: 1, Archived: r.archived[id], FormatKnown: true})
	}
	return rows, nil
}
func (r *workspaceDSHSessionsRunner) ForkNativeSession(ctx context.Context, q agent.AgentRequest) (agent.ForkedSession, error) {
	if err := q.BeforeTranscript(ctx); err != nil {
		return agent.ForkedSession{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.forks = append(r.forks, q)
	h := r.histories[q.NativeSessionID]
	h.SessionID = "fork:opaque/session"
	ids := map[string]string{}
	if q.ForkThroughTurn != "" {
		for i, t := range h.Turns {
			if t.NativeTurnID == q.ForkThroughTurn {
				h.Parts = h.Parts[:t.PartEnd]
				h.Turns = h.Turns[:i+1]
				break
			}
		}
	}
	h.Turns = append([]chatmodel.Turn{}, h.Turns...)
	h.Parts = ownedParts(h.Parts)
	for i := range h.Turns {
		from := h.Turns[i].NativeTurnID
		to := "copy:" + from
		ids[from] = to
		h.Turns[i].ID = to
		h.Turns[i].NativeTurnID = to
	}
	for i := range h.Parts {
		if h.Parts[i].NativeInputID != "" {
			from := h.Parts[i].NativeInputID
			to := "copy:" + from
			ids[from] = to
			h.Parts[i].InputID = to
			h.Parts[i].NativeInputID = to
		}
	}
	r.histories[h.SessionID] = h
	return agent.ForkedSession{ID: h.SessionID, InputIDs: ids}, r.forkErr
}
func (r *workspaceDSHSessionsRunner) ArchiveSession(ctx context.Context, q agent.AgentRequest) error {
	return r.setArchive(ctx, q, true)
}
func (r *workspaceDSHSessionsRunner) UnarchiveSession(ctx context.Context, q agent.AgentRequest) error {
	return r.setArchive(ctx, q, false)
}
func (r *workspaceDSHSessionsRunner) setArchive(ctx context.Context, q agent.AgentRequest, value bool) error {
	if err := q.BeforeTranscript(ctx); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.archived[q.NativeSessionID] = value
	return nil
}

func dshHistoricalConfig() []chatmodel.AgentConfigOption {
	return []chatmodel.AgentConfigOption{
		{ID: "model", Name: "Model", Category: "model", Type: "select", CurrentValue: "history-model", Options: []chatmodel.AgentConfigChoice{{Value: "history-model", Name: "History model"}}},
		{ID: "reasoning_effort", Name: "Reasoning", Category: "thought_level", Type: "select", CurrentValue: "high", Options: []chatmodel.AgentConfigChoice{{Value: "high", Name: "High"}}},
		{ID: "permission", Name: "Permissions", Category: "permission", Type: "select", CurrentValue: "read-only", Options: []chatmodel.AgentConfigChoice{{Value: "read-only", Name: "Read only"}}},
	}
}

func assertDSHHistoricalConfig(t *testing.T, state *chatmodel.AgentState) {
	t.Helper()
	data, _ := json.Marshal(state)
	if state == nil || state.Connected || len(state.ConfigOptions) != 3 || state.ConfigOptions[0].CurrentValue != "history-model" || state.ConfigOptions[1].CurrentValue != "high" || state.ConfigOptions[2].CurrentValue != "read-only" {
		t.Fatalf("lost historical configuration: %s", data)
	}
}

func TestDSHHistoricalConfigSurvivesOfflineSnapshotsAndCatalog(t *testing.T) {
	s, app, chat, runner, request := dshSessionsHarness(t)
	history := runner.histories[chat.NativeSessionID]
	history.ConfigOptions = dshHistoricalConfig()
	runner.histories[chat.NativeSessionID] = history
	runner.state = &chatmodel.AgentState{Status: "not_prepared", ConfigOptions: []chatmodel.AgentConfigOption{}}
	for _, path := range []string{"/api/chats/" + chat.ID, "/api/chats/" + chat.ID + "/agent"} {
		w := request("GET", path, "")
		if w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
		if strings.HasSuffix(path, "/agent") {
			var state chatmodel.AgentState
			if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
				t.Fatal(err)
			}
			assertDSHHistoricalConfig(t, &state)
		} else {
			var loaded chatmodel.Session
			if err := json.Unmarshal(w.Body.Bytes(), &loaded); err != nil {
				t.Fatal(err)
			}
			assertDSHHistoricalConfig(t, loaded.AgentState)
			assertDSHHistoricalConfig(t, app.snapshot(loaded).AgentState)
			previous := *loaded.AgentState
			previous.Connected = true
			loaded.AgentState = &previous
			assertDSHHistoricalConfig(t, app.snapshot(loaded).AgentState)
			if !previous.Connected {
				t.Fatal("snapshot mutated shared agent state")
			}
		}
	}
	path := "/api/agents/config?project_id=" + chat.ProjectID + "&backend=" + string(chat.Backend)
	for _, query := range []struct{ suffix, source string }{
		{"&chat_id=" + chat.ID, "candidate"},
		{"&chat_id=" + chat.ID + "&config_options=%7B%22model%22%3A%22provider%2Fmodel%22%7D", "candidate"},
		{"", "candidate"},
	} {
		w := request("GET", path+query.suffix, "")
		var catalog agentConfigCatalog
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &catalog) != nil || catalog.Source != query.source {
			t.Fatal(w.Code, w.Body.String())
		}
		if query.suffix == "&chat_id="+chat.ID {
			assertDSHHistoricalConfig(t, &chatmodel.AgentState{ConfigOptions: catalog.HistoryConfigOptions})
		} else if len(catalog.HistoryConfigOptions) != 0 {
			t.Fatal("draft/new chat inherited historical values", w.Body.String())
		}
		for _, option := range catalog.ConfigOptions {
			if option.CurrentValue != nil {
				t.Fatal("candidate exposed a confirmed value", w.Body.String())
			}
		}
	}
	choices, err := s.agentConfigChoices(chat.ID)
	if err != nil || len(choices) != 0 || runner.prepares != 0 || runner.configures != 0 {
		t.Fatalf("history changed execution configuration: choices=%v prepares=%d configures=%d err=%v", choices, runner.prepares, runner.configures, err)
	}
}

func dshSessionHistory(id, cwd string) agent.DSHHistory {
	return agent.DSHHistory{SessionID: id, WorkingDirectory: cwd, Title: "native session", Version: "v:1", Status: "available",
		Parts: []chatmodel.Part{{ID: "u1", Role: "user", Kind: "text", Text: "same", InputID: "input:1", NativeInputID: "input:1"}, {ID: "a1", Role: "assistant", Kind: "text", Text: "first reply"}, {ID: "u2", Role: "user", Kind: "text", Text: "same", InputID: "input:2", NativeInputID: "input:2"}, {ID: "a2", Role: "assistant", Kind: "text", Text: "second reply"}},
		Turns: []chatmodel.Turn{{ID: "turn:1", NativeTurnID: "turn:1", PartStart: 0, InputEnd: 1, PartEnd: 2, Status: chatmodel.StatusCompleted}, {ID: "turn:2", NativeTurnID: "turn:2", PartStart: 2, InputEnd: 3, PartEnd: 4, Status: chatmodel.StatusCompleted}}}
}
func dshSessionsHarness(t *testing.T) (*Store, *App, chatmodel.Session, *workspaceDSHSessionsRunner, func(string, string, string) *httptest.ResponseRecorder) {
	t.Helper()
	t.Setenv("DSH_HOME", t.TempDir())
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	p, err := s.Project(chat.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	p.SharedChats = true
	p.SharedLocalChats = true
	p.Members = []string{chat.UserID}
	if _, err = s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	if err = s.SetNativeSession(chat.ID, "source:opaque/session"); err != nil {
		t.Fatal(err)
	}
	chat, _ = s.getSession(chat.ID)
	runner := &workspaceDSHSessionsRunner{histories: map[string]agent.DSHHistory{chat.NativeSessionID: dshSessionHistory(chat.NativeSessionID, p.Path)}, archived: map[string]bool{}}
	app := NewApp(s, runner, "", "")
	s.localSources[chatmodel.BackendDSH] = agent.SessionListerFunc(runner.DSHListSessions)
	t.Cleanup(func() { _ = app.Close() })
	cookie, csrf := loginRequest(t, app, "dsh-owner")
	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := localRequest(method, path, strings.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	return s, app, chat, runner, request
}

func TestDSHWholeAndReplyFork(t *testing.T) {
	for _, reply := range []bool{false, true} {
		t.Run(map[bool]string{false: "whole", true: "reply"}[reply], func(t *testing.T) {
			s, _, chat, runner, request := dshSessionsHarness(t)
			// 已验证 turn 身份区分重复正文，截点只能来自当前源的完整原生日志。
			if _, err := s.db.Exec(`INSERT INTO turn_actors(session_id,turn_id,user_id,native_session_id,native_turn_id,started_at) VALUES(?,?,?,?,?,0)`, chat.ID, "app-turn", chat.UserID, chat.NativeSessionID, "turn:1"); err != nil {
				t.Fatal(err)
			}
			voice := chatmodel.VoiceMessage{ID: chatmodel.NewID(), MediaType: "audio/wav", Size: len(sampleVoiceWAV(.1))}
			if err := s.saveVoiceFile(chat.ID, voice.ID, sampleVoiceWAV(.1)); err != nil {
				t.Fatal(err)
			}
			if err := saveVoiceRecord(s.db, chat.ID, chat.UserID, storedVoiceRecord{voice: voice, turnID: "app-turn", digest: inputDigest(runner.histories[chat.NativeSessionID].Parts[:1]), occurrence: 1}); err != nil {
				t.Fatal(err)
			}
			body := `{"backend":"deepseek-harness"}`
			if reply {
				body = `{"backend":"deepseek-harness","turn_id":"` + historyTurnID(chat.ID, "turn:1") + `"}`
			}
			w := request("POST", "/api/chats/"+chat.ID+"/fork", body)
			if w.Code != 201 {
				t.Fatal(w.Code, w.Body.String())
			}
			var fork chatmodel.Session
			if err := json.Unmarshal(w.Body.Bytes(), &fork); err != nil {
				t.Fatal(err)
			}
			want := 2
			if reply {
				want = 1
			}
			loaded, ok := s.Get(fork.ID)
			if !ok || len(loaded.Turns) != want {
				t.Fatalf("fork=%+v", loaded)
			}
			if len(runner.forks) != 1 || reply && runner.forks[0].ForkThroughTurn != "turn:1" || !reply && runner.forks[0].ForkThroughTurn != "" {
				t.Fatalf("requests=%+v", runner.forks)
			}
			if loaded.Transcript.Parts[0].Voice == nil || loaded.Transcript.Parts[0].Voice.ID == voice.ID || loaded.Transcript.Parts[2*(want-1)].Voice != nil && want > 1 {
				t.Fatalf("voice mapping=%+v", loaded.Transcript.Parts)
			}
			var transcript string
			if err := s.db.QueryRow(`SELECT transcript FROM voice_messages WHERE session_id=?`, fork.ID).Scan(&transcript); err != nil || transcript != "" {
				t.Fatal("voice transcript copy", transcript, err)
			}
			foreign := historyTurnID(chatmodel.NewID(), "turn:1")
			w = request("POST", "/api/chats/"+chat.ID+"/fork", `{"backend":"deepseek-harness","turn_id":"`+foreign+`"}`)
			if w.Code != 409 || len(runner.forks) != 1 {
				t.Fatal(w.Code, w.Body.String(), runner.forks)
			}
		})
	}
}

func TestDSHForkPartialSuccessDoesNotLeakNativeIdentity(t *testing.T) {
	s, _, chat, runner, request := dshSessionsHarness(t)
	runner.forkErr = errors.New("private native details")
	w := request("POST", "/api/chats/"+chat.ID+"/fork", `{"backend":"deepseek-harness"}`)
	if w.Code != 502 || !strings.Contains(w.Body.String(), "dsh_fork_partial") || strings.Contains(w.Body.String(), "fork:opaque") || strings.Contains(w.Body.String(), "private native") {
		t.Fatal(w.Code, w.Body.String())
	}
	var id string
	if err := s.db.QueryRow(`SELECT native_session_id FROM dsh_fork_recovery`).Scan(&id); err != nil || id != "fork:opaque/session" {
		t.Fatal(id, err)
	}
	if len(runner.forks) != 1 || runner.histories[id].SessionID != id {
		t.Fatal("native fork was lost")
	}
}

func TestDSHArchiveRoundTripAndAuthorization(t *testing.T) {
	s, _, chat, _, request := dshSessionsHarness(t)
	w := request("POST", "/api/chats/"+chat.ID+"/archive", `{"stopActivity":true}`)
	if w.Code != 400 {
		t.Fatal("unknown archive field accepted", w.Code, w.Body.String())
	}
	w = request("POST", "/api/chats/"+chat.ID+"/archive", `{}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if s.CanAccessChat(chat.UserID, chat.ID) {
		t.Fatal("archive allowed ordinary access")
	}
	if w = request("GET", "/api/chats/"+chat.ID, ""); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("GET", "/api/projects/"+chat.ProjectID+"/archived-chats", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var rows []chatMetadata
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].Archived == nil || !*rows[0].Archived || rows[0].CanControl == nil || !*rows[0].CanControl {
		t.Fatal(w.Body.String(), err)
	}
	stranger := testUser(t, s, "not-a-member")
	if access, _ := s.dshMetadataPermission(stranger.ID, chat); access {
		t.Fatal("archive leaked across membership")
	}
	w = request("POST", "/api/chats/"+chat.ID+"/unarchive", `{}`)
	if w.Code != 200 || !s.CanAccessChat(chat.UserID, chat.ID) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("GET", "/api/projects/"+chat.ProjectID+"/archived-chats", "")
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestDSHExternalDiscoveryReadonlyImportAndHomeChange(t *testing.T) {
	s, app, chat, runner, request := dshSessionsHarness(t)
	sourceID := "external:opaque/session"
	history := dshSessionHistory(sourceID, runner.histories[chat.NativeSessionID].WorkingDirectory)
	history.ConfigOptions = dshHistoricalConfig()
	runner.histories[sourceID] = history
	if err := s.syncLocalSessionsContext(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	var localID string
	if err := s.db.QueryRow(`SELECT s.id FROM sessions s JOIN local_sessions l ON l.session_id=s.id WHERE s.native_session_id=? AND l.visible=1`, sourceID).Scan(&localID); err != nil {
		t.Fatal(err)
	}
	w := request("GET", "/api/chats/"+localID, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var local chatmodel.Session
	if err := json.Unmarshal(w.Body.Bytes(), &local); err != nil || local.AgentState == nil || !local.AgentState.Capabilities.HistoryBind || local.CanControl == nil || *local.CanControl {
		t.Fatal(w.Body.String(), err)
	}
	assertDSHHistoricalConfig(t, local.AgentState)
	if !local.AgentState.Capabilities.Config || local.AgentState.Capabilities.Commands || local.AgentState.Capabilities.Resume {
		t.Fatal("historical configuration granted local session control")
	}
	w = request("GET", "/api/chats/"+localID+"/agent", "")
	var localState chatmodel.AgentState
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &localState) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	assertDSHHistoricalConfig(t, &localState)
	for _, action := range []string{"messages", "rename", "fork", "agent/config", "archive"} {
		w = request("POST", "/api/chats/"+localID+"/"+action, `{}`)
		if w.Code != 409 && w.Code != 403 {
			t.Fatal(action, w.Code, w.Body.String())
		}
	}
	w = request("POST", "/api/chats/native-bind", `{"project_id":"`+chat.ProjectID+`","source_id":"`+localID+`","source_version":"stale"}`)
	if w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	body := `{"project_id":"` + chat.ProjectID + `","source_id":"` + localID + `","source_version":"v:1"}`
	runner.validationErr = errors.New("native session is running")
	w = request("POST", "/api/chats/native-bind", body)
	if w.Code != 409 {
		t.Fatal("active source imported", w.Code, w.Body.String())
	}
	runner.validationErr = nil
	w = request("POST", "/api/chats/native-bind", body)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var result struct {
		Chat chatmodel.Session `json:"chat"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Chat.LocalSession || result.Chat.NativeSessionID != "" || strings.Contains(w.Body.String(), sourceID) || len(result.Chat.Transcript.Parts) != 4 || result.Chat.NativeHistory == nil || result.Chat.NativeHistory.Version != "v:1" || result.Chat.Archived == nil || *result.Chat.Archived || result.Chat.AgentState == nil || !result.Chat.AgentState.Capabilities.Fork || result.Chat.CanControl == nil || !*result.Chat.CanControl {
		t.Fatal(w.Body.String(), err)
	}
	assertDSHHistoricalConfig(t, result.Chat.AgentState)
	var storedNative, storedSource, storedVersion string
	if err := s.db.QueryRow(`SELECT s.native_session_id,b.source,binding.source_version FROM sessions s JOIN dsh_chat_bindings b ON b.chat_id=s.id JOIN dsh_history_bindings binding ON binding.chat_id=s.id WHERE s.id=? AND binding.source_id=?`, result.Chat.ID, localID).Scan(&storedNative, &storedSource, &storedVersion); err != nil || storedNative != sourceID || storedSource != s.dshSourceEnvironment() || storedVersion != "v:1" {
		t.Fatal(storedNative, storedSource, storedVersion, err)
	}
	if err := s.syncLocalSessionsContext(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if s.CanAccessChat(chat.UserID, localID) {
		t.Fatal("bound Local source remained visible")
	}
	w = request("POST", "/api/chats/native-bind", body)
	var retried struct {
		Chat chatmodel.Session `json:"chat"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &retried); err != nil || w.Code != 200 || retried.Chat.ID != result.Chat.ID || retried.Chat.NativeSessionID != "" || strings.Contains(w.Body.String(), sourceID) || len(retried.Chat.Transcript.Parts) != 4 {
		t.Fatal("idempotency", w.Code, w.Body.String(), err)
	}
	t.Setenv("DSH_HOME", t.TempDir())
	if err := s.syncLocalSessionsContext(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	var changedID string
	if err := s.db.QueryRow(`SELECT s.id FROM sessions s JOIN local_sessions l ON l.session_id=s.id WHERE s.native_session_id=? AND l.visible=1`, sourceID).Scan(&changedID); err != nil || changedID == localID {
		t.Fatal("home identity", changedID, err)
	}
	old, _ := s.getSession(result.Chat.ID)
	if s.checkDSHBinding(old) == nil {
		t.Fatal("old home binding remained usable")
	}
	if err := app.validateDSHInput(local, messageInput{Message: "text"}, chatmodel.CodexOptions{}); err == nil {
		t.Fatal("Local direct send was allowed")
	}
}

func TestDSHVoiceBindingSurvivesNativeReload(t *testing.T) {
	t.Setenv("DSH_HOME", t.TempDir())
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	runner := &workspaceDSHRunner{}
	app := NewApp(s, runner, "", "")
	// 此夹具只验证 ASR／原生历史，不实现 MCP 挂载；显式关闭 bridge。
	app.settings.DSHMCPBridgeEnabled = false
	t.Cleanup(func() { _ = app.Close() })
	app.asr = asr.New(filepath.Join(s.Root(), "asr"), nil)
	app.asr.SetTranscriber(&stubTranscriber{res: asr.Result{Text: "transcribed audio", Language: "zh"}})
	app.asr.SetEnabled(true)
	cookie, csrf := loginRequest(t, app, "dsh-owner")
	// 从 multipart 录音、ASR、完成到原生重载，模型只接收普通文本。
	wav := sampleVoiceWAV(.1)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("voice", "voice.wav")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(wav); err != nil {
		t.Fatal(err)
	}
	if err = mw.Close(); err != nil {
		t.Fatal(err)
	}
	r := localRequest(http.MethodPost, "/api/chats/"+chat.ID+"/messages", &body)
	r.AddCookie(cookie)
	r.Header.Set("X-CSRF-Token", csrf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
	posted := httptest.NewRecorder()
	app.ServeHTTP(posted, r)
	if posted.Code != 202 {
		t.Fatal(posted.Code, posted.Body.String())
	}
	loaded := waitChat(t, s, chat.ID)
	if len(loaded.Transcript.Parts) == 0 || loaded.Transcript.Parts[0].Voice == nil || loaded.Transcript.Parts[0].Text != "transcribed audio" {
		t.Fatalf("voice reload=%+v", loaded)
	}
	voiceID := loaded.Transcript.Parts[0].Voice.ID
	r = localRequest(http.MethodGet, "/api/chats/"+chat.ID+"/voice?id="+voiceID, nil)
	r.AddCookie(cookie)
	r.Header.Set("X-CSRF-Token", csrf)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	if w.Code != 200 || w.Body.Len() != len(wav) {
		t.Fatal(w.Code, w.Body.String())
	}
	var text string
	if err := s.db.QueryRow(`SELECT transcript FROM voice_messages WHERE id=?`, voiceID).Scan(&text); err != nil || text != "" {
		t.Fatal(text, err)
	}
}
