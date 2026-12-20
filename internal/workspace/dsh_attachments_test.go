package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type workspaceDSHAttachmentRunner struct {
	workspaceDSHRunner
	files           []chatmodel.AgentAttachment
	data            map[string][]byte
	attachmentReads int
}

func (r *workspaceDSHAttachmentRunner) Run(ctx context.Context, q agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	result, err := r.workspaceDSHRunner.Run(ctx, q, emit)
	if err != nil {
		return result, err
	}
	r.dshMu.Lock()
	defer r.dshMu.Unlock()
	r.files = append([]chatmodel.AgentAttachment(nil), q.Files...)
	r.data = make(map[string][]byte)
	parts := r.history.Parts[:1]
	for i, file := range q.Files {
		data, err := os.ReadFile(file.Path)
		if err != nil {
			return result, err
		}
		hash := sha256.Sum256(data)
		id := fmt.Sprintf("dsh:attachment:%d", i)
		kind := "file"
		if file.Image() {
			kind = "image"
		}
		ref := &chatmodel.AttachmentNative{ID: fmt.Sprintf("sha256:%x", hash), Name: file.Name, MediaType: file.MediaType, Bytes: int64(len(data))}
		if kind == "image" {
			ref.Width, ref.Height = 1, 1
		}
		parts = append(parts, chatmodel.Part{ID: id, Role: "user", Kind: kind, Name: file.Name, Text: "[" + kind + "]", Attachment: &chatmodel.Attachment{Name: file.Name, MediaType: file.MediaType, Size: len(data)}, NativeAttachment: ref})
		r.data[id] = data
	}
	parts = append(parts, chatmodel.Part{ID: "native-assistant", Role: "assistant", Kind: "text", Text: "native reply"})
	r.history.Parts = parts
	r.history.Turns[0].InputEnd = 1 + len(q.Files)
	r.history.Turns[0].PartEnd = len(parts)
	return result, nil
}

func (r *workspaceDSHAttachmentRunner) DSHAttachment(_ context.Context, id, partID, cwd string) (chatmodel.Part, []byte, error) {
	r.dshMu.Lock()
	defer r.dshMu.Unlock()
	r.attachmentReads++
	if id != r.history.SessionID || cwd != r.history.WorkingDirectory {
		return chatmodel.Part{}, nil, os.ErrNotExist
	}
	for _, part := range r.history.Parts {
		if part.ID == partID && part.NativeAttachment != nil {
			return part, append([]byte(nil), r.data[partID]...), nil
		}
	}
	return chatmodel.Part{}, nil, os.ErrNotExist
}

