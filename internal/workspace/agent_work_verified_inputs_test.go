package workspace

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestRemoteWorkVerifiedInputsOrdinaryAcceptanceAndRevalidation(t *testing.T) {
	t.Parallel()
	for _, verifier := range []string{workGitTreeVerifier, workJSTestVerifier} {
		t.Run(verifier, func(t *testing.T) {
			check := agentWorkCheckRequirement{ID: "exact", Description: "Verify the original immutable input", Sources: []string{"host_verified"}, Verifier: verifier}
			files := map[string]string{}
			if verifier == workJSTestVerifier {
				check.Test = &workJSTestSpec{Path: "test.js", Files: []string{"rates.json"}, Cases: []workJSTestCase{{Input: "2", Expected: "6"}, {Input: "5", Expected: "15"}}}
				files["test.js"] = `return String(Number(input)*JSON.parse(files["rates.json"]).rate);`
				files["rates.json"] = `{"rate":3}`
			}
			m, in, _, directory := remoteCandidateCheckFixture(t, []agentWorkCheckRequirement{check}, files)
			var candidate agentWorkCandidate
			if err := json.Unmarshal(m.executeCapability(t, "work.capture_candidate", in, nil).data(t), &candidate); err != nil {
				t.Fatal(err)
			}
			if candidate.IdentityVerified {
				t.Fatal("签名候选被自动核验")
			}
			// 不读取活动文件；验证对象来自原 commit，源宿主真实执行哈希和 QuickJS。
			writeSessionFile(t, directory, "artifact.txt", "active changes")
			if verifier == workJSTestVerifier {
				writeSessionFile(t, directory, "test.js", `return "wrong";`)
			}
			dial := m.a.federationDial
			var reads atomic.Int32
			m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var message federationMessage
				if json.Unmarshal(body, &message) == nil && message.Agent != nil && message.Agent.Operation == federationWorkVerifiedInput {
					reads.Add(1)
				}
				return dial(ctx, peer, body)
			}
			request := agentWorkHostCheckInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), CheckID: check.ID}
			var receipt agentWorkHostCheck
			m.direct = false
			if err := json.Unmarshal(m.executeCapability(t, "work.verify_check", request, allowFederationCodeMode).data(t), &receipt); err != nil {
				t.Fatal(err)
			}
			m.direct = true
			if receipt.Status != "passed" || receipt.Source != "host_verified" || !validWorkInputProof(receipt.RemoteInputs, candidate) || receipt.Execution != in.Execution {
				t.Fatalf("源宿主核验不完整: %+v", receipt)
			}
			if verifier == workJSTestVerifier && reads.Load() != 4 {
				t.Fatalf("每例重复下载远端输入: %d", reads.Load())
			}
			if verifier == workGitTreeVerifier {
				for _, call := range receipt.Calls {
					if call.ExitCode != nil || call.Args[0] != "source_memory_verify" {
						t.Fatal("内存复算冒充原生 Git 进程", call)
					}
				}
			}
			var reports struct{ Items []agentWorkReport }
			json.Unmarshal(remoteWorkCall(t, m.a, m.config, "reports", map[string]any{"server": m.peer, "task_id": in.Execution.TaskID, "turn_id": in.Execution.TurnID}).data(t), &reports)
			submission := submitCandidateForTest(t, m, candidate, reports.Items[0], chatmodel.NewID())
			review := reviewWorkHostForTest(t, m, submission.ID)
			if !review.OrdinaryEligible || review.Verification != "host_verified" || review.Checks[0].Status != "passed" {
				t.Fatalf("真实源宿主证据不能普通接受: %+v", review)
			}
			token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
			if err != nil {
				t.Fatal(err)
			}
			human := m
			human.identity = identity
			f := workHumanFixture{human, token, candidate, submission, directory}
			if !f.review(t).Review.OrdinaryEligible {
				t.Fatal("三端人工投影丢失源宿主证据")
			}
			// 接受前必须再次独立复算，不能从旧通过或活动文件补齐。
			blob := sessionFileGit(t, directory, "rev-parse", in.Commit+":nested/code.txt")
			writeWorkLooseObject(t, directory, blob, "blob", "corrupt original")
			if !m.executeCapability(t, "work.decide_candidate", agentWorkDecisionInput{submission.ID, chatmodel.NewID(), review.Version, "accept", "Verified original candidate"}, nil).Result.IsError {
				t.Fatal("Agent 接受损坏原对象")
			}
			requireHumanWorkDenied(t, f, f.decision(review, "accept"))
			// 幂等只读旧事实；不再次下载或执行，即使原对象已损坏。
			var retry agentWorkHostCheck
			if err := json.Unmarshal(m.executeCapability(t, "work.verify_check", request, nil).data(t), &retry); err != nil || retry.ID != receipt.ID {
				t.Fatal("重试重放核验", err)
			}
			writeWorkLooseObject(t, directory, blob, "blob", "original nested object")
			accepted := humanWorkResult[agentWorkAcceptance](t, f, f.decision(review, "accept"))
			if accepted.Source != "human_confirmed" || accepted.Review.Verification != "host_verified" {
				t.Fatal("普通接受来源不准确", accepted)
			}
			remoteWorkCall(t, m.a, m.config, "parent_summary", map[string]any{"server": m.peer, "task_id": in.Execution.TaskID, "turn_id": in.Execution.TurnID, "status": "failed", "reason": "late failure"}).data(t)
			if f.review(t).Review.OrdinaryEligible {
				t.Fatal("新失败被旧核验掩盖")
			}
			var stored string
			if err := m.a.store.db.QueryRow(`SELECT body FROM agent_work_host_checks WHERE host_check_id=?`, receipt.ID).Scan(&stored); err != nil || strings.Contains(stored, directory) || strings.Contains(stored, "original remote artifact") || strings.Contains(stored, files["test.js"]) && files["test.js"] != "" {
				t.Fatal("持久收据保存原文或路径", err)
			}
		})
	}
}

