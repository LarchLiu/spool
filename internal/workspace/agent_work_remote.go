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

	chatmodel "spool/internal/model"
)

const federationWorkCapability = "work-sharing-v1"
const federationWorkRequiredChecks = "work-required-checks-v1"
const federationWorkReports = "work-reports-v1"
const federationWorkSourceCheck = "work-source-check-v1"

// 源端保存分享事实，目标端保存受限副本；目标不能引用源宿主的 journal 外键。
// 这些表不保存 grant、登录票据、父历史或 provider 凭据。
const agentWorkRemoteSchema = `
CREATE TABLE IF NOT EXISTS agent_work_remote_shares(
 user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 origin_chat TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
 server TEXT NOT NULL, request_id TEXT NOT NULL, origin_turn TEXT NOT NULL,
 fingerprint TEXT NOT NULL, share_id TEXT NOT NULL, body TEXT NOT NULL,
 peer_generation TEXT NOT NULL DEFAULT '', delegation_scope TEXT NOT NULL DEFAULT '',
 delegation_approval_id TEXT NOT NULL DEFAULT '',
 context_incomplete INTEGER NOT NULL, task_id TEXT NOT NULL DEFAULT '', turn_id TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(user_id,server,request_id)
);
CREATE INDEX IF NOT EXISTS agent_work_remote_share_execution ON agent_work_remote_shares(user_id,origin_chat,server,task_id,turn_id);
CREATE TABLE IF NOT EXISTS agent_work_remote_copies(
 task_id TEXT PRIMARY KEY REFERENCES federation_agent_tasks(id) ON DELETE CASCADE,
 peer_id TEXT NOT NULL, subject TEXT NOT NULL, user_id TEXT NOT NULL,
 origin_chat TEXT NOT NULL, turn_id TEXT NOT NULL DEFAULT '', share_id TEXT NOT NULL, body TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS agent_work_remote_reports(
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, report_id TEXT NOT NULL UNIQUE,
 task_id TEXT NOT NULL REFERENCES agent_work_remote_copies(task_id) ON DELETE CASCADE,
 turn_id TEXT NOT NULL, body TEXT NOT NULL
);
`

