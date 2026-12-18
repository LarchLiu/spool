package workspace

import (
	"database/sql"
	"strings"
	"testing"

	chatmodel "spool/internal/model"
)

func TestAgentConfigMigrationPreservesSelections(t *testing.T) {
	t.Parallel()
	for _, layout := range []string{"new", "legacy", "both"} {
		t.Run(layout, func(t *testing.T) {
			root := t.TempDir()
			s, err := OpenStore(root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			u := testUser(t, s, "config-owner")
			p := testProject(t, s, u)
			bodies := map[string]string{}
			for i, backend := range []chatmodel.Backend{chatmodel.BackendAntigravity, chatmodel.BackendDSH} {
				if err := s.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true}); err != nil {
					t.Fatal(err)
				}
				chat, err := s.CreateChat(u.ID, p.ID, backend)
				if err != nil {
					t.Fatal(err)
				}
				body := []string{`{ "model": "agy-model", "fast": false }`, `{"model":"[\"fixture\",\"dsh-model\"]","reasoning_effort":""}`}[i]
				bodies[chat.ID] = body
				if _, err := s.db.Exec(`INSERT INTO agent_chat_config VALUES(?,?)`, chat.ID, body); err != nil {
					t.Fatal(err)
				}
			}
			if layout != "new" {
				if _, err := s.db.Exec(`ALTER TABLE agent_chat_config RENAME TO acp_chat_config`); err != nil {
					t.Fatal(err)
				}
				if layout == "both" {
					if _, err := s.db.Exec(agentConfigSchema); err != nil {
						t.Fatal(err)
					}
					for id, body := range bodies {
						if _, err := s.db.Exec(`INSERT INTO agent_chat_config VALUES(?,?)`, id, body); err != nil {
							t.Fatal(err)
						}
						break
					}
				}
			}
			for range 2 {
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				s, err = OpenStore(root)
				if err != nil {
					t.Fatal(err)
				}
				var oldExists bool
				if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='acp_chat_config')`).Scan(&oldExists); err != nil || oldExists {
					t.Fatalf("旧配置表被重建: exists=%v err=%v", oldExists, err)
				}
				for id, want := range bodies {
					var got string
					if err := s.db.QueryRow(`SELECT body FROM agent_chat_config WHERE chat_id=?`, id).Scan(&got); err != nil || got != want {
						t.Fatalf("配置未原样保留: got=%q want=%q err=%v", got, want, err)
					}
					if settings, err := s.agentConfigChoices(id); err != nil || len(settings) != 2 {
						t.Fatalf("配置无法读取: settings=%v err=%v", settings, err)
					}
				}
			}
			for id := range bodies {
				if _, err := s.db.Exec(`DELETE FROM sessions WHERE id=?`, id); err != nil {
					t.Fatal(err)
				}
				var count int
				if err := s.db.QueryRow(`SELECT count(*) FROM agent_chat_config WHERE chat_id=?`, id).Scan(&count); err != nil || count != 0 {
					t.Fatalf("聊天删除未清理配置: count=%d err=%v", count, err)
				}
			}
		})
	}
}

func TestAgentConfigMigrationConflictRollsBack(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	chat := acpMetadataChat(t, s)
	if _, err := s.db.Exec(`ALTER TABLE agent_chat_config RENAME TO acp_chat_config`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(agentConfigSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO acp_chat_config VALUES(?,?)`, chat.ID, `{"fast":false}`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO agent_chat_config VALUES(?,?)`, chat.ID, `{"fast":true}`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if reopened, err := OpenStore(root); err == nil {
		_ = reopened.Close()
		t.Fatal("冲突配置被静默覆盖")
	} else if !strings.Contains(err.Error(), "conflicting saved Agent configuration") {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", databasePath(root))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for table, want := range map[string]string{"acp_chat_config": `{"fast":false}`, "agent_chat_config": `{"fast":true}`} {
		var body string
		if err := db.QueryRow(`SELECT body FROM `+table+` WHERE chat_id=?`, chat.ID).Scan(&body); err != nil || body != want {
			t.Fatalf("迁移失败修改了配置: table=%s body=%q err=%v", table, body, err)
		}
	}
}
