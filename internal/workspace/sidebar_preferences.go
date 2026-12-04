package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	chatmodel "spool/internal/model"
)

const sidebarPersonalPinLimit = 1000

type SidebarPreferences struct {
	Pinned              []string `json:"pinned"`
	InactiveNativePins  []string `json:"inactive_native_pins,omitempty"`
	Revision            int64    `json:"revision"`
	LegacyImportPending bool     `json:"legacy_import_pending"`
}

// Operations change only the selected preference. Initial imports an old
// device's personal pins once, without replacing native pins or other edits.
type SidebarPreferenceChange struct {
	ChatID  string              `json:"chat_id,omitempty"`
	Pinned  *bool               `json:"pinned,omitempty"`
	Initial *SidebarPreferences `json:"initial,omitempty"`
}

func (c SidebarPreferenceChange) Validate() error {
	if c.Initial != nil && c.ChatID == "" && c.Pinned == nil && len(c.Initial.Pinned) <= sidebarPersonalPinLimit {
		return nil
	}
	if c.Initial == nil && c.ChatID != "" && len(c.ChatID) <= 512 && c.Pinned != nil {
		return nil
	}
	return fmt.Errorf("invalid sidebar preference change")
}

func sidebarPreferenceKey(user string) string { return "sidebar:user:" + user }

// The cached projection only establishes order and revisions. Account contains
// personal pins and pending imports, never the shared Codex catalogue.
type sidebarRecord struct {
	SidebarPreferences
	Account []string        `json:"account_pinned"`
	Native  []string        `json:"native_pinned,omitempty"`
	Private map[string]bool `json:"personal_override,omitempty"`
}

type sidebarDB interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func readSidebarRecord(ctx context.Context, db sidebarDB, user string) (sidebarRecord, error) {
	p := sidebarRecord{SidebarPreferences: SidebarPreferences{Pinned: []string{}}, Private: map[string]bool{}}
	var body string
	err := db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, sidebarPreferenceKey(user)).Scan(&body)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	if err == nil {
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			return p, err
		}
	}
	if p.Account == nil { // account preferences from before native pins
		p.Account = append([]string{}, p.Pinned...)
		p.LegacyImportPending = p.Revision == 0
	}
	if p.Private == nil {
		p.Private = map[string]bool{}
	}
	return p, nil
}

func writeSidebarRecord(ctx context.Context, db sidebarDB, user string, p sidebarRecord) error {
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, sidebarPreferenceKey(user), string(body))
	return err
}

func readSidebarPreferences(db sidebarDB, user string) (SidebarPreferences, error) {
	p, err := readSidebarRecord(context.Background(), db, user)
	return p.SidebarPreferences, err
}

var errSidebarChatAccess = errors.New("chat access denied")
var errNativePinProjection = errors.New("Codex updated, but the sidebar could not be saved")

type sidebarChat struct {
	id, thread     string
	codex, control bool
}

