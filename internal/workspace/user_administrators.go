package workspace

import "database/sql"

// DefaultNewUserAdmin includes removed accounts, so hiding the first member
// never makes a later account the first one again.
func (s *Store) DefaultNewUserAdmin() (bool, error) {
	return defaultNewUserAdmin(s.db.QueryRow)
}

func defaultNewUserAdmin(query func(string, ...any) *sql.Row) (bool, error) {
	var admin bool
	err := query(`SELECT NOT EXISTS(SELECT 1 FROM users u WHERE NOT EXISTS(SELECT 1 FROM federation_users WHERE user_id=u.id))`).Scan(&admin)
	return admin, err
}

// Bootstrap only once. Removing an administrator later must survive reopening
// the store, even when no administrators remain.
func migrateUserAdministrators(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var initialized bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM meta WHERE key='user_administrators_initialized')`).Scan(&initialized); err != nil {
		return err
	}
	if !initialized {
		// Millisecond timestamps can tie; rowid preserves actual insertion order.
		// External identities and permanently removed accounts cannot bootstrap
		// this host's administrator role.
		if _, err := tx.Exec(`INSERT INTO user_administrators(user_id,enabled)
			SELECT u.id,1 FROM users u
			WHERE NOT EXISTS(SELECT 1 FROM federation_users WHERE user_id=u.id)
			AND NOT EXISTS(SELECT 1 FROM deleted_users WHERE user_id=u.id)
			ORDER BY u.created_at,u.rowid LIMIT 1`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO meta(key,value) VALUES('user_administrators_initialized','1')`); err != nil {
			return err
		}
	}
	return tx.Commit()
}
