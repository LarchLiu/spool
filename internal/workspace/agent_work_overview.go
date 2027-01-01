package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"slices"

	chatmodel "spool/internal/model"
)

// 投影只用于呈现，不能替代原始事实参与准入、停止或验收。
var workOverviewStages = []string{"cleanup_unconfirmed", "delivery_failed", "awaiting_approval", "awaiting_answer", "parent_reviewing", "awaiting_review", "rework_required", "failed", "blocked", "unreachable", "stopped", "working", "queued", "waiting", "unassigned", "done", "no_work", "unknown"}

const workOverviewItemLimit = 256
const workOverviewByteLimit = 32 << 10

type agentWorkRequiredAction struct {
	Kind         string `json:"kind"`
	Owner        string `json:"owner"`
	ItemID       string `json:"item_id,omitempty"`
	SubmissionID string `json:"submission_id,omitempty"`
	Server       string `json:"server,omitempty"`
	TaskID       string `json:"task_id,omitempty"`
	TurnID       string `json:"turn_id,omitempty"`
	AttentionID  string `json:"attention_id,omitempty"`
}

type agentWorkOverviewItem struct {
	agentWorkAssignmentRef
	Deliverable  string `json:"deliverable"`
	Required     bool   `json:"required"`
	Stage        string `json:"stage"`
	SubmissionID string `json:"submission_id,omitempty"`
	CandidateID  string `json:"candidate_id,omitempty"`
}

type agentWorkOverview struct {
	WorkID          string                    `json:"work_id"`
	SpecRevision    int                       `json:"spec_revision"`
	Goal            string                    `json:"goal"`
	PrimaryStage    string                    `json:"primary_stage"`
	FactsVersion    string                    `json:"facts_version"`
	Complete        bool                      `json:"complete"`
	Lifecycle       *agentWorkLifecycle       `json:"lifecycle,omitempty"`
	Counters        map[string]int            `json:"counters"`
	RequiredActions []agentWorkRequiredAction `json:"required_actions"`
	Items           []agentWorkOverviewItem   `json:"items"`
	stages          map[string]map[string]int
	marked          map[string]bool
	// 自身实施项已有稳定候选边界时，不再把同一父回合当作该项仍在实施。
	boundedParents  map[string]bool
	acceptedItems   map[string]bool
	replaced        map[string]bool
	executionStatus map[string]string
	runtimeChats    map[string]bool
}

type agentWorkOverviewPage struct {
	Items []agentWorkOverview `json:"items"`
	Next  int64               `json:"next,omitempty"`
}

type workOverviewSelection struct {
	Spec agentWorkSpec
	Next int64
}

type workOverviewLive struct {
	Turn, Status, Approval string
	Waiting                bool
}

type workOverviewSnapshot struct {
	Live   map[string]workOverviewLive
	Parent workOverviewLive
	Active string
}

type workOverviewRemoteKey struct{}

func (a *App) workOverviewLiveSnapshot(origin string) workOverviewSnapshot {
	snapshot := workOverviewSnapshot{Live: map[string]workOverviewLive{}}
	a.turnMu.Lock()
	if turn := a.activeTurns[origin]; turn != nil && (turn.ctx == nil || turn.ctx.Err() == nil) {
		snapshot.Active = turn.id
	}
	a.turnMu.Unlock()
	if turn, ok := a.store.runtimeTurn(origin); ok {
		snapshot.Parent = workOverviewLive{Turn: turn.ID, Status: string(turn.Status)}
	}
	a.liveMu.Lock()
	defer a.liveMu.Unlock()
	for chat, turn := range a.live {
		value := workOverviewLive{Turn: turn.ID, Status: string(turn.Status), Waiting: a.workWaiting[chat] == turn.ID}
		if turn.PendingApproval != nil {
			value.Approval = "human"
			if turn.PendingApproval.ReviewState == "parent" {
				value.Approval = "parent"
			}
		}
		snapshot.Live[chat] = value
	}
	return snapshot
}

// 事务持有唯一数据库连接时不能等待运行时锁：取消/准入路径可能持锁等待数据库。
func (a *App) tryWorkOverviewLiveSnapshot(origin string) (workOverviewSnapshot, bool) {
	snapshot := workOverviewSnapshot{Live: map[string]workOverviewLive{}}
	if !a.turnMu.TryLock() {
		return snapshot, false
	}
	if turn := a.activeTurns[origin]; turn != nil && (turn.ctx == nil || turn.ctx.Err() == nil) {
		snapshot.Active = turn.id
	}
	a.turnMu.Unlock()
	if turn, ok := a.store.runtimeTurn(origin); ok {
		snapshot.Parent = workOverviewLive{Turn: turn.ID, Status: string(turn.Status)}
	}
	if !a.liveMu.TryLock() {
		return snapshot, false
	}
	defer a.liveMu.Unlock()
	for chat, turn := range a.live {
		value := workOverviewLive{Turn: turn.ID, Status: string(turn.Status), Waiting: a.workWaiting[chat] == turn.ID}
		if turn.PendingApproval != nil {
			value.Approval = "human"
			if turn.PendingApproval.ReviewState == "parent" {
				value.Approval = "parent"
			}
		}
		snapshot.Live[chat] = value
	}
	return snapshot, true
}

func workOverviewPriority(stage string) int {
	if stage == "replan" || stage == "take_over" {
		stage = "rework_required"
	}
	if priority := slices.Index(workOverviewStages, stage); priority >= 0 {
		return priority
	}
	return len(workOverviewStages)
}

