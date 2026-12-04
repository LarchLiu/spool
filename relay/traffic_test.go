package relay

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func readTrafficDay(t *testing.T, path string) map[string]trafficTotals {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var totals map[string]trafficTotals
	if err := json.Unmarshal(data, &totals); err != nil {
		t.Fatal(err)
	}
	return totals
}

func TestDailyTrafficFlushAndRestart(t *testing.T) {
	directory := t.TempDir()
	serverID := ServerID([]byte("test server"))
	synctest.Test(t, func(t *testing.T) {
		traffic := dailyTraffic{directory: directory}
		traffic.start()
		t.Cleanup(func() {
			if err := traffic.close(); err != nil {
				t.Error(err)
			}
		})
		traffic.shards[0].record(serverID, time.Now(), trafficTotals{Upload: 11, Download: 25})
		time.Sleep(trafficFlushInterval)
		synctest.Wait()
		path := filepath.Join(directory, time.Now().UTC().Format(time.DateOnly)+".json")
		if got := readTrafficDay(t, path)[serverID]; got != (trafficTotals{Upload: 11, Download: 25}) {
			t.Fatalf("定时写入的流量 = %+v", got)
		}
	})

	// UTC 零点前后相差 1 纳秒，即使上报时使用相同的本地日期也应分别归档。
	before := time.Date(2000, 1, 1, 23, 59, 59, 999_999_999, time.UTC).In(time.FixedZone("UTC+8", 8*60*60))
	after := before.Add(time.Nanosecond)
	traffic := dailyTraffic{directory: directory}
	traffic.start()
	traffic.shards[1].record(serverID, before, trafficTotals{Upload: 4, Download: 70})
	traffic.shards[2].record(serverID, after, trafficTotals{Upload: 19, Download: 3})
	if err := traffic.close(); err != nil {
		t.Fatal(err)
	}
	if got := readTrafficDay(t, filepath.Join(directory, "2000-01-01.json"))[serverID]; got != (trafficTotals{Upload: 15, Download: 95}) {
		t.Fatalf("重启前后的流量合计 = %+v", got)
	}
	if got := readTrafficDay(t, filepath.Join(directory, "2000-01-02.json"))[serverID]; got != (trafficTotals{Upload: 19, Download: 3}) {
		t.Fatalf("下一日的流量 = %+v", got)
	}
}

func TestTrafficTotalsIncludeNativeAndWeb(t *testing.T) {
	upload := bytes.Repeat([]byte{'u'}, 128<<10)
	download := bytes.Repeat([]byte{'d'}, 256<<10)
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(body, upload) {
			t.Errorf("收到 %d 字节，预期 %d 字节，错误 %v", len(body), len(upload), err)
			http.Error(w, "invalid upload", http.StatusBadRequest)
			return
		}
		w.Write(download)
	})
	broker, host, public, address := webFixture(t, true, app)
	other, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	_, credential, err := broker.CreateRegistration("second test server")
	if err != nil {
		t.Fatal(err)
	}
	startWebTestHost(t, public, credential, other, true, app)

	pair := Pairing{Version: 2, RelayURL: public.URL, PublicKey: host.Identity.PublicKey(), AccessToken: host.Identity.AccessToken}
	dialer, err := NewDialer(t.Context(), pair, public.Client())
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{DialTLSContext: dialer.DialTLSContext}
	defer dialer.Close()
	defer transport.CloseIdleConnections()
	post := func(client *http.Client, url string) {
		t.Helper()
		response, err := client.Post(url, "application/octet-stream", bytes.NewReader(upload))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != http.StatusOK || !bytes.Equal(data, download) {
			t.Fatalf("下载收到 %d 字节，状态 %d，错误 %v", len(data), response.StatusCode, err)
		}
	}
	post(&http.Client{Transport: transport, Timeout: 5 * time.Second}, Origin(pair.ID())+"/file")
	post(public.Client(), address+"file")
	post(public.Client(), testTenantURL(t, public.URL, other.ID())+"file")
	if err := broker.Close(); err != nil {
		t.Fatal(err)
	}

	paths, err := filepath.Glob(filepath.Join(broker.opts.DataDir, "traffic", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	totals := make(map[string]trafficTotals)
	for _, path := range paths {
		for id, day := range readTrafficDay(t, path) {
			total := totals[id]
			totals[id] = trafficTotals{Upload: total.Upload + day.Upload, Download: total.Download + day.Download}
		}
	}
	check := func(id string, requests uint64) {
		t.Helper()
		got := totals[id]
		// 允许 HTTP 头和 TLS 开销，同时捕获统计方向颠倒或双重计量。
		wantUpload, wantDownload := requests*uint64(len(upload)), requests*uint64(len(download))
		if got.Upload < wantUpload || got.Upload > wantUpload+16<<10 || got.Download < wantDownload || got.Download > wantDownload+16<<10 {
			t.Errorf("服务器 %s 的总量 = %+v，预期约为上传 %d、下载 %d 字节", id, got, wantUpload, wantDownload)
		}
	}
	check(pair.ID(), 2)
	check(other.ID(), 1)
	if len(totals) != 2 {
		t.Fatalf("日报记录了 %d 台服务器，预期 2 台", len(totals))
	}
}
