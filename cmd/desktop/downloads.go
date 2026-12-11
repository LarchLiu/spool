package main

import (
	"crypto/rand"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

const desktopDownloadCancelPath = "/__desktop/download-cancel"
const desktopDownloadIDQuery = "__desktop_download"

var downloadRequestID = regexp.MustCompile(`^[A-Za-z0-9]{26}_[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type desktopDownload struct {
	ID       string `json:"id,omitempty"`
	URL      string `json:"url"`
	State    string `json:"state"`
	Path     string `json:"path,omitempty"`
	Error    string `json:"error,omitempty"`
	Received int64  `json:"received"`
	Total    int64  `json:"total"`
}

var desktopDownloadChanged = mygo.NewEvent[desktopDownload]("spool:download")
var desktopDownloadScopeChanged = mygo.NewEvent[string]("spool:download-scope")

type nativeDownloadControl interface {
	Cancel()
	OnProgress(func(received, total int64)) func()
}

type trackedDesktopDownload struct {
	result     desktopDownload
	path       string
	generation uint64
	control    nativeDownloadControl
	off        func()
	lastEmit   time.Time
}

// 与 Page 回调一样，只在 UI 线程使用；不创建轮询 worker 或缓冲文件内容。
type desktopDownloads struct {
	scope      string
	generation uint64
	active     map[string]*trackedDesktopDownload
	cancelled  map[string]bool
	overflow   bool
	closed     bool
	emit       func(desktopDownload)
	stop       func()
}

func newDesktopDownloads(emit func(desktopDownload)) *desktopDownloads {
	return &desktopDownloads{scope: rand.Text(), active: map[string]*trackedDesktopDownload{}, cancelled: map[string]bool{}, emit: emit}
}

func observeDesktopDownloads(page *mygo.Page) *desktopDownloads {
	downloads := newDesktopDownloads(func(result desktopDownload) { _ = desktopDownloadChanged.EmitPage(page, result) })
	offStart := page.OnWillDownload(func(e *mygo.DownloadEvent) {
		if !downloads.start(e, mygo.ControlDownload(e)) {
			e.PreventDefault()
		}
	})
	offDone := page.OnDownloadDone(downloads.finish)
	downloads.stop = func() { offStart(); offDone() }
	return downloads
}

func downloadID(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	values, err := url.ParseQuery(u.RawQuery)
	ids := values[desktopDownloadIDQuery]
	if err != nil || len(ids) != 1 || !downloadRequestID.MatchString(ids[0]) {
		return ""
	}
	return ids[0]
}

func (d *desktopDownloads) ownsID(id string) bool {
	return downloadRequestID.MatchString(id) && strings.HasPrefix(id, d.scope+"_")
}

func (d *desktopDownloads) start(e *mygo.DownloadEvent, control nativeDownloadControl) bool {
	if d.closed {
		return false
	}
	id := downloadID(e.URL)
	u, _ := url.Parse(e.URL)
	if u != nil && u.Query().Has(desktopDownloadIDQuery) {
		// 文档切换后的旧请求即使迟到，也不得创建新的下载或泄露旧账号的保存路径。
		if !d.ownsID(id) {
			return false
		}
		if d.cancelled[id] {
			d.emit(desktopDownload{ID: id, URL: e.URL, State: "cancelled"})
			return false
		}
		if d.overflow {
			d.emit(desktopDownload{ID: id, URL: e.URL, State: "failed", Error: "Too many pending downloads. Reload the page."})
			return false
		}
	} else {
		// 旧前端仍按 URL 接收结果，不要求它发送新增的关联标识。
		id = "native-" + rand.Text()
	}
	if _, exists := d.active[id]; exists {
		return false
	}
	result := desktopDownload{ID: id, URL: e.URL, State: "downloading"}
	if e.Path == "" {
		result.State = "failed"
		d.emit(result)
		return false
	}
	entry := &trackedDesktopDownload{result: result, path: e.Path, generation: d.generation, control: control}
	d.active[id] = entry
	entry.off = control.OnProgress(func(received, total int64) {
		if d.closed || d.active[id] != entry || entry.generation != d.generation || received < entry.result.Received || received < 0 {
			return
		}
		const maxSafeInteger = 1<<53 - 1
		if total < 0 || total > maxSafeInteger {
			total = 0
		}
		if received > maxSafeInteger {
			received = maxSafeInteger
		}
		entry.result.Received, entry.result.Total = received, total
		// 只合并 UI 通知；完成事件始终保留最新计数，不等待定时器。
		if now := time.Now(); now.Sub(entry.lastEmit) >= 100*time.Millisecond {
			entry.lastEmit = now
			d.emit(entry.result)
		}
	})
	d.emit(result)
	return true
}

func (d *desktopDownloads) cancel(id string) {
	if d.closed || !d.ownsID(id) {
		return
	}
	if entry := d.active[id]; entry != nil && entry.generation == d.generation {
		if entry.result.State != "cancelling" {
			entry.result.State = "cancelling"
			d.emit(entry.result)
			entry.control.Cancel()
		}
		return
	}
	// 尚无原生对象时立即结束页面等待，同时保留取消标识，拦截迟到的下载起始。
	// 此时还不知道文件 URL，前端通过当前文档的请求 ID 关联终态。
	// 异常页面不能靠无限伪造标识扩张缓存；达到上限后拒绝该文档的新关联下载。
	if !d.cancelled[id] && len(d.cancelled) >= 128 {
		d.overflow = true
	} else {
		d.cancelled[id] = true
	}
	d.emit(desktopDownload{ID: id, State: "cancelled"})
}

func stopDownloadProgress(entry *trackedDesktopDownload) {
	if entry.off != nil {
		entry.off()
		entry.off = nil
	}
}

func (d *desktopDownloads) finish(download *mygo.Download) {
	result := desktopDownloadResult(download)
	for id, entry := range d.active {
		if entry.result.URL != download.URL || (entry.path != download.Path && !(download.Path == "" && download.Err != nil)) {
			continue
		}
		stopDownloadProgress(entry)
		delete(d.active, id)
		result.ID, result.Received, result.Total = id, entry.result.Received, entry.result.Total
		if !d.closed && entry.generation == d.generation {
			d.emit(result)
		}
		return
	}
	// 被拒绝的重复起始请求不能终结仍在运行的同标识下载。
	if d.active[result.ID] != nil {
		return
	}
	// 原生对象创建前的失败也带回请求身份；旧文档的终态不发送给新文档。
	if !d.closed && (result.ID == "" || d.ownsID(result.ID)) {
		if d.cancelled[result.ID] && result.State != "saved" {
			result.State, result.Error = "cancelled", ""
		}
		delete(d.cancelled, result.ID)
		d.emit(result)
	}
}

func (d *desktopDownloads) newDocument() {
	d.generation++
	d.scope = rand.Text()
	d.cancelled, d.overflow = map[string]bool{}, false
	for _, entry := range d.active {
		stopDownloadProgress(entry)
		entry.control.Cancel()
	}
}

func (d *desktopDownloads) close() {
	if d == nil || d.closed {
		return
	}
	d.closed = true
	d.newDocument()
	if d.stop != nil {
		d.stop()
	}
	clear(d.active)
	clear(d.cancelled)
}

func desktopDownloadResult(d *mygo.Download) desktopDownload {
	result := desktopDownload{ID: downloadID(d.URL), URL: d.URL, State: "saved", Path: d.Path}
	if errors.Is(d.Err, mygo.ErrDownloadCanceled) {
		result.State, result.Path = "cancelled", ""
	} else if d.Err != nil || d.Path == "" {
		result.State, result.Path = "failed", ""
		if d.Err != nil {
			result.Error = d.Err.Error()
		}
	}
	return result
}

func (p *panel) handleDesktopDownloadNavigation(id string, state *desktopServerChat, page *mygo.Page, e *mygo.NavigateEvent) bool {
	downloadID, reserved, ok := desktopDownloadCancelNavigation(state.address, e.URL)
	if !reserved {
		return false
	}
	e.PreventDefault()
	if ok {
		p.window.Update(func() {
			acknowledgeDesktopServerNavigation(page, e.URL)
			if !p.quitting && p.serverChats[id] == state && chatNavigationAllowed(state.address, page.URL()) {
				state.downloads.cancel(downloadID)
			}
		})
	}
	return true
}

func desktopDownloadCancelNavigation(address, target string) (id string, reserved, ok bool) {
	if !chatNavigationAllowed(address, target) {
		return "", false, false
	}
	u, err := url.Parse(target)
	if err != nil || u.Path != desktopDownloadCancelPath {
		return "", false, false
	}
	values, err := url.ParseQuery(u.RawQuery)
	if err != nil || u.RawPath != "" || u.Fragment != "" || len(values) != 1 || len(values["id"]) != 1 || !downloadRequestID.MatchString(values.Get("id")) {
		return "", true, false
	}
	return values.Get("id"), true, true
}

// A connection can fail before WebView creates its native download object.
// Keep that failure in the file panel instead of replacing the chat page.
func desktopDownloadLoadError(address string, failure *mygo.LoadError) (desktopDownload, bool) {
	u, err := url.Parse(failure.URL)
	if err != nil || !chatNavigationAllowed(address, failure.URL) || !strings.HasSuffix(u.Path, "/file") || u.Query().Get("download") != "1" {
		return desktopDownload{}, false
	}
	return desktopDownload{ID: downloadID(failure.URL), URL: failure.URL, State: "failed", Error: failure.Description}, true
}