func selectWorkOverview(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, after int64) (workOverviewSelection, error) {
	rows, err := tx.QueryContext(ctx, `SELECT s.rowid,s.body FROM agent_work_specs s WHERE s.user_id=? AND s.origin_chat=? AND s.rowid>?
	 AND NOT EXISTS(SELECT 1 FROM agent_work_specs n WHERE n.work_id=s.work_id AND n.revision>s.revision) ORDER BY s.rowid LIMIT 2`, scope.identity.User.ID, scope.chat, after)
	if err != nil {
		return workOverviewSelection{}, err
	}
	defer rows.Close()
	var selection workOverviewSelection
	var cursor int64
	for rows.Next() {
		if selection.Spec.WorkID != "" {
			selection.Next = cursor
			break
		}
		var body []byte
		if err := rows.Scan(&cursor, &body); err != nil {
			return selection, err
		}
		if err := json.Unmarshal(body, &selection.Spec); err != nil {
			return selection, err
		}
	}
	return selection, rows.Err()
}

// 明确打开/刷新总览才读取远端；不后台轮询，不启动模型，不恢复工作授权。
func (a *App) prepareWorkOverview(ctx context.Context, scope agentMCPGrant, spec agentWorkSpec) (context.Context, error) {
	access := &workRemoteAccess{Grant: scope, Proofs: map[string]workRemoteCandidateReceipt{}, Generations: map[string]string{}, ExecutionIssues: map[string]bool{}}
	rows, err := a.store.db.QueryContext(ctx, `SELECT DISTINCT a.server,a.task_id,a.turn_id FROM agent_work_assignments a
	 JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision
	 WHERE a.user_id=? AND a.origin_chat=? AND i.work_id=? AND a.server<>'local' ORDER BY a.server,a.task_id,a.turn_id LIMIT 1025`, scope.identity.User.ID, scope.chat, spec.WorkID)
	if err != nil {
		return ctx, err
	}
	var refs []agentWorkExecutionRef
	for rows.Next() {
		var ref agentWorkExecutionRef
		if err := rows.Scan(&ref.Server, &ref.TaskID, &ref.TurnID); err != nil {
			rows.Close()
			return ctx, err
		}
		refs = append(refs, ref)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return ctx, err
	}
	tasks := map[string]remoteAgentTask{}
	for _, ref := range refs {
		if err := ctx.Err(); err != nil {
			return ctx, err
		}
		if len(refs) > 1024 {
			access.ExecutionIssues[ref.key()] = true
			continue
		}
		task, err := a.readWorkOverviewRemoteTask(ctx, scope, ref)
		if err != nil {
			access.ExecutionIssues[ref.key()] = true
		} else {
			tasks[ref.key()] = task
		}
	}
	rows, err = a.store.db.QueryContext(ctx, `SELECT s.submission_id FROM agent_work_submissions s JOIN agent_work_candidates c ON c.candidate_id=s.candidate_id
	 WHERE s.user_id=? AND s.origin_chat=? AND json_extract(s.body,'$.work_id')=? AND json_extract(c.body,'$.remote') IS NOT NULL
	 AND NOT EXISTS(SELECT 1 FROM agent_work_submissions n WHERE n.user_id=s.user_id AND n.origin_chat=s.origin_chat AND n.item_id=s.item_id AND n.sequence>s.sequence) LIMIT 257`, scope.identity.User.ID, scope.chat, spec.WorkID)
	if err != nil {
		return ctx, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return ctx, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return ctx, err
	}
	for _, id := range ids {
		if len(ids) > workOverviewItemLimit {
			break
		}
		raw, _ := json.Marshal(map[string]string{"submission_id": id})
		prepared, err := a.preflightWorkRemoteRecords(ctx, scope, raw, "review")
		if err != nil {
			continue // 旧成功不能掩盖失权/失联；对应记录在投影中保守显示未知。
		}
		if value, ok := prepared.Value(workRemoteAccessKey{}).(*workRemoteAccess); ok {
			for key, proof := range value.Proofs {
				access.Proofs[key] = proof
			}
			for key, generation := range value.Generations {
				access.Generations[key] = generation
			}
			for key, issue := range value.ExecutionIssues {
				access.ExecutionIssues[key] = issue
			}
		}
	}
	ctx = context.WithValue(ctx, workRemoteAccessKey{}, access)
	return context.WithValue(ctx, workOverviewRemoteKey{}, tasks), ctx.Err()
}

// 与候选审阅共用精确身份、源端/目标端权限及终态冲突门禁；只返回本次合法观察。
func (a *App) readWorkOverviewRemoteTask(ctx context.Context, scope agentMCPGrant, ref agentWorkExecutionRef) (remoteAgentTask, error) {
	peer, err := federationPeer(a.store.db, ref.Server)
	if err != nil {
		return remoteAgentTask{}, err
	}
	authorize := func() error { return a.authorizeWorkRemote(ctx, scope, peer) }
	body, err := a.remoteAgentAuthorized(ctx, scope.identity, scope.chat, scope.turn, remoteAgentOperation{Server: ref.Server, singleTaskRead: true, federationAgentPayload: federationAgentPayload{Operation: "task", TaskID: ref.TaskID}}, func(string) error { return authorize() })
	if err != nil {
		return remoteAgentTask{}, err
	}
	var task remoteAgentTask
	if json.Unmarshal(body, &task) != nil || task.ID != ref.TaskID || task.TurnID != ref.TurnID || !delegationTaskPending(task.Status) && !delegationTaskTerminal(task.Status) {
		return task, errAgentWorkAccess
	}
	if err := a.refreshRemoteWorkReports(ctx, scope, peer, task, authorize); err != nil {
		return task, err
	}
	if err := authorize(); err != nil {
		return task, err
	}
	if err := a.recordWorkRemoteTaskObservation(ctx, scope, peer, task); err != nil {
		return task, err
	}
	return task, authorize()
}

