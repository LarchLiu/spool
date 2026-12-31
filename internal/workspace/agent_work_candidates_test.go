package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func workCandidateFixture(t *testing.T) (federationCodeModeFixture, agentWorkItem, agentWorkExecutionRef, string) {
	t.Helper()
	return workCandidateFixtureWithChecks(t, nil)
}

func workCandidateFixtureWithChecks(t *testing.T, checks []agentWorkCheckRequirement) (federationCodeModeFixture, agentWorkItem, agentWorkExecutionRef, string) {
	t.Helper()
	return workCandidateRunnerFixture(t, &fakeRunner{}, checks)
}

func workCandidateRunnerFixture(t *testing.T, runner agent.AgentRunner, checks []agentWorkCheckRequirement) (federationCodeModeFixture, agentWorkItem, agentWorkExecutionRef, string) {
	t.Helper()
	m := newLocalDelegationCapabilityFixture(t, runner)
	var spec agentWorkSpec
	input := map[string]any{"goal": "Review the result", "scope": "Project artifacts", "acceptance": "Explain the exact artifact", "input_excerpt": "Review the remote project"}
	if checks != nil {
		input["required_checks"] = checks
	}
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_spec", input).data(t), &spec); err != nil {
		t.Fatal(err)
	}
	var item agentWorkItem
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_item", map[string]any{
		"work_id": spec.WorkID, "spec_revision": spec.Revision, "deliverable": "Review result", "required": true, "agent": "codex",
	}).data(t), &item); err != nil {
		t.Fatal(err)
	}
	var ref agentWorkExecutionRef
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "bind_parent", item.agentWorkAssignmentRef).data(t), &ref); err != nil {
		t.Fatal(err)
	}
	project, err := m.a.store.Project(m.project)
	if err != nil {
		t.Fatal(err)
	}
	ref.Conversation = ""
	return m, item, ref, project.Path
}

func captureCandidateForTest(t *testing.T, m federationCodeModeFixture, in agentWorkCandidateInput) agentWorkCandidate {
	t.Helper()
	var candidate agentWorkCandidate
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "capture_candidate", in).data(t), &candidate); err != nil {
		t.Fatal(err)
	}
	if !chatmodel.ValidID(candidate.ID) || candidate.Verification != "unverified" || candidate.Source != "host_observed" {
		t.Fatalf("identity capture falsely asserted verification: %+v", candidate)
	}
	return candidate
}

