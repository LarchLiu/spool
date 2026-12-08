package workspace

import (
	"encoding/json"
	"net/http"
	"testing"

	"spool/internal/kanban"
)

func TestKanbanWorksWithoutExecutionSubsystem(t *testing.T) {
	s := testStore(t)
	owner, viewer := testUser(t, s, "board-owner"), testUser(t, s, "board-viewer")
	project := testProject(t, s, owner, viewer)
	project.MemberOwnAccess = map[string]string{viewer.ID: "read-only"}
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, newTestRunner(t), "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, csrf := loginRequest(t, a, owner.Username)
	viewerCookie, viewerCSRF := loginRequest(t, a, viewer.Username)
	base := "/api/project-plugins/" + project.ID + "/kanban"
	var thread kanban.Thread
	response := apiRequest(a, "POST", base+"/items", `{"title":"Plan release","description":"schedule review","status":"ready","priority":"P1"}`, cookie, csrf)
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &thread) != nil || thread.ID == "" || thread.Labels == nil || thread.Collections == nil {
		t.Fatalf("create: %d %s", response.Code, response.Body.String())
	}
	for _, status := range []string{"running", "review", "done", "canceled", "draft"} {
		thread.Status = status
		body, _ := json.Marshal(thread)
		response = apiRequest(a, "POST", base+"/items", string(body), cookie, csrf)
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &thread) != nil || thread.Status != status {
			t.Fatalf("manual status %s: %d %s", status, response.Code, response.Body.String())
		}
	}
	response = apiRequest(a, "GET", base+"?search=release+schedule", "", viewerCookie, viewerCSRF)
	var board kanban.Board
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &board) != nil || len(board.Items) != 1 || board.CanEdit || board.Items[0].Labels == nil || board.Items[0].Collections == nil {
		t.Fatalf("viewer: %d %s", response.Code, response.Body.String())
	}
	if response := apiRequest(a, "POST", base+"/items", `{"title":"Forbidden"}`, viewerCookie, viewerCSRF); response.Code != http.StatusForbidden {
		t.Fatalf("read-only write: %d %s", response.Code, response.Body.String())
	}
	currentExport := `{"schema_version":1,"items":[{"id":"exported-card","title":"Imported plan"}],"collections":[],"views":[{"id":"exported-view","name":"Saved table","type":"table","schema_version":1,"columns":["title","status"]}]}`
	response = apiRequest(a, "POST", base+"/import", currentExport, cookie, csrf)
	var imported kanban.PlanningExport
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &imported) != nil || len(imported.Items) != 1 || len(imported.Views) != 1 || len(imported.Views[0].Columns) != 2 {
		t.Fatalf("import: %d %s", response.Code, response.Body.String())
	}
	for _, route := range []string{"/api/bots", "/api/tasks", "/api/tasks/summary", "/api/projects/" + project.ID + "/tasks", "/api/projects/" + project.ID + "/task-config"} {
		if response := apiRequest(a, "GET", route, "", cookie, csrf); response.Code != http.StatusNotFound {
			t.Fatalf("retired route %s: %d", route, response.Code)
		}
	}
	var executionTables int
	if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND (name LIKE 'project_task%' OR name='taskflow_objects')`).Scan(&executionTables); err != nil || executionTables != 0 {
		t.Fatalf("new database contains execution tables: %d, %v", executionTables, err)
	}
}
