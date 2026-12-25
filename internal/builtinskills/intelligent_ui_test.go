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
		`version: "1.2.0"`,
		"export default function MultiChoice()",
		"export default function PreciseNumber()",
		"export default function MultilineNote()",
		"export default function ViewMode()",
		"useValue",
		"BarChart",
		"LineChart",
		"PieChart",
		"Slider",
		"Select",
		"RadioGroup",
		"Checkbox",
		"Switch",
		"CheckboxGroup",
		"NumberInput",
		"Textarea",
		"Segmented",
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
