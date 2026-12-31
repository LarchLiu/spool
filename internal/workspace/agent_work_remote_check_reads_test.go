package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func remoteCheckFixture(t *testing.T, prepare ...func(federationCodeModeFixture)) (federationCodeModeFixture, agentWorkCandidate, *responseHistory, string) {
	t.Helper()
	m, in, _, _ := remoteCandidateFixture(t)
	for _, setup := range prepare {
		setup(m)
	}
	var candidate agentWorkCandidate
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "capture_candidate", in).data(t), &candidate); err != nil {
		t.Fatal(err)
	}
	var child string
	if err := m.b.store.db.QueryRow(`SELECT chat_id FROM federation_agent_tasks WHERE id=?`, in.Execution.TaskID).Scan(&child); err != nil {
		t.Fatal(err)
	}
	reader := &responseHistory{turns: []agent.CodexHistoryTurn{{ID: "remote-native-turn", RootID: "remote-native-turn", Status: chatmodel.StatusCompleted}}}
	remoteCheckParts(reader, "Private remote native output", 0)
	path := writeSessionFile(t, t.TempDir(), "rollout.jsonl", "{}\n")
	if err := m.b.store.SetNativeSessionPath(child, "remote-native-session", path); err != nil {
		t.Fatal(err)
	}
	m.b.store.codexHistory.reader = reader
	// 已结束的受控 Worker 没有原生回执；为该精确历史执行提供受控原生身份，不恢复运行态。
	if _, err := m.b.store.db.Exec(`UPDATE turn_actors SET native_session_id='remote-native-session',native_turn_id='remote-native-turn' WHERE session_id=? AND turn_id=?`, child, in.Execution.TurnID); err != nil {
		t.Fatal(err)
	}
	m.b.liveMu.Lock()
	delete(m.b.live, child)
	delete(m.b.completed, child)
	m.b.liveMu.Unlock()
	m.b.store.runtimeMu.Lock()
	delete(m.b.store.runtimeTurns, child)
	m.b.store.runtimeMu.Unlock()
	return m, candidate, reader, child
}
func remoteCheckParts(reader *responseHistory, text string, code int) {
	reader.turns[0].Parts = []chatmodel.Part{
		{ID: "remote-check", Role: "assistant", Kind: "tool_use", Name: "shell", Text: "private command argument", Native: &chatmodel.ToolNative{Status: chatmodel.ToolRunning}},
		{ID: "remote-check", Role: "tool", Kind: "tool_result", Text: text, Native: &chatmodel.ToolNative{Status: chatmodel.ToolCompleted, ExitCode: &code, DurationMs: 12}},
	}
}
func remoteCheckInput(t *testing.T, m federationCodeModeFixture, candidate agentWorkCandidate) agentWorkCheckInput {
	t.Helper()
	var page workCheckToolPage
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "check_tools", map[string]any{"candidate_id": candidate.ID}).data(t), &page); err != nil || len(page.Items) != 1 {
		t.Fatalf("远端原生定位失败: %+v %v", page, err)
	}
	return agentWorkCheckInput{candidate.ID, chatmodel.NewID(), page.Items[0].Ref, page.Items[0].Version}
}
func TestRemoteWorkCheckCompleteDeliveryAndHumanProjection(t *testing.T) {
	t.Parallel()
	m, candidate, reader, child := remoteCheckFixture(t)
	in := remoteCheckInput(t, m, candidate)
	args, _ := json.Marshal(in)
	call := fmt.Sprintf(`await api.call("work.read_check",%s)`, args)
	for _, script := range []string{`const read=` + call + `; return {check_read_id:read.check_read_id};`, `const read=` + call + `; return JSON.stringify(read);`, `const read=` + call + `; delete read.output; return read;`, call + `; return {discarded:true};`, `const read=` + call + `; read.output="changed"; return read;`} {
		workCheckRPC(t, m, script).data(t)
		if checkReadCount(t, m) != 0 {
			t.Fatal("部分返回记录了远端读取事实")
		}
	}
	if !workCheckRPC(t, m, call+`; throw new Error("failed script");`).Result.IsError || checkReadCount(t, m) != 0 {
		t.Fatal("失败脚本记录了读取事实")
	}
	var read agentWorkCheckRead
	if err := json.Unmarshal(workCheckRPC(t, m, `return `+call+`;`).data(t), &read); err != nil || read.Remote == nil || read.Source != "agent_observed" || read.Verification != "unverified" || read.ReadState != "delivered" || read.SourceChat != child || read.SourceSession != "remote-native-session" || read.SourceTurn != "remote-native-turn" || read.DurationMs != 12 || read.ReadBy != m.identity.User.ID || read.ReadTurn != m.turn || read.ReadAt == 0 || read.Execution != candidate.Request.Execution || read.Output != "Private remote native output" {
		t.Fatalf("读取身份或来源错误: %+v %v", read, err)
	}
	var stored string
	if err := m.a.store.db.QueryRow(`SELECT body FROM agent_work_check_reads WHERE check_read_id=?`, read.ID).Scan(&stored); err != nil || strings.Contains(stored, "Private remote") || strings.Contains(stored, "private command") || strings.Contains(stored, "rollout.jsonl") {
		t.Fatal("持久化泄露原生正文或路径", err)
	}
	var retry agentWorkCheckRead
	if err := json.Unmarshal(workCheckRPC(t, m, `return `+call+`;`).data(t), &retry); err != nil || retry.ID != read.ID || retry.ReadAt != read.ReadAt || checkReadCount(t, m) != 1 {
		t.Fatal("幂等读取改写历史", retry, err)
	}
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	review := reviewWorkHostForTest(t, m, submission.ID)
	if review.OrdinaryEligible || review.HumanEligible || review.Checks[0].Status != "missing" {
		t.Fatal("原生读取冒充必需检查通过", review)
	}
	token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	human := m
	human.identity = identity
	f := workHumanFixture{human, token, candidate, submission, ""}
	detail := f.review(t)
	if body, _ := json.Marshal(detail.CheckReads); !strings.Contains(string(body), read.ID) || strings.Contains(string(body), "Private remote") {
		t.Fatal("人工投影丢失读取历史或含正文")
	}
	// 不读取原生历史也可以查询旧收据；读取新输出仍须真实历史。
	reader.turns[0].Parts = nil
	remoteWorkCall(t, m.a, m.config, "check_reads", map[string]any{"candidate_id": candidate.ID}).data(t)
	f.review(t)
	if !workCheckRPC(t, m, `return `+call+`;`).Result.IsError {
		t.Fatal("历史收据补造丢失的原生输出")
	}
	// 原生列表使用字符串游标，持久收据与人工页面使用独立数值游标；首页不冒充全集。
	remoteCheckParts(reader, "Private remote native output", 0)
	base := reader.turns[0].Parts[1]
	for i := 1; i < 10; i++ {
		part := base
		part.ID = fmt.Sprintf("remote-check-%d", i)
		reader.turns[0].Parts = append(reader.turns[0].Parts, part)
	}
	var first, second workCheckToolPage
	json.Unmarshal(remoteWorkCall(t, m.a, m.config, "check_tools", map[string]any{"candidate_id": candidate.ID}).data(t), &first)
	json.Unmarshal(remoteWorkCall(t, m.a, m.config, "check_tools", map[string]any{"candidate_id": candidate.ID, "after": first.Next}).data(t), &second)
	if len(first.Items) != 8 || first.Next == "" || len(second.Items) != 2 || second.Next != "" {
		t.Fatal("远端原生分页丢项", first, second)
	}
	for _, tool := range second.Items {
		remoteWorkCall(t, m.a, m.config, "read_check", agentWorkCheckInput{candidate.ID, chatmodel.NewID(), tool.Ref, tool.Version}).data(t)
	}
	var page struct {
		Items []agentWorkCheckRead `json:"items"`
		Next  int64                `json:"next"`
	}
	json.Unmarshal(remoteWorkCall(t, m.a, m.config, "check_reads", map[string]any{"candidate_id": candidate.ID}).data(t), &page)
	if len(page.Items) != 2 || page.Next == 0 {
		t.Fatal("读取收据未分页", page)
	}
	last := humanWorkResult[struct {
		Items []agentWorkCheckRead `json:"items"`
		Next  int64                `json:"next"`
	}](t, f, agentWorkHumanRequest{OriginChat: m.origin, Operation: "check_reads", SubmissionID: submission.ID, After: page.Next})
	if len(last.Items) != 1 || last.Next != 0 || last.Items[0].Output != "" {
		t.Fatal("人工分页不一致或含正文", last)
	}
}

