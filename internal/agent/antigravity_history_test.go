package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

func agyTestProtoInteger(tag int, value uint64) []byte {
	var output []byte
	output = binary.AppendUvarint(output, uint64(tag<<3))
	return binary.AppendUvarint(output, value)
}
func agyTestProtoBytes(tag int, value []byte) []byte {
	output := binary.AppendUvarint(nil, uint64(tag<<3|2))
	output = binary.AppendUvarint(output, uint64(len(value)))
	return append(output, value...)
}
func agyTestProtoText(tag int, value string) []byte { return agyTestProtoBytes(tag, []byte(value)) }
func agyTestProto(parts ...[]byte) []byte {
	var output []byte
	for _, part := range parts {
		output = append(output, part...)
	}
	return output
}
func agyTestStep(tag int, body []byte) []byte {
	timestamp := agyTestProto(agyTestProtoInteger(1, 1700000000), agyTestProtoInteger(2, 250000000))
	metadata := agyTestProto(agyTestProtoBytes(1, timestamp), agyTestProtoBytes(8, timestamp))
	return agyTestProto(agyTestProtoInteger(4, 3), agyTestProtoBytes(5, metadata), agyTestProtoBytes(tag, body))
}

func agyTestDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}
func agyTestExec(t *testing.T, db *sql.DB, statement string, args ...any) {
	t.Helper()
	if _, err := db.Exec(statement, args...); err != nil {
		t.Fatal(err)
	}
}

func agyTestHistory(t *testing.T, id string) (root, path, directory string, db *sql.DB) {
	t.Helper()
	root, directory = t.TempDir(), t.TempDir()
	parent := filepath.Join(root, "antigravity-cli", "conversations")
	if err := os.MkdirAll(parent, 0700); err != nil {
		t.Fatal(err)
	}
	summary := agyTestDB(t, filepath.Join(root, "antigravity-cli", "conversation_summaries.db"))
	agyTestExec(t, summary, `CREATE TABLE conversation_summaries(conversation_id TEXT,title TEXT,workspace_uris TEXT)`)
	uris, _ := json.Marshal([]string{(&url.URL{Scheme: "file", Path: directory}).String()})
	agyTestExec(t, summary, `INSERT INTO conversation_summaries VALUES(?,?,?)`, id, "Agy history", string(uris))
	if err := summary.Close(); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(parent, id+".db")
	db = agyTestDB(t, path)
	agyTestExec(t, db, `CREATE TABLE steps(idx INTEGER PRIMARY KEY,step_payload BLOB)`)
	return
}

func agyTestLegacyHistory(t *testing.T, root, id, directory string) (path, metaPath string) {
	t.Helper()
	parent := filepath.Join(root, "antigravity-acp", "conversations")
	if err := os.MkdirAll(parent, 0700); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(parent, id+".db")
	metaPath = filepath.Join(parent, id+".meta")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	metadata, _ := json.Marshal(map[string]string{"cwd": directory, "title": "Legacy title", "session_id": id})
	if err := os.WriteFile(metaPath, metadata, 0600); err != nil {
		t.Fatal(err)
	}
	return
}

func agyTestFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		hash := sha256.Sum256(data)
		files[path] = hex.EncodeToString(hash[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestAntigravityHistoryReadsTextToolsAndStableNativeEntities(t *testing.T) {
	root, path, directory, db := agyTestHistory(t, "session-one")
	call := agyTestProto(agyTestProtoText(1, "call-one"), agyTestProtoText(2, "run_command"), agyTestProtoText(3, `{"command":"pwd"}`))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 0, agyTestStep(19, agyTestProtoText(1, "same prompt")))
	planner := agyTestProto(agyTestProtoText(3, "private reasoning"), agyTestProtoBytes(7, call))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 3, agyTestStep(20, planner))
	metadata := agyTestProtoBytes(4, call)
	generic := agyTestProtoBytes(2, agyTestProtoText(1, "/workspace\n"))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 5, agyTestProto(agyTestProtoInteger(4, 3), agyTestProtoBytes(5, metadata), agyTestProtoBytes(140, generic)))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 8, agyTestStep(20, agyTestProtoText(1, "first answer")))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 100, agyTestStep(19, agyTestProtoText(1, "same prompt")))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 105, agyTestStep(20, agyTestProtoText(1, "second answer")))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before := agyTestFiles(t, root)
	history, err := ReadAntigravityHistory(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if history.Status != "complete" || history.SkippedSteps != 0 || history.LastIndex != 105 || history.Directory != directory || history.SessionID != "session-one" {
		t.Fatalf("source %+v", history.AntigravityHistorySource)
	}
	if len(history.Turns) != 2 || history.Turns[0].Prompt != "same prompt" || history.Turns[1].Prompt != "same prompt" || history.Turns[0].ID == history.Turns[1].ID {
		t.Fatalf("turns %+v", history.Turns)
	}
	if history.Turns[0].Reply != "first answer" || history.Turns[1].Reply != "second answer" || history.Turns[0].Status != chatmodel.StatusCompleted {
		t.Fatalf("turns %+v", history.Turns)
	}
	var result, answer bool
	expectedAnswerID := (&antigravityProjection{session: history.SessionID, instance: history.Instance + "\x00" + history.Format}).displayID(8, "text", "assistant")
	for _, turn := range history.Turns {
		for _, part := range turn.Parts {
			if part.Text == "first answer" && part.Kind == "text" && part.ID == expectedAnswerID {
				answer = true
			}
			if part.ID == "call-one" && part.Kind == "tool_result" {
				result = true
				if part.Text != "/workspace\n" || part.Native == nil || part.Native.Status != chatmodel.ToolCompleted {
					t.Fatal(part)
				}
			}
		}
	}
	if !result || !answer {
		t.Fatal("missing stable parts", history.Turns)
	}
	for _, index := range []int64{0, 3, 8, 100, 105} {
		step, ok := history.Steps[index]
		owner := 0
		if index >= 100 {
			owner = 1
		}
		if !ok || step.TurnID != history.Turns[owner].ID || len(step.Parts) != 1 {
			t.Fatal("真实消息 idx 没有保留成功投影的回合归属", index, step)
		}
	}
	if _, ok := history.Steps[5]; ok {
		t.Fatal("工具 idx 被误用作普通 messageId")
	}
	if history.TurnStarts[history.Turns[1].ID] != 100 || history.TurnSteps[history.Turns[1].ID] != 100 {
		t.Fatal("idx 缺口被重编号")
	}
	if !reflect.DeepEqual(before, agyTestFiles(t, root)) {
		t.Fatal("reader changed native files")
	}
	stat, err := StatAntigravityHistory(t.Context(), path)
	if err != nil || stat.Generation != history.Generation || stat.Instance != history.Instance {
		t.Fatal(stat, err)
	}
}

