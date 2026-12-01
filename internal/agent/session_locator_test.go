package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	chatmodel "spool/internal/model"
)

func writeLocatorFile(t testing.TB, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestFindSessionTranscriptPrefersNativeFilename(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex} {
		t.Run(string(backend), func(t *testing.T) {
			root := t.TempDir()
			id := "target-session"
			// A copied/renamed transcript sorts before the provider-owned file.
			// Locating a worktree must find the native filename before opening
			// any unrelated history, including this copy's matching metadata.
			writeLocatorFile(t, filepath.Join(root, "a-copy", "renamed.jsonl"), `{"type":"session_meta","payload":{"id":"target-session"}}`)
			name := id + ".jsonl"
			if backend == chatmodel.BackendCodex {
				name = "rollout-2026-12-01-" + name
			}
			want := filepath.Join(root, "z-worktree", name)
			writeLocatorFile(t, want, "")
			if got := findNativeFile(root, id, backend, "/original/project"); got != want {
				t.Fatalf("located %q, want provider-owned file %q", got, want)
			}
		})
	}
}

func TestSessionFileMatchesReadsOnlyBoundedIdentityMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, data, cwd string
		backend         chatmodel.Backend
		want            bool
	}{
		{"codex header", `{"type":"session_meta","payload":{"id":"target"}}`, "", chatmodel.BackendCodex, true},
		{"claude camel case", `{"type":"user","sessionId":"target","message":{"content":"hello"}}`, "", chatmodel.BackendClaude, true},
		{"claude snake case", `{"type":"system","session_id":"target"}`, "", chatmodel.BackendClaude, true},
		{"skip malformed line", "invalid\n" + `{"sessionId":"target"}`, "", chatmodel.BackendClaude, true},
		{"unrelated identity", `{"session_id":"another-session"}` + "\n" + `{"session_id":"target"}`, "", chatmodel.BackendClaude, false},
		{"large codex header", `{"type":"session_meta","payload":{"base_instructions":{"text":"` + strings.Repeat("x", 256*1024) + `"},"id":"target","cwd":"/project"}}`, "/project", chatmodel.BackendCodex, true},
		{"large claude message", `{"type":"user","message":{"content":"` + strings.Repeat("x", 256*1024) + `"},"cwd":"/project","sessionId":"target"}`, "/project", chatmodel.BackendClaude, true},
		{"large unrelated header", `{"type":"session_meta","payload":{"id":"another-session","base_instructions":{"text":"` + strings.Repeat("x", 128*1024) + `"}}}`, "", chatmodel.BackendCodex, false},
		{"large nested identity", `{"type":"user","message":{"sessionId":"target","content":"` + strings.Repeat("x", 128*1024) + `"}}`, "", chatmodel.BackendClaude, false},
		{"large quoted identity", `{"type":"user","message":{"content":"\"sessionId\":\"target\"` + strings.Repeat("x", 128*1024) + `"}}`, "", chatmodel.BackendClaude, false},
		{"early codex identity on oversized line", `{"type":"session_meta","payload":{"id":"target","cwd":"/project","base_instructions":"` + strings.Repeat("x", 5*1024*1024) + `"}}`, "/project", chatmodel.BackendCodex, true},
		{"early claude identity on oversized line", `{"sessionId":"target","cwd":"/project","message":"` + strings.Repeat("x", 5*1024*1024) + `"}`, "/project", chatmodel.BackendClaude, true},
		{"later complete record after oversized first line", `{"padding":"` + strings.Repeat("x", 5*1024*1024) + `"}` + "\n" + `{"sessionId":"target","cwd":"/project"}`, "/project", chatmodel.BackendClaude, true},
		{"later complete record after a metadata-free prefix", strings.Repeat("{}\n", 32*1024) + `{"sessionId":"target"}`, "", chatmodel.BackendClaude, true},
		{"unrelated payload shape", `{"type":"user","payload":["unrelated"],"sessionId":"target","cwd":"/project"}`, "/project", chatmodel.BackendClaude, true},
		{"missing identity", `{"type":"user","message":{"content":"target"}}`, "", chatmodel.BackendClaude, false},
		{"no inferred cwd", `{"sessionId":"target","cwd":"relative","message":{"cwd":"/project"}}`, "", chatmodel.BackendClaude, true},
		{"no conversion from tool cwd", `{"type":"session_meta","payload":{"id":"target","cwd":"/project"}}` + "\n" + `{"type":"turn_context","payload":{"cwd":"/tool"}}`, "/project", chatmodel.BackendCodex, true},
		{"recorded relocation", `{"type":"user","sessionId":"target","cwd":"/project"}` + "\n" + strings.Repeat("{}\n", 32*1024) + `{"type":"relocated","relocatedCwd":"/worktree"}`, "/worktree", chatmodel.BackendClaude, true},
		{"sidechain cwd ignored", `{"type":"user","sessionId":"target","cwd":"/project"}` + "\n" + `{"type":"user","sessionId":"target","cwd":"/subagent","isSidechain":true}`, "/project", chatmodel.BackendClaude, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "renamed.jsonl")
			writeLocatorFile(t, path, tc.data)
			cwd, err := InspectSessionTranscript(tc.backend, "target", path)
			if tc.want && (err != nil || cwd != tc.cwd) || !tc.want && !os.IsNotExist(err) {
				t.Fatalf("inspect = %q, %v; want cwd %q, match=%t", cwd, err, tc.cwd, tc.want)
			}
		})
	}
}

