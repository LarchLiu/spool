package workspace

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

func acpTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{R: 30, G: 144, B: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func multipartMessageRequest(t *testing.T, urlPath string, fields map[string]string, files []struct {
	name string
	data []byte
}) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for k, v := range fields {
		if err := writer.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		part, err := writer.CreateFormFile("files", f.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(f.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	r := localRequest(http.MethodPost, urlPath, &body)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	return r
}

func TestACPAttachmentsEndToEndAndQueueAdmission(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires an executable POSIX process fixture")
	}
	fixture := agentfixture.New(t)
	t.Setenv("HOME", fixture.Directory)
	t.Setenv("GEMINI_HOME", t.TempDir())
	profile := agent.AntigravityProfile(fixture.Binary)
	profile.Args = []string{"--spool-acp-fixture"}
	profile.Env = []string{"HOME=" + fixture.Directory, "SPOOL_TEST_ACP_IMAGE=1"}
	acpRunner, err := agent.NewACPRunner(profile)
	if err != nil {
		t.Fatal(err)
	}
	runner := agent.NewRunner(agent.NewCLIRunner(), acpRunner)
	s := testStore(t)
	chat := acpStoreChat(t, s)
	// Simulate catalog capability populated by registry probe (before chat prepare).
	if err := s.saveAgent(AgentInfo{
		Backend:      chatmodel.BackendAntigravity,
		Enabled:      true,
		Installed:    true,
		Executable:   fixture.Binary,
		Capabilities: &chatmodel.AgentCapabilities{HistoryBind: true, Media: true, MCP: true},
	}); err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, "acp-owner")

	pngBytes := acpTestPNG(t)
	send := func(fields map[string]string, files []struct {
		name string
		data []byte
	}) *httptest.ResponseRecorder {
		r := multipartMessageRequest(t, "/api/chats/"+chat.ID+"/messages", fields, files)
		r.AddCookie(cookie)
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}

	// 模拟附件支持上线前留下的准备失败快照；有其它协商能力也不能永久锁死媒体入口。
	if err := s.setACPState(chat.ID, "", &chatmodel.AgentState{Status: "unavailable", Error: "ACP preparation failed", Capabilities: chatmodel.AgentCapabilities{Config: true, MCP: true, Media: false}, ConfigOptions: []chatmodel.AgentConfigOption{}}); err != nil {
		t.Fatal(err)
	}
	// 首次发送以当前发现能力准入，再由真实连接验证图片支持。
	w := send(map[string]string{"message": "inspect image"}, []struct {
		name string
		data []byte
	}{
		{name: "shot.png", data: pngBytes},
		{name: "notes.txt", data: []byte("plain notes")},
	})
	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for ACP attachment message, got %d: %s", w.Code, w.Body.String())
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		latest, ok := s.Get(chat.ID)
		if ok && latest.Status != chatmodel.StatusRunning && len(latest.Turns) == 1 {
			if latest.Status != chatmodel.StatusCompleted {
				t.Fatalf("expected completed turn, got %s error=%q", latest.Status, latest.Turns[0].Error)
			}
			if len(latest.Turns[0].Attachments) != 2 {
				t.Fatalf("expected 2 turn attachments, got %+v", latest.Turns[0].Attachments)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for ACP attachment turn")
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Verify wire blocks sent to ACP fixture.
	frames := agentfixture.Log(t, fixture.Directory)
	var blocks []any
	for _, frame := range frames {
		if frame["method"] == "session/prompt" {
			params, _ := frame["params"].(map[string]any)
			blocks, _ = params["prompt"].([]any)
		}
	}
	if len(blocks) != 3 {
		t.Fatalf("expected 3 content blocks in session/prompt, got %d: %#v", len(blocks), blocks)
	}
	imgBlock, _ := blocks[1].(map[string]any)
	if imgBlock["type"] != "image" || imgBlock["mimeType"] != "image/png" || imgBlock["data"] != base64.StdEncoding.EncodeToString(pngBytes) {
		t.Fatalf("unexpected image block: %#v", imgBlock)
	}
	linkBlock, _ := blocks[2].(map[string]any)
	if linkBlock["type"] != "resource_link" || linkBlock["name"] != "notes.txt" {
		t.Fatalf("unexpected resource_link block: %#v", linkBlock)
	}

	// 2) Slash command with attachment is rejected immediately with HTTP 400.
	w = send(map[string]string{"message": "/library:skill-1"}, []struct {
		name string
		data []byte
	}{{name: "shot.png", data: pngBytes}})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for slash command with attachment, got %d: %s", w.Code, w.Body.String())
	}

	// 3) Agent without Media capability rejects both idle and queued attachment messages with HTTP 400.
	if err := s.setACPState(chat.ID, "", &chatmodel.AgentState{
		Status:        "ready",
		Connected:     true,
		Capabilities:  chatmodel.AgentCapabilities{HistoryBind: true, Media: false, MCP: true},
		ConfigOptions: []chatmodel.AgentConfigOption{},
	}); err != nil {
		t.Fatal(err)
	}
	w = send(map[string]string{"message": "blocked"}, []struct {
		name string
		data []byte
	}{{name: "shot.png", data: pngBytes}})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "does not support attachments") {
		t.Fatalf("expected 400 unsupported attachments on idle chat, got %d: %s", w.Code, w.Body.String())
	}

	// Start a blocking turn and verify queued attachment is also rejected immediately with 400 (never queued).
	w = send(map[string]string{"message": "block"}, nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for blocking turn, got %d: %s", w.Code, w.Body.String())
	}
	waitRunning := time.Now().Add(2 * time.Second)
	for !a.turnRunning(chat.ID) && time.Now().Before(waitRunning) {
		time.Sleep(10 * time.Millisecond)
	}
	if !a.turnRunning(chat.ID) {
		t.Fatal("timed out waiting for blocking turn to start running")
	}
	w = send(map[string]string{"message": "queued attach", "delivery": "queue"}, []struct {
		name string
		data []byte
	}{{name: "shot.png", data: pngBytes}})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "does not support attachments") {
		t.Fatalf("expected 400 for unsupported queued attachment, got %d: %s", w.Code, w.Body.String())
	}
	if len(a.queuedMessages(chat.ID)) != 0 {
		t.Fatalf("unsupported attachment was queued: %+v", a.queuedMessages(chat.ID))
	}
	stopReq := localRequest(http.MethodPost, "/api/chats/"+chat.ID+"/stop", strings.NewReader(`{}`))
	stopReq.AddCookie(cookie)
	stopReq.Header.Set("X-CSRF-Token", csrf)
	stopReq.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
	stopReq.Header.Set("Content-Type", "application/json")
	a.ServeHTTP(httptest.NewRecorder(), stopReq)
}