func TestAntigravityHistoryReadsLiveWALWithoutWritingNativeSidecars(t *testing.T) {
	root, path, _, db := agyTestHistory(t, "wal-session")
	agyTestExec(t, db, `PRAGMA journal_mode=WAL`)
	agyTestExec(t, db, `PRAGMA wal_autocheckpoint=0`)
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 0, agyTestStep(19, agyTestProtoText(1, "wal prompt")))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 2, agyTestStep(20, agyTestProtoText(1, "wal answer")))
	before := agyTestFiles(t, root)
	history, err := ReadAntigravityHistory(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Turns) != 1 || history.Turns[0].Reply != "wal answer" {
		t.Fatal("WAL commits were ignored", history)
	}
	if !reflect.DeepEqual(before, agyTestFiles(t, root)) {
		t.Fatal("reader changed live WAL or SHM")
	}
	prior := history.Generation
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 3, agyTestStep(20, agyTestProtoText(1, "new commit")))
	stat, err := StatAntigravityHistory(t.Context(), path)
	if err != nil || stat.Generation == prior {
		t.Fatal("WAL update did not change generation", stat, err)
	}
	if history.Identity == "" || stat.Identity != history.Identity {
		t.Fatal("WAL commit changed DB identity", history.Identity, stat.Identity)
	}
}

func TestAntigravityHistoryMetadataOnlyDoesNotInventTurn(t *testing.T) {
	_, path, _, db := agyTestHistory(t, "metadata-session")
	metadata := agyTestProtoBytes(1, agyTestProtoInteger(1, 1700000000))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 4, agyTestProto(agyTestProtoInteger(4, 3), agyTestProtoBytes(5, metadata)))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 5, []byte{})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	history, err := ReadAntigravityHistory(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if history.Status != "complete" || history.SkippedSteps != 0 || history.LastIndex != 5 || len(history.Turns) != 0 {
		t.Fatal("metadata-only records invented a turn", history)
	}
}

func TestAntigravityHistoryMetadataOnlyFinishesExistingTurn(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		want   chatmodel.SessionStatus
	}{
		{name: "completed", status: 3, want: chatmodel.StatusCompleted},
		{name: "stopped", status: 6, want: chatmodel.StatusStopped},
		{name: "failed", status: 7, want: chatmodel.StatusFailed},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, path, _, db := agyTestHistory(t, "metadata-terminal")
			started := agyTestProtoInteger(1, 1700000000)
			finished := agyTestProtoInteger(1, 1700000002)
			agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 0, agyTestStep(19, agyTestProtoText(1, "prompt")))
			agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 3, agyTestProto(agyTestProtoInteger(4, 2), agyTestProtoBytes(5, agyTestProtoBytes(1, started)), agyTestProtoBytes(20, agyTestProtoText(1, "answer"))))
			before, err := ReadAntigravityHistory(t.Context(), path)
			if err != nil || len(before.Turns) != 1 || before.Turns[0].Status != chatmodel.StatusInterrupted || before.Turns[0].FinishedAt != 0 {
				t.Fatal("unfinished native reply was treated as terminal", before, err)
			}
			metadata := agyTestProto(agyTestProtoBytes(1, started), agyTestProtoBytes(8, finished))
			agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 5, agyTestProto(agyTestProtoInteger(4, uint64(test.status)), agyTestProtoBytes(5, metadata)))
			history, err := ReadAntigravityHistory(t.Context(), path)
			if err != nil || len(history.Turns) != 1 || history.Turns[0].Status != test.want || history.Turns[0].FinishedAt != 1700000002000 {
				t.Fatal("metadata terminal state was lost", history, err)
			}
			if history.Turns[0].ID != before.Turns[0].ID || history.Turns[0].Reply != "answer" || !reflect.DeepEqual(history.Turns[0].Parts, before.Turns[0].Parts) || !reflect.DeepEqual(history.Steps, before.Steps) || !reflect.DeepEqual(history.TurnSteps, before.TurnSteps) {
				t.Fatal("metadata update changed body or native boundaries", history)
			}
		})
	}
}

