package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"spool/internal/asr"
	chatmodel "spool/internal/model"
)

const (
	meetingAudioDir          = "meeting-audio"
	meetingAudioTempPrefix   = ".upload-"
	meetingAudioReadTimeout  = 10 * time.Second
	meetingAudioWriteTimeout = 20 * time.Second
)

var (
	errMeetingAudioPath        = errors.New("unsafe meeting audio storage path")
	errMeetingAudioUnavailable = errors.New("meeting audio storage is temporarily unavailable")
)

// 普通文件 I/O 可能不响应取消。限制在途操作数量，允许请求和后台任务
// 退出等待；实际操作结束前仍持有槽位，不能在故障时积累无限 goroutine。
func meetingAudioIO[T any](ctx context.Context, lane chan struct{}, timeout time.Duration, run func(context.Context) (T, error)) (T, error) {
	var zero T
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case lane <- struct{}{}:
	case <-ctx.Done():
		return zero, ctx.Err()
	}
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		defer func() { <-lane }()
		if err := ctx.Err(); err != nil {
			done <- result{err: err}
			return
		}
		value, err := run(ctx)
		done <- result{value, err}
	}()
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case out := <-done:
		return out.value, out.err
	}
}

// 文件发布、索引提交和孤儿回收共用同一把非 SQLite 锁。即使前台因
// 超时或停服不再等待，锁也要等实际 I/O 返回后才释放，避免旧进程覆盖新数据。
func (s *Store) mutateMeetingAudio(ctx context.Context, run func(context.Context) error) error {
	_, err := meetingAudioIO(ctx, s.meetingAudioWrites, meetingAudioWriteTimeout, func(ctx context.Context) (struct{}, error) {
		guard, err := os.OpenFile(s.DatabasePath()+".meeting-audio.lock", os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return struct{}{}, errors.Join(errMeetingAudioUnavailable, err)
		}
		defer guard.Close()
		if err := lockMeetingAudio(guard); err != nil {
			return struct{}{}, errors.Join(errMeetingAudioUnavailable, err)
		}
		if err := ctx.Err(); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, run(ctx)
	})
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.Join(errMeetingAudioUnavailable, err)
	}
	return err
}

// 录音 ID 由服务器生成，不使用标题、项目路径或客户端提供的文件名。
func managedMeetingAudioID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == ""
}

