package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	chatmodel "spool/internal/model"
)

func TestClaudeMCPClientTokenDoesNotShadowNativeSkill(t *testing.T) {
	body := map[string]any{"commands": []any{
		map[string]any{"name": "mcps", "aliases": []any{"inspect-mcps", "MCPs"}},
		map[string]any{"name": "other", "aliases": []any{"mcps", "other-alias"}},
	}}
	initial := claudeCommands(body)
	var token string
	for _, command := range initial {
		if command.NativeName == "mcps" {
			token = command.Name
		}
	}
	if token == "" || !strings.HasPrefix(token, "skill:mcps:") {
		t.Fatal("同名原生命令未消歧", initial)
	}
	// 原生已经使用同一 token 时，不能覆盖该命令或它的别名。
	body["commands"] = append(body["commands"].([]any), map[string]any{"name": token})
	commands := claudeCommands(body)
	command, ok := chatmodel.FindSlashCommand(commands, "inspect-mcps")
	if !ok || command.Name != token+":2" || command.NativeName != "mcps" {
		t.Fatal("消歧 token 覆盖了原生命令", commands)
	}
	for _, name := range []string{"mcps", "MCPs"} {
		if _, ok := chatmodel.FindSlashCommand(commands, name); ok {
			t.Fatal("本地命令名称仍可作为原生别名", name)
		}
	}
	menu := claudeMenuCommands(body, map[string]any{"skills": []any{map[string]any{"name": "mcps", "source": "project", "state": "on", "advertised": true}}})
	skill, ok := chatmodel.FindSlashCommand(menu, command.Name)
	if !ok || skill.Kind != "skill" || skill.DisplayName != "mcps" || skill.Scope != "repo" {
		t.Fatal("消歧后丢失 Skill 元数据", menu)
	}
	body["commands"].([]any)[0], body["commands"].([]any)[1] = body["commands"].([]any)[1], body["commands"].([]any)[0]
	if !reflect.DeepEqual(commands, claudeCommands(body)) {
		t.Fatal("原生目录顺序影响 token")
	}
	wire, err := json.Marshal(skill)
	if err != nil || strings.Contains(string(wire), "NativeName") || strings.Contains(string(wire), "nativeName") {
		t.Fatal("内部原生命令映射泄露到 API", string(wire), err)
	}
}

func TestNativeMCPSkillUsesDisambiguatedDiscoveryToken(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude} {
		t.Run(string(backend), func(t *testing.T) {
			request := newAgentFixture(t, backend)
			if backend == chatmodel.BackendCodex {
				writeFixtureSkills(t, request, []any{fixtureSkill("mcps", "/skills/mcps/SKILL.md", "repo")})
			} else if err := os.WriteFile(filepath.Join(request.WorkingDirectory, "fixture-native-mcps"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			runner := newTestRunner(t)
			runner.ConfigureBinaries(map[chatmodel.Backend]string{backend: request.Binary})
			catalog, err := runner.PermissionModes(t.Context(), backend, request.WorkingDirectory)
			if err != nil {
				t.Fatal(err)
			}
			var token string
			for _, command := range catalog.Commands {
				if command.Kind == "skill" && strings.HasPrefix(command.Name, "skill:mcps:") {
					token = command.Name
				}
			}
			if token == "" {
				t.Fatal("发现未返回可调用的独立 Skill token", catalog.Commands)
			}
			request.Prompt = "/" + token + " Inspect native MCPs"
			runFixture(t, runner, request)
			for _, entry := range fixtureLog(t, request) {
				value, _ := entry["value"].(map[string]any)
				if backend == chatmodel.BackendClaude && entry["method"] == "user" {
					message := value["message"].(map[string]any)
					if message["content"] != "/mcps Inspect native MCPs" {
						t.Fatal("Claude 未恢复原生 Skill 命令", message)
					}
					return
				}
				if backend == chatmodel.BackendCodex && entry["method"] == "turn/start" {
					input := value["params"].(map[string]any)["input"].([]any)
					if len(input) != 2 || input[0].(map[string]any)["text"] != "Inspect native MCPs" || !reflect.DeepEqual(input[1], map[string]any{"type": "skill", "name": "mcps", "path": "/skills/mcps/SKILL.md"}) {
						t.Fatal("Codex 未按原生名称及路径调用 Skill", input)
					}
					return
				}
			}
			t.Fatal("Skill 未进入原生传输")
		})
	}
}
