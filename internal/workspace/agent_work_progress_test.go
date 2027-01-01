package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
)

func workProgressForTest(t *testing.T, m federationCodeModeFixture, native string) agentWorkProgressBatch {
	t.Helper()
	batch, err := m.a.workProgressForRequest(t.Context(), agent.AgentRequest{ChatID: m.origin, TurnID: m.turn, Backend: chatmodel.BackendCodex, MCP: m.config}, agent.AgentResult{SessionID: native})
	if err != nil {
		t.Fatal(err)
	}
	return batch
}
func workProgressStateForTest(t *testing.T, m federationCodeModeFixture, item string) agentWorkProgressState {
	t.Helper()
	state, err := readWorkJSON[agentWorkProgressState](m.a.store.db.QueryRow(`SELECT body FROM agent_work_progress WHERE origin_chat=? AND origin_turn=? AND item_id=?`, m.origin, m.turn, item))
	if err != nil {
		t.Fatal(err)
	}
	return state
}
func workProgressCheck(t *testing.T, m federationCodeModeFixture, candidate agentWorkCandidate) agentWorkHostCheck {
	t.Helper()
	return verifyWorkHostForTest(t, m, agentWorkHostCheckInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), CheckID: "objects"})
}
func workProgressReject(t *testing.T, m federationCodeModeFixture, submission agentWorkSubmission) {
	t.Helper()
	review := reviewWorkHostForTest(t, m, submission.ID)
	remoteWorkCall(t, m.a, m.config, "decide_candidate", agentWorkDecisionInput{SubmissionID: submission.ID, RequestID: chatmodel.NewID(), ReviewVersion: review.Version, Decision: "reject", Reason: "Same   unresolved issue"}).data(t)
}

func TestWorkProgressUnsubmittedRemoteCandidateSkipsObservation(t *testing.T) {
	t.Parallel()
	m, in, _, _ := remoteCandidateFixture(t)
	captureCandidateForTest(t, m, in)
	if batch := workProgressForTest(t, m, "native-parent"); batch.State != "" || len(batch.Items) != 0 {
		t.Fatalf("unprepared remote candidate produced a progress notice: %+v", batch)
	}
	for _, table := range []string{"agent_work_progress", "agent_work_progress_notices", "agent_work_progress_round_trips", "agent_work_progress_candidates"} {
		var count int
		if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE origin_chat=?`, m.origin).Scan(&count); err != nil || count != 0 {
			t.Fatalf("skipped remote observation persisted %s: %d %v", table, count, err)
		}
	}
}

func TestWorkProgressProductionChecksIgnoreReportsAndDeduplicateRoundTrips(t *testing.T) {
	t.Parallel()
	m, candidate, _ := workHostCheckFixture(t, "sha1")
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	parentCandidateReport(t, m, candidate.Request.Execution, agentWorkReportContent{Status: "failed", Reason: "Same   unresolved issue"})
	workProgressReject(t, m, submission)
	first := workProgressCheck(t, m, candidate)
	if batch := workProgressForTest(t, m, "native-parent"); batch.State != "" {
		t.Fatalf("baseline prompted: %+v", batch)
	}
	baseline := workProgressStateForTest(t, m, candidate.ItemID)
	for n := 0; n < 3; n++ {
		parentCandidateReport(t, m, candidate.Request.Execution, agentWorkReportContent{Status: "progress", Completed: fmt.Sprintf("Repeated log %d", n), Evidence: "Worker self-description is not evidence"})
		parentCandidateReport(t, m, candidate.Request.Execution, agentWorkReportContent{Status: "failed", Reason: "Same unresolved issue"})
		ready := readyCandidateReport(t, m, candidate)
		recordEvidenceForTest(t, m, agentWorkEvidenceInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), ReportID: ready.ID, CheckName: "worker self-check"})
		submission = submitCandidateForTest(t, m, candidate, ready, chatmodel.NewID())
		workProgressReject(t, m, submission)
		if batch := workProgressForTest(t, m, "native-parent"); batch.State != "" {
			t.Fatalf("report/read count prompted: %+v", batch)
		}
	}
	if got := workProgressStateForTest(t, m, candidate.ItemID); got.Fingerprint != baseline.Fingerprint || got.UnchangedRoundTrips != 0 {
		t.Fatalf("claims advanced progress: %+v baseline=%+v", got, baseline)
	}
	// 稳定请求重试不再执行；同内容重捕获不能移除、重加证据，或借新报告标识制造进展。
	if retry := verifyWorkHostForTest(t, m, first.Request); retry.ID != first.ID {
		t.Fatal("check retry changed execution")
	}
	input := candidate.Request
	input.RequestID = chatmodel.NewID()
	candidate = captureCandidateForTest(t, m, input)
	submission = submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	workProgressReject(t, m, submission)
	if batch := workProgressForTest(t, m, "native-parent"); batch.State != "" {
		t.Fatalf("recapture prompted: %+v", batch)
	}
	if got := workProgressStateForTest(t, m, candidate.ItemID); got.Fingerprint != baseline.Fingerprint {
		t.Fatalf("identical recapture changed fingerprint: %+v", got)
	}
	for n := 1; n <= 2; n++ {
		workProgressCheck(t, m, candidate)
		batch := workProgressForTest(t, m, "native-parent")
		want := ""
		if n == 2 {
			want = "replan"
		}
		if batch.State != want {
			t.Fatalf("actual trip %d: %+v", n, batch)
		}
	}
	for range 3 {
		if batch := workProgressForTest(t, m, "native-parent"); batch.State != "" {
			t.Fatalf("repeated observation reminded: %+v", batch)
		}
	}
	workProgressCheck(t, m, candidate)
	if batch := workProgressForTest(t, m, "native-parent"); batch.State != "take_over" {
		t.Fatalf("third unchanged trip did not hand back: %+v", batch)
	}
	if got := workProgressStateForTest(t, m, candidate.ItemID); got.UnchangedRoundTrips != 3 || got.State != "take_over" {
		t.Fatalf("wrong persisted state: %+v", got)
	}
	var count int
	if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_progress_notices WHERE origin_chat=?`, m.origin).Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate reminder reservation: %d %v", count, err)
	}
}