func (a *App) humanWorkOverview(ctx context.Context, identity authIdentity, in agentWorkHumanRequest) (any, error) {
	if !chatmodel.ValidID(in.OriginChat) || in.After < 0 || in.SubmissionID != "" || in.RequestID != "" || in.ApprovalID != "" || in.OriginTurn != "" || in.ReviewVersion != "" || len(in.Checks) > 0 || in.Decision != "" || in.Reason != "" || in.AcceptRisk {
		return nil, errAgentWorkAccess
	}
	value, err := a.humanWorkOperation(ctx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		return selectWorkOverview(ctx, tx, scope, in.After)
	})
	if err != nil {
		return nil, err
	}
	selection := value.(workOverviewSelection)
	page := agentWorkOverviewPage{Items: []agentWorkOverview{}, Next: selection.Next}
	if selection.Spec.WorkID == "" {
		return page, nil
	}
	scope := agentMCPGrant{identity: identity, chat: in.OriginChat}
	ctx, err = a.prepareWorkOverview(ctx, scope, selection.Spec)
	if err != nil {
		return nil, err
	}
	live := a.workOverviewLiveSnapshot(scope.chat)
	return a.humanWorkOperation(ctx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		spec, err := readWorkSpec(ctx, tx, scope, selection.Spec.WorkID, 0)
		if err != nil {
			return nil, err
		}
		if spec.Revision != selection.Spec.Revision {
			return nil, errAgentWorkRevision
		}
		overview, err := a.projectWorkOverview(ctx, tx, scope, spec, live)
		if err != nil {
			return nil, err
		}
		page.Items = append(page.Items, overview)
		return page, nil
	})
}

func (o *agentWorkOverview) action(action agentWorkRequiredAction) {
	if slices.Contains(o.RequiredActions, action) {
		return
	}
	o.RequiredActions = append(o.RequiredActions, action)
	stage := action.Kind
	if stage == "replan" || stage == "take_over" {
		stage = "rework_required"
	}
	o.mark(action.ItemID, stage)
}

func (o *agentWorkOverview) mark(item, stage string) {
	if o.stages == nil {
		o.stages = map[string]map[string]int{}
		o.marked = map[string]bool{}
	}
	if o.stages[item] == nil {
		o.stages[item] = map[string]int{}
	}
	o.stages[item][stage]++
	key := item + ":" + stage
	if !o.marked[key] {
		o.Counters[stage]++
		o.marked[key] = true
	}
}

func (o *agentWorkOverview) clearStage(item, stage string) {
	delete(o.stages[item], stage)
	key := item + ":" + stage
	if o.marked[key] {
		delete(o.marked, key)
		o.Counters[stage]--
	}
}

func workOverviewStage(stages map[string]int) string {
	for _, stage := range workOverviewStages {
		if stages[stage] > 0 {
			return stage
		}
	}
	return "unknown"
}