// Use the navigation and control policies before considering a chat for either
// pin projection or migration. Plugin chats never belong in the main sidebar.
func (s *Store) sidebarChats(ctx context.Context, db sidebarDB, user, chat string) ([]sidebarChat, error) {
	query := `SELECT s.id,CASE WHEN s.backend='codex' THEN s.native_session_id ELSE '' END,` + controllableSessionSQL + `,s.backend,s.native_session_id
		FROM sessions s JOIN projects p ON p.id=s.project_id
		JOIN project_members m ON m.project_id=p.id AND m.user_id=? JOIN users u ON u.id=m.user_id AND u.disabled=0
		LEFT JOIN users owner ON owner.id=s.user_id
		WHERE p.archived=0 AND ` + mainSessionSQL + ` AND ` + visibleSessionSQL + `
		AND (s.user_id=u.id OR p.shared_chats=1 OR EXISTS(SELECT 1 FROM chat_collaborators WHERE session_id=s.id AND user_id=u.id))
		AND (owner.disabled=0 OR EXISTS(SELECT 1 FROM automation_chats WHERE session_id=s.id) OR EXISTS(SELECT 1 FROM local_sessions WHERE session_id=s.id))`
	args := []any{user}
	if chat != "" {
		query += ` AND s.id=?`
		args = append(args, chat)
	}
	rows, err := db.QueryContext(ctx, query+` ORDER BY s.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var chats []sidebarChat
	for rows.Next() {
		var c sidebarChat
		var backend chatmodel.Backend
		var nativeID string
		if err := rows.Scan(&c.id, &c.thread, &c.control, &backend, &nativeID); err != nil {
			return nil, err
		}
		c.codex = backend == chatmodel.BackendCodex
		if !s.nativeSessionArchived(backend, nativeID) {
			chats = append(chats, c)
		}
	}
	return chats, rows.Err()
}

// The caller holds pinMu. The transaction owns both the account edit and its
// resulting revision. No provider calls run in this transaction or under pinMu.
func (s *Store) updateSidebar(ctx context.Context, user string, c *SidebarPreferenceChange) (SidebarPreferences, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SidebarPreferences{}, err
	}
	defer tx.Rollback()
	p, err := readSidebarRecord(ctx, tx, user)
	if err != nil {
		return SidebarPreferences{}, err
	}
	chats, err := s.sidebarChats(ctx, tx, user, "")
	if err != nil {
		return SidebarPreferences{}, err
	}
	byID := make(map[string]sidebarChat, len(chats))
	for _, chat := range chats {
		byID[chat.id] = chat
	}
	changed := false
	// An existing personal choice stays personal if control is lost. It may
	// still be displayed as long as the account can read the chat.
	for _, id := range p.Account {
		if chat := byID[id]; chat.codex && !chat.control && !p.Private[id] {
			p.Private[id] = true
			changed = true
		}
	}
	oldPending := p.LegacyImportPending
	if c != nil && c.Pinned != nil {
		// 个人操作不等待原生 RPC；先撤销同一会话的旧意图，迟到的确认无法覆盖它。
		result, err := tx.ExecContext(ctx, `DELETE FROM sidebar_native_pin_intents WHERE user_id=? AND session_id=?`, user, c.ChatID)
		if err != nil {
			return p.SidebarPreferences, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return p.SidebarPreferences, err
		}
		changed = changed || n != 0
	}
	recovered, err := consumeNativePinIntents(ctx, tx, user, &p, byID)
	if err != nil {
		return p.SidebarPreferences, err
	}
	changed = changed || recovered
	owned, err := sidebarNativePins(ctx, tx, user)
	if err != nil {
		return p.SidebarPreferences, err
	}
	if c != nil && c.Initial != nil && p.LegacyImportPending {
		seen := make(map[string]bool, len(p.Account))
		for _, id := range p.Account {
			seen[id] = true
		}
		for _, id := range c.Initial.Pinned {
			chat, allowed := byID[id]
			if !allowed || seen[id] || (chat.thread != "" && owned[id] == chat.thread) || len(p.Account) >= sidebarPersonalPinLimit {
				continue
			}
			if chat.codex && !chat.control {
				p.Private[id] = true
			}
			seen[id] = true
			p.Account = append(p.Account, id)
		}
		p.LegacyImportPending, changed = false, true
	} else if c != nil && c.Pinned != nil {
		id := c.ChatID
		chat, allowed := byID[id]
		if *c.Pinned && !allowed {
			return p.SidebarPreferences, errSidebarChatAccess
		}
		if *c.Pinned && !slices.Contains(p.Account, id) {
			if len(p.Account) >= sidebarPersonalPinLimit {
				return p.SidebarPreferences, fmt.Errorf("too many personal pinned chats")
			}
			p.Account = append([]string{id}, p.Account...)
			changed = true
		}
		if !*c.Pinned {
			n := len(p.Account)
			p.Account = slices.DeleteFunc(p.Account, func(v string) bool { return v == id })
			changed = changed || n != len(p.Account)
			if owned[id] != "" {
				if _, err := tx.ExecContext(ctx, `DELETE FROM sidebar_native_pins WHERE user_id=? AND session_id=?`, user, id); err != nil {
					return p.SidebarPreferences, err
				}
				delete(owned, id)
				changed = true
			}
		}
		if *c.Pinned && chat.codex && !chat.control {
			if !p.Private[id] {
				p.Private[id] = true
				changed = true
			}
		} else if _, exists := p.Private[id]; exists {
			delete(p.Private, id)
			changed = true
		}
		p.LegacyImportPending = false
	}
	// The native list supplies order and presence, never account ownership.
	native, inactive := s.projectSidebarNative(p.Native, chats, owned)
	changed = changed || !slices.Equal(p.Native, native)
	p.Native = native
	inactive = slices.DeleteFunc(inactive, func(id string) bool { return slices.Contains(p.Account, id) })
	next := make([]string, 0, len(native)+len(p.Account))
	seen := make(map[string]bool, cap(next))
	for _, ids := range [][]string{native, p.Account} {
		for _, id := range ids {
			if byID[id].id != "" && !seen[id] {
				seen[id] = true
				next = append(next, id)
			}
		}
	}
	visibleChanged := oldPending != p.LegacyImportPending || !slices.Equal(p.Pinned, next) || !slices.Equal(p.InactiveNativePins, inactive)
	if visibleChanged {
		p.Pinned, p.InactiveNativePins, p.Revision = next, inactive, p.Revision+1
	}
	if !changed && !visibleChanged {
		return p.SidebarPreferences, nil
	}
	if err := writeSidebarRecord(ctx, tx, user, p); err != nil {
		return SidebarPreferences{}, err
	}
	if err := tx.Commit(); err != nil {
		return SidebarPreferences{}, err
	}
	if recovered {
		// 任何恢复路径都必须使其他已连接设备重新读取导航。
		s.changes.publish(changeNavigation)
	}
	return p.SidebarPreferences, nil
}

func (s *Store) sidebarPreferences(user string) (SidebarPreferences, error) {
	s.pinMu.Lock()
	defer s.pinMu.Unlock()
	ctx := context.Background()
	for intent := range s.pinConfirmed {
		if intent.user == user {
			_ = s.confirmNativePin(ctx, intent)
		}
	}
	return s.updateSidebar(ctx, user, nil)
}

func (s *Store) ChangeSidebarPreferences(user string, c SidebarPreferenceChange) (SidebarPreferences, error) {
	return s.changeSidebarPreferencesContext(context.Background(), user, c)
}

func (s *Store) changeSidebarPreferencesContext(ctx context.Context, user string, c SidebarPreferenceChange) (SidebarPreferences, error) {
	if err := c.Validate(); err != nil {
		return SidebarPreferences{}, err
	}
	if c.Pinned != nil {
		if !*c.Pinned {
			return s.unpinSidebarChat(ctx, user, c)
		}
		p, handled, err := s.writeNativePin(ctx, user, c.ChatID, false, nil)
		if handled || err != nil {
			return p, err
		}
	}
	s.pinMu.Lock()
	p, err := s.updateSidebar(ctx, user, &c)
	s.pinMu.Unlock()
	if err == nil {
		s.changes.publish(changeNavigation)
	}
	return p, err
}