func TestWorkCandidateFilesAreDurableBoundedAndUnverified(t *testing.T) {
	t.Parallel()
	m, item, ref, directory := workCandidateFixture(t)
	artifact := writeSessionFile(t, directory, "report.txt", "Initial artifact")
	input := agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"report.txt"}}
	first := captureCandidateForTest(t, m, input)
	if first.Digest == "" || first.FileCount != 1 || first.Immutable || first.IdentityVerified || first.Reason != "write_coordination_unavailable" ||
		first.ItemID != item.ItemID || first.ItemRevision != item.ItemRevision || first.WorkID != item.WorkID || first.SpecRevision != item.SpecRevision {
		t.Fatalf("incomplete scoped file identity: %+v", first)
	}
	writeSessionFile(t, directory, "report.txt", "Changed artifact")
	if retry := captureCandidateForTest(t, m, input); retry.ID != first.ID || retry.Digest != first.Digest {
		t.Fatalf("retry overwrote the original candidate: %+v", retry)
	}
	input.RequestID = chatmodel.NewID()
	second := captureCandidateForTest(t, m, input)
	if second.Digest == first.Digest {
		t.Fatal("artifact content change did not change identity")
	}
	writeSessionFile(t, directory, "report.txt", "Initial artifact")
	if err := os.Chtimes(artifact, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	input.RequestID = chatmodel.NewID()
	third := captureCandidateForTest(t, m, input)
	if third.Digest != first.Digest || third.IdentityVerified || third.Verification != "unverified" {
		t.Fatal("modify/restore or unchanged digest must not prove coordinated verification")
	}
	var page struct {
		Items []agentWorkCandidate
		Next  int64
	}
	args := map[string]any{"item_id": item.ItemID, "item_revision": item.ItemRevision}
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "candidates", args).data(t), &page); err != nil || len(page.Items) != 2 || page.Next == 0 || page.Items[0].ID != first.ID || page.Items[1].ID != second.ID {
		t.Fatalf("candidate facts were lost or not bounded: %+v (%v)", page, err)
	}
	args["after"] = page.Next
	page.Items, page.Next = nil, 0
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "candidates", args).data(t), &page); err != nil || len(page.Items) != 1 || page.Items[0].ID != third.ID || page.Next != 0 {
		t.Fatalf("candidate page skipped an identity: %+v (%v)", page, err)
	}
	// 描述修订使新采集失效，但旧事实仍可读取，不借读取恢复执行。
	remoteWorkCall(t, m.a, m.config, "save_spec", map[string]any{"work_id": item.WorkID, "revision": item.SpecRevision,
		"goal": "Revised goal", "scope": "Project artifacts", "acceptance": "New requirements"}).data(t)
	input.RequestID = chatmodel.NewID()
	if !remoteWorkCall(t, m.a, m.config, "capture_candidate", input).Result.IsError {
		t.Fatal("stale work description allowed a new candidate")
	}
	remoteWorkCall(t, m.a, m.config, "candidates", args).data(t)
	// SQLite 中只保存身份和范围，不复制产物正文或原生历史。
	var stored string
	if err := m.a.store.db.QueryRow(`SELECT body FROM agent_work_candidates WHERE candidate_id=?`, first.ID).Scan(&stored); err != nil || strings.Contains(stored, "Initial artifact") {
		t.Fatalf("candidate did not persist an identity-only record: %s (%v)", stored, err)
	}
}