func (a *App) projectWorkOverview(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, spec agentWorkSpec, snapshot workOverviewSnapshot) (agentWorkOverview, error) {
	o := agentWorkOverview{WorkID: spec.WorkID, SpecRevision: spec.Revision, Goal: spec.Goal, Complete: true, Counters: map[string]int{}, RequiredActions: []agentWorkRequiredAction{}, Items: []agentWorkOverviewItem{}, boundedParents: map[string]bool{}, acceptedItems: map[string]bool{}, executionStatus: map[string]string{}, runtimeChats: map[string]bool{}}
	// 计数独立于正文预算；未读取的项目不能被当成零项。
	var total, required int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(json_extract(body,'$.required')=1),0) FROM agent_work_items i WHERE work_id=? AND spec_revision=? AND NOT EXISTS(SELECT 1 FROM agent_work_items n WHERE n.item_id=i.item_id AND n.revision>i.revision)`, spec.WorkID, spec.Revision).Scan(&total, &required); err != nil {
		return o, err
	}
	o.Counters["total_items"], o.Counters["required_items"] = total, required
	rows, err := tx.QueryContext(ctx, `SELECT body FROM agent_work_items i WHERE work_id=? AND spec_revision=? AND NOT EXISTS(SELECT 1 FROM agent_work_items n WHERE n.item_id=i.item_id AND n.revision>i.revision) ORDER BY item_id LIMIT 257`, spec.WorkID, spec.Revision)
	if err != nil {
		return o, err
	}
	var items []agentWorkItem
	for rows.Next() {
		var item agentWorkItem
		var body []byte
		if err = rows.Scan(&body); err == nil {
			err = json.Unmarshal(body, &item)
		}
		if err != nil {
			rows.Close()
			return o, err
		}
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return o, err
	}
	if len(items) > workOverviewItemLimit {
		o.Complete = false
		items = items[:workOverviewItemLimit]
	}
	resolved := map[string]bool{}
	replaced := map[string]bool{}
	o.replaced = replaced
	rows, err = tx.QueryContext(ctx, `SELECT body FROM agent_work_relations WHERE user_id=? AND origin_chat=? AND work_id=? ORDER BY sequence LIMIT 1025`, scope.identity.User.ID, scope.chat, spec.WorkID)
	if err != nil {
		return o, err
	}
	count := 0
	for rows.Next() {
		count++
		var body []byte
		var relation agentWorkRelation
		if err = rows.Scan(&body); err == nil {
			err = json.Unmarshal(body, &relation)
		}
		if err != nil {
			rows.Close()
			return o, err
		}
		if relation.Kind == "replace_execution" && relation.Source != nil {
			replaced[relation.Source.key()] = true
			for _, id := range relation.ResolvedReports {
				resolved[id] = true
			}
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return o, err
	}
	if count > 1024 {
		o.Complete = false
	}
	current := map[string]agentWorkItem{}
	for _, item := range items {
		current[item.ItemID] = item
	}
	h := sha256.New()
	if err := writeWorkReviewFact(h, "spec", spec); err != nil {
		return o, err
	}
	life, err := readWorkLifecycle(ctx, tx, scope, spec.WorkID)
	if err != nil {
		return o, err
	}
	o.Lifecycle = &life
	if err := writeWorkReviewFact(h, "lifecycle", life); err != nil {
		return o, err
	}
	accepted, noWork := 0, 0
	for _, item := range items {
		if err := writeWorkReviewFact(h, "item", item); err != nil {
			return o, err
		}
		entry := agentWorkOverviewItem{agentWorkAssignmentRef: item.agentWorkAssignmentRef, Deliverable: item.Deliverable, Required: item.Required, Stage: "unknown"}
		if !item.Required {
			o.Items = append(o.Items, entry)
			continue
		}
		base := agentWorkRequiredAction{Owner: "parent_agent", ItemID: item.ItemID}
		if o.stages == nil {
			o.stages = map[string]map[string]int{}
			o.marked = map[string]bool{}
		}
		if o.stages[item.ItemID] == nil {
			o.stages[item.ItemID] = map[string]int{}
		}
		stages := o.stages[item.ItemID]
		var submission string
		err := tx.QueryRowContext(ctx, `SELECT submission_id FROM agent_work_submissions WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? ORDER BY sequence DESC LIMIT 1`, scope.identity.User.ID, scope.chat, item.ItemID, item.ItemRevision).Scan(&submission)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return o, err
		}
		if submission != "" {
			entry.SubmissionID = submission
			base.SubmissionID = submission
			review, err := a.reviewWorkCandidate(ctx, tx, scope, submission)
			if err != nil {
				if errors.Is(err, errAgentWorkAccess) || errors.Is(err, errAgentTaskMessageAccess) {
					base.Kind = "unreachable"
					base.Owner = "user"
					o.action(base)
					stages[base.Kind]++
				} else {
					return o, err
				}
			} else {
				entry.CandidateID = review.CandidateID
				if review.ExecutionStatus == "parent_execution_available" && review.ReportCurrent && (review.ReportStatus == "ready" || review.ReportStatus == "no_work") {
					_, candidate, err := a.readWorkSubmission(ctx, tx, scope, submission)
					if err != nil {
						return o, err
					}
					o.boundedParents[candidate.Request.Execution.key()] = true
				}
				if err := writeWorkReviewFact(h, "review", review); err != nil {
					return o, err
				}
				state, err := workAcceptanceState(ctx, tx, scope, review)
				if err != nil {
					return o, err
				}
				if err := writeWorkReviewFact(h, "acceptance", state); err != nil {
					return o, err
				}
				if state == "accepted" || state == "accepted_unverified" {
					accepted++
					o.acceptedItems[item.ItemID] = true
					if review.ReportStatus == "no_work" {
						noWork++
						o.mark(item.ItemID, "no_work")
					} else {
						o.mark(item.ItemID, "done")
					}
					if state == "accepted_unverified" {
						o.Counters["unverified"]++
					}
				} else {
					if !review.OrdinaryEligible {
						o.Counters["unverified"]++
					}
					if state == "rework" {
						base.Kind = "rework_required"
					} else if review.Current && review.ReportCurrent && review.UnresolvedReports == 0 && !slices.Contains(review.Reasons, "required_check_failed") && (review.ReportStatus == "ready" || review.ReportStatus == "no_work") && (review.ExecutionStatus == "completed" || review.ExecutionStatus == "parent_execution_available") {
						base.Kind = "awaiting_review"
					}
					if base.Kind != "" {
						o.action(base)
						stages[base.Kind]++
					}
				}
				for _, reason := range review.Reasons {
					kind := ""
					owner := "parent_agent"
					switch reason {
					case "stop_obligation_unconfirmed", "host_check_stop_unconfirmed":
						kind = "cleanup_unconfirmed"
						owner = "user"
					case "work_execution_query_uncertain", "execution_facts_conflict", "parent_execution_state_unverified":
						kind = "unreachable"
						owner = "user"
					case "failed_host_check", "required_check_failed", "failed_native_observation", "failed_independent_review", "unresolved_failed_executions", "unresolved_failed_reports":
						kind = "failed"
					case "host_check_running", "independent_review_running":
						kind = "working"
					}
					if kind != "" {
						o.mark(item.ItemID, kind)
						if kind != "working" {
							action := base
							action.Kind, action.Owner = kind, owner
							o.action(action)
						}
					}
				}
			}
		} else {
			var executions int
			if err := tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM agent_work_assignments WHERE user_id=?1 AND origin_chat=?2 AND item_id=?3 AND item_revision=?4)+(SELECT COUNT(*) FROM agent_work_parent_executions WHERE user_id=?1 AND origin_chat=?2 AND item_id=?3 AND item_revision=?4)`, scope.identity.User.ID, scope.chat, item.ItemID, item.ItemRevision).Scan(&executions); err != nil {
				return o, err
			}
			if executions == 0 {
				base.Kind = "unassigned"
				o.action(base)
				stages[base.Kind]++
			}
		}
		o.Items = append(o.Items, entry)
	}
	// 执行、报告与问题保持独立；稳定自身候选边界不改变父回合真实终态。
	if err := a.projectWorkOverviewExecutions(ctx, tx, scope, spec, current, replaced, snapshot, h, &o); err != nil {
		return o, err
	}
	// 新的真实返修执行取代“尚需发起返修”的展示待办，不清除旧失败或停止事实。
	reworks, err := tx.QueryContext(ctx, `SELECT body FROM agent_work_reworks WHERE user_id=? AND origin_chat=? AND json_extract(body,'$.cause.work_id')=? ORDER BY sequence LIMIT 257`, scope.identity.User.ID, scope.chat, spec.WorkID)
	if err != nil {
		return o, err
	}
	reworkCount := 0
	for reworks.Next() {
		reworkCount++
		var body []byte
		var record agentWorkRework
		if err = reworks.Scan(&body); err == nil {
			err = json.Unmarshal(body, &record)
		}
		if err != nil {
			reworks.Close()
			return o, err
		}
		status := o.executionStatus[record.Target.key()]
		var latestRejection string
		err = tx.QueryRowContext(ctx, `SELECT acceptance_id FROM agent_work_acceptances WHERE user_id=? AND origin_chat=? AND submission_id=? AND json_extract(body,'$.request.decision')='reject' ORDER BY sequence DESC LIMIT 1`, scope.identity.User.ID, scope.chat, record.Cause.SubmissionID).Scan(&latestRejection)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			reworks.Close()
			return o, err
		}
		if latestRejection == record.Cause.AcceptanceID && (delegationTaskPending(status) || status == "completed") {
			removed := false
			o.RequiredActions = slices.DeleteFunc(o.RequiredActions, func(action agentWorkRequiredAction) bool {
				match := action.Kind == "rework_required" && action.ItemID == record.Cause.ItemID && action.SubmissionID == record.Cause.SubmissionID
				removed = removed || match
				return match
			})
			if removed {
				o.clearStage(record.Cause.ItemID, "rework_required")
			}
		}
		if err := writeWorkReviewFact(h, "rework_execution", []any{record.ID, record.Cause.SubmissionID, record.Target, status}); err != nil {
			reworks.Close()
			return o, err
		}
	}
	err = reworks.Err()
	reworks.Close()
	if err != nil {
		return o, err
	}
	if reworkCount > 256 {
		o.Complete = false
	}
	for _, item := range items {
		if !item.Required {
			continue
		}
		stages := o.stages[item.ItemID]
		if err := a.projectWorkOverviewReports(ctx, tx, scope, item, resolved, replaced, h, &o, stages); err != nil {
			return o, err
		}
		if err := a.projectWorkOverviewAttentions(ctx, tx, scope, item, h, &o); err != nil {
			return o, err
		}
	}
	if len(items) == 0 && o.Complete {
		o.action(agentWorkRequiredAction{Kind: "unassigned", Owner: "parent_agent"})
	}
	progress, err := readWorkProgressStates(ctx, tx, scope, spec.WorkID)
	if errors.Is(err, errWorkProgressBudget) {
		o.Complete = false
	} else if err != nil {
		return o, err
	}
	for _, state := range progress {
		item, exists := current[state.ItemID]
		if !exists || !item.Required || item.ItemRevision != state.ItemRevision {
			continue
		}
		if !o.acceptedItems[state.ItemID] && (state.State == "replan" || state.State == "take_over") {
			owner := "parent_agent"
			if state.State == "take_over" {
				owner = "user"
			}
			o.action(agentWorkRequiredAction{Kind: state.State, Owner: owner, ItemID: state.ItemID, SubmissionID: state.SubmissionID})
			o.mark(state.ItemID, "rework_required")
			if err := writeWorkReviewFact(h, "progress", state); err != nil {
				return o, err
			}
		}
	}
	for i := range o.Items {
		entry := &o.Items[i]
		if !entry.Required {
			continue
		}
		stages := o.stages[entry.ItemID]
		if len(stages) == 0 {
			o.action(agentWorkRequiredAction{Kind: "unknown", Owner: "user", ItemID: entry.ItemID, SubmissionID: entry.SubmissionID})
		}
		entry.Stage = workOverviewStage(o.stages[entry.ItemID])
		if entry.Stage == "done" || entry.Stage == "no_work" {
			o.mark(entry.ItemID, entry.Stage)
		}
	}
	latest, runtimeComplete := a.tryWorkOverviewLiveSnapshot(scope.chat)
	if !runtimeComplete || snapshot.Parent != latest.Parent || snapshot.Active != latest.Active {
		o.Complete = false // 运行时事实跨越了读取边界，不拼接成完整成功。
	}
	for chat := range o.runtimeChats {
		if snapshot.Live[chat] != latest.Live[chat] {
			o.Complete = false
		}
	}
	if !o.Complete {
		o.action(agentWorkRequiredAction{Kind: "unknown", Owner: "user"})
	}
	o.PrimaryStage = workOverviewStage(o.Counters)
	if !o.Complete && (o.PrimaryStage == "done" || o.PrimaryStage == "no_work") {
		o.PrimaryStage = "unknown"
	}
	if accepted == o.Counters["required_items"] && accepted > 0 && len(o.RequiredActions) == 0 && o.Complete && o.Counters["working"] == 0 && o.Counters["queued"] == 0 && o.Counters["waiting"] == 0 {
		if noWork == accepted {
			o.PrimaryStage = "no_work"
		} else {
			o.PrimaryStage = "done"
		}
	} else if o.PrimaryStage == "done" || o.PrimaryStage == "no_work" {
		// 接受是独立事实；一部分已接受不能掩盖其余必需项的未知/未结事项。
		o.PrimaryStage = "unknown"
	}
	o.Counters["required_actions"] = len(o.RequiredActions)
	if err := writeWorkReviewFact(h, "projection", o); err != nil {
		return o, err
	}
	o.FactsVersion = hex.EncodeToString(h.Sum(nil))
	body, err := json.Marshal(o)
	if err != nil {
		return o, err
	}
	if len(body) > workOverviewByteLimit {
		o.Complete = false
		o.action(agentWorkRequiredAction{Kind: "unknown", Owner: "user"})
		o.Counters["required_actions"] = len(o.RequiredActions)
		// 先缩减项目正文，再按既定阶段优先级保留有界待办；完整计数不缩减。
		slices.SortStableFunc(o.RequiredActions, func(a, b agentWorkRequiredAction) int {
			return workOverviewPriority(a.Kind) - workOverviewPriority(b.Kind)
		})
		for {
			bounded, err := json.Marshal(o)
			if err != nil {
				return o, err
			}
			if len(bounded) <= workOverviewByteLimit {
				break
			}
			if len(o.Items) > 0 {
				o.Items = o.Items[:len(o.Items)-1]
			} else {
				o.RequiredActions = o.RequiredActions[:len(o.RequiredActions)-1]
			}
		}
		if o.PrimaryStage == "done" || o.PrimaryStage == "no_work" {
			o.PrimaryStage = "unknown"
		}
		sum := sha256.Sum256(body)
		o.FactsVersion = hex.EncodeToString(sum[:])
	}
	return o, nil
}

