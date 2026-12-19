package workspace

import (
	"context"
	"log"
	"net/http"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type dshCompactRunner interface {
	DSHCompact(context.Context, agent.AgentRequest, string, func()) (agent.DSHCommandResult, error)
}

type dshOperationRun func(context.Context, agent.AgentRequest, string, func()) (agent.DSHCommandResult, error)

// 回执和活动身份从同一锁保护的状态读取，避免完成时出现两者都缺失的快照。
func (a *App) setCommandSnapshot(chat *chatmodel.Session) {
	a.queueMu.Lock()
	defer a.queueMu.Unlock()
	chat.CommandResults = append([]chatmodel.CommandResult{}, a.commandResults[chat.ID]...)
	chat.CommandOperation = nil
	if operation, ok := a.commandOperations[chat.ID]; ok {
		chat.CommandOperation = &operation
	}
}

// 命令状态在内存中提交，SQLite revision 失败不能阻止订阅者重读状态与原生历史。
func (a *App) notifyCommandChange(chatID string) {
	if err := a.store.touchSession(chatID); err != nil {
		log.Printf("publish command state: %v", err)
		a.store.changes.publish(changeNavigation)
	}
}

// Operation admission, ownership, publication and Stop are shared. Native
// completion/cancellation remains specific to the command's runner.
func (a *App) dshOperationResponse(w http.ResponseWriter, r *http.Request, chat chatmodel.Session, identity authIdentity, command string) {
	directory, directoryOK := a.store.dshRunner().(dshCommandRunner)
	if !directoryOK {
		apiError(w, http.StatusConflict, "DeepSeek Harness maintenance is unavailable")
		return
	}
	request, err := a.dshCommandRequest(chat, &identity, true)
	if err != nil {
		apiError(w, http.StatusConflict, "DeepSeek Harness maintenance is unavailable")
		return
	}
	// 展示目录仅作请求路由检查，worker 写入前再次读取真实 producer。
	probe, stopProbe := context.WithTimeout(r.Context(), 15*time.Second)
	commands, ready, err := directory.DSHCommands(probe, request)
	stopProbe()
	if err != nil || !ready {
		apiError(w, http.StatusConflict, "DeepSeek Harness command directory is unavailable")
		return
	}
	input := chatmodel.ParseSlashCommand(command)
	definition, matched := chatmodel.FindSlashCommand(commands, input.Name)
	if !matched || definition.ExecutionMode != "operation" || definition.Kind != "control" || definition.Scope != "native" || !definition.Builtin {
		apiError(w, http.StatusBadRequest, "Unsupported native command operation")
		return
	}
	var run dshOperationRun
	kind, accepted, fallback := "", "Context compaction accepted.", "Context compaction result is unknown; the native history may have changed."
	switch definition.ArgumentPolicy {
	case "none":
		runner, ok := a.store.dshRunner().(dshCompactRunner)
		if !ok || !clientDSHCompact(r) || input.Arguments != "" {
			apiError(w, http.StatusBadRequest, "This command accepts no arguments and requires an operation")
			return
		}
		run = runner.DSHCompact
	case "goal", "goal_control":
		runner, ok := a.store.dshRunner().(dshGoalRunner)
		if !ok || !clientDSHGoal(r) || agent.ValidateDSHGoalControl(command) != nil {
			apiError(w, http.StatusBadRequest, agent.DSHGoalControlOnly)
			return
		}
		kind, accepted, fallback = "goal", "Goal control accepted.", "Goal control outcome is unknown. Reload this chat before trying again."
		run = runner.DSHGoal
	default:
		apiError(w, http.StatusBadRequest, "Unsupported native command operation")
		return
	}
	a.turnMu.Lock()
	latest, exists := a.store.getSession(chat.ID)
	if !exists || !a.dshCommandChat(latest) || latest.NativeSessionID != chat.NativeSessionID || !a.store.CanControlChat(identity.User.ID, chat.ID) || a.closing || a.updating || latest.Status == chatmodel.StatusRunning || a.activeTurns[chat.ID] != nil || len(a.queuedMessages(chat.ID)) > 0 {
		a.turnMu.Unlock()
		apiError(w, http.StatusConflict, "Wait for the running response before using agent commands")
		return
	}
	release, err := a.acquireNativeSessionLease(latest)
	if err != nil {
		a.turnMu.Unlock()
		apiError(w, http.StatusConflict, "DeepSeek Harness native session is busy")
		return
	}
	operation := chatmodel.CommandOperation{ID: chatmodel.NewID(), Kind: kind, Command: command, Status: "preparing", StartedAt: time.Now().UnixMilli()}
	parent, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	ctx, control := a.registerTurn(parent, chat.ID, "command:"+operation.ID)
	a.queueMu.Lock()
	if a.commandOperations == nil {
		a.commandOperations = make(map[string]chatmodel.CommandOperation)
	}
	a.commandOperations[chat.ID] = operation
	a.queueMu.Unlock()
	a.turns.Add(1)
	a.turnMu.Unlock()
	a.notifyCommandChange(chat.ID)
	go a.runDSHOperation(ctx, cancel, control, release, request, run, operation, fallback)
	apiJSON(w, http.StatusAccepted, map[string]any{"message": accepted, "operation": operation})
}

func (a *App) runDSHOperation(ctx context.Context, cancel context.CancelFunc, control *turnControl, release func(), request agent.AgentRequest, run dshOperationRun, operation chatmodel.CommandOperation, fallback string) {
	defer a.turns.Done()
	defer cancel()
	defer a.releaseTurn(request.ChatID, control)
	defer release()
	// 授权或来源变化应中止长维护，不能等下一次写入才发现。
	watchCtx, stopWatch := context.WithCancel(ctx)
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
				if request.BeforeTranscript(watchCtx) != nil {
					control.cancel()
					return
				}
			}
		}
	}()
	result, err := run(ctx, request, operation.Command, func() {
		a.turnMu.Lock()
		a.queueMu.Lock()
		if current, exists := a.commandOperations[request.ChatID]; exists && current.ID == operation.ID && current.Status == "preparing" && a.activeTurns[request.ChatID] == control {
			current.Status = "running"
			a.commandOperations[request.ChatID] = current
		}
		a.queueMu.Unlock()
		a.turnMu.Unlock()
		a.notifyCommandChange(request.ChatID)
	})
	stopWatch()
	<-watchDone
	if result.Status == "" {
		result.Status = "failed"
		if err == nil {
			result.Status = "completed"
		} else if ctx.Err() != nil {
			result.Status = "unknown"
		}
	}
	if result.HistoryStatus == "" {
		result.HistoryStatus = "unverified"
	}
	if result.Text == "" {
		result.Text = fallback
	}
	// 同一临界区发布终态并清除活动身份；操作槽仍保留到所有收尾完成。
	a.turnMu.Lock()
	a.queueMu.Lock()
	if current, exists := a.commandOperations[request.ChatID]; exists && current.ID == operation.ID && a.activeTurns[request.ChatID] == control {
		a.appendCommandResultLocked(request.ChatID, chatmodel.CommandResult{ID: operation.ID, Kind: operation.Kind, Command: operation.Command, Message: result.Text, Status: result.Status, HistoryStatus: result.HistoryStatus, CreatedAt: time.Now().UnixMilli()})
		delete(a.commandOperations, request.ChatID)
	}
	a.queueMu.Unlock()
	a.turnMu.Unlock()
	// 所有终态通知原生历史变化；不创建 Turn、不自动发送本地待发队列。
	a.notifyCommandChange(request.ChatID)
}

