package agent

import chatmodel "spool/internal/model"

// 显式空对象只取消聊天覆盖，不把 provider 当前值伪装成默认值。
func effectiveAgentConfigOptions(request AgentRequest) chatmodel.AgentConfigSettings {
	settings := make(chatmodel.AgentConfigSettings, len(request.ConfigDefaults)+len(request.ConfigOptions))
	if request.ConfigOptions == nil || len(request.ConfigOptions) > 0 {
		for id, value := range request.ConfigDefaults {
			settings[id] = value
		}
	}
	for id, value := range request.ConfigOptions {
		settings[id] = value
	}
	return settings
}
