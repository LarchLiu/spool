package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	chatmodel "spool/internal/model"
)

func TestWorkReviewCodexPolicy(t *testing.T) {
	for _, key := range []string{"OPENAI_BASE_URL", "CODEX_OPENAI_BASE_URL", "CHATGPT_BASE_URL", "CODEX_CHATGPT_BASE_URL"} {
		t.Setenv(key, "")
	}
	const fresh = `"modelProvider":"openai","ephemeral":true,"turns":[]`
	for _, tc := range []struct {
		name, thread  string
		send, success bool
	}{
		{"approved receiver", fresh, true, true},
		{"changed receiver", `"modelProvider":"other","ephemeral":true,"turns":[]`, false, false},
		{"persistent thread", `"modelProvider":"openai","ephemeral":false,"turns":[]`, false, false},
		{"prior turns", `"modelProvider":"openai","ephemeral":true,"turns":[{"id":"prior-turn"}]`, false, false},
		{"missing facts", `"modelProvider":"openai"`, false, false},
		{"multiple-items", fresh, true, false}, {"file-change", fresh, true, false},
		{"conflicting-terminal", fresh, true, false}, {"compact-stream", fresh, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := meetingNotesRequest(t, chatmodel.BackendCodex)
			req.WorkReview = true
			req.Prompt = `{"files":[{"path":"a.txt","content":"` + tc.name + `"}]}`
			for name, content := range map[string]string{
				"fixture-config.json":              `{"model_provider":"openai","openai_base_url":"https://api.openai.com/v1","model_providers":{},"mcp_servers":{"fixture":{"command":"unused"}}}`,
				"fixture-applied-permissions.json": `{"modelProvider":"openai","thread":{"id":"native-session-123",` + tc.thread + `}}`,
			} {
				if err := os.WriteFile(filepath.Join(req.WorkingDirectory, name), []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			checked := false
			req.BeforeTranscript = func(context.Context) error {
				if checked || fixtureCount(t, req, "mcpServerStatus/list") != 1 || fixtureCount(t, req, "turn/start") != 0 {
					t.Fatal("授权检查未在隔离确认之后、输入提交之前发生")
				}
				checked = true
				return nil
			}
			result, err := newTestRunner(t).Run(t.Context(), req, nil)
			if !tc.send {
				if err == nil || checked || fixtureCount(t, req, "turn/start") != 0 {
					t.Fatalf("接收端或线程隔离未核实仍发送了正文: %v", err)
				}
				return
			}
			if !tc.success {
				if err == nil || !checked || fixtureCount(t, req, "turn/start") != 1 {
					t.Fatalf("冲突终稿或工具流未被拒绝: %v", err)
				}
				return
			}
			if err != nil || !checked || result.SessionID == "" || result.TurnID == "" || fixtureCount(t, req, "thread/start") != 1 || fixtureCount(t, req, "turn/start") != 1 {
				t.Fatalf("原生审核未完成: %+v %v", result, err)
			}
			for _, entry := range fixtureLog(t, req) {
				value, _ := entry["value"].(map[string]any)
				p, _ := value["params"].(map[string]any)
				switch entry["method"] {
				case "thread/resume":
					t.Fatal("审核复用了旧线程")
				case "thread/start":
					config := p["config"].(map[string]any)
					if p["ephemeral"] != true || p["sandbox"] != "read-only" || p["approvalPolicy"] != "never" || p["modelProvider"] != "openai" || config["openai_base_url"] != CodexWorkReviewReceiver || config["project_doc_max_bytes"] != float64(0) || len(p["dynamicTools"].([]any)) != 0 || config["web_search"] != "disabled" {
						t.Fatalf("隔离策略不完整: %+v", p)
					}
					for _, key := range []string{"features.shell_tool", "features.unified_exec", "features.hooks", "features.memories", "features.multi_agent", "features.code_mode", "skills.include_instructions", "mcp_servers.fixture.enabled"} {
						if config[key] != false {
							t.Fatalf("未关闭 %s", key)
						}
					}
				case "turn/start":
					schema := p["outputSchema"].(map[string]any)
					properties := schema["properties"].(map[string]any)
					input := p["input"].([]any)
					if len(input) != 1 || input[0].(map[string]any)["text"] != req.Prompt || schema["additionalProperties"] != false || len(schema["required"].([]any)) != 3 || properties["paths"] == nil || properties["status"] == nil || properties["basis"] == nil {
						t.Fatalf("审核输入或输出合同错误: %+v", p)
					}
				}
			}
		})
	}
}

func TestWorkReviewRejectsUnsafeRequestsBeforeSpawn(t *testing.T) {
	req := meetingNotesRequest(t, chatmodel.BackendCodex)
	req.WorkReview = true
	runner := newTestRunner(t)
	for _, change := range []func(*AgentRequest){
		func(r *AgentRequest) { r.Backend = chatmodel.BackendClaude }, func(r *AgentRequest) { r.Backend = chatmodel.BackendDSH }, func(r *AgentRequest) { r.Backend = chatmodel.BackendAntigravity },
		func(r *AgentRequest) { r.NotesOnly = false }, func(r *AgentRequest) { r.DialogueReview = true }, func(r *AgentRequest) { r.EphemeralNotes = true }, func(r *AgentRequest) { r.NativeSessionID = "old-session" }, func(r *AgentRequest) { r.MCP = &MCPServer{} }, func(r *AgentRequest) { r.BeforeTranscript = nil }, func(r *AgentRequest) { r.StageReadOnly = false }, func(r *AgentRequest) { r.ReapAfterTurn = false }, func(r *AgentRequest) { r.WritableDirectories = []string{r.WorkingDirectory} }, func(r *AgentRequest) { r.MeetingReceiver = CodexWorkReviewReceiver },
	} {
		bad := req
		change(&bad)
		if _, err := runner.Run(t.Context(), bad, nil); err == nil {
			t.Fatal("非隔离审核被接受")
		}
	}
	if _, err := os.Stat(filepath.Join(req.WorkingDirectory, "fixture-log.jsonl")); !os.IsNotExist(err) {
		t.Fatal("无效请求启动了进程")
	}
}