func TestWorkProgressSubstantiveCandidateAndEvidenceReset(t *testing.T) {
	t.Parallel()
	m, candidate, directory := workHostCheckFixture(t, "sha1")
	workProgressCheck(t, m, candidate)
	workProgressForTest(t, m, "native-parent")
	for range 2 {
		workProgressCheck(t, m, candidate)
		workProgressForTest(t, m, "native-parent")
	}
	if got := workProgressStateForTest(t, m, candidate.ItemID); got.State != "replan" {
		t.Fatal(got)
	}
	writeSessionFile(t, directory, "artifact.txt", "Substantive new artifact")
	sessionFileGit(t, directory, "add", "artifact.txt")
	sessionFileGit(t, directory, "commit", "-m", "substantive candidate")
	input := candidate.Request
	input.RequestID = chatmodel.NewID()
	input.Commit = sessionFileGit(t, directory, "rev-parse", "HEAD")
	candidate = captureCandidateForTest(t, m, input)
	if batch := workProgressForTest(t, m, "native-parent"); batch.State != "" {
		t.Fatalf("new candidate was handed back: %+v", batch)
	}
	if got := workProgressStateForTest(t, m, candidate.ItemID); got.State != "observing" || got.UnchangedRoundTrips != 0 {
		t.Fatal(got)
	}
	// 新内容首次获得真实证据属于实质进展，不是停滞。
	workProgressCheck(t, m, candidate)
	if batch := workProgressForTest(t, m, "native-parent"); batch.State != "" {
		t.Fatal(batch)
	}
	if got := workProgressStateForTest(t, m, candidate.ItemID); got.UnchangedRoundTrips != 0 {
		t.Fatal(got)
	}
}

func TestWorkProgressSameFingerprintCannotRemindAgain(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, false)
	grant := delegationTestGrant(f.m.a, f.m.config)
	facts := workProgressFacts{Candidate: "same", Issues: []string{"issue"}, Dependencies: []string{"same-dependency:waiting"}}
	summary := agentWorkProgressState{WorkID: f.candidate.WorkID, SpecRevision: f.candidate.SpecRevision, agentWorkAssignmentRef: f.candidate.agentWorkAssignmentRef, OriginTurn: grant.turn}
	serial := 0
	record := func(facts workProgressFacts, newTrip bool) (agentWorkProgressState, bool) {
		t.Helper()
		value, err := f.m.a.parentWorkOperation(t.Context(), grant, true, func(tx *sql.Tx) (any, error) {
			trips := []workProgressTrip{}
			if newTrip {
				serial++
				trips = append(trips, workProgressTrip{Key: fmt.Sprintf("actual:%d", serial), Lane: "execution", Fingerprint: workTestDigest(facts)})
			}
			state, notice, err := recordWorkProgress(t.Context(), tx, grant, facts, summary, trips, true)
			return struct {
				State  agentWorkProgressState
				Notice bool
			}{state, notice}, err
		})
		if err != nil {
			t.Fatal(err)
		}
		result := value.(struct {
			State  agentWorkProgressState
			Notice bool
		})
		return result.State, result.Notice
	}
	record(facts, true)
	record(facts, true)
	if state, notice := record(facts, true); !notice || state.State != "replan" {
		t.Fatal(state, notice)
	}
	for range 3 {
		if state, notice := record(facts, false); notice || state.UnchangedRoundTrips != 2 || state.State != "replan" {
			t.Fatal("same dependency wait consumed round-trip budget", state, notice)
		}
	}
	changed := facts
	changed.Evidence = []string{"new actual evidence"}
	if state, notice := record(changed, false); notice || state.UnchangedRoundTrips != 0 {
		t.Fatal(state, notice)
	}
	record(facts, false)
	record(facts, true)
	if state, notice := record(facts, true); !notice || state.State != "take_over" {
		t.Fatalf("same fingerprint reminded again: %+v %v", state, notice)
	}
}

