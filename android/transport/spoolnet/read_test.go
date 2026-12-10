package spoolnet

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestReadRequestUsesWebDeadlineIncludingQueueWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		origin, _ := url.Parse("https://example.com")
		client := &Client{ctx: context.Background(), origin: origin, http: &http.Client{Transport: nodeRoundTripFunc(func(request *http.Request) (*http.Response, error) {
			<-request.Context().Done()
			return nil, request.Context().Err()
		})}}
		started := time.Now()
		read := client.NewRead("/api/permissions?project_id=project&backend=codex", "", "zh-CN")
		time.Sleep(5 * time.Second)
		_, err := read.Run()
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) != 25*time.Second {
			t.Fatalf("读取期限：error=%v，elapsed=%v", err, time.Since(started))
		}
	})
}

func TestReadRequestCanceledBeforeRunNeverReachesTransport(t *testing.T) {
	origin, _ := url.Parse("https://example.com")
	client := &Client{ctx: context.Background(), origin: origin, http: &http.Client{Transport: nodeRoundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("已取消的排队读取不应发出 HTTP 请求")
		return nil, errors.New("unexpected request")
	})}}
	read := client.NewRead("/api/permissions", "", "zh-CN")
	read.Cancel()
	read.Cancel()
	if _, err := read.Run(); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消的读取：%v", err)
	}
}

func TestReadRequestCancellationStopsHTTPWithoutClosingOtherReads(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	client := nativeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("只读请求 method=%s", r.Method)
		}
		if r.URL.Query().Get("chat_id") == "old" {
			close(started)
			<-r.Context().Done()
			close(stopped)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"current":"ask"}`)
	})
	read := client.NewRead("/api/permissions?chat_id=old", "", "zh-CN")
	t.Cleanup(read.Cancel)
	result := make(chan error, 1)
	go func() { _, err := read.Run(); result <- err }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("读取未到达服务端")
	}
	read.Cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("在途读取取消：%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("在途读取未退出")
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("服务端未观察到读取取消")
	}
	next := client.NewRead("/api/permissions?chat_id=next", "", "zh-CN")
	raw, err := next.Run()
	if err != nil || !strings.Contains(raw, "ask") {
		t.Fatalf("取消旧读取不应影响新读取：raw=%s，error=%v", raw, err)
	}
}

func TestReadRequestEndsWithItsClientSession(t *testing.T) {
	client := nativeFixture(t, func(http.ResponseWriter, *http.Request) { t.Error("已结束的会话不应读取") })
	read := client.NewRead("/api/permissions", "", "zh-CN")
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := read.Run(); !errors.Is(err, context.Canceled) {
		t.Fatalf("会话结束后的读取：%v", err)
	}
}
