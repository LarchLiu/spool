package workspace

import (
	"context"
	"database/sql"
	"errors"
	"os"

	chatmodel "spool/internal/model"
)

type workMandatePreparationKey struct{}

// turnMu owns both fields and transfer. A preparation is real running work, not a
// lease which can disappear before its native/remote cleanup actually returns.
type workMandatePreparation struct {
	app         *App
	authority   workMandateAuthority
	ctx         context.Context
	cancel      context.CancelFunc
	transferred bool
	released    bool
}

func (a *App) beginWorkMandatePreparation(ctx context.Context, authority workMandateAuthority) (context.Context, *workMandatePreparation, error) {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	if a.closing {
		return nil, nil, errors.New("agent service is stopping")
	}
	if a.updating {
		return nil, nil, ErrUpdateInProgress
	}
	if !validWorkMandateAuthority(authority) {
		return nil, nil, os.ErrPermission
	}
	if a.workMandatePreparations == nil {
		a.workMandatePreparations = make(map[*workMandatePreparation]struct{})
	}
	for p := range a.workMandatePreparations {
		if p.authority.OriginChat == authority.OriginChat {
			return nil, nil, errTurnChanged
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	p := &workMandatePreparation{app: a, authority: authority, cancel: cancel}
	ctx = context.WithValue(ctx, workMandatePreparationKey{}, p)
	ctx = context.WithValue(ctx, workMandateSourceKey{}, workMandateSource{authority, ""})
	p.ctx = ctx
	a.workMandatePreparations[p] = struct{}{}
	if a.workMandates != nil {
		if a.workMandates.preparing == nil {
			a.workMandates.preparing = make(map[string]*workMandatePreparation)
		}
		a.workMandates.preparing[authority.AttemptID] = p
	}
	a.runningTurns++
	a.turns.Add(1)
	return ctx, p, nil
}

func (p *workMandatePreparation) release() {
	p.app.turnMu.Lock()
	defer p.app.turnMu.Unlock()
	if p.released || p.transferred {
		return
	}
	p.released = true
	p.cancel()
	delete(p.app.workMandatePreparations, p)
	if p.app.workMandates != nil {
		delete(p.app.workMandates.preparing, p.authority.AttemptID)
	}
	p.app.finishWorkLocked()
	p.app.turns.Done()
}

func (a *App) cancelWorkMandateControls(id string) {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	for p := range a.workMandatePreparations {
		if p.authority.MandateID == id {
			p.cancel()
		}
	}
	for _, control := range a.activeTurns {
		if control.mandate != nil && control.mandate.MandateID == id {
			control.cancel()
		}
	}
	for _, retiring := range a.retiringTurns {
		for control := range retiring {
			if control.mandate != nil && control.mandate.MandateID == id {
				control.cancel()
			}
		}
	}
}

// Host cancellation includes preflight; it never cancels a healthy unrelated turn.
func (a *App) cancelWorkMandatePreparation(authority workMandateAuthority) {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	for p := range a.workMandatePreparations {
		if p.authority.MandateID == authority.MandateID && p.authority.Version == authority.Version {
			p.cancel()
		}
	}
}

func (a *App) startWorkMandateTurn(ctx context.Context, authority workMandateAuthority, prompt string, commit func(*sql.Tx, chatmodel.Turn) error) (chatmodel.Turn, error) {
	var admitted chatmodel.Turn
	if commit == nil || chatmodel.ParseSlashCommand(prompt) != nil || !validWorkMandateAuthority(authority) {
		return admitted, os.ErrPermission
	}
	p, _ := ctx.Value(workMandatePreparationKey{}).(*workMandatePreparation)
	if p == nil || p.app != a || p.authority != authority {
		return admitted, errors.New("Work mandate preparation is required before admission")
	}
	if _, err := a.withWorkMandateOperation(ctx, authority, func(*sql.Tx, agentMCPGrant) (any, error) { return nil, nil }); err != nil {
		return admitted, err
	}
	chat, ok := a.store.getSession(authority.OriginChat)
	if !ok || !delegationParent(chat) || chat.LocalSession || chat.ProjectID == "" || chat.ProjectPlugin != "" {
		return admitted, os.ErrPermission
	}
	if !a.enabled(chat.Backend) {
		return admitted, errors.New("Selected agent is unavailable")
	}
	if chat.Backend == chatmodel.BackendAntigravity {
		var bound bool
		if err := a.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM antigravity_native_bindings WHERE chat_id=?)`, chat.ID).Scan(&bound); err != nil {
			return admitted, err
		}
		if bound {
			return admitted, errors.New("This bound native source cannot start a fresh recovery session; hand back to the user")
		}
	}
	if chat.Backend == chatmodel.BackendDSH {
		source := a.store.dshSourceEnvironment()
		if err := checkWorkRecoveryDSHSource(ctx, a.store.db, chat.ID, source); err != nil {
			return admitted, err
		}
		ctx = context.WithValue(ctx, workRecoveryDSHSourceKey{}, source)
	}
	options := chatmodel.CodexOptions{Model: chat.Model, ReasoningEffort: chat.ReasoningEffort}
	if err := a.validateSelection(ctx, chat, options); err != nil {
		return admitted, err
	}
	if err := chatmodel.ValidatePermissionMode(chat.Backend, chat.PermissionMode); err != nil {
		return admitted, err
	}
	if !chat.Backend.HasAgentConfig() && chat.PermissionMode != "" {
		catalog, err := a.permissionCatalog(ctx, chat)
		if err != nil {
			return admitted, err
		}
		if err = catalog.Validate(chat.PermissionMode); err != nil {
			return admitted, err
		}
	}
	input := messageInput{Message: prompt, userID: authority.UserID, workMandate: &authority, freshNativeSession: true, freshNativeSource: &chat}
	fresh := chat
	fresh.NativeSessionID, fresh.NativeSessionPath = "", ""
	if err := a.validateAgentInput(fresh, input, options, ctx); err != nil {
		return admitted, err
	}
	input.checkTurnCommit = func(tx *sql.Tx, turn chatmodel.Turn) error {
		if err := a.checkWorkMandateSourceTx(ctx, tx, authority, "", true); err != nil {
			return err
		}
		if chat.Backend == chatmodel.BackendDSH {
			source, _ := ctx.Value(workRecoveryDSHSourceKey{}).(string)
			if err := checkWorkRecoveryDSHSource(ctx, tx, chat.ID, source); err != nil {
				return err
			}
		}
		if err := bindWorkMandateTurnSourceTx(ctx, tx, authority, turn); err != nil {
			return err
		}
		if err := commit(tx, turn); err != nil {
			return err
		}
		if err := a.checkWorkMandateSourceTx(ctx, tx, authority, turn.ID, false); err != nil {
			return err
		}
		admitted = turn
		return nil
	}
	ctx = context.WithValue(ctx, workMandateSourceKey{}, workMandateSource{authority, ""})
	if err := a.startTurnWithContext(ctx, chat, input, options, nil); err != nil {
		return chatmodel.Turn{}, err
	}
	return admitted, nil
}