func TestWorkProgressRealMCPNativeOutputDeduplicatesRepeatedReadsAndLogs(t *testing.T) {
	t.Parallel()
	m, candidate, input := workCheckFixture(t)
	firstMCP := true
	read := func(input agentWorkCheckInput) {
		t.Helper()
		if firstMCP {
			body, _ := json.Marshal(input)
			workCheckRPC(t, m, `return await api.call("work.read_check",`+string(body)+`);`).data(t)
			firstMCP = false
		} else {
			// 保留一次真实 guest/HTTP 代表路径，矩阵复用生产 dispatcher 与交付边界，不再启动 guest。
			remoteWorkCall(t, m.a, m.config, "read_check", input).data(t)
		}
	}
	read(input)
	workProgressForTest(t, m, "native-parent")
	baseline := workProgressStateForTest(t, m, candidate.ItemID)
	m.a.liveMu.Lock()
	originalParts := slices.Clone(m.a.live[m.origin].Parts)
	m.a.liveMu.Unlock()
	setWorkCheckParts(t, m, nil)
	if batch := workProgressForTest(t, m, "native-parent"); batch.State != "" || workProgressStateForTest(t, m, candidate.ItemID).Fingerprint != baseline.Fingerprint {
		t.Fatal("unavailable old output manufactured new progress", batch)
	}
	setWorkCheckParts(t, m, originalParts)
	for range 2 {
		input.RequestID = chatmodel.NewID()
		read(input)
	}
	if batch := workProgressForTest(t, m, "native-parent"); batch.State != "" {
		t.Fatalf("duplicate native reads counted as trips: %+v", batch)
	}
	if got := workProgressStateForTest(t, m, candidate.ItemID); got.Fingerprint != baseline.Fingerprint || got.UnchangedRoundTrips != 0 {
		t.Fatalf("duplicate read advanced: %+v", got)
	}
	// 同输出的新原生工具调用是实际往返，但不是新内容。
	for n := 1; n <= 3; n++ {
		code := 0
		id := fmt.Sprintf("actual-tool-%d", n)
		m.a.liveMu.Lock()
		parts := slices.Clone(m.a.live[m.origin].Parts)
		m.a.liveMu.Unlock()
		output := "Private native output: PASS"
		if n == 2 {
			output += "\nPrivate native output: PASS\nPrivate native output: PASS"
		}
		parts = append(parts, chatmodel.Part{ID: id, Kind: "tool_use", Role: "assistant", Name: "shell", Text: "make test", Native: &chatmodel.ToolNative{Status: chatmodel.ToolCompleted, ExitCode: &code}}, chatmodel.Part{ID: id, Kind: "tool_result", Role: "tool", Text: output, Native: &chatmodel.ToolNative{Status: chatmodel.ToolCompleted}})
		setWorkCheckParts(t, m, parts)
		var page struct{ Items []workCheckTool }
		if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "check_tools", map[string]any{"candidate_id": candidate.ID}).data(t), &page); err != nil {
			t.Fatal(err)
		}
		tool := page.Items[slices.IndexFunc(page.Items, func(tool workCheckTool) bool { return tool.ID == id })]
		read(agentWorkCheckInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), ToolRef: tool.Ref, ToolVersion: tool.Version})
		before := checkReadCount(t, m)
		batch := workProgressForTest(t, m, "native-parent")
		want := map[int]string{1: "", 2: "replan", 3: "take_over"}[n]
		if batch.State != want || checkReadCount(t, m) != before {
			t.Fatalf("native trip %d: %+v, detector created receipts", n, batch)
		}
	}
	var body string
	if err := m.a.store.db.QueryRow(`SELECT body FROM agent_work_progress WHERE origin_chat=?`, m.origin).Scan(&body); err != nil || strings.Contains(body, "Private native output") || strings.Contains(body, m.config.Token) {
		t.Fatalf("private body/grant persisted: %s %v", body, err)
	}
}

type workProgressRunner struct {
	*fakeRunner
	m            federationCodeModeFixture
	candidate    agentWorkCandidate
	runs         int
	prompts      []agent.AgentRequest
	native       string
	changeNative bool
	base         agent.AgentRunner
}

func (r *workProgressRunner) Run(ctx context.Context, request agent.AgentRequest, emit func(agent.AgentEvent) error) (agent.AgentResult, error) {
	if err := ctx.Err(); err != nil {
		return agent.AgentResult{}, err
	}
	r.runs++
	r.prompts = append(r.prompts, request)
	if r.runs > 2 {
		return agent.AgentResult{}, errorsForProgressTest()
	}
	// 使用生产能力 dispatcher，不调用付费模型或为每项用例启动 guest。
	_, err := r.m.a.callCodeModeCapability(ctx, delegationTestGrant(r.m.a, r.m.config), "work.verify_check", mustProgressJSON(agentWorkHostCheckInput{CandidateID: r.candidate.ID, RequestID: chatmodel.NewID(), CheckID: "objects"}))
	if err != nil {
		return agent.AgentResult{}, err
	}
	if r.base != nil {
		return r.base.Run(ctx, request, emit)
	}
	native := r.native
	if r.changeNative && r.runs == 2 {
		native = "replacement"
	}
	return agent.AgentResult{Text: "Parent answer", SessionID: native}, nil
}
func errorsForProgressTest() error               { return fmt.Errorf("unexpected extra model run") }
func mustProgressJSON(value any) json.RawMessage { body, _ := json.Marshal(value); return body }

