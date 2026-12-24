package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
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

func TestAntigravityProtoValidatesRepeatedWireTypeJoins116AndReads148Tasks(t *testing.T) {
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
	emptyTask, err := decodeAntigravityStep(agyTestStep(148, agyTestProtoText(7, "task title")))
	if err != nil || emptyTask.child != nil || emptyTask.unknown {
		t.Fatalf("case 148 empty ID should not create child: %+v err=%v", emptyTask, err)
	}
	for _, id := range []string{"session-one/task-23", "../escape", "child-123"} {
		task, err := decodeAntigravityStep(agyTestStep(148, agyTestProto(agyTestProtoText(1, id), agyTestProtoText(7, "background command"))))
		if err != nil || task.child != nil || task.unknown || task.toolName != "task" || task.toolOutput != "background command" {
			t.Fatalf("case 148 opaque task ID %q became a child conversation: %+v err=%v", id, task, err)
		}
	}
}

func TestAntigravityHistoryBackgroundCommandsPreserveResultsAndForkAnchors(t *testing.T) {
	_, path, _, db := agyTestHistory(t, "background-commands")
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 0, agyTestStep(19, agyTestProtoText(1, "run a command")))
	for _, idx := range []int{23, 68} {
		call := agyTestProto(agyTestProtoText(1, "command-call-"+strconv.Itoa(idx)), agyTestProtoText(2, "run_command"), agyTestProtoText(3, `{"command":"fixture"}`))
		task := agyTestProto(
			agyTestProtoText(1, "background-commands/task-"+strconv.Itoa(idx)),
			agyTestProtoText(7, "Background command"),
			agyTestProtoBytes(8, agyTestProtoInteger(1, 1700000000)),
		)
		payload := agyTestProto(
			agyTestProtoInteger(4, 3),
			agyTestProtoBytes(5, agyTestProtoBytes(4, call)),
			agyTestProtoBytes(140, agyTestProtoBytes(2, agyTestProtoText(1, "command result"))),
			agyTestProtoBytes(148, task),
		)
		agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, idx, payload)
	}
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 84, agyTestStep(20, agyTestProtoText(1, "done")))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	history, err := ReadAntigravityHistory(t.Context(), path)
	if err != nil || history.Status != "complete" || history.SkippedSteps != 0 || history.InvokedSubagents || len(history.Turns) != 1 {
		t.Fatalf("background tasks made the history incomplete or invoked subagents: status=%s skipped=%d subagents=%v turns=%d err=%v", history.Status, history.SkippedSteps, history.InvokedSubagents, len(history.Turns), err)
	}
	turn := history.Turns[0]
	if turn.Reply != "done" || turn.ForkMessageID != "step-84" {
		t.Fatalf("background tasks changed the reply or fork anchor: %+v", turn)
	}
	results := 0
	for _, part := range turn.Parts {
		if part.Kind == "tool_result" {
			results++
			if !strings.HasPrefix(part.ID, "command-call-") || part.Text != "command result" || part.Native == nil || part.Native.Task != nil {
				t.Fatalf("background task replaced the command result or became a subagent: %+v", part)
			}
		}
	}
	if results != 2 {
		t.Fatalf("expected both background command results, got %d", results)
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
	if _, _, err := LocateAntigravityHistory(t.Context(), profile, "located", t.TempDir()); !errors.Is(err, ErrAntigravityDirectoryMismatch) {
		t.Fatal("wrong cwd accepted or misclassified", err)
	}
	linkParent := t.TempDir()
	symlinkCWD := filepath.Join(linkParent, "cwd-link")
	if err := os.Symlink(cwd, symlinkCWD); err == nil {
		if gotPath, _, err := LocateAntigravityHistory(t.Context(), profile, "located", symlinkCWD); err != nil || gotPath != path {
			t.Fatalf("symlinked cwd rejected: path=%q err=%v", gotPath, err)
		}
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

func TestAntigravityLocatorTreatsUnindexedConversationAsUnavailable(t *testing.T) {
	root, cwd := t.TempDir(), t.TempDir()
	parent := filepath.Join(root, "antigravity-cli", "conversations")
	if err := os.MkdirAll(parent, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "unindexed.db")
	db := agyTestDB(t, path)
	agyTestExec(t, db, `CREATE TABLE steps(idx INTEGER PRIMARY KEY,step_payload BLOB)`)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	profile := ACPProfile{Backend: chatmodel.BackendAntigravity, Executable: "/does/not/exist/agy", Env: []string{"GEMINI_HOME=" + root}}
	if _, err := StatAntigravityHistory(t.Context(), path); err == nil {
		t.Fatal("StatAntigravityHistory accepted unindexed conversation without verified directory")
	}
	if _, _, err := LocateAntigravityHistory(t.Context(), profile, "unindexed", cwd); !errors.Is(err, ErrAntigravityHistoryUnavailable) || !errors.Is(err, ErrAntigravityHistoryUnindexed) {
		t.Fatalf("expected ErrAntigravityHistoryUnavailable+Unindexed for unindexed conversation, got %v", err)
	}
	// 摘要存在损坏或冲突目录时必须 fail-closed，不能被当作尚未建索引的首轮空库放行。
	summaryPath := filepath.Join(root, "antigravity-cli", "conversation_summaries.db")
	summary := agyTestDB(t, summaryPath)
	agyTestExec(t, summary, `CREATE TABLE conversation_summaries(conversation_id TEXT,title TEXT,workspace_uris TEXT)`)
	uriA, _ := json.Marshal([]string{(&url.URL{Scheme: "file", Path: cwd}).String()})
	uriB, _ := json.Marshal([]string{(&url.URL{Scheme: "file", Path: t.TempDir()}).String()})
	agyTestExec(t, summary, `INSERT INTO conversation_summaries VALUES('conflict-id','A',?),('conflict-id','B',?),('corrupt-id','Bad','not-json')`, string(uriA), string(uriB))
	if err := summary.Close(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"conflict-id", "corrupt-id"} {
		badDB := agyTestDB(t, filepath.Join(parent, id+".db"))
		agyTestExec(t, badDB, `CREATE TABLE steps(idx INTEGER PRIMARY KEY,step_payload BLOB)`)
		if err := badDB.Close(); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LocateAntigravityHistory(t.Context(), profile, id, cwd); err == nil || errors.Is(err, ErrAntigravityHistoryUnavailable) {
			t.Fatalf("invalid/conflicting summary %q should fail closed without ErrAntigravityHistoryUnavailable, got %v", id, err)
		}
	}
	// 旧格式 .meta 缺少或包含相对 cwd 时同样必须 fail-closed。
	legacyParent := filepath.Join(root, "antigravity-acp", "conversations")
	if err := os.MkdirAll(legacyParent, 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ id, cwd string }{{"legacy-empty", ""}, {"legacy-rel", "relative/dir"}} {
		dbPath := filepath.Join(legacyParent, tc.id+".db")
		legacyDB := agyTestDB(t, dbPath)
		agyTestExec(t, legacyDB, `CREATE TABLE steps(idx INTEGER PRIMARY KEY,step_payload BLOB)`)
		if err := legacyDB.Close(); err != nil {
			t.Fatal(err)
		}
		metaBody, _ := json.Marshal(map[string]string{"cwd": tc.cwd, "session_id": tc.id})
		if err := os.WriteFile(filepath.Join(legacyParent, tc.id+".meta"), metaBody, 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LocateAntigravityHistory(t.Context(), profile, tc.id, cwd); err == nil || errors.Is(err, ErrAntigravityHistoryUnavailable) {
			t.Fatalf("legacy meta %q should fail closed without ErrAntigravityHistoryUnavailable, got %v", tc.id, err)
		}
	}
	// 即使 antigravity-cli 侧存在损坏摘要或未索引，只要双格式并存就必须先报告冲突。
	agyTestLegacyHistory(t, root, "unindexed", cwd)
	if _, _, err := LocateAntigravityHistory(t.Context(), profile, "unindexed", cwd); !errors.Is(err, ErrAntigravityHistoryConflict) {
		t.Fatalf("expected ErrAntigravityHistoryConflict when legacy format also exists, got %v", err)
	}
	agyTestLegacyHistory(t, root, "corrupt-id", cwd)
	if _, _, err := LocateAntigravityHistory(t.Context(), profile, "corrupt-id", cwd); !errors.Is(err, ErrAntigravityHistoryConflict) {
		t.Fatalf("expected ErrAntigravityHistoryConflict even when cli summary is invalid, got %v", err)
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

type fakeAntigravityFileInfo struct {
	sys any
}

func (f fakeAntigravityFileInfo) Name() string       { return "history.db" }
func (f fakeAntigravityFileInfo) Size() int64        { return 128 }
func (f fakeAntigravityFileInfo) Mode() os.FileMode  { return 0600 }
func (f fakeAntigravityFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeAntigravityFileInfo) IsDir() bool        { return false }
func (f fakeAntigravityFileInfo) Sys() any           { return f.sys }

func TestAntigravityFileIdentityIgnoresUnixDev(t *testing.T) {
	type unixStat struct {
		Dev int32
		Ino uint64
	}
	before := antigravityFileIdentity(fakeAntigravityFileInfo{sys: &unixStat{Dev: 16777230, Ino: 136240162}})
	afterReboot := antigravityFileIdentity(fakeAntigravityFileInfo{sys: &unixStat{Dev: 16777233, Ino: 136240162}})
	replaced := antigravityFileIdentity(fakeAntigravityFileInfo{sys: &unixStat{Dev: 16777233, Ino: 136240163}})
	if before == "" || before != afterReboot {
		t.Fatalf("Unix st_dev change broke persistent identity: before=%q after=%q", before, afterReboot)
	}
	if before == replaced {
		t.Fatalf("different inode produced identical identity: %q", before)
	}
	type winStat struct {
		CreationTime       uint64
		FileIndexHigh      uint32
		FileIndexLow       uint32
		VolumeSerialNumber uint32
	}
	winA := antigravityFileIdentity(fakeAntigravityFileInfo{sys: &winStat{CreationTime: 1, FileIndexHigh: 2, FileIndexLow: 3, VolumeSerialNumber: 4}})
	winB := antigravityFileIdentity(fakeAntigravityFileInfo{sys: &winStat{CreationTime: 1, FileIndexHigh: 2, FileIndexLow: 9, VolumeSerialNumber: 4}})
	if winA == "" || winA == winB {
		t.Fatalf("Windows file identity was dropped or collapsed: %q vs %q", winA, winB)
	}
}

func TestAntigravityHistorySourceMatchesLegacyIdentity(t *testing.T) {
	legacyHash := func(dev, ino uint64, signed32 bool) string {
		raw := fmt.Sprintf("Dev=%d;Ino=%d;", dev, ino)
		if signed32 {
			raw = fmt.Sprintf("Dev=%d;Ino=%d;", int32(uint32(dev)), ino)
		}
		sum := sha256.Sum256([]byte(raw))
		return hex.EncodeToString(sum[:])
	}
	linuxDev := func(major, minor uint64) uint64 {
		return ((major & 0x00000fff) << 8) | ((major & 0xfffff000) << 32) | ((minor & 0x000000ff) << 0) | ((minor & 0xffffff00) << 12)
	}
	for _, tc := range []struct {
		name          string
		goos          string
		currentDev    uint64
		legacyDev     uint64
		otherMajorDev uint64
		ino           uint64
		signed32      bool
	}{
		{
			name:          "darwin-apfs-reboot",
			goos:          "darwin",
			currentDev:    (1 << 24) | 17,
			legacyDev:     (1 << 24) | 14,
			otherMajorDev: (2 << 24) | 14,
			ino:           136240162,
			signed32:      true,
		},
		{
			name:          "darwin-negative-int32-major",
			goos:          "darwin",
			currentDev:    (128 << 24) | 17,
			legacyDev:     (128 << 24) | 14,
			otherMajorDev: (129 << 24) | 14,
			ino:           100,
			signed32:      true,
		},
		{
			name:          "darwin-max-minor-clamp",
			goos:          "darwin",
			currentDev:    (1 << 24) | 0xffffff,
			legacyDev:     (1 << 24) | (0xffffff - 3),
			otherMajorDev: (2 << 24) | (0xffffff - 3),
			ino:           777,
			signed32:      true,
		},
		{
			name:          "linux-anon-minor-shift",
			goos:          "linux",
			currentDev:    linuxDev(0, 45),
			legacyDev:     linuxDev(0, 32),
			otherMajorDev: linuxDev(8, 32),
			ino:           987654321,
		},
		{
			name:          "linux-cross-1024-boundary",
			goos:          "linux",
			currentDev:    linuxDev(0, 1023),
			legacyDev:     linuxDev(0, 1024),
			otherMajorDev: linuxDev(8, 1024),
			ino:           11223344,
		},
		{
			name:          "linux-high-minor-shift",
			goos:          "linux",
			currentDev:    linuxDev(0, 2000),
			legacyDev:     linuxDev(0, 1995),
			otherMajorDev: linuxDev(8, 1995),
			ino:           555444333,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target, ok := decodeAntigravityLegacyIdentityHex(legacyHash(tc.legacyDev, tc.ino, tc.signed32))
			if !ok {
				t.Fatal("failed to decode legacy hash")
			}
			matched, matchedDev := matchAntigravityLegacyUnixDev(tc.goos, target, tc.currentDev, tc.ino, tc.signed32, nil)
			if !matched || matchedDev != tc.legacyDev {
				t.Fatalf("expected shifted dev %d to match, got matched=%v dev=%d", tc.legacyDev, matched, matchedDev)
			}
			// Hint fast path must also match and never match a replaced inode.
			matched, matchedDev = matchAntigravityLegacyUnixDev(tc.goos, target, tc.currentDev, tc.ino, tc.signed32, []uint64{tc.legacyDev})
			if !matched || matchedDev != tc.legacyDev {
				t.Fatalf("hint fast path failed: matched=%v dev=%d", matched, matchedDev)
			}
			if replaced, _ := matchAntigravityLegacyUnixDev(tc.goos, target, tc.currentDev, tc.ino+1, tc.signed32, []uint64{tc.legacyDev}); replaced {
				t.Fatal("replaced inode falsely matched legacy hash")
			}
			otherMajorTarget, _ := decodeAntigravityLegacyIdentityHex(legacyHash(tc.otherMajorDev, tc.ino, tc.signed32))
			if matched, _ := matchAntigravityLegacyUnixDev(tc.goos, otherMajorTarget, tc.currentDev, tc.ino, tc.signed32, []uint64{tc.otherMajorDev}); matched {
				t.Fatal("different device major falsely matched legacy hash")
			}
		})
	}
	// Verify antigravityUnixDevIno preserves negative darwin int32 Dev (major >= 128).
	type signedUnixStat struct {
		Dev int32
		Ino uint64
	}
	rawNegDev := (uint32(128) << 24) | 17
	negDev := int32(rawNegDev)
	gotDev, gotIno, gotSigned, gotOK := antigravityUnixDevIno(fakeAntigravityFileInfo{sys: &signedUnixStat{Dev: negDev, Ino: 100}})
	if !gotOK || !gotSigned || gotDev != uint64(uint32(negDev)) || gotIno != 100 {
		t.Fatalf("negative int32 Dev extraction failed: dev=%d ino=%d signed=%v ok=%v", gotDev, gotIno, gotSigned, gotOK)
	}
	// End-to-end MatchesIdentity on a real file.
	_, path, _, db := agyTestHistory(t, "legacy-identity")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	source, err := StatAntigravityHistory(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(source.Identity, antigravityIdentityPrefix) {
		t.Fatalf("expected versioned file identity, got %q", source.Identity)
	}
	if !source.MatchesIdentity(source.Identity) {
		t.Fatal("current identity did not match itself")
	}
	if source.MatchesIdentity("") || source.MatchesIdentity("different-source") || source.MatchesIdentity(antigravityIdentityPrefix+strings.Repeat("0", 64)) {
		t.Fatal("invalid identity falsely matched")
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	exactLegacy := sha256.Sum256([]byte(antigravityLegacyFileIdentity(info)))
	if !source.MatchesIdentity(hex.EncodeToString(exactLegacy[:])) {
		t.Fatal("exact legacy identity did not match")
	}
	if dev, ino, signed32, ok := antigravityUnixDevIno(info); ok {
		if major, minor, _, mkdev, ok := antigravityUnixDevMajorMinor(runtime.GOOS, dev); ok {
			shifted := mkdev(major, minor^3)
			if !source.MatchesIdentity(legacyHash(shifted, ino, signed32)) {
				t.Fatalf("real file shifted %s st_dev did not match", runtime.GOOS)
			}
			if source.MatchesIdentity(legacyHash(shifted, ino+1, signed32)) {
				t.Fatal("real file replaced inode falsely matched")
			}
		}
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

func TestAntigravityHistoryDecodesUserMediaAndAttachedFiles(t *testing.T) {
	_, path, _, db := agyTestHistory(t, "media-session")
	pngData := testPNGBytes(t, 3, 3)
	imgPath := "/tmp/spool-attachments-test/chat-1/img-1/shot.png"
	txtPath := "/tmp/spool-attachments-test/chat-1/txt-1/log.txt"
	wrappedText := acpLibraryPromptHeader + `[{"id":"s1","kind":"skill","name":"S1"}]` + "\n\nUser message:\n" +
		agentTextInput(AgentRequest{
			Prompt: "look at this",
			Files: []chatmodel.AgentAttachment{
				{Attachment: chatmodel.Attachment{Name: "shot.png", MediaType: "image/png"}, Path: imgPath},
				{Attachment: chatmodel.Attachment{Name: "log.txt", MediaType: "text/plain"}, Path: txtPath},
			},
		})
	mediaMsg := agyTestProto(agyTestProtoText(1, "image/png"), agyTestProtoBytes(2, pngData))
	input := agyTestProto(agyTestProtoText(1, wrappedText), agyTestProtoBytes(9, mediaMsg))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 0, agyTestStep(19, input))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 1, agyTestStep(20, agyTestProtoText(1, "looks good")))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	history, err := ReadAntigravityHistory(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if history.Status != "complete" || history.SkippedSteps != 0 || len(history.Turns) != 1 {
		t.Fatalf("expected complete history with 1 turn: %+v", history)
	}
	turn := history.Turns[0]
	if turn.Prompt != "look at this" || turn.Reply != "looks good" {
		t.Fatalf("unexpected prompt/reply: %q / %q", turn.Prompt, turn.Reply)
	}
	var imagePart, contextPart *chatmodel.Part
	for i := range turn.Parts {
		part := &turn.Parts[i]
		if part.Role == "user" && part.Kind == "image" {
			imagePart = part
		}
		if part.Role == "user" && part.Kind == "context" {
			contextPart = part
		}
	}
	if imagePart == nil || imagePart.Name != "shot.png" || imagePart.FilePath != imgPath || !strings.HasPrefix(imagePart.ImageURL, "data:image/png;base64,") {
		t.Fatalf("missing or unpaired user image part: %#v", turn.Parts)
	}
	if contextPart == nil || contextPart.Name != "log.txt" || contextPart.FilePath != txtPath || contextPart.ID == "" {
		t.Fatalf("missing user context file part: %#v", turn.Parts)
	}
}

func TestAntigravityHistorySupportsImageOnlyAndMultiMegabyteStep(t *testing.T) {
	_, path, _, db := agyTestHistory(t, "large-media-session")
	// 使用无压缩合法 PNG（约 2.45 MiB/张），两张合并 step > 4 MiB 且编码迅速。
	img := image.NewRGBA(image.Rect(0, 0, 1024, 600))
	img.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	bigPNG := buf.Bytes()
	if len(bigPNG) <= 2<<20 || len(bigPNG) > 4<<20 {
		t.Fatalf("unexpected bigPNG size %d", len(bigPNG))
	}
	media1 := agyTestProto(agyTestProtoText(1, "image/png"), agyTestProtoBytes(2, bigPNG))
	media2 := agyTestProto(agyTestProtoText(1, "image/png"), agyTestProtoBytes(2, bigPNG))
	input := agyTestProto(agyTestProtoBytes(9, media1), agyTestProtoBytes(9, media2))
	stepBlob := agyTestStep(19, input)
	if len(stepBlob) <= 4<<20 {
		t.Fatalf("expected step blob > 4 MiB, got %d", len(stepBlob))
	}
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 0, stepBlob)
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 1, agyTestStep(20, agyTestProtoText(1, "two images received")))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	history, err := ReadAntigravityHistory(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if history.Status != "complete" || history.SkippedSteps != 0 || len(history.Turns) != 1 {
		t.Fatalf("expected complete history for >4MiB image-only step: status=%s skipped=%d turns=%d", history.Status, history.SkippedSteps, len(history.Turns))
	}
	images := 0
	for _, part := range history.Turns[0].Parts {
		if part.Role == "user" && part.Kind == "image" && strings.HasPrefix(part.ImageURL, "data:image/png;base64,") {
			images++
		}
	}
	if images != 2 || history.Turns[0].Prompt != "" || history.Turns[0].Reply != "two images received" {
		t.Fatalf("unexpected image-only turn: images=%d prompt=%q reply=%q", images, history.Turns[0].Prompt, history.Turns[0].Reply)
	}
}

func TestAntigravityHistoryMediaBudgetKeepsSubsequentTurnsAndSlotPairing(t *testing.T) {
	// 1) Media budget exceeded only skips extra images and marks partial, without dropping assistant reply or later turns.
	p := newAntigravityProjection("media-budget", "instance")
	big := make([]byte, 3<<20)
	for i := 0; i < 12; i++ {
		stepBase := int64(i * 2)
		p.add(stepBase, antigravityStep{
			userPresent: true,
			user:        "turn",
			media:       []antigravityMedia{{MIMEType: "image/png", Data: big}},
		})
		p.add(stepBase+1, antigravityStep{reply: "reply", status: 3})
	}
	p.add(100, antigravityStep{userPresent: true, user: "final question"})
	p.add(101, antigravityStep{reply: "final answer", status: 3})
	turns, _ := p.project(nil)
	if !p.mediaLimited || p.limited {
		t.Fatalf("expected mediaLimited=true and limited=false, got mediaLimited=%v limited=%v", p.mediaLimited, p.limited)
	}
	if len(turns) != 13 || turns[11].Reply != "reply" || turns[12].Prompt != "final question" || turns[12].Reply != "final answer" {
		t.Fatalf("expected all 13 turns and replies preserved after media budget limit, got len=%d last=%+v", len(turns), turns[len(turns)-1])
	}

	// 2) Skipped first image does not mispair first.png metadata onto second.png pixels; extensionless image pairs cleanly.
	png1 := testPNGBytes(t, 2, 2)
	png2 := testPNGBytes(t, 3, 3)
	_, path, _, db := agyTestHistory(t, "slot-pairing-session")
	step0Text := agentTextInput(AgentRequest{
		Prompt: "two images first bad",
		Files: []chatmodel.AgentAttachment{
			{Attachment: chatmodel.Attachment{Name: "first.png", MediaType: "image/png"}, Path: "/tmp/a/first.png"},
			{Attachment: chatmodel.Attachment{Name: "second.png", MediaType: "image/png"}, Path: "/tmp/a/second.png"},
		},
	})
	badMedia := agyTestProto(agyTestProtoText(1, "image/png"), agyTestProtoBytes(2, []byte("not-a-valid-png")))
	// Include unknown future protobuf tag 3 to verify forward compatibility.
	goodMedia2 := agyTestProto(agyTestProtoText(1, "image/png"), agyTestProtoBytes(2, png2), agyTestProtoText(3, "future-meta"))
	input0 := agyTestProto(agyTestProtoText(1, step0Text), agyTestProtoBytes(9, badMedia), agyTestProtoBytes(9, goodMedia2))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 0, agyTestStep(19, input0))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 1, agyTestStep(20, agyTestProtoText(1, "reply 0")))

	step2Text := agentTextInput(AgentRequest{
		Prompt: "no ext image and note",
		Files: []chatmodel.AgentAttachment{
			{Attachment: chatmodel.Attachment{Name: "screenshot", MediaType: "image/png"}, Path: "/tmp/a/screenshot"},
			{Attachment: chatmodel.Attachment{Name: "notes.txt", MediaType: "text/plain"}, Path: "/tmp/a/notes.txt"},
			{Attachment: chatmodel.Attachment{Name: "second.png", MediaType: "image/png"}, Path: "/tmp/b/second.png"},
		},
	})
	goodMedia1 := agyTestProto(agyTestProtoText(1, "image/png"), agyTestProtoBytes(2, png1), agyTestProtoText(3, "future-meta"))
	input2 := agyTestProto(agyTestProtoText(1, step2Text), agyTestProtoBytes(9, goodMedia1), agyTestProtoBytes(9, goodMedia2))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 2, agyTestStep(19, input2))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 3, agyTestStep(20, agyTestProtoText(1, "reply 2")))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	history, err := ReadAntigravityHistory(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if history.Status != "partial" || len(history.Turns) != 2 {
		t.Fatalf("expected partial history with 2 turns, got status=%s turns=%d", history.Status, len(history.Turns))
	}
	var turn0Img, turn0Ctx *chatmodel.Part
	for i := range history.Turns[0].Parts {
		part := &history.Turns[0].Parts[i]
		if part.Role == "user" && part.Kind == "image" {
			turn0Img = part
		}
		if part.Role == "user" && part.Kind == "context" {
			turn0Ctx = part
		}
	}
	if turn0Img == nil || turn0Img.Name != "second.png" || turn0Img.FilePath != "/tmp/a/second.png" {
		t.Fatalf("expected second.png paired to surviving second image, got %#v", history.Turns[0].Parts)
	}
	if turn0Ctx == nil || turn0Ctx.Name != "first.png" || turn0Ctx.FilePath != "/tmp/a/first.png" {
		t.Fatalf("expected skipped first.png retained as context card, got %#v", history.Turns[0].Parts)
	}
	var turn1Imgs []chatmodel.Part
	var turn1Ctx *chatmodel.Part
	for i := range history.Turns[1].Parts {
		part := history.Turns[1].Parts[i]
		if part.Role == "user" && part.Kind == "image" {
			turn1Imgs = append(turn1Imgs, part)
		}
		if part.Role == "user" && part.Kind == "context" {
			p := part
			turn1Ctx = &p
		}
	}
	if len(turn1Imgs) != 2 || turn1Imgs[0].Name != "screenshot" || turn1Imgs[0].FilePath != "/tmp/a/screenshot" || turn1Imgs[1].Name != "second.png" || turn1Imgs[1].FilePath != "/tmp/b/second.png" {
		t.Fatalf("expected extensionless screenshot + second.png paired in order, got %#v", turn1Imgs)
	}
	if turn1Ctx == nil || turn1Ctx.Name != "notes.txt" {
		t.Fatalf("expected notes.txt retained as context card, got %#v", turn1Ctx)
	}

	// 3) Unknown tag 3 alone on valid media keeps history complete (forward-compatible protobuf).
	_, path2, _, db2 := agyTestHistory(t, "forward-compat-media")
	inputCompat := agyTestProto(agyTestProtoText(1, "compat"), agyTestProtoBytes(9, goodMedia1))
	agyTestExec(t, db2, `INSERT INTO steps VALUES(?,?)`, 0, agyTestStep(19, inputCompat))
	if err := db2.Close(); err != nil {
		t.Fatal(err)
	}
	compatHist, err := ReadAntigravityHistory(t.Context(), path2)
	if err != nil || compatHist.Status != "complete" || compatHist.SkippedSteps != 0 {
		t.Fatalf("expected unknown media tag to remain forward-compatible complete history, got status=%s skipped=%d err=%v", compatHist.Status, compatHist.SkippedSteps, err)
	}
}

func TestAntigravityHistoryForkUsesRealLastStepIndex(t *testing.T) {
	_, path, _, db := agyTestHistory(t, "fork-anchors")
	tool := agyTestProto(agyTestProtoText(1, "late-call"), agyTestProtoText(2, "run_command"), agyTestProtoText(3, `{}`))
	rows := map[int64][]byte{
		0:  agyTestStep(19, agyTestProtoText(1, "one")),
		1:  {0xff, 0xff},
		2:  agyTestStep(20, agyTestProtoBytes(7, tool)),
		8:  agyTestStep(20, agyTestProtoText(1, "first reply")),
		10: agyTestStep(19, agyTestProtoText(1, "two")),
		17: agyTestStep(20, agyTestProtoText(1, "second reply")),
		18: agyTestProto(agyTestProtoInteger(4, 3), agyTestProtoBytes(5, agyTestProtoBytes(4, tool)), agyTestProtoBytes(28, agyTestProtoText(4, "late output"))),
	}
	for idx, payload := range rows {
		agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, idx, payload)
	}
	history, err := ReadAntigravityHistory(t.Context(), path)
	if err != nil || len(history.Turns) != 2 || history.Turns[0].ForkMessageID != "step-8" || history.Turns[1].ForkMessageID != "step-17" {
		t.Fatal(history, err)
	}
	call := agyTestProto(agyTestProtoText(1, "child-call"), agyTestProtoText(2, "invoke_subagent"), agyTestProtoText(3, `{}`))
	agyTestExec(t, db, `INSERT INTO steps VALUES(?,?)`, 19, agyTestStep(20, agyTestProtoBytes(7, call)))
	history, err = ReadAntigravityHistory(t.Context(), path)
	if err != nil || !history.InvokedSubagents || history.Turns[1].ForkMessageID != "step-19" {
		t.Fatal(history, err)
	}
}
