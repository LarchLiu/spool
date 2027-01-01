package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	chatmodel "spool/internal/model"
)

const federationAttentionCapability = "attention-capability-v1"
const federationAttentionOperation = "attention-worker-v1"

// 专用 wire 不由普通留言推断；只在双方显式协商后发送。
type remoteAttentionRequest struct {
	Operation string                  `json:"operation"`
	Ask       *agentAttentionAsk      `json:"ask,omitempty"`
	Target    *agentAttentionTarget   `json:"target,omitempty"`
	Ack       *agentAttentionAckInput `json:"ack,omitempty"`
	Delivered *agentAttention         `json:"delivered,omitempty"`
	Batch     []agentAttention        `json:"batch,omitempty"`
	Resumed   bool                    `json:"resumed,omitempty"`
	Release   bool                    `json:"release,omitempty"`
}

type remoteAttentionNext struct {
	Item    *agentAttention `json:"item,omitempty"`
	Waiting bool            `json:"waiting"`
}

// 父宿主每个执行至多允许一个正在等待的问题。未收到签名回执的 ask 也可能已落库，
// 不能因之后另一个请求被拒绝或旧问题被 ack 而放弃查询。
type remoteAttentionWait struct {
	id               string
	requestID        string // 已确认的 ask 即使重试丢回执也不可能另开问题。
	uncertain        bool
	uncertainRequest string // 多个不同请求的回执丢失时为空，只能以父宿主的当前事实消歧。
}

func (a *App) updateRemoteAttentionWait(grant agentMCPGrant, update func(*remoteAttentionWait)) {
	a.agentMCP.mu.Lock()
	defer a.agentMCP.mu.Unlock()
	current := a.agentMCP.grants[tokenHash(grant.token)]
	if current != nil && current.ctx == grant.ctx && current.turn == grant.turn && current.messageTask == grant.messageTask {
		update(&current.attentionWait)
	}
}

func (a *App) observeRemoteAttention(grant agentMCPGrant, ask *agentAttentionAsk, item agentAttention) {
	if !item.Wait {
		return
	}
	a.updateRemoteAttentionWait(grant, func(wait *remoteAttentionWait) {
		switch item.State {
		case attentionOpen, attentionReady:
			if wait.id != item.ID {
				wait.requestID = ""
			}
			if ask != nil {
				wait.requestID = ask.RequestID
			}
			wait.id, wait.uncertain, wait.uncertainRequest = item.ID, false, ""
		case attentionAcked, attentionReturn, attentionExpiry:
			if wait.id == item.ID {
				wait.id = ""
			}
			if ask != nil && wait.uncertainRequest == ask.RequestID {
				wait.uncertain, wait.uncertainRequest = false, ""
			}
		}
	})
}

func (in remoteAttentionRequest) valid() bool {
	if in.Batch != nil {
		return in.Operation == "delivered-batch" && len(in.Batch) >= 2 && len(in.Batch) <= attentionLimit &&
			in.Target == nil && in.Ask == nil && in.Ack == nil && in.Delivered == nil && !in.Resumed && !in.Release
	}
	switch in.Operation {
	case "ask":
		return in.Ask != nil && in.Ask.valid() && in.Target == nil && in.Ack == nil && in.Delivered == nil && !in.Resumed && !in.Release
	case "wait":
		return in.Target != nil && in.Target.valid() && in.Ask == nil && in.Ack == nil && in.Delivered == nil && !in.Resumed && !in.Release
	case "ack":
		return in.Ack != nil && in.Ack.valid() && in.Ack.AnswerRevision > 0 && in.Target == nil && in.Ask == nil && !in.Release && in.Resumed == (in.Delivered != nil)
	case "delivered":
		return in.Delivered != nil && in.Target == nil && in.Ask == nil && in.Ack == nil && !in.Release
	case "native-input":
		return in.Target == nil && in.Ask == nil && in.Ack == nil && in.Delivered == nil && !in.Resumed && !in.Release
	case "next":
		return in.Target == nil && in.Ask == nil && in.Ack == nil && in.Delivered == nil && !in.Resumed
	case "release":
		return in.Target != nil && in.Target.valid() && in.Ask == nil && in.Ack == nil && in.Delivered == nil && !in.Resumed && !in.Release
	}
	return false
}

