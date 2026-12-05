package workspace

import (
	"os"

	"golang.org/x/sys/windows"

	"spool/internal/privatedir"
)

// Windows 不为新目录链提供此处所需的持久化保证。用 SQLite 的完整同步
// 提交保存新上传和旧 BLOB；从其他平台恢复的外置音频仍可读取。
const externalMeetingAudio = false

func lockMeetingAudio(file *os.File) error {
	return windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}

func checkMeetingAudioDir(file *os.File, entry os.FileInfo) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !entry.IsDir() || !os.SameFile(entry, info) {
		return errMeetingAudioPath
	}
	return privatedir.Check(file, true, true)
}

func openMeetingAudioFile(dir *os.Root, name string) (*os.File, error) {
	file, err := dir.Open(name)
	if err != nil {
		return nil, err
	}
	if err := privatedir.Check(file, false, true); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func syncMeetingAudioDir(_ *os.Root) error { return errMeetingAudioUnavailable }
