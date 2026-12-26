package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestDSHCommandsReadDuringActiveReservation(t *testing.T) {
	f, r := newDSHCommandsFixture(t)
	q := dshMetadataRequest(f.f)
	if _, err := r.Prepare(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	chat, active, release, err := r.reserve(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := r.bind(q, chat, q.NativeSessionID); err != nil {
		t.Fatal(err)
	}
	f.f.mu.Lock()
	f.f.pending[q.NativeSessionID] = true
	f.metadata.queue[q.NativeSessionID] = true
	f.metadata.pendingInput[q.NativeSessionID] = true
	f.f.opens, f.f.requests, f.f.args = nil, nil, nil
	f.afterSkills = func() {
		// 普通运行事件推进历史，不能使目录读取失效。
		f.f.records[q.NativeSessionID] = append(f.f.records[q.NativeSessionID], dshTestRecord(0, "message/start", "{}"))
	}
	f.f.mu.Unlock()
	commands, ready, err := r.Commands(t.Context(), q)
	if err != nil || !ready || len(commands) != 2 {
		t.Fatalf("active directory: commands=%+v ready=%t err=%v", commands, ready, err)
	}
	if active.Err() != nil || !chat.busy || r.sessions[q.NativeSessionID] != q.ChatID || chat.run != nil {
		t.Fatal("directory changed the active reservation")
	}
	if dshCountRPC(f.f, "commands/list") != 0 || dshCountRPC(f.f, "session/state") != 0 {
		t.Fatal("directory restored the Agent or required idle state")
	}
	assertDSHMetadataPassive(t, f.f)
}

// The workspace reads the directory through Runner.DSHCommands. That dispatch
// must not take the exclusive runner slot used by a running turn.
func TestRunnerDSHCommandsReadsThroughBusyDispatch(t *testing.T) {
	f, dsh := newDSHCommandsFixture(t)
	q := dshMetadataRequest(f.f)
	if _, err := dsh.Prepare(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	chat, active, release, err := dsh.reserve(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := dsh.bind(q, chat, q.NativeSessionID); err != nil {
		t.Fatal(err)
	}
	runner := &Runner{DSH: dsh, chats: map[string]*runnerChat{
		q.ChatID: {busy: true, done: make(chan struct{})},
	}}
	f.f.mu.Lock()
	f.f.pending[q.NativeSessionID] = true
	f.metadata.queue[q.NativeSessionID] = true
	f.f.mu.Unlock()
	commands, ready, err := runner.DSHCommands(t.Context(), q)
	if err != nil || !ready || len(commands) != 2 {
		t.Fatalf("busy dispatch directory: commands=%+v ready=%t err=%v", commands, ready, err)
	}
	if active.Err() != nil || !chat.busy || runner.chats[q.ChatID] == nil || !runner.chats[q.ChatID].busy {
		t.Fatal("directory changed the running reservation")
	}
}

func TestDSHCommandsReadRevalidatesSourceWhileHistoryAdvances(t *testing.T) {
	for _, scenario := range []string{"revoked", "cwd", "archive", "generation"} {
		t.Run(scenario, func(t *testing.T) {
			f, r := newDSHCommandsFixture(t)
			q := dshMetadataRequest(f.f)
			var revoked atomic.Bool
			q.BeforeTranscript = func(context.Context) error {
				if revoked.Load() {
					return errors.New("read revoked")
				}
				return nil
			}
			f.afterSkills = func() {
				switch scenario {
				case "revoked":
					revoked.Store(true)
				case "cwd":
					f.metadata.cwd[q.NativeSessionID] = t.TempDir()
				case "archive":
					f.metadata.archived[q.NativeSessionID] = true
				case "generation":
					r.ConfigureDSH("changed-launcher", "changed-home")
				}
			}
			if commands, _, err := r.Commands(t.Context(), q); err == nil || len(commands) != 0 {
				t.Fatalf("changed %s published a directory: %+v %v", scenario, commands, err)
			}
			if len(r.chats) != 0 || len(r.sessions) != 0 {
				t.Fatal("directory created an execution reservation")
			}
			assertDSHMetadataPassive(t, f.f)
		})
	}
}

func TestDSHCommandsFailurePreservesValidCacheOnCancelOrSingleRequestRevoke(t *testing.T) {
	for _, scenario := range []string{"cancel-during-skills", "revoked-after-skills"} {
		t.Run(scenario, func(t *testing.T) {
			f, r := newDSHCommandsFixture(t)
			q := dshMetadataRequest(f.f)
			if _, err := r.Prepare(t.Context(), q); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var revoked atomic.Bool
			failing := q
			failing.BeforeTranscript = func(context.Context) error {
				if revoked.Load() {
					return errors.New("caller revoked")
				}
				return nil
			}
			f.f.mu.Lock()
			f.afterSkills = func() {
				if scenario == "cancel-during-skills" {
					cancel()
				} else {
					revoked.Store(true)
				}
			}
			f.f.mu.Unlock()
			if _, _, err := r.Commands(ctx, failing); err == nil {
				t.Fatalf("expected %s to fail", scenario)
			}
			f.f.mu.Lock()
			f.afterSkills = nil
			f.f.mu.Unlock()
			commands, ready, err := r.Commands(t.Context(), q)
			if err != nil || !ready || len(commands) != 2 {
				t.Fatalf("shared cache lost after %s: commands=%+v ready=%t err=%v", scenario, commands, ready, err)
			}
		})
	}
}

func TestDSHCommandsCachedLookupRejectsReboundSession(t *testing.T) {
	f, r := newDSHCommandsFixture(t)
	q := dshMetadataRequest(f.f)
	if _, err := r.Prepare(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	scope, err := r.commandScope(q, r.host)
	if err != nil {
		t.Fatal(err)
	}
	if descriptors := r.cachedCommands(scope); len(descriptors) == 0 {
		t.Fatal("expected cached commands before rebind")
	}
	r.mu.Lock()
	r.chats[q.ChatID] = &dshChat{session: "dsh-rebound-other"}
	r.mu.Unlock()
	if descriptors := r.cachedCommands(scope); descriptors != nil {
		t.Fatalf("returned stale cached commands after rebind: %+v", descriptors)
	}
	if _, _, err := r.Commands(t.Context(), q); !errors.Is(err, ErrDSHCommandSourceRejected) {
		t.Fatalf("expected source rejection after rebind, got: %v", err)
	}
}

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
