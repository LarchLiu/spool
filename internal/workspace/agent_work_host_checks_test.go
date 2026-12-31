package workspace

import (
	"bytes"
	"compress/zlib"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func workHostCheckFixture(t *testing.T, format string, extra ...agentWorkCheckRequirement) (federationCodeModeFixture, agentWorkCandidate, string) {
	t.Helper()
	checks := append([]agentWorkCheckRequirement{
		{ID: "objects", Description: "Check immutable Git object integrity, not tests", Sources: []string{"host_verified"}, Verifier: workGitTreeVerifier},
	}, extra...)
	return workGitCheckFixture(t, &fakeRunner{}, format, checks...)
}

func workGitCheckFixture(t *testing.T, runner agent.AgentRunner, format string, checks ...agentWorkCheckRequirement) (federationCodeModeFixture, agentWorkCandidate, string) {
	t.Helper()
	if output, err := exec.Command("git", "--no-lazy-fetch", "version").CombinedOutput(); err != nil {
		if strings.Contains(string(output), "unknown option") && strings.Contains(string(output), "no-lazy-fetch") {
			t.Skip("Installed Git cannot disable lazy fetching; builtin checks remain unverified")
		}
		t.Fatalf("git no-lazy-fetch probe: %v: %s", err, output)
	}
	m, _, ref, directory := workCandidateRunnerFixture(t, runner, checks)
	sessionFileGit(t, directory, "init", "--object-format="+format, "-b", "host-check-fixture")
	writeSessionFile(t, directory, "artifact.txt", "Private artifact PASS text")
	writeSessionFile(t, directory, "nested/code.txt", "Private code")
	sessionFileGit(t, directory, "add", ".")
	sessionFileGit(t, directory, "commit", "-m", "host check fixture")
	candidate := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: sessionFileGit(t, directory, "rev-parse", "HEAD")})
	return m, candidate, directory
}

func reviewWorkHostForTest(t *testing.T, m federationCodeModeFixture, id string) agentWorkReview {
	t.Helper()
	var review agentWorkReview
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "review_candidate", map[string]any{"submission_id": id}).data(t), &review); err != nil {
		t.Fatal(err)
	}
	if review.SubmissionID != id || len(review.Version) != 64 {
		t.Fatalf("lost exact review scope: %+v", review)
	}
	return review
}

func verifyWorkHostForTest(t *testing.T, m federationCodeModeFixture, input agentWorkHostCheckInput) agentWorkHostCheck {
	t.Helper()
	var result agentWorkHostCheck
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "verify_check", input).data(t), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestWorkHostCheckUnsupportedGitNeverClaimsVerification(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX helper")
	}
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "git"), []byte("#!/bin/sh\nexit 129\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	candidate := agentWorkCandidate{Head: strings.Repeat("a", 40), Tree: strings.Repeat("b", 40)}
	check := runWorkGitTreeCheck(t.Context(), directory, candidate, func(string) bool { return true })
	if check.Source == "host_verified" || check.Status != "unverified" || len(check.Calls) != 1 || check.Calls[0].ExitCode == nil || *check.Calls[0].ExitCode != 129 || check.Calls[0].Args[0] != "--no-lazy-fetch" {
		t.Fatalf("unsupported Git qualified: %+v", check)
	}
}

