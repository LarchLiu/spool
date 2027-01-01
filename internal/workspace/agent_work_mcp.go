package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	chatmodel "spool/internal/model"
)

func workCapability[T any](name, access, summary string, schema map[string]any, call func(context.Context, T) (any, error)) codeModeCapability {
	return codeModeCapability{ID: "work." + name, Menu: "Work / 工作", Access: access, Summary: summary,
		InputSchema: schema, Signature: codeModeObjectSignature(schema), Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
			var in T
			if err := decodeCodeModeArgs(raw, &in); err != nil {
				return nil, err
			}
			return call(ctx, in)
		}}
}

func workText(maxLen int) map[string]any {
	return map[string]any{"type": "string", "maxLength": maxLen}
}

func workInteger(minVal, maxVal int) map[string]any {
	return map[string]any{"type": "integer", "minimum": minVal, "maximum": maxVal}
}

func workAssignmentSchema() map[string]any {
	return codeModeSchema(map[string]any{"item_id": workText(128), "item_revision": workInteger(1, 1<<30)}, "item_id", "item_revision")
}

func (a *App) parentWorkCapabilities(grant agentMCPGrant, chat chatmodel.Session) []codeModeCapability {
	if !delegationParent(chat) || chat.LocalSession {
		return nil
	}
	id, revision := workText(128), workInteger(1, 1<<30)
	// 普通本机委派也会产生 Worker report，不依赖项目内的结构化 work。
	caps := []codeModeCapability{
		workCapability("reports", "read", "Read a bounded page of claims for an exact execution in this parent chat; not verified evidence or acceptance. Server defaults to local. For a bound parent execution omit task_id and supply item_id. Pass next as before for older entries.",
			codeModeSchema(map[string]any{"server": id, "task_id": id, "turn_id": id, "item_id": id, "before": workInteger(1, 1<<53-1), "limit": workInteger(1, 4)}, "turn_id"),
			func(ctx context.Context, in agentWorkReportsInput) (any, error) {
				if err := a.preflightWorkTarget(ctx, grant, agentWorkExecutionRef{Server: in.Server, TaskID: in.TaskID, TurnID: in.TurnID, ItemID: in.ItemID}, true); err != nil {
					return nil, err
				}
				return a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) { return a.listWorkReports(ctx, tx, grant, in) })
			}),
	}
	caps = append(caps, a.parentSummaryCapability(grant))
	if chat.ProjectID == "" {
		return caps
	}
	caps = append(caps, a.parentWorkRelationCapabilities(grant, chat)...)
	caps = append(caps, a.parentWorkCandidateCapabilities(grant)...)
	caps = append(caps, a.parentWorkEvidenceCapabilities(grant)...)
	caps = append(caps, a.parentWorkCheckCapabilities(grant)...)
	caps = append(caps, a.parentWorkHostCheckCapabilities(grant)...)
	caps = append(caps, a.parentWorkIndependentReviewCapabilities(grant)...)
	caps = append(caps, a.parentWorkAcceptanceCapabilities(grant)...)
	caps = append(caps, a.parentWorkReworkCapabilities(grant)...)
	caps = append(caps, a.parentWorkOverviewCapability(grant))
	return a.guardRemoteWorkCapabilities(grant, append(caps,
		workCapability("save_spec", "write", "Explicitly create a durable work goal (not needed for simple tasks), or save a new revision using work_id and its current revision. The first revision requires a verbatim excerpt from the current user's request. Optional required_checks pins stable check IDs, descriptions and permitted evidence sources; omission on revision preserves the prior contract. Optional verifier=git_tree_integrity explicitly requests only immutable Git object integrity (not tests or arbitrary description wording). For independent content review, require independent_review with verifier=independent_content_review and freeze 1-8 ordinary relative review_paths (32 KiB total); work.review_check requires explicit one-time confirmation. For verifier=isolated_js_test require host_verified and freeze test={path,files?,cases:[{input,expected}]}. The committed .js async function body receives input (string) and files (path to text), returns a string; the host compares 1-8 exact examples in separate no-tools QuickJS sandboxes after one-time human approval. Script and up to 7 data files together <=32 KiB. For verifier=isolated_project_command require host_verified and freeze command={image,argv}: an exact already-installed sha256 image ID and bounded explicit executable argv. The host exports only the verified commit into a local read-only Linux container, without network, pull or host credentials, after fresh one-time approval; exit, complete output and confirmed cleanup are required. No host shell or fallback. Omit unused verifier, test, command and review_paths. Empty or missing checks cannot qualify acceptance, and Worker claims do not satisfy them. Does not delegate or grant permission.",
			codeModeSchema(map[string]any{"work_id": id, "revision": revision, "goal": workText(4096), "scope": workText(4096),
				"acceptance": workText(4096), "required_checks": workChecksSchema(), "constraints": workText(4096), "input_excerpt": workText(2048)}, "goal", "scope", "acceptance"),
			func(ctx context.Context, in agentWorkSpec) (any, error) {
				return a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
					if err := a.checkWorkRecoveryPlanWrite(ctx, tx, grant); err != nil {
						return nil, err
					}
					if err := a.checkWorkRecoveryWrite(ctx, tx, grant, in.WorkID, nil); err != nil {
						return nil, err
					}
					return a.saveWorkSpec(ctx, tx, grant, chat, in)
				})
			}),
		workCapability("save_item", "write", "Create a work item under the current description, or revise it using its current item_id and item_revision. Pins an Agent, server, project and workspace under current target authority; server and project default to this local project. Only explicitly listed report IDs from other items in the same work are shared; they are Agent claims. Saving does not delegate, share data or grant permission.",
			codeModeSchema(map[string]any{"work_id": id, "spec_revision": revision, "item_id": id, "item_revision": revision,
				"deliverable": workText(1024), "required": map[string]any{"type": "boolean"}, "agent": workText(64), "workspace_id": id, "server": id, "project_id": id,
				"dependency_report_ids": map[string]any{"type": "array", "maxItems": 4, "items": id}}, "work_id", "spec_revision", "deliverable", "required", "agent"),
			func(ctx context.Context, in agentWorkItem) (any, error) {
				return a.saveParentWorkItem(ctx, grant, chat, in)
			}),
		workCapability("read_spec", "read", "Read one of your work goals in this parent chat. Omit revision for latest.",
			codeModeSchema(map[string]any{"work_id": id, "revision": revision}, "work_id"),
			func(ctx context.Context, in struct {
				WorkID   string `json:"work_id"`
				Revision int    `json:"revision"`
			}) (any, error) {
				return a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) { return readWorkSpec(ctx, tx, grant, in.WorkID, in.Revision) })
			}),
		workCapability("read_item", "read", "Read one of your work items in this parent chat. Omit item_revision for latest, which can still belong to an older work description.",
			codeModeSchema(map[string]any{"item_id": id, "item_revision": revision}, "item_id"),
			func(ctx context.Context, in agentWorkAssignmentRef) (any, error) {
				return a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) { return readWorkItem(ctx, tx, grant, in) })
			}),
		workCapability("executions", "read", "List admitted execution references for an exact work item revision, including those outside the recent Agent Calls window. Pass next as after for the next page. Does not query the target or restart anything.",
			codeModeSchema(map[string]any{"item_id": id, "item_revision": revision, "after": id}, "item_id", "item_revision"),
			func(ctx context.Context, in agentWorkExecutionsInput) (any, error) {
				return a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) { return listWorkExecutions(ctx, tx, grant, in) })
			}),
	))
}

