package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	chatmodel "spool/internal/model"
)

const agentAttentionSchema = `
CREATE TABLE IF NOT EXISTS agent_attentions(
 id TEXT PRIMARY KEY, request_id TEXT NOT NULL,
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, server TEXT NOT NULL, task_id TEXT NOT NULL, turn_id TEXT NOT NULL,
 body TEXT NOT NULL,
 UNIQUE(user_id,origin_chat,server,task_id,turn_id,request_id),
 FOREIGN KEY(user_id,origin_chat,server,task_id,turn_id) REFERENCES agent_delegation_executions(user_id,origin_chat,peer_id,task_id,turn_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_attentions_parent ON agent_attentions(user_id,origin_chat,server,task_id,turn_id);
`

const (
	attentionParent = "parent_agent"
	attentionUser   = "user_required"
	attentionOpen   = "awaiting_answer"
	attentionReady  = "awaiting_worker"
	attentionAcked  = "processed"
	attentionReturn = "returned"
	attentionExpiry = "expired"
	attentionLimit  = 8
	// 释放原生响应后不保留 guest；这只是宿主等待桥的资源窗口，不是工作总期限。
	attentionIdleWindow = 30 * time.Minute
)

var (
	errAttentionAccess   = errors.New("Attention not found or not authorized for this execution")
	errAttentionConflict = errors.New("Attention changed or its execution is no longer active")
)

type agentAttentionAsk struct {
	RequestID string   `json:"request_id"`
	Question  string   `json:"question"`
	Recipient string   `json:"recipient"`
	Options   []string `json:"options,omitempty"`
	Wait      bool     `json:"wait"`
}

type agentAttention struct {
	ID                string                   `json:"attention_id"`
	Server            string                   `json:"server"`
	TaskID            string                   `json:"task_id"`
	TurnID            string                   `json:"turn_id"`
	ParentTurn        string                   `json:"origin_turn"`
	WorkID            string                   `json:"work_id,omitempty"`
	SpecRevision      int                      `json:"spec_revision,omitempty"`
	Item              *agentWorkAssignmentRef  `json:"item,omitempty"`
	Question          string                   `json:"question"`
	Recipient         string                   `json:"recipient"`
	AskedOf           string                   `json:"asked_of"`
	Options           []string                 `json:"options,omitempty"`
	Wait              bool                     `json:"wait"`
	State             string                   `json:"state"`
	Reason            string                   `json:"reason,omitempty"`
	CreatedAt         int64                    `json:"created_at"`
	ParentDeliveredAt int64                    `json:"parent_delivered_at,omitempty"`
	SystemResumes     int                      `json:"system_resumes,omitempty"`
	ReminderAt        int64                    `json:"reminder_at,omitempty"`
	Answer            *agentAttentionAnswer    `json:"answer,omitempty"`
	Decisions         []agentAttentionDecision `json:"decisions,omitempty"`
}

type agentAttentionDecision struct {
	Operation      string            `json:"operation"`
	Source         string            `json:"source"`
	UserID         string            `json:"user_id"`
	Backend        chatmodel.Backend `json:"agent,omitempty"`
	AnswerRevision int               `json:"answer_revision,omitempty"`
	CreatedAt      int64             `json:"created_at"`
}

type agentAttentionAnswer struct {
	Revision    int    `json:"revision"`
	By          string `json:"by"`
	Text        string `json:"text"`
	Option      int    `json:"option,omitempty"`
	CreatedAt   int64  `json:"created_at"`
	DeliveredAt int64  `json:"delivered_at,omitempty"`
	ReadAt      int64  `json:"read_at,omitempty"`
	ProcessedAt int64  `json:"processed_at,omitempty"`
}

type agentAttentionTarget struct {
	ID     string `json:"attention_id"`
	TaskID string `json:"task_id"`
	TurnID string `json:"turn_id"`
}

