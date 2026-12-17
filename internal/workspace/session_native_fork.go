package workspace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func (a *App) forkNativeChat(ctx context.Context, source chatmodel.Session, options chatmodel.CodexOptions, user string, through ...string) (chatmodel.Session, error) {
	a.turnMu.Lock()
	if a.closing || a.updating || a.activeTurns[source.ID] != nil {
		a.turnMu.Unlock()
		return chatmodel.Session{}, fmt.Errorf("this chat already has a running turn")
	}
	latest, ok := a.store.Get(source.ID)
	if !ok || latest.Status == chatmodel.StatusRunning || latest.AutomationChat || a.store.nativeSessionArchived(latest.Backend, latest.NativeSessionID) {
		a.turnMu.Unlock()
		return chatmodel.Session{}, fmt.Errorf("this session cannot be forked")
	}
	source = latest
	ctx, control := a.registerTurn(ctx, source.ID, "command:"+chatmodel.NewID())
	a.turns.Add(1)
	a.turnMu.Unlock()
	defer a.turns.Done()
	defer a.releaseTurn(source.ID, control)
	provider, ok := a.runner.(interface {
		ForkNativeSession(context.Context, agent.AgentRequest) (agent.ForkedSession, error)
	})
	if !ok {
		return chatmodel.Session{}, fmt.Errorf("native session forking is unavailable")
	}
	directory, err := a.store.sessionDirectory(source)
	if err != nil {
		return chatmodel.Session{}, err
	}
	binary, err := a.runner.Binary(source.Backend)
	if err != nil {
		return chatmodel.Session{}, err
	}
	request := agent.AgentRequest{Backend: source.Backend, Binary: binary, WorkingDirectory: directory, NativeSessionID: source.NativeSessionID, Model: options.Model}
	var file *agent.SessionTranscript
	if source.Backend == chatmodel.BackendClaude {
		file, err = a.store.openNativeTranscript(ctx, source, true)
		if err != nil {
			return chatmodel.Session{}, err
		}
		defer file.Close()
		request.NativeSessionPath = file.Path()
	}
	if len(through) > 0 && through[0] != "" {
		request.ForkThroughTurn, err = a.store.nativeForkTurn(ctx, source, file, through[0])
		if err != nil {
			return chatmodel.Session{}, err
		}
	}
	native, err := provider.ForkNativeSession(ctx, request)
	if err != nil {
		return chatmodel.Session{}, err
	}
	now := time.Now().UnixMilli()
	chat := chatmodel.Session{ID: chatmodel.NewID(), UserID: user, ProjectID: source.ProjectID, Title: source.Title, Backend: source.Backend, NativeSessionID: native.ID, NativeSessionPath: native.Path, Model: options.Model, ReasoningEffort: options.ReasoningEffort, PermissionMode: source.PermissionMode, Status: chatmodel.StatusReady, CreatedAt: now, UpdatedAt: now}
	chat.ProjectPlugin = source.ProjectPlugin
	committed := false
	defer func() {
		if committed {
			return
		}
		a.store.deleteSessionVoiceFiles(chat.ID)
		if deleter, ok := a.runner.(agent.SessionDeleter); ok {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = deleter.DeleteSession(cleanup, agent.AgentRequest{Backend: chat.Backend, Binary: binary, NativeSessionID: chat.NativeSessionID, NativeSessionPath: chat.NativeSessionPath})
		}
	}()
	voices, err := a.store.prepareForkVoices(ctx, source, nil, &chat, native.InputIDs)
	if err != nil {
		return chat, fmt.Errorf("could not preserve forked voice history: %w", err)
	}
	tx, err := a.store.db.Begin()
	if err != nil {
		return chat, err
	}
	defer tx.Rollback()
	if err := insertSession(tx, chat); err != nil {
		return chat, err
	}
	if err := copyNativePrompts(tx, source.ID, chat.ID); err != nil {
		return chat, err
	}
	if err := copyChatMCPSelection(tx, source.ID, &chat); err != nil {
		return chat, err
	}
	if err := copyKanbanLinks(tx, source.ID, chat.ID, chat.ProjectID); err != nil {
		return chat, err
	}
	if err := copyKanbanSteeringContexts(tx, source, chat); err != nil {
		return chat, err
	}
	if err := remapForkSteeringContexts(tx, chat.ID, native.InputIDs); err != nil {
		return chat, err
	}
	if _, err := tx.Exec(`INSERT INTO session_workspaces(session_id,directory) VALUES(?,?)`, chat.ID, directory); err != nil {
		return chat, err
	}
	if err := a.store.copyForkVoices(ctx, tx, source.ID, chat, voices); err != nil {
		return chat, err
	}
	if err := a.store.notify(tx.Commit(), changeNavigation); err != nil {
		return chat, err
	}
	committed = true
	chat, _ = a.store.Get(chat.ID)
	return chat, nil
}

// 使用已授权会话的原生历史解析应用和分页 ID，包括最新窗口之外的回复。
// 真实运行请求由 forkNativeChat 保护；未落盘完成标记的历史与展示一样视为中断。
func (s *Store) nativeForkTurn(ctx context.Context, source chatmodel.Session, file *agent.SessionTranscript, id string) (string, error) {
	identity := ""
	for _, turn := range source.Turns {
		if turn.ID == id {
			identity = turn.NativeTurnID
			break
		}
	}
	if identity == "" {
		// 已加载的旧分页可显示应用 turn ID；最新窗口未必仍包含该轮次。
		err := s.db.QueryRowContext(ctx, `SELECT native_turn_id FROM turn_actors WHERE session_id=? AND turn_id=? AND (native_session_id='' OR native_session_id=?) AND native_turn_id<>''`, source.ID, id, source.NativeSessionID).Scan(&identity)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	matches := func(native string) bool {
		return historyTurnID(source.ID, native) == id || identity != "" && identity == native
	}
	if file == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, codexHistoryDeadline)
		defer cancel()
		// Codex API 可读时不额外要求服务器读取 rollout；分页仍限定在源会话。
		snapshot, err := s.readNativeHistory(ctx, source, true)
		if err != nil {
			return "", err
		}
		if readNatively(snapshot) {
			seen := map[string]bool{}
			for {
				for _, turn := range snapshot.Turns {
					if turn.NativeTurnID != "" && matches(turn.NativeTurnID) {
						return turn.NativeTurnID, nil
					}
				}
				if snapshot.History == nil || !snapshot.History.HasMore || snapshot.History.Before == "" {
					return "", fmt.Errorf("native fork turn not found")
				}
				before := snapshot.History.Before
				if seen[before] {
					return "", errHistoryCursor
				}
				seen[before] = true
				snapshot, err = s.codexHistoryPage(ctx, source, before)
				if err != nil {
					return "", err
				}
			}
		}
		file, err = s.openNativeTranscript(ctx, source, true)
		if err != nil {
			return "", err
		}
		defer file.Close()
	}
	result := ""
	err := s.historyCache.read(ctx, source.Backend, file, false, func(history *nativeHistory) error {
		for _, turn := range history.index {
			if matches(nativeIdentity(source.NativeSessionID, turn)) {
				if turn.ID == "" {
					return fmt.Errorf("this native turn cannot be forked")
				}
				result = turn.ID
				return nil
			}
		}
		return fmt.Errorf("native fork turn not found")
	})
	return result, err
}
