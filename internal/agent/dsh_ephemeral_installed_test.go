package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

// 本测试只访问自有的本地回环 SSE 夹具，不调用外部模型，
// 也不打开安装所有者的 home 或产品数据库。
func TestDSHEphemeralInstalledMemoryLifecycle(t *testing.T) {
	binary := strings.TrimSpace(os.Getenv("SPOOL_DSH_TEST_BIN"))
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for isolated real rc.3 ephemeral verification")
	}
	root := t.TempDir()
	ownedTmp := filepath.Join(root, "tmp")
	if err := os.Mkdir(ownedTmp, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", ownedTmp)
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")
	t.Setenv("DEEPSEEK_AUTH_TOKEN", "")
	var mu sync.Mutex
	var calls int
	var providerErrors []string
	started := make(chan struct{}, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		req.Body.Close()
		var payload struct {
			Tools    []json.RawMessage `json:"tools"`
			Messages []struct {
				Role    string
				Content json.RawMessage
			} `json:"messages"`
		}
		if req.URL.Path != "/v1/messages" || json.Unmarshal(body, &payload) != nil {
			http.Error(w, "unexpected fixture endpoint", 400)
			return
		}
		mu.Lock()
		calls++
		if len(payload.Tools) != 0 {
			providerErrors = append(providerErrors, "ephemeral request exposed tools")
		}
		mu.Unlock()
		// 推理期间，内存内核只能拥有启动脚本、配置和空的临时 home。
		// 禁止创建原生日志、缓存或遥测数据。
		entries, _ := os.ReadDir(ownedTmp)
		for _, entry := range entries {
			if !strings.HasPrefix(entry.Name(), "spool-dsh-ephemeral-") {
				continue
			}
			run := filepath.Join(ownedTmp, entry.Name())
			fence, fenceErr := os.Stat(filepath.Join(run, "no-storage"))
			if fenceErr != nil || !fence.Mode().IsRegular() || fence.Size() != 0 {
				mu.Lock()
				providerErrors = append(providerErrors, "memory storage fence was not an empty regular file")
				mu.Unlock()
			}
			_ = filepath.WalkDir(run, func(path string, item os.DirEntry, err error) error {
				if err == nil && !item.IsDir() {
					relative, _ := filepath.Rel(run, path)
					if relative != "no-storage" && relative != "kernel.yml" && relative != filepath.Join("assets", "bootstrap.mjs") && relative != filepath.Join("assets", "kernel.mjs") && relative != filepath.Join("assets", "provider.mjs") {
						mu.Lock()
						providerErrors = append(providerErrors, "native persistence file: "+relative)
						mu.Unlock()
					}
				}
				return nil
			})
		}
		prompt := ""
		userCount := 0
		for _, message := range payload.Messages {
			if message.Role != "user" {
				continue
			}
			userCount++
			var blocks []struct{ Type, Text string }
			if json.Unmarshal(message.Content, &blocks) == nil {
				for _, block := range blocks {
					if block.Type == "text" {
						prompt += block.Text
					}
				}
			}
		}
		mu.Lock()
		if userCount != 1 {
			providerErrors = append(providerErrors, "ephemeral request inherited user history")
		}
		mu.Unlock()
		if prompt == "cancel-owned" {
			select {
			case started <- struct{}{}:
			default:
			}
			<-req.Context().Done()
			return
		}
		writeAnthropicSSE(w, "ephemeral-fixture", []map[string]any{{"type": "text", "text": "native-output:" + prompt}}, "end_turn")
	}))
	defer provider.Close()
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	r := NewDSHRunner()
	privateHome := filepath.Join(root, "private-home")
	if err := os.Mkdir(privateHome, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", privateHome)
	t.Setenv("DSH_HOME", privateHome)
	r.ConfigureDSH(binary, privateHome)
	// 独占内存执行路径不得获取、替换或关闭此共享 Host。
	shared := &dshHost{}
	r.host = shared
	q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, SummaryOnly: true, Prompt: "first-fresh", SystemPrompt: "Return only the requested fixture summary."}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := r.preflightDSHEphemeral(ctx, q); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	preflightCalls := calls
	mu.Unlock()
	if preflightCalls != 0 {
		t.Fatal("preflight invoked inference")
	}
	for _, prompt := range []string{"first-fresh", "second-fresh"} {
		q.Prompt = prompt
		before := 0
		q.BeforeTranscript = func(context.Context) error { before++; return nil }
		var text strings.Builder
		result, err := r.runDSHEphemeral(ctx, q, func(event AgentEvent) error {
			if event.Type != "delta" {
				t.Errorf("unexpected native binding event: %+v", event)
			}
			text.WriteString(event.Text)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if before != 1 || result.Text != "native-output:"+prompt || text.String() != result.Text || result.SessionID != "" || result.DSHHistoryState != nil || len(result.NativeTurnIDs) != 0 || !result.PartsFinal {
			t.Fatalf("fresh output mismatch: before=%d result=%+v text=%q", before, result, text.String())
		}
		assertDSHEphemeralScratchRemoved(t, ownedTmp)
	}
	for _, review := range []bool{false, true} {
		meeting := q
		meeting.SummaryOnly, meeting.NotesOnly, meeting.StageReadOnly, meeting.ReapAfterTurn = false, true, true, true
		meeting.DialogueReview, meeting.EphemeralNotes = review, !review
		meeting.Prompt = `{"dialogue":"isolated-transcript"}`
		before := 0
		meeting.BeforeTranscript = func(context.Context) error { before++; return nil }
		result, err := r.runDSHEphemeral(ctx, meeting, nil)
		if err != nil || before != 1 || result.SessionID != "" || result.Text != "native-output:"+meeting.Prompt {
			t.Fatalf("ephemeral meeting review=%v before=%d result=%+v err=%v", review, before, result, err)
		}
		assertDSHEphemeralScratchRemoved(t, ownedTmp)
	}
	mu.Lock()
	beforeInvalid := calls
	mu.Unlock()
	invalid := q
	invalid.ConfigOptions = chatmodel.AgentConfigSettings{"model": json.RawMessage(`"[\"deepseek-official\",\"not-in-native-catalog\"]"`)}
	if err := r.preflightDSHEphemeral(ctx, invalid); err == nil {
		t.Fatal("ephemeral preflight accepted a model outside the real native catalog")
	}
	mu.Lock()
	afterInvalid := calls
	mu.Unlock()
	if afterInvalid != beforeInvalid {
		t.Fatal("invalid native model reached inference")
	}
	assertDSHEphemeralScratchRemoved(t, ownedTmp)
	// 转录授权拒绝发生在原生初始化之后；返回前仍必须确认
	// 本次执行独占的准确进程已停止。
	denied := errors.New("transcript revoked")
	q.BeforeTranscript = func(context.Context) error { return denied }
	if _, err := r.runDSHEphemeral(ctx, q, nil); !errors.Is(err, denied) {
		t.Fatalf("revocation=%v", err)
	}
	assertDSHEphemeralScratchRemoved(t, ownedTmp)
	q.Prompt, q.BeforeTranscript = "cancel-owned", nil
	turnCtx, turnCancel := context.WithCancel(ctx)
	defer turnCancel()
	done := make(chan error, 1)
	go func() { _, err := r.Run(turnCtx, q, nil); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("turn ended before SSE cancellation: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	r.Stop(q.ChatID)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || errors.Is(err, errDSHEphemeralCleanupUnverified) {
			t.Fatalf("cancel cleanup=%v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assertDSHEphemeralScratchRemoved(t, ownedTmp)
	if r.host != shared || r.refs != 0 {
		t.Fatal("ephemeral execution touched shared Host ownership")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(providerErrors) != 0 {
		t.Fatalf("native isolation failures: %v", providerErrors)
	}
}

func assertDSHEphemeralScratchRemoved(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "spool-dsh-ephemeral-") {
			t.Fatalf("owned process scratch survives confirmed cleanup: %s", entry.Name())
		}
	}
}
