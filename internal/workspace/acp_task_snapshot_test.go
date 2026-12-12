package workspace

import (
	"encoding/json"
	"reflect"
	"testing"

	chatmodel "spool/internal/model"
)

func TestACPTaskWorkStateSurvivesLiveAndSlimSnapshots(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"running", "requires_action", "idle", "unknown", "unset", "future-state"} {
		t.Run(state, func(t *testing.T) {
			progress := chatmodel.TaskProgress{ID: "child", ParentID: "parent", WorkState: state, Summary: "last report", Steps: []chatmodel.TaskStep{{Kind: "message", Text: "last report"}}}
			part := chatmodel.Part{ID: "task", Role: "assistant", Kind: "tool_use", Name: "Worker", Text: "bounded report", Native: &chatmodel.ToolNative{Kind: "task", Status: "unknown", Task: &progress}}
			turn := chatmodel.Turn{ID: "turn"}
			appendTurnPart(&turn, part)
			updated := progress
			updated.Summary = "new report"
			part.Replace = true
			part.Native = &chatmodel.ToolNative{Kind: "task", Status: "unknown", Task: &updated}
			if !updateTurnTool(&turn, part) {
				t.Fatal("task update missing")
			}
			chat := chatmodel.Session{ID: "chat", Transcript: chatmodel.Transcript{Parts: turn.Parts}, Turns: []chatmodel.Turn{turn}}
			slim := slimToolDetails(chat)
			b, err := json.Marshal(slim)
			if err != nil {
				t.Fatal(err)
			}
			var decoded chatmodel.Session
			if err = json.Unmarshal(b, &decoded); err != nil {
				t.Fatal(err)
			}
			got := decoded.Transcript.Parts[0].Tool
			if got == nil || got.Kind != "task" || got.Status != "unknown" || got.Task == nil || !reflect.DeepEqual(*got.Task, updated) {
				t.Fatal("task state was lost or promoted to completed", got)
			}
			if progress.Summary != "last report" {
				t.Fatal("earlier snapshot mutated")
			}
		})
	}
}
