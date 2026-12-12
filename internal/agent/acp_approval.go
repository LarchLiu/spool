package agent

import (
	"encoding/json"
	"errors"

	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

// preparePermission 在协议的有序阶段验证预算、合并工具并捕获不可变审批快照。
func (t *acpTurn) preparePermission(params acp.PermissionParams, size int) (chatmodel.ApprovalRequest, *acp.RPCError) {
	t.mu.Lock()
	defer t.mu.Unlock()
	invalid := func(err error) (chatmodel.ApprovalRequest, *acp.RPCError) {
		if t.err == nil {
			t.err = err
		}
		return chatmodel.ApprovalRequest{}, &acp.RPCError{Code: acp.InvalidParams, Message: "Invalid or unsupported ACP permission request"}
	}
	if err := t.accountOutput(size); err != nil {
		return invalid(err)
	}
	if t.ctx.Err() != nil {
		return chatmodel.ApprovalRequest{}, nil
	}
	invalidRequest := errors.New("invalid or unsupported ACP permission request")
	if len(params.Options) == 0 || len(params.Options) > 32 {
		return invalid(invalidRequest)
	}
	request := chatmodel.ApprovalRequest{Title: "Tool permission"}
	seen := make(map[string]bool, len(params.Options))
	for _, option := range params.Options {
		if option.OptionID == "" || len(option.OptionID) > 4096 || option.Name == "" || len(option.Name) > 2048 || seen[option.OptionID] || t.clean(option.OptionID) != option.OptionID {
			return invalid(invalidRequest)
		}
		seen[option.OptionID] = true
		decision := chatmodel.ApprovalDecision{ID: option.OptionID, Label: t.clean(option.Name)}
		switch option.Kind {
		case "allow_once":
			decision.Kind, decision.Description = "approve", "Allow this operation once"
		case "allow_always":
			decision.Kind, decision.Description = "approve", "Agent remembers this permission; persistence scope is agent-defined"
		case "reject_once":
			decision.Kind, decision.Description = "deny", "Reject this operation once"
		case "reject_always":
			decision.Kind, decision.Description = "deny", "Agent remembers this rejection; persistence scope is agent-defined"
		default:
			return invalid(invalidRequest)
		}
		request.Decisions = append(request.Decisions, decision)
	}
	call, err := t.mergedTool(params.ToolCall)
	if err != nil {
		return invalid(invalidRequest)
	}
	// 必须在存储和 emit 前检查完整的合并结果，不能先发布再拒绝。
	detail, err := json.Marshal(call)
	if err != nil || len(detail) > 24*1024 {
		return invalid(invalidRequest)
	}
	if err := t.flushText(); err != nil {
		return invalid(err)
	}
	if err := t.mergeTool(params.ToolCall); err != nil {
		return invalid(err)
	}
	if call.Title != nil {
		request.Title = t.clean(*call.Title)
	}
	request.Detail = t.cleanJSON(detail)
	return request, nil
}

func (t *acpTurn) permission(request chatmodel.ApprovalRequest) (any, *acp.RPCError) {
	cancelled := acp.CancelledPermission()
	if t.request.Approve == nil || t.ctx.Err() != nil || len(request.Decisions) == 0 {
		return cancelled, nil
	}
	response, err := t.request.Approve(t.ctx, request)
	if err != nil {
		if t.ctx.Err() == nil {
			t.setFailure(errors.New("ACP approval handler failed"))
		}
		return cancelled, nil
	}
	if t.ctx.Err() != nil {
		return cancelled, nil
	}
	response, err = request.NormalizeResponse(response)
	if err != nil {
		t.setFailure(errors.New("ACP approval returned an unknown option"))
		return cancelled, nil
	}
	// 即使是拒绝选项也回传原始 ID，不虚构统一 allow/deny 或改写原生 scope。
	return acp.PermissionResult{Outcome: acp.PermissionOutcome{Outcome: "selected", OptionID: response.Decision}}, nil
}
