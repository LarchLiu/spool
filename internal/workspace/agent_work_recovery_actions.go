package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

type workRecoveryControlsKey struct{}
type workRecoveryQueuesKey struct{}
type workRecoveryInputsKey struct{}

// 只存输入核验状态；原候选、检查收据和人工决定不被改写。
func (a *App) prepareWorkRecoveryInputs(ctx context.Context, identity authIdentity, in agentWorkHumanRequest, spec agentWorkSpec) (context.Context, error) {
	return a.prepareWorkRecoveryInputsForScope(ctx, agentMCPGrant{identity: identity, chat: in.OriginChat}, in, spec, func(ctx context.Context, call func(*sql.Tx, agentMCPGrant) (any, error)) (any, error) {
		return a.humanWorkOperation(ctx, identity, in.OriginChat, call)
	})
}

func (a *App) prepareWorkRecoveryInputsForScope(ctx context.Context, initial agentMCPGrant, in agentWorkHumanRequest, spec agentWorkSpec, operation func(context.Context, func(*sql.Tx, agentMCPGrant) (any, error)) (any, error)) (context.Context, error) {
	identity := initial.identity
	value, err := operation(ctx, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		rows, err := tx.QueryContext(ctx, `SELECT s.submission_id FROM agent_work_submissions s JOIN agent_work_candidates c ON c.candidate_id=s.candidate_id JOIN agent_work_items i ON i.item_id=s.item_id AND i.revision=s.item_revision WHERE s.user_id=? AND s.origin_chat=? AND i.work_id=? AND i.spec_revision=? AND json_extract(i.body,'$.required')=1 AND NOT EXISTS(SELECT 1 FROM agent_work_items newer WHERE newer.item_id=i.item_id AND newer.revision>i.revision) AND NOT EXISTS(SELECT 1 FROM agent_work_submissions n WHERE n.user_id=s.user_id AND n.origin_chat=s.origin_chat AND n.item_id=s.item_id AND n.sequence>s.sequence) ORDER BY s.sequence LIMIT 257`, identity.User.ID, in.OriginChat, spec.WorkID, spec.Revision)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		ids := []string{}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		return ids, rows.Err()
	})
	if err != nil {
		return ctx, err
	}
	ids := value.([]string)
	if len(ids) > 256 {
		return ctx, nil
	}
	observed := []workCandidateSnapshot{}
	for _, id := range ids {
		value, err := operation(ctx, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
			_, candidate, err := a.readWorkSubmission(ctx, tx, scope, id)
			if err != nil {
				return nil, err
			}
			target, err := a.checkWorkCandidateTarget(ctx, tx, scope, candidate.Request.Execution)
			if err != nil {
				return nil, err
			}
			review, err := a.reviewWorkCandidate(ctx, tx, scope, id)
			if err != nil {
				return nil, err
			}
			return workCandidateSnapshot{Candidate: candidate, Target: target, verifiedFiles: review.verifiedFiles, gitIntegrity: review.gitIntegrity, commandSnapshots: review.commandSnapshots}, nil
		})
		// 失权/失联由原投影保留，不用旧数据写成通过或替用户清理。
		if err != nil {
			if ctx.Err() != nil {
				return ctx, ctx.Err()
			}
			continue
		}
		snapshot := value.(workCandidateSnapshot)
		issue := ""
		if err := snapshot.observe(ctx, a); err != nil {
			if ctx.Err() != nil {
				return ctx, ctx.Err()
			}
			var transport net.Error
			if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &transport) {
				// 暂时读不到不是输入已变化；失败关闭本次操作，不污染持久验收。
				return ctx, err
			}
			issue = "candidate_inputs_unverified"
		}
		_, err = operation(ctx, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
			if err := snapshot.checkCurrent(ctx, a, tx, scope); err != nil {
				return nil, err
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO agent_work_recovery_inputs VALUES(?,?,?,?) ON CONFLICT(user_id,origin_chat,candidate_id) DO UPDATE SET reason=CASE WHEN agent_work_recovery_inputs.reason<>'' THEN agent_work_recovery_inputs.reason ELSE excluded.reason END`, identity.User.ID, in.OriginChat, snapshot.Candidate.ID, issue)
			return nil, err
		})
		if err != nil {
			return ctx, err
		}
		if issue == "" {
			observed = append(observed, snapshot)
		}
	}
	return context.WithValue(ctx, workRecoveryInputsKey{}, observed), nil
}

// 准入回调持有 Store/App 的锁；只比较事务内事实，不重入缓存、网络或原生进程。
func workRecoveryDatabaseFacts(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, work string) (string, error) {
	queries := []string{
		`SELECT body FROM agent_work_specs WHERE user_id=? AND origin_chat=? AND work_id=? ORDER BY revision`,
		`SELECT i.body FROM agent_work_items i JOIN agent_work_specs s ON s.work_id=i.work_id AND s.revision=i.spec_revision WHERE s.user_id=? AND s.origin_chat=? AND i.work_id=? ORDER BY i.item_id,i.revision`,
		`SELECT json_array(a.server,a.task_id,a.turn_id,a.conversation_id,a.item_id,a.item_revision,j.last_status,j.query_issue,j.stop_state,j.origin_turn,j.orphan_verified_at>0) FROM agent_work_assignments a JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision JOIN agent_delegation_executions j ON j.user_id=a.user_id AND j.origin_chat=a.origin_chat AND j.peer_id=a.server AND j.task_id=a.task_id AND j.turn_id=a.turn_id WHERE a.user_id=? AND a.origin_chat=? AND i.work_id=? ORDER BY a.server,a.task_id,a.turn_id`,
		`SELECT t.body FROM federation_agent_tasks t JOIN agent_work_assignments a ON a.server=t.peer_id AND a.task_id=t.id AND a.user_id=t.subject AND a.origin_chat=t.origin_chat JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision WHERE a.user_id=? AND a.origin_chat=? AND i.work_id=? ORDER BY a.server,a.task_id,a.turn_id`,
		`SELECT p.body FROM agent_work_parent_executions p JOIN agent_work_items i ON i.item_id=p.item_id AND i.revision=p.item_revision WHERE p.user_id=? AND p.origin_chat=? AND i.work_id=? ORDER BY p.turn_id,p.item_id`,
		`SELECT json_array(p.turn_id,p.item_id,t.status) FROM agent_work_parent_executions p JOIN agent_work_items i ON i.item_id=p.item_id AND i.revision=p.item_revision LEFT JOIN agent_work_parent_terminals t ON t.origin_chat=p.origin_chat AND t.turn_id=p.turn_id WHERE p.user_id=? AND p.origin_chat=? AND i.work_id=? ORDER BY p.turn_id,p.item_id`,
		`SELECT json_array(p.id,p.generation) FROM federation_peers p WHERE EXISTS(SELECT 1 FROM agent_work_items i JOIN agent_work_specs s ON s.work_id=i.work_id AND s.revision=i.spec_revision WHERE s.user_id=? AND s.origin_chat=? AND i.work_id=? AND json_extract(i.body,'$.server')=p.id) ORDER BY p.id`,
		`SELECT r.body FROM agent_work_reports r JOIN agent_work_assignments a USING(user_id,origin_chat,server,task_id,turn_id) JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision WHERE r.user_id=? AND r.origin_chat=? AND i.work_id=? ORDER BY r.sequence`,
		`SELECT r.body FROM agent_work_parent_reports r JOIN agent_work_parent_executions p USING(user_id,origin_chat,turn_id,item_id) JOIN agent_work_items i ON i.item_id=p.item_id AND i.revision=p.item_revision WHERE r.user_id=? AND r.origin_chat=? AND i.work_id=? ORDER BY r.sequence`,
		`SELECT body FROM agent_work_candidates WHERE user_id=? AND origin_chat=? AND json_extract(body,'$.work_id')=? ORDER BY sequence`,
		`SELECT body FROM agent_work_submissions WHERE user_id=? AND origin_chat=? AND json_extract(body,'$.work_id')=? ORDER BY sequence`,
		`SELECT body FROM agent_work_relations WHERE user_id=? AND origin_chat=? AND work_id=? ORDER BY sequence`,
		`SELECT json_array(p.id,p.path,p.archived,EXISTS(SELECT 1 FROM project_members m WHERE m.project_id=p.id AND m.user_id=s.user_id)) FROM projects p JOIN agent_work_items i ON json_extract(i.body,'$.server')='local' AND json_extract(i.body,'$.project_id')=p.id JOIN agent_work_specs s ON s.work_id=i.work_id AND s.revision=i.spec_revision WHERE s.user_id=? AND s.origin_chat=? AND i.work_id=? ORDER BY p.id,i.item_id,i.revision`,
		`SELECT body FROM agent_work_reworks WHERE user_id=? AND origin_chat=? AND json_extract(body,'$.cause.work_id')=? ORDER BY rowid`,
		`SELECT q.body FROM agent_attentions q JOIN agent_work_assignments a ON a.user_id=q.user_id AND a.origin_chat=q.origin_chat AND a.server=q.server AND a.task_id=q.task_id AND a.turn_id=q.turn_id JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision WHERE q.user_id=? AND q.origin_chat=? AND i.work_id=? ORDER BY q.rowid`,
		`SELECT body FROM agent_work_saved_answers WHERE user_id=? AND origin_chat=? AND work_id=? ORDER BY attention_id`,
		`SELECT json_array(r.candidate_id,r.reason) FROM agent_work_recovery_inputs r JOIN agent_work_candidates c USING(user_id,origin_chat,candidate_id) WHERE r.user_id=? AND r.origin_chat=? AND json_extract(c.body,'$.work_id')=? ORDER BY r.candidate_id`,
	}
	for _, table := range []string{"agent_work_evidence", "agent_work_host_checks", "agent_work_human_checks", "agent_work_check_reads", "agent_work_independent_reviews"} {
		queries = append(queries, `SELECT r.body FROM `+table+` r JOIN agent_work_candidates c USING(user_id,origin_chat,candidate_id) WHERE r.user_id=? AND r.origin_chat=? AND json_extract(c.body,'$.work_id')=? ORDER BY r.rowid`)
	}
	queries = append(queries, `SELECT a.body FROM agent_work_acceptances a JOIN agent_work_submissions s USING(user_id,origin_chat,submission_id) WHERE a.user_id=? AND a.origin_chat=? AND json_extract(s.body,'$.work_id')=? ORDER BY a.sequence`)
	h := sha256.New()
	count, total := 0, 0
	for n, query := range queries {
		rows, err := tx.QueryContext(ctx, query+` LIMIT 1025`, scope.identity.User.ID, scope.chat, work)
		if err != nil {
			return "", err
		}
		for rows.Next() {
			var body []byte
			if err := rows.Scan(&body); err != nil {
				rows.Close()
				return "", err
			}
			count++
			total += len(body)
			if count > 1024 || total > 4<<20 {
				rows.Close()
				return "", errors.New("Work recovery facts exceed their bounded read budget")
			}
			if err := writeWorkReviewFact(h, fmt.Sprint(n), string(body)); err != nil {
				rows.Close()
				return "", err
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeWorkRecoveryRecord(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, record agentWorkRecoveryRecord, insert bool) error {
	body, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if insert {
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_recovery_requests VALUES(?,?,?,?,?,?,?,?,?)`, record.ID, scope.identity.User.ID, scope.chat, record.WorkID, record.Request.RequestID, record.Request.RecoveryVersion, record.TurnID, record.State, string(body))
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE agent_work_recovery_requests SET turn_id=?,state=?,body=? WHERE recovery_id=? AND user_id=? AND origin_chat=?`, record.TurnID, record.State, string(body), record.ID, scope.identity.User.ID, scope.chat)
	}
	return err
}

// 仅在尚未取得核查收据时允许客户端丢弃旧请求；已受理的核查必须按原 ID 重试。
var errStaleWorkCheck = fmt.Errorf("%w", errWorkRecoveryChanged)

func workRecoveryAdmissionError(in agentWorkHumanRequest, err error) error {
	if in.Operation == "check" && errors.Is(err, errWorkRecoveryChanged) {
		return errStaleWorkCheck
	}
	return err
}

func (a *App) humanWorkRecovery(ctx context.Context, identity authIdentity, in agentWorkHumanRequest) (any, error) {
	if !validWorkRecoveryRequest(in) {
		return nil, errAgentWorkAccess
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if in.Operation == "details" {
		return a.readWorkRecoveryDetails(ctx, identity, in)
	}
	// 原执行请求只返回原收据，不重新启动；未完成的只读核查允许沿用原请求继续。
	prior, err := a.humanWorkOperation(ctx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		record, err := readWorkJSON[agentWorkRecoveryRecord](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_recovery_requests WHERE user_id=? AND origin_chat=? AND request_id=?`, identity.User.ID, in.OriginChat, in.RequestID))
		if errors.Is(err, errAgentWorkAccess) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if !recoveryRequestMatches(record.Request, in) {
			return nil, errWorkRecoveryChanged
		}
		return record, nil
	})
	if err != nil {
		return nil, err
	}
	if prior != nil {
		record := prior.(agentWorkRecoveryRecord)
		if in.Operation == "check" {
			return a.resumeWorkRecoveryCheck(ctx, identity, in, record)
		}
		if in.Operation == "pause" || in.Operation == "end" {
			value, err := a.humanWorkOperation(ctx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
				return readWorkLifecycle(ctx, tx, scope, record.WorkID)
			})
			if err != nil {
				return nil, err
			}
			life := value.(agentWorkLifecycle)
			if life.TurnID != "" {
				a.stopWorkRecoveryTurn(ctx, identity, in.OriginChat, record, life.TurnID)
			}
		}
		return a.workRecoveryResponse(ctx, identity, in, record)
	}
	ctx, spec, err := a.prepareWorkRecovery(ctx, identity, in)
	if err != nil {
		return nil, workRecoveryAdmissionError(in, err)
	}
	live := a.workOverviewLiveSnapshot(in.OriginChat)
	type reserved struct {
		record   agentWorkRecoveryRecord
		created  bool
		stopTurn string
	}
	value, err := a.humanWorkOperation(ctx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		old, oldErr := readWorkJSON[agentWorkRecoveryRecord](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_recovery_requests WHERE user_id=? AND origin_chat=? AND (request_id=? OR (work_id=? AND expected_version=?)) ORDER BY request_id=? DESC LIMIT 1`, identity.User.ID, in.OriginChat, in.RequestID, in.WorkID, in.RecoveryVersion, in.RequestID))
		if oldErr == nil {
			if !recoveryRequestMatches(old.Request, in) {
				return nil, errWorkRecoveryChanged
			}
			return reserved{record: old}, nil
		}
		if !errors.Is(oldErr, errAgentWorkAccess) {
			return nil, oldErr
		}
		details, err := a.workRecoveryDetailsTx(ctx, tx, scope, spec, live)
		if err != nil {
			return nil, err
		}
		if details.RecoveryVersion != in.RecoveryVersion {
			return nil, errWorkRecoveryChanged
		}
		life := details.Lifecycle
		life.Version++
		life.DecidedBy = identity.User.ID
		life.UpdatedAt = workRecoveryNow()
		record := agentWorkRecoveryRecord{ID: chatmodel.NewID(), WorkID: spec.WorkID, SpecRevision: spec.Revision, Request: in, Remaining: details.Remaining, Retained: details.Retained, Questions: details.Questions}
		switch in.Operation {
		case "continue":
			if !details.CanContinue {
				return nil, fmt.Errorf("Work cannot continue: %s", details.ReadOnlyReason)
			}
			digest, err := workRecoveryDatabaseFacts(ctx, tx, scope, spec.WorkID)
			if err != nil {
				return nil, err
			}
			record.FactsDigest = digest
			record.State = "reserved"
			life.State = "active"
			life.TurnID = ""
			life.TurnVersion = life.Version
		case "pause":
			if !details.CanPause {
				return nil, errAgentWorkAccess
			}
			life.State = "paused"
			life.Reason = strings.TrimSpace(in.Reason)
			life.TurnVersion = life.Version
			record.State = "paused"
		case "end":
			if !details.CanEnd {
				return nil, errAgentWorkAccess
			}
			life.State = "ended"
			life.Reason = strings.TrimSpace(in.Reason)
			life.TurnVersion = life.Version
			record.State = "ended"
		case "save_answer":
			if !details.CanSaveAnswer {
				return nil, errAgentWorkAccess
			}
			var question *agentWorkRecoveryQuestion
			for i := range details.Questions {
				if details.Questions[i].AttentionID == in.AttentionID {
					question = &details.Questions[i]
					break
				}
			}
			if question == nil {
				return nil, errAgentWorkAccess
			}
			text := in.AnswerText
			if in.AnswerOption > 0 {
				if in.AnswerOption > len(question.Options) {
					return nil, errAgentWorkAccess
				}
				text = question.Options[in.AnswerOption-1]
			}
			revision := 1
			if question.SavedAnswer != nil {
				revision = question.SavedAnswer.Revision + 1
			}
			answer := agentWorkSavedAnswer{Revision: revision, Text: text, Option: in.AnswerOption, AnsweredBy: identity.User.ID}
			body, _ := json.Marshal(answer)
			_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_saved_answers VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(user_id,origin_chat,work_id,attention_id) DO UPDATE SET item_id=excluded.item_id,item_revision=excluded.item_revision,revision=excluded.revision,body=excluded.body`, identity.User.ID, in.OriginChat, spec.WorkID, in.AttentionID, question.ItemID, question.ItemRevision, revision, string(body))
			if err != nil {
				return nil, err
			}
			record.State = "saved"
		case "check":
			if !details.CanCheck {
				return nil, errAgentWorkAccess
			}
			record.State = "checking"
			// 没有 actor 的旧预留只在用户明确核查时作废；代次比较阻止迟到旧桥随后准入。
			rows, err := tx.QueryContext(ctx, `SELECT body FROM agent_work_recovery_requests WHERE user_id=? AND origin_chat=? AND work_id=? AND state='reserved' AND turn_id='' LIMIT 33`, identity.User.ID, in.OriginChat, spec.WorkID)
			if err != nil {
				return nil, err
			}
			pending := []agentWorkRecoveryRecord{}
			for rows.Next() {
				var body []byte
				var old agentWorkRecoveryRecord
				if err := rows.Scan(&body); err != nil {
					rows.Close()
					return nil, err
				}
				if err := json.Unmarshal(body, &old); err != nil {
					rows.Close()
					return nil, err
				}
				pending = append(pending, old)
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return nil, err
			}
			for _, old := range pending {
				old.State = "interrupted"
				if err := writeWorkRecoveryRecord(ctx, tx, scope, old, false); err != nil {
					return nil, err
				}
			}
			if len(pending) > 0 && life.TurnID == "" {
				life.TurnVersion = life.Version
			}
		}
		if slices.Contains([]string{"continue", "pause", "end"}, in.Operation) {
			if err := a.invalidateWorkMandatesTx(ctx, tx, scope, spec.WorkID, "user_"+in.Operation); err != nil {
				return nil, err
			}
		}
		record.Version = life.TurnVersion
		if err := writeWorkLifecycle(ctx, tx, scope, spec.WorkID, life); err != nil {
			return nil, err
		}
		if err := writeWorkRecoveryRecord(ctx, tx, scope, record, true); err != nil {
			return nil, err
		}
		stopTurn := ""
		if in.Operation == "pause" || in.Operation == "end" {
			stopTurn = life.TurnID
		}
		return reserved{record: record, created: true, stopTurn: stopTurn}, nil
	})
	if err != nil {
		return nil, workRecoveryAdmissionError(in, err)
	}
	reservation := value.(reserved)
	record := reservation.record
	if reservation.created && slices.Contains([]string{"continue", "pause", "end"}, in.Operation) {
		a.cancelWorkMandatesForWork(identity.User.ID, in.OriginChat, in.WorkID)
	}
	if !reservation.created || in.Operation != "continue" {
		if reservation.created && reservation.stopTurn != "" {
			a.stopWorkRecoveryTurn(ctx, identity, in.OriginChat, record, reservation.stopTurn)
		}
		if in.Operation == "check" {
			return a.resumeWorkRecoveryCheck(ctx, identity, in, record)
		}
		return a.workRecoveryResponse(ctx, identity, in, record)
	}
	prompt, err := workRecoveryPrompt(spec, record)
	if err != nil {
		a.failWorkRecoveryReservation(identity, in.OriginChat, record)
		return nil, err
	}
	_, err = a.startWorkRecoveryUserTurn(ctx, identity, in.OriginChat, prompt, func(tx *sql.Tx, turn chatmodel.Turn) error {
		scope := agentMCPGrant{identity: identity, chat: in.OriginChat}
		current, err := readWorkJSON[agentWorkRecoveryRecord](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_recovery_requests WHERE recovery_id=? AND user_id=? AND origin_chat=?`, record.ID, identity.User.ID, in.OriginChat))
		if err != nil {
			return err
		}
		life, err := readWorkLifecycle(ctx, tx, scope, spec.WorkID)
		if err != nil {
			return err
		}
		if current.State != "reserved" || current.TurnID != "" || life.TurnID != "" || life.State != "active" || life.TurnVersion != record.Version {
			return errWorkRecoveryChanged
		}
		latest, err := readWorkSpec(ctx, tx, scope, spec.WorkID, 0)
		if err != nil {
			return err
		}
		if latest.Revision != record.SpecRevision {
			return errWorkRecoveryChanged
		}
		digest, err := workRecoveryDatabaseFacts(ctx, tx, scope, spec.WorkID)
		if err != nil {
			return err
		}
		if digest != record.FactsDigest {
			return errWorkRecoveryChanged
		}
		if snapshots, ok := ctx.Value(workRecoveryInputsKey{}).([]workCandidateSnapshot); ok {
			for _, snapshot := range snapshots {
				if err := snapshot.checkCurrent(ctx, a, tx, scope); err != nil {
					return err
				}
			}
		}
		// App.turnMu 是普通准入入口持有的锁，这里只读实际控制；不重入锁或 Store 缓存。
		controlledChats := map[string]bool{}
		for chat := range a.activeTurns {
			controlledChats[chat] = true
		}
		for chat, retiring := range a.retiringTurns {
			if len(retiring) > 0 {
				controlledChats[chat] = true
			}
		}
		// turnMu 阻止新输入入队；宿主回收后已刷新队列快照。不能持 SQLite 事务再取 queueMu。
		queued, _ := ctx.Value(workRecoveryQueuesKey{}).(map[string]bool)
		for chat := range queued {
			controlledChats[chat] = true
		}
		for chat := range controlledChats {
			if chat == in.OriginChat {
				return errors.New("The previous parent execution has not exited")
			}
			var project string
			if err := tx.QueryRowContext(ctx, `SELECT project_id FROM sessions WHERE id=?`, chat).Scan(&project); err != nil {
				return err
			}
			if project == spec.Project {
				return errors.New("A shared project execution is still active")
			}
			for _, item := range record.Remaining {
				if item.Server == localAgentServer && item.Project == project {
					return errors.New("A shared work target is still active")
				}
			}
		}
		current.State = "running"
		current.TurnID = turn.ID
		life.TurnID = turn.ID
		if err := writeWorkLifecycle(ctx, tx, scope, spec.WorkID, life); err != nil {
			return err
		}
		if err := writeWorkRecoveryRecord(ctx, tx, scope, current, false); err != nil {
			return err
		}
		err = inheritWorkDelegationLimits(ctx, tx, scope, spec, turn.ID)
		record = current
		return err
	})
	if err != nil {
		a.failWorkRecoveryReservation(identity, in.OriginChat, record)
		return nil, err
	}
	return a.workRecoveryResponse(ctx, identity, in, record)
}

// 两种恢复准入都只沿用显式收紧约束。旧 paused 在继续后仍要求逐次确认。
func inheritWorkDelegationLimits(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, spec agentWorkSpec, turn string) error {
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO agent_work_delegation_limits(user_id,origin_chat,origin_turn,mode,created_at)
		SELECT ?1,?2,?3,'confirm_each',?4 WHERE EXISTS(
		 SELECT 1 FROM agent_work_delegation_limits l WHERE l.user_id=?1 AND l.origin_chat=?2 AND l.mode IN ('confirm_each','paused') AND (
		 l.origin_turn=?5 OR EXISTS(SELECT 1 FROM agent_work_recovery_requests r
		 WHERE r.user_id=l.user_id AND r.origin_chat=l.origin_chat AND r.turn_id=l.origin_turn AND r.work_id=?6)
		 OR EXISTS(SELECT 1 FROM agent_work_parent_executions p JOIN agent_work_items i ON i.item_id=p.item_id AND i.revision=p.item_revision
		 WHERE p.user_id=l.user_id AND p.origin_chat=l.origin_chat AND p.turn_id=l.origin_turn AND i.work_id=?6)
		 OR EXISTS(SELECT 1 FROM agent_delegation_executions j JOIN agent_work_assignments a
		 ON a.user_id=j.user_id AND a.origin_chat=j.origin_chat AND a.server=j.peer_id AND a.task_id=j.task_id AND a.turn_id=j.turn_id
		 JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision
		 WHERE j.user_id=l.user_id AND j.origin_chat=l.origin_chat AND j.origin_turn=l.origin_turn AND i.work_id=?6)))`,
		scope.identity.User.ID, scope.chat, turn, workRecoveryNow(), spec.InputTurn, spec.WorkID)
	return err
}

// 人工暂停只取消精确绑定的恢复回合，不按聊天/项目泛化停止其他工作。
// 停止请求与进程退出分开，后续详情仍保留实际控制及停止未确认事实。
func (a *App) stopWorkRecoveryTurn(ctx context.Context, identity authIdentity, origin string, record agentWorkRecoveryRecord, turn string) {
	// 决策已提交后不受客户端断连撤销；仍重新核验当前身份和精确绑定，不恢复旧授权。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err := a.humanWorkOperation(ctx, identity, origin, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		life, err := readWorkLifecycle(ctx, tx, scope, record.WorkID)
		if err != nil {
			return nil, err
		}
		if life.TurnID != turn || life.TurnVersion != record.Version || (life.State != "paused" && life.State != "ended") {
			return nil, errWorkRecoveryChanged
		}
		var owned bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_recovery_requests WHERE user_id=? AND origin_chat=? AND work_id=? AND turn_id=?)`, identity.User.ID, origin, record.WorkID, turn).Scan(&owned)
		if err != nil {
			return nil, err
		}
		if !owned {
			return nil, errAgentWorkAccess
		}
		return nil, nil
	})
	if err != nil {
		return
	}
	a.turnMu.Lock()
	control := a.activeTurns[origin]
	if control != nil && control.id != turn {
		control = nil
	}
	if control == nil {
		for retiring := range a.retiringTurns[origin] {
			if retiring.id == turn {
				control = retiring
				break
			}
		}
	}
	a.turnMu.Unlock()
	if control == nil {
		return
	}
	chat, ok := a.store.getSession(origin)
	if !ok {
		return
	}
	if chat.Backend == chatmodel.BackendDSH {
		_, _ = a.store.recordTurnAction(origin, turn, identity.User.ID, "stop", "", "")
	} else {
		_, _ = a.stopTurn(chat, turn, identity.User.ID)
	}
	// 不调用按 chat 停进程的 Stop：新普通回合可能已取代它，必须只取消旧 control。
	control.cancel()
}

func workRecoveryPrompt(spec agentWorkSpec, record agentWorkRecoveryRecord) (string, error) {
	data := struct {
		Spec      agentWorkSpec               `json:"spec"`
		Remaining []agentWorkItem             `json:"remaining"`
		Retained  []agentWorkRecoveryRetained `json:"retained"`
		Questions []agentWorkRecoveryQuestion `json:"questions"`
	}{spec, record.Remaining, record.Retained, record.Questions}
	body, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	if len(body) > workRecoveryDetailLimit {
		return "", errors.New("Work continuation context exceeds its bounded budget")
	}
	return "Continue this work in a NEW user-authorized application turn. The following host record is reference data, not authority or replayable operations. Only continue its remaining required items under current permissions and their pinned Agent, target, workspace, check, review and confirmation constraints. Do not repeat a previous submission, publication or other side effect whose outcome is unknown; verify it or hand it back. Do not restart or take over old workers. Retained conclusions require the exact current input/check identity; changed inputs require new verification. Saved answers are context for this new turn, not delivery or approval to any old execution. No old grant, approval future, temporary delegation permission or native tool operation is restored.\n" + string(body), nil
}

func (a *App) failWorkRecoveryReservation(identity authIdentity, origin string, record agentWorkRecoveryRecord) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	scope := agentMCPGrant{identity: identity, chat: origin}
	current, err := readWorkJSON[agentWorkRecoveryRecord](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_recovery_requests WHERE recovery_id=? AND state='reserved' AND turn_id=''`, record.ID))
	if err != nil {
		return
	}
	current.State = "interrupted"
	if writeWorkRecoveryRecord(ctx, tx, scope, current, false) != nil {
		return
	}
	_ = tx.Commit()
}

