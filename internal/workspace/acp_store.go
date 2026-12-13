package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

const acpSchema = `
CREATE TABLE IF NOT EXISTS acp_chat_state(chat_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,root_id TEXT NOT NULL DEFAULT '',generation TEXT NOT NULL DEFAULT '',body TEXT NOT NULL DEFAULT '{}');
CREATE TABLE IF NOT EXISTS acp_generations(chat_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,generation TEXT NOT NULL,PRIMARY KEY(chat_id,generation));
CREATE TABLE IF NOT EXISTS acp_turns(chat_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,id TEXT NOT NULL,started_at INTEGER NOT NULL,status TEXT NOT NULL,finished_at INTEGER NOT NULL DEFAULT 0,body TEXT NOT NULL,PRIMARY KEY(chat_id,id));
CREATE INDEX IF NOT EXISTS acp_turns_order ON acp_turns(chat_id,started_at,id);
CREATE TABLE IF NOT EXISTS acp_entities(chat_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,session_id TEXT NOT NULL,entity_id TEXT NOT NULL,kind TEXT NOT NULL,role TEXT NOT NULL,part_id TEXT NOT NULL,turn_id TEXT NOT NULL,generation TEXT NOT NULL,body TEXT NOT NULL,PRIMARY KEY(chat_id,session_id,entity_id,kind,role));
CREATE TABLE IF NOT EXISTS acp_approval_actions(chat_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,generation TEXT NOT NULL,approval_id TEXT NOT NULL,user_id TEXT NOT NULL REFERENCES users(id),kind TEXT NOT NULL,summary TEXT NOT NULL,created_at INTEGER NOT NULL,PRIMARY KEY(chat_id,approval_id));
CREATE TABLE IF NOT EXISTS acp_chat_config(chat_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,body TEXT NOT NULL);
INSERT OR IGNORE INTO meta(key,value) VALUES('acp_schema_version','1');
`

func (s *Store) captureACPReplayGuards() error {
	rows, err := s.db.Query(`SELECT id FROM sessions s WHERE backend='acp:antigravity' AND EXISTS(SELECT 1 FROM acp_entities WHERE chat_id=s.id)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	s.acpPersistedChats = map[string]bool{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return err
		}
		s.acpPersistedChats[id] = true
	}
	return rows.Err()
}

// 正文与 Native 的 json:"-" 字段使用私有 DTO 持久化，不能复用公开 Turn 编码。
type acpStoredPart struct {
	chatmodel.Part
	Native     *chatmodel.ToolNative `json:"native,omitempty"`
	StepIDs    []string              `json:"step_ids,omitempty"`
	StepInputs []string              `json:"step_inputs,omitempty"`
}

func storedACPPart(part chatmodel.Part) acpStoredPart {
	stored := acpStoredPart{Part: part, Native: part.Native}
	if part.Native != nil && part.Native.Task != nil {
		for _, step := range part.Native.Task.Steps {
			stored.StepIDs = append(stored.StepIDs, step.ID)
			stored.StepInputs = append(stored.StepInputs, step.Input)
		}
	}
	return stored
}
func restoredACPPart(stored acpStoredPart) chatmodel.Part {
	part := stored.Part
	part.Native = stored.Native
	if part.Native != nil && part.Native.Task != nil {
		for i := range part.Native.Task.Steps {
			if i < len(stored.StepIDs) {
				part.Native.Task.Steps[i].ID = stored.StepIDs[i]
			}
			if i < len(stored.StepInputs) {
				part.Native.Task.Steps[i].Input = stored.StepInputs[i]
			}
		}
	}
	return part
}

type acpStoredTurn struct {
	chatmodel.Turn
	Prompt     string          `json:"prompt"`
	Reply      string          `json:"reply"`
	Activities []string        `json:"activities"`
	Parts      []acpStoredPart `json:"parts"`
}

func encodeACPTurn(turn chatmodel.Turn) ([]byte, error) {
	stored := acpStoredTurn{Turn: turn, Prompt: turn.Prompt, Reply: turn.Reply, Activities: turn.Activities, Parts: make([]acpStoredPart, 0, len(turn.Parts))}
	stored.Turn.PendingApproval = nil // 审批只属于当前连接，不能在重启后复活。
	for _, part := range turn.Parts {
		stored.Parts = append(stored.Parts, storedACPPart(part))
	}
	return json.Marshal(stored)
}
func decodeACPTurn(body string) (chatmodel.Turn, error) {
	var stored acpStoredTurn
	if err := json.Unmarshal([]byte(body), &stored); err != nil {
		return chatmodel.Turn{}, err
	}
	turn := stored.Turn
	turn.Prompt, turn.Reply, turn.Activities = stored.Prompt, stored.Reply, stored.Activities
	turn.Parts = make([]chatmodel.Part, 0, len(stored.Parts))
	for _, part := range stored.Parts {
		turn.Parts = append(turn.Parts, restoredACPPart(part))
	}
	return turn, nil
}
func saveACPTurn(tx *sql.Tx, chat string, turn chatmodel.Turn) error {
	body, err := encodeACPTurn(turn)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO acp_turns(chat_id,id,started_at,status,finished_at,body) VALUES(?,?,?,?,?,?) ON CONFLICT(chat_id,id) DO UPDATE SET status=excluded.status,finished_at=excluded.finished_at,body=excluded.body`, chat, turn.ID, turn.StartedAt, turn.Status, turn.FinishedAt, string(body))
	return err
}
func readACPTurn(tx *sql.Tx, chat, id string) (chatmodel.Turn, error) {
	var body, status string
	var finished int64
	if err := tx.QueryRow(`SELECT body,status,finished_at FROM acp_turns WHERE chat_id=? AND id=?`, chat, id).Scan(&body, &status, &finished); err != nil {
		return chatmodel.Turn{}, err
	}
	turn, err := decodeACPTurn(body)
	turn.Status = chatmodel.SessionStatus(status)
	turn.FinishedAt = finished
	return turn, err
}

