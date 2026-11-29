//go:build !unix

package wiki

// There is no POSIX FIFO in these project directories. In particular, Windows
// named pipes are not entries of a rooted disk directory.
const openArtifactFlags = 0
const openDirectoryFlags = 0
