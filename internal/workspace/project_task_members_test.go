package workspace

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestProjectTaskMembersDirectory(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "directory-owner")
	member := testUser(t, s, "directory-member")
	disabled := testUser(t, s, "directory-disabled")
	outsider := testUser(t, s, "directory-outsider")
	project := testProject(t, s, owner, member, disabled)
	if _, err := s.SaveUser(UserInput{ID: member.ID, Username: member.Username, Nickname: "Offline reviewer"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveUser(UserInput{ID: disabled.ID, Username: disabled.Username, Nickname: disabled.Nickname, Disabled: true}); err != nil {
		t.Fatal(err)
	}
	a := NewApp(s, &fakeRunner{}, "", "")
	defer a.Close()
	path := "/api/projects/" + project.ID + "/task-members"
	if response := apiRequest(a, http.MethodGet, path, "", nil, ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous directory response: %d %s", response.Code, response.Body.String())
	}
	for _, user := range []User{owner, member, outsider} {
		cookie, csrf := loginRequest(t, a, user.Username)
		response := apiRequest(a, http.MethodGet, path, "", cookie, csrf)
		if user.ID == outsider.ID {
			if response.Code != http.StatusNotFound {
				t.Fatalf("outside project member saw directory: %d %s", response.Code, response.Body.String())
			}
			continue
		}
		var members []map[string]any
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &members) != nil || len(members) != 2 {
			t.Fatalf("member directory: %d %s", response.Code, response.Body.String())
		}
		byID := map[string]map[string]any{}
		for _, person := range members {
			byID[person["id"].(string)] = person
			for key := range person {
				if key != "id" && key != "nickname" && key != "username" && key != "source_server_id" && key != "source_server_name" {
					t.Fatalf("directory disclosed account settings: %s", key)
				}
			}
		}
		if byID[member.ID]["nickname"] != "Offline reviewer" || byID[member.ID]["username"] != member.Username || byID[owner.ID] == nil || byID[disabled.ID] != nil || byID[outsider.ID] != nil {
			t.Fatalf("directory did not return active project members by name: %s", response.Body.String())
		}
	}
	project.Members = []string{owner.ID}
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := loginRequest(t, a, member.Username)
	if response := apiRequest(a, http.MethodGet, path, "", cookie, csrf); response.Code != http.StatusNotFound {
		t.Fatalf("revoked member retained directory access: %d %s", response.Code, response.Body.String())
	}
}
