package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

// LibraryItems 只查询安全元数据，不读取命令、凭据或 Skill 资源正文。
func (s *Store) LibraryItems() ([]library.Summary, error) {
	rows, err := s.db.Query(`SELECT id,kind,name,description,enabled,revision FROM library_items ORDER BY kind,name,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []library.Summary{}
	for rows.Next() {
		var item library.Summary
		if err = rows.Scan(&item.ID, &item.Kind, &item.Name, &item.Description, &item.Enabled, &item.Revision); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) LibraryItem(id string) (library.Entry, error) {
	unlock, err := s.lockLibraryStorage()
	if err != nil {
		return library.Entry{}, err
	}
	defer unlock()
	var body string
	if err := s.db.QueryRow(`SELECT body FROM library_items WHERE id=?`, id).Scan(&body); err != nil {
		return library.Entry{}, err
	}
	return s.decodeLibraryItem(body)
}

// LibraryCredentialPatch 只修改指定凭据；nil 删除键，字符串（包括空串）设置值。
type LibraryCredentialPatch struct {
	Env     map[string]*string `json:"env,omitempty"`
	Headers map[string]*string `json:"headers,omitempty"`
}

// SaveLibraryItem 保留未提供的凭据；Skill 先发布完整文件版本，再提交数据库索引。
func (s *Store) SaveLibraryItem(entry library.Entry) (library.Entry, error) {
	return s.saveLibraryItem(entry, nil)
}

// SaveLibraryItemWithCredentials 在保存事务中对最新凭据应用逐键修改。
func (s *Store) SaveLibraryItemWithCredentials(entry library.Entry, patch LibraryCredentialPatch) (library.Entry, error) {
	return s.saveLibraryItem(entry, &patch)
}

func validateLibraryCredentialPatch(entry library.Entry, patch LibraryCredentialPatch) error {
	if entry.Kind != library.KindMCP || entry.MCP == nil {
		return fmt.Errorf("凭据 patch 只能用于 MCP 条目")
	}
	if entry.MCP.Env != nil && len(patch.Env) != 0 || entry.MCP.Headers != nil && len(patch.Headers) != 0 {
		return fmt.Errorf("MCP 凭据不能同时提供完整 map 和对应 patch")
	}
	// 将删除项也作为空值交给同一校验器，覆盖键名、patch 数量和 header 大小写碰撞。
	for _, config := range []library.MCPConfig{
		{Transport: "stdio", Command: "credential-patch", Env: libraryCredentialPatchValues(patch.Env)},
		{Transport: "http", URL: "https://credential-patch.invalid/mcp", Headers: libraryCredentialPatchValues(patch.Headers)},
	} {
		if err := library.ValidateMCP(config); err != nil {
			return err
		}
	}
	return nil
}

func libraryCredentialPatchValues(patch map[string]*string) map[string]string {
	values := make(map[string]string, len(patch))
	for key, value := range patch {
		values[key] = ""
		if value != nil {
			values[key] = *value
		}
	}
	return values
}

func applyLibraryCredentialPatch(current map[string]string, patch map[string]*string, foldCase bool) map[string]string {
	if len(patch) == 0 {
		return current
	}
	values := make(map[string]string, len(current)+len(patch))
	for key, value := range current {
		values[key] = value
	}
	for key, value := range patch {
		if foldCase {
			for oldKey := range values {
				if strings.EqualFold(oldKey, key) {
					delete(values, oldKey)
				}
			}
		} else {
			delete(values, key)
		}
		if value != nil {
			values[key] = *value
		}
	}
	return values
}

func (s *Store) saveLibraryItem(entry library.Entry, patch *LibraryCredentialPatch) (library.Entry, error) {
	unlock, err := s.lockLibraryStorage()
	if err != nil {
		return entry, err
	}
	defer unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return entry, err
	}
	fileTransaction := false
	defer func() {
		tx.Rollback()
		if fileTransaction {
			// 数据库已经提交时收尾；失败时按旧索引恢复。清理失败不伪报提交失败。
			if err := s.finishLibrarySkillTransaction(); err != nil {
				log.Printf("Library Skill 文件事务等待恢复：%v", err)
			}
		}
	}()
	entry, err = s.saveLibraryItemInTransaction(context.Background(), tx, entry, patch, &fileTransaction)
	if err != nil {
		return entry, err
	}
	return entry, s.notify(tx.Commit(), changeNavigation)
}

// 调用方持有资源存储锁，负责提交、通知及 Skill 文件事务收尾。
func (s *Store) saveLibraryItemInTransaction(ctx context.Context, tx *sql.Tx, entry library.Entry, patch *LibraryCredentialPatch, fileTransaction *bool) (library.Entry, error) {
	if patch != nil {
		if err := validateLibraryCredentialPatch(entry, *patch); err != nil {
			return entry, err
		}
	}
	if entry.MCP != nil {
		config := *entry.MCP
		entry.MCP = &config
	}
	var err error
	var old *storedLibraryItem
	if entry.ID == "" {
		entry.ID = chatmodel.NewID()
	} else {
		var body string
		if err = tx.QueryRowContext(ctx, `SELECT body FROM library_items WHERE id=?`, entry.ID).Scan(&body); err != nil {
			return entry, err
		}
		old = new(storedLibraryItem)
		if err = json.Unmarshal([]byte(body), old); err != nil {
			return entry, err
		}
		if old.Kind != entry.Kind {
			return entry, fmt.Errorf("library 条目类型不能改变")
		}
		if entry.MCP != nil && old.MCP != nil {
			config := *entry.MCP
			if config.Env == nil {
				config.Env = old.MCP.Env
			}
			if config.Headers == nil {
				config.Headers = old.MCP.Headers
			}
			entry.MCP = &config
		}
	}
	if patch != nil {
		entry.MCP.Env = applyLibraryCredentialPatch(entry.MCP.Env, patch.Env, false)
		entry.MCP.Headers = applyLibraryCredentialPatch(entry.MCP.Headers, patch.Headers, true)
	}
	entry, err = library.NormalizeEntry(entry)
	if err != nil {
		return entry, err
	}
	body, err := encodeStoredLibraryItem(entry)
	if err != nil {
		return entry, err
	}
	if entry.Kind == library.KindSkill {
		// 标准目录名必须唯一；停用条目也拥有自己的目录。
		var duplicates int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM library_items WHERE kind='skill' AND id<>? AND json_extract(body,'$.skill.name')=?`, entry.ID, entry.Skill.Name).Scan(&duplicates); err != nil {
			return entry, err
		}
		if duplicates != 0 {
			return entry, fmt.Errorf("Skill name 已存在：%s", entry.Skill.Name)
		}
		if old != nil && old.Revision == entry.Revision {
			if _, err := s.decodeLibraryItem(string(body)); err != nil {
				return entry, err
			}
		} else {
			*fileTransaction = true
			if err := s.prepareLibrarySkillTransaction(old, &entry, body); err != nil {
				return entry, err
			}
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO library_items(id,kind,name,description,enabled,revision,body) VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,description=excluded.description,enabled=excluded.enabled,revision=excluded.revision,body=excluded.body`, entry.ID, entry.Kind, entry.Name, entry.Description, entry.Enabled, entry.Revision, string(body)); err != nil {
		return entry, err
	}
	return entry, nil
}

func (s *Store) ImportLibrarySkill(entry library.Entry, directory string) (library.Entry, error) {
	if entry.Kind != "" && entry.Kind != library.KindSkill || entry.MCP != nil {
		return entry, fmt.Errorf("Skill 导入不能包含 MCP 配置")
	}
	skill, err := library.ImportSkill(directory)
	if err != nil {
		return entry, err
	}
	entry.Kind = library.KindSkill
	entry.Skill = &skill
	if entry.Name == "" {
		entry.Name = skill.Name
	}
	if entry.Description == "" {
		entry.Description = skill.Description
	}
	return s.SaveLibraryItem(entry)
}

// DeleteLibraryItem 拒绝删除任何项目仍引用的条目，包括归档项目。
func (s *Store) DeleteLibraryItem(id string) error {
	unlock, err := s.lockLibraryStorage()
	if err != nil {
		return err
	}
	defer unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	fileTransaction := false
	defer func() {
		tx.Rollback()
		if fileTransaction {
			if err := s.finishLibrarySkillTransaction(); err != nil {
				log.Printf("Library Skill 删除事务等待恢复：%v", err)
			}
		}
	}()
	if err := s.deleteLibraryItemInTransaction(context.Background(), tx, id, &fileTransaction); err != nil {
		return err
	}
	return s.notify(tx.Commit(), changeNavigation)
}

// 调用方持有资源存储锁，负责提交、通知及 Skill 文件事务收尾。
func (s *Store) deleteLibraryItemInTransaction(ctx context.Context, tx *sql.Tx, id string, fileTransaction *bool) error {
	rows, err := tx.QueryContext(ctx, `SELECT p.id,p.name FROM projects p JOIN project_library_bindings b ON b.project_id=p.id WHERE b.item_id=? ORDER BY p.name,p.id`, id)
	if err != nil {
		return err
	}
	var projects []string
	for rows.Next() {
		var projectID, name string
		if err = rows.Scan(&projectID, &name); err != nil {
			rows.Close()
			return err
		}
		projects = append(projects, fmt.Sprintf("%s（%s）", name, projectID))
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(projects) != 0 {
		return fmt.Errorf("library 条目仍被以下项目引用：%s", strings.Join(projects, "、"))
	}
	var body string
	if err := tx.QueryRowContext(ctx, `SELECT body FROM library_items WHERE id=?`, id).Scan(&body); err != nil {
		return err
	}
	var old storedLibraryItem
	if err := json.Unmarshal([]byte(body), &old); err != nil {
		return err
	}
	if old.Kind == library.KindSkill {
		*fileTransaction = true
		if err := s.prepareLibrarySkillTransaction(&old, nil, nil); err != nil {
			return err
		}
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM library_items WHERE id=?`, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// projectLibraryMetadata 在调用者事务内取得同一版本的绑定与安全摘要。
func projectLibraryMetadata(tx *sql.Tx, projectID string) (*library.Bindings, []library.Summary, error) {
	rows, err := tx.Query(`SELECT i.id,i.kind,i.name,i.description,i.enabled,i.revision FROM project_library_bindings b JOIN library_items i ON i.id=b.item_id WHERE b.project_id=? ORDER BY b.kind,b.position,i.id`, projectID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	bindings := &library.Bindings{MCPs: []string{}, Skills: []string{}}
	items := []library.Summary{}
	for rows.Next() {
		var item library.Summary
		if err = rows.Scan(&item.ID, &item.Kind, &item.Name, &item.Description, &item.Enabled, &item.Revision); err != nil {
			return nil, nil, err
		}
		if item.Kind == library.KindMCP {
			bindings.MCPs = append(bindings.MCPs, item.ID)
		} else {
			bindings.Skills = append(bindings.Skills, item.ID)
		}
		items = append(items, item)
	}
	return bindings, items, rows.Err()
}

func (s *Store) readProjectLibraryMetadata(projectID string) (*library.Bindings, []library.Summary, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	bindings, items, err := projectLibraryMetadata(tx, projectID)
	if err != nil {
		return nil, nil, err
	}
	return bindings, items, tx.Commit()
}

func saveProjectLibraryBindings(tx *sql.Tx, projectID string, bindings *library.Bindings) error {
	if bindings == nil {
		return nil
	}
	if len(bindings.MCPs)+len(bindings.Skills) > 512 {
		return fmt.Errorf("项目 library 绑定数量超过限制")
	}
	if _, err := tx.Exec(`DELETE FROM project_library_bindings WHERE project_id=?`, projectID); err != nil {
		return err
	}
	for _, group := range []struct {
		kind library.Kind
		ids  []string
	}{{library.KindMCP, bindings.MCPs}, {library.KindSkill, bindings.Skills}} {
		seen := map[string]bool{}
		position := 0
		for _, id := range group.ids {
			if seen[id] {
				continue
			}
			seen[id] = true
			var kind library.Kind
			if err := tx.QueryRow(`SELECT kind FROM library_items WHERE id=?`, id).Scan(&kind); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return fmt.Errorf("项目引用的 library 条目不存在：%s", id)
				}
				return err
			}
			if kind != group.kind {
				return fmt.Errorf("项目 library 绑定类型不匹配：%s", id)
			}
			if _, err := tx.Exec(`INSERT INTO project_library_bindings(project_id,kind,item_id,position) VALUES(?,?,?,?)`, projectID, kind, id, position); err != nil {
				return err
			}
			position++
		}
	}
	return nil
}

// ProjectLibrary 在文件保护及一致 SQLite 快照内读取；停用项仍参与版本计算。
func (s *Store) ProjectLibrary(projectID string) (library.Runtime, error) {
	runtime := library.Runtime{MCPs: []library.Entry{}, Skills: []library.Entry{}}
	unlock, err := s.lockLibraryStorage()
	if err != nil {
		return runtime, err
	}
	defer unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return runtime, err
	}
	defer tx.Rollback()
	var size int64
	if err = tx.QueryRow(`SELECT COALESCE(SUM(length(CAST(i.body AS BLOB))),0) FROM project_library_bindings b JOIN library_items i ON i.id=b.item_id WHERE b.project_id=? AND i.enabled=1`, projectID).Scan(&size); err != nil {
		return runtime, err
	}
	if size > library.MaxRuntimeBytes {
		return library.Runtime{}, fmt.Errorf("Library runtime exceeds the 64 MiB resource limit")
	}
	rows, err := tx.Query(`SELECT i.id,i.kind,i.name,i.description,i.enabled,i.revision,CASE WHEN i.enabled=1 THEN i.body ELSE '' END,length(CAST(i.body AS BLOB)) FROM project_library_bindings b JOIN library_items i ON i.id=b.item_id WHERE b.project_id=? ORDER BY b.kind,b.position,i.id`, projectID)
	if err != nil {
		return runtime, err
	}
	versions := []library.Summary{}
	bodies := []string{}
	remaining := int64(library.MaxRuntimeBytes)
	for rows.Next() {
		var summary library.Summary
		var body string
		var databaseBytes int64
		if err = rows.Scan(&summary.ID, &summary.Kind, &summary.Name, &summary.Description, &summary.Enabled, &summary.Revision, &body, &databaseBytes); err != nil {
			break
		}
		versions = append(versions, summary)
		if len(versions) > library.MaxRuntimeEntries {
			err = fmt.Errorf("Library runtime has too many resources")
			break
		}
		if !summary.Enabled {
			continue
		}
		var budget int64
		budget, err = libraryStoredSize(summary.Kind, body, databaseBytes)
		if err != nil {
			break
		}
		if budget > remaining {
			err = fmt.Errorf("Library runtime exceeds the 64 MiB resource limit")
			break
		}
		remaining -= budget
		bodies = append(bodies, body)
	}
	err = errors.Join(err, rows.Err())
	rows.Close()
	if err != nil {
		return library.Runtime{}, err
	}
	// 所有选中资源均通过原始/序列化预算后才读取磁盘正文。
	for _, body := range bodies {
		item, err := s.decodeLibraryItem(body)
		if err != nil {
			return library.Runtime{}, err
		}
		if item.Kind == library.KindMCP {
			runtime.MCPs = append(runtime.MCPs, item)
		} else {
			runtime.Skills = append(runtime.Skills, item)
		}
	}
	if err := library.ValidateRuntimeSize(runtime); err != nil {
		return library.Runtime{}, err
	}
	if len(versions) != 0 {
		body, _ := json.Marshal(versions)
		digest := sha256.Sum256(body)
		runtime.Revision = hex.EncodeToString(digest[:])
	}
	return runtime, tx.Commit()
}