func TestWorkProgressContinuationUsesOriginalTurnAndNativeSession(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, native string
		change       bool
		wantRuns     int
		wantError    bool
	}{{"take_over", "native-parent", false, 2, false}, {"missing_native", "", false, 1, false}, {"replacement", "native-parent", true, 2, true}} {
		t.Run(test.name, func(t *testing.T) {
			m, candidate, _ := workHostCheckFixture(t, "sha1")
			submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
			workProgressReject(t, m, submission)
			workProgressCheck(t, m, candidate)
			workProgressForTest(t, m, "native-parent")
			workProgressCheck(t, m, candidate)
			workProgressForTest(t, m, "native-parent")
			runner := &workProgressRunner{fakeRunner: &fakeRunner{}, m: m, candidate: candidate, native: test.native, changeNative: test.change}
			m.a.runner = runner
			result, err := m.a.runAgentWithDelegations(t.Context(), agent.AgentRequest{ChatID: m.origin, TurnID: m.turn, Backend: chatmodel.BackendCodex, MCP: m.config, Prompt: "Original request"}, nil)
			if (err != nil) != test.wantError || runner.runs != test.wantRuns {
				t.Fatalf("runs=%d result=%+v err=%v", runner.runs, result, err)
			}
			if runner.runs == 2 {
				second := runner.prompts[1]
				if second.TurnID != m.turn || second.MCP.Token != m.config.Token || second.NativeSessionID != "native-parent" || !strings.Contains(second.Prompt, "[Spool system continuation input=") || !strings.Contains(second.Prompt, "[Spool work progress]") || strings.Contains(second.Prompt, "[Spool pending acceptance]") {
					t.Fatalf("not exact bounded continuation: %+v", second)
				}
			}
			if !test.wantError && workProgressStateForTest(t, m, candidate.ItemID).State != "take_over" {
				t.Fatal("unfinished work was not handed back")
			}
			var inputs int
			if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM turn_native_prompts WHERE session_id=?`, m.origin).Scan(&inputs); err != nil || inputs != test.wantRuns-1 {
				t.Fatalf("unexpected native admission: %d %v", inputs, err)
			}
		})
	}
}

func TestWorkProgressEndedStoppedOrRevokedTurnDoesNotRevive(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"ended", "stopped", "revoked", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			f := newWorkHumanFixture(t, false)
			workProgressForTest(t, f.m, "native-parent")
			ctx := t.Context()
			switch mode {
			case "ended", "stopped":
				status := chatmodel.StatusCompleted
				if mode == "stopped" {
					status = chatmodel.StatusStopped
				}
				if err := f.m.a.store.FinishTurn(f.m.origin, f.m.turn, agent.AgentResult{}, nil, status); err != nil {
					t.Fatal(err)
				}
			case "revoked":
				f.m.a.agentMCP.mu.Lock()
				delete(f.m.a.agentMCP.grants, tokenHash(f.m.config.Token))
				f.m.a.agentMCP.mu.Unlock()
			case "cancelled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			_, err := f.m.a.workProgressForRequest(ctx, agent.AgentRequest{ChatID: f.m.origin, TurnID: f.m.turn, Backend: chatmodel.BackendCodex, MCP: f.m.config}, agent.AgentResult{SessionID: "native-parent"})
			if err == nil {
				t.Fatal("invalid turn/grant revived detection")
			}
			if got := workProgressStateForTest(t, f.m, f.candidate.ItemID); got.State != "observing" || got.UnchangedRoundTrips != 0 {
				t.Fatal(got)
			}
		})
	}
}

func TestWorkProgressHistoryAndOverviewRemainReadOnlyAndExact(t *testing.T) {
	t.Parallel()
	m, candidate, _ := workHostCheckFixture(t, "sha1")
	workProgressCheck(t, m, candidate)
	workProgressForTest(t, m, "native-parent")
	for range 3 {
		workProgressCheck(t, m, candidate)
		workProgressForTest(t, m, "native-parent")
	}
	request := agent.AgentRequest{ChatID: m.origin, TurnID: m.turn, Prompt: "Exact replan input"}
	inputID, err := m.a.prepareDelegationContinuation(t.Context(), &request)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.a.store.FinishTurn(m.origin, m.turn, agent.AgentResult{}, nil, chatmodel.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	if _, err := m.a.store.db.Exec(`UPDATE turn_actors SET native_session_id='native-parent',native_turn_id='native-original' WHERE session_id=? AND turn_id=?`, m.origin, m.turn); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(m.a.store.Root())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, test := range []struct {
		name, native, text string
		want               bool
	}{{"exact", "native-parent", request.Prompt, true}, {"forged", "native-parent", "Not saved input", false}, {"other_session", "different", request.Prompt, true}} {
		t.Run(test.name, func(t *testing.T) {
			page := chatmodel.Session{ID: m.origin, Backend: chatmodel.BackendCodex, NativeSessionID: test.native, Turns: []chatmodel.Turn{{ID: "unrelated", Parts: []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "Earlier answer"}}}, {ID: "native-continuation", Reply: "Original answer", Parts: []chatmodel.Part{{Role: "user", Kind: "text", InputID: inputID, Text: test.text}, {Role: "assistant", Kind: "text", Text: "Original answer"}}}}}
			projected, err := store.projectNativePrompts(t.Context(), page)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, part := range projected.Turns[1].Parts {
				if part.Kind == "work_progress" {
					count++
				}
			}
			if (count == 1) != test.want || projected.Turns[1].Reply != "Original answer" || len(projected.Turns[0].Parts) != 1 {
				t.Fatalf("wrong history projection: %+v", projected)
			}
			again, err := store.projectNativePrompts(t.Context(), projected)
			if err != nil || len(again.Turns[1].Parts) != len(projected.Turns[1].Parts) {
				t.Fatal("refresh duplicated host item", err)
			}
		})
	}
	tx, err := store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	states, err := readWorkProgressStates(t.Context(), tx, delegationTestGrant(m.a, m.config), candidate.WorkID)
	if err != nil || len(states) != 1 || states[0].State != "take_over" {
		t.Fatalf("ended work lost read-only state: %+v %v", states, err)
	}
	if _, err := tx.ExecContext(t.Context(), `INSERT INTO agent_work_items SELECT item_id,revision+1,work_id,spec_revision,body FROM agent_work_items WHERE item_id=? AND revision=?`, candidate.ItemID, candidate.ItemRevision); err != nil {
		t.Fatal(err)
	}
	states, err = readWorkProgressStates(t.Context(), tx, delegationTestGrant(m.a, m.config), candidate.WorkID)
	if err != nil || len(states) != 0 {
		t.Fatalf("old revision state leaked: %+v %v", states, err)
	}
}

func amendWorkProgressMetadata(t *testing.T, directory string, n int) string {
	t.Helper()
	sessionFileGit(t, directory, "commit", "--amend", "--allow-empty", "--no-gpg-sign", "-m", fmt.Sprintf("metadata-only message %d", n), "--author", fmt.Sprintf("Metadata Test %d <metadata@example.invalid>", n), "--date", fmt.Sprintf("2001-01-01T00:00:%02dZ", n))
	return sessionFileGit(t, directory, "rev-parse", "HEAD")
}

func TestWorkProgressSameTreeCommitMetadataDoesNotCreateEvidence(t *testing.T) {
	t.Parallel()
	m, candidate, directory := workHostCheckFixture(t, "sha1")
	original := candidate
	first := workProgressCheck(t, m, candidate)
	workProgressForTest(t, m, "native-parent")
	baseline := workProgressStateForTest(t, m, candidate.ItemID)
	for n := 1; n <= 3; n++ {
		input := candidate.Request
		input.RequestID = chatmodel.NewID()
		input.Commit = amendWorkProgressMetadata(t, directory, n)
		candidate = captureCandidateForTest(t, m, input)
		if candidate.Head == original.Head || candidate.Tree != original.Tree {
			t.Fatal("fixture did not change only commit metadata", candidate)
		}
		check := workProgressCheck(t, m, candidate)
		if check.Status != "passed" || check.ResultRef == first.ResultRef || workTestDigest(check.Calls) == workTestDigest(first.Calls) {
			t.Fatal("original host receipt lost exact changed commit identity", check)
		}
		batch := workProgressForTest(t, m, "native-parent")
		want := map[int]string{1: "", 2: "replan", 3: "take_over"}[n]
		state := workProgressStateForTest(t, m, candidate.ItemID)
		if batch.State != want || state.Fingerprint != baseline.Fingerprint || state.UnchangedRoundTrips != n {
			t.Fatalf("metadata manufactured progress at %d: batch=%+v state=%+v", n, batch, state)
		}
		var page struct{ Items []agentWorkHostCheck }
		if err := json.Unmarshal(remoteWorkCall(t, m.a, m.config, "host_checks", map[string]any{"candidate_id": candidate.ID}).data(t), &page); err != nil || len(page.Items) != 1 || workTestDigest(page.Items[0].Calls) != workTestDigest(check.Calls) {
			t.Fatal("B4 rewrote B3 invocation evidence", page, err)
		}
	}
	writeSessionFile(t, directory, "artifact.txt", "New substantive immutable content")
	sessionFileGit(t, directory, "add", "artifact.txt")
	sessionFileGit(t, directory, "commit", "-m", "substantive contents")
	input := candidate.Request
	input.RequestID = chatmodel.NewID()
	input.Commit = sessionFileGit(t, directory, "rev-parse", "HEAD")
	candidate = captureCandidateForTest(t, m, input)
	workProgressCheck(t, m, candidate)
	if batch := workProgressForTest(t, m, "native-parent"); batch.State != "" {
		t.Fatal("real content failed to reset stall", batch)
	}
	if state := workProgressStateForTest(t, m, candidate.ItemID); state.Fingerprint == baseline.Fingerprint || state.UnchangedRoundTrips != 0 {
		t.Fatal("canonicalization hid real changed tree/object evidence", state)
	}
}

func TestWorkProgressWorktreeIgnoresHeadMetadataButKeepsContentAndIndex(t *testing.T) {
	t.Parallel()
	m, commit, directory := workHostCheckFixture(t, "sha1")
	input := agentWorkCandidateInput{Execution: commit.Request.Execution, RequestID: chatmodel.NewID(), Kind: "git_worktree"}
	candidate := captureCandidateForTest(t, m, input)
	uncached := candidate
	amendWorkProgressMetadata(t, directory, 0)
	input.RequestID = chatmodel.NewID()
	candidate = captureCandidateForTest(t, m, input)
	if candidate.Head == uncached.Head || candidate.Digest == uncached.Digest {
		t.Fatal("fixture did not change the uncached HEAD identity", candidate)
	}
	workProgressForTest(t, m, "native-parent")
	var historicalIdentity, currentIdentity string
	if err := m.a.store.db.QueryRow(`SELECT fingerprint FROM agent_work_progress_candidates WHERE candidate_id=?`, uncached.ID).Scan(&historicalIdentity); err != nil {
		t.Fatal("uncached historical snapshot was not reconstructed", err)
	}
	if err := m.a.store.db.QueryRow(`SELECT fingerprint FROM agent_work_progress_candidates WHERE candidate_id=?`, candidate.ID).Scan(&currentIdentity); err != nil || len(currentIdentity) != 64 || historicalIdentity != currentIdentity {
		t.Fatal("historical HEAD metadata changed cold-cache content identity", historicalIdentity, currentIdentity, err)
	}
	baseline := workProgressStateForTest(t, m, candidate.ItemID)
	for n := 1; n <= 2; n++ {
		old := candidate
		amendWorkProgressMetadata(t, directory, n)
		input.RequestID = chatmodel.NewID()
		candidate = captureCandidateForTest(t, m, input)
		if candidate.Head == old.Head || candidate.Digest == old.Digest {
			t.Fatal("B3 worktree identity did not retain changed HEAD", candidate)
		}
		if batch := workProgressForTest(t, m, "native-parent"); batch.State != "" {
			t.Fatal(batch)
		}
		if state := workProgressStateForTest(t, m, candidate.ItemID); state.Fingerprint != baseline.Fingerprint {
			t.Fatal("HEAD metadata changed B4 worktree content", state)
		}
	}
	writeSessionFile(t, directory, "artifact.txt", "Substantive working file contents")
	input.RequestID = chatmodel.NewID()
	candidate = captureCandidateForTest(t, m, input)
	workProgressForTest(t, m, "native-parent")
	working := workProgressStateForTest(t, m, candidate.ItemID)
	if working.Fingerprint == baseline.Fingerprint {
		t.Fatal("worktree file content was excluded")
	}
	sessionFileGit(t, directory, "add", "artifact.txt")
	input.RequestID = chatmodel.NewID()
	candidate = captureCandidateForTest(t, m, input)
	workProgressForTest(t, m, "native-parent")
	staged := workProgressStateForTest(t, m, candidate.ItemID)
	if staged.Fingerprint == working.Fingerprint {
		t.Fatal("worktree index content was excluded")
	}
	old := candidate
	amendWorkProgressMetadata(t, directory, 3)
	input.RequestID = chatmodel.NewID()
	candidate = captureCandidateForTest(t, m, input)
	workProgressForTest(t, m, "native-parent")
	if state := workProgressStateForTest(t, m, candidate.ItemID); state.Fingerprint != staged.Fingerprint || candidate.Digest == old.Digest || candidate.IdentityVerified || candidate.Verification != "unverified" {
		t.Fatal("committing unchanged disk/index changed B4 or weakened B3", state, candidate)
	}
	var body string
	if err := m.a.store.db.QueryRow(`SELECT fingerprint FROM agent_work_progress_candidates WHERE candidate_id=?`, candidate.ID).Scan(&body); err != nil || len(body) != 64 {
		t.Fatal("canonical identity was not cached as a bounded digest", body, err)
	}
}

func TestWorkProgressNativeCodexContinuationDoesNotCreateReplacement(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires POSIX native protocol fixture")
	}
	localSessionHomes(t)
	fixture := agentfixture.New(t)
	cli := newTestRunner(t)
	cli.ConfigureBinaries(map[chatmodel.Backend]string{chatmodel.BackendCodex: fixture.Binary})
	m, candidate, directory := workHostCheckFixture(t, "sha1")
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	workProgressReject(t, m, submission)
	workProgressCheck(t, m, candidate)
	workProgressForTest(t, m, "native-parent")
	workProgressCheck(t, m, candidate)
	workProgressForTest(t, m, "native-parent")
	runner := &workProgressRunner{fakeRunner: &fakeRunner{}, m: m, candidate: candidate, base: cli}
	m.a.runner = runner
	result, err := m.a.runAgentWithDelegations(t.Context(), agent.AgentRequest{ChatID: m.origin, TurnID: m.turn, Backend: chatmodel.BackendCodex, MCP: m.config, Binary: fixture.Binary, WorkingDirectory: directory, Prompt: "ordinary native fixture request"}, func(agent.AgentEvent) error { return nil })
	if err != nil || runner.runs != 2 || result.SessionID != "native-session-123" {
		t.Fatalf("native continuation: runs=%d result=%+v err=%v", runner.runs, result, err)
	}
	starts, creates := 0, 0
	for _, log := range agentfixture.Log(t, fixture.Directory) {
		if log["method"] == "thread/start" {
			creates++
		}
		if log["method"] == "turn/start" {
			starts++
			if agentfixture.NestedString(log, "value", "params", "threadId") != "native-session-123" {
				t.Fatal("replacement native thread", log)
			}
		}
	}
	if starts != 2 || creates != 1 || workProgressStateForTest(t, m, candidate.ItemID).State != "take_over" {
		t.Fatalf("unbounded native admission: starts=%d creates=%d", starts, creates)
	}
}

func TestWorkProgressIndependentReviewCompletionNotRewrittenReport(t *testing.T) {
	t.Parallel()
	runner := &workReviewRunner{AgentRunner: &fakeRunner{}, response: `{"status":"failed","basis":"The same required information is missing.","paths":["nested/code.txt","artifact.txt"]}`}
	m, candidate, _ := workGitCheckFixture(t, runner, "sha1", independentContentRequirement())
	for n := 0; n < 4; n++ {
		if n > 0 {
			runner.response = `{"status":"failed","basis":"The   same required\ninformation is missing.","paths":["nested/code.txt","artifact.txt"]}`
		}
		if n == 3 {
			runner.response = `{"status":"failed","basis":"The immutable artifact has a newly identified missing field field_id.","paths":["nested/code.txt","artifact.txt"]}`
		}
		workReviewForTest(t, m, agentWorkHostCheckInput{CandidateID: candidate.ID, RequestID: chatmodel.NewID(), CheckID: "content"}, approveContentReview)
		batch := workProgressForTest(t, m, "native-parent")
		want := map[int]string{0: "", 1: "", 2: "replan", 3: ""}[n]
		if batch.State != want {
			t.Fatalf("actual independent review %d: %+v", n, batch)
		}
		if repeated := workProgressForTest(t, m, "native-parent"); repeated.State != "" {
			t.Fatal("read/refresh re-notified", repeated)
		}
	}
}

func TestWorkProgressBulkSubstantiveRoundTripsDoNotFlattenToLastSnapshot(t *testing.T) {
	t.Parallel()
	m, candidate, directory := workHostCheckFixture(t, "sha1")
	for n := 0; n < 4; n++ {
		if n > 0 {
			writeSessionFile(t, directory, "artifact.txt", fmt.Sprintf("Substantive candidate %d", n))
			sessionFileGit(t, directory, "add", "artifact.txt")
			sessionFileGit(t, directory, "commit", "-m", "changed content")
			input := candidate.Request
			input.RequestID = chatmodel.NewID()
			input.Commit = sessionFileGit(t, directory, "rev-parse", "HEAD")
			candidate = captureCandidateForTest(t, m, input)
		}
		workProgressCheck(t, m, candidate)
	}
	if batch := workProgressForTest(t, m, "native-parent"); batch.State != "" {
		t.Fatalf("different content was counted as repeated last facts: %+v", batch)
	}
	if got := workProgressStateForTest(t, m, candidate.ItemID); got.UnchangedRoundTrips != 0 {
		t.Fatal(got)
	}
}

func TestWorkProgressDoesNotWakeOrCancelHealthyParallelExecutions(t *testing.T) {
	t.Parallel()
	f := newDelegationWaitFixture(t, chatmodel.BackendCodex, false)
	f.runner.children = 2
	f.runner.childReleases = []chan struct{}{make(chan struct{}), make(chan struct{})}
	project, err := f.a.store.Project(f.chat.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	writeSessionFile(t, project.Path, "artifact.txt", "Parallel work artifact")
	sessionFileGit(t, project.Path, "init", "-b", "parallel-progress")
	sessionFileGit(t, project.Path, "add", "artifact.txt")
	sessionFileGit(t, project.Path, "commit", "-m", "parallel work")
	commit := sessionFileGit(t, project.Path, "rev-parse", "HEAD")
	f.runner.prepareParent = func(ctx context.Context, request agent.AgentRequest) error {
		if request.Prompt != "delegate and report" {
			return nil
		}
		m := federationCodeModeFixture{a: f.a, identity: f.identity, origin: f.chat.ID, turn: request.TurnID, config: request.MCP, direct: true}
		var spec agentWorkSpec
		if err := json.Unmarshal(remoteWorkCall(t, f.a, request.MCP, "save_spec", map[string]any{"goal": "Check parallel result", "scope": "Project artifact", "acceptance": "Check objects", "input_excerpt": "delegate and report", "required_checks": []agentWorkCheckRequirement{{ID: "objects", Description: "Git objects", Sources: []string{"host_verified"}, Verifier: workGitTreeVerifier}}}).data(t), &spec); err != nil {
			return err
		}
		var item agentWorkItem
		if err := json.Unmarshal(remoteWorkCall(t, f.a, request.MCP, "save_item", map[string]any{"work_id": spec.WorkID, "spec_revision": spec.Revision, "deliverable": "Artifact", "required": true, "agent": "codex"}).data(t), &item); err != nil {
			return err
		}
		remoteWorkCall(t, f.a, request.MCP, "bind_parent", item.agentWorkAssignmentRef).data(t)
		candidate := captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: agentWorkExecutionRef{Server: "local", TurnID: request.TurnID, ItemID: item.ItemID}, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: commit})
		submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
		workProgressReject(t, m, submission)
		for range 3 {
			workProgressCheck(t, m, candidate)
		}
		return nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.start(t, ctx)
	waitDelegationSignal(t, f.runner.childStarted)
	waitDelegationSignal(t, f.runner.childStarted)
	waitDelegationSignal(t, f.runner.parentReturned)
	close(f.runner.childReleases[0])
	waitDelegationSignal(t, f.runner.continued)
	var progress, stops int
	if err := f.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_progress WHERE origin_chat=?`, f.chat.ID).Scan(&progress); err != nil || progress != 0 {
		t.Fatalf("detector woke with healthy pending execution: %d %v", progress, err)
	}
	if err := f.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_delegation_executions WHERE origin_chat=? AND stop_state<>''`, f.chat.ID).Scan(&stops); err != nil || stops != 0 {
		t.Fatalf("healthy sibling was stopped: %d %v", stops, err)
	}
	select {
	case err := <-done:
		t.Fatalf("healthy sibling was abandoned: %v", err)
	default:
	}
	close(f.runner.childReleases[1])
	waitDelegationSignal(t, f.runner.continued)
	// 两个真实子任务都交付后，第三次续接才是一次有界工作提醒，不增加委派监听器。
	next := waitDelegationSignal(t, f.runner.continued)
	if !strings.Contains(next.Prompt, "[Spool work progress]") {
		t.Fatal("missing bounded progress reminder", next.Prompt)
	}
	if err := waitDelegationSignal(t, done); err != nil {
		t.Fatal(err)
	}
	if err := f.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_delegation_executions WHERE origin_chat=? AND stop_state<>''`, f.chat.ID).Scan(&stops); err != nil || stops != 0 {
		t.Fatalf("healthy execution cancelled at handoff: %d %v", stops, err)
	}
}

