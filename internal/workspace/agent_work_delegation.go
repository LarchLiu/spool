package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	chatmodel "spool/internal/model"
)

const workDelegationSchema = `
CREATE TABLE IF NOT EXISTS agent_work_delegations(
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, approval_id TEXT NOT NULL UNIQUE,
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, origin_turn TEXT NOT NULL,
 request_id TEXT NOT NULL, scope_key TEXT NOT NULL, body TEXT NOT NULL,
 created_at INTEGER NOT NULL, revoked_at INTEGER NOT NULL DEFAULT 0,
 UNIQUE(user_id,origin_chat,request_id),
 FOREIGN KEY(origin_chat,origin_turn) REFERENCES turn_actors(session_id,turn_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_work_delegations_parent ON agent_work_delegations(user_id,origin_chat,sequence);
CREATE TABLE IF NOT EXISTS agent_work_delegation_uses(
 approval_id TEXT NOT NULL REFERENCES agent_work_delegations(approval_id) ON DELETE CASCADE,
 task_id TEXT NOT NULL, turn_id TEXT NOT NULL, request_id TEXT NOT NULL, created_at INTEGER NOT NULL,
 action_approval_id TEXT NOT NULL UNIQUE,
 PRIMARY KEY(approval_id,task_id,turn_id)
);
CREATE TABLE IF NOT EXISTS agent_work_delegation_limits(
 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, origin_turn TEXT NOT NULL,
 mode TEXT NOT NULL CHECK(mode IN ('confirm_each','paused')), created_at INTEGER NOT NULL,
 PRIMARY KEY(user_id,origin_chat,origin_turn,mode),
 FOREIGN KEY(origin_chat,origin_turn) REFERENCES turn_actors(session_id,turn_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS agent_work_delegation_epochs(
 scope TEXT PRIMARY KEY, revision INTEGER NOT NULL
);
CREATE TRIGGER IF NOT EXISTS work_delegation_membership AFTER DELETE ON project_members BEGIN
 INSERT INTO agent_work_delegation_epochs VALUES('project:'||OLD.project_id,1) ON CONFLICT(scope) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS work_delegation_collaborator AFTER DELETE ON chat_collaborators BEGIN
 INSERT INTO agent_work_delegation_epochs VALUES('user:'||OLD.user_id,1) ON CONFLICT(scope) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS work_delegation_user AFTER UPDATE OF disabled ON users WHEN NEW.disabled<>OLD.disabled BEGIN
 INSERT INTO agent_work_delegation_epochs VALUES('user:'||OLD.id,1) ON CONFLICT(scope) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS work_delegation_permission_insert AFTER INSERT ON project_permission_preferences BEGIN
 INSERT INTO agent_work_delegation_epochs VALUES('permission:'||NEW.project_id||':'||NEW.backend,1) ON CONFLICT(scope) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS work_delegation_permission_change AFTER UPDATE OF mode ON project_permission_preferences WHEN OLD.mode<>NEW.mode BEGIN
 INSERT INTO agent_work_delegation_epochs VALUES('permission:'||NEW.project_id||':'||NEW.backend,1) ON CONFLICT(scope) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS work_delegation_agent AFTER UPDATE OF body ON agents
 WHEN json_extract(NEW.body,'$.enabled','$.installed','$.executable','$.resolved_path','$.config_revision','$.version','$.catalog')
 IS NOT json_extract(OLD.body,'$.enabled','$.installed','$.executable','$.resolved_path','$.config_revision','$.version','$.catalog') BEGIN
 INSERT INTO agent_work_delegation_epochs VALUES('agent:'||NEW.backend,1) ON CONFLICT(scope) DO UPDATE SET revision=revision+1;
END;`

const allowWorkTurn = "allow_work_turn"

