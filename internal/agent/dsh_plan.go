package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	chatmodel "spool/internal/model"
)

const (
	DSHPlanControlUseEndpoint     = "Use the native DSH command endpoint for plan mode controls"
	DSHPlanOffNoAttachments       = "Attachments cannot accompany /plan off."
	DSHPlanAttachmentsUnsupported = "Agent commands do not accept attachments"
)

type dshPlanCommand struct {
	action  string // control, work
	message string
}

type dshLivePlanWork struct {
	line string
	name string
	spec dshCommandSpec
	cmd  dshPlanCommand
}

func parseDSHPlanInput(raw string, hasAttachments bool) (dshPlanCommand, error) {
	if raw == "" {
		if hasAttachments {
			return dshPlanCommand{action: "work"}, nil
		}
		return dshPlanCommand{action: "control"}, nil
	}
	first := raw[0]
	if first != ' ' && first != '\t' && first != '\n' && first != '\r' {
		return dshPlanCommand{}, fmt.Errorf("%w: DSH plan mode requires a native command separator", ErrDSHCommandRejected)
	}
	message := strings.TrimSpace(raw)
	if message == "off" {
		if hasAttachments {
			return dshPlanCommand{}, fmt.Errorf("%w: %s", ErrDSHCommandRejected, DSHPlanOffNoAttachments)
		}
		if (first != ' ' && first != '\t') || strings.Trim(raw, " \t") != "off" {
			return dshPlanCommand{}, fmt.Errorf("%w: DSH plan mode requires a native command separator", ErrDSHCommandRejected)
		}
		return dshPlanCommand{action: "control"}, nil
	}
	if message == "" {
		if !hasAttachments {
			if (first != ' ' && first != '\t') || strings.Trim(raw, " \t") != "" {
				return dshPlanCommand{}, fmt.Errorf("%w: DSH plan mode requires a native command separator", ErrDSHCommandRejected)
			}
			return dshPlanCommand{action: "control"}, nil
		}
		return dshPlanCommand{action: "work"}, nil
	}
	return dshPlanCommand{action: "work", message: message}, nil
}

func dshPlanWorkAction(raw string, hasAttachments bool) (dshPlanCommand, error) {
	cmd, err := parseDSHPlanInput(raw, hasAttachments)
	if err != nil {
		return dshPlanCommand{}, err
	}
	if cmd.action != "work" {
		return dshPlanCommand{}, fmt.Errorf("%w: %s", ErrDSHCommandRejected, DSHPlanControlUseEndpoint)
	}
	return cmd, nil
}

func dshPlanWorkLine(line string, hasAttachments bool, descriptors []dshCommandDescriptor, skills []dshSkillDescriptor) (string, string, dshCommandSpec, dshPlanCommand, error) {
	trimmed := strings.TrimSpace(line)
	input := chatmodel.ParseSlashCommand(trimmed)
	if input == nil || len(trimmed) > chatmodel.MaxMessageBytes || !utf8.ValidString(trimmed) || strings.ContainsRune(trimmed, '\x00') {
		return "", "", dshCommandSpec{}, dshPlanCommand{}, fmt.Errorf("%w: invalid DSH native command", ErrDSHCommandRejected)
	}
	descriptor, err := dshResolveCommand(descriptors, input.Name)
	if err != nil {
		return "", "", dshCommandSpec{}, dshPlanCommand{}, fmt.Errorf("%w: %v", ErrDSHCommandRejected, err)
	}
	if descriptor == nil || descriptor.DefinitionID != dshPlanDefinition {
		return "", "", dshCommandSpec{}, dshPlanCommand{}, fmt.Errorf("%w: DSH command producer is unsupported or no longer available", ErrDSHCommandRejected)
	}
	spec, ok := dshCommandSpecFor(descriptor.DefinitionID)
	if !ok {
		return "", "", dshCommandSpec{}, dshPlanCommand{}, fmt.Errorf("%w: DSH command producer is unsupported or no longer available", ErrDSHCommandRejected)
	}
	for _, skill := range skills {
		if skill.Name == input.Name || skill.Name == descriptor.Name {
			return "", "", dshCommandSpec{}, dshPlanCommand{}, fmt.Errorf("%w: DSH command and native Skill names are ambiguous", ErrDSHCommandRejected)
		}
	}
	if !dshNativeCommandName.MatchString(descriptor.Name) {
		return "", "", dshCommandSpec{}, dshPlanCommand{}, fmt.Errorf("%w: DSH command has an unsupported native name", ErrDSHCommandRejected)
	}
	rawInput := trimmed[len(input.Name)+1:]
	cmd, err := dshPlanWorkAction(rawInput, hasAttachments)
	if err != nil {
		return "", "", dshCommandSpec{}, dshPlanCommand{}, err
	}
	if hasAttachments && !descriptor.acceptsAttachments() {
		return "", "", dshCommandSpec{}, dshPlanCommand{}, fmt.Errorf("%w: %s", ErrDSHCommandRejected, DSHPlanAttachmentsUnsupported)
	}
	return "/" + descriptor.Name + rawInput, descriptor.Name, spec, cmd, nil
}

