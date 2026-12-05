package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"spool/internal/i18n"
	chatmodel "spool/internal/model"
	"spool/internal/taskflow"
)

const maxCodeModeTaskStarts = 5

func (a *App) startTasksCodeModeCapability(grant agentMCPGrant, project string) codeModeCapability {
	return codeModeCapability{ID: "tasks.start", Menu: codeModeTasksMenu, Access: "write",
		Summary:   "Propose up to five specific Kanban draft or ready cards for execution (创建并执行). Inspect requirements first and explain your recommendations. The originating user selects cards in a confirmation form. Omit delivery for merge_branch with project review defaults and a separate checkbox for any automatic merge authorization. For reports or artifacts use worktree_output with manual confirmation and no merge. Report queued and skipped items; do not automatically retry skipped items.",
		Signature: "tasks.start({items: {id, version}[], delivery?: 'merge_branch' | 'worktree_output'})",
		InputSchema: codeModeSchema(map[string]any{
			"items": map[string]any{
				"type": "array", "minItems": 1, "maxItems": maxCodeModeTaskStarts,
				"items": codeModeSchema(map[string]any{
					"id":      map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
					"version": map[string]any{"type": "integer", "minimum": 1},
				}, "id", "version"),
			},
			"delivery": map[string]any{"type": "string", "enum": []string{"merge_branch", "worktree_output"}, "default": "merge_branch"},
		}, "items"),
		Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
			return a.startCodeModeTasks(ctx, grant, project, raw)
		},
	}
}

type codeModeTaskStartResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	TaskID string `json:"task_id,omitempty"`
	RunID  string `json:"run_id,omitempty"`
}

type codeModeTaskStartBatch struct {
	Items []codeModeTaskStartResult `json:"items"`
}

func codeModeTaskStartSkip(err error) string {
	switch {
	case errors.Is(err, taskflow.ErrNotFound):
		return "not_found"
	case errors.Is(err, taskflow.ErrPlanningTaskLinked):
		return "already_linked"
	case errors.Is(err, taskflow.ErrConflict):
		return "changed"
	case errors.Is(err, taskflow.ErrPlanningTaskIneligible):
		return "ineligible"
	case errors.Is(err, taskflow.ErrPlanningTaskRequirements):
		return "missing_requirements"
	case errors.Is(err, taskflow.ErrPermission), errors.Is(err, errAgentMCPWriteRestricted):
		return "permission_changed"
	case errors.Is(err, taskflow.ErrBotUnavailable), errors.Is(err, taskflow.ErrNotConfigured):
		return "configuration_changed"
	default:
		return "could_not_queue"
	}
}

func (a *App) checkCodeModeTaskStart(grant agentMCPGrant, project string) error {
	if a.projectTasks == nil || !a.agentMCP.writesAllowed(grant) {
		return taskflow.ErrPermission
	}
	chat, err := a.codeModeSession(grant)
	if err != nil {
		return err
	}
	if chat.ProjectID != project || !a.store.CanCreateChat(grant.identity.User.ID, project) {
		return taskflow.ErrPermission
	}
	return nil
}