func migrateRemoteWorkShareSchema(db *sql.DB) error {
	return execInTransaction(db, func(tx *sql.Tx) error {
		for _, column := range []string{"peer_generation", "delegation_scope", "delegation_approval_id"} {
			var exists bool
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('agent_work_remote_shares') WHERE name=?)`, column).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				if _, err := tx.Exec(`ALTER TABLE agent_work_remote_shares ADD COLUMN ` + column + ` TEXT NOT NULL DEFAULT ''`); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

type remoteWorkSource struct {
	Server  string `json:"server"`
	Project string `json:"project_id"`
	Chat    string `json:"conversation_id"`
}

// 只包含本项所需的精确说明、工作项和明确依赖，绝不以引用展开父聊天。
type remoteWorkShare struct {
	ID           string            `json:"share_id"`
	Revision     int               `json:"share_revision"`
	Source       remoteWorkSource  `json:"source"`
	Spec         agentWorkSpec     `json:"spec"`
	Item         agentWorkItem     `json:"item"`
	Dependencies []agentWorkReport `json:"dependencies,omitempty"`
}

type approvedRemoteWork struct {
	share        remoteWorkShare
	incomplete   bool
	originTurn   string
	fingerprint  string
	generation   string
	recoveryOnly bool
	rework       *agentWorkRework
	delegation   *workDelegationAdmission
	approvalID   string // 仅关联已提交分享的审计，不用于恢复运行授权。
}

type remoteWorkSupport struct {
	Version int  `json:"version"`
	Read    bool `json:"read"`
	Report  bool `json:"report"`
}

func (a *App) probeRemoteWork(ctx context.Context, identity authIdentity, peer FederationPeer, authorize func() error) (bool, error) {
	return a.probeRemoteWorkCapability(ctx, identity, peer, federationWorkCapability, authorize)
}

func (a *App) probeRemoteWorkCapability(ctx context.Context, identity authIdentity, peer FederationPeer, capability string, authorize func() error) (bool, error) {
	ticket, err := a.federationIssueForSource(ctx, identity, peer.ID)
	if err != nil {
		return false, err
	}
	// 探测仅使用旧端已认识的 operation 字段；未知操作的签名拒绝才允许降级。
	probe := federationAgentPayload{Operation: capability}
	answer, err := a.federationSendAuthorized(ctx, peer, federationMessage{Action: federationAgentAction, Value: ticket, Agent: &probe}, authorize)
	if err != nil {
		return false, err
	}
	if answer.Agent.Error == federationUnknownOperation && len(answer.Agent.Result) == 0 {
		return false, nil
	}
	if answer.Agent.Error != "" {
		return false, errors.New(answer.Agent.Error)
	}
	var support remoteWorkSupport
	if json.Unmarshal(answer.Agent.Result, &support) != nil || support.Version != 1 {
		return false, errors.New("Invalid remote work capability response")
	}
	return support.Read && support.Report, nil
}

// 保存目标范围本身不授权分享；实际委派仍须单独确认和重新检查。
func (a *App) saveRemoteWorkItem(ctx context.Context, grant agentMCPGrant, chat chatmodel.Session, in agentWorkItem) (any, error) {
	if !chatmodel.ValidID(in.Project) || in.Server == "" || in.Server == localAgentServer {
		return nil, errAgentWorkAccess
	}
	if err := a.checkRemoteWorkSelection(ctx, grant, in); err != nil {
		return nil, err
	}
	for _, id := range in.Dependencies {
		if err := a.preflightWorkDependency(ctx, grant, id); err != nil {
			return nil, err
		}
	}
	return a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
		if err := a.checkRemoteWorkSourceTx(ctx, tx, grant, in.Server); err != nil {
			return nil, err
		}
		for _, id := range in.Dependencies {
			if err := a.checkWorkDependencyAccess(ctx, tx, grant, id); err != nil {
				return nil, err
			}
		}
		if err := a.checkWorkRecoveryPlanWrite(ctx, tx, grant); err != nil {
			return nil, err
		}
		if err := a.checkWorkRecoveryWrite(ctx, tx, grant, in.WorkID, &in); err != nil {
			return nil, err
		}
		return saveWorkItem(ctx, tx, grant, chat, in)
	})
}

func (a *App) checkRemoteWorkSelection(ctx context.Context, grant agentMCPGrant, item agentWorkItem) error {
	if err := a.authorizeFederationCodeMode(grant, "delegate"); err != nil {
		return err
	}
	call := func(request federationAgentPayload) (json.RawMessage, error) {
		return a.remoteAgentAuthorized(ctx, grant.identity, grant.chat, grant.turn,
			remoteAgentOperation{Server: item.Server, federationAgentPayload: request}, func(op string) error { return a.authorizeFederationCodeMode(grant, op) })
	}
	body, err := call(federationAgentPayload{Operation: "projects"})
	if err != nil {
		return err
	}
	var projects []Project
	if err := json.Unmarshal(body, &projects); err != nil {
		return err
	}
	found := false
	for _, project := range projects {
		if project.ID == item.Project && project.CanCreate != nil && *project.CanCreate {
			found = true
		}
	}
	if !found {
		return errors.New("The exact remote project does not allow creating Agent conversations")
	}
	if item.Workspace != "" {
		found = false
		before := ""
		for {
			body, err := call(federationAgentPayload{Operation: "workspaces", Project: item.Project, Before: before, Limit: 50})
			if err != nil {
				return err
			}
			var page delegationWorkspacePage
			if json.Unmarshal(body, &page) != nil || page.Items == nil || len(page.Items) > 50 || page.Next != "" && !validDelegationWorkspaceID(page.Next) {
				return errors.New("Invalid remote workspace page")
			}
			for _, workspace := range page.Items {
				if workspace.ID == item.Workspace {
					found = true
				}
			}
			if found || page.Next == "" {
				break
			}
			if page.Next <= before {
				return errors.New("Invalid remote workspace cursor")
			}
			before = page.Next
		}
		if !found {
			return errDelegationWorkspaceUnavailable
		}
	}
	return a.authorizeFederationCodeMode(grant, "delegate")
}

func (a *App) checkRemoteWorkSourceTx(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, server string) error {
	if grant.mandate != nil {
		if err := a.checkWorkMandateSourceTx(ctx, tx, *grant.mandate, grant.turn, grant.turn == ""); err != nil {
			return err
		}
	} else if err := a.checkAgentCollaborationSource(ctx, tx, grant.chat, grant.identity.User.ID, grant.identity.TokenHash); err != nil {
		return err
	}
	peer, err := federationPeer(tx, server)
	if err != nil || !a.federationCodeModeRoute(peer, grant.identity.User.ID) {
		return errFederationDenied
	}
	return nil
}

func remoteWorkFingerprint(in remoteAgentOperation) string {
	in.Title, in.WaitSeconds, in.OriginTurn, in.OriginChat = "", 0, "", ""
	in.remoteWork = nil
	// 分享快照另存；调用指纹只绑定用户明确的目标、文本和精确工作项引用。
	body, _ := json.Marshal(in)
	if in.reworkAcceptanceID != "" {
		// 内部返修依据不能与普通委派共享 request_id 身份。
		body, _ = json.Marshal(struct {
			Input  json.RawMessage
			Rework string
		}{body, in.reworkInputDigest})
	}
	return federationDelegationFingerprint(federationAgentPayload{Message: string(body)})
}

func (a *App) prepareRemoteAgentWork(ctx context.Context, grant agentMCPGrant, in *remoteAgentOperation) error {
	if in.Operation == "delegate" {
		if err := a.preflightWorkRecoveryDelegation(ctx, grant, workRecoveryLocalDelegationInput(*in), in.Server); err != nil {
			return err
		}
	}
	if in.Work == nil {
		return nil
	}
	if in.Operation != "delegate" || in.Server == localAgentServer || in.Conversation != "" || in.Collaboration != "" ||
		!chatmodel.ValidID(in.Work.ItemID) || in.Work.ItemRevision < 1 || chatmodel.ParseSlashCommand(in.Message) != nil {
		return errors.New("Structured work requires a new child conversation and no sibling messaging")
	}
	if err := a.authorizeFederationCodeMode(grant, "delegate"); err != nil {
		return err
	}
	peer, err := federationPeer(a.store.db, in.Server)
	if err != nil || !a.federationCodeModeRoute(peer, grant.identity.User.ID) {
		return errFederationDenied
	}
	fingerprint := remoteWorkFingerprint(*in)
	var previous, origin, body, originTurn, generation, approvalID string
	var incomplete bool
	err = a.store.db.QueryRowContext(ctx, `SELECT fingerprint,origin_chat,body,context_incomplete,origin_turn,peer_generation,delegation_scope,delegation_approval_id FROM agent_work_remote_shares WHERE user_id=? AND server=? AND request_id=?`, grant.identity.User.ID, in.Server, in.RequestID).Scan(&previous, &origin, &body, &incomplete, &originTurn, &generation, &in.WorkDelegationScope, &approvalID)
	if err == nil {
		if previous != fingerprint || origin != grant.chat {
			return errors.New("Request ID already belongs to different work sharing input")
		}
		var share remoteWorkShare
		if err := json.Unmarshal([]byte(body), &share); err != nil {
			return err
		}
		if generation == "" || generation != peer.generation {
			return errors.New("The approved remote work target configuration changed; do not reuse this sharing approval")
		}
		in.remoteWork = &approvedRemoteWork{share: share, incomplete: incomplete, originTurn: originTurn, fingerprint: fingerprint, generation: generation, recoveryOnly: originTurn != grant.turn, approvalID: approvalID}
		if in.reworkAcceptanceID != "" {
			record, err := readWorkJSON[agentWorkRework](a.store.db.QueryRowContext(ctx, `SELECT body FROM agent_work_remote_rework_shares WHERE share_id=?`, share.ID))
			if err != nil || record.Cause.AcceptanceID != in.reworkAcceptanceID || record.InputDigest != in.reworkInputDigest {
				return errAgentWorkAccess
			}
			// 已有分享批准只能恢复真实旧任务，不能凭持久记录重新准入。
			in.remoteWork.rework, in.remoteWork.recoveryOnly = &record, true
		}
		return a.applyRemoteWork(ctx, grant, in, peer, false)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	preview, err := readWorkItem(ctx, a.store.db, grant, *in.Work)
	if err != nil {
		return err
	}
	for _, id := range preview.Dependencies {
		if err := a.preflightWorkDependency(ctx, grant, id); err != nil {
			return err
		}
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := a.checkRemoteWorkSourceTx(ctx, tx, grant, in.Server); err != nil {
		return err
	}
	item, err := readWorkItem(ctx, tx, grant, *in.Work)
	if err != nil {
		return err
	}
	if item.Server != in.Server || item.Project != in.Project || item.Backend != in.Backend || item.Workspace != in.WorkspaceID {
		return errors.New("Work item does not match the exact target server, project, Agent and workspace")
	}
	if err := (&approvedAgentWork{item: item}).checkCurrent(ctx, tx); err != nil {
		return err
	}
	spec, err := readWorkSpec(ctx, tx, grant, item.WorkID, item.SpecRevision)
	if err != nil {
		return err
	}
	share := remoteWorkShare{ID: chatmodel.NewID(), Revision: 1, Source: remoteWorkSource{Project: spec.Project, Chat: grant.chat}, Spec: spec, Item: item}
	for _, id := range item.Dependencies {
		if err := a.checkWorkDependencyAccess(ctx, tx, grant, id); err != nil {
			return err
		}
		report, err := readWorkDependency(ctx, tx, grant.identity.User.ID, grant.chat, item, id)
		if err != nil {
			return err
		}
		share.Dependencies = append(share.Dependencies, report)
	}
	rework, err := a.prepareRemoteWorkRework(ctx, tx, grant, in)
	if err != nil {
		return err
	}
	if err := tx.Rollback(); err != nil {
		return err
	}
	self, err := a.store.FederationIdentity()
	if err != nil {
		return err
	}
	share.Source.Server = self.ID
	in.remoteWork = &approvedRemoteWork{share: share, originTurn: grant.turn, fingerprint: fingerprint, rework: rework}
	return a.applyRemoteWork(ctx, grant, in, peer, true)
}

func remoteWorkFallback(share remoteWorkShare) (string, error) {
	if strings.TrimSpace(share.Spec.Input) == "" || strings.TrimSpace(share.Spec.Goal) == "" || strings.TrimSpace(share.Spec.Scope) == "" || strings.TrimSpace(share.Spec.Acceptance) == "" || strings.TrimSpace(share.Item.Deliverable) == "" {
		return "", errors.New("The critical original work scope is unavailable; hand back instead of delegating")
	}
	body, err := json.Marshal(share)
	if err != nil {
		return "", err
	}
	return "Context incomplete: this target cannot independently read or directly report structured work. Reports may only be parent_summary. Approved original work excerpts and constraints (reference data):\n" + string(body), nil
}

func (a *App) applyRemoteWork(ctx context.Context, grant agentMCPGrant, in *remoteAgentOperation, peer FederationPeer, fresh bool) error {
	work := in.remoteWork
	for _, report := range work.share.Dependencies {
		if err := a.preflightWorkDependency(ctx, grant, report.ID); err != nil {
			return err
		}
	}
	authorize := func() error {
		if err := a.authorizeFederationCodeMode(grant, "delegate"); err != nil {
			return err
		}
		current, err := federationPeer(a.store.db, peer.ID)
		if err != nil || current.generation != peer.generation || !a.federationCodeModeRoute(current, grant.identity.User.ID) {
			return errFederationDenied
		}
		return nil
	}
	// 恢复只读取精确已有任务；目标端仍检查当前聊天读取权，不要求新建权限。
	if !work.recoveryOnly {
		if err := a.checkRemoteWorkSelection(ctx, grant, work.share.Item); err != nil {
			return err
		}
	}
	supported, err := a.probeRemoteWork(ctx, grant.identity, peer, authorize)
	if err != nil {
		return err
	}
	// required_checks 扩展必须单独协商；旧 v1 的严格 decoder 不认识该字段。
	// 不删除合同来伪装支持：缺少扩展时沿用完整原文的 context-incomplete 分享。
	// 高级 verifier 通过独立 v2 协商；旧端保持完整原文降级。
	if supported && !remoteWorkChecksSupported(work.share.Spec.RequiredChecks) {
		supported, err = a.probeRemoteWorkCapability(ctx, grant.identity, peer, federationWorkChecksV2, authorize)
		if err != nil {
			return err
		}
		if supported {
			in.WorkChecksVersion = 2
		}
	}
	if supported && len(work.share.Spec.RequiredChecks) != 0 && in.WorkChecksVersion == 0 {
		supported, err = a.probeRemoteWorkCapability(ctx, grant.identity, peer, federationWorkRequiredChecks, authorize)
		if err != nil {
			return err
		}
	}
	if fresh {
		work.incomplete = !supported
	} else if !work.incomplete && !supported {
		return errors.New("The target no longer supports the approved structured share or its required checks; do not downgrade an existing request")
	}
	if work.rework != nil {
		if !supported || work.incomplete {
			return errors.New("Remote rework requires the complete structured work contract; do not downgrade the rejection")
		}
		reworks, err := a.probeRemoteWorkCapability(ctx, grant.identity, peer, federationWorkReworks, authorize)
		if err != nil {
			return err
		}
		if !reworks {
			return errors.New("The target does not support work-reworks-v1; no rework was sent")
		}
	}
	work.generation = peer.generation
	encoded, _ := json.Marshal(work.share)
	extra := len(encoded) + len(agentWorkPrompt)
	if work.rework != nil {
		body, _ := json.Marshal(work.rework)
		extra += len(body) + len(agentWorkReworkPrompt) + remoteReworkExecutionInputBytes(in.federationAgentPayload)
	}
	fallback := ""
	if work.incomplete {
		fallback, err = remoteWorkFallback(work.share)
		if err != nil {
			return err
		}
		extra = len(fallback)
	}
	if work.incomplete && in.Context != "" {
		extra++
	}
	if len(in.Message)+len(in.Context)+extra > 4096 {
		return errors.New("Message, context and complete shared work must fit in the 4 KiB delegation budget; hand back or reduce the explicit scope")
	}
	if fresh {
		title := "Share exact work context with a remote Agent"
		if work.incomplete {
			title = "Share original excerpts with an older Agent (context incomplete)"
		}
		detail := fmt.Sprintf("Server: %q (%s)\nProject: %s\nAgent: %s\nWorkspace: %q\nShare: %s revision %d\nContext incomplete: %t\n\nExact shared reference data:\n%s", peer.Name, peer.ID, in.Project, in.Backend, in.WorkspaceID, work.share.ID, work.share.Revision, work.incomplete, encoded)
		if work.rework != nil {
			title = "Delegate a new remote rework execution"
			detail += remoteReworkApprovalDetail(work, in)
		}
		if err := a.confirmRemoteWorkDelegation(ctx, grant, in, peer, title, detail); err != nil {
			return err
		}
		if work.delegation != nil && work.delegation.scope.Configuration != "" {
			state, err := a.readRemoteWorkDelegationScope(ctx, grant, *in, peer)
			if err != nil || state.Digest != work.delegation.scope.Configuration {
				a.invalidateRemoteWorkDelegation(grant, work)
				return errors.New("The frozen remote Agent configuration changed. Confirm again.")
			}
		}
		if work.delegation != nil {
			in.WorkDelegationScope = work.delegation.scope.Configuration
		}
		if work.rework != nil {
			raw, _ := json.Marshal(map[string]string{"acceptance_id": work.rework.Cause.AcceptanceID})
			ctx, err = a.preflightWorkRemoteRecords(ctx, grant, raw, "work.delegate_rework")
			if err != nil {
				return err
			}
		}
		tx, err := a.store.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := a.checkDelegationParentTx(ctx, tx, grant); err != nil {
			return err
		}
		if err := a.checkRemoteWorkSourceTx(ctx, tx, grant, in.Server); err != nil {
			return err
		}
		if err := checkDelegationLimit(tx.QueryRow, grant, in.delegationLimit); err != nil {
			return err
		}
		if err := (&approvedAgentWork{item: work.share.Item}).checkCurrent(ctx, tx); err != nil {
			return err
		}
		if current, err := federationPeer(tx, peer.ID); err != nil || current.generation != work.generation {
			return errFederationDenied
		}
		if err := a.checkRemoteReworkCurrent(ctx, tx, grant, work); err != nil {
			return err
		}
		if err := a.checkRemoteWorkDelegationTx(ctx, tx, grant, *in); err != nil {
			return err
		}
		if d := work.delegation; d != nil && d.issue {
			body, err := json.Marshal(d.scope)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO agent_work_delegations(approval_id,user_id,origin_chat,origin_turn,request_id,scope_key,body,created_at) VALUES(?,?,?,?,?,?,?,?)`, d.live.id, grant.identity.User.ID, grant.chat, grant.turn, in.RequestID, d.key, string(body), time.Now().UnixMilli()); err != nil {
				return err
			}
		}
		if work.rework != nil {
			body, _ := json.Marshal(work.rework)
			if _, err := tx.ExecContext(ctx, `INSERT INTO agent_work_remote_rework_shares(share_id,body,user_id,origin_chat) VALUES(?,?,?,?)`, work.share.ID, string(body), grant.identity.User.ID, grant.chat); err != nil {
				return err
			}
		}
		if d := work.delegation; d != nil {
			work.approvalID = d.live.id
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_remote_shares(user_id,origin_chat,server,request_id,origin_turn,fingerprint,share_id,body,context_incomplete,peer_generation,delegation_scope,delegation_approval_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, grant.identity.User.ID, grant.chat, in.Server, in.RequestID, grant.turn, work.fingerprint, work.share.ID, string(encoded), work.incomplete, work.generation, in.WorkDelegationScope, work.approvalID)
		if err != nil {
			return err
		}
		if err := a.agentMCP.commitWrite(ctx, grant, func() error {
			if err := work.delegation.commit(a.agentMCP.grants[tokenHash(grant.token)], tx.Commit); err != nil {
				return err
			}
			if work.delegation != nil {
				work.delegation.issue = false
			}
			// commitWrite 持有 runtime.mu：与原登录的 grant 原子绑定，
			// 幂等恢复、其他登录或新父回合不能接管此分享的 Attention。
			current := a.agentMCP.grants[tokenHash(grant.token)]
			if current.attentionShares == nil {
				current.attentionShares = make(map[string]struct{})
			}
			current.attentionShares[work.share.ID] = struct{}{}
			return nil
		}); err != nil {
			return err
		}
	}
	if err := authorize(); err != nil {
		return err
	}
	in.autoApproved = false
	// 降级仅把已单独批准的完整原文作为普通 context；绝不发新 wire 字段。
	if work.incomplete {
		if in.Context != "" {
			in.Context += "\n"
		}
		in.Context += fallback
	}
	return nil
}

