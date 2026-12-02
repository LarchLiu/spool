package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	chatmodel "spool/internal/model"
)

func compressTestTranscript(t *testing.T, path string) string {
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
	return path + ".zst"
}

func TestCompressedCodexTranscriptPreservesHistoryOffsetsAndMetadata(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	converted, err := writeCodexCarry(home, t.TempDir(), "openai", []carryItem{
		{Kind: "user", Text: "Keep this prompt"},
		{Kind: "assistant", Text: "Keep this reply"},
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	plain := converted.Path
	expected, err := ParseSessionTranscript(chatmodel.BackendCodex, plain)
	if err != nil {
		t.Fatal(err)
	}
	turns, err := IndexSessionTurns(chatmodel.BackendCodex, plain, 0)
	if err != nil || len(turns) == 0 {
		t.Fatalf("fixture: %+v %v", turns, err)
	}
	expectedCarry, err := codexCarryItems(plain)
	if err != nil {
		t.Fatal(err)
	}
	expectedTurns := make([]chatmodel.Transcript, len(turns))
	for i, turn := range turns {
		expectedTurns[i], err = ReadSessionTurn(chatmodel.BackendCodex, plain, turn)
		if err != nil {
			t.Fatal(err)
		}
	}
	compressed := compressTestTranscript(t, plain)
	if err := os.Remove(plain); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{plain, compressed} {
		got, err := ParseSessionTranscript(chatmodel.BackendCodex, path)
		if err != nil || !reflect.DeepEqual(got, expected) {
			t.Fatalf("compressed history differs: %+v %v", got, err)
		}
		index, err := IndexSessionTurns(chatmodel.BackendCodex, path, 0)
		if err != nil || !reflect.DeepEqual(index, turns) {
			t.Fatalf("decoded offsets differ: %+v %v", index, err)
		}
		for i, turn := range turns {
			got, err := ReadSessionTurn(chatmodel.BackendCodex, path, turn)
			if err != nil || !reflect.DeepEqual(got, expectedTurns[i]) {
				t.Fatalf("turn could not be decoded: %+v %v", got, err)
			}
		}
		if got, err := codexCarryItems(path); err != nil || !reflect.DeepEqual(got, expectedCarry) {
			t.Fatal("compressed conversion differs", err)
		}
	}
	if found, err := FindStandardSessionTranscript(chatmodel.BackendCodex, converted.ID, ""); err != nil || found != compressed {
		t.Fatal("compressed standard filename was not discovered", found, err)
	}
	if _, err := InspectSessionTranscript(chatmodel.BackendCodex, converted.ID, compressed); err != nil {
		t.Fatal("compressed ownership check", err)
	}
	if _, err := InspectSessionTranscript(chatmodel.BackendCodex, "a-different-session", compressed); !os.IsNotExist(err) {
		t.Fatal("compressed filename bypassed identity verification", err)
	}
	if !IsStandardSessionTranscript(chatmodel.BackendCodex, converted.ID, compressed) || IsStandardSessionTranscript(chatmodel.BackendClaude, converted.ID, compressed) {
		t.Fatal("compressed filename recognition has the wrong provider scope")
	}
	file, err := OpenSessionTranscript(chatmodel.BackendCodex, compressed)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := file.withDecodedSnapshot(context.Background(), 64, func(io.ReaderAt, int64) error {
		t.Fatal("snapshot exceeded its quota")
		return nil
	}); !errors.Is(err, errTranscriptSnapshotTooLarge) {
		t.Fatalf("snapshot quota: %v", err)
	}
	base := t.TempDir()
	t.Setenv("TMPDIR", base)
	t.Setenv("SPOOL_RUN_ROOT", "")
	// Cancel an active reader and make sure the decoded snapshot is removed.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := file.WithRandomAccess(ctx, func(input io.ReaderAt, _ int64) error {
		if _, err := input.ReadAt(make([]byte, 1), 0); err != nil {
			return err
		}
		cancel()
		_, err := input.ReadAt(make([]byte, 1), 0)
		return err
	}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if entries, err := filepath.Glob(filepath.Join(base, "spool-*", "spool", "transcript.*")); err != nil || len(entries) != 0 {
		t.Fatalf("decoded snapshot was not removed: %v %v", entries, err)
	}
	if err := file.WithRandomAccess(ctx, func(io.ReaderAt, int64) error {
		t.Fatal("canceled read returned a snapshot")
		return nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("snapshot cancellation: %v", err)
	}
	// Resuming a cold thread materializes the plain sibling. It must win.
	if err := os.WriteFile(plain, []byte("new plain content"), 0600); err != nil {
		t.Fatal(err)
	}
	if path, err := ResolveSessionTranscriptPath(chatmodel.BackendCodex, compressed); err != nil || path != plain {
		t.Fatal("materialized plain file was not preferred", path, err)
	}
}

func TestCompressedCodexMetadataAndCorruption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metadata.jsonl")
	if err := os.WriteFile(path, bytes.Join([][]byte{metadataRecord(t, 0, "stored-model"), metadataRecord(t, 1, "second-model")}, nil), 0600); err != nil {
		t.Fatal(err)
	}
	compressed := compressTestTranscript(t, path)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	// Per-turn metadata must work when the temporary root is not a directory.
	t.Setenv("TMPDIR", compressed)
	reader := &CodexMetadata{}
	for range 2 {
		got, err := reader.Read(path, []CodexHistoryTurn{metadataTurn(0), metadataTurn(1)})
		if err != nil || got[metadataTurn(0).ID].Model != "stored-model" || got[metadataTurn(1).ID].Model != "second-model" {
			t.Fatalf("compressed turn settings: %+v %v", got, err)
		}
	}
	data, err := os.ReadFile(compressed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(compressed, data[:len(data)/2], 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseSessionTranscript(chatmodel.BackendCodex, path); err == nil {
		t.Fatal("truncated zstd data was accepted as an empty history")
	}
}
