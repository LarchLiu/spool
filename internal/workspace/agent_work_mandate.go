package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

// Mandate 是持久授权，不是登录凭据，也不包含可重放的原生操作。
const workMandateSchema = `
CREATE TABLE IF NOT EXISTS agent_work_mandates(
 mandate_id TEXT PRIMARY KEY,user_id TEXT NOT NULL,origin_chat TEXT NOT NULL,work_id TEXT NOT NULL,
 version INTEGER NOT NULL,state TEXT NOT NULL,created_at INTEGER NOT NULL,body TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_work_mandate_active ON agent_work_mandates(user_id,origin_chat,work_id) WHERE state IN ('active','needs_attention');
CREATE TABLE IF NOT EXISTS agent_work_mandate_requests(
 user_id TEXT NOT NULL,origin_chat TEXT NOT NULL,request_id TEXT NOT NULL,work_id TEXT NOT NULL,
 expected_version TEXT NOT NULL,body TEXT NOT NULL,PRIMARY KEY(user_id,origin_chat,request_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_work_mandate_request_version ON agent_work_mandate_requests(user_id,origin_chat,work_id,expected_version) WHERE expected_version<>'';
CREATE TABLE IF NOT EXISTS agent_work_mandate_events(
 event_id TEXT PRIMARY KEY,mandate_id TEXT NOT NULL,mandate_version INTEGER NOT NULL,source_turn TEXT NOT NULL,
 state TEXT NOT NULL,body TEXT NOT NULL,UNIQUE(mandate_id,mandate_version,source_turn)
);
CREATE TABLE IF NOT EXISTS agent_work_mandate_attempts(
 attempt_id TEXT PRIMARY KEY,event_id TEXT NOT NULL UNIQUE,mandate_id TEXT NOT NULL,mandate_version INTEGER NOT NULL,
 turn_id TEXT NOT NULL DEFAULT '',state TEXT NOT NULL,body TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS agent_work_mandate_interruptions(
 origin_chat TEXT NOT NULL,turn_id TEXT NOT NULL,cause TEXT NOT NULL,status TEXT NOT NULL,
 PRIMARY KEY(origin_chat,turn_id)
);
CREATE TABLE IF NOT EXISTS agent_work_mandate_parent_exits(
 origin_chat TEXT NOT NULL,turn_id TEXT NOT NULL,host_id TEXT NOT NULL,exited_at INTEGER NOT NULL,host_closed INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(origin_chat,turn_id)
);
CREATE TABLE IF NOT EXISTS agent_work_mandate_cleanup(
 mandate_id TEXT NOT NULL,mandate_version INTEGER NOT NULL,attempt_id TEXT NOT NULL,turn_id TEXT NOT NULL,
 body TEXT NOT NULL,PRIMARY KEY(mandate_id,mandate_version,attempt_id,turn_id)
);
CREATE TABLE IF NOT EXISTS agent_work_mandate_notifications(
 notification_id TEXT PRIMARY KEY,mandate_id TEXT NOT NULL,mandate_version INTEGER NOT NULL,attempt_id TEXT NOT NULL,
 UNIQUE(mandate_id,mandate_version,attempt_id)
);`

