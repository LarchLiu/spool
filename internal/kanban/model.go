// Package kanban stores project planning threads, collections, and personal views.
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

// Thread is a project planning topic that can aggregate multiple chats.
// Existing storage kinds and API fields retain their item/items names for compatibility.
type Thread struct {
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

// MarshalJSON keeps labels and collection IDs as arrays in storage and API responses.
func (i Thread) MarshalJSON() ([]byte, error) {
	type threadJSON Thread
	if i.Labels == nil {
		i.Labels = []string{}
	}
	if i.Collections == nil {
		i.Collections = []string{}
	}
	return json.Marshal(threadJSON(i))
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