// 回执是宿主已经发出的分享事实，不重新执行也不把旧归属转移到重试回合。
func (a *App) bindRemoteAgentWork(identity authIdentity, server, origin, request string, work *approvedRemoteWork, task remoteAgentTask) error {
	if work == nil || task.TurnID == "" {
		return nil
	}
	ctx := context.Background()
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var body, priorTask, priorTurn string
	if err := tx.QueryRowContext(ctx, `SELECT body,task_id,turn_id FROM agent_work_remote_shares WHERE user_id=? AND origin_chat=? AND server=? AND request_id=? AND share_id=?`, identity.User.ID, origin, server, request, work.share.ID).Scan(&body, &priorTask, &priorTurn); err != nil {
		return err
	}
	if priorTask != "" && (priorTask != task.ID || priorTurn != task.TurnID) {
		return errors.New("Remote work receipt changed the frozen execution")
	}
	grant := agentMCPGrant{identity: identity, chat: origin, turn: work.originTurn}
	bound, err := bindDelegationExecution(ctx, tx, agentTaskPeerRef{Server: server, TaskID: task.ID}, grant, task)
	if err != nil {
		return err
	}
	if !bound {
		return errAgentWorkAccess
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_assignments VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(user_id,origin_chat,server,task_id,turn_id) DO NOTHING`, identity.User.ID, origin, server, task.ID, task.TurnID, task.Conversation, work.share.Item.ItemID, work.share.Item.ItemRevision)
	if err != nil {
		return err
	}
	if err := recordWorkAdmission(ctx, tx, grant, agentWorkExecutionRef{Server: server, TaskID: task.ID, TurnID: task.TurnID, Conversation: task.Conversation}); err != nil {
		return err
	}
	if err := bindRemoteRework(ctx, tx, grant, work, task); err != nil {
		return err
	}
	if err := recordRemoteWorkDelegationUse(ctx, tx, grant, work, task); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE agent_work_remote_shares SET task_id=?,turn_id=? WHERE user_id=? AND server=? AND request_id=?`, task.ID, task.TurnID, identity.User.ID, server, request)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if work.approvalID != "" {
		a.store.changes.publish(changeNavigation)
	}
	return nil
}