func (in agentAttentionTarget) valid() bool {
	return chatmodel.ValidID(in.ID) && chatmodel.ValidID(in.TaskID) && chatmodel.ValidID(in.TurnID)
}

type agentAttentionRespond struct {
	agentAttentionTarget
	Server         string `json:"server,omitempty"`
	AnswerRevision int    `json:"answer_revision,omitempty"`
	Option         int    `json:"option,omitempty"`
	Text           string `json:"text,omitempty"`
	Escalate       bool   `json:"escalate,omitempty"`
	Return         bool   `json:"return,omitempty"`
}

type agentAttentionListInput struct {
	Server string `json:"server"`
	TaskID string `json:"task_id"`
	TurnID string `json:"turn_id"`
	Before string `json:"before,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// 复用 Calls 的本机执行账本和授权投影，不向远端发送新字段，也不登记交付收据。
func (a *App) listAgentAttentions(ctx context.Context, grant agentMCPGrant, in agentAttentionListInput) (any, error) {
	if grant.messageTask != nil || (in.Server != localAgentServer && !chatmodel.ValidID(in.Server)) ||
		!chatmodel.ValidID(in.TaskID) || !chatmodel.ValidID(in.TurnID) ||
		in.Before != "" && !chatmodel.ValidID(in.Before) || in.Limit < 0 || in.Limit > attentionLimit {
		return nil, errAttentionAccess
	}
	body, err := a.remoteAgentAuthorized(ctx, grant.identity, grant.chat, grant.turn,
		remoteAgentOperation{federationAgentPayload: federationAgentPayload{Operation: "calls"}},
		func(operation string) error { return a.authorizeFederationCodeMode(grant, operation) })
	if err != nil {
		return nil, err
	}
	var calls []remoteAgentCall
	if err := json.Unmarshal(body, &calls); err != nil {
		return nil, err
	}
	for _, call := range calls {
		if call.Server != in.Server || call.Task.ID != in.TaskID || call.Task.TurnID != in.TurnID || call.HistoryOnly {
			continue
		}
		limit := in.Limit
		if limit == 0 {
			limit = attentionLimit
		}
		return federationCodeModePageWithin(call.Attentions, federationAgentPayload{Before: in.Before, Limit: limit},
			func(item agentAttention) string { return item.ID }, nil, 32<<10)
	}
	return nil, errAttentionAccess
}

type agentAttentionWaitInput struct {
	agentAttentionTarget
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

type agentAttentionAckInput struct {
	agentAttentionTarget
	AnswerRevision int  `json:"answer_revision"`
	Return         bool `json:"return,omitempty"`
}

func validAttentionText(text string, maxBytes int) bool {
	return strings.TrimSpace(text) != "" && len(text) <= maxBytes && utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}

func (in agentAttentionAsk) valid() bool {
	if !chatmodel.ValidID(in.RequestID) || !validAttentionText(in.Question, 1024) || len(in.Options) > 4 ||
		(in.Recipient != attentionParent && in.Recipient != attentionUser) || in.Recipient == attentionParent && len(in.Options) < 2 {
		return false
	}
	for i, option := range in.Options {
		if !validAttentionText(option, 160) || strings.TrimSpace(option) != option || slices.Contains(in.Options[:i], option) {
			return false
		}
	}
	return true
}

func scanAgentAttention(row interface{ Scan(...any) error }) (agentAttention, error) {
	var item agentAttention
	var body string
	if err := row.Scan(&body); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = errAttentionAccess
		}
		return item, err
	}
	err := json.Unmarshal([]byte(body), &item)
	return item, err
}

func readAgentAttention(ctx context.Context, tx *sql.Tx, user, parent string, in agentAttentionTarget) (agentAttention, error) {
	return scanAgentAttention(tx.QueryRowContext(ctx, `SELECT body FROM agent_attentions WHERE user_id=? AND origin_chat=? AND server='local' AND task_id=? AND turn_id=? AND id=?`,
		user, parent, in.TaskID, in.TurnID, in.ID))
}

func updateAgentAttention(ctx context.Context, tx *sql.Tx, item agentAttention) error {
	body, err := json.Marshal(item)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE agent_attentions SET body=? WHERE id=?`, string(body), item.ID)
	return err
}

