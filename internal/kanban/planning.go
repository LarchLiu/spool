package kanban

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

func (s *Store) CanEditPlanning(user, project string) bool {
	return s.Access.CanAccessProject(user, project) && s.Access.CanCreateChat(user, project)
}

// CheckPlanningDraftAccess checks project create permission supplied by the caller's transaction.
func CheckPlanningDraftAccess(ctx context.Context, tx *sql.Tx, user, project string, canCreate bool) error {
	if canCreate {
		return nil
	}
	return ErrPermission
}

const maxPlanningItems = 5000

var ErrPlanningItemLimit = errors.New("Project item limit reached")

func checkPlanningItemCapacity(ctx context.Context, tx *sql.Tx, project string, added int) error {
	if added == 0 {
		return nil
	}
	var count int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM kanban_objects
		WHERE kind='item' AND project_id=? AND COALESCE(json_extract(body,'$.deleted'),0)=0`, project).Scan(&count)
	if err == nil && count+added > maxPlanningItems {
		return ErrPlanningItemLimit
	}
	return err
}

// InsertPlanningDraft creates a board item. It lets the
// caller commit a reviewed source reference and the new draft together.
func InsertPlanningDraft(ctx context.Context, tx *sql.Tx, project, title, description string) (string, error) {
	if !validText(title, 640) || len(description) > 65536 {
		return "", fmt.Errorf("Invalid item or size limit exceeded")
	}
	if err := checkPlanningItemCapacity(ctx, tx, project, 1); err != nil {
		return "", err
	}
	item := Item{ID: id(), Project: project, Version: 1, ContentVersion: 1, Title: title, Description: description, Status: "draft", Updated: now()}
	if err := AssignNumber(ctx, tx, &item); err != nil {
		return "", err
	}
	if err := saveObject(tx, "item", item.ID, project, "", item.Version, item); err != nil {
		return "", err
	}
	return item.ID, nil
}

type Board struct {
	Items       []Item       `json:"items"`
	Collections []Collection `json:"collections"`
	Views       []View       `json:"views"`
	CanEdit     bool         `json:"can_edit"`
}

type ExtractItems struct {
	RequestID  string `json:"request_id"`
	Markdown   string `json:"markdown"`
	Collection string `json:"collection_id"`
}

func (s *Store) ExtractItems(user, project string, input ExtractItems) ([]Item, error) {
	if !s.CanEditPlanning(user, project) {
		return nil, ErrPermission
	}
	if !validText(input.RequestID, 128) || len(input.Markdown) > 65536 {
		return nil, fmt.Errorf("Invalid extraction request")
	}
	key := project + ":" + user + ":" + input.RequestID
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(marshal(input))))
	var saved struct {
		Digest string
		Items  []Item
	}
	ctx := context.Background()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var body string
	err = tx.QueryRowContext(ctx, `SELECT body FROM kanban_objects WHERE kind='planning_request' AND id=?`, key).Scan(&body)
	if err = decode(body, &saved, err); err == nil {
		if saved.Digest != digest {
			return nil, ErrConflict
		}
		for i := range saved.Items {
			if err := tx.QueryRowContext(ctx, `SELECT number FROM kanban_item_numbers WHERE project_id=? AND item_id=?`, project, saved.Items[i].ID).Scan(&saved.Items[i].Number); err != nil {
				return nil, err
			}
		}
		return saved.Items, nil
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if input.Collection != "" {
		if err := checkPlanningCollections(ctx, tx, project, []string{input.Collection}); err != nil {
			return nil, err
		}
	}
	matches := regexp.MustCompile(`(?m)^\s*[-*+]\s+\[[ xX]\]\s+(.+?)\s*$`).FindAllStringSubmatch(input.Markdown, -1)
	if len(matches) == 0 || len(matches) > 50 {
		return nil, fmt.Errorf("Select 1–50 Markdown checklist entries")
	}
	if err := checkPlanningItemCapacity(ctx, tx, project, len(matches)); err != nil {
		return nil, err
	}
	items := []Item{}
	for _, match := range matches {
		if !validText(match[1], 640) {
			return nil, fmt.Errorf("Checklist title is too long")
		}
		refs := []string{}
		if input.Collection != "" {
			refs = append(refs, input.Collection)
		}
		item := Item{ID: id(), Project: project, Version: 1, ContentVersion: 1, Title: match[1], Status: "draft", Priority: "P2", Collections: refs, Labels: []string{}, Updated: now()}
		if err = AssignNumber(context.Background(), tx, &item); err != nil {
			return nil, err
		}
		if err = saveObject(tx, "item", item.ID, project, "", 1, item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	saved.Digest, saved.Items = digest, items
	if err = saveObject(tx, "planning_request", key, project, user, 1, saved); err != nil {
		return nil, ErrConflict
	}
	err = tx.Commit()
	if err == nil {
		s.changed()
	}
	return items, err
}

func (s *Store) Board(user, project string) (Board, error) {
	var b Board
	if !s.Access.CanAccessProject(user, project) {
		return b, ErrNotFound
	}
	// Read related objects from one snapshot so exports cannot mix card or
	// view references from before a collection deletion with its new state.
	tx, err := s.DB.Begin()
	if err != nil {
		return b, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT body FROM kanban_objects
		WHERE kind='item' AND project_id=? AND COALESCE(json_extract(body,'$.deleted'),0)=0 ORDER BY id`, project)
	if err != nil {
		return b, err
	}
	b.Items, err = readPlanningItems(rows)
	if err != nil {
		return b, err
	}
	b.Collections, err = queryObjects[Collection](tx, "collection", project)
	if err != nil {
		return b, err
	}
	b.Views, err = queryObjects[View](tx, "view", project)
	if err != nil {
		return b, err
	}
	if err := tx.Commit(); err != nil {
		return b, err
	}
	views := []View{}
	for _, v := range b.Views {
		if v.Owner == user && !v.Deleted {
			views = append(views, v)
		}
	}
	b.Views = views
	collections := []Collection{}
	for _, c := range b.Collections {
		if !c.Deleted {
			collections = append(collections, c)
		}
	}
	b.Collections = collections
	b.CanEdit = s.CanEditPlanning(user, project)
	return b, nil
}