// 限制由真人收紧，覆盖整个父回合，不能靠省略 work、改工作编号或改用远端绕过。
func delegationLimit(query func(string, ...any) *sql.Row, grant agentMCPGrant) (string, error) {
	var mode string
	err := query(`SELECT COALESCE((SELECT mode FROM agent_work_delegation_limits WHERE user_id=? AND origin_chat=? AND origin_turn=? ORDER BY mode='paused' DESC LIMIT 1), '')`, grant.identity.User.ID, grant.chat, grant.turn).Scan(&mode)
	return mode, err
}

func readDelegationLimit(query func(string, ...any) *sql.Row, grant agentMCPGrant) (string, error) {
	mode, err := delegationLimit(query, grant)
	if err == nil && mode != "" && mode != "confirm_each" {
		return "", errors.New("New delegations are paused for this parent turn")
	}
	return mode, err
}

func checkDelegationLimit(query func(string, ...any) *sql.Row, grant agentMCPGrant, approved string) error {
	mode, err := readDelegationLimit(query, grant)
	if err != nil {
		return err
	}
	if mode != approved {
		return errors.New("The delegation limit changed. Confirm again.")
	}
	return nil
}

// 正文只在原有工作记录和审批中出现；审计只保留精确引用与摘要。
type workDelegationScope struct {
	agentWorkAssignmentRef
	WorkID        string            `json:"work_id"`
	SpecRevision  int               `json:"spec_revision"`
	Project       string            `json:"project_id"`
	Workspace     string            `json:"workspace_id,omitempty"`
	Backend       chatmodel.Backend `json:"agent"`
	Model         string            `json:"model,omitempty"`
	Effort        string            `json:"reasoning_effort,omitempty"`
	Permission    string            `json:"permission_mode"`
	InputDigest   string            `json:"input_digest"`
	Dependencies  []string          `json:"dependency_report_ids,omitempty"`
	Configuration string            `json:"configuration_digest,omitempty"`
	Server        string            `json:"server,omitempty"`
}

type liveWorkDelegation struct {
	id               string
	epoch            uint64
	authority        int64
	directory        os.FileInfo
	configurationKey string
	configuration    string
	serverGeneration string
}

// 项目保存会重建成员关系。即使撤权后恢复了相同设置，也不能复活原授权或迟到的批准。
// 各代次单调递增；只比较同一账号、父聊天、目标项目和执行者的固定集合。
func (s workDelegationScope) authorityRevision(ctx context.Context, query func(context.Context, string, ...any) *sql.Row, grant agentMCPGrant) (int64, error) {
	var revision int64
	if s.Server != "" && s.Server != localAgentServer {
		err := query(ctx, `SELECT COALESCE(SUM(revision),0) FROM agent_work_delegation_epochs
			WHERE scope IN ('user:'||?, 'project:'||(SELECT project_id FROM sessions WHERE id=?))`, grant.identity.User.ID, grant.chat).Scan(&revision)
		return revision, err
	}
	var mode string
	err := query(ctx, `SELECT COALESCE(SUM(revision),0), COALESCE((SELECT mode FROM project_permission_preferences WHERE project_id=? AND backend=?),'')
		FROM agent_work_delegation_epochs WHERE scope IN ('user:'||?, 'project:'||(SELECT project_id FROM sessions WHERE id=?),
		'project:'||?, 'permission:'||?||':'||?, 'agent:'||?)`, s.Project, s.Backend, grant.identity.User.ID, grant.chat, s.Project, s.Project, s.Backend, s.Backend).Scan(&revision, &mode)
	if err == nil && (s.Server == "" || s.Server == localAgentServer) && mode != "" && mode != s.Permission {
		return 0, errAgentWorkRevision
	}
	return revision, err
}

type workDelegationAdmission struct {
	work          *approvedAgentWork
	scope         workDelegationScope
	key, executor string
	live          liveWorkDelegation
	issue         bool
	action        chatmodel.TurnAction
}

func workDelegationDigest(values ...any) (string, error) {
	body, err := json.Marshal(values)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(body)), nil
}

