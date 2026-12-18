package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestSessionIndexPreservesProviderSnapshotsAndDetectsReplacement(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	if err := os.WriteFile(path, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(100, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	snapshot := []LocalSession{{ID: "native-session", Path: path, Directory: dir, Title: "First", UpdatedAt: 100}}
	var failure error
	source := SessionListerFunc(func(context.Context, ListSessionsOptions) ([]LocalSession, error) { return snapshot, failure })
	sources := map[chatmodel.Backend]SessionLister{chatmodel.BackendCodex: source}
	now := time.Unix(1000, 0)
	index := LocalSessionIndex{now: func() time.Time { return now }}
	first, err := index.Discover(ctx, sources)
	if err != nil || len(first) != 1 {
		t.Fatalf("initial snapshot: %+v %v", first, err)
	}
	snapshot[0].Title = "Renamed"
	renamed, err := index.Discover(ctx, sources)
	if err != nil || renamed[0].Title != "Renamed" || renamed[0].Generation != first[0].Generation {
		t.Fatalf("title-only refresh: %+v %v", renamed, err)
	}
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	replaced, err := index.Discover(ctx, sources)
	if err != nil || replaced[0].Generation == first[0].Generation {
		t.Fatalf("replacement was not detected: %+v %v", replaced, err)
	}
	failure = errors.New("temporary provider failure")
	retained, err := index.Discover(ctx, sources)
	if err != nil || len(retained) != 1 || retained[0].Generation != replaced[0].Generation {
		t.Fatalf("failed provider withdrew sessions: %+v %v", retained, err)
	}
	if failing := index.Failing(); len(failing) != 1 || failing[0] != chatmodel.BackendCodex {
		t.Fatalf("failure was not reported: %+v", failing)
	}
	now = now.Add(localSessionRetryInterval)
	failure, snapshot = nil, nil
	empty, err := index.Discover(ctx, sources)
	if err != nil || len(empty) != 0 {
		t.Fatalf("successful deletion was not reflected: %+v %v", empty, err)
	}
}

func TestSessionIndexBoundsFailedAndDisabledProviders(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	calls := 0
	var failure error
	var requested ListSessionsOptions
	source := SessionListerFunc(func(_ context.Context, options ListSessionsOptions) ([]LocalSession, error) {
		calls++
		requested = options
		return []LocalSession{{ID: "native-session", Directory: dir, UpdatedAt: 100, TitleAuthoritative: true}}, failure
	})
	sources := map[chatmodel.Backend]SessionLister{chatmodel.BackendCodex: source}
	now := time.Unix(1000, 0)
	index := LocalSessionIndex{now: func() time.Time { return now }}
	sessions, err := index.Discover(ctx, sources)
	if err != nil || len(sessions) != 1 || sessions[0].Title != "Codex" || sessions[0].TitleAuthoritative {
		t.Fatalf("untitled session was not listed under a provisional provider label: %+v %v", sessions, err)
	}
	if requested.Limit != localSessionDiscoveryLimit || !requested.IncludeUntitled {
		t.Fatalf("discovery was not bounded: %+v", requested)
	}
	failure = errors.New("provider unavailable")
	for range 3 {
		if sessions, err = index.Discover(ctx, sources); err != nil || len(sessions) != 1 {
			t.Fatalf("recent snapshot was withdrawn: %+v %v", sessions, err)
		}
	}
	if calls != 2 {
		t.Fatalf("failing provider was retried on every refresh: %d calls", calls)
	}
	now = now.Add(localSessionStaleAfter)
	if sessions, err = index.Discover(ctx, sources); err != nil || len(sessions) != 0 || calls != 3 {
		t.Fatalf("stale snapshot outlived its bound: %+v %v calls=%d", sessions, err, calls)
	}
	failure = nil
	now = now.Add(localSessionRetryInterval)
	if sessions, err = index.Discover(ctx, sources); err != nil || len(sessions) != 1 || len(index.Failing()) != 0 {
		t.Fatalf("provider did not recover: %+v %v", sessions, err)
	}
	if sessions, err = index.Discover(ctx, nil); err != nil || len(sessions) != 0 {
		t.Fatalf("disabled provider kept its snapshot: %+v %v", sessions, err)
	}
}

func TestSessionIndexDSHGenerationArchivesAndResetBackend(t *testing.T) {
	directory := t.TempDir()
	generation := "effective-home-one"
	var failure error
	sources := map[chatmodel.Backend]SessionLister{
		chatmodel.BackendDSH: SessionListerFunc(func(context.Context, ListSessionsOptions) ([]LocalSession, error) {
			return []LocalSession{
				{ID: "native-session", Directory: directory, UpdatedAt: 100, Generation: generation},
				{ID: "native-archive", Directory: directory, Archived: true, Generation: generation},
			}, failure
		}),
		chatmodel.BackendCodex: SessionListerFunc(func(context.Context, ListSessionsOptions) ([]LocalSession, error) {
			return []LocalSession{{ID: "codex-session", Directory: directory, UpdatedAt: 10}}, nil
		}),
	}
	var index LocalSessionIndex
	first, err := index.Discover(t.Context(), sources)
	if err != nil || len(first) != 2 || first[0].Generation != generation || len(index.Snapshot()) != 3 {
		t.Fatalf("DSH catalogue or archives were lost: %+v %v", first, err)
	}
	generation = "effective-home-two"
	second, err := index.Discover(t.Context(), sources)
	if err != nil || second[0].Generation != generation || second[0].Generation == first[0].Generation {
		t.Fatalf("DSH provider generation was overwritten: %+v %v", second, err)
	}
	failure = errors.New("DSH source unavailable")
	if _, err := index.Discover(t.Context(), sources); err != nil || len(index.Failing()) != 1 || index.Failing()[0] != chatmodel.BackendDSH {
		t.Fatalf("DSH discovery failure was not reported: %v %v", index.Failing(), err)
	}
	index.ResetBackend(chatmodel.BackendDSH)
	if len(index.Snapshot()) != 1 || !index.ListingSucceeded(chatmodel.BackendCodex) || index.ListingSucceeded(chatmodel.BackendDSH) || len(index.files) != 1 {
		t.Fatalf("source reset affected unrelated provider or retained DSH files: %+v %+v", index.Snapshot(), index.files)
	}
}

func TestSessionIndexDSHOpaqueIDsDoNotRelaxOtherProviders(t *testing.T) {
	directory := t.TempDir()
	rows := []LocalSession{
		{ID: "session:/opaque", Directory: directory, Generation: "native-generation"},
		{ID: "bad\x00id", Directory: directory},
	}
	source := SessionListerFunc(func(context.Context, ListSessionsOptions) ([]LocalSession, error) { return rows, nil })
	var index LocalSessionIndex
	sessions, err := index.Discover(t.Context(), map[chatmodel.Backend]SessionLister{chatmodel.BackendDSH: source, chatmodel.BackendCodex: source, chatmodel.BackendClaude: source})
	if err != nil || len(sessions) != 1 || sessions[0].Backend != chatmodel.BackendDSH || sessions[0].ID != "session:/opaque" || sessions[0].Generation != "native-generation" {
		t.Fatalf("DSH opaque ID was dropped or another provider was relaxed: %+v %v", sessions, err)
	}
}

func TestSessionIndexKeepsMigrationMetadataOutOfDiscovery(t *testing.T) {
	directory := t.TempDir()
	source := SessionListerFunc(func(context.Context, ListSessionsOptions) ([]LocalSession, error) {
		return []LocalSession{
			{ID: "current", Directory: directory},
			{ID: "old", Directory: directory, RequiresMigration: true},
			{ID: "old-archive", Directory: directory, RequiresMigration: true, Archived: true},
		}, nil
	})
	var index LocalSessionIndex
	rows, err := index.Discover(t.Context(), map[chatmodel.Backend]SessionLister{chatmodel.BackendDSH: source})
	if err != nil || len(rows) != 1 || rows[0].ID != "current" || len(index.Snapshot()) != 3 || len(index.Failing()) != 0 {
		t.Fatalf("旧格式进入可用列表或归档真值丢失: rows=%+v err=%v", rows, err)
	}
}

func TestSessionIndexArchiveObservationHasIndependentStaleBound(t *testing.T) {
	now := time.Unix(1000, 0)
	index := LocalSessionIndex{now: func() time.Time { return now }}
	directory := t.TempDir()
	failure := false
	sources := map[chatmodel.Backend]SessionLister{chatmodel.BackendDSH: SessionListerFunc(func(context.Context, ListSessionsOptions) ([]LocalSession, error) {
		if failure {
			return nil, errors.New("unrelated directory failure")
		}
		return []LocalSession{{ID: "native", Directory: directory}}, nil
	})}
	if _, err := index.Discover(t.Context(), sources); err != nil {
		t.Fatal(err)
	}
	failure = true
	if _, err := index.Discover(t.Context(), sources); err != nil {
		t.Fatal(err)
	}
	now = now.Add(localSessionStaleAfter)
	index.ObserveArchive(LocalSession{ID: "native", Directory: directory, Backend: chatmodel.BackendDSH, Archived: true})
	if _, err := index.Discover(t.Context(), sources); err != nil || len(index.Snapshot()) != 1 || !index.Snapshot()[0].Archived || len(index.Failing()) != 1 {
		t.Fatalf("新确认归档被旧故障时间撤回: rows=%+v err=%v", index.Snapshot(), err)
	}
	now = now.Add(localSessionStaleAfter)
	if _, err := index.Discover(t.Context(), sources); err != nil || len(index.Snapshot()) != 0 {
		t.Fatalf("归档观察无限保留: rows=%+v err=%v", index.Snapshot(), err)
	}
	failure = false
	index.RetryNow()
	if _, err := index.Discover(t.Context(), sources); err != nil || len(index.Snapshot()) != 1 || index.Snapshot()[0].Archived {
		t.Fatalf("完整原生列表未替代归档观察: rows=%+v err=%v", index.Snapshot(), err)
	}
}

func TestSessionIndexCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var index LocalSessionIndex
	_, err := index.Discover(ctx, map[chatmodel.Backend]SessionLister{chatmodel.BackendClaude: SessionListerFunc(func(ctx context.Context, _ ListSessionsOptions) ([]LocalSession, error) { return nil, ctx.Err() })})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
}
