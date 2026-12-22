package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	chatmodel "spool/internal/model"
)

// 只保存用户显式确认的选择，不把 Agent 元数据的默认值当成用户意图。
func (s *Store) agentConfigChoices(chat string) (chatmodel.AgentConfigSettings, error) {
	var body string
	err := s.db.QueryRow(`SELECT body FROM agent_chat_config WHERE chat_id=?`, chat).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var settings chatmodel.AgentConfigSettings
	if err := json.Unmarshal([]byte(body), &settings); err != nil {
		return nil, err
	}
	return settings, nil
}

func mergeAgentConfigChoices(saved, requested chatmodel.AgentConfigSettings) chatmodel.AgentConfigSettings {
	if requested != nil && len(requested) == 0 {
		return chatmodel.AgentConfigSettings{}
	}
	result := make(chatmodel.AgentConfigSettings, len(saved)+len(requested))
	for id, value := range saved {
		result[id] = append(json.RawMessage(nil), value...)
	}
	for id, value := range requested {
		result[id] = append(json.RawMessage(nil), value...)
	}
	return result
}

func (s *Store) saveAgentConfigChoices(chat string, settings chatmodel.AgentConfigSettings) error {
	if err := chatmodel.ValidateAgentConfigOptions(chatmodel.CodexOptions{ConfigOptions: settings}); err != nil {
		return err
	}
	body, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO agent_chat_config(chat_id,body) VALUES(?,?) ON CONFLICT(chat_id) DO UPDATE SET body=excluded.body`, chat, string(body))
	return err
}

// 在原快照仍有效时提交协调结果，并按需合并本次已确认的 requested 选择。
func (s *Store) reconcileAgentConfigChoices(ctx context.Context, chat string, before, requested chatmodel.AgentConfigSettings, invalid []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var body string
	var current chatmodel.AgentConfigSettings
	err = tx.QueryRowContext(ctx, `SELECT body FROM agent_chat_config WHERE chat_id=?`, chat).Scan(&body)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		if err = json.Unmarshal([]byte(body), &current); err != nil {
			return err
		}
	}
	equal := func(a, b chatmodel.AgentConfigSettings) bool {
		return maps.EqualFunc(a, b, func(a, b json.RawMessage) bool { return string(a) == string(b) })
	}
	if !equal(current, before) {
		return errors.New("Agent configuration changed during preparation; no message was sent")
	}
	next := mergeAgentConfigChoices(before, nil)
	for _, id := range invalid {
		delete(next, id)
	}
	next = mergeAgentConfigChoices(next, requested)
	if !equal(current, next) {
		if err := chatmodel.ValidateAgentConfigOptions(chatmodel.CodexOptions{ConfigOptions: next}); err != nil {
			return err
		}
		encoded, err := json.Marshal(next)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO agent_chat_config(chat_id,body) VALUES(?,?) ON CONFLICT(chat_id) DO UPDATE SET body=excluded.body`, chat, string(encoded)); err != nil {
			return err
		}
	}
	return tx.Commit()
}
