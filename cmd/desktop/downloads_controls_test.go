package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

type downloadControlFixture struct {
	progress func(int64, int64)
	onCancel func()
	cancels  int
	stops    int
}

func (c *downloadControlFixture) Cancel() {
	c.cancels++
	if c.onCancel != nil {
		c.onCancel()
	}
}
func (c *downloadControlFixture) OnProgress(fn func(int64, int64)) func() {
	c.progress = fn
	return func() { c.stops++; c.progress = nil }
}

func downloadFixture(t *testing.T) (*desktopDownloads, *[]desktopDownload) {
	t.Helper()
	var results []desktopDownload
	d := newDesktopDownloads(func(result desktopDownload) { results = append(results, result) })
	t.Cleanup(d.close)
	return d, &results
}
func fixtureDownload(d *desktopDownloads, seq int) *mygo.DownloadEvent {
	id := d.scope + fmt.Sprintf("_00000000-0000-0000-0000-%012x", seq)
	return &mygo.DownloadEvent{URL: "http://127.0.0.1:8787/api/chats/chat/file?download=1&" + desktopDownloadIDQuery + "=" + id, Path: "/Downloads/report.pdf"}
}

func TestDesktopDownloadProgressAndActualCompletion(t *testing.T) {
	d, results := downloadFixture(t)
	e := fixtureDownload(d, 1)
	control := &downloadControlFixture{}
	if !d.start(e, control) {
		t.Fatal("download did not start")
	}
	id := downloadID(e.URL)
	if got := (*results)[0]; got.ID != id || got.State != "downloading" || got.Path != "" {
		t.Fatalf("start exposed a save path or lost identity: %+v", got)
	}
	control.progress(5, 10)
	if got := (*results)[len(*results)-1]; got.Received != 5 || got.Total != 10 || got.Path != "" {
		t.Fatalf("progress: %+v", got)
	}
	before := len(*results)
	control.progress(2, 10)
	if len(*results) != before {
		t.Fatal("received bytes went backwards")
	}
	control.progress(9, 10) // 被合并的通知也必须保留到终态。
	d.finish(&mygo.Download{URL: e.URL, Path: e.Path})
	got := (*results)[len(*results)-1]
	if got.State != "saved" || got.Path != e.Path || got.ID != id || got.Received != 9 || got.Total != 10 || control.stops != 1 || len(d.active) != 0 {
		t.Fatalf("completion: %+v, stops=%d active=%d", got, control.stops, len(d.active))
	}
}

func TestDesktopDownloadCancellationWaitsForNativeOutcome(t *testing.T) {
	for _, completed := range []bool{false, true} {
		t.Run(fmt.Sprint(completed), func(t *testing.T) {
			d, results := downloadFixture(t)
			e := fixtureDownload(d, 1)
			control := &downloadControlFixture{}
			d.start(e, control)
			d.cancel(downloadID(e.URL))
			d.cancel(downloadID(e.URL))
			if got := (*results)[len(*results)-1]; got.State != "cancelling" || control.cancels != 1 || len(d.active) != 1 {
				t.Fatalf("cancel prematurely completed: %+v, cancels=%d", got, control.cancels)
			}
			err := fmt.Errorf("native reason: %w", mygo.ErrDownloadCanceled)
			state, path := "cancelled", ""
			if completed { // 保存已经成功时，迟到的取消不能把成功伪装成取消。
				err, state, path = nil, "saved", e.Path
			}
			d.finish(&mygo.Download{URL: e.URL, Path: e.Path, Err: err})
			if got := (*results)[len(*results)-1]; got.State != state || got.Path != path || got.Error != "" || control.stops != 1 {
				t.Fatalf("native outcome: %+v, stops=%d", got, control.stops)
			}
		})
	}
}

