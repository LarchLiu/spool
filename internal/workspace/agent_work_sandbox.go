package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"spool/internal/codemode"
	chatmodel "spool/internal/model"
)

const (
	workJSTestVerifier    = "isolated_js_test"
	workJSTestEnvironment = "quickjs_wasm_v1:fresh_per_case:fixture_only:32MiB:2s"
	workJSTestPrelude     = "const {input, files} = await api.call(\"fixture\");\n"
)

// 脚本和可读文件由确切 commit 提供，预期结果只来自已冻结的说明，不从候选读取。
type workJSTestSpec struct {
	Path  string           `json:"path"`
	Files []string         `json:"files,omitempty"`
	Cases []workJSTestCase `json:"cases"`
}

type workJSTestCase struct {
	Input    string `json:"input"`
	Expected string `json:"expected"`
}

func workJSTestSchema() map[string]any {
	return codeModeSchema(map[string]any{
		"path":  workText(256),
		"files": map[string]any{"type": "array", "minItems": 1, "maxItems": 7, "uniqueItems": true, "items": workText(256)},
		"cases": map[string]any{"type": "array", "minItems": 1, "maxItems": 8, "items": codeModeSchema(map[string]any{"input": workText(512), "expected": workText(512)}, "input", "expected")},
	}, "path", "cases")
}

func (s *workJSTestSpec) valid() bool {
	if s == nil || !strings.HasSuffix(s.Path, ".js") || len(s.Files) > 7 || len(s.Cases) < 1 || len(s.Cases) > 8 {
		return false
	}
	paths := map[string]bool{}
	for _, path := range append([]string{s.Path}, s.Files...) {
		if !validWorkReviewPath(path) || paths[path] {
			return false
		}
		paths[path] = true
	}
	inputs := map[string]bool{}
	for _, example := range s.Cases {
		if inputs[example.Input] || !validWorkText(512, example.Input) || !validWorkText(512, example.Expected) {
			return false
		}
		inputs[example.Input] = true
	}
	return true
}

type workJSTestReceipt struct {
	ApprovalID     string               `json:"approval_id"`
	EngineDigest   string               `json:"engine_digest"`
	ContractDigest string               `json:"contract_digest"`
	Artifacts      []workReviewArtifact `json:"artifacts"`
	Cases          []workJSTestResult   `json:"cases"`
}

// 沙箱不是操作系统进程。记录实际返回、抛错或未结算，不合成进程退出码。
type workJSTestResult struct {
	Index        int    `json:"index"`
	InputDigest  string `json:"input_digest"`
	Exit         string `json:"exit_status"`
	Bytes        int    `json:"bytes"`
	OutputDigest string `json:"output_digest,omitempty"`
	Status       string `json:"status"`
}

type workJSTestRun struct {
	target     workHostCheckTarget
	boundaries string
	files      []workReviewFile
	check      agentWorkHostCheck
	release    func()
}

func workTestDigest(v any) string {
	body, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(body))
}

func (check agentWorkHostCheck) completeJSTest(requirement agentWorkCheckRequirement) bool {
	test, spec := check.Test, requirement.Test
	if test == nil || !spec.valid() || check.State != "finished" || check.Environment != workJSTestEnvironment || test.ContractDigest != workTestDigest(requirement) || !chatmodel.ValidID(test.ApprovalID) || len(test.EngineDigest) != 64 || len(test.Cases) != len(spec.Cases) || len(test.Artifacts) != 1+len(spec.Files) {
		return false
	}
	for i, path := range append([]string{spec.Path}, spec.Files...) {
		artifact := test.Artifacts[i]
		if artifact.Path != path || len(artifact.Digest) != 64 || len(artifact.Object) != len(check.Head) || artifact.Source != "host_artifact_identity" {
			return false
		}
	}
	for i, result := range test.Cases {
		if result.Index != i+1 || result.Status != "passed" || result.Exit != "returned" || len(result.InputDigest) != 64 || len(result.OutputDigest) != 64 || result.Bytes < 2 {
			return false
		}
	}
	ref := check.ResultRef
	check.ResultRef = ""
	return ref == workTestDigest(check)
}

