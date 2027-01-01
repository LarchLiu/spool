package workspace

import (
	"context"
	"fmt"
	"net/http"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type turnControl struct {
	id         string
	cancel     context.CancelFunc
	done       chan struct{}
	ctx        context.Context
	wiki       *dshWikiQuestionScope
	wikiConfig *dshWikiTurnConfig
	mandate    *workMandateAuthority
}

// The caller holds turnMu, so cancellation is registered before work can start.
func (a *App) registerTurn(parent context.Context, chatID, turnID string) (context.Context, *turnControl) {
	ctx, cancel := context.WithCancel(parent)
	scope, _ := parent.Value(dshWikiQuestionKey{}).(*dshWikiQuestionScope)
	control := &turnControl{id: turnID, cancel: cancel, done: make(chan struct{}), ctx: ctx, wiki: scope}
	if a.activeTurns == nil {
		a.activeTurns = make(map[string]*turnControl)
	}
	if previous := a.activeTurns[chatID]; previous != nil {
		// activeTurns 只指向最新回合，不能因此遗失仍在回收的旧执行。
		if a.retiringTurns == nil {
			a.retiringTurns = make(map[string]map[*turnControl]struct{})
		}
		if a.retiringTurns[chatID] == nil {
			a.retiringTurns[chatID] = make(map[*turnControl]struct{})
		}
		a.retiringTurns[chatID][previous] = struct{}{}
	}
	a.activeTurns[chatID] = control
	a.runningTurns++
	return ctx, control
}

func (a *App) releaseTurn(chatID string, control *turnControl) {
	a.turnMu.Lock()
	if a.activeTurns[chatID] == control {
		delete(a.activeTurns, chatID)
	}
	delete(a.retiringTurns[chatID], control)
	if len(a.retiringTurns[chatID]) == 0 {
		delete(a.retiringTurns, chatID)
	}
	control.cancel()
	close(control.done)
	a.finishWorkLocked()
	a.turnMu.Unlock()
}

// stopTurn persists the terminal state before waiting for the provider
// process. A provider can take a while to reap a child process; the web UI
// must not remain stuck in the running state during that cleanup.
func (a *App) stopTurn(chat chatmodel.Session, turnID string, user string) (chatmodel.Session, error) {
	var current chatmodel.Turn
	a.liveMu.Lock()
	if live, ok := a.live[chat.ID]; ok && live.ID == turnID {
		current = live
		current.Parts = ownedParts(live.Parts)
		finishLiveTasks(&current, "stopped")
	}
	steered := a.steeredLocked(chat.ID, turnID)
	a.liveMu.Unlock()

	result := agent.AgentResult{Steered: steered}
	if current.ID != "" {
		result = agent.AgentResult{
			Text:            current.Reply,
			Model:           current.Model,
			ReasoningEffort: current.ReasoningEffort,
			Activities:      current.Activities,
			Parts:           current.Parts,
			Steered:         steered,
		}
	}
	if err := a.store.finishTurn(chat.ID, turnID, result, context.Canceled, chatmodel.StatusStopped, user); err != nil {
		return chatmodel.Session{}, err
	}
	latest, ok := a.store.Get(chat.ID)
	if !ok {
		return chatmodel.Session{}, fmt.Errorf("chat disappeared while stopping")
	}
	if chat.Backend.IsACP() {
		// ACP 正文已由 observer 持久化，不能再叠加 native 的 live window。
		a.liveMu.Lock()
		if live, exists := a.live[chat.ID]; exists && live.ID == turnID {
			delete(a.live, chat.ID)
			delete(a.liveBase, chat.ID)
			delete(a.liveBasePath, chat.ID)
			delete(a.liveHistory, chat.ID)
			delete(a.liveNativeHistory, chat.ID)
			delete(a.liveTurns, chat.ID)
		}
		a.liveMu.Unlock()
		latest.NativeSessionID = ""
		latest.Queued = a.queuedMessages(chat.ID)
		a.setCommandSnapshot(&latest)
		a.store.setChatCapabilities(&latest, user)
		return latest, nil
	}

	// Keep complete partial output until the native session catches up, just
	// as for a normally completed turn.
	a.liveMu.Lock()
	if live, ok := a.live[chat.ID]; ok && live.ID == turnID {
		live = a.refreshLiveBaseLocked(latest, live)
		finishLiveTasks(&live, "stopped")
		live.Status = chatmodel.StatusStopped
		live.Compacting = false
		live.PendingApproval = nil
		if len(latest.Turns) > 0 {
			finished := latest.Turns[len(latest.Turns)-1]
			live.FinishedAt = finished.FinishedAt
			live.Error = finished.Error
			live.Actions = finished.Actions
		}
		base := latest.Transcript
		if hydrated, exists := a.liveBase[chat.ID]; exists {
			base = hydrated
		}
		latest.Transcript = runningTranscript(base, live)
		latest.Turns = append(append([]chatmodel.Turn(nil), a.liveTurns[chat.ID]...), live)
		// These turns are the window the turn started from, so the cursor for
		// older ones is that window's too, not the one of a newer read.
		if history, exists := a.liveHistory[chat.ID]; exists {
			latest.History = history
		}
		start := max(0, min(live.PartStart, len(latest.Transcript.Parts)))
		live.PartStart = start
		live.InputEnd = max(start, min(live.InputEnd, len(latest.Transcript.Parts)))
		live.Parts = append([]chatmodel.Part(nil), latest.Transcript.Parts[start:]...)
		live.PartEnd = live.PartStart + len(live.Parts)
		if len(latest.Turns) > 0 {
			latest.Turns[len(latest.Turns)-1] = live
		}
		a.completed[chat.ID] = completedTurn{turn: live, spans: 1 + steered}
		delete(a.live, chat.ID)
		delete(a.liveBase, chat.ID)
		delete(a.liveBasePath, chat.ID)
		delete(a.liveHistory, chat.ID)
		delete(a.liveNativeHistory, chat.ID)
		delete(a.liveTurns, chat.ID)
	}
	// What the model never saw is the user's to send again, not lost.
	requeued := a.endSteeringLocked(chat.ID, turnID, true)
	a.liveMu.Unlock()
	if requeued {
		a.queueChanged(chat.ID)
	}
	latest.NativeSessionID = ""
	latest.Queued = a.queuedMessages(chat.ID)
	a.setCommandSnapshot(&latest)
	a.store.setChatCapabilities(&latest, user)
	return latest, nil
}

func (a *App) stopTurnResponse(w http.ResponseWriter, r *http.Request, chat chatmodel.Session, user string) {
	var input struct {
		TurnID      string `json:"turn_id"`
		OperationID string `json:"operation_id,omitempty"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.OperationID != "" {
		if input.TurnID != "" || !(clientDSHCompact(r) || clientDSHGoal(r)) {
			apiError(w, http.StatusBadRequest, "Specify exactly one stop target")
			return
		}
		a.stopCommandOperation(w, r, chat, user, input.OperationID)
		return
	}
	if !chatmodel.ValidID(input.TurnID) {
		apiError(w, 400, "Invalid turn ID")
		return
	}
	a.turnMu.Lock()
	control := a.activeTurns[chat.ID]
	if control == nil || control.id != input.TurnID {
		control = nil
	}
	a.turnMu.Unlock()
	if control == nil {
		latest, ok := a.store.Get(chat.ID)
		a.store.setChatCapabilities(&latest, user)
		// Repeating a stop is harmless, but a stale click must never stop a new turn.
		if ok && len(latest.Turns) > 0 {
			last := latest.Turns[len(latest.Turns)-1]
			if last.ID == input.TurnID && last.Status != chatmodel.StatusRunning {
				apiJSON(w, 200, transportWindow(r, a.snapshotForViewer(latest, user)))
				return
			}
			// The process may have disappeared while the server was still alive
			// (for example after a provider crash). Reconcile the persisted
			// running turn instead of leaving the chat permanently busy.
			if last.ID == input.TurnID && last.Status == chatmodel.StatusRunning {
				if chat.Backend == chatmodel.BackendDSH {
					apiError(w, 409, "DeepSeek Harness cancellation could not be confirmed")
					return
				}
				stopped, err := a.stopTurn(chat, input.TurnID, user)
				if err != nil {
					apiError(w, 500, "Could not stop this turn")
					return
				}
				apiJSON(w, 200, transportWindow(r, stopped))
				return
			}
		}
		apiError(w, 409, "This turn is no longer running")
		return
	}
	if err := a.store.recordWorkMandateTurnCause(chat.ID, input.TurnID, "user_stop"); err != nil {
		apiError(w, 500, "Could not record this stop request")
		return
	}
	if chat.Backend == chatmodel.BackendDSH {
		// Native cancel is only a request. The runner confirms the terminal state;
		// keep admission reserved until it does, including an unconfirmed failure.
		if _, err := a.store.recordTurnAction(chat.ID, input.TurnID, user, "stop", "", ""); err != nil {
			apiError(w, 500, "Could not record this stop request")
			return
		}
		control.cancel()
		if stopper, ok := a.runner.(interface{ Stop(string) }); ok {
			stopper.Stop(chat.ID)
		}
		latest, _ := a.store.Get(chat.ID)
		apiJSON(w, http.StatusAccepted, transportWindow(r, a.snapshotForViewer(latest, user)))
		return
	}
	// Persist the stopped state immediately. Waiting for control.done here
	// made the stop request depend on provider process reaping and could leave
	// both the button and the chat spinner stuck indefinitely.
	latest, err := a.stopTurn(chat, input.TurnID, user)
	if err != nil {
		apiError(w, 500, "Could not stop this turn")
		return
	}
	control.cancel()
	// CLIRunner keeps one process per chat. Cancel it explicitly so a
	// follow-up turn can reserve the chat while the old process is being
	// reaped in the background.
	if stopper, ok := a.runner.(interface{ Stop(string) }); ok {
		stopper.Stop(chat.ID)
	}
	apiJSON(w, http.StatusOK, transportWindow(r, latest))
}
