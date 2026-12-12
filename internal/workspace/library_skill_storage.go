package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/text/unicode/norm"

	"spool/internal/library"
)

// 私有数据库索引，不属于公开 Entry/API，也不包含 Skill 文件正文。
type storedLibraryItem struct {
	library.Summary
	MCP   *library.MCPConfig  `json:"mcp,omitempty"`
	Skill *storedLibrarySkill `json:"skill,omitempty"`
}

type storedLibrarySkill struct {
	Name            string                   `json:"name"`
	Description     string                   `json:"description"`
	Files           []storedLibrarySkillFile `json:"files"`
	UserInvocable   bool                     `json:"user_invocable"`
	SerializedBytes int64                    `json:"serialized_bytes"`
	RawBytes        int64                    `json:"raw_bytes"`
}

type storedLibrarySkillFile struct {
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	Executable bool   `json:"executable,omitempty"`
}

var errLibrarySkillStorage = errors.New("Library Skill 文件缺失、损坏或路径不安全")

const librarySkillTransactionDir = ".library-skill-save"

// 标准 skills/<原生 name>/ 布局不含 revision。仅在更新期间使用私有事务目录，
// 保存前后仍只有一个公开 Skill 目录；日志不含正文，用于提交失败或进程中断后的恢复。
type librarySkillTransaction struct {
	ID  string             `json:"id"`
	Old *storedLibraryItem `json:"old,omitempty"`
	New *storedLibraryItem `json:"new,omitempty"`
}

func encodeStoredLibraryItem(entry library.Entry) ([]byte, error) {
	if entry.Kind != library.KindSkill {
		return json.Marshal(entry)
	}
	body, err := json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	skill := &storedLibrarySkill{
		Name: entry.Skill.Name, Description: entry.Skill.Description,
		UserInvocable: library.UserInvocable(*entry.Skill), SerializedBytes: int64(len(body)),
		RawBytes: int64(len(entry.ID) + len(entry.Name) + len(entry.Description) + len(entry.Revision) + len(entry.Skill.Name) + len(entry.Skill.Description)),
	}
	for _, file := range entry.Skill.Files {
		skill.Files = append(skill.Files, storedLibrarySkillFile{Path: file.Path, Size: int64(len(file.Content)), Executable: file.Executable})
		skill.RawBytes += int64(len(file.Path) + len(file.Content))
	}
	return json.Marshal(storedLibraryItem{Summary: entry.Summary(), Skill: skill})
}

// 所有文件读取、发布、数据库提交和清理共用跨进程锁，始终先于 SQL 事务。
func (s *Store) lockLibraryStorage() (func(), error) {
	s.libraryMu.Lock()
	return s.lockLibraryStorageLocked(context.Background(), lockDatabaseLayout)
}

