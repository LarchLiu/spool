//go:build !windows

package agent

import "os"

func antigravityPathFileIdentity(_ string, info os.FileInfo) (string, error) {
	return antigravityFileIdentity(info), nil
}
