package library

import "os"

// Windows 根目录约束与打开前后的身份复核由导入入口统一执行。
func openSkillFile(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}
