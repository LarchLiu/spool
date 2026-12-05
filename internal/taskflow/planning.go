package taskflow

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

func (s *Store) CanEditPlanning(user, project string) bool {
	if !s.Access.CanAccessProject(user, project) {
		return false
	}
	config, err := s.Config(project)
	// Bootstrap planning only; execution, review, and merge still require
	// an explicit project task configuration.
	if errors.Is(err, ErrNotConfigured) {
		return s.Access.CanCreateChat(user, project)
	}
	return err == nil && config.allows(user, "edit", "")
}

// CheckPlanningDraftAccess applies the board's current edit policy inside a
// caller-owned transaction. The caller has already checked project membership
// and supplies the member's create permission for unconfigured boards.
func CheckPlanningDraftAccess(ctx context.Context, tx *sql.Tx, user, project string, canCreate bool) error {
	var body string
	err := tx.QueryRowContext(ctx, `SELECT body FROM taskflow_objects WHERE kind='project_config' AND id=?`, project).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		if canCreate {
			return nil
		}
		return ErrPermission
	}
	var config ProjectConfig
	if err := decode(body, &config, err); err != nil {
		return err
	}
	if !config.allows(user, "edit", "") {
		return ErrPermission
	}
	return nil
}

const maxPlanningItems = 5000

var ErrPlanningItemLimit = errors.New("Project item limit reached")