func TestFindSessionTranscriptFindsRenamedLargeHeader(t *testing.T) {
	root := t.TempDir()
	want := filepath.Join(root, "2026", "12", "01", "renamed.jsonl")
	writeLocatorFile(t, want, `{"type":"session_meta","payload":{"id":"target-session","base_instructions":{"text":"`+strings.Repeat("x", 128*1024)+`"}}}`)
	if got := findNativeFile(root, "target-session", chatmodel.BackendCodex, ""); got != want {
		t.Fatalf("large renamed transcript = %q, want %q", got, want)
	}
}

func TestFindSessionTranscriptDoesNotMatchPartialFilename(t *testing.T) {
	root := t.TempDir()
	writeLocatorFile(t, filepath.Join(root, "project", "another-target-session.jsonl"), `{"sessionId":"another-target-session"}`)
	if got := findNativeFile(root, "target-session", chatmodel.BackendClaude, ""); got != "" {
		t.Fatalf("located a different session: %q", got)
	}
}

func TestFindSessionTranscriptDoesNotUseClaudeSubagentAsParent(t *testing.T) {
	root := t.TempDir()
	writeLocatorFile(t, filepath.Join(root, "project", "parent-session", "subagents", "child.jsonl"), `{"type":"user","sessionId":"parent-session"}`)
	if got := findNativeFile(root, "parent-session", chatmodel.BackendClaude, ""); got != "" {
		t.Fatalf("located the parent's subagent transcript: %q", got)
	}
}

func TestFindSessionTranscriptRetriesNewlyCreatedFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	id := "worktree-session"
	if _, err := FindSessionTranscript(chatmodel.BackendClaude, id, "/original/project"); !os.IsNotExist(err) {
		t.Fatalf("missing transcript: %v", err)
	}
	want := filepath.Join(home, "projects", "worktree", id+".jsonl")
	writeLocatorFile(t, want, "")
	if got, err := FindSessionTranscript(chatmodel.BackendClaude, id, "/original/project"); err != nil || got != want {
		t.Fatalf("new transcript = %q, %v", got, err)
	}
}

func TestFindClaudeTranscriptInDirectory(t *testing.T) {
	for _, directory := range []string{"/worktree", "/" + strings.Repeat("long/", 50) + "worktree"} {
		name := "plain"
		if len(directory) > 200 {
			name = "hashed"
		}
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", home)
			const id = "target-session"
			root := filepath.Join(home, "projects")
			writeLocatorFile(t, filepath.Join(root, "a-copy", id+".jsonl"), `{"sessionId":"target-session"}`)
			encoded := claudeEncodedDirectory(directory)
			if len(encoded) > 200 {
				writeLocatorFile(t, filepath.Join(root, encoded[:200]+"-a-other", id+".jsonl"), fmt.Sprintf(`{"type":"user","cwd":%q,"sessionId":"target-session"}`, directory+"-other"))
				encoded = encoded[:200] + "-z-matching"
			}
			if got, err := FindClaudeSessionTranscriptInDirectory(id, directory); !os.IsNotExist(err) {
				t.Fatalf("reported file is missing, got %q, %v", got, err)
			}
			want := filepath.Join(root, encoded, id+".jsonl")
			writeLocatorFile(t, want, fmt.Sprintf(`{"type":"user","cwd":%q,"sessionId":"target-session"}`, directory))
			if got, err := FindClaudeSessionTranscriptInDirectory(id, directory); err != nil || got != want {
				t.Fatalf("reported directory lookup = %q, %v; want %q", got, err, want)
			}
		})
	}
}