func (s *Store) readACPHistory(ctx context.Context, chat chatmodel.Session) (chatmodel.Session, error) {
	chat.Turns = []chatmodel.Turn{}
	chat.Transcript = chatmodel.Transcript{Parts: []chatmodel.Part{}, Source: "acp-spool", SourceID: chat.ID}
	chat.History = nil
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return chat, err
	}
	defer tx.Rollback()
	var state string
	err = tx.QueryRowContext(ctx, `SELECT body FROM acp_chat_state WHERE chat_id=?`, chat.ID).Scan(&state)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return chat, err
	}
	if state != "" {
		chat.AgentState = &chatmodel.AgentState{}
		if err = json.Unmarshal([]byte(state), chat.AgentState); err != nil {
			return chat, err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT body,status,finished_at FROM acp_turns WHERE chat_id=? ORDER BY started_at,id`, chat.ID)
	if err != nil {
		return chat, err
	}
	defer rows.Close()
	for rows.Next() {
		var body, status string
		var finished int64
		if err = rows.Scan(&body, &status, &finished); err != nil {
			return chat, err
		}
		turn, e := decodeACPTurn(body)
		if e != nil {
			return chat, e
		}
		turn.Status, turn.FinishedAt = chatmodel.SessionStatus(status), finished
		turn.PartStart = len(chat.Transcript.Parts)
		turn.InputEnd = turn.PartStart
		for i, part := range turn.Parts {
			if toolPart(part) {
				part.Tool = summarizeTool(part)
				turn.Parts[i] = part
			}
			chat.Transcript.Parts = append(chat.Transcript.Parts, part)
			if part.Role == "user" {
				turn.InputEnd = len(chat.Transcript.Parts)
			}
		}
		turn.PartEnd = len(chat.Transcript.Parts)
		chat.Turns = append(chat.Turns, turn)
	}
	if err = rows.Err(); err != nil {
		return chat, err
	}
	if err = rows.Close(); err != nil {
		return chat, err
	}
	actions, err := tx.QueryContext(ctx, `SELECT turn_id,id,user_id,kind,approval_id,summary,created_at FROM turn_actions WHERE session_id=? ORDER BY created_at,id`, chat.ID)
	if err != nil {
		return chat, err
	}
	defer actions.Close()
	byTurn := map[string][]chatmodel.TurnAction{}
	for actions.Next() {
		var turn string
		var action chatmodel.TurnAction
		if err = actions.Scan(&turn, &action.ID, &action.UserID, &action.Kind, &action.ApprovalID, &action.Summary, &action.CreatedAt); err != nil {
			return chat, err
		}
		byTurn[turn] = append(byTurn[turn], action)
	}
	for i := range chat.Turns {
		chat.Turns[i].Actions = byTurn[chat.Turns[i].ID]
	}
	chat.Transcript.Captured = len(chat.Transcript.Parts)
	return chat, actions.Err()
}

func (s *Store) setACPState(chatID, root string, state *chatmodel.AgentState) error {
	if root != "" && !acp.ValidSessionID(root) {
		return errors.New("invalid ACP session identity")
	}
	body, err := json.Marshal(state)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	chat, ok := s.getSession(chatID)
	if !ok || !chat.Backend.IsACP() {
		return os.ErrNotExist
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO acp_chat_state(chat_id,root_id,body) VALUES(?,?,?) ON CONFLICT(chat_id) DO UPDATE SET root_id=CASE WHEN excluded.root_id='' THEN root_id ELSE excluded.root_id END,body=excluded.body`, chatID, root, string(body))
	if err != nil {
		return err
	}
	model, effort := acpLegacyChoices(state)
	_, err = tx.Exec(`UPDATE sessions SET native_session_id=CASE WHEN ?='' THEN native_session_id ELSE ? END,native_session_path='',updated_at=?,model=?,reasoning_effort=? WHERE id=?`, root, root, nextSessionTime(chat.UpdatedAt), model, effort, chatID)
	if err != nil {
		return err
	}
	return s.notify(tx.Commit(), changeNavigation)
}

