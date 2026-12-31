package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

func (a *App) federationCodeModeCapabilities(grant agentMCPGrant) []codeModeCapability {
	targets, _ := a.federationCodeModeServers(grant.identity)
	local := a.runner != nil
	var localCalls bool
	if len(targets) == 0 {
		_ = a.store.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM federation_agent_calls WHERE user_id=? AND origin_chat=?)`, grant.identity.User.ID, grant.chat).Scan(&localCalls)
	}
	var capabilities []codeModeCapability
	for _, tool := range remoteAgentTools() {
		op := strings.TrimPrefix(tool.Name, "spool_")
		if !local && len(targets) == 0 && (op != "calls" || !localCalls) {
			continue
		}
		access := "read"
		summary := tool.Description
		if federationCodeModeWrite(op) {
			access = "write"
			summary += " Requires confirmation in the parent conversation."
		}
		if op == "delegate" {
			summary += " Message and explicit context together are limited to 4 KiB."
		}
		capabilities = append(capabilities, codeModeCapability{
			ID: "federation." + op, Menu: "Federation / Agent 调用", Summary: summary, Access: access, InputSchema: tool.InputSchema,
			Signature: codeModeObjectSignature(tool.InputSchema),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var operation remoteAgentOperation
				if err := json.Unmarshal(raw, &operation); err != nil {
					return nil, errors.New("Invalid federation arguments")
				}
				operation.Operation = op
				if !validAgentCollaborationLabel(operation.Collaboration) || op != "delegate" && operation.Collaboration != "" {
					return nil, errors.New("Collaboration must be a delegation label of at most 64 letters, digits, underscores or hyphens")
				}
				if err := validateRemoteAgentWorkspace(operation); err != nil {
					return nil, err
				}
				if operation.Server == localAgentServer {
					// 本机确认和工作区准备沿用整次工具调用的上下文。
					return a.callFederationCodeMode(ctx, grant, operation)
				}
				if federationCodeModeWrite(op) {
					if err := a.confirmCodeModeFederation(ctx, grant, &operation); err != nil {
						return nil, err
					}
				}
				ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
				defer cancel()
				return a.callFederationCodeMode(ctx, grant, operation)
			},
		})
	}
	return capabilities
}

func (a *App) confirmCodeModeFederation(ctx context.Context, grant agentMCPGrant, operation *remoteAgentOperation) error {
	if err := a.authorizeFederationCodeMode(grant, operation.Operation); err != nil {
		return err
	}
	peer, err := federationPeer(a.store.db, operation.Server)
	if err != nil || !a.federationCodeModeRoute(peer, grant.identity.User.ID) {
		return errFederationDenied
	}
	// 确认界面显示完整的外发消息和上下文，不截断已授权内容。
	// 保留用户通过 @ 直接发送时的原有限额。
	if len(operation.Message)+len(operation.Context) > 4096 {
		return errors.New("Federation message and context together must fit in 4 KiB for confirmation")
	}
	var title, detail string
	if operation.Operation == "delegate" {
		if !chatmodel.ValidID(operation.Project) || !chatmodel.ValidID(operation.RequestID) || (operation.Conversation != "" && !chatmodel.ValidID(operation.Conversation)) || strings.TrimSpace(operation.Message) == "" {
			return errors.New("A valid project, request ID and non-empty delegation message are required")
		}
		if len(operation.Model) > 256 || len(operation.Effort) > 80 {
			return errors.New("Remote model or reasoning setting is too long")
		}
		normalizedConfig, err := normalizeDelegationConfig(operation.ConfigOptions)
		if err != nil {
			return err
		}
		operation.ConfigOptions = normalizedConfig
		title = "Delegate to a remote agent"
		collaboration := agentCollaborationDetail(operation.Collaboration) + " (if supported by the target server)"
		if operation.Collaboration != "" {
			collaboration = agentCollaborationDetail(operation.Collaboration) + " (required)"
		}
		if chatmodel.ParseSlashCommand(operation.Message) != nil {
			collaboration = "None (native command)"
		}
		project := operation.Project
		if name := a.remoteAgentProjectName(ctx, grant, peer.ID, operation.Project); name != "" {
			project = fmt.Sprintf("%q (%s)", name, operation.Project)
		}
		workspace := "Project directory"
		if operation.WorkspaceID != "" {
			workspace = "Worktree " + operation.WorkspaceID
		} else if operation.Conversation != "" {
			workspace = "Existing conversation directory"
		}
		detail = fmt.Sprintf("Server: %q (%s)\nProject: %s\nConversation: %s\nWorkspace: %s\nAgent: %s\nModel: %q\nReasoning effort: %q%s\nRequest: %s\nCollaboration: %s\n\nMessage:\n%q\n\nContext:\n%q", chatmodel.Clip(peer.Name, 256), peer.ID, project, operation.Conversation, workspace, operation.Backend, operation.Model, operation.Effort, formatDelegationConfigDetail(operation.ConfigOptions), operation.RequestID, collaboration, operation.Message, operation.Context)
	} else {
		if !chatmodel.ValidID(operation.TaskID) {
			return errors.New("A valid remote task ID is required")
		}
		title = "Stop a remote agent task"
		detail = fmt.Sprintf("Server: %q (%s)\nTask: %s", chatmodel.Clip(peer.Name, 256), peer.ID, operation.TaskID)
	}
	preferences, err := a.store.DelegationPreferences(grant.identity.User.ID)
	if err != nil {
		return err
	}
	if operation.Operation == "delegate" {
		operation.delegationLimit, err = readDelegationLimit(a.store.db.QueryRow, grant)
		if err != nil {
			return err
		}
	}
	if operation.Operation == "delegate" && operation.Work != nil {
		// 工作分享确认包含完整消息、上下文和执行范围，不能另由账号策略放行。
		return ctx.Err()
	}
	if operation.delegationLimit == "" && preferences.Allows(operation.Operation, operation.Server) {
		// 策略只替代此次明确委派的确认；真实授权和最新设置在外发前再次检查。
		operation.autoApproved = true
		return ctx.Err()
	}
	answer, err := a.requestScopedApproval(ctx, grant.chat, grant.turn, grant.identity.User.ID, chatmodel.ApprovalRequest{Kind: "permission", Title: title, Detail: detail})
	if err != nil {
		return err
	}
	if !answer.Allow {
		return errors.New("The user declined the federation operation")
	}
	return ctx.Err()
}
