package workspace

import chatmodel "spool/internal/model"

// 官方 AGY profile 定义了这三个精确 ID，但未必发布 category；显式分类始终优先，不泛化其他 profile。
func acpConfigCategory(backend chatmodel.Backend, option chatmodel.AgentConfigOption) string {
	if backend == chatmodel.BackendAntigravity && (option.Category == "" || option.Category == "other") {
		switch option.ID {
		case "model", "thought_level", "mode":
			return option.ID
		}
	}
	return option.Category
}

// ACP 元数据是完整快照；缺失的 legacy 类别不能继承旧模型的选择。
func acpLegacyChoices(backend chatmodel.Backend, state *chatmodel.AgentState) (model, effort string) {
	if state == nil {
		return "", ""
	}
	for _, option := range state.ConfigOptions {
		value, ok := option.CurrentValue.(string)
		if !ok || option.Type != "select" {
			continue
		}
		switch acpConfigCategory(backend, option) {
		case "model":
			model = value
		case "thought_level":
			effort = value
		}
	}
	return model, effort
}

func acpReadOnlyConfig(backend chatmodel.Backend, state *chatmodel.AgentState) bool {
	if state != nil {
		for _, option := range state.ConfigOptions {
			if acpConfigCategory(backend, option) == "mode" && (option.CurrentValue == "plan" || option.CurrentValue == "review") {
				return true
			}
		}
	}
	return false
}