func TestWorkProgressAcceptedCandidateKeepsOnlyHistoricalReminder(t *testing.T) {
	t.Parallel()
	m, candidate, _ := workHostCheckFixture(t, "sha1")
	submission := submitCandidateForTest(t, m, candidate, readyCandidateReport(t, m, candidate), chatmodel.NewID())
	for range 3 {
		workProgressCheck(t, m, candidate)
		workProgressForTest(t, m, "native-parent")
	}
	if got := workProgressStateForTest(t, m, candidate.ItemID); got.State != "replan" {
		t.Fatal(got)
	}
	review := reviewWorkHostForTest(t, m, submission.ID)
	remoteWorkCall(t, m.a, m.config, "decide_candidate", agentWorkDecisionInput{SubmissionID: submission.ID, RequestID: chatmodel.NewID(), ReviewVersion: review.Version, Decision: "accept", Reason: "Verified required object integrity"}).data(t)
	if batch := workProgressForTest(t, m, "native-parent"); batch.State != "" {
		t.Fatal("accepted work woke model", batch)
	}
	if got := workProgressStateForTest(t, m, candidate.ItemID); got.State != "observing" || got.UnchangedRoundTrips != 0 {
		t.Fatalf("accepted work retained current obligation: %+v", got)
	}
	page := chatmodel.Session{ID: m.origin, Backend: chatmodel.BackendCodex, Turns: []chatmodel.Turn{{ID: m.turn, Parts: []chatmodel.Part{{Role: "assistant", Kind: "text", Text: "Accepted answer"}}}}}
	projected, err := m.a.store.projectNativePrompts(t.Context(), page)
	if err != nil || len(projected.Turns[0].Parts) != 2 || projected.Turns[0].Parts[1].Kind != "work_progress" {
		t.Fatalf("accepted work lost historical host reminder: %+v %v", projected, err)
	}
}