// 旧库没有级联外键。安装触发器时一并清理已经删除的聊天，保留独立的 Worker 停止凭据。
func installWorkMandateCleanup(tx *sql.Tx) error {
	var installed bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='trigger' AND name='delete_session_work_mandates')`).Scan(&installed); err != nil || installed {
		return err
	}
	_, err := tx.Exec(`
	CREATE INDEX IF NOT EXISTS agent_work_mandates_origin ON agent_work_mandates(origin_chat);
	CREATE INDEX IF NOT EXISTS agent_work_mandate_requests_origin ON agent_work_mandate_requests(origin_chat);
	CREATE INDEX IF NOT EXISTS agent_work_mandate_federation_origin ON agent_work_mandate_federation_sources(origin_chat);
	CREATE INDEX IF NOT EXISTS agent_work_mandate_attempts_mandate ON agent_work_mandate_attempts(mandate_id);
	CREATE TRIGGER IF NOT EXISTS delete_work_mandate_history AFTER DELETE ON agent_work_mandates BEGIN
	 DELETE FROM agent_work_mandate_attempts WHERE mandate_id=OLD.mandate_id;
	 DELETE FROM agent_work_mandate_events WHERE mandate_id=OLD.mandate_id;
	 DELETE FROM agent_work_mandate_notifications WHERE mandate_id=OLD.mandate_id;
	 DELETE FROM agent_work_mandate_cleanup WHERE mandate_id=OLD.mandate_id;
	END;
	CREATE TRIGGER delete_session_work_mandates AFTER DELETE ON sessions BEGIN
	 DELETE FROM federation_sources WHERE ref IN (SELECT ref FROM agent_work_mandate_federation_sources WHERE origin_chat=OLD.id);
	 DELETE FROM agent_work_mandate_requests WHERE origin_chat=OLD.id;
	 DELETE FROM agent_work_mandate_parent_exits WHERE origin_chat=OLD.id;
	 DELETE FROM agent_work_mandate_interruptions WHERE origin_chat=OLD.id;
	 DELETE FROM agent_work_mandates WHERE origin_chat=OLD.id;
	END;
	DELETE FROM federation_sources WHERE ref IN (SELECT ref FROM agent_work_mandate_federation_sources WHERE origin_chat NOT IN (SELECT id FROM sessions));
	DELETE FROM agent_work_mandate_requests WHERE origin_chat NOT IN (SELECT id FROM sessions);
	DELETE FROM agent_work_mandate_parent_exits WHERE origin_chat NOT IN (SELECT id FROM sessions);
	DELETE FROM agent_work_mandate_interruptions WHERE origin_chat NOT IN (SELECT id FROM sessions);
	DELETE FROM agent_work_mandates WHERE origin_chat NOT IN (SELECT id FROM sessions);`)
	return err
}

var errWorkMandateChanged = errors.New("Work authorization changed; read its current state before retrying")

// 只由宿主构造，grant/actor/事务与一次尝试共同核验；请求体不能授予此身份。
type workMandateAuthority struct {
	MandateID    string
	Version      int
	AttemptID    string
	UserID       string
	OriginChat   string
	WorkID       string
	SpecRevision int
}

type workMandateScope struct {
	Spec       agentWorkSpec                 `json:"spec"`
	Items      []agentWorkItem               `json:"items"`
	Project    string                        `json:"project_id"`
	Backend    string                        `json:"backend"`
	Model      string                        `json:"model"`
	Effort     string                        `json:"effort"`
	Permission string                        `json:"permission"`
	Config     chatmodel.AgentConfigSettings `json:"config_options,omitempty"`
	Targets    []string                      `json:"targets"`
	DSHSource  string                        `json:"dsh_source,omitempty"`
	// 不省略零值：旧快照没有撤销代次证明，不能在升级后补授权限。
	AuthorityRevision int64 `json:"authority_revision"`
}

type agentWorkMandate struct {
	ID                 string           `json:"mandate_id"`
	UserID             string           `json:"user_id"`
	OriginChat         string           `json:"origin_chat"`
	WorkID             string           `json:"work_id"`
	Version            int              `json:"version"`
	SpecRevision       int              `json:"spec_revision"`
	State              string           `json:"state"`
	ScopeDigest        string           `json:"scope_digest"`
	SourceTurn         string           `json:"source_turn"`
	ExpiresAt          int64            `json:"expires_at"`
	MaxAttempts        int              `json:"max_attempts"`
	AttemptsUsed       int              `json:"attempts_used"`
	MaxActiveSeconds   int64            `json:"max_active_seconds"`
	SpentActiveSeconds int64            `json:"spent_active_seconds"`
	CreatedAt          int64            `json:"created_at"`
	TurnID             string           `json:"turn_id,omitempty"`
	Reason             string           `json:"reason,omitempty"`
	Scope              workMandateScope `json:"scope"`
}

type agentWorkMandateSummary struct {
	ID                 string `json:"mandate_id"`
	Version            int    `json:"version"`
	State              string `json:"state"`
	ExpiresAt          int64  `json:"expires_at"`
	MaxAttempts        int    `json:"max_attempts"`
	AttemptsUsed       int    `json:"attempts_used"`
	MaxActiveSeconds   int64  `json:"max_active_seconds"`
	SpentActiveSeconds int64  `json:"spent_active_seconds"`
	TurnID             string `json:"turn_id,omitempty"`
	Reason             string `json:"reason,omitempty"`
}

func (m agentWorkMandate) summary() agentWorkMandateSummary {
	state := m.State
	if state == "active" {
		switch {
		case workRecoveryNow() >= m.ExpiresAt:
			state = "expired"
		case m.SpentActiveSeconds >= m.MaxActiveSeconds || m.AttemptsUsed >= m.MaxAttempts && m.TurnID == "":
			state = "exhausted"
		}
	}
	return agentWorkMandateSummary{m.ID, m.Version, state, m.ExpiresAt, m.MaxAttempts, m.AttemptsUsed, m.MaxActiveSeconds, m.SpentActiveSeconds, m.TurnID, m.Reason}
}

type agentWorkMandateLimits struct {
	MinAttempts       int   `json:"min_attempts"`
	MaxAttempts       int   `json:"max_attempts"`
	MinActiveSeconds  int64 `json:"min_active_seconds"`
	MaxActiveSeconds  int64 `json:"max_active_seconds"`
	MinExpiresSeconds int64 `json:"min_expires_seconds"`
	MaxExpiresSeconds int64 `json:"max_expires_seconds"`
}

var workMandateLimits = agentWorkMandateLimits{1, 10, 300, 21600, 3600, 604800}

type agentWorkMandateAttempt struct {
	ID         string `json:"attempt_id"`
	EventID    string `json:"event_id"`
	MandateID  string `json:"mandate_id"`
	Version    int    `json:"mandate_version"`
	SourceTurn string `json:"source_turn"`
	State      string `json:"state"`
	TurnID     string `json:"turn_id,omitempty"`
	Reason     string `json:"reason,omitempty"`
	StartedAt  int64  `json:"started_at,omitempty"`
	FinishedAt int64  `json:"finished_at,omitempty"`
	RecoveryID string `json:"recovery_id,omitempty"`
}

type agentWorkMandateEvent struct {
	ID         string `json:"event_id"`
	MandateID  string `json:"mandate_id"`
	Version    int    `json:"mandate_version"`
	SourceTurn string `json:"source_turn"`
	Cause      string `json:"cause"`
	State      string `json:"state"`
}

type agentWorkAutoRecovery struct {
	Mandate        *agentWorkMandateSummary  `json:"mandate,omitempty"`
	CanAuthorize   bool                      `json:"can_authorize"`
	CanRevoke      bool                      `json:"can_revoke"`
	ReadOnlyReason string                    `json:"read_only_reason,omitempty"`
	Limits         agentWorkMandateLimits    `json:"limits"`
	Attempts       []agentWorkMandateAttempt `json:"attempts"`
	Complete       bool                      `json:"complete"`
}

type agentWorkMandateResponse struct {
	State   string                    `json:"state"`
	Mandate agentWorkMandateSummary   `json:"mandate"`
	Details *agentWorkRecoveryDetails `json:"details,omitempty"`
}

type agentWorkMandateReceipt struct {
	Request   agentWorkHumanRequest `json:"request"`
	MandateID string                `json:"mandate_id"`
	State     string                `json:"state"`
}

func readWorkMandate(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, id string) (agentWorkMandate, error) {
	return readWorkJSON[agentWorkMandate](tx.QueryRowContext(ctx, `SELECT body FROM agent_work_mandates WHERE mandate_id=? AND user_id=? AND origin_chat=?`, id, scope.identity.User.ID, scope.chat))
}

func writeWorkMandate(ctx context.Context, tx *sql.Tx, m agentWorkMandate) error {
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_work_mandates VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(mandate_id) DO UPDATE SET version=excluded.version,state=excluded.state,body=excluded.body`, m.ID, m.UserID, m.OriginChat, m.WorkID, m.Version, m.State, m.CreatedAt, string(body))
	return err
}

