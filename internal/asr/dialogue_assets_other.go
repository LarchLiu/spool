//go:build !darwin && !linux && !windows

package asr

import "os"

func dialogueFileInfo(path string) (os.FileInfo, int64, error) {
	info, err := os.Stat(path)
	return info, 0, err
}
