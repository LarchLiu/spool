package workspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func pwaBusinessArtifacts(root, task string) (string, error) {
	if !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`).MatchString(task) {
		return "", fmt.Errorf("SPOOL_PWA_ARTIFACT_TASK must be a bounded artifact directory name, not a path")
	}
	directory, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	for _, part := range []string{"build", "artifacts", task} {
		directory = filepath.Join(directory, part)
		info, err := os.Lstat(directory)
		if os.IsNotExist(err) {
			if err := os.Mkdir(directory, 0700); err != nil && !os.IsExist(err) {
				return "", err
			}
			info, err = os.Lstat(directory)
		}
		if err != nil {
			return "", err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("artifact directory components must be real directories, not symlinks: %s", directory)
		}
	}
	return directory, nil
}

func TestPWABusinessArtifactDirectories(t *testing.T) {
	t.Run("fresh output", func(t *testing.T) {
		root := t.TempDir()
		directory, err := pwaBusinessArtifacts(root, "superagent-pwa")
		if err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(directory); err != nil || !info.IsDir() {
			t.Fatalf("artifact directory was not created: %v", err)
		}
	})
	for _, task := range []string{"", "../escape", "/absolute", strings.Repeat("a", 65)} {
		t.Run("invalid "+task, func(t *testing.T) {
			root := t.TempDir()
			if _, err := pwaBusinessArtifacts(root, task); err == nil {
				t.Fatal("invalid artifact task accepted")
			}
			if _, err := os.Stat(filepath.Join(root, "build")); !os.IsNotExist(err) {
				t.Fatal("invalid task created output directories")
			}
		})
	}
	parts := []string{"build", "artifacts", "superagent-pwa"}
	for i, part := range parts {
		t.Run("symlink "+part, func(t *testing.T) {
			root, outside := t.TempDir(), t.TempDir()
			parent := filepath.Join(append([]string{root}, parts[:i]...)...)
			if err := os.MkdirAll(parent, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(parent, part)); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			if _, err := pwaBusinessArtifacts(root, "superagent-pwa"); err == nil || !strings.Contains(err.Error(), "not symlinks") {
				t.Fatalf("symlinked artifact directory accepted: %v", err)
			}
			if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
				t.Fatalf("artifact validation wrote outside the output tree: %v", err)
			}
		})
	}
}

// 与预览/组件测试分开：提供内嵌生产前端及正式登录、导航、实时连接和 Service Worker。
// 安装授权仅适用于本轮新 profile 与随机 origin。
func TestPWABusinessBrowser(t *testing.T) {
	runPWABusinessBrowser(t, false, false)
}

// 隐藏探测单独授权，普通业务生命周期与 P5 联合验收均不得隐式重跑。
func TestPWABusinessBackgroundBrowser(t *testing.T) {
	if os.Getenv("SPOOL_PWA_BACKGROUND") != "1" {
		t.Skip("真实隐藏探测还需显式设置 SPOOL_PWA_BACKGROUND=1")
	}
	runPWABusinessBrowser(t, false, true)
}

// 单独验收完整业务 App 内的正式 P5 流程，与普通业务生命周期分开。
func TestPWAPersonalizationBusinessBrowser(t *testing.T) {
	runPWABusinessBrowser(t, true, false)
}

func runPWABusinessBrowser(t *testing.T, personalization, background bool) {
	if os.Getenv("CHROME_BIN") == "" || os.Getenv("SPOOL_PWA_INSTALL") != "1" {
		t.Skip("requires CHROME_BIN and explicit SPOOL_PWA_INSTALL=1 for temporary local app installation")
	}
	run, err := filepath.EvalSymlinks(os.Getenv("SPOOL_RUN_ROOT"))
	if err != nil || os.Getenv("SPOOL_RUN_ROOT") == "" {
		t.Fatal("run through sh tools/run.sh with an owned SPOOL_RUN_ROOT")
	}
	temp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(run, temp)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		t.Fatal("TMPDIR must belong to this run before creating any test data")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	artifactTask := os.Getenv("SPOOL_PWA_ARTIFACT_TASK")
	if artifactTask == "" {
		artifactTask = "p5-business-pwa"
	}
	artifacts, err := pwaBusinessArtifacts(root, artifactTask)
	if err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(artifacts, ".lock")
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal("artifact directory is already owned by another run (or needs inspection):", err)
	}
	_ = lock.Close()
	t.Cleanup(func() { _ = os.Remove(lockPath) })

	var testAssets string
	if personalization {
		// 测试前端产物显式位于本轮临时目录，不覆盖 frontend/。
		buildRoot, err := os.MkdirTemp(os.TempDir(), "pwa-business-build-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.RemoveAll(buildRoot); err != nil {
				t.Errorf("清理自有 P5 测试构建: %v", err)
			}
		})
		// 不覆盖 frontend/，不修改生产源码或 API 响应。
		testAssets = filepath.Join(buildRoot, "frontend")
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		build := exec.CommandContext(ctx, "bun", filepath.Join(root, "web", "test", "pwa-business-build.mjs"), testAssets)
		build.Dir = root
		output, err := build.CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("P5 测试构建失败: %v\n%s", err, output)
		}
	}

	s := testStore(t)
	u := testUser(t, s, "pwa-test")
	project := testProject(t, s, u)
	testAgent(t, s)
	if err := s.SaveUIPreferences(u.ID, UIPreferences{Theme: "light", Language: "en"}); err != nil {
		t.Fatal(err)
	}
	var chatIDs []string
	titles := []string{"PWA synthetic first", "PWA synthetic second"}
	for _, title := range titles {
		chat, err := s.CreateChat(u.ID, project.ID, chatmodel.BackendCodex)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`UPDATE sessions SET title=? WHERE id=?`, title, chat.ID); err != nil {
			t.Fatal(err)
		}
		chatIDs = append(chatIDs, chat.ID)
	}
	runner := &fakeRunner{}
	app := NewApp(s, runner, "", "")
	// 按后进先出顺序清理：Bun 卸载并关闭 Chrome 后才关闭 HTTP，
	// 随后关闭 App、Store 及私有数据库/项目目录。
	t.Cleanup(func() { _ = app.Close() })
	if personalization {
		// 保留正式 NewApp 的鉴权、业务路由、实时连接与 SW 响应头，仅选择测试构建的静态目录。
		app.assets = http.FileServer(http.FS(os.DirFS(testAssets)))
	}
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		t.Fatal(err)
	}
	token := hex.EncodeToString(tokenBytes)
	const controlPath = "/__pwa_business_test__/rename"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if background && r.URL.Path == controlPath {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			ip := net.ParseIP(host)
			if err != nil || ip == nil || !ip.IsLoopback() || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+token {
				http.NotFound(w, r)
				return
			}
			// 不接受任意输入或开放生产 API，仅修改本夹具的第二条聊天。
			_, err = s.db.Exec(`UPDATE sessions SET title=? WHERE id=?`, "PWA synthetic renamed while hidden", chatIDs[1])
			if err = s.notify(err, changeNavigation); err != nil {
				http.Error(w, "synthetic rename failed", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	input, err := json.Marshal(map[string]any{
		"origin": server.URL, "personalization": personalization, "background": background,
		"username": u.Username, "password": "test-password-2026",
		"chatIDs": chatIDs, "titles": titles,
		"artifacts":   artifacts,
		"controlPath": controlPath, "controlToken": token,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, "bun", filepath.Join(root, "web", "test", "pwa-business-smoke.mjs"))
	command.Dir = root
	command.Stdin = bytes.NewReader(input)
	// 为 Bun 信号处理留出卸载测试应用、关闭自有浏览器的时间。
	command.Cancel = func() error { return command.Process.Signal(os.Interrupt) }
	command.WaitDelay = 30 * time.Second
	output, browserErr := command.CombinedOutput()
	runner.mu.Lock()
	requests := len(runner.requests)
	runner.mu.Unlock()
	if requests != 0 {
		t.Errorf("business PWA smoke unexpectedly sent %d model requests", requests)
	}
	if browserErr != nil {
		t.Fatalf("installed business PWA: %v\n%s\nartifacts: %s", browserErr, output, artifacts)
	}
	t.Logf("%s\nartifacts: %s", output, artifacts)
}
