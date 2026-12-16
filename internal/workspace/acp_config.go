package workspace

import chatmodel "spool/internal/model"

// ACP 元数据是完整快照；缺失的 legacy 类别不能继承旧模型的选择。
func acpLegacyChoices(state *chatmodel.AgentState) (model, effort string) {
	if state == nil {
		return "", ""
	}
	for _, option := range state.ConfigOptions {
		value, ok := option.CurrentValue.(string)
		if !ok || option.Type != "select" {
			continue
		}
		switch option.Category {
		case "model":
			model = value
		case "thought_level":
			effort = value
		}
	}
	return model, effort
}

func acpReadOnlyConfig(state *chatmodel.AgentState) bool {
	if state != nil {
		for _, option := range state.ConfigOptions {
			if option.Category == "mode" && (option.CurrentValue == "plan" || option.CurrentValue == "review") {
				return true
			}
		}
	}
	return false
}
