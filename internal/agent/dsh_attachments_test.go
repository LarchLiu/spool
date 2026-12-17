package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

type dshFixtureUpload struct {
	session string
	kind    string
	ref     chatmodel.AttachmentNative
	data    []byte
}

func dshTestPNG(t *testing.T) []byte {
	t.Helper()
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func dshTestAttachment(t *testing.T, name, mediaType string, data []byte) chatmodel.AgentAttachment {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return chatmodel.AgentAttachment{Attachment: chatmodel.Attachment{ID: chatmodel.NewID(), Name: name, MediaType: mediaType, Size: len(data)}, Path: path}
}

func (f *dshFixture) serveAttachmentUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/octet-stream" {
		http.Error(w, "upload protocol", 400)
		return
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "body", 400)
		return
	}
	id, name := r.URL.Query().Get("sessionId"), r.URL.Query().Get("name")
	kind, mediaType := "file", r.URL.Query().Get("mediaType")
	digest := sha256.Sum256(data)
	ref := chatmodel.AttachmentNative{ID: fmt.Sprintf("sha256:%x", digest), Name: name, Bytes: int64(len(data))}
	if mediaType != "" {
		kind = "image"
		config, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			http.Error(w, "image", 400)
			return
		}
		ref.MediaType, ref.Width, ref.Height = mediaType, config.Width, config.Height
	}
	f.mu.Lock()
	f.requests = append(f.requests, "attachment/upload")
	f.args = append(f.args, nil)
	failed := f.uploadFailure
	started := f.uploadStarted
	if f.uploads == nil {
		f.uploads = make(map[string]dshFixtureUpload)
	}
	receipt := fmt.Sprintf("receipt-%d", len(f.uploads))
	if !failed {
		f.uploads[receipt] = dshFixtureUpload{id, kind, ref, data}
	}
	f.mu.Unlock()
	if started != nil {
		close(started)
		<-r.Context().Done()
		return
	}
	if failed {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]any{"code": "upload/rejected", "message": "fixture upload rejected"}})
		return
	}
	if kind == "file" {
		path := filepath.Join(f.cwd, "attachments", "v1", "files", ref.ID[7:9], ref.ID[7:], name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			f.t.Error(err)
			return
		}
		if err := os.WriteFile(path, data, 0400); err != nil {
			f.t.Error(err)
			return
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "value": map[string]any{"receiptId": receipt, kind: ref}})
}

func (f *dshFixture) nativeUploadedContent(id string, raw json.RawMessage) []any {
	var content []map[string]json.RawMessage
	_ = json.Unmarshal(raw, &content)
	var result []any
	attachments := false
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, block := range content {
		var kind, receipt string
		_ = json.Unmarshal(block["type"], &kind)
		if kind == "text" {
			result = append(result, block)
			continue
		}
		_ = json.Unmarshal(block["receiptId"], &receipt)
		upload, ok := f.uploads[receipt]
		if ok && upload.session == id {
			result = append(result, map[string]any{"type": upload.kind, "attachment": upload.ref})
			attachments = true
		}
	}
	if !attachments {
		return nil
	}
	return result
}

func (f *dshFixture) fixtureImageRead(id string, raw json.RawMessage) any {
	var ref chatmodel.AttachmentNative
	_ = json.Unmarshal(raw, &ref)
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, upload := range f.uploads {
		if upload.session == id && upload.kind == "image" && upload.ref.ID == ref.ID {
			return map[string]any{"attachment": upload.ref, "data": base64.StdEncoding.EncodeToString(upload.data)}
		}
	}
	return nil
}

func TestDSHAttachmentsNativeTurnAndRead(t *testing.T) {
	for _, text := range []string{"inspect attachments", ""} {
		t.Run(fmt.Sprintf("text=%t", text != ""), func(t *testing.T) {
			f := newDSHFixture(t)
			r := f.runner(t)
			files := []chatmodel.AgentAttachment{dshTestAttachment(t, "photo.png", "image/png", dshTestPNG(t)), dshTestAttachment(t, "notes.txt", "text/plain", []byte("synthetic notes"))}
			q := AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, Prompt: text, Attachments: files, Files: files}
			result, err := r.Run(context.Background(), q, nil)
			if err != nil {
				t.Fatal(err)
			}
			history, err := r.History(context.Background(), result.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			var found []chatmodel.Part
			for _, part := range history.Parts {
				if part.NativeAttachment != nil {
					found = append(found, part)
				}
			}
			if len(found) != 2 || found[0].Kind != "image" || found[1].Kind != "file" {
				t.Fatalf("attachment order %+v", found)
			}
			for i, part := range found {
				loaded, data, err := r.Attachment(context.Background(), result.SessionID, part.ID, f.cwd)
				original, readErr := os.ReadFile(files[i].Path)
				if err != nil || readErr != nil || loaded.ID != part.ID || !bytes.Equal(data, original) {
					t.Fatalf("read %d err=%v", i, err)
				}
				public, _ := json.Marshal(part)
				if strings.Contains(string(public), "sha256:") || strings.Contains(string(public), f.cwd) {
					t.Fatalf("native reference leaked: %s", public)
				}
			}
			if _, _, err := r.Attachment(context.Background(), result.SessionID, found[0].ID, t.TempDir()); err == nil {
				t.Fatal("foreign directory accepted")
			}
			if _, _, err := r.Attachment(context.Background(), "different-session", found[0].ID, f.cwd); err == nil {
				t.Fatal("foreign session accepted")
			}
		})
	}
}