func TestWorkProgressAcceptedWorktreeDoesNotReadUnavailableDirectory(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, true)
	f.candidate = captureCandidateForTest(t, f.m, agentWorkCandidateInput{Execution: f.candidate.Request.Execution, RequestID: chatmodel.NewID(), Kind: "git_worktree"})
	f.submission = submitCandidateForTest(t, f.m, f.candidate, readyCandidateReport(t, f.m, f.candidate), chatmodel.NewID())
	humanWorkResult[agentWorkHumanChecks](t, f, f.confirmation(f.review(t).Review.Version, "passed"))
	accepted := humanWorkResult[agentWorkAcceptance](t, f, f.decision(f.review(t).Review, "accept_unverified"))
	if accepted.Source != "human_confirmed" || f.candidate.IdentityVerified || f.candidate.Verification != "unverified" {
		t.Fatal("fixture did not retain exact explicit risk acceptance", accepted, f.candidate)
	}
	if err := os.Rename(f.directory, filepath.Join(t.TempDir(), "unavailable-project")); err != nil {
		t.Fatal(err)
	}
	if batch := workProgressForTest(t, f.m, "native-parent"); batch.State != "" {
		t.Fatal("accepted worktree woke the model", batch)
	}
	state := workProgressStateForTest(t, f.m, f.candidate.ItemID)
	if state.State != "observing" || state.UnchangedRoundTrips != 0 || state.SubmissionID != f.submission.ID {
		t.Fatal("accepted worktree retained a current progress obligation", state)
	}
	var count int
	if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_progress_candidates WHERE origin_chat=?`, f.m.origin).Scan(&count); err != nil || count != 0 {
		t.Fatalf("accepted worktree was observed or cached: %d %v", count, err)
	}
}

func TestWorkProgressBudgetRollsBackWithoutReminder(t *testing.T) {
	t.Parallel()
	f := newWorkHumanFixture(t, false)
	grant := delegationTestGrant(f.m.a, f.m.config)
	for _, query := range []string{`WITH RECURSIVE numbers(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM numbers WHERE n<257) SELECT '{}' FROM numbers`, `SELECT zeroblob(65537)`} {
		ctx := context.WithValue(t.Context(), workProgressBudgetKey{}, &workProgressBudget{})
		_, err := f.m.a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
			summary := agentWorkProgressState{WorkID: f.candidate.WorkID, SpecRevision: f.candidate.SpecRevision, agentWorkAssignmentRef: f.candidate.agentWorkAssignmentRef, OriginTurn: grant.turn}
			trips := []workProgressTrip{{Key: "actual:1", Lane: "unit", Fingerprint: "same"}, {Key: "actual:2", Lane: "unit", Fingerprint: "same"}, {Key: "actual:3", Lane: "unit", Fingerprint: "same"}}
			if _, notice, err := recordWorkProgress(ctx, tx, grant, workProgressFacts{Candidate: "same"}, summary, trips, true); err != nil || !notice {
				return nil, fmt.Errorf("missing provisional reminder: %v", err)
			}
			return nil, workProgressBodies(ctx, tx, query, nil, func([]byte) error { return nil })
		})
		if !errors.Is(err, errWorkProgressBudget) {
			t.Fatalf("unbounded observation did not fail closed: %v", err)
		}
		for _, table := range []string{"agent_work_progress", "agent_work_progress_notices", "agent_work_progress_round_trips", "turn_native_prompts"} {
			var count int
			if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil || count != 0 {
				t.Fatalf("budget left partial %s: %d %v", table, count, err)
			}
		}
	}
}

func TestWorkProgressOptionalItemDoesNotBlockParent(t *testing.T) {
	t.Parallel()
	m, candidate, directory := workHostCheckFixture(t, "sha1")
	captureCandidateForTest(t, m, agentWorkCandidateInput{Execution: candidate.Request.Execution, RequestID: chatmodel.NewID(), Kind: "git_worktree"})
	if _, err := m.a.store.db.Exec(`UPDATE agent_work_items SET body=json_set(body,'$.required',json('false')) WHERE item_id=?`, candidate.ItemID); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		workProgressCheck(t, m, candidate)
	}
	if err := os.Rename(directory, filepath.Join(t.TempDir(), "unavailable-project")); err != nil {
		t.Fatal(err)
	}
	if batch := workProgressForTest(t, m, "native-parent"); batch.State != "" {
		t.Fatal("unreadable optional worktree interrupted required work", batch)
	}
	for _, table := range []string{"agent_work_progress", "agent_work_progress_candidates"} {
		var count int
		if err := m.a.store.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE origin_chat=?`, m.origin).Scan(&count); err != nil || count != 0 {
			t.Fatalf("optional item created %s: %d %v", table, count, err)
		}
	}
}

