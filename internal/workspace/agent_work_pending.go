package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

const agentWorkPendingSchema = `
CREATE TABLE IF NOT EXISTS agent_work_acceptance_handoffs(
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, origin_turn TEXT NOT NULL,
 fingerprint TEXT NOT NULL, body TEXT NOT NULL, state TEXT NOT NULL, created_at INTEGER NOT NULL,
 PRIMARY KEY(user_id,origin_chat,origin_turn,fingerprint),
 FOREIGN KEY(origin_chat,origin_turn) REFERENCES turn_actors(session_id,turn_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS agent_work_acceptance_handoff_candidates(
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, origin_turn TEXT NOT NULL, fingerprint TEXT NOT NULL, candidate_id TEXT NOT NULL,
 PRIMARY KEY(user_id,origin_chat,origin_turn,fingerprint,candidate_id),
 FOREIGN KEY(user_id,origin_chat,origin_turn,fingerprint) REFERENCES agent_work_acceptance_handoffs(user_id,origin_chat,origin_turn,fingerprint) ON DELETE CASCADE,
 FOREIGN KEY(candidate_id) REFERENCES agent_work_candidates(candidate_id) ON DELETE CASCADE
);
`

// 提醒与执行回执分开保存；报告正文、日志和原生输出不进入提醒记录。
type agentWorkPendingAcceptance struct {
	WorkID       string `json:"work_id"`
	SpecRevision int    `json:"spec_revision"`
	agentWorkAssignmentRef
	SubmissionID string                  `json:"submission_id"`
	CandidateID  string                  `json:"candidate_id"`
	Verification string                  `json:"verification"`
	Checks       []agentWorkPendingCheck `json:"required_checks"`
	Reasons      []string                `json:"reasons"`
}

type agentWorkPendingCheck struct {
	ID     string `json:"check_id"`
	Status string `json:"status"`
}

type agentWorkPendingBatch struct {
	Items  []agentWorkPendingAcceptance `json:"items"`
	Count  int                          `json:"pending_count"`
	Remind bool                         `json:"-"`
}

func workAcceptanceState(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, review agentWorkReview) (string, error) {
	if !review.Current {
		return "expired_submission", nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT review_version,body FROM agent_work_acceptances WHERE user_id=? AND origin_chat=? AND submission_id=? ORDER BY sequence DESC LIMIT 33`, grant.identity.User.ID, grant.chat, review.SubmissionID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	count := 0
	rejected := false
	for rows.Next() {
		count++
		if count > 32 {
			return "", errors.New("Acceptance history exceeds its bounded budget")
		}
		var version, body string
		if err := rows.Scan(&version, &body); err != nil {
			return "", err
		}
		var decision agentWorkAcceptance
		if err := json.Unmarshal([]byte(body), &decision); err != nil {
			return "", err
		}
		if version == review.Version {
			switch decision.Request.Decision {
			case "accept":
				return "accepted", nil
			case "accept_unverified":
				return "accepted_unverified", nil
			case "reject":
				return "rework", nil
			}
		}
		rejected = rejected || decision.Request.Decision == "reject"
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	// 拒绝不因后续普通报告改变资格摘要而丢失返修责任。
	if rejected {
		return "rework", nil
	}
	return "pending_acceptance", nil
}

func workAcceptanceHandedBack(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, candidate agentWorkCandidate) (bool, error) {
	var exists bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_acceptance_handoffs h
	 JOIN agent_work_acceptance_handoff_candidates c USING(user_id,origin_chat,origin_turn,fingerprint)
	 WHERE h.user_id=? AND h.origin_chat=? AND h.state='handed_back' AND c.candidate_id=?)`,
		grant.identity.User.ID, grant.chat, candidate.ID).Scan(&exists)
	return exists, err
}

