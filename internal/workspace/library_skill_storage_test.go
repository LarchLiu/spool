package workspace

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"spool/internal/library"
)

func diskSkillEntry(name, text string) library.Entry {
	return library.Entry{Kind: library.KindSkill, Name: "显示名称", Enabled: true, Skill: &library.Skill{Files: []library.File{
		{Path: "SKILL.md", Content: []byte(fmt.Sprintf("---\nname: %s\ndescription: Disk skill\n---\n%s\n", name, text))},
		{Path: "scripts/check.sh", Content: []byte("#!/bin/sh\nexit 0\n"), Executable: true},
		{Path: "references/café.txt", Content: []byte("private-reference")},
	}}}
}

func assertDiskSkill(t *testing.T, store *Store, entry library.Entry) {
	t.Helper()
	directory := filepath.Join(store.Root(), "skills", entry.Skill.Name)
	for _, file := range entry.Skill.Files {
		body, err := os.ReadFile(filepath.Join(directory, filepath.FromSlash(file.Path)))
		if err != nil || !bytes.Equal(body, file.Content) {
			t.Fatalf("标准 Skill 目录未保留 %s：%v", file.Path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(store.Root(), librarySkillTransactionDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("保存后仍保留临时文件事务：%v", err)
	}
	var body string
	if err := store.db.QueryRow(`SELECT body FROM library_items WHERE id=?`, entry.ID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	var stored storedLibraryItem
	if err := json.Unmarshal([]byte(body), &stored); err != nil || stored.Skill == nil || len(stored.Skill.Files) != len(entry.Skill.Files) {
		t.Fatal("数据库未保存完整文件清单", err)
	}
	for _, forbidden := range []string{"\"content\"", "private-reference", "#!/bin/sh", "cHJpdmF0ZS1yZWZlcmVuY2U="} {
		if strings.Contains(body, forbidden) {
			t.Fatal("数据库保存了 Skill 正文", forbidden)
		}
	}
	got, err := store.LibraryItem(entry.ID)
	if err != nil || !reflect.DeepEqual(got, entry) {
		t.Fatalf("磁盘内容未恢复为公开 Entry：%v", err)
	}
}

func TestLibrarySkillDiskStandardLayoutUpdateRenameAndDelete(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	item, err := store.SaveLibraryItem(diskSkillEntry("disk-skill", "private-markdown"))
	if err != nil {
		t.Fatal(err)
	}
	assertDiskSkill(t, store, item)
	if entries, err := os.ReadDir(filepath.Join(store.Root(), "skills")); err != nil || len(entries) != 1 || entries[0].Name() != "disk-skill" {
		t.Fatal("目录包含 ID 或 revision 层级", entries, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(store.Root(), "skills", "disk-skill", "scripts", "check.sh"))
		if err != nil || info.Mode().Perm() != 0700 {
			t.Fatal("可执行资源权限未保留", err)
		}
	}
	old, err := store.LibraryItem(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	item.Skill.Files[0].Content = bytes.ReplaceAll(item.Skill.Files[0].Content, []byte("private-markdown"), []byte("edited-markdown"))
	item, err = store.SaveLibraryItem(item)
	if err != nil || item.Revision == old.Revision || item.ID != old.ID {
		t.Fatal("正文编辑未保持 ID 或推进内容版本", err)
	}
	assertDiskSkill(t, store, item)
	if !bytes.Contains(old.Skill.Files[0].Content, []byte("private-markdown")) {
		t.Fatal("更新修改了之前已读取的运行快照")
	}
	next := diskSkillEntry("renamed-skill", "new-body")
	next.ID = item.ID
	item, err = store.SaveLibraryItem(next)
	if err != nil {
		t.Fatal(err)
	}
	assertDiskSkill(t, store, item)
	if _, err := os.Stat(filepath.Join(store.Root(), "skills", "disk-skill")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("重命名未清理旧原生命令目录", err)
	}
	if err := store.DeleteLibraryItem(item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(store.Root(), "skills", "renamed-skill")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("删除没有清理所属 Skill 目录", err)
	}
}

func TestLibrarySkillDiskRejectsDuplicateNameAndUnknownDirectory(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	item, err := store.SaveLibraryItem(diskSkillEntry("same-name", "original"))
	if err != nil {
		t.Fatal(err)
	}
	duplicate := diskSkillEntry("same-name", "replacement")
	if _, err := store.SaveLibraryItem(duplicate); err == nil || !strings.Contains(err.Error(), "name") {
		t.Fatal("同名 Skill 静默覆盖", err)
	}
	item.Enabled = false
	if item, err = store.SaveLibraryItem(item); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveLibraryItem(duplicate); err == nil {
		t.Fatal("停用条目失去了目录所有权")
	}
	assertDiskSkill(t, store, item)
	unknown := filepath.Join(store.Root(), "skills", "unknown-skill")
	if err := os.Mkdir(unknown, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveLibraryItem(diskSkillEntry("unknown-skill", "bad")); err == nil {
		t.Fatal("未知目录被覆盖")
	}
	if _, err := os.Stat(unknown); err != nil {
		t.Fatal("失败保存删除了未知目录", err)
	}
}

func TestLibrarySkillDiskSQLFailureRestoresFiles(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	item, err := store.SaveLibraryItem(diskSkillEntry("rollback-skill", "original"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`CREATE TRIGGER reject_library_update BEFORE UPDATE ON library_items BEGIN SELECT RAISE(ABORT,'fixture update failure'); END`); err != nil {
		t.Fatal(err)
	}
	next := diskSkillEntry("different-name", "replacement")
	next.ID = item.ID
	if _, err := store.SaveLibraryItem(next); err == nil || !strings.Contains(err.Error(), "fixture update failure") {
		t.Fatal("未触发索引保存失败", err)
	}
	assertDiskSkill(t, store, item)
	if _, err := os.Stat(filepath.Join(store.Root(), "skills", "different-name")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("回滚遗留新 Skill 目录", err)
	}
	if _, err := store.db.Exec(`CREATE TRIGGER reject_library_delete BEFORE DELETE ON library_items BEGIN SELECT RAISE(ABORT,'fixture delete failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteLibraryItem(item.ID); err == nil {
		t.Fatal("未触发删除索引失败")
	}
	assertDiskSkill(t, store, item)
}

func TestLibrarySkillDiskInterruptedPublicationRecovery(t *testing.T) {
	t.Parallel()
	for _, commit := range []bool{false, true} {
		t.Run(fmt.Sprintf("commit=%t", commit), func(t *testing.T) {
			store := testStore(t)
			item, err := store.SaveLibraryItem(diskSkillEntry("recover-skill", "original"))
			if err != nil {
				t.Fatal(err)
			}
			unlock, err := store.lockLibraryStorage()
			if err != nil {
				t.Fatal(err)
			}
			var old storedLibraryItem
			oldBody, _ := encodeStoredLibraryItem(item)
			if err := json.Unmarshal(oldBody, &old); err != nil {
				t.Fatal(err)
			}
			next := diskSkillEntry("recovered-name", "replacement")
			next.ID = item.ID
			next, err = library.NormalizeEntry(next)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := encodeStoredLibraryItem(next)
			if err := store.prepareLibrarySkillTransaction(&old, &next, body); err != nil {
				t.Fatal(err)
			}
			if commit {
				if _, err := store.db.Exec(`UPDATE library_items SET name=?,description=?,enabled=?,revision=?,body=? WHERE id=?`, next.Name, next.Description, next.Enabled, next.Revision, string(body), next.ID); err != nil {
					t.Fatal(err)
				}
			}
			// 模拟发布后、清理前退出；下一次打开/读取按索引恢复，而非猜测新旧正文。
			unlock()
			root := store.Root()
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := OpenStore(root)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			want := item
			if commit {
				want = next
			}
			got, err := reopened.LibraryItem(item.ID)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatal("中断发布没有按索引恢复", err)
			}
			assertDiskSkill(t, reopened, want)
		})
	}
}

func TestLibrarySkillDiskInterruptedCleanupKeepsRecovery(t *testing.T) {
	t.Parallel()
	for _, commit := range []bool{false, true} {
		t.Run(fmt.Sprintf("commit=%t", commit), func(t *testing.T) {
			store := testStore(t)
			item, err := store.SaveLibraryItem(diskSkillEntry("cleanup-skill", "original"))
			if err != nil {
				t.Fatal(err)
			}
			unlock, err := store.lockLibraryStorage()
			if err != nil {
				t.Fatal(err)
			}
			var old storedLibraryItem
			oldBody, _ := encodeStoredLibraryItem(item)
			if err := json.Unmarshal(oldBody, &old); err != nil {
				t.Fatal(err)
			}
			next := diskSkillEntry("cleanup-skill", "replacement")
			next.ID = item.ID
			next, err = library.NormalizeEntry(next)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := encodeStoredLibraryItem(next)
			if err := store.prepareLibrarySkillTransaction(&old, &next, body); err != nil {
				t.Fatal(err)
			}
			transaction := filepath.Join(store.Root(), librarySkillTransactionDir)
			removed := "previous"
			if commit {
				if _, err := store.db.Exec(`UPDATE library_items SET revision=?,body=? WHERE id=?`, next.Revision, string(body), item.ID); err != nil {
					t.Fatal(err)
				}
			} else {
				// 回滚先移出新公开目录；模拟 discard 已被部分清理时退出。
				if err := os.Rename(filepath.Join(store.Root(), "skills", item.Skill.Name), filepath.Join(transaction, "discard")); err != nil {
					t.Fatal(err)
				}
				removed = "discard"
			}
			if err := os.Remove(filepath.Join(transaction, removed, "SKILL.md")); err != nil {
				t.Fatal(err)
			}
			unlock()
			got, err := store.LibraryItem(item.ID)
			want := item
			if commit {
				want = next
			}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatal("部分清理导致后续恢复永久失败", err)
			}
			assertDiskSkill(t, store, want)
		})
	}
}

func TestLibrarySkillDiskFailedInsertRestoresEmptyState(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	if _, err := store.db.Exec(`CREATE TRIGGER reject_library_insert BEFORE INSERT ON library_items BEGIN SELECT RAISE(ABORT,'fixture insert failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveLibraryItem(diskSkillEntry("failed-insert", "replacement")); err == nil {
		t.Fatal("未触发新建索引失败")
	}
	if items, err := store.LibraryItems(); err != nil || len(items) != 0 {
		t.Fatal("失败新建留下索引", err)
	}
	if _, err := os.Stat(filepath.Join(store.Root(), "skills", "failed-insert")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("失败新建留下公开目录", err)
	}
	if _, err := os.Stat(filepath.Join(store.Root(), librarySkillTransactionDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("失败新建留下文件事务", err)
	}
}

func TestLibrarySkillDiskMissingTamperedAndLinkedFilesFailClosed(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"missing", "tampered", "extra", "symlink-file", "symlink-root"} {
		t.Run(change, func(t *testing.T) {
			if strings.HasPrefix(change, "symlink") && runtime.GOOS == "windows" {
				t.Skip("Windows 符号链接需要额外权限")
			}
			store := testStore(t)
			item, err := store.SaveLibraryItem(diskSkillEntry("unsafe-skill", "original"))
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(store.Root(), "skills", item.Skill.Name)
			path := filepath.Join(dir, "SKILL.md")
			switch change {
			case "missing":
				err = os.Remove(path)
			case "tampered":
				err = os.WriteFile(path, []byte("---\nname: unsafe-skill\ndescription: Disk skill\n---\ntampered\n"), 0600)
			case "extra":
				err = os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("unexpected"), 0600)
			case "symlink-file":
				outside := filepath.Join(t.TempDir(), "SKILL.md")
				if err := os.WriteFile(outside, item.Skill.Files[0].Content, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				err = os.Symlink(outside, path)
			case "symlink-root":
				outside := filepath.Join(t.TempDir(), "saved")
				if err := os.Rename(dir, outside); err != nil {
					t.Fatal(err)
				}
				err = os.Symlink(outside, dir)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.LibraryItem(item.ID); err == nil || !strings.Contains(err.Error(), "Library Skill") {
				t.Fatal("损坏或链接文件被静默加载", err)
			}
		})
	}
}

func TestLibrarySkillDiskMixedCaseParentDirectories(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	entry := diskSkillEntry("case-skill", "original")
	entry.Skill.Files = append(entry.Skill.Files,
		library.File{Path: "References/a.txt", Content: []byte("upper-parent")},
		library.File{Path: "references/b.txt", Content: []byte("lower-parent")})
	item, err := store.SaveLibraryItem(entry)
	if err != nil {
		t.Fatal("合法清单在大小写不敏感文件系统上无法保存", err)
	}
	assertDiskSkill(t, store, item)
}

func TestLibrarySkillDiskMaximumFilesWithNestedDirectories(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	entry := diskSkillEntry("nested-skill", "original")
	entry.Skill.Files = entry.Skill.Files[:1]
	for i := 1; i < library.MaxSkillFiles; i++ {
		entry.Skill.Files = append(entry.Skill.Files, library.File{Path: fmt.Sprintf("d%03d/a/b/c/d/resource.txt", i), Content: []byte("small")})
	}
	if _, err := library.NormalizeEntry(entry); err != nil {
		t.Fatal("测试清单不是合法 Skill", err)
	}
	item, err := store.SaveLibraryItem(entry)
	if err != nil {
		t.Fatal("合法清单因隐式目录数量无法保存", err)
	}
	assertDiskSkill(t, store, item)
}

func TestLibrarySkillDiskConcurrentStoresReadWriteDelete(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	item, err := store.SaveLibraryItem(diskSkillEntry("concurrent-skill", "original"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := OpenStore(store.Root())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	var wg sync.WaitGroup
	errorsCh := make(chan error, 3)
	for _, reader := range []*Store{store, second} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				got, err := reader.LibraryItem(item.ID)
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				if err != nil {
					errorsCh <- err
					return
				}
				normalized, err := library.NormalizeEntry(got)
				if err != nil || normalized.Revision != got.Revision {
					errorsCh <- fmt.Errorf("读取混合版本：%v", err)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 12; i++ {
			next := diskSkillEntry("concurrent-skill", fmt.Sprintf("version-%d", i))
			next.ID = item.ID
			if _, err := second.SaveLibraryItem(next); err != nil {
				errorsCh <- err
				return
			}
		}
		if err := second.DeleteLibraryItem(item.ID); err != nil {
			errorsCh <- err
		}
	}()
	wg.Wait()
	close(errorsCh)
	for err := range errorsCh {
		t.Error(err)
	}
	if _, err := store.LibraryItem(item.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("并发删除后仍有索引", err)
	}
}
