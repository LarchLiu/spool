package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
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

func TestDSHCommandsDiscoveryErrorContract(t *testing.T) {
	for _, scenario := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"invalid-catalog", fmt.Errorf("private native catalog detail: %w", agent.ErrDSHCommandCatalogInvalid), http.StatusBadGateway, "invalid_permission_catalog"},
		{"source-rejected", fmt.Errorf("private native source detail: %w", agent.ErrDSHCommandSourceRejected), http.StatusConflict, "dsh_source_rejected"},
		{"transport", errors.New("private native transport detail"), http.StatusServiceUnavailable, "permission_discovery_unavailable"},
		{"deadline", context.DeadlineExceeded, http.StatusServiceUnavailable, "permission_discovery_unavailable"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			_, _, chat, runner, request := dshCommandsHarness(t)
			path := "/api/permissions?project_id=" + chat.ProjectID + "&backend=deepseek-harness&chat_id=" + chat.ID
			runner.catalogErr = scenario.err
			w := request("GET", path, "")
			var failure struct {
				Code     string          `json:"code"`
				Error    string          `json:"error"`
				Commands json.RawMessage `json:"commands"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &failure); err != nil || w.Code != scenario.status || failure.Code != scenario.code || failure.Error == "" || len(failure.Commands) != 0 {
				t.Fatalf("目录失败契约不匹配: status=%d body=%s err=%v", w.Code, w.Body.String(), err)
			}
			if strings.Contains(w.Body.String(), "private native") || runner.catalogReads != 1 || runner.prepares != 0 || len(runner.commands) != 0 || len(runner.prompts) != 0 {
				t.Fatal("目录失败泄漏原生细节或触发准备、执行", w.Body.String())
			}

			// 显式再次 GET 可以恢复；失败必须释放只读 lease，不能重放 Prepare 或命令。
			runner.catalogErr = nil
			runner.commandsReady = true
			w = request("GET", path, "")
			var catalog struct {
				CommandsReady bool            `json:"commands_ready"`
				Commands      json.RawMessage `json:"commands"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &catalog); err != nil || w.Code != http.StatusOK || !catalog.CommandsReady || len(catalog.Commands) == 0 {
				t.Fatalf("显式目录重读未恢复: status=%d body=%s err=%v", w.Code, w.Body.String(), err)
			}
			if runner.catalogReads != 2 || runner.prepares != 0 || len(runner.commands) != 0 || len(runner.prompts) != 0 {
				t.Fatal("显式目录重读不能触发写操作")
			}
		})
	}
}