func TestAntigravityHistoryToolFailureDoesNotEndRecoverableTurn(t *testing.T) {
	for _, status := range []int{6, 7} {
		t.Run(antigravityToolStatus(status), func(t *testing.T) {
			_, path, _, db := agyTestHistory(t, "tool-recovery")
			call := agyTestProto(agyTestProtoText(1, "recoverable-tool"), agyTestProtoText(2, "run_command"), agyTestProtoText(3, `{"command":"work"}`))
			agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 0, agyTestStep(19, agyTestProtoText(1, "prompt")))
			agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 1, agyTestStep(20, agyTestProtoBytes(7, call)))
			agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 2, agyTestProto(agyTestProtoInteger(4, uint64(status)), agyTestProtoBytes(5, agyTestProtoBytes(4, call)), agyTestProtoBytes(28, agyTestProtoText(5, "recoverable tool error"))))
			history, err := ReadAntigravityHistory(t.Context(), path)
			if err != nil || len(history.Turns) != 1 || history.Turns[0].Status != chatmodel.StatusInterrupted || history.Turns[0].FinishedAt != 0 {
				t.Fatal("tool failure ended a recoverable turn", history, err)
			}
			agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 3, agyTestStep(20, agyTestProtoText(1, "recovered answer")))
			history, err = ReadAntigravityHistory(t.Context(), path)
			if err != nil || len(history.Turns) != 1 || history.Turns[0].Status != chatmodel.StatusCompleted || history.Turns[0].Reply != "recovered answer" || history.Turns[0].Error != "" || history.Turns[0].FinishedAt != 1700000000250 {
				t.Fatal("successful final reply did not complete recovered turn", history, err)
			}
			var result *chatmodel.Part
			for i := range history.Turns[0].Parts {
				part := &history.Turns[0].Parts[i]
				if part.ID == "recoverable-tool" && part.Kind == "tool_result" {
					result = part
				}
			}
			if result == nil || result.Native == nil || result.Native.Status != antigravityToolStatus(status) || !strings.Contains(result.Text, "recoverable tool error") {
				t.Fatal("recovery hid the failed tool result", result)
			}
		})
	}
}

func TestAntigravityHistoryToolErrorBodyDoesNotEndRecoverableTurn(t *testing.T) {
	for _, test := range []struct {
		name    string
		tag     int
		status  uint64
		failure []byte
	}{
		{name: "error", tag: 31, status: 7, failure: agyTestProtoText(1, "recoverable error body")},
		{name: "error details", tag: 24, status: 3, failure: agyTestProtoBytes(3, agyTestProtoText(1, "recoverable error body"))},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, path, _, db := agyTestHistory(t, "tool-error-body")
			call := agyTestProto(agyTestProtoText(1, "error-tool"), agyTestProtoText(2, "run_command"), agyTestProtoText(3, `{"command":"work"}`))
			agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 0, agyTestStep(19, agyTestProtoText(1, "prompt")))
			agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 1, agyTestStep(20, agyTestProtoBytes(7, call)))
			agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 2, agyTestProto(agyTestProtoInteger(4, test.status), agyTestProtoBytes(5, agyTestProtoBytes(4, call)), agyTestProtoBytes(test.tag, test.failure)))
			history, err := ReadAntigravityHistory(t.Context(), path)
			if err != nil || len(history.Turns) != 1 || history.Turns[0].Status != chatmodel.StatusInterrupted || history.Turns[0].Error != "" || history.Turns[0].FinishedAt != 0 {
				t.Fatal("tool ERROR body ended a recoverable turn", history, err)
			}
			agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 3, agyTestStep(20, agyTestProtoText(1, "recovered answer")))
			history, err = ReadAntigravityHistory(t.Context(), path)
			if err != nil || len(history.Turns) != 1 || history.Turns[0].Status != chatmodel.StatusCompleted || history.Turns[0].Reply != "recovered answer" || history.Turns[0].Error != "" {
				t.Fatal("successful final reply did not complete ERROR recovery", history, err)
			}
			var result *chatmodel.Part
			for i := range history.Turns[0].Parts {
				part := &history.Turns[0].Parts[i]
				if part.ID == "error-tool" && part.Kind == "tool_result" {
					result = part
				}
			}
			if result == nil || result.Native == nil || result.Native.Status != chatmodel.ToolFailed || !strings.Contains(result.Text, "recoverable error body") {
				t.Fatal("tool ERROR body was not visible as a failed tool result", result)
			}
		})
	}
}

func TestAntigravityHistoryMarksUnknownMalformedAndMediaAsPartial(t *testing.T) {
	_, path, _, db := agyTestHistory(t, "partial-session")
	input := agyTestProto(agyTestProtoText(1, "prompt"), agyTestProtoBytes(9, []byte("raw media blob")))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 0, agyTestStep(19, input))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 1, agyTestStep(160, agyTestProtoText(1, "unknown secret blob")))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 2, []byte{0x9a, 0x01, 0x7f})
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 3, agyTestStep(20, agyTestProtoText(1, "answer")))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	history, err := ReadAntigravityHistory(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if history.Status != "partial" || history.SkippedSteps != 3 || history.LastIndex != 3 || len(history.Turns) != 1 || history.Turns[0].Prompt != "prompt" || history.Turns[0].Reply != "answer" {
		t.Fatal(history)
	}
	for _, turn := range history.Turns {
		for _, part := range turn.Parts {
			if part.Text == "unknown secret blob" || part.Text == "raw media blob" {
				t.Fatal("unknown or media payload was published")
			}
		}
	}
	_, err = decodeAntigravityStep([]byte{0x9a, 0x01, 0x7f})
	if err == nil {
		t.Fatal("truncated protobuf was accepted")
	}
}