var errACPGeneration = errors.New("ACP connection generation is obsolete")

// 独立审批审计不伪造用户 turn；只保留决定类型和公开标题。
func (s *Store) recordACPApproval(chat, generation, approval, user, kind, summary string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	created := time.Now().UnixMilli()
	result, err := tx.Exec(`INSERT INTO acp_approval_actions(chat_id,generation,approval_id,user_id,kind,summary,created_at) SELECT ?,?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM acp_chat_state WHERE chat_id=? AND generation=?)`, chat, generation, approval, user, kind, summary, created, chat, generation)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errACPGeneration
	}
	if _, err = tx.Exec(`UPDATE sessions SET updated_at=MAX(updated_at+1,?) WHERE id=?`, created, chat); err != nil {
		return err
	}
	return s.notify(tx.Commit(), changeNavigation)
}

// saveACPEvent 保存全 session 权威流；前台 Run 的其它 ID 不能再次写入。
func (s *Store) saveACPEvent(observed agent.ACPChatEvent) error {
	if observed.Generation == "" || len(observed.Generation) > 256 || !acp.ValidSessionID(observed.RootSessionID) || !acp.ValidSessionID(observed.SessionID) {
		return errors.New("invalid ACP event identity")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	chat, ok := s.getSession(observed.ChatID)
	if !ok || !chat.Backend.IsACP() {
		return os.ErrNotExist
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var generation string
	err = tx.QueryRow(`SELECT generation FROM acp_chat_state WHERE chat_id=?`, chat.ID).Scan(&generation)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if generation != observed.Generation {
		var seen bool
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM acp_generations WHERE chat_id=? AND generation=?)`, chat.ID, observed.Generation).Scan(&seen); err != nil {
			return err
		}
		if seen {
			return errACPGeneration
		}
		if _, err = tx.Exec(`INSERT INTO acp_generations VALUES(?,?)`, chat.ID, observed.Generation); err != nil {
			return err
		}
	}
	var previousBody string
	_ = tx.QueryRow(`SELECT body FROM acp_chat_state WHERE chat_id=?`, chat.ID).Scan(&previousBody)
	var state *chatmodel.AgentState
	if observed.SessionID == observed.RootSessionID && observed.State != nil {
		state = agent.PublicAgentState(observed.State)
	}
	if state == nil && previousBody != "" {
		state = &chatmodel.AgentState{}
		if err = json.Unmarshal([]byte(previousBody), state); err != nil {
			return err
		}
	}
	if state == nil {
		state = &chatmodel.AgentState{Status: "ready", ConfigOptions: []chatmodel.ACPConfigOption{}}
	}
	if observed.Event.Type == "acp_disconnected" {
		state.Connected = false
		state.Status = "disconnected"
	}
	body, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO acp_chat_state(chat_id,root_id,generation,body) VALUES(?,?,?,?) ON CONFLICT(chat_id) DO UPDATE SET root_id=excluded.root_id,generation=excluded.generation,body=excluded.body`, chat.ID, observed.RootSessionID, observed.Generation, string(body)); err != nil {
		return err
	}
	if part := observed.Event.Part; part != nil {
		key := observed.EntityID
		if key == "" {
			key = observed.Generation + ":" + part.ID
		}
		var oldID, owner, oldBody string
		e := tx.QueryRow(`SELECT part_id,turn_id,body FROM acp_entities WHERE chat_id=? AND session_id=? AND entity_id=? AND kind=? AND role=?`, chat.ID, observed.SessionID, key, part.Kind, part.Role).Scan(&oldID, &owner, &oldBody)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		// 只接纳已知实体的完整回放替换；无可靠身份或增量回放不能猜归属。
		// 重启后未知旧凭据的 replay 不能覆盖已保存正文。
		if !observed.Replay || !s.acpPersistedChats[chat.ID] && oldID != "" && part.Replace {
			copy := *part
			if oldID != "" {
				copy.ID = oldID
			} else {
				owner = observed.TurnID
			}
			var stored acpStoredPart
			if oldBody != "" {
				if err = json.Unmarshal([]byte(oldBody), &stored); err != nil {
					return err
				}
			}
			if oldBody != "" && !copy.Replace && (copy.Kind == "text" || copy.Kind == "thinking" || copy.Kind == "tool_result") {
				copy.Text = stored.Text + copy.Text
			}
			copy.Replace = false
			if owner == "" && (observed.SessionID == observed.RootSessionID || copy.Native != nil && copy.Native.Task != nil) {
				sum := sha256.Sum256([]byte(observed.Generation))
				owner = fmt.Sprintf("background-%x", sum[:16])
			}
			encoded, err := json.Marshal(storedACPPart(copy))
			if err != nil {
				return err
			}
			if _, err = tx.Exec(`INSERT INTO acp_entities VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(chat_id,session_id,entity_id,kind,role) DO UPDATE SET body=excluded.body`, chat.ID, observed.SessionID, key, copy.Kind, copy.Role, copy.ID, owner, observed.Generation, string(encoded)); err != nil {
				return err
			}
			// child 原文属于 child；root 只保留已投影的任务卡。
			if observed.SessionID == observed.RootSessionID || copy.Native != nil && copy.Native.Task != nil {
				turn, e := readACPTurn(tx, chat.ID, owner)
				if errors.Is(e, sql.ErrNoRows) {
					turn = chatmodel.Turn{ID: owner, Backend: chat.Backend, StartedAt: time.Now().UnixMilli(), Status: chatmodel.StatusReady}
				} else if e != nil {
					return e
				}
				found := false
				for i := range turn.Parts {
					if turn.Parts[i].ID == copy.ID && turn.Parts[i].Kind == copy.Kind && turn.Parts[i].Role == copy.Role {
						turn.Parts[i] = copy
						found = true
						break
					}
				}
				if !found {
					turn.Parts = append(turn.Parts, copy)
				}
				turn.Reply = ""
				for _, p := range turn.Parts {
					if p.Role == "assistant" && p.Kind == "text" {
						turn.Reply += p.Text
					}
				}
				if err = saveACPTurn(tx, chat.ID, turn); err != nil {
					return err
				}
			}
		}
	}
	model, effort := acpLegacyChoices(state)
	if _, err = tx.Exec(`UPDATE sessions SET native_session_id=?,native_session_path='',updated_at=?,model=?,reasoning_effort=? WHERE id=?`, observed.RootSessionID, nextSessionTime(chat.UpdatedAt), model, effort, chat.ID); err != nil {
		return err
	}
	return s.notify(tx.Commit(), changeNavigation)
}

func (s *Store) finishACPTurnLocked(chat chatmodel.Session, turnID string, result agent.AgentResult, runErr error, status chatmodel.SessionStatus, stoppedBy string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	turn, err := readACPTurn(tx, chat.ID, turnID)
	if err != nil {
		return err
	}
	if turn.Status != chatmodel.StatusRunning {
		return nil
	}
	turn.Status, turn.FinishedAt = status, nextSessionTime(chat.UpdatedAt)
	turn.PendingApproval = nil
	turn.Model, turn.ReasoningEffort = result.Model, result.ReasoningEffort
	if runErr != nil {
		turn.Error = chatmodel.Clip(runErr.Error(), 8192)
	}
	if stoppedBy != "" {
		action, e := insertTurnAction(tx, chat.ID, turnID, stoppedBy, "stop", "", "")
		if e != nil {
			return e
		}
		turn.Actions = append(turn.Actions, action)
	}
	if err = saveACPTurn(tx, chat.ID, turn); err != nil {
		return err
	}
	root := chat.NativeSessionID
	if result.SessionID != "" {
		if !acp.ValidSessionID(result.SessionID) {
			return errors.New("invalid ACP session identity")
		}
		root = result.SessionID
	}
	if _, err = tx.Exec(`UPDATE sessions SET status=?,updated_at=?,native_session_id=?,native_session_path='',model=?,reasoning_effort=? WHERE id=?`, status, turn.FinishedAt, root, turn.Model, turn.ReasoningEffort, chat.ID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.setRuntimeTurn(chat.ID, turn)
	s.changes.publish(changeNavigation)
	return nil
}
