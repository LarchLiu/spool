package workspace

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func compressNativeTranscript(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	if err := os.WriteFile(path+".zst", encoder.EncodeAll(data, nil), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCompressedHistoryAndMaterializedResume(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	chat, path := nativeCodexChat(t, s, &fakeCodexHistory{legacy: true})
	chat, _ = s.getSession(chat.ID)
	appendNativeTurns(t, path, 2, 8, 1)
	before, err := s.readHistory(chat)
	if err != nil || len(before.Turns) != 10 {
		t.Fatalf("plain fixture: %d %v", len(before.Turns), err)
	}
	data := compressNativeTranscript(t, path)
	after, err := s.readHistory(chat)
	if err != nil || len(after.Turns) != len(before.Turns) || after.NativeSessionPath != path+".zst" {
		t.Fatalf("compressed history: %d %s %v", len(after.Turns), after.NativeSessionPath, err)
	}
	if before.Transcript.SourceID == "" || before.Transcript.SourceID != after.Transcript.SourceID {
		t.Fatal("changing the storage format replaced the client's history source")
	}
	for i, turn := range before.Turns {
		if after.Turns[i].ID != turn.ID || after.Turns[i].Prompt != turn.Prompt || after.Turns[i].Model != turn.Model {
			t.Fatalf("turn %d changed after compression", i)
		}
	}
	stored, _ := s.getSession(chat.ID)
	if stored.NativeSessionPath != path+".zst" {
		t.Fatal("saved locator was not repaired")
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	appendNativeTurns(t, path, 10, 1, 1)
	after, err = s.readHistory(stored)
	if err != nil || len(after.Turns) != 11 || after.NativeSessionPath != path || after.Transcript.SourceID != before.Transcript.SourceID {
		t.Fatalf("materialized resume: %d %s %v", len(after.Turns), after.NativeSessionPath, err)
	}
	different := chat
	different.NativeSessionPath = filepath.Join(t.TempDir(), filepath.Base(path))
	if nativeTranscriptSource(different).SourceID == before.Transcript.SourceID {
		t.Fatal("moving to a different rollout did not change the history source")
	}
}

func TestCompressedNativeHistoryPageKeepsSourceAcrossStorageChanges(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	fake := &fakeCodexHistory{count: 40, turnBytes: 60000, idPrefix: "native-"}
	chat, path := nativeCodexChat(t, s, fake)
	chat, _ = s.getSession(chat.ID)
	before, err := s.readHistory(chat)
	if err != nil || !readNatively(before) || !strings.HasPrefix(before.History.Before, "native-") {
		t.Fatalf("native page fixture: %+v %v", before.History, err)
	}
	compressNativeTranscript(t, path)
	older, err := s.codexHistoryPage(t.Context(), chat, before.History.Before)
	if err != nil || len(older.Turns) == 0 || older.Transcript.SourceID != before.Transcript.SourceID {
		t.Fatalf("page after compression changed source: %s, want %s (%v)", older.Transcript.SourceID, before.Transcript.SourceID, err)
	}
	after, err := s.readHistory(chat)
	if err != nil || !readNatively(after) || after.Transcript.SourceID != before.Transcript.SourceID {
		t.Fatalf("snapshot after compression changed source: %s, want %s (%v)", after.Transcript.SourceID, before.Transcript.SourceID, err)
	}
}

func TestCompressedResumeRecoversActorAndApproval(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"materialized", "unrelated bytes at the same path", "legacy offset followed by compression"} {
		t.Run(mode, func(t *testing.T) {
			legacy := mode == "legacy offset followed by compression"
			rewrite := mode == "unrelated bytes at the same path"
			s := testStore(t)
			owner, member := testUser(t, s, "owner"), testUser(t, s, "member")
			project := testProject(t, s, owner, member)
			chat, err := s.CreateChat(owner.ID, project.ID, chatmodel.BackendCodex)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "rollout.jsonl")
			appendTitleRecord(t, path, map[string]any{"type": "session_meta", "payload": map[string]any{"id": "cold-resume", "cwd": project.Path}})
			appendNativeTurns(t, path, 0, 1, 0)
			if err := s.SetNativeSessionPath(chat.ID, "cold-resume", path); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			sourcePath := path
			if !legacy {
				compressNativeTranscript(t, path)
				sourcePath += ".zst"
			}
			s.codexHistory.reader = &fakeCodexHistory{count: 1, idPrefix: "native-"}
			turn, err := s.beginTurnBy(chat.ID, "follow-up", chat.Backend, "", nil, member.ID)
			if err != nil || turn.SourceOffset != int64(len(data)) || turn.SourcePath != sourcePath {
				t.Fatalf("decoded boundary: %s %d %v", turn.SourcePath, turn.SourceOffset, err)
			}
			action, err := s.recordTurnAction(chat.ID, turn.ID, owner.ID, "deny", "approval", "Review approval")
			if err != nil {
				t.Fatal(err)
			}
			if rewrite {
				data[0] = ' '
			}
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			appendNativeTurns(t, path, 1, 1, 0)
			if legacy {
				if _, err := s.db.Exec(`UPDATE turn_actors SET source_anchor='' WHERE session_id=? AND turn_id=?`, chat.ID, turn.ID); err != nil {
					t.Fatal(err)
				}
				compressNativeTranscript(t, path)
				path += ".zst"
			}
			// Restart with a recorded native turn but no persisted native turn ID.
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s, err = OpenStore(s.Root())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			s.codexHistory.reader = &fakeCodexHistory{count: 2, idPrefix: "native-"}
			got, ok := s.Get(chat.ID)
			if !ok || !readNatively(got) || len(got.Turns) != 2 || got.NativeSessionPath != path {
				t.Fatalf("reopened history: found=%v history=%+v turns=%d", ok, got.History, len(got.Turns))
			}
			last := got.Turns[1]
			if rewrite {
				if last.UserID != owner.ID || len(last.Actions) != 0 {
					t.Fatalf("an unverified replacement inherited actor metadata: %+v", last)
				}
			} else if last.UserID != member.ID || !reflect.DeepEqual(last.Actions, []chatmodel.TurnAction{action}) {
				t.Fatalf("actor or approval was lost: user=%s actions=%+v", last.UserID, last.Actions)
			}
		})
	}
}

func TestCompressedSharedHistoryKeepsTheVerifiedFileWhenAPlainSiblingAppears(t *testing.T) {
	localSessionHomes(t)
	s := testStore(t)
	owner := testUser(t, s, "owner")
	project := testProject(t, s, owner)
	project.SharedChats, project.SharedLocalChats = true, true
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	const native = "cold-shared"
	path := writeLocalSession(t, chatmodel.BackendCodex, native, project.Path, 1)
	nav, err := s.UserNavigation(owner.ID)
	if err != nil || len(nav.Chats) != 1 || !nav.Chats[0].LocalSession {
		t.Fatalf("shared fixture: %d %v", len(nav.Chats), err)
	}
	chat, _ := s.getSession(nav.Chats[0].ID)
	compressNativeTranscript(t, path)
	otherDirectory := t.TempDir()
	s.historyCache.index = func(backend chatmodel.Backend, selected string, input io.Reader) (agent.NativeSessionIndex, error) {
		if selected != path+".zst" {
			t.Fatal("history did not index the verified compressed source", selected)
		}
		appendTitleRecord(t, path, map[string]any{"type": "session_meta", "payload": map[string]any{"id": native, "cwd": otherDirectory}})
		appendNativeTurns(t, path, 9, 1, 0)
		return agent.IndexSessionReader(backend, input)
	}
	for range 2 {
		got, err := s.readHistory(chat)
		if err != nil || len(got.Turns) != 1 || got.Turns[0].Reply != "answer-000" {
			t.Fatalf("history switched to the unverified sibling: %+v %v", got.Turns, err)
		}
	}
}
