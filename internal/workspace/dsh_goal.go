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

func clientDSHGoalWork(r *http.Request) bool {
	return clientCapability(r, "dsh-goal-work-v1", "dsh_goal_work")
}

func clientDSHPlanWork(r *http.Request) bool {
	return clientCapability(r, "dsh-plan-work-v1", "dsh_plan_work")
}

// Negotiate the native DSH slash catalog per client capability. Legacy
// dsh-goal-v1 clients only validate argumentPolicy="goal_control" and
// short-control hints, and clients without dsh-plan-work-v1 only validate
// argumentPolicy="optional_off" for /plan, so downgrade accordingly.
func dshCatalogForClient(r *http.Request, commands []chatmodel.SlashCommand) []chatmodel.SlashCommand {
	filtered := make([]chatmodel.SlashCommand, 0, len(commands))
	for _, command := range commands {
		if command.ExecutionMode == "" {
			if command.ArgumentPolicy == "plan" && !clientDSHPlanWork(r) {
				command.ArgumentPolicy = "optional_off"
				command.ArgumentHint = "[off]"
			}
			filtered = append(filtered, command)
			continue
		}
		if command.ExecutionMode != "operation" {
			continue
		}
		switch command.ArgumentPolicy {
		case "none":
			if clientDSHCompact(r) {
				filtered = append(filtered, command)
			}
		case "goal_control":
			if clientDSHGoal(r) {
				filtered = append(filtered, command)
			}
		case "goal":
			if !clientDSHGoal(r) {
				continue
			}
			if !clientDSHGoalWork(r) {
				command.ArgumentPolicy = "goal_control"
				command.ArgumentHint = "[clear|pause]"
			}
			filtered = append(filtered, command)
		}
	}
	return filtered
}

// Compact-aware legacy clients interpret every typed operation as compaction.
// Hide only the newly negotiated goal state; existing short controls and
// compact keep their original wire shape. Admission still owns the chat slot.
func dshCommandsForClient(r *http.Request, chat chatmodel.Session) chatmodel.Session {
	if chat.Backend == chatmodel.BackendDSH && !clientDSHLibrary(r) {
		chat.AgentState = dshAgentStateForClient(r, chat.AgentState)
	}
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
