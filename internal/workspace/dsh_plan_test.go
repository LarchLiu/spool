package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type workspacePlanRunner struct {
	*workspaceDSHCommandRunner
}

func (r *workspacePlanRunner) DSHCommands(ctx context.Context, q agent.AgentRequest) ([]chatmodel.SlashCommand, bool, error) {
	return []chatmodel.SlashCommand{
		{Name: "plan", Description: "Native plan mode", Kind: "control", Scope: "native", Builtin: true, ArgumentPolicy: "plan", ArgumentHint: "[off|<message>]", Aliases: []string{"计划"}},
		{Name: "summarize", Description: "Summarize changes", Kind: "skill", Scope: "native"},
	}, true, nil
}

func (r *workspacePlanRunner) DSHValidateSkill(ctx context.Context, q agent.AgentRequest, message string, hasAttachments ...bool) error {
	if err := q.BeforeTranscript(ctx); err != nil {
		return err
	}
	att := len(hasAttachments) > 0 && hasAttachments[0]
	slash := chatmodel.ParseSlashCommand(message)
	if slash != nil && (slash.Name == "plan" || slash.Name == "计划") {
		if slash.Arguments == "off" {
			if att {
				return fmt.Errorf("%w: %s", agent.ErrDSHCommandRejected, agent.DSHPlanOffNoAttachments)
			}
			return fmt.Errorf("%w: %s", agent.ErrDSHCommandRejected, agent.DSHPlanControlUseEndpoint)
		}
		if slash.Arguments == "" && !att {
			return fmt.Errorf("%w: %s", agent.ErrDSHCommandRejected, agent.DSHPlanControlUseEndpoint)
		}
		return nil
	}
	if att {
		return fmt.Errorf("%w: %s", agent.ErrDSHCommandRejected, agent.DSHPlanAttachmentsUnsupported)
	}
	return r.workspaceDSHCommandRunner.DSHValidateSkill(ctx, q, message, hasAttachments...)
}

func dshWorkspaceTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 0, G: 128, B: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func dshPlanMultipartRequest(t *testing.T, url, message string, files map[string][]byte) (*http.Request, error) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("message", message); err != nil {
		return nil, err
	}
	if err := writer.WriteField("backend", string(chatmodel.BackendDSH)); err != nil {
		return nil, err
	}
	for name, content := range files {
		part, err := writer.CreateFormFile("files", name)
		if err != nil {
			return nil, err
		}
		if _, err := part.Write(content); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, url, &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req, nil
}

