package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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

// 原生父进程和两个原生 Worker 都经生产 Runner/HTTP MCP，不替换业务 dispatcher。
func runWorkNativeFull(t *testing.T, app *App, identity authIdentity, chat chatmodel.Session, input string) agent.AgentResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), agentIdentityKey{}, identity), 45*time.Second)
	type outcome struct {
		result agent.AgentResult
		err    error
	}
	result, finished := make(chan outcome, 1), make(chan struct{})
	go func() {
		defer close(finished)
		value, err := app.runTurn(ctx, chat.ID, input, nil)
		result <- outcome{value, err}
	}()
	defer func() { cancel(); <-finished }()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	answered := make(map[string]bool)
	for {
		select {
		case out := <-result:
			if out.err != nil {
				t.Fatalf("原生完整工作链失败: %v (%+v)", out.err, out.result)
			}
			if len(answered) != 2 {
				t.Fatalf("新增委派与返修未各自确认: %d (%+v)", len(answered), out.result)
			}
			return out.result
		case <-ticker.C:
			app.liveMu.Lock()
			live := app.live[chat.ID]
			pending := live.PendingApproval
			app.liveMu.Unlock()
			if pending == nil || answered[pending.ID] {
				continue
			}
			if pending.Kind != "permission" || !strings.Contains(pending.Title, "Delegate") {
				t.Fatalf("完整链请求了范围外批准: %+v", pending)
			}
			decision := ""
			if len(pending.Decisions) == 3 {
				decision = allowWorkTurn
			}
			stored, ok := app.store.getSession(chat.ID)
			if !ok {
				t.Fatal("原生父聊天丢失")
			}
			status, err := app.resolveChatApproval(stored, identity.User.ID, approvalInput{ID: pending.ID, TurnID: live.ID, Allow: true, Decision: decision})
			if err != nil || status != http.StatusOK {
				t.Fatalf("原生分享批准失败: %d (%v)", status, err)
			}
			answered[pending.ID] = true
		}
	}
}

func requireWorkNativeFull(t *testing.T, app *App, identity authIdentity, chat chatmodel.Session, result agent.AgentResult, data []byte, requireWorkerPIDs bool) {
	t.Helper()
	var flow struct {
		First, Task           remoteAgentMCPTask
		Old, Fresh            agentWorkCandidate
		Submission            agentWorkSubmission
		Rejection, Acceptance agentWorkAcceptance
		Check                 agentWorkHostCheck
		Reworks, LateReworks  agentWorkReworkPage
		Late                  agentWorkReview
	}
	full, workerPIDs := 0, make(map[int]bool)
	var reminderReviews []agentWorkReview
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var entry struct {
			Operation string
			PID       int
			Result    json.RawMessage
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Operation == "work.native-worker" {
			workerPIDs[entry.PID] = true
		}
		if entry.Operation == "work.review_candidate" {
			var review agentWorkReview
			if err := json.Unmarshal(entry.Result, &review); err != nil {
				t.Fatal(err)
			}
			reminderReviews = append(reminderReviews, review)
		}
		if entry.Operation != "work.acceptance-full" {
			continue
		}
		full++
		if err := json.Unmarshal(entry.Result, &flow); err != nil {
			t.Fatal(err)
		}
	}
	if full != 1 || requireWorkerPIDs && len(workerPIDs) != 2 || flow.First.ID == "" || flow.Task.ID == "" || flow.First.ID == flow.Task.ID || flow.First.TurnID == flow.Task.TurnID || flow.Old.ID == flow.Fresh.ID || flow.Old.Head == flow.Fresh.Head {
		t.Fatalf("完整链未使用两个独立原生 Worker 和候选: %s (%+v)", data, result)
	}
	if flow.Check.Status != "passed" || flow.Check.Source != "host_verified" || flow.Check.Request.CandidateID != flow.Fresh.ID || flow.Acceptance.Request.Decision != "accept" || flow.Rejection.Request.Decision != "reject" || len(flow.Reworks.Items) != 1 || !flow.Reworks.Items[0].Resolved || flow.Late.OrdinaryEligible || len(flow.LateReworks.Items) != 1 || flow.LateReworks.Items[0].Resolved {
		t.Fatalf("原生检查、接受或迟到失败没有闭合: %+v", flow)
	}
	oldChat, ok := app.store.getSession(flow.First.Conversation)
	if !ok {
		t.Fatal("原始 Worker 聊天丢失")
	}
	newChat, ok := app.store.getSession(flow.Task.Conversation)
	if !ok || oldChat.NativeSessionID == "" || newChat.NativeSessionID == "" || oldChat.NativeSessionID == newChat.NativeSessionID || result.SessionID == oldChat.NativeSessionID || result.SessionID == newChat.NativeSessionID {
		t.Fatalf("原生父/子会话身份混同: parent=%q old=%q new=%q", result.SessionID, oldChat.NativeSessionID, newChat.NativeSessionID)
	}
	value, err := app.agentWorkHuman(t.Context(), identity, agentWorkHumanRequest{Operation: "review", OriginChat: chat.ID, SubmissionID: flow.Submission.ID})
	if err != nil {
		t.Fatal(err)
	}
	review := value.(agentWorkHumanReview)
	if review.Review.OrdinaryEligible || !review.HandedBack || review.AcceptanceState != "pending_acceptance" || review.Review.UnresolvedReports != 1 {
		t.Fatalf("迟到失败未持久交回: %+v", review)
	}
	var tasks, handoffs int
	if err := app.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_assignments WHERE origin_chat=?`, chat.ID).Scan(&tasks); err != nil || tasks != 2 {
		t.Fatalf("原生重试重开 Worker: %d (%v)", tasks, err)
	}
	if err := app.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_acceptance_handoffs WHERE origin_chat=? AND state='handed_back'`, chat.ID).Scan(&handoffs); err != nil || handoffs != 1 {
		t.Fatalf("迟到失败的交回次数错误: %d (%v)", handoffs, err)
	}
	if requireWorkerPIDs {
		// 协议子进程不伪造 provider 历史；核对真实提醒输入触发的完整 MCP 审阅返回。
		if len(reminderReviews) != 1 || reminderReviews[0].SubmissionID != flow.Submission.ID {
			t.Fatalf("原生提醒未完整审阅同一待验收提交一次: %+v", reminderReviews)
		}
		return
	}
	stored, ok := app.store.getSession(chat.ID)
	if !ok {
		t.Fatal("原生父聊天丢失")
	}
	history, err := app.store.readHistoryContext(t.Context(), stored)
	if err != nil {
		t.Fatal(err)
	}
	reminders := 0
	for _, turn := range history.Turns {
		for _, part := range turn.Parts {
			if part.Role == "system" && part.Kind == "work_acceptance" {
				reminders++
			}
		}
	}
	if reminders != 1 {
		t.Fatalf("完整链未在原生历史持久保留一次验收提醒: %d", reminders)
	}
}