// MCP 调用可取消进程内 mutex、跨进程文件锁及恢复时的数据库查询等待。
// 取得两层锁后仍先恢复再访问资源；文件恢复步骤不被取消打断，避免留下半份 Skill。
func (s *Store) lockLibraryStorageContext(ctx context.Context) (func(), error) {
	if err := waitForStorageLock(ctx, func() (bool, error) {
		return s.libraryMu.TryLock(), nil
	}); err != nil {
		return nil, err
	}
	unlock, err := s.lockLibraryStorageLocked(ctx, func(file *os.File) error {
		if err := lockDatabaseLayoutContext(ctx, file); err != nil {
			return err
		}
		return ctx.Err()
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// 调用者已持有 libraryMu；普通和可取消操作共用锁文件校验、恢复及失败清理路径。
func (s *Store) lockLibraryStorageLocked(ctx context.Context, lockFile func(*os.File) error) (func(), error) {
	base, err := os.OpenRoot(s.root)
	if err != nil {
		s.libraryMu.Unlock()
		return nil, err
	}
	defer base.Close()
	name := ".library.lock"
	if info, statErr := base.Lstat(name); statErr == nil && !info.Mode().IsRegular() {
		s.libraryMu.Unlock()
		return nil, errLibrarySkillStorage
	} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		s.libraryMu.Unlock()
		return nil, statErr
	}
	guard, err := openLibraryLock(base, name)
	if err == nil {
		actual, statErr := guard.Stat()
		current, linkErr := base.Lstat(name)
		if statErr != nil || linkErr != nil || !actual.Mode().IsRegular() || !current.Mode().IsRegular() || !os.SameFile(actual, current) {
			err = errLibrarySkillStorage
		} else {
			err = lockFile(guard)
		}
	}
	if err == nil {
		err = s.recoverLibrarySkillTransactionContext(ctx, base)
	}
	if err != nil {
		if guard != nil {
			guard.Close()
		}
		s.libraryMu.Unlock()
		return nil, err
	}
	return func() { guard.Close(); s.libraryMu.Unlock() }, nil
}

func openLibrarySkillDir(parent *os.Root, name string, create bool) (*os.Root, error) {
	if create {
		if err := parent.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errLibrarySkillStorage
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if err = checkLibrarySkillDirLink(parent, name, dir); err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

func checkLibrarySkillDirLink(parent *os.Root, name string, dir *os.Root) error {
	info, err := parent.Lstat(name)
	if err != nil {
		return err
	}
	file, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer file.Close()
	return checkLibrarySkillDir(file, info)
}

func managedLibrarySkillName(name string) bool {
	if name == "" || len(name) > 64 || strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-") || strings.Contains(name, "--") {
		return false
	}
	for _, ch := range name {
		if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
			return false
		}
	}
	return true
}

func validStoredLibrarySkill(stored *storedLibraryItem) bool {
	return stored != nil && stored.Kind == library.KindSkill && stored.MCP == nil && stored.Skill != nil &&
		managedLibrarySkillName(stored.Skill.Name) && len(stored.Revision) == 64 && strings.Trim(stored.Revision, "0123456789abcdef") == ""
}

func (s *Store) withLibrarySkillRoot(create bool, run func(base, skills *os.Root) error) error {
	base, err := os.OpenRoot(s.root)
	if err != nil {
		return err
	}
	defer base.Close()
	skills, err := openLibrarySkillDir(base, "skills", create)
	if err != nil {
		return err
	}
	defer skills.Close()
	if err := run(base, skills); err != nil {
		return err
	}
	return checkLibrarySkillDirLink(base, "skills", skills)
}

func (s *Store) decodeLibraryItem(body string) (library.Entry, error) {
	var stored storedLibraryItem
	if err := json.Unmarshal([]byte(body), &stored); err != nil {
		return library.Entry{}, err
	}
	if stored.Kind != library.KindSkill {
		var entry library.Entry
		err := json.Unmarshal([]byte(body), &entry)
		return entry, err
	}
	if !validStoredLibrarySkill(&stored) {
		return library.Entry{}, errLibrarySkillStorage
	}
	var entry library.Entry
	err := s.withLibrarySkillRoot(false, func(_, skills *os.Root) error {
		var err error
		entry, err = readLibrarySkillDirectory(skills, stored.Skill.Name, stored)
		return err
	})
	if err != nil {
		return library.Entry{}, errors.Join(errLibrarySkillStorage, err)
	}
	return entry, nil
}

func readLibrarySkillDirectory(parent *os.Root, name string, stored storedLibraryItem) (library.Entry, error) {
	if !validStoredLibrarySkill(&stored) {
		return library.Entry{}, errLibrarySkillStorage
	}
	dir, err := openLibrarySkillDir(parent, name, false)
	if err != nil {
		return library.Entry{}, err
	}
	defer dir.Close()
	skill, err := library.ImportSkillRoot(dir)
	if err != nil {
		return library.Entry{}, err
	}
	if len(skill.Files) != len(stored.Skill.Files) || skill.Name != stored.Skill.Name || skill.Description != stored.Skill.Description {
		return library.Entry{}, errLibrarySkillStorage
	}
	// 文件系统可能规范化 Unicode 或合并大小写不同的父目录；按规范化校验同一身份，
	// 再恢复清单中的原路径和 executable 标记。
	files := make(map[string]storedLibrarySkillFile, len(stored.Skill.Files))
	for _, file := range stored.Skill.Files {
		key := strings.ToLower(norm.NFC.String(file.Path))
		if _, exists := files[key]; exists || file.Size < 0 || file.Size > library.MaxSkillFileBytes {
			return library.Entry{}, errLibrarySkillStorage
		}
		files[key] = file
	}
	for i := range skill.Files {
		file, exists := files[strings.ToLower(norm.NFC.String(skill.Files[i].Path))]
		if !exists || int64(len(skill.Files[i].Content)) != file.Size {
			return library.Entry{}, errLibrarySkillStorage
		}
		skill.Files[i].Path, skill.Files[i].Executable = file.Path, file.Executable
	}
	entry, err := library.NormalizeEntry(library.Entry{ID: stored.ID, Kind: stored.Kind, Name: stored.Name, Description: stored.Description, Enabled: stored.Enabled, Skill: &skill})
	if err != nil || entry.Revision != stored.Revision || library.UserInvocable(skill) != stored.Skill.UserInvocable {
		return library.Entry{}, errLibrarySkillStorage
	}
	body, err := encodeStoredLibraryItem(entry)
	if err != nil {
		return library.Entry{}, err
	}
	var actual storedLibraryItem
	if err := json.Unmarshal(body, &actual); err != nil || actual.Skill.RawBytes != stored.Skill.RawBytes || actual.Skill.SerializedBytes != stored.Skill.SerializedBytes {
		return library.Entry{}, errLibrarySkillStorage
	}
	return entry, checkLibrarySkillDirLink(parent, name, dir)
}

func writeLibrarySkillDirectory(parent *os.Root, name string, entry library.Entry) error {
	if err := parent.Mkdir(name, 0700); err != nil {
		return err
	}
	dir, err := openLibrarySkillDir(parent, name, false)
	if err != nil {
		return err
	}
	defer dir.Close()
	for _, file := range entry.Skill.Files {
		path := filepath.FromSlash(file.Path)
		if err := dir.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		mode := os.FileMode(0600)
		if file.Executable {
			mode = 0700
		}
		output, err := dir.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return err
		}
		_, err = output.Write(file.Content)
		if err == nil {
			err = output.Sync()
		}
		if err = errors.Join(err, output.Close()); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for _, file := range entry.Skill.Files {
		for path := filepath.Dir(filepath.FromSlash(file.Path)); path != "."; path = filepath.Dir(path) {
			if seen[path] {
				continue
			}
			seen[path] = true
			child, err := dir.OpenRoot(path)
			if err != nil {
				return err
			}
			err = errors.Join(syncLibrarySkillDir(child), child.Close())
			if err != nil {
				return err
			}
		}
	}
	return errors.Join(syncLibrarySkillDir(dir), checkLibrarySkillDirLink(parent, name, dir))
}

// 调用者持有资源锁及 SQL 事务；先完整准备文件，再发布，不覆盖未知的同名目录。
func (s *Store) prepareLibrarySkillTransaction(old *storedLibraryItem, next *library.Entry, body []byte) error {
	state := librarySkillTransaction{Old: old}
	if next != nil {
		state.New = new(storedLibraryItem)
		if err := json.Unmarshal(body, state.New); err != nil {
			return err
		}
		state.ID = next.ID
	} else if old != nil {
		state.ID = old.ID
	}
	if old != nil && !validStoredLibrarySkill(old) || next != nil && !validStoredLibrarySkill(state.New) {
		return errLibrarySkillStorage
	}
	return s.withLibrarySkillRoot(true, func(base, skills *os.Root) error {
		if old != nil {
			if _, err := readLibrarySkillDirectory(skills, old.Skill.Name, *old); err != nil {
				return errors.Join(errLibrarySkillStorage, err)
			}
		}
		if state.New != nil && (old == nil || old.Skill.Name != state.New.Skill.Name) {
			if _, err := skills.Lstat(state.New.Skill.Name); err == nil {
				return fmt.Errorf("Skill name 已存在：%s", state.New.Skill.Name)
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if err := base.Mkdir(librarySkillTransactionDir, 0700); err != nil {
			return err
		}
		txn, err := openLibrarySkillDir(base, librarySkillTransactionDir, false)
		if err != nil {
			return err
		}
		defer txn.Close()
		journal, err := json.Marshal(state)
		if err != nil {
			return err
		}
		file, err := txn.OpenFile("state.tmp", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = file.Write(journal)
		if err == nil {
			err = file.Sync()
		}
		if err = errors.Join(err, file.Close()); err != nil {
			return err
		}
		if err := txn.Rename("state.tmp", "state.json"); err != nil {
			return err
		}
		if err := errors.Join(syncLibrarySkillDir(txn), syncLibrarySkillDir(base)); err != nil {
			return err
		}
		if next != nil {
			if err := writeLibrarySkillDirectory(txn, "next", *next); err != nil {
				return err
			}
			if _, err := readLibrarySkillDirectory(txn, "next", *state.New); err != nil {
				return err
			}
		}
		if err := errors.Join(checkLibrarySkillDirLink(base, "skills", skills), checkLibrarySkillDirLink(base, librarySkillTransactionDir, txn)); err != nil {
			return err
		}
		if old != nil {
			if err := base.Rename(filepath.Join("skills", old.Skill.Name), filepath.Join(librarySkillTransactionDir, "previous")); err != nil {
				return err
			}
			if err := errors.Join(syncLibrarySkillDir(skills), syncLibrarySkillDir(txn)); err != nil {
				return err
			}
		}
		if state.New != nil {
			if _, err := skills.Lstat(state.New.Skill.Name); !errors.Is(err, os.ErrNotExist) {
				return errLibrarySkillStorage
			}
			if err := base.Rename(filepath.Join(librarySkillTransactionDir, "next"), filepath.Join("skills", state.New.Skill.Name)); err != nil {
				return err
			}
		}
		return errors.Join(syncLibrarySkillDir(skills), syncLibrarySkillDir(txn), syncLibrarySkillDir(base))
	})
}

func readLibrarySkillTransaction(txn *os.Root) (librarySkillTransaction, error) {
	var state librarySkillTransaction
	info, err := txn.Lstat("state.json")
	if err != nil {
		return state, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return state, errLibrarySkillStorage
	}
	file, err := openLibraryLock(txn, "state.json")
	if err != nil {
		return state, err
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(info, actual) {
		return state, errLibrarySkillStorage
	}
	body, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil || len(body) > 1<<20 || json.Unmarshal(body, &state) != nil || state.ID == "" || state.Old == nil && state.New == nil {
		return state, errLibrarySkillStorage
	}
	for _, entry := range []*storedLibraryItem{state.Old, state.New} {
		if entry != nil && (!validStoredLibrarySkill(entry) || entry.ID != state.ID) {
			return state, errLibrarySkillStorage
		}
	}
	return state, nil
}

// 仅恢复固定的、带合法日志的当前事务，不扫描历史资源，也不是旧数据库迁移。
func (s *Store) recoverLibrarySkillTransaction(base *os.Root) error {
	return s.recoverLibrarySkillTransactionContext(context.Background(), base)
}

func (s *Store) recoverLibrarySkillTransactionContext(ctx context.Context, base *os.Root) error {
	txn, err := openLibrarySkillDir(base, librarySkillTransactionDir, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	state, err := readLibrarySkillTransaction(txn)
	if errors.Is(err, os.ErrNotExist) {
		// 日志尚未发布时只可能存在 state.tmp，任何其他对象都不能自动清理。
		file, openErr := txn.Open(".")
		if openErr != nil {
			txn.Close()
			return openErr
		}
		entries, readErr := file.ReadDir(-1)
		file.Close()
		for _, entry := range entries {
			if entry.Name() != "state.tmp" || !entry.Type().IsRegular() {
				readErr = errLibrarySkillStorage
			}
		}
		txn.Close()
		if readErr != nil {
			return readErr
		}
		return base.RemoveAll(librarySkillTransactionDir)
	}
	if err != nil {
		txn.Close()
		return err
	}
	defer txn.Close()
	var revision string
	// 文件恢复发布及清理开始前，允许取消数据库等待。
	err = s.db.QueryRowContext(ctx, `SELECT revision FROM library_items WHERE id=?`, state.ID).Scan(&revision)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	committed := state.New != nil && revision == state.New.Revision || state.New == nil && errors.Is(err, sql.ErrNoRows)
	if !committed && !(state.Old != nil && revision == state.Old.Revision || state.Old == nil && errors.Is(err, sql.ErrNoRows)) {
		return errLibrarySkillStorage
	}
	skills, err := openLibrarySkillDir(base, "skills", false)
	if err != nil {
		return err
	}
	defer skills.Close()
	if committed {
		if state.New != nil {
			if _, err := readLibrarySkillDirectory(skills, state.New.Skill.Name, *state.New); err != nil {
				return err
			}
		}
	} else {
		_, backupErr := txn.Lstat("previous")
		backup := backupErr == nil
		if backupErr != nil && !errors.Is(backupErr, os.ErrNotExist) {
			return backupErr
		}
		if backup {
			if state.Old == nil {
				return errLibrarySkillStorage
			}
			if _, err := readLibrarySkillDirectory(txn, "previous", *state.Old); err != nil {
				return err
			}
		}
		if state.New != nil && (backup || state.Old == nil) {
			if _, err := skills.Lstat(state.New.Skill.Name); err == nil {
				if _, err := readLibrarySkillDirectory(skills, state.New.Skill.Name, *state.New); err != nil {
					return err
				}
				// 先移出公开目录，再恢复旧内容。递归清理中断不会留下半份公开 Skill。
				if _, err := txn.Lstat("discard"); !errors.Is(err, os.ErrNotExist) {
					return errLibrarySkillStorage
				}
				if err := base.Rename(filepath.Join("skills", state.New.Skill.Name), filepath.Join(librarySkillTransactionDir, "discard")); err != nil {
					return err
				}
				if err := errors.Join(syncLibrarySkillDir(skills), syncLibrarySkillDir(txn)); err != nil {
					return err
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if backup {
			if _, err := skills.Lstat(state.Old.Skill.Name); !errors.Is(err, os.ErrNotExist) {
				return errLibrarySkillStorage
			}
			if err := base.Rename(filepath.Join(librarySkillTransactionDir, "previous"), filepath.Join("skills", state.Old.Skill.Name)); err != nil {
				return err
			}
		} else if state.Old != nil {
			if _, err := readLibrarySkillDirectory(skills, state.Old.Skill.Name, *state.Old); err != nil {
				return err
			}
		}
	}
	if err := errors.Join(syncLibrarySkillDir(skills), syncLibrarySkillDir(txn)); err != nil {
		return err
	}
	if err := errors.Join(checkLibrarySkillDirLink(base, "skills", skills), checkLibrarySkillDirLink(base, librarySkillTransactionDir, txn)); err != nil {
		return err
	}
	return cleanupLibrarySkillTransaction(base, txn)
}

func cleanupLibrarySkillTransaction(base, txn *os.Root) error {
	file, err := txn.Open(".")
	if err != nil {
		return err
	}
	entries, err := file.ReadDir(-1)
	file.Close()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != "state.json" && entry.Name() != "next" && entry.Name() != "previous" && entry.Name() != "discard" {
			return errLibrarySkillStorage
		}
	}
	// 日志最后删除。任一目录递归清理失败/中断后，下一次仍能按已提交索引重试。
	for _, name := range []string{"next", "previous", "discard"} {
		dir, err := openLibrarySkillDir(txn, name, false)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		dir.Close()
		if err := txn.RemoveAll(name); err != nil {
			return err
		}
	}
	if err := syncLibrarySkillDir(txn); err != nil {
		return err
	}
	if err := txn.Remove("state.json"); err != nil {
		return err
	}
	if err := syncLibrarySkillDir(txn); err != nil {
		return err
	}
	// Windows 下关闭句柄后仅删除空目录，不再递归删除日志和其他对象。
	txn.Close()
	if err := base.Remove(librarySkillTransactionDir); err != nil {
		return err
	}
	return syncLibrarySkillDir(base)
}

func (s *Store) finishLibrarySkillTransaction() error {
	base, err := os.OpenRoot(s.root)
	if err != nil {
		return err
	}
	defer base.Close()
	return s.recoverLibrarySkillTransaction(base)
}

// 小型描述符承担原完整 JSON 的预算，不能用 length(body) 替代文件资源大小。
func libraryStoredSize(kind library.Kind, body string, databaseBytes int64) (int64, error) {
	if kind != library.KindSkill {
		return databaseBytes, nil
	}
	var stored storedLibraryItem
	if len(body) > 1<<20 || json.Unmarshal([]byte(body), &stored) != nil || stored.Skill == nil {
		return 0, errLibrarySkillStorage
	}
	if stored.Skill.SerializedBytes <= 0 || stored.Skill.RawBytes <= 0 {
		return 0, errLibrarySkillStorage
	}
	return max(stored.Skill.SerializedBytes, stored.Skill.RawBytes), nil
}
