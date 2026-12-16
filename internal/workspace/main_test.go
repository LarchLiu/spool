package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"spool/internal/testutil/agentfixture"
	"spool/internal/testutil/voxlfixture"
)

func TestMain(m *testing.M) {
	if voxlfixture.Run() {
		return
	}
	if os.Getenv("SPOOL_TEST_AGENT") == "1" {
		os.Exit(m.Run()) // helper 的 os.Exit 不得绕过普通测试 homes 的清理。
	}
	// Mock native IDs must never cause tests to scan a developer's actual
	// provider history. Individual native-history tests can override these.
	root, err := os.MkdirTemp("", "spool-test-native-homes-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// 纯元信息测试只读这个空的 Antigravity home；原生历史测试仍覆盖为自己的私有目录。
	if err := os.Mkdir(filepath.Join(root, "gemini"), 0700); err != nil {
		fmt.Fprintln(os.Stderr, err)
		_ = os.RemoveAll(root)
		os.Exit(1)
	}
	// DSH 也使用私有 home；默认禁用真实 CLI，专门的集成测试显式提供可执行文件。
	// 否则后台发现即使面对禁用的 Agent 也会启动版本探测，干扰端口重绑测试。
	for variable, folder := range map[string]string{"CODEX_HOME": "codex", "CLAUDE_CONFIG_DIR": "claude", "GEMINI_HOME": "gemini", "DSH_HOME": "dsh", "SPOOL_DSH_BIN": "no-dsh"} {
		if err := os.Setenv(variable, filepath.Join(root, folder)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			_ = os.RemoveAll(root)
			os.Exit(1)
		}
	}
	code := agentfixture.Main(func() int { return voxlfixture.Main(m) })
	_ = os.RemoveAll(root)
	os.Exit(code)
}