func TestRemoteWorkCheckProtocolAndSourceFences(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"unsupported", "wrong_candidate", "wrong_origin", "wrong_chat", "wrong_agent", "wrong_tool", "oversized", "target_membership", "source_steering", "source_logout", "peer_generation", "source_mapping", "target_turn"} {
		t.Run(scenario, func(t *testing.T) {
			m, candidate, _, child := remoteCheckFixture(t)
			in := remoteCheckInput(t, m, candidate)
			dial := m.a.federationDial
			key, err := m.b.store.federationKey()
			if err != nil {
				t.Fatal(err)
			}
			reads := 0
			m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var request federationMessage
				if json.Unmarshal(body, &request) != nil {
					t.Fatal("无效协议请求")
				}
				if request.Agent != nil && request.Agent.Operation == federationWorkCheckReads && scenario == "unsupported" {
					if request.Agent.Context != "" || request.Agent.TaskID != "" || request.Agent.WorkShare != nil {
						t.Fatal("探测发送了新读取字段")
					}
					return (federationMessage{Version: request.Version, From: request.To, To: request.From, Action: request.Action, Nonce: request.Nonce, SentAt: time.Now().UnixMilli(), Active: true, Response: true, Agent: &federationAgentPayload{Operation: federationWorkCheckReads, Error: federationUnknownOperation}}).encode(key)
				}
				answer, err := dial(ctx, peer, body)
				if err != nil || request.Agent == nil || request.Agent.Operation != federationWorkCheckRead {
					return answer, err
				}
				reads++
				switch scenario {
				case "target_membership":
					_, err = m.b.store.db.Exec(`DELETE FROM project_members WHERE project_id=?`, m.project)
				case "source_steering":
					m.a.suspendAgentMCPForSteer(m.origin, m.turn, "pending-steer", nil, nil)
				case "source_logout":
					err = m.a.store.logout(m.identity.TokenHash)
				case "peer_generation":
					_, err = m.a.store.db.Exec(`UPDATE federation_peers SET use_remote=0 WHERE id=?`, m.peer)
				case "source_mapping":
					_, err = m.b.store.db.Exec(`UPDATE turn_actors SET native_turn_id='another-native-turn' WHERE session_id=? AND turn_id=?`, child, candidate.Request.Execution.TurnID)
				case "target_turn":
					_, err = m.b.store.db.Exec(`UPDATE agent_work_remote_copies SET turn_id=? WHERE task_id=?`, chatmodel.NewID(), candidate.Request.Execution.TaskID)
				default:
					var response federationMessage
					if json.Unmarshal(answer, &response) != nil || response.Agent == nil {
						t.Fatal("无效签名响应")
					}
					var receipt workRemoteCheckReceipt
					if json.Unmarshal(response.Agent.Result, &receipt) != nil {
						t.Fatal("无效原生响应")
					}
					switch scenario {
					case "wrong_candidate":
						receipt.CandidateID = chatmodel.NewID()
					case "wrong_origin":
						receipt.Origin.ShareID = chatmodel.NewID()
					case "wrong_chat":
						receipt.SourceChat = chatmodel.NewID()
					case "wrong_agent":
						receipt.SourceAgent = chatmodel.BackendClaude
					case "wrong_tool":
						receipt.Tool.Version = strings.Repeat("b", 64)
					case "oversized":
						text := strings.Repeat("x", (32<<10)+1)
						receipt.Output = &text
						receipt.Tool.Bytes = len(text)
					}
					response.Agent.Result, _ = json.Marshal(receipt)
					return response.encode(key)
				}
				return answer, err
			}
			if !remoteWorkCall(t, m.a, m.config, "read_check", in).Result.IsError || checkReadCount(t, m) != 0 {
				t.Fatal("失权或伪造响应留下了读取事实", scenario)
			}
			if scenario == "unsupported" && reads != 0 {
				t.Fatal("未协商端被读取")
			}
		})
	}
}