func (a *App) stopCommandOperation(w http.ResponseWriter, r *http.Request, chat chatmodel.Session, user, id string) {
	if !chatmodel.ValidID(id) || chat.Backend != chatmodel.BackendDSH {
		apiError(w, http.StatusBadRequest, "Invalid operation ID")
		return
	}
	a.turnMu.Lock()
	control := a.activeTurns[chat.ID]
	a.queueMu.Lock()
	operation, exists := a.commandOperations[chat.ID]
	if exists && operation.ID == id && (operation.Kind == "goal" && !clientDSHGoal(r) || operation.Kind == "" && !clientDSHCompact(r)) {
		a.queueMu.Unlock()
		a.turnMu.Unlock()
		apiError(w, http.StatusBadRequest, "Unsupported native command operation")
		return
	}
	if control == nil || control.id != "command:"+id || !exists || operation.ID != id {
		finished := false
		for _, result := range a.commandResults[chat.ID] {
			if result.ID == id && result.Status != "" {
				finished = true
			}
		}
		a.queueMu.Unlock()
		a.turnMu.Unlock()
		if finished {
			latest, ok := a.store.Get(chat.ID)
			if ok {
				apiJSON(w, http.StatusOK, transportWindow(r, a.snapshotForViewer(latest, user)))
				return
			}
		}
		apiError(w, http.StatusConflict, "This operation is no longer running")
		return
	}
	operation.Status = "cancelling"
	a.commandOperations[chat.ID] = operation
	a.queueMu.Unlock()
	// 匹配身份与取消共用 turnMu，迟到 Stop 不能取消下一次执行。
	control.cancel()
	if stopper, ok := a.runner.(interface{ Stop(string) }); ok {
		stopper.Stop(chat.ID)
	}
	a.turnMu.Unlock()
	a.notifyCommandChange(chat.ID)
	latest, _ := a.store.Get(chat.ID)
	apiJSON(w, http.StatusAccepted, transportWindow(r, a.snapshotForViewer(latest, user)))
}
