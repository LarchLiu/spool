// Package kanban stores project planning cards, collections, and personal views.
package kanban

import (
	"encoding/json"
	"errors"
	"time"

	"spool/internal/model"
)

var (
	ErrNotFound   = errors.New("Planning resource is unavailable")
	ErrConflict   = errors.New("The resource changed; refresh before retrying")
	ErrPermission = errors.New("Permission is required for this action")
)

type Item struct {
	ID             string   `json:"id"`
	Number         int      `json:"number"`
	Project        string   `json:"project_id"`
	Version        int      `json:"version"`
	ContentVersion int      `json:"content_version"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Acceptance     string   `json:"acceptance"`
	Status         string   `json:"status"`
	Priority       string   `json:"priority"`
	Assignee       string   `json:"assignee"`
	Labels         []string `json:"labels"`
	Collections    []string `json:"collections"`
	Archived       bool     `json:"archived"`
	Deleted        bool     `json:"deleted"`
	Updated        int64    `json:"updated_at"`
}

// MarshalJSON keeps both card lists as arrays in storage and in public responses.
func (i Item) MarshalJSON() ([]byte, error) {
	type itemJSON Item
	if i.Labels == nil {
		i.Labels = []string{}
	}
	if i.Collections == nil {
		i.Collections = []string{}
	}
	return json.Marshal(itemJSON(i))
}

type Collection struct {
	ID          string   `json:"id"`
	Project     string   `json:"project_id"`
	Version     int      `json:"version"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Deleted     bool     `json:"deleted"`
	Order       []string `json:"order"`
}

type View struct {
	ID            string   `json:"id"`
	Project       string   `json:"project_id"`
	Owner         string   `json:"owner_id"`
	Version       int      `json:"version"`
	SchemaVersion int      `json:"schema_version"`
	Name          string   `json:"name"`
	Type          string   `json:"type"`
	Collections   []string `json:"collections"`
	Search        string   `json:"search"`
	Assignee      string   `json:"assignee"`
	Priority      string   `json:"priority"`
	Order         []string `json:"order"`
	Group         string   `json:"group_by"`
	Sort          string   `json:"sort_by"`
	Descending    bool     `json:"descending"`
	Columns       []string `json:"columns"`
	Deleted       bool     `json:"deleted"`
}

func now() int64 { return time.Now().UnixMilli() }
func id() string { return model.NewID() }
func contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}
