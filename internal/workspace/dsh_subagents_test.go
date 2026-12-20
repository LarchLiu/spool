package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type workspaceDSHSubagentRunner struct {
	fakeRunner
	tree         agent.DSHSubagentTree
	treeErr      error
	interrupt    agent.DSHSubagentInterruptResult
	interruptErr error
	selected     agent.DSHSubagentSelectModelResult
	selectErr    error
	before       func(context.Context, string, agent.AgentRequest) error
	after        func(string)
	calls        []string
	performed    []string
	lastRequest  agent.AgentRequest
	lastChild    string
	lastProvider string
	lastModel    string
	lastEffort   string
}

func (r *workspaceDSHSubagentRunner) check(ctx context.Context, action string, req agent.AgentRequest) error {
	r.calls = append(r.calls, action)
	r.lastRequest = req
	if req.BeforeTranscript == nil {
		return errors.New("missing production authorization guard")
	}
	if r.before != nil {
		if err := r.before(ctx, action, req); err != nil {
			return err
		}
	}
	if err := req.BeforeTranscript(ctx); err != nil {
		return err
	}
	r.performed = append(r.performed, action)
	if r.after != nil {
		r.after(action)
	}
	return nil
}

func (r *workspaceDSHSubagentRunner) DSHSubagents(ctx context.Context, req agent.AgentRequest) (agent.DSHSubagentTree, error) {
	if err := r.check(ctx, "get", req); err != nil {
		return agent.DSHSubagentTree{}, err
	}
	return r.tree, r.treeErr
}

func (r *workspaceDSHSubagentRunner) DSHInterruptSubagent(ctx context.Context, req agent.AgentRequest, child string) (agent.DSHSubagentInterruptResult, error) {
	r.lastChild = child
	if err := r.check(ctx, "interrupt", req); err != nil {
		return agent.DSHSubagentInterruptResult{}, err
	}
	return r.interrupt, r.interruptErr
}

func (r *workspaceDSHSubagentRunner) DSHSelectSubagentModel(ctx context.Context, req agent.AgentRequest, child, provider, model, effort string) (agent.DSHSubagentSelectModelResult, error) {
	r.lastChild, r.lastProvider, r.lastModel, r.lastEffort = child, provider, model, effort
	if err := r.check(ctx, "model", req); err != nil {
		return agent.DSHSubagentSelectModelResult{}, err
	}
	return r.selected, r.selectErr
}

type dshSubagentHTTPHarness struct {
	store   *Store
	app     *App
	chat    chatmodel.Session
	project Project
	runner  *workspaceDSHSubagentRunner
	users   map[string]User
	cookies map[string]*http.Cookie
	csrf    map[string]string
}

