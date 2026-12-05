package workspace

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"log"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const externalMeetingAudioSchema = "3"

// 与第一个仅存在于文件系统的分片在同一事务内提交。旧版认识 schema_version，
// 但不认识版本 3，会在启动时拒绝该数据目录。
func markExternalMeetingAudio(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `UPDATE meta SET value=? WHERE key='schema_version' AND value='2'`, externalMeetingAudioSchema)
	return err
}

// 分开读取游标和有效载荷，否则损坏行可能阻止这一轮迁移访问后面的健康分片。
func (s *Store) migrateNextMeetingAudio(ctx context.Context, after int64) (int64, error) {
	var row int64
	if !externalMeetingAudio {
		return after, sql.ErrNoRows
	}
	if err := s.db.QueryRowContext(ctx, `SELECT rowid FROM project_meeting_audio WHERE rowid>? ORDER BY rowid LIMIT 1`, after).Scan(&row); err != nil {
		return after, err
	}
	err := s.mutateMeetingAudio(ctx, func(ctx context.Context) error {
		var id string
		var seq int
		var wav, digest []byte
		err := s.db.QueryRowContext(ctx, `SELECT a.meeting_id,a.seq,c.digest,
		 CASE WHEN length(a.wav)<=? THEN a.wav END
		 FROM project_meeting_audio a LEFT JOIN project_meeting_chunks c USING(meeting_id,seq)
		 WHERE a.rowid=?`, meetingMaxChunkBytes, row).Scan(&id, &seq, &digest, &wav)
		if errors.Is(err, sql.ErrNoRows) {
			return nil // 等待锁时，另一实例已迁移了这行。
		}
		if err != nil {
			return errors.Join(errMeetingInvalidAudio, err)
		}
		if !validStoredMeetingAudio(wav, digest) {
			return errMeetingInvalidAudio
		}
		if err := s.ensureMeetingAudioFile(ctx, id, seq, wav, digest); err != nil {
			return err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		res, err := tx.ExecContext(ctx, `DELETE FROM project_meeting_audio WHERE rowid=? AND meeting_id=? AND seq=? AND wav=?
		 AND EXISTS(SELECT 1 FROM project_meeting_chunks WHERE meeting_id=? AND seq=? AND digest=?)`, row, id, seq, wav, id, seq, digest)
		if err != nil {
			return err
		}
		count, err := res.RowsAffected()
		if err != nil || count == 0 {
			return err // 源已改变；不能提交格式升级或删除后来写入的 BLOB。
		}
		if err := markExternalMeetingAudio(ctx, tx); err != nil {
			return err
		}
		return tx.Commit()
	})
	return row, err
}

func (s *Store) maintainMeetingAudio(ctx context.Context) {
	for ctx.Err() == nil {
		if err := s.sweepMeetingAudio(ctx); err != nil && ctx.Err() == nil {
			logMeetingAudioFailures("meeting_audio_cleanup_failed", err)
		}
		var after int64
		failures := meetingAudioFailures{}
		for ctx.Err() == nil {
			row, err := s.migrateNextMeetingAudio(ctx, after)
			if errors.Is(err, sql.ErrNoRows) || ctx.Err() != nil {
				break
			}
			failures.add(err)
			if row <= after || errors.Is(err, context.DeadlineExceeded) {
				break // 存储卡住时，不逐片等待同一个锁或超时。
			}
			after = row
			select {
			case <-ctx.Done():
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
		if ctx.Err() == nil {
			logMeetingAudioFailures("meeting_audio_migration_failed", failures.err())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}

// 只回收本功能生成的文件名，不递归删除目录，不碰其他文件或仍有索引的音频。
func (s *Store) sweepMeetingAudio(ctx context.Context) error {
	if !externalMeetingAudio {
		return nil
	}
	entries, err := meetingAudioIO(ctx, s.meetingAudioReads, meetingAudioReadTimeout, func(context.Context) ([]fs.DirEntry, error) {
		base, err := os.OpenRoot(s.root)
		if err != nil {
			return nil, err
		}
		defer base.Close()
		root, err := openMeetingAudioDir(base, meetingAudioDir, false)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		defer root.Close()
		return fs.ReadDir(root.FS(), ".")
	})
	if err != nil {
		return err
	}
	failures := meetingAudioFailures{}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if id := entry.Name(); entry.IsDir() && managedMeetingAudioID(id) {
			err := s.sweepMeetingAudioDir(ctx, id)
			failures.add(err)
			if errors.Is(err, context.DeadlineExceeded) {
				break
			}
		}
	}
	return failures.err()
}

func (s *Store) sweepMeetingAudioDir(ctx context.Context, id string) error {
	return s.mutateMeetingAudio(ctx, func(ctx context.Context) error {
		keep, err := s.indexedMeetingAudio(ctx, id)
		if err != nil {
			return err
		}
		base, err := os.OpenRoot(s.root)
		if err != nil {
			return err
		}
		defer base.Close()
		root, err := openMeetingAudioDir(base, meetingAudioDir, false)
		if err != nil {
			return err
		}
		defer root.Close()
		dir, err := openMeetingAudioDir(root, id, false)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer dir.Close()
		files, err := fs.ReadDir(dir.FS(), ".")
		if err != nil {
			return err
		}
		empty := len(keep) == 0
		for _, file := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := file.Name()
			if !file.Type().IsRegular() || !isOrphanMeetingAudio(name, keep) {
				empty = false
				continue
			}
			if err := dir.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if !empty {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := checkMeetingAudioDirLink(root, id, dir); err != nil {
			return err
		}
		return root.Remove(id) // 不递归；即使出现后来创建的文件也不会动它。
	})
}

func (s *Store) indexedMeetingAudio(ctx context.Context, id string) (map[int]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq FROM project_meeting_chunks WHERE meeting_id=?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keep := make(map[int]bool)
	for rows.Next() {
		var seq int
		if err := rows.Scan(&seq); err != nil {
			return nil, err
		}
		keep[seq] = true
	}
	return keep, rows.Err()
}

func isOrphanMeetingAudio(name string, keep map[int]bool) bool {
	if token, ok := strings.CutPrefix(name, meetingAudioTempPrefix); ok {
		return managedMeetingAudioID(token)
	}
	if stem, ok := strings.CutSuffix(name, ".wav"); ok {
		seq, valid := meetingNumber(stem, 1, meetingMaxSeq)
		return valid && strconv.Itoa(seq) == stem && !keep[seq]
	}
	return false
}

type meetingAudioFailures map[string]int

func (f meetingAudioFailures) add(err error) {
	if err != nil {
		f[meetingAudioFailureKind(err)]++
	}
}

func (f meetingAudioFailures) err() error {
	if len(f) == 0 {
		return nil
	}
	return f
}

func (f meetingAudioFailures) Error() string { return "meeting audio maintenance failed" }

func logMeetingAudioFailures(event string, err error) {
	if err == nil {
		return
	}
	var failures meetingAudioFailures
	if !errors.As(err, &failures) {
		failures = meetingAudioFailures{meetingAudioFailureKind(err): 1}
	}
	for kind, count := range failures {
		log.Printf("event=%s reason=%s count=%d", event, kind, count)
	}
}

func meetingAudioFailureKind(err error) string {
	var dbErr *sqlite.Error
	switch {
	case errors.Is(err, errMeetingInvalidAudio):
		return "invalid_audio"
	case errors.Is(err, errMeetingAudioPath), errors.Is(err, os.ErrPermission):
		return "unsafe_path_or_permissions"
	case errors.Is(err, syscall.ENOSPC), errors.As(err, &dbErr) && dbErr.Code()&0xff == sqlite3.SQLITE_FULL:
		return "disk_full"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, os.ErrNotExist):
		return "storage_missing"
	case errors.As(err, &dbErr):
		return "database"
	default:
		return "io"
	}
}
