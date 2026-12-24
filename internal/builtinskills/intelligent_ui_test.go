package builtinskills

import (
	"strings"
	"testing"
)

func TestIntelligentUIInstructionsLoadsBundledSkill(t *testing.T) {
	t.Parallel()
	instructions, err := IntelligentUIInstructions()
	if err != nil {
		t.Fatalf("IntelligentUIInstructions: %v", err)
	}
	for _, token := range []string{
		"```intelligent-ui",
		"useValue",
		"BarChart",
		"LineChart",
		"PieChart",
		"Slider",
		"Select",
		"Table",
		"Input",
		"Badge",
	} {
		if !strings.Contains(instructions, token) {
			t.Fatalf("IntelligentUIInstructions missing expected token %q", token)
		}
	}
	if len(instructions) > 32<<10 {
		t.Fatalf("IntelligentUIInstructions too large: %d bytes", len(instructions))
	}
}
