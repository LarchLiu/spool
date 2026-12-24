//go:build windows

package agent

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// Windows 下 os.Lstat 的 Sys() 只有 Win32FileAttributeData（仅含 CreationTime），
// NTFS 隧道效应下替换文件可能沿用同一 CreationTime；必须通过句柄查询
// VolumeSerialNumber 与 FileIndexHigh/FileIndexLow。
func antigravityPathFileIdentity(path string, info os.FileInfo) (string, error) {
	pathp, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	handle, err := syscall.CreateFile(
		pathp,
		0,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrAntigravityHistoryChanged
		}
		return "", err
	}
	defer func() { _ = syscall.CloseHandle(handle) }()
	var fi syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(handle, &fi); err != nil {
		return "", err
	}
	if fi.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return "", errors.New("Antigravity history symlinks are not accepted")
	}
	if fi.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return "", errors.New("Antigravity source is not a regular file")
	}
	size := (int64(fi.FileSizeHigh) << 32) | int64(fi.FileSizeLow)
	if info != nil && size != info.Size() {
		return "", ErrAntigravityHistoryChanged
	}
	return fmt.Sprintf("CreationTime=%v;FileIndexHigh=%d;FileIndexLow=%d;VolumeSerialNumber=%d;", fi.CreationTime, fi.FileIndexHigh, fi.FileIndexLow, fi.VolumeSerialNumber), nil
}
