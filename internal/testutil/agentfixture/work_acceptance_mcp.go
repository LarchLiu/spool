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

func workAcceptanceFixtureCode(prompt string) (string, string, bool) {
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