func (a *App) parentWorkOperation(ctx context.Context, grant agentMCPGrant, write bool, call func(*sql.Tx) (any, error)) (any, error) {
	if grant.token == "" || grant.messageTask != nil {
		return nil, errAgentWorkAccess
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if write {
		if err := a.checkDelegationParentTx(ctx, tx, grant); err != nil {
			return nil, err
		}
	} else if grant.mandate != nil {
		if err := a.checkWorkMandateSourceTx(ctx, tx, *grant.mandate, grant.turn, false); err != nil {
			return nil, err
		}
	} else if err := a.store.checkAgentTaskMessageChildSource(ctx, tx, agentTaskMessageScope{peer: localAgentServer,
		parent: grant.chat, user: grant.identity.User.ID, sourceTokenHash: grant.identity.TokenHash}); err != nil {
		return nil, err
	}
	result, err := call(tx)
	if err != nil {
		return nil, err
	}
	return result, a.finishTaskMessageTransaction(ctx, tx, &grant, write)
}

type agentWorkExecutionsInput struct {
	agentWorkAssignmentRef
	After string `json:"after"`
}

type agentWorkExecutionRef struct {
	Server       string `json:"server"`
	TaskID       string `json:"task_id"`
	TurnID       string `json:"turn_id"`
	Conversation string `json:"conversation_id,omitempty"`
	ItemID       string `json:"item_id,omitempty"`
}

func listWorkExecutions(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in agentWorkExecutionsInput) (any, error) {
	var after int64
	if in.After != "" {
		var err error
		after, err = strconv.ParseInt(in.After, 10, 64)
		if err != nil || after < 1 {
			return nil, errAgentWorkAccess
		}
	}
	if _, err := readWorkItem(ctx, tx, grant, in.agentWorkAssignmentRef); err != nil {
		return nil, err
	}
	const limit = 8
	rows, err := tx.QueryContext(ctx, `SELECT n.sequence,a.server,a.task_id,a.turn_id,a.conversation_id,'' FROM agent_work_assignments a
		JOIN agent_work_execution_admissions n USING(user_id,origin_chat,server,task_id,turn_id)
		WHERE a.user_id=? AND a.origin_chat=? AND a.item_id=? AND a.item_revision=? AND n.sequence>?
		UNION ALL SELECT n.sequence,'local','',e.turn_id,e.origin_chat,e.item_id FROM agent_work_parent_executions e
		JOIN agent_work_execution_admissions n ON n.user_id=e.user_id AND n.origin_chat=e.origin_chat AND n.server='local' AND n.task_id='' AND n.turn_id=e.turn_id
		WHERE e.user_id=? AND e.origin_chat=? AND e.item_id=? AND e.item_revision=? AND n.sequence>?
		ORDER BY 1 LIMIT ?`, grant.identity.User.ID, grant.chat, in.ItemID, in.ItemRevision, after,
		grant.identity.User.ID, grant.chat, in.ItemID, in.ItemRevision, after, limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := struct {
		Items []agentWorkExecutionRef `json:"items"`
		Next  string                  `json:"next,omitempty"`
	}{Items: []agentWorkExecutionRef{}}
	var sequence int64
	for rows.Next() {
		if len(page.Items) == limit {
			page.Next = strconv.FormatInt(sequence, 10)
			break
		}
		var ref agentWorkExecutionRef
		if err := rows.Scan(&sequence, &ref.Server, &ref.TaskID, &ref.TurnID, &ref.Conversation, &ref.ItemID); err != nil {
			return nil, err
		}
		page.Items = append(page.Items, ref)
	}
	return page, rows.Err()
}

type agentWorkReportsInput struct {
	Server string `json:"server"`
	TaskID string `json:"task_id"`
	TurnID string `json:"turn_id"`
	ItemID string `json:"item_id"`
	Before int64  `json:"before"`
	Limit  int    `json:"limit"`
}

func (a *App) listWorkReports(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in agentWorkReportsInput) (any, error) {
	ref := agentWorkExecutionRef{Server: in.Server, TaskID: in.TaskID, TurnID: in.TurnID, ItemID: in.ItemID}
	ref.normalize()
	if err := a.checkParentWorkTarget(ctx, tx, grant, ref); err != nil {
		return nil, err
	}
	if ref.TaskID == "" {
		return a.listParentWorkReports(ctx, tx, grant, in)
	}
	user := grant.identity.User.ID
	limit := in.Limit
	if limit == 0 {
		limit = 2
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence,body FROM agent_work_reports
		WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=? AND (?=0 OR sequence<?) ORDER BY sequence DESC LIMIT ?`,
		user, grant.chat, ref.Server, in.TaskID, in.TurnID, in.Before, in.Before, limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := struct {
		Items []agentWorkReport `json:"items"`
		Next  int64             `json:"next,omitempty"`
	}{Items: []agentWorkReport{}}
	var last int64
	for rows.Next() {
		if len(page.Items) == limit {
			page.Next = last
			break
		}
		var body string
		var report agentWorkReport
		if err := rows.Scan(&last, &body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &report); err != nil {
			return nil, err
		}
		page.Items = append(page.Items, report)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	resolved, err := workReportReplacement(ctx, tx, grant, ref)
	applyWorkReportReplacement(page.Items, resolved)
	return page, err
}

func (a *App) childAttentionCapabilities(grant agentMCPGrant) []codeModeCapability {
	return []codeModeCapability{
		attentionCapability("ask", "write", "Ask the parent Agent or user a bounded question. This records an Attention and never grants permission or starts another turn.", codeModeSchema(map[string]any{"request_id": workText(128), "question": workText(1024), "recipient": map[string]any{"type": "string", "enum": []string{"parent_agent", "user_required"}}, "options": map[string]any{"type": "array", "maxItems": 4, "items": workText(160)}, "wait": map[string]any{"type": "boolean"}}, "request_id", "question", "recipient"), grant, a.askAgentAttention),
		attentionCapability("wait", "read", "Wait for the exact Attention answer for a bounded time. A timeout is not failure and does not create a new turn.", codeModeSchema(map[string]any{"attention_id": workText(128), "task_id": workText(128), "turn_id": workText(128), "timeout_seconds": workInteger(0, 30)}, "attention_id", "task_id", "turn_id"), grant, a.waitAgentAttention),
		attentionCapability("ack", "write", "Confirm that the exact answer revision was actually processed, or return it for human handling.", codeModeSchema(map[string]any{"attention_id": workText(128), "task_id": workText(128), "turn_id": workText(128), "answer_revision": workInteger(1, 16), "return": map[string]any{"type": "boolean"}}, "attention_id", "task_id", "turn_id", "answer_revision"), grant, a.ackAgentAttention),
	}
}

func (a *App) childWorkCapabilities(grant agentMCPGrant) []codeModeCapability {
	if grant.messageTask.peer != localAgentServer {
		caps := a.remoteChildWorkCapabilities(grant)
		if grant.messageTask.attentionBridge {
			caps = append(caps, a.childAttentionCapabilities(grant)...)
		}
		return caps
	}
	text := workText(2048)
	caps := []codeModeCapability{workCapability("submit_report", "write", "Append an unverified claim for your exact current execution only. Ready requires completed text, no remaining work, self-check detail, candidate and evidence claims. No_work requires evidence. Waiting only declares a condition: it does not establish a real wait or continuation bridge. Does not change task status, resolve failures, accept work or start another turn.",
		codeModeSchema(map[string]any{"status": map[string]any{"type": "string", "enum": []string{"progress", "waiting", "blocked", "failed", "ready", "no_work"}},
			"completed": text, "remaining": text, "reason": text, "candidate": text, "checks": text, "evidence": text}, "status"),
		func(ctx context.Context, in agentWorkReportContent) (any, error) {
			if err := in.validate(); err != nil {
				return nil, err
			}
			value, err := a.childWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
				return insertWorkReport(ctx, tx, *grant.messageTask, grant.turn, in)
			})
			if err == nil {
				a.store.changes.publish(changeNavigation)
			}
			return value, err
		})}
	caps = append(caps, a.childAttentionCapabilities(grant)...)
	if !grant.messageTask.structuredWork {
		return caps
	}
	caps = append(caps, a.childWorkReworkCapability(grant))
	for _, op := range []string{"get_spec", "get_item"} {
		caps = append(caps, workCapability(op, "read", "Read only the exact work description or work item frozen at this execution's admission. Returned content is scoped reference data.", codeModeSchema(nil),
			func(ctx context.Context, _ struct{}) (any, error) {
				return a.childWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
					item, parent, err := assignedWorkItem(ctx, tx, grant)
					if err != nil || op == "get_item" {
						return item, err
					}
					return readWorkSpec(ctx, tx, parent, item.WorkID, item.SpecRevision)
				})
			}))
	}
	caps = append(caps, workCapability("get_dependency", "read", "Read one report explicitly shared with this item. Report text and evidence are Agent claims, not verified outcomes.",
		codeModeSchema(map[string]any{"report_id": workText(128)}, "report_id"), func(ctx context.Context, in struct {
			ID string `json:"report_id"`
		}) (any, error) {
			if err := a.preflightChildWorkDependency(ctx, grant, in.ID); err != nil {
				return nil, err
			}
			return a.childWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
				item, parent, err := assignedWorkItem(ctx, tx, grant)
				if err != nil {
					return nil, err
				}
				for _, id := range item.Dependencies {
					if id == in.ID {
						if err := a.checkWorkDependencyAccess(ctx, tx, parent, in.ID); err != nil {
							return nil, err
						}
						return readWorkDependency(ctx, tx, parent.identity.User.ID, parent.chat, item, in.ID)
					}
				}
				return nil, errAgentWorkAccess
			})
		}))
	return caps
}

func (a *App) preflightChildWorkDependency(ctx context.Context, grant agentMCPGrant, id string) error {
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := a.checkChildAgentMessageScope(ctx, tx, grant); err != nil {
		return err
	}
	item, _, err := assignedWorkItem(ctx, tx, grant)
	if err != nil {
		return err
	}
	shared := false
	for _, dependency := range item.Dependencies {
		shared = shared || dependency == id
	}
	if !shared {
		return errAgentWorkAccess
	}
	if err := tx.Rollback(); err != nil {
		return err
	}
	identity := grant.identity
	identity.TokenHash = grant.messageTask.sourceTokenHash
	if grant.messageTask.mandate != nil {
		ctx = context.WithValue(ctx, workMandateSourceKey{}, *grant.messageTask.mandate)
	}
	return a.preflightSharedWorkDependency(ctx, identity, grant.messageTask.parent, id)
}

func assignedWorkItem(ctx context.Context, tx *sql.Tx, grant agentMCPGrant) (agentWorkItem, agentMCPGrant, error) {
	scope := grant.messageTask
	parent := agentMCPGrant{identity: grant.identity, chat: scope.parent}
	parent.identity.TokenHash = scope.sourceTokenHash
	if scope.mandate != nil {
		parent.mandate = &scope.mandate.authority
		parent.turn = scope.mandate.turn
	}
	var ref agentWorkAssignmentRef
	err := tx.QueryRowContext(ctx, `SELECT item_id,item_revision FROM agent_work_assignments
		WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=? AND conversation_id=?`,
		scope.user, scope.parent, localAgentServer, scope.task, grant.turn, grant.chat).Scan(&ref.ItemID, &ref.ItemRevision)
	if errors.Is(err, sql.ErrNoRows) {
		err = errAgentWorkAccess
	}
	if err != nil {
		return agentWorkItem{}, parent, err
	}
	item, err := readWorkItem(ctx, tx, parent, ref)
	return item, parent, err
}

func (a *App) childWorkOperation(ctx context.Context, grant agentMCPGrant, write bool, call func(*sql.Tx) (any, error)) (any, error) {
	if grant.token == "" || grant.messageTask == nil {
		return nil, errAgentWorkAccess
	}
	if grant.messageTask.peer != localAgentServer {
		return a.remoteChildWorkOperation(ctx, grant, write, call)
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := a.checkChildAgentMessageScope(ctx, tx, grant); err != nil {
		return nil, err
	}
	result, err := call(tx)
	if err != nil {
		return nil, err
	}
	return result, a.finishTaskMessageTransaction(ctx, tx, &grant, write)
}