func (run *workJSTestRun) authorize(ctx context.Context, a *App, tx *sql.Tx, grant agentMCPGrant) error {
	current, err := a.workHostCheckTarget(ctx, tx, grant, run.check.Request)
	if err != nil {
		return err
	}
	target := run.target
	if current.Authority != target.Authority || current.Target.Project.Path != target.Target.Project.Path || current.Target.Project.Name != target.Target.Project.Name || current.Target.Item.Workspace != target.Target.Item.Workspace || current.Candidate.Head != run.check.Head || current.Candidate.Tree != run.check.Tree || workTestDigest(current.Requirement) != run.check.Test.ContractDigest {
		return errAgentWorkRevision
	}
	boundaries, _, err := workHostProjectBoundaries(ctx, tx)
	if err != nil {
		return err
	}
	if boundaries != run.boundaries {
		return errAgentWorkRevision
	}
	return nil
}

func (a *App) reserveWorkJSTest(ctx context.Context, grant agentMCPGrant, in agentWorkHostCheckInput, target workHostCheckTarget) (*workJSTestRun, error) {
	spec, candidate := target.Requirement.Test, target.Candidate
	files, boundaries, err := a.workImmutableTextFiles(ctx, target.Target, candidate, append([]string{spec.Path}, spec.Files...))
	if err != nil {
		return nil, err
	}
	contract, _ := json.Marshal(target.Requirement)
	detail := fmt.Sprintf("Run this committed JavaScript once per frozen example in separate local QuickJS sandboxes. Only the listed inputs are available. No shell, network, filesystem, tools or acceptance. The host compares exact strings.\nProject: %q (%s)\nWorkspace: %q\nWork: %s @ %d\nItem: %s @ %d\nCandidate: %s\nCommit: %s\nTree: %s\nScript SHA-256: %s\nCheck and exact examples: %s", target.Target.Project.Name, target.Target.Project.ID, target.Target.Item.Workspace, candidate.WorkID, candidate.SpecRevision, candidate.ItemID, candidate.ItemRevision, candidate.ID, candidate.Head, candidate.Tree, files[0].Digest, contract)
	approval := chatmodel.ApprovalRequest{ID: chatmodel.NewID(), Kind: "permission", Title: "Run isolated JavaScript tests", Detail: detail}
	answer, err := a.awaitScopedApproval(ctx, grant.chat, grant.turn, grant.identity.User.ID, approval, nil)
	if err != nil {
		return nil, err
	}
	if !answer.Allow {
		return nil, errors.New("The user declined isolated JavaScript tests")
	}
	release, err := a.agentMCP.reserveCodeModeGuest("work-test\n" + grant.chat)
	if err != nil {
		return nil, err
	}
	check := agentWorkHostCheck{
		ID: chatmodel.NewID(), Request: in, WorkID: candidate.WorkID, SpecRevision: candidate.SpecRevision, RemoteInputs: remoteInputProof(ctx, candidate),
		agentWorkAssignmentRef: candidate.agentWorkAssignmentRef, Execution: candidate.Request.Execution,
		Verifier: workJSTestVerifier, Head: candidate.Head, Tree: candidate.Tree, Environment: workJSTestEnvironment,
		Source: "host_observed", Verification: "unverified", State: "running", Status: "unverified", Calls: []workGitCheckCall{},
		CheckedBy: grant.identity.User.ID, CheckedTurn: grant.turn, CreatedAt: time.Now().UnixMilli(),
		Test: &workJSTestReceipt{ApprovalID: approval.ID, EngineDigest: fmt.Sprintf("%x", codemode.GuestSHA256()), ContractDigest: workTestDigest(target.Requirement), Artifacts: workFileArtifacts(files), Cases: []workJSTestResult{}},
	}
	run := &workJSTestRun{target, boundaries, files, check, release}
	if err := a.refreshWorkVerifiedInputs(ctx, grant, candidate); err != nil {
		release()
		return nil, err
	}
	_, err = a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		if err := run.authorize(ctx, a, tx, grant); err != nil {
			return nil, err
		}
		if err := checkWorkHostCheckBudget(ctx, tx, grant, in.CandidateID); err != nil {
			return nil, err
		}
		body, err := json.Marshal(check)
		if err != nil {
			return nil, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_host_checks(host_check_id,user_id,origin_chat,candidate_id,request_id,body) VALUES(?,?,?,?,?,?)`, check.ID, grant.identity.User.ID, grant.chat, in.CandidateID, in.RequestID, string(body))
		return nil, err
	})
	if err != nil {
		release()
		return nil, err
	}
	return run, nil
}

func executeWorkJSCase(ctx context.Context, files []workReviewFile, index int, example workJSTestCase) workJSTestResult {
	data := map[string]string{}
	for _, file := range files[1:] {
		data[file.Path] = file.Content
	}
	fixture := struct {
		Input string            `json:"input"`
		Files map[string]string `json:"files"`
	}{example.Input, data}
	result := workJSTestResult{Index: index, InputDigest: workTestDigest(fixture), Exit: "unverified", Status: "unverified"}
	// 仅固定前导代码可取一次内存输入。绝不转发到外层脚本的能力分发器，预期值也不进入 guest。
	provided, denied := false, false
	output, err := codemode.Execute(ctx, workJSTestPrelude+files[0].Content, func(_ context.Context, name string, args json.RawMessage) (any, error) {
		if provided || name != "fixture" || string(args) != "{}" {
			denied = true
			return nil, errAgentWorkAccess
		}
		provided = true
		return fixture, nil
	})
	switch {
	case ctx.Err() != nil:
		result.Exit = "interrupted"
	case denied:
		result.Exit, result.Status = "forbidden_call", "failed"
	case errors.Is(err, codemode.ErrTimeLimit):
		result.Exit = "timeout"
	case errors.Is(err, codemode.ErrJavaScript):
		result.Exit, result.Status = "exception", "failed"
	case err == nil && provided:
		result.Exit, result.Bytes = "returned", len(output)
		result.OutputDigest = fmt.Sprintf("%x", sha256.Sum256(output))
		// QuickJS 返回 JSON.stringify 的完整结果。统一 HTML 转义后按字节比较，避免类型转换、截断和孤立代理项替换。
		var actual bytes.Buffer
		json.HTMLEscape(&actual, output)
		expected, _ := json.Marshal(example.Expected)
		result.Status = "failed"
		if bytes.Equal(actual.Bytes(), expected) {
			result.Status = "passed"
		}
	}
	return result
}

func (a *App) runWorkJSTest(ctx context.Context, grant agentMCPGrant, run *workJSTestRun) (any, error) {
	defer run.release()
	check := run.check
	settled := false
	defer func() {
		if !settled {
			// 失权后只能将未结算占位降为中断，不能发布结果或改写已结算历史。
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_, _ = a.store.db.ExecContext(cleanup, `UPDATE agent_work_host_checks SET body=json_set(body,'$.state','interrupted','$.reason','test_interrupted') WHERE host_check_id=? AND json_extract(body,'$.state')='running'`, check.ID)
		}
	}()
	if err := a.refreshWorkVerifiedInputs(ctx, grant, run.target.Candidate); err != nil {
		return nil, err
	}
	executionCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	stop := context.AfterFunc(grant.ctx, cancel)
	defer stop()
	// 完整远端输入在执行前后复验，不占本机沙箱预算；每例仍复验当前授权。
	for i, example := range run.target.Requirement.Test.Cases {
		_, err := a.parentWorkOperation(executionCtx, grant, true, func(tx *sql.Tx) (any, error) {
			return nil, run.authorize(executionCtx, a, tx, grant)
		})
		if err != nil {
			return nil, err
		}
		result := executeWorkJSCase(executionCtx, run.files, i+1, example)
		if err := executionCtx.Err(); err != nil {
			return nil, err
		}
		check.Test.Cases = append(check.Test.Cases, result)
		check.Status = result.Status
		if result.Status != "passed" {
			check.Reason = "test_" + result.Exit
			if result.Exit == "returned" {
				check.Reason = "test_output_mismatch"
			}
			break
		}
	}
	check.State = "finished"
	if check.Status == "passed" || check.Status == "failed" {
		check.Source, check.Verification = "host_verified", "verified"
	}
	if err := a.refreshWorkVerifiedInputs(ctx, grant, run.target.Candidate); err != nil {
		return nil, err
	}
	check.ResultRef = workTestDigest(check)
	value, err := a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		if err := run.authorize(ctx, a, tx, grant); err != nil {
			return nil, err
		}
		body, err := json.Marshal(check)
		if err != nil {
			return nil, err
		}
		update, err := tx.ExecContext(ctx, `UPDATE agent_work_host_checks SET body=? WHERE host_check_id=? AND user_id=? AND origin_chat=? AND json_extract(body,'$.state')='running'`, string(body), check.ID, grant.identity.User.ID, grant.chat)
		if err != nil {
			return nil, err
		}
		if n, _ := update.RowsAffected(); n != 1 {
			return nil, errAgentWorkRevision
		}
		return check, nil
	})
	settled = err == nil
	return value, err
}