func (a *App) startCodeModeTasks(ctx context.Context, grant agentMCPGrant, project string, raw json.RawMessage) (any, error) {
	var input struct {
		Items    []codeModeTaskRef `json:"items"`
		Delivery string            `json:"delivery"`
	}
	if err := decodeCodeModeArgs(raw, &input); err != nil {
		return nil, err
	}
	if input.Delivery == "" {
		input.Delivery = "merge_branch"
	}
	seen := make(map[string]bool, len(input.Items))
	for _, candidate := range input.Items {
		if !chatmodel.ValidID(candidate.ID) || seen[candidate.ID] || candidate.Version < 1 {
			return nil, errors.New("Use distinct card IDs and their current versions")
		}
		seen[candidate.ID] = true
	}
	if err := a.checkCodeModeTaskStart(grant, project); err != nil {
		return nil, err
	}
	user := grant.identity.User.ID
	store := a.taskStore()
	var workspaceMode taskflow.WorkspaceMode
	store.ValidateExecution = func(project string, spec taskflow.Spec) error {
		mode, err := a.validateTaskExecution(ctx, project, spec, true)
		if err == nil && spec.WorkspaceMode == "" {
			workspaceMode = mode // Capture the mode for the preview, then pin it for admission.
		}
		return err
	}
	out := codeModeTaskStartBatch{Items: make([]codeModeTaskStartResult, 0, len(input.Items))}
	candidates := make([]chatmodel.ApprovalOption, 0, len(input.Items))
	for _, ref := range input.Items {
		card, err := store.PlanningItem(ctx, user, project, ref.ID)
		if err == nil {
			err = taskflow.CheckPlanningTaskCandidate(card, ref.Version)
		}
		result := codeModeTaskStartResult{ID: ref.ID, Status: "skipped", Reason: "not_selected"}
		if err != nil {
			result.Reason = codeModeTaskStartSkip(err)
		} else {
			candidates = append(candidates, chatmodel.ApprovalOption{Value: ref.ID, Label: card.Title,
				Description: fmt.Sprintf("%s · %s", card.Priority, ref.ID)})
		}
		out.Items = append(out.Items, result)
	}
	if len(candidates) == 0 {
		return out, ctx.Err()
	}

	p, err := a.store.Project(project)
	if err != nil {
		return nil, err
	}
	config, err := store.Config(project)
	if err != nil {
		return nil, err
	}
	// 仅解析预览。即使项目默认由 Agent 审核，也只有确认表单中的勾选才授权自动合并。
	options := taskflow.ExecutionOptions{ConfigVersion: config.Version, Delivery: input.Delivery, Completion: "manual", ReviewPolicy: config.ReviewPolicy}
	if options.Delivery == "worktree_output" {
		options.ReviewPolicy = "human"
	}
	needsAutoMerge := options.Delivery == "merge_branch" && options.ReviewPolicy == "agent"
	resolved, err := store.ResolveBots(user, project, options)
	if err != nil {
		return nil, err
	}
	answer, err := a.requestScopedApproval(ctx, grant.chat, grant.turn, user, taskStartApproval(p.Name, config, resolved, options, workspaceMode, needsAutoMerge, candidates))
	if err != nil {
		return nil, err
	}
	if !answer.Allow {
		return nil, errors.New("The user declined to create and execute tasks")
	}
	autoMerge, _ := answer.Content["auto_merge"].(bool)
	if needsAutoMerge && !autoMerge {
		return nil, errors.New("Automatic merge after agent approval was not authorized")
	}
	selection, _ := answer.Content["items"].([]any)
	selected := make(map[string]bool, len(selection))
	for _, item := range selection {
		if id, ok := item.(string); ok {
			selected[id] = true
		}
	}
	stageBots := make(map[string]taskflow.BotSelection, len(resolved.Bots))
	for role, bot := range resolved.Bots {
		stageBots[role] = taskflow.BotSelection{ID: bot.ID, Version: bot.Version}
	}
	auth := a.codeModeTaskWriteAuthorization(ctx, grant, project, &p.Path)
	queued := false
	defer func() {
		if queued {
			a.projectTasks.Wake()
		}
	}()
	for i, ref := range input.Items {
		if !selected[ref.ID] {
			continue
		}
		result := &out.Items[i]
		if err := a.checkCodeModeTaskStart(grant, project); err != nil {
			result.Reason = "permission_changed"
			continue
		}
		task, err := store.CreateFromPlanningItem(ctx, user, project, taskflow.CreateTask{
			RequestID: chatmodel.NewID(), Item: ref.ID, Execute: true, Delivery: options.Delivery, Completion: options.Completion,
			ConfigVersion: resolved.ConfigVersion, ReviewPolicy: options.ReviewPolicy, StageBots: stageBots, AutoMerge: needsAutoMerge && autoMerge,
		}, ref.Version, workspaceMode, auth)
		if err != nil {
			result.Reason = codeModeTaskStartSkip(err)
			continue
		}
		result.Status, result.Reason, result.TaskID, result.RunID = "queued", "", task.ID, task.Run
		queued = true
	}
	return out, nil
}