// Confirm the user message durably enqueued by @deepseek-ai/dsh-plan-mode
// strictly between command/run and command/done.
func dshConfirmPlanWork(records []dshRecord, runSeq, doneSeq int64, result dshNativeCommandResult) (string, error) {
	planMutated := false
	planActive := false
	var userMsgIDs []string
	for _, record := range records {
		if record.Event.Seq <= runSeq || record.Event.Seq >= doneSeq {
			continue
		}
		switch record.Event.Type {
		case "plan/mode":
			var data struct {
				Active *bool `json:"active"`
			}
			if json.Unmarshal(record.Event.Data, &data) != nil || data.Active == nil {
				return "", errors.New("DSH plan mode event is invalid")
			}
			planMutated = true
			planActive = *data.Active
		case "agent/inbox/spliced":
			var data struct {
				Target   string       `json:"target"`
				Inserted []dshMessage `json:"inserted"`
			}
			if json.Unmarshal(record.Event.Data, &data) != nil {
				return "", errors.New("DSH plan inbox splice is invalid")
			}
			if data.Target != "next-step" {
				continue
			}
			for _, msg := range data.Inserted {
				if msg.Source.Kind != "user" {
					continue
				}
				if msg.Source.RPCID != "" || !validDSHID(msg.ID) {
					return "", errors.New("DSH plan input identity is invalid")
				}
				userMsgIDs = append(userMsgIDs, msg.ID)
			}
		}
	}
	if result.Kind == "error" {
		if planMutated || len(userMsgIDs) != 0 {
			return "", errors.New("DSH plan command error still mutated session state")
		}
		return "", nil
	}
	if planMutated && !planActive {
		return "", errors.New("DSH plan mode did not stay active")
	}
	if len(userMsgIDs) != 1 {
		return "", errors.New("DSH plan command input is unconfirmed; command was not retried")
	}
	return userMsgIDs[0], nil
}

// Recover the unique user inbox item created by an in-flight /plan command
// when cancellation happens before commands/execute returns.
func dshRecoverPlanRootID(records []dshRecord, startSeq int64, planName string) (string, bool) {
	if planName == "" {
		return "", false
	}
	var commandID string
	runSeq := int64(-1)
	doneSeq := int64(-1)
	for _, record := range records {
		if record.Event.Seq <= startSeq {
			continue
		}
		if record.Event.Type == "command/run" {
			var data struct {
				CommandID string `json:"commandId"`
				Name      string `json:"name"`
			}
			if json.Unmarshal(record.Event.Data, &data) != nil || data.Name != planName || !validDSHID(data.CommandID) {
				continue
			}
			if runSeq >= 0 {
				return "", false
			}
			commandID = data.CommandID
			runSeq = record.Event.Seq
		} else if record.Event.Type == "command/done" && commandID != "" && doneSeq < 0 {
			var data struct {
				CommandID string `json:"commandId"`
			}
			if json.Unmarshal(record.Event.Data, &data) == nil && data.CommandID == commandID {
				doneSeq = record.Event.Seq
			}
		}
	}
	if runSeq < 0 {
		return "", false
	}
	var userMsgIDs []string
	for _, record := range records {
		if record.Event.Seq <= runSeq || (doneSeq >= 0 && record.Event.Seq >= doneSeq) {
			continue
		}
		if record.Event.Type != "agent/inbox/spliced" {
			continue
		}
		var data struct {
			Target   string       `json:"target"`
			Inserted []dshMessage `json:"inserted"`
		}
		if json.Unmarshal(record.Event.Data, &data) != nil || data.Target != "next-step" {
			continue
		}
		for _, msg := range data.Inserted {
			if msg.Source.Kind == "user" && msg.Source.RPCID == "" && validDSHID(msg.ID) {
				userMsgIDs = append(userMsgIDs, msg.ID)
			}
		}
	}
	if len(userMsgIDs) != 1 {
		return "", false
	}
	return userMsgIDs[0], true
}
