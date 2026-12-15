package agentfixture

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	os.Exit(Main(func() int {
		// 仅生命周期测试的父进程记录模板；helper 不创建模板，也不能覆盖报告。
		if report := os.Getenv("SPOOL_TEST_FIXTURE_MAIN_REPORT"); report != "" && os.Getenv("SPOOL_TEST_AGENT") != "1" {
			if err := os.WriteFile(report, []byte(launcher), 0600); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
		}
		return m.Run()
	}))
}

func TestAgentHelperProcess(t *testing.T) {
	if os.Getenv("SPOOL_TEST_AGENT") != "1" {
		return
	}
	if launcher != "" {
		t.Fatal("helper 创建了不属于父进程的启动模板")
	}
	if os.Getenv("SPOOL_TEST_FIXTURE_PRINT_GORACE") == "1" {
		fmt.Println(os.Getenv("GORACE"))
		return
	}
	if os.Getenv("SPOOL_TEST_FIXTURE_RACE") == "1" {
		// 仅子进程故意制造竞争，诊断和调用者指定的退出码必须保留。
		var value int
		done := make(chan struct{})
		go func() { value = 1; close(done) }()
		value = 2
		<-done
		fmt.Println(value)
		return
	}
	Run(t)
}

func TestFixturesStartConcurrentlyWithPrivateDirectoriesAndArguments(t *testing.T) {
	for index := range 16 {
		t.Run(fmt.Sprint(index), func(t *testing.T) {
			t.Parallel()
			fixture := New(t)
			// 空格、引号和 Unicode 路径仍由调用链接定位，不依赖启动者的 cwd。
			directory := filepath.Join(fixture.Directory, "private space '雪")
			if err := os.Mkdir(directory, 0700); err != nil {
				t.Fatal(err)
			}
			binary := filepath.Join(directory, "fake agent '雪")
			if err := os.Rename(fixture.Binary, binary); err != nil {
				t.Fatal(err)
			}
			// 原生 profile 可能先解析可执行路径，规范化后仍必须使用本测试的目录。
			binary, err := filepath.EvalSymlinks(binary)
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"--version", "argument with spaces", "quotes '\"", "雪"}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, args...)
			cmd.Dir = t.TempDir()
			output, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(output), "fixture-agent 1.0.0") {
				t.Fatalf("并发启动失败：%v\n%s", err, output)
			}
			entries := Log(t, directory)
			if len(entries) != 1 || entries[0]["method"] != "spawn" {
				t.Fatalf("私有进程日志错误：%v", entries)
			}
			var actual []string
			for _, value := range entries[0]["args"].([]any) {
				actual = append(actual, value.(string))
			}
			if len(actual) < len(args) || !slices.Equal(actual[len(actual)-len(args):], args) {
				t.Fatalf("参数未原样转发：%q", actual)
			}
			if _, err := os.Stat(filepath.Join(cmd.Dir, "fixture-log.jsonl")); !os.IsNotExist(err) {
				t.Fatalf("夹具向启动者目录写入日志：%v", err)
			}
		})
	}
}

func TestFixturePreservesExplicitGORACE(t *testing.T) {
	for _, test := range []struct{ input, want string }{
		{"exitcode=23", "exitcode=23 atexit_sleep_ms=0"},
		{"exitcode=23 atexit_sleep_ms=5", "exitcode=23 atexit_sleep_ms=5"},
	} {
		t.Run(test.input, func(t *testing.T) {
			fixture := New(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, fixture.Binary, "--version")
			cmd.Env = append(os.Environ(), "GORACE="+test.input, "SPOOL_TEST_FIXTURE_PRINT_GORACE=1")
			output, err := cmd.CombinedOutput()
			if err != nil || !slices.Contains(strings.Split(string(output), "\n"), test.want) {
				t.Fatalf("GORACE 未保留：%v\n%s", err, output)
			}
		})
	}
}

func TestFixtureMainCleansTemplateAfterSuccessAndFailure(t *testing.T) {
	if launcher == "" {
		t.Skip("process fixture requires /bin/sh")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, failure := range []bool{false, true} {
		t.Run(fmt.Sprint(failure), func(t *testing.T) {
			report := filepath.Join(t.TempDir(), "template-path")
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestFixtureMainChild$")
			cmd.Env = append(os.Environ(), "SPOOL_TEST_FIXTURE_MAIN_REPORT="+report, fmt.Sprintf("SPOOL_TEST_FIXTURE_MAIN_FAILURE=%t", failure))
			output, err := cmd.CombinedOutput()
			if failure {
				if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
					t.Fatalf("未保留测试失败退出码：%v\n%s", err, output)
				}
			} else if err != nil {
				t.Fatalf("生命周期子进程失败：%v\n%s", err, output)
			}
			path, err := os.ReadFile(report)
			if err != nil || len(path) == 0 {
				t.Fatalf("缺失模板生命周期报告：%v\n%s", err, output)
			}
			if _, err := os.Stat(filepath.Dir(string(path))); !os.IsNotExist(err) {
				t.Fatalf("测试结束后模板目录未清理：%v", err)
			}
		})
	}
}

func TestFixtureMainChild(t *testing.T) {
	if os.Getenv("SPOOL_TEST_FIXTURE_MAIN_REPORT") == "" {
		t.Skip("仅由生命周期测试启动")
	}
	fixture := New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, fixture.Binary, "--version").CombinedOutput(); err != nil {
		t.Fatalf("生命周期 helper 失败：%v\n%s", err, output)
	}
	if os.Getenv("SPOOL_TEST_FIXTURE_MAIN_FAILURE") == "true" {
		t.Error("验证失败路径清理")
	}
}
