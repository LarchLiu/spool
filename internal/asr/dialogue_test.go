package asr

import (
	"reflect"
	"testing"
)

func TestDialogueOutputRetainsTokenTimestampsAndWindowBoundaries(t *testing.T) {
	windows := []DialogueWindow{{DurationMs: 1000}, {DurationMs: 300}}
	got, err := parseDialogueOutput(`{"text":"原始整段","tokens":["你","▁好"],"timestamps":[0.02,0.24]}
{"tokens":["走"],"timestamps":[0.28]}`, windows)
	want := [][]DialogueToken{{{20, 240, "你"}, {240, 380, " 好"}}, {{280, 300, "走"}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("tokens = %#v, %v", got, err)
	}
	for _, missing := range []string{`{"tokens":[],"timestamps":[]}`, `{"tokens":["▁"],"timestamps":[0]}`} {
		if _, err := parseDialogueOutput(`{"tokens":["一"],"timestamps":[0]}`+"\n"+missing, windows); err == nil {
			t.Errorf("accepted missing speech in the second window: %s", missing)
		}
	}
	for _, invalid := range []string{
		`{"tokens":["你"]}`,
		`{"tokens":["你","好"],"timestamps":[0.2,0.1]}`,
		`{"tokens":["你"],"timestamps":[10]}`,
		`{"tokens":[],"timestamps":[]}`,
	} {
		if _, err := parseDialogueOutput(invalid, windows); err == nil {
			t.Errorf("accepted %s", invalid)
		}
	}
}