func TestRemoteWorkVerifiedInputsSharedBlobBudget(t *testing.T) {
	t.Parallel()
	check := agentWorkCheckRequirement{ID: "exact", Description: "Verify shared immutable objects", Sources: []string{"host_verified"}, Verifier: workGitTreeVerifier}
	body := strings.Repeat("x", 150<<10)
	m, in, _, _ := remoteCandidateCheckFixture(t, []agentWorkCheckRequirement{check}, map[string]string{"large-a.txt": body, "large-b.txt": body})
	candidate := captureCandidateForTest(t, m, in)
	var receipt agentWorkHostCheck
	if err := json.Unmarshal(m.executeCapability(t, "work.verify_check", agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), check.ID}, allowFederationCodeMode).data(t), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.Status != "passed" || !validWorkInputProof(receipt.RemoteInputs, candidate) || receipt.RemoteInputs.Bytes < len(body) || receipt.RemoteInputs.Bytes > workRemoteObjectBytes {
		t.Fatalf("合法共享对象超过唯一对象预算: %+v", receipt)
	}
}

func TestRemoteWorkVerifiedInputsConcurrentRetry(t *testing.T) {
	t.Parallel()
	check := agentWorkCheckRequirement{ID: "exact", Description: "Verify original objects once", Sources: []string{"host_verified"}, Verifier: workGitTreeVerifier}
	m, in, _, _ := remoteCandidateCheckFixture(t, []agentWorkCheckRequirement{check}, nil)
	candidate := captureCandidateForTest(t, m, in)
	m.a.agentMCP.mu.Lock()
	grant := *m.a.agentMCP.grants[tokenHash(m.config.Token)]
	m.a.agentMCP.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	ctx = context.WithValue(ctx, codeModeApprovalGrantKey{}, grant)
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	dial := m.a.federationDial
	var reads atomic.Int32
	m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		var message federationMessage
		if json.Unmarshal(body, &message) == nil && message.Agent != nil && message.Agent.Operation == federationWorkVerifiedInput {
			reads.Add(1)
		}
		return dial(ctx, peer, body)
	}
	raw, _ := json.Marshal(agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), check.ID})
	type result struct {
		value any
		err   error
	}
	results := make(chan result, 2)
	for range 2 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			value, err := m.a.callCodeModeCapability(ctx, grant, "work.verify_check", raw)
			results <- result{value, err}
		}()
	}
	approval := adminCodeModeFixture{app: m.a, grant: grant, user: m.identity.User}
	answerAdminApproval(t, approval, waitAdminApproval(t, approval))
	var id string
	for range 2 {
		select {
		case result := <-results:
			if result.err != nil {
				t.Fatal(result.err)
			}
			receipt := result.value.(agentWorkHostCheck)
			if receipt.Status != "passed" || id != "" && id != receipt.ID {
				t.Fatal("并发请求未复用收据", receipt)
			}
			id = receipt.ID
		case <-ctx.Done():
			t.Fatal("相同请求重复确认或未及时恢复", ctx.Err())
		}
	}
	if reads.Load() != 2 {
		t.Fatal("并发重试重复下载", reads.Load())
	}
}

