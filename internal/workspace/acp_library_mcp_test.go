package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"spool/internal/agent"
	"spool/internal/library"
	chatmodel "spool/internal/model"
)

type libraryACPRunner struct {
	publicACPRunner
	work func(context.Context, agent.AgentRequest) (agent.AgentResult, error)
}

func (r *libraryACPRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	return r.work(ctx, request)
}

func acpLibraryRequest(a *App, method, path, body string, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
	request := localRequest(method, path, strings.NewReader(body))
	request.AddCookie(cookie)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-CSRF-Token", csrf)
	request.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
	response := httptest.NewRecorder()
	a.ServeHTTP(response, request)
	return response
}

func acpLibraryHTTPEntry(name string) library.Entry {
	return library.Entry{Kind: library.KindMCP, Name: name, Enabled: true, MCP: &library.MCPConfig{Transport: "http", URL: "http://127.0.0.1:1/mcp", Headers: map[string]string{"X-Arbitrary": name + "-private"}}}
}

func TestACPLibraryHTTPSelectionsProductionGrantsAndRefresh(t *testing.T) {
	s := testStore(t)
	chat := acpStoreChat(t, s)
	bound := bindLibraryForTest(t, s, chat.ProjectID, acpLibraryHTTPEntry("default"))[0]
	extra, err := s.SaveLibraryItem(acpLibraryHTTPEntry("extra"))
	if err != nil {
		t.Fatal(err)
	}
	runner := &libraryACPRunner{}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, "acp-owner")
	transport := federationCodeModeFixture{remoteFixture: remoteFixture{a: a}}
	call := map[string]any{"name": "execute", "arguments": map[string]string{"code": `return await api.call("federation.projects", {query:""});`}}
	var mu sync.Mutex
	var requests []agent.AgentRequest
	runner.work = func(ctx context.Context, request agent.AgentRequest) (agent.AgentResult, error) {
		mu.Lock()
		index := len(requests)
		requests = append(requests, request)
		mu.Unlock()
		if request.MCP == nil {
			return agent.AgentResult{}, errors.New("缺少独立 Spool MCP")
		}
		if response := transport.rpc(ctx, request.MCP.Token, "initialize", map[string]any{}); response.Code != 200 {
			return agent.AgentResult{}, errors.New("受限握手失败")
		}
		if index == 0 {
			if response := transport.rpc(ctx, request.MCP.Token, "tools/call", call); response.Code != 401 {
				return agent.AgentResult{}, errors.New("准备期间业务 grant 已激活")
			}
		}
		if err := request.BeforeTranscript(ctx); err != nil {
			return agent.AgentResult{}, err
		}
		if index == 0 {
			response := transport.rpc(ctx, request.MCP.Token, "tools/call", call)
			var decoded federationCodeModeResponse
			if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &decoded) != nil || len(decoded.Error) != 0 || decoded.Result.IsError {
				return agent.AgentResult{}, errors.New("生产 Code Mode dispatcher 调用失败")
			}
		}
		runner.muACP.Lock()
		hooks := runner.hooks[request.ChatID]
		runner.muACP.Unlock()
		part := chatmodel.Part{ID: "library-" + request.TurnID, Role: "assistant", Kind: "text", Text: "HTTP resources ready"}
		if err := hooks.OnEvent(ctx, agent.ACPChatEvent{ChatID: request.ChatID, RootSessionID: "http-library:/root", SessionID: "http-library:/root", Generation: "library-generation", TurnID: request.TurnID, EntityID: "reply-" + request.TurnID, Event: agent.AgentEvent{Type: "delta", Part: &part}}); err != nil {
			return agent.AgentResult{}, err
		}
		return agent.AgentResult{SessionID: "http-library:/root", Text: part.Text}, nil
	}
	endpoint := "/api/chats/" + chat.ID + "/library-mcps"
	selectItem := func(id string, selected bool) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"id": id, "selected": selected})
		if response := acpLibraryRequest(a, "PUT", endpoint, string(body), cookie, csrf); response.Code != 200 {
			t.Fatal(response.Code, response.Body.String())
		}
	}
	run := func(want []string) {
		t.Helper()
		if response := acpLibraryRequest(a, "POST", "/api/chats/"+chat.ID+"/messages", `{"message":"check HTTP resources"}`, cookie, csrf); response.Code != 202 {
			t.Fatal(response.Code, response.Body.String())
		}
		a.turns.Wait()
		mu.Lock()
		request := requests[len(requests)-1]
		mu.Unlock()
		var got []string
		for _, entry := range request.Library.MCPs {
			got = append(got, entry.ID)
		}
		if !slices.Equal(got, want) || len(want) != 0 && request.Library.Revision == "" {
			t.Fatal("未执行当前实际选择", got, want)
		}
		latest, _ := s.Get(chat.ID)
		if latest.Turns[len(latest.Turns)-1].Status != chatmodel.StatusCompleted {
			t.Fatal("HTTP 选择未完成", latest.Turns[len(latest.Turns)-1].Error)
		}
		if response := transport.rpc(t.Context(), request.MCP.Token, "initialize", map[string]any{}); response.Code != 401 {
			t.Fatal("回合结束未永久撤销 token")
		}
	}
	run([]string{bound.ID})
	selectItem(extra.ID, true)
	selectItem(bound.ID, false)
	run([]string{extra.ID})
	selectItem(extra.ID, false)
	run(nil)
	if response := acpLibraryRequest(a, "DELETE", endpoint, "", cookie, csrf); response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	run([]string{bound.ID})
	bound.Enabled = false
	if _, err := s.SaveLibraryItem(bound); err != nil {
		t.Fatal(err)
	}
	run(nil)
	mu.Lock()
	defer mu.Unlock()
	seen := map[string]bool{}
	for _, request := range requests {
		if seen[request.MCP.Token] {
			t.Fatal("Spool token 被跨回合复用")
		}
		seen[request.MCP.Token] = true
		if response := transport.rpc(t.Context(), request.MCP.Token, "tools/call", call); response.Code != 401 {
			t.Fatal("旧 token 被后续回合复活")
		}
	}
	if requests[len(requests)-1].Library.Revision == requests[0].Library.Revision {
		t.Fatal("停用未更新资源版本")
	}
}

