package builtinskills

import (
	"fmt"

	resources "spool"
)

// IntelligentUIInstructions returns the bundled guidance for authoring
// ```intelligent-ui interactive blocks in chat replies and business Wiki docs.
// These are read-only authoring instructions, not a grant of tool or file access.
func IntelligentUIInstructions() (string, error) {
	content, err := resources.BuiltinSkills().ReadFile("skills/intelligent-ui/SKILL.md")
	if err != nil {
		return "", fmt.Errorf("load bundled intelligent-ui skill resource: %w", err)
	}
	return "Spool bundled intelligent-ui skill. Use these instructions only when authoring ```intelligent-ui interactive component blocks in this reply or Wiki document. The skill is included below; do not look for an installed skill directory or modify agent configuration.\n\n" + string(content), nil
}
