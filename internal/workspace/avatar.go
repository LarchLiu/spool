package workspace

import (
	"fmt"
	"spool/internal/avatar"

	chatmodel "spool/internal/model"
)

// An empty seed follows the display name; a selected seed survives renames.
// Store only DiceBear options, never user-supplied SVG or external image URLs.
type Avatar = avatar.Config

func DefaultAvatar() Avatar { return Avatar{Style: "clay"} }

func (s *Store) SaveAvatar(user string, v Avatar) error {
	if !chatmodel.ValidID(user) {
		return fmt.Errorf("invalid user ID")
	}
	if err := v.Validate(); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`INSERT INTO user_avatars(user_id,style,seed)
		SELECT id,?,? FROM users WHERE id=? AND disabled=0
		ON CONFLICT(user_id) DO UPDATE SET style=excluded.style,seed=excluded.seed`, v.Style, v.Seed, user)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil {
		return err
	} else if count != 1 {
		return fmt.Errorf("user not found or disabled")
	}
	if err = bumpProfileRevision(tx); err != nil {
		return err
	}
	return s.notify(tx.Commit(), changeProfiles|changePresence)
}
