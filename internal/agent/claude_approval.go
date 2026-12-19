package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	chatmodel "spool/internal/model"
)

var approvalANSI = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\))`)

func claudeApproval(body map[string]any) (approvalProtocol, bool) {
	switch body["subtype"] {
	case "can_use_tool":
		input, _ := body["input"].(map[string]any)
		tool := stringValue(body["tool_name"])
		if tool == "AskUserQuestion" {
			r := userInputRequest(input, true)
			return approvalProtocol{r, func(response chatmodel.ApprovalResponse) map[string]any {
				if !response.Allow {
					return claudeDenied(response, body)
				}
				updated := map[string]any{}
				for key, value := range input {
					updated[key] = value
				}
				answers := map[string]any{}
				for key, value := range response.Content {
					switch value := value.(type) {
					case []any:
						values := make([]string, len(value))
						for i, entry := range value {
							values[i] = fmt.Sprint(entry)
						}
						answers[key] = strings.Join(values, ", ")
					default:
						answers[key] = fmt.Sprint(value)
					}
				}
				updated["answers"] = answers
				return map[string]any{"behavior": "allow", "updatedInput": updated, "toolUseID": body["tool_use_id"]}
			}}, true
		}
		r := chatmodel.ApprovalRequest{Title: chatmodel.Clip(tool, 240), Detail: approvalDetail(input),
			Reason: chatmodel.Clip(approvalANSI.ReplaceAllString(stringValue(body["decision_reason"]), ""), 8192), Feedback: true,
			Decisions: []chatmodel.ApprovalDecision{{ID: "deny", Label: "Deny", Kind: "deny"}, {ID: "cancel", Label: "Deny and stop", Kind: "cancel"}}}
		if title := stringValue(body["title"]); title != "" {
			r.Title = chatmodel.Clip(title, 240)
		}
		if description := stringValue(body["description"]); description != "" {
			r.Reason = chatmodel.Clip(description+"\n"+r.Reason, 8192)
		}
		// requires_user_interaction 也可能要求专用界面。只接收同时标记了
		// 默认拒绝和不保留授权规则、且能完整展示工具参数的自动审查移交。
		classifierReview := body["decision_reason_type"] == "classifier"
		planTransition := tool == "EnterPlanMode" || tool == "ExitPlanMode"
		// 在追加 blocked_path 前核实参数展示完整性，避免批准被 16KiB 截断隐藏的内容。
		inputComplete := input != nil && json.Valid([]byte(r.Detail))
		chatReview := classifierReview && body["default_to_no"] == true && body["suppress_always_allow_rule"] == true &&
			tool != "" && stringValue(body["tool_use_id"]) != "" && inputComplete &&
			body["tool_kind"] == nil && body["server_prompt"] == nil
		if path := stringValue(body["blocked_path"]); path != "" {
			r.Detail = chatmodel.AppendBounded(r.Detail, "\nblocked_path: "+path, 24*1024)
		}
		if body["requires_user_interaction"] == true && !planTransition && !chatReview {
			r.Unavailable = "This tool requires an interaction in its native application."
		} else {
			r.DefaultToNo = body["default_to_no"] == true
			r.Decisions = append(r.Decisions, chatmodel.ApprovalDecision{ID: "allow", Label: "Allow once", Kind: "approve"})
		}
		// 代审路径仅来自已知原生文件工具的显式参数，不根据标题或 blocked_path 推断。
		// 专用交互仍交给人工；工作目录、符号链接及敏感路径由 workspace 统一验证。
		if inputComplete && r.Unavailable == "" && body["tool_kind"] == nil && body["server_prompt"] == nil {
			r.ReviewPaths = claudeApprovalReviewPaths(tool, input)
		}
		// 自动审查请求只允许批准原始调用，不修改参数或授权规则。
		editable := r.Unavailable == "" && !classifierReview
		if editable {
			r.Fields = []chatmodel.ApprovalField{{Name: "input", Label: "Tool input", Description: "Review or edit the tool input before approving.", Type: "json", Default: input}}
		}
		suggestions := map[string]any{}
		if entries, ok := body["permission_suggestions"].([]any); ok && editable {
			for i, entry := range entries {
				update, ok := entry.(map[string]any)
				if !ok || !validClaudePermissionUpdate(update) {
					continue
				}
				if body["suppress_always_allow_rule"] == true && update["destination"] != "session" && update["destination"] != "cliArg" {
					continue
				}
				id := fmt.Sprintf("suggestion-%d", i)
				suggestions[id] = update
				label := "Allow and apply permission suggestion"
				if update["destination"] == "session" || update["destination"] == "cliArg" {
					label = "Allow for this session"
				}
				r.Decisions = append(r.Decisions, chatmodel.ApprovalDecision{ID: id, Label: label, Description: approvalDetail(update), Kind: "approve"})
			}
		}
		return approvalProtocol{r, func(response chatmodel.ApprovalResponse) map[string]any {
			if !response.Allow {
				return claudeDenied(response, body)
			}
			updated := any(input)
			if edited, ok := response.Content["input"].(map[string]any); ok {
				updated = edited
			}
			if updated == nil {
				updated = map[string]any{}
			}
			result := map[string]any{"behavior": "allow", "updatedInput": updated}
			if body["tool_use_id"] != nil {
				result["toolUseID"] = body["tool_use_id"]
			}
			if update, ok := suggestions[response.Decision]; ok {
				result["updatedPermissions"] = []any{update}
			}
			return result
		}}, true
	case "elicitation":
		params := claudeElicitationParams(body)
		r := codexElicitation(params)
		if title := stringValue(body["title"]); title != "" {
			r.Title = chatmodel.Clip(title, 240)
		}
		if description := stringValue(body["description"]); description != "" {
			r.Detail = chatmodel.AppendBounded(description, "\n"+r.Detail, 8192)
		}
		if order, ok := body["property_order"].([]any); ok {
			r.Fields = orderApprovalFields(r.Fields, order)
		}
		return approvalProtocol{r, func(response chatmodel.ApprovalResponse) map[string]any {
			return elicitationResult(r, params, response)
		}}, true
	case "request_user_dialog":
		return claudeDialog(body)
	}
	return approvalProtocol{}, false
}

func claudeApprovalReviewPaths(tool string, input map[string]any) []string {
	var path string
	switch tool {
	case "Read", "Write", "Edit", "MultiEdit":
		path = stringValue(input["file_path"])
	case "Glob", "Grep":
		// 搜索根不证明完整文件范围，可能包含敏感子文件或符号链接；保守保留人工审批。
		return nil
	default:
		return nil
	}
	if strings.TrimSpace(path) == "" {
		return nil
	}
	return []string{path}
}

func claudeDenied(response chatmodel.ApprovalResponse, body map[string]any) map[string]any {
	message := response.Feedback
	if strings.TrimSpace(message) == "" {
		message = "The user declined this operation."
	}
	result := map[string]any{"behavior": "deny", "message": message}
	if response.Decision == "cancel" {
		result["interrupt"] = true
	}
	if body["tool_use_id"] != nil {
		result["toolUseID"] = body["tool_use_id"]
	}
	return result
}

func claudeElicitationParams(body map[string]any) map[string]any {
	mode := stringValue(body["mode"])
	if mode == "" {
		mode = "form"
	}
	return map[string]any{"mode": mode, "serverName": body["mcp_server_name"], "message": body["message"], "requestedSchema": body["requested_schema"], "url": body["url"]}
}

func orderApprovalFields(fields []chatmodel.ApprovalField, order []any) []chatmodel.ApprovalField {
	result := make([]chatmodel.ApprovalField, 0, len(fields))
	seen := map[string]bool{}
	for _, name := range order {
		for _, field := range fields {
			if name == field.Name && !seen[field.Name] {
				result = append(result, field)
				seen[field.Name] = true
			}
		}
	}
	for _, field := range fields {
		if !seen[field.Name] {
			result = append(result, field)
		}
	}
	return result
}

func validClaudePermissionUpdate(update map[string]any) bool {
	switch update["destination"] {
	case "userSettings", "projectSettings", "localSettings", "session", "cliArg":
	default:
		return false
	}
	switch update["type"] {
	case "addRules", "replaceRules", "removeRules":
		rules, ok := update["rules"].([]any)
		if !ok || len(rules) == 0 {
			return false
		}
		for _, value := range rules {
			rule, ok := value.(map[string]any)
			if !ok || stringValue(rule["toolName"]) == "" {
				return false
			}
		}
		switch update["behavior"] {
		case "allow", "deny", "ask":
			return true
		}
	case "setMode":
		return update["mode"] == "default" || (chatmodel.ValidatePermissionMode(chatmodel.BackendClaude, stringValue(update["mode"])) == nil && stringValue(update["mode"]) != "")
	case "addDirectories", "removeDirectories":
		values, ok := update["directories"].([]any)
		if !ok || len(values) == 0 {
			return false
		}
		for _, value := range values {
			if stringValue(value) == "" {
				return false
			}
		}
		return true
	}
	return false
}

// Useful for serializable dialog results as well as native input values.
func copyApprovalObject(value any) map[string]any {
	data, _ := json.Marshal(value)
	var result map[string]any
	_ = json.Unmarshal(data, &result)
	if result == nil {
		result = map[string]any{}
	}
	return result
}
