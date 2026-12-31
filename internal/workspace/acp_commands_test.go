package workspace

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	"spool/internal/library"
	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

func TestACPNativeCommandsDiscoveryValidationAndExecution(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires an executable POSIX process fixture")
	}
	for _, mode := range []string{"before_response", "after_response"} {
		t.Run(mode, func(t *testing.T) {
			fixture := agentfixture.New(t)
			t.Setenv("HOME", fixture.Directory)
			t.Setenv("GEMINI_HOME", t.TempDir())
			commandsJSON := `[{"name":"usage","description":"Show usage stats"},{"name":"plan","description":"Draft a plan","input":{"hint":"task"}},{"name":"goal","description":"Manage goal"},{"name":"wiki","description":"Must be filtered"}]`
			profile := agent.AntigravityProfile(fixture.Binary)
			profile.Args = []string{"--spool-acp-fixture"}
			profile.Env = []string{
				"HOME=" + fixture.Directory,
				"SPOOL_TEST_ACP_FEATURES=1",
				"SPOOL_TEST_ACP_RESUME=1",
				"SPOOL_TEST_ACP_COMMANDS=" + commandsJSON,
			}
			if mode == "after_response" {
				profile.Env = append(profile.Env, "SPOOL_TEST_ACP_COMMANDS_AFTER_RESPONSE=1")
			}
			profile.RemoveEnv = []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "DEEPSEEK_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS"}
			acpRunner, err := agent.NewACPRunner(profile)
			if err != nil {
				t.Fatal(err)
			}
			runner := agent.NewRunner(agent.NewCLIRunner(), acpRunner)
			s := testStore(t)
			chat := acpStoreChat(t, s)
			otherChat, err := s.CreateChat(chat.UserID, chat.ProjectID, chatmodel.BackendAntigravity)
			if err != nil {
				t.Fatal(err)
			}
			// 绑定一个 Library Skill，同时验证 /api/permissions 合并与原生命令发送不被 Library header 破坏。
			boundSkills := bindLibraryForTest(t, s, chat.ProjectID, library.Entry{
				Kind:    library.KindSkill,
				Name:    "ACP Skill",
				Enabled: true,
				Skill: &library.Skill{
					Name:        "acp-skill",
					Description: "Project library skill",
					Files: []library.File{
						{Path: "SKILL.md", Content: []byte("---\nname: acp-skill\ndescription: Project library skill\n---\nFollow project guide.\n")},
					},
				},
			})
			skillCmdName := "library:" + boundSkills[0].ID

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

			permURL := "/api/permissions?project_id=" + chat.ProjectID + "&backend=" + string(chatmodel.BackendAntigravity) + "&chat_id=" + chat.ID
			otherPermURL := "/api/permissions?project_id=" + chat.ProjectID + "&backend=" + string(chatmodel.BackendAntigravity) + "&chat_id=" + otherChat.ID

			// 1. 未 Prepare 前：commands_ready == false，仅包含 Library Skill；发原生命令被拒绝，本地 /goal 端点返回 409。
			before := request("GET", permURL, "")
			if before.Code != http.StatusOK {
				t.Fatalf("permissions before prepare=%d %s", before.Code, before.Body.String())
			}
			var beforeCatalog chatmodel.PermissionCatalog
			if err := json.Unmarshal(before.Body.Bytes(), &beforeCatalog); err != nil {
				t.Fatal(err)
			}
			if beforeCatalog.CommandSource != "native" || beforeCatalog.CommandsReady == nil || *beforeCatalog.CommandsReady {
				t.Fatalf("unexpected unprepared catalog: %+v", beforeCatalog)
			}
			if len(beforeCatalog.Commands) != 1 || beforeCatalog.Commands[0].Name != skillCmdName {
				t.Fatalf("expected only library command before prepare, got %+v", beforeCatalog.Commands)
			}
			for _, prompt := range []string{"/usage", "/goal", "/wiki", "/wiki ask", "/wiki bad"} {
				w := request("POST", "/api/chats/"+chat.ID+"/messages", `{"message":"`+prompt+`"}`)
				if w.Code != http.StatusBadRequest {
					t.Fatalf("expected 400 for unprepared %q, got %d %s", prompt, w.Code, w.Body.String())
				}
			}
			if w := request("POST", "/api/chats/"+chat.ID+"/goal", `{"action":"get"}`); w.Code != http.StatusConflict {
				t.Fatalf("expected 409 for ACP /goal control endpoint, got %d %s", w.Code, w.Body.String())
			}
			if _, err := os.Stat(filepath.Join(fixture.Directory, "fixture-log.jsonl")); !os.IsNotExist(err) {
				t.Fatalf("rejected commands started fixture process: stat err=%v", err)
			}

			// 2. Prepare 的有界等待不保证通知已提交；订阅后等待真实目录 revision，不能用固定延时推断就绪。
			changes := s.changes.subscribe()
			defer changes.close()
			prep := request("POST", "/api/chats/"+chat.ID+"/agent", `{}`)
			if prep.Code != http.StatusOK {
				t.Fatalf("prepare failed: %d %s", prep.Code, prep.Body.String())
			}
			var state chatmodel.AgentState
			if err := json.Unmarshal(prep.Body.Bytes(), &state); err != nil {
				t.Fatal(err)
			}
			if !state.Capabilities.Commands {
				t.Fatalf("expected commands capability after prepare, got %+v", state)
			}
			commandsDeadline := time.NewTimer(10 * time.Second)
			defer commandsDeadline.Stop()
			for {
				current, ok := s.getSession(chat.ID)
				if ok && current.AgentState != nil && current.AgentState.CommandsRevision != "" {
					state = *current.AgentState
					break
				}
				select {
				case <-changes.wake:
					changes.take()
				case <-commandsDeadline.C:
					t.Fatalf("timed out waiting for persisted commands revision, prepared=%+v current=%+v", state, current.AgentState)
				case <-t.Context().Done():
					t.Fatal(t.Context().Err())
				}
			}
			if !state.Capabilities.Commands || state.CommandsRevision == "" {
				t.Fatalf("expected persisted commands capability and revision, got %+v", state)
			}

			// 3. /api/permissions 合并原生命令 + Library Skill，并过滤保留命令 wiki。
			after := request("GET", permURL, "")
			if after.Code != http.StatusOK {
				t.Fatalf("permissions after prepare=%d %s", after.Code, after.Body.String())
			}
			var afterCatalog chatmodel.PermissionCatalog
			if err := json.Unmarshal(after.Body.Bytes(), &afterCatalog); err != nil {
				t.Fatal(err)
			}
			if afterCatalog.CommandSource != "native" || afterCatalog.CommandsReady == nil || !*afterCatalog.CommandsReady {
				t.Fatalf("expected ready native catalog, got %+v", afterCatalog)
			}
			byName := map[string]chatmodel.SlashCommand{}
			for _, cmd := range afterCatalog.Commands {
				byName[cmd.Name] = cmd
			}
			for _, want := range []string{"usage", "plan", "goal", skillCmdName} {
				if _, ok := byName[want]; !ok {
					t.Fatalf("missing command %q in %+v", want, afterCatalog.Commands)
				}
			}
			if _, leaked := byName["wiki"]; leaked {
				t.Fatalf("reserved /wiki should not appear in ACP catalog: %+v", afterCatalog.Commands)
			}
			if byName["plan"].ArgumentHint != "task" || byName["plan"].Scope != "native" || byName["plan"].Kind != "prompt" {
				t.Fatalf("unexpected /plan metadata: %+v", byName["plan"])
			}

			// 4. 跨聊天隔离：otherChat 仍未准备，不能使用 chat 的命令目录。
			otherPerm := request("GET", otherPermURL, "")
			if otherPerm.Code != http.StatusOK {
				t.Fatalf("other permissions=%d %s", otherPerm.Code, otherPerm.Body.String())
			}
			var otherCatalog chatmodel.PermissionCatalog
			if err := json.Unmarshal(otherPerm.Body.Bytes(), &otherCatalog); err != nil {
				t.Fatal(err)
			}
			if otherCatalog.CommandsReady == nil || *otherCatalog.CommandsReady {
				t.Fatalf("commands leaked across chats: %+v", otherCatalog)
			}
			if w := request("POST", "/api/chats/"+otherChat.ID+"/messages", `{"message":"/usage"}`); w.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for /usage on unprepared otherChat, got %d %s", w.Code, w.Body.String())
			}

			// 5. 未宣告命令、无效 /wiki、带附件的原生命令仍被拒绝。
			for _, bad := range []string{"/unknown", "/wiki", "/wiki ask"} {
				if w := request("POST", "/api/chats/"+chat.ID+"/messages", `{"message":"`+bad+`"}`); w.Code != http.StatusBadRequest {
					t.Fatalf("expected 400 for %q, got %d %s", bad, w.Code, w.Body.String())
				}
			}
			var multipartBody bytes.Buffer
			mw := multipart.NewWriter(&multipartBody)
			_ = mw.WriteField("message", "/usage")
			part, _ := mw.CreateFormFile("files", "note.txt")
			_, _ = io.WriteString(part, "hello")
			_ = mw.Close()
			mr := localRequest("POST", "/api/chats/"+chat.ID+"/messages", &multipartBody)
			mr.AddCookie(cookie)
			mr.Header.Set("X-CSRF-Token", csrf)
			mr.Header.Set("Content-Type", mw.FormDataContentType())
			mr.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
			mwRec := httptest.NewRecorder()
			a.ServeHTTP(mwRec, mr)
			if mwRec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for native command with attachment, got %d %s", mwRec.Code, mwRec.Body.String())
			}

			// 6. 排队命令核验（含内置 /wiki）。
			if cmd, err := a.queuedSlashCommand(t.Context(), chat, "/goal"); err != nil || cmd.Name != "goal" || cmd.Kind != "prompt" {
				t.Fatalf("queuedSlashCommand(/goal)=(%+v, %v)", cmd, err)
			}
			if cmd, err := a.queuedSlashCommand(t.Context(), otherChat, "/wiki ask How does auth work?"); err != nil || cmd.Name != "wiki" || cmd.Kind != "prompt" || !cmd.Builtin {
				t.Fatalf("queuedSlashCommand(/wiki ask)=(%+v, %v)", cmd, err)
			}
			if _, err := a.queuedSlashCommand(t.Context(), otherChat, "/wiki"); err == nil {
				t.Fatal("queuedSlashCommand accepted incomplete /wiki")
			}
			if _, err := a.queuedSlashCommand(t.Context(), chat, "/unknown"); err == nil {
				t.Fatal("queuedSlashCommand accepted unadvertised /unknown")
			}

			// 7. 未 Prepare 的 otherChat 可以直接执行 Spool 内置 /wiki（不依赖原生目录）。
			const wikiPrompt = "/wiki ask How does auth work?"
			if w := request("POST", "/api/chats/"+otherChat.ID+"/messages", `{"message":"`+wikiPrompt+`"}`); w.Code != http.StatusAccepted {
				t.Fatalf("send %q on unprepared chat failed: %d %s", wikiPrompt, w.Code, w.Body.String())
			}
			deadline := time.Now().Add(10 * time.Second)
			for {
				latest, ok := s.Get(otherChat.ID)
				if ok && latest.Status != chatmodel.StatusRunning && len(latest.Turns) > 0 && latest.Turns[len(latest.Turns)-1].Prompt == wikiPrompt && latest.Turns[len(latest.Turns)-1].Status == chatmodel.StatusCompleted {
					if !strings.Contains(latest.Turns[len(latest.Turns)-1].Reply, "<app-context>") {
						t.Fatalf("expected expanded /wiki context in reply, got %q", latest.Turns[len(latest.Turns)-1].Reply)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("timed out waiting for %q turn completion, latest=%+v", wikiPrompt, latest)
				}
				time.Sleep(25 * time.Millisecond)
			}

			// 8. 通过 HTTP 发送 /usage 和 /goal（含 /plan 带参数）均成功执行，且不被 Spool 本地 /goal 拦截。
			for _, prompt := range []string{"/usage", "/goal", "/plan ship it"} {
				w := request("POST", "/api/chats/"+chat.ID+"/messages", `{"message":"`+prompt+`"}`)
				if w.Code != http.StatusAccepted {
					t.Fatalf("send %q failed: %d %s", prompt, w.Code, w.Body.String())
				}
				deadline := time.Now().Add(10 * time.Second)
				for {
					latest, ok := s.Get(chat.ID)
					if ok && latest.Status != chatmodel.StatusRunning && len(latest.Turns) > 0 && latest.Turns[len(latest.Turns)-1].Prompt == prompt && latest.Turns[len(latest.Turns)-1].Status == chatmodel.StatusCompleted {
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("timed out waiting for %q turn completion, latest=%+v", prompt, latest)
					}
					time.Sleep(25 * time.Millisecond)
				}
			}
			if got := agentfixture.Count(t, fixture.Directory, "session/prompt"); got != 4 {
				t.Fatalf("session/prompt count=%d want 4", got)
			}
		})
	}
}
