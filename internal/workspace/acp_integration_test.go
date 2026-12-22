package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

func TestACPPublicProductionRunnerPrepareTwoTurnsStopAndHistory(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires an executable POSIX process fixture")
	}
	fixture := agentfixture.New(t)
	t.Setenv("HOME", fixture.Directory)
	t.Setenv("GEMINI_HOME", t.TempDir())
	profile := agent.AntigravityProfile(fixture.Binary)
	profile.Args = []string{"--spool-acp-fixture"}
	// Complete fixture message boundaries keep a random MCP token prefix from
	// holding the final ordinary letter in the production streaming redactor.
	profile.Env = []string{"HOME=" + fixture.Directory, "SPOOL_TEST_ACP_FEATURES=1", "SPOOL_TEST_ACP_RESUME=1", `SPOOL_TEST_ACP_MESSAGE_IDS={"first":"first-message","second":"second-message","approval":"approval-message","after clear":"after-clear-message"}`}
	profile.RemoveEnv = []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "DEEPSEEK_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS"}
	acpRunner, err := agent.NewACPRunner(profile)
	if err != nil {
		t.Fatal(err)
	}
	runner := agent.NewRunner(agent.NewCLIRunner(), acpRunner)
	s := testStore(t)
	chat := acpStoreChat(t, s)
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, "acp-owner")
	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := localRequest(method, path, strings.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	path := "/api/chats/" + chat.ID
	if _, err := s.db.Exec(`UPDATE sessions SET model='stale-model',reasoning_effort='stale-effort' WHERE id=?`, chat.ID); err != nil {
		t.Fatal(err)
	}
	if w := request("POST", path+"/agent/config", `{"config_options":{"actual-speed-id":false,"model":"provider/模型","effort":"off"}}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request("POST", path+"/agent/config", `{"config_options":{"actual-speed-id":"invalid"}}`); w.Code != 409 {
		t.Fatal("invalid dynamic choice was accepted", w.Code, w.Body.String())
	}
	confirmed, _ := s.Get(chat.ID)
	var compatible chatmodel.Session
	if w := request("GET", path, ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &compatible) != nil || compatible.Model != "provider/模型" || compatible.ReasoningEffort != "off" {
		t.Fatal("effective Agent settings did not replace stale legacy selections", w.Code, w.Body.String())
	}
	for _, option := range confirmed.AgentState.ConfigOptions {
		if option.ID == "actual-speed-id" && option.CurrentValue != false {
			t.Fatal("failed configuration replaced confirmed value", option)
		}
	}
	if agentfixture.Count(t, fixture.Directory, "session/prompt") != 0 {
		t.Fatal("prepare submitted a prompt")
	}
	identity, err := s.authenticate(cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), agentIdentityKey{}, identity)
	for _, message := range []string{"first", "second"} {
		result, err := a.runTurn(ctx, chat.ID, message, nil)
		if err != nil || result.Text != "Hello "+message+" tail\n" {
			t.Fatalf("result=%+v err=%v", result, err)
		}
	}
	if agentfixture.Count(t, fixture.Directory, "session/new") != 1 || agentfixture.Count(t, fixture.Directory, "session/resume") != 2 {
		t.Fatal("MCP rotation did not restore the same session")
	}
	latest, ok := s.Get(chat.ID)
	if !ok || len(latest.Turns) != 2 || latest.Turns[0].Reply != "Hello first tail\n" || latest.Turns[1].Reply != "Hello second tail\n" {
		t.Fatal("canonical history mismatch", latest)
	}
	for _, option := range latest.AgentState.ConfigOptions {
		if option.ID == "actual-speed-id" && option.CurrentValue != false {
			t.Fatal("confirmed configuration lost during credential rotation", option)
		}
	}
	if latest.NativeSessionID != "opaque:session/中文 value" {
		t.Fatal("opaque session identity lost", latest.NativeSessionID)
	}
	for _, turn := range latest.Turns {
		seen := map[[3]string]bool{}
		for _, part := range turn.Parts {
			key := [3]string{part.ID, part.Kind, part.Role}
			if seen[key] {
				t.Fatal("double event persistence", key)
			}
			seen[key] = true
		}
	}
	approved := make(chan error, 1)
	go func() {
		result, err := a.runTurn(ctx, chat.ID, "approval", nil)
		if err == nil && result.Text != "Hello approval tail\n" {
			err = fmt.Errorf("approval reply=%q, want %q", result.Text, "Hello approval tail\n")
		}
		approved <- err
	}()
	approvalDeadline := time.NewTimer(5 * time.Second)
	defer approvalDeadline.Stop()
	approvalTick := time.NewTicker(5 * time.Millisecond)
	defer approvalTick.Stop()
	var approvalTurn string
approvalWait:
	for {
		a.liveMu.Lock()
		current := a.live[chat.ID]
		var pending *chatmodel.ApprovalRequest
		if current.PendingApproval != nil {
			copy := *current.PendingApproval
			pending = &copy
		}
		a.liveMu.Unlock()
		if pending != nil {
			if current.Model != "provider/模型" || current.ReasoningEffort != "off" {
				t.Fatalf("canonical observer did not populate running turn metadata: model=%q effort=%q", current.Model, current.ReasoningEffort)
			}
			approvalTurn = current.ID
			body, _ := json.Marshal(map[string]any{"id": pending.ID, "turn_id": current.ID, "decision": "once:opaque"})
			if w := request("POST", path+"/approvals", string(body)); w.Code != 200 {
				t.Fatal("production approval failed", w.Code, w.Body.String())
			}
			break approvalWait
		}
		select {
		case <-approvalTick.C:
		case <-approvalDeadline.C:
			t.Fatal("production approval did not appear")
		}
	}
	select {
	case err := <-approved:
		if err != nil {
			t.Fatal("approved production turn failed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("approved turn did not finish")
	}
	latest, _ = s.Get(chat.ID)
	var actionCount int
	for _, turn := range latest.Turns {
		if turn.ID == approvalTurn {
			actionCount = len(turn.Actions)
		}
	}
	if actionCount != 1 {
		t.Fatal("foreground approval audit lost after further output", actionCount)
	}
	done := make(chan error, 1)
	go func() { _, err := a.runTurn(ctx, chat.ID, "block", nil); done <- err }()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	var live chatmodel.Turn
wait:
	for {
		a.liveMu.Lock()
		live = a.live[chat.ID]
		a.liveMu.Unlock()
		if live.ID != "" && live.Reply == "Hello " {
			break wait
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("blocking production turn did not start")
		}
	}
	body, _ := json.Marshal(map[string]string{"turn_id": live.ID})
	w := request("POST", path+"/stop", string(body))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("stopped turn reported success")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("production stop did not wait")
	}
	latest, _ = s.Get(chat.ID)
	var stopped chatmodel.Turn
	for _, turn := range latest.Turns {
		if turn.ID == live.ID {
			stopped = turn
		}
	}
	if stopped.Status != chatmodel.StatusStopped || !strings.HasPrefix(stopped.Reply, "Hello ") {
		t.Fatal("partial stop history lost", stopped)
	}
	w = request("GET", path, "")
	var public chatmodel.Session
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &public) != nil {
		t.Fatal("read history failed", w.Body.String())
	}
	var text strings.Builder
	for _, part := range public.Transcript.Parts {
		if part.Role == "assistant" && part.Kind == "text" {
			text.WriteString(part.Text)
		}
	}
	if !strings.Contains(text.String(), "Hello first tail\n") {
		t.Fatal("public canonical reply lost", text.String())
	}
	expired := chatmodel.AgentConfigSettings{"expired-option-id": json.RawMessage(`"old-choice"`), "actual-speed-id": json.RawMessage(`false`)}
	if err := s.saveAgentConfigChoices(chat.ID, expired); err != nil {
		t.Fatal(err)
	}
	prompts := agentfixture.Count(t, fixture.Directory, "session/prompt")
	if w := request("POST", path+"/agent", `{}`); w.Code != 200 {
		t.Fatal("Prepare 未自动恢复失效的已保存配置", w.Code, w.Body.String())
	}
	if settings, err := s.agentConfigChoices(chat.ID); err != nil || len(settings) != 1 || string(settings["actual-speed-id"]) != "false" {
		t.Fatal("自动恢复未落库或丢失有效 false", settings, err)
	}
	if agentfixture.Count(t, fixture.Directory, "session/prompt") != prompts {
		t.Fatal("Prepare 自动恢复提交了 prompt")
	}
	if err := s.saveAgentConfigChoices(chat.ID, expired); err != nil {
		t.Fatal(err)
	}
	if result, err := a.runTurn(ctx, chat.ID, "after clear", nil, chatmodel.CodexOptions{ConfigOptions: chatmodel.AgentConfigSettings{"actual-speed-id": json.RawMessage(`true`)}}); err != nil || result.Text != "Hello after clear tail\n" {
		t.Fatal("发送未自动恢复失效的已保存配置", result, err)
	}
	if settings, err := s.agentConfigChoices(chat.ID); err != nil || len(settings) != 1 || string(settings["actual-speed-id"]) != "true" {
		t.Fatal("发送确认的新配置与自动恢复结果未落库", settings, err)
	}
	if agentfixture.Count(t, fixture.Directory, "session/prompt") != prompts+1 {
		t.Fatal("自动恢复重复提交了 prompt")
	}
	if err := s.saveAgentConfigChoices(chat.ID, expired); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER reject_acp_recovery BEFORE INSERT ON agent_chat_config BEGIN SELECT RAISE(ABORT,'fixture storage failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.runTurn(ctx, chat.ID, "storage failure", nil); err == nil {
		t.Fatal("配置落库失败仍发送了消息")
	}
	if agentfixture.Count(t, fixture.Directory, "session/prompt") != prompts+1 {
		t.Fatal("配置落库失败仍提交了 prompt")
	}
	if settings, err := s.agentConfigChoices(chat.ID); err != nil || len(settings) != 2 {
		t.Fatal("失败的协调结果提前落库", settings, err)
	}
	if _, err := s.db.Exec(`DROP TRIGGER reject_acp_recovery`); err != nil {
		t.Fatal(err)
	}
	if w := request("POST", path+"/agent/config", `{"config_options":{}}`); w.Code != 200 {
		t.Fatal("兼容清理 API 失败", w.Code, w.Body.String())
	}
	if settings, err := s.agentConfigChoices(chat.ID); err != nil || len(settings) != 0 {
		t.Fatal("explicit empty config did not clear saved choices", settings, err)
	}
	before := agentfixture.Count(t, fixture.Directory, "initialize")
	// fixture 的合法 opaque ACP 身份没有原生文件；分页不能退回 Spool 正文副本。
	if w = request("GET", path+"/history", ""); w.Code != 503 || !strings.Contains(w.Body.String(), "Native session history is unavailable") {
		t.Fatal(w.Code, w.Body.String())
	}
	if agentfixture.Count(t, fixture.Directory, "initialize") != before {
		t.Fatal("reading history started an Agent")
	}
	if w = request("POST", path+"/delete", `{"unknown":true}`); w.Code != 400 {
		t.Fatal("delete accepted unknown fields", w.Code)
	}
	if w = request("POST", path+"/delete", `{}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var navigation Navigation
	if err := json.Unmarshal(w.Body.Bytes(), &navigation); err != nil || len(navigation.Projects) != 1 || navigation.Chats == nil {
		t.Fatal("ACP deletion did not return shared Navigation", w.Body.String(), err)
	}
	for _, listed := range navigation.Chats {
		if listed.ID == chat.ID {
			t.Fatal("deleted ACP chat remained in Navigation")
		}
	}
	if _, ok = s.Get(chat.ID); ok {
		t.Fatal("local chat was not deleted after cleanup")
	}
}

func TestACPMessageConfigOptionsPersistAcrossContinuation(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires an executable POSIX process fixture")
	}
	fixture := agentfixture.New(t)
	t.Setenv("HOME", fixture.Directory)
	t.Setenv("GEMINI_HOME", t.TempDir())
	profile := agent.AntigravityProfile(fixture.Binary)
	profile.Args = []string{"--spool-acp-fixture"}
	profile.Env = []string{"HOME=" + fixture.Directory, "SPOOL_TEST_ACP_FEATURES=1", "SPOOL_TEST_ACP_RESUME=1", `SPOOL_TEST_ACP_MESSAGE_IDS={"first":"first-message","second":"second-message"}`}
	profile.RemoveEnv = []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "DEEPSEEK_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS"}
	acpRunner, err := agent.NewACPRunner(profile)
	if err != nil {
		t.Fatal(err)
	}
	runner := agent.NewRunner(agent.NewCLIRunner(), acpRunner)
	s := testStore(t)
	chat := acpStoreChat(t, s)
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, "acp-owner")
	identity, err := s.authenticate(cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), agentIdentityKey{}, identity)
	optionValue := func(state *chatmodel.AgentState, id string) any {
		t.Helper()
		if state == nil {
			t.Fatal("missing AgentState")
		}
		for _, option := range state.ConfigOptions {
			if option.ID == id {
				return option.CurrentValue
			}
		}
		t.Fatalf("missing config option %q in %+v", id, state.ConfigOptions)
		return nil
	}

	// 未提前 Prepare 的新会话，首条消息携带的 config_options 必须落库，不能在续聊时回退默认。
	first, err := a.runTurn(ctx, chat.ID, "first", nil, chatmodel.CodexOptions{ConfigOptions: chatmodel.AgentConfigSettings{
		"actual-speed-id": json.RawMessage(`false`),
		"effort":          json.RawMessage(`"off"`),
	}})
	if err != nil || first.Text != "Hello first tail\n" {
		t.Fatalf("first turn failed: result=%+v err=%v", first, err)
	}
	saved, err := s.agentConfigChoices(chat.ID)
	if err != nil || len(saved) != 2 || string(saved["actual-speed-id"]) != "false" || string(saved["effort"]) != `"off"` {
		t.Fatalf("first turn config_options did not persist: saved=%v err=%v", saved, err)
	}

	// 续聊不重传 config_options；每轮 MCP token 轮换触发进程重建并 session/resume，已保存选择必须保持。
	second, err := a.runTurn(ctx, chat.ID, "second", nil)
	if err != nil || second.Text != "Hello second tail\n" {
		t.Fatalf("second turn failed: result=%+v err=%v", second, err)
	}
	if agentfixture.Count(t, fixture.Directory, "session/new") != 1 || agentfixture.Count(t, fixture.Directory, "session/resume") != 1 {
		t.Fatalf("expected MCP rotation to resume the session: new=%d resume=%d",
			agentfixture.Count(t, fixture.Directory, "session/new"), agentfixture.Count(t, fixture.Directory, "session/resume"))
	}
	latest, ok := s.Get(chat.ID)
	if !ok {
		t.Fatal("chat disappeared")
	}
	if got := optionValue(latest.AgentState, "actual-speed-id"); got != false {
		t.Fatalf("continuation reset actual-speed-id to %v", got)
	}
	if got := optionValue(latest.AgentState, "effort"); got != "off" {
		t.Fatalf("continuation reset effort to %v", got)
	}

	// 手动 Prepare 携带的 config_options 同样应落库并保留其余已保存选项。
	r := localRequest("POST", "/api/chats/"+chat.ID+"/agent", strings.NewReader(`{"config_options":{"actual-speed-id":true}}`))
	r.AddCookie(cookie)
	r.Header.Set("X-CSRF-Token", csrf)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("prepare with config_options failed: %d %s", w.Code, w.Body.String())
	}
	saved, err = s.agentConfigChoices(chat.ID)
	if err != nil || len(saved) != 2 || string(saved["actual-speed-id"]) != "true" || string(saved["effort"]) != `"off"` {
		t.Fatalf("prepare config_options did not merge into saved choices: saved=%v err=%v", saved, err)
	}
	latest, _ = s.Get(chat.ID)
	if got := optionValue(latest.AgentState, "actual-speed-id"); got != true {
		t.Fatalf("prepare did not update actual-speed-id: %v", got)
	}
}

