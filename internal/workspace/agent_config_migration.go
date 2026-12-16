package workspace

import (
	"database/sql"
	"errors"
)

const agentConfigSchema = `CREATE TABLE agent_chat_config(chat_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,body TEXT NOT NULL)`

// 将历史共享配置表改为中性名称，保留正文和聊天关联。
func migrateAgentConfigSchema(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var oldTable, newTable bool
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='acp_chat_config'),EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='agent_chat_config')`).Scan(&oldTable, &newTable); err != nil {
		return err
	}
	switch {
	case oldTable && !newTable:
		_, err = tx.Exec(`ALTER TABLE acp_chat_config RENAME TO agent_chat_config`)
	case !oldTable && !newTable:
		_, err = tx.Exec(agentConfigSchema)
	case oldTable && newTable:
		var conflict bool
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM acp_chat_config old JOIN agent_chat_config current USING(chat_id) WHERE old.body<>current.body)`).Scan(&conflict); err != nil {
			return err
		}
		if conflict {
			return errors.New("conflicting saved Agent configuration during migration")
		}
		_, err = tx.Exec(`INSERT INTO agent_chat_config(chat_id,body) SELECT chat_id,body FROM acp_chat_config WHERE chat_id NOT IN (SELECT chat_id FROM agent_chat_config); DROP TABLE acp_chat_config`)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}