func prepareWorkNativeCommits(t *testing.T, app *App, chat chatmodel.Session) (string, string) {
	t.Helper()
	project, err := app.store.Project(chat.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	sessionFileGit(t, project.Path, "init", "-b", "native-work")
	sessionFileGit(t, project.Path, "add", ".")
	sessionFileGit(t, project.Path, "commit", "-m", "original")
	original := sessionFileGit(t, project.Path, "rev-parse", "HEAD")
	writeSessionFile(t, project.Path, "artifact.txt", "Corrected native artifact")
	sessionFileGit(t, project.Path, "add", ".")
	sessionFileGit(t, project.Path, "commit", "-m", "corrected")
	return original, sessionFileGit(t, project.Path, "rev-parse", "HEAD")
}

func TestWorkNativeConnectorsCompleteReworkAndAcceptance(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires POSIX native protocol fixtures")
	}
	localSessionHomes(t)
	t.Setenv("SPOOL_TEST_NATIVE_SESSION", "process")
	for _, backend := range []chatmodel.Backend{chatmodel.BackendClaude, chatmodel.BackendCodex, chatmodel.BackendAntigravity} {
		t.Run(string(backend), func(t *testing.T) {
			fixture := agentfixture.New(t)
			cli := newTestRunner(t)
			cli.ConfigureBinaries(map[chatmodel.Backend]string{backend: fixture.Binary})
			var runner agent.AgentRunner = cli
			if backend.IsACP() {
				profile := agent.AntigravityProfile(fixture.Binary)
				profile.Args = []string{"--spool-acp-fixture"}
				profile.Env = []string{"HOME=" + fixture.Directory, "SPOOL_TEST_ACP_RESUME=1", "SPOOL_TEST_ACP_SESSION=process"}
				acp, err := agent.NewACPRunner(profile)
				if err != nil {
					t.Fatal(err)
				}
				runner = agent.NewRunner(cli, acp)
			}
			app, identity, chat := workPendingNativeParent(t, runner, backend, fixture.Binary)
			original, corrected := prepareWorkNativeCommits(t, app, chat)
			input := fmt.Sprintf("fixture-work-full agent=%s original=%s corrected=%s", backend, original, corrected)
			result := runWorkNativeFull(t, app, identity, chat, input)
			data, err := os.ReadFile(filepath.Join(fixture.Directory, "fixture-work-events.jsonl"))
			if err != nil {
				t.Fatalf("原生流程没有完整工具返回: %v (%+v)", err, result)
			}
			requireWorkNativeFull(t, app, identity, chat, result, data, true)
		})
	}
}