func newDSHSubagentHTTPHarness(t *testing.T) *dshSubagentHTTPHarness {
	t.Helper()
	t.Setenv("DSH_HOME", t.TempDir())
	s := testStore(t)
	h := &dshSubagentHTTPHarness{store: s, users: map[string]User{}, cookies: map[string]*http.Cookie{}, csrf: map[string]string{}}
	for _, name := range []string{"owner", "reader", "controller", "outsider"} {
		h.users[name] = testUser(t, s, "subagent-"+name)
	}
	p := testProject(t, s, h.users["owner"], h.users["reader"], h.users["controller"])
	p.SharedChats = true
	p.MemberAccess = map[string]string{h.users["reader"].ID: "read-only"}
	var err error
	h.project, err = s.SaveProject(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.saveAgent(AgentInfo{Backend: chatmodel.BackendDSH, Enabled: true, Installed: true}); err != nil {
		t.Fatal(err)
	}
	h.chat, err = s.CreateChat(h.users["owner"].ID, p.ID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetNativeSession(h.chat.ID, "subagent-root"); err != nil {
		t.Fatal(err)
	}
	h.chat, _ = s.getSession(h.chat.ID)
	h.runner = &workspaceDSHSubagentRunner{
		tree: agent.DSHSubagentTree{
			RootSessionID: h.chat.NativeSessionID,
			Subagents: []agent.DSHSubagent{
				{ID: "child-one", ParentID: h.chat.NativeSessionID, RootID: h.chat.NativeSessionID, Depth: 1, Name: "Worker", Mode: "continuable", Running: true, Active: true, CanInterrupt: true, CanSelectModel: true, Model: &agent.DSHSubagentModel{Provider: "deepseek", Model: "model-one"}},
				{ID: "child-two", ParentID: "child-one", RootID: h.chat.NativeSessionID, Depth: 2, Mode: "one-shot", CanInterrupt: true},
			},
			Models: []agent.DSHSubagentModelChoice{{Provider: "deepseek", Model: "model-one", DefaultEffort: "high", Efforts: []string{"high"}}},
		},
		interrupt: agent.DSHSubagentInterruptResult{ChildSessionID: "child-one", Accepted: true, Stopped: true},
		selected:  agent.DSHSubagentSelectModelResult{ChildSessionID: "child-one", Selected: agent.DSHSubagentModel{Provider: "deepseek", Model: "model-one"}},
	}
	h.app = NewApp(s, h.runner, "", "")
	t.Cleanup(func() { _ = h.app.Close() })
	for _, name := range []string{"owner", "reader", "controller", "outsider"} {
		h.cookies[name], h.csrf[name] = loginRequest(t, h.app, h.users[name].Username)
	}
	return h
}

func (h *dshSubagentHTTPHarness) request(t *testing.T, user, method, action, body string, adjust func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	r := localRequest(method, "/api/chats/"+h.chat.ID+"/"+action, strings.NewReader(body))
	if cookie := h.cookies[user]; cookie != nil {
		r.AddCookie(cookie)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", h.csrf[user])
	r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
	if adjust != nil {
		adjust(r)
	}
	w := httptest.NewRecorder()
	h.app.ServeHTTP(w, r)
	return w
}

func requireDSHSubagentStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("status=%d want=%d body=%s", w.Code, want, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("subagent response must not be cached")
	}
}

func (h *dshSubagentHTTPHarness) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := h.store.db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func TestDSHSubagentsHTTPRoundTripOpaqueChildIDs(t *testing.T) {
	h := newDSHSubagentHTTPHarness(t)
	children := []string{"child/one", "child%2Fone", "child%one", "child?query#fragment", "层/worker %", "/nested//model/"}
	h.runner.tree.Subagents = nil
	for _, child := range children {
		h.runner.tree.Subagents = append(h.runner.tree.Subagents, agent.DSHSubagent{ID: child, RootID: h.chat.NativeSessionID, CanInterrupt: true, CanSelectModel: true})
	}
	server := httptest.NewServer(h.app)
	defer server.Close()
	client := server.Client()
	client.Timeout = 5 * time.Second
	request := func(user, method, path, body string, adjust func(*http.Request)) *httptest.ResponseRecorder {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if cookie := h.cookies[user]; cookie != nil {
			r.AddCookie(cookie)
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", h.csrf[user])
		r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
		if adjust != nil {
			adjust(r)
		}
		response, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		w.Code = response.StatusCode
		w.HeaderMap = response.Header
		_, _ = w.Body.Write(data)
		return w
	}
	prefix := "/api/chats/" + h.chat.ID + "/subagents"
	w := request("owner", http.MethodGet, prefix, "", nil)
	requireDSHSubagentStatus(t, w, http.StatusOK)
	var directory agent.DSHSubagentTree
	if err := json.Unmarshal(w.Body.Bytes(), &directory); err != nil || len(directory.Subagents) != len(children) {
		t.Fatal("目录未保留 opaque 子节点 ID", w.Body.String(), err)
	}
	for i, child := range directory.Subagents {
		if child.ID != children[i] {
			t.Fatal("目录改写了 opaque 子节点 ID", child.ID)
		}
		for _, verb := range []string{"interrupt", "model"} {
			h.runner.interrupt.ChildSessionID, h.runner.selected.ChildSessionID = child.ID, child.ID
			calls := len(h.runner.calls)
			w := request("owner", http.MethodPost, prefix+"/"+url.PathEscape(child.ID)+"/"+verb, `{"provider":"deepseek","model":"model-one"}`, nil)
			requireDSHSubagentStatus(t, w, http.StatusOK)
			if h.runner.lastChild != child.ID || len(h.runner.calls) != calls+1 {
				t.Fatal("真实 HTTP 控制没有原样传递目录 ID", child.ID, h.runner.lastChild, h.runner.calls)
			}
			var result struct {
				ChildSessionID string `json:"child_session_id"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.ChildSessionID != child.ID {
				t.Fatal("真实 HTTP 回执改写了子节点 ID", w.Body.String(), err)
			}
		}
	}
	// 路由格式仍然严格：原始额外斜杠、转义操作或前缀、尾随段都不能作为控制路径。
	for _, path := range []string{
		prefix + "/child/one/interrupt", prefix + "/child%2Fone/interrupt/model",
		prefix + "/child%2Fone/%69nterrupt", prefix + "/child%2Fone/interrupt/",
		prefix + "/child%2Fone/model%2Fextra", prefix + "/%20/model", prefix + "/interrupt",
		strings.Replace(prefix, "subagents", "sub%61gents", 1) + "/child%2Fone/model",
		prefix + "%2Fchild%2Fone/model", prefix + "/",
	} {
		calls := len(h.runner.calls)
		w := request("owner", http.MethodPost, path, `{"provider":"deepseek","model":"model-one"}`, nil)
		requireDSHSubagentStatus(t, w, http.StatusNotFound)
		if len(h.runner.calls) != calls {
			t.Fatal("无效路径触达 native 控制", path)
		}
	}
	for _, tc := range []struct {
		name, user, body string
		adjust           func(*http.Request)
		want             int
	}{
		{"read-only", "reader", `{"provider":"deepseek","model":"model-one"}`, nil, http.StatusForbidden},
		{"other-chat", "outsider", `{"provider":"deepseek","model":"model-one"}`, nil, http.StatusNotFound},
		{"missing-auth", "", `{"provider":"deepseek","model":"model-one"}`, nil, http.StatusUnauthorized},
		{"missing-csrf", "owner", `{"provider":"deepseek","model":"model-one"}`, func(r *http.Request) { r.Header.Del("X-CSRF-Token") }, http.StatusForbidden},
		{"cross-origin", "owner", `{"provider":"deepseek","model":"model-one"}`, func(r *http.Request) { r.Header.Set("Origin", "https://untrusted.example") }, http.StatusForbidden},
		{"unknown-field", "owner", `{"provider":"deepseek","model":"model-one","extra":true}`, nil, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := len(h.runner.calls)
			w := request(tc.user, http.MethodPost, prefix+"/child%2Fone/model", tc.body, tc.adjust)
			requireDSHSubagentStatus(t, w, tc.want)
			if len(h.runner.calls) != calls {
				t.Fatal("opaque 路径绕过了授权、CSRF 或严格 JSON")
			}
		})
	}
}

func TestDSHSubagentsHTTPReadAndControlPermissions(t *testing.T) {
	h := newDSHSubagentHTTPHarness(t)
	for _, user := range []string{"reader", "owner", "controller"} {
		w := h.request(t, user, http.MethodGet, "subagents", "", nil)
		requireDSHSubagentStatus(t, w, http.StatusOK)
		var tree agent.DSHSubagentTree
		if err := json.Unmarshal(w.Body.Bytes(), &tree); err != nil {
			t.Fatal(err)
		}
		if tree.RootSessionID != h.chat.NativeSessionID || len(tree.Subagents) != 2 || tree.Subagents[1].ParentID != "child-one" || tree.Subagents[1].Depth != 2 || !tree.Subagents[0].Running || tree.Subagents[0].Model == nil {
			t.Fatalf("native tree semantics changed: %+v", tree)
		}
		if user == "reader" {
			if len(tree.Models) != 0 || tree.Subagents[0].CanInterrupt || tree.Subagents[0].CanSelectModel || tree.Subagents[1].CanInterrupt {
				t.Fatalf("read-only viewer received controls: %+v", tree)
			}
		} else if len(tree.Models) != 1 || !tree.Subagents[0].CanInterrupt || !tree.Subagents[0].CanSelectModel {
			t.Fatalf("read-only read mutated the shared native tree: %+v", tree)
		}
	}
	if !h.runner.tree.Subagents[0].CanInterrupt || !h.runner.tree.Subagents[0].CanSelectModel {
		t.Fatal("HTTP redaction mutated runner-owned data")
	}
	for _, user := range []string{"owner", "controller", "reader", "outsider"} {
		for _, action := range []string{"interrupt", "model"} {
			calls := len(h.runner.calls)
			w := h.request(t, user, http.MethodPost, "subagents/child-one/"+action, `{"provider":"deepseek","model":"model-one"}`, nil)
			want := http.StatusOK
			if user == "reader" {
				want = http.StatusForbidden
			} else if user == "outsider" {
				want = http.StatusNotFound
			}
			requireDSHSubagentStatus(t, w, want)
			if want != http.StatusOK && len(h.runner.calls) != calls {
				t.Fatal("unauthorized request reached native controls")
			}
		}
	}
	for _, user := range []string{"outsider", ""} {
		want := http.StatusNotFound
		if user == "" {
			want = http.StatusUnauthorized
		}
		requireDSHSubagentStatus(t, h.request(t, user, http.MethodGet, "subagents", "", nil), want)
	}
	// Ownership must not bypass a personal read-only policy.
	h.exec(t, `UPDATE project_member_own_access SET access='read-only' WHERE project_id=? AND user_id=?`, h.chat.ProjectID, h.chat.UserID)
	w := h.request(t, "owner", http.MethodGet, "subagents", "", nil)
	requireDSHSubagentStatus(t, w, http.StatusOK)
	var ownTree agent.DSHSubagentTree
	if err := json.Unmarshal(w.Body.Bytes(), &ownTree); err != nil || ownTree.Subagents[0].CanInterrupt || ownTree.Subagents[0].CanSelectModel {
		t.Fatal("read-only owner received controls", w.Body.String(), err)
	}
	requireDSHSubagentStatus(t, h.request(t, "owner", http.MethodPost, "subagents/child-one/interrupt", "", nil), http.StatusForbidden)
	// Project membership alone does not grant access when sharing is disabled.
	h.exec(t, `UPDATE projects SET shared_chats=0 WHERE id=?`, h.project.ID)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		action := "subagents"
		if method == http.MethodPost {
			action += "/child-one/interrupt"
		}
		requireDSHSubagentStatus(t, h.request(t, "controller", method, action, "", nil), http.StatusNotFound)
	}
	if req := h.runner.lastRequest; req.ChatID != h.chat.ID || req.Backend != chatmodel.BackendDSH || req.NativeSessionID != h.chat.NativeSessionID || !sameCleanPath(req.WorkingDirectory, h.project.Path) || req.Prompt != "" || req.MCP != nil {
		t.Fatalf("native request lost its source contract: %+v", req)
	}
}

func TestDSHSubagentsHTTPAuthAndCSRF(t *testing.T) {
	h := newDSHSubagentHTTPHarness(t)
	for _, tc := range []struct {
		name   string
		adjust func(*http.Request)
		want   int
	}{
		{"missing-cookie", func(r *http.Request) { r.Header.Del("Cookie") }, http.StatusUnauthorized},
		{"invalid-cookie", func(r *http.Request) { r.Header.Set("Cookie", authCookie+"=invalid") }, http.StatusUnauthorized},
		{"missing-csrf", func(r *http.Request) { r.Header.Del("X-CSRF-Token") }, http.StatusForbidden},
		{"wrong-csrf", func(r *http.Request) { r.Header.Set("X-CSRF-Token", "invalid") }, http.StatusForbidden},
		{"cross-origin", func(r *http.Request) { r.Header.Set("Origin", "https://untrusted.example") }, http.StatusForbidden},
		{"cross-site", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, http.StatusForbidden},
		{"same-origin", func(r *http.Request) { r.Header.Set("Origin", "http://"+r.Host) }, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, verb := range []string{"interrupt", "model"} {
				calls := len(h.runner.calls)
				w := h.request(t, "owner", http.MethodPost, "subagents/child-one/"+verb, `{"provider":"deepseek","model":"model-one"}`, tc.adjust)
				requireDSHSubagentStatus(t, w, tc.want)
				if tc.want != http.StatusOK && len(h.runner.calls) != calls {
					t.Fatal("auth or CSRF failure reached native controls")
				}
			}
		})
	}
}

func TestDSHSubagentsHTTPModelStrictJSONAndEffort(t *testing.T) {
	h := newDSHSubagentHTTPHarness(t)
	for _, tc := range []struct {
		name, body string
		content    string
		want       int
	}{
		{"unknown-field", `{"provider":"deepseek","model":"model-one","extra":"secret"}`, "application/json", http.StatusBadRequest},
		{"wrong-effort-field", `{"provider":"deepseek","model":"model-one","reasoningEffort":"high"}`, "application/json", http.StatusBadRequest},
		{"multiple-objects", `{"provider":"deepseek","model":"model-one"}{}`, "application/json", http.StatusBadRequest},
		{"trailing-garbage", `{"provider":"deepseek","model":"model-one"} secret`, "application/json", http.StatusBadRequest},
		{"array", `[]`, "application/json", http.StatusBadRequest},
		{"null", `null`, "application/json", http.StatusBadRequest},
		{"empty", "", "application/json", http.StatusBadRequest},
		{"missing-provider", `{"model":"model-one"}`, "application/json", http.StatusBadRequest},
		{"blank-model", `{"provider":"deepseek","model":"  "}`, "application/json", http.StatusBadRequest},
		{"wrong-type", `{"provider":"deepseek","model":"model-one","reasoning_effort":1}`, "application/json", http.StatusBadRequest},
		{"wrong-content-type", `{"provider":"deepseek","model":"model-one"}`, "text/plain", http.StatusUnsupportedMediaType},
		{"too-large", `{"provider":"` + strings.Repeat("x", chatmodel.MaxMessageBytes+16384) + `","model":"model-one"}`, "application/json", http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := len(h.runner.calls)
			w := h.request(t, "owner", http.MethodPost, "subagents/child-one/model", tc.body, func(r *http.Request) { r.Header.Set("Content-Type", tc.content) })
			requireDSHSubagentStatus(t, w, tc.want)
			if len(h.runner.calls) != calls {
				t.Fatal("invalid JSON reached native model selection")
			}
		})
	}
	for _, tc := range []struct{ name, body, effort string }{
		{"omitted-default", `{"provider":"deepseek","model":"model-one"}`, ""},
		{"empty-default", `{"provider":" deepseek ","model":" model-one ","reasoning_effort":"  "}`, ""},
		{"explicit-effort", `{"provider":"deepseek","model":"model-one","reasoning_effort":" high "}`, "high"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.runner.selected.Selected.ReasoningEffort = tc.effort
			w := h.request(t, "owner", http.MethodPost, "subagents/child-one/model", tc.body, nil)
			requireDSHSubagentStatus(t, w, http.StatusOK)
			if h.runner.lastChild != "child-one" || h.runner.lastProvider != "deepseek" || h.runner.lastModel != "model-one" || h.runner.lastEffort != tc.effort {
				t.Fatal("model request was rewritten or given an implicit effort")
			}
			var result struct {
				Selected map[string]json.RawMessage `json:"selected"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if _, present := result.Selected["reasoning_effort"]; present != (tc.effort != "") {
				t.Fatal("default reasoning effort must be omitted", w.Body.String())
			}
		})
	}
	var turns int
	if err := h.store.db.QueryRow(`SELECT COUNT(*) FROM turn_actors WHERE session_id=?`, h.chat.ID).Scan(&turns); err != nil || turns != 0 || len(h.runner.requests) != 0 {
		t.Fatal("subagent control must not create an ordinary model turn", turns, err)
	}
}

func TestDSHSubagentsHTTPErrorMappingAndRedaction(t *testing.T) {
	h := newDSHSubagentHTTPHarness(t)
	const private = "token=private-provider-secret /private/native/home"
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"unknown-child", fmt.Errorf("%w: %s", agent.ErrDSHSubagentNotFound, private), http.StatusNotFound},
		{"cross-chat-child", fmt.Errorf("%w: %s", agent.ErrDSHSubagentUnauthorized, private), http.StatusForbidden},
		{"unsupported-child", fmt.Errorf("%w: %s", agent.ErrDSHSubagentUnsupported, private), http.StatusConflict},
		{"remote-error", errors.New(private), http.StatusBadGateway},
		{"deadline", fmt.Errorf("%w: %s", context.DeadlineExceeded, private), http.StatusGatewayTimeout},
		{"disconnect", fmt.Errorf("%w: %s", context.Canceled, private), http.StatusGatewayTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, verb := range []string{"interrupt", "model"} {
				h.runner.interruptErr, h.runner.selectErr = tc.err, tc.err
				w := h.request(t, "owner", http.MethodPost, "subagents/foreign-child/"+verb, `{"provider":"deepseek","model":"model-one"}`, nil)
				requireDSHSubagentStatus(t, w, tc.want)
				if h.runner.lastChild != "foreign-child" || strings.Contains(w.Body.String(), private) || strings.Contains(w.Body.String(), "selected") || strings.Contains(w.Body.String(), `"stopped":true`) {
					t.Fatal("runner error leaked diagnostics or success", w.Body.String())
				}
			}
		})
	}
	h.runner.treeErr = errors.New(private)
	w := h.request(t, "owner", http.MethodGet, "subagents", "", nil)
	requireDSHSubagentStatus(t, w, http.StatusBadGateway)
	if strings.Contains(w.Body.String(), private) || strings.Contains(w.Body.String(), "child-one") {
		t.Fatal("failed discovery leaked native data", w.Body.String())
	}
}

