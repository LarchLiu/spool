package workspace

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"spool/internal/library"
)

type libraryStorageLockResult struct {
	acquired bool
	err      error
}

func startLibraryStorageLock(t *testing.T, store *Store, ctx context.Context) <-chan libraryStorageLockResult {
	t.Helper()
	done := make(chan libraryStorageLockResult, 1)
	go func() {
		unlock, err := store.lockLibraryStorageContext(ctx)
		if unlock != nil {
			unlock()
		}
		done <- libraryStorageLockResult{acquired: unlock != nil, err: err}
		close(done)
	}()
	t.Cleanup(func() {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("library lock waiter did not exit")
		}
	})
	return done
}

func awaitLibraryStorageLock(t *testing.T, done <-chan libraryStorageLockResult, want error) {
	t.Helper()
	select {
	case result := <-done:
		if !errors.Is(result.err, want) || result.acquired != (want == nil) {
			t.Fatalf("library lock result = %+v, want error %v", result, want)
		}
	case <-time.After(time.Second):
		t.Fatal("library lock did not return promptly")
	}
}

func assertLibraryStorageMutexAvailable(t *testing.T, store *Store) {
	t.Helper()
	if !store.libraryMu.TryLock() {
		t.Fatal("library mutex was left locked")
	}
	store.libraryMu.Unlock()
}

func assertLibraryStorageLockAvailable(t *testing.T, store *Store) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	unlock, err := store.lockLibraryStorageContext(ctx)
	if err != nil {
		t.Fatal("library lock was left held", err)
	}
	unlock()
}

func TestLibraryStorageContextAlreadyCanceled(t *testing.T) {
	t.Parallel()
	for _, expired := range []bool{false, true} {
		t.Run(fmt.Sprintf("expired=%t", expired), func(t *testing.T) {
			store := &Store{root: t.TempDir()}
			ctx, cancel := context.WithCancel(t.Context())
			want := context.Canceled
			if expired {
				cancel()
				ctx, cancel = context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
				want = context.DeadlineExceeded
			} else {
				cancel()
			}
			defer cancel()
			unlock, err := store.lockLibraryStorageContext(ctx)
			if unlock != nil || !errors.Is(err, want) {
				t.Fatal("canceled context acquired library storage", err)
			}
			if _, err := os.Stat(filepath.Join(store.root, ".library.lock")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("canceled context created a lock file", err)
			}
			assertLibraryStorageMutexAvailable(t, store)
			assertLibraryStorageLockAvailable(t, store)
		})
	}
}

func TestLibraryStorageContextCancelWait(t *testing.T) {
	t.Parallel()
	for _, lock := range []string{"mutex", "file"} {
		for _, expired := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/expired=%t", lock, expired), func(t *testing.T) {
				store := &Store{root: t.TempDir()}
				var release func()
				if lock == "mutex" {
					unlock, err := store.lockLibraryStorage()
					if err != nil {
						t.Fatal(err)
					}
					release = unlock
				} else {
					guard, err := os.OpenFile(filepath.Join(store.root, ".library.lock"), os.O_CREATE|os.O_RDWR, 0600)
					if err != nil {
						t.Fatal(err)
					}
					defer guard.Close()
					if err := lockDatabaseLayout(guard); err != nil {
						t.Fatal(err)
					}
					release = func() { guard.Close() }
				}
				var once sync.Once
				defer once.Do(release)
				ctx, cancel := context.WithCancel(t.Context())
				want := context.Canceled
				if expired {
					cancel()
					ctx, cancel = context.WithTimeout(t.Context(), 75*time.Millisecond)
					want = context.DeadlineExceeded
				}
				defer cancel()
				done := startLibraryStorageLock(t, store, ctx)
				select {
				case result := <-done:
					t.Fatalf("library lock did not wait for %s: %+v", lock, result)
				case <-time.After(25 * time.Millisecond):
				}
				if !expired {
					cancel()
				}
				awaitLibraryStorageLock(t, done, want)
				if lock == "file" {
					assertLibraryStorageMutexAvailable(t, store)
				}
				once.Do(release)
				assertLibraryStorageLockAvailable(t, store)
				// 普通存储仍共用两层锁，取消等待后可正常取得锁，不会留下后台加锁者。
				unlock, err := store.lockLibraryStorage()
				if err != nil {
					t.Fatal(err)
				}
				unlock()
			})
		}
	}
}

func TestLibraryStorageContextWaitThenAcquire(t *testing.T) {
	t.Parallel()
	for _, lock := range []string{"mutex", "file"} {
		t.Run(lock, func(t *testing.T) {
			store := &Store{root: t.TempDir()}
			var release func()
			if lock == "mutex" {
				store.libraryMu.Lock()
				release = store.libraryMu.Unlock
			} else {
				guard, err := os.OpenFile(filepath.Join(store.root, ".library.lock"), os.O_CREATE|os.O_RDWR, 0600)
				if err != nil {
					t.Fatal(err)
				}
				defer guard.Close()
				if err := lockDatabaseLayout(guard); err != nil {
					t.Fatal(err)
				}
				release = func() { guard.Close() }
			}
			var once sync.Once
			defer once.Do(release)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			done := startLibraryStorageLock(t, store, ctx)
			select {
			case result := <-done:
				t.Fatal("library lock acquired before release", result)
			case <-time.After(25 * time.Millisecond):
			}
			once.Do(release)
			awaitLibraryStorageLock(t, done, nil)
			assertLibraryStorageLockAvailable(t, store)
		})
	}
}