func TestDSHPlanCapabilityNegotiationAndValidation(t *testing.T) {
	s, app, chat, base, _ := dshCommandsHarness(t)
	runner := &workspacePlanRunner{workspaceDSHCommandRunner: base}
	s.dshMu.Lock()
	s.dshHost = runner
	s.dshMu.Unlock()
	app.runner = runner
	cookie, csrf := loginRequest(t, app, "dsh-owner")
	srv := httptest.NewServer(app)
	defer srv.Close()

	// 1. Legacy client without dsh-plan-work-v1 receives downgraded optional_off / [off].
	getPerms := func(caps string) []chatmodel.SlashCommand {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/permissions?project_id="+chat.ProjectID+"&backend=deepseek-harness&chat_id="+chat.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookie)
		req.Header.Set("X-Spool-Client-Capabilities", caps)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/permissions (%s): status=%d", caps, resp.StatusCode)
		}
		var out struct {
			Commands []chatmodel.SlashCommand `json:"commands"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out.Commands
	}

	legacy := getPerms("agent-profiles-v1, dsh-native-v1")
	if len(legacy) < 1 || legacy[0].Name != "plan" || legacy[0].ArgumentPolicy != "optional_off" || legacy[0].ArgumentHint != "[off]" {
		t.Fatalf("legacy client did not get downgraded /plan policy: %+v", legacy)
	}
	modern := getPerms("agent-profiles-v1, dsh-native-v1, dsh-plan-work-v1")
	if len(modern) < 1 || modern[0].Name != "plan" || modern[0].ArgumentPolicy != "plan" || modern[0].ArgumentHint != "[off|<message>]" {
		t.Fatalf("plan-work client did not get full /plan policy: %+v", modern)
	}

	postMultipart := func(message string, files map[string][]byte) (int, string) {
		t.Helper()
		req, err := dshPlanMultipartRequest(t, srv.URL+"/api/chats/"+chat.ID+"/messages", message, files)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookie)
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1, dsh-plan-work-v1")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	// 2. /plan off with attachment returns 400 with native error message.
	if status, body := postMultipart("/plan off", map[string][]byte{"note.txt": []byte("hello")}); status != http.StatusBadRequest || !strings.Contains(body, agent.DSHPlanOffNoAttachments) {
		t.Fatalf("/plan off with attachment: status=%d body=%s", status, body)
	}
	// 3. /summarize (skill) with attachment returns 400.
	if status, body := postMultipart("/summarize", map[string][]byte{"note.txt": []byte("hello")}); status != http.StatusBadRequest || !strings.Contains(body, agent.DSHPlanAttachmentsUnsupported) {
		t.Fatalf("/summarize with attachment: status=%d body=%s", status, body)
	}
	// 4. Plain /plan without attachments rejected on /messages (must use /commands).
	reqPlain, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/chats/"+chat.ID+"/messages", strings.NewReader(`{"message":"/plan","backend":"deepseek-harness"}`))
	reqPlain.AddCookie(cookie)
	reqPlain.Header.Set("Content-Type", "application/json")
	reqPlain.Header.Set("X-CSRF-Token", csrf)
	reqPlain.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1, dsh-plan-work-v1")
	respPlain, err := srv.Client().Do(reqPlain)
	if err != nil {
		t.Fatal(err)
	}
	plainBody, _ := io.ReadAll(respPlain.Body)
	respPlain.Body.Close()
	if respPlain.StatusCode != http.StatusBadRequest || !strings.Contains(string(plainBody), agent.DSHPlanControlUseEndpoint) {
		t.Fatalf("plain /plan on /messages: status=%d body=%s", respPlain.StatusCode, string(plainBody))
	}
	// 5. /plan with attachments only and /plan <message> with attachments are accepted (202).
	if status, body := postMultipart("/plan", map[string][]byte{"note.txt": []byte("hello")}); status != http.StatusAccepted {
		t.Fatalf("/plan attachment-only should be accepted: status=%d body=%s", status, body)
	}
	// Wait for the fake turn to finish before submitting the next one.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		latest, ok := s.getSession(chat.ID)
		if ok && latest.Status != chatmodel.StatusRunning {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if status, body := postMultipart("/plan inspect files", map[string][]byte{"pic.png": dshWorkspaceTestPNG(t), "note.txt": []byte("hello")}); status != http.StatusAccepted {
		t.Fatalf("/plan <message> with attachments should be accepted: status=%d body=%s", status, body)
	}

	// 6. Unprepared DSH chat with attachments prompts to prepare rather than rejecting attachments.
	unprepared, err := s.createSession(chat.UserID, chat.ProjectID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}
	reqUnprep, err := dshPlanMultipartRequest(t, srv.URL+"/api/chats/"+unprepared.ID+"/messages", "/plan inspect files", map[string][]byte{"note.txt": []byte("hello")})
	if err != nil {
		t.Fatal(err)
	}
	reqUnprep.AddCookie(cookie)
	reqUnprep.Header.Set("X-CSRF-Token", csrf)
	reqUnprep.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1, dsh-plan-work-v1")
	respUnprep, err := srv.Client().Do(reqUnprep)
	if err != nil {
		t.Fatal(err)
	}
	unprepBody, _ := io.ReadAll(respUnprep.Body)
	respUnprep.Body.Close()
	if respUnprep.StatusCode != http.StatusBadRequest || !strings.Contains(string(unprepBody), "Prepare DeepSeek Harness before using native Skills") {
		t.Fatalf("unprepared /plan with attachment should prompt to prepare: status=%d body=%s", respUnprep.StatusCode, string(unprepBody))
	}
}

func TestDSHInstalledPlanWorkHTTP(t *testing.T) {
	binary := os.Getenv("SPOOL_DSH_TEST_BIN")
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for isolated installed plan work HTTP check")
	}
	root := t.TempDir()
	for _, name := range []string{"home", "dsh", "xdg"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for key, value := range map[string]string{"HOME": "home", "USERPROFILE": "home", "DSH_HOME": "dsh", "XDG_CONFIG_HOME": "xdg"} {
		t.Setenv(key, filepath.Join(root, value))
	}
	for _, key := range []string{"DEEPSEEK_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "DEEPSEEK_AUTH_TOKEN"} {
		t.Setenv(key, "")
	}

	writeSSE := func(w http.ResponseWriter, id, text string) {
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(event string, value any) {
			data, _ := json.Marshal(value)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
		}
		emit("message_start", map[string]any{"type": "message_start", "message": map[string]any{
			"id": id, "type": "message", "role": "assistant", "model": "deepseek-flash",
			"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
			"usage": map[string]any{"input_tokens": 1, "output_tokens": 0},
		}})
		emit("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
		emit("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": text}})
		emit("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
		emit("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 4}})
		emit("message_stop", map[string]any{"type": "message_stop"})
	}

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		reply := "HTTP plan fallback."
		if strings.Contains(body, "http rollout plan") && strings.Contains(body, "checklist.txt") && strings.Contains(body, "image/png") {
			reply = "HTTP plan with attachments verified."
		}
		writeSSE(w, "http-plan-1", reply)
	}))
	defer provider.Close()
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")

	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	runner := agent.NewRunner(nil, nil)
	runner.ConfigureDSH(binary, "")
	runner.ConfigureDSHMCPBridge(s.dshMCPBridgeEnabled())
	app := NewApp(s, runner, "", "")
	defer func() {
		if err := app.Close(); err != nil && !errors.Is(err, context.Canceled) {
			t.Error("关闭测试服务失败", err)
		}
	}()
	cookie, csrf := loginRequest(t, app, "dsh-owner")
	srv := httptest.NewServer(app)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	doJSON := func(method, path, body, caps string, out any) int {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("X-Spool-Client-Capabilities", caps)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if out != nil {
			_ = json.NewDecoder(resp.Body).Decode(out)
		}
		return resp.StatusCode
	}

	modernCaps := "agent-profiles-v1, dsh-native-v1, dsh-compact-v1, dsh-goal-v1, dsh-goal-work-v1, dsh-plan-work-v1"
	legacyCaps := "agent-profiles-v1, dsh-native-v1"

	// 1. Prepare chat so native session & command directory are ready.
	var prepared chatmodel.AgentState
	if status := doJSON(http.MethodPost, "/api/chats/"+chat.ID+"/agent", `{}`, modernCaps, &prepared); status != http.StatusOK || !prepared.Connected {
		t.Fatalf("prepare failed: status=%d state=%+v", status, prepared)
	}

	// 2. Verify negotiated /api/permissions for modern vs legacy clients.
	var modernPerms, legacyPerms struct {
		Commands []chatmodel.SlashCommand `json:"commands"`
	}
	if status := doJSON(http.MethodGet, "/api/permissions?project_id="+chat.ProjectID+"&backend=deepseek-harness&chat_id="+chat.ID, "", modernCaps, &modernPerms); status != http.StatusOK {
		t.Fatalf("modern permissions status=%d", status)
	}
	if status := doJSON(http.MethodGet, "/api/permissions?project_id="+chat.ProjectID+"&backend=deepseek-harness&chat_id="+chat.ID, "", legacyCaps, &legacyPerms); status != http.StatusOK {
		t.Fatalf("legacy permissions status=%d", status)
	}
	findPlan := func(list []chatmodel.SlashCommand) *chatmodel.SlashCommand {
		for i := range list {
			if list[i].Name == "plan" {
				return &list[i]
			}
		}
		return nil
	}
	if p := findPlan(modernPerms.Commands); p == nil || p.ArgumentPolicy != "plan" || p.ArgumentHint != "[off|<message>]" {
		t.Fatalf("modern /plan descriptor mismatch: %+v", p)
	}
	if p := findPlan(legacyPerms.Commands); p == nil || p.ArgumentPolicy != "optional_off" || p.ArgumentHint != "[off]" {
		t.Fatalf("legacy /plan descriptor mismatch: %+v", p)
	}

	// 3. Submit /plan <message> with PNG image + text file via multipart POST /api/chats/{id}/messages.
	pngData := dshWorkspaceTestPNG(t)
	txtData := []byte("step-1-verify-rollout")
	req, err := dshPlanMultipartRequest(t, srv.URL+"/api/chats/"+chat.ID+"/messages", "/plan http rollout plan", map[string][]byte{
		"diagram.png":   pngData,
		"checklist.txt": txtData,
	})
	if err != nil {
		t.Fatal(err)
	}
	req = req.WithContext(ctx)
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("X-Spool-Client-Capabilities", modernCaps)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	respBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /messages /plan with attachments failed: status=%d body=%s", resp.StatusCode, string(respBody))
	}

	// Poll chat until turn completes.
	var finalChat chatmodel.Session
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		if status := doJSON(http.MethodGet, "/api/chats/"+chat.ID, "", modernCaps, &finalChat); status != http.StatusOK {
			t.Fatalf("GET chat status=%d", status)
		}
		if len(finalChat.Turns) > 0 && finalChat.Turns[len(finalChat.Turns)-1].Status != chatmodel.StatusRunning && finalChat.Status != chatmodel.StatusRunning {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(finalChat.Turns) == 0 || finalChat.Turns[len(finalChat.Turns)-1].Status != chatmodel.StatusCompleted {
		t.Fatalf("expected completed /plan turn, got status=%s turns=%+v", finalChat.Status, finalChat.Turns)
	}
	foundReply := false
	for _, p := range finalChat.Transcript.Parts {
		if p.Role == "assistant" && strings.Contains(p.Text, "HTTP plan with attachments verified.") {
			foundReply = true
		}
	}
	if !foundReply {
		t.Fatalf("unexpected /plan HTTP reply: parts=%+v", finalChat.Transcript.Parts)
	}

	// 4. Reject /plan off with attachment via multipart POST /messages.
	badReq, err := dshPlanMultipartRequest(t, srv.URL+"/api/chats/"+chat.ID+"/messages", "/plan off", map[string][]byte{"checklist.txt": txtData})
	if err != nil {
		t.Fatal(err)
	}
	badReq = badReq.WithContext(ctx)
	badReq.AddCookie(cookie)
	badReq.Header.Set("X-CSRF-Token", csrf)
	badReq.Header.Set("X-Spool-Client-Capabilities", modernCaps)
	badResp, err := srv.Client().Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badBody, _ := io.ReadAll(badResp.Body)
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest || !strings.Contains(string(badBody), agent.DSHPlanOffNoAttachments) {
		t.Fatalf("/plan off with attachment should return 400: status=%d body=%s", badResp.StatusCode, string(badBody))
	}

	// 5. Short control /plan off via POST /commands succeeds.
	var cmdResp map[string]any
	if status := doJSON(http.MethodPost, "/api/chats/"+chat.ID+"/commands", `{"command":"/plan off"}`, modernCaps, &cmdResp); status != http.StatusOK {
		t.Fatalf("POST /commands /plan off failed: status=%d resp=%v", status, cmdResp)
	}
}