func taskStartApproval(project string, config taskflow.ProjectConfig, resolved taskflow.BotResolution, execution taskflow.ExecutionOptions, workspaceMode taskflow.WorkspaceMode, needsAutoMerge bool, options []chatmodel.ApprovalOption) chatmodel.ApprovalRequest {
	var details []chatmodel.ApprovalMessage
	var lines []string
	add := func(key string, pairs ...string) {
		args := make(map[string]string, len(pairs)/2)
		replacements := make([]string, 0, len(pairs))
		for i := 0; i < len(pairs); i += 2 {
			args[pairs[i]] = pairs[i+1]
			replacements = append(replacements, "{"+pairs[i]+"}", pairs[i+1])
		}
		details = append(details, chatmodel.ApprovalMessage{Key: key, Args: args})
		lines = append(lines, strings.NewReplacer(replacements...).Replace(i18n.Translate("en", key)))
	}
	add("tasks.approvalProject", "name", strconv.Quote(project), "id", config.Project)
	if execution.Delivery == "worktree_output" {
		if workspaceMode == taskflow.WorkspaceReadOnly {
			add("tasks.approvalReadOnlyReport")
		} else {
			add("tasks.approvalWorktreeOutput")
		}
		add("tasks.approvalHumanConfirmation")
	} else {
		add("tasks.approvalMerge")
		add("tasks.approvalTarget", "target", strconv.Quote(resolved.Target))
		add("tasks.approvalRemote", "remote", strconv.Quote(config.Remote), "upstream", strconv.Quote(config.Upstream))
		if execution.ReviewPolicy == "agent" {
			add("tasks.approvalAgentReview")
		} else {
			add("tasks.approvalHumanReview")
		}
	}
	for _, stage := range []struct{ role, key string }{{"work", "tasks.approvalWorkBot"}, {"review", "tasks.approvalReviewBot"}, {"merge", "tasks.approvalMergeBot"}} {
		if bot, ok := resolved.Bots[stage.role]; ok {
			permissions := resolved.Effective[stage.role]
			if workspaceMode == taskflow.WorkspaceReadOnly {
				permissions = "readOnly"
			}
			add(stage.key, "name", strconv.Quote(bot.Name), "version", strconv.Itoa(bot.Version), "backend", string(bot.Backend), "model", strconv.Quote(bot.Model), "permissions", strconv.Quote(permissions))
		}
	}
	one := 1
	fields := []chatmodel.ApprovalField{{Name: "items", Label: "Tasks", Type: "array", Required: true, MinItems: &one, Options: options}}
	request := chatmodel.ApprovalRequest{Kind: "permission", Title: "Create and execute", Detail: strings.Join(lines, "\n"), DetailI18n: details, Fields: fields,
		Decisions: []chatmodel.ApprovalDecision{{ID: "deny", Label: "Cancel", Kind: "deny"}, {ID: "allow", Label: "Create and execute", Kind: "approve"}}}
	if needsAutoMerge {
		request.Fields = append(request.Fields, chatmodel.ApprovalField{Name: "auto_merge", Label: "Authorize automatic merge after agent approval", Type: "boolean", Required: true})
		ids := make([]any, 0, len(options))
		for _, option := range options {
			ids = append(ids, option.Value)
		}
		request.Schema = map[string]any{"type": "object", "required": []any{"items", "auto_merge"}, "additionalProperties": false,
			"properties": map[string]any{
				"items":      map[string]any{"type": "array", "minItems": 1, "uniqueItems": true, "items": map[string]any{"type": "string", "enum": ids}},
				"auto_merge": map[string]any{"type": "boolean", "const": true},
			}}
	}
	return request
}

// A non-nil path pins execution to the approved project directory and also
// requires permission to create a Run. Draft edits instead use the board ACL.
func (a *App) codeModeTaskWriteAuthorization(ctx context.Context, grant agentMCPGrant, project string, path *string) taskflow.WriteAuthorization {
	return taskflow.WriteAuthorization{
		Check: func(ctx context.Context, tx *sql.Tx) error {
			return a.checkCodeModeTaskTransaction(ctx, tx, grant, project, path)
		},
		Commit: func(commit func() error) error {
			return a.agentMCP.commitWrite(ctx, grant, commit)
		},
	}
}

func (a *App) checkCodeModeTaskTransaction(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, project string, path *string) error {
	select {
	case <-a.shutdown:
		return context.Canceled
	default:
	}
	var canCreate bool
	user := grant.identity.User.ID
	// Recheck the source login, local session visibility, and board access in
	// the same snapshot as the draft edit or queue insertion.
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(own.access,'create')='create' FROM auth_sessions auth
		JOIN users u ON u.id=auth.user_id JOIN project_members member ON member.user_id=u.id
		JOIN projects p ON p.id=member.project_id JOIN sessions s ON s.project_id=p.id
		LEFT JOIN project_member_own_access own ON own.project_id=p.id AND own.user_id=u.id
		LEFT JOIN users owner ON owner.id=s.user_id
		WHERE auth.token_hash=? AND auth.expires_at>? AND u.id=? AND u.disabled=0 AND p.id=? AND (? IS NULL OR p.path=?) AND p.archived=0
		AND s.id=? AND s.status=? AND `+visibleSessionSQL+` AND `+controllableSessionSQL+`
		AND (owner.disabled=0 OR EXISTS(SELECT 1 FROM local_sessions WHERE session_id=s.id))
		AND `+mainSessionSQL+`
		AND NOT EXISTS(SELECT 1 FROM automation_chats WHERE session_id=s.id)
		AND NOT EXISTS(SELECT 1 FROM project_task_runs WHERE session_id=s.id)
		AND NOT EXISTS(SELECT 1 FROM federation_users WHERE user_id=u.id)`, grant.identity.TokenHash, time.Now().UnixMilli(), user,
		project, path, path, grant.chat, chatmodel.StatusRunning).Scan(&canCreate)
	if errors.Is(err, sql.ErrNoRows) || err == nil && path != nil && !canCreate {
		return taskflow.ErrPermission
	}
	if err != nil {
		return err
	}
	return taskflow.CheckPlanningDraftAccess(ctx, tx, user, project, canCreate)
}
