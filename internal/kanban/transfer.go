package kanban

import (
	"context"
	"fmt"
	"strings"
)

type PlanningExport struct {
	Schema      int          `json:"schema_version"`
	Items       []Thread     `json:"items"`
	Collections []Collection `json:"collections"`
	Views       []View       `json:"views"`
}

func (s *Store) Export(user, project string) (PlanningExport, error) {
	b, err := s.Board(user, project)
	out := PlanningExport{Schema: 1, Items: b.Items, Collections: b.Collections, Views: b.Views}
	return out, err
}
func (s *Store) Import(user, project string, input PlanningExport) (PlanningExport, error) {
	if !s.CanEditPlanning(user, project) {
		return PlanningExport{}, ErrPermission
	}
	if input.Schema != 1 || len(input.Items) > maxPlanningThreads || len(input.Collections) > maxProjectCollections || len(input.Views) > maxPersonalViews {
		return PlanningExport{}, fmt.Errorf("Unsupported planning export or size limit exceeded")
	}
	ids := map[string]string{}
	out := PlanningExport{Schema: 1, Items: []Thread{}, Collections: []Collection{}, Views: []View{}}
	ctx := context.Background()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if err := checkPlanningThreadCapacity(ctx, tx, project, len(input.Items)); err != nil {
		return out, err
	}
	if len(input.Views) > 0 {
		count, err := countPersonalViews(tx, project, user)
		if err != nil {
			return out, err
		}
		if count+len(input.Views) > maxPersonalViews {
			return out, fmt.Errorf("Planning import exceeds project limits")
		}
	}
	if len(input.Collections) > 0 {
		if err := checkCollectionCapacity(tx, project, len(input.Collections)); err != nil {
			return out, err
		}
	}
	for _, c := range input.Collections {
		if c.ID == "" || ids[c.ID] != "" || !validText(c.Name, 320) || len(c.Description) > 65536 {
			return out, fmt.Errorf("Invalid collection import")
		}
		key := c.ID
		c.ID = id()
		ids[key] = c.ID
		c.Project = project
		c.Version = 1
		c.Deleted = false
		if err = saveObject(tx, "collection", c.ID, project, "", 1, c); err != nil {
			return out, err
		}
		out.Collections = append(out.Collections, c)
	}
	itemIDs := map[string]string{}
	for _, thread := range input.Items {
		if thread.ID == "" || itemIDs[thread.ID] != "" || !validText(thread.Title, 640) || len(thread.Description)+len(thread.Acceptance) > 65536 || len(thread.Labels) > 30 {
			return out, fmt.Errorf("Invalid item import")
		}
		refs := []string{}
		for _, key := range thread.Collections {
			if ids[key] == "" {
				return out, fmt.Errorf("Collection reference is missing from import")
			}
			if !contains(refs, ids[key]) {
				refs = append(refs, ids[key])
			}
		}
		old := thread.ID
		thread.ID = id()
		itemIDs[old] = thread.ID
		thread.Project = project
		thread.Version = 1
		thread.ContentVersion = 1
		thread.Collections = refs
		thread.Status = "draft"
		thread.Deleted = false
		thread.Updated = now()
		if thread.Priority != "" && thread.Priority != "P1" && thread.Priority != "P2" && thread.Priority != "P3" {
			return out, fmt.Errorf("Invalid priority")
		}
		thread.Assignee = ""
		if err = AssignNumber(context.Background(), tx, &thread); err != nil {
			return out, err
		}
		if err = saveObject(tx, "item", thread.ID, project, "", 1, thread); err != nil {
			return out, err
		}
		out.Items = append(out.Items, thread)
	}
	for _, v := range input.Views {
		if err = validateView(v); err != nil {
			return out, err
		}
		refs := []string{}
		for _, key := range v.Collections {
			if ids[key] == "" {
				return out, fmt.Errorf("Collection reference is missing from import")
			}
			refs = append(refs, ids[key])
		}
		order := []string{}
		for _, key := range v.Order {
			if itemIDs[key] != "" {
				order = append(order, itemIDs[key])
			}
		}
		v.ID = id()
		v.Project = project
		v.Owner = user
		v.Version = 1
		v.Collections = refs
		v.Order = order
		v.Deleted = false
		if err = saveObject(tx, "view", v.ID, project, user, 1, v); err != nil {
			return out, err
		}
		out.Views = append(out.Views, v)
	}
	for i, c := range out.Collections {
		order := []string{}
		for _, key := range c.Order {
			if itemIDs[key] != "" {
				order = append(order, itemIDs[key])
			}
		}
		c.Order = order
		c.Version++
		if err = saveObject(tx, "collection", c.ID, project, "", c.Version, c); err != nil {
			return out, err
		}
		out.Collections[i] = c
	}
	if err = tx.Commit(); err == nil {
		s.changed()
	}
	return out, err
}
func MarkdownExport(value PlanningExport) string {
	var out strings.Builder
	out.WriteString("# Project planning\n\n")
	for _, thread := range value.Items {
		fmt.Fprintf(&out, "## %s\n\n%s\n\n### Acceptance\n\n%s\n\n- Status: %s\n- Priority: %s\n- Thread: %s\n\n", strings.ReplaceAll(thread.Title, "\n", " "), thread.Description, thread.Acceptance, thread.Status, thread.Priority, thread.ID)
	}
	return out.String()
}
