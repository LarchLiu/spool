package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type streamingIntelligentUIRunner struct {
	fakeRunner
	once    sync.Once
	release chan struct{}
	chunk1  string
	chunk2  string
}

func (r *streamingIntelligentUIRunner) releaseStream() {
	r.once.Do(func() { close(r.release) })
}

func (r *streamingIntelligentUIRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	model := request.Model
	if model == "" {
		model = "fixture-model"
	}
	if emit != nil {
		if err := emit(agent.AgentEvent{Type: "session", SessionID: "native-iui-browser"}); err != nil {
			return agent.AgentResult{}, err
		}
		if err := emit(agent.AgentEvent{Type: "model", Model: model, ReasoningEffort: request.ReasoningEffort}); err != nil {
			return agent.AgentResult{}, err
		}
		// Deliberately emit chunk 1 without Phase so we verify live unphased
		// block-level streaming (Claude/ACP/DSH path) as well as completed answer handoff.
		if err := emit(agent.AgentEvent{
			Type: "delta",
			Text: r.chunk1,
			Part: &chatmodel.Part{
				ID:         "iui-msg-1",
				Role:       "assistant",
				Kind:       "text",
				TextOrigin: chatmodel.TextOriginModel,
			},
		}); err != nil {
			return agent.AgentResult{}, err
		}
	}

	select {
	case <-r.release:
	case <-ctx.Done():
		return agent.AgentResult{}, ctx.Err()
	}

	full := r.chunk1 + r.chunk2
	if emit != nil {
		if err := emit(agent.AgentEvent{
			Type: "delta",
			Text: r.chunk2,
			Part: &chatmodel.Part{
				ID:         "iui-msg-1",
				Role:       "assistant",
				Kind:       "text",
				TextOrigin: chatmodel.TextOriginModel,
			},
		}); err != nil {
			return agent.AgentResult{}, err
		}
	}
	return agent.AgentResult{
		SessionID: "native-iui-browser",
		Text:      full,
		Parts: []chatmodel.Part{{
			ID:         "iui-msg-1",
			Role:       "assistant",
			Kind:       "text",
			Phase:      "final_answer",
			TextOrigin: chatmodel.TextOriginModel,
			Text:       full,
		}},
	}, nil
}

// End-to-end real-browser verification of Intelligent UI:
// Worker-only CSP, live block-level streaming before turn completion,
// CustomSelect, Chinese IME Input, cross-block useValue continuity across
// turn handoff, all 3 chart components, and Source/Preview toggling.
func TestIntelligentUIBrowser(t *testing.T) {
	chrome := os.Getenv("CHROME_BIN")
	if chrome == "" {
		t.Skip("set CHROME_BIN to run the real-browser Intelligent UI smoke")
	}
	localSessionHomes(t)

	chunk1 := "实时配置控制台：\n\n" +
		"```intelligent-ui\n" +
		"export default function Controls() {\n" +
		"  const [replicas, setReplicas] = useValue(\"replicas\", 4);\n" +
		"  const [plan, setPlan] = useValue(\"plan\", \"basic\");\n" +
		"  const [note, setNote] = useValue(\"note\", \"\");\n" +
		"  return (\n" +
		"    <Card title=\"参数控制\" subtitle=\"实时联动\" tone=\"info\">\n" +
		"      <Stack gap=\"sm\">\n" +
		"        <Select label=\"套餐方案\" value={plan} options={[{ label: \"基础版\", value: \"basic\" }, { label: \"专业版\", value: \"pro\" }]} onChange={setPlan} />\n" +
		"        <Input label=\"备注\" value={note} placeholder=\"输入备注\" onChange={setNote} />\n" +
		"        <Row gap=\"sm\" align=\"center\">\n" +
		"          <Text>{\"当前实例: \" + replicas}</Text>\n" +
		"          <Text>{\"备注: \" + note}</Text>\n" +
		"          <Button label=\"+1\" variant=\"primary\" onClick={() => setReplicas(replicas + 1)} />\n" +
		"        </Row>\n" +
		"      </Stack>\n" +
		"    </Card>\n" +
		"  );\n" +
		"}\n" +
		"```\n\n" +
		"正在生成图表汇总：\n\n" +
		"```intelligent-ui\n" +
		"export default function Summary() {\n" +
		"  const [replicas] = useValue(\"replicas\", 4);\n"

	chunk2 := "  const [plan] = useValue(\"plan\", \"basic\");\n" +
		"  const [note] = useValue(\"note\", \"\");\n" +
		"  const data = [\n" +
		"    { label: \"生产\", value: replicas * 2 },\n" +
		"    { label: \"预发\", value: 4 },\n" +
		"    { label: \"测试\", value: 2 }\n" +
		"  ];\n" +
		"  return (\n" +
		"    <Card title=\"汇总图表\" tone=\"success\">\n" +
		"      <Stack gap=\"md\">\n" +
		"        <Row gap=\"sm\">\n" +
		"          <Stat label=\"容量\" value={\"总容量: \" + (replicas * 2) + \" GB\"} tone=\"info\" />\n" +
		"          <Stat label=\"方案\" value={\"方案: \" + plan} tone=\"success\" />\n" +
		"          <Badge tone=\"warning\">{note || \"无\"}</Badge>\n" +
		"        </Row>\n" +
		"        <BarChart title=\"环境用量\" data={data} unit=\"GB\" />\n" +
		"        <LineChart title=\"容量趋势\" data={data} unit=\"GB\" />\n" +
		"        <PieChart title=\"内存占比\" data={data} unit=\"GB\" />\n" +
		"      </Stack>\n" +
		"    </Card>\n" +
		"  );\n" +
		"}\n" +
		"```\n"

	store := testStore(t)
	alice := testUser(t, store, "alice")
	project := testProject(t, store, alice)
	testAgent(t, store)
	chat, err := store.CreateChat(alice.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}

	runner := &streamingIntelligentUIRunner{
		release: make(chan struct{}),
		chunk1:  chunk1,
		chunk2:  chunk2,
	}
	app := NewApp(store, runner, "", "")
	cookie, _ := loginRequest(t, app, alice.Username)
	report := runIntelligentUIBrowserProbe(t, chrome, app, cookie, chat.ID, "testdata/intelligent-ui-browser.js", func(step string) bool {
		if step != "stream-continue" {
			return false
		}
		runner.releaseStream()
		return true
	})
	for _, field := range []string{
		"mainPageWasmBlocked",
		"streamingBlock1ReadyBeforeComplete",
		"streamingBlock2PlaceholderVisible",
		"noNativeSelect",
		"noLocalOnlyFooter",
		"customSelectWorked",
		"imeInputWorked",
		"stateSurvivedTurnCompletion",
		"sourceToggleWorked",
	} {
		if v, _ := report[field].(bool); !v {
			t.Errorf("expected %s = true, got %#v", field, report[field])
		}
	}
	if charts, _ := report["chartsCountAfterComplete"].(float64); charts != 3 {
		t.Errorf("expected 3 charts rendered, got %v", charts)
	}
}