func TestRemoteWorkCheckMovedTaskCannotReadAnotherProject(t *testing.T) {
	t.Parallel()
	var destination Project
	m, candidate, _, child := remoteCheckFixture(t, func(m federationCodeModeFixture) {
		var err error
		destination, err = m.b.store.SaveProject(Project{Name: "Other native history", Path: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		var user string
		if err = m.b.store.db.QueryRow(`SELECT user_id FROM sessions WHERE id=(SELECT chat_id FROM federation_agent_tasks WHERE origin_chat=? LIMIT 1)`, m.origin).Scan(&user); err != nil {
			t.Fatal(err)
		}
		if _, err = m.b.store.db.Exec(`INSERT INTO project_members(project_id,user_id) VALUES(?,?)`, destination.ID, user); err != nil {
			t.Fatal(err)
		}
	})
	in := remoteCheckInput(t, m, candidate)
	dial := m.a.federationDial
	moved := false
	m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		var request federationMessage
		if json.Unmarshal(body, &request) != nil {
			t.Fatal("无效请求")
		}
		if request.Agent != nil && request.Agent.Operation == federationWorkCheckRead && !moved {
			moved = true
			if _, err := m.b.store.db.Exec(`UPDATE sessions SET project_id=? WHERE id=?`, destination.ID, child); err != nil {
				t.Fatal(err)
			}
		}
		return dial(ctx, peer, body)
	}
	if !remoteWorkCall(t, m.a, m.config, "read_check", in).Result.IsError || !moved || checkReadCount(t, m) != 0 {
		t.Fatal("任务移至其他可读项目后仍读取原分享")
	}
}

func TestRemoteWorkCheckBatchDeliveryRollsBackAllReceipts(t *testing.T) {
	t.Parallel()
	m, candidate, _, _ := remoteCheckFixture(t)
	in := remoteCheckInput(t, m, candidate)
	first, _ := json.Marshal(in)
	in.RequestID = chatmodel.NewID()
	second, _ := json.Marshal(in)
	dial := m.a.federationDial
	reads := 0
	m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		answer, err := dial(ctx, peer, body)
		var request federationMessage
		if json.Unmarshal(body, &request) != nil {
			t.Fatal("无效请求")
		}
		if err == nil && request.Agent != nil && request.Agent.Operation == federationWorkCheckRead {
			reads++
			if reads == 3 {
				_, err = m.b.store.db.Exec(`DELETE FROM project_members WHERE project_id=?`, m.project)
			}
		}
		return answer, err
	}
	result := workCheckRPC(t, m, fmt.Sprintf(`const first=await api.call("work.read_check",%s); const second=await api.call("work.read_check",%s); return {first,second};`, first, second))
	if !result.Result.IsError || reads < 3 || checkReadCount(t, m) != 0 {
		t.Fatal("批量返回失败留下部分读取收据", reads)
	}
}