func readChatMCPSelection(tx *sql.Tx, chatID string) (*chatmodel.LibraryMCPSelection, error) {
	if chatID == "" {
		return nil, nil
	}
	var body string
	if err := tx.QueryRow(`SELECT ids_json FROM chat_mcp_overrides WHERE session_id=?`, chatID).Scan(&body); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	selection := &chatmodel.LibraryMCPSelection{IDs: []string{}}
	if err := json.Unmarshal([]byte(body), &selection.IDs); err != nil {
		return nil, err
	}
	if selection.IDs == nil {
		selection.IDs = []string{}
	}
	return selection, nil
}

func saveChatMCPSelection(tx *sql.Tx, chatID string, selection *chatmodel.LibraryMCPSelection) error {
	if selection == nil {
		_, err := tx.Exec(`DELETE FROM chat_mcp_overrides WHERE session_id=?`, chatID)
		return err
	}
	ids := selection.IDs
	if ids == nil {
		ids = []string{}
	}
	body, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO chat_mcp_overrides(session_id,ids_json) VALUES(?,?) ON CONFLICT(session_id) DO UPDATE SET ids_json=excluded.ids_json`, chatID, string(body))
	return err
}

func copyChatMCPSelection(tx *sql.Tx, source string, chat *chatmodel.Session) error {
	selection, err := readChatMCPSelection(tx, source)
	if err != nil {
		return err
	}
	chat.LibraryMCPSelection = selection
	return saveChatMCPSelection(tx, chat.ID, selection)
}

func chatMCPState(tx *sql.Tx, projectID, chatID string) (*library.Bindings, chatmodel.LibraryMCPSelectionResponse, error) {
	bindings, _, err := projectLibraryMetadata(tx, projectID)
	if err != nil {
		return nil, chatmodel.LibraryMCPSelectionResponse{}, err
	}
	selection, err := readChatMCPSelection(tx, chatID)
	if err != nil {
		return nil, chatmodel.LibraryMCPSelectionResponse{}, err
	}
	ids := append([]string{}, bindings.MCPs...)
	if selection != nil {
		ids = append([]string{}, selection.IDs...)
	}
	return bindings, chatmodel.LibraryMCPSelectionResponse{LibraryMCPSelection: selection, SelectedMCPIDs: ids}, nil
}

func validateNewChatMCPs(tx *sql.Tx, ids []string) ([]string, error) {
	if len(ids) > 512 {
		return nil, fmt.Errorf("Too many Library MCP selections")
	}
	out := []string{}
	seen := map[string]bool{}
	for _, id := range ids {
		if !chatmodel.ValidID(id) {
			return nil, fmt.Errorf("Invalid Library MCP ID")
		}
		if seen[id] {
			continue
		}
		var kind library.Kind
		var enabled bool
		if err := tx.QueryRow(`SELECT kind,enabled FROM library_items WHERE id=?`, id).Scan(&kind, &enabled); err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			return nil, fmt.Errorf("Library MCP is unavailable")
		}
		if kind != library.KindMCP || !enabled {
			return nil, fmt.Errorf("Library MCP is unavailable")
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, nil
}

// UpdateChatLibraryMCP merges one choice into the latest effective selection, never a client snapshot.
func (s *Store) UpdateChatLibraryMCP(chatID, itemID string, selected bool) (chatmodel.LibraryMCPSelectionResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return chatmodel.LibraryMCPSelectionResponse{}, err
	}
	defer tx.Rollback()
	var projectID string
	if err := tx.QueryRow(`SELECT COALESCE(project_id,'') FROM sessions WHERE id=?`, chatID).Scan(&projectID); err != nil {
		return chatmodel.LibraryMCPSelectionResponse{}, err
	}
	_, state, err := chatMCPState(tx, projectID, chatID)
	if err != nil {
		return state, err
	}
	found := false
	ids := []string{}
	for _, id := range state.SelectedMCPIDs {
		if id == itemID {
			found = true
			if !selected {
				continue
			}
		}
		ids = append(ids, id)
	}
	if selected && !found {
		if _, err := validateNewChatMCPs(tx, []string{itemID}); err != nil {
			return state, err
		}
		ids = append(ids, itemID)
	}
	if !chatmodel.ValidID(itemID) || len(ids) > 512 {
		return state, fmt.Errorf("Invalid Library MCP selection")
	}
	state.LibraryMCPSelection = &chatmodel.LibraryMCPSelection{IDs: ids}
	state.SelectedMCPIDs = ids
	if err := saveChatMCPSelection(tx, chatID, state.LibraryMCPSelection); err != nil {
		return state, err
	}
	state.UpdatedAt, err = advanceChatMCPSelectionRevision(tx, chatID)
	if err != nil {
		return state, err
	}
	return state, s.notify(tx.Commit(), changeNavigation)
}

func (s *Store) ResetChatLibraryMCPs(chatID string) (chatmodel.LibraryMCPSelectionResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return chatmodel.LibraryMCPSelectionResponse{}, err
	}
	defer tx.Rollback()
	var projectID string
	if err := tx.QueryRow(`SELECT COALESCE(project_id,'') FROM sessions WHERE id=?`, chatID).Scan(&projectID); err != nil {
		return chatmodel.LibraryMCPSelectionResponse{}, err
	}
	if err := saveChatMCPSelection(tx, chatID, nil); err != nil {
		return chatmodel.LibraryMCPSelectionResponse{}, err
	}
	_, state, err := chatMCPState(tx, projectID, chatID)
	if err != nil {
		return state, err
	}
	state.UpdatedAt, err = advanceChatMCPSelectionRevision(tx, chatID)
	if err != nil {
		return state, err
	}
	return state, s.notify(tx.Commit(), changeNavigation)
}

// Selection responses and metadata share a strictly increasing revision even within one millisecond.
// Creation and fork copies intentionally retain their own existing session timestamps.
func advanceChatMCPSelectionRevision(tx *sql.Tx, chatID string) (int64, error) {
	var updatedAt int64
	err := tx.QueryRow(`UPDATE sessions SET updated_at=MAX(updated_at+1,?) WHERE id=? RETURNING updated_at`, time.Now().UnixMilli(), chatID).Scan(&updatedAt)
	return updatedAt, err
}

// ChatLibrary resolves only this chat's MCPs, project Skills and one explicit library Skill.
// Disabled/deleted choices stay selected but cannot enter the native runtime.
func (s *Store) ChatLibrary(projectID, chatID, prompt string) (library.Runtime, error) {
	return s.chatLibrary(projectID, chatID, prompt, true)
}

// 权限发现只加载项目 Skill；MCP 的运行时限制不能阻止用户打开目录修复选择。
func (s *Store) permissionLibrary(projectID string) (library.Runtime, error) {
	return s.chatLibrary(projectID, "", "", false)
}

func (s *Store) chatLibrary(projectID, chatID, prompt string, includeMCPs bool) (library.Runtime, error) {
	runtime := library.Runtime{MCPs: []library.Entry{}, Skills: []library.Entry{}}
	explicit, err := chatmodel.ParseLibrarySkillCommand(prompt)
	if err != nil {
		return runtime, err
	}
	unlock, err := s.lockLibraryStorage()
	if err != nil {
		return runtime, err
	}
	defer unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return runtime, err
	}
	defer tx.Rollback()
	bindings, state, err := chatMCPState(tx, projectID, chatID)
	if err != nil {
		return runtime, err
	}
	versions := []library.Summary{}
	bodies := []string{}
	seen := map[string]bool{}
	remaining := int64(library.MaxRuntimeBytes)
	for _, group := range []struct {
		kind library.Kind
		ids  []string
	}{
		{library.KindMCP, state.SelectedMCPIDs}, {library.KindSkill, append(bindings.Skills, explicit)},
	} {
		if group.kind == library.KindMCP && !includeMCPs {
			continue
		}
		for _, id := range group.ids {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			var summary library.Summary
			var size int64
			err := tx.QueryRow(`SELECT id,kind,name,description,enabled,revision,length(CAST(body AS BLOB)) FROM library_items WHERE id=?`, id).Scan(&summary.ID, &summary.Kind, &summary.Name, &summary.Description, &summary.Enabled, &summary.Revision, &size)
			if len(seen) > library.MaxRuntimeEntries {
				return library.Runtime{}, fmt.Errorf("Library runtime has too many resources")
			}
			var body string
			if err == nil && summary.Enabled && summary.Kind == group.kind {
				if size > remaining {
					return library.Runtime{}, fmt.Errorf("Library runtime exceeds the 64 MiB resource limit")
				}
				if err = tx.QueryRow(`SELECT body FROM library_items WHERE id=?`, id).Scan(&body); err == nil {
					size, err = libraryStoredSize(summary.Kind, body, size)
					if err == nil && size > remaining {
						return library.Runtime{}, fmt.Errorf("Library runtime exceeds the 64 MiB resource limit")
					}
					remaining -= size
				}
			}
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return library.Runtime{}, err
			}
			if explicit == id {
				var stored storedLibraryItem
				if err != nil || !summary.Enabled || summary.Kind != library.KindSkill || json.Unmarshal([]byte(body), &stored) != nil || stored.Skill == nil || !stored.Skill.UserInvocable {
					return runtime, fmt.Errorf("Library Skill is unavailable or not user-invocable (no prompt fallback)")
				}
			}
			if err != nil {
				versions = append(versions, library.Summary{ID: id, Kind: group.kind})
				continue
			}
			versions = append(versions, summary)
			if !summary.Enabled || summary.Kind != group.kind {
				continue
			}
			bodies = append(bodies, body)
		}
	}
	for _, body := range bodies {
		item, err := s.decodeLibraryItem(body)
		if err != nil {
			return library.Runtime{}, err
		}
		if item.Kind == library.KindMCP {
			runtime.MCPs = append(runtime.MCPs, item)
		} else {
			runtime.Skills = append(runtime.Skills, item)
		}
	}
	if err := library.ValidateRuntimeSize(runtime); err != nil {
		return library.Runtime{}, err
	}
	if len(versions) > 0 {
		body, _ := json.Marshal(versions)
		digest := sha256.Sum256(body)
		runtime.Revision = hex.EncodeToString(digest[:])
	}
	return runtime, tx.Commit()
}

// LibraryCatalog exposes safe metadata for all server resources without starting any MCP.
func (s *Store) LibraryCatalog(projectID, chatID string) (*chatmodel.LibraryPermissionCatalog, []chatmodel.SlashCommand, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	bindings, state, err := chatMCPState(tx, projectID, chatID)
	if err != nil {
		return nil, nil, err
	}
	catalog := &chatmodel.LibraryPermissionCatalog{Version: 1, MCPs: []library.Summary{}, DefaultMCPIDs: bindings.MCPs, SelectedMCPIDs: state.SelectedMCPIDs}
	rows, err := tx.Query(`SELECT id,kind,name,description,enabled,revision,CASE WHEN kind='mcp' AND json_valid(body) THEN COALESCE(json_extract(body,'$.mcp.transport'),'') ELSE '' END,CASE WHEN kind='skill' AND enabled=1 THEN body ELSE '' END FROM library_items ORDER BY kind,name,id`)
	if err != nil {
		return nil, nil, err
	}
	commands := []chatmodel.SlashCommand{}
	seen := map[string]bool{}
	for rows.Next() {
		var item library.Summary
		var body string
		if err = rows.Scan(&item.ID, &item.Kind, &item.Name, &item.Description, &item.Enabled, &item.Revision, &item.Transport, &body); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if item.Kind == library.KindMCP {
			catalog.MCPs = append(catalog.MCPs, item)
			seen[item.ID] = true
		} else if item.Enabled {
			var entry storedLibraryItem
			if err := json.Unmarshal([]byte(body), &entry); err != nil {
				rows.Close()
				return nil, nil, err
			}
			if entry.Skill != nil && entry.Skill.UserInvocable {
				commands = append(commands, chatmodel.SlashCommand{Name: "library:" + item.ID, DisplayName: item.Name, Description: item.Description, Kind: "skill", Scope: "library", PluginID: item.ID})
			}
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, nil, err
	}
	for _, id := range state.SelectedMCPIDs {
		if !seen[id] {
			catalog.MCPs = append(catalog.MCPs, library.Summary{ID: id, Kind: library.KindMCP})
			seen[id] = true
		}
	}
	return catalog, commands, tx.Commit()
}

func mergeLibraryCommands(native, resources []chatmodel.SlashCommand) []chatmodel.SlashCommand {
	allowed := map[string]bool{}
	for _, command := range resources {
		allowed[command.Name] = true
	}
	seenTokens, seenIDs := map[string]bool{}, map[string]bool{}
	out := []chatmodel.SlashCommand{}
	for _, command := range native {
		if strings.HasPrefix(command.Name, "library:") && !allowed[command.Name] {
			continue
		}
		if seenTokens[command.Name] || command.Scope == "library" && command.PluginID != "" && seenIDs[command.PluginID] {
			continue
		}
		seenTokens[command.Name] = true
		if command.Scope == "library" {
			seenIDs[command.PluginID] = true
		}
		out = append(out, command)
	}
	for _, command := range resources {
		if !seenTokens[command.Name] && !seenIDs[command.PluginID] {
			out = append(out, command)
			seenTokens[command.Name], seenIDs[command.PluginID] = true, true
		}
	}
	return out
}

func (a *App) chatLibraryMCPResponse(w http.ResponseWriter, r *http.Request, user string, chat chatmodel.Session) {
	if chat.ProjectPlugin != "" && chat.UserID != user {
		apiError(w, http.StatusNotFound, "聊天不存在")
		return
	}
	if chat.CanControl == nil || !*chat.CanControl || chat.ProjectID == "" || !a.store.CanControlChat(user, chat.ID) {
		apiError(w, http.StatusForbidden, "Chat is read-only")
		return
	}
	var state chatmodel.LibraryMCPSelectionResponse
	var err error
	if r.Method == http.MethodPut {
		var input struct {
			ID       string `json:"id"`
			Selected *bool  `json:"selected"`
		}
		if !decodeJSON(w, r, &input) {
			return
		}
		if input.Selected == nil || !chatmodel.ValidID(input.ID) {
			apiError(w, http.StatusBadRequest, "Invalid Library MCP selection")
			return
		}
		state, err = a.store.UpdateChatLibraryMCP(chat.ID, input.ID, *input.Selected)
	} else {
		state, err = a.store.ResetChatLibraryMCPs(chat.ID)
	}
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	apiJSON(w, http.StatusOK, state)
}