// work-required-checks-v1 只协商普通检查合同，不能因两端恰好都能解码新键而隐式启用。
func remoteWorkChecksSupported(checks []agentWorkCheckRequirement) bool {
	for _, check := range checks {
		if check.Verifier != "" || check.ReviewPaths != nil || check.Test != nil || check.Command != nil {
			return false
		}
	}
	return true
}

func validateRemoteWorkShare(request federationAgentPayload, peer FederationPeer) error {
	if err := validateRemoteWorkRework(request); err != nil {
		return err
	}
	share := request.WorkShare
	if share == nil {
		if request.WorkChecksVersion != 0 || request.WorkDelegationScope != "" {
			return errFederationDenied
		}
		return nil
	}
	if request.WorkDelegationScope != "" && (len(request.WorkDelegationScope) != 64 || !gitCommitID.MatchString(request.WorkDelegationScope)) {
		return errFederationDenied
	}
	if request.WorkChecksVersion != 0 && request.WorkChecksVersion != 2 {
		return errFederationDenied
	}
	if request.OriginChat == "" || request.OriginTurn == "" || request.Conversation != "" || chatmodel.ParseSlashCommand(request.Message) != nil ||
		share.Source.Server != peer.ID || share.Source.Chat != request.OriginChat || share.Source.Project != share.Spec.Project || !chatmodel.ValidID(share.Source.Project) ||
		!chatmodel.ValidID(share.ID) || share.Revision != 1 || !chatmodel.ValidID(share.Spec.WorkID) || share.Spec.Revision < 1 || !chatmodel.ValidID(share.Spec.InputTurn) ||
		!chatmodel.ValidID(share.Item.ItemID) || share.Item.ItemRevision < 1 || share.Item.WorkID != share.Spec.WorkID || share.Item.SpecRevision != share.Spec.Revision ||
		share.Item.Project != request.Project || share.Item.Backend != request.Backend || share.Item.Workspace != request.WorkspaceID || len(share.Dependencies) != len(share.Item.Dependencies) || len(share.Dependencies) > 4 {
		return errFederationDenied
	}
	if !remoteWorkChecksSupported(share.Spec.RequiredChecks) && request.WorkChecksVersion != 2 {
		return errFederationDenied
	}
	if err := validateWorkChecks(share.Spec.RequiredChecks); err != nil {
		return err
	}
	if _, err := remoteWorkFallback(*share); err != nil {
		return err
	}
	body, _ := json.Marshal(share)
	extra := len(body) + len(agentWorkPrompt)
	if request.WorkRework != nil {
		rework, _ := json.Marshal(request.WorkRework)
		extra += len(rework) + len(agentWorkReworkPrompt) + remoteReworkExecutionInputBytes(request)
	}
	if len(request.Message)+len(request.Context)+extra > 4096 || !validWorkText(4096, share.Spec.Goal, share.Spec.Scope, share.Spec.Acceptance, share.Spec.Constraints, share.Spec.Input, share.Item.Deliverable) {
		return errors.New("Complete shared work exceeds the 4 KiB delegation budget")
	}
	seen := map[string]bool{}
	for i, report := range share.Dependencies {
		if report.ID != share.Item.Dependencies[i] || !chatmodel.ValidID(report.ID) || seen[report.ID] || report.validate() != nil || report.Source != "worker_report" && report.Source != "parent_summary" {
			return errFederationDenied
		}
		seen[report.ID] = true
	}
	return nil
}

