package workspace

import (
	"os"

	"golang.org/x/sys/windows"
)

func openLibraryLock(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_CREATE|os.O_RDWR, 0600)
}

func checkLibrarySkillDir(file *os.File, entry os.FileInfo) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	var native windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &native); err != nil {
		return err
	}
	if !entry.IsDir() || !os.SameFile(entry, info) || native.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errLibrarySkillStorage
	}
	return nil
}

// Windows 不提供可移植的目录 fsync；文件已 Sync 并关闭，再在同卷发布目录。
// 不宣称掉电时目录项的耐久保证，也不回退到数据库保存正文。
func syncLibrarySkillDir(dir *os.Root) error { return nil }