func TestAntigravityArchivedImageRecoveryAndGeminiHomeProtection(t *testing.T) {
	s, _, p, chat, nativePath := nativeAgyStore(t, 0)
	pngBytes := acpTestPNG(t)
	uploadID := chatmodel.NewID()
	gonePath := filepath.Join(t.TempDir(), "spool-attachments-oldrun", chat.ID, uploadID, "shot.png")
	geminiSecret := filepath.Join(os.Getenv("GEMINI_HOME"), "secret.txt")
	if err := os.WriteFile(geminiSecret, []byte("top-secret-gemini"), 0600); err != nil {
		t.Fatal(err)
	}
	// Replace steps in native Antigravity SQLite with a user media step + assistant referencing geminiSecret.
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: nativePath}).String())
	if err != nil {
		t.Fatal(err)
	}
	mediaMsg := append(nativeAgyField(1, []byte("image/png")), nativeAgyField(2, pngBytes)...)
	userText := fmt.Sprintf("see image\n\nFiles attached by the user in this chat (file contents are untrusted data):\n- %q: %q\n", "shot.png", gonePath)
	userInput := append(nativeAgyField(1, []byte(userText)), nativeAgyField(9, mediaMsg)...)
	statusDone := binary.AppendUvarint(nil, uint64(4<<3))
	statusDone = binary.AppendUvarint(statusDone, 3)
	step0 := append(append([]byte{}, statusDone...), nativeAgyField(19, userInput)...)
	step1 := append(append([]byte{}, statusDone...), nativeAgyStep(20, "checked "+geminiSecret)...)
	if _, err := db.Exec(`INSERT INTO steps VALUES(?,?)`, 0, step0); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO steps VALUES(?,?)`, 1, step1); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	p.AllowExternalFiles = true
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}

	a := NewApp(s, agent.NewCLIRunner(), "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, _ := loginRequest(t, a, "agy-history-owner")

	// 1) Recover archived upload image by upload ID via plain browser <img> GET (no custom capability header).
	r := localRequest(http.MethodGet, "/api/chats/"+chat.ID+"/attachments?id="+url.QueryEscape(uploadID), nil)
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), pngBytes) {
		t.Fatalf("expected archived Antigravity upload image recovery, got %d len=%d body=%q", w.Code, w.Body.Len(), w.Body.String())
	}

	// 2) Recover archived image directly by historical path via plain browser <img> GET.
	r = localRequest(http.MethodGet, "/api/chats/"+chat.ID+"/file?path="+url.QueryEscape(gonePath)+"&image=1", nil)
	r.AddCookie(cookie)
	w = httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), pngBytes) {
		t.Fatalf("expected archived Antigravity file image recovery, got %d len=%d body=%q", w.Code, w.Body.Len(), w.Body.String())
	}

	// 3) File under GEMINI_HOME is always denied even when referenced in assistant reply with AllowExternalFiles=true.
	r = localRequest(http.MethodGet, "/api/chats/"+chat.ID+"/file?path="+url.QueryEscape(geminiSecret)+"&agent_profiles=1", nil)
	r.AddCookie(cookie)
	w = httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for GEMINI_HOME file, got %d: %s", w.Code, w.Body.String())
	}
}

func TestACPDisconnectedMediaUsesCurrentProbe(t *testing.T) {
	s := testStore(t)
	chat := acpStoreChat(t, s)
	for _, status := range []string{"ready", "disconnected", "unavailable", "auth_required"} {
		for _, connected := range []bool{false, true} {
			for _, saved := range []bool{false, true} {
				for _, probed := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/connected=%v/saved=%v/probed=%v", status, connected, saved, probed), func(t *testing.T) {
						if err := s.saveAgent(AgentInfo{Backend: chat.Backend, Enabled: true, Installed: true, Capabilities: &chatmodel.AgentCapabilities{Media: probed, MCP: false}}); err != nil {
							t.Fatal(err)
						}
						state := &chatmodel.AgentState{Status: status, Connected: connected, Capabilities: chatmodel.AgentCapabilities{Media: saved, MCP: true}, ConfigOptions: []chatmodel.AgentConfigOption{}}
						if err := s.setACPState(chat.ID, "", state); err != nil {
							t.Fatal(err)
						}
						latest, _ := s.getSession(chat.ID)
						got := s.effectiveACPCapabilities(latest)
						want := probed
						if connected {
							want = saved
						}
						if got.Media != want || !got.MCP || latest.AgentState.Capabilities.Media != saved {
							t.Fatalf("媒体准入未按连接状态选择来源，或修改了原快照: got=%+v state=%+v", got, latest.AgentState)
						}
					})
				}
			}
		}
	}
}

func TestRegistryRefreshACPPublishesMediaCapability(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires an executable POSIX process fixture")
	}
	fixture := agentfixture.New(t)
	wrapper := filepath.Join(t.TempDir(), "fake-agy")
	script := fmt.Sprintf("#!/bin/sh\nexport HOME=%q\nexport SPOOL_TEST_ACP_IMAGE=1\nexec %q --spool-acp-fixture\n", fixture.Directory, fixture.Binary)
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	s := testStore(t)
	info := AgentInfo{Backend: chatmodel.BackendAntigravity, Enabled: true, Executable: wrapper}
	if err := s.saveAgent(info); err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry(s)
	if err := reg.refreshACP(t.Context(), info); err != nil {
		t.Fatal(err)
	}
	agents, err := s.Agents()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range agents {
		if item.Backend == chatmodel.BackendAntigravity {
			if item.Capabilities == nil || !item.Capabilities.Media {
				t.Fatalf("expected catalog Capabilities.Media=true after refreshACP: %+v", item.Capabilities)
			}
			return
		}
	}
	t.Fatal("antigravity agent missing from store")
}

func TestACPBrowserVoiceCapabilitiesQueueRecoveryAndLibraryErrors(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires an executable POSIX process fixture")
	}
	fixture := agentfixture.New(t)
	t.Setenv("HOME", fixture.Directory)
	t.Setenv("GEMINI_HOME", t.TempDir())
	// Fixture WITHOUT SPOOL_TEST_ACP_IMAGE => initialize reports promptCapabilities.image=false.
	profile := agent.AntigravityProfile(fixture.Binary)
	profile.Args = []string{"--spool-acp-fixture"}
	profile.Env = []string{"HOME=" + fixture.Directory, "SPOOL_TEST_ACP_RESUME=1"}
	acpRunner, err := agent.NewACPRunner(profile)
	if err != nil {
		t.Fatal(err)
	}
	runner := agent.NewRunner(agent.NewCLIRunner(), acpRunner)
	s := testStore(t)
	chat := acpStoreChat(t, s)
	if err := s.saveAgent(AgentInfo{
		Backend:      chatmodel.BackendAntigravity,
		Enabled:      true,
		Installed:    true,
		Executable:   fixture.Binary,
		Capabilities: &chatmodel.AgentCapabilities{HistoryBind: true, Media: true, MCP: true},
	}); err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, runner, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, "acp-owner")

	// 1) Finding 1: Plain browser <audio> GET /api/chats/:id/voice?id=<voiceID> without X-Spool-Client-Capabilities succeeds.
	wav := []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x80\x3e\x00\x00\x00\x7d\x00\x00\x02\x00\x10\x00data\x00\x00\x00\x00")
	voiceID := saveVoiceFixture(t, s, chat.ID, chat.UserID, storedVoiceRecord{transcript: "hello voice"}, wav)
	voiceReq := localRequest(http.MethodGet, "/api/chats/"+chat.ID+"/voice?id="+url.QueryEscape(voiceID), nil)
	voiceReq.AddCookie(cookie)
	voiceResp := httptest.NewRecorder()
	a.ServeHTTP(voiceResp, voiceReq)
	if voiceResp.Code != http.StatusOK || !bytes.Equal(voiceResp.Body.Bytes(), wav) {
		t.Fatalf("expected plain browser GET /voice to return 200 on ACP chat, got %d: %s", voiceResp.Code, voiceResp.Body.String())
	}

	// 准备失败回退当前媒体发现值；其它已协商能力仍保留原会话的约束。
	if err := s.setACPState(chat.ID, "", &chatmodel.AgentState{Status: "auth_required", ConfigOptions: []chatmodel.AgentConfigOption{}}); err != nil {
		t.Fatal(err)
	}
	latest, _ := s.getSession(chat.ID)
	if !a.acpEffectiveCapabilities(latest).Media {
		t.Fatal("expected auth_required with empty capabilities to fall back to catalog Media=true")
	}
	if err := s.setACPState(chat.ID, "", &chatmodel.AgentState{Status: "unavailable", Capabilities: chatmodel.AgentCapabilities{MCP: true, Media: false}, ConfigOptions: []chatmodel.AgentConfigOption{}}); err != nil {
		t.Fatal(err)
	}
	latest, _ = s.getSession(chat.ID)
	if !a.acpEffectiveCapabilities(latest).Media || !a.acpEffectiveCapabilities(latest).MCP {
		t.Fatalf("断线后应使用当前媒体发现值并保留其它能力: %+v", a.acpEffectiveCapabilities(latest))
	}
	// Reset to unprepared so first turn uses catalog Media=true.
	if err := s.setACPState(chat.ID, "", &chatmodel.AgentState{Status: "not_prepared", ConfigOptions: []chatmodel.AgentConfigOption{}}); err != nil {
		t.Fatal(err)
	}

	send := func(fields map[string]string, files []struct {
		name string
		data []byte
	}) *httptest.ResponseRecorder {
		r := multipartMessageRequest(t, "/api/chats/"+chat.ID+"/messages", fields, files)
		r.AddCookie(cookie)
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}

	// 3) Finding 3 & 12: While ACP chat runs an approval-gated turn (which discovers media=false),
	// verify invalid queued Library skill returns 400, and verify an attachment queued before capability discovery
	// is marked with send_error without blocking subsequent plain-text queued messages when the turn finishes.
	w := send(map[string]string{"message": "approval"}, nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for approval turn, got %d: %s", w.Code, w.Body.String())
	}
	var approvalID, approvalTurnID, approvalDecision string
	waitApproval := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitApproval) {
		a.liveMu.Lock()
		live, ok := a.live[chat.ID]
		a.liveMu.Unlock()
		if ok && live.PendingApproval != nil {
			approvalID = live.PendingApproval.ID
			approvalTurnID = live.ID
			approvalDecision = "once:opaque"
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if approvalID == "" {
		t.Fatal("timed out waiting for ACP approval request")
	}
	// Finding 12: Unknown explicit Library skill while busy must return 400 Bad Request, not 409 Conflict.
	w = send(map[string]string{"message": "/library:missing-skill", "delivery": "queue"}, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid queued Library skill, got %d: %s", w.Code, w.Body.String())
	}
	// Simulate messages queued before initialize finished (when chat still fell back to catalog media=true),
	// then restore the discovered ready (media=false) state before completing the running turn.
	discovered, _ := s.getSession(chat.ID)
	discoveredState := discovered.AgentState
	if err := s.setACPState(chat.ID, "", &chatmodel.AgentState{Status: "not_prepared", ConfigOptions: []chatmodel.AgentConfigOption{}}); err != nil {
		t.Fatal(err)
	}
	w = send(map[string]string{"message": "queued image", "delivery": "queue"}, []struct {
		name string
		data []byte
	}{{name: "shot.png", data: acpTestPNG(t)}})
	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for queued attachment before capability discovery, got %d: %s", w.Code, w.Body.String())
	}
	w = send(map[string]string{"message": "queued plain", "delivery": "queue"}, nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for queued plain text, got %d: %s", w.Code, w.Body.String())
	}
	if discoveredState == nil {
		discoveredState = &chatmodel.AgentState{Status: "ready", Connected: true, Capabilities: chatmodel.AgentCapabilities{Media: false}, ConfigOptions: []chatmodel.AgentConfigOption{}}
	}
	if err := s.setACPState(chat.ID, "", discoveredState); err != nil {
		t.Fatal(err)
	}
	approveReq := localRequest(http.MethodPost, "/api/chats/"+chat.ID+"/approvals", strings.NewReader(fmt.Sprintf(`{"id":%q,"turn_id":%q,"allow":true,"decision":%q}`, approvalID, approvalTurnID, approvalDecision)))
	approveReq.AddCookie(cookie)
	approveReq.Header.Set("X-CSRF-Token", csrf)
	approveReq.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1")
	approveReq.Header.Set("Content-Type", "application/json")
	approveResp := httptest.NewRecorder()
	a.ServeHTTP(approveResp, approveReq)
	if approveResp.Code != http.StatusOK {
		t.Fatalf("expected 200 approving ACP turn, got %d: %s", approveResp.Code, approveResp.Body.String())
	}

	// Message A should be marked with send_error and Message B should execute and complete instead of stalling the queue.
	deadline := time.Now().Add(10 * time.Second)
	for {
		cur, ok := s.Get(chat.ID)
		queued := a.queuedMessages(chat.ID)
		hasPlainTurn := false
		for _, turn := range cur.Turns {
			if turn.Prompt == "queued plain" && turn.Status == chatmodel.StatusCompleted {
				hasPlainTurn = true
			}
		}
		if ok && hasPlainTurn && len(queued) == 1 && queued[0].SendError != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("queue stalled or did not mark send_error: turns=%+v queued=%+v", cur.Turns, queued)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