func TestACPLibraryHTTPRechecksBeforePromptAndApproval(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		approval bool
	}{{"停用", false}, {"删除", false}, {"凭据轮换", false}, {"来源退出", false}, {"审批前资源轮换", true}} {
		t.Run(scenario.name, func(t *testing.T) {
			s := testStore(t)
			chat := acpStoreChat(t, s)
			entry := bindLibraryForTest(t, s, chat.ProjectID, acpLibraryHTTPEntry("current"))[0]
			runner := &libraryACPRunner{}
			a := NewApp(s, runner, "", "")
			t.Cleanup(func() { _ = a.Close() })
			cookie, csrf := loginRequest(t, a, "acp-owner")
			transport := federationCodeModeFixture{remoteFixture: remoteFixture{a: a}}
			var token string
			var gateErr error
			runner.work = func(ctx context.Context, request agent.AgentRequest) (agent.AgentResult, error) {
				token = request.MCP.Token
				if len(request.Library.MCPs) != 1 || request.Library.MCPs[0].ID != entry.ID {
					return agent.AgentResult{}, errors.New("准入时没有解析实际资源")
				}
				if scenario.approval {
					if err := request.BeforeTranscript(ctx); err != nil {
						return agent.AgentResult{}, err
					}
				}
				var err error
				switch scenario.name {
				case "停用":
					entry.Enabled = false
					_, err = s.SaveLibraryItem(entry)
				case "删除":
					projects, loadErr := s.Projects()
					if loadErr != nil {
						return agent.AgentResult{}, loadErr
					}
					for _, project := range projects {
						if project.ID == chat.ProjectID {
							project.LibraryBindings = &library.Bindings{MCPs: []string{}, Skills: []string{}}
							if _, err = s.SaveProject(project); err != nil {
								return agent.AgentResult{}, err
							}
						}
					}
					err = s.DeleteLibraryItem(entry.ID)
				case "来源退出":
					identity := ctx.Value(agentIdentityKey{}).(authIdentity)
					err = s.logout(identity.TokenHash)
				default:
					entry.MCP.Headers["X-Arbitrary"] = "rotated-private"
					_, err = s.SaveLibraryItem(entry)
				}
				if err != nil {
					return agent.AgentResult{}, err
				}
				if scenario.approval {
					_, gateErr = request.Approve(ctx, chatmodel.ApprovalRequest{ID: chatmodel.NewID(), Title: "工具审批"})
				} else {
					gateErr = request.BeforeTranscript(ctx)
				}
				if gateErr == nil {
					return agent.AgentResult{}, errors.New("变更未阻止 prompt/审批")
				}
				return agent.AgentResult{}, gateErr
			}
			if response := acpLibraryRequest(a, "POST", "/api/chats/"+chat.ID+"/messages", `{"message":"prepare resources"}`, cookie, csrf); response.Code != 202 {
				t.Fatal(response.Code, response.Body.String())
			}
			a.turns.Wait()
			if token == "" || gateErr == nil {
				t.Fatal("未到达资源复核门控")
			}
			if response := transport.rpc(t.Context(), token, "initialize", map[string]any{}); response.Code != 401 {
				t.Fatal("失败路径保留了 Spool token")
			}
			latest, _ := s.Get(chat.ID)
			if latest.Turns[len(latest.Turns)-1].Status == chatmodel.StatusCompleted {
				t.Fatal("资源变更仍被标为完成")
			}
		})
	}
}

func TestACPLibraryNativeHistoryRequiresValidSourceAdmission(t *testing.T) {
	s, _, _, chat, _ := nativeAgyStore(t, 1)
	runner := &publicACPRunner{}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	_, identity, err := s.login("agy-history-owner", "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE local_sessions SET directory=? WHERE session_id=?`, t.TempDir(), chat.ID); err != nil {
		t.Fatal(err)
	}
	request := localRequest("POST", "/api/chats/"+chat.ID+"/agent", strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	a.acpAgentResponse(response, request, identity, chat, "agent")
	if response.Code != 403 || runner.prepared != 0 {
		t.Fatal("invalid native source prepared", response.Code, response.Body.String())
	}
	if err := a.validateACPInput(chat, messageInput{Message: "continue"}, chatmodel.CodexOptions{}); err != nil {
		t.Fatal("valid ordinary input has an agy-only local gate", err)
	}
	if err := a.startTurnWithInput(chat, messageInput{Message: "continue", userID: identity.User.ID, agentIdentity: &identity}, chatmodel.CodexOptions{}); err == nil {
		t.Fatal("invalid native source submitted")
	}
}