func (a *App) pendingWorkAcceptance(ctx context.Context, grant agentMCPGrant, reserve bool) (agentWorkPendingBatch, error) {
	var err error
	ctx, err = a.preflightWorkRemoteRecords(ctx, grant, json.RawMessage(`{}`), "pending")
	if err != nil {
		return agentWorkPendingBatch{}, err
	}
	value, err := a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		batch := agentWorkPendingBatch{Items: []agentWorkPendingAcceptance{}}
		// 完整集合的指纹尚未确定。只暂存 ID，成功后删除，出错则随事务回滚。
		if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE work_pending_candidates(candidate_id TEXT NOT NULL)`); err != nil {
			return batch, err
		}
		// 仅处理本回合明确提交/实施的工作，不以旧历史唤醒无关新回合。
		rows, err := tx.QueryContext(ctx, `SELECT s.submission_id FROM agent_work_submissions s WHERE s.user_id=? AND s.origin_chat=?
		 AND NOT EXISTS(SELECT 1 FROM agent_work_submissions newer WHERE newer.user_id=s.user_id AND newer.origin_chat=s.origin_chat AND newer.item_id=s.item_id AND newer.sequence>s.sequence)
		 AND (json_extract(s.body,'$.submitted_turn')=? OR EXISTS(
		 SELECT 1 FROM agent_work_parent_executions p JOIN agent_work_items i ON i.item_id=p.item_id AND i.revision=p.item_revision
		 WHERE p.user_id=s.user_id AND p.origin_chat=s.origin_chat AND p.turn_id=? AND i.work_id=json_extract(s.body,'$.work_id')) OR EXISTS(
		 SELECT 1 FROM agent_work_assignments a JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision
		 JOIN agent_delegation_executions e ON e.user_id=a.user_id AND e.origin_chat=a.origin_chat AND e.peer_id=a.server AND e.task_id=a.task_id AND e.turn_id=a.turn_id
		 WHERE a.user_id=s.user_id AND a.origin_chat=s.origin_chat AND e.origin_turn=? AND i.work_id=json_extract(s.body,'$.work_id')))
		 ORDER BY s.item_id`, grant.identity.User.ID, grant.chat, grant.turn, grant.turn, grant.turn)
		if err != nil {
			return batch, err
		}
		defer rows.Close()
		// 逐项写出与 json.Marshal(keys) 一致的数组，保留已有去重指纹；
		// 不使用报告 ID/序号、评论或日志，也不在内存中累积全部说明和候选。
		h := sha256.New()
		h.Write([]byte{'['})
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return batch, err
			}
			review, err := a.reviewWorkCandidate(ctx, tx, grant, id)
			if err != nil {
				return batch, err
			}
			state, err := workAcceptanceState(ctx, tx, grant, review)
			if err != nil {
				return batch, err
			}
			if state == "accepted" || state == "accepted_unverified" || state == "rework" {
				continue
			}
			_, candidate, err := a.readWorkSubmission(ctx, tx, grant, id)
			if err != nil {
				return batch, err
			}
			spec, err := readWorkSpec(ctx, tx, grant, candidate.WorkID, 0)
			if err != nil {
				return batch, err
			}
			item, err := readWorkItem(ctx, tx, grant, agentWorkAssignmentRef{ItemID: candidate.ItemID})
			if err != nil {
				return batch, err
			}
			reasons := slices.Clone(review.Reasons)
			slices.Sort(reasons)
			checks := []string{}
			pendingChecks := []agentWorkPendingCheck{}
			for _, check := range review.Checks {
				checks = append(checks, check.ID+":"+check.Status)
				pendingChecks = append(pendingChecks, agentWorkPendingCheck{ID: check.ID, Status: check.Status})
			}
			if batch.Count > 0 {
				h.Write([]byte{','})
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO temp.work_pending_candidates VALUES(?)`, candidate.ID); err != nil {
				return batch, err
			}
			batch.Count++
			if len(batch.Items) < 8 {
				batch.Items = append(batch.Items, agentWorkPendingAcceptance{WorkID: spec.WorkID, SpecRevision: spec.Revision,
					agentWorkAssignmentRef: item.agentWorkAssignmentRef, SubmissionID: id, CandidateID: candidate.ID,
					Verification: review.Verification, Checks: pendingChecks, Reasons: reasons})
			}
			keyReasons := slices.DeleteFunc(slices.Clone(reasons), func(reason string) bool {
				return reason == "report_superseded" || reason == "submission_superseded"
			})
			key, err := json.Marshal([]any{spec, item, candidate.Request.Kind, candidate.Request.Paths, candidate.Head, candidate.Tree, candidate.Digest, checks, keyReasons})
			if err != nil {
				return batch, err
			}
			h.Write(key)
		}
		if err := rows.Err(); err != nil {
			return batch, err
		}
		if batch.Count == 0 {
			_, err = tx.ExecContext(ctx, `DROP TABLE temp.work_pending_candidates`)
			return batch, err
		}
		h.Write([]byte{']'})
		fingerprint := hex.EncodeToString(h.Sum(nil))
		var count, previous int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(CASE WHEN fingerprint=? THEN 1 END) FROM agent_work_acceptance_handoffs WHERE user_id=? AND origin_chat=? AND origin_turn=?`, fingerprint, grant.identity.User.ID, grant.chat, grant.turn).Scan(&count, &previous); err != nil {
			return batch, err
		}
		// 新候选可获得新的有界提示；同一集合不能因重提交同身份无限续接。
		batch.Remind = reserve && previous == 0 && count < 8
		body, err := json.Marshal(batch)
		if err != nil {
			return batch, err
		}
		state := "handed_back"
		if batch.Remind {
			state = "reminded"
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_acceptance_handoffs(user_id,origin_chat,origin_turn,fingerprint,body,state,created_at) VALUES(?,?,?,?,?,?,?)
		 ON CONFLICT(user_id,origin_chat,origin_turn,fingerprint) DO UPDATE SET
		 body=CASE WHEN excluded.state='handed_back' THEN excluded.body ELSE agent_work_acceptance_handoffs.body END,
		 state=CASE WHEN excluded.state='handed_back' THEN excluded.state ELSE agent_work_acceptance_handoffs.state END`,
			grant.identity.User.ID, grant.chat, grant.turn, fingerprint, string(body), state, time.Now().UnixMilli())
		if err != nil {
			return batch, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO agent_work_acceptance_handoff_candidates
		 SELECT ?,?,?,?,candidate_id FROM temp.work_pending_candidates`, grant.identity.User.ID, grant.chat, grant.turn, fingerprint); err != nil {
			return batch, err
		}
		_, err = tx.ExecContext(ctx, `DROP TABLE temp.work_pending_candidates`)
		return batch, err
	})
	if err != nil {
		return agentWorkPendingBatch{}, err
	}
	return value.(agentWorkPendingBatch), nil
}

// 使用仍有效的原 MCP grant；历史读取或回合结束不能重建执行资格。
func (a *App) pendingWorkAcceptanceForRequest(ctx context.Context, request agent.AgentRequest, result agent.AgentResult) (agentWorkPendingBatch, error) {
	if request.MCP == nil {
		return agentWorkPendingBatch{}, nil
	}
	a.agentMCP.mu.Lock()
	stored := a.agentMCP.grants[tokenHash(request.MCP.Token)]
	var grant agentMCPGrant
	if stored != nil {
		grant = *stored
	}
	a.agentMCP.mu.Unlock()
	if stored == nil || grant.chat != request.ChatID || grant.turn != request.TurnID {
		return agentWorkPendingBatch{}, errAgentWorkAccess
	}
	if grant.messageTask != nil || grant.plan {
		return agentWorkPendingBatch{}, nil
	}
	chat, ok := a.store.getSession(request.ChatID)
	if !ok {
		return agentWorkPendingBatch{}, errAgentWorkAccess
	}
	if !delegationParent(chat) || chat.LocalSession || chat.ProjectID == "" {
		return agentWorkPendingBatch{}, nil
	}
	nativeID := result.SessionID
	if nativeID == "" {
		nativeID = chat.NativeSessionID
	}
	// 没有可核实的原生会话时只交回，不以新会话补做验收。
	canResume := nativeID != "" && chat.Backend == request.Backend &&
		(chat.NativeSessionID == "" || chat.NativeSessionID == nativeID) &&
		!a.store.nativeSessionArchived(request.Backend, nativeID)
	return a.pendingWorkAcceptance(ctx, grant, canResume)
}

func workAcceptanceContinuationPrompt(batch agentWorkPendingBatch) (string, error) {
	body, err := json.Marshal(batch)
	if err != nil {
		return "", err
	}
	return "[Spool pending acceptance]\nThe current application turn is still active, but the work below is not accepted. This is a bounded one-time reminder, not a repeated delivery of delegated results or new user authorization. Read work.review_candidate for each exact submission; obtain required same-candidate checks and record work.decide_candidate, explicitly request rework, or hand the unfinished work back to the user. Missing evidence, known failures and uncertain executions cannot be skipped. Human confirmation/risk acceptance is only available to the real user in Work acceptance. Do not restart a Worker, expand scope or grant native permissions merely because of this reminder. If you finish again without a decision, the host will retain pending acceptance and hand it back, not automatically accept or repeatedly wake the model.\n" + string(body), nil
}

// 原生提供方历史不保存宿主事项；按已有的精确应用回合投影持久交回，不复制或改写原生正文。
func (s *Store) projectWorkAcceptanceHandoffs(ctx context.Context, chat chatmodel.Session) (chatmodel.Session, error) {
	if len(chat.Turns) == 0 {
		return chat, nil
	}
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_acceptance_handoffs WHERE origin_chat=? AND state='handed_back')`, chat.ID).Scan(&exists); err != nil {
		return chat, err
	}
	if !exists {
		return chat, nil
	}
	changed := false
	seen := map[string]bool{}
	// 原生历史使用独立回合 ID；优先在本页最后一个已核实的续接输入上呈现交回。
	for i := len(chat.Turns) - 1; i >= 0; i-- {
		turn := &chat.Turns[i]
		natives := slices.Clone(turn.NativeTurnIDs)
		if turn.NativeTurnID != "" {
			natives = append(natives, turn.NativeTurnID)
		}
		inputs := []string{}
		for _, part := range turn.Parts {
			if part.Role == "system" && part.Kind == "continuation" && part.InputID != "" {
				inputs = append(inputs, part.InputID)
			}
		}
		nativeJSON, err := json.Marshal(natives)
		if err != nil {
			return chat, err
		}
		inputJSON, err := json.Marshal(inputs)
		if err != nil {
			return chat, err
		}
		var fingerprint, originTurn string
		err = s.db.QueryRowContext(ctx, `SELECT h.fingerprint,h.origin_turn FROM agent_work_acceptance_handoffs h
		 JOIN turn_actors t ON t.session_id=h.origin_chat AND t.turn_id=h.origin_turn
		 WHERE h.origin_chat=? AND h.state='handed_back' AND (h.origin_turn=? OR
		 (t.native_session_id<>'' AND t.native_session_id=? AND t.native_turn_id<>'' AND t.native_turn_id IN (SELECT value FROM json_each(?))) OR
		 h.origin_turn IN (SELECT turn_id FROM turn_native_prompts WHERE session_id=h.origin_chat AND source=? AND input_id IN (SELECT value FROM json_each(?))))
		 ORDER BY h.created_at DESC,h.fingerprint LIMIT 1`, chat.ID, turn.ID, chat.NativeSessionID, string(nativeJSON), delegationInputSource, string(inputJSON)).Scan(&fingerprint, &originTurn)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return chat, err
		}
		if seen[originTurn] {
			continue
		}
		seen[originTurn] = true
		if slices.ContainsFunc(turn.Parts, func(part chatmodel.Part) bool { return part.Role == "system" && part.Kind == "work_acceptance" }) {
			continue
		}
		turn.Parts = append(slices.Clone(turn.Parts), chatmodel.Part{ID: "work-acceptance-" + fingerprint, Role: "system", Kind: "work_acceptance", Text: workAcceptanceHandbackText})
		populateTurnContent(turn)
		changed = true
	}
	if changed {
		indexChatTranscript(&chat, false)
	}
	return chat, nil
}

const workAcceptanceHandbackText = "Work remains pending acceptance. This turn has ended without accepting the work. Open Work acceptance to review the exact candidate, provide required evidence, request rework or take over. No Worker was restarted and no work or Thread was automatically closed."
