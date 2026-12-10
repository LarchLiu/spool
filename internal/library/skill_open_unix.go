//go:build !windows

package library

import (
	"os"

	"golang.org/x/sys/unix"
)

// 非阻塞且不跟随末级链接，防止普通文件被替换为管道后卡住导入。
func openSkillFile(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
}
