package workspace

import (
	"fmt"

	"spool/internal/privatedir"
)

func ensureMeetingNotesDirectory(path string) error {
	file, err := privatedir.OpenDirectory(path, false)
	if err != nil {
		return fmt.Errorf("meeting notes workspace is not a private directory: %w", err)
	}
	return file.Close()
}
