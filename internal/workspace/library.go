package workspace

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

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

// SaveLibraryItem 保留未提供的凭据；Skill 先发布完整文件版本，再提交数据库索引。
func (s *Store) SaveLibraryItem(entry library.Entry) (library.Entry, error) {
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
	var old *storedLibraryItem
	if entry.ID == "" {
		entry.ID = chatmodel.NewID()
	} else {
		var body string
		if err = tx.QueryRow(`SELECT body FROM library_items WHERE id=?`, entry.ID).Scan(&body); err != nil {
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
		if err := tx.QueryRow(`SELECT count(*) FROM library_items WHERE kind='skill' AND id<>? AND json_extract(body,'$.skill.name')=?`, entry.ID, entry.Skill.Name).Scan(&duplicates); err != nil {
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
			fileTransaction = true
			if err := s.prepareLibrarySkillTransaction(old, &entry, body); err != nil {
				return entry, err
			}
		}
	}
	if _, err = tx.Exec(`INSERT INTO library_items(id,kind,name,description,enabled,revision,body) VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,description=excluded.description,enabled=excluded.enabled,revision=excluded.revision,body=excluded.body`, entry.ID, entry.Kind, entry.Name, entry.Description, entry.Enabled, entry.Revision, string(body)); err != nil {
		return entry, err
	}
	return entry, s.notify(tx.Commit(), changeNavigation)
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
	rows, err := tx.Query(`SELECT p.id,p.name FROM projects p JOIN project_library_bindings b ON b.project_id=p.id WHERE b.item_id=? ORDER BY p.name,p.id`, id)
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
	if err := tx.QueryRow(`SELECT body FROM library_items WHERE id=?`, id).Scan(&body); err != nil {
		return err
	}
	var old storedLibraryItem
	if err := json.Unmarshal([]byte(body), &old); err != nil {
		return err
	}
	if old.Kind == library.KindSkill {
		fileTransaction = true
		if err := s.prepareLibrarySkillTransaction(&old, nil, nil); err != nil {
			return err
		}
	}
	result, err := tx.Exec(`DELETE FROM library_items WHERE id=?`, id)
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
	return s.notify(tx.Commit(), changeNavigation)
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
