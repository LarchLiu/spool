package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func dshPermissionSafetyFixture(t *testing.T) (*dshCommandsFixture, *DSHRunner, AgentRequest) {
	t.Helper()
	f, r := newDSHCommandsFixture(t)
	f.descriptors = append(f.descriptors, dshCommandDescriptor{DefinitionID: dshPermissionDefinition, Name: "permission", Description: "Permission preset"})
	f.permission = "workspace-write"
	f.commandResult = func(_ string, _ string, input *chatmodel.SlashCommandInput) (string, string, bool) {
		if input.Arguments != "" {
			f.permission = input.Arguments
		}
		return "preset " + f.permission, "success", true
	}
	return f, r, dshMetadataRequest(f.f)
}

func TestDSHCommandsControlsDoNotReplayConfig(t *testing.T) {
	for _, scenario := range []string{"query", "invalid", "unknown", "directory-failure"} {
		t.Run(scenario, func(t *testing.T) {
			f, r, q := dshPermissionSafetyFixture(t)
			model, _ := json.Marshal(dshModelID("fixture", "second"))
			q.ConfigDefaults = chatmodel.AgentConfigSettings{"model": model, "permission": json.RawMessage(`"read-only"`)}
			// 显式字段同样不能使控制命令变成配置写入入口。
			q.ConfigOptions = chatmodel.AgentConfigSettings{"permission": json.RawMessage(`"read-only"`)}
			q.ReconcileConfig = func(context.Context, []string) error { t.Fatal("非写入命令不能协调配置"); return nil }
			line := "/permission"
			switch scenario {
			case "invalid":
				line = "/plan nonsense"
			case "unknown":
				line = "/unknown"
			case "directory-failure":
				f.listFailure = true
			}
			result, err := r.Command(t.Context(), q, line)
			if scenario == "query" {
				if err != nil || result.Text != "preset workspace-write" || result.PermissionUpdated {
					t.Fatalf("读取改变了原生权限: %+v, %v", result, err)
				}
			} else if err == nil {
				t.Fatal("无效命令被接受")
			}
			if writes := dshConfigRegressionWrites(f.f); len(writes) != 0 {
				t.Fatalf("控制路径重放了配置: %v", writes)
			}
			if scenario != "query" && dshCountRPC(f.f, "commands/execute") != 0 {
				t.Fatal("无效命令发生了原生写入")
			}
		})
	}
}

func TestDSHCommandsPermissionAcceptsCompleteCatalogKey(t *testing.T) {
	for _, preset := range []string{"team restricted", "team\trestricted", "team　restricted", strings.Repeat("p", 160)} {
		t.Run(preset, func(t *testing.T) {
			f, r, q := dshPermissionSafetyFixture(t)
			f.permissionPresets = []string{"workspace-write", preset}
			cleared := false
			q.ReconcileConfig = func(ctx context.Context, invalid []string) error {
				if ctx.Err() != nil || len(invalid) != 1 || invalid[0] != "permission" || dshCountRPC(f.f, "commands/execute") != 0 {
					t.Fatal("必须在执行前清除旧 permission 覆盖")
				}
				cleared = true
				return nil
			}
			result, err := r.Command(t.Context(), q, "/permission "+preset)
			if err != nil || !cleared || !result.PermissionUpdated || !result.PermissionPersistable || result.PermissionValue != preset || dshCountRPC(f.f, "commands/execute") != 1 {
				t.Fatalf("完整目录键未执行: %+v, %v", result, err)
			}
		})
	}
	f, r, q := dshPermissionSafetyFixture(t)
	q.ReconcileConfig = func(context.Context, []string) error { t.Fatal("目录外的 key 不得清除配置"); return nil }
	if _, err := r.Command(t.Context(), q, "/permission read-only extra"); !errors.Is(err, ErrDSHCommandRejected) || dshCountRPC(f.f, "commands/execute") != 0 {
		t.Fatalf("目录外 key 未在执行前拒绝: %v", err)
	}
}

func TestDSHCommandsPermissionCheckpointBlocksExecution(t *testing.T) {
	for _, scenario := range []string{"save-failure", "cancel", "revoked"} {
		t.Run(scenario, func(t *testing.T) {
			f, r, q := dshPermissionSafetyFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			revoked := false
			q.BeforeTranscript = func(ctx context.Context) error {
				if revoked {
					return errors.New("access revoked")
				}
				return ctx.Err()
			}
			q.ReconcileConfig = func(context.Context, []string) error {
				switch scenario {
				case "save-failure":
					return errors.New("save failed")
				case "cancel":
					cancel()
				case "revoked":
					revoked = true
				}
				return nil
			}
			if _, err := r.Command(ctx, q, "/permission read-only"); err == nil || dshCountRPC(f.f, "commands/execute") != 0 {
				t.Fatalf("检查点失败后仍执行: %v", err)
			}
		})
	}
}

func TestDSHCommandsPermissionFailureKeepsOverrideInvalidated(t *testing.T) {
	for _, scenario := range []string{"HTTP", "missing-log", "business-partial", "models-readback", "projection-missing", "projection-null", "projection-empty", "projection-type", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			f, r, q := dshPermissionSafetyFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
			defer cancel()
			model, _ := json.Marshal(dshModelID("fixture", "second"))
			saved := chatmodel.AgentConfigSettings{"permission": json.RawMessage(`"danger-full-access"`), "model": model}
			q.ConfigDefaults = saved
			q.ReconcileConfig = func(ctx context.Context, invalid []string) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				for _, key := range invalid {
					delete(saved, key)
				}
				return nil
			}
			f.httpFailure = scenario == "HTTP"
			f.noLogs = scenario == "missing-log"
			f.commandResult = func(_ string, _ string, _ *chatmodel.SlashCommandInput) (string, string, bool) {
				f.permission = "read-only"
				switch scenario {
				case "business-partial":
					return "permission partly changed", "error", true
				case "models-readback":
					f.modelsFailure = true
				case "projection-missing":
					f.projectionOverride = json.RawMessage(`{"kind":"sequenced","values":{}}`)
				case "projection-null":
					f.projectionOverride = json.RawMessage(`{"kind":"sequenced","values":{"permissions":{"currentValue":null}}}`)
				case "projection-empty":
					f.projectionOverride = json.RawMessage(`{"kind":"sequenced","values":{"permissions":{"currentValue":""}}}`)
				case "projection-type":
					f.projectionOverride = json.RawMessage(`{"kind":"sequenced","values":{"permissions":{"currentValue":42}}}`)
				case "cancel":
					cancel()
				}
				return "preset read-only", "success", true
			}
			result, err := r.Command(ctx, q, "/permission read-only")
			if err == nil || result.PermissionUpdated || len(saved["permission"]) != 0 || len(saved["model"]) == 0 || dshCountRPC(f.f, "commands/execute") != 1 || dshCountRPC(f.f, "session/prompt") != 0 {
				t.Fatalf("失败路径恢复了旧覆盖或重试: result=%+v saved=%v err=%v", result, saved, err)
			}
			f.f.mu.Lock()
			f.modelsFailure = false
			f.projectionOverride = nil
			f.f.mu.Unlock()
			// 超时可能关闭 transport；使用同一私有宿主的新连接验证后续准备。
			next := f.f.runner(t)
			if _, err := next.Prepare(t.Context(), q); err != nil {
				t.Fatalf("失败后重新准备失败: %v", err)
			}
			if dshCountRPC(f.f, "permissionPresets/set") != 0 {
				t.Fatal("后续准备重放了旧的宽权限")
			}
		})
	}
}