func TestAntigravitySessionListerMetadataAndPagination(t *testing.T) {
	root, path, directory, db := agyTestHistory(t, "listed-session")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	rows, err := (AntigravitySessionLister{Root: root}).ListSessions(t.Context(), ListSessionsOptions{Directory: directory, Limit: 1})
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	if rows[0].Backend != chatmodel.BackendAntigravity || rows[0].Path != path || rows[0].Directory != directory || rows[0].Title != "Agy history" || rows[0].Generation == "" {
		t.Fatal(rows[0])
	}
	rows, err = (AntigravitySessionLister{Root: root}).ListSessions(t.Context(), ListSessionsOptions{Offset: 1})
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	rows, err = (AntigravitySessionLister{Root: root}).ListSessions(t.Context(), ListSessionsOptions{Directory: t.TempDir()})
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestAntigravitySessionListerKeepsSameIDAcrossFormatsAndProviders(t *testing.T) {
	root, path, directory, db := agyTestHistory(t, "same-id")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	legacyDirectory := t.TempDir()
	legacyPath, _ := agyTestLegacyHistory(t, root, "same-id", legacyDirectory)
	rows, err := (AntigravitySessionLister{Root: root}).ListSessions(t.Context(), ListSessionsOptions{})
	if err != nil || len(rows) != 2 {
		t.Fatal("same ID in different formats was lost", rows, err)
	}
	found := make(map[string]string)
	for _, row := range rows {
		found[row.Path] = row.Directory
	}
	if found[path] != directory || found[legacyPath] != legacyDirectory {
		t.Fatal("format ownership was merged", rows)
	}
	for _, expected := range []struct{ directory, path string }{{directory, path}, {legacyDirectory, legacyPath}} {
		filtered, err := (AntigravitySessionLister{Root: root}).ListSessions(t.Context(), ListSessionsOptions{Directory: expected.directory})
		if err != nil || len(filtered) != 1 || filtered[0].Path != expected.path {
			t.Fatal("directory filter lost format-scoped source", filtered, err)
		}
	}
	cli, err := StatAntigravityHistory(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := StatAntigravityHistory(t.Context(), legacyPath)
	if err != nil || cli.Instance != legacy.Instance || cli.Generation == legacy.Generation || cli.Format == legacy.Format {
		t.Fatal("format sources were not distinct", cli, legacy, err)
	}
	otherRoot, otherPath, _, otherDB := agyTestHistory(t, "same-id")
	if err := otherDB.Close(); err != nil {
		t.Fatal(err)
	}
	otherRows, err := (AntigravitySessionLister{Root: otherRoot}).ListSessions(t.Context(), ListSessionsOptions{})
	if err != nil || len(otherRows) != 1 || otherRows[0].Path != otherPath {
		t.Fatal(otherRows, err)
	}
	other, err := StatAntigravityHistory(t.Context(), otherPath)
	if err != nil || cli.Instance == other.Instance || cli.Generation == other.Generation {
		t.Fatal("provider instances were merged", cli, other, err)
	}
}

func TestAntigravityHistorySummaryRejectsConflictingWorkingDirectories(t *testing.T) {
	root, path, directory, db := agyTestHistory(t, "summary-session")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := StatAntigravityHistory(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	otherDirectory := t.TempDir()
	uri := func(directory string) string { return (&url.URL{Scheme: "file", Path: directory}).String() }
	summary := agyTestDB(t, filepath.Join(root, "antigravity-cli", "conversation_summaries.db"))
	workspaces, _ := json.Marshal([]string{uri(directory), uri(otherDirectory)})
	agyTestExec(t, summary, `UPDATE conversation_summaries SET workspace_uris=?`, string(workspaces))
	current, err := StatAntigravityHistory(t.Context(), path)
	if err != nil || current.Directory != directory {
		t.Fatal("secondary workspace replaced primary cwd", current, err)
	}
	rows, err := (AntigravitySessionLister{Root: root}).ListSessions(t.Context(), ListSessionsOptions{Directory: otherDirectory})
	if err != nil || len(rows) != 0 {
		t.Fatal("secondary workspace granted source ownership", rows, err)
	}
	workspaces, _ = json.Marshal([]string{uri(otherDirectory)})
	agyTestExec(t, summary, `UPDATE conversation_summaries SET workspace_uris=?`, string(workspaces))
	current, err = StatAntigravityHistory(t.Context(), path)
	if err != nil || current.Directory != otherDirectory || current.Generation == before.Generation || current.Identity != before.Identity {
		t.Fatal("cwd change did not invalidate the source version", before, current, err)
	}
	workspaces, _ = json.Marshal([]string{uri(directory)})
	agyTestExec(t, summary, `INSERT INTO conversation_summaries VALUES(?,?,?)`, "summary-session", "Conflicting owner", string(workspaces))
	if _, err := StatAntigravityHistory(t.Context(), path); err == nil {
		t.Fatal("contradictory summary cwd was accepted")
	}
	rows, err = (AntigravitySessionLister{Root: root}).ListSessions(t.Context(), ListSessionsOptions{})
	if err != nil || len(rows) != 0 {
		t.Fatal("contradictory source remained discoverable", rows, err)
	}
	agyTestExec(t, summary, `DELETE FROM conversation_summaries`)
	workspaces, _ = json.Marshal([]string{"https://invalid.example/workspace", uri(directory)})
	agyTestExec(t, summary, `INSERT INTO conversation_summaries VALUES(?,?,?)`, "summary-session", "Invalid primary", string(workspaces))
	if _, err := StatAntigravityHistory(t.Context(), path); err == nil {
		t.Fatal("invalid primary cwd fell back to a secondary workspace")
	}
}

func TestAntigravityHistoryLegacyRejectsSymlinksAndMetadataConflicts(t *testing.T) {
	t.Run("metadata symlink", func(t *testing.T) {
		root, directory := t.TempDir(), t.TempDir()
		path, metaPath := agyTestLegacyHistory(t, root, "legacy-session", directory)
		data, err := os.ReadFile(metaPath)
		if err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "metadata.json")
		if err := os.WriteFile(target, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(metaPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, metaPath); err != nil {
			t.Skip("symlinks unavailable")
		}
		if _, err := ReadAntigravityHistory(t.Context(), path); err == nil {
			t.Fatal("legacy metadata symlink was accepted")
		}
	})
	for _, test := range []struct{ name, sessionID, cwd, parent string }{
		{name: "session mismatch", sessionID: "other-session"},
		{name: "relative cwd", sessionID: "legacy-session", cwd: "relative"},
		{name: "child session", sessionID: "legacy-session", parent: "parent-session"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, directory := t.TempDir(), t.TempDir()
			path, metaPath := agyTestLegacyHistory(t, root, "legacy-session", directory)
			if test.cwd != "" {
				directory = test.cwd
			}
			metadata, _ := json.Marshal(map[string]string{"cwd": directory, "session_id": test.sessionID, "parent_id": test.parent})
			if err := os.WriteFile(metaPath, metadata, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadAntigravityHistory(t.Context(), path); err == nil {
				t.Fatal("conflicting legacy metadata was accepted")
			}
		})
	}
}

func TestAntigravityHistoryRejectsSymlinksUnsafePathsAndMissingOwnership(t *testing.T) {
	root, path, _, db := agyTestHistory(t, "safe-session")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{filepath.Join(root, "safe-session.db"), filepath.Join(filepath.Dir(path), "..", "conversations", "bad..db"), filepath.Join(filepath.Dir(path), "bad:name.db")} {
		if _, err := ReadAntigravityHistory(t.Context(), invalid); err == nil {
			t.Fatal("accepted", invalid)
		}
	}
	linked := filepath.Join(filepath.Dir(path), "linked-session.db")
	if err := os.Symlink(path, linked); err != nil {
		t.Skip("symlinks unavailable")
	}
	if _, err := ReadAntigravityHistory(t.Context(), linked); err == nil {
		t.Fatal("accepted symlink")
	}
	if err := os.Symlink(path, path+"-wal"); err != nil {
		t.Fatal(err)
	}
	if _, err := StatAntigravityHistory(t.Context(), path); err == nil {
		t.Fatal("accepted WAL symlink")
	}
	if err := os.Remove(path + "-wal"); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(path), "unowned.db")
	if err := os.WriteFile(other, []byte{}, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadAntigravityHistory(t.Context(), other); err == nil {
		t.Fatal("accepted missing cwd")
	}
}

func TestAntigravityHistoryLegacyMetadataAndEmptyDatabase(t *testing.T) {
	root, directory := t.TempDir(), t.TempDir()
	parent := filepath.Join(root, "antigravity-acp", "conversations")
	if err := os.MkdirAll(parent, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "legacy-session.db")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	metadata, _ := json.Marshal(map[string]string{"cwd": directory, "title": "Legacy title", "session_id": "legacy-session"})
	if err := os.WriteFile(filepath.Join(parent, "legacy-session.meta"), metadata, 0600); err != nil {
		t.Fatal(err)
	}
	before := agyTestFiles(t, root)
	history, err := ReadAntigravityHistory(t.Context(), path)
	if err != nil || history.Status != "complete" || history.Directory != directory || len(history.Turns) != 0 {
		t.Fatal(history, err)
	}
	if !reflect.DeepEqual(before, agyTestFiles(t, root)) {
		t.Fatal("empty database was initialized")
	}
}

func TestAntigravityHistoryGenerationDetectsReplacementAndCancellation(t *testing.T) {
	_, path, _, db := agyTestHistory(t, "replacement-session")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := StatAntigravityHistory(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	writer := agyTestDB(t, path)
	agyTestExec(t, writer, `INSERT INTO steps VALUES(?,?)`, 0, agyTestStep(19, agyTestProtoText(1, "appended prompt")))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	appended, err := StatAntigravityHistory(t.Context(), path)
	if err != nil || appended.Identity != before.Identity || appended.Generation == before.Generation {
		t.Fatal("normal DB append changed identity or kept stale generation", before, appended, err)
	}
	before = appended
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	replacement := path + ".replacement"
	if err := os.WriteFile(replacement, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacement, time.Now(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	after, err := StatAntigravityHistory(t.Context(), path)
	if err != nil || before.Generation == after.Generation || before.Identity == "" || before.Identity == after.Identity {
		t.Fatal("replacement identity was ignored", before, after, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ReadAntigravityHistory(ctx, path); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestAntigravityHistoryLateToolResultKeepsOriginalTurn(t *testing.T) {
	projection := newAntigravityProjection("session")
	call := antigravityCall{id: "old-call", name: "run_command", input: `{"command":"work"}`}
	projection.add(0, antigravityStep{userPresent: true, user: "first"})
	projection.add(1, antigravityStep{announced: []antigravityCall{call}})
	projection.add(2, antigravityStep{reply: "first answer", status: 3})
	projection.add(100, antigravityStep{userPresent: true, user: "second"})
	projection.add(101, antigravityStep{call: &call, toolName: "run_command", toolOutput: "late failure", status: 7})
	projection.add(102, antigravityStep{call: &call, status: 7, finished: 1234})
	turns, _ := projection.project(nil)
	if len(turns) != 2 || turns[0].Status != chatmodel.StatusCompleted || turns[1].Status != chatmodel.StatusInterrupted {
		t.Fatal(turns)
	}
	foundOld := false
	for _, part := range turns[0].Parts {
		if part.ID == "old-call" && part.Kind == "tool_result" {
			foundOld = true
		}
	}
	if !foundOld || len(turns[1].Parts) != 1 {
		t.Fatal("late output moved or missing", turns)
	}
}

func TestAntigravityHistoryAgencyToolResponsesCheckAnyType(t *testing.T) {
	call := agyTestProto(agyTestProtoText(1, "id"), agyTestProtoText(2, "view_file"), agyTestProtoText(3, `{"path":"x"}`))
	response := agyTestProtoText(2, `{"content":"body"}`)
	any := agyTestProto(agyTestProtoText(1, "type.googleapis.com/antigravity.localharness.ToolResponse"), agyTestProtoBytes(2, response))
	step, err := decodeAntigravityStep(agyTestProto(agyTestProtoInteger(4, 3), agyTestProtoBytes(5, agyTestProtoBytes(4, call)), agyTestProtoBytes(116, agyTestProto(agyTestProtoText(2, "view_file"), agyTestProtoBytes(4, any)))))
	if err != nil || step.toolOutput != `{"content":"body"}` || step.call == nil || step.call.id != "id" || step.unknown {
		t.Fatal(step, err)
	}
	wrong := agyTestProto(agyTestProtoText(1, "type.googleapis.com/evil.antigravity.localharness.ToolResponse"), agyTestProtoBytes(2, response))
	step, err = decodeAntigravityStep(agyTestStep(116, agyTestProtoBytes(4, wrong)))
	if err != nil || !step.unknown || step.toolOutput != "" {
		t.Fatal("spoofed Any accepted", step, err)
	}
}

func TestAntigravityProjectionDistinctSyntheticToolIDsAndSanitizesCallID(t *testing.T) {
	_, path, _, db := agyTestHistory(t, "synthetic-tools")
	secret := "secret-call-token-999"
	t.Setenv("SPOOL_TEST_SECRET", secret)
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 0, agyTestStep(19, agyTestProtoText(1, "run tools")))
	call1 := agyTestProto(agyTestProtoText(2, "first_tool"), agyTestProtoText(3, `{"n":1}`))
	call2 := agyTestProto(agyTestProtoText(2, "second_tool"), agyTestProtoText(3, `{"n":2}`))
	call3 := agyTestProto(agyTestProtoText(1, "call-"+secret+"-id"), agyTestProtoText(2, "third_tool"), agyTestProtoText(3, `{"n":3}`))
	planner := agyTestProto(agyTestProtoText(1, "working"), agyTestProtoBytes(7, call1), agyTestProtoBytes(7, call2), agyTestProtoBytes(7, call3))
	combined := agyTestProto(agyTestStep(20, planner), agyTestProtoBytes(28, agyTestProtoText(4, "synthetic output")))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 1, combined)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	history, err := ReadAntigravityHistory(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Turns) != 1 {
		t.Fatal(history.Turns)
	}
	var uses []chatmodel.Part
	for _, part := range history.Turns[0].Parts {
		if part.Kind == "tool_use" {
			uses = append(uses, part)
		}
	}
	if len(uses) != 4 {
		t.Fatalf("expected 4 distinct tool_use parts (3 announced + 1 synthetic update), got %d: %+v", len(uses), uses)
	}
	seen := map[string]bool{}
	redactedFound := false
	for _, part := range uses {
		if part.ID == "" || seen[part.ID] {
			t.Fatalf("duplicate or empty tool Part.ID: %q in %+v", part.ID, uses)
		}
		if strings.Contains(part.ID, secret) {
			t.Fatalf("tool Part.ID leaked secret: %q", part.ID)
		}
		if part.ID == "call-[redacted]-id" {
			redactedFound = true
		}
		seen[part.ID] = true
	}
	if !redactedFound {
		t.Fatalf("expected sanitized call ID %q in %+v", "call-[redacted]-id", uses)
	}
}

func TestAntigravityProtoValidatesRepeatedWireTypeJoins116AndChecks148ChildID(t *testing.T) {
	if _, err := decodeAntigravityStep(agyTestStep(19, agyTestProtoInteger(3, 1))); err == nil {
		t.Fatal("input[3] accepted non-bytes wire type")
	}
	if _, err := decodeAntigravityStep(agyTestStep(20, agyTestProtoInteger(7, 1))); err == nil {
		t.Fatal("planner[7] accepted non-bytes wire type")
	}
	if _, err := decodeAntigravityStep(agyTestStep(116, agyTestProto(agyTestProtoText(2, "exec"), agyTestProtoInteger(4, 1)))); err == nil {
		t.Fatal("case 116 p[4] accepted non-bytes wire type")
	}
	badAny := agyTestProto(agyTestProtoText(1, "type.googleapis.com/antigravity.localharness.ToolResponse"), agyTestProtoInteger(2, 1))
	if _, err := decodeAntigravityStep(agyTestStep(116, agyTestProto(agyTestProtoText(2, "exec"), agyTestProtoBytes(4, badAny)))); err == nil {
		t.Fatal("case 116 any[2] accepted non-bytes wire type")
	}
	partA := agyTestProtoText(2, "first-body")
	partB := agyTestProtoText(5, "second-failure")
	splitAny := agyTestProto(
		agyTestProtoText(1, "type.googleapis.com/antigravity.localharness.ToolResponse"),
		agyTestProtoBytes(2, partA),
		agyTestProtoBytes(2, partB),
	)
	step, err := decodeAntigravityStep(agyTestStep(116, agyTestProto(agyTestProtoText(2, "exec"), agyTestProtoBytes(4, splitAny))))
	if err != nil || step.status != 7 || step.toolOutput != "second-failure" {
		t.Fatalf("case 116 split any[2] failed: step=%+v err=%v", step, err)
	}
	splitKeep := agyTestProto(
		agyTestProtoText(1, "type.googleapis.com/antigravity.localharness.ToolResponse"),
		agyTestProtoBytes(2, agyTestProtoText(2, "preserved-body")),
		agyTestProtoBytes(2, agyTestProtoInteger(9, 1)),
	)
	step, err = decodeAntigravityStep(agyTestStep(116, agyTestProto(agyTestProtoText(2, "exec"), agyTestProtoBytes(4, splitKeep))))
	if err != nil || step.toolOutput != "preserved-body" {
		t.Fatalf("case 116 dropped earlier any[2] fragment: step=%+v err=%v", step, err)
	}
	emptyChild, err := decodeAntigravityStep(agyTestStep(148, agyTestProtoText(7, "task title")))
	if err != nil || emptyChild.child != nil || emptyChild.unknown {
		t.Fatalf("case 148 empty ID should not create child: %+v err=%v", emptyChild, err)
	}
	unsafeChild, err := decodeAntigravityStep(agyTestStep(148, agyTestProto(agyTestProtoText(1, "../escape"), agyTestProtoText(7, "bad"))))
	if err != nil || unsafeChild.child != nil || !unsafeChild.unknown {
		t.Fatalf("case 148 unsafe ID should mark unknown without child: %+v err=%v", unsafeChild, err)
	}
	safeChild, err := decodeAntigravityStep(agyTestStep(148, agyTestProto(agyTestProtoText(1, "child-123"), agyTestProtoText(7, "good"))))
	if err != nil || safeChild.child == nil || safeChild.child.ID != "child-123" || safeChild.unknown {
		t.Fatalf("case 148 safe ID failed: %+v err=%v", safeChild, err)
	}
}

func TestAntigravityLocatorUsesEffectiveProfileAndRejectsAmbiguity(t *testing.T) {
	root, path, cwd, db := agyTestHistory(t, "located")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	hostRoot := t.TempDir()
	t.Setenv("GEMINI_HOME", hostRoot)
	t.Setenv("HOME", t.TempDir())
	profile := ACPProfile{Backend: chatmodel.BackendAntigravity, Executable: "/does/not/exist/agy", Env: []string{"GEMINI_HOME=" + root}}
	found, source, err := LocateAntigravityHistory(t.Context(), profile, "located", cwd)
	if err != nil || found != path || source.SessionID != "located" || source.Directory != cwd || source.Instance == "" || source.Identity == "" {
		t.Fatal(found, source, err)
	}
	if _, _, err := LocateAntigravityHistory(t.Context(), profile, "located", t.TempDir()); !errors.Is(err, ErrAntigravityHistoryUnavailable) {
		t.Fatal("wrong cwd accepted", err)
	}
	for _, id := range []string{"../located", "public:opaque", ".located", "located.db"} {
		if _, _, err := LocateAntigravityHistory(t.Context(), profile, id, cwd); err == nil {
			t.Fatal("unsafe ID accepted", id)
		}
	}
	agyTestLegacyHistory(t, root, "located", t.TempDir())
	if _, _, err := LocateAntigravityHistory(t.Context(), profile, "located", cwd); !errors.Is(err, ErrAntigravityHistoryConflict) {
		t.Fatal("ambiguous native ID accepted", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := LocateAntigravityHistory(ctx, profile, "located", cwd); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestAntigravityLocatorRemovedHomeCannotFallBackToHost(t *testing.T) {
	cwd, host, home := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("GEMINI_HOME", host)
	t.Setenv("HOME", t.TempDir())
	profile := ACPProfile{Backend: chatmodel.BackendAntigravity, Executable: "/missing/agy", RemoveEnv: []string{"GEMINI_HOME"}, Env: []string{"HOME=" + home}}
	root, err := AntigravityHistoryRoot(profile, cwd)
	if err != nil || root != filepath.Join(home, ".gemini") {
		t.Fatal(root, err)
	}
	profile.Env = []string{"GEMINI_HOME="}
	profile.RemoveEnv = []string{"GEMINI_HOME", "HOME", "USERPROFILE"}
	if _, err := AntigravityHistoryRoot(profile, cwd); err == nil {
		t.Fatal("removed home fell back to real host")
	}
	profile.Env = []string{"GEMINI_HOME=relative"}
	if _, err := AntigravityHistoryRoot(profile, cwd); err == nil {
		t.Fatal("relative root accepted")
	}
}

func TestAntigravityTypedProjectionPreservesBoundariesAndPublicTools(t *testing.T) {
	p := newAntigravityProjection("session", "instance")
	p.add(5, antigravityStep{userPresent: true, user: "same"})
	call := antigravityCall{id: "real-call", name: "read", input: `{"path":"x","key":"fixture-secret"}`}
	p.add(7, antigravityStep{thinking: "reason", announced: []antigravityCall{call}})
	p.add(9, antigravityStep{reply: "first", status: 3})
	p.add(50, antigravityStep{userPresent: true, user: "same"})
	p.add(55, antigravityStep{call: &call, toolName: "read", toolPath: "/x", toolQuery: "query", toolOutput: "fixture-secret", status: 7, exitCode: new(int), child: &antigravityChild{ID: "child", Summary: "worker", AgentType: "explorer"}})
	turns, steps := p.project([]string{"fixture-secret"})
	if len(turns) != 2 || steps[turns[0].ID] != 5 || steps[turns[1].ID] != 50 || turns[0].ID == turns[1].ID {
		t.Fatal(turns, steps)
	}
	if turns[0].NativeTurnID != "" || turns[0].NativePromptID != "" || turns[0].Parts[0].NativeInputID != "" {
		t.Fatal("synthetic step used for attribution", turns[0])
	}
	if len(turns[1].Parts) != 1 || turns[1].Status != chatmodel.StatusInterrupted || turns[0].Status != chatmodel.StatusCompleted {
		t.Fatal("late tool polluted second user turn", turns)
	}
	var use, result *chatmodel.Part
	for i := range turns[0].Parts {
		part := &turns[0].Parts[i]
		if part.ID == "real-call" {
			if part.Kind == "tool_use" {
				use = part
			}
			if part.Kind == "tool_result" {
				result = part
			}
		}
	}
	if use == nil || result == nil || strings.Contains(use.Text, "fixture-secret") || !strings.Contains(result.Text, "[redacted]") || result.Native.Path != "/x" || result.Native.Query != "query" || result.Native.ExitCode == nil || result.Native.Task == nil || result.Native.Task.ID != "child" {
		t.Fatal(use, result)
	}
	again, _ := p.project([]string{"fixture-secret"})
	if !reflect.DeepEqual(turns, again) {
		t.Fatal("projection is not deterministic")
	}
	other := &antigravityProjection{session: p.session, instance: "other-instance"}
	if other.displayID(5, "text", "user") == turns[0].Parts[0].ID || p.displayID(5, "text", "assistant") == turns[0].Parts[0].ID {
		t.Fatal("source/role namespace collapsed")
	}
}

func TestAntigravityTypedProjectionLimitsArePartialAndMetadataHasNoBody(t *testing.T) {
	p := newAntigravityProjection("limited", "instance")
	p.add(0, antigravityStep{status: 3})
	if len(p.records) != 0 || len(p.turns) != 0 {
		t.Fatal("metadata invented body")
	}
	p.add(1, antigravityStep{userPresent: true, user: "kept"})
	p.add(2, antigravityStep{reply: strings.Repeat("x", acpTurnOutputLimit)})
	turns, _ := p.project(nil)
	if !p.limited || len(turns) != 1 || turns[0].Prompt != "kept" || turns[0].Reply != "" {
		t.Fatal(p.limited, turns)
	}
	p = newAntigravityProjection("tools", "instance")
	p.add(0, antigravityStep{userPresent: true, user: "input"})
	for i := 0; i < 1025; i++ {
		p.add(int64(i+1), antigravityStep{toolName: "tool"})
	}
	turns, _ = p.project(nil)
	if !p.limited || len(turns[0].Parts) > 2049 {
		t.Fatal("tool limit was not enforced", len(turns[0].Parts))
	}
}

func TestAntigravityProjectionDoesNotBindUnreadTurnsAfterLimit(t *testing.T) {
	p := newAntigravityProjection("bounded", "instance")
	p.add(0, antigravityStep{userPresent: true, user: "first"})
	for i := 0; i < 1025; i++ {
		p.add(int64(i+1), antigravityStep{toolName: "tool"})
	}
	p.add(2000, antigravityStep{userPresent: true, user: "unread"})
	turns, boundaries := p.project(nil)
	if !p.limited || len(turns) != 2 || len(boundaries) != 1 || turns[1].Prompt != "" {
		t.Fatal("unread native body was bound", turns, boundaries)
	}
	if _, known := boundaries[turns[1].ID]; known {
		t.Fatal("unread user step was exposed as confirmed boundary")
	}
	if _, known := p.steps[2000]; known {
		t.Fatal("被裁剪消息仍提供 step 身份证据")
	}
	p = newAntigravityProjection("parts", "instance")
	p.add(0, antigravityStep{userPresent: true, user: "input"})
	for i := 0; i < 1024; i++ {
		p.add(int64(i+1), antigravityStep{toolName: "tool"})
	}
	for i := 0; i < 2050; i++ {
		p.add(int64(i+2000), antigravityStep{reply: "text"})
	}
	turns, _ = p.project(nil)
	if !p.limited || len(turns[0].Parts) > 4096 {
		t.Fatal("expanded parts exceeded public bound", len(turns[0].Parts))
	}
}

func TestAntigravityHistoryForProfileRedactsBeforeProjection(t *testing.T) {
	root, path, _, db := agyTestHistory(t, "protected-session")
	input := agyTestProto(agyTestProtoBytes(3, agyTestProtoText(1, "before private-")), agyTestProtoBytes(3, agyTestProtoText(1, "token after")))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 0, agyTestStep(19, input))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 2, agyTestStep(20, agyTestProtoText(1, "header-private")))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before := agyTestFiles(t, root)
	resources := library.Runtime{MCPs: []library.Entry{{MCP: &library.MCPConfig{Headers: map[string]string{"x-Credential": "header-private"}}}}}
	profile := ACPProfile{Backend: chatmodel.BackendAntigravity, Executable: "/missing/agy", Env: []string{"PROVIDER_TOKEN=private-token"}}
	history, err := ReadAntigravityHistoryForProfile(t.Context(), path, profile, resources)
	if err != nil || len(history.Turns) != 1 || history.Turns[0].Prompt != "before [redacted] after" || history.Turns[0].Reply != "[redacted]" {
		t.Fatal(history, err)
	}
	if !reflect.DeepEqual(before, agyTestFiles(t, root)) {
		t.Fatal("profile reader changed native files")
	}
	for _, turn := range history.Turns {
		for _, part := range turn.Parts {
			if strings.Contains(part.Text, "private-token") || strings.Contains(part.Text, "header-private") {
				t.Fatal("unsafe part exposed", part)
			}
		}
	}
}

func TestAntigravityNativeMessageUsesPublicContentProjection(t *testing.T) {
	p := newAntigravityProjection("message", "instance")
	p.add(1, antigravityStep{reply: "before fixture-secret after", status: 3})
	turns, _ := p.project([]string{"fixture-secret"})
	content := []acp.ContentBlock{{Type: "text", Text: "before fixture-"}, {Type: "text", Text: "secret after"}}
	_, part, err := projectACPMessage(acp.SessionMessageSnapshot{MessageID: "actual-message", Content: &content}, "display", []string{"fixture-secret"})
	if err != nil || turns[0].Reply != part.Text || part.Text != "before [redacted] after" {
		t.Fatal(turns, part, err)
	}
}
