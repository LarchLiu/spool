package agent

import (
	"context"
	"fmt"

	chatmodel "spool/internal/model"
)

type ForkedSession struct {
	ID, Path string
	// Claude forks remap message UUIDs, including user input identities.
	InputIDs map[string]string
}

// ForkNativeSession preserves provider-owned records without starting inference.
func (r *CLIRunner) ForkNativeSession(ctx context.Context, request AgentRequest) (ForkedSession, error) {
	if !request.Backend.Native() || !chatmodel.ValidID(request.NativeSessionID) {
		return ForkedSession{}, fmt.Errorf("native session forking is unavailable")
	}
	directory, err := WorkingDirectory(request.WorkingDirectory)
	if err != nil {
		return ForkedSession{}, err
	}
	request.WorkingDirectory, request.ChatID = directory, chatmodel.NewID()
	chat, err := r.reserve(request)
	if err != nil {
		return ForkedSession{}, err
	}
	defer r.release(request.ChatID, chat, false)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	closed := context.AfterFunc(chat.ctx, cancel)
	defer closed()
	stop := context.AfterFunc(ctx, chat.cancel)
	defer stop()
	if request.Backend == chatmodel.BackendClaude {
		return forkClaudeSession(ctx, request)
	}
	if err := r.startReservedProcess(ctx, chat, request); err != nil {
		return ForkedSession{}, err
	}
	p := chat.process
	if err := p.initializeCodex(ctx); err != nil {
		return ForkedSession{}, err
	}
	params := map[string]any{"threadId": request.NativeSessionID, "excludeTurns": true, "deferGoalContinuation": true}
	if request.Model != "" {
		params["model"] = request.Model
	}
	if request.ForkThroughTurn != "" {
		params["lastTurnId"] = request.ForkThroughTurn
	}
	response, err := p.codexRPC(ctx, "thread/fork", params)
	if err != nil {
		return ForkedSession{}, err
	}
	id := nestedString(response, "thread", "id")
	if !chatmodel.ValidID(id) || id == request.NativeSessionID {
		return ForkedSession{}, fmt.Errorf("Codex returned an invalid fork ID")
	}
	return ForkedSession{ID: id}, nil
}