func TestDesktopDownloadCancellationBeforeNativeStart(t *testing.T) {
	d, results := downloadFixture(t)
	e := fixtureDownload(d, 1)
	control := &downloadControlFixture{}
	id := downloadID(e.URL)
	d.cancel(id)
	if len(*results) != 1 {
		t.Fatalf("cancellation must finish before native start, got %d events", len(*results))
	}
	if got := (*results)[0]; got.State != "cancelled" || got.ID != id || got.Path != "" || got.Error != "" {
		t.Fatalf("immediate pre-start cancellation: %+v", got)
	}
	if !d.cancelled[id] {
		t.Fatal("cancellation lost the guard against a late native start")
	}
	retry := fixtureDownload(d, 2)
	retryControl := &downloadControlFixture{}
	if !d.start(retry, retryControl) {
		t.Fatal("pre-start cancellation blocked a same-file retry")
	}
	if d.start(e, control) || control.progress != nil || len(d.active) != 1 || d.active[downloadID(retry.URL)] == nil {
		t.Fatal("late cancelled request acquired a native download or consumed the retry")
	}
	if got := (*results)[len(*results)-1]; got.State != "cancelled" || got.ID != id || got.Path != "" {
		t.Fatalf("late pre-start cancellation: %+v", got)
	}
	d.finish(&mygo.Download{URL: retry.URL, Path: retry.Path})
	if got := (*results)[len(*results)-1]; got.State != "saved" || got.ID != downloadID(retry.URL) || got.Path != retry.Path {
		t.Fatalf("retry outcome: %+v", got)
	}
}

func TestDesktopDownloadIDsIsolatePagesAndRetries(t *testing.T) {
	d, results := downloadFixture(t)
	other, _ := downloadFixture(t)
	first, second := fixtureDownload(d, 1), fixtureDownload(d, 2)
	c1, c2 := &downloadControlFixture{}, &downloadControlFixture{}
	d.start(first, c1)
	d.start(second, c2)
	d.cancel(downloadID(fixtureDownload(other, 1).URL))
	if c1.cancels != 0 || c2.cancels != 0 || len(d.cancelled) != 0 {
		t.Fatal("another page controlled this page's downloads")
	}
	d.cancel(downloadID(first.URL))
	d.finish(&mygo.Download{URL: first.URL, Path: first.Path, Err: mygo.ErrDownloadCanceled})
	if c1.cancels != 1 || c2.cancels != 0 || d.active[downloadID(second.URL)] == nil {
		t.Fatal("old request consumed a same-file retry")
	}
	before := len(*results)
	d.finish(&mygo.Download{URL: second.URL, Path: ""})
	if len(*results) != before || d.active[downloadID(second.URL)] == nil {
		t.Fatal("a rejected duplicate completed the active request")
	}
	d.finish(&mygo.Download{URL: second.URL, Path: second.Path})
	if got := (*results)[len(*results)-1]; got.ID != downloadID(second.URL) || got.State != "saved" {
		t.Fatalf("retry outcome: %+v", got)
	}
}

func TestDesktopDownloadDocumentChangeAndCloseReleaseControls(t *testing.T) {
	d, results := downloadFixture(t)
	e := fixtureDownload(d, 1)
	control := &downloadControlFixture{}
	d.start(e, control)
	lateProgress := control.progress
	before := len(*results)
	d.newDocument()
	if control.cancels != 1 || control.stops != 1 || d.ownsID(downloadID(e.URL)) {
		t.Fatal("document change retained old controls")
	}
	lateProgress(10, 10)
	d.finish(&mygo.Download{URL: e.URL, Path: e.Path})
	if d.start(e, &downloadControlFixture{}) || len(*results) != before {
		t.Fatal("new document received an old account's download result")
	}
	fresh := fixtureDownload(d, 2)
	freshControl := &downloadControlFixture{}
	d.start(fresh, freshControl)
	stops := 0
	d.stop = func() { stops++ }
	d.close()
	d.close()
	if stops != 1 || freshControl.stops != 1 || freshControl.cancels != 1 || len(d.active) != 0 {
		t.Fatalf("close leaked controls: %+v, stops=%d", freshControl, stops)
	}
	if d.start(fixtureDownload(d, 3), &downloadControlFixture{}) {
		t.Fatal("closed observer started another download")
	}
}

