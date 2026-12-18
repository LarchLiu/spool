package workspace

import (
	"context"
	"net/http"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type dshGoalRunner interface {
	DSHGoal(context.Context, agent.AgentRequest, string, func()) (agent.DSHCommandResult, error)
}

func clientDSHGoal(r *http.Request) bool {
	return clientCapability(r, "dsh-goal-v1", "dsh_goal")
}

// Compact-aware legacy clients interpret every typed operation as compaction.
// Hide only the newly negotiated goal state; existing short controls and
// compact keep their original wire shape. Admission still owns the chat slot.
func dshCommandsForClient(r *http.Request, chat chatmodel.Session) chatmodel.Session {
	if clientDSHGoal(r) {
		return chat
	}
	if chat.CommandOperation != nil && chat.CommandOperation.Kind == "goal" {
		chat.CommandOperation = nil
	}
	if len(chat.CommandResults) == 0 {
		return chat
	}
	results := make([]chatmodel.CommandResult, 0, len(chat.CommandResults))
	for _, result := range chat.CommandResults {
		if result.Kind != "goal" {
			results = append(results, result)
		}
	}
	chat.CommandResults = results
	return chat
}
