package kanban

import (
	"context"
	"database/sql"
	"encoding/json"
)

// AssignNumber reserves a project-local number permanently, including deleted cards.
func AssignNumber(ctx context.Context, tx *sql.Tx, item *Item) error {
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO kanban_item_numbers(project_id,item_id,number)
		SELECT ?,?,COALESCE(MAX(number),0)+1 FROM kanban_item_numbers WHERE project_id=?`, item.Project, item.ID, item.Project)
	if err != nil {
		return err
	}
	return tx.QueryRowContext(ctx, `SELECT number FROM kanban_item_numbers WHERE project_id=? AND item_id=?`, item.Project, item.ID).Scan(&item.Number)
}

// InitializeNumbers gives existing cards stable numbers in their creation-ID order.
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
	var items []Item
	for rows.Next() {
		var body string
		var item Item
		if err = rows.Scan(&body); err == nil {
			err = json.Unmarshal([]byte(body), &item)
		}
		if err != nil {
			break
		}
		items = append(items, item)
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
	for _, item := range items {
		if err := AssignNumber(context.Background(), tx, &item); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE kanban_objects SET body=? WHERE kind='item' AND project_id=? AND id=?`, marshal(item), item.Project, item.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
