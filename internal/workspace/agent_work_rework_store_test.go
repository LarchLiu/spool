package workspace

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	chatmodel "spool/internal/model"
)

func TestWorkReworkServerQualifiedMigration(t *testing.T) {
	t.Parallel()
	f, rejection := rejectedReworkFixture(t)
	reworkTask(t, f, reworkArgs(rejection), allowFederationCodeMode)
	worker := f.worker(t)
	original := reworkPage(t, f).Items[0].agentWorkRework
	body, _ := json.Marshal(original)
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "db"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "db", "spool.sqlite")
	if _, err := f.m.a.store.db.Exec(`VACUUM INTO ?`, path); err != nil {
		t.Fatal(err)
	}
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { legacy.Close() })
	// 只改本测试私有快照，模拟发布前的本机表；不接触开发数据库。
	_, err = legacy.Exec(`PRAGMA foreign_keys=ON;
	 DROP TABLE agent_work_reworks;
	 CREATE TABLE agent_work_reworks(
	 sequence INTEGER PRIMARY KEY AUTOINCREMENT, rework_id TEXT NOT NULL UNIQUE,
	 user_id TEXT NOT NULL, origin_chat TEXT NOT NULL, request_id TEXT NOT NULL,
	 item_id TEXT NOT NULL, item_revision INTEGER NOT NULL, acceptance_id TEXT NOT NULL,
	 task_id TEXT NOT NULL, turn_id TEXT NOT NULL, body TEXT NOT NULL,
	 UNIQUE(user_id,origin_chat,request_id), UNIQUE(task_id,turn_id),
	 FOREIGN KEY(acceptance_id) REFERENCES agent_work_acceptances(acceptance_id) ON DELETE CASCADE,
	 FOREIGN KEY(origin_chat) REFERENCES sessions(id) ON DELETE CASCADE);
	 CREATE INDEX agent_work_reworks_item ON agent_work_reworks(user_id,origin_chat,item_id,item_revision,sequence);`)
	if err != nil {
		t.Fatal(err)
	}
	legacyInsert := `INSERT INTO agent_work_reworks(sequence,rework_id,user_id,origin_chat,request_id,item_id,item_revision,acceptance_id,task_id,turn_id,body) VALUES(?,?,?,?,?,?,?,?,?,?,?)`
	_, err = legacy.Exec(legacyInsert, 41, original.ID, f.m.identity.User.ID, f.m.origin, original.RequestID, original.Cause.ItemID, original.Cause.ItemRevision, original.Cause.AcceptanceID, original.Target.TaskID, original.Target.TurnID, string(body))
	if err != nil {
		t.Fatal(err)
	}
	// 已删除记录的序号可能已作为 after 发给客户端，不能只保留存活记录的最大值。
	const afterDeleted int64 = 73
	deleted := original
	deleted.ID, deleted.RequestID, deleted.Target.TaskID = chatmodel.NewID(), chatmodel.NewID(), chatmodel.NewID()
	deletedBody, _ := json.Marshal(deleted)
	if _, err := legacy.Exec(legacyInsert, afterDeleted, deleted.ID, f.m.identity.User.ID, f.m.origin, deleted.RequestID, deleted.Cause.ItemID, deleted.Cause.ItemRevision, deleted.Cause.AcceptanceID, deleted.Target.TaskID, deleted.Target.TurnID, string(deletedBody)); err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(`DELETE FROM agent_work_reworks WHERE rework_id=?`, deleted.ID); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	var sequence int64
	var server, saved string
	if err := store.db.QueryRow(`SELECT sequence,server,body FROM agent_work_reworks WHERE rework_id=?`, original.ID).Scan(&sequence, &server, &saved); err != nil || sequence != 41 || server != localAgentServer || saved != string(body) {
		t.Fatal("迁移改写历史或分页身份", sequence, server, err)
	}
	// 仅测试存储身份冲突；这条第二服务器记录不代表真实远端准入或授权。
	other := original
	other.ID, other.RequestID, other.Target.Server = chatmodel.NewID(), chatmodel.NewID(), chatmodel.NewID()
	otherBody, _ := json.Marshal(other)
	insert := `INSERT INTO agent_work_reworks(rework_id,user_id,origin_chat,request_id,item_id,item_revision,acceptance_id,server,task_id,turn_id,body) VALUES(?,?,?,?,?,?,?,?,?,?,?)`
	if _, err := store.db.Exec(insert, other.ID, f.m.identity.User.ID, f.m.origin, other.RequestID, other.Cause.ItemID, other.Cause.ItemRevision, other.Cause.AcceptanceID, other.Target.Server, other.Target.TaskID, other.Target.TurnID, string(otherBody)); err != nil {
		t.Fatal("跨服务器相同 task/turn 冲突", err)
	}
	if err := store.db.QueryRow(`SELECT sequence FROM agent_work_reworks WHERE rework_id=?`, other.ID).Scan(&sequence); err != nil || sequence != afterDeleted+1 {
		t.Fatal("迁移重置了已删除记录的分页高水位", sequence, err)
	}
	var nextID string
	if err := store.db.QueryRow(`SELECT rework_id FROM agent_work_reworks WHERE user_id=? AND origin_chat=? AND item_id=? AND item_revision=? AND sequence>? ORDER BY sequence LIMIT 1`, f.m.identity.User.ID, f.m.origin, other.Cause.ItemID, other.Cause.ItemRevision, afterDeleted).Scan(&nextID); err != nil || nextID != other.ID {
		t.Fatal("已删除高序号的 after 游标遗漏迁移后的新记录", nextID, err)
	}
	if _, err := store.db.Exec(insert, chatmodel.NewID(), f.m.identity.User.ID, f.m.origin, chatmodel.NewID(), other.Cause.ItemID, other.Cause.ItemRevision, other.Cause.AcceptanceID, other.Target.Server, other.Target.TaskID, other.Target.TurnID, string(otherBody)); err == nil {
		t.Fatal("同服务器允许重复执行身份")
	}
	var highWater int64
	if err := store.db.QueryRow(`SELECT seq FROM sqlite_sequence WHERE name='agent_work_reworks'`).Scan(&highWater); err != nil || highWater < afterDeleted+1 {
		t.Fatal("迁移后的高水位低于存活序号", highWater, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM agent_work_reworks`).Scan(&sequence); err != nil || sequence != 2 {
		t.Fatal("重复迁移丢失记录", sequence, err)
	}
	if err := reopened.db.QueryRow(`SELECT sequence FROM agent_work_reworks WHERE rework_id=?`, other.ID).Scan(&sequence); err != nil || sequence != afterDeleted+1 {
		t.Fatal("重复迁移改写了分页序号", sequence, err)
	}
	if err := reopened.db.QueryRow(`SELECT seq FROM sqlite_sequence WHERE name='agent_work_reworks'`).Scan(&sequence); err != nil || sequence != highWater {
		t.Fatal("重复迁移改写了分页高水位", sequence, highWater, err)
	}
	// 在仍有真实运行时 grant 的原夹具中核对 Worker 查询的服务器限定，不从快照恢复 grant。
	if _, err := f.m.a.store.db.Exec(insert, other.ID, f.m.identity.User.ID, f.m.origin, other.RequestID, other.Cause.ItemID, other.Cause.ItemRevision, other.Cause.AcceptanceID, other.Target.Server, other.Target.TaskID, other.Target.TurnID, string(otherBody)); err != nil {
		t.Fatal(err)
	}
	var own agentWorkRework
	if err := json.Unmarshal(callWorkTest(t, f.m, worker.MCP, "get_rework", map[string]any{}).data(t), &own); err != nil || own.ID != original.ID || own.Target.Server != localAgentServer {
		t.Fatal("Worker 读到另一服务器交接", own, err)
	}
}
