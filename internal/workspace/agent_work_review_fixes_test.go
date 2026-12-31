package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	chatmodel "spool/internal/model"
)

func TestWorkAcceptanceRevalidatesQualifyingObjects(t *testing.T) {
	t.Parallel()
	for _, verifier := range []string{"git", "content", "mixed"} {
		for _, damage := range []string{"missing", "corrupt"} {
			t.Run(verifier+"/"+damage, func(t *testing.T) {
				t.Parallel()
				runner := &workReviewRunner{AgentRunner: &fakeRunner{}, response: reviewPass}
				checks := []agentWorkCheckRequirement{independentContentRequirement()}
				if verifier == "git" {
					checks = []agentWorkCheckRequirement{{ID: "objects", Description: "Verify all immutable objects", Sources: []string{"host_verified"}, Verifier: workGitTreeVerifier}}
				} else if verifier == "mixed" {
					checks = append(checks, workJSTestRequirement())
				}
				m, candidate, directory := workGitCheckFixture(t, runner, "sha1", checks...)
				if verifier == "mixed" {
					writeSessionFile(t, directory, "tests/prices.js", priceTest)
					writeSessionFile(t, directory, "rates.json", `{"rate":3}`)
					sessionFileGit(t, directory, "add", ".")
					sessionFileGit(t, directory, "commit", "-m", "mixed acceptance fixture")
					in := candidate.Request
					in.Commit, in.RequestID = sessionFileGit(t, directory, "rev-parse", "HEAD"), chatmodel.NewID()
					candidate = captureCandidateForTest(t, m, in)
					workJSVerify(t, m, agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "prices"}, approveContentReview)
				}
				if verifier == "git" {
					check := verifyWorkHostForTest(t, m, agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "objects"})
					if check.Status != "passed" {
						t.Fatalf("完整性检查未通过: %+v", check)
					}
				} else {
					check := workReviewForTest(t, m, agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "content"}, approveContentReview)
					if check.Status != "passed" {
						t.Fatalf("独立内容审查未通过: %+v", check)
					}
				}
				submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
				review := reviewWorkHostForTest(t, m, submission.ID)
				if !review.OrdinaryEligible {
					t.Fatalf("损坏前候选不合格: %+v", review)
				}
				token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
				if err != nil {
					t.Fatal(err)
				}
				f := workHumanFixture{m, token, candidate, submission, directory}
				f.m.identity = identity
				// 混合合同时破坏独立审查覆盖、但 JS 测试未读取的对象。
				blob := sessionFileGit(t, directory, "rev-parse", candidate.Head+":nested/code.txt")
				blobPath := filepath.Join(directory, ".git", "objects", blob[:2], blob[2:])
				savedBlob := filepath.Join(t.TempDir(), "blob")
				if damage == "missing" {
					if err := os.Rename(blobPath, savedBlob); err != nil {
						t.Fatal(err)
					}
				} else {
					writeWorkLooseObject(t, directory, blob, "blob", "Changed after review")
				}
				decision := agentWorkDecisionInput{submission.ID, chatmodel.NewID(), review.Version, "accept", "Accept exact reviewed artifacts"}
				if !remoteWorkCall(t, m.a, m.config, "decide_candidate", decision).Result.IsError {
					t.Fatal("对象缺失或损坏后仍沿用旧收据接受候选")
				}
				requireHumanWorkDenied(t, f, f.decision(review, "accept"))
				requireHumanWorkDenied(t, f, f.decision(review, "accept_unverified"))
				var count int
				if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_acceptances`).Scan(&count); err != nil || count != 0 {
					t.Fatalf("失败验收留下决策: %d %v", count, err)
				}
				if damage == "missing" {
					if err := os.Rename(savedBlob, blobPath); err != nil {
						t.Fatal(err)
					}
				} else {
					writeWorkLooseObject(t, directory, blob, "blob", "Private code")
				}
				remoteWorkCall(t, m.a, m.config, "decide_candidate", decision).data(t)
				if len(runner.requests) != map[string]int{"git": 0, "content": 1, "mixed": 1}[verifier] {
					t.Fatal("验收重新执行了独立审查")
				}
				if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_host_checks`).Scan(&count); err != nil || count != map[string]int{"git": 1, "content": 0, "mixed": 1}[verifier] {
					t.Fatalf("验收重新执行或保存了宿主检查: %d %v", count, err)
				}
			})
		}
	}
}

func TestWorkIndependentReviewUnverifiedSupersedesPass(t *testing.T) {
	t.Parallel()
	for _, output := range []string{strings.Replace(reviewPass, "passed", "unverified", 1), `{broken`} {
		t.Run(output, func(t *testing.T) {
			t.Parallel()
			runner := &workReviewRunner{AgentRunner: &fakeRunner{}, response: reviewPass}
			m, candidate, _ := workGitCheckFixture(t, runner, "sha1", independentContentRequirement())
			in := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "content"}
			workReviewForTest(t, m, in, approveContentReview)
			submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
			prior := reviewWorkHostForTest(t, m, submission.ID)
			if !prior.OrdinaryEligible {
				t.Fatal("缺少初始通过的审查")
			}
			runner.response = output
			in.RequestID = chatmodel.NewID()
			latest := workReviewForTest(t, m, in, approveContentReview)
			if latest.Status != "unverified" {
				t.Fatalf("新审查应保持未验证: %+v", latest)
			}
			blocked := reviewWorkHostForTest(t, m, submission.ID)
			if blocked.Version == prior.Version || blocked.OrdinaryEligible || blocked.HumanEligible || blocked.Checks[0].Status == "passed" {
				t.Fatalf("未验证的新审查恢复了旧通过: %+v", blocked)
			}
			for _, version := range []string{prior.Version, blocked.Version} {
				if !remoteWorkCall(t, m.a, m.config, "decide_candidate", agentWorkDecisionInput{submission.ID, chatmodel.NewID(), version, "accept", "Use old pass"}).Result.IsError {
					t.Fatal("新审查未验证时仍接受了候选")
				}
			}
			runner.response = reviewPass
			in.RequestID = chatmodel.NewID()
			pass := workReviewForTest(t, m, in, approveContentReview)
			current := reviewWorkHostForTest(t, m, submission.ID)
			if !current.OrdinaryEligible || current.Checks[0].EvidenceID != pass.ID {
				t.Fatalf("新的有效通过未取代未验证结果: %+v", current)
			}
			var receipt agentWorkIndependentReview
			if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "review_check", latest.Request).data(t), &receipt); err != nil || receipt.ID != latest.ID || len(runner.requests) != 3 {
				t.Fatal("历史收据重试重新启动了审查", err)
			}
		})
	}
}