func (a *App) projectWorkOverviewExecutions(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, spec agentWorkSpec, current map[string]agentWorkItem, replaced map[string]bool, snapshot workOverviewSnapshot, h hash.Hash, o *agentWorkOverview) error {
	rows, err := tx.QueryContext(ctx, `SELECT j.peer_id,j.task_id,j.turn_id,a.item_id,a.item_revision,a.conversation_id,j.last_status,j.query_issue,j.stop_state,COALESCE(t.state,''),COALESCE(json_extract(t.body,'$.pending_approval.review_state'),''),j.origin_turn,j.orphan_verified_at
	 FROM agent_delegation_executions j JOIN agent_work_assignments a ON a.user_id=j.user_id AND a.origin_chat=j.origin_chat AND a.server=j.peer_id AND a.task_id=j.task_id AND a.turn_id=j.turn_id
	 JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision
	 LEFT JOIN federation_agent_tasks t ON a.server='local' AND t.peer_id=a.server AND t.id=a.task_id AND t.subject=a.user_id AND t.origin_chat=a.origin_chat AND t.chat_id=a.conversation_id AND json_extract(t.body,'$.task_id')=a.task_id AND json_extract(t.body,'$.turn_id')=a.turn_id AND json_extract(t.body,'$.status')=t.state
	 WHERE j.user_id=?1 AND j.origin_chat=?2 AND i.work_id=?3
	 UNION ALL SELECT 'local','',p.turn_id,p.item_id,p.item_revision,p.origin_chat,COALESCE(t.status,''),'','','','',p.turn_id,0 FROM agent_work_parent_executions p
	 JOIN agent_work_items i ON i.item_id=p.item_id AND i.revision=p.item_revision LEFT JOIN agent_work_parent_terminals t ON t.origin_chat=p.origin_chat AND t.turn_id=p.turn_id
	 WHERE p.user_id=?1 AND p.origin_chat=?2 AND i.work_id=?3 ORDER BY 1,2,3,4 LIMIT 1025`, scope.identity.User.ID, scope.chat, spec.WorkID)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		count++
		var ref agentWorkExecutionRef
		var item string
		var revision int
		var status, queryIssue, stopState, taskState, approval, parentTurn string
		var orphanVerifiedAt int64
		if err := rows.Scan(&ref.Server, &ref.TaskID, &ref.TurnID, &item, &revision, &ref.Conversation, &status, &queryIssue, &stopState, &taskState, &approval, &parentTurn, &orphanVerifiedAt); err != nil {
			return err
		}
		if ref.TaskID == "" {
			ref.ItemID = item
		}
		if ref.Server == localAgentServer {
			o.runtimeChats[ref.Conversation] = true
		}
		// 核查时间用于审计；相同执行的再次读取不改变资格事实或事实版本。
		fact := []any{ref, item, revision, status, queryIssue, stopState, taskState, approval, parentTurn, orphanVerifiedAt > 0}
		if err := writeWorkReviewFact(h, "execution", fact); err != nil {
			return err
		}
		base := agentWorkRequiredAction{ItemID: item, Server: ref.Server, TaskID: ref.TaskID, TurnID: ref.TurnID, Owner: "user"}
		if stopState != "" && stopState != "confirmed" {
			base.Kind = "cleanup_unconfirmed"
			o.action(base)
		}
		if access, ok := ctx.Value(workRemoteAccessKey{}).(*workRemoteAccess); ok && access.ExecutionIssues[ref.key()] {
			queryIssue = "remote_query_unavailable"
		}
		if ref.TaskID != "" && parentTurn != snapshot.Active && orphanVerifiedAt == 0 && (delegationTaskPending(status) || status == "interrupted") {
			queryIssue = "original_parent_turn_inactive"
		}
		if ref.TaskID == "" && status == "" && (snapshot.Parent.Turn != ref.TurnID || snapshot.Parent.Status != string(chatmodel.StatusRunning)) {
			queryIssue = "parent_execution_unverified"
		}
		if ref.Server == localAgentServer && ref.TaskID != "" && (taskState == "" || delegationTaskTerminal(status) && status != taskState) {
			queryIssue = "execution_facts_conflict"
		}
		if queryIssue != "" {
			base.Kind = "unreachable"
			o.action(base)
			o.executionStatus[ref.key()] = "unknown"
		}
		active, exists := current[item]
		if !exists || !active.Required || active.ItemRevision != revision || replaced[ref.key()] {
			continue
		}
		if err := a.checkParentWorkTarget(ctx, tx, scope, ref); err != nil {
			if errors.Is(err, errAgentWorkAccess) || errors.Is(err, errAgentTaskMessageAccess) {
				base.Kind = "unreachable"
				o.action(base)
				continue
			}
			return err
		}
		if queryIssue != "" {
			continue // 最后可核实的 running 不能冒充当前健康执行。
		}
		waiting := false
		if ref.TaskID == "" {
			if observed := snapshot.Live[scope.chat]; observed.Turn == ref.TurnID {
				approval = observed.Approval
			}
			if status == "" && snapshot.Parent.Turn == ref.TurnID && snapshot.Parent.Status == string(chatmodel.StatusRunning) {
				status = "parent_execution_available"
			}
		} else if ref.Server == localAgentServer {
			status = taskState
			if observed := snapshot.Live[ref.Conversation]; observed.Turn == ref.TurnID {
				approval, waiting = observed.Approval, observed.Waiting
			}
		} else if tasks, ok := ctx.Value(workOverviewRemoteKey{}).(map[string]remoteAgentTask); ok {
			task := tasks[ref.key()]
			waiting = task.ExecutionWaiting
			if task.Approval != nil {
				approval = task.Approval.ReviewState
				if approval != "parent" {
					approval = "human"
				}
			}
		}
		o.executionStatus[ref.key()] = status
		if err := writeWorkReviewFact(h, "runtime_execution", []any{ref, status, approval, waiting}); err != nil {
			return err
		}
		base.Owner = "parent_agent"
		switch status {
		case "running", "parent_execution_available":
			if ref.TaskID == "" && o.boundedParents[ref.key()] {
				break
			}
			var declared bool
			if waiting {
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_reports r WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=? AND json_extract(body,'$.status')='waiting' AND NOT EXISTS(SELECT 1 FROM agent_work_reports n WHERE n.user_id=r.user_id AND n.origin_chat=r.origin_chat AND n.server=r.server AND n.task_id=r.task_id AND n.turn_id=r.turn_id AND n.sequence>r.sequence))`, scope.identity.User.ID, scope.chat, ref.Server, ref.TaskID, ref.TurnID).Scan(&declared); err != nil {
					return err
				}
			}
			if declared {
				o.mark(item, "waiting")
			} else {
				o.mark(item, "working")
			}
		case "queued":
			o.mark(item, "queued")
		case "awaiting_approval":
			if approval == "parent" {
				base.Kind = "parent_reviewing"
			} else {
				base.Kind = "awaiting_approval"
				base.Owner = "user"
			}
			o.action(base)
		case "failed":
			base.Kind = "failed"
			o.action(base)
		case "stopped", "interrupted":
			base.Kind = "stopped"
			o.action(base)
		case "completed":
		default:
			base.Kind = "unknown"
			base.Owner = "user"
			o.action(base)
		}
		if approval != "" && status != "awaiting_approval" {
			if approval == "parent" {
				base.Kind = "parent_reviewing"
				base.Owner = "parent_agent"
			} else {
				base.Kind = "awaiting_approval"
				base.Owner = "user"
			}
			o.action(base)
		}
	}
	if count > 1024 {
		o.Complete = false
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// 任何旧候选的未清理容器仍是工作级责任。
	checks, err := tx.QueryContext(ctx, `SELECT k.item_id,c.body FROM agent_work_host_checks c JOIN agent_work_candidates k ON k.candidate_id=c.candidate_id
	 WHERE c.user_id=? AND c.origin_chat=? AND json_extract(k.body,'$.work_id')=? AND json_extract(c.body,'$.command.cleanup_confirmed')=0 AND json_extract(c.body,'$.state') IN ('running','interrupted','cleanup_unconfirmed') LIMIT 1025`, scope.identity.User.ID, scope.chat, spec.WorkID)
	if err != nil {
		return err
	}
	defer checks.Close()
	count = 0
	for checks.Next() {
		count++
		var item string
		var body []byte
		if err := checks.Scan(&item, &body); err != nil {
			return err
		}
		o.action(agentWorkRequiredAction{Kind: "cleanup_unconfirmed", Owner: "user", ItemID: item})
		if err := writeWorkReviewFact(h, "check_cleanup", body); err != nil {
			return err
		}
	}
	if count > 1024 {
		o.Complete = false
	}
	return checks.Err()
}

func (a *App) projectWorkOverviewReports(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, item agentWorkItem, resolved, replaced map[string]bool, h hash.Hash, o *agentWorkOverview, stages map[string]int) error {
	rows, err := tx.QueryContext(ctx, `SELECT r.sequence,r.body,a.item_revision FROM agent_work_reports r JOIN agent_work_assignments a USING(user_id,origin_chat,server,task_id,turn_id)
	 WHERE r.user_id=?1 AND r.origin_chat=?2 AND a.item_id=?3 UNION ALL SELECT r.sequence,r.body,p.item_revision FROM agent_work_parent_reports r
	 JOIN agent_work_parent_executions p USING(user_id,origin_chat,turn_id,item_id) WHERE r.user_id=?1 AND r.origin_chat=?2 AND r.item_id=?3 ORDER BY 1 LIMIT 1025`, scope.identity.User.ID, scope.chat, item.ItemID)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	latest := map[string]agentWorkReport{}
	for rows.Next() {
		count++
		var sequence int64
		var revision int
		var body []byte
		var report agentWorkReport
		if err = rows.Scan(&sequence, &body, &revision); err == nil {
			err = json.Unmarshal(body, &report)
		}
		if err != nil {
			return err
		}
		if err := writeWorkReviewFact(h, "report", report); err != nil {
			return err
		}
		ref := agentWorkExecutionRef{Server: report.Server, TaskID: report.TaskID, TurnID: report.TurnID, ItemID: report.ItemID}
		if report.Status == "failed" || report.Status == "blocked" {
			if !resolved[report.ID] {
				o.action(agentWorkRequiredAction{Kind: report.Status, Owner: "parent_agent", ItemID: item.ItemID, Server: ref.Server, TaskID: ref.TaskID, TurnID: ref.TurnID})
			}
		}
		if revision == item.ItemRevision && !replaced[ref.key()] {
			latest[ref.key()] = report
		}
	}
	if count > 1024 {
		o.Complete = false
	}
	if err := rows.Err(); err != nil {
		return err
	}
	keys := make([]string, 0, len(latest))
	for key := range latest {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		report := latest[key]
		if (report.Status == "ready" || report.Status == "no_work") && (o.executionStatus[key] == "completed" || o.executionStatus[key] == "parent_execution_available") && stages["failed"] == 0 && stages["blocked"] == 0 && stages["stopped"] == 0 && stages["unreachable"] == 0 && stages["working"] == 0 && stages["awaiting_approval"] == 0 && stages["parent_reviewing"] == 0 && stages["done"] == 0 && stages["no_work"] == 0 && stages["awaiting_review"] == 0 {
			o.action(agentWorkRequiredAction{Kind: "awaiting_review", Owner: "parent_agent", ItemID: item.ItemID, Server: report.Server, TaskID: report.TaskID, TurnID: report.TurnID})
		}
	}
	return nil
}

func (a *App) projectWorkOverviewAttentions(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, item agentWorkItem, h hash.Hash, o *agentWorkOverview) error {
	rows, err := tx.QueryContext(ctx, `SELECT q.body FROM agent_attentions q JOIN agent_work_assignments a ON a.user_id=q.user_id AND a.origin_chat=q.origin_chat AND a.server=q.server AND a.task_id=q.task_id AND a.turn_id=q.turn_id
	 WHERE q.user_id=? AND q.origin_chat=? AND a.item_id=? AND a.item_revision=? ORDER BY q.id LIMIT 1025`, scope.identity.User.ID, scope.chat, item.ItemID, item.ItemRevision)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		count++
		var body []byte
		var question agentAttention
		if err = rows.Scan(&body); err == nil {
			err = json.Unmarshal(body, &question)
		}
		if err != nil {
			return err
		}
		ref := agentWorkExecutionRef{Server: question.Server, TaskID: question.TaskID, TurnID: question.TurnID}
		if o.replaced[ref.key()] {
			continue
		}
		if err := writeWorkReviewFact(h, "attention", question); err != nil {
			return err
		}
		base := agentWorkRequiredAction{ItemID: item.ItemID, Server: question.Server, TaskID: question.TaskID, TurnID: question.TurnID, AttentionID: question.ID, Owner: "user"}
		if question.Recipient == attentionParent {
			base.Owner = "parent_agent"
		}
		if question.State == attentionReady {
			base.Owner = "worker"
		}
		switch question.State {
		case attentionOpen, attentionReady:
			base.Kind = "awaiting_answer"
			o.action(base)
		case attentionReturn:
			base.Kind = "blocked"
			if question.Reason == "native_resume_unavailable" {
				base.Kind = "delivery_failed"
			}
			base.Owner = "user"
			o.action(base)
		}
	}
	if count > 1024 {
		o.Complete = false
	}
	return rows.Err()
}

func (a *App) parentWorkOverviewCapability(grant agentMCPGrant) codeModeCapability {
	return workCapability("overview", "read", "Read the current work overview, one work per page. Pass next as after. Display stages never authorize actions; complete=false explicitly means some accounting is omitted. Only this explicit read refreshes remote facts; it does not call a model, delegate, accept work or restore authority.", codeModeSchema(map[string]any{"after": workInteger(1, 1<<53-1)}), func(ctx context.Context, in struct {
		After int64 `json:"after"`
	}) (any, error) {
		if in.After < 0 {
			return nil, errAgentWorkAccess
		}
		value, err := a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
			if grant.mandate != nil {
				if in.After != 0 {
					return workOverviewSelection{}, nil
				}
				spec, err := readWorkSpec(ctx, tx, grant, grant.mandate.WorkID, grant.mandate.SpecRevision)
				return workOverviewSelection{Spec: spec}, err
			}
			return selectWorkOverview(ctx, tx, grant, in.After)
		})
		if err != nil {
			return nil, err
		}
		selection := value.(workOverviewSelection)
		page := agentWorkOverviewPage{Items: []agentWorkOverview{}, Next: selection.Next}
		if selection.Spec.WorkID == "" {
			return page, nil
		}
		ctx, err = a.prepareWorkOverview(ctx, grant, selection.Spec)
		if err != nil {
			return nil, err
		}
		live := a.workOverviewLiveSnapshot(grant.chat)
		return a.parentWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
			spec, err := readWorkSpec(ctx, tx, grant, selection.Spec.WorkID, 0)
			if err != nil {
				return nil, err
			}
			if spec.Revision != selection.Spec.Revision {
				return nil, errAgentWorkRevision
			}
			overview, err := a.projectWorkOverview(ctx, tx, grant, spec, live)
			if err != nil {
				return nil, err
			}
			page.Items = append(page.Items, overview)
			return page, nil
		})
	})
}
