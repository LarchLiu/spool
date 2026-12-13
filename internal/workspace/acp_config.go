package workspace

import (
	"database/sql"
	"encoding/json"
	"errors"

	chatmodel "spool/internal/model"
)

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

// 只保存用户显式确认的选择，不把 Agent 元数据的默认值当成用户意图。
func (s *Store) acpConfigChoices(chat string) (chatmodel.ACPConfigSettings, error) {
	var body string
	err := s.db.QueryRow(`SELECT body FROM acp_chat_config WHERE chat_id=?`, chat).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var settings chatmodel.ACPConfigSettings
	if err := json.Unmarshal([]byte(body), &settings); err != nil {
		return nil, err
	}
	return settings, nil
}

func mergeACPConfigChoices(saved, requested chatmodel.ACPConfigSettings) chatmodel.ACPConfigSettings {
	if requested != nil && len(requested) == 0 {
		return chatmodel.ACPConfigSettings{}
	}
	result := make(chatmodel.ACPConfigSettings, len(saved)+len(requested))
	for id, value := range saved {
		result[id] = append(json.RawMessage(nil), value...)
	}
	for id, value := range requested {
		result[id] = append(json.RawMessage(nil), value...)
	}
	return result
}

func (s *Store) saveACPConfigChoices(chat string, settings chatmodel.ACPConfigSettings) error {
	if err := chatmodel.ValidateACPOptions(chatmodel.CodexOptions{ConfigOptions: settings}); err != nil {
		return err
	}
	body, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO acp_chat_config(chat_id,body) VALUES(?,?) ON CONFLICT(chat_id) DO UPDATE SET body=excluded.body`, chat, string(body))
	return err
}