// InsertPlanningDraft creates only a board item, not a task. It lets the
// caller commit a reviewed source reference and the new draft together.
func InsertPlanningDraft(ctx context.Context, tx *sql.Tx, project, title, description string) (string, error) {
	if !validText(title, 640) || len(description) > 65536 {
		return "", fmt.Errorf("Invalid item or size limit exceeded")
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM taskflow_objects WHERE kind='item' AND project_id=?`, project).Scan(&count); err != nil {
		return "", err
	}
	if count >= maxPlanningItems {
		return "", ErrPlanningItemLimit
	}
	item := Item{ID: id(), Project: project, Version: 1, ContentVersion: 1, Title: title, Description: description, Status: "draft", Updated: now()}
	if err := saveObject(tx, "item", item.ID, project, "", item.Version, item); err != nil {
		return "", err
	}
	return item.ID, nil
}

type Board struct {
	Items       []Item       `json:"items"`
	Collections []Collection `json:"collections"`
	Views       []View       `json:"views"`
	Tasks       []Task       `json:"tasks"`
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
	if s.object("planning_request", key, &saved) == nil {
		if saved.Digest != digest {
			return nil, ErrConflict
		}
		return saved.Items, nil
	}
	if input.Collection != "" {
		var c Collection
		if s.object("collection", input.Collection, &c) != nil || c.Project != project || c.Deleted {
			return nil, ErrNotFound
		}
	}
	matches := regexp.MustCompile(`(?m)^\s*[-*+]\s+\[[ xX]\]\s+(.+?)\s*$`).FindAllStringSubmatch(input.Markdown, -1)
	if len(matches) == 0 || len(matches) > 50 {
		return nil, fmt.Errorf("Select 1–50 Markdown checklist entries")
	}
	all, err := listObjects[Item](s, "item", project)
	if err != nil {
		return nil, err
	}
	if len(all)+len(matches) > 5000 {
		return nil, fmt.Errorf("Project item limit reached")
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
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
	items, err := listObjects[Item](s, "item", project)
	if err != nil {
		return b, err
	}
	b.Collections, err = listObjects[Collection](s, "collection", project)
	if err != nil {
		return b, err
	}
	b.Views, err = listObjects[View](s, "view", project)
	if err != nil {
		return b, err
	}
	views := []View{}
	for _, v := range b.Views {
		if v.Owner == user && !v.Deleted {
			views = append(views, v)
		}
	}
	b.Views = views
	b.Tasks, err = s.Tasks(user, project)
	if err != nil {
		return b, err
	}
	byItem := map[string]Task{}
	for i, t := range b.Tasks {
		byItem[t.Item] = t
		b.Tasks[i] = s.Redact(t, user)
	}
	b.Items = []Item{}
	for _, item := range items {
		if item.Deleted {
			continue
		}
		if t, ok := byItem[item.ID]; ok {
			item = projectPlanningItem(item, t)
		}
		b.Items = append(b.Items, item)
	}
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
	rows, err := s.DB.QueryContext(ctx, `SELECT i.body, COALESCE(t.id,''), COALESCE(t.status,''),
		COALESCE(json_extract(t.body,'$.execution_kind'),''), COALESCE(json_extract(t.body,'$.source_version'),0)
		FROM taskflow_objects i
		LEFT JOIN project_task_sources src ON src.project_id=i.project_id AND src.item_id=i.id
		LEFT JOIN project_tasks t ON t.project_id=i.project_id AND t.id=src.task_id
		WHERE i.kind='item' AND i.project_id=? AND COALESCE(json_extract(i.body,'$.deleted'),0)=0
		AND (?='' OR (src.task_id IS NULL AND COALESCE(json_extract(i.body,'$.archived'),0)=0 AND json_extract(i.body,'$.status')=?))
		AND (?='' OR EXISTS (SELECT 1 FROM taskflow_objects cursor
			WHERE cursor.kind='item' AND cursor.project_id=i.project_id AND cursor.id=?))
		AND i.id>? ORDER BY i.id LIMIT ?`, project, status, status, after, after, after, limit+1)
	if err != nil {
		return Page[Item]{}, err
	}
	defer rows.Close()
	items := make([]Item, 0, limit+1)
	for rows.Next() {
		var body string
		var t Task
		if err := rows.Scan(&body, &t.ID, &t.Status, &t.Kind, &t.SourceVersion); err != nil {
			return Page[Item]{}, err
		}
		var item Item
		if err := json.Unmarshal([]byte(body), &item); err != nil {
			return Page[Item]{}, err
		}
		if t.ID != "" {
			item = projectPlanningItem(item, t)
		}
		items = append(items, item)
	}
	return Paginate(items, "", limit, func(i Item) string { return i.ID }), rows.Err()
}

// PlanningItem reads one card and its current execution link without loading the board.
func (s *Store) PlanningItem(ctx context.Context, user, project, key string) (Item, error) {
	if !s.Access.CanAccessProject(user, project) {
		return Item{}, ErrNotFound
	}
	return readPlanningItem(ctx, s.DB, project, key)
}

func readPlanningItem(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, project, key string) (Item, error) {
	var body, linked string
	var item Item
	err := db.QueryRowContext(ctx, `SELECT i.body,COALESCE(src.task_id,'') FROM taskflow_objects i
		LEFT JOIN project_task_sources src ON src.project_id=i.project_id AND src.item_id=i.id
		WHERE i.kind='item' AND i.project_id=? AND i.id=?`, project, key).Scan(&body, &linked)
	if err := decode(body, &item, err); err != nil {
		return Item{}, err
	}
	if item.Deleted {
		return Item{}, ErrNotFound
	}
	if linked != "" {
		item.Task = linked
	}
	return item, nil
}

var (
	ErrPlanningTaskLinked       = errors.New("The card already has a linked task")
	ErrPlanningTaskIneligible   = errors.New("Only active draft or ready cards can be started")
	ErrPlanningTaskRequirements = errors.New("The card needs a description and acceptance criteria")
)

// CheckPlanningTaskCandidate is applied for the preview and again at admission.
func CheckPlanningTaskCandidate(item Item, version int) error {
	switch {
	case item.Deleted:
		return ErrNotFound
	case item.Task != "":
		return ErrPlanningTaskLinked
	case item.Version != version:
		return ErrConflict
	case item.Archived || item.Status != "draft" && item.Status != "ready":
		return ErrPlanningTaskIneligible
	case !validText(item.Title, 640) || len(item.Description)+len(item.Acceptance) > 65536 || strings.TrimSpace(item.Description) == "" || strings.TrimSpace(item.Acceptance) == "":
		return ErrPlanningTaskRequirements
	default:
		return nil
	}
}

func projectPlanningItem(item Item, t Task) Item {
	item.Task = t.ID
	item.Status = ItemStatus(t)
	if t.SourceVersion != item.ContentVersion {
		item.Status = "ready"
	}
	return item
}

func ItemStatus(t Task) string {
	if t.Status == "done" {
		return "done"
	}
	if t.Status == "canceled" {
		return "canceled"
	}
	if t.Status == "review" || t.Kind == "review" {
		return "review"
	}
	if t.Kind == "merge" || t.Status == "running" || t.Status == "queued" {
		return "running"
	}
	return "ready"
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
	err := s.DB.QueryRowContext(ctx, `SELECT body FROM taskflow_objects WHERE kind='item' AND project_id=? AND id=?`, project, id).Scan(&body)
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
	return s.saveItem(ctx, user, project, item, patch.Status != nil, auth)
}

func (s *Store) SaveItem(user, project string, item Item) (Item, error) {
	return s.saveItem(context.Background(), user, project, item, false, WriteAuthorization{})
}

func (s *Store) SaveItemContext(ctx context.Context, user, project string, item Item, auth WriteAuthorization) (Item, error) {
	if auth.Check == nil {
		return item, ErrPermission
	}
	return s.saveItem(ctx, user, project, item, false, auth)
}

func (s *Store) saveItem(ctx context.Context, user, project string, item Item, rejectLinkedStatus bool, auth WriteAuthorization) (Item, error) {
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
	for _, key := range item.Collections {
		var c Collection
		var body string
		err := tx.QueryRowContext(ctx, `SELECT body FROM taskflow_objects WHERE kind='collection' AND project_id=? AND id=?`, project, key).Scan(&body)
		if err := decode(body, &c, err); err != nil {
			return item, err
		}
		if c.Deleted {
			return item, ErrNotFound
		}
	}
	item.Project = project
	item.Task = ""
	if item.ID == "" {
		if item.Status != "" && item.Status != "draft" && item.Status != "ready" {
			return item, fmt.Errorf("New items must start as draft or ready")
		}
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM taskflow_objects WHERE kind='item' AND project_id=?`, project).Scan(&count); err != nil {
			return item, err
		}
		if count >= maxPlanningItems {
			return item, ErrPlanningItemLimit
		}
		item.ID = id()
		item.Version = 0
		item.ContentVersion = 1
	} else {
		var old Item
		var body string
		var linked bool
		err := tx.QueryRowContext(ctx, `SELECT i.body, EXISTS(SELECT 1 FROM project_task_sources src
			WHERE src.project_id=i.project_id AND src.item_id=i.id)
			FROM taskflow_objects i WHERE i.kind='item' AND i.project_id=? AND i.id=?`, project, item.ID).Scan(&body, &linked)
		if err := decode(body, &old, err); err != nil {
			return item, err
		}
		if old.Version != item.Version {
			return item, ErrConflict
		}
		item.ContentVersion = old.ContentVersion
		if old.Title != item.Title || old.Description != item.Description || old.Acceptance != item.Acceptance {
			item.ContentVersion++
		}
		if linked {
			if rejectLinkedStatus {
				return item, fmt.Errorf("Use task actions to change execution status")
			}
			item.Status = old.Status
		}
	}
	if item.Status == "" {
		item.Status = "draft"
	}
	if item.Status != "draft" && item.Status != "ready" && item.Status != "done" {
		return item, fmt.Errorf("Use task actions to change execution status")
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

const maxProjectCollections = 50

func countCollections(tx *sql.Tx, project string) (int, error) {
	var count int
	err := tx.QueryRow(`SELECT count(*) FROM taskflow_objects WHERE kind='collection' AND project_id=? AND COALESCE(json_extract(body,'$.deleted'),0)=0`, project).Scan(&count)
	return count, err
}

func checkCollectionCapacity(tx *sql.Tx, project string, added int) error {
	count, err := countCollections(tx, project)
	if err == nil && count+added > maxProjectCollections {
		return fmt.Errorf("Collection limit reached")
	}
	return err
}

func initializeBacklog(tx *sql.Tx, project string) error {
	count, err := countCollections(tx, project)
	if err != nil || count >= maxProjectCollections {
		return err
	}
	collection := Collection{ID: id(), Project: project, Version: 1, Name: "Backlog"}
	return saveObject(tx, "collection", collection.ID, project, "", 1, collection)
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
		err = tx.QueryRow(`SELECT body FROM taskflow_objects WHERE kind='collection' AND id=? AND project_id=?`, c.ID, project).Scan(&body)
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
	err = saveObject(tx, "collection", c.ID, project, "", c.Version, c)
	if err == nil && c.Deleted {
		rows, e := tx.Query(`SELECT body FROM taskflow_objects WHERE kind='item' AND project_id=?`, project)
		if e != nil {
			return c, e
		}
		items := []Item{}
		for rows.Next() {
			var body string
			var item Item
			if e = rows.Scan(&body); e != nil {
				break
			}
			if e = json.Unmarshal([]byte(body), &item); e != nil {
				break
			}
			if contains(item.Collections, c.ID) {
				items = append(items, item)
			}
		}
		if e == nil {
			e = rows.Err()
		}
		rows.Close()
		if e != nil {
			return c, e
		}
		for _, item := range items {
			refs := []string{}
			for _, ref := range item.Collections {
				if ref != c.ID {
					refs = append(refs, ref)
				}
			}
			item.Collections = refs
			item.Version++
			if err = saveObject(tx, "item", item.ID, project, "", item.Version, item); err != nil {
				return c, err
			}
		}
	}
	if err == nil {
		err = tx.Commit()
	}
	if err == nil {
		s.changed()
	}
	return c, err
}

func (s *Store) SaveView(user, project string, v View) (View, error) {
	if !s.Access.CanAccessProject(user, project) {
		return v, ErrNotFound
	}
	if err := validateView(v); err != nil {
		return v, err
	}
	for _, key := range v.Collections {
		var c Collection
		if err := s.object("collection", key, &c); err != nil || c.Project != project || c.Deleted {
			return v, ErrNotFound
		}
	}
	if v.ID == "" {
		all, err := listObjects[View](s, "view", project)
		if err != nil {
			return v, err
		}
		count := 0
		for _, x := range all {
			if x.Owner == user {
				count++
			}
		}
		if count >= 100 {
			return v, fmt.Errorf("Saved view limit reached")
		}
		v.ID = id()
		v.Version = 0
	} else {
		var old View
		if err := s.object("view", v.ID, &old); err != nil || old.Owner != user || old.Project != project {
			return v, ErrNotFound
		}
	}
	v.Owner = user
	v.Project = project
	v.Version++
	tx, err := s.DB.Begin()
	if err != nil {
		return v, err
	}
	defer tx.Rollback()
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
	if (v.Type != "kanban" && v.Type != "table") || v.SchemaVersion != 1 || !validText(v.Name, 320) || !contains([]string{"", "status", "priority", "assignee"}, v.Group) || !contains([]string{"", "manual", "title", "priority", "updated_at", "status"}, v.Sort) || len(v.Columns) > 6 || len(v.Order) > 5000 || len(v.Collections) > 50 || len(v.Search) > 640 {
		return fmt.Errorf("unsupported_view_config")
	}
	for _, column := range v.Columns {
		if !contains([]string{"title", "status", "priority", "assignee", "labels", "task"}, column) {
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
	err = tx.QueryRow(`SELECT body FROM taskflow_objects WHERE kind='collection' AND id=? AND project_id=?`, key, project).Scan(&body)
	if err = decode(body, &source, err); err != nil {
		return source, err
	}
	if source.Deleted {
		return source, ErrNotFound
	}
	if source.Version != version {
		return source, ErrConflict
	}
	// Board overlays task status and linkage; only stored planning data is writable.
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
