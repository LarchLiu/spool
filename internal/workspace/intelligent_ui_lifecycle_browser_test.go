package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// 只控制 provider 输出节奏；消息、停止、引导、历史读取与浏览器渲染均走生产路径。
// 原生记录属于每次测试的私有 CLAUDE_CONFIG_DIR，不调用外部推理服务。
type intelligentUILifecycleRunner struct {
	fakeRunner
	finish chan struct{}
	steers chan agent.SteerRequest
}

func (r *intelligentUILifecycleRunner) Steer(ctx context.Context, request agent.SteerRequest) error {
	select {
	case r.steers <- request:
		return agent.ErrSteerPending
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *intelligentUILifecycleRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	id, path := request.NativeSessionID, request.NativeSessionPath
	if id == "" || path == "" {
		return agent.AgentResult{}, fmt.Errorf("lifecycle fixture requires its private native history")
	}
	parent := ""
	data, err := os.ReadFile(path)
	if err != nil {
		return agent.AgentResult{}, err
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		var record struct {
			UUID string `json:"uuid"`
		}
		if json.Unmarshal(line, &record) == nil && record.UUID != "" {
			parent = record.UUID
		}
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return agent.AgentResult{}, err
	}
	defer file.Close()
	encoder := json.NewEncoder(file)
	write := func(role, uuid, promptID, text string) error {
		message := map[string]any{"role": role, "content": text}
		if role == "assistant" {
			message["content"] = []any{map[string]any{"type": "text", "text": text}}
			message["id"], message["model"], message["stop_reason"] = uuid, "fixture-model", "end_turn"
		}
		err := encoder.Encode(map[string]any{
			"type": role, "uuid": uuid, "parentUuid": parent, "promptId": promptID,
			"sessionId": id, "cwd": request.WorkingDirectory,
			"timestamp": time.Now().UTC().Format(time.RFC3339Nano), "message": message,
		})
		if err == nil {
			parent = uuid
			err = file.Sync()
		}
		return err
	}
	promptID := chatmodel.NewID()
	if err := write("user", promptID, promptID, request.Prompt); err != nil {
		return agent.AgentResult{}, err
	}
	for _, event := range []agent.AgentEvent{
		{Type: "session", SessionID: id, WorkingDirectory: request.WorkingDirectory},
		{Type: "turn", TurnID: promptID},
		{Type: "model", Model: "fixture-model"},
	} {
		if err := emit(event); err != nil {
			return agent.AgentResult{}, err
		}
	}
	// 每轮和每次引导使用完全相同的块源码与 key，以检出 scope 串值。
	const closed = "```intelligent-ui\nexport default function Controls() {\nconst [count, setCount] = useValue(\"count\", 4);\nreturn <Card title=\"生命周期控制\"><Text>{\"计数: \" + count}</Text><Button label=\"+1\" onClick={() => setCount(count + 1)} /></Card>;\n}\n```\n\n"
	const open = "```intelligent-ui\nexport default function More() { return <Card title=\"后续块\"><Text>已完成后续块</Text></Card>; }\n"
	const tail = "```\n"
	text, messageID := closed+open, chatmodel.NewID()
	emitText := func(delta string) error {
		return emit(agent.AgentEvent{Type: "delta", Text: delta, Part: &chatmodel.Part{
			ID: messageID, Role: "assistant", Kind: "text", TextOrigin: chatmodel.TextOriginModel,
		}})
	}
	if err := emitText(text); err != nil {
		return agent.AgentResult{}, err
	}
	steered := 0
	for {
		select {
		case <-ctx.Done():
			if err := write("assistant", messageID, promptID, text); err != nil {
				return agent.AgentResult{}, err
			}
			if err := write("user", chatmodel.NewID(), promptID, "[Request interrupted by user]"); err != nil {
				return agent.AgentResult{}, err
			}
			return agent.AgentResult{SessionID: id, TurnID: promptID, Text: text, Steered: steered}, ctx.Err()
		case <-r.finish:
			text += tail
			if err := write("assistant", messageID, promptID, text); err != nil {
				return agent.AgentResult{}, err
			}
			if err := emitText(tail); err != nil {
				return agent.AgentResult{}, err
			}
			return agent.AgentResult{SessionID: id, TurnID: promptID, Text: text, Steered: steered}, nil
		case steer := <-r.steers:
			if err := write("assistant", messageID, promptID, text); err != nil {
				return agent.AgentResult{}, err
			}
			// Claude 将运行中的引导写为 queued_command attachment，仍属于原生同一回合。
			steerID := chatmodel.NewID()
			if err := encoder.Encode(map[string]any{
				"type": "attachment", "uuid": steerID, "parentUuid": parent, "promptId": promptID,
				"sessionId": id, "timestamp": time.Now().UTC().Format(time.RFC3339Nano),
				"attachment": map[string]any{"type": "queued_command", "commandMode": "prompt", "prompt": steer.Prompt, "origin": map[string]any{"kind": "human"}},
			}); err != nil {
				return agent.AgentResult{}, err
			}
			parent = steerID
			if err := file.Sync(); err != nil {
				return agent.AgentResult{}, err
			}
			if err := emit(agent.AgentEvent{Type: "steered", SteerID: steer.ID, Part: &chatmodel.Part{InputID: steerID}}); err != nil {
				return agent.AgentResult{}, err
			}
			steered++
			text, messageID = closed+open, chatmodel.NewID()
			if err := emitText(text); err != nil {
				return agent.AgentResult{}, err
			}
		}
	}
}

func TestIntelligentUILifecycleBrowser(t *testing.T) {
	chrome := os.Getenv("CHROME_BIN")
	if chrome == "" {
		t.Skip("set CHROME_BIN to run the real-browser Intelligent UI lifecycle smoke")
	}
	localSessionHomes(t)
	store := testStore(t)
	user := testUser(t, store, "viewer")
	project := testProject(t, store, user)
	if err := store.saveAgent(AgentInfo{Backend: chatmodel.BackendClaude, Enabled: true, Installed: true}); err != nil {
		t.Fatal(err)
	}
	chat, err := store.CreateChat(user.ID, project.ID, chatmodel.BackendClaude)
	if err != nil {
		t.Fatal(err)
	}
	// 长会话使用原生历史而非直接注入 UI；保留短小可见操作路径。
	writer := &historyRunner{}
	const nativeID = "11111111-1111-4111-8111-111111111111"
	for index := 0; index < 16; index++ {
		_, err := writer.Run(t.Context(), agent.AgentRequest{
			Backend: chatmodel.BackendClaude, NativeSessionID: nativeID,
			WorkingDirectory: project.Path, Prompt: fmt.Sprintf("历史问题 %02d %s", index, strings.Repeat("上下文 ", 40)),
		}, func(agent.AgentEvent) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "-"+strings.ReplaceAll(strings.TrimPrefix(project.Path, "/"), "/", "-"), nativeID+".jsonl")
	if err := store.SetNativeSessionPath(chat.ID, nativeID, path); err != nil {
		t.Fatal(err)
	}
	other, err := store.CreateChat(user.ID, project.ID, chatmodel.BackendClaude)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE sessions SET title='另一会话' WHERE id=?`, other.ID); err != nil {
		t.Fatal(err)
	}
	runner := &intelligentUILifecycleRunner{finish: make(chan struct{}, 1), steers: make(chan agent.SteerRequest, 1)}
	app := NewApp(store, runner, "", "")
	cookie, _ := loginRequest(t, app, user.Username)
	report := runIntelligentUIBrowserProbe(t, chrome, app, cookie, chat.ID, "testdata/intelligent-ui-lifecycle-browser.js", func(step string) bool {
		if step != "finish" {
			return false
		}
		select {
		case runner.finish <- struct{}{}:
			return true
		default:
			return false
		}
	})
	for _, field := range []string{"longHistoryLoaded", "stoppedFallsBackToSource", "retryUsesFreshState", "completedKeepsState", "steeringUsesFreshState", "previousResponseNotExecutable", "chatSwitchClearsState", "workspaceSurvivedChatSwitch"} {
		if ok, _ := report[field].(bool); !ok {
			t.Errorf("expected %s=true, got %#v", field, report[field])
		}
	}
}
