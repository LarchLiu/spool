package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func countNativeHistoryReads(store *Store) (*atomic.Int64, *atomic.Int64) {
	indexes, reads := &atomic.Int64{}, &atomic.Int64{}
	store.historyCache.index = func(backend chatmodel.Backend, path string, input io.Reader) (agent.NativeSessionIndex, error) {
		indexes.Add(1)
		return agent.IndexSessionReader(backend, input)
	}
	store.historyCache.readTurn = func(backend chatmodel.Backend, path string, input io.ReaderAt, turn agent.NativeTurn) (chatmodel.Transcript, error) {
		reads.Add(1)
		return agent.ReadSessionTurnAt(backend, input, turn)
	}
	return indexes, reads
}

func TestNativeHistoryCacheSharesConcurrentViewers(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	indexes, reads := countNativeHistoryReads(store)
	path := filepath.Join(t.TempDir(), "native.jsonl")
	appendNativeTurns(t, path, 0, 25, 0)
	before, _ := os.ReadFile(path)
	var wait sync.WaitGroup
	start := make(chan struct{})
	for viewer := range 20 {
		wait.Go(func() {
			<-start
			chat := chatmodel.Session{ID: fmt.Sprintf("viewer-chat-%d", viewer), Backend: chatmodel.BackendCodex, NativeSessionID: "same-native", NativeSessionPath: path}
			snapshot, err := store.readHistory(chat)
			if err != nil {
				t.Errorf("viewer history: %v", err)
				return
			}
			if len(snapshot.Turns) != 25 || snapshot.Turns[0].ID != historyTurnID(chat.ID, snapshot.Turns[0].NativeTurnID) {
				t.Error("shared cache lost history or reused another chat's turn identity")
				return
			}
			// Mutating a response cannot poison another viewer's cached parts.
			snapshot.Transcript.Parts[0].Text = "viewer-only change"
			snapshot.Turns[0].Parts[0].Text = "viewer-only turn change"
		})
	}
	close(start)
	wait.Wait()
	if indexes.Load() != 1 || reads.Load() != 25 {
		t.Fatalf("history was decoded repeatedly: indexes=%d reads=%d", indexes.Load(), reads.Load())
	}
	page, err := store.readHistory(chatmodel.Session{ID: "fresh-chat", Backend: chatmodel.BackendCodex, NativeSessionID: "same-native", NativeSessionPath: path})
	if err != nil || page.Turns[0].Prompt != "prompt-000" || page.Transcript.Parts[0].Text != "prompt-000" {
		t.Fatal("response mutation corrupted shared history", err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("cache modified the native file")
	}
	assertNoTurnTables(t, store)
}

func TestNativeHistoryCacheReplacesChangedAndDeletedFiles(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	indexes, reads := countNativeHistoryReads(store)
	path := filepath.Join(t.TempDir(), "native.jsonl")
	appendNativeTurns(t, path, 0, 1, 0)
	chat := chatmodel.Session{ID: "cached-chat", Backend: chatmodel.BackendCodex, NativeSessionID: "cached-native", NativeSessionPath: path}
	check := func(turns int, reply string) {
		t.Helper()
		page, err := store.readHistory(chat)
		if err != nil || len(page.Turns) != turns || page.Turns[0].Reply != reply {
			t.Fatalf("stale or invalid history: turns=%d error=%v", len(page.Turns), err)
		}
	}
	check(1, "answer-000")
	check(1, "answer-000")
	if indexes.Load() != 1 || reads.Load() != 1 {
		t.Fatal("unchanged file did not hit cache")
	}
	appendNativeTurns(t, path, 1, 1, 0)
	check(2, "answer-000")
	if indexes.Load() != 1 || reads.Load() != 2 {
		t.Fatal("append did not reuse the indexed and decoded prefix")
	}
	data, _ := os.ReadFile(path)
	data = bytes.ReplaceAll(data, []byte("answer-000"), []byte("edited-000"))
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1700000000, 123)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	check(2, "edited-000")
	if indexes.Load() != 2 {
		t.Fatal("same-size edit did not invalidate cache")
	}
	// Replacement must invalidate even if size and modification time are copied.
	replacement := filepath.Join(filepath.Dir(path), "replacement.jsonl")
	data = bytes.ReplaceAll(data, []byte("edited-000"), []byte("reused-000"))
	if err := os.WriteFile(replacement, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacement, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	check(2, "reused-000")
	if indexes.Load() != 3 {
		t.Fatal("file identity was not checked")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := store.readHistory(chat); !os.IsNotExist(err) {
		t.Fatal("deleted source served stale cached history", err)
	}
	if len(store.historyCache.files) != 0 || store.historyCache.bytes != 0 {
		t.Fatal("deleted source retained its cache")
	}
	appendNativeTurns(t, path, 5, 1, 0)
	check(1, "answer-005")
}

func TestNativeHistoryCacheDoesNotPublishStaleInflightConversion(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	path := filepath.Join(t.TempDir(), "native.jsonl")
	appendNativeTurns(t, path, 0, 1, 0)
	chat := chatmodel.Session{ID: "cached-chat", Backend: chatmodel.BackendCodex, NativeSessionID: "cached-native", NativeSessionPath: path}
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	var reads atomic.Int64
	store.historyCache.readTurn = func(backend chatmodel.Backend, path string, input io.ReaderAt, turn agent.NativeTurn) (chatmodel.Transcript, error) {
		transcript, err := agent.ReadSessionTurnAt(backend, input, turn)
		if reads.Add(1) == 1 {
			close(started)
			<-release
		}
		return transcript, err
	}
	type result struct {
		chat chatmodel.Session
		err  error
	}
	done := make(chan result, 1)
	go func() {
		page, err := store.readHistory(chat)
		done <- result{page, err}
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("conversion never started")
	}
	data, _ := os.ReadFile(path)
	data = bytes.ReplaceAll(data, []byte("answer-000"), []byte("edited-000"))
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1700000000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	newer, err := store.readHistory(chat)
	if err != nil || newer.Turns[0].Reply != "edited-000" {
		t.Fatal("new generation waited for or reused the old conversion", err)
	}
	unblock()
	select {
	case older := <-done:
		if older.err != nil || older.chat.Turns[0].Reply != "edited-000" {
			t.Fatal("in-flight conversion returned stale content", older.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight conversion did not finish")
	}
	_, _ = store.readHistory(chat)
	if reads.Load() != 2 {
		t.Fatal("old conversion evicted or overwrote the newer cache", reads.Load())
	}
}

func TestNativeHistoryCacheBoundsMemoryAndEvictsLeastRecent(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	store.historyCache.maxFiles = 2
	store.historyCache.setMaxBytes(8192)
	indexes, reads := countNativeHistoryReads(store)
	root := t.TempDir()
	chat := chatmodel.Session{ID: "cache-lru", Backend: chatmodel.BackendCodex, NativeSessionID: "cache-lru-native"}
	paths := []string{filepath.Join(root, "a.jsonl"), filepath.Join(root, "b.jsonl"), filepath.Join(root, "c.jsonl")}
	for _, path := range paths {
		appendNativeTurns(t, path, 0, 1, 0)
	}
	load := func(path string) {
		t.Helper()
		chat.NativeSessionPath = path
		if _, err := store.readHistory(chat); err != nil {
			t.Fatal(err)
		}
		if store.historyCache.bytes > 8192 || len(store.historyCache.files) > 2 {
			t.Fatal("cache grew beyond its bounds")
		}
	}
	load(paths[0])
	load(paths[1])
	load(paths[0])
	load(paths[2])
	load(paths[0])
	if indexes.Load() != 3 {
		t.Fatal("frequently viewed file was evicted")
	}
	load(paths[1])
	if indexes.Load() != 4 || reads.Load() <= 3 {
		t.Fatal("least recently used file was not evicted")
	}
	store.historyCache.clear()
	if store.historyCache.bytes != 0 || len(store.historyCache.files) != 0 {
		t.Fatal("cache cleanup retained history")
	}
	// A complete turn can exceed the target, but must still be cached intact.
	store.historyCache.setMaxBytes(1024)
	var oversizedReads int
	store.historyCache.readTurn = func(chatmodel.Backend, string, io.ReaderAt, agent.NativeTurn) (chatmodel.Transcript, error) {
		oversizedReads++
		return chatmodel.Transcript{Parts: []chatmodel.Part{{Role: "assistant", Kind: "text", Text: strings.Repeat("x", 2000)}}}, nil
	}
	for _, path := range []string{paths[0], paths[0], paths[1], paths[1], paths[0]} {
		chat.NativeSessionPath = path
		page, err := store.readHistory(chat)
		if err != nil || page.Transcript.Parts[0].Text != strings.Repeat("x", 2000) || len(store.historyCache.files) != 1 || store.historyCache.bytes < 2000 {
			t.Fatal("oversized response was not cached in full", err)
		}
	}
	if oversizedReads != 3 {
		t.Fatal("oversized turn cache did not reuse or evict whole turns", oversizedReads)
	}
}

func TestNativeHistoryCacheUnrelatedFilesDoNotBlock(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	root := t.TempDir()
	blockedPath, otherPath := filepath.Join(root, "blocked.jsonl"), filepath.Join(root, "other.jsonl")
	appendNativeTurns(t, blockedPath, 0, 1, 0)
	appendNativeTurns(t, otherPath, 0, 1, 0)
	started, release := make(chan struct{}), make(chan struct{})
	store.historyCache.readTurn = func(backend chatmodel.Backend, path string, input io.ReaderAt, turn agent.NativeTurn) (chatmodel.Transcript, error) {
		if path == blockedPath {
			close(started)
			<-release
		}
		return agent.ReadSessionTurnAt(backend, input, turn)
	}
	load := func(path string) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := store.readHistory(chatmodel.Session{ID: path, Backend: chatmodel.BackendCodex, NativeSessionPath: path})
			done <- err
		}()
		return done
	}
	blocked := load(blockedPath)
	defer func() {
		close(release)
		select {
		case err := <-blocked:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("blocked reader did not finish")
		}
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("first file parse did not start")
	}
	select {
	case err := <-load(otherPath):
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("unrelated file waited for the blocked parse")
	}
}

func TestNativeHistoryCacheSharesClaudeParts(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	indexes, reads := countNativeHistoryReads(store)
	path := filepath.Join(t.TempDir(), "claude.jsonl")
	records := []map[string]any{
		{"type": "user", "uuid": "user", "promptId": "prompt", "message": map[string]any{"content": "question"}},
		{"type": "assistant", "uuid": "answer", "parentUuid": "user", "message": map[string]any{"model": "claude-test", "content": []any{map[string]any{"type": "text", "text": "reply"}}}},
	}
	var data bytes.Buffer
	for _, record := range records {
		if err := json.NewEncoder(&data).Encode(record); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"viewer-one", "viewer-two"} {
		page, err := store.readHistory(chatmodel.Session{ID: id, Backend: chatmodel.BackendClaude, NativeSessionPath: path})
		if err != nil || len(page.Turns) != 1 || page.Turns[0].Prompt != "question" || page.Turns[0].Reply != "reply" || page.Turns[0].Model != "claude-test" {
			t.Fatalf("invalid cached Claude history: %+v, %v", page.Turns, err)
		}
	}
	if indexes.Load() != 1 || reads.Load() != 1 {
		t.Fatal("Claude history was parsed repeatedly")
	}
}

func TestNativeHistoryCacheRetainsOversizedSessionAsAWhole(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	store.historyCache.setMaxBytes(1024)
	_, reads := countNativeHistoryReads(store)
	root := t.TempDir()
	first, second := filepath.Join(root, "first.jsonl"), filepath.Join(root, "second.jsonl")
	for _, path := range []string{first, second} {
		appendNativeTurns(t, path, 0, 3, 1)
	}
	load := func(path string) {
		t.Helper()
		snapshot, err := store.readHistory(chatmodel.Session{ID: "whole-session", Backend: chatmodel.BackendCodex, NativeSessionPath: path})
		if err != nil || len(snapshot.Turns) != 3 || len(snapshot.Transcript.Parts) != 9 || snapshot.Turns[0].Prompt != "prompt-000" || snapshot.Turns[2].Reply != "answer-002" {
			t.Fatal("oversized session lost content", err)
		}
		if len(store.historyCache.files) != 1 || store.historyCache.bytes < 8000 {
			t.Fatal("oversized session was not cached intact")
		}
		for i := range 3 {
			if snapshot.Transcript.Parts[i*3+1].Text != strings.Repeat("x", 8000) {
				t.Fatal("separated/deduplicated body was not restored for every turn")
			}
		}
	}
	load(first)
	load(first)
	if reads.Load() != 3 {
		t.Fatal("oversized session evicted its own early turns")
	}
	load(second)
	load(second)
	load(first)
	if reads.Load() != 9 {
		t.Fatal("cache did not reuse and evict whole sessions", reads.Load())
	}
}

func TestNativeHistoryCacheDoesNotPublishPartialDecode(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	path := filepath.Join(t.TempDir(), "native.jsonl")
	appendNativeTurns(t, path, 0, 3, 0)
	decodeErr := errors.New("failed to decode turn")
	store.historyCache.readTurn = func(backend chatmodel.Backend, path string, input io.ReaderAt, turn agent.NativeTurn) (chatmodel.Transcript, error) {
		if turn.ID == "native-turn-001" {
			return chatmodel.Transcript{}, decodeErr
		}
		return agent.ReadSessionTurnAt(backend, input, turn)
	}
	chat := chatmodel.Session{ID: "partial", Backend: chatmodel.BackendCodex, NativeSessionPath: path}
	snapshot, err := store.readHistory(chat)
	if !errors.Is(err, decodeErr) || len(snapshot.Turns) != 0 || len(snapshot.Transcript.Parts) != 0 || store.historyCache.bytes != 0 {
		t.Fatal("failed parse returned or cached partial history", err)
	}
	_, reads := countNativeHistoryReads(store)
	snapshot, err = store.readHistory(chat)
	if err != nil || len(snapshot.Turns) != 3 || reads.Load() != 3 {
		t.Fatal("retry did not fully parse the session", err)
	}
}

func TestNativeHistoryCacheContinuousAppendReturnsStablePrefix(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	path := filepath.Join(t.TempDir(), "native.jsonl")
	appendNativeTurns(t, path, 0, 4, 1)
	indexes, reads := countNativeHistoryReads(store)
	next := 4
	store.historyCache.readTurn = func(backend chatmodel.Backend, path string, input io.ReaderAt, turn agent.NativeTurn) (chatmodel.Transcript, error) {
		reads.Add(1)
		transcript, err := agent.ReadSessionTurnAt(backend, input, turn)
		appendNativeTurns(t, path, next, 1, 1)
		next++
		return transcript, err
	}
	chat := chatmodel.Session{ID: "appending", Backend: chatmodel.BackendCodex, NativeSessionPath: path}
	for _, count := range []int{4, 8} {
		page, err := store.readHistory(chat)
		if err != nil || len(page.Turns) != count || page.Turns[0].Reply != "answer-000" || page.Turns[count-1].Reply != fmt.Sprintf("answer-%03d", count-1) {
			t.Fatalf("append did not return its stable prefix: turns=%d error=%v", len(page.Turns), err)
		}
	}
	if indexes.Load() != 1 || reads.Load() != 8 {
		t.Fatalf("append reparsed the prefix: indexes=%d reads=%d", indexes.Load(), reads.Load())
	}
}

func TestNativeHistoryCacheAppendUpdatesEarlierClaudeTurn(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	indexes, reads := countNativeHistoryReads(store)
	path := filepath.Join(t.TempDir(), "claude.jsonl")
	appendRecord := func(record string) {
		t.Helper()
		file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.WriteString(file, record+"\n")
		closeErr := file.Close()
		if err != nil || closeErr != nil {
			t.Fatal(err, closeErr)
		}
	}
	appendRecord(`{"type":"user","uuid":"first","promptId":"one","message":{"content":"first question"}}`)
	appendRecord(`{"type":"user","uuid":"second","promptId":"two","message":{"content":"second question"}}`)
	appendRecord(`{"type":"assistant","uuid":"reply-two","parentUuid":"second","message":{"content":"second reply"}}`)
	chat := chatmodel.Session{ID: "delayed", Backend: chatmodel.BackendClaude, NativeSessionPath: path}
	page, err := store.readHistory(chat)
	if err != nil || len(page.Turns) != 2 || page.Turns[0].Reply != "" {
		t.Fatal("initial Claude history", err)
	}
	appendRecord(`{"type":"assistant","uuid":"reply-one","parentUuid":"first","message":{"model":"late-model","content":"delayed first reply"}}`)
	page, err = store.readHistory(chat)
	if err != nil || len(page.Turns) != 2 || page.Turns[0].Reply != "delayed first reply" || page.Turns[0].Model != "late-model" || page.Turns[1].Reply != "second reply" {
		t.Fatalf("append lost the earlier parent chain: %+v %v", page.Turns, err)
	}
	if indexes.Load() != 1 || reads.Load() != 3 {
		t.Fatalf("append did not reuse the unchanged later turn: indexes=%d reads=%d", indexes.Load(), reads.Load())
	}
}

func TestNativeHistoryCacheAppendDefersIncompleteRecord(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	indexes, reads := countNativeHistoryReads(store)
	root := t.TempDir()
	path, nextPath := filepath.Join(root, "native.jsonl"), filepath.Join(root, "next.jsonl")
	appendNativeTurns(t, path, 0, 1, 0)
	appendNativeTurns(t, nextPath, 1, 1, 0)
	next, err := os.ReadFile(nextPath)
	if err != nil {
		t.Fatal(err)
	}
	chat := chatmodel.Session{ID: "half-record", Backend: chatmodel.BackendCodex, NativeSessionPath: path}
	check := func(count int) {
		t.Helper()
		page, err := store.readHistory(chat)
		if err != nil || len(page.Turns) != count || page.Turns[0].Reply != "answer-000" {
			t.Fatalf("incomplete record changed history: %+v %v", page.Turns, err)
		}
	}
	check(1)
	half := bytes.IndexByte(next, '\n') / 2
	appendHistoryTestBytes(t, path, next[:half])
	check(1)
	if indexes.Load() != 1 || reads.Load() != 1 {
		t.Fatal("half-record reparsed the stable prefix")
	}
	appendHistoryTestBytes(t, path, next[half:])
	check(2)
	if indexes.Load() != 1 || reads.Load() != 2 {
		t.Fatal("completed record was omitted, doubled, or reparsed the prefix")
	}
}

func TestNativeHistoryCacheReadsCompleteEOFRecord(t *testing.T) {
	t.Parallel()
	for _, initial := range []string{"", "{\"type\":\"user\""} {
		t.Run(fmt.Sprint(len(initial)), func(t *testing.T) {
			store := testStore(t)
			path := filepath.Join(t.TempDir(), "claude.jsonl")
			if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
				t.Fatal(err)
			}
			chat := chatmodel.Session{ID: "eof", Backend: chatmodel.BackendClaude, NativeSessionPath: path}
			page, err := store.readHistory(chat)
			if err != nil || len(page.Turns) != 0 {
				t.Fatal("published an incomplete EOF record", err)
			}
			record := `{"type":"user","uuid":"one","message":{"content":"question"}}`
			appendHistoryTestBytes(t, path, []byte(record[len(initial):]))
			page, err = store.readHistory(chat)
			if err != nil || len(page.Turns) != 1 || page.Turns[0].Prompt != "question" {
				t.Fatalf("complete JSON at EOF was omitted: %+v %v", page.Turns, err)
			}
			appendHistoryTestBytes(t, path, []byte("\n"+`{"type":"assistant","parentUuid":"one","message":{"content":"reply"}}`+"\n"))
			page, err = store.readHistory(chat)
			if err != nil || len(page.Turns) != 1 || page.Turns[0].Prompt != "question" || page.Turns[0].Reply != "reply" {
				t.Fatalf("newline completion duplicated the EOF record: %+v %v", page.Turns, err)
			}
		})
	}
}

func TestNativeHistoryCacheRechecksRepairedSameStampSuffix(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	path := filepath.Join(t.TempDir(), "claude.jsonl")
	prefix := []byte(`{"type":"user","uuid":"one","message":{"content":"first"}}` + "\n")
	tail := []byte(`{"type":"user","uuid":"two","message":{"content":"second"}}`)
	broken := bytes.Clone(tail)
	broken[len(broken)-1] = ' '
	if err := os.WriteFile(path, append(bytes.Clone(prefix), broken...), 0600); err != nil {
		t.Fatal(err)
	}
	chat := chatmodel.Session{ID: "repaired-tail", Backend: chatmodel.BackendClaude, NativeSessionPath: path}
	if page, err := store.readHistory(chat); err != nil || len(page.Turns) != 1 {
		t.Fatal("incomplete suffix was not deferred", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(bytes.Clone(prefix), tail...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if page, err := store.readHistory(chat); err != nil || len(page.Turns) != 2 || page.Turns[1].Prompt != "second" {
		t.Fatalf("same-stamp repair remained invisible: %+v %v", page.Turns, err)
	}
}

func TestNativeHistoryCacheBudgetsUnconsumedPredecessors(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	store.historyCache.setMaxBytes(1024)
	root := t.TempDir()
	for i := range 2 {
		path := filepath.Join(root, fmt.Sprintf("native-%d.jsonl", i))
		appendNativeTurns(t, path, 0, 1, 1)
		chat := chatmodel.Session{ID: "predecessor-budget", Backend: chatmodel.BackendCodex, NativeSessionPath: path}
		if _, err := store.readHistory(chat); err != nil {
			t.Fatal(err)
		}
		before := store.historyCache.bytes
		appendNativeTurns(t, path, 1, 1, 1)
		source, err := agent.OpenSessionTranscript(chat.Backend, path)
		if err != nil {
			t.Fatal(err)
		}
		// Metadata-only callers create the generation without consuming its index.
		file := store.historyCache.file(chat.Backend, source)
		if err := source.Close(); err != nil {
			t.Fatal(err)
		}
		if file.previous == nil || file.previousBytes != before || file.bytes != before || store.historyCache.bytes != before || len(store.historyCache.files) != 1 {
			t.Fatal("unconsumed predecessor bypassed the byte budget")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := store.readNativeTranscript(ctx, chat, false, func(*nativeHistory) error { return nil }); !errors.Is(err, context.Canceled) {
			t.Fatal("cancelled history read", err)
		}
		if store.historyCache.bytes != before {
			t.Fatal("cancellation lost predecessor accounting")
		}
	}
	store.historyCache.clear()
	if store.historyCache.bytes != 0 {
		t.Fatal("clear retained predecessor bytes")
	}
}

func TestNativeHistoryCacheAppendRejectsPrefixRewrite(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	indexes, reads := countNativeHistoryReads(store)
	path := filepath.Join(t.TempDir(), "native.jsonl")
	appendNativeTurns(t, path, 0, 3, 1)
	chat := chatmodel.Session{ID: "rewrite", Backend: chatmodel.BackendCodex, NativeSessionPath: path}
	if _, err := store.readHistory(chat); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.ReplaceAll(data, []byte("answer-001"), []byte("edited-001"))
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	appendNativeTurns(t, path, 3, 1, 1)
	page, err := store.readHistory(chat)
	if err != nil || len(page.Turns) != 4 || page.Turns[1].Reply != "edited-001" || indexes.Load() != 2 || reads.Load() != 7 {
		t.Fatalf("growth hid a rewritten middle prefix: %+v %v indexes=%d reads=%d", page.Turns, err, indexes.Load(), reads.Load())
	}
}

func TestNativeHistoryCacheDetectsSameStampRewriteAndTruncate(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	path := filepath.Join(t.TempDir(), "native.jsonl")
	appendNativeTurns(t, path, 0, 2, 0)
	chat := chatmodel.Session{ID: "same-stamp", Backend: chatmodel.BackendCodex, NativeSessionPath: path}
	if _, err := store.readHistory(chat); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.ReplaceAll(data, []byte("answer-000"), []byte("edited-000"))
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	page, err := store.readHistory(chat)
	if err != nil || len(page.Turns) != 2 || page.Turns[0].Reply != "edited-000" {
		t.Fatalf("same timestamp hid rewritten history: %+v %v", page.Turns, err)
	}
	cut := bytes.Index(data, []byte(`{"payload":{"turn_id":"native-turn-001"`))
	// 夹具记录按 JSON 键排序，定位下一回合的首条记录。
	if cut < 0 {
		t.Fatal("missing second turn boundary")
	}
	if err := os.WriteFile(path, data[:cut], 0600); err != nil {
		t.Fatal(err)
	}
	page, err = store.readHistory(chat)
	if err != nil || len(page.Turns) != 1 || page.Turns[0].Reply != "edited-000" {
		t.Fatalf("truncate retained old turns: %+v %v", page.Turns, err)
	}
}

func TestNativeHistoryCacheMetadataTouchReusesPrefix(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	indexes, reads := countNativeHistoryReads(store)
	path := filepath.Join(t.TempDir(), "native.jsonl")
	appendNativeTurns(t, path, 0, 1, 0)
	chat := chatmodel.Session{ID: "touch", Backend: chatmodel.BackendCodex, NativeSessionPath: path}
	if _, err := store.readHistory(chat); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1700000000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if page, err := store.readHistory(chat); err != nil || len(page.Turns) != 1 || indexes.Load() != 1 || reads.Load() != 1 {
		t.Fatal("metadata-only change rebuilt history", err)
	}
}

func TestNativeHistoryCacheBudgetsRetainedIndexState(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	store.historyCache.setMaxBytes(4096)
	indexes, reads := countNativeHistoryReads(store)
	root := t.TempDir()
	paths := []string{filepath.Join(root, "first.jsonl"), filepath.Join(root, "second.jsonl")}
	var data bytes.Buffer
	encoder := json.NewEncoder(&data)
	if err := encoder.Encode(map[string]any{"type": "user", "uuid": "root", "promptId": "prompt", "message": map[string]any{"content": "question"}}); err != nil {
		t.Fatal(err)
	}
	for i := range 256 {
		if err := encoder.Encode(map[string]any{"type": "system", "uuid": fmt.Sprintf("record-%04d", i), "parentUuid": "root"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range paths {
		if err := os.WriteFile(path, data.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	load := func(path string, withParts bool) int {
		t.Helper()
		chat := chatmodel.Session{ID: "index-budget", Backend: chatmodel.BackendClaude, NativeSessionPath: path}
		if withParts {
			page, err := store.readHistory(chat)
			if err != nil || len(page.Turns) != 1 || page.Turns[0].Prompt != "question" {
				t.Fatal("small body history", err)
			}
		} else {
			err := store.readNativeTranscript(t.Context(), chat, false, func(file *nativeHistory) error {
				if len(file.index) != 1 {
					return fmt.Errorf("index has %d turns", len(file.index))
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		cache := &store.historyCache
		file := cache.files[string(chat.Backend)+":"+path]
		if file == nil || len(cache.files) != 1 || cache.bytes != file.bytes || cache.bytes <= 4096 || file.indexBytes != file.indexedSnapshot.RetainedBytes() {
			t.Fatal("index state bypassed the single-session byte budget")
		}
		if !withParts && (file.parts != nil || file.bytes != file.indexBytes) {
			t.Fatal("index-only read omitted or doubled index cost")
		}
		return file.bytes
	}
	first := load(paths[0], false)
	if load(paths[0], false) != first || indexes.Load() != 1 || reads.Load() != 0 {
		t.Fatal("warm index was counted again")
	}
	load(paths[1], false)
	if _, retained := store.historyCache.files[string(chatmodel.BackendClaude)+":"+paths[0]]; retained {
		t.Fatal("second large index did not evict the first")
	}
	if load(paths[0], false) != first || indexes.Load() != 3 {
		t.Fatal("evicted index was reused or counted twice")
	}
	appendHistoryTestBytes(t, paths[0], []byte(`{"type":"system","uuid":"appended","parentUuid":"root"}`+"\n"))
	appended := load(paths[0], false)
	if appended <= first || indexes.Load() != 3 {
		t.Fatal("append did not replace the index cost by its new size")
	}
	full := load(paths[0], true)
	if full <= appended || load(paths[0], true) != full || reads.Load() != 1 {
		t.Fatal("index-to-body transition omitted or doubled retained bytes")
	}
	store.historyCache.clear()
	if store.historyCache.bytes != 0 || len(store.historyCache.files) != 0 {
		t.Fatal("clear retained index bytes")
	}
}

func TestNativeHistoryCacheOlderAppendReadDoesNotReplaceNewerSnapshot(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	indexes, reads := countNativeHistoryReads(store)
	path := filepath.Join(t.TempDir(), "native.jsonl")
	appendNativeTurns(t, path, 0, 1, 0)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	store.historyCache.readTurn = func(backend chatmodel.Backend, path string, input io.ReaderAt, turn agent.NativeTurn) (chatmodel.Transcript, error) {
		transcript, err := agent.ReadSessionTurnAt(backend, input, turn)
		if reads.Add(1) == 1 {
			close(started)
			<-release
		}
		return transcript, err
	}
	chat := chatmodel.Session{ID: "older-append", Backend: chatmodel.BackendCodex, NativeSessionPath: path}
	done := make(chan error, 1)
	finished := false
	defer func() {
		once.Do(func() { close(release) })
		if !finished {
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Error("old reader did not stop")
			}
		}
	}()
	go func() {
		page, err := store.readHistory(chat)
		if err == nil && len(page.Turns) != 1 {
			err = fmt.Errorf("older snapshot has %d turns", len(page.Turns))
		}
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("old reader did not start")
	}
	appendNativeTurns(t, path, 1, 1, 0)
	if page, err := store.readHistory(chat); err != nil || len(page.Turns) != 2 {
		t.Fatal("newer reader did not finish independently", err)
	}
	once.Do(func() { close(release) })
	select {
	case err := <-done:
		finished = true
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("old reader did not finish")
	}
	if page, err := store.readHistory(chat); err != nil || len(page.Turns) != 2 || indexes.Load() != 2 || reads.Load() != 3 {
		t.Fatal("older successful append read replaced the newer cache", err)
	}
}

func TestNativeHistoryCacheClearedInflightReadDoesNotRepublish(t *testing.T) {
	for _, forget := range []bool{false, true} {
		t.Run(fmt.Sprint(forget), func(t *testing.T) {
			t.Parallel()
			store := testStore(t)
			indexes, reads := countNativeHistoryReads(store)
			path := filepath.Join(t.TempDir(), "native.jsonl")
			appendNativeTurns(t, path, 0, 1, 0)
			started, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			store.historyCache.readTurn = func(backend chatmodel.Backend, path string, input io.ReaderAt, turn agent.NativeTurn) (chatmodel.Transcript, error) {
				if reads.Add(1) == 1 {
					close(started)
					<-release
				}
				return agent.ReadSessionTurnAt(backend, input, turn)
			}
			chat := chatmodel.Session{ID: "cleared", Backend: chatmodel.BackendCodex, NativeSessionPath: path}
			done := make(chan error, 1)
			finished := false
			defer func() {
				once.Do(func() { close(release) })
				if !finished {
					select {
					case <-done:
					case <-time.After(3 * time.Second):
						t.Error("cleared reader did not stop")
					}
				}
			}()
			go func() { _, err := store.readHistory(chat); done <- err }()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("read did not start")
			}
			if forget {
				store.historyCache.forget(chat.Backend, path)
			} else {
				store.historyCache.clear()
			}
			once.Do(func() { close(release) })
			select {
			case err := <-done:
				finished = true
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("read did not stop")
			}
			if len(store.historyCache.files) != 0 || store.historyCache.bytes != 0 {
				t.Fatal("late completion republished a cleared generation")
			}
			if _, err := store.readHistory(chat); err != nil || indexes.Load() != 2 || reads.Load() != 2 {
				t.Fatal("read after clear did not rebuild independently", err)
			}
		})
	}
}

func appendHistoryTestBytes(t *testing.T, path string, data []byte) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.Write(data)
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
}

func TestNativeHistoryCacheChangingSourceDoesNotReturnPartialHistory(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	path := filepath.Join(t.TempDir(), "native.jsonl")
	appendNativeTurns(t, path, 0, 1, 0)
	var reads int
	store.historyCache.readTurn = func(backend chatmodel.Backend, path string, input io.ReaderAt, turn agent.NativeTurn) (chatmodel.Transcript, error) {
		transcript, decodeErr := agent.ReadSessionTurnAt(backend, input, turn)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		before, after := fmt.Sprintf("answer-%03d", reads), fmt.Sprintf("answer-%03d", reads+1)
		if err := os.WriteFile(path, bytes.ReplaceAll(data, []byte(before), []byte(after)), 0600); err != nil {
			t.Fatal(err)
		}
		reads++
		stamp := time.Unix(1700000000+int64(reads), 0)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		return transcript, decodeErr
	}
	page, err := store.readHistory(chatmodel.Session{ID: "unstable", Backend: chatmodel.BackendCodex, NativeSessionPath: path})
	if !errors.Is(err, errHistoryChanged) || reads != 3 || len(page.Turns) != 0 || len(page.Transcript.Parts) != 0 {
		t.Fatalf("unstable source returned stale or partial content: turns=%d reads=%d error=%v", len(page.Turns), reads, err)
	}
	if len(store.historyCache.files) != 0 || store.historyCache.bytes != 0 {
		t.Fatal("unstable source retained stale cached content")
	}
}