func TestWorkCandidateGitIncludesIndexAndUntrackedContent(t *testing.T) {
	t.Parallel()
	m, _, ref, directory := workCandidateFixture(t)
	sessionFileGit(t, directory, "init", "-b", "candidate-fixture")
	writeSessionFile(t, directory, "tracked.txt", "Original")
	writeSessionFile(t, directory, "src/code.txt", "Code")
	writeSessionFile(t, directory, " spaced /code.txt", "Spaced directory")
	sessionFileGit(t, directory, "add", ".")
	sessionFileGit(t, directory, "commit", "-m", "candidate fixture")
	commit := sessionFileGit(t, directory, "rev-parse", "HEAD")
	input := agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: commit}
	fixed := captureCandidateForTest(t, m, input)
	if fixed.Head != commit || fixed.Tree == "" || !fixed.Immutable || !fixed.IdentityVerified || fixed.Reason != "checks_not_bound" {
		t.Fatalf("fixed commit was not pinned or was accepted without checks: %+v", fixed)
	}
	// replace refs 不能把另一个 tree 冒充为确切 commit 的候选身份。
	writeSessionFile(t, directory, "src/code.txt", "Replacement code")
	sessionFileGit(t, directory, "add", "src/code.txt")
	tree := sessionFileGit(t, directory, "write-tree")
	replacement := sessionFileGit(t, directory, "commit-tree", tree, "-m", "replacement fixture")
	sessionFileGit(t, directory, "replace", commit, replacement)
	input.RequestID = chatmodel.NewID()
	if observed := captureCandidateForTest(t, m, input); observed.Tree != fixed.Tree || observed.Head != commit {
		t.Fatal("replace refs changed the identity of an immutable commit")
	}
	sessionFileGit(t, directory, "replace", "-d", commit)
	input = agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "git_worktree"}
	writeSessionFile(t, directory, "tracked.txt", "Index A")
	sessionFileGit(t, directory, "add", "tracked.txt")
	writeSessionFile(t, directory, "tracked.txt", "Working contents")
	writeSessionFile(t, directory, "untracked.txt", "Artifact A")
	first := captureCandidateForTest(t, m, input)
	writeSessionFile(t, directory, "tracked.txt", "Index B")
	sessionFileGit(t, directory, "add", "tracked.txt")
	writeSessionFile(t, directory, "tracked.txt", "Working contents")
	input.RequestID = chatmodel.NewID()
	second := captureCandidateForTest(t, m, input)
	if second.Digest == first.Digest {
		t.Fatal("different index content with identical worktree was ignored")
	}
	writeSessionFile(t, directory, "untracked.txt", "Artifact B")
	input.RequestID = chatmodel.NewID()
	third := captureCandidateForTest(t, m, input)
	if third.Digest == second.Digest {
		t.Fatal("untracked artifact content was ignored")
	}
	if err := os.Remove(filepath.Join(directory, "tracked.txt")); err != nil {
		t.Fatal(err)
	}
	input.RequestID = chatmodel.NewID()
	deleted := captureCandidateForTest(t, m, input)
	if deleted.Digest == third.Digest || deleted.Head != commit || deleted.Immutable || deleted.IdentityVerified {
		t.Fatal("deleted worktree content was ignored or incorrectly verified")
	}
	// 项目是仓库子目录时固定的是该目录对应的 tree，而非整个仓库 tree。
	input.Kind, input.Commit, input.RequestID = "git_commit", commit, chatmodel.NewID()
	scoped, err := m.a.observeWorkCandidate(t.Context(), filepath.Join(directory, "src"), m.project, input)
	if err != nil || scoped.Tree != sessionFileGit(t, directory, "rev-parse", commit+":src") || scoped.Tree == fixed.Tree {
		t.Fatalf("subdirectory candidate escaped its scope: %+v (%v)", scoped, err)
	}
	spaced, err := m.a.observeWorkCandidate(t.Context(), filepath.Join(directory, " spaced "), m.project, input)
	if err != nil || spaced.Tree != sessionFileGit(t, directory, "rev-parse", commit+": spaced ") {
		t.Fatalf("directory whitespace changed the candidate scope: %+v (%v)", spaced, err)
	}
}

