package workspace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"reflect"
	"time"

	chatmodel "spool/internal/model"
)

const federationWorkDelegation = "work-delegation-v1"
const federationWorkDelegationScope = "work-delegation-scope-v1"

// 目标只提供当前可核实的配置摘要，不签发源端授权、不返回机器路径或配置正文。
type remoteWorkDelegationState struct {
	Digest      string `json:"scope_digest,omitempty"`
	Permission  string `json:"permission_mode"`
	ProjectName string `json:"project_name"`
	authority   int64
	executor    string
	project     Project
}

func workDirectoryIdentity(info os.FileInfo) (any, bool) {
	if info == nil || !info.IsDir() {
		return nil, false
	}
	value := reflect.ValueOf(info.Sys())
	if value.Kind() == reflect.Pointer {
		value = value.Elem()
	}
	if !value.IsValid() || value.Kind() != reflect.Struct {
		return nil, false
	}
	identity := []string{}
	for _, name := range []string{"Dev", "Ino"} {
		field := value.FieldByName(name)
		if !field.IsValid() || !field.CanInterface() {
			return nil, false
		}
		identity = append(identity, fmt.Sprint(field.Interface()))
	}
	return identity, true
}

func remoteWorkTargetAuthority(ctx context.Context, query func(context.Context, string, ...any) *sql.Row, user, project string, backend chatmodel.Backend) (int64, error) {
	var revision int64
	err := query(ctx, `SELECT COALESCE(SUM(revision),0) FROM agent_work_delegation_epochs WHERE scope IN ('user:'||?, 'project:'||?, 'permission:'||?||':'||?, 'agent:'||?)`, user, project, project, backend, backend).Scan(&revision)
	return revision, err
}

func (a *App) remoteWorkDelegationState(ctx context.Context, peer FederationPeer, identity authIdentity, in federationAgentPayload) (remoteWorkDelegationState, error) {
	var state remoteWorkDelegationState
	if !chatmodel.ValidID(in.Project) || !in.Backend.Valid() || !a.store.CanCreateChat(identity.User.ID, in.Project) || !a.enabled(in.Backend) {
		return state, errAgentWorkAccess
	}
	project, err := a.store.Project(in.Project)
	if err != nil {
		return state, err
	}
	workspace, err := a.store.resolveDelegationWorkspace(ctx, project, in.WorkspaceID)
	if err != nil {
		return state, err
	}
	info, err := os.Stat(workspace.Directory)
	if err != nil {
		return state, err
	}
	directory, ok := workDirectoryIdentity(info)
	if !ok {
		return state, nil
	}
	local := localDelegationInput{Project: in.Project, Backend: in.Backend, Model: in.Model, Effort: in.Effort, ConfigOptions: in.ConfigOptions}
	permission, err := a.localDelegationPermission(ctx, identity.User.ID, project, local, workspace.Directory, "")
	if err != nil {
		return state, err
	}
	configuration, err := a.workDynamicDelegationConfiguration(ctx, local, project, workspace.Directory)
	if err != nil {
		return state, err
	}
	state.Permission, state.ProjectName = permission, project.Name
	if isDynamicDelegationBackend(in.Backend) && configuration == "" {
		return state, nil
	}
	state.executor, err = a.workDelegationExecutor(ctx, a.store.db.QueryRowContext, in.Backend)
	if err != nil {
		return state, err
	}
	state.authority, err = remoteWorkTargetAuthority(ctx, a.store.db.QueryRowContext, identity.User.ID, project.ID, in.Backend)
	if err != nil {
		return state, err
	}
	state.project = project
	state.Digest, err = workDelegationDigest(peer.ID, peer.generation, identity.User.ID, project.ID, project.Name, project.Path, workspace.ID, workspace.Directory, directory, in.Backend, in.Model, in.Effort, in.ConfigOptions, permission, configuration, state.executor, state.authority)
	return state, err
}