func TestDatabaseLayoutContextCanceledWaitDoesNotRetainLock(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), ".layout.lock")
	guard, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Close()
	if err := lockDatabaseLayout(guard); err != nil {
		t.Fatal(err)
	}
	waiter, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer waiter.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := lockDatabaseLayoutContext(ctx, waiter); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("file lock wait did not expire", err)
	}
	guard.Close()
	// 保持已取消等待者的文件打开；另一描述符仍能取得锁，证明失败调用没有持锁。
	probe, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	probeCtx, probeCancel := context.WithTimeout(t.Context(), time.Second)
	defer probeCancel()
	if err := lockDatabaseLayoutContext(probeCtx, probe); err != nil {
		t.Fatal("canceled file lock waiter retained the lock", err)
	}
}

func TestLibraryStorageContextFailureReleasesLocks(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"root", "lock-file", "recovery"} {
		t.Run(failure, func(t *testing.T) {
			store := &Store{root: t.TempDir()}
			switch failure {
			case "root":
				store.root = filepath.Join(store.root, "missing")
			case "lock-file":
				if err := os.Mkdir(filepath.Join(store.root, ".library.lock"), 0700); err != nil {
					t.Fatal(err)
				}
			case "recovery":
				if err := os.Mkdir(filepath.Join(store.root, librarySkillTransactionDir), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(store.root, librarySkillTransactionDir, "state.json"), []byte("invalid"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			unlock, err := store.lockLibraryStorageContext(t.Context())
			if unlock != nil || err == nil {
				t.Fatal("invalid storage accepted", err)
			}
			assertLibraryStorageMutexAvailable(t, store)
			if failure == "recovery" {
				guard, err := os.OpenFile(filepath.Join(store.root, ".library.lock"), os.O_RDWR, 0600)
				if err != nil {
					t.Fatal(err)
				}
				defer guard.Close()
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				if err := lockDatabaseLayoutContext(ctx, guard); err != nil {
					t.Fatal("recovery failure retained the file lock", err)
				}
			}
		})
	}
}

func TestLibraryStorageContextSkillRecovery(t *testing.T) {
	t.Parallel()
	for _, commit := range []bool{false, true} {
		t.Run(fmt.Sprintf("commit=%t", commit), func(t *testing.T) {
			store := testStore(t)
			item, err := store.SaveLibraryItem(diskSkillEntry("context-recovery", "original"))
			if err != nil {
				t.Fatal(err)
			}
			next := diskSkillEntry("context-recovered", "replacement")
			next.ID = item.ID
			next, err = library.NormalizeEntry(next)
			if err != nil {
				t.Fatal(err)
			}
			func() {
				unlock, err := store.lockLibraryStorage()
				if err != nil {
					t.Fatal(err)
				}
				defer unlock()
				oldBody, err := encodeStoredLibraryItem(item)
				if err != nil {
					t.Fatal(err)
				}
				var old storedLibraryItem
				if err := json.Unmarshal(oldBody, &old); err != nil {
					t.Fatal(err)
				}
				body, err := encodeStoredLibraryItem(next)
				if err != nil {
					t.Fatal(err)
				}
				if err := store.prepareLibrarySkillTransaction(&old, &next, body); err != nil {
					t.Fatal(err)
				}
				if commit {
					if _, err := store.db.Exec(`UPDATE library_items SET name=?,description=?,enabled=?,revision=?,body=? WHERE id=?`, next.Name, next.Description, next.Enabled, next.Revision, string(body), next.ID); err != nil {
						t.Fatal(err)
					}
				}
			}()
			// 占用唯一 SQL 连接；取消恢复必须及时返回，且不修改公开文件或清理日志。
			conn, err := store.db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			done := startLibraryStorageLock(t, store, ctx)
			awaitLibraryStorageLock(t, done, context.DeadlineExceeded)
			assertLibraryStorageMutexAvailable(t, store)
			if _, err := os.Stat(filepath.Join(store.root, librarySkillTransactionDir)); err != nil {
				t.Fatal("canceled recovery removed the journal", err)
			}
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
			unlock, err := store.lockLibraryStorageContext(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			func() {
				defer unlock()
				if _, err := os.Stat(filepath.Join(store.root, librarySkillTransactionDir)); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("context lock did not finish Skill recovery", err)
				}
			}()
			want := item
			if commit {
				want = next
			}
			assertDiskSkill(t, store, want)
		})
	}
}

func TestLibraryStorageContextCrossProcessCancel(t *testing.T) {
	t.Parallel()
	store := &Store{root: t.TempDir()}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	processCtx, processCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer processCancel()
	cmd := exec.CommandContext(processCtx, executable, "-test.run=^TestLibraryStorageLockProcessHelper$")
	cmd.Env = append(os.Environ(), "SPOOL_TEST_LIBRARY_LOCK="+filepath.Join(store.root, ".library.lock"))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			stdin.Close()
			if err := cmd.Wait(); err != nil {
				t.Errorf("lock helper: %v\n%s", err, stderr.String())
			}
		})
	}
	t.Cleanup(release)
	ready := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		ready <- scanner.Scan() && scanner.Text() == "locked"
	}()
	select {
	case locked := <-ready:
		if !locked {
			t.Fatal("lock helper exited without acquiring the file lock")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("lock helper did not start")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	done := startLibraryStorageLock(t, store, ctx)
	awaitLibraryStorageLock(t, done, context.DeadlineExceeded)
	assertLibraryStorageMutexAvailable(t, store)
	release()
	assertLibraryStorageLockAvailable(t, store)
}

func TestLibraryStorageLockProcessHelper(t *testing.T) {
	t.Parallel()
	path := os.Getenv("SPOOL_TEST_LIBRARY_LOCK")
	if path == "" {
		return
	}
	guard, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Close()
	if err := lockDatabaseLayout(guard); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintln(os.Stdout, "locked"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatal(err)
	}
}
