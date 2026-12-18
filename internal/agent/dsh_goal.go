package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

// rc.3 command-goal arms create/resume, and edit on complete creates a new
// goal. Those paths can drive model rounds and descendants after command/done.
// Keep them closed until that work has a verifiable ownership/stop contract.
const DSHGoalControlOnly = "DSH goal currently supports viewing, clear, and pause. Creating, editing, or resuming model work is unavailable."

// ValidateDSHGoalControl only checks the admitted grammar. The actual runner
// must still resolve the current native name and verify the producer.
func ValidateDSHGoalControl(command string) error {
	input := chatmodel.ParseSlashCommand(command)
	if input == nil {
		return ErrDSHCommandRejected
	}
	_, err := dshGoalAction(strings.TrimSpace(command)[len(input.Name)+1:])
	return err
}

type dshGoalView struct {
	ID            string `json:"id"`
	Revision      int64  `json:"revision"`
	Objective     string `json:"objective"`
	Phase         string `json:"phase"`
	Activation    string `json:"activation"`
	MaxGoalRounds int64  `json:"maxGoalRounds"`
	RoundsStarted *int64 `json:"roundsStarted"`
	CreatedAt     *int64 `json:"createdAt"`
	UpdatedAt     *int64 `json:"updatedAt"`
	BlockedReason *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"blockedReason,omitempty"`
}

func dshGoalAction(raw string) (string, error) {
	if raw != "" && raw[0] != ' ' && raw[0] != '\t' {
		return "", fmt.Errorf("%w: DSH goal requires a native command separator", ErrDSHCommandRejected)
	}
	value := strings.TrimSpace(raw)
	switch strings.ToLower(value) {
	case "":
		return "show", nil
	case "clear":
		return "clear", nil
	case "pause":
		return "pause", nil
	}
	return "", fmt.Errorf("%w: %s", ErrDSHCommandRejected, DSHGoalControlOnly)
}

func dshReadGoal(ctx context.Context, c *dshClient, id string) (*dshGoalView, error) {
	var raw json.RawMessage
	err := c.call(ctx, "goals/get", map[string]any{"agentId": id}, &raw)
	// The generated rc.3 return type is GoalView | undefined. JSON omits
	// value for undefined; this interpretation is specific to goals/get.
	if errors.Is(err, errDSHResponseValueMissing) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var goal dshGoalView
	if json.Unmarshal(raw, &goal) != nil || !validDSHID(goal.ID) || goal.Revision < 1 || goal.Revision > dshMaxSafeInteger || strings.TrimSpace(goal.Objective) == "" || goal.MaxGoalRounds < 1 || goal.MaxGoalRounds > dshMaxSafeInteger || goal.RoundsStarted == nil || *goal.RoundsStarted < 0 || *goal.RoundsStarted > goal.MaxGoalRounds || goal.CreatedAt == nil || goal.UpdatedAt == nil || *goal.CreatedAt < 0 || *goal.UpdatedAt < *goal.CreatedAt || *goal.UpdatedAt > dshMaxSafeInteger {
		return nil, errors.New("DSH goal state is unconfirmed")
	}
	if goal.Activation != "armed" && goal.Activation != "disarmed" {
		return nil, errors.New("DSH goal activation is unconfirmed")
	}
	switch goal.Phase {
	case "active", "paused", "blocked", "complete":
	default:
		return nil, errors.New("DSH goal phase is unconfirmed")
	}
	if (goal.Phase == "blocked") != (goal.BlockedReason != nil) || goal.BlockedReason != nil && (goal.BlockedReason.Code == "" || strings.TrimSpace(goal.BlockedReason.Message) == "") || goal.Phase != "active" && goal.Activation != "disarmed" {
		return nil, errors.New("DSH goal lifecycle is unconfirmed")
	}
	return &goal, nil
}

func dshConfirmGoalControl(ctx context.Context, c *dshClient, id, raw string, before *dshGoalView, result dshNativeCommandResult) error {
	after, err := dshReadGoal(ctx, c, id)
	if err != nil {
		return err
	}
	action, err := dshGoalAction(raw)
	if err != nil {
		return err
	}
	confirmed := false
	if result.Kind == "error" || action == "show" {
		confirmed = reflect.DeepEqual(before, after)
	} else if action == "clear" {
		confirmed = after == nil
	} else if before != nil && after != nil {
		expected := *before
		expected.Revision++
		expected.UpdatedAt = after.UpdatedAt
		if action == "pause" {
			expected.Phase, expected.Activation = "paused", "disarmed"
		}
		confirmed = *after.UpdatedAt >= *before.UpdatedAt && reflect.DeepEqual(&expected, after)
	}
	if !confirmed {
		return errors.New("DSH goal control state is unconfirmed; command was not retried")
	}
	// This proves the short control result, never completion of background
	// rounds or descendants. The admitted operations cannot arm a goal.
	return nil
}

func (r *DSHRunner) Goal(parent context.Context, q AgentRequest, command string, started func()) (DSHCommandResult, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	result, err := r.controlCommand(ctx, q, command, true, started)
	result.AgentState = r.Snapshot(q.ChatID)
	if result.Status == "" {
		result.Status = "failed"
		if ctx.Err() != nil {
			result.Status = "stopped"
		}
	}
	if result.HistoryStatus == "" {
		result.HistoryStatus = "unverified"
	}
	if result.Text == "" {
		result.Text = "Goal control failed."
		if errors.Is(err, ErrDSHCommandRejected) {
			result.Text = DSHGoalControlOnly
		} else if result.Status == "unknown" {
			result.Text = "Goal control outcome is unknown. Reload this chat before trying again."
		} else if result.Status == "stopped" {
			result.Text = "Goal control stopped before execution."
		}
	}
	return result, err
}

func (r *Runner) DSHGoal(ctx context.Context, q AgentRequest, command string, started func()) (DSHCommandResult, error) {
	if r.DSH == nil {
		return DSHCommandResult{}, errors.New("DSH adapter is unavailable")
	}
	ctx, release, err := r.admit(ctx, q)
	if err != nil {
		return DSHCommandResult{}, err
	}
	defer release()
	return r.DSH.Goal(ctx, q, command, started)
}