// 只核对合同与来源配置，不包含会随模型输出变化的进度/候选/日志。
func workMandateScopeTx(ctx context.Context, tx *sql.Tx, scope agentMCPGrant, spec agentWorkSpec) (workMandateScope, error) {
	s := workMandateScope{Spec: spec, Items: []agentWorkItem{}, Targets: []string{}}
	if err := tx.QueryRowContext(ctx, `SELECT project_id,backend,model,reasoning_effort,permission_mode FROM sessions WHERE id=?`, scope.chat).Scan(&s.Project, &s.Backend, &s.Model, &s.Effort, &s.Permission); err != nil {
		return s, err
	}
	if s.Project != spec.Project {
		return s, errWorkMandateChanged
	}
	var configBody []byte
	configErr := tx.QueryRowContext(ctx, `SELECT body FROM agent_chat_config WHERE chat_id=?`, scope.chat).Scan(&configBody)
	if configErr == nil {
		if err := json.Unmarshal(configBody, &s.Config); err != nil {
			return s, err
		}
	} else if !errors.Is(configErr, sql.ErrNoRows) {
		return s, configErr
	}
	rows, err := tx.QueryContext(ctx, `SELECT body FROM agent_work_items i WHERE work_id=? AND spec_revision=? AND NOT EXISTS(SELECT 1 FROM agent_work_items n WHERE n.item_id=i.item_id AND n.revision>i.revision) ORDER BY item_id LIMIT 257`, spec.WorkID, spec.Revision)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var item agentWorkItem
		var body []byte
		if err = rows.Scan(&body); err == nil {
			err = json.Unmarshal(body, &item)
		}
		if err != nil {
			break
		}
		if item.Required {
			s.Items = append(s.Items, item)
		}
	}
	rowsErr := rows.Err()
	rows.Close()
	if err != nil {
		return s, err
	}
	if rowsErr != nil {
		return s, rowsErr
	}
	if len(s.Items) > 256 {
		return s, errWorkMandateChanged
	}
	ids := map[string]bool{s.Project: true}
	epochs := map[string]bool{
		"user:" + scope.identity.User.ID:            true,
		"project:" + s.Project:                      true,
		"permission:" + s.Project + ":" + s.Backend: true,
		"agent:" + s.Backend:                        true,
	}
	for _, i := range s.Items {
		if i.Server == localAgentServer {
			ids[i.Project] = true
			epochs["project:"+i.Project] = true
			epochs["permission:"+i.Project+":"+string(i.Backend)] = true
			epochs["agent:"+string(i.Backend)] = true
		}
	}
	// 用有序 SQL 生成目标事实，避免 map 遍历改变摘要。
	keys := make([]string, 0, len(ids))
	for id := range ids {
		keys = append(keys, id)
	}
	slices.Sort(keys)
	args := []any{scope.identity.User.ID}
	for _, id := range keys {
		args = append(args, id)
	}
	rows, err = tx.QueryContext(ctx, `SELECT id,path,archived,EXISTS(SELECT 1 FROM project_members m WHERE m.project_id=p.id AND m.user_id=?) FROM projects p WHERE id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(keys)), ",")+`) ORDER BY id`, args...)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var id, path string
		var archived, member bool
		if err = rows.Scan(&id, &path, &archived, &member); err != nil {
			break
		}
		if ids[id] {
			if archived {
				err = errWorkMandateChanged
				break
			}
			b, _ := json.Marshal([]any{id, path, archived, member})
			s.Targets = append(s.Targets, string(b))
			delete(ids, id)
		}
	}
	rowsErr = rows.Err()
	rows.Close()
	if err != nil {
		return s, err
	}
	if rowsErr != nil {
		return s, rowsErr
	}
	if len(ids) != 0 {
		return s, errWorkMandateChanged
	}
	// 复用准入的单调撤销代次；两次监测间移出再加入/禁用再启用也不能复活旧授权。
	keys = keys[:0]
	for key := range epochs {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	args = args[:0]
	for _, key := range keys {
		args = append(args, key)
	}
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(revision),0) FROM agent_work_delegation_epochs WHERE scope IN (`+strings.TrimSuffix(strings.Repeat("?,", len(keys)), ",")+`)`, args...).Scan(&s.AuthorityRevision); err != nil {
		return s, err
	}
	rows, err = tx.QueryContext(ctx, `SELECT id,generation FROM federation_peers WHERE EXISTS(SELECT 1 FROM agent_work_items i WHERE i.work_id=? AND i.spec_revision=? AND json_extract(i.body,'$.required')=1 AND NOT EXISTS(SELECT 1 FROM agent_work_items n WHERE n.item_id=i.item_id AND n.revision>i.revision) AND json_extract(i.body,'$.server')=federation_peers.id) ORDER BY id`, spec.WorkID, spec.Revision)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var id string
		var generation string
		if err = rows.Scan(&id, &generation); err != nil {
			break
		}
		b, _ := json.Marshal([]any{id, generation})
		s.Targets = append(s.Targets, string(b))
	}
	rowsErr = rows.Err()
	rows.Close()
	if err != nil {
		return s, err
	}
	if rowsErr != nil {
		return s, rowsErr
	}
	if s.Backend == string(chatmodel.BackendDSH) {
		source, ok := ctx.Value(workRecoveryDSHSourceKey{}).(string)
		if !ok || checkWorkRecoveryDSHSource(ctx, tx, scope.chat, source) != nil {
			return s, errWorkMandateChanged
		}
		s.DSHSource = source
	}
	body, err := json.Marshal(s)
	if err != nil {
		return s, err
	}
	if len(body) > workRecoveryDetailLimit {
		return s, errWorkMandateChanged
	}
	return s, nil
}

func workMandateUsable(m agentWorkMandate, now int64) bool {
	return m.State == "active" && now >= m.CreatedAt && now < m.ExpiresAt && m.SpentActiveSeconds < m.MaxActiveSeconds
}

func workMandateDuration(m agentWorkMandate) time.Duration {
	remaining := time.Duration(m.MaxActiveSeconds-m.SpentActiveSeconds) * time.Second
	expires := time.Until(time.UnixMilli(m.ExpiresAt))
	if expires < remaining {
		remaining = expires
	}
	return remaining
}