// 不把刷新时间作为执行者变更，也不把可执行路径或整个配置写入授权历史。
func (a *App) workDelegationExecutor(ctx context.Context, query func(context.Context, string, ...any) *sql.Row, backend chatmodel.Backend) (string, error) {
	record, err := readWorkJSON[agentRecord](query(ctx, `SELECT body FROM agents WHERE backend=?`, backend))
	if err != nil || a.runner == nil || record.Backend != backend || !record.Enabled || !record.Installed {
		return "", errAgentWorkAccess
	}
	binary, err := a.runner.Binary(backend)
	if err != nil || binary == "" {
		return "", errAgentWorkAccess
	}
	return workDelegationDigest(binary, record.Executable, record.ResolvedPath, record.Version, record.ConfigRevision, record.Catalog)
}

// 动态执行者只对显式冻结全部可选值的目录提供复用，无法核实默认值时保留单次确认。
func (a *App) workDynamicDelegationConfiguration(ctx context.Context, in localDelegationInput, project Project, directory string) (string, error) {
	if !isDynamicDelegationBackend(in.Backend) {
		return "", nil
	}
	var options []chatmodel.AgentConfigOption
	var scope any
	if in.Backend == chatmodel.BackendDSH {
		catalog, permission, err := a.dshDelegationCatalog(ctx, directory, in.ConfigOptions)
		if err != nil {
			return "", err
		}
		mode, err := a.dshDelegationPermission(project.ID, catalog, permission)
		if err != nil {
			return "", err
		}
		if mode == "" {
			return "", nil
		}
		options, scope = catalog, mode
	} else {
		full, allowed, err := a.acpDelegationState(acpDelegationScope{project: project, directory: directory}, in.Backend)
		if err != nil {
			return "", err
		}
		if full.Scope == "" || len(allowed) == 0 {
			return "", nil
		}
		options, scope = allowed, full
	}
	settings := mergeAgentConfigChoices(nil, in.ConfigOptions)
	if in.Backend == chatmodel.BackendDSH {
		if in.Model != "" {
			settings["model"], _ = json.Marshal(in.Model)
		}
		if in.Effort != "" {
			settings["reasoning_effort"], _ = json.Marshal(in.Effort)
		}
	}
	for _, option := range options {
		if option.Category == "permission" {
			continue
		}
		if len(settings[option.ID]) == 0 {
			return "", nil
		}
		if option.Type == "select" {
			var value string
			if json.Unmarshal(settings[option.ID], &value) != nil || value == "" {
				return "", nil
			}
		}
	}
	return workDelegationDigest(scope, options, settings)
}