func TestFindClaudeTranscriptInDirectoryRequiresRecordedIdentityAndCwd(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	const id = "target-session"
	for _, directory := range []string{"/project/a-b", "/" + strings.Repeat("long/", 50) + "project/a-b"} {
		t.Run(filepath.Base(filepath.Dir(directory)), func(t *testing.T) {
			encoded := claudeEncodedDirectory(directory)
			if len(encoded) > 200 {
				encoded = encoded[:200] + "-hashed"
			}
			path := filepath.Join(home, "projects", encoded, id+".jsonl")
			for _, record := range []string{
				`{"sessionId":"target-session"}`,
				fmt.Sprintf(`{"sessionId":"target-session","cwd":%q}`, strings.TrimSuffix(directory, "a-b")+"a/b"),
				fmt.Sprintf(`{"sessionId":"different-session","cwd":%q}`, directory),
			} {
				writeLocatorFile(t, path, record)
				if got, err := FindClaudeSessionTranscriptInDirectory(id, directory); !os.IsNotExist(err) {
					t.Fatalf("unverified cwd selected %q, %v for %q", got, err, record)
				}
			}
			writeLocatorFile(t, path, fmt.Sprintf(`{"sessionId":"target-session","cwd":%q}`, directory))
			if got, err := FindClaudeSessionTranscriptInDirectory(id, directory); err != nil || got != path {
				t.Fatalf("verified cwd selected %q, %v; want %q", got, err, path)
			}
		})
	}
}

func TestStandardSessionTranscriptLookupIgnoresRenamedCopies(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex} {
		t.Run(string(backend), func(t *testing.T) {
			home := t.TempDir()
			const id = "target-session"
			dirs, name, record := []string{"projects", "root"}, id+".jsonl", `{"sessionId":"target-session"}`
			if backend == chatmodel.BackendCodex {
				t.Setenv("CODEX_HOME", home)
				dirs, name, record = []string{"sessions", "2026", "12", "01"}, "rollout-2026-12-02T11-00-00-"+name, `{"type":"session_meta","payload":{"id":"target-session"}}`
			} else {
				t.Setenv("CLAUDE_CONFIG_DIR", home)
			}
			base := filepath.Join(home, filepath.Join(dirs...))
			renamed := filepath.Join(base, "renamed.jsonl")
			writeLocatorFile(t, renamed, record)
			if got, err := FindSessionTranscript(backend, id, ""); err != nil || got != renamed {
				t.Fatalf("legacy lookup = %q, %v; want %q", got, err, renamed)
			}
			if got, err := FindStandardSessionTranscript(backend, id, ""); !os.IsNotExist(err) {
				t.Fatalf("standard lookup should miss renamed copy: %q, %v", got, err)
			}
			first := filepath.Join(base, name)
			second := filepath.Join(filepath.Dir(base), "worktree", name)
			if backend == chatmodel.BackendClaude {
				writeLocatorFile(t, filepath.Join(base, id, "subagents", name), record)
			}
			writeLocatorFile(t, first, "")
			writeLocatorFile(t, second, "")
			if got, err := ListStandardSessionTranscripts(backend, id); err != nil || !reflect.DeepEqual(got, []string{first, second}) {
				t.Fatalf("standard candidates = %q, %v; want %q", got, err, []string{first, second})
			}
			if got, err := FindStandardSessionTranscript(backend, id, ""); err != nil || got != first {
				t.Fatalf("standard lookup = %q, %v; want %q", got, err, first)
			}
			if !IsStandardSessionTranscript(backend, id, first) || IsStandardSessionTranscript(backend, id, renamed) {
				t.Fatal("incorrect standard filename classification")
			}
		})
	}
}

func BenchmarkFindClaudeWorktreeTranscript(b *testing.B) {
	root := b.TempDir()
	data := `{"type":"user","sessionId":"unrelated","message":{"content":"` + strings.Repeat("x", 256*1024) + "\"}}\n"
	for i := range 32 {
		writeLocatorFile(b, filepath.Join(root, "a-unrelated", fmt.Sprintf("unrelated-%02d.jsonl", i)), data)
	}
	want := filepath.Join(root, "z-worktree", "target.jsonl")
	writeLocatorFile(b, want, "")
	b.ResetTimer()
	for b.Loop() {
		if got := findNativeFile(root, "target", chatmodel.BackendClaude, "/original/project"); got != want {
			b.Fatal(got)
		}
	}
}