func TestDesktopDownloadFailureAndUnknownSize(t *testing.T) {
	d, results := downloadFixture(t)
	e := fixtureDownload(d, 1)
	control := &downloadControlFixture{}
	d.start(e, control)
	control.progress(3, -1)
	d.active[downloadID(e.URL)].lastEmit = time.Time{}
	control.progress(4, 1<<62)
	if got := (*results)[len(*results)-1]; got.Received != 4 || got.Total != 0 {
		t.Fatalf("invalid size reached JavaScript: %+v", got)
	}
	d.finish(&mygo.Download{URL: e.URL, Err: errors.New("connection lost")})
	if got := (*results)[len(*results)-1]; got.State != "failed" || got.Path != "" || got.Error != "connection lost" || len(d.active) != 0 || control.stops != 1 {
		t.Fatalf("failed download: %+v", got)
	}
}

func TestDesktopDownloadOldClientsAndInvalidRequestIDs(t *testing.T) {
	d, results := downloadFixture(t)
	legacy := &mygo.DownloadEvent{URL: "http://127.0.0.1/file?download=1", Path: "/Downloads/old.pdf"}
	control := &downloadControlFixture{}
	if !d.start(legacy, control) {
		t.Fatal("legacy client stopped working")
	}
	d.finish(&mygo.Download{URL: legacy.URL, Path: legacy.Path})
	if got := (*results)[len(*results)-1]; got.URL != legacy.URL || got.State != "saved" || got.Path != legacy.Path {
		t.Fatalf("legacy result: %+v", got)
	}
	valid := fixtureDownload(d, 1)
	for _, raw := range []string{valid.URL + "&" + desktopDownloadIDQuery + "=other", strings.Replace(valid.URL, downloadID(valid.URL), "bad/id", 1)} {
		if d.start(&mygo.DownloadEvent{URL: raw, Path: "/Downloads/bad.pdf"}, &downloadControlFixture{}) {
			t.Fatalf("invalid association was accepted: %s", raw)
		}
	}
}

func TestDesktopDownloadPendingCancellationsAreBounded(t *testing.T) {
	d, results := downloadFixture(t)
	for i := 1; i <= 129; i++ {
		id := downloadID(fixtureDownload(d, i).URL)
		d.cancel(id)
		if got := (*results)[len(*results)-1]; got.State != "cancelled" || got.ID != id {
			t.Fatalf("bounded cancellation did not finish the page request: %+v", got)
		}
	}
	if len(d.cancelled) != 128 || !d.overflow || d.start(fixtureDownload(d, 200), &downloadControlFixture{}) {
		t.Fatal("unstarted cancellation cache was not bounded")
	}
	if got := (*results)[len(*results)-1]; got.State != "failed" || got.Path != "" {
		t.Fatalf("unrequested cancellation was falsely reported: %+v", got)
	}
	d.newDocument()
	if !d.start(fixtureDownload(d, 201), &downloadControlFixture{}) {
		t.Fatal("new document did not recover from its predecessor")
	}
}

func TestDesktopDownloadCancelNavigationStrictlyValidatesParameters(t *testing.T) {
	d, _ := downloadFixture(t)
	id := downloadID(fixtureDownload(d, 1).URL)
	address := "http://127.0.0.1:8787/web/server/"
	valid := "http://127.0.0.1:8787" + desktopDownloadCancelPath + "?id=" + id
	if got, reserved, ok := desktopDownloadCancelNavigation(address, valid); got != id || !reserved || !ok {
		t.Fatalf("valid cancellation: %q, %v, %v", got, reserved, ok)
	}
	for _, raw := range []string{valid + "&id=" + id, valid + "&path=/other", valid + "#fragment", strings.Replace(valid, "/download-cancel", "/%64ownload-cancel", 1), strings.Replace(valid, id, "invalid", 1)} {
		if _, _, ok := desktopDownloadCancelNavigation(address, raw); ok {
			t.Fatalf("invalid cancellation accepted: %s", raw)
		}
	}
	if _, reserved, ok := desktopDownloadCancelNavigation(address, strings.Replace(valid, "127.0.0.1:8787", "other.example", 1)); reserved || ok {
		t.Fatal("another origin invoked native cancellation")
	}
}
