package workspace

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

func workPendingNativeParent(t *testing.T, runner agent.AgentRunner, backend chatmodel.Backend, executable string) (*App, authIdentity, chatmodel.Session) {
	t.Helper()
	store := testStore(t)
	user := testUser(t, store, "work-native-user")
	project := testProject(t, store, user)
	writeSessionFile(t, project.Path, "artifact.txt", "Exact native artifact")
	if err := store.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true, Version: "1.5.29", Executable: executable, Catalog: fixtureCatalog()}); err != nil {
		t.Fatal(err)
	}
	chat, err := store.CreateChat(user.ID, project.ID, backend)
	if err != nil {
		t.Fatal(err)
	}
	_, identity, err := store.login(user.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp(store, runner, "", "")
	t.Cleanup(func() { _ = app.Close() })
	return app, identity, chat
}

func requireWorkPendingNativeHandoff(t *testing.T, app *App, identity authIdentity, chat chatmodel.Session) agentWorkSubmission {
	t.Helper()
	var body string
	if err := app.store.db.QueryRow(`SELECT body FROM agent_work_submissions WHERE origin_chat=?`, chat.ID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	var submission agentWorkSubmission
	if err := json.Unmarshal([]byte(body), &submission); err != nil {
		t.Fatal(err)
	}
	value, err := app.agentWorkHuman(t.Context(), identity, agentWorkHumanRequest{OriginChat: chat.ID, Operation: "review", SubmissionID: submission.ID})
	if err != nil {
		t.Fatal(err)
	}
	review := value.(agentWorkHumanReview)
	if review.AcceptanceState != "pending_acceptance" || !review.HandedBack || review.Review.ExecutionStatus != "parent_execution_available" || review.Review.OrdinaryEligible || review.Review.Checks[0].Status != "missing" {
		t.Fatalf("native finish lost pending acceptance or invented evidence: %+v", review)
	}
	var handoffs, inputs, decisions int
	if err := app.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_acceptance_handoffs WHERE origin_chat=? AND state='handed_back'`, chat.ID).Scan(&handoffs); err != nil || handoffs != 1 {
		t.Fatalf("native handoff count: %d (%v)", handoffs, err)
	}
	if err := app.store.db.QueryRow(`SELECT COUNT(*) FROM turn_native_prompts WHERE session_id=?`, chat.ID).Scan(&inputs); err != nil || inputs != 1 {
		t.Fatalf("native continuation count: %d (%v)", inputs, err)
	}
	if err := app.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_acceptances WHERE origin_chat=?`, chat.ID).Scan(&decisions); err != nil || decisions != 0 {
		t.Fatalf("native pending work was auto-accepted: %d (%v)", decisions, err)
	}
	return submission
}

func TestWorkPendingAcceptanceNativeConnectorsContinueOnceAndHandBack(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires POSIX native protocol fixtures")
	}
	localSessionHomes(t)
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex, chatmodel.BackendAntigravity} {
		t.Run(string(backend), func(t *testing.T) {
			fixture := agentfixture.New(t)
			cli := newTestRunner(t)
			cli.ConfigureBinaries(map[chatmodel.Backend]string{backend: fixture.Binary})
			var runner agent.AgentRunner = cli
			if backend.IsACP() {
				profile := agent.AntigravityProfile(fixture.Binary)
				profile.Args = []string{"--spool-acp-fixture"}
				profile.Env = []string{"HOME=" + fixture.Directory, "SPOOL_TEST_ACP_RESUME=1", "SPOOL_TEST_ACP_SESSION=work-acp-session"}
				acp, err := agent.NewACPRunner(profile)
				if err != nil {
					t.Fatal(err)
				}
				runner = agent.NewRunner(cli, acp)
			}
			app, identity, chat := workPendingNativeParent(t, runner, backend, fixture.Binary)
			ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), agentIdentityKey{}, identity), 40*time.Second)
			defer cancel()
			result, err := app.runTurn(ctx, chat.ID, "fixture-work-parent agent="+string(backend), nil)
			if err != nil {
				t.Fatalf("native pending work flow failed: %+v (%v)", result, err)
			}
			submission := requireWorkPendingNativeHandoff(t, app, identity, chat)
			data, err := os.ReadFile(filepath.Join(fixture.Directory, "fixture-work-events.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) != 2 || !strings.Contains(lines[0], "work.acceptance-flow") || !strings.Contains(lines[1], "work.review_candidate") || !strings.Contains(lines[1], submission.ID) {
				t.Fatalf("native flow did not read exact pending candidate once: %s", data)
			}
			// 父回合未等待外部事件，存活进程可以原地续接；验证实际输入身份而非强求 resume RPC。
			expectedSession, inputMethod, createMethod := "native-session-123", "user", ""
			if backend == chatmodel.BackendCodex {
				inputMethod, createMethod = "turn/start", "thread/start"
			} else if backend.IsACP() {
				expectedSession, inputMethod, createMethod = "work-acp-session", "session/prompt", "session/new"
			}
			if result.SessionID != expectedSession {
				t.Fatalf("native result changed session: %q", result.SessionID)
			}
			logs := agentfixture.Log(t, fixture.Directory)
			inputs, creates, spawns := 0, 0, 0
			var inputPID any
			for _, log := range logs {
				method := log["method"]
				if method == "spawn" {
					spawns++
				}
				if method == createMethod {
					creates++
				}
				if method != inputMethod {
					continue
				}
				nativeID := agentfixture.NestedString(log, "value", "session_id")
				if backend == chatmodel.BackendCodex {
					nativeID = agentfixture.NestedString(log, "value", "params", "threadId")
				} else if backend.IsACP() {
					nativeID = agentfixture.NestedString(log, "params", "sessionId")
				}
				// Claude 首次输入在原生 session 创建前可以为空，续接必须携带已核实 ID。
				if nativeID != expectedSession && !(backend == chatmodel.BackendClaude && inputs == 0 && nativeID == "") {
					t.Fatalf("native input %d changed session: %q", inputs, nativeID)
				}
				if inputs == 0 {
					inputPID = log["pid"]
				} else if inputPID != log["pid"] {
					t.Fatal("pending acceptance unexpectedly replaced the live native process")
				}
				inputs++
			}
			if inputs != 2 || spawns != 1 || createMethod != "" && creates != 1 {
				t.Fatalf("native continuation counts: inputs=%d creates=%d spawns=%d", inputs, creates, spawns)
			}
		})
	}
}
