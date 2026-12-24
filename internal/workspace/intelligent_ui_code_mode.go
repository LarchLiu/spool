package workspace

import (
	"context"
	"encoding/json"
	"errors"

	"spool/internal/builtinskills"
)

const codeModeIntelligentUIMenu = "intelligent-ui/交互组件"

type codeModeIntelligentUISkill struct {
	Instructions string `json:"instructions"`
}

const codeModeIntelligentUISkillScope = "Use these bundled instructions only when authoring ```intelligent-ui interactive component blocks in this reply or Wiki document. Continue in the current chat and native Agent; do not install a skill or change configuration. This capability only returns authoring instructions; it does not grant file, network, or host permissions."

// Register only with ordinary chat capabilities (both non-DSH and DSH allowlist).
// Delegated messageTask child turns never receive this capability.
func (a *App) intelligentUISkillCodeModeCapability(grant agentMCPGrant) codeModeCapability {
	return codeModeCapability{
		ID:          "intelligent-ui.skill",
		Menu:        codeModeIntelligentUIMenu,
		Summary:     "Load bundled Intelligent UI (交互组件) instructions for authoring interactive calculators, charts (BarChart/LineChart/PieChart), tables, and linked ```intelligent-ui JSX blocks in chat replies or Wiki documents.",
		Access:      "read",
		Signature:   "intelligent-ui.skill()",
		InputSchema: codeModeSchema(map[string]any{}),
		Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			var input struct{}
			if len(raw) > 0 {
				if err := decodeCodeModeArgs(raw, &input); err != nil {
					return nil, err
				}
			}
			current, err := a.agentMCP.currentGrant(grant)
			if err != nil {
				return nil, err
			}
			if current.messageTask != nil {
				return nil, errors.New("Intelligent UI skill is not available for delegated tasks")
			}
			instructions, err := builtinskills.IntelligentUIInstructions()
			if err != nil {
				return nil, err
			}
			return codeModeIntelligentUISkill{
				Instructions: codeModeIntelligentUISkillScope + "\n\n" + instructions,
			}, nil
		},
	}
}
