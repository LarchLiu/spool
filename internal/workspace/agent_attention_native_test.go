package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

func TestAttentionNativeConnectorsResumeAfterProcessRelease(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires POSIX process fixture")
	}
	localSessionHomes(t)
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex, chatmodel.BackendAntigravity} {
		t.Run(string(backend), func(t *testing.T) {
			for _, server := range []string{localAgentServer, "remote"} {
				t.Run(server, func(t *testing.T) {
					fixture := agentfixture.New(t)
					cli := newTestRunner(t)
					cli.ConfigureBinaries(map[chatmodel.Backend]string{backend: fixture.Binary})
					var runner agent.AgentRunner = cli
					if backend.IsACP() {
						profile := agent.AntigravityProfile(fixture.Binary)
						profile.Args = []string{"--spool-acp-fixture"}
						profile.Env = []string{"HOME=" + fixture.Directory, "SPOOL_TEST_ACP_RESUME=1", "SPOOL_TEST_ACP_SESSION=attention-acp-session"}
						acp, err := agent.NewACPRunner(profile)
						if err != nil {
							t.Fatal(err)
						}
						runner = agent.NewRunner(cli, acp)
					}
					var m federationCodeModeFixture
					var worker *App
					if server == localAgentServer {
						m = newLocalDelegationCapabilityFixture(t, runner)
						m.peer, worker = localAgentServer, m.a
					} else {
						f := remoteFixtureForTest(t, runner)
						m, worker = newFederationCodeModeFixture(t, f), f.b
					}
					if err := worker.store.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true, Version: "1.5.29", Executable: fixture.Binary, Catalog: fixtureCatalog()}); err != nil {
						t.Fatal(err)
					}
					m.direct = true
					var task remoteAgentMCPTask
					if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{"server": m.peer, "project": m.project, "agent": backend, "message": "fixture-attention-worker", "request_id": chatmodel.NewID()}, allowFederationCodeMode).data(t), &task); err != nil || task.ID == "" {
						t.Fatalf("native delegate: %+v %v", task, err)
					}
					path := filepath.Join(fixture.Directory, "fixture-attention-events.jsonl")
					deadline := time.Now().Add(12 * time.Second)
					var item agentAttention
					var firstPID int
					for {
						data, _ := os.ReadFile(path)
						line := strings.Split(strings.TrimSpace(string(data)), "\n")[0]
						var event struct {
							PID    int            `json:"pid"`
							Result agentAttention `json:"result"`
						}
						if json.Unmarshal([]byte(line), &event) == nil && event.Result.ID != "" {
							process, err := os.FindProcess(event.PID)
							if err == nil && process.Signal(syscall.Signal(0)) != nil {
								process.Release()
								item, firstPID = event.Result, event.PID
								break
							}
							if process != nil {
								process.Release()
							}
						}
						if time.Now().After(deadline) {
							chat, _ := worker.store.getSession(task.Conversation)
							t.Fatalf("native process was not released while waiting: backend=%s events=%s chat=%+v", backend, data, chat)
						}
						time.Sleep(10 * time.Millisecond)
					}
					turn, ok := worker.store.runtimeTurn(task.Conversation)
					if !ok || turn.ID != task.TurnID || turn.Status != chatmodel.StatusRunning {
						t.Fatalf("native exit ended the application turn: %+v", turn)
					}
					if item.Answer != nil {
						t.Fatal("unanswered question acquired an answer")
					}
					if _, err := m.a.respondAgentAttention(t.Context(), m.identity, m.origin, nil, agentAttentionRespond{Server: m.peer, agentAttentionTarget: agentAttentionTarget{ID: item.ID, TaskID: item.TaskID, TurnID: item.TurnID}, Text: "Keep the existing result"}); err != nil {
						t.Fatal(err)
					}
					waitAttentionExecutions(t, worker)
					stored := storedAttention(t, m.a, item.ID)
					if stored.State != attentionAcked || stored.Answer == nil || stored.Answer.ReadAt == 0 || stored.Answer.ProcessedAt == 0 || stored.SystemResumes != 1 {
						var prompts []any
						for _, log := range agentfixture.Log(t, fixture.Directory) {
							if log["method"] == "user" {
								value, _ := log["value"].(map[string]any)
								prompts = append(prompts, value["message"])
							}
						}
						t.Fatalf("native continuation did not acknowledge: %+v prompts=%+v", stored, prompts)
					}
					data, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					lines := strings.Split(strings.TrimSpace(string(data)), "\n")
					var resumed struct {
						Operation string         `json:"operation"`
						PID       int            `json:"pid"`
						Result    agentAttention `json:"result"`
					}
					if len(lines) != 2 || json.Unmarshal([]byte(lines[1]), &resumed) != nil || resumed.Operation != "attention.ack" || resumed.PID == firstPID || resumed.Result.TurnID != task.TurnID {
						t.Fatalf("expected two real processes in the same application turn: %s", data)
					}
					logs := agentfixture.Log(t, fixture.Directory)
					for _, log := range logs {
						if log["method"] == "thread/resume" && agentfixture.NestedString(log, "value", "params", "threadId") != "native-session-123" {
							t.Fatal("Codex resumed a different native session")
						}
						if log["method"] == "session/resume" && agentfixture.NestedString(log, "params", "sessionId") != "attention-acp-session" {
							t.Fatal("ACP resumed a different native session")
						}
					}
					if backend == chatmodel.BackendCodex && agentfixture.Count(t, fixture.Directory, "thread/resume") != 1 {
						t.Fatal("Codex did not resume its native thread")
					}
					if backend.IsACP() && (agentfixture.Count(t, fixture.Directory, "session/prompt") != 2 || agentfixture.Count(t, fixture.Directory, "session/resume") != 1) {
						t.Fatal("ACP did not resume its native session")
					}
					if backend == chatmodel.BackendClaude {
						resumedNative := false
						for _, log := range logs {
							args, _ := log["args"].([]any)
							for i, value := range args {
								if value == "--resume" {
									if i+1 >= len(args) || args[i+1] != "native-session-123" {
										t.Fatal("Claude resumed a different native session")
									}
									resumedNative = true
								}
							}
						}
						if !resumedNative {
							t.Fatal("Claude did not resume its native session")
						}
					}
				})
			}
		})
	}
}