func TestWorkHostCheckVerifiesImmutableObjectsNotMutableFilesOrTests(t *testing.T) {
	t.Parallel()
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			m, candidate, directory := workHostCheckFixture(t, format)
			submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
			before := reviewWorkHostForTest(t, m, submission.ID)
			if before.OrdinaryEligible || before.Checks[0].Status != "missing" {
				t.Fatal("identity capture satisfied a check")
			}
			// 活动目录和 replace refs 都不能改变固定对象检查的输入。
			writeSessionFile(t, directory, "artifact.txt", "Modified worktree, not the candidate")
			sessionFileGit(t, directory, "add", "artifact.txt")
			replacement := sessionFileGit(t, directory, "commit-tree", sessionFileGit(t, directory, "write-tree"), "-m", "replacement")
			sessionFileGit(t, directory, "replace", candidate.Head, replacement)
			input := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "objects"}
			result := verifyWorkHostForTest(t, m, input)
			if result.Source != "host_verified" || result.Status != "passed" || result.Verification != "verified" || len(result.Calls) != 6 || result.CheckedBy != m.identity.User.ID || result.CheckedTurn != m.turn || result.Head != candidate.Head || result.Tree != candidate.Tree || len(result.ResultRef) != 64 {
				t.Fatalf("lost exact invocation and identity facts: %+v", result)
			}
			for _, call := range result.Calls {
				if call.ExitCode == nil || *call.ExitCode != 0 || len(call.Digest) != 64 || call.Args[0] != "--no-lazy-fetch" || call.Args[1] != "--no-replace-objects" {
					t.Fatalf("unverified invocation: %+v", call)
				}
			}
			after := reviewWorkHostForTest(t, m, submission.ID)
			if !after.OrdinaryEligible || after.Checks[0].Source != "host_verified" || after.Checks[0].EvidenceID != result.ID || after.Verification != "host_verified" || after.Version == before.Version {
				t.Fatalf("exact check did not qualify: %+v", after)
			}
			var accepted agentWorkAcceptance
			decisionInput := agentWorkDecisionInput{submission.ID, chatmodel.NewID(), after.Version, "accept", "Verified the explicitly required Git integrity check"}
			if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "decide_candidate", decisionInput).data(t), &accepted); err != nil {
				t.Fatal(err)
			}
			if accepted.Source == "human_confirmed" || accepted.Review.Verification != "host_verified" {
				t.Fatal("invented human confirmation")
			}
			// 原请求恢复原事实，不再读取 Git，即使当前对象库不可访问。
			if err := os.Rename(filepath.Join(directory, ".git"), filepath.Join(directory, "owned-git")); err != nil {
				t.Fatal(err)
			}
			if retry := verifyWorkHostForTest(t, m, input); retry.ID != result.ID || retry.ResultRef != result.ResultRef {
				t.Fatal("retry reran or rewrote check")
			}
			var retried agentWorkAcceptance
			if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "decide_candidate", decisionInput).data(t), &retried); err != nil || retried.ID != accepted.ID {
				t.Fatal("decision retry replayed artifact I/O", err)
			}
			decisionInput.RequestID = chatmodel.NewID()
			if !remoteWorkCall(t, m.a, m.config, "decide_candidate", decisionInput).Result.IsError {
				t.Fatal("new acceptance trusted history without rechecking the current artifact")
			}
			input.CheckID = "other"
			if !remoteWorkCall(t, m.a, m.config, "verify_check", input).Result.IsError {
				t.Fatal("request ID changed its inputs")
			}
			var stored string
			if err := m.a.store.db.QueryRow(`SELECT body FROM agent_work_host_checks WHERE host_check_id=?`, result.ID).Scan(&stored); err != nil || strings.Contains(stored, "Private") || strings.Contains(stored, directory) {
				t.Fatalf("receipt leaked raw contents or local path: %s (%v)", stored, err)
			}
		})
	}
}

