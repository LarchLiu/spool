//go:build darwin && downloadnative && !screenshotbench

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// 独立可执行文件让 App.Run 留在主线程；不启动工作区、账号或 Agent。
// 从仓库根目录运行（需要 macOS 图形会话和 Bun）：
//
//	export PATH="$HOME/.bun/bin:$PATH"
//	sh tools/run.sh download-native sh -eu -c '
//	  bun build ./web/test/download-native.tsx --outdir "$SPOOL_RUN_ROOT/ui" --target browser --minify
//	  go test -c -tags downloadnative -o "$SPOOL_RUN_ROOT/download-native" ./cmd/desktop
//	  SPOOL_DOWNLOAD_NATIVE=1 "$SPOOL_RUN_ROOT/download-native"
//	'
//
// 可设置 SPOOL_DOWNLOAD_NATIVE_REPORT_DIR，保留自有窗口截图及不含临时路径的报告。
func TestMain(m *testing.M) {
	if os.Getenv("SPOOL_DOWNLOAD_NATIVE") != "1" {
		os.Exit(m.Run())
	}
	if err := runDownloadNative(); err != nil {
		fmt.Fprintln(os.Stderr, "native download:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

type nativeDownloadRequest struct {
	id             string
	total          int64
	unknown        bool
	delayedHeaders bool
	headers        chan struct{}
	release        chan struct{}
	held           chan struct{}
	done           chan struct{}
	sent           atomic.Int64
	aborted        atomic.Bool
}

type nativeDownloadFixture struct {
	starts    chan *nativeDownloadRequest
	chunk     []byte
	delayNext atomic.Bool
}

type nativeDownloadDecision struct {
	id        string
	prevented bool
}

func (f *nativeDownloadFixture) serve(w http.ResponseWriter, r *http.Request) {
	total := int64(8 << 20)
	unknown := r.URL.Query().Get("unknown") == "1"
	if unknown {
		total = 2 << 20
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="report.bin"`)
	w.Header().Set("Cache-Control", "no-store")
	if !unknown {
		w.Header().Set("Content-Length", strconv.FormatInt(total, 10))
	}
	if r.Method == http.MethodHead {
		return
	}
	request := &nativeDownloadRequest{
		id: downloadID(r.URL.String()), total: total, unknown: unknown, delayedHeaders: f.delayNext.Swap(false),
		headers: make(chan struct{}), release: make(chan struct{}), held: make(chan struct{}), done: make(chan struct{}),
	}
	defer close(request.done)
	select {
	case f.starts <- request:
	case <-r.Context().Done():
		return
	}
	if request.delayedHeaders {
		select {
		case <-request.headers:
		case <-r.Context().Done():
			request.aborted.Store(true)
			return
		}
	}
	for request.sent.Load() < total {
		if request.sent.Load() == total/2 {
			close(request.held)
			select {
			case <-request.release:
			case <-r.Context().Done():
				request.aborted.Store(true)
				return
			}
		}
		n, err := w.Write(f.chunk)
		request.sent.Add(int64(n))
		if err != nil {
			request.aborted.Store(true)
			return
		}
		w.(http.Flusher).Flush()
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-timer.C:
		case <-r.Context().Done():
			timer.Stop()
			request.aborted.Store(true)
			return
		}
	}
}

type nativeDownloadProbe struct {
	page      *mygo.Page
	view      *mygo.WebView
	events    chan desktopDownload
	done      chan mygo.Download
	decisions chan nativeDownloadDecision
	fixture   *nativeDownloadFixture
	report    string
}

func runDownloadNative() error {
	run := os.Getenv("SPOOL_RUN_ROOT")
	if run == "" || !filepath.IsAbs(run) || filepath.Clean(os.TempDir()) != filepath.Join(run, "tmp") || os.Getenv("MYGO_GENERATE") != "" {
		return errors.New("run with sh tools/run.sh and an owned TMPDIR")
	}
	if err := os.Setenv("SPOOL_HOME", filepath.Join(run, "unused-spool-home")); err != nil {
		return err
	}
	mygo.App.SetName("Spool Synthetic Native Download")
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	for name, dir := range map[mygo.PathName]string{
		mygo.PathUserData: "native", mygo.PathCache: "cache", mygo.PathLogs: "logs", mygo.PathDownloads: "downloads",
	} {
		path := filepath.Join(run, dir)
		if err := os.MkdirAll(path, 0o700); err != nil {
			return err
		}
		mygo.App.SetPath(name, path)
	}
	fixture := &nativeDownloadFixture{starts: make(chan *nativeDownloadRequest, 4), chunk: make([]byte, 64<<10)}
	for i := range fixture.chunk {
		fixture.chunk[i] = byte(i % 251)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/chats/synthetic/file", fixture.serve)
	mux.Handle("/ui/", http.StripPrefix("/ui/", http.FileServer(http.Dir(filepath.Join(run, "ui")))))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<!doctype html><html lang="zh-CN" data-theme="light"><meta charset="utf-8"><title>原生下载验证</title><link rel="stylesheet" href="/ui/download-native.css"><div id="root"></div><script type="module" src="/ui/download-native.js"></script></html>`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	defer server.CloseClientConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	probe := &nativeDownloadProbe{events: make(chan desktopDownload, 256), done: make(chan mygo.Download, 8), decisions: make(chan nativeDownloadDecision, 8), fixture: fixture, report: os.Getenv("SPOOL_DOWNLOAD_NATIVE_REPORT_DIR")}
	if probe.report != "" {
		if err := os.MkdirAll(probe.report, 0o700); err != nil {
			return err
		}
	}
	p := &panel{serverChats: make(map[string]*desktopServerChat)}
	ready, workerDone := make(chan struct{}, 1), make(chan struct{})
	var workerErr error
	go func() {
		defer close(workerDone)
		defer mygo.App.Quit()
		select {
		case <-ready:
			workerErr = probe.check(ctx, run)
		case <-ctx.Done():
			workerErr = ctx.Err()
		}
	}()
	mygo.App.OnQuit(func() {
		cancel()
		for _, chat := range p.serverChats {
			chat.downloads.close()
		}
	})
	mygo.App.WhenReady(func() {
		p.window = mygo.NewWindow(mygo.WindowOptions{Title: "Spool · 原生下载验证", Width: 860, Height: 520,
			Content: ui.View(func(c *ui.Context) {
				if probe.view != nil {
					ui.WebView(c, probe.view).Fill()
				}
			})})
		options := chatWebViewOptions()
		options.Page.Session = mygo.NewEphemeralSession()
		options.Page.BackgroundThrottling = mygo.ThrottlingOff
		view, err := p.window.NewWebView(options)
		if err != nil {
			cancel()
			return
		}
		probe.view, probe.page = view, view.Page()
		page := view.Page()
		state := &desktopServerChat{view: view, address: server.URL + "/"}
		p.serverChats["synthetic"] = state
		state.downloads = observeDesktopDownloads(page)
		page.OnWillDownload(func(e *mygo.DownloadEvent) {
			probe.decisions <- nativeDownloadDecision{id: downloadID(e.URL), prevented: e.DefaultPrevented()}
		})
		emit := state.downloads.emit
		state.downloads.emit = func(result desktopDownload) { emit(result); probe.events <- result }
		page.OnDownloadDone(func(result *mygo.Download) { probe.done <- *result })
		page.OnWillNavigate(func(e *mygo.NavigateEvent) { p.handleDesktopDownloadNavigation("synthetic", state, page, e) })
		page.OnDidNavigate(func(string) {
			state.downloads.newDocument()
			_ = desktopDownloadScopeChanged.EmitPage(page, state.downloads.scope)
		})
		page.OnDidFinishLoad(func() {
			_ = desktopDownloadScopeChanged.EmitPage(page, state.downloads.scope)
			select {
			case ready <- struct{}{}:
			default:
			}
		})
		if err := page.LoadURL(state.address); err != nil {
			cancel()
		}
		p.window.Invalidate()
	})
	runErr := mygo.App.Run()
	cancel()
	<-workerDone
	if runErr != nil {
		return runErr
	}
	return workerErr
}

func (p *nativeDownloadProbe) wait(ctx context.Context, script string) error {
	step, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	return waitChatScript(step, p.page, script)
}

func (p *nativeDownloadProbe) event(ctx context.Context, id, state string, progress bool) (desktopDownload, error) {
	step, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	for {
		select {
		case result := <-p.events:
			if result.ID == id && result.State == state && (!progress || result.Received > 0) {
				return result, nil
			}
		case <-step.Done():
			return desktopDownload{}, fmt.Errorf("missing native event %s: %w", state, step.Err())
		}
	}
}

func (p *nativeDownloadProbe) click(ctx context.Context, selector string) error {
	_, err := p.page.EvalContext(ctx, fmt.Sprintf("document.querySelector(%q).click();", selector))
	return err
}

func (p *nativeDownloadProbe) start(ctx context.Context) (*nativeDownloadRequest, error) {
	if err := p.click(ctx, "#download"); err != nil {
		return nil, err
	}
	timer := time.NewTimer(12 * time.Second)
	defer timer.Stop()
	select {
	case request := <-p.fixture.starts:
		if !downloadRequestID.MatchString(request.id) {
			return nil, errors.New("native GET lost its request identity")
		}
		return request, nil
	case <-timer.C:
		return nil, errors.New("native download GET did not start")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *nativeDownloadProbe) capture(name string) error {
	if p.report == "" {
		return nil
	}
	image, err := p.view.CapturePage()
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(p.report, name+".png"), image, 0o600)
}

func (p *nativeDownloadProbe) terminal(ctx context.Context, request *nativeDownloadRequest, cancelled bool) (mygo.Download, error) {
	step, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	select {
	case result := <-p.done:
		if downloadID(result.URL) != request.id || errors.Is(result.Err, mygo.ErrDownloadCanceled) != cancelled || (!cancelled && result.Err != nil) {
			return result, fmt.Errorf("unexpected native completion: %v", result.Err)
		}
		return result, nil
	case <-step.Done():
		return mygo.Download{}, fmt.Errorf("missing OnDownloadDone: %w", step.Err())
	}
}

func (p *nativeDownloadProbe) checkDelayedHeaders(ctx context.Context, run string) error {
	p.fixture.delayNext.Store(true)
	request, err := p.start(ctx)
	if err != nil {
		return err
	}
	if !request.delayedHeaders || request.sent.Load() != 0 {
		return errors.New("GET headers were not held before native start")
	}
	select {
	case <-p.decisions:
		return errors.New("native download started before the delayed response headers")
	default:
	}
	if err := p.click(ctx, `button[aria-label="取消下载"]`); err != nil {
		return err
	}
	cancelled, err := p.event(ctx, request.id, "cancelled", false)
	if err != nil {
		return err
	}
	if cancelled.Path != "" || cancelled.URL != "" || request.sent.Load() != 0 {
		return errors.New("pre-start cancellation waited for headers or exposed a save path")
	}
	if err := p.wait(ctx, `return document.querySelector('[role="status"]')?.textContent === '已取消下载' && !document.querySelector('#download').disabled`); err != nil {
		return err
	}
	if err := p.capture("cancelled-before-start"); err != nil {
		return err
	}
	// 界面已解除 pending，旧 GET 尚未收到响应头时即可重试相同文件。
	retry, err := p.start(ctx)
	if err != nil {
		return err
	}
	if retry.id == request.id {
		return errors.New("retry reused the pre-start cancelled request identity")
	}
	if _, err := p.event(ctx, retry.id, "downloading", true); err != nil {
		return err
	}
	close(request.headers)
	step, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	for rejected := false; !rejected; {
		select {
		case decision := <-p.decisions:
			if decision.id == request.id {
				if !decision.prevented {
					return errors.New("late native download bypassed the cancellation guard")
				}
				rejected = true
			}
		case <-step.Done():
			return fmt.Errorf("late native start did not reach the cancellation guard: %w", step.Err())
		}
	}
	if err := p.wait(ctx, `return !!document.querySelector('progress') && !document.querySelector('.file-download-status').textContent.includes('已取消下载') && document.querySelector('#download').disabled`); err != nil {
		return err
	}
	close(retry.release)
	result, err := p.terminal(ctx, retry, false)
	if err != nil {
		return err
	}
	if _, err := p.event(ctx, retry.id, "saved", false); err != nil {
		return err
	}
	if err := p.verifySaved(ctx, run, retry, result); err != nil {
		return err
	}
	fmt.Println("native pre-start cancel: immediate terminal, retry before headers, late native start rejected")
	return nil
}

func (p *nativeDownloadProbe) verifySaved(ctx context.Context, run string, request *nativeDownloadRequest, result mygo.Download) error {
	if filepath.Dir(result.Path) != filepath.Join(run, "downloads") {
		return errors.New("download escaped the owned save directory")
	}
	data, err := os.ReadFile(result.Path)
	if err != nil {
		return err
	}
	expected := bytes.Repeat(p.fixture.chunk, int(request.total)/len(p.fixture.chunk))
	if int64(len(data)) != request.total || sha256.Sum256(data) != sha256.Sum256(expected) {
		return errors.New("completed file failed size or SHA-256 verification")
	}
	if err := p.wait(ctx, fmt.Sprintf(`return document.querySelector('[role="status"]')?.textContent === %q && !document.querySelector('progress') && !document.querySelector('#download').disabled`, "下载完成，已保存到 "+result.Path)); err != nil {
		return err
	}
	fmt.Printf("native saved: unknown_total=%t, bytes=%d, sha256=verified\n", request.unknown, len(data))
	return nil
}

func (p *nativeDownloadProbe) check(ctx context.Context, run string) error {
	if err := p.wait(ctx, `return !!document.querySelector('#download') && /^[A-Za-z0-9]{26}$/.test(window.spoolDownloadScope)`); err != nil {
		return err
	}
	if err := p.checkDelayedHeaders(ctx, run); err != nil {
		return err
	}
	first, err := p.start(ctx)
	if err != nil {
		return err
	}
	progress, err := p.event(ctx, first.id, "downloading", true)
	if err != nil {
		return err
	}
	if progress.Path != "" || progress.Total != first.total {
		return fmt.Errorf("invalid native progress: received=%d total=%d", progress.Received, progress.Total)
	}
	if err := p.wait(ctx, `const progress = document.querySelector('progress'); return progress?.value > 0 && progress.max === 8388608 && document.querySelector('.file-download-progress span')?.textContent.includes('%') && !document.querySelector('.file-download-status')?.textContent.includes('已保存到')`); err != nil {
		return err
	}
	if err := p.capture("progress"); err != nil {
		return err
	}
	if err := p.click(ctx, `button[aria-label="取消下载"]`); err != nil {
		return err
	}
	if _, err := p.event(ctx, first.id, "cancelled", false); err != nil {
		return err
	}
	cancelled, err := p.terminal(ctx, first, true)
	if err != nil {
		return err
	}
	select {
	case <-first.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	if !first.aborted.Load() || first.sent.Load() >= first.total {
		return errors.New("cancel did not stop the synthetic server transfer")
	}
	if err := p.wait(ctx, `return document.querySelector('[role="status"]')?.textContent === '已取消下载' && !document.querySelector('#download').disabled`); err != nil {
		return err
	}
	if err := p.capture("cancelled"); err != nil {
		return err
	}
	_, partialErr := os.Stat(cancelled.Path)
	fmt.Printf("native cancel: received=%d, sent=%d, partial_file_exists=%t\n", progress.Received, first.sent.Load(), partialErr == nil)
	for _, unknown := range []bool{false, true} {
		if unknown {
			if err := p.click(ctx, "#unknown"); err != nil {
				return err
			}
		}
		request, err := p.start(ctx)
		if err != nil {
			return err
		}
		if request.id == first.id || request.unknown != unknown {
			return errors.New("retry reused the cancelled request identity or wrong size mode")
		}
		progress, err := p.event(ctx, request.id, "downloading", true)
		if err != nil {
			return err
		}
		if progress.Path != "" || (unknown && progress.Total != 0) || (!unknown && progress.Total != request.total) {
			return errors.New("native progress reported a path or incorrect total")
		}
		select {
		case <-request.held:
		case <-ctx.Done():
			return ctx.Err()
		}
		if err := p.wait(ctx, `return !!document.querySelector('progress') && !document.querySelector('.file-download-status').textContent.includes('已保存到')`); err != nil {
			return err
		}
		if unknown {
			if err := p.wait(ctx, `return !document.querySelector('progress').hasAttribute('value') && !document.querySelector('.file-download-progress span').textContent.includes('%')`); err != nil {
				return err
			}
			if err := p.capture("unknown-total"); err != nil {
				return err
			}
		}
		// 服务器停在一半；只有放行剩余字节后才允许出现 saved。
		close(request.release)
		result, err := p.terminal(ctx, request, false)
		if err != nil {
			return err
		}
		saved, err := p.event(ctx, request.id, "saved", false)
		if err != nil {
			return err
		}
		if saved.Path != result.Path {
			return errors.New("saved event did not match native completion")
		}
		if err := p.verifySaved(ctx, run, request, result); err != nil {
			return err
		}
	}
	if err := p.capture("saved"); err != nil {
		return err
	}
	if p.report != "" {
		data, _ := json.MarshalIndent(map[string]any{"native_engine": "WKWebView", "progress": true, "cancel": true, "transfer_aborted": true, "retry": true, "unknown_total": true, "saved_after_native_completion": true, "sha256_verified": true, "cancelled_partial_file_exists": partialErr == nil, "cancel_before_headers": true, "retry_before_headers": true, "late_native_start_rejected": true}, "", "  ")
		return os.WriteFile(filepath.Join(p.report, "report.json"), append(data, '\n'), 0o600)
	}
	return nil
}