func TestWorkCandidateScopeAndFailureBoundaries(t *testing.T) {
	t.Parallel()
	m, item, ref, directory := workCandidateFixture(t)
	writeSessionFile(t, directory, "report.txt", "Local artifact")
	input := agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"report.txt"}}
	first := captureCandidateForTest(t, m, input)
	deny := func(in agentWorkCandidateInput) {
		t.Helper()
		if !remoteWorkCall(t, m.a, m.config, "capture_candidate", in).Result.IsError {
			t.Fatalf("invalid candidate accepted: %+v", in)
		}
	}
	for _, path := range []string{"../outside", ".", "missing.txt", ".env", "report.txt\nother", "report.txt\x00other"} {
		in := input
		in.RequestID, in.Paths = chatmodel.NewID(), []string{path}
		deny(in)
	}
	in := input
	in.Paths = []string{"other.txt"}
	deny(in) // 同一 request ID 不能绑定新的输入。
	in = input
	in.RequestID, in.Execution.TurnID = chatmodel.NewID(), chatmodel.NewID()
	deny(in)
	in = input
	in.RequestID, in.Execution.Server = chatmodel.NewID(), chatmodel.NewID()
	deny(in) // 不在源宿主伪造远端 host_verified。
	outside := writeSessionFile(t, t.TempDir(), "outside.txt", "Private fixture")
	if err := os.Symlink(outside, filepath.Join(directory, "link.txt")); err != nil {
		t.Fatal(err)
	}
	in = input
	in.RequestID, in.Paths = chatmodel.NewID(), []string{"link.txt"}
	deny(in)
	writeSessionFile(t, directory, "large.txt", strings.Repeat("x", workCandidateBytes+1))
	in.RequestID, in.Paths = chatmodel.NewID(), []string{"large.txt"}
	deny(in)
	private := filepath.Join(directory, "private")
	writeSessionFile(t, directory, "private/secret.txt", "Private project artifact")
	if _, err := m.a.store.SaveProject(Project{Name: "Private candidate fixture", Path: private}); err != nil {
		t.Fatal(err)
	}
	in.RequestID, in.Paths = chatmodel.NewID(), []string{"private/secret.txt"}
	deny(in)
	var count int
	if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_candidates`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("failed capture left a partial record: %d (%v)", count, err)
	}
	other, err := m.a.store.CreateChat(m.identity.User.ID, m.project, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	otherFixture := newFederationCodeModeFixture(t, remoteFixture{a: m.a, identity: m.identity, project: m.project, origin: other.ID})
	if !remoteWorkCall(t, m.a, otherFixture.config, "candidates", item.agentWorkAssignmentRef).Result.IsError {
		t.Fatal("another parent chat read candidate facts")
	}
	if _, err := m.a.store.db.Exec(`UPDATE projects SET archived=1 WHERE id=?`, m.project); err != nil {
		t.Fatal(err)
	}
	if !remoteWorkCall(t, m.a, m.config, "candidates", item.agentWorkAssignmentRef).Result.IsError {
		t.Fatal("archived project still exposed candidate facts")
	}
	var id string
	if err := m.a.store.db.QueryRow(`SELECT candidate_id FROM agent_work_candidates`).Scan(&id); err != nil || id != first.ID {
		t.Fatal("authorization change deleted historical candidate facts")
	}
}

func TestWorkCandidateCapturesOnlyTheOwnedChildExecution(t *testing.T) {
	t.Parallel()
	runner := &agentTaskMessageTestRunner{started: make(chan agent.AgentRequest, 1), advance: make(chan struct{}, 1)}
	m := newLocalDelegationCapabilityFixture(t, runner)
	var spec agentWorkSpec
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_spec", map[string]any{"goal": "Review", "scope": "Project artifacts", "acceptance": "Explain result", "input_excerpt": "Review the remote project"}).data(t), &spec); err != nil {
		t.Fatal(err)
	}
	var item agentWorkItem
	if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "save_item", map[string]any{"work_id": spec.WorkID, "spec_revision": spec.Revision, "deliverable": "Review", "required": true, "agent": "codex"}).data(t), &item); err != nil {
		t.Fatal(err)
	}
	var task remoteAgentMCPTask
	if err := json.Unmarshal(m.execute(t, "delegate", map[string]any{"server": "local", "project": m.project, "agent": "codex", "message": "Review the artifact", "request_id": chatmodel.NewID(), "work": item.agentWorkAssignmentRef}, allowFederationCodeMode).data(t), &task); err != nil {
		t.Fatal(err)
	}
	var request agent.AgentRequest
	select {
	case request = <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("child did not start")
	}
	writeSessionFile(t, request.WorkingDirectory, "report.txt", "Child artifact")
	in := agentWorkCandidateInput{Execution: agentWorkExecutionRef{Server: "local", TaskID: task.ID, TurnID: task.TurnID}, RequestID: chatmodel.NewID(), Kind: "files", Paths: []string{"report.txt"}}
	candidate := captureCandidateForTest(t, m, in)
	if candidate.ItemID != item.ItemID || candidate.Request.Execution.TaskID != task.ID || candidate.Request.Execution.TurnID != task.TurnID {
		t.Fatal("child identity lost its admitted execution")
	}
	if !remoteWorkCall(t, m.a, request.MCP, "capture_candidate", in).Result.IsError {
		t.Fatal("Worker gained parent candidate collection authority")
	}
	in.Execution.TaskID, in.RequestID = chatmodel.NewID(), chatmodel.NewID()
	if !remoteWorkCall(t, m.a, m.config, "capture_candidate", in).Result.IsError {
		t.Fatal("unowned child execution was accepted")
	}
}
