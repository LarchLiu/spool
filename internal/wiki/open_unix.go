//go:build unix

package wiki

import "syscall"

// A regular file can be replaced by a FIFO between Lstat and OpenFile. Open
// without waiting for a writer; the descriptor is checked before reading.
const openArtifactFlags = syscall.O_NONBLOCK
const openDirectoryFlags = syscall.O_DIRECTORY
