package workspace

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func acpOperationsMetadata(t *testing.T) (*Store, chatmodel.Session, authIdentity, string, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("GEMINI_HOME", root)
	s := testStore(t)
	u := testUser(t, s, "acp-operation-owner")
	project := testProject(t, s, u)
	if err := s.saveAgent(AgentInfo{Backend: chatmodel.BackendAntigravity, Enabled: true, Installed: true, Executable: "fixture-agy"}); err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateChat(u.ID, project.ID, chatmodel.BackendAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	_, identity, err := s.login(u.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	path := nativeAgyFixture(t, root, "operation-source", project.Path, 2)
	chat.NativeSessionID, chat.NativeSessionPath = "operation-source", path
	chat.Status, chat.Model, chat.ReasoningEffort = chatmodel.StatusReady, "confirmed-model", "confirmed-effort"
	state := chatmodel.AgentState{Status: "connected", Connected: true, Cleanup: "private old cleanup", Error: "private old error",
		Capabilities:  chatmodel.AgentCapabilities{Config: true, Resume: true, Fork: true, HistoryBind: true},
		ConfigOptions: []chatmodel.AgentConfigOption{{ID: "speed", Name: "Speed", Type: "boolean", CurrentValue: false}}}
	body, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	native, err := agent.StatAntigravityHistory(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE sessions SET native_session_id=?,native_session_path=?,status=?,model=?,reasoning_effort=? WHERE id=?`, chat.NativeSessionID, path, chat.Status, chat.Model, chat.ReasoningEffort, chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(`INSERT INTO acp_chat_state(chat_id,root_id,generation,body) VALUES(?,?,?,?)`, chat.ID, chat.NativeSessionID, "generation-current", string(body)); err != nil {
		t.Fatal(err)
	}
	if err = s.saveAntigravityBinding(tx, chat, native, project.Path); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = s.saveAgentConfigChoices(chat.ID, chatmodel.AgentConfigSettings{"speed": json.RawMessage("false")}); err != nil {
		t.Fatal(err)
	}
	chat, _ = s.getSession(chat.ID)
	return s, chat, identity, root, project.Path
}

func acpOperationCount(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var count int
	if err := s.db.QueryRow(query, args...).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func assertACPOperationNoBodyTables(t *testing.T, s *Store) {
	t.Helper()
	if acpOperationCount(t, s, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('acp_turns','acp_entities')`) != 0 {
		t.Fatal("new database contains ACP history body tables")
	}
}

func TestACPOperationsStoreFullForkNativeBindingAndMetadataOnly(t *testing.T) {
	s, source, identity, root, cwd := acpOperationsMetadata(t)
	forkPath := nativeAgyFixture(t, root, "operation-fork", cwd, 1)
	if _, err := s.db.Exec(`INSERT INTO chat_mcp_overrides(session_id,ids_json) VALUES(?,?)`, source.ID, `[]`); err != nil {
		t.Fatal(err)
	}
	collaborator := testUser(t, s, "fork-collaborator")
	if _, err := s.db.Exec(`INSERT INTO chat_collaborators VALUES(?,?)`, source.ID, collaborator.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO turn_actors(session_id,turn_id,user_id,native_session_id,started_at) VALUES(?,?,?,?,1)`, source.ID, "old-turn", source.UserID, source.NativeSessionID); err != nil {
		t.Fatal(err)
	}
	if err := s.recordACPApproval(source.ID, "generation-current", "old-approval", source.UserID, "allow", "old audit"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO acp_generations(chat_id,generation) VALUES(?,?)`, source.ID, "generation-current"); err != nil {
		t.Fatal(err)
	}
	// 新建的原生 ID 不继承来源接入关系。
	if _, err := s.db.Exec(`INSERT INTO antigravity_history_bindings VALUES(?,?,?,?)`, "bound-source", source.ProjectID, source.ID, "source-version"); err != nil {
		t.Fatal(err)
	}
	before, _ := s.getSession(source.ID)
	fork, err := s.copyACPFullFork(t.Context(), source.ID, "operation-fork", source.UserID, cwd, identity)
	if err != nil {
		t.Fatal(err)
	}
	if fork.NativeSessionID != "operation-fork" || fork.NativeSessionPath != forkPath || fork.NativeSessionPath == source.NativeSessionPath || fork.ProjectID != source.ProjectID || fork.Model != source.Model || fork.ReasoningEffort != source.ReasoningEffort || fork.Title != source.Title || fork.OriginKind != "user" || fork.LocalSession {
		t.Fatal("fork metadata or independent locator lost", fork)
	}
	if fork.AgentState == nil || fork.AgentState.Connected || fork.AgentState.Status != "disconnected" || fork.AgentState.Error != "" || fork.AgentState.Cleanup != "" || fork.AgentState.PendingApproval != nil || !fork.AgentState.Capabilities.HistoryBind {
		t.Fatal("fork inherited live or unsupported controls", fork.AgentState)
	}
	settings, err := s.agentConfigChoices(fork.ID)
	if err != nil || string(settings["speed"]) != "false" || fork.LibraryMCPSelection == nil || len(fork.LibraryMCPSelection.IDs) != 0 {
		t.Fatal("confirmed configuration or explicit empty MCP selection lost", settings, fork.LibraryMCPSelection, err)
	}
	if len(fork.AgentState.ConfigOptions) != 1 || fork.AgentState.ConfigOptions[0].CurrentValue != false {
		t.Fatal("confirmed configuration metadata lost", fork.AgentState)
	}
	for _, table := range []string{"acp_approval_actions", "acp_generations", "antigravity_history_bindings"} {
		if acpOperationCount(t, s, `SELECT count(*) FROM `+table+` WHERE chat_id=?`, fork.ID) != 0 {
			t.Fatal("fork inherited source controls or provenance", table)
		}
	}
	for _, table := range []string{"turn_actors", "chat_collaborators"} {
		if acpOperationCount(t, s, `SELECT count(*) FROM `+table+` WHERE session_id=?`, fork.ID) != 0 {
			t.Fatal("fork inherited guessed actor ownership or collaborators", table)
		}
	}
	if acpOperationCount(t, s, `SELECT count(*) FROM antigravity_native_bindings WHERE chat_id=?`, fork.ID) != 1 {
		t.Fatal("fork has no independently validated native binding")
	}
	var savedCwd string
	if err = s.db.QueryRow(`SELECT directory FROM session_workspaces WHERE session_id=?`, fork.ID).Scan(&savedCwd); err != nil || savedCwd != cwd {
		t.Fatal("fork lost cwd", savedCwd, err)
	}
	got, ok := s.Get(fork.ID)
	if !ok || len(got.Turns) != 1 {
		t.Fatal("fork did not read its own native history", got)
	}
	after, _ := s.getSession(source.ID)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("fork modified source metadata", before, after)
	}
	assertACPOperationNoBodyTables(t, s)
}

func TestACPOperationsStoreForkPermissionsAndUnsavedRemoteIdentity(t *testing.T) {
	s, source, _, _, _ := acpOperationsMetadata(t)
	other := testUser(t, s, "fork-member")
	if _, err := s.db.Exec(`UPDATE projects SET shared_chats=1 WHERE id=?`, source.ProjectID); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{`INSERT INTO project_members VALUES(?,?)`, `INSERT INTO project_member_access VALUES(?,?,'control')`, `INSERT INTO project_member_own_access VALUES(?,?,'read-only')`} {
		if _, err := s.db.Exec(statement, source.ProjectID, other.ID); err != nil {
			t.Fatal(err)
		}
	}
	if !s.CanControlChat(other.ID, source.ID) || s.CanCreateChat(other.ID, source.ProjectID) {
		t.Fatal("fixture does not distinguish control/create")
	}
	before := acpOperationCount(t, s, `SELECT count(*) FROM sessions`)
	fork, err := s.copyACPFullFork(t.Context(), source.ID, "remote-created-unsaved", other.ID, "")
	if !errors.Is(err, os.ErrPermission) || fork.NativeSessionID != "remote-created-unsaved" || acpOperationCount(t, s, `SELECT count(*) FROM sessions`) != before {
		t.Fatal("unauthorized fork persisted or hid remote identity", fork, err)
	}
	if _, err = s.db.Exec(`UPDATE project_member_own_access SET access='create' WHERE project_id=? AND user_id=?; UPDATE project_member_access SET access='read-only' WHERE project_id=? AND user_id=?`, source.ProjectID, other.ID, source.ProjectID, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.copyACPFullFork(t.Context(), source.ID, "remote-two", other.ID, ""); !errors.Is(err, os.ErrPermission) {
		t.Fatal("create-only user could fork read-only source", err)
	}
}

func TestACPOperationsStoreForkRejectsMissingNativeAndStaleLogin(t *testing.T) {
	s, source, identity, root, cwd := acpOperationsMetadata(t)
	before := acpOperationCount(t, s, `SELECT count(*) FROM sessions`)
	fork, err := s.copyACPFullFork(t.Context(), source.ID, "missing-native-fork", source.UserID, cwd, identity)
	if err == nil || fork.NativeSessionID != "missing-native-fork" || acpOperationCount(t, s, `SELECT count(*) FROM sessions`) != before {
		t.Fatal("missing native record accepted or remote identity lost", fork, err)
	}
	forkPath := nativeAgyFixture(t, root, "stale-login-fork", cwd, 1)
	if _, err = s.db.Exec(`DELETE FROM auth_sessions WHERE token_hash=?`, identity.TokenHash); err != nil {
		t.Fatal(err)
	}
	fork, err = s.copyACPFullFork(t.Context(), source.ID, "stale-login-fork", source.UserID, cwd, identity)
	if !errors.Is(err, os.ErrPermission) || fork.NativeSessionID != "stale-login-fork" || acpOperationCount(t, s, `SELECT count(*) FROM sessions`) != before {
		t.Fatal("expired login saved remote fork", fork, err)
	}
	if _, err = os.Stat(forkPath); err != nil {
		t.Fatal("failed local save deleted native fork", err)
	}
	assertACPOperationNoBodyTables(t, s)
}

func TestACPOperationsStoreForkRejectsUnprovedNativeAndSourceState(t *testing.T) {
	for _, failure := range []string{"same-native-id", "foreign-cwd", "wrong-directory", "running-source", "changed-root", "archived-project"} {
		t.Run(failure, func(t *testing.T) {
			s, source, identity, root, cwd := acpOperationsMetadata(t)
			nativeID, nativeCwd, directory := "rejected-native-fork", cwd, cwd
			if failure == "same-native-id" {
				nativeID = source.NativeSessionID
			} else {
				if failure == "foreign-cwd" {
					nativeCwd = t.TempDir()
				}
				nativeAgyFixture(t, root, nativeID, nativeCwd, 1)
			}
			var err error
			switch failure {
			case "wrong-directory":
				directory = t.TempDir()
			case "running-source":
				_, err = s.db.Exec(`UPDATE sessions SET status=? WHERE id=?`, chatmodel.StatusRunning, source.ID)
			case "changed-root":
				_, err = s.db.Exec(`UPDATE acp_chat_state SET root_id='another-root' WHERE chat_id=?`, source.ID)
			case "archived-project":
				_, err = s.db.Exec(`UPDATE projects SET archived=1 WHERE id=?`, source.ProjectID)
			}
			if err != nil {
				t.Fatal(err)
			}
			before := acpOperationCount(t, s, `SELECT count(*) FROM sessions`)
			fork, err := s.copyACPFullFork(t.Context(), source.ID, nativeID, source.UserID, directory, identity)
			if err == nil || fork.NativeSessionID != nativeID || acpOperationCount(t, s, `SELECT count(*) FROM sessions`) != before {
				t.Fatal("fork accepted an unproved native identity or changed source", failure, fork, err)
			}
		})
	}
}

func TestACPOperationsStoreForkRollsBackMetadataWithoutDeletingNative(t *testing.T) {
	s, source, identity, root, cwd := acpOperationsMetadata(t)
	forkPath := nativeAgyFixture(t, root, "failed-local-fork", cwd, 1)
	if _, err := s.db.Exec(`CREATE TRIGGER fail_fork_binding BEFORE INSERT ON antigravity_native_bindings BEGIN SELECT RAISE(ABORT,'forced binding failure'); END`); err != nil {
		t.Fatal(err)
	}
	before := acpOperationCount(t, s, `SELECT count(*) FROM sessions`)
	fork, err := s.copyACPFullFork(t.Context(), source.ID, "failed-local-fork", source.UserID, cwd, identity)
	if err == nil || fork.NativeSessionID != "failed-local-fork" || acpOperationCount(t, s, `SELECT count(*) FROM sessions`) != before {
		t.Fatal("failed binding partially saved metadata", fork, err)
	}
	if _, err = os.Stat(forkPath); err != nil {
		t.Fatal("failed local save deleted native fork", err)
	}
}
