package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestDSHCommandsPreparedMissingCacheDoesNotBlockPrompt(t *testing.T) {
	for _, scenario := range []string{"discovery-failed", "cache-missing"} {
		t.Run(scenario, func(t *testing.T) {
			f, r := newDSHCommandsFixture(t)
			q := dshMetadataRequest(f.f)
			f.listFailure = scenario == "discovery-failed"
			if _, err := r.Prepare(t.Context(), q); err != nil {
				t.Fatal(err)
			}
			r.forgetCommands(q.ChatID)
			f.f.mu.Lock()
			f.listFailure = false
			f.listWait = make(chan struct{})
			f.f.opens = nil
			f.f.mu.Unlock()
			before := dshCountRPC(f.f, "commands/list")
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			commands, ready, err := r.Commands(ctx, q)
			if err != nil || ready || len(commands) != 1 || commands[0].Kind != "skill" {
				t.Fatalf("可选目录占用了执行槽: commands=%+v ready=%t err=%v", commands, ready, err)
			}
			if dshCountRPC(f.f, "commands/list") != before {
				t.Fatal("已准备来源的 GET 仍调用可能恢复 Agent 的目录接口")
			}
			assertDSHMetadataPassive(t, f.f)
			q.Prompt = "explain the project"
			result, err := r.Run(ctx, q, nil)
			if err != nil || result.Text != "hello back" || dshCountRPC(f.f, "session/prompt") != 1 {
				t.Fatalf("目录 GET 阻塞了普通文本准入: result=%+v err=%v", result, err)
			}
		})
	}
}

func TestDSHCommandsPrepareKeepsSuccessAfterDirectoryDisappears(t *testing.T) {
	f, r := newDSHCommandsFixture(t)
	q := dshMetadataRequest(f.f)
	q.ConfigOptions = dshConfigRegressionSettings(dshModelID("fixture", "second"), "")
	q.ConfigOptions["permission"] = json.RawMessage(`"read-only"`)
	q.ReconcileConfig = func(context.Context, []string) error {
		if len(dshConfigRegressionWrites(f.f)) != 2 {
			t.Fatal("测试必须在原生配置写入完成后删除自有空目录")
		}
		return os.Remove(q.WorkingDirectory)
	}
	state, err := r.Prepare(t.Context(), q)
	if err != nil || state == nil || state.Status != "ready" || !state.Connected || state.NativeSessionID != q.NativeSessionID {
		t.Fatalf("可选目录解析失败改变了成功 Prepare: state=%+v err=%v", state, err)
	}
	if len(dshConfigRegressionWrites(f.f)) != 2 || len(r.commandCatalog) != 0 {
		t.Fatal("后置发现失败重放了配置或发布了无效目录")
	}
}

func TestDSHCommandsHostShutdownClearsGenerationReferences(t *testing.T) {
	for _, shutdown := range []string{"retire", "close"} {
		t.Run(shutdown, func(t *testing.T) {
			f, r := newDSHCommandsFixture(t)
			q := dshMetadataRequest(f.f)
			for i := range 3 {
				q.ChatID = fmt.Sprintf("prepared-%d", i)
				if _, err := r.Prepare(t.Context(), q); err != nil {
					t.Fatal(err)
				}
			}
			h := r.host
			if len(r.commandCatalog) != 3 {
				t.Fatal("未建立多个聊天的 generation 缓存")
			}
			if shutdown == "retire" {
				r.retire(h)
			} else if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			if r.host != nil || len(r.commandCatalog) != 0 {
				t.Fatal("已关闭 Host 仍被目录记录持有")
			}
			select {
			case <-h.done:
			default:
				t.Fatal("Host 关闭没有完成")
			}
			if shutdown == "retire" {
				for id := range r.chats {
					if state := r.Snapshot(id); state == nil || state.Connected || state.Status != "disconnected" {
						t.Fatalf("退休后的聊天状态未断开: %+v", state)
					}
				}
			}
		})
	}
}

func TestDSHCommandsReadFailuresHaveDeterministicCategories(t *testing.T) {
	for _, scenario := range []string{"invalid-commands", "invalid-skills", "invalid-commands-json", "invalid-skills-json", "archived", "wrong-source", "network"} {
		t.Run(scenario, func(t *testing.T) {
			f, r := newDSHCommandsFixture(t)
			q := dshMetadataRequest(f.f)
			var err error
			switch scenario {
			case "invalid-commands":
				f.descriptors = append(f.descriptors, f.descriptors[0])
				_, err = r.refreshCommands(t.Context(), q, r.host)
			case "invalid-skills":
				f.skills = append(f.skills, f.skills[0])
				_, _, err = r.Commands(t.Context(), q)
			case "invalid-commands-json":
				f.directoryOverride = map[string]json.RawMessage{"commands/list": json.RawMessage(`{"invalid":true}`)}
				_, err = r.refreshCommands(t.Context(), q, r.host)
			case "invalid-skills-json":
				f.directoryOverride = map[string]json.RawMessage{"skills/list": json.RawMessage(`{"skills":"invalid"}`)}
				_, _, err = r.Commands(t.Context(), q)
			case "archived":
				f.metadata.archived[q.NativeSessionID] = true
				_, _, err = r.Commands(t.Context(), q)
			case "wrong-source":
				q.WorkingDirectory = t.TempDir()
				_, _, err = r.Commands(t.Context(), q)
			case "network":
				f.skillFailure = true
				_, _, err = r.Commands(t.Context(), q)
			}
			if err == nil {
				t.Fatal("无效目录或来源未被拒绝")
			}
			wantCatalog := scenario == "invalid-commands" || scenario == "invalid-skills" || scenario == "invalid-commands-json" || scenario == "invalid-skills-json"
			wantSource := scenario == "archived" || scenario == "wrong-source"
			if errors.Is(err, ErrDSHCommandCatalogInvalid) != wantCatalog || errors.Is(err, ErrDSHCommandSourceRejected) != wantSource {
				t.Fatalf("错误分类不正确: scenario=%s err=%v", scenario, err)
			}
		})
	}
}
