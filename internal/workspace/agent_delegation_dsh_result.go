package workspace

import (
	"slices"
	"strings"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// DSH 的每次 Run 返回该输入实际拥有的终态快照，而非可以重复拼接的 delta。
// 替换本次已证明 owner 的 parts，保留其他原生回合及 5A 任务卡，不混入 child 正文。
func mergeDSHDelegationResult(combined *agent.AgentResult, result agent.AgentResult) {
	owners := append([]string(nil), result.NativeTurnIDs...)
	if len(owners) == 0 && result.TurnID != "" {
		owners = append(owners, result.TurnID)
	}
	if result.PartsFinal {
		combined.Parts = slices.DeleteFunc(combined.Parts, func(part chatmodel.Part) bool {
			return part.NativeTurnID != "" && slices.Contains(owners, part.NativeTurnID)
		})
	}
	for _, part := range result.Parts {
		index := -1
		if part.ID != "" {
			index = slices.IndexFunc(combined.Parts, func(old chatmodel.Part) bool {
				return old.ID == part.ID && old.NativeTurnID == part.NativeTurnID && old.Kind == part.Kind
			})
		}
		if index < 0 {
			combined.Parts = append(combined.Parts, part)
		} else {
			combined.Parts[index] = part
		}
	}
	combined.PartsFinal = combined.PartsFinal && result.PartsFinal
	combined.Text += result.Text
	if combined.PartsFinal {
		var text strings.Builder
		for _, part := range combined.Parts {
			if part.Role == "assistant" && part.Kind == "text" {
				text.WriteString(part.Text)
			}
		}
		combined.Text = text.String()
	}
	for _, id := range result.NativeTurnIDs {
		if !slices.Contains(combined.NativeTurnIDs, id) {
			combined.NativeTurnIDs = append(combined.NativeTurnIDs, id)
		}
	}
	for _, event := range result.SteeringEvents {
		index := slices.IndexFunc(combined.SteeringEvents, func(old agent.AgentEvent) bool {
			if event.SteerID != "" {
				return old.SteerID == event.SteerID
			}
			return old.SteerID == "" && old.Type == event.Type && old.TurnID == event.TurnID
		})
		if index < 0 {
			combined.SteeringEvents = append(combined.SteeringEvents, event)
		} else {
			combined.SteeringEvents[index] = event
		}
	}
	if result.DSHHistoryState != nil {
		combined.DSHHistoryState = result.DSHHistoryState
	}
	if result.CommandResult != nil {
		combined.CommandResult = result.CommandResult
	}
}
