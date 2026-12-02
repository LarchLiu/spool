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

// Keep the last public projection for revision comparison, but never treat it
// as a source of migration candidates. Private choices aren't shared with Codex.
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
	id, thread              string
	codex, control, settled bool
}

// Use the navigation and control policies before considering a chat for either
// pin projection or migration. Plugin chats never belong in the main sidebar.
func (s *Store) sidebarChats(ctx context.Context, db sidebarDB, user, chat string) ([]sidebarChat, error) {
	query := `SELECT s.id,CASE WHEN s.backend='codex' THEN s.native_session_id ELSE '' END,` + controllableSessionSQL + `,
		EXISTS(SELECT 1 FROM meta WHERE key='codex-native-pin:'||s.native_session_id),s.backend,s.native_session_id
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
		if err := rows.Scan(&c.id, &c.thread, &c.control, &c.settled, &backend, &nativeID); err != nil {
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
	// Convert old read-only pins into personal choices and remove migrated
	// candidates. Absent bindings are never guessed to be read-only.
	kept := make([]string, 0, len(p.Account))
	for _, id := range p.Account {
		chat := byID[id]
		if chat.codex && !chat.control {
			if _, private := p.Private[id]; !private {
				p.Private[id] = true
				changed = true
			}
		}
		if _, private := p.Private[id]; !private && chat.thread != "" && (chat.settled || s.pinSettled[chat.thread]) {
			changed = true
			continue
		}
		kept = append(kept, id)
	}
	p.Account = kept
	oldPending := p.LegacyImportPending
	if c != nil && c.Initial != nil && p.LegacyImportPending {
		seen := make(map[string]bool, len(p.Account))
		for _, id := range p.Account {
			seen[id] = true
		}
		for _, id := range c.Initial.Pinned {
			chat, allowed := byID[id]
			if !allowed || seen[id] || len(p.Account) >= sidebarPersonalPinLimit || (chat.thread != "" && chat.control && (chat.settled || s.pinSettled[chat.thread])) {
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
		native := chat.thread != "" && chat.control
		if *c.Pinned && !native && !slices.Contains(p.Account, id) {
			if len(p.Account) >= sidebarPersonalPinLimit {
				return p.SidebarPreferences, fmt.Errorf("too many personal pinned chats")
			}
			p.Account = append([]string{id}, p.Account...)
			changed = true
		}
		if !*c.Pinned || native {
			n := len(p.Account)
			p.Account = slices.DeleteFunc(p.Account, func(v string) bool { return v == id })
			changed = changed || n != len(p.Account)
		}
		if chat.codex && !chat.control {
			if prior, exists := p.Private[id]; !exists || prior != *c.Pinned {
				p.Private[id] = *c.Pinned
				changed = true
			}
		} else if _, exists := p.Private[id]; exists {
			delete(p.Private, id)
			changed = true
		}
		p.LegacyImportPending = false
	}
	// Native snapshots are authoritative for the native subset, including a
	// confirmed absence outside the recent window. Keep persisted native pins
	// when the source has never provided a complete snapshot in this process.
	native := s.projectSidebarNative(p.Native, chats)
	changed = changed || !slices.Equal(p.Native, native)
	p.Native = native
	next := make([]string, 0, len(native)+len(p.Account))
	seen := make(map[string]bool, cap(next))
	for _, ids := range [][]string{native, p.Account} {
		for _, id := range ids {
			if choice, private := p.Private[id]; byID[id].id != "" && !seen[id] && (!private || choice) {
				seen[id] = true
				next = append(next, id)
			}
		}
	}
	visibleChanged := oldPending != p.LegacyImportPending || !slices.Equal(p.Pinned, next)
	if visibleChanged {
		p.Pinned, p.Revision = next, p.Revision+1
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
	return p.SidebarPreferences, nil
}

func (s *Store) sidebarPreferences(user string) (SidebarPreferences, error) {
	s.pinMu.Lock()
	defer s.pinMu.Unlock()
	return s.updateSidebar(context.Background(), user, nil)
}

func (s *Store) ChangeSidebarPreferences(user string, c SidebarPreferenceChange) (SidebarPreferences, error) {
	return s.changeSidebarPreferencesContext(context.Background(), user, c)
}

func (s *Store) changeSidebarPreferencesContext(ctx context.Context, user string, c SidebarPreferenceChange) (SidebarPreferences, error) {
	if err := c.Validate(); err != nil {
		return SidebarPreferences{}, err
	}
	if c.Pinned != nil {
		var p SidebarPreferences
		var native bool
		err := s.writeNativePin(ctx, user, c.ChatID, *c.Pinned, false, func() error {
			native = true
			var err error
			p, err = s.updateSidebar(context.WithoutCancel(ctx), user, &c)
			if err != nil {
				return fmt.Errorf("%w: %w", errNativePinProjection, err)
			}
			return nil
		})
		if native || err != nil {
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