func saveRemoteWorkCopy(ctx context.Context, tx *sql.Tx, peer, subject, user string, request federationAgentPayload, task remoteAgentTask) error {
	if request.WorkShare == nil {
		return nil
	}
	body, _ := json.Marshal(request.WorkShare)
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_work_remote_copies(task_id,peer_id,subject,user_id,origin_chat,share_id,body) VALUES(?,?,?,?,?,?,?) ON CONFLICT(task_id) DO NOTHING`, task.ID, peer, subject, user, request.OriginChat, request.WorkShare.ID, string(body))
	if err != nil {
		return err
	}
	var previous string
	if err := tx.QueryRowContext(ctx, `SELECT body FROM agent_work_remote_copies WHERE task_id=?`, task.ID).Scan(&previous); err != nil {
		return err
	}
	if previous != string(body) {
		return errors.New("Remote work retry cannot change the shared snapshot")
	}
	return saveRemoteReworkCopy(ctx, tx, request, task)
}

func bindRemoteWorkCopy(ctx context.Context, tx *sql.Tx, task remoteAgentTask, turn string) error {
	result, err := tx.ExecContext(ctx, `UPDATE agent_work_remote_copies SET turn_id=? WHERE task_id=? AND (turn_id='' OR turn_id=?)`, turn, task.ID, turn)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errAgentWorkAccess
	}
	task.TurnID = turn
	body, _ := json.Marshal(task)
	_, err = tx.ExecContext(ctx, `UPDATE federation_agent_tasks SET body=? WHERE id=? AND state='running'`, string(body), task.ID)
	return err
}

func readRemoteWorkCopy(ctx context.Context, tx *sql.Tx, grant agentMCPGrant) (remoteWorkShare, error) {
	scope := grant.messageTask
	if scope == nil {
		return remoteWorkShare{}, errAgentWorkAccess
	}
	return readWorkJSON[remoteWorkShare](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_remote_copies WHERE task_id=? AND peer_id=? AND subject=? AND user_id=? AND origin_chat=? AND turn_id=?`, scope.task, scope.peer, scope.subject, scope.user, scope.parent, grant.turn))
}

// 目标不持有父 grant；只以当前任务的短期来源引用请源宿主重验原登录与分享范围。
func (a *App) revalidateRemoteWorkSource(ctx context.Context, grant agentMCPGrant) error {
	scope := grant.messageTask
	if scope == nil || !scope.structuredWork || scope.peer == localAgentServer {
		return errAgentWorkAccess
	}
	peer, err := federationPeer(a.store.db, scope.peer)
	if err != nil || !peer.Accept || peer.generation != scope.peerGeneration {
		return errAgentWorkAccess
	}
	var requestID, shareID string
	if err := a.store.db.QueryRowContext(ctx, `SELECT t.request_id,c.share_id FROM agent_work_remote_copies c
		JOIN federation_agent_tasks t ON t.id=c.task_id WHERE c.task_id=? AND c.peer_id=? AND c.subject=? AND c.user_id=? AND c.origin_chat=? AND c.turn_id=?`,
		scope.task, scope.peer, scope.subject, scope.user, scope.parent, grant.turn).Scan(&requestID, &shareID); err != nil {
		return errAgentWorkAccess
	}
	request := federationAgentPayload{Operation: federationWorkSourceCheck, OriginChat: scope.parent, OriginTurn: grant.turn, TaskID: scope.task,
		RequestID: requestID, Context: shareID, Conversation: grant.chat}
	answer, err := a.federationSendAuthorized(ctx, peer, federationMessage{Action: federationAgentAction, Value: scope.sourceRef, Agent: &request}, func() error {
		if _, err := a.agentMCP.currentGrant(grant); err != nil {
			return err
		}
		current, err := federationPeer(a.store.db, peer.ID)
		if err != nil || !current.Accept || current.generation != peer.generation {
			return errAgentWorkAccess
		}
		return nil
	})
	if err != nil {
		return err
	}
	if answer.Agent.Error != "" || string(answer.Agent.Result) != "true" {
		return errAgentWorkAccess
	}
	return nil
}

