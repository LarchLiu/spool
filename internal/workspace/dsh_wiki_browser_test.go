package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// 只替换原生 runner；Wiki 页面、HTTP、scope guard、审批和存储均使用生产路径。
// Cookie／mux 与原 pending 的恢复另由真实 rc.3 安装包测试覆盖。
type dshWikiBrowserRunner struct {
	*dshWorkflowTestRunner
	actions chan string
	steers  chan agent.SteerRequest
	runs    atomic.Int32
}

func (r *dshWikiBrowserRunner) Steer(ctx context.Context, q agent.SteerRequest) error {
	if q.BeforeSend == nil {
		return fmt.Errorf("missing Wiki delivery guard")
	}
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

func (r *dshWikiBrowserRunner) Run(ctx context.Context, q agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if err := q.BeforeTranscript(ctx); err != nil {
		return agent.AgentResult{}, err
	}
	turn := fmt.Sprintf("wiki-browser-turn-%d", r.runs.Add(1))
	const native = "wiki:browser/session"
	state := func(recovering bool) error {
		value := &chatmodel.AgentState{Connected: !recovering, NativeSessionID: native, Status: "ready", ConfigOptions: []chatmodel.AgentConfigOption{}}
		if recovering {
			value.Status = "recovering"
		}
		r.dshMu.Lock()
		r.state = value
		r.dshMu.Unlock()
		return emit(agent.AgentEvent{Type: "session", SessionID: native, WorkingDirectory: q.WorkingDirectory, AgentState: value})
	}
	publicQuestion := func(prompt string) string {
		var payload struct {
			Question string `json:"question"`
		}
		if json.Unmarshal([]byte(prompt), &payload) != nil {
			return prompt
		}
		return "Wiki question:\n" + payload.Question
	}
	parts := []chatmodel.Part{{ID: turn + "-input", Role: "user", Kind: "text", Text: publicQuestion(q.Prompt)}}
	r.dshMu.Lock()
	prefix, prior := slices.Clone(r.history.Parts), slices.Clone(r.history.Turns)
	r.dshMu.Unlock()
	saveHistory := func(status chatmodel.SessionStatus) {
		finished := int64(0)
		if status != chatmodel.StatusRunning {
			finished = time.Now().UnixMilli()
		}
		r.dshMu.Lock()
		r.history.SessionID, r.history.WorkingDirectory, r.history.Version, r.history.Status = native, q.WorkingDirectory, chatmodel.NewID(), "available"
		r.history.Parts = append(slices.Clone(prefix), parts...)
		r.history.Turns = append(slices.Clone(prior), chatmodel.Turn{ID: turn, NativeTurnID: turn, PartStart: len(prefix), InputEnd: len(prefix) + 1, PartEnd: len(prefix) + len(parts), Status: status, FinishedAt: finished})
		r.dshMu.Unlock()
	}
	saveHistory(chatmodel.StatusRunning)
	if err := state(false); err != nil {
		return agent.AgentResult{}, err
	}
	if err := emit(agent.AgentEvent{Type: "turn", TurnID: turn}); err != nil {
		return agent.AgentResult{}, err
	}
	for {
		select {
		case <-ctx.Done():
			saveHistory(chatmodel.StatusStopped)
			return agent.AgentResult{SessionID: native, TurnID: turn}, ctx.Err()
		case steer := <-r.steers:
			part := chatmodel.Part{ID: "wiki-browser-steer-" + steer.ID, InputID: "wiki-browser-steer-" + steer.ID, NativeTurnID: turn, Role: "user", Kind: "text", Text: publicQuestion(steer.Prompt)}
			parts = append(parts, part)
			saveHistory(chatmodel.StatusRunning)
			if err := emit(agent.AgentEvent{Type: "steered", SteerID: steer.ID, Part: &part}); err != nil {
				return agent.AgentResult{}, err
			}
		case action := <-r.actions:
			if action == "recover" {
				if err := state(true); err != nil {
					return agent.AgentResult{}, err
				}
				continue
			}
			if err := state(false); err != nil {
				return agent.AgentResult{}, err
			}
			answer, err := q.Approve(ctx, chatmodel.ApprovalRequest{ID: "native-recovered-approval", Title: "Recovered Wiki approval", Decisions: []chatmodel.ApprovalDecision{{ID: "allow", Label: "Continue", Kind: "approve"}, {ID: "deny", Label: "Deny", Kind: "deny"}}})
			if err != nil {
				return agent.AgentResult{}, err
			}
			if !answer.Allow && answer.Decision != "allow" {
				return agent.AgentResult{}, fmt.Errorf("recovered approval was not granted")
			}
			const text = "Wiki answer after recovery.\n\n```intelligent-ui\n" +
				`export default function Answer() {
  const [count, setCount] = useValue("wiki-http-count", 0);
  return <Button label={"Wiki answer local " + count} onClick={() => setCount(count + 1)} />;
}` + "\n```\n"
			answerPart := chatmodel.Part{ID: turn + "-answer", Role: "assistant", Kind: "text", Text: text, TextOrigin: chatmodel.TextOriginModel}
			parts = append(parts, answerPart)
			saveHistory(chatmodel.StatusCompleted)
			if err := emit(agent.AgentEvent{Type: "delta", Text: text, Part: &answerPart}); err != nil {
				return agent.AgentResult{}, err
			}
			return agent.AgentResult{SessionID: native, TurnID: turn, NativeTurnIDs: []string{turn}, Text: text}, nil
		}
	}
}

func TestDSHWikiRecoveryBrowser(t *testing.T) {
	chrome := os.Getenv("CHROME_BIN")
	if chrome == "" {
		t.Skip("需要 CHROME_BIN 与已构建的 frontend")
	}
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
	markdown := "# Overview\n\nSnapshot facts.\n\n" +
		"```intelligent-ui\n" +
		`export default function Example() {
  const [count, setCount] = useValue("wiki-http-count", 0);
  return <Button label={"Wiki local " + count} onClick={() => setCount(count + 1)} />;
}` + "\n```\n\nSnapshot facts remain readable.\n"
	if err := os.WriteFile(filepath.Join(root, "index.md"), []byte(markdown), 0600); err != nil {
		t.Fatal(err)
	}
	runner := &dshWikiBrowserRunner{dshWorkflowTestRunner: newDSHWorkflowTestRunner(""), actions: make(chan string, 1), steers: make(chan agent.SteerRequest, 1)}
	app := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = app.Close() })
	cookie, csrf := loginRequest(t, app, "dsh-owner")
	base := "/api/project-plugins/" + project.ID + "/wiki/conversations"
	created := dshWorkflowAPIRequest(app, http.MethodPost, base, `{"backend":"deepseek-harness"}`, cookie, csrf)
	var chat chatmodel.Session
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &chat) != nil {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	probe, err := os.ReadFile("testdata/dsh-wiki-browser.js")
	if err != nil {
		t.Fatal(err)
	}
	reports := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/smoke/login":
			http.SetCookie(w, cookie)
			http.Redirect(w, request, "/wiki.html?project="+project.ID+"&account="+ordinary.UserID+"&conversation="+chat.ID, http.StatusFound)
		case "/smoke/preferences.js":
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = w.Write([]byte(`localStorage.setItem("spool.ui-preferences.v1",JSON.stringify({theme:"dark",language:"en"}));`))
		case "/smoke/probe.js":
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = w.Write(probe)
		case "/smoke/recover", "/smoke/resume":
			if request.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			action := "resume"
			if request.URL.Path == "/smoke/recover" {
				action = "recover"
			}
			select {
			case runner.actions <- action:
				w.WriteHeader(http.StatusNoContent)
			case <-request.Context().Done():
			}
		case "/smoke/report":
			var report map[string]any
			if json.NewDecoder(http.MaxBytesReader(w, request.Body, 32<<10)).Decode(&report) != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			select {
			case reports <- report:
			case <-request.Context().Done():
			}
			w.WriteHeader(http.StatusNoContent)
		case "/wiki.html":
			recorder := httptest.NewRecorder()
			app.ServeHTTP(recorder, request)
			for key, values := range recorder.Header() {
				w.Header()[key] = values
			}
			w.Header().Del("Content-Length")
			w.WriteHeader(recorder.Code)
			// 同源同步脚本先于应用 module 执行，保留生产 CSP 对内联脚本的限制。
			page := bytes.Replace(recorder.Body.Bytes(), []byte("<head>"), []byte(`<head><script src="/smoke/preferences.js"></script>`), 1)
			_, _ = w.Write(bytes.Replace(page, []byte("</body>"), []byte(`<script src="/smoke/probe.js"></script></body>`), 1))
		default:
			app.ServeHTTP(w, request)
		}
	}))
	t.Cleanup(server.Close)
	driver := &browserDriver{profile: t.TempDir()}
	var log bytes.Buffer
	command := exec.Command(chrome, "--headless", "--window-size=1280,900", "--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--disable-component-update", "--disable-sync", "--disable-extensions", "--disable-breakpad", "--remote-debugging-port=0", "--user-data-dir="+driver.profile, server.URL+"/smoke/login")
	command.Stdout, command.Stderr = &log, &log
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() { driver.stop(command) })
	defer stop()
	select {
	case report := <-reports:
		if report["complete"] != true || report["wikiInteractive"] != true || report["wikiAnswerInteractive"] != true || report["error"] != nil {
			data, _ := json.Marshal(report)
			stop() // 等待日志写入退出后再读取，失败路径同样不能与 exec 的输出复制竞争。
			t.Fatalf("Wiki 浏览器短流程失败: %s\n%s", data, log.String())
		}
	case <-time.After(60 * time.Second):
		stop()
		t.Fatalf("Wiki 浏览器未报告\n%s", log.String())
	}
	if runner.runs.Load() != 2 {
		t.Fatalf("unexpected replacement or repeated turn: %d", runner.runs.Load())
	}
}