func (a *App) confirmLocalDelegation(ctx context.Context, grant agentMCPGrant, in *localDelegationInput, project Project, directory string, info os.FileInfo, permission, detail, workDetail string, work *approvedAgentWork) error {
	limit, err := readDelegationLimit(a.store.db.QueryRow, grant)
	if err != nil {
		return err
	}
	in.delegationLimit = limit
	user := grant.identity.User.ID
	request := chatmodel.ApprovalRequest{ID: chatmodel.NewID(), Kind: "permission", Title: "Delegate to a local agent", Detail: detail + workDetail}
	if work == nil {
		preferences, err := a.store.DelegationPreferences(user)
		if err != nil {
			return err
		}
		in.autoApproved = limit == "" && preferences.Allows("delegate", localAgentServer)
		if in.autoApproved {
			return nil
		}
	} else {
		admission := &workDelegationAdmission{work: work}
		in.admission = admission
		// 无法冻结动态默认配置或判定自由文本限制时，保留单次人工确认。
		configuration, err := a.workDynamicDelegationConfiguration(ctx, *in, project, directory)
		if err != nil {
			return err
		}
		configurationKey := ""
		if isDynamicDelegationBackend(in.Backend) {
			configurationKey, err = workDelegationDigest(project.ID, directory, work.item.agentWorkAssignmentRef, in.Backend, in.Model, in.Effort, in.ConfigOptions)
			if err != nil {
				return err
			}
			a.agentMCP.mu.Lock()
			current := a.agentMCP.grants[tokenHash(grant.token)]
			if current != nil && current.ctx == grant.ctx {
				for key, live := range current.workDelegations {
					if live.configurationKey == configurationKey && live.configuration != configuration {
						delete(current.workDelegations, key)
					}
				}
			}
			a.agentMCP.mu.Unlock()
		}
		// 单次确认也冻结当前权能和执行者；不能因无法提供复用授权而放行迟到批准。
		item := work.item
		admission.scope = workDelegationScope{agentWorkAssignmentRef: item.agentWorkAssignmentRef, WorkID: item.WorkID, SpecRevision: item.SpecRevision,
			Project: project.ID, Workspace: item.Workspace, Backend: in.Backend, Model: in.Model, Effort: in.Effort, Permission: permission, Dependencies: item.Dependencies, Configuration: configuration}
		admission.executor, err = a.workDelegationExecutor(ctx, a.store.db.QueryRowContext, in.Backend)
		if err != nil {
			return err
		}
		authority, err := admission.scope.authorityRevision(ctx, a.store.db.QueryRowContext, grant)
		if err != nil {
			return err
		}
		admission.live = liveWorkDelegation{epoch: grant.writeEpoch, authority: authority, directory: info, configurationKey: configurationKey, configuration: configuration}
		if limit == "" && work.spec.Constraints == "" && (in.Backend.Native() || configuration != "") {
			digest, err := workDelegationDigest(workDetail, in.Message, in.Context, agentWorkPrompt)
			if err != nil {
				return err
			}
			admission.scope.InputDigest = digest
			admission.key, err = workDelegationDigest(localAgentServer, user, grant.chat, grant.turn, admission.scope, project.Name, project.Path, directory, admission.executor, authority)
			if err != nil {
				return err
			}
			a.agentMCP.mu.Lock()
			current := a.agentMCP.grants[tokenHash(grant.token)]
			var live liveWorkDelegation
			if current != nil && current.ctx == grant.ctx {
				live = current.workDelegations[admission.key]
				if live.id != "" && !os.SameFile(live.directory, info) {
					// 已观察到目录替换后单调撤去旧绑定；恢复原目录不能复活原批准。
					delete(current.workDelegations, admission.key)
					live = liveWorkDelegation{}
				}
			}
			a.agentMCP.mu.Unlock()
			if live.id != "" && live.epoch == grant.writeEpoch && os.SameFile(live.directory, info) {
				admission.live = live
				ok, err := admission.unrevoked(ctx, a.store.db.QueryRowContext, grant)
				if err != nil || ok {
					return err
				}
			}
			admission.live = liveWorkDelegation{epoch: grant.writeEpoch, authority: authority, directory: info, configurationKey: configurationKey, configuration: configuration}
			request.Detail += fmt.Sprintf("\n\nLocal parent: %s / %s\nRequest: %s\nInput digest: %s", grant.chat, grant.turn, in.RequestID, digest)
			request.Decisions = []chatmodel.ApprovalDecision{
				{ID: "deny", Label: "Deny", Kind: "deny"},
				{ID: "allow", Label: "Allow once", Kind: "approve"},
				{ID: allowWorkTurn, Label: "Allow this work item for this turn", Kind: "approve", Description: "Only identical local assignments and rework with the same inputs, workspace, agent, explicitly frozen configuration and permissions. No messaging, native permissions or background access."},
			}
		}
		if len(request.Detail) > 24<<10 {
			return errors.New("Structured delegation exceeds the confirmation budget; reduce the shared context")
		}
	}
	answer, err := a.awaitScopedApproval(ctx, grant.chat, grant.turn, user, request, nil)
	if err != nil {
		return err
	}
	if !answer.Allow {
		return errors.New("The user declined the local delegation")
	}
	if answer.Decision == allowWorkTurn {
		in.admission.issue = true
		in.admission.live.id = request.ID
	}
	return nil
}

