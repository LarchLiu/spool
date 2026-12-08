package kanban

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

const Schema = `
CREATE TABLE IF NOT EXISTS kanban_objects(kind TEXT NOT NULL,id TEXT NOT NULL,project_id TEXT NOT NULL DEFAULT '',owner_id TEXT NOT NULL DEFAULT '',version INTEGER NOT NULL,body TEXT NOT NULL,PRIMARY KEY(kind,id));
CREATE INDEX IF NOT EXISTS kanban_objects_project ON kanban_objects(kind,project_id,id);
CREATE TABLE IF NOT EXISTS kanban_item_numbers(project_id TEXT NOT NULL,item_id TEXT NOT NULL,number INTEGER NOT NULL,PRIMARY KEY(project_id,item_id),UNIQUE(project_id,number));
`

type Access interface {
	CanAccessProject(user, project string) bool
	CanCreateChat(user, project string) bool
}

type Store struct {
	DB      *sql.DB
	Access  Access
	Changed func()
}

// WriteAuthorization lets a scoped caller check its live permissions on the
// same snapshot as the write and serialize the final commit with revocation.
// Check must use tx, not acquire a second database connection.
type WriteAuthorization struct {
	Check  func(context.Context, *sql.Tx) error
	Commit func(func() error) error
}

func (a WriteAuthorization) commit(tx *sql.Tx) error {
	if a.Commit != nil {
		return a.Commit(tx.Commit)
	}
	return tx.Commit()
}

func (s *Store) changed() {
	if s.Changed != nil {
		s.Changed()
	}
}
func marshal(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}
func decode(body string, value any, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(body), value)
}

func saveObject(tx *sql.Tx, kind, id, project, owner string, version int, value any) error {
	if version == 1 {
		_, err := tx.Exec(`INSERT INTO kanban_objects VALUES(?,?,?,?,?,?)`, kind, id, project, owner, version, marshal(value))
		return err
	}
	res, err := tx.Exec(`UPDATE kanban_objects SET owner_id=?,version=?,body=? WHERE kind=? AND id=? AND version=?`, owner, version, marshal(value), kind, id, version-1)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return ErrConflict
	}
	return err
}

func queryObjects[T any](db interface {
	Query(string, ...any) (*sql.Rows, error)
}, kind, project string) ([]T, error) {
	rows, err := db.Query(`SELECT body FROM kanban_objects WHERE kind=? AND (?='' OR project_id=?) ORDER BY id`, kind, project, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var body string
		var value T
		if err = rows.Scan(&body); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(body), &value); err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, rows.Err()
}

func validText(value string, limit int) bool {
	return strings.TrimSpace(value) != "" && len(value) <= limit
}