func TestDSHAttachmentsHTTPAndHistory(t *testing.T) {
	s := testStore(t)
	chat := dshWorkspaceChat(t, s)
	runner := &workspaceDSHAttachmentRunner{}
	a := NewApp(s, runner, "", "")
	// 此夹具只验证原生附件，不实现 MCP 挂载；显式关闭独立的 bridge 接入。
	a.settings.DSHMCPBridgeEnabled = false
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, "dsh-owner")
	r := multipartMessageRequest(t, "/api/chats/"+chat.ID+"/messages", map[string]string{"message": "inspect file"}, []struct {
		name string
		data []byte
	}{{"notes.txt", []byte("synthetic notes")}})
	r.AddCookie(cookie)
	r.Header.Set("X-CSRF-Token", csrf)
	r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != http.StatusAccepted {
		t.Fatalf("message status=%d %s", w.Code, w.Body.String())
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		latest, _ := s.Get(chat.ID)
		if latest.Status != chatmodel.StatusRunning {
			if latest.Status != chatmodel.StatusCompleted {
				t.Fatalf("attachment turn failed %+v", latest.Turns)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("attachment turn timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	runner.dshMu.Lock()
	materialized := len(runner.files)
	runner.dshMu.Unlock()
	if materialized != 1 {
		t.Fatal("attachment was not delivered to runner")
	}
	get := func(path string, caps bool) *httptest.ResponseRecorder {
		r := localRequest(http.MethodGet, path, nil)
		r.AddCookie(cookie)
		if caps {
			r.Header.Set("X-Spool-Client-Capabilities", "agent-profiles-v1, dsh-native-v1")
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	w = get("/api/chats/"+chat.ID, true)
	if w.Code != 200 {
		t.Fatalf("history %d %s", w.Code, w.Body.String())
	}
	var snapshot chatmodel.Session
	if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	var file *chatmodel.Attachment
	for _, part := range snapshot.Transcript.Parts {
		if part.Attachment != nil {
			file = part.Attachment
			break
		}
	}
	if file == nil || file.ID == "" || file.Name != "notes.txt" || file.Size != len("synthetic notes") || !strings.HasPrefix(file.PreviewURL, "/api/chats/"+chat.ID+"/attachments?") || file.DownloadURL != file.PreviewURL+"&download=1" {
		t.Fatalf("history attachment %+v", file)
	}
	if strings.Contains(w.Body.String(), "sha256:") || strings.Contains(w.Body.String(), "spool-attachments-") {
		t.Fatal("native attachment identity or path leaked")
	}
	runner.dshMu.Lock()
	reads, attachmentReads := runner.reads, runner.attachmentReads
	runner.dshMu.Unlock()
	w = get(file.DownloadURL, false)
	runner.dshMu.Lock()
	extraHistory := runner.reads - reads
	extraAttachment := runner.attachmentReads - attachmentReads
	runner.dshMu.Unlock()
	if extraHistory != 0 || extraAttachment != 1 {
		t.Fatalf("attachment request repeated history reads: history=%d attachment=%d", extraHistory, extraAttachment)
	}
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), []byte("synthetic notes")) || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("download %d %s", w.Code, w.Body.String())
	}
	other, err := s.CreateChat(chat.UserID, chat.ProjectID, chatmodel.BackendDSH)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetNativeSession(other.ID, "other-session"); err != nil {
		t.Fatal(err)
	}
	w = get(strings.Replace(file.DownloadURL, chat.ID, other.ID, 1), false)
	if w.Code != 404 {
		t.Fatalf("foreign chat attachment status=%d", w.Code)
	}
	w = get("/api/chats/"+chat.ID+"/attachments?id=dsh:unknown", false)
	if w.Code != 404 {
		t.Fatalf("unknown attachment status=%d", w.Code)
	}
	w = get("/api/chats/"+chat.ID+"/attachments?id=sha256:arbitrary", false)
	if w.Code != 404 {
		t.Fatalf("native ID query status=%d", w.Code)
	}
	if err := a.validateDSHInput(chat, messageInput{Message: "/help", files: []uploadedAttachment{{Attachment: chatmodel.Attachment{Name: "notes.txt"}, Data: []byte("x")}}}, chatmodel.CodexOptions{}); err == nil {
		t.Fatal("command attachment accepted")
	}
}

func TestDSHImageAttachmentPreviewAndDownload(t *testing.T) {
	for _, claimed := range []string{"", "image/jpeg"} {
		name := claimed
		if name == "" {
			name = "missing-media-type"
		}
		t.Run(name, func(t *testing.T) {
			s := testStore(t)
			chat := dshWorkspaceChat(t, s)
			runner := &workspaceDSHAttachmentRunner{}
			a := NewApp(s, runner, "", "")
			t.Cleanup(func() { _ = a.Close() })
			cookie, _ := loginRequest(t, a, "dsh-owner")
			if _, err := a.runTurn(t.Context(), chat.ID, "create native session", nil); err != nil {
				t.Fatal(err)
			}
			data := acpTestPNG(t)
			part := chatmodel.Part{ID: "dsh:image:one", Role: "assistant", Kind: "image",
				Attachment:       &chatmodel.Attachment{Name: "preview.png", MediaType: claimed, Size: len(data)},
				NativeAttachment: &chatmodel.AttachmentNative{ID: "sha256:native", Bytes: int64(len(data)), Width: 4, Height: 4}}
			runner.dshMu.Lock()
			runner.history.Parts = append(runner.history.Parts, part)
			runner.history.Turns[0].PartEnd++
			runner.data[part.ID] = data
			runner.dshMu.Unlock()
			decorateDSHAttachment(chat.ID, &part)
			if part.Attachment.DownloadURL != part.Attachment.PreviewURL+"&download=1" {
				t.Fatalf("missing separate download URL: %+v", part.Attachment)
			}
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				for _, download := range []bool{false, true} {
					path, disposition, mediaType := part.Attachment.PreviewURL, "inline", "image/png"
					if download {
						path, disposition, mediaType = part.Attachment.DownloadURL, "attachment", "application/octet-stream"
					}
					runner.dshMu.Lock()
					reads, attachmentReads := runner.reads, runner.attachmentReads
					runner.dshMu.Unlock()
					r := localRequest(method, path, nil)
					r.AddCookie(cookie)
					w := httptest.NewRecorder()
					a.ServeHTTP(w, r)
					if w.Code != http.StatusOK || w.Header().Get("Content-Type") != mediaType || !strings.HasPrefix(w.Header().Get("Content-Disposition"), disposition) || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
						t.Fatalf("%s download=%v: status=%d headers=%v body=%s", method, download, w.Code, w.Header(), w.Body.String())
					}
					if method == http.MethodGet && !bytes.Equal(w.Body.Bytes(), data) || method == http.MethodHead && w.Body.Len() != 0 {
						t.Fatalf("%s download=%v returned incorrect body", method, download)
					}
					runner.dshMu.Lock()
					extraHistory, extraAttachment := runner.reads-reads, runner.attachmentReads-attachmentReads
					runner.dshMu.Unlock()
					if extraHistory != 0 || extraAttachment != 1 {
						t.Fatalf("%s download=%v repeated history: %d attachment: %d", method, download, extraHistory, extraAttachment)
					}
				}
			}
			testUser(t, s, "other-attachment-viewer")
			otherCookie, _ := loginRequest(t, a, "other-attachment-viewer")
			runner.dshMu.Lock()
			reads := runner.attachmentReads
			runner.dshMu.Unlock()
			r := localRequest(http.MethodGet, part.Attachment.DownloadURL, nil)
			r.AddCookie(otherCookie)
			w := httptest.NewRecorder()
			a.ServeHTTP(w, r)
			runner.dshMu.Lock()
			extra := runner.attachmentReads - reads
			runner.dshMu.Unlock()
			if w.Code != http.StatusNotFound || extra != 0 {
				t.Fatalf("unauthorized read reached runner: status=%d reads=%d", w.Code, extra)
			}
		})
	}
}