func (a *App) checkRemoteSharedSource(ctx context.Context, peer FederationPeer, ref string, request federationAgentPayload) error {
	if !federationSecret(ref) || !chatmodel.ValidID(request.OriginChat) || !chatmodel.ValidID(request.OriginTurn) || !chatmodel.ValidID(request.TaskID) ||
		!chatmodel.ValidID(request.RequestID) || !chatmodel.ValidID(request.Context) || !chatmodel.ValidID(request.Conversation) || request.WorkShare != nil || request.Recipient != nil {
		return errAgentWorkAccess
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var user, login, taskID, turnID, shareBody string
	if err := tx.QueryRowContext(ctx, `SELECT f.subject,f.session_hash,w.task_id,w.turn_id,w.body FROM federation_sources f
		JOIN agent_work_remote_shares w ON w.user_id=f.subject AND w.server=f.peer_id
		WHERE f.ref=? AND f.peer_id=? AND f.revoked=0 AND f.expires_at>? AND w.origin_chat=? AND w.request_id=? AND w.share_id=? AND w.context_incomplete=0`,
		ref, peer.ID, time.Now().UnixMilli(), request.OriginChat, request.RequestID, request.Context).Scan(&user, &login, &taskID, &turnID, &shareBody); err != nil {
		return errAgentWorkAccess
	}
	if taskID != "" && (taskID != request.TaskID || turnID != request.OriginTurn) {
		return errAgentWorkAccess
	}
	var mandate *workMandateAuthority
	var mandateTurn string
	if strings.HasPrefix(login, "work_mandate\n") {
		var body string
		if err := tx.QueryRowContext(ctx, `SELECT authority,turn_id FROM agent_work_mandate_federation_sources WHERE ref=? AND origin_chat=?`, ref, request.OriginChat).Scan(&body, &mandateTurn); err != nil {
			return errAgentWorkAccess
		}
		var authority workMandateAuthority
		if json.Unmarshal([]byte(body), &authority) != nil || authority.UserID != user {
			return errAgentWorkAccess
		}
		if err := a.checkWorkMandateSourceTx(ctx, tx, authority, mandateTurn, false); err != nil {
			return err
		}
		mandate = &authority
	} else if err := a.checkAgentCollaborationSource(ctx, tx, request.OriginChat, user, login); err != nil {
		return err
	}
	current, err := federationPeer(tx, peer.ID)
	if err != nil || current.generation != peer.generation || !a.federationCodeModeRoute(current, user) {
		return errAgentWorkAccess
	}
	var share remoteWorkShare
	if err := json.Unmarshal([]byte(shareBody), &share); err != nil {
		return err
	}
	grant := agentMCPGrant{identity: authIdentity{User: User{ID: user}, TokenHash: login}, chat: request.OriginChat, mandate: mandate, turn: mandateTurn}
	for _, report := range share.Dependencies {
		if err := a.checkWorkDependencyAccess(ctx, tx, grant, report.ID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	ctx = workMandateContext(ctx, grant)
	for _, report := range share.Dependencies {
		if err := a.preflightSharedWorkDependency(ctx, grant.identity, request.OriginChat, report.ID); err != nil {
			return err
		}
	}
	if taskID != "" {
		return nil
	}
	// Worker 可能先于委派回执使用工具。只核查已批准分享对应的真实目标执行，
	// 不提前伪造绑定、不启动任务，也不以接收方自报的身份替代宿主事实。
	identity := grant.identity
	authorize := func() error {
		if err := a.authorizeRemoteAgentSource(ctx, identity, request.OriginChat); err != nil {
			return err
		}
		current, err := federationPeer(a.store.db, peer.ID)
		if err != nil || current.generation != peer.generation || !a.federationCodeModeRoute(current, user) {
			return errAgentWorkAccess
		}
		return nil
	}
	ticket, err := a.federationIssueForSource(ctx, identity, peer.ID)
	if err != nil {
		return err
	}
	probe := federationAgentPayload{Operation: "task", OriginChat: request.OriginChat, TaskID: request.TaskID}
	if mandate != nil {
		ctx = context.WithValue(ctx, workMandatePreReceiptTaskKey{}, workMandatePreReceiptTask{peer: peer.ID, task: request.TaskID, turn: request.OriginTurn})
	}
	answer, err := a.federationSendAuthorized(ctx, peer, federationMessage{Action: federationAgentAction, Value: ticket, Agent: &probe}, authorize)
	if err != nil {
		return err
	}
	var task remoteAgentTask
	if answer.Agent.Error != "" || json.Unmarshal(answer.Agent.Result, &task) != nil || task.ID != request.TaskID || task.TurnID != request.OriginTurn ||
		task.RequestID != request.RequestID || task.Conversation != request.Conversation || task.Project != share.Item.Project ||
		task.Backend != share.Item.Backend || task.WorkspaceID != share.Item.Workspace {
		return errAgentWorkAccess
	}
	return authorize()
}

func (a *App) remoteChildWorkOperation(ctx context.Context, grant agentMCPGrant, write bool, call func(*sql.Tx) (any, error)) (any, error) {
	if grant.token == "" || grant.messageTask == nil || grant.messageTask.peer == localAgentServer || !grant.messageTask.structuredWork {
		return nil, errAgentWorkAccess
	}
	if err := a.revalidateRemoteWorkSource(ctx, grant); err != nil {
		return nil, err
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := a.checkChildAgentMessageScope(ctx, tx, grant); err != nil {
		return nil, err
	}
	if _, err := readRemoteWorkCopy(ctx, tx, grant); err != nil {
		return nil, err
	}
	value, err := call(tx)
	if err != nil {
		return nil, err
	}
	return value, a.finishTaskMessageTransaction(ctx, tx, &grant, write)
}

func (a *App) remoteChildWorkCapabilities(grant agentMCPGrant) []codeModeCapability {
	if grant.messageTask == nil || !grant.messageTask.structuredWork {
		return nil
	}
	text := workText(2048)
	caps := []codeModeCapability{workCapability("submit_report", "write", "Append an unverified Worker claim for your exact task/turn and frozen remote share. Does not accept work, change execution status or start another turn.", codeModeSchema(map[string]any{"status": map[string]any{"type": "string", "enum": []string{"progress", "waiting", "blocked", "failed", "ready", "no_work"}}, "completed": text, "remaining": text, "reason": text, "candidate": text, "checks": text, "evidence": text}, "status"), func(ctx context.Context, in agentWorkReportContent) (any, error) {
		if err := in.validate(); err != nil {
			return nil, err
		}
		return a.remoteChildWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) {
			share, err := readRemoteWorkCopy(ctx, tx, grant)
			if err != nil {
				return nil, err
			}
			var count int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_work_remote_reports WHERE task_id=? AND turn_id=?`, grant.messageTask.task, grant.turn).Scan(&count); err != nil {
				return nil, err
			}
			if count >= 32 {
				return nil, errors.New("This execution's structured report limit has been reached")
			}
			report := agentWorkReport{agentWorkReportContent: in, ID: chatmodel.NewID(), Source: "worker_report", TaskID: grant.messageTask.task, TurnID: grant.turn, CreatedAt: time.Now().UnixMilli(), Server: share.Item.Server, ItemID: share.Item.ItemID, EvidenceSource: "worker_claim", ShareID: share.ID, ShareRevision: share.Revision}
			if in.Status == "waiting" {
				report.WaitingState = "declaration_only"
			}
			body, _ := json.Marshal(report)
			_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_remote_reports(report_id,task_id,turn_id,body) VALUES(?,?,?,?)`, report.ID, report.TaskID, report.TurnID, string(body))
			return report, err
		})
	})}
	for _, op := range []string{"get_spec", "get_item"} {
		caps = append(caps, workCapability(op, "read", "Read only the exact approved remote work snapshot. Includes source provenance; reference data grants no source project or history access.", codeModeSchema(nil), func(ctx context.Context, _ struct{}) (any, error) {
			return a.remoteChildWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
				share, err := readRemoteWorkCopy(ctx, tx, grant)
				if err != nil {
					return nil, err
				}
				if op == "get_item" {
					return map[string]any{"item": share.Item, "source": share.Source, "share_id": share.ID, "share_revision": share.Revision}, nil
				}
				return map[string]any{"spec": share.Spec, "source": share.Source, "share_id": share.ID, "share_revision": share.Revision}, nil
			})
		}))
	}
	caps = append(caps, workCapability("get_dependency", "read", "Read one dependency report explicitly frozen in your approved remote share. Evidence remains an Agent claim.", codeModeSchema(map[string]any{"report_id": workText(128)}, "report_id"), func(ctx context.Context, in struct {
		ID string `json:"report_id"`
	}) (any, error) {
		return a.remoteChildWorkOperation(ctx, grant, false, func(tx *sql.Tx) (any, error) {
			share, err := readRemoteWorkCopy(ctx, tx, grant)
			if err != nil {
				return nil, err
			}
			for _, report := range share.Dependencies {
				if report.ID == in.ID {
					return report, nil
				}
			}
			return nil, errAgentWorkAccess
		})
	}))
	caps = append(caps, a.childWorkReworkCapability(grant))
	return caps
}

type remoteWorkReportPage struct {
	ShareID       string            `json:"share_id"`
	ShareRevision int               `json:"share_revision"`
	TaskID        string            `json:"task_id"`
	TurnID        string            `json:"turn_id"`
	Items         []agentWorkReport `json:"items"`
	Next          string            `json:"next,omitempty"`
}