func TestRemoteWorkVerifiedInputsSignedBoundaryMatrix(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"unsupported", "wrong_origin", "wrong_candidate", "wrong_hash", "duplicate", "unreferenced", "wrong_prefix", "oversized", "target_revoked_after_reply", "source_logout", "generation"} {
		t.Run(scenario, func(t *testing.T) {
			m, in, _, _ := remoteCandidateCheckFixture(t, []agentWorkCheckRequirement{{ID: "exact", Description: "Original object integrity", Sources: []string{"host_verified"}, Verifier: workGitTreeVerifier}}, nil)
			var candidate agentWorkCandidate
			json.Unmarshal(m.executeCapability(t, "work.capture_candidate", in, nil).data(t), &candidate)
			dial := m.a.federationDial
			key, err := m.b.store.federationKey()
			if err != nil {
				t.Fatal(err)
			}
			reads := 0
			m.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var request federationMessage
				if err := json.Unmarshal(body, &request); err != nil {
					return nil, err
				}
				if request.Agent != nil && request.Agent.Operation == federationWorkVerifiedInputs && scenario == "unsupported" {
					return (federationMessage{Version: request.Version, From: request.To, To: request.From, Action: request.Action, Nonce: request.Nonce, SentAt: time.Now().UnixMilli(), Active: true, Response: true, Agent: &federationAgentPayload{Operation: request.Agent.Operation, Error: federationUnknownOperation}}).encode(key)
				}
				answer, err := dial(ctx, peer, body)
				if err != nil {
					return nil, err
				}
				if request.Agent == nil || request.Agent.Operation != federationWorkVerifiedInput {
					return answer, nil
				}
				reads++
				var reply federationMessage
				if err := json.Unmarshal(answer, &reply); err != nil {
					return nil, err
				}
				if reply.Agent.Error != "" {
					return answer, nil
				}
				var bundle workRemoteObjectBundle
				if err := json.Unmarshal(reply.Agent.Result, &bundle); err != nil {
					return nil, err
				}
				switch scenario {
				case "wrong_origin":
					bundle.Origin.ShareID = chatmodel.NewID()
				case "wrong_candidate":
					bundle.CandidateID = chatmodel.NewID()
				case "wrong_hash":
					bundle.Objects[0].Body = []byte("forged object")
				case "duplicate":
					bundle.Objects = append(bundle.Objects, bundle.Objects[0])
				case "unreferenced":
					body := []byte("unrelated secret")
					bundle.Objects = append(bundle.Objects, workRemoteObject{"blob", workGitObjectHash("blob", body, candidate.Head), body})
				case "wrong_prefix":
					bundle.Prefix = "../private/\n"
				case "oversized":
					bundle.Objects[0].Body = []byte(strings.Repeat("x", workRemoteObjectBytes+1))
				case "target_revoked_after_reply":
					_, err = m.b.store.db.Exec(`DELETE FROM project_members WHERE project_id=?`, m.project)
				case "source_logout":
					err = m.a.store.logout(m.identity.TokenHash)
				case "generation":
					current, readErr := federationPeer(m.a.store.db, m.peer)
					if readErr != nil {
						return nil, readErr
					}
					current.Name += " changed"
					err = m.a.store.UpdateFederationPeer(current)
				}
				if err != nil {
					return nil, err
				}
				reply.Agent.Result, _ = json.Marshal(bundle)
				return reply.encode(key)
			}
			if !m.executeCapability(t, "work.verify_check", agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "exact"}, allowFederationCodeMode).Result.IsError {
				t.Fatal("畸形或失权输入被核验", scenario)
			}
			var count int
			if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_host_checks WHERE candidate_id=?`, candidate.ID).Scan(&count); err != nil || count != 0 {
				t.Fatal("失败留下可信收据", count, err)
			}
			if scenario == "unsupported" && reads != 0 {
				t.Fatal("旧端被读取原始对象")
			}
		})
	}
}