func (state remoteWorkDelegationState) check(ctx context.Context, a *App, tx *sql.Tx, user string, backend chatmodel.Backend) error {
	revision, err := remoteWorkTargetAuthority(ctx, tx.QueryRowContext, user, state.project.ID, backend)
	if err != nil || revision != state.authority {
		return errAgentWorkRevision
	}
	executor, err := a.workDelegationExecutor(ctx, tx.QueryRowContext, backend)
	if err != nil || executor != state.executor {
		return errAgentWorkRevision
	}
	var name, path string
	if tx.QueryRowContext(ctx, `SELECT p.name,p.path FROM projects p JOIN project_members m ON m.project_id=p.id WHERE p.id=? AND p.archived=0 AND m.user_id=?`, state.project.ID, user).Scan(&name, &path) != nil || name != state.project.Name || path != state.project.Path {
		return errAgentWorkAccess
	}
	return nil
}

func (a *App) receiveRemoteWorkDelegationScope(ctx context.Context, peer FederationPeer, identity authIdentity, in federationAgentPayload, authorize func(context.Context, federationQuery) error) (any, error) {
	expected := federationAgentPayload{Operation: federationWorkDelegationScope, Project: in.Project, Backend: in.Backend, Model: in.Model, Effort: in.Effort, ConfigOptions: in.ConfigOptions, WorkspaceID: in.WorkspaceID}
	if in.WorkMandateSource != nil {
		expected.OriginChat, expected.OriginTurn, expected.WorkMandateSource = in.OriginChat, in.OriginTurn, in.WorkMandateSource
	}
	if workTestDigest(in) != workTestDigest(expected) {
		return nil, errAgentWorkAccess
	}
	if err := authorize(ctx, a.store.db); err != nil {
		return nil, err
	}
	state, err := a.remoteWorkDelegationState(ctx, peer, identity, in)
	if err != nil {
		return nil, err
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = authorize(ctx, tx); err != nil {
		return nil, err
	}
	if state.Digest != "" {
		if err = state.check(ctx, a, tx, identity.User.ID, in.Backend); err != nil {
			return nil, err
		}
	}
	return state, tx.Commit()
}

func (a *App) readRemoteWorkDelegationScope(ctx context.Context, grant agentMCPGrant, in remoteAgentOperation, peer FederationPeer) (remoteWorkDelegationState, error) {
	var state remoteWorkDelegationState
	authorize := func() error { return a.authorizeWorkRemote(ctx, grant, peer) }
	supported, err := a.probeRemoteWorkCapability(ctx, grant.identity, peer, federationWorkDelegation, authorize)
	if err != nil || !supported {
		return state, err
	}
	ticket, err := a.federationIssueForSource(workMandateContext(ctx, grant), grant.identity, peer.ID)
	if err != nil {
		return state, err
	}
	request := federationAgentPayload{Operation: federationWorkDelegationScope, Project: in.Project, Backend: in.Backend, Model: in.Model, Effort: in.Effort, ConfigOptions: in.ConfigOptions, WorkspaceID: in.WorkspaceID}
	answer, err := a.federationSendAuthorized(ctx, peer, federationMessage{Action: federationAgentAction, Value: ticket, Agent: &request}, authorize)
	if err != nil {
		return state, err
	}
	if answer.Agent == nil || answer.Agent.Operation != request.Operation || answer.Agent.Error != "" || decodeCodeModeArgs(answer.Agent.Result, &state) != nil || state.Digest != "" && (len(state.Digest) != 64 || !gitCommitID.MatchString(state.Digest)) || len(state.ProjectName) > 256 {
		return state, errors.New("Invalid remote work delegation scope")
	}
	return state, nil
}

// 原文与执行输入共同批准。授权只保留在当前真实 MCP grant 中；历史不是运行资格。
func (a *App) confirmRemoteWorkDelegation(ctx context.Context, grant agentMCPGrant, in *remoteAgentOperation, peer FederationPeer, title, detail string) error {
	work := in.remoteWork
	request := chatmodel.ApprovalRequest{ID: chatmodel.NewID(), Kind: "permission", Title: title, Detail: detail + fmt.Sprintf("\n\nMessage:\n%q\nContext:\n%q\nModel: %q\nReasoning effort: %q%s", in.Message, in.Context, in.Model, in.Effort, formatDelegationConfigDetail(in.ConfigOptions))}
	// 所有结构化审批都冻结源权能；单次和旧协议降级不能跳过迟到批准门禁。
	d := &workDelegationAdmission{}
	d.scope = workDelegationScope{agentWorkAssignmentRef: work.share.Item.agentWorkAssignmentRef, WorkID: work.share.Spec.WorkID, SpecRevision: work.share.Spec.Revision, Server: peer.ID, Project: in.Project, Workspace: in.WorkspaceID, Backend: in.Backend, Model: in.Model, Effort: in.Effort, Dependencies: work.share.Item.Dependencies}
	authority, err := d.scope.authorityRevision(ctx, a.store.db.QueryRowContext, grant)
	if err != nil {
		return err
	}
	d.live = liveWorkDelegation{epoch: grant.writeEpoch, authority: authority, serverGeneration: peer.generation}
	work.delegation = d
	if !work.incomplete {
		state, err := a.readRemoteWorkDelegationScope(ctx, grant, *in, peer)
		if err != nil {
			return err
		}
		configurationKey, err := workDelegationDigest(peer.ID, work.share.Item.agentWorkAssignmentRef, in.Project, in.WorkspaceID, in.Backend, in.Model, in.Effort, in.ConfigOptions)
		if err != nil {
			return err
		}
		// 同一选择观察到配置变化后删除旧绑定；配置恢复也不能复活它。
		a.agentMCP.mu.Lock()
		if current := a.agentMCP.grants[tokenHash(grant.token)]; current != nil && current.ctx == grant.ctx {
			for key, live := range current.workDelegations {
				if live.configurationKey == configurationKey && live.configuration != state.Digest {
					delete(current.workDelegations, key)
				}
			}
		}
		a.agentMCP.mu.Unlock()
		d.scope.Permission, d.scope.Configuration = state.Permission, state.Digest
		d.live.configurationKey, d.live.configuration = configurationKey, state.Digest
		if state.Digest != "" {
			request.Detail += fmt.Sprintf("\n\nParent: %s / %s\nRequest: %s\nTarget configuration digest: %s\nPermission mode: %s", grant.chat, grant.turn, in.RequestID, state.Digest, state.Permission)
		}
		if state.Digest != "" && in.delegationLimit == "" && work.share.Spec.Constraints == "" {
			var reworkInput any
			if work.rework != nil {
				reworkInput = work.rework.Cause
			}
			digest, err := workDelegationDigest(work.share.Source, work.share.Spec, work.share.Item, work.share.Dependencies, in.Message, in.Context, agentWorkPrompt, reworkInput)
			if err != nil {
				return err
			}
			d.scope.InputDigest = digest
			d.key, err = workDelegationDigest(grant.identity.User.ID, grant.chat, grant.turn, peer.generation, d.scope, authority)
			if err != nil {
				return err
			}
			d.live = liveWorkDelegation{epoch: grant.writeEpoch, authority: authority, configurationKey: configurationKey, configuration: state.Digest, serverGeneration: peer.generation}
			a.agentMCP.mu.Lock()
			current := a.agentMCP.grants[tokenHash(grant.token)]
			if current != nil && current.ctx == grant.ctx {
				if live := current.workDelegations[d.key]; live.id != "" && live.epoch == grant.writeEpoch {
					d.live = live
				}
			}
			a.agentMCP.mu.Unlock()
			work.delegation = d
			if d.live.id != "" {
				valid, err := d.unrevoked(ctx, a.store.db.QueryRowContext, grant)
				if err != nil {
					return err
				}
				if valid {
					return nil
				}
				d.live.id = ""
			}
			request.Detail += fmt.Sprintf("\nInput digest: %s", digest)
			request.Decisions = []chatmodel.ApprovalDecision{{ID: "deny", Label: "Deny", Kind: "deny"}, {ID: "allow", Label: "Allow once", Kind: "approve"}, {ID: allowWorkTurn, Label: "Allow this work item for this turn", Kind: "approve", Description: "Only the same exact remote server, work item, inputs, target workspace, executor configuration and native permissions. No new recipient, messaging, review, background access or check execution."}}
		}
	}
	if len(request.Detail) > 24<<10 {
		return errors.New("Structured delegation exceeds the confirmation budget")
	}
	answer, err := a.awaitScopedApproval(ctx, grant.chat, grant.turn, grant.identity.User.ID, request, nil)
	if err != nil {
		return err
	}
	if !answer.Allow {
		return errors.New("The user declined sharing the work context")
	}
	if answer.Decision == allowWorkTurn {
		if work.delegation == nil || work.delegation.key == "" {
			return errAgentWorkAccess
		}
		work.delegation.issue = true
		work.delegation.live.id = request.ID
	}
	return nil
}

func (a *App) checkRemoteWorkDelegationTx(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in remoteAgentOperation) error {
	if err := a.checkWorkRecoveryDelegation(ctx, tx, grant, workRecoveryLocalDelegationInput(in), in.Server); err != nil {
		return err
	}
	if in.remoteWork == nil || in.remoteWork.delegation == nil {
		return nil
	}
	d := in.remoteWork.delegation
	if err := (&approvedAgentWork{item: in.remoteWork.share.Item}).checkCurrent(ctx, tx); err != nil {
		return err
	}
	authority, err := d.scope.authorityRevision(ctx, tx.QueryRowContext, grant)
	if err != nil || authority != d.live.authority {
		return errAgentWorkRevision
	}
	peer, err := federationPeer(tx, in.Server)
	if err != nil || peer.generation != d.live.serverGeneration {
		return errFederationDenied
	}
	if d.live.id != "" && !d.issue {
		valid, err := d.unrevoked(ctx, tx.QueryRowContext, grant)
		if err != nil || !valid {
			return errAgentWorkAccess
		}
	}
	return nil
}

func recordRemoteWorkDelegationUse(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, work *approvedRemoteWork, task remoteAgentTask) error {
	if work.approvalID == "" {
		return nil
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_delegation_uses WHERE approval_id=? AND task_id=? AND turn_id=?)`, work.approvalID, task.ID, task.TurnID).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	var first string
	if err := tx.QueryRowContext(ctx, `SELECT request_id FROM agent_work_delegations WHERE approval_id=? AND user_id=? AND origin_chat=? AND origin_turn=?`, work.approvalID, grant.identity.User.ID, grant.chat, grant.turn).Scan(&first); err != nil {
		return err
	}
	actionID := work.approvalID
	if first != task.RequestID {
		actionID = chatmodel.NewID()
		if _, err := insertTurnActionSource(tx, grant.chat, grant.turn, grant.identity.User.ID, "approve", actionID, "Delegate to a remote agent", "work_turn", ""); err != nil {
			return err
		}
	}
	now := time.Now().UnixMilli()
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET updated_at=MAX(updated_at+1,?) WHERE id=?`, now, grant.chat); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_work_delegation_uses VALUES(?,?,?,?,?,?)`, work.approvalID, task.ID, task.TurnID, task.RequestID, now, actionID)
	return err
}

// 派发拒绝或批准后复验失败也结束当前范围的免确认资格，不因配置恢复复活。
func (a *App) invalidateRemoteWorkDelegation(grant agentMCPGrant, work *approvedRemoteWork) {
	if work == nil || work.delegation == nil {
		return
	}
	d := work.delegation
	a.agentMCP.mu.Lock()
	defer a.agentMCP.mu.Unlock()
	if current := a.agentMCP.grants[tokenHash(grant.token)]; current != nil && current.ctx == grant.ctx {
		for key, live := range current.workDelegations {
			if key == d.key || d.live.configurationKey != "" && live.configurationKey == d.live.configurationKey {
				delete(current.workDelegations, key)
			}
		}
	}
}

func (a *App) authorizeRemoteWorkDelegation(ctx context.Context, grant agentMCPGrant, in remoteAgentOperation) error {
	if err := a.preflightWorkRecoveryDelegation(ctx, grant, workRecoveryLocalDelegationInput(in), in.Server); err != nil {
		return err
	}
	if in.remoteWork == nil || in.remoteWork.delegation == nil {
		return nil
	}
	d := in.remoteWork.delegation
	_, err := a.parentWorkOperation(ctx, grant, true, func(tx *sql.Tx) (any, error) { return nil, a.checkRemoteWorkDelegationTx(ctx, tx, grant, in) })
	if err != nil {
		return err
	}
	if d.live.id == "" {
		return nil // 单次批准复验源权能，但不要求或发布可复用的 runtime binding。
	}
	a.agentMCP.mu.Lock()
	defer a.agentMCP.mu.Unlock()
	current := a.agentMCP.grants[tokenHash(grant.token)]
	if current == nil || current.ctx != grant.ctx || current.workDelegations[d.key].id != d.live.id {
		return errAgentWorkAccess
	}
	return nil
}