func TestWorkProgressCountsActualReworkExecutionsNotTheirReports(t *testing.T) {
	t.Parallel()
	f, rejection := rejectedReworkFixture(t)
	f.m.direct = true
	workProgressForTest(t, f.m, "native-parent")
	originalIdentity := workProgressStateForTest(t, f.m, f.candidate.ItemID).Fingerprint
	for n := 1; n <= 3; n++ {
		input := reworkArgs(rejection)
		task := reworkTask(t, f, input, allowFederationCodeMode)
		worker := f.worker(t)
		if worker.TurnID != task.TurnID {
			t.Fatal("replacement turn changed")
		}
		f.runner.advance <- struct{}{}
		f.m.execute(t, "task", map[string]any{"server": "local", "task_id": task.ID, "wait_seconds": 3}, nil).data(t)
		ref := agentWorkExecutionRef{Server: "local", TaskID: task.ID, TurnID: task.TurnID}
		captureCandidateForTest(t, f.m, agentWorkCandidateInput{Execution: ref, RequestID: chatmodel.NewID(), Kind: "git_commit", Commit: f.candidate.Head})
		parentCandidateReport(t, f.m, ref, agentWorkReportContent{Status: "progress", Completed: "Repeated Worker self-report", Evidence: "Repeated log"})
		if n == 1 {
			if _, err := f.m.a.store.db.Exec(`UPDATE agent_delegation_executions SET last_status='failed' WHERE task_id=? AND turn_id=?`, task.ID, task.TurnID); err != nil {
				t.Fatal(err)
			}
			if conflict := workProgressForTest(t, f.m, "native-parent"); conflict.State != "" || workProgressStateForTest(t, f.m, f.candidate.ItemID).UnchangedRoundTrips != 0 {
				t.Fatal("conflicting terminal facts consumed a trip", conflict)
			}
			if _, err := f.m.a.store.db.Exec(`UPDATE agent_delegation_executions SET last_status='completed' WHERE task_id=? AND turn_id=?`, task.ID, task.TurnID); err != nil {
				t.Fatal(err)
			}
		}
		batch := workProgressForTest(t, f.m, "native-parent")
		want := map[int]string{1: "", 2: "replan", 3: "take_over"}[n]
		if batch.State != want {
			t.Fatalf("actual rework %d did not count exactly once: %+v state=%+v", n, batch, workProgressStateForTest(t, f.m, f.candidate.ItemID))
		}
		if got := workProgressStateForTest(t, f.m, f.candidate.ItemID); got.Fingerprint != originalIdentity {
			t.Fatalf("same candidate/rejection changed semantics: %+v", got)
		}
		if repeated := workProgressForTest(t, f.m, "native-parent"); repeated.State != "" {
			t.Fatal("same execution/refresh counted twice", repeated)
		}
		if retry := reworkTask(t, f, input, nil); retry.ID != task.ID {
			t.Fatal("retry created execution")
		}
	}
}
