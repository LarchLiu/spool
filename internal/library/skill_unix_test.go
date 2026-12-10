//go:build !windows

package library

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestLibrarySkillImportRejectsSpecialFile(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), librarySkillFixture("描述").Files[0].Content, 0600); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(directory, "pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportSkill(directory); err == nil {
		t.Fatal("导入接受了特殊文件")
	}
}