func (d *workDelegationAdmission) unrevoked(ctx context.Context, query func(context.Context, string, ...any) *sql.Row, grant agentMCPGrant) (bool, error) {
	var ok bool
	err := query(ctx, `SELECT EXISTS(SELECT 1 FROM agent_work_delegations WHERE approval_id=? AND user_id=? AND origin_chat=? AND origin_turn=? AND scope_key=? AND revoked_at=0)`, d.live.id, grant.identity.User.ID, grant.chat, grant.turn, d.key).Scan(&ok)
	return ok, err
}

// 预留和真实子回合各自检查。撤销与准入在同一数据库上排序，不取消已经准入的 Worker。
func (a *App) checkLocalDelegationApproval(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, in localDelegationInput) error {
	if err := checkDelegationLimit(tx.QueryRow, grant, in.delegationLimit); err != nil {
		return err
	}
	if in.autoApproved {
		return checkDelegationPolicy(tx.QueryRow, grant.identity.User.ID, "delegate", localAgentServer)
	}
	d := in.admission
	if d == nil {
		return nil
	}
	if err := d.work.checkCurrent(ctx, tx); err != nil {
		return err
	}
	if err := d.work.checkReworkCurrent(ctx, a, tx, grant); err != nil {
		return err
	}
	for _, id := range d.work.item.Dependencies {
		if err := a.checkWorkDependencyAccess(ctx, tx, grant, id); err != nil {
			return err
		}
	}
	if d.executor != "" {
		authority, err := d.scope.authorityRevision(ctx, tx.QueryRowContext, grant)
		if err != nil || authority != d.live.authority {
			return errAgentWorkRevision
		}
		current, err := a.workDelegationExecutor(ctx, tx.QueryRowContext, in.Backend)
		if err != nil || d.executor != current {
			return errAgentWorkRevision
		}
	}
	if d.live.id != "" && !d.issue {
		ok, err := d.unrevoked(ctx, tx.QueryRowContext, grant)
		if err != nil || !ok {
			return errAgentWorkAccess
		}
	}
	return nil
}

func (d *workDelegationAdmission) record(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, task remoteAgentTask) error {
	if d.live.id == "" {
		return nil
	}
	now := time.Now().UnixMilli()
	actionApproval := d.live.id
	if d.issue {
		body, err := json.Marshal(d.scope)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO agent_work_delegations(approval_id,user_id,origin_chat,origin_turn,request_id,scope_key,body,created_at) VALUES(?,?,?,?,?,?,?,?)`,
			d.live.id, grant.identity.User.ID, grant.chat, grant.turn, task.RequestID, d.key, string(body), now); err != nil {
			return err
		}
	} else {
		actionApproval = chatmodel.NewID()
		action, err := insertTurnActionSource(tx, grant.chat, grant.turn, grant.identity.User.ID, "approve", actionApproval, "Delegate to a local agent", "work_turn", "")
		if err != nil {
			return err
		}
		d.action = action
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET updated_at=MAX(updated_at+1,?) WHERE id=?`, now, grant.chat); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_work_delegation_uses VALUES(?,?,?,?,?,?)`, d.live.id, task.ID, task.TurnID, task.RequestID, now, actionApproval)
	return err
}

// 调用方在 commitWrite 内持有 runtime.mu；数据库回滚时不发布任何运行资格。
func (d *workDelegationAdmission) commit(current *agentMCPGrant, commit func() error) error {
	if d == nil || d.live.id == "" {
		return commit()
	}
	if !d.issue && current.workDelegations[d.key].id != d.live.id {
		return errAgentWorkAccess
	}
	if err := commit(); err != nil {
		return err
	}
	if d.issue {
		if current.workDelegations == nil {
			current.workDelegations = make(map[string]liveWorkDelegation)
		}
		current.workDelegations[d.key] = d.live
	}
	return nil
}