func writeWorkLooseObject(t *testing.T, directory, id, kind, body string) {
	t.Helper()
	var out bytes.Buffer
	writer := zlib.NewWriter(&out)
	if _, err := fmt.Fprintf(writer, "%s %d\x00%s", kind, len(body), body); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, ".git", "objects", id[:2], id[2:])
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestWorkHostCheckSubdirectoryAncestryRejectsCorruptRedirection(t *testing.T) {
	t.Parallel()
	for _, format := range []string{"sha1", "sha256"} {
		for _, level := range []string{"root", "ancestor"} {
			t.Run(format+"/"+level, func(t *testing.T) {
				m, candidate, directory := workHostCheckFixture(t, format)
				// 两级含空格的目录，以及合法但不属于原目录的替代 subtree。
				path := " outer / selected "
				writeSessionFile(t, directory, path+"/code.txt", "Original scoped content")
				writeSessionFile(t, directory, "replacement/ selected /code.txt", "Replacement scoped content")
				sessionFileGit(t, directory, "add", ".")
				sessionFileGit(t, directory, "commit", "-m", "subdirectory ancestry fixture")
				input := candidate.Request
				input.RequestID, input.Commit = chatmodel.NewID(), sessionFileGit(t, directory, "rev-parse", "HEAD")
				scopedDirectory := filepath.Join(directory, path)
				candidate, err := m.a.observeWorkCandidate(t.Context(), scopedDirectory, m.project, input)
				if err != nil {
					t.Fatal(err)
				}
				allowed := func(path string) bool { return path == "code.txt" }
				if check := runWorkGitTreeCheck(t.Context(), scopedDirectory, candidate, allowed); check.Status != "passed" || check.Source != "host_verified" {
					t.Fatalf("valid subdirectory or its out-of-scope siblings changed verification: %+v", check)
				}
				replacementTree := sessionFileGit(t, directory, "rev-parse", input.Commit+":replacement/ selected ")
				wrongScope := candidate
				wrongScope.Tree = replacementTree
				if check := runWorkGitTreeCheck(t.Context(), scopedDirectory, wrongScope, allowed); check.Status != "unverified" || check.Source == "host_verified" || check.Reason != "git_candidate_scope_changed" {
					t.Fatalf("unlinked but valid subtree qualified: %+v", check)
				}
				ancestor := sessionFileGit(t, directory, "rev-parse", input.Commit+"^{tree}")
				child := sessionFileGit(t, directory, "rev-parse", input.Commit+": outer ")
				replacement := sessionFileGit(t, directory, "rev-parse", input.Commit+":replacement")
				if level == "ancestor" {
					ancestor, child, replacement = child, candidate.Tree, replacementTree
				}
				body, err := readWorkspaceGit(t.Context(), directory, workCandidateBytes, "cat-file", "tree", ancestor)
				if err != nil {
					t.Fatal(err)
				}
				childID, err := hex.DecodeString(child)
				if err != nil {
					t.Fatal(err)
				}
				replacementID, err := hex.DecodeString(replacement)
				if err != nil || bytes.Count(body, childID) != 1 {
					t.Fatal("invalid ancestry redirection fixture", err)
				}
				// 对象仍放在原 OID 下，Git 能成功解析它指向的合法替代 tree。
				corruptBody := bytes.Replace(body, childID, replacementID, 1)
				writeWorkLooseObject(t, directory, ancestor, "tree", string(corruptBody))
				candidate, err = m.a.observeWorkCandidate(t.Context(), scopedDirectory, m.project, input)
				if err != nil || candidate.Tree != replacementTree {
					t.Fatalf("Git did not follow the corrupt ancestor to the valid subtree: %+v (%v)", candidate, err)
				}
				check := runWorkGitTreeCheck(t.Context(), scopedDirectory, candidate, allowed)
				if check.Status != "failed" || check.Source != "host_verified" || check.Verification != "verified" || check.Reason != "git_object_hash_mismatch" {
					t.Fatalf("corrupt ancestor qualified through a valid subtree: %+v", check)
				}
				last := check.Calls[len(check.Calls)-1]
				if last.ExitCode == nil || *last.ExitCode != 0 || !slices.Equal(last.Args[2:], []string{"cat-file", "tree", ancestor}) {
					t.Fatalf("failure did not authenticate the original ancestor OID: %+v", last)
				}
			})
		}
	}
}

