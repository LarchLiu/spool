package asr

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func dialogueFileInfo(path string) (os.FileInfo, int64, error) {
	// Stat the open handle so SameFile stores the identity immediately rather
	// than opening the saved path after a replacement has already happened.
	file, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, 0, err
	}
	var basic struct {
		creationTime, accessTime, writeTime, changeTime int64
		attributes, padding                             uint32
	}
	err = windows.GetFileInformationByHandleEx(windows.Handle(file.Fd()), windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic)))
	return info, basic.changeTime, err
}