func TestDSHSubagentsHTTPUnconfirmedResults(t *testing.T) {
	h := newDSHSubagentHTTPHarness(t)
	for _, tc := range []struct {
		name     string
		accepted bool
		err      error
	}{
		{"accepted-stop-unconfirmed", true, fmt.Errorf("%w: private-native-error", agent.ErrDSHSubagentStopUnconfirmed)},
		{"rejected-stop-unconfirmed", false, agent.ErrDSHSubagentStopUnconfirmed},
		{"accepted-disconnect", true, errors.New("private-native-disconnect")},
		{"accepted-without-confirmation", true, nil},
		{"rejected-without-error", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.runner.interrupt = agent.DSHSubagentInterruptResult{ChildSessionID: "child-one", Accepted: tc.accepted, Stopped: false}
			h.runner.interruptErr = tc.err
			w := h.request(t, "owner", http.MethodPost, "subagents/child-one/interrupt", "", nil)
			requireDSHSubagentStatus(t, w, http.StatusGatewayTimeout)
			var result struct {
				Code           string `json:"code"`
				ChildSessionID string `json:"child_session_id"`
				Accepted       *bool  `json:"accepted"`
				Stopped        *bool  `json:"stopped"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Code != "subagent_stop_unconfirmed" || result.ChildSessionID != "child-one" || result.Accepted == nil || *result.Accepted != tc.accepted || result.Stopped == nil || *result.Stopped || strings.Contains(w.Body.String(), "private-native") {
				t.Fatal("unconfirmed interrupt lost its receipt or claimed a stop", w.Body.String(), err)
			}
		})
	}
	for _, err := range []error{fmt.Errorf("%w: private-native-error", agent.ErrDSHSubagentModelUnconfirmed), nil} {
		h.runner.selected = agent.DSHSubagentSelectModelResult{}
		h.runner.selectErr = err
		w := h.request(t, "owner", http.MethodPost, "subagents/child-one/model", `{"provider":"deepseek","model":"model-one"}`, nil)
		requireDSHSubagentStatus(t, w, http.StatusBadGateway)
		var result map[string]json.RawMessage
		if decodeErr := json.Unmarshal(w.Body.Bytes(), &result); decodeErr != nil || string(result["code"]) != `"subagent_model_unconfirmed"` || len(result["selected"]) != 0 || strings.Contains(w.Body.String(), "private-native") {
			t.Fatal("unconfirmed model selection claimed success", w.Body.String(), decodeErr)
		}
	}
}

func TestDSHSubagentsHTTPPathsPendingAndCompatibility(t *testing.T) {
	h := newDSHSubagentHTTPHarness(t)
	for _, tc := range []struct {
		method, action string
		want           int
	}{
		{http.MethodPost, "subagents", http.StatusMethodNotAllowed},
		{http.MethodHead, "subagents", http.StatusMethodNotAllowed},
		{http.MethodGet, "subagents/child-one/interrupt", http.StatusMethodNotAllowed},
		{http.MethodPut, "subagents/child-one/model", http.StatusMethodNotAllowed},
		{http.MethodPost, "subagents/child-one", http.StatusNotFound},
		{http.MethodPost, "subagents//interrupt", http.StatusNotFound},
		{http.MethodPost, "subagents/child-one/unknown", http.StatusNotFound},
		{http.MethodPost, "subagents/child-one/interrupt/extra", http.StatusNotFound},
		{http.MethodPost, "subagents/child-one/model/extra", http.StatusNotFound},
	} {
		t.Run(tc.method+"-"+tc.action, func(t *testing.T) {
			requireDSHSubagentStatus(t, h.request(t, "owner", tc.method, tc.action, `{}`, nil), tc.want)
			if len(h.runner.calls) != 0 {
				t.Fatal("invalid path or method reached native runner")
			}
		})
	}
	w := h.request(t, "owner", http.MethodGet, "subagents", "", func(r *http.Request) { r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1") })
	requireDSHSubagentStatus(t, w, http.StatusConflict)
	if !strings.Contains(w.Body.String(), "dsh_native_required") || len(h.runner.calls) != 0 {
		t.Fatal("legacy client bypassed native capability negotiation")
	}
	h.runner.tree.Subagents = nil
	w = h.request(t, "owner", http.MethodGet, "subagents", "", nil)
	requireDSHSubagentStatus(t, w, http.StatusOK)
	if !strings.Contains(w.Body.String(), `"subagents":[]`) {
		t.Fatal("empty native tree must be an array", w.Body.String())
	}
	h.exec(t, `UPDATE sessions SET native_session_id='' WHERE id=?`, h.chat.ID)
	calls := len(h.runner.calls)
	w = h.request(t, "owner", http.MethodGet, "subagents", "", nil)
	requireDSHSubagentStatus(t, w, http.StatusOK)
	if !strings.Contains(w.Body.String(), `"root_session_id":""`) || !strings.Contains(w.Body.String(), `"subagents":[]`) || len(h.runner.calls) != calls {
		t.Fatal("pending root must not trigger native discovery", w.Body.String())
	}
	for _, verb := range []string{"interrupt", "model"} {
		requireDSHSubagentStatus(t, h.request(t, "owner", http.MethodPost, "subagents/child-one/"+verb, `{}`, nil), http.StatusNotFound)
	}
	if len(h.runner.calls) != calls {
		t.Fatal("pending root reached a native control")
	}
	// An older runner lacking the optional interface must still support ordinary
	// chat reads. No new request field is required by existing routes.
	h.app.runner = &fakeRunner{}
	w = h.request(t, "owner", http.MethodGet, "", "", nil)
	requireDSHSubagentStatus(t, w, http.StatusOK)
	w = h.request(t, "owner", http.MethodGet, "subagents", "", nil)
	requireDSHSubagentStatus(t, w, http.StatusOK)
	h.exec(t, `UPDATE sessions SET native_session_id=? WHERE id=?`, h.chat.NativeSessionID, h.chat.ID)
	for _, tc := range []struct{ method, action string }{{http.MethodGet, "subagents"}, {http.MethodPost, "subagents/child-one/interrupt"}, {http.MethodPost, "subagents/child-one/model"}} {
		requireDSHSubagentStatus(t, h.request(t, "owner", tc.method, tc.action, `{}`, nil), http.StatusServiceUnavailable)
	}
}

func TestDSHSubagentsHTTPSourceAndWorkflowBoundaries(t *testing.T) {
	for _, kind := range []string{"changed-home", "missing-binding", "changed-binding", "disabled", "automation", "project-plugin", "local-session", "local-child", "remote-delegation", "archived"} {
		t.Run(kind, func(t *testing.T) {
			h := newDSHSubagentHTTPHarness(t)
			want := http.StatusConflict
			switch kind {
			case "changed-home":
				t.Setenv("DSH_HOME", t.TempDir())
			case "missing-binding":
				h.exec(t, `DELETE FROM dsh_chat_bindings WHERE chat_id=?`, h.chat.ID)
			case "changed-binding":
				h.exec(t, `UPDATE dsh_chat_bindings SET source='other-home' WHERE chat_id=?`, h.chat.ID)
			case "disabled":
				if err := h.store.saveAgent(AgentInfo{Backend: chatmodel.BackendDSH, Enabled: false, Installed: true}); err != nil {
					t.Fatal(err)
				}
			case "automation":
				h.exec(t, `INSERT INTO automation_chats(session_id,project_id) VALUES(?,?)`, h.chat.ID, h.project.ID)
			case "project-plugin":
				h.exec(t, `INSERT INTO project_plugin_chats(session_id,plugin_id) VALUES(?,'tasks')`, h.chat.ID)
			case "local-session":
				h.exec(t, `INSERT INTO project_local_sharing(project_id,enabled) VALUES(?,1) ON CONFLICT(project_id) DO UPDATE SET enabled=1`, h.project.ID)
				h.exec(t, `INSERT INTO local_sessions(session_id,visible,directory) VALUES(?,1,?)`, h.chat.ID, h.project.Path)
			case "local-child":
				h.exec(t, `INSERT INTO local_delegation_chats(chat_id,origin_chat,user_id) VALUES(?,?,?)`, h.chat.ID, "parent-chat", h.chat.UserID)
			case "remote-delegation":
				h.exec(t, `INSERT INTO federation_agent_tasks(id,peer_id,subject,origin_chat,origin_turn,request_id,fingerprint,chat_id,state,body,created_at) VALUES('task','remote-peer','subject','origin','turn','request','fingerprint',?,'running','{}',1)`, h.chat.ID)
			case "archived":
				h.store.nativeMu.Lock()
				h.store.nativeSessions = map[string]agent.LocalSession{string(chatmodel.BackendDSH) + ":" + h.chat.NativeSessionID: {Archived: true}}
				h.store.nativeMu.Unlock()
				want = http.StatusNotFound
			}
			for _, tc := range []struct{ method, action string }{{http.MethodGet, "subagents"}, {http.MethodPost, "subagents/child-one/interrupt"}, {http.MethodPost, "subagents/child-one/model"}} {
				w := h.request(t, "owner", tc.method, tc.action, `{"provider":"deepseek","model":"model-one"}`, nil)
				requireDSHSubagentStatus(t, w, want)
				if len(h.runner.calls) != 0 {
					t.Fatal("ineligible source reached native subagents", kind)
				}
			}
		})
	}
}

func TestDSHSubagentsHTTPRevalidatesBeforeNativeAndBeforeResponse(t *testing.T) {
	for _, phase := range []string{"before-native", "before-response"} {
		for _, kind := range []string{"logout", "expired-auth", "disabled-user", "removed-member", "changed-home", "changed-binding", "changed-native-session", "changed-directory", "automation"} {
			for _, action := range []string{"get", "interrupt", "model"} {
				t.Run(phase+"/"+kind+"/"+action, func(t *testing.T) {
					h := newDSHSubagentHTTPHarness(t)
					want := http.StatusConflict
					mutate := func(string) {
						switch kind {
						case "logout":
							if err := h.store.logout(tokenHash(h.cookies["owner"].Value)); err != nil {
								t.Fatal(err)
							}
						case "expired-auth":
							h.exec(t, `UPDATE auth_sessions SET expires_at=0 WHERE token_hash=?`, tokenHash(h.cookies["owner"].Value))
						case "disabled-user":
							h.exec(t, `UPDATE users SET disabled=1 WHERE id=?`, h.chat.UserID)
						case "removed-member":
							h.exec(t, `DELETE FROM project_members WHERE project_id=? AND user_id=?`, h.project.ID, h.chat.UserID)
						case "changed-home":
							t.Setenv("DSH_HOME", t.TempDir())
						case "changed-binding":
							h.exec(t, `DELETE FROM dsh_chat_bindings WHERE chat_id=?`, h.chat.ID)
						case "changed-native-session":
							h.exec(t, `UPDATE sessions SET native_session_id='new-root' WHERE id=?`, h.chat.ID)
						case "changed-directory":
							h.exec(t, `INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, h.chat.ID, t.TempDir())
						case "automation":
							h.exec(t, `INSERT INTO automation_chats(session_id,project_id) VALUES(?,?)`, h.chat.ID, h.project.ID)
						}
					}
					if kind == "logout" || kind == "expired-auth" || kind == "disabled-user" || kind == "removed-member" {
						want = http.StatusForbidden
					}
					if phase == "before-native" {
						h.runner.before = func(_ context.Context, action string, _ agent.AgentRequest) error { mutate(action); return nil }
					} else {
						h.runner.after = mutate
					}
					method, path := http.MethodGet, "subagents"
					if action != "get" {
						method, path = http.MethodPost, "subagents/child-one/"+action
					}
					w := h.request(t, "owner", method, path, `{"provider":"deepseek","model":"model-one"}`, nil)
					requireDSHSubagentStatus(t, w, want)
					if strings.Contains(w.Body.String(), "child-one") || strings.Contains(w.Body.String(), "selected") || strings.Contains(w.Body.String(), `"stopped":true`) {
						t.Fatal("revoked or changed conversation leaked native results", w.Body.String())
					}
					if len(h.runner.calls) != 1 || len(h.runner.performed) != map[string]int{"before-native": 0, "before-response": 1}[phase] {
						t.Fatal("authorization guard did not run at the expected boundary", h.runner.calls, h.runner.performed)
					}
				})
			}
		}
	}
}