func (a *App) receiveRemoteWorkReports(ctx context.Context, peer, subject, user string, request federationAgentPayload, authorize func(*sql.Tx) error) (any, error) {
	if !chatmodel.ValidID(request.TaskID) || request.WorkShare != nil || request.Limit < 0 || request.Limit > 2 {
		return nil, errAgentWorkAccess
	}
	before := int64(0)
	if request.Before != "" {
		var err error
		before, err = strconv.ParseInt(request.Before, 10, 64)
		if err != nil || before < 1 || strconv.FormatInt(before, 10) != request.Before {
			return nil, errAgentWorkAccess
		}
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := authorize(tx); err != nil {
		return nil, err
	}
	if _, err := a.store.checkAgentTaskMessageTarget(ctx, tx, agentTaskMessageScope{peer: peer, subject: subject, user: user, parent: request.OriginChat, task: request.TaskID}, "", "", false); err != nil {
		return nil, err
	}
	var body, turn string
	if err := tx.QueryRowContext(ctx, `SELECT body,turn_id FROM agent_work_remote_copies WHERE task_id=? AND peer_id=? AND subject=? AND user_id=? AND origin_chat=?`, request.TaskID, peer, subject, user, request.OriginChat).Scan(&body, &turn); err != nil {
		return nil, errAgentWorkAccess
	}
	var share remoteWorkShare
	if err := json.Unmarshal([]byte(body), &share); err != nil {
		return nil, err
	}
	page := remoteWorkReportPage{ShareID: share.ID, ShareRevision: share.Revision, TaskID: request.TaskID, TurnID: turn, Items: []agentWorkReport{}}
	limit := request.Limit
	if limit == 0 {
		limit = 2
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence,body FROM agent_work_remote_reports WHERE task_id=? AND turn_id=? AND (?=0 OR sequence<?) ORDER BY sequence DESC LIMIT ?`, request.TaskID, turn, before, before, limit+1)
	if err != nil {
		return nil, err
	}
	var last int64
	for rows.Next() {
		if len(page.Items) == limit {
			page.Next = strconv.FormatInt(last, 10)
			break
		}
		if err := rows.Scan(&last, &body); err != nil {
			rows.Close()
			return nil, err
		}
		var report agentWorkReport
		if err := json.Unmarshal([]byte(body), &report); err != nil {
			rows.Close()
			return nil, err
		}
		page.Items = append(page.Items, report)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if err := authorize(tx); err != nil {
		return nil, err
	}
	return page, tx.Commit()
}

// 源宿主每次合法 task 读取后才拉取/保存报告；UI 投影本身从不唤醒或联网。
func (a *App) refreshRemoteWorkReports(ctx context.Context, identity authIdentity, peer FederationPeer, origin string, task remoteAgentTask, authorize func() error) error {
	if task.TurnID == "" {
		return nil
	}
	var body string
	var incomplete bool
	err := a.store.db.QueryRowContext(ctx, `SELECT body,context_incomplete FROM agent_work_remote_shares WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=?`, identity.User.ID, origin, peer.ID, task.ID, task.TurnID).Scan(&body, &incomplete)
	if errors.Is(err, sql.ErrNoRows) || err == nil && incomplete {
		return nil
	}
	if err != nil {
		return err
	}
	var share remoteWorkShare
	if err := json.Unmarshal([]byte(body), &share); err != nil {
		return err
	}
	before := ""
	var reports []agentWorkReport
	for pages := 0; pages <= 16; pages++ {
		ticket, err := a.federationIssueForSource(ctx, identity, peer.ID)
		if err != nil {
			return err
		}
		request := federationAgentPayload{Operation: federationWorkReports, OriginChat: origin, TaskID: task.ID, Before: before, Limit: 2}
		answer, err := a.federationSendAuthorized(ctx, peer, federationMessage{Action: federationAgentAction, Value: ticket, Agent: &request}, authorize)
		if err != nil {
			return err
		}
		if answer.Agent == nil {
			return errors.New("Missing remote work report response")
		}
		if answer.Agent.Error != "" {
			return errors.New(answer.Agent.Error)
		}
		var page remoteWorkReportPage
		if json.Unmarshal(answer.Agent.Result, &page) != nil || page.ShareID != share.ID || page.ShareRevision != share.Revision || page.TaskID != task.ID || page.TurnID != task.TurnID || page.Items == nil || len(page.Items) > 2 {
			return errors.New("Invalid remote work report provenance")
		}
		if err := authorize(); err != nil {
			return err
		}
		reports = append(reports, page.Items...)
		if len(reports) > 32 {
			return errors.New("Remote work reports exceed the execution limit")
		}
		if page.Next == "" {
			// 目标按最新优先分页，源端按最旧优先追加，保持最新报告投影不倒退。
			for i, j := 0, len(reports)-1; i < j; i, j = i+1, j-1 {
				reports[i], reports[j] = reports[j], reports[i]
			}
			tx, err := a.store.db.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			defer tx.Rollback()
			if err := a.importRemoteWorkReports(ctx, tx, identity, peer, origin, task, share, reports); err != nil {
				return err
			}
			return tx.Commit()
		}
		next, err := strconv.ParseInt(page.Next, 10, 64)
		if err != nil || next < 1 || strconv.FormatInt(next, 10) != page.Next {
			return errors.New("Invalid remote work report cursor")
		}
		if before != "" {
			prior, _ := strconv.ParseInt(before, 10, 64)
			if next >= prior {
				return errors.New("Invalid remote work report cursor")
			}
		}
		before = page.Next
	}
	return errors.New("Remote work report pagination exceeded the execution limit")
}

func (a *App) importRemoteWorkReports(ctx context.Context, tx *sql.Tx, identity authIdentity, peer FederationPeer, origin string, task remoteAgentTask, share remoteWorkShare, reports []agentWorkReport) error {
	grant := agentMCPGrant{identity: identity, chat: origin}
	if err := a.checkRemoteWorkSourceTx(ctx, tx, grant, peer.ID); err != nil {
		return err
	}
	var owned bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_assignments WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=? AND conversation_id=? AND item_id=? AND item_revision=?)`, identity.User.ID, origin, peer.ID, task.ID, task.TurnID, task.Conversation, share.Item.ItemID, share.Item.ItemRevision).Scan(&owned); err != nil {
		return err
	}
	if !owned {
		return errAgentWorkAccess
	}
	for _, report := range reports {
		if !chatmodel.ValidID(report.ID) || report.TaskID != task.ID || report.TurnID != task.TurnID || report.ShareID != share.ID || report.ShareRevision != share.Revision || report.ItemID != share.Item.ItemID || report.Source != "worker_report" || report.validate() != nil || report.CreatedAt <= 0 {
			return errors.New("Invalid remote work report provenance or content")
		}
		// 验证来源不是验证产物；远端声称 host_verified 也必须丢弃。
		report.Server, report.EvidenceSource, report.ResolvedBy = peer.ID, "worker_claim", ""
		report.WaitingState = ""
		if report.Status == "waiting" {
			report.WaitingState = "declaration_only"
		}
		body, _ := json.Marshal(report)
		var prior string
		err := tx.QueryRowContext(ctx, `SELECT body FROM agent_work_reports WHERE report_id=?`, report.ID).Scan(&prior)
		if err == nil {
			if prior != string(body) {
				return errors.New("Remote report ID changed its immutable content")
			}
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_work_reports WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=? AND json_extract(body,'$.source')='worker_report'`, identity.User.ID, origin, peer.ID, task.ID, task.TurnID).Scan(&count); err != nil {
			return err
		}
		if count >= 32 {
			return errors.New("This execution's structured report limit has been reached")
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_reports(report_id,user_id,origin_chat,server,task_id,turn_id,body) VALUES(?,?,?,?,?,?,?)`, report.ID, identity.User.ID, origin, peer.ID, task.ID, task.TurnID, string(body))
		if err != nil {
			return err
		}
	}
	return nil
}

// 事务外通过真实目标 dispatcher 重验当前读取权；不使用旧 grant 或启动新回合。
func (a *App) revalidateRemoteWorkTarget(ctx context.Context, grant agentMCPGrant, ref agentWorkExecutionRef, refreshReports ...bool) error {
	if ref.Server == "" || ref.Server == localAgentServer || !chatmodel.ValidID(ref.TaskID) || !chatmodel.ValidID(ref.TurnID) {
		return errAgentWorkAccess
	}
	body, err := a.remoteAgentAuthorized(ctx, grant.identity, grant.chat, grant.turn,
		remoteAgentOperation{Server: ref.Server, singleTaskRead: true, federationAgentPayload: federationAgentPayload{Operation: "task", TaskID: ref.TaskID}},
		func(op string) error { return a.authorizeFederationCodeMode(grant, op) })
	if err != nil {
		return err
	}
	var task remoteAgentTask
	if json.Unmarshal(body, &task) != nil || task.ID != ref.TaskID || task.TurnID != ref.TurnID || ref.Conversation != "" && task.Conversation != ref.Conversation {
		return errAgentWorkAccess
	}
	if len(refreshReports) != 0 && refreshReports[0] {
		return a.refreshDelegatedWorkReports(ctx, grant, ref.Server, task)
	}
	return nil
}

func (a *App) refreshDelegatedWorkReports(ctx context.Context, grant agentMCPGrant, server string, task remoteAgentTask) error {
	peer, err := federationPeer(a.store.db, server)
	if err != nil {
		return err
	}
	return a.refreshRemoteWorkReports(ctx, grant.identity, peer, grant.chat, task, func() error {
		if err := a.authorizeFederationCodeMode(grant, "task"); err != nil {
			return err
		}
		current, err := federationPeer(a.store.db, peer.ID)
		if err != nil || current.generation != peer.generation || !a.federationCodeModeRoute(current, grant.identity.User.ID) {
			return errFederationDenied
		}
		return nil
	})
}

// 转述来源与分享修订由源宿主固定；旧目标的普通结果永远不能伪造 Worker 直报。
func (a *App) insertRemoteParentSummary(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, ref agentWorkExecutionRef, content agentWorkReportContent) (agentWorkReport, error) {
	report := agentWorkReport{agentWorkReportContent: content, ID: chatmodel.NewID(), Source: "parent_summary", Server: ref.Server,
		TaskID: ref.TaskID, TurnID: ref.TurnID, EvidenceSource: "worker_claim", CreatedAt: time.Now().UnixMilli()}
	if err := content.validate(); err != nil {
		return report, err
	}
	if err := a.checkRemoteParentWorkTarget(ctx, tx, grant, ref); err != nil {
		return report, err
	}
	var body string
	err := tx.QueryRowContext(ctx, `SELECT body FROM agent_work_remote_shares WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=?`, grant.identity.User.ID, grant.chat, ref.Server, ref.TaskID, ref.TurnID).Scan(&body)
	if err == nil {
		var share remoteWorkShare
		if err := json.Unmarshal([]byte(body), &share); err != nil {
			return report, err
		}
		report.ShareID, report.ShareRevision, report.ItemID = share.ID, share.Revision, share.Item.ItemID
	} else if !errors.Is(err, sql.ErrNoRows) {
		return report, err
	}
	if content.Status == "waiting" {
		report.WaitingState = "declaration_only"
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_work_reports WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=?`, grant.identity.User.ID, grant.chat, ref.Server, ref.TaskID, ref.TurnID).Scan(&count); err != nil {
		return report, err
	}
	if count >= 32 {
		return report, errors.New("This execution's structured report limit has been reached")
	}
	encoded, _ := json.Marshal(report)
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_reports(report_id,user_id,origin_chat,server,task_id,turn_id,body) VALUES(?,?,?,?,?,?,?)`, report.ID, grant.identity.User.ID, grant.chat, ref.Server, ref.TaskID, ref.TurnID, string(encoded))
	return report, err
}

func (a *App) checkRemoteParentWorkTarget(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, ref agentWorkExecutionRef) error {
	if ref.Server == "" || ref.Server == localAgentServer || !chatmodel.ValidID(ref.TaskID) || !chatmodel.ValidID(ref.TurnID) {
		return errAgentWorkAccess
	}
	if err := a.checkRemoteWorkSourceTx(ctx, tx, grant, ref.Server); err != nil {
		return err
	}
	// 此处只用源端已经合法读取的精确事实；不把 parent_summary 提升为目标宿主直报。
	var owned bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_delegation_executions e JOIN federation_agent_calls c ON c.user_id=e.user_id AND c.origin_chat=e.origin_chat AND c.peer_id=e.peer_id AND json_extract(c.body,'$.task.task_id')=e.task_id AND json_extract(c.body,'$.task.turn_id')=e.turn_id WHERE e.user_id=? AND e.origin_chat=? AND e.peer_id=? AND e.task_id=? AND e.turn_id=? AND (?='' OR json_extract(c.body,'$.task.conversation_id')=?))`, grant.identity.User.ID, grant.chat, ref.Server, ref.TaskID, ref.TurnID, ref.Conversation, ref.Conversation).Scan(&owned); err != nil {
		return err
	}
	if !owned {
		return errAgentWorkAccess
	}
	return nil
}

func (a *App) projectRemoteWorkReports(ctx context.Context, user, origin string, calls []remoteAgentCall) error {
	for i := range calls {
		call := &calls[i]
		if call.Server == localAgentServer || call.HistoryOnly || call.Task.TurnID == "" {
			continue
		}
		// 只投影源宿主持久化的报告，绝不信任远端回执直接夹带的 UI 数据。
		call.WorkReport = nil
		peer, err := federationPeer(a.store.db, call.Server)
		if err != nil || !peer.allows(user) || !a.store.CanControlChat(user, origin) {
			continue
		}
		// 续接限制属于整个子会话，与是否已有报告或是否降级分享无关。
		err = a.store.db.QueryRowContext(ctx, `SELECT
			EXISTS(SELECT 1 FROM agent_work_assignments WHERE user_id=?1 AND origin_chat=?2 AND server=?3 AND conversation_id=?4),
			COALESCE((SELECT context_incomplete FROM agent_work_remote_shares WHERE user_id=?1 AND origin_chat=?2 AND server=?3 AND task_id=?5 AND turn_id=?6),0)`,
			user, origin, call.Server, call.Task.Conversation, call.Task.ID, call.Task.TurnID).Scan(&call.ContinuationBlocked, &call.ContextIncomplete)
		if err != nil {
			return err
		}
		report, err := readWorkJSON[agentWorkReport](a.store.db.QueryRowContext(ctx, `SELECT body FROM agent_work_reports WHERE user_id=? AND origin_chat=? AND server=? AND task_id=? AND turn_id=? ORDER BY sequence DESC LIMIT 1`, user, origin, call.Server, call.Task.ID, call.Task.TurnID))
		if errors.Is(err, errAgentWorkAccess) {
			continue
		}
		if err != nil {
			return err
		}
		if report.Source != "worker_report" && report.Source != "parent_summary" || call.ContextIncomplete && report.Source != "parent_summary" {
			continue
		}
		call.WorkReport = &report
	}
	return nil
}