func (a *App) negotiateAttention(ctx context.Context, identity authIdentity, peer FederationPeer, authorize func() error) (bool, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ticket, err := a.federationIssueForSource(ctx, identity, peer.ID)
	if err != nil {
		return false, err
	}
	request := federationAgentPayload{Operation: federationAttentionCapability}
	answer, err := a.federationSendAuthorized(probeCtx, peer, federationMessage{Action: federationAgentAction, Value: ticket, Agent: &request}, authorize)
	if err != nil {
		return false, err
	}
	if answer.Agent == nil {
		return false, errFederationDenied
	}
	if answer.Agent.Error == federationUnknownOperation && len(answer.Agent.Result) == 0 {
		return false, nil
	}
	if answer.Agent.Error != "" || string(answer.Agent.Result) != "true" {
		return false, errFederationDenied
	}
	return true, nil
}

// 主宿主必须仍持有原登录和原父回合的 grant，不能从持久记录重建它。
func (a *App) attentionParentGrant(m agentCollaborationMember, share string) (agentMCPGrant, error) {
	a.agentMCP.mu.Lock()
	defer a.agentMCP.mu.Unlock()
	for _, grant := range a.agentMCP.grants {
		if grant.chat != m.parent || grant.turn != m.turn || grant.identity.User.ID != m.user || grant.messageTask != nil {
			continue
		}
		if share == "" {
			if grant.identity.TokenHash != m.login {
				continue
			}
		} else if _, bound := grant.attentionShares[share]; !bound {
			continue
		}
		return a.agentMCP.currentGrantLocked(*grant)
	}
	return agentMCPGrant{}, errAttentionAccess
}