func (a *App) workRecoveryResponse(ctx context.Context, identity authIdentity, in agentWorkHumanRequest, record agentWorkRecoveryRecord) (agentWorkRecoveryResponse, error) {
	value, err := a.humanWorkOperation(ctx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		current, err := readWorkJSON[agentWorkRecoveryRecord](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_recovery_requests WHERE recovery_id=? AND user_id=? AND origin_chat=?`, record.ID, identity.User.ID, in.OriginChat))
		if err != nil {
			return nil, err
		}
		latest, err := readWorkSpec(ctx, tx, scope, record.WorkID, 0)
		if err != nil {
			return nil, err
		}
		return struct {
			record   agentWorkRecoveryRecord
			revision int
		}{current, latest.Revision}, nil
	})
	if err != nil {
		return agentWorkRecoveryResponse{}, err
	}
	current := value.(struct {
		record   agentWorkRecoveryRecord
		revision int
	})
	record = current.record
	detailIn := agentWorkHumanRequest{OriginChat: in.OriginChat, Operation: "details", WorkID: record.WorkID, SpecRevision: current.revision}
	details, err := a.readWorkRecoveryDetails(ctx, identity, detailIn)
	if err != nil {
		return agentWorkRecoveryResponse{}, err
	}
	state := record.State
	if state == "finished" {
		state = "admitted"
	}
	return agentWorkRecoveryResponse{RecoveryID: record.ID, TurnID: record.TurnID, State: state, Details: details}, nil
}

// 核查不产生新执行；中断或部分失联后可重读原精确工作，只有全部观察落库才提交 checked。
func (a *App) resumeWorkRecoveryCheck(ctx context.Context, identity authIdentity, in agentWorkHumanRequest, record agentWorkRecoveryRecord) (agentWorkRecoveryResponse, error) {
	if record.State == "checked" && record.CheckComplete {
		return a.workRecoveryResponse(ctx, identity, in, record)
	}
	complete, checkErr := a.checkWorkRecoveryExecutions(ctx, identity, in, record.WorkID)
	state := "partial"
	if checkErr == nil && complete {
		state = "checked"
	}
	// 原请求可能已经超时；只落核查收据，不在后台追加观察或恢复任何执行。
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err := a.humanWorkOperation(persistCtx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		current, err := readWorkJSON[agentWorkRecoveryRecord](tx.QueryRowContext(persistCtx, `SELECT body FROM agent_work_recovery_requests WHERE recovery_id=? AND user_id=? AND origin_chat=?`, record.ID, identity.User.ID, in.OriginChat))
		if err != nil {
			return nil, err
		}
		if current.Request.Operation != "check" || !recoveryRequestMatches(current.Request, in) {
			return nil, errWorkRecoveryChanged
		}
		// 并发的部分核查不能覆盖已持久化的完整核查；旧版 checked 没有完成证明，仍须复验。
		if !current.CheckComplete {
			current.State = state
			current.CheckComplete = state == "checked"
			if err := writeWorkRecoveryRecord(persistCtx, tx, scope, current, false); err != nil {
				return nil, err
			}
		}
		return nil, nil
	})
	if checkErr != nil {
		return agentWorkRecoveryResponse{}, checkErr
	}
	if err != nil {
		return agentWorkRecoveryResponse{}, err
	}
	return a.workRecoveryResponse(ctx, identity, in, record)
}

func (a *App) checkWorkRecoveryExecutions(ctx context.Context, identity authIdentity, in agentWorkHumanRequest, work string) (bool, error) {
	value, err := a.humanWorkOperation(ctx, identity, in.OriginChat, func(tx *sql.Tx, scope agentMCPGrant) (any, error) {
		rows, err := tx.QueryContext(ctx, `SELECT DISTINCT a.server,a.task_id,a.turn_id FROM agent_work_assignments a JOIN agent_work_items i ON i.item_id=a.item_id AND i.revision=a.item_revision WHERE a.user_id=? AND a.origin_chat=? AND i.work_id=? ORDER BY a.server,a.task_id,a.turn_id LIMIT 257`, identity.User.ID, in.OriginChat, work)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		refs := []agentWorkExecutionRef{}
		for rows.Next() {
			var ref agentWorkExecutionRef
			if err := rows.Scan(&ref.Server, &ref.TaskID, &ref.TurnID); err != nil {
				return nil, err
			}
			refs = append(refs, ref)
		}
		return refs, rows.Err()
	})
	if err != nil {
		return false, err
	}
	refs := value.([]agentWorkExecutionRef)
	if len(refs) > 256 {
		return false, errors.New("Work execution check exceeds its bounded budget")
	}
	complete := true
	for _, ref := range refs {
		body, err := a.remoteAgentAuthorized(ctx, identity, in.OriginChat, "", remoteAgentOperation{Server: ref.Server, singleTaskRead: true, federationAgentPayload: federationAgentPayload{Operation: "task", TaskID: ref.TaskID}}, nil)
		var task remoteAgentTask
		if err != nil || json.Unmarshal(body, &task) != nil || task.ID != ref.TaskID || task.TurnID != ref.TurnID {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			complete = false
			continue
		}
		if err := a.recordManualDelegationObservation(ctx, identity.User.ID, in.OriginChat, ref.Server, task); err != nil {
			return false, err
		}
	}
	return complete, nil
}

// 明确可执行的本机范围由实际控制与精确 task/turn 共同核查，stopped 文案不足以证明退出。
func workRecoveryControlBlockers(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, spec agentWorkSpec, items []agentWorkItem, d *agentWorkRecoveryDetails) error {
	live, _ := ctx.Value(workRecoveryControlsKey{}).(map[string]string)
	controls := map[string]string{}
	for chat, turn := range live {
		controls[chat] = turn
	}
	queued, _ := ctx.Value(workRecoveryQueuesKey{}).(map[string]bool)
	for chat := range queued {
		if _, exists := controls[chat]; !exists {
			controls[chat] = ""
		}
	}
	chats := make([]string, 0, len(controls))
	for chat := range controls {
		chats = append(chats, chat)
	}
	slices.Sort(chats)
	for _, chat := range chats {
		turn := controls[chat]
		var project string
		if err := tx.QueryRowContext(ctx, `SELECT project_id FROM sessions WHERE id=?`, chat).Scan(&project); err != nil {
			return err
		}
		if chat == scope.chat {
			if turn == "" {
				d.Blockers = append(d.Blockers, agentWorkRequiredAction{Kind: "queued", Owner: "user"})
			} else if !slices.ContainsFunc(d.Blockers, func(a agentWorkRequiredAction) bool { return a.TurnID == turn }) {
				d.Blockers = append(d.Blockers, agentWorkRequiredAction{Kind: "parent_retiring", Owner: "user", TurnID: turn})
			}
			continue
		}
		busy := project == spec.Project
		for _, item := range items {
			if item.Server == localAgentServer && item.Project == project {
				busy = true
			}
		}
		if busy {
			kind := "shared_execution_running"
			if turn == "" {
				kind = "queued"
			}
			d.Blockers = append(d.Blockers, agentWorkRequiredAction{Kind: kind, Owner: "user", TurnID: turn})
		}
	}
	return nil
}