// 禁止链接，并验证实际打开的目录对象，而不是此前按名称检查的对象。
func openMeetingAudioDir(parent *os.Root, name string, create bool) (*os.Root, error) {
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
		return nil, errMeetingAudioPath
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	file, err := dir.Open(".")
	if err == nil {
		err = checkMeetingAudioDir(file, info)
		file.Close()
	}
	if err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

func (s *Store) withMeetingAudioDir(id string, seq int, create bool, run func(base, root, dir *os.Root, name string) error) error {
	if !managedMeetingAudioID(id) || seq < 1 || seq > meetingMaxSeq {
		return errMeetingAudioPath
	}
	base, err := os.OpenRoot(s.root)
	if err != nil {
		return errors.Join(errMeetingAudioUnavailable, err)
	}
	defer base.Close()
	root, err := openMeetingAudioDir(base, meetingAudioDir, create)
	if err != nil {
		return errors.Join(errMeetingAudioUnavailable, err)
	}
	defer root.Close()
	dir, err := openMeetingAudioDir(root, id, create)
	if err != nil {
		return errors.Join(errMeetingAudioUnavailable, err)
	}
	defer dir.Close()
	return run(base, root, dir, strconv.Itoa(seq)+".wav")
}

func (s *Store) ensureMeetingAudioFile(ctx context.Context, id string, seq int, wav, digest []byte) error {
	// Windows 保留 SQLite BLOB，不在无法确认目录耐久性的文件系统上发布外置音频。
	return s.withMeetingAudioDir(id, seq, true, func(base, root, dir *os.Root, name string) error {
		stored, err := loadMeetingAudioFile(dir, name, true, digest)
		if err != nil && !errors.Is(err, errMeetingInvalidAudio) {
			return errors.Join(errMeetingAudioUnavailable, err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if stored == nil {
			tmp := meetingAudioTempPrefix + chatmodel.NewID()
			file, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return errors.Join(errMeetingAudioUnavailable, err)
			}
			defer dir.Remove(tmp)
			_, err = file.Write(wav)
			if err == nil {
				err = file.Sync()
			}
			if err = errors.Join(err, file.Close()); err != nil {
				return errors.Join(errMeetingAudioUnavailable, err)
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := checkMeetingAudioDirLink(base, meetingAudioDir, root); err != nil {
				return errors.Join(errMeetingAudioUnavailable, err)
			}
			if err := checkMeetingAudioDirLink(root, id, dir); err != nil {
				return errors.Join(errMeetingAudioUnavailable, err)
			}
			if err := dir.Rename(tmp, name); err != nil {
				return errors.Join(errMeetingAudioUnavailable, err)
			}
			if _, err := loadMeetingAudioFile(dir, name, false, digest); err != nil {
				return errors.Join(errMeetingAudioUnavailable, err)
			}
		}
		// 每次都同步完整目录链，覆盖上次在创建目录后、提交索引前中断的情况。
		if err := errors.Join(syncMeetingAudioDir(dir), syncMeetingAudioDir(root), syncMeetingAudioDir(base)); err != nil {
			return errors.Join(errMeetingAudioUnavailable, err)
		}
		if err := errors.Join(checkMeetingAudioDirLink(base, meetingAudioDir, root), checkMeetingAudioDirLink(root, id, dir)); err != nil {
			return errors.Join(errMeetingAudioUnavailable, err)
		}
		return nil
	})
}

func checkMeetingAudioDirLink(parent *os.Root, name string, dir *os.Root) error {
	info, err := parent.Lstat(name)
	if err != nil {
		return err
	}
	file, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer file.Close()
	return checkMeetingAudioDir(file, info)
}

// 只有在已验证的会议目录内，缺少叶节点或内容校验失败才算单片损坏。
func loadMeetingAudioFile(dir *os.Root, name string, sync bool, digest []byte) ([]byte, error) {
	info, err := dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errMeetingInvalidAudio
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errMeetingInvalidAudio
	}
	file, err := openMeetingAudioFile(dir, name)
	if err != nil {
		return nil, err // 初次检查后文件系统发生了变化，不把这视为永久损坏。
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, errMeetingAudioPath
	}
	wav, err := io.ReadAll(io.LimitReader(file, meetingMaxChunkBytes+1))
	if err != nil {
		return nil, err
	}
	if !validStoredMeetingAudio(wav, digest) {
		return nil, errMeetingInvalidAudio
	}
	if sync {
		if err := file.Sync(); err != nil {
			return nil, err
		}
	}
	return wav, nil
}

func validStoredMeetingAudio(wav, digest []byte) bool {
	if len(wav) == 0 || len(wav) > meetingMaxChunkBytes {
		return false
	}
	sum := sha256.Sum256(wav)
	if !bytes.Equal(sum[:], digest) {
		return false
	}
	_, err := asr.ParseWAV(wav)
	return err == nil
}

type meetingAudioRef struct {
	digest, wav []byte
	legacy      bool
}

type meetingAudioQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readMeetingAudioRef(ctx context.Context, db meetingAudioQuery, id string, seq int) (meetingAudioRef, error) {
	var ref meetingAudioRef
	err := db.QueryRowContext(ctx, `SELECT c.digest,a.seq IS NOT NULL,
	 CASE WHEN length(a.wav)<=? THEN a.wav END
	 FROM project_meeting_chunks c LEFT JOIN project_meeting_audio a USING(meeting_id,seq)
	 WHERE c.meeting_id=? AND c.seq=?`, meetingMaxChunkBytes, id, seq).Scan(&ref.digest, &ref.legacy, &ref.wav)
	return ref, err
}

func (s *Store) readMeetingWAV(ctx context.Context, id string, seq int) ([]byte, error) {
	ref, err := readMeetingAudioRef(ctx, s.db, id, seq)
	if err != nil {
		return nil, err
	}
	return s.loadMeetingAudio(ctx, id, seq, ref)
}

func (s *Store) loadMeetingAudio(ctx context.Context, id string, seq int, ref meetingAudioRef) ([]byte, error) {
	if ref.legacy {
		if !validStoredMeetingAudio(ref.wav, ref.digest) {
			return nil, errMeetingInvalidAudio
		}
		return ref.wav, nil
	}
	wav, err := meetingAudioIO(ctx, s.meetingAudioReads, meetingAudioReadTimeout, func(context.Context) ([]byte, error) {
		var wav []byte
		err := s.withMeetingAudioDir(id, seq, false, func(base, root, dir *os.Root, name string) error {
			var err error
			wav, err = loadMeetingAudioFile(dir, name, false, ref.digest)
			if err != nil && !errors.Is(err, errMeetingInvalidAudio) {
				return err
			}
			if pathErr := errors.Join(checkMeetingAudioDirLink(base, meetingAudioDir, root), checkMeetingAudioDirLink(root, id, dir)); pathErr != nil {
				return pathErr
			}
			return err
		})
		return wav, err
	})
	if err != nil && !errors.Is(err, errMeetingInvalidAudio) {
		return nil, errors.Join(errMeetingAudioUnavailable, err)
	}
	return wav, err
}