func TestWorkHostCheckRealHashFailureIsStickyAcrossRetryAndRecapture(t *testing.T) {
	t.Parallel()
	m, candidate, directory := workHostCheckFixture(t, "sha1")
	blob := sessionFileGit(t, directory, "rev-parse", candidate.Head+":artifact.txt")
	writeWorkLooseObject(t, directory, blob, "blob", "PASS but corrupt content")
	failed := verifyWorkHostForTest(t, m, agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "objects"})
	if failed.Status != "failed" || failed.Source != "host_verified" || failed.Reason != "git_object_hash_mismatch" || failed.Calls[len(failed.Calls)-1].ExitCode == nil || *failed.Calls[len(failed.Calls)-1].ExitCode != 0 {
		t.Fatalf("PASS text or zero exit concealed actual hash failure: %+v", failed)
	}
	writeWorkLooseObject(t, directory, blob, "blob", "Private artifact PASS text")
	passed := verifyWorkHostForTest(t, m, agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "objects"})
	if passed.Status != "passed" {
		t.Fatalf("restored objects: %+v", passed)
	}
	for _, recapture := range []bool{false, true} {
		if recapture {
			input := candidate.Request
			input.RequestID = chatmodel.NewID()
			candidate = captureCandidateForTest(t, m, input)
		}
		submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
		review := reviewWorkHostForTest(t, m, submission.ID)
		if review.OrdinaryEligible || review.Checks[0].Status != "failed" || !slices.Contains(review.Reasons, "failed_host_check") {
			t.Fatalf("known failure was concealed by new success/candidate: %+v", review)
		}
	}
}

func TestWorkHostCheckMissingObjectsRemainUnverifiedAndHistoryIsReadOnly(t *testing.T) {
	t.Parallel()
	m, candidate, directory := workHostCheckFixture(t, "sha1")
	blob := sessionFileGit(t, directory, "rev-parse", candidate.Head+":artifact.txt")
	if err := os.Remove(filepath.Join(directory, ".git", "objects", blob[:2], blob[2:])); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		result := verifyWorkHostForTest(t, m, agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "objects"})
		if result.Status != "unverified" || result.Source == "host_verified" || len(result.Calls) == 0 {
			t.Fatalf("unavailable objects qualified: %+v", result)
		}
	}
	var page struct {
		Items []agentWorkHostCheck
		Next  int64
	}
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "host_checks", map[string]any{"candidate_id": candidate.ID}).data(t), &page); err != nil || len(page.Items) != 2 || page.Next == 0 {
		t.Fatalf("bounded history: %+v (%v)", page, err)
	}
	after := page.Next
	page.Items, page.Next = nil, 0
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "host_checks", map[string]any{"candidate_id": candidate.ID, "after": after}).data(t), &page); err != nil || len(page.Items) != 1 || page.Next != 0 {
		t.Fatalf("continued history: %+v (%v)", page, err)
	}
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	if review := reviewWorkHostForTest(t, m, submission.ID); review.OrdinaryEligible || review.Checks[0].Status != "missing" {
		t.Fatalf("unverified check satisfied requirement: %+v", review)
	}
}

func TestWorkHostCheckHumanHistoryDoesNotRestoreAgentGrant(t *testing.T) {
	t.Parallel()
	m, candidate, directory := workHostCheckFixture(t, "sha1")
	result := verifyWorkHostForTest(t, m, agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "objects"})
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	if !slices.Contains(submission.HostCheckIDs, result.ID) {
		t.Fatal("submission lost its original host evidence references")
	}
	token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	m.identity = identity
	f := workHumanFixture{m, token, candidate, submission, directory}
	m.release()
	view := f.review(t)
	if !view.Review.OrdinaryEligible || view.Review.Verification != "host_verified" {
		t.Fatalf("history lost real source: %+v", view.Review)
	}
	var page struct{ Items []agentWorkHostCheck }
	body, _ := json.Marshal(view.HostChecks)
	if err := json.Unmarshal(body, &page); err != nil || len(page.Items) != 1 || page.Items[0].ID != result.ID {
		t.Fatal("human review lost host receipts", err)
	}
	humanWorkResult[any](t, f, agentWorkHumanRequest{OriginChat: m.origin, Operation: "host_checks", SubmissionID: submission.ID})
	if !remoteWorkCall(t, m.a, m.config, "verify_check", agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "objects"}).Result.IsError {
		t.Fatal("history restored the old Agent grant")
	}
	requireHumanWorkDenied(t, f, map[string]any{"origin_chat": m.origin, "operation": "host_checks", "submission_id": submission.ID, "source": "host_verified"})
}

