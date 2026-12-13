package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type publicACPRunner struct {
	fakeRunner
	muACP    sync.Mutex
	hooks    map[string]agent.ACPChatHooks
	prepared int
	stopped  int
}

func (r *publicACPRunner) SetChatHooks(id string, hooks agent.ACPChatHooks) error {
	r.muACP.Lock()
	defer r.muACP.Unlock()
	if r.hooks == nil {
		r.hooks = map[string]agent.ACPChatHooks{}
	}
	r.hooks[id] = hooks
	return nil
}
func (r *publicACPRunner) Prepare(ctx context.Context, request agent.AgentRequest) (*agent.ACPStateSnapshot, error) {
	r.muACP.Lock()
	r.prepared++
	hooks := r.hooks[request.ChatID]
	r.muACP.Unlock()
	return nil, hooks.OnEvent(ctx, agent.ACPChatEvent{ChatID: request.ChatID, RootSessionID: "opaque:/root", SessionID: "opaque:/root", Generation: "generation"})
}
func (r *publicACPRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	r.muACP.Lock()
	hooks := r.hooks[request.ChatID]
	r.muACP.Unlock()
	part := chatmodel.Part{ID: "canonical", Role: "assistant", Kind: "text", Text: "public ACP reply"}
	if err := hooks.OnEvent(ctx, agent.ACPChatEvent{ChatID: request.ChatID, RootSessionID: "opaque:/root", SessionID: "opaque:/root", Generation: "generation", TurnID: request.TurnID, EntityID: "native-message", Event: agent.AgentEvent{Type: "delta", Part: &part}}); err != nil {
		return agent.AgentResult{}, err
	}
	if request.BeforeTranscript != nil {
		if err := request.BeforeTranscript(ctx); err != nil {
			return agent.AgentResult{}, err
		}
	}
	if err := emit(agent.AgentEvent{Type: "delta", Text: "public ACP reply", Part: &chatmodel.Part{ID: "different-front", Role: "assistant", Kind: "text", Text: "public ACP reply"}}); err != nil {
		return agent.AgentResult{}, err
	}
	return agent.AgentResult{SessionID: "opaque:/root", Text: "public ACP reply", Parts: []chatmodel.Part{{ID: "different-front", Role: "assistant", Kind: "text", Text: "public ACP reply"}}, PartsFinal: true}, nil
}
func (r *publicACPRunner) Stop(string) { r.muACP.Lock(); r.stopped++; r.muACP.Unlock() }

func TestACPPublicCompatibilityPreparationAndHistory(t *testing.T) {
	s := testStore(t)
	chat := acpStoreChat(t, s)
	runner := &publicACPRunner{}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { a.Close() })
	cookie, csrf := loginRequest(t, a, "acp-owner")
	request := func(method, path, body string, profiles bool) *httptest.ResponseRecorder {
		r := localRequest(method, path, strings.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		if profiles {
			r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	old := request("GET", "/api/agents", "", false)
	if old.Code != 200 || strings.Contains(old.Body.String(), "antigravity") {
		t.Fatal("old client received ACP", old.Body.String())
	}
	new := request("GET", "/api/agents", "", true)
	if new.Code != 200 || !strings.Contains(new.Body.String(), "antigravity") || !strings.Contains(new.Header().Get("Vary"), "X-Spool-Client-Capabilities") {
		t.Fatal("new catalogue missing", new.Body.String())
	}
	old = request("GET", "/api/chats/"+chat.ID, "", false)
	if old.Code != 409 || !strings.Contains(old.Body.String(), "agent_profiles_required") {
		t.Fatal("unknown identity leaked", old.Body.String())
	}
	get := request("GET", "/api/chats/"+chat.ID+"/agent", "", true)
	if get.Code != 200 || runner.prepared != 0 {
		t.Fatal("read started Agent", get.Body.String())
	}
	prepare := request("POST", "/api/chats/"+chat.ID+"/agent", `{}`, true)
	if prepare.Code != 200 || runner.prepared != 1 {
		t.Fatal("prepare failed", prepare.Code, prepare.Body.String())
	}
	identity, err := s.authenticate(cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), agentIdentityKey{}, identity)
	result, err := a.runTurn(ctx, chat.ID, "exact input", nil)
	if err != nil || result.Text != "public ACP reply" {
		t.Fatalf("run=%+v err=%v", result, err)
	}
	get = request("GET", "/api/chats/"+chat.ID, "", true)
	if get.Code != 200 {
		t.Fatal(get.Body.String())
	}
	var got chatmodel.Session
	if err = json.Unmarshal(get.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Transcript.Parts) != 2 || got.Transcript.Parts[1].ID != "canonical" || got.Transcript.Parts[1].Text != "public ACP reply" {
		t.Fatal("double persistence or missing body", get.Body.String())
	}
	bad := request("POST", "/api/chats/"+chat.ID+"/agent/config", `{"unknown":true}`, true)
	if bad.Code != http.StatusBadRequest {
		t.Fatal("unknown fields accepted", bad.Body.String())
	}
}