func TestRemoteWorkCheckStaleFailureAndAtomicDelivery(t *testing.T) {
	t.Parallel()
	m, candidate, reader, _ := remoteCheckFixture(t)
	in := remoteCheckInput(t, m, candidate)
	remoteCheckParts(reader, "Private remote native output", 1)
	if !remoteWorkCall(t, m.a, m.config, "read_check", in).Result.IsError {
		t.Fatal("文本版本掩盖原生退出码变化")
	}
	in = remoteCheckInput(t, m, candidate)
	var read agentWorkCheckRead
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "read_check", in).data(t), &read); err != nil || read.ExitCode == nil || *read.ExitCode != 1 {
		t.Fatal("失败原生结果被隐藏", read, err)
	}
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	review := reviewWorkHostForTest(t, m, submission.ID)
	if !slices.Contains(review.Reasons, "failed_native_observation") {
		t.Fatal("已读取原生失败未阻断候选", review)
	}
	// 新请求的完整读取后，后续脚本错误不能留下部分收据。
	in.RequestID = chatmodel.NewID()
	args, _ := json.Marshal(in)
	if !workCheckRPC(t, m, fmt.Sprintf(`const read=await api.call("work.read_check",%s); return {read,invalid:1n};`, args)).Result.IsError || checkReadCount(t, m) != 1 {
		t.Fatal("失败序列化留下部分收据")
	}
	// 持久来源字段、目标与决策字段不允许由调用者补造。
	for _, field := range []string{"server", "source", "source_chat", "reported_status", "remote", "accept_unverified_risk"} {
		input := map[string]any{"candidate_id": in.CandidateID, "request_id": in.RequestID, "tool_ref": in.ToolRef, "tool_version": in.ToolVersion, field: "forged"}
		if !remoteWorkCall(t, m.a, m.config, "read_check", input).Result.IsError {
			t.Fatal("调用者补造来源", field)
		}
	}
}
