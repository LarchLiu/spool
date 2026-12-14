package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

func acpSkillFixture(t *testing.T, text string) library.Entry {
	t.Helper()
	entry, err := library.NormalizeEntry(library.Entry{ID: chatmodel.NewID(), Kind: library.KindSkill, Name: "Inspect Library", Enabled: true, Skill: &library.Skill{Files: []library.File{
		{Path: "SKILL.md", Content: []byte("---\nname: inspect-library\ndescription: Inspect fixture resources\n---\n" + text)},
		{Path: "scripts/check.sh", Content: []byte("#!/bin/sh\nexit 0\n"), Executable: true},
		{Path: "references/data.bin", Content: []byte{0, 255, 128, 1}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

func TestACPLibrarySkillMaterializationAndLifecycle(t *testing.T) {
	spool := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}}})
	}))
	defer spool.Close()
	request, profile := acpHTTPFixture(t)
	entry := acpSkillFixture(t, "private-skill-body-sentinel")
	request.Library = library.Runtime{Skills: []library.Entry{entry}}
	request.MCP = &MCPServer{URL: spool.URL + "/mcp", Token: strings.Repeat("x", 43)}
	request.Prompt = "/library:" + entry.ID + " inspect the binary"
	runner := acpTestRunner(t, profile)
	var directory string
	request.BeforeTranscript = func(ctx context.Context) error {
		var err error
		directory, err = runner.LibrarySkillDirectory(request.ChatID, entry.ID, entry.Revision)
		if err != nil {
			return err
		}
		binary, err := os.ReadFile(filepath.Join(directory, "references", "data.bin"))
		if err != nil || string(binary) != string([]byte{0, 255, 128, 1}) {
			t.Fatal("binary resource changed", err)
		}
		info, err := os.Stat(filepath.Join(directory, "scripts", "check.sh"))
		if err != nil || info.Mode().Perm() != 0700 {
			t.Fatal("script execution bit changed", err)
		}
		if _, err = runner.LibrarySkillDirectory(request.ChatID, entry.ID, "stale"); err == nil {
			t.Fatal("stale Skill revision accepted")
		}
		return nil
	}
	first, _ := runACPFixture(t, runner, request)
	if directory == "" {
		t.Fatal("Skill was not materialized")
	}
	for _, call := range acpHTTPRequests(t, request.WorkingDirectory) {
		if call.Method == "session/prompt" {
			if strings.Contains(string(call.Params), "private-skill-body-sentinel") || !strings.Contains(string(call.Params), "library.skill") || !strings.Contains(string(call.Params), "inspect the binary") {
				t.Fatal("Skill body expanded or loader absent", string(call.Params))
			}
		}
	}
	previous := currentACPProcess(t, runner, request.ChatID)
	previousDirectory := directory
	entry.Skill.Files[0].Content = append(entry.Skill.Files[0].Content, []byte("\nnew revision")...)
	entry, _ = library.NormalizeEntry(entry)
	request.NativeSessionID, request.TurnID = first.SessionID, chatmodel.NewID()
	request.Library.Skills = []library.Entry{entry}
	second, _ := runACPFixture(t, runner, request)
	select {
	case <-previous.done:
	default:
		t.Fatal("Skill revision did not reap old process")
	}
	if second.SessionID != first.SessionID || directory == previousDirectory {
		t.Fatal("Skill revision reused old tree or new native session")
	}
	if _, err := os.Stat(previousDirectory); !os.IsNotExist(err) {
		t.Fatal("old Skill tree was not cleaned", err)
	}
	if err := runner.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(directory); !os.IsNotExist(err) {
		t.Fatal("Skill tree survived Close", err)
	}
	if _, err := runner.LibrarySkillDirectory(request.ChatID, entry.ID, entry.Revision); err == nil {
		t.Fatal("closed Skill directory available")
	}
}

func TestACPLibrarySkillInputFailsClosed(t *testing.T) {
	request, _ := acpHTTPFixture(t)
	entry := acpSkillFixture(t, "body-not-a-prompt")
	request.Library = library.Runtime{Skills: []library.Entry{entry}}
	request.Prompt = "/library:" + entry.ID
	if err := validateACPRequest(request); err == nil {
		t.Fatal("Skill accepted without Spool MCP")
	}
	request.MCP = &MCPServer{URL: "http://127.0.0.1:1/mcp", Token: strings.Repeat("x", 43)}
	request.Prompt = "/library:" + chatmodel.NewID()
	if err := validateACPRequest(request); err == nil {
		t.Fatal("unknown Skill fell back to prompt")
	}
	request.Prompt = "/skills reload"
	if err := validateACPRequest(request); err == nil {
		t.Fatal("unverified native command was sent")
	}
	request.Prompt = "/library:" + entry.ID
	if err := validateACPRequest(request); err != nil {
		t.Fatal(err)
	}
}
