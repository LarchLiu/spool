package agentfixture

import (
	"encoding/json"
	"fmt"
	"strings"
)

// 四类原生协议验收复用同一生产 MCP 脚本；夹具不代替宿主的授权、候选采集或决定。
func WorkAcceptanceStartCode(backend string) string {
	agent, _ := json.Marshal(backend)
	return fmt.Sprintf(`
const spec = await api.call("work.save_spec", {goal:"Review exact artifact",scope:"Project artifact only",acceptance:"Verify artifact before acceptance",input_excerpt:"fixture-work-parent",required_checks:[{check_id:"smoke",description:"Verify the exact artifact",sources:["human_confirmed"]}]});
const item = await api.call("work.save_item", {work_id:spec.work_id,spec_revision:spec.revision,deliverable:"Review artifact",required:true,agent:%s});
const bound = await api.call("work.bind_parent", {item_id:item.item_id,item_revision:item.item_revision});
const execution = {server:bound.server,turn_id:bound.turn_id,item_id:item.item_id};
const candidate = await api.call("work.capture_candidate", {execution,request_id:"fixture-work-candidate",kind:"files",paths:["artifact.txt"]});
const report = await api.call("work.parent_summary", {...execution,status:"ready",completed:"Artifact ready",candidate:"Private candidate claim",checks:"Private check claim",evidence:"Private evidence claim"});
return await api.call("work.submit_candidate", {candidate_id:candidate.candidate_id,request_id:"fixture-work-submission",report_id:report.report_id});`, agent)
}

func WorkAcceptanceReviewCode(submission string) string {
	id, _ := json.Marshal(submission)
	return fmt.Sprintf(`return await api.call("work.review_candidate", {submission_id:%s});`, id)
}

// 完整链路只使用预先准备的两份不可变候选，不模拟执行任意仓库命令。
func WorkAcceptanceFullCode(backend, original, corrected string) string {
	values, _ := json.Marshal([]string{backend, original, corrected})
	return fmt.Sprintf(`
const [backend,original,corrected] = %s;
const spec = await api.call("work.save_spec", {goal:"Review",scope:"Exact artifact",acceptance:"Check replacement",input_excerpt:"fixture-work-full",required_checks:[{check_id:"objects",description:"Verify exact objects",sources:["host_verified"],verifier:"git_tree_integrity"}]});
const item = await api.call("work.save_item", {work_id:spec.work_id,spec_revision:spec.revision,deliverable:"Artifact",required:true,agent:backend});
const args = {server:"local",project:spec.project_id,agent:backend,work:{item_id:item.item_id,item_revision:item.item_revision},request_id:"fixture-original-task",message:"fixture-work-original commit="+original};
const first = await api.call("federation.delegate", args);
const firstDone = await api.call("federation.task", {server:"local",task_id:first.task_id,wait_seconds:10});
if (firstDone.status!=="completed") throw new Error("Original worker did not complete");
const replay = await api.call("federation.delegate", args);
if (replay.task_id!==first.task_id || replay.turn_id!==first.turn_id) throw new Error("Original retry created a worker");
const source = {server:"local",task_id:first.task_id,turn_id:first.turn_id};
const old = await api.call("work.capture_candidate", {execution:source,request_id:"fixture-original-candidate",kind:"git_commit",commit:original});
const oldReports = await api.call("work.reports", source);
const oldReport = oldReports.items.find(r=>r.source==="worker_report"&&r.status==="ready");
if (!oldReport) throw new Error("Original native worker report unavailable");
const oldSubmission = await api.call("work.submit_candidate", {candidate_id:old.candidate_id,request_id:"fixture-original-submission",report_id:oldReport.report_id});
const missing = await api.call("work.review_candidate", {submission_id:oldSubmission.submission_id});
if (missing.ordinary_eligible || missing.required_checks[0].status!=="missing") throw new Error("Missing check qualified");
await api.call("work.verify_check", {candidate_id:old.candidate_id,request_id:"fixture-original-check",check_id:"objects"});
await api.call("work.parent_summary", {...source,status:"failed",reason:"Correction required"});
const rejectedReview = await api.call("work.review_candidate", {submission_id:oldSubmission.submission_id});
const rejection = await api.call("work.decide_candidate", {submission_id:oldSubmission.submission_id,request_id:"fixture-rejection",review_version:rejectedReview.review_version,decision:"reject",reason:"Use the corrected artifact"});
const reworkArgs = {acceptance_id:rejection.acceptance_id,request_id:"fixture-rework-task",message:"fixture-work-rework commit="+corrected};
return {first,old,oldSubmission,rejection,source,reworkArgs,corrected};`, values)
}