func (a *App) checkRemoteAttentionTx(ctx context.Context, tx *sql.Tx, server, parent, parentTurn, task, turn, sourceRef string) (agentCollaborationMember, agentMCPGrant, error) {
	var m agentCollaborationMember
	var share string
	// 结构化分享不加入 sibling collaboration。只复用其已冻结的精确执行
	// 和来源代际；原登录来自确认分享时绑定的运行时 grant，不由记录重建。
	err := tx.QueryRowContext(ctx, `SELECT user_id,share_id,peer_generation FROM agent_work_remote_shares
		WHERE server=? AND origin_chat=? AND origin_turn=? AND task_id=? AND turn_id=?`,
		server, parent, parentTurn, task, turn).Scan(&m.user, &share, &m.generation)
	if errors.Is(err, sql.ErrNoRows) {
		err = m.scan(tx.QueryRowContext(ctx, `SELECT `+agentCollaborationMemberColumns+` FROM federation_agent_collaborators WHERE server_id=? AND origin_chat=? AND origin_turn=? AND task_id=? AND detached=0`, server, parent, parentTurn, task))
	} else if err == nil {
		m.Server, m.TaskID, m.parent, m.turn = server, task, parent, parentTurn
	}
	if errors.Is(err, sql.ErrNoRows) {
		return m, agentMCPGrant{}, errAgentCollaborationNotReady
	}
	if err != nil {
		return m, agentMCPGrant{}, err
	}
	grant, err := a.attentionParentGrant(m, share)
	if err != nil {
		return m, grant, err
	}
	if share != "" {
		m.login = grant.identity.TokenHash
	}
	if err = checkAgentCollaborationPeer(ctx, tx, m, sourceRef); err != nil {
		return m, grant, err
	}
	if err = a.checkAgentCollaborationSource(ctx, tx, m.parent, m.user, m.login); err != nil {
		return m, grant, err
	}
	var active bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_delegation_executions e JOIN federation_agent_calls c
		ON c.user_id=e.user_id AND c.origin_chat=e.origin_chat AND c.peer_id=e.peer_id
		WHERE e.user_id=? AND e.origin_chat=? AND e.origin_turn=? AND e.peer_id=? AND e.task_id=? AND e.turn_id=?
		AND e.stop_state='' AND e.last_status IN ('running','awaiting_approval')
		AND json_extract(c.body,'$.task.task_id')=e.task_id AND json_extract(c.body,'$.task.turn_id')=e.turn_id
		AND json_extract(c.body,'$.task.attention_bridge')=1)`, m.user, parent, parentTurn, server, task, turn).Scan(&active)
	if err != nil || !active {
		return m, agentMCPGrant{}, errAttentionConflict
	}
	err = a.checkDelegationParentTx(ctx, tx, grant)
	return m, grant, err
}

func readAgentAttentionOnServer(ctx context.Context, tx *sql.Tx, user, parent, server string, in agentAttentionTarget) (agentAttention, error) {
	return scanAgentAttention(tx.QueryRowContext(ctx, `SELECT body FROM agent_attentions WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=? AND id=?`, user, parent, server, in.TaskID, in.TurnID, in.ID))
}

func createAgentAttention(ctx context.Context, tx *sql.Tx, user, parent string, item agentAttention, in agentAttentionAsk) (agentAttention, bool, error) {
	prior, err := scanAgentAttention(tx.QueryRowContext(ctx, `SELECT body FROM agent_attentions WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=? AND request_id=?`, user, parent, item.Server, item.TaskID, item.TurnID, in.RequestID))
	if err == nil {
		if prior.Question != in.Question || prior.AskedOf != in.Recipient || prior.Wait != in.Wait || !slices.Equal(prior.Options, in.Options) {
			return prior, false, errAttentionConflict
		}
		return prior, false, nil
	}
	if !errors.Is(err, errAttentionAccess) {
		return item, false, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT body FROM agent_attentions WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=?`, user, parent, item.Server, item.TaskID, item.TurnID)
	if err != nil {
		return item, false, err
	}
	items, err := attentionRows(rows)
	if err != nil {
		return item, false, err
	}
	if len(items) >= attentionLimit {
		return item, false, errors.New("This execution reached its question limit")
	}
	for _, other := range items {
		if in.Wait && other.Wait && (other.State == attentionOpen || other.State == attentionReady) {
			return item, false, errors.New("Resolve the current waiting question first")
		}
	}
	item.ID, item.Question, item.Recipient, item.AskedOf = chatmodel.NewID(), in.Question, in.Recipient, in.Recipient
	item.Options, item.Wait, item.State, item.CreatedAt = slices.Clone(in.Options), in.Wait, attentionOpen, time.Now().UnixMilli()
	body, err := json.Marshal(item)
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_attentions(id,request_id,user_id,origin_chat,server,task_id,turn_id,body) VALUES(?,?,?,?,?,?,?,?)`, item.ID, in.RequestID, user, parent, item.Server, item.TaskID, item.TurnID, string(body))
	}
	return item, err == nil, err
}

// 网络等待时不持有 SQLite 事务；唤醒只是要求重读和重新授权。
func (a *App) receiveRemoteAttention(ctx context.Context, peer FederationPeer, sourceRef, nonce string, request federationAgentPayload) (any, error) {
	if nonce == "" || request.Attention == nil || !request.Attention.valid() || !chatmodel.ValidID(request.TaskID) || !chatmodel.ValidID(request.TurnID) || !chatmodel.ValidID(request.OriginTurn) || !chatmodel.ValidID(request.OriginChat) || request.Wait < 0 || request.Wait > 20 || request.AttentionBridge || request.Recipient != nil {
		return nil, errAttentionAccess
	}
	in := *request.Attention
	sub := a.attentionChanges.subscribe()
	defer sub.close()
	deadline := time.NewTimer(time.Duration(request.Wait) * time.Second)
	defer deadline.Stop()
	check := time.NewTicker(time.Second)
	defer check.Stop()
	for {
		tx, err := a.store.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		value, changed, waiting, grant, err := a.remoteAttentionStep(ctx, tx, peer, sourceRef, request)
		if err == nil {
			err = a.finishTaskMessageTransaction(ctx, tx, &grant, false)
		}
		tx.Rollback()
		if err != nil {
			return nil, err
		}
		if changed {
			a.attentionChanged()
		}
		if !waiting || request.Wait == 0 || in.Release {
			return value, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-grant.ctx.Done():
			return nil, grant.ctx.Err()
		case <-deadline.C:
			// 到期仍重新授权，不能返回等待前的旧快照。
			request.Wait = 0
		case <-check.C:
		case <-sub.wake:
			sub.take()
		}
	}
}

func (a *App) remoteAttentionStep(ctx context.Context, tx *sql.Tx, peer FederationPeer, sourceRef string, request federationAgentPayload) (any, bool, bool, agentMCPGrant, error) {
	m, parent, err := a.checkRemoteAttentionTx(ctx, tx, peer.ID, request.OriginChat, request.OriginTurn, request.TaskID, request.TurnID, sourceRef)
	if err != nil {
		return nil, false, false, parent, err
	}
	if peer.generation != m.generation {
		return nil, false, false, parent, errAttentionAccess
	}
	in := *request.Attention
	if in.Operation == "native-input" {
		allowed, err := attentionNativeInputAllowed(ctx, tx, m.user, m.parent, m.Server, m.TaskID, request.TurnID)
		return allowed, false, false, parent, err
	}
	if in.Operation == "ask" {
		item, changed, err := createAgentAttention(ctx, tx, m.user, m.parent, agentAttention{Server: m.Server, TaskID: m.TaskID, TurnID: request.TurnID, ParentTurn: m.turn}, *in.Ask)
		return item, changed, false, parent, err
	}
	if in.Operation == "next" {
		rows, err := tx.QueryContext(ctx, `SELECT body FROM agent_attentions WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=? ORDER BY rowid`, m.user, m.parent, m.Server, m.TaskID, request.TurnID)
		if err != nil {
			return nil, false, false, parent, err
		}
		items, err := attentionRows(rows)
		result, changed := remoteAttentionNext{}, false
		for _, item := range items {
			if !item.Wait || item.State != attentionOpen && item.State != attentionReady {
				continue
			}
			switch {
			case in.Release:
				item.State, item.Reason = attentionReturn, "waiting_window_released"
			case item.State == attentionOpen:
				result.Waiting = true
				continue
			case item.Answer == nil:
				return nil, false, false, parent, errAttentionConflict
			case item.Answer.DeliveredAt == 0 || item.ReminderAt == 0:
				result.Item = &item
				return result, changed, false, parent, err
			default:
				item.State, item.Reason = attentionReturn, "answer_unacknowledged"
			}
			if err = updateAgentAttention(ctx, tx, item); err != nil {
				return nil, false, false, parent, err
			}
			changed = true
		}
		return result, changed, result.Waiting, parent, err
	}
	if in.Operation == "delivered-batch" {
		items, changed, err := deliverAttentionAnswersTx(ctx, tx, m.user, m.parent, m.turn, m.Server, m.TaskID, request.TurnID, in.Batch, false)
		// 收据只回传执行、状态和确切答复；八份转义后的问题原文可能超出签名响应上限。
		for i := range items {
			items[i].Question, items[i].Options, items[i].Decisions = "", nil, nil
		}
		return items, changed, false, parent, err
	}
	var target agentAttentionTarget
	switch {
	case in.Target != nil:
		target = *in.Target
	case in.Ack != nil:
		target = in.Ack.agentAttentionTarget
	case in.Delivered != nil:
		target = agentAttentionTarget{ID: in.Delivered.ID, TaskID: in.Delivered.TaskID, TurnID: in.Delivered.TurnID}
	}
	if !target.valid() || target.TaskID != m.TaskID || target.TurnID != request.TurnID {
		return nil, false, false, parent, errAttentionAccess
	}
	item, err := readAgentAttentionOnServer(ctx, tx, m.user, m.parent, m.Server, target)
	if err != nil || item.ParentTurn != m.turn {
		return nil, false, false, parent, errAttentionConflict
	}
	changed := false
	switch in.Operation {
	case "wait":
		return item, false, item.State == attentionOpen, parent, nil
	case "ack":
		changed, err = applyAttentionAck(&item, *in.Ack, in.Delivered)
	case "delivered":
		changed, err = applyAttentionDelivery(&item, *in.Delivered, in.Resumed)
	case "release":
		if item.State == attentionReady {
			item.State, item.Reason, changed = attentionReturn, "native_resume_unavailable", true
		}
	}
	if err == nil && changed {
		err = updateAgentAttention(ctx, tx, item)
	}
	return item, changed, false, parent, err
}

func (a *App) childRemoteAttention(ctx context.Context, grant agentMCPGrant, in remoteAttentionRequest, wait int) (json.RawMessage, error) {
	if grant.messageTask == nil || grant.messageTask.peer == localAgentServer || !grant.messageTask.attentionBridge || !chatmodel.ValidID(grant.messageTask.attentionTurn) || !in.valid() {
		return nil, errAttentionAccess
	}
	if in.Target != nil && (in.Target.TaskID != grant.messageTask.task || in.Target.TurnID != grant.turn) || in.Ack != nil && (in.Ack.TaskID != grant.messageTask.task || in.Ack.TurnID != grant.turn) || in.Delivered != nil && (in.Delivered.TaskID != grant.messageTask.task || in.Delivered.TurnID != grant.turn) {
		return nil, errAttentionAccess
	}
	for _, item := range in.Batch {
		if item.TaskID != grant.messageTask.task || item.TurnID != grant.turn || item.ParentTurn != grant.messageTask.attentionTurn {
			return nil, errAttentionAccess
		}
	}
	if in.Resumed {
		current, err := a.agentMCP.currentGrant(grant)
		if err != nil {
			return nil, err
		}
		// 成功原生返回的 delivered 路径由宿主调用；ack 必须仍在精确临时绑定内。
		if in.Operation == "ack" && (current.attentionResume == nil || !sameAttentionAnswer(*current.attentionResume, *in.Delivered)) {
			return nil, errAttentionConflict
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(grant.ctx, cancel)
	defer stop()
	scope := *grant.messageTask
	request := federationAgentPayload{Operation: federationAttentionOperation, OriginChat: scope.parent, OriginTurn: scope.attentionTurn, TaskID: scope.task, TurnID: grant.turn, Attention: &in, Wait: wait}
	peer, err := federationPeer(a.store.db, scope.peer)
	if err != nil || peer.generation != scope.peerGeneration {
		return nil, errAttentionAccess
	}
	authorize := func() error { _, err := a.agentTaskMessageSession(grant); return err }
	if wait > 0 {
		// 源宿主不能核实目标项目权限；long-poll 期间目标也必须持续重验。
		done := make(chan struct{})
		go func() {
			defer close(done)
			check := time.NewTicker(time.Second)
			defer check.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-check.C:
					if authorize() != nil {
						cancel()
						return
					}
				}
			}
		}()
		defer func() { cancel(); <-done }()
	}
	// Worker 可早于主宿主保存已确认回执启动，只对明确的未就绪拒绝作有界重试。
	readyUntil := time.Now().Add(5 * time.Second)
	for {
		var uncertain bool
		answer, err := a.federationSendTracked(ctx, peer, federationMessage{Action: federationAgentAction, Value: scope.sourceRef, Agent: &request}, authorize, &uncertain)
		// 发出后到完整校验答复前都可能已创建问题；发送前失败或明确拒绝则不新增等待。
		if in.Ask != nil && in.Ask.Wait && (uncertain || err == nil && answer.Agent != nil && answer.Agent.Error == "") {
			a.updateRemoteAttentionWait(grant, func(wait *remoteAttentionWait) {
				if wait.requestID == in.Ask.RequestID {
					return
				}
				if !wait.uncertain {
					wait.uncertainRequest = in.Ask.RequestID
				} else if wait.uncertainRequest != in.Ask.RequestID {
					wait.uncertainRequest = ""
				}
				wait.uncertain = true
			})
		}
		if err != nil {
			return nil, err
		}
		if err := authorize(); err != nil {
			return nil, err
		}
		if answer.Agent == nil {
			return nil, errAttentionAccess
		}
		if answer.Agent.Error == errAgentCollaborationNotReady.Error() && time.Now().Before(readyUntil) {
			if !waitDelegationPoll(ctx, 100*time.Millisecond) {
				return nil, ctx.Err()
			}
			continue
		}
		if answer.Agent.Error != "" {
			return nil, errors.New(answer.Agent.Error)
		}
		if !json.Valid(answer.Agent.Result) {
			return nil, errAttentionConflict
		}
		return answer.Agent.Result, nil
	}
}

func (a *App) awaitRemoteWorkerAttention(ctx context.Context, grant agentMCPGrant) (*agentAttention, error) {
	return a.awaitRemoteWorkerAttentionWithin(ctx, grant, attentionIdleWindow)
}

func (a *App) awaitRemoteWorkerAttentionWithin(ctx context.Context, grant agentMCPGrant, window time.Duration) (*agentAttention, error) {
	defer a.setWorkExecutionWaiting(grant.chat, grant.turn, false)
	deadline := time.Now().Add(window)
	confirmed := false
	for {
		expired := !time.Now().Before(deadline)
		wait := min(20, max(0, int(time.Until(deadline)/time.Second)))
		// 首次只核查明确等待条件，不能把远端查询延迟或不确定的旧声明当作让出事实。
		if !confirmed {
			wait = 0
		}
		body, err := a.childRemoteAttention(ctx, grant, remoteAttentionRequest{Operation: "next", Release: expired}, wait)
		if err != nil {
			return nil, err
		}
		var result remoteAttentionNext
		if err := json.Unmarshal(body, &result); err != nil {
			return nil, err
		}
		if result.Item != nil {
			if err := a.validateRemoteAttention(grant, *result.Item); err != nil {
				return nil, err
			}
			if !result.Item.Wait || result.Item.State != attentionReady || result.Item.Answer == nil {
				return nil, errAttentionConflict
			}
			a.observeRemoteAttention(grant, nil, *result.Item)
			return result.Item, nil
		}
		if !result.Waiting || expired {
			a.updateRemoteAttentionWait(grant, func(wait *remoteAttentionWait) { *wait = remoteAttentionWait{} })
			return nil, nil
		}
		a.setWorkExecutionWaiting(grant.chat, grant.turn, true)
		if wait == 0 && confirmed && !waitDelegationPoll(ctx, time.Until(deadline)) {
			return nil, ctx.Err()
		}
		confirmed = true
	}
}

func (a *App) remoteAttentionDeliveries(ctx context.Context, grant agentMCPGrant, batch []agentAttention, resumed bool) ([]agentAttention, error) {
	if len(batch) == 1 {
		item, err := a.remoteAttentionValue(ctx, grant, remoteAttentionRequest{Operation: "delivered", Delivered: &batch[0], Resumed: resumed}, 0)
		if err != nil {
			return nil, err
		}
		return []agentAttention{item}, nil
	}
	// 老宿主不认识批操作时必须整体失败，绝不能拆成多次 delivered。
	body, err := a.childRemoteAttention(ctx, grant, remoteAttentionRequest{Operation: "delivered-batch", Batch: batch}, 0)
	if err != nil {
		return nil, err
	}
	var items []agentAttention
	if json.Unmarshal(body, &items) != nil || len(items) != len(batch) {
		return nil, errAttentionConflict
	}
	for i := range items {
		if !sameAttentionAnswer(items[i], batch[i]) {
			return nil, errAttentionConflict
		}
	}
	for _, item := range items {
		a.observeRemoteAttention(grant, nil, item)
	}
	return items, nil
}

func (a *App) remoteAttentionValue(ctx context.Context, grant agentMCPGrant, in remoteAttentionRequest, wait int) (agentAttention, error) {
	body, err := a.childRemoteAttention(ctx, grant, in, wait)
	var item agentAttention
	if err == nil {
		err = json.Unmarshal(body, &item)
	}
	if err == nil {
		err = a.validateRemoteAttention(grant, item)
	}
	if err != nil {
		return agentAttention{}, err
	}
	if in.Ask != nil && in.Ask.Wait != item.Wait || in.Target != nil && in.Target.ID != item.ID ||
		in.Ack != nil && (in.Ack.ID != item.ID || item.Answer == nil || in.Ack.AnswerRevision != item.Answer.Revision) ||
		in.Operation == "delivered" && !sameAttentionAnswer(*in.Delivered, item) {
		return agentAttention{}, errAttentionConflict
	}
	a.observeRemoteAttention(grant, in.Ask, item)
	return item, nil
}

func (a *App) validateRemoteAttention(grant agentMCPGrant, item agentAttention) error {
	server, err := a.store.federationIdentityIfConfigured()
	if err != nil {
		return err
	}
	if grant.messageTask == nil || !chatmodel.ValidID(item.ID) || item.Server != server || item.TaskID != grant.messageTask.task || item.TurnID != grant.turn || item.ParentTurn != grant.messageTask.attentionTurn {
		return errAttentionConflict
	}
	return nil
}

func (a *App) respondRemoteAttention(ctx context.Context, identity authIdentity, origin string, grant *agentMCPGrant, in agentAttentionRespond) (any, error) {
	// 人工/父 Agent 答复前核实远端当前执行，不以缓存 running 状态认定仍可续接。
	body, err := a.remoteAgentAuthorized(ctx, identity, origin, "", remoteAgentOperation{Server: in.Server, singleTaskRead: true, federationAgentPayload: federationAgentPayload{Operation: "task", TaskID: in.TaskID}}, nil)
	if err != nil {
		return nil, err
	}
	var task remoteAgentTask
	if json.Unmarshal(body, &task) != nil || task.ID != in.TaskID || task.TurnID != in.TurnID || !task.AttentionBridge || !task.AttentionActive || !delegationTaskPending(task.Status) {
		return nil, errAttentionConflict
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	item, err := readAgentAttentionOnServer(ctx, tx, identity.User.ID, origin, in.Server, in.agentAttentionTarget)
	if err != nil {
		return nil, err
	}
	m, original, err := a.checkRemoteAttentionTx(ctx, tx, in.Server, origin, item.ParentTurn, in.TaskID, in.TurnID, "")
	if err != nil || m.user != identity.User.ID {
		return nil, errAttentionAccess
	}
	if grant != nil {
		if grant.chat != origin || grant.turn != item.ParentTurn || grant.identity.User.ID != m.user || grant.messageTask != nil {
			return nil, errAttentionAccess
		}
		if err := a.checkDelegationParentTx(ctx, tx, *grant); err != nil {
			return nil, err
		}
	} else if err := a.checkAgentCollaborationSource(ctx, tx, origin, identity.User.ID, identity.TokenHash); err != nil {
		return nil, err
	}
	changed, err := applyAttentionResponse(&item, in, grant != nil)
	if err == nil && changed {
		err = recordAttentionDecision(ctx, tx, &item, in, identity, grant)
		if err == nil {
			err = updateAgentAttention(ctx, tx, item)
		}
	}
	if err == nil {
		err = a.commitAttentionResponse(ctx, tx, original, grant)
	}
	if err != nil {
		return nil, err
	}
	if changed {
		a.attentionChanged()
	}
	return item, nil
}
