//go:build amd64 || arm64

package main

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func openSpeakerEmbeddingLibrary(path string) (func(string) (uintptr, error), func(), error) {
	// Use only the runtime's sibling bin/ and lib/ and system DLLs. Do not
	// search the working directory or inherit arbitrary directories from PATH.
	dir := filepath.Dir(path)
	sibling := "bin"
	if filepath.Base(dir) == "bin" {
		sibling = "lib"
	}
	var cookie uintptr
	if other := filepath.Join(filepath.Dir(dir), sibling); other != dir {
		if info, err := os.Stat(other); err == nil && info.IsDir() {
			name, err := windows.UTF16PtrFromString(other)
			if err != nil {
				return nil, nil, err
			}
			cookie, err = windows.AddDllDirectory(name)
			if err != nil {
				return nil, nil, err
			}
		}
	}
	closeDirs := func() {
		if cookie != 0 {
			_ = windows.RemoveDllDirectory(cookie)
		}
	}
	handle, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_USER_DIRS|windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil {
		closeDirs()
		return nil, nil, err
	}
	return func(name string) (uintptr, error) { return windows.GetProcAddress(handle, name) }, func() {
		_ = windows.FreeLibrary(handle)
		closeDirs()
	}, nil
}