func TestACPConfigUpdateReusesIdleProcessAfterTurnAndPrepareStillRebuilds(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires an executable POSIX process fixture")
	}
	fixture := agentfixture.New(t)
	t.Setenv("HOME", fixture.Directory)
	t.Setenv("GEMINI_HOME", t.TempDir())
	profile := agent.AntigravityProfile(fixture.Binary)
	profile.Args = []string{"--spool-acp-fixture"}
	profile.Env = []string{"HOME=" + fixture.Directory, "SPOOL_TEST_ACP_FEATURES=1", "SPOOL_TEST_ACP_RESUME=1", "SPOOL_TEST_ACP_LOAD=1", `SPOOL_TEST_ACP_MESSAGE_IDS={"hello":"hello-message"}`}
	profile.RemoveEnv = []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "DEEPSEEK_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS"}
	acpRunner, err := agent.NewACPRunner(profile)
	if err != nil {
		t.Fatal(err)
	}
	runner := agent.NewRunner(agent.NewCLIRunner(), acpRunner)
	s := testStore(t)
	chat := acpStoreChat(t, s)
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, "acp-owner")
	identity, err := s.authenticate(cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), agentIdentityKey{}, identity)
	post := func(path, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := localRequest("POST", path, strings.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}

	if result, err := a.runTurn(ctx, chat.ID, "hello", nil); err != nil || result.Text != "Hello hello tail\n" {
		t.Fatalf("turn failed: result=%+v err=%v", result, err)
	}
	newBefore := agentfixture.Count(t, fixture.Directory, "session/new")
	loadBefore := agentfixture.Count(t, fixture.Directory, "session/load")
	resumeBefore := agentfixture.Count(t, fixture.Directory, "session/resume")

	// 回合刚结束后的 POST /agent/config 必须直接复用空闲进程，不再冷重启或走 session/load。
	if w := post("/api/chats/"+chat.ID+"/agent/config", `{"config_options":{"actual-speed-id":false}}`); w.Code != 200 {
		t.Fatalf("agent/config failed: %d %s", w.Code, w.Body.String())
	}
	if agentfixture.Count(t, fixture.Directory, "session/new") != newBefore ||
		agentfixture.Count(t, fixture.Directory, "session/load") != loadBefore ||
		agentfixture.Count(t, fixture.Directory, "session/resume") != resumeBefore {
		t.Fatalf("POST /agent/config rebuilt idle process: new=%d->%d load=%d->%d resume=%d->%d",
			newBefore, agentfixture.Count(t, fixture.Directory, "session/new"),
			loadBefore, agentfixture.Count(t, fixture.Directory, "session/load"),
			resumeBefore, agentfixture.Count(t, fixture.Directory, "session/resume"))
	}

	// 显式 Prepare (POST /agent) 仍必须重建进程并通过 session/load 清空之前回合的 MCP 绑定。
	if w := post("/api/chats/"+chat.ID+"/agent", `{}`); w.Code != 200 {
		t.Fatalf("explicit prepare failed: %d %s", w.Code, w.Body.String())
	}
	if agentfixture.Count(t, fixture.Directory, "session/load") != loadBefore+1 {
		t.Fatalf("explicit prepare did not run session/load: before=%d after=%d",
			loadBefore, agentfixture.Count(t, fixture.Directory, "session/load"))
	}
}
