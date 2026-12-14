package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spool/internal/library"
	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

func testPNGBytes(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	img.Set(0, 0, color.RGBA{R: 12, G: 180, B: 90, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestACPPromptBlocksWithImageAndFileAttachments(t *testing.T) {
	request, profile := acpPublicFixture(t)
	profile.Env = append(profile.Env, "SPOOL_TEST_ACP_IMAGE=1")
	runner := acpTestRunner(t, profile)

	dir := t.TempDir()
	pngData := testPNGBytes(t, 4, 4)
	imgPath := filepath.Join(dir, "screen shot.png")
	txtPath := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(imgPath, pngData, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(txtPath, []byte("hello log"), 0600); err != nil {
		t.Fatal(err)
	}
	files := []chatmodel.AgentAttachment{
		{Attachment: chatmodel.Attachment{ID: chatmodel.NewID(), Name: "screen shot.png", MediaType: "image/png", Size: len(pngData)}, Path: imgPath},
		{Attachment: chatmodel.Attachment{ID: chatmodel.NewID(), Name: "notes.txt", MediaType: "text/plain", Size: 9}, Path: txtPath},
	}

	state, err := runner.Prepare(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if !PublicAgentState(state).Capabilities.Media {
		t.Fatalf("expected Media capability when promptCapabilities.image=true: %+v", PublicAgentState(state).Capabilities)
	}

	request.NativeSessionID = state.SessionID
	request.Prompt = "Please inspect these"
	request.Files = files
	request.Attachments = files
	result, _ := runACPFixture(t, runner, request)
	if result.SessionID != state.SessionID {
		t.Fatalf("unexpected session: %+v", result)
	}

	frames := fixtureLog(t, request)
	var promptParams map[string]any
	for _, frame := range frames {
		if frame["method"] == "session/prompt" {
			promptParams, _ = frame["params"].(map[string]any)
		}
	}
	if promptParams == nil {
		t.Fatal("missing session/prompt frame")
	}
	blocks, _ := promptParams["prompt"].([]any)
	if len(blocks) != 3 {
		t.Fatalf("expected 3 content blocks (text, image, resource_link), got %d: %#v", len(blocks), blocks)
	}
	textBlock, _ := blocks[0].(map[string]any)
	text, _ := textBlock["text"].(string)
	if textBlock["type"] != "text" || !strings.Contains(text, "Please inspect these") || !strings.Contains(text, attachedFilesMarker) || !strings.Contains(text, imgPath) || !strings.Contains(text, txtPath) {
		t.Fatalf("unexpected text block: %#v", textBlock)
	}
	imageBlock, _ := blocks[1].(map[string]any)
	if imageBlock["type"] != "image" || imageBlock["mimeType"] != "image/png" || imageBlock["data"] != base64.StdEncoding.EncodeToString(pngData) || !strings.HasPrefix(imageBlock["uri"].(string), "file://") {
		t.Fatalf("unexpected image block: %#v", imageBlock)
	}
	linkBlock, _ := blocks[2].(map[string]any)
	if linkBlock["type"] != "resource_link" || linkBlock["name"] != "notes.txt" || linkBlock["mimeType"] != "text/plain" || !strings.HasPrefix(linkBlock["uri"].(string), "file://") {
		t.Fatalf("unexpected resource_link block: %#v", linkBlock)
	}

	// Attachment-only prompt (empty text) also works cleanly.
	request.Prompt = ""
	request.Files = files[:1]
	request.Attachments = files[:1]
	if _, err := runner.Run(t.Context(), request, nil); err != nil {
		t.Fatalf("attachment-only ACP prompt failed: %v", err)
	}
}

func TestACPRunnerRejectsImageAttachmentWithoutAgentCapabilityBeforeTranscript(t *testing.T) {
	request, profile := acpPublicFixture(t)
	// No SPOOL_TEST_ACP_IMAGE => promptCapabilities.image is false.
	runner := acpTestRunner(t, profile)

	imgPath := filepath.Join(t.TempDir(), "pic.png")
	pngData := testPNGBytes(t, 2, 2)
	if err := os.WriteFile(imgPath, pngData, 0600); err != nil {
		t.Fatal(err)
	}
	file := chatmodel.AgentAttachment{Attachment: chatmodel.Attachment{ID: chatmodel.NewID(), Name: "pic.png", MediaType: "image/png", Size: len(pngData)}, Path: imgPath}
	beforeCalled := false
	sessionEmitted := false
	request.Prompt = "describe"
	request.Files = []chatmodel.AgentAttachment{file}
	request.Attachments = []chatmodel.AgentAttachment{file}
	request.BeforeTranscript = func(context.Context) error {
		beforeCalled = true
		return nil
	}
	if _, err := runner.Run(t.Context(), request, func(event AgentEvent) error {
		if event.Type == "session" {
			sessionEmitted = true
		}
		return nil
	}); err == nil {
		t.Fatal("expected image attachment to be rejected when agent does not advertise promptCapabilities.image")
	}
	if beforeCalled || sessionEmitted {
		t.Fatalf("unexpected side effect before prompt block validation: before=%v session=%v", beforeCalled, sessionEmitted)
	}
	if fixtureCount(t, request, "session/new") != 0 || fixtureCount(t, request, "session/prompt") != 0 {
		t.Fatalf("remote session or prompt was sent despite unsupported image attachment: new=%d prompt=%d", fixtureCount(t, request, "session/new"), fixtureCount(t, request, "session/prompt"))
	}

	// Reusing an already-prepared healthy process rejects unsupported image attachment without killing the process.
	prepareReq, profile2 := acpPublicFixture(t)
	runner2 := acpTestRunner(t, profile2)
	state, err := runner2.Prepare(t.Context(), prepareReq)
	if err != nil {
		t.Fatal(err)
	}
	badReq := prepareReq
	badReq.NativeSessionID = state.SessionID
	badReq.Prompt = "describe"
	badReq.Files = []chatmodel.AgentAttachment{file}
	badReq.Attachments = []chatmodel.AgentAttachment{file}
	if _, err := runner2.Run(t.Context(), badReq, nil); err == nil {
		t.Fatal("expected image attachment to be rejected on reused process")
	}
	goodReq := prepareReq
	goodReq.NativeSessionID = state.SessionID
	goodReq.Prompt = "plain text still works"
	if _, err := runner2.Run(t.Context(), goodReq, nil); err != nil {
		t.Fatalf("expected healthy ACP process to remain reusable after attachment rejection: %v", err)
	}
	if fixtureCount(t, prepareReq, "initialize") != 1 {
		t.Fatalf("expected healthy ACP process to be reused without re-initializing, initialize count=%d", fixtureCount(t, prepareReq, "initialize"))
	}
}

func TestACPPromptBlocksValidationAndLibraryOrdering(t *testing.T) {
	dir := t.TempDir()
	txtPath := filepath.Join(dir, "doc.txt")
	if err := os.WriteFile(txtPath, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	file := chatmodel.AgentAttachment{Attachment: chatmodel.Attachment{ID: chatmodel.NewID(), Name: "doc.txt", MediaType: "text/plain", Size: 3}, Path: txtPath}

	// Slash command + attachment rejected.
	if err := validateACPRequest(AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendAntigravity, Prompt: "/library:skill-1", Files: []chatmodel.AgentAttachment{file}, Attachments: []chatmodel.AgentAttachment{file}}); err == nil {
		t.Fatal("expected slash command with attachment to fail")
	}
	// Relative path rejected.
	bad := file
	bad.Path = "relative/doc.txt"
	if err := validateACPRequest(AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendAntigravity, Prompt: "hi", Files: []chatmodel.AgentAttachment{bad}, Attachments: []chatmodel.AgentAttachment{bad}}); err == nil {
		t.Fatal("expected relative attachment path to fail")
	}

	// Leading/trailing control characters or whitespace in filename rejected.
	for _, badName := range []string{"\nreport.txt\r\n", "\treport.txt", "report.txt ", "a\x00b.txt", "dir/report.txt", `dir\report.txt`} {
		invalidName := file
		invalidName.Name = badName
		if err := validateACPAttachmentFile(invalidName); err == nil {
			t.Fatalf("expected invalid filename %q to fail validation", badName)
		}
	}

	// Missing file and symlink image attachment rejected without leaking host path.
	missingPath := filepath.Join(dir, "secret-host-dir", "missing.png")
	_, _, err := readACPImageAttachment(chatmodel.AgentAttachment{Attachment: chatmodel.Attachment{Name: "missing.png", MediaType: "image/png", Size: 10}, Path: missingPath})
	if err == nil || strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), "secret-host-dir") {
		t.Fatalf("expected fixed error without host path, got: %v", err)
	}
	realPNG := filepath.Join(dir, "real.png")
	if err := os.WriteFile(realPNG, testPNGBytes(t, 2, 2), 0600); err != nil {
		t.Fatal(err)
	}
	linkPNG := filepath.Join(dir, "link.png")
	if err := os.Symlink(realPNG, linkPNG); err != nil {
		t.Fatal(err)
	}
	_, _, err = readACPImageAttachment(chatmodel.AgentAttachment{Attachment: chatmodel.Attachment{Name: "link.png", MediaType: "image/png", Size: 10}, Path: linkPNG})
	if err == nil || strings.Contains(err.Error(), dir) {
		t.Fatalf("expected symlink image to be rejected without leaking host path, got: %v", err)
	}

	// Library skills wrapper + attachedFilesMarker round-trips through stripACPLibraryPrompt + cleanUserText.
	skillID := chatmodel.NewID()
	skillEntry := library.Entry{
		ID:       skillID,
		Kind:     library.KindSkill,
		Name:     "Skill One",
		Revision: "rev-1",
		Enabled:  true,
		Skill: &library.Skill{
			Description: "desc",
			Files: []library.File{
				{Path: "SKILL.md", Content: []byte("---\nname: Skill One\ndescription: desc\n---\nbody")},
			},
		},
	}
	blocks, err := acpPromptBlocks(AgentRequest{
		ChatID:      chatmodel.NewID(),
		Backend:     chatmodel.BackendAntigravity,
		Prompt:      "check this",
		Files:       []chatmodel.AgentAttachment{file},
		Attachments: []chatmodel.AgentAttachment{file},
		Library:     library.Runtime{Revision: "rev-1", Skills: []library.Entry{skillEntry}},
	}, acp.PromptCapabilities{Image: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 2 || blocks[0].Type != "text" || blocks[1].Type != "resource_link" {
		t.Fatalf("unexpected blocks: %+v", blocks)
	}
	stripped := stripACPLibraryPrompt(blocks[0].Text)
	cleaned := cleanUserText(stripped, false)
	if cleaned.Text != "check this" || len(cleaned.Files) != 1 || cleaned.Files[0].Name != "doc.txt" || cleaned.Files[0].FilePath != txtPath {
		t.Fatalf("expected clean round-trip of library prompt + attachments, got %+v", cleaned)
	}

	// Explicit /library:<id> invocation also strips cleanly back to the user command.
	for _, cmd := range []string{"/library:" + skillID + " prod", "/library:" + skillID} {
		wrapped, err := acpLibraryPrompt(AgentRequest{
			ChatID:  chatmodel.NewID(),
			Backend: chatmodel.BackendAntigravity,
			Prompt:  cmd,
			Library: library.Runtime{Revision: "rev-1", Skills: []library.Entry{skillEntry}},
		})
		if err != nil {
			t.Fatalf("acpLibraryPrompt(%q): %v", cmd, err)
		}
		if got := stripACPLibraryPrompt(wrapped); got != cmd {
			t.Fatalf("stripACPLibraryPrompt(%q) = %q, want %q", cmd, got, cmd)
		}
	}
}