type workspaceDSHFinalAttachmentRunner struct {
	workspaceDSHRunner
	parts []chatmodel.Part
}

func (r *workspaceDSHFinalAttachmentRunner) Run(ctx context.Context, q agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	result, err := r.workspaceDSHRunner.Run(ctx, q, emit)
	result.PartsFinal = true
	result.Parts = ownedParts(r.parts)
	return result, err
}

func TestDSHCompletedAttachmentMetadata(t *testing.T) {
	for _, streamed := range []bool{false, true} {
		t.Run(fmt.Sprintf("streamed=%v", streamed), func(t *testing.T) {
			s := testStore(t)
			chat := dshWorkspaceChat(t, s)
			runner := &workspaceDSHFinalAttachmentRunner{}
			for _, kind := range []string{"image", "file"} {
				part := chatmodel.Part{ID: "dsh:" + kind + ":final", Role: "assistant", Kind: kind, Text: "[" + kind + "]",
					Attachment:       &chatmodel.Attachment{Name: "output-" + kind, Size: 10},
					NativeAttachment: &chatmodel.AttachmentNative{ID: "sha256:native-" + kind, Bytes: 10}}
				runner.parts = append(runner.parts, part)
				if streamed {
					runner.events = append(runner.events, agent.AgentEvent{Type: "part", Part: &part})
				}
			}
			a := NewApp(s, runner, "", "")
			t.Cleanup(func() { _ = a.Close() })
			if _, err := a.runTurn(t.Context(), chat.ID, "generate attachments", nil); err != nil {
				t.Fatal(err)
			}
			a.liveMu.Lock()
			completed, exists := a.completed[chat.ID]
			parts := ownedParts(completed.turn.Parts)
			a.liveMu.Unlock()
			if !exists || len(parts) != 3 || parts[0].Role != "user" || parts[0].Text != "generate attachments" {
				t.Fatalf("completed input prefix lost: exists=%v parts=%+v", exists, parts)
			}
			for _, part := range parts[1:] {
				file := part.Attachment
				if file == nil || file.ID != part.ID || file.PreviewURL == "" || file.DownloadURL != file.PreviewURL+"&download=1" {
					t.Fatalf("completed attachment metadata lost: %+v", file)
				}
				address, err := url.Parse(file.DownloadURL)
				if err != nil || address.Path != "/api/chats/"+chat.ID+"/attachments" || address.Query().Get("id") != part.ID || address.Query().Get("download") != "1" {
					t.Fatalf("invalid completed attachment URL: %q %v", file.DownloadURL, err)
				}
			}
			for _, part := range runner.parts {
				if part.Attachment.ID != "" || part.Attachment.PreviewURL != "" || part.Attachment.DownloadURL != "" {
					t.Fatal("decorating final parts mutated runner-owned metadata")
				}
			}
			body, err := json.Marshal(completed.turn)
			if err != nil || strings.Contains(string(body), "sha256:") {
				t.Fatalf("native attachment locator leaked: %s %v", body, err)
			}
		})
	}
}