func attentionRows(rows *sql.Rows) ([]agentAttention, error) {
	defer rows.Close()
	items := []agentAttention{}
	for rows.Next() {
		item, err := scanAgentAttention(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (a *App) attentionChanged() {
	a.attentionChanges.publish(changeNavigation)
	a.store.changes.publish(changeNavigation)
}

// 只有精确执行和仍有效的父应用回合可以消费问题；重启不会重建 grant。
func (a *App) checkAttentionChildTx(ctx context.Context, tx *sql.Tx, grant agentMCPGrant) (string, error) {
	if grant.messageTask == nil || grant.messageTask.peer != localAgentServer {
		return "", errAttentionAccess
	}
	if err := a.checkChildAgentMessageScope(ctx, tx, grant); err != nil {
		return "", err
	}
	scope := grant.messageTask
	var parentTurn, stop string
	if err := tx.QueryRowContext(ctx, `SELECT origin_turn,stop_state FROM agent_delegation_executions WHERE user_id=? AND origin_chat=? AND peer_id='local' AND task_id=? AND turn_id=?`,
		scope.user, scope.parent, scope.task, grant.turn).Scan(&parentTurn, &stop); err != nil {
		return "", errAttentionAccess
	}
	current, ok := a.store.runtimeTurn(scope.parent)
	if !ok || current.ID != parentTurn || current.UserID != scope.user || current.Status != chatmodel.StatusRunning || stop != "" {
		return "", errAttentionConflict
	}
	return parentTurn, nil
}

func (a *App) attentionChildOperation(ctx context.Context, grant agentMCPGrant, in agentAttentionTarget, write bool, call func(*sql.Tx, agentAttention) (any, error)) (any, error) {
	if grant.messageTask == nil || !in.valid() || in.TaskID != grant.messageTask.task || in.TurnID != grant.turn {
		return nil, errAttentionAccess
	}
	return a.childWorkOperation(ctx, grant, write, func(tx *sql.Tx) (any, error) {
		parentTurn, err := a.checkAttentionChildTx(ctx, tx, grant)
		if err != nil {
			return nil, err
		}
		item, err := readAgentAttention(ctx, tx, grant.identity.User.ID, grant.messageTask.parent, in)
		if err != nil {
			return nil, err
		}
		if item.ParentTurn != parentTurn {
			return nil, errAttentionConflict
		}
		return call(tx, item)
	})
}

func (a *App) askAgentAttention(ctx context.Context, grant agentMCPGrant, in agentAttentionAsk) (any, error) {
	releaseInput := a.attentionInputLocks.lock(grant.chat + "\n" + grant.turn)
	defer releaseInput()
	if err := a.checkNativeAttentionInput(grant); err != nil {
		return nil, err
	}
	if grant.messageTask != nil && grant.messageTask.peer != localAgentServer {
		return a.remoteAttentionValue(ctx, grant, remoteAttentionRequest{Operation: "ask", Ask: &in}, 0)
	}
	if !in.valid() {
		return nil, errors.New("Invalid question; parent_agent requires 2–4 distinct predefined choices")
	}
	created := false
	value, err := a.childWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		parentTurn, err := a.checkAttentionChildTx(ctx, tx, grant)
		if err != nil {
			return nil, err
		}
		scope := grant.messageTask
		prior, err := scanAgentAttention(tx.QueryRowContext(ctx, `SELECT body FROM agent_attentions WHERE user_id=? AND origin_chat=? AND server='local' AND task_id=? AND turn_id=? AND request_id=?`,
			scope.user, scope.parent, scope.task, grant.turn, in.RequestID))
		if err == nil {
			if prior.Question != in.Question || prior.AskedOf != in.Recipient || prior.Wait != in.Wait || !slices.Equal(prior.Options, in.Options) {
				return nil, errAttentionConflict
			}
			return prior, nil
		}
		if !errors.Is(err, errAttentionAccess) {
			return nil, err
		}
		rows, err := tx.QueryContext(ctx, `SELECT body FROM agent_attentions WHERE user_id=? AND origin_chat=? AND server='local' AND task_id=? AND turn_id=?`, scope.user, scope.parent, scope.task, grant.turn)
		if err != nil {
			return nil, err
		}
		items, err := attentionRows(rows)
		if err != nil {
			return nil, err
		}
		if len(items) >= attentionLimit {
			return nil, errors.New("This execution reached its question limit")
		}
		for _, other := range items {
			if in.Wait && other.Wait && (other.State == attentionOpen || other.State == attentionReady) {
				return nil, errors.New("Resolve the current waiting question first")
			}
		}
		item := agentAttention{ID: chatmodel.NewID(), Server: scope.peer, TaskID: scope.task, TurnID: grant.turn, ParentTurn: parentTurn,
			Question: in.Question, Recipient: in.Recipient, AskedOf: in.Recipient, Options: slices.Clone(in.Options), Wait: in.Wait, State: attentionOpen, CreatedAt: time.Now().UnixMilli()}
		if scope.structuredWork {
			work, _, err := assignedWorkItem(ctx, tx, grant)
			if err != nil {
				return nil, err
			}
			item.WorkID, item.SpecRevision, item.Item = work.WorkID, work.SpecRevision, &work.agentWorkAssignmentRef
		}
		body, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_attentions(id,request_id,user_id,origin_chat,server,task_id,turn_id,body) VALUES(?,?,?,?,?,?,?,?)`,
			item.ID, in.RequestID, scope.user, scope.parent, scope.peer, scope.task, grant.turn, string(body))
		created = err == nil
		return item, err
	})
	if err == nil && created {
		a.attentionChanged()
	}
	return value, err
}

func (a *App) waitAgentAttention(ctx context.Context, grant agentMCPGrant, in agentAttentionWaitInput) (any, error) {
	if in.TimeoutSeconds < 0 || in.TimeoutSeconds > 30 {
		return nil, errAttentionAccess
	}
	if in.TimeoutSeconds == 0 {
		in.TimeoutSeconds = 20
	}
	if grant.messageTask != nil && grant.messageTask.peer != localAgentServer {
		return a.remoteAttentionValue(ctx, grant, remoteAttentionRequest{Operation: "wait", Target: &in.agentAttentionTarget}, min(20, in.TimeoutSeconds))
	}
	sub := a.store.changes.subscribe()
	defer sub.close()
	deadline := time.NewTimer(time.Duration(in.TimeoutSeconds) * time.Second)
	defer deadline.Stop()
	check := time.NewTicker(time.Second)
	defer check.Stop()
	for {
		value, err := a.attentionChildOperation(ctx, grant, in.agentAttentionTarget, false, func(_ *sql.Tx, item agentAttention) (any, error) { return item, nil })
		if err != nil {
			return nil, err
		}
		item := value.(agentAttention)
		if item.State != attentionOpen {
			return item, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-grant.ctx.Done():
			return nil, grant.ctx.Err()
		case <-deadline.C:
			return item, nil
		case <-check.C:
		case <-sub.wake:
			sub.take()
		}
	}
}

func (a *App) ackAgentAttention(ctx context.Context, grant agentMCPGrant, in agentAttentionAckInput) (any, error) {
	if in.AnswerRevision < 1 {
		return nil, errAttentionAccess
	}
	if grant.messageTask != nil && grant.messageTask.peer != localAgentServer {
		current, err := a.agentMCP.currentGrant(grant)
		if err != nil {
			return nil, err
		}
		return a.remoteAttentionValue(ctx, grant, remoteAttentionRequest{Operation: "ack", Ack: &in, Delivered: current.attentionResume, Resumed: current.attentionResume != nil}, 0)
	}
	changed := false
	value, err := a.attentionChildOperation(ctx, grant, in.agentAttentionTarget, true, func(tx *sql.Tx, item agentAttention) (any, error) {
		current, err := a.agentMCP.currentGrant(grant)
		if err != nil {
			return nil, err
		}
		changed, err = applyAttentionAck(&item, in, current.attentionResume)
		if err != nil {
			return nil, err
		}
		if changed {
			err = updateAgentAttention(ctx, tx, item)
		}
		return item, err
	})
	if err == nil && changed {
		a.attentionChanged()
	}
	return value, err
}

// 人工可从另一设备、同账号的新登录回答；目标 Worker 的原 grant 仍须有效。
func (a *App) attentionWorkerGrant(child, turn string) (agentMCPGrant, error) {
	a.agentMCP.mu.Lock()
	defer a.agentMCP.mu.Unlock()
	for _, grant := range a.agentMCP.grants {
		if grant.chat == child && grant.turn == turn && grant.messageTask != nil {
			return a.agentMCP.currentGrantLocked(*grant)
		}
	}
	return agentMCPGrant{}, errAttentionConflict
}

// 把答复写入与两个相关运行 grant 的撤销串行化，避免仅检查后到期并提交。
func (a *App) commitAttentionResponse(ctx context.Context, tx *sql.Tx, worker agentMCPGrant, parent *agentMCPGrant) error {
	runtime := &a.agentMCP
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := runtime.currentGrantLocked(worker); err != nil {
		return err
	}
	if parent != nil {
		current, err := runtime.currentGrantLocked(*parent)
		if err != nil {
			return err
		}
		if parent.writeEpoch != current.writeEpoch || current.plan || current.messageTask != nil {
			return errAgentMCPWriteRestricted
		}
	}
	return tx.Commit()
}

func (a *App) respondAgentAttention(ctx context.Context, identity authIdentity, parent string, grant *agentMCPGrant, in agentAttentionRespond) (any, error) {
	if in.Server != "" && in.Server != localAgentServer && !chatmodel.ValidID(in.Server) {
		return nil, errAttentionAccess
	}
	if !in.valid() || in.Option < 0 || in.AnswerRevision < 0 || !in.Return && in.AnswerRevision != 0 ||
		(in.Text != "" && !validAttentionText(in.Text, 1024)) || in.Option > 0 && in.Text != "" ||
		(in.Escalate || in.Return) && (in.Option != 0 || in.Text != "") || in.Escalate && in.Return || grant != nil && in.Text != "" || grant == nil && in.Escalate {
		return nil, errAttentionAccess
	}
	if in.Server != "" && in.Server != localAgentServer {
		return a.respondRemoteAttention(ctx, identity, parent, grant, in)
	}
	var child string
	if err := a.store.db.QueryRowContext(ctx, `SELECT chat_id FROM federation_agent_tasks WHERE id=? AND peer_id='local' AND subject=? AND origin_chat=?`, in.TaskID, identity.User.ID, parent).Scan(&child); err != nil {
		return nil, errAttentionAccess
	}
	worker, err := a.attentionWorkerGrant(child, in.TurnID)
	if err != nil {
		return nil, err
	}
	if worker.identity.User.ID != identity.User.ID || worker.messageTask.parent != parent || worker.messageTask.task != in.TaskID {
		return nil, errAttentionAccess
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	parentTurn, err := a.checkAttentionChildTx(ctx, tx, worker)
	if err != nil {
		return nil, err
	}
	if grant != nil {
		if grant.messageTask != nil || grant.chat != parent || grant.turn != parentTurn || grant.identity.User.ID != identity.User.ID {
			return nil, errAttentionAccess
		}
		if err := a.checkDelegationParentTx(ctx, tx, *grant); err != nil {
			return nil, err
		}
	} else if err := a.store.checkAgentTaskMessageChildSource(ctx, tx, agentTaskMessageScope{peer: localAgentServer, parent: parent, user: identity.User.ID, sourceTokenHash: identity.TokenHash}); err != nil {
		return nil, err
	}
	item, err := readAgentAttention(ctx, tx, identity.User.ID, parent, in.agentAttentionTarget)
	if err != nil {
		return nil, err
	}
	if item.ParentTurn != parentTurn {
		return nil, errAttentionConflict
	}
	changed, err := applyAttentionResponse(&item, in, grant != nil)
	if err != nil {
		return nil, err
	}
	if changed {
		if err := recordAttentionDecision(ctx, tx, &item, in, identity, grant); err != nil {
			return nil, err
		}
		if err := updateAgentAttention(ctx, tx, item); err != nil {
			return nil, err
		}
	}
	if err := a.commitAttentionResponse(ctx, tx, worker, grant); err != nil {
		return nil, err
	}
	if changed {
		a.attentionChanged()
	}
	return item, nil
}

func attentionCapability[T any](name, access, summary string, schema map[string]any, grant agentMCPGrant, call func(context.Context, agentMCPGrant, T) (any, error)) codeModeCapability {
	return codeModeCapability{ID: "attention." + name, Menu: "Attention / 问题", Access: access, Summary: summary,
		InputSchema: schema, Signature: codeModeObjectSignature(schema), Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
			var in T
			if err := decodeCodeModeArgs(raw, &in); err != nil {
				return nil, err
			}
			return call(ctx, grant, in)
		}}
}

func (a *App) projectAgentAttentions(ctx context.Context, user, origin string, calls *[]remoteAgentCall) error {
	if calls == nil {
		return nil
	}
	// calls 查询已按本机任务账本保留所有活跃执行，不受二十条近期终态窗口限制。
	// 不再额外追加失活的旧问题，避免重启后历史待处理 JSON 无限扩大结果集。
	for i := range *calls {
		call := &(*calls)[i]
		if call.Task.ID == "" || call.Task.TurnID == "" || call.HistoryOnly {
			continue
		}
		rows, err := a.store.db.QueryContext(ctx, `SELECT body FROM agent_attentions WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=? ORDER BY rowid`, user, origin, call.Server, call.Task.ID, call.Task.TurnID)
		if err != nil {
			return err
		}
		items, err := attentionRows(rows)
		if err != nil {
			return err
		}
		for j := range items {
			// 重启、换执行或父回合结束时只展示事实，不恢复等待桥。
			if items[j].State == attentionOpen || items[j].State == attentionReady {
				parentTurn, ok := a.store.runtimeTurn(origin)
				childTurn, childOK := a.store.runtimeTurn(call.Task.Conversation)
				childInactive := !childOK || childTurn.ID != items[j].TurnID || childTurn.Status != chatmodel.StatusRunning
				if call.Server != localAgentServer {
					// 查询失败只表示未知；仍由答复时的签名精确查询把关，不能伪造过期事实。
					childInactive = !call.Task.AttentionBridge || !delegationTaskPending(call.Task.Status)
				}
				if !ok || parentTurn.ID != items[j].ParentTurn || parentTurn.Status != chatmodel.StatusRunning || childInactive {
					items[j].State, items[j].Reason = attentionExpiry, "execution_inactive"
				}
			}
		}
		call.Attentions = items
	}
	return nil
}

func (a *App) expireAgentAttentions(user, parent, task, turn string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT body FROM agent_attentions WHERE user_id=? AND origin_chat=? AND server='local' AND task_id=? AND turn_id=?`, user, parent, task, turn)
	if err != nil {
		return err
	}
	items, err := attentionRows(rows)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.State == attentionOpen || item.State == attentionReady {
			item.State, item.Reason = attentionExpiry, "execution_inactive"
			if err := updateAgentAttention(ctx, tx, item); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	a.attentionChanged()
	return nil
}