func TestDSHSubagentsHTTPReadOnlyDowngradeDuringRequest(t *testing.T) {
	for _, action := range []string{"get", "interrupt", "model"} {
		t.Run(action, func(t *testing.T) {
			h := newDSHSubagentHTTPHarness(t)
			h.runner.after = func(string) {
				h.exec(t, `UPDATE project_member_own_access SET access='read-only' WHERE project_id=? AND user_id=?`, h.project.ID, h.chat.UserID)
			}
			method, path, want := http.MethodGet, "subagents", http.StatusOK
			if action != "get" {
				method, path, want = http.MethodPost, "subagents/child-one/"+action, http.StatusForbidden
			}
			w := h.request(t, "owner", method, path, `{"provider":"deepseek","model":"model-one"}`, nil)
			requireDSHSubagentStatus(t, w, want)
			if action == "get" {
				var tree agent.DSHSubagentTree
				if err := json.Unmarshal(w.Body.Bytes(), &tree); err != nil || tree.Subagents[0].CanInterrupt || tree.Subagents[0].CanSelectModel || len(tree.Models) != 0 {
					t.Fatal("late read-only policy was ignored", w.Body.String(), err)
				}
			}
		})
	}
}

func TestDSHSubagentsHTTPBoundsAndCancelsRunnerCalls(t *testing.T) {
	h := newDSHSubagentHTTPHarness(t)
	for _, action := range []string{"get", "interrupt", "model"} {
		t.Run(action, func(t *testing.T) {
			h.runner.before = func(ctx context.Context, _ string, _ agent.AgentRequest) error {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > dshSubagentRequestTimeout {
					t.Fatal("native HTTP call has no bounded deadline")
				}
				return nil
			}
			method, path := http.MethodGet, "subagents"
			if action != "get" {
				method, path = http.MethodPost, "subagents/child-one/"+action
			}
			requireDSHSubagentStatus(t, h.request(t, "owner", method, path, `{"provider":"deepseek","model":"model-one"}`, nil), http.StatusOK)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
			defer cancel()
			h.runner.before = func(callCtx context.Context, _ string, _ agent.AgentRequest) error {
				deadline, _ := callCtx.Deadline()
				parentDeadline, _ := ctx.Deadline()
				if !deadline.Equal(parentDeadline) {
					t.Fatal("HTTP request deadline was extended")
				}
				<-callCtx.Done()
				return callCtx.Err()
			}
			w := h.request(t, "owner", method, path, `{"provider":"deepseek","model":"model-one"}`, func(r *http.Request) { *r = *r.WithContext(ctx) })
			requireDSHSubagentStatus(t, w, http.StatusGatewayTimeout)
			if strings.Contains(w.Body.String(), "selected") || strings.Contains(w.Body.String(), `"stopped":true`) {
				t.Fatal("canceled native call claimed success", w.Body.String())
			}
		})
	}
	// Cancellation after native acceptance must retain the receipt, not turn it
	// into a generic timeout that clients might mistake for an unsent request.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.runner.before = nil
	h.runner.after = func(string) { cancel() }
	h.runner.interrupt = agent.DSHSubagentInterruptResult{ChildSessionID: "child-one", Accepted: true}
	h.runner.interruptErr = context.Canceled
	w := h.request(t, "owner", http.MethodPost, "subagents/child-one/interrupt", "", func(r *http.Request) { *r = *r.WithContext(ctx) })
	requireDSHSubagentStatus(t, w, http.StatusGatewayTimeout)
	if !strings.Contains(w.Body.String(), `"accepted":true`) || !strings.Contains(w.Body.String(), `"stopped":false`) || !strings.Contains(w.Body.String(), `"code":"subagent_stop_unconfirmed"`) {
		t.Fatal("accepted interrupt lost its receipt on cancellation", w.Body.String())
	}
}