func WorkAcceptanceReworkCode(state json.RawMessage) string {
	return fmt.Sprintf(`
const {first,old,oldSubmission,rejection,source,reworkArgs,corrected} = %s;
const task = await api.call("work.delegate_rework", reworkArgs);
const done = await api.call("federation.task", {server:"local",task_id:task.task_id,wait_seconds:10});
if (done.status!=="completed") throw new Error("Rework worker did not complete");
const target = {server:"local",task_id:task.task_id,turn_id:task.turn_id};
const fresh = await api.call("work.capture_candidate", {execution:target,request_id:"fixture-replacement-candidate",kind:"git_commit",commit:corrected});
const reports = await api.call("work.reports", target);
const report = reports.items.find(r=>r.source==="worker_report"&&r.status==="ready");
if (!report) throw new Error("Rework native worker report unavailable");
const submission = await api.call("work.submit_candidate", {candidate_id:fresh.candidate_id,request_id:"fixture-replacement-submission",report_id:report.report_id});
const before = await api.call("work.review_candidate", {submission_id:submission.submission_id});
if (before.ordinary_eligible || before.required_checks[0].status!=="missing") throw new Error("New candidate inherited checks");
return {first,task,old,fresh,oldSubmission,submission,rejection,source,target,reworkArgs};`, state)
}

// 拆成三次有界调用，保留生产 JavaScript api.call 数量与单次执行预算。
func WorkAcceptanceFinishCode(state json.RawMessage) string {
	return fmt.Sprintf(`
const {first,task,old,fresh,oldSubmission,submission,rejection,source,target,reworkArgs} = %s;
const check = await api.call("work.verify_check", {candidate_id:fresh.candidate_id,request_id:"fixture-replacement-check",check_id:"objects"});
const blocked = await api.call("work.review_candidate", {submission_id:submission.submission_id});
if (blocked.ordinary_eligible) throw new Error("Passing check removed old failure");
await api.call("work.replace_execution", {source,target,reason:"Corrected the recorded rejection"});
const review = await api.call("work.review_candidate", {submission_id:submission.submission_id});
if (!review.ordinary_eligible) throw new Error("Replacement did not qualify");
const acceptance = await api.call("work.decide_candidate", {submission_id:submission.submission_id,request_id:"fixture-acceptance",review_version:review.review_version,decision:"accept",reason:"Verified exact replacement"});
const reworks = await api.call("work.reworks", {submission_id:submission.submission_id});
if (reworks.items.length!==1 || !reworks.items[0].resolved) throw new Error("Rework did not resolve");
const retried = await api.call("work.delegate_rework", reworkArgs);
if (retried.task_id!==task.task_id || retried.turn_id!==task.turn_id) throw new Error("Rework retry created a worker");
await api.call("work.parent_summary", {...source,status:"failed",reason:"Late failure"});
const late = await api.call("work.review_candidate", {submission_id:submission.submission_id});
const lateReworks = await api.call("work.reworks", {submission_id:submission.submission_id});
if (late.ordinary_eligible || lateReworks.items[0].resolved) throw new Error("Late failure preserved acceptance");
return {first,task,old,fresh,oldSubmission,submission,rejection,acceptance,check,reworks,late,lateReworks};`, state)
}

func WorkAcceptanceWorkerCode(commit string, rework bool) string {
	id, _ := json.Marshal(commit)
	read := `await api.call("work.get_spec", {});`
	if rework {
		read = `const handoff = await api.call("work.get_rework", {}); if (!handoff.cause.acceptance_id || !handoff.target.turn_id) throw new Error("Invalid native rework scope");`
	}
	return fmt.Sprintf(`%s return await api.call("work.submit_report", {status:"ready",completed:"Prepared the exact artifact",candidate:%s,checks:"Object identity awaits host check",evidence:"Pinned commit claim"});`, read, id)
}

func WorkAcceptanceFixtureCode(prompt string) (string, string, bool) {
	fields := make(map[string]string)
	for _, field := range strings.Fields(prompt) {
		if key, value, ok := strings.Cut(field, "="); ok {
			fields[key] = value
		}
	}
	if strings.Contains(prompt, "fixture-work-original") || strings.Contains(prompt, "fixture-work-rework") {
		rework := strings.Contains(prompt, "fixture-work-rework")
		return "work.native-worker", WorkAcceptanceWorkerCode(fields["commit"], rework), true
	}
	if strings.Contains(prompt, "fixture-work-full") {
		return "work.acceptance-full", WorkAcceptanceFullCode(fields["agent"], fields["original"], fields["corrected"]), true
	}
	if strings.Contains(prompt, "[Spool pending acceptance]") {
		index := strings.LastIndex(prompt, "\n{")
		var batch struct {
			Items []struct {
				Submission string `json:"submission_id"`
			} `json:"items"`
		}
		if index < 0 || json.Unmarshal([]byte(prompt[index+1:]), &batch) != nil || len(batch.Items) == 0 {
			return "work.acceptance-flow", `throw new Error("Invalid work acceptance continuation");`, true
		}
		return "work.review_candidate", WorkAcceptanceReviewCode(batch.Items[0].Submission), true
	}
	if strings.Contains(prompt, "fixture-work-parent") {
		backend := "codex"
		for _, field := range strings.Fields(prompt) {
			if strings.HasPrefix(field, "agent=") {
				backend = strings.TrimPrefix(field, "agent=")
			}
		}
		return "work.acceptance-flow", WorkAcceptanceStartCode(backend), true
	}
	return "", "", false
}