// PlanningItemsPage returns only visible board cards, without loading saved
// views, collections, or execution details. IDs give a stable paging order.
func (s *Store) PlanningItemsPage(ctx context.Context, user, project, after, status string, limit int) (Page[Item], error) {
	if !s.Access.CanAccessProject(user, project) {
		return Page[Item]{}, ErrNotFound
	}
	if limit < 1 || limit > 100 {
		return Page[Item]{}, fmt.Errorf("Invalid page size")
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT i.body FROM kanban_objects i
 WHERE i.kind='item' AND i.project_id=? AND COALESCE(json_extract(i.body,'$.deleted'),0)=0
 AND (?='' OR (COALESCE(json_extract(i.body,'$.archived'),0)=0 AND json_extract(i.body,'$.status')=?))
 AND (?='' OR EXISTS (SELECT 1 FROM kanban_objects cursor WHERE cursor.kind='item' AND cursor.project_id=i.project_id AND cursor.id=?))
 AND i.id>? ORDER BY i.id LIMIT ?`, project, status, status, after, after, after, limit+1)
	if err != nil {
		return Page[Item]{}, err
	}
	items, err := readPlanningItems(rows)
	if err != nil {
		return Page[Item]{}, err
	}
	return Paginate(items, "", limit, func(i Item) string { return i.ID }), nil
}

func readPlanningItems(rows *sql.Rows) ([]Item, error) {
	defer rows.Close()
	items := []Item{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var item Item
		if err := json.Unmarshal([]byte(body), &item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// PlanningItem reads one card without loading the board.
func (s *Store) PlanningItem(ctx context.Context, user, project, key string) (Item, error) {
	if !s.Access.CanAccessProject(user, project) {
		return Item{}, ErrNotFound
	}
	return readPlanningItem(ctx, s.DB, project, key)
}

func readPlanningItem(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, project, key string) (Item, error) {
	var body string
	var item Item
	err := db.QueryRowContext(ctx, `SELECT body FROM kanban_objects WHERE kind='item' AND project_id=? AND id=?`, project, key).Scan(&body)
	if err := decode(body, &item, err); err != nil {
		return Item{}, err
	}
	if item.Deleted {
		return Item{}, ErrNotFound
	}
	return item, nil
}

// PlanningItemPatch edits only card fields, preserving the other stored metadata.
type PlanningItemPatch struct {
	Title, Description, Acceptance, Status, Priority *string
}

func (s *Store) PatchPlanningItem(ctx context.Context, user, project, id string, version int, patch PlanningItemPatch, auth WriteAuthorization) (Item, error) {
	if auth.Check == nil || !s.CanEditPlanning(user, project) {
		return Item{}, ErrPermission
	}
	var body string
	var item Item
	err := s.DB.QueryRowContext(ctx, `SELECT body FROM kanban_objects WHERE kind='item' AND project_id=? AND id=?`, project, id).Scan(&body)
	if err = decode(body, &item, err); err != nil {
		return Item{}, err
	}
	if item.Deleted {
		return Item{}, ErrNotFound
	}
	if item.Version != version {
		return Item{}, ErrConflict
	}
	if patch.Title != nil {
		item.Title = *patch.Title
	}
	if patch.Description != nil {
		item.Description = *patch.Description
	}
	if patch.Acceptance != nil {
		item.Acceptance = *patch.Acceptance
	}
	if patch.Priority != nil {
		item.Priority = *patch.Priority
	}
	if patch.Status != nil {
		item.Status = *patch.Status
	}
	return s.saveItem(ctx, user, project, item, auth)
}

func (s *Store) SaveItem(user, project string, item Item) (Item, error) {
	return s.saveItem(context.Background(), user, project, item, WriteAuthorization{})
}

func (s *Store) SaveItemContext(ctx context.Context, user, project string, item Item, auth WriteAuthorization) (Item, error) {
	if auth.Check == nil {
		return item, ErrPermission
	}
	return s.saveItem(ctx, user, project, item, auth)
}

func (s *Store) saveItem(ctx context.Context, user, project string, item Item, auth WriteAuthorization) (Item, error) {
	var canCreate bool
	if auth.Check == nil {
		if !s.Access.CanAccessProject(user, project) {
			return item, ErrPermission
		}
		canCreate = s.Access.CanCreateChat(user, project)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return item, err
	}
	defer tx.Rollback()
	if auth.Check != nil {
		err = auth.Check(ctx, tx)
	} else {
		err = CheckPlanningDraftAccess(ctx, tx, user, project, canCreate)
	}
	if err != nil {
		return item, err
	}
	if !validText(item.Title, 640) || len(item.Description)+len(item.Acceptance) > 65536 || len(item.Labels) > 30 || len(item.Collections) > 50 {
		return item, fmt.Errorf("Invalid item or size limit exceeded")
	}
	if item.Priority != "" && item.Priority != "P1" && item.Priority != "P2" && item.Priority != "P3" {
		return item, fmt.Errorf("Invalid priority")
	}
	if err := checkPlanningCollections(ctx, tx, project, item.Collections); err != nil {
		return item, err
	}
	item.Project = project
	newItem := item.ID == ""
	var old Item
	if newItem {
		if item.Status != "" && item.Status != "draft" && item.Status != "ready" {
			return item, fmt.Errorf("New items must start as draft or ready")
		}
	} else {
		var body string
		err := tx.QueryRowContext(ctx, `SELECT body FROM kanban_objects WHERE kind='item' AND project_id=? AND id=?`, project, item.ID).Scan(&body)
		if err := decode(body, &old, err); err != nil {
			return item, err
		}
		if old.Version != item.Version {
			return item, ErrConflict
		}
		item.Number = old.Number
		item.ContentVersion = old.ContentVersion
		if old.Title != item.Title || old.Description != item.Description || old.Acceptance != item.Acceptance {
			item.ContentVersion++
		}
	}
	if !item.Deleted && (newItem || old.Deleted) {
		if err := checkPlanningItemCapacity(ctx, tx, project, 1); err != nil {
			return item, err
		}
	}
	if newItem {
		item.ID = id()
		item.Version = 0
		item.ContentVersion = 1
		if err := AssignNumber(ctx, tx, &item); err != nil {
			return item, err
		}
	}
	if item.Status == "" {
		item.Status = "draft"
	}
	if !contains([]string{"draft", "ready", "running", "review", "done", "canceled"}, item.Status) {
		return item, fmt.Errorf("Invalid planning status")
	}
	item.Version++
	item.Updated = now()
	err = saveObject(tx, "item", item.ID, project, "", item.Version, item)
	if err == nil {
		err = auth.commit(tx)
	}
	if err == nil {
		s.changed()
	}
	return item, err
}

func checkPlanningCollections(ctx context.Context, tx *sql.Tx, project string, keys []string) error {
	for _, key := range keys {
		var c Collection
		var body string
		err := tx.QueryRowContext(ctx, `SELECT body FROM kanban_objects WHERE kind='collection' AND project_id=? AND id=?`, project, key).Scan(&body)
		if err := decode(body, &c, err); err != nil {
			return err
		}
		if c.Deleted {
			return ErrNotFound
		}
	}
	return nil
}

const maxProjectCollections = 50
const maxPersonalViews = 100

func countPersonalViews(tx *sql.Tx, project, user string) (int, error) {
	var count int
	err := tx.QueryRow(`SELECT count(*) FROM kanban_objects WHERE kind='view' AND project_id=? AND owner_id=?`, project, user).Scan(&count)
	return count, err
}

func countCollections(tx *sql.Tx, project string) (int, error) {
	var count int
	err := tx.QueryRow(`SELECT count(*) FROM kanban_objects WHERE kind='collection' AND project_id=? AND COALESCE(json_extract(body,'$.deleted'),0)=0`, project).Scan(&count)
	return count, err
}

func checkCollectionCapacity(tx *sql.Tx, project string, added int) error {
	count, err := countCollections(tx, project)
	if err == nil && count+added > maxProjectCollections {
		return fmt.Errorf("Collection limit reached")
	}
	return err
}

func (s *Store) SaveCollection(user, project string, c Collection) (Collection, error) {
	if !s.CanEditPlanning(user, project) {
		return c, ErrPermission
	}
	if !validText(c.Name, 320) || len(c.Description) > 65536 {
		return c, fmt.Errorf("Invalid collection")
	}
	if len(c.Order) > 5000 {
		return c, fmt.Errorf("Collection order limit exceeded")
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return c, err
	}
	defer tx.Rollback()
	newCollection := c.ID == ""
	var old Collection
	if newCollection {
		c.ID = id()
		c.Version = 0
	} else {
		var body string
		err = tx.QueryRow(`SELECT body FROM kanban_objects WHERE kind='collection' AND id=? AND project_id=?`, c.ID, project).Scan(&body)
		if err = decode(body, &old, err); err != nil {
			return c, err
		}
	}
	if (newCollection || old.Deleted) && !c.Deleted {
		if err = checkCollectionCapacity(tx, project, 1); err != nil {
			return c, err
		}
	}
	c.Project = project
	c.Version++
	if err := saveObject(tx, "collection", c.ID, project, "", c.Version, c); err != nil {
		return c, err
	}
	if c.Deleted {
		if err := removeCollectionReferences(tx, project, c.ID); err != nil {
			return c, err
		}
	}
	err = tx.Commit()
	if err == nil {
		s.changed()
	}
	return c, err
}

func removeCollectionReferences(tx *sql.Tx, project, key string) error {
	_, err := tx.Exec(`UPDATE kanban_objects
		SET body=json_set(body, '$.collections', json((
			SELECT json_group_array(value ORDER BY key) FROM json_each(body, '$.collections') WHERE value<>?
		)), '$.version', version+1), version=version+1
		WHERE project_id=? AND kind IN ('item','view')
		AND EXISTS (SELECT 1 FROM json_each(body, '$.collections') WHERE value=?)`, key, project, key)
	return err
}

func (s *Store) SaveView(user, project string, v View) (View, error) {
	if !s.Access.CanAccessProject(user, project) {
		return v, ErrNotFound
	}
	if err := validateView(v); err != nil {
		return v, err
	}
	ctx := context.Background()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return v, err
	}
	defer tx.Rollback()
	if err := checkPlanningCollections(ctx, tx, project, v.Collections); err != nil {
		return v, err
	}
	if v.ID == "" {
		count, err := countPersonalViews(tx, project, user)
		if err != nil {
			return v, err
		}
		if count >= maxPersonalViews {
			return v, fmt.Errorf("Saved view limit reached")
		}
		v.ID = id()
		v.Version = 0
	} else {
		var version int
		err := tx.QueryRow(`SELECT version FROM kanban_objects WHERE kind='view' AND project_id=? AND owner_id=? AND id=?`, project, user, v.ID).Scan(&version)
		if errors.Is(err, sql.ErrNoRows) {
			return v, ErrNotFound
		}
		if err != nil {
			return v, err
		}
		if version != v.Version {
			return v, ErrConflict
		}
	}
	v.Owner = user
	v.Project = project
	v.Version++
	err = saveObject(tx, "view", v.ID, project, user, v.Version, v)
	if err == nil {
		err = tx.Commit()
	}
	if err == nil {
		s.changed()
	}
	return v, err
}

func validateView(v View) error {
	if (v.Type != "kanban" && v.Type != "table") || v.SchemaVersion != 1 || !validText(v.Name, 320) || !contains([]string{"", "status", "priority", "assignee"}, v.Group) || !contains([]string{"", "manual", "title", "priority", "updated_at", "status"}, v.Sort) || len(v.Columns) > 5 || len(v.Order) > 5000 || len(v.Collections) > 50 || len(v.Search) > 640 {
		return fmt.Errorf("unsupported_view_config")
	}
	for _, column := range v.Columns {
		if !contains([]string{"title", "status", "priority", "assignee", "labels"}, column) {
			return fmt.Errorf("unsupported_view_config")
		}
	}
	return nil
}

func (s *Store) CopyCollection(user, project, key string, version int) (Collection, error) {
	if !s.CanEditPlanning(user, project) {
		return Collection{}, ErrPermission
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return Collection{}, err
	}
	defer tx.Rollback()
	if err := checkCollectionCapacity(tx, project, 1); err != nil {
		return Collection{}, err
	}
	var source Collection
	var body string
	err = tx.QueryRow(`SELECT body FROM kanban_objects WHERE kind='collection' AND id=? AND project_id=?`, key, project).Scan(&body)
	if err = decode(body, &source, err); err != nil {
		return source, err
	}
	if source.Deleted {
		return source, ErrNotFound
	}
	if source.Version != version {
		return source, ErrConflict
	}
	// Copy the stored planning cards into the new collection.
	items, err := queryObjects[Item](tx, "item", project)
	if err != nil {
		return source, err
	}
	copy := source
	copy.ID = id()
	copy.Name += " (copy)"
	copy.Version = 1
	if err = saveObject(tx, "collection", copy.ID, project, "", 1, copy); err != nil {
		return copy, err
	}
	for _, item := range items {
		if item.Deleted || !contains(item.Collections, key) {
			continue
		}
		item.Collections = append(item.Collections, copy.ID)
		item.Version++
		if err = saveObject(tx, "item", item.ID, project, "", item.Version, item); err != nil {
			return copy, err
		}
	}
	err = tx.Commit()
	if err == nil {
		s.changed()
	}
	return copy, err
}