func TestDSHAttachmentsReadNativeImageLimits(t *testing.T) {
	for _, size := range []int{1300, 2200, 2400} {
		t.Run(fmt.Sprintf("pixels=%d", size), func(t *testing.T) {
			imageData := image.NewNRGBA(image.Rect(0, 0, size, size))
			for i := 0; i < len(imageData.Pix); i += 4 {
				imageData.Pix[i], imageData.Pix[i+1], imageData.Pix[i+2], imageData.Pix[i+3] = byte(i), byte(i>>8), byte(i>>16), 255
			}
			var encoded bytes.Buffer
			encoder := png.Encoder{CompressionLevel: png.NoCompression}
			if err := encoder.Encode(&encoded, imageData); err != nil {
				t.Fatal(err)
			}
			data := encoded.Bytes()
			if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
				t.Fatal("fixture must be a complete decodable image", err)
			}
			if len(data) <= maxAgentAttachmentBytes || size == 2200 && len(data) <= 12<<20 || size == 2400 && len(data) <= maxAgentTotalAttachmentBytes {
				t.Fatalf("fixture did not reach intended byte boundary: %d", len(data))
			}
			if _, err := validateSafeImageBytes("image/png", data); err == nil {
				t.Fatal("native read allowance leaked into upload validation")
			}
			f := newDSHFixture(t)
			r := f.runner(t)
			const session = "native-image"
			digest := sha256.Sum256(data)
			ref := chatmodel.AttachmentNative{ID: fmt.Sprintf("sha256:%x", digest), Name: "photo.png", MediaType: "image/png", Bytes: int64(len(data)), Width: size, Height: size}
			raw, err := json.Marshal(map[string]any{"id": "native-input", "role": "user", "source": map[string]any{"kind": "user"}, "content": []any{map[string]any{"type": "image", "attachment": ref}}})
			if err != nil {
				t.Fatal(err)
			}
			f.uploads = map[string]dshFixtureUpload{"native": {session: session, kind: "image", ref: ref, data: data}}
			f.publish(session, []dshRecord{dshTestRecord(0, "turn/start", `{"turn":0}`), dshTestRecord(1, "user/message", string(raw)), dshTestRecord(2, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`)})
			partID := dshIdentity(session, "seq", 1) + ":block:0"
			_, loaded, err := r.Attachment(context.Background(), session, partID, f.cwd)
			if size == 2400 {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("oversize native image must remain non-downloadable: %v", err)
				}
				if _, err := validateSafeImageBytesLimit("image/png", data, maxAgentTotalAttachmentBytes); err == nil {
					t.Fatal("oversize native image bytes accepted")
				}
				f.mu.Lock()
				defer f.mu.Unlock()
				for _, method := range f.requests {
					if method == "session/attachment" {
						t.Fatal("oversize image requested from native host")
					}
				}
				return
			}
			if err != nil || !bytes.Equal(loaded, data) {
				t.Fatalf("native image read bytes=%d: %v", len(data), err)
			}
		})
	}
}

func TestDSHAttachmentsResumeWithUnsupportedNativeHistory(t *testing.T) {
	f := newDSHFixture(t)
	r := f.runner(t)
	const session = "native-oversize"
	f.publish(session, []dshRecord{
		dshTestRecord(0, "turn/start", `{"turn":0}`),
		dshTestRecord(1, "user/message", `{"id":"human","role":"user","source":{"kind":"user"},"content":[{"type":"file","attachment":{"attachmentId":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","name":"large.txt","bytes":20971520}}]}`),
		dshTestRecord(2, "turn/end", `{"turn":0,"reason":{"kind":"completed"}}`),
	})
	q := AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, NativeSessionID: session, WorkingDirectory: f.cwd, Prompt: "continue"}
	if result, err := r.Run(context.Background(), q, nil); err != nil || result.SessionID != session {
		t.Fatalf("unsupported old attachment blocked new turn: result=%+v err=%v", result, err)
	}
}

func TestDSHAttachmentsRejectEmptyInputBeforePrompt(t *testing.T) {
	f := newDSHFixture(t)
	r := f.runner(t)
	q := AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, Prompt: " \t\n "}
	if _, err := r.Run(context.Background(), q, nil); err == nil || !strings.Contains(err.Error(), "input is empty") {
		t.Fatalf("empty input accepted or validation error lost: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, method := range f.requests {
		if method == "session/prompt" || method == "session/cancel" {
			t.Fatalf("empty input reached native prompt lifecycle: %s", method)
		}
	}
}

func TestDSHAttachmentsRejectBeforePrompt(t *testing.T) {
	for _, kind := range []string{"upload", "invalid-image", "missing-file", "symlink", "size-changed"} {
		t.Run(kind, func(t *testing.T) {
			f := newDSHFixture(t)
			r := f.runner(t)
			file := dshTestAttachment(t, "photo.png", "image/png", dshTestPNG(t))
			q := AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, Prompt: "inspect", Files: []chatmodel.AgentAttachment{file}}
			switch kind {
			case "upload":
				f.uploadFailure = true
			case "invalid-image":
				_ = os.WriteFile(file.Path, []byte("not an image"), 0600)
				q.Files[0].Size = len("not an image")
			case "missing-file":
				_ = os.Remove(file.Path)
			case "symlink":
				_ = os.Remove(file.Path)
				if err := os.Symlink(t.TempDir(), file.Path); err != nil {
					t.Fatal(err)
				}
			case "size-changed":
				q.Files[0].Size++
			}
			if _, err := r.Run(context.Background(), q, nil); err == nil {
				t.Fatal("invalid attachment accepted")
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, method := range f.requests {
				if method == "session/prompt" {
					t.Fatal("prompt sent after attachment rejection")
				}
				if kind != "upload" && method == "attachment/upload" {
					t.Fatal("upload occurred before validation")
				}
			}
		})
	}
}

func TestDSHAttachmentsNativeModelAdmission(t *testing.T) {
	for _, imageInput := range []bool{true, false} {
		t.Run(fmt.Sprintf("image=%t", imageInput), func(t *testing.T) {
			f := newDSHFixture(t)
			r := f.runner(t)
			file := dshTestAttachment(t, "notes.txt", "text/plain", []byte("synthetic notes"))
			if imageInput {
				file = dshTestAttachment(t, "photo.png", "image/png", dshTestPNG(t))
			}
			model, _ := json.Marshal(dshModelID("fixture", "second"))
			q := AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, Files: []chatmodel.AgentAttachment{file}, ConfigOptions: chatmodel.AgentConfigSettings{"model": model}}
			_, err := r.Run(context.Background(), q, nil)
			if imageInput {
				if err == nil || !strings.Contains(err.Error(), "does not support image input") {
					t.Fatalf("native image admission: %v", err)
				}
			} else if err != nil {
				t.Fatal("text-only model rejected a file", err)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			prompts, uploads := 0, 0
			for _, method := range f.requests {
				if method == "session/prompt" {
					prompts++
				}
				if method == "attachment/upload" {
					uploads++
				}
			}
			if prompts != 1 || uploads != 1 {
				t.Fatalf("native request retried: prompts=%d uploads=%d", prompts, uploads)
			}
			if imageInput {
				for _, records := range f.records {
					if len(records) != 0 {
						t.Fatal("rejected image persisted a message")
					}
				}
			}
		})
	}
}

func TestDSHAttachmentsCancelUploadBeforePrompt(t *testing.T) {
	f := newDSHFixture(t)
	f.uploadStarted = make(chan struct{})
	r := f.runner(t)
	file := dshTestAttachment(t, "notes.txt", "text/plain", []byte("synthetic notes"))
	q := AgentRequest{ChatID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.cwd, Files: []chatmodel.AgentAttachment{file}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := r.Run(ctx, q, nil); done <- err }()
	select {
	case <-f.uploadStarted:
	case err := <-done:
		t.Fatalf("upload did not start: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("upload did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("upload cancellation identity was lost: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled upload did not stop")
	}
	if state := r.Snapshot(q.ChatID); state == nil || state.Cleanup != "" {
		t.Fatalf("upload cancellation poisoned session: %+v", state)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, method := range f.requests {
		if method == "session/prompt" {
			t.Fatal("cancelled upload sent a prompt")
		}
	}
}

func TestDSHAttachmentsUploadPreservesHostFailure(t *testing.T) {
	f := newDSHFixture(t)
	f.uploadStarted = make(chan struct{})
	c := f.client(t)
	file := dshTestAttachment(t, "notes.txt", "text/plain", []byte("synthetic notes"))
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_, err := c.uploadAttachment(ctx, "native-session", dshUpload{file: file, data: []byte("synthetic notes")})
		done <- err
	}()
	select {
	case <-f.uploadStarted:
	case err := <-done:
		t.Fatalf("upload did not start: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("upload did not start")
	}
	failure := errors.New("fixture mux disconnected")
	c.fail(failure)
	select {
	case err := <-done:
		if !errors.Is(err, failure) || errors.Is(err, context.Canceled) {
			t.Fatalf("host failure identity was lost or became caller cancellation: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("disconnected host did not stop upload")
	}
}

func TestDSHAttachmentHomeUsesHostLaunchEnvironment(t *testing.T) {
	userHome, cwd := t.TempDir(), t.TempDir()
	for _, value := range []string{"", "   ", "~", " ~/native ", "~/native", " relative ", "relative", " " + filepath.Join(cwd, "explicit") + " ", filepath.Join(cwd, "explicit")} {
		want := strings.TrimSpace(value)
		switch want {
		case "":
			want = filepath.Join(userHome, ".dsh")
		case "~":
			want = userHome
		case "~/native":
			want = filepath.Join(userHome, "native")
		case "relative":
			want = filepath.Join(cwd, want)
		}
		cmd := &exec.Cmd{Env: []string{"DSH_HOME=" + value}, Dir: cwd}
		if got := dshAttachmentHome(cmd, userHome); got != want {
			t.Fatalf("home %q: got %q want %q", value, got, want)
		}
	}
	if got := dshAttachmentHome(&exec.Cmd{}, "relative"); got != "" {
		t.Fatalf("invalid host home accepted: %q", got)
	}
	if got := dshAttachmentHome(&exec.Cmd{Env: []string{"DSH_HOME=relative"}}, userHome); got != "" {
		t.Fatalf("relative home without launch directory accepted: %q", got)
	}
	cmd := &exec.Cmd{Env: []string{"DSH_HOME=relative"}, Dir: cwd}
	t.Chdir(t.TempDir())
	if got := dshAttachmentHome(cmd, userHome); got != filepath.Join(cwd, "relative") {
		t.Fatalf("home changed with process cwd: %q", got)
	}
	want := filepath.Join(userHome, ".dsh")
	if runtime.GOOS == "windows" {
		want = filepath.Join(cwd, "native")
	}
	if got := dshAttachmentHome(&exec.Cmd{Env: []string{"dsh_home=native"}, Dir: cwd}, userHome); got != want {
		t.Fatalf("platform environment key matching: got %q want %q", got, want)
	}
}

func TestDSHAttachmentLimitsAndStorageIntegrity(t *testing.T) {
	file := dshTestAttachment(t, "notes.txt", "text/plain", []byte("original"))
	q := AgentRequest{Prompt: "inspect", Files: []chatmodel.AgentAttachment{file}}
	if err := validateDSHAttachments(q); err != nil {
		t.Fatal(err)
	}
	for _, count := range []int{6, 7} {
		q.Files = make([]chatmodel.AgentAttachment, count)
		for i := range q.Files {
			q.Files[i] = file
		}
		if (validateDSHAttachments(q) == nil) != (count == 6) {
			t.Fatalf("count %d", count)
		}
	}
	q.Files = []chatmodel.AgentAttachment{file}
	q.Files[0].Size = maxAgentAttachmentBytes
	if err := validateDSHAttachments(q); err != nil {
		t.Fatal(err)
	}
	q.Files[0].Size++
	if err := validateDSHAttachments(q); err == nil {
		t.Fatal("oversize accepted")
	}
	q.Files = make([]chatmodel.AgentAttachment, 5)
	for i := range q.Files {
		q.Files[i] = file
		q.Files[i].Size = maxAgentAttachmentBytes
	}
	if err := validateDSHAttachments(q); err == nil {
		t.Fatal("aggregate overflow accepted")
	}
	q.Files = q.Files[:4]
	if err := validateDSHAttachments(q); err != nil {
		t.Fatal("aggregate boundary rejected", err)
	}

	home := t.TempDir()
	data := []byte("original")
	hash := sha256.Sum256(data)
	ref := chatmodel.AttachmentNative{ID: fmt.Sprintf("sha256:%x", hash), Name: "notes.txt", Bytes: int64(len(data))}
	path := filepath.Join(home, "attachments", "v1", "files", ref.ID[7:9], ref.ID[7:], ref.Name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readDSHStoredFile(context.Background(), home, ref); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readDSHStoredFile(context.Background(), home, ref); err == nil {
		t.Fatal("modified file accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file.Path, path); err != nil {
		t.Fatal(err)
	}
	if _, err := readDSHStoredFile(context.Background(), home, ref); err == nil {
		t.Fatal("symlink accepted")
	}
	ref.Name = "../outside"
	if _, err := readDSHStoredFile(context.Background(), home, ref); err == nil {
		t.Fatal("path traversal accepted")
	}
}
