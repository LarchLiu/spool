package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func TestDSHCommandsPermissionFailureDoesNotRestoreSavedChoice(t *testing.T) {
	for _, scenario := range []string{"readback", "partial", "HTTP", "cancel", "before-checkpoint-conflict", "after-checkpoint-conflict"} {
		t.Run(scenario, func(t *testing.T) {
			s, _, chat, runner, request := dshCommandsHarness(t)
			model, _ := json.Marshal(`["fixture","first"]`)
			if err := s.saveAgentConfigChoices(chat.ID, chatmodel.AgentConfigSettings{"permission": json.RawMessage(`"danger-full-access"`), "model": model}); err != nil {
				t.Fatal(err)
			}
			attempts := 0
			runner.commandHandler = func(ctx context.Context, q agent.AgentRequest, _ string) (agent.DSHCommandResult, error) {
				if q.ReconcileConfig == nil {
					t.Fatal("缺少写入检查点")
				}
				if scenario == "before-checkpoint-conflict" {
					if err := s.saveAgentConfigChoices(chat.ID, chatmodel.AgentConfigSettings{"permission": json.RawMessage(`"workspace-write"`), "model": model}); err != nil {
						t.Fatal(err)
					}
				}
				if err := q.ReconcileConfig(ctx, []string{"permission"}); err != nil {
					return agent.DSHCommandResult{}, err
				}
				checkpoint, err := s.agentConfigChoices(chat.ID)
				if err != nil || len(checkpoint["permission"]) != 0 || string(checkpoint["model"]) != string(model) {
					t.Fatalf("执行前未只清除旧权限: %v, %v", checkpoint, err)
				}
				attempts++
				if scenario == "after-checkpoint-conflict" {
					if err := s.saveAgentConfigChoices(chat.ID, chatmodel.AgentConfigSettings{"permission": json.RawMessage(`"workspace-write"`), "model": model}); err != nil {
						t.Fatal(err)
					}
					return agent.DSHCommandResult{CommandID: "permission-command", PermissionUpdated: true, PermissionValue: "read-only", PermissionPersistable: true}, nil
				}
				if scenario == "cancel" {
					return agent.DSHCommandResult{}, context.Canceled
				}
				return agent.DSHCommandResult{CommandID: "permission-command"}, errors.New("native permission result failed: " + scenario)
			}
			response := request("POST", "/api/chats/"+chat.ID+"/commands", `{"command":"/permission read-only"}`)
			if response.Code == http.StatusOK {
				t.Fatal("失败的命令被报告成功")
			}
			if scenario == "before-checkpoint-conflict" && attempts != 0 || scenario != "before-checkpoint-conflict" && attempts != 1 {
				t.Fatalf("失败路径重试或跳过执行: %d", attempts)
			}
			saved, err := s.agentConfigChoices(chat.ID)
			if err != nil || string(saved["model"]) != string(model) {
				t.Fatalf("改动了无关模型覆盖: %v, %v", saved, err)
			}
			if scenario == "before-checkpoint-conflict" || scenario == "after-checkpoint-conflict" {
				if string(saved["permission"]) != `"workspace-write"` {
					t.Fatalf("覆盖了并发选择: %v", saved)
				}
			} else if len(saved["permission"]) != 0 {
				t.Fatalf("失败后恢复了旧权限: %v", saved)
			}
		})
	}
}

func TestDSHCommandsRejectedPermissionKeepsSavedChoice(t *testing.T) {
	s, _, chat, runner, request := dshCommandsHarness(t)
	if err := s.saveAgentConfigChoices(chat.ID, chatmodel.AgentConfigSettings{"permission": json.RawMessage(`"read-only"`)}); err != nil {
		t.Fatal(err)
	}
	runner.commandHandler = func(context.Context, agent.AgentRequest, string) (agent.DSHCommandResult, error) {
		return agent.DSHCommandResult{}, agent.ErrDSHCommandRejected
	}
	response := request("POST", "/api/chats/"+chat.ID+"/commands", `{"command":"/permission unknown preset"}`)
	saved, err := s.agentConfigChoices(chat.ID)
	if response.Code != http.StatusBadRequest || err != nil || string(saved["permission"]) != `"read-only"` {
		t.Fatalf("拒绝的命令改变了保存权限: status=%d saved=%v err=%v", response.Code, saved, err)
	}
}
