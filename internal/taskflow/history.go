package taskflow

import "encoding/json"

type Decision struct {
	ID           string    `json:"id"`
	Review       string    `json:"review_id"`
	Actor        string    `json:"actor_id"`
	Kind         string    `json:"kind"`
	Feedback     string    `json:"feedback,omitempty"`
	AuthorizedBy string    `json:"authorized_by,omitempty"`
	At           int64     `json:"created_at"`
	Findings     []Finding `json:"findings"`
}
type History struct {
	Specs     []Spec     `json:"specs"`
	Reviews   []Review   `json:"reviews"`
	Decisions []Decision `json:"decisions"`
}

func (s *Store) History(user, project, key string) (History, error) {
	h := History{Specs: []Spec{}, Reviews: []Review{}, Decisions: []Decision{}}
	if _, err := s.Task(user, project, key); err != nil {
		return h, err
	}
	for _, kind := range []string{"specs", "reviews", "decisions"} {
		query := `SELECT body FROM project_task_specs WHERE task_id=? ORDER BY version`
		if kind == "reviews" {
			query = `SELECT body FROM project_task_reviews WHERE task_id=? ORDER BY id`
		}
		if kind == "decisions" {
			query = `SELECT body FROM project_task_decisions WHERE task_id=? ORDER BY task_version`
		}
		rows, err := s.DB.Query(query, key)
		if err != nil {
			return h, err
		}
		for rows.Next() {
			var body string
			if err = rows.Scan(&body); err != nil {
				break
			}
			switch kind {
			case "specs":
				var v Spec
				err = json.Unmarshal([]byte(body), &v)
				h.Specs = append(h.Specs, v)
			case "reviews":
				var v Review
				err = json.Unmarshal([]byte(body), &v)
				h.Reviews = append(h.Reviews, v)
			case "decisions":
				var v Decision
				err = json.Unmarshal([]byte(body), &v)
				h.Decisions = append(h.Decisions, v)
			}
			if err != nil {
				break
			}
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
		if kind == "specs" {
			for i := range h.Specs {
				for role, b := range h.Specs[i].StageBots {
					if !s.CanInspectBot(user, b.ID) {
						b.Prompt = ""
					}
					h.Specs[i].StageBots[role] = b
				}
			}
		}
		if err != nil {
			return h, err
		}
	}
	return h, nil
}
