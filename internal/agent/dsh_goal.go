package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	chatmodel "spool/internal/model"
)

// Used when short control endpoints or legacy goal_control clients receive a
// long-running goal subcommand.
const DSHGoalControlOnly = "DSH goal currently supports viewing, clear, and pause. Creating, editing, or resuming model work is unavailable."
const DSHGoalEditRequiresObjective = "Goal editing requires a replacement objective."
const DSHGoalControlUseEndpoint = "Use the native DSH command endpoint for goal controls"

type dshGoalCommand struct {
	action    string // show, clear, pause, create, edit, resume
	objective string
}

// ValidateDSHGoalControl only checks the admitted short-control grammar.
// The actual runner must still resolve the current native name and verify the producer.
func ValidateDSHGoalControl(command string) error {
	trimmed := strings.TrimSpace(command)
	input := chatmodel.ParseSlashCommand(trimmed)
	if input == nil || len(trimmed) > 8192 || !utf8.ValidString(trimmed) || strings.ContainsRune(trimmed, '\x00') {
		return fmt.Errorf("%w: invalid DSH native command", ErrDSHCommandRejected)
	}
	_, err := dshGoalAction(trimmed[len(input.Name)+1:])
	return err
}

// ValidateDSHGoalWork checks whether a slash command uses the long-running
// native /goal grammar (create, edit <objective>, or resume).
func ValidateDSHGoalWork(command string) error {
	trimmed := strings.TrimSpace(command)
	input := chatmodel.ParseSlashCommand(trimmed)
	if input == nil || len(trimmed) > 8192 || !utf8.ValidString(trimmed) || strings.ContainsRune(trimmed, '\x00') {
		return fmt.Errorf("%w: invalid DSH native command", ErrDSHCommandRejected)
	}
	_, err := dshGoalWorkAction(trimmed[len(input.Name)+1:])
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

type dshGoalSnapshot struct {
	ID            string `json:"id"`
	Revision      int64  `json:"revision"`
	Objective     string `json:"objective"`
	Phase         string `json:"phase"`
	MaxGoalRounds int64  `json:"maxGoalRounds"`
	BlockedReason *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"blockedReason,omitempty"`
}

type dshGoalChangeEvent struct {
	Kind          string           `json:"kind"`
	Version       int64            `json:"version"`
	Operation     string           `json:"operation"`
	Goal          *dshGoalSnapshot `json:"goal,omitempty"`
	RoundsStarted *int64           `json:"roundsStarted,omitempty"`
	CreatedAt     *int64           `json:"createdAt,omitempty"`
	UpdatedAt     *int64           `json:"updatedAt,omitempty"`
}

func parseDSHGoalInput(raw string) (dshGoalCommand, error) {
	if raw == "" {
		return dshGoalCommand{action: "show"}, nil
	}
	first := raw[0]
	if first != ' ' && first != '\t' && first != '\n' && first != '\r' {
		return dshGoalCommand{}, fmt.Errorf("%w: DSH goal requires a native command separator", ErrDSHCommandRejected)
	}
	value := strings.TrimSpace(raw)
	if value == "" {
		if first != ' ' && first != '\t' || strings.ContainsAny(raw, "\r\n") {
			return dshGoalCommand{}, fmt.Errorf("%w: DSH goal requires a native command separator", ErrDSHCommandRejected)
		}
		return dshGoalCommand{action: "show"}, nil
	}
	lower := strings.ToLower(value)
	switch lower {
	case "clear", "pause", "resume":
		if first != ' ' && first != '\t' || strings.ContainsAny(raw, "\r\n") {
			return dshGoalCommand{}, fmt.Errorf("%w: DSH goal requires a native command separator", ErrDSHCommandRejected)
		}
		return dshGoalCommand{action: lower}, nil
	case "edit":
		return dshGoalCommand{}, fmt.Errorf("%w: %s", ErrDSHCommandRejected, DSHGoalEditRequiresObjective)
	}
	if len(value) > 4 && strings.EqualFold(value[:4], "edit") {
		r, _ := utf8.DecodeRuneInString(value[4:])
		if unicode.IsSpace(r) {
			objective := strings.TrimSpace(value[4:])
			if objective == "" {
				return dshGoalCommand{}, fmt.Errorf("%w: %s", ErrDSHCommandRejected, DSHGoalEditRequiresObjective)
			}
			return dshGoalCommand{action: "edit", objective: objective}, nil
		}
	}
	return dshGoalCommand{action: "create", objective: value}, nil
}

func dshGoalAction(raw string) (string, error) {
	if raw != "" && (raw[0] != ' ' && raw[0] != '\t' || strings.ContainsAny(raw, "\r\n")) {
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

func dshGoalWorkAction(raw string) (dshGoalCommand, error) {
	cmd, err := parseDSHGoalInput(raw)
	if err != nil {
		return dshGoalCommand{}, err
	}
	switch cmd.action {
	case "create", "edit", "resume":
		return cmd, nil
	case "show", "clear", "pause":
		return dshGoalCommand{}, fmt.Errorf("%w: %s", ErrDSHCommandRejected, DSHGoalControlUseEndpoint)
	default:
		return dshGoalCommand{}, fmt.Errorf("%w: invalid DSH goal command", ErrDSHCommandRejected)
	}
}

func parseDSHGoalChange(raw json.RawMessage) (*dshGoalChangeEvent, error) {
	var change dshGoalChangeEvent
	if json.Unmarshal(raw, &change) != nil || change.Kind != "goal/change" || change.Version != 1 {
		return nil, errors.New("DSH goal change event is invalid")
	}
	switch change.Operation {
	case "clear":
		return &change, nil
	case "create", "edit", "pause", "resume", "complete", "block":
		g := change.Goal
		if g == nil || !validDSHID(g.ID) || g.Revision < 1 || g.Revision > dshMaxSafeInteger || strings.TrimSpace(g.Objective) == "" || g.MaxGoalRounds < 1 || g.MaxGoalRounds > dshMaxSafeInteger || change.RoundsStarted == nil || *change.RoundsStarted < 0 || *change.RoundsStarted > g.MaxGoalRounds || change.CreatedAt == nil || change.UpdatedAt == nil || *change.CreatedAt < 0 || *change.UpdatedAt < *change.CreatedAt || *change.UpdatedAt > dshMaxSafeInteger {
			return nil, errors.New("DSH goal change snapshot is invalid")
		}
		switch g.Phase {
		case "active", "paused", "blocked", "complete":
		default:
			return nil, errors.New("DSH goal change phase is invalid")
		}
		if (g.Phase == "blocked") != (g.BlockedReason != nil) || g.BlockedReason != nil && (g.BlockedReason.Code == "" || strings.TrimSpace(g.BlockedReason.Message) == "") {
			return nil, errors.New("DSH goal change blocker is invalid")
		}
		return &change, nil
	default:
		return nil, errors.New("DSH goal change operation is invalid")
	}
}

// Confirm goal work from the durable goal/change committed strictly between
// command/run and command/done. This remains exact even if goal-round-driver
// immediately advances or completes the goal before commands/execute returns.
func dshConfirmGoalWork(records []dshRecord, runSeq, doneSeq int64, cmd dshGoalCommand, before *dshGoalView, result dshNativeCommandResult) (*dshGoalChangeEvent, bool, error) {
	var changes []*dshGoalChangeEvent
	for _, record := range records {
		if record.Event.Seq <= runSeq || record.Event.Seq >= doneSeq {
			continue
		}
		if record.Event.Type != "goal/change" {
			continue
		}
		change, err := parseDSHGoalChange(record.Event.Data)
		if err != nil {
			return nil, false, err
		}
		changes = append(changes, change)
	}
	if result.Kind == "error" {
		if len(changes) != 0 {
			return nil, false, errors.New("DSH goal command error still mutated goal state")
		}
		return nil, false, nil
	}
	if len(changes) != 1 || changes[0].Goal == nil {
		return nil, false, errors.New("DSH goal command change is unconfirmed; command was not retried")
	}
	change := changes[0]
	g := change.Goal
	switch cmd.action {
	case "create":
		if change.Operation != "create" || g.Revision != 1 || g.Phase != "active" || g.Objective != cmd.objective || before != nil && g.ID == before.ID {
			return nil, false, errors.New("DSH goal create state is unconfirmed; command was not retried")
		}
		return change, true, nil
	case "resume":
		if before == nil || change.Operation != "resume" || g.ID != before.ID || g.Revision != before.Revision+1 || g.Phase != "active" {
			return nil, false, errors.New("DSH goal resume state is unconfirmed; command was not retried")
		}
		return change, true, nil
	case "edit":
		if before == nil {
			return nil, false, errors.New("DSH goal edit state is unconfirmed; command was not retried")
		}
		if before.Phase == "complete" {
			if change.Operation != "create" || g.Revision != 1 || g.Phase != "active" || g.Objective != cmd.objective || g.ID == before.ID {
				return nil, false, errors.New("DSH goal replacement state is unconfirmed; command was not retried")
			}
			return change, true, nil
		}
		if change.Operation != "edit" || g.ID != before.ID || g.Revision != before.Revision+1 || g.Phase != before.Phase || g.Objective != cmd.objective {
			return nil, false, errors.New("DSH goal edit state is unconfirmed; command was not retried")
		}
		willArm := before.Phase == "active" && before.Activation == "armed"
		return change, willArm, nil
	default:
		return nil, false, errors.New("DSH goal command is unsupported")
	}
}

func dshPauseGoal(ctx context.Context, c *dshClient, sessionID, goalID string) error {
	goal, err := dshReadGoal(ctx, c, sessionID)
	if err != nil {
		return err
	}
	if goal == nil || goal.ID != goalID || goal.Phase != "active" {
		return nil
	}
	var paused dshGoalView
	return c.call(ctx, "goals/pause", map[string]any{
		"agentId": sessionID,
		"ref":     map[string]any{"id": goal.ID, "revision": goal.Revision},
	}, &paused)
}

func dshGoalTerminalNotice(goal *dshGoalView, nativeSessionID string) string {
	if goal == nil {
		return "Goal cleared."
	}
	switch goal.Phase {
	case "complete":
		return "Goal completed."
	case "paused":
		return "Goal paused."
	case "blocked":
		if goal.BlockedReason != nil {
			code := strings.TrimSpace(goal.BlockedReason.Code)
			msg := strings.TrimSpace(goal.BlockedReason.Message)
			if nativeSessionID != "" && strings.Contains(code, nativeSessionID) {
				code = ""
			}
			if nativeSessionID != "" && strings.Contains(msg, nativeSessionID) {
				msg = ""
			}
			detail := ""
			switch {
			case code != "" && msg != "" && msg != "Goal is blocked.":
				detail = fmt.Sprintf("%s: %s", code, msg)
			case code != "":
				detail = code
			case msg != "" && msg != "Goal is blocked.":
				detail = msg
			}
			if detail != "" {
				return "Goal is blocked.\n" + detail
			}
		}
		return "Goal is blocked."
	case "active":
		if goal.Activation == "disarmed" {
			return "Goal stopped automatically. Use /goal resume to continue."
		}
	}
	return ""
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