func TestWorkHostCheckGitlinkAndOversizedObjectsStayUnverified(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"gitlink", "oversized"} {
		t.Run(scenario, func(t *testing.T) {
			m, candidate, directory := workHostCheckFixture(t, "sha1")
			if scenario == "gitlink" {
				sessionFileGit(t, directory, "update-index", "--add", "--cacheinfo", "160000,"+candidate.Head+",module")
			} else {
				writeSessionFile(t, directory, "large.txt", strings.Repeat("x", workCandidateBytes+1))
				sessionFileGit(t, directory, "add", "large.txt")
			}
			sessionFileGit(t, directory, "commit", "-m", "unsupported fixture")
			input := candidate.Request
			input.RequestID, input.Commit = chatmodel.NewID(), sessionFileGit(t, directory, "rev-parse", "HEAD")
			candidate = captureCandidateForTest(t, m, input)
			check := verifyWorkHostForTest(t, m, agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "objects"})
			if check.Status != "unverified" || check.Source == "host_verified" || check.Verification != "unverified" {
				t.Fatalf("incomplete scope qualified: %+v", check)
			}
		})
	}
}

func TestWorkHostCheckPreservesProtectedAndPrivateProjectBoundaries(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"protected", "private", "symlink"} {
		t.Run(scenario, func(t *testing.T) {
			m, candidate, directory := workHostCheckFixture(t, "sha1")
			path := ".env"
			if scenario == "private" {
				path = "private/secret.txt"
			}
			if scenario == "symlink" {
				path = "link.txt"
			}
			writeSessionFile(t, directory, path, "Private protected object")
			sessionFileGit(t, directory, "add", path)
			sessionFileGit(t, directory, "commit", "-m", "boundary fixture")
			input := candidate.Request
			input.RequestID, input.Commit = chatmodel.NewID(), sessionFileGit(t, directory, "rev-parse", "HEAD")
			candidate = captureCandidateForTest(t, m, input)
			blob := sessionFileGit(t, directory, "rev-parse", candidate.Head+":"+path)
			if scenario == "private" {
				if _, err := m.a.store.SaveProject(Project{Name: "Private host check fixture", Path: filepath.Join(directory, "private")}); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "symlink" {
				if err := os.Remove(filepath.Join(directory, path)); err != nil {
					t.Fatal(err)
				}
				outside := writeSessionFile(t, t.TempDir(), "outside.txt", "Not authorized")
				if err := os.Symlink(outside, filepath.Join(directory, path)); err != nil {
					t.Fatal(err)
				}
			}
			check := verifyWorkHostForTest(t, m, agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "objects"})
			if check.Status != "unverified" || check.Reason != "git_tree_path_unavailable" {
				t.Fatalf("protected path qualified: %+v", check)
			}
			for _, call := range check.Calls {
				if slices.Contains(call.Args, blob) {
					t.Fatal("unauthorized object content was read")
				}
			}
		})
	}
}

func TestWorkHostCheckCannotSkipOtherChecksAndKeepsMixedSources(t *testing.T) {
	t.Parallel()
	m, candidate, directory := workHostCheckFixture(t, "sha1", agentWorkCheckRequirement{ID: "tests", Description: "Confirm actual tests separately", Sources: []string{"human_confirmed"}})
	verifyWorkHostForTest(t, m, agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "objects"})
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	review := reviewWorkHostForTest(t, m, submission.ID)
	if review.OrdinaryEligible || review.Checks[0].Status != "passed" || review.Checks[1].Status != "missing" {
		t.Fatalf("integrity substituted for tests: %+v", review)
	}
	if !remoteWorkCall(t, m.a, m.config, "verify_check", agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "tests"}).Result.IsError {
		t.Fatal("undeclared method was inferred from check text")
	}
	if !remoteWorkCall(t, m.a, m.config, "decide_candidate", agentWorkDecisionInput{submission.ID, chatmodel.NewID(), review.Version, "accept", "PASS claimed"}).Result.IsError {
		t.Fatal("missing required tests were accepted")
	}
	token, identity, err := m.a.store.login(m.identity.User.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	m.identity = identity
	f := workHumanFixture{m, token, candidate, submission, directory}
	humanWorkResult[agentWorkHumanChecks](t, f, agentWorkHumanRequest{OriginChat: m.origin, Operation: "confirm_checks", SubmissionID: submission.ID, RequestID: chatmodel.NewID(), ReviewVersion: review.Version, Checks: []agentWorkHumanCheckInput{{CheckID: "tests", Status: "passed", Basis: "Independently confirmed tests for this exact candidate"}}})
	confirmed := f.review(t).Review
	if !confirmed.OrdinaryEligible || confirmed.Verification != "verified" || confirmed.Checks[0].Source != "host_verified" || confirmed.Checks[1].Source != "human_confirmed" {
		t.Fatalf("mixed sources lost their actual origins: %+v", confirmed)
	}
}

