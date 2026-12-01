package taskflow

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"reflect"
	"testing"
)

func TestProjectConfigPreservesSelectionModesAcrossHTTPAndDesktopJSON(t *testing.T) {
	for _, test := range []struct {
		name     string
		bindings []BotBinding
		admins   []string
		want     string
	}{
		{name: "unrestricted", want: "null"},
		{name: "explicitly empty", bindings: []BotBinding{}, admins: []string{}, want: "[]"},
		{name: "selected stages", bindings: []BotBinding{{Bot: "developer", Roles: []string{"work"}}}, admins: []string{"owner"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			original := ProjectConfig{Project: "project", Owner: "owner", BotBindings: test.bindings, AdminIDs: test.admins}
			for _, transport := range []struct {
				name   string
				encode func(any) ([]byte, error)
			}{
				{name: "HTTP", encode: json.Marshal},
				{name: "Desktop IPC", encode: func(value any) ([]byte, error) { return jsonv2.Marshal(value) }},
			} {
				t.Run(transport.name, func(t *testing.T) {
					body, err := transport.encode(original)
					if err != nil {
						t.Fatal(err)
					}
					var fields map[string]json.RawMessage
					if err := json.Unmarshal(body, &fields); err != nil {
						t.Fatal(err)
					}
					if test.want != "" {
						for _, field := range []string{"bot_bindings", "admin_ids"} {
							if string(fields[field]) != test.want {
								t.Errorf("%s = %s, want %s", field, fields[field], test.want)
							}
						}
					}
					var restored ProjectConfig
					if err := json.Unmarshal(body, &restored); err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(restored.BotBindings, original.BotBindings) || !reflect.DeepEqual(restored.AdminIDs, original.AdminIDs) {
						t.Errorf("selection mode changed after round trip: got %+v, want %+v", restored, original)
					}
					if restored.IsAdmin("owner") != original.IsAdmin("owner") {
						t.Error("legacy administrator access changed after round trip")
					}
				})
			}
		})
	}
}
