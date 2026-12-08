package kanban

import (
	"context"
	"database/sql"
	"encoding/json"
)

// AssignNumber reserves a project-local number permanently, including deleted threads.
func AssignNumber(ctx context.Context, tx *sql.Tx, thread *Thread) error {
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO kanban_item_numbers(project_id,item_id,number)
		SELECT ?,?,COALESCE(MAX(number),0)+1 FROM kanban_item_numbers WHERE project_id=?`, thread.Project, thread.ID, thread.Project)
	if err != nil {
		return err
	}
	return tx.QueryRowContext(ctx, `SELECT number FROM kanban_item_numbers WHERE project_id=? AND item_id=?`, thread.Project, thread.ID).Scan(&thread.Number)
}

// InitializeNumbers gives existing threads stable numbers in their creation-ID order.
func InitializeNumbers(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT body FROM kanban_objects WHERE kind='item' AND
		NOT EXISTS(SELECT 1 FROM kanban_item_numbers n WHERE n.project_id=kanban_objects.project_id AND n.item_id=kanban_objects.id)
		ORDER BY project_id,id`)
	if err != nil {
		return err
	}
	var threads []Thread
	for rows.Next() {
		var body string
		var thread Thread
		if err = rows.Scan(&body); err == nil {
			err = json.Unmarshal([]byte(body), &thread)
		}
		if err != nil {
			break
		}
		threads = append(threads, thread)
	}
	if err == nil {
		err = rows.Err()
	}
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	for _, thread := range threads {
		if err := AssignNumber(context.Background(), tx, &thread); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE kanban_objects SET body=? WHERE kind='item' AND project_id=? AND id=?`, marshal(thread), thread.Project, thread.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