// 复用真实服务和构建产物，只通过私有探针控制测试 runner 的输出节奏。
func runIntelligentUIBrowserProbe(t *testing.T, chrome string, app *App, cookie *http.Cookie, chatID, script string, action func(string) bool) map[string]any {
	t.Helper()
	var probe []byte
	var err error
	if os.Getenv("SPOOL_TEST_STAGED") == "1" {
		// 与 Web 夹具一致，索引构建只运行索引探针，不混入并行任务的未暂存修改。
		probe, err = exec.Command("git", "show", ":internal/workspace/"+filepath.ToSlash(script)).Output()
	} else {
		probe, err = os.ReadFile(script)
	}
	if err != nil {
		t.Fatal(err)
	}
	reports := make(chan map[string]any, 1)
	driver := &browserDriver{profile: t.TempDir()}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/smoke/login":
			http.SetCookie(w, cookie)
			http.Redirect(w, r, "/?chat="+chatID, http.StatusFound)
			return
		case "/smoke/probe.js":
			w.Header().Set("Content-Type", "text/javascript")
			w.Write(probe)
			return
		case "/smoke/action":
			if r.Method == http.MethodPost && action != nil && action(r.URL.Query().Get("step")) {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			http.Error(w, "unknown step", http.StatusBadRequest)
			return
		case "/smoke/report":
			var report map[string]any
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&report); err != nil {
				http.Error(w, "invalid report", http.StatusBadRequest)
				return
			}
			select {
			case reports <- report:
			case <-r.Context().Done():
			}
			w.WriteHeader(http.StatusNoContent)
			return
		case "/":
			recorder := httptest.NewRecorder()
			app.ServeHTTP(recorder, r)
			for key, value := range recorder.Header() {
				w.Header()[key] = value
			}
			w.Header().Del("Content-Length")
			w.Write(bytes.Replace(recorder.Body.Bytes(), []byte("</body>"), []byte(`<script src="/smoke/probe.js"></script></body>`), 1))
			return
		}
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		app.Close()
		server.Close()
	})

	logPath := filepath.Join(t.TempDir(), "chrome.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()

	cmd := exec.Command(
		chrome,
		"--headless",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-component-update",
		"--disable-sync",
		"--disable-extensions",
		"--disable-breakpad",
		"--remote-debugging-port=0",
		"--user-data-dir="+driver.profile,
		server.URL+"/smoke/login",
	)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer driver.stop(cmd)

	var report map[string]any
	select {
	case report = <-reports:
	case <-time.After(35 * time.Second):
		data, _ := os.ReadFile(logPath)
		t.Fatalf("browser did not report within 35s\nchrome log:\n%s", string(data))
	}

	rawReport, _ := json.MarshalIndent(report, "", "  ")
	t.Logf("Intelligent UI browser report:\n%s", string(rawReport))

	if ok, _ := report["ok"].(bool); !ok {
		t.Fatalf("browser test failed: %v", report["error"])
	}
	if errs, _ := report["pageErrors"].([]any); len(errs) > 0 {
		t.Errorf("unexpected pageErrors: %v", errs)
	}
	return report
}
