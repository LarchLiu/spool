package workspace

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"spool/internal/testutil/agentfixture"
)

// 用真正的 HTTP／SSE、原生零回合文件与生产 React bundle 打开准备后的空会话。
func TestACPPreparedEmptyChatBrowser(t *testing.T) {
	chrome := os.Getenv("CHROME_BIN")
	if chrome == "" {
		t.Skip("需要 CHROME_BIN 与已构建的 frontend")
	}
	s, project, app, fixture, root := emptyACPTestApp(t)
	cookie, _ := loginRequest(t, app, "empty-acp-owner")
	probe, err := os.ReadFile("testdata/acp-empty-chat-browser.js")
	if err != nil {
		t.Fatal(err)
	}
	source, _ := json.Marshal(map[string]string{"project": project.ID})
	reports := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/smoke/login":
			http.SetCookie(w, cookie)
			http.Redirect(w, r, "/", http.StatusFound)
		case "/smoke/probe.js":
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprintf(w, "window.smokeSource=%s;\n%s", source, probe)
		case "/smoke/report":
			var report map[string]any
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&report) != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			select {
			case reports <- report:
			case <-r.Context().Done():
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			// 仅测试夹具模拟 CLI 在 session/new 后创建原生空文件；响应仍由生产 handler 生成。
			if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/agent") {
				recorder := httptest.NewRecorder()
				app.ServeHTTP(recorder, r)
				if recorder.Code == http.StatusOK {
					nativeAgyFixture(t, root, "prepared-empty", project.Path, 0)
				}
				for key, values := range recorder.Header() {
					w.Header()[key] = values
				}
				w.WriteHeader(recorder.Code)
				_, _ = w.Write(recorder.Body.Bytes())
				return
			}
			if r.URL.Path == "/" {
				recorder := httptest.NewRecorder()
				app.ServeHTTP(recorder, r)
				for key, values := range recorder.Header() {
					w.Header()[key] = values
				}
				w.Header().Del("Content-Length")
				_, _ = w.Write(bytes.Replace(recorder.Body.Bytes(), []byte("</body>"), []byte(`<script>localStorage.setItem("spool.ui-preferences.v1",JSON.stringify({theme:"dark",language:"en"}));</script><script src="/smoke/probe.js"></script></body>`), 1))
				return
			}
			app.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(server.Close)
	driver := &browserDriver{profile: t.TempDir()}
	var browserLog bytes.Buffer
	command := exec.Command(chrome, "--headless", "--window-size=1280,900", "--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--disable-component-update", "--disable-sync", "--disable-extensions", "--disable-breakpad", "--remote-debugging-port=0", "--user-data-dir="+driver.profile, server.URL+"/smoke/login")
	command.Stdout, command.Stderr = &browserLog, &browserLog
	if err = command.Start(); err != nil {
		t.Fatal(err)
	}
	defer driver.stop(command)
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(browserLog.String())
		}
	})
	select {
	case report := <-reports:
		if report["complete"] != true || report["error"] != nil {
			data, _ := json.Marshal(report)
			t.Fatalf("准备后空会话浏览器回归失败: %s", data)
		}
	case <-time.After(45 * time.Second):
		t.Fatal("准备后空会话浏览器未报告")
	}
	if agentfixture.Count(t, fixture.Directory, "session/new") != 1 || agentfixture.Count(t, fixture.Directory, "session/prompt") != 0 {
		t.Fatal("打开空会话不应再次创建原生会话或发送 prompt")
	}
	assertNoStoredHistoryBodyTables(t, s)
}
