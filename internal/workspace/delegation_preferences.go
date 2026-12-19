package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	chatmodel "spool/internal/model"
)

// 委派设置属于当前用户，独立于客户端外观设置，未保存时全部关闭。
type DelegationPreferences struct {
	AutoDelegate  bool `json:"auto_delegate"`
	AutoSend      bool `json:"auto_send"`
	ParentReview  bool `json:"parent_review"`
	IncludeRemote bool `json:"include_remote"`
}

// 缺省字段保持服务器当前值；false 是明确撤销已保存设置，不能省略。
type DelegationPreferencesChange struct {
	AutoDelegate  *bool `json:"auto_delegate,omitempty"`
	AutoSend      *bool `json:"auto_send,omitempty"`
	ParentReview  *bool `json:"parent_review,omitempty"`
	IncludeRemote *bool `json:"include_remote,omitempty"`
}

func delegationPreferenceKey(user string) string { return "delegation:user:" + user }

func (s *Store) DelegationPreferences(user string) (DelegationPreferences, error) {
	return readDelegationPreferences(s.db.QueryRow, user)
}

func readDelegationPreferences(query func(string, ...any) *sql.Row, user string) (DelegationPreferences, error) {
	var preferences DelegationPreferences
	if user == "" {
		return preferences, errors.New("Delegation preferences require a user")
	}
	var body string
	err := query(`SELECT value FROM settings WHERE key=?`, delegationPreferenceKey(user)).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return preferences, nil
	}
	if err != nil {
		return preferences, err
	}
	err = json.Unmarshal([]byte(body), &preferences)
	return preferences, err
}

func (s *Store) SaveDelegationPreferences(user string, preferences DelegationPreferences) error {
	if user == "" {
		return errors.New("Delegation preferences require a user")
	}
	body, err := json.Marshal(preferences)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, delegationPreferenceKey(user), string(body))
	return err
}

// 单条语句在数据库内合并并返回完整设置，跨 Store/客户端并发也不会覆盖未修改的授权。
func (s *Store) UpdateDelegationPreferences(ctx context.Context, user string, change DelegationPreferencesChange) (DelegationPreferences, error) {
	var preferences DelegationPreferences
	if user == "" {
		return preferences, errors.New("Delegation preferences require a user")
	}
	patch, err := json.Marshal(change)
	if err != nil {
		return preferences, err
	}
	defaults, err := json.Marshal(preferences)
	if err != nil {
		return preferences, err
	}
	var body string
	err = s.db.QueryRowContext(ctx, `INSERT INTO settings(key,value) VALUES(?,json_patch(?,?))
		ON CONFLICT(key) DO UPDATE SET value=json_patch(settings.value,?) RETURNING value`,
		delegationPreferenceKey(user), string(defaults), string(patch), string(patch)).Scan(&body)
	if err != nil {
		return preferences, err
	}
	err = json.Unmarshal([]byte(body), &preferences)
	return preferences, err
}

// 设置只免除明确入口的主会话确认，不授予项目权限或改变原生权限模式。
func (p DelegationPreferences) Allows(operation, server string) bool {
	if server == "" || server != localAgentServer && !p.IncludeRemote {
		return false
	}
	switch operation {
	case "delegate":
		return p.AutoDelegate
	case "send":
		return p.AutoSend
	case "parent_review":
		return p.ParentReview
	default:
		return false
	}
}

// 事务持有 Store 连接时使用 tx.QueryRow，避免再次取连接并保证提交前读取最新策略。
func checkDelegationPolicy(query func(string, ...any) *sql.Row, user, operation, server string) error {
	preferences, err := readDelegationPreferences(query, user)
	if err != nil {
		return err
	}
	if !preferences.Allows(operation, server) {
		return errors.New("Delegation policy changed. Confirm the operation again.")
	}
	return nil
}

func (a *App) recordDelegationPolicyAction(ctx context.Context, identity authIdentity, chat, turn, title string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	request := chatmodel.ApprovalRequest{Kind: "permission", Title: title}
	kind, _ := request.ResponseAudit(chatmodel.ApprovalResponse{Allow: true, Decision: "allow"})
	action, err := a.store.recordTurnActionSource(chat, turn, identity.User.ID, kind, chatmodel.NewID(), request.AuditSummary(), "policy", "")
	if err != nil {
		return err
	}
	a.appendDelegationPolicyAction(chat, turn, action)
	return nil
}

// 提交成功后才更新运行中投影，不能让回滚的审计进入实时会话。
func (a *App) appendDelegationPolicyAction(chat, turn string, action chatmodel.TurnAction) {
	a.liveMu.Lock()
	if current, ok := a.live[chat]; ok && current.ID == turn {
		current.Actions = append(append([]chatmodel.TurnAction(nil), current.Actions...), action)
		a.live[chat] = current
	}
	a.liveMu.Unlock()
	a.store.changes.publish(changeNavigation)
}

func insertDelegationPolicyAction(tx *sql.Tx, grant agentMCPGrant, title string) (chatmodel.TurnAction, error) {
	request := chatmodel.ApprovalRequest{Kind: "permission", Title: title}
	kind, _ := request.ResponseAudit(chatmodel.ApprovalResponse{Allow: true, Decision: "allow"})
	action, err := insertTurnActionSource(tx, grant.chat, grant.turn, grant.identity.User.ID, kind, chatmodel.NewID(), request.AuditSummary(), "policy", "")
	if err == nil {
		_, err = tx.Exec(`UPDATE sessions SET updated_at=MAX(updated_at+1,?) WHERE id=?`, action.CreatedAt, grant.chat)
	}
	return action, err
}