func TestWorkHostCheckRevocationBlocksNewChecksAndReceiptRetries(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"membership", "archived", "grant"} {
		t.Run(scenario, func(t *testing.T) {
			m, candidate, _ := workHostCheckFixture(t, "sha1")
			input := agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "objects"}
			verifyWorkHostForTest(t, m, input)
			switch scenario {
			case "membership":
				if _, err := m.a.store.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, m.project, m.identity.User.ID); err != nil {
					t.Fatal(err)
				}
			case "archived":
				if _, err := m.a.store.db.Exec(`UPDATE projects SET archived=1 WHERE id=?`, m.project); err != nil {
					t.Fatal(err)
				}
			case "grant":
				m.release()
			}
			if !remoteWorkCall(t, m.a, m.config, "verify_check", input).Result.IsError {
				t.Fatal("receipt retry bypassed current permission")
			}
			input.RequestID = chatmodel.NewID()
			if !remoteWorkCall(t, m.a, m.config, "verify_check", input).Result.IsError {
				t.Fatal("revocation admitted a new check")
			}
			var count int
			if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_host_checks`).Scan(&count); err != nil || count != 1 {
				t.Fatal("revoked call wrote facts", count, err)
			}
		})
	}
}

func TestWorkHostCheckRequiresExplicitMethodCurrentScopeAndImmutableCandidate(t *testing.T) {
	t.Parallel()
	m, candidate, directory := workHostCheckFixture(t, "sha1")
	input := candidate.Request
	input.Kind, input.Commit, input.Paths, input.RequestID = "files", "", []string{"artifact.txt"}, chatmodel.NewID()
	mutable := captureCandidateForTest(t, m, input)
	for _, in := range []agentWorkHostCheckInput{{mutable.ID, chatmodel.NewID(), "objects"}, {candidate.ID, chatmodel.NewID(), "tests"}} {
		if !remoteWorkCall(t, m.a, m.config, "verify_check", in).Result.IsError {
			t.Fatal("mutable candidate or arbitrary check label qualified")
		}
	}
	remoteWorkCall(t, m.a, m.config, "save_spec", map[string]any{"work_id": candidate.WorkID, "revision": candidate.SpecRevision, "goal": "New goal", "scope": "Project artifacts", "acceptance": "New requirements"}).data(t)
	if !remoteWorkCall(t, m.a, m.config, "verify_check", agentWorkHostCheckInput{candidate.ID, chatmodel.NewID(), "objects"}).Result.IsError {
		t.Fatal("stale requirements admitted check")
	}
	if _, err := os.Stat(filepath.Join(directory, ".git")); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_host_checks`).Scan(&count); err != nil || count != 0 {
		t.Fatal("denied checks persisted facts", count, err)
	}
	for _, method := range []string{"shell", "git_tree_integrity; arbitrary", ""} {
		check := agentWorkCheckRequirement{ID: "check", Description: "Check", Sources: []string{"human_confirmed"}, Verifier: method}
		if err := validateWorkChecks([]agentWorkCheckRequirement{check}); (method != "") != (err != nil) {
			t.Fatalf("invalid verifier contract accepted: %+v %v", check, err)
		}
	}
}
