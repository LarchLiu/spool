package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	chatmodel "spool/internal/model"
)

const (
	dshPlanDefinition       = "@deepseek-ai/dsh-plan-mode"
	dshPermissionDefinition = "@deepseek-ai/dsh-permission-presets"
	dshFeedbackDefinition   = "@deepseek-ai/dsh-command-feedback"
	dshCompactDefinition    = "@deepseek-ai/dsh-command-compact"
	dshGoalDefinition       = "@deepseek-ai/dsh-command-goal"
	dshArgPolicyGoal        = "goal"
	dshArgPolicyGoalControl = "goal_control"
	dshArgPolicyNone        = "none"
	dshCommandCacheLimit    = 128

	dshArgPolicyOptionalOff   = "optional_off"
	dshArgPolicyPlan          = "plan"
	dshArgPolicyOptionalToken = "optional_token"
	dshArgPolicyRequiredText  = "required_text"
)

var dshSkillName = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
var dshNativeCommandName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// DSHCommandResult 是已由真实原生日志确认的控制结果，不创建模型回合。
type DSHCommandResult struct {
	Status                string
	HistoryStatus         string
	Text                  string
	CommandID             string
	AgentState            *chatmodel.AgentState
	PermissionUpdated     bool
	PermissionValue       string
	PermissionPersistable bool
}

type dshCommandSpec struct {
	definitionID   string
	displayName    string
	argumentHint   string
	argumentPolicy string
	aliases        []string
	recordInput    bool
	refreshState   bool
	executionMode  string
}

var dshVerifiedCommands = []dshCommandSpec{
	{
		definitionID:   dshGoalDefinition,
		displayName:    "Goal",
		argumentHint:   "[<objective>|clear|edit <objective>|pause|resume]",
		argumentPolicy: dshArgPolicyGoal,
		executionMode:  "operation",
		recordInput:    true,
	},
	{
		definitionID:   dshCompactDefinition,
		displayName:    "Compact context",
		argumentPolicy: dshArgPolicyNone,
		executionMode:  "operation",
		recordInput:    true,
	},
	{
		definitionID:   dshPlanDefinition,
		argumentHint:   "[off|<message>]",
		argumentPolicy: dshArgPolicyPlan,
		aliases:        []string{"plan", "计划"},
		recordInput:    true,
	},
	{
		definitionID:   dshPermissionDefinition,
		displayName:    "Permission preset",
		argumentHint:   "[preset]",
		argumentPolicy: dshArgPolicyOptionalToken,
		recordInput:    true,
		refreshState:   true,
	},
	{
		definitionID:   dshFeedbackDefinition,
		displayName:    "Feedback",
		argumentHint:   "<text>",
		argumentPolicy: dshArgPolicyRequiredText,
		recordInput:    false,
	},
}

func dshCommandSpecFor(definitionID string) (dshCommandSpec, bool) {
	for _, spec := range dshVerifiedCommands {
		if spec.definitionID == definitionID {
			return spec, true
		}
	}
	return dshCommandSpec{}, false
}

type dshCommandDescriptor struct {
	DefinitionID string `json:"definitionId,omitempty"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Input        *struct {
		Hint        string          `json:"hint"`
		Attachments json.RawMessage `json:"attachments,omitempty"`
	} `json:"input,omitempty"`
}

func (d dshCommandDescriptor) acceptsAttachments() bool {
	if d.Input == nil || len(d.Input.Attachments) == 0 {
		return false
	}
	var allowed bool
	return json.Unmarshal(d.Input.Attachments, &allowed) == nil && allowed
}

type dshSkillDescriptor struct {
	Name           string `json:"name"`
	Description    string `json:"description"`
	WhenToUse      string `json:"whenToUse,omitempty"`
	ModelInvocable *bool  `json:"modelInvocable"`
}

type dshCommandScope struct {
	chat, native, home, cwd, generation string
	host                                *dshHost
	client                              *dshClient
}

type dshCommandCache struct {
	scope       dshCommandScope
	descriptors []dshCommandDescriptor
	used        uint64
}

func (r *DSHRunner) commandScope(q AgentRequest, h *dshHost) (dshCommandScope, error) {
	cwd, err := WorkingDirectory(q.WorkingDirectory)
	if err != nil {
		return dshCommandScope{}, err
	}
	return dshCommandScope{chat: q.ChatID, native: q.NativeSessionID, cwd: cwd, home: h.home, generation: h.clientID, host: h, client: h.client}, nil
}

func (r *DSHRunner) forgetCommands(id string) {
	r.mu.Lock()
	delete(r.commandCatalog, id)
	r.mu.Unlock()
}

func (r *DSHRunner) forgetCommandsIfScope(scope dshCommandScope) {
	r.mu.Lock()
	if entry, ok := r.commandCatalog[scope.chat]; ok && entry.scope == scope {
		delete(r.commandCatalog, scope.chat)
	}
	r.mu.Unlock()
}

func (r *DSHRunner) commandBindingValidLocked(chatID, nativeID string) bool {
	chat := r.chats[chatID]
	if chat != nil && chat.session != "" && chat.session != nativeID {
		return false
	}
	if owner := r.sessions[nativeID]; owner != "" && owner != chatID {
		return false
	}
	return true
}

func (r *DSHRunner) cachedCommands(scope dshCommandScope) []dshCommandDescriptor {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.commandBindingValidLocked(scope.chat, scope.native) ||
		r.closed || scope.host == nil || r.host != scope.host || scope.host.client != scope.client ||
		scope.client == nil || scope.client.ctx.Err() != nil {
		if entry, ok := r.commandCatalog[scope.chat]; ok && entry.scope == scope {
			delete(r.commandCatalog, scope.chat)
		}
		return nil
	}
	entry, ok := r.commandCatalog[scope.chat]
	if !ok || entry.scope != scope {
		delete(r.commandCatalog, scope.chat)
		return nil
	}
	r.commandClock++
	entry.used = r.commandClock
	r.commandCatalog[scope.chat] = entry
	return append([]dshCommandDescriptor{}, entry.descriptors...)
}

// 缓存仅用于展示；每次实际执行都重新读取生效目录。
func (r *DSHRunner) refreshCommands(ctx context.Context, q AgentRequest, h *dshHost) (descriptors []dshCommandDescriptor, err error) {
	defer func() {
		if err != nil {
			r.forgetCommands(q.ChatID)
		}
	}()
	check := r.metadataHostCheck(h)
	if err = q.checkBeforeTranscript(ctx); err != nil {
		return nil, err
	}
	if err = check(ctx); err != nil {
		return nil, err
	}
	if err = h.client.call(ctx, "commands/list", map[string]any{"agentId": q.NativeSessionID}, &descriptors); err != nil {
		return nil, dshCommandReadFailure(err)
	}
	if descriptors == nil || len(descriptors) > 1024 {
		return nil, &dshCommandReadError{kind: ErrDSHCommandCatalogInvalid, cause: errors.New("DSH command directory is unavailable")}
	}
	seen := map[string]bool{}
	for _, descriptor := range descriptors {
		if !dshCommandToken(descriptor.Name) || seen[descriptor.Name] || len(descriptor.Description) > 65536 {
			return nil, &dshCommandReadError{kind: ErrDSHCommandCatalogInvalid, cause: errors.New("DSH command directory has invalid or conflicting names")}
		}
		seen[descriptor.Name] = true
	}
	if err = q.checkBeforeTranscript(ctx); err != nil {
		return nil, err
	}
	if err = check(ctx); err != nil {
		return nil, err
	}
	scope, err := r.commandScope(q, h)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.commandCatalog == nil {
		r.commandCatalog = map[string]dshCommandCache{}
	}
	if _, exists := r.commandCatalog[q.ChatID]; !exists && len(r.commandCatalog) >= dshCommandCacheLimit {
		oldest, used := "", ^uint64(0)
		for id, entry := range r.commandCatalog {
			if entry.used < used {
				oldest, used = id, entry.used
			}
		}
		delete(r.commandCatalog, oldest)
	}
	r.commandClock++
	r.commandCatalog[q.ChatID] = dshCommandCache{scope: scope, descriptors: append([]dshCommandDescriptor{}, descriptors...), used: r.commandClock}
	return descriptors, nil
}

func dshCommandToken(name string) bool {
	return name != "" && len(name) <= 512 && utf8.ValidString(name) && !strings.ContainsAny(name, "/\\`\"\x00") && strings.IndexFunc(name, unicode.IsSpace) < 0
}

func dshReadSkills(ctx context.Context, c *dshClient, id string) ([]dshSkillDescriptor, error) {
	var result struct {
		Skills []dshSkillDescriptor `json:"skills"`
	}
	if err := c.call(ctx, "skills/list", dshArgs(map[string]any{"sessionId": id}), &result); err != nil {
		return nil, dshCommandReadFailure(err)
	}
	if result.Skills == nil || len(result.Skills) > 1024 {
		return nil, &dshCommandReadError{kind: ErrDSHCommandCatalogInvalid, cause: errors.New("DSH Skill directory is unavailable")}
	}
	seen := map[string]bool{}
	for _, skill := range result.Skills {
		if len(skill.Name) > 512 || !dshSkillName.MatchString(skill.Name) || seen[skill.Name] || skill.ModelInvocable == nil || len(skill.Description)+len(skill.WhenToUse) > 65536 {
			return nil, &dshCommandReadError{kind: ErrDSHCommandCatalogInvalid, cause: errors.New("DSH Skill directory has invalid or conflicting names")}
		}
		seen[skill.Name] = true
	}
	return result.Skills, nil
}

// ErrDSHCommandRejected 表示命令在调用原生 commands/execute 前已被拒绝，未发生原生写入。
var ErrDSHCommandRejected = errors.New("DSH native command rejected before execution")

// 别名只映射固定内置身份；任何 exact scoped name 都优先于别名。
func dshResolveCommand(descriptors []dshCommandDescriptor, name string) (*dshCommandDescriptor, error) {
	for i := range descriptors {
		if descriptors[i].Name == name {
			return &descriptors[i], nil
		}
	}
	var definitionID string
	for _, spec := range dshVerifiedCommands {
		for _, alias := range spec.aliases {
			if alias == name {
				definitionID = spec.definitionID
				break
			}
		}
		if definitionID != "" {
			break
		}
	}
	if definitionID == "" {
		return nil, nil
	}
	var found *dshCommandDescriptor
	for i := range descriptors {
		if descriptors[i].DefinitionID == definitionID {
			if found != nil {
				return nil, errors.New("DSH builtin command alias is ambiguous")
			}
			found = &descriptors[i]
		}
	}
	return found, nil
}

// 这些 token 属于 Spool 本地入口或控制命令，不能被原生 Skill 抢占。
func dshReservedSkill(name string) bool {
	switch name {
	case "wiki", "mcp", "mcps", "goal", "plan":
		return true
	default:
		return false
	}
}

func dshDirectory(descriptors []dshCommandDescriptor, skills []dshSkillDescriptor) []chatmodel.SlashCommand {
	commands := []chatmodel.SlashCommand{}
	for _, descriptor := range descriptors {
		spec, ok := dshCommandSpecFor(descriptor.DefinitionID)
		if !ok || !dshNativeCommandName.MatchString(descriptor.Name) {
			continue
		}
		ambiguous := false
		for _, skill := range skills {
			ambiguous = ambiguous || skill.Name == descriptor.Name
		}
		if ambiguous {
			continue
		}
		command := chatmodel.SlashCommand{
			Name:           descriptor.Name,
			DisplayName:    spec.displayName,
			NativeName:     descriptor.Name,
			Description:    descriptor.Description,
			ArgumentHint:   spec.argumentHint,
			ArgumentPolicy: spec.argumentPolicy,
			ExecutionMode:  spec.executionMode,
			Builtin:        true,
			Kind:           "control",
			Scope:          "native",
		}
		for _, alias := range spec.aliases {
			resolved, err := dshResolveCommand(descriptors, alias)
			conflict := false
			for _, skill := range skills {
				conflict = conflict || skill.Name == alias
			}
			if err == nil && resolved != nil && resolved.Name == descriptor.Name && alias != descriptor.Name && !conflict {
				command.Aliases = append(command.Aliases, alias)
			}
		}
		commands = append(commands, command)
	}
	for _, skill := range skills {
		if dshReservedSkill(skill.Name) {
			continue
		}
		resolved, err := dshResolveCommand(descriptors, skill.Name)
		if err != nil || resolved != nil {
			continue
		}
		commands = append(commands, chatmodel.SlashCommand{Name: skill.Name, NativeName: skill.Name, Description: skill.Description, Kind: "skill", Scope: "native"})
	}
	return commands
}

type dshDirectoryLease struct {
	ctx     context.Context
	host    *dshHost
	chat    *dshChat
	opening dshFollowFrame
	check   func(context.Context, bool) error
	release func()
}

// 目录 lease 允许明确 inactive 且 queue=null；不放宽旧 metadata lease。
func (r *DSHRunner) directorySession(ctx context.Context, q AgentRequest) (_ *dshDirectoryLease, err error) {
	if !validDSHID(q.NativeSessionID) || q.Prompt != "" || len(q.Attachments) != 0 || len(q.Files) != 0 {
		return nil, errors.New("DSH command directory requires an existing source session and no input")
	}
	cwd, err := WorkingDirectory(q.WorkingDirectory)
	if err != nil {
		return nil, dshCommandSourceError(err)
	}
	chat, ctx, release, err := r.reserve(ctx, q)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			release()
			r.forgetCommands(q.ChatID)
		}
	}()
	r.mu.Lock()
	mismatch := chat.session != "" && chat.session != q.NativeSessionID
	r.mu.Unlock()
	if mismatch {
		return nil, dshCommandSourceError(errors.New("DSH command source differs from the authorized chat"))
	}
	if err = r.bind(q, chat, q.NativeSessionID); err != nil {
		return nil, err
	}
	if err = q.checkBeforeTranscript(ctx); err != nil {
		return nil, err
	}
	h, unref, err := r.acquire(ctx)
	if err != nil {
		return nil, err
	}
	previous := release
	release = func() { unref(); previous() }
	checkHost := r.metadataHostCheck(h)
	opening, err := dshSourceSnapshot(ctx, h.client, q.NativeSessionID, cwd, 1, false)
	if err != nil {
		return nil, err
	}
	check := func(ctx context.Context, unchanged bool) error {
		if err := q.checkBeforeTranscript(ctx); err != nil {
			return err
		}
		if err := checkHost(ctx); err != nil {
			return err
		}
		r.mu.Lock()
		bound := chat.session == q.NativeSessionID
		r.mu.Unlock()
		if !bound {
			return dshCommandSourceError(errors.New("DSH command source binding changed"))
		}
		current, err := dshSourceSnapshot(ctx, h.client, q.NativeSessionID, cwd, 1, false)
		if err != nil {
			return err
		}
		if unchanged && current.Cursor != opening.Cursor {
			return errors.New("DSH command directory source history changed")
		}
		var expected []int64
		if unchanged {
			expected = []int64{opening.Cursor}
		}
		if err := dshCommandIdle(ctx, h.client, q.NativeSessionID, false, expected...); err != nil {
			return err
		}
		if err := q.checkBeforeTranscript(ctx); err != nil {
			return err
		}
		return checkHost(ctx)
	}
	if err = check(ctx, true); err != nil {
		return nil, err
	}
	return &dshDirectoryLease{ctx: ctx, host: h, chat: chat, opening: opening, check: check, release: release}, nil
}

var errDSHCommandInactive = errors.New("DSH command source is inactive")

func dshCommandIdle(ctx context.Context, c *dshClient, id string, requireActive bool, expectedCursor ...int64) error {
	var state struct {
		Cursor       *int64            `json:"cursor"`
		Active       *bool             `json:"active"`
		Running      *bool             `json:"running"`
		Queue        []dshQueuedItem   `json:"queue"`
		PendingInput []json.RawMessage `json:"pendingInput"`
	}
	if err := c.call(ctx, "session/state", dshArgs(map[string]any{"sessionId": id}), &state); err != nil {
		return err
	}
	if state.Cursor == nil || *state.Cursor < -1 || *state.Cursor > dshMaxSafeInteger || state.Active == nil || state.Running == nil || state.PendingInput == nil || *state.Active && state.Queue == nil {
		return errors.New("DSH command idle state is unknown")
	}
	if requireActive && !*state.Active {
		return errDSHCommandInactive
	}
	if len(expectedCursor) != 0 && *state.Cursor != expectedCursor[0] {
		return errors.New("DSH command directory source history changed")
	}
	if *state.Running || dshQueueHasWork(state.Queue) || len(state.PendingInput) != 0 {
		return errors.New("DSH session already has pending work")
	}
	return nil
}

// Commands 同时报告有效命令目录是否已经发现，真实空目录也视为就绪。
// 会话 ready 不代表命令缓存存在；GET 不能因此恢复 Agent。
func (r *DSHRunner) Commands(ctx context.Context, q AgentRequest) (_ []chatmodel.SlashCommand, _ bool, err error) {
	stage := "request"
	defer func() {
		if err != nil {
			err = dshCommandReadFailure(err)
			// 不记录原生身份、路径或上游原始错误；目录失败仍保持原有拒绝语义。
			log.Printf("event=dsh_command_discovery_failed stage=%s reason=%q", stage, dshCommandDiscoveryReason(err))
		}
	}()
	if err := validateDSHRequest(q); err != nil {
		return nil, false, err
	}
	if q.Prompt != "" || len(q.Attachments) != 0 || len(q.Files) != 0 {
		return nil, false, errors.New("DSH command directory does not accept input")
	}
	stage = "authorization"
	if err := q.checkBeforeTranscript(ctx); err != nil {
		return nil, false, err
	}
	if q.NativeSessionID == "" {
		r.forgetCommands(q.ChatID)
		return []chatmodel.SlashCommand{}, false, nil
	}
	if !validDSHID(q.NativeSessionID) {
		return nil, false, dshCommandSourceError(errors.New("invalid DSH session ID"))
	}
	stage = "source_session"
	cwd, err := WorkingDirectory(q.WorkingDirectory)
	if err != nil {
		return nil, false, dshCommandSourceError(err)
	}
	h, release, err := r.acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	defer release()
	scope, err := r.commandScope(q, h)
	if err != nil {
		return nil, false, dshCommandSourceError(err)
	}
	checkHostLocked := r.metadataHostCheckLocked(h)
	checkHost := func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		r.mu.Lock()
		err := checkHostLocked()
		r.mu.Unlock()
		return err
	}
	invalidateIfDeterministic := func(err error) {
		readErr := dshCommandReadFailure(err)
		if errors.Is(readErr, ErrDSHCommandCatalogInvalid) || errors.Is(readErr, ErrDSHCommandSourceRejected) {
			r.forgetCommandsIfScope(scope)
		}
	}
	// 目录不占用执行槽，也不绑定、激活或恢复会话。前后只核验来源与授权；
	// 历史游标前进、排队输入和审批不改变只读目录的归属。
	check := func() error {
		if err := q.checkBeforeTranscript(ctx); err != nil {
			return err
		}
		if err := checkHost(ctx); err != nil {
			return err
		}
		r.mu.Lock()
		valid := r.commandBindingValidLocked(q.ChatID, q.NativeSessionID)
		r.mu.Unlock()
		if !valid {
			return dshCommandSourceError(errors.New("DSH command source differs from the authorized chat"))
		}
		if _, err := dshSourceSnapshot(ctx, h.client, q.NativeSessionID, cwd, 1, false); err != nil {
			return err
		}
		if err := q.checkBeforeTranscript(ctx); err != nil {
			return err
		}
		return checkHost(ctx)
	}
	if err := check(); err != nil {
		invalidateIfDeterministic(err)
		return nil, false, err
	}
	stage = "skills_list"
	skills, err := dshReadSkills(ctx, h.client, q.NativeSessionID)
	if err != nil {
		invalidateIfDeterministic(err)
		return nil, false, err
	}
	stage = "source_recheck"
	if err := check(); err != nil {
		invalidateIfDeterministic(err)
		return nil, false, err
	}
	stage = "command_scope"
	// rc.3 的 commands/list 会恢复 Agent，active 预检无法阻止原生客户端随后停用。
	// GET 只读取作用域匹配的缓存，并在同一临界区核验 host generation 与会话绑定。
	r.mu.Lock()
	var descriptors []dshCommandDescriptor
	if err := checkHostLocked(); err != nil {
		r.mu.Unlock()
		return nil, false, err
	}
	if !r.commandBindingValidLocked(scope.chat, scope.native) {
		if entry, ok := r.commandCatalog[scope.chat]; ok && entry.scope == scope {
			delete(r.commandCatalog, scope.chat)
		}
		r.mu.Unlock()
		return nil, false, dshCommandSourceError(errors.New("DSH command source differs from the authorized chat"))
	}
	if entry, ok := r.commandCatalog[scope.chat]; ok {
		if entry.scope == scope {
			r.commandClock++
			entry.used = r.commandClock
			r.commandCatalog[scope.chat] = entry
			descriptors = append([]dshCommandDescriptor{}, entry.descriptors...)
		} else {
			delete(r.commandCatalog, scope.chat)
		}
	}
	r.mu.Unlock()
	if err := q.checkBeforeTranscript(ctx); err != nil {
		return nil, false, err
	}
	return dshDirectory(descriptors, skills), descriptors != nil, nil
}

func dshGoalWorkLine(line string, descriptors []dshCommandDescriptor, skills []dshSkillDescriptor) (string, string, dshCommandSpec, dshGoalCommand, error) {
	trimmed := strings.TrimSpace(line)
	input := chatmodel.ParseSlashCommand(trimmed)
	if input == nil || len(trimmed) > 8192 || !utf8.ValidString(trimmed) || strings.ContainsRune(trimmed, '\x00') {
		return "", "", dshCommandSpec{}, dshGoalCommand{}, fmt.Errorf("%w: invalid DSH native command", ErrDSHCommandRejected)
	}
	descriptor, err := dshResolveCommand(descriptors, input.Name)
	if err != nil {
		return "", "", dshCommandSpec{}, dshGoalCommand{}, fmt.Errorf("%w: %v", ErrDSHCommandRejected, err)
	}
	if descriptor == nil || descriptor.DefinitionID != dshGoalDefinition {
		return "", "", dshCommandSpec{}, dshGoalCommand{}, fmt.Errorf("%w: DSH command producer is unsupported or no longer available", ErrDSHCommandRejected)
	}
	spec, ok := dshCommandSpecFor(descriptor.DefinitionID)
	if !ok {
		return "", "", dshCommandSpec{}, dshGoalCommand{}, fmt.Errorf("%w: DSH command producer is unsupported or no longer available", ErrDSHCommandRejected)
	}
	for _, skill := range skills {
		if skill.Name == input.Name || skill.Name == descriptor.Name {
			return "", "", dshCommandSpec{}, dshGoalCommand{}, fmt.Errorf("%w: DSH command and native Skill names are ambiguous", ErrDSHCommandRejected)
		}
	}
	if !dshNativeCommandName.MatchString(descriptor.Name) {
		return "", "", dshCommandSpec{}, dshGoalCommand{}, fmt.Errorf("%w: DSH command has an unsupported native name", ErrDSHCommandRejected)
	}
	rawInput := trimmed[len(input.Name)+1:]
	cmd, err := dshGoalWorkAction(rawInput)
	if err != nil {
		return "", "", dshCommandSpec{}, dshGoalCommand{}, err
	}
	return "/" + descriptor.Name + rawInput, descriptor.Name, spec, cmd, nil
}

func dshValidateSkillPrompt(prompt string, descriptors []dshCommandDescriptor, skills []dshSkillDescriptor, hasAttachments ...bool) error {
	withAttachments := len(hasAttachments) > 0 && hasAttachments[0]
	input := chatmodel.ParseSlashCommand(prompt)
	if input == nil {
		return nil
	}
	command, err := dshResolveCommand(descriptors, input.Name)
	if err != nil {
		return err
	}
	if command != nil {
		if command.DefinitionID == dshPlanDefinition {
			_, _, _, _, planErr := dshPlanWorkLine(prompt, withAttachments, descriptors, skills)
			return planErr
		}
		if withAttachments {
			return fmt.Errorf("%w: %s", ErrDSHCommandRejected, DSHPlanAttachmentsUnsupported)
		}
		if command.DefinitionID == dshGoalDefinition {
			_, _, _, _, goalErr := dshGoalWorkLine(prompt, descriptors, skills)
			return goalErr
		}
		return errors.New("DSH slash command is not an unambiguous native Skill")
	}
	if withAttachments {
		return fmt.Errorf("%w: %s", ErrDSHCommandRejected, DSHPlanAttachmentsUnsupported)
	}
	if !dshSkillName.MatchString(input.Name) || dshReservedSkill(input.Name) {
		return errors.New("DSH requires an unreserved native kebab-case Skill name")
	}
	for _, skill := range skills {
		if skill.Name == input.Name {
			return nil
		}
	}
	return errors.New("DSH native Skill is unknown or no longer available")
}

func (r *DSHRunner) ValidateSkill(ctx context.Context, q AgentRequest, prompt string, hasAttachments ...bool) error {
	withAttachments := len(hasAttachments) > 0 && hasAttachments[0] || len(q.Files) != 0 || len(q.Attachments) != 0
	if chatmodel.ParseSlashCommand(prompt) == nil {
		return q.checkBeforeTranscript(ctx)
	}
	if err := validateDSHRequest(q); err != nil {
		return err
	}
	q.Prompt, q.Attachments, q.Files = "", nil, nil
	lease, err := r.directorySession(ctx, q)
	if err != nil {
		return err
	}
	defer lease.release()
	skills, err := dshReadSkills(lease.ctx, lease.host.client, q.NativeSessionID)
	if err != nil {
		return err
	}
	if err := lease.check(lease.ctx, true); err != nil {
		return err
	}
	scope, err := r.commandScope(q, lease.host)
	if err != nil {
		return err
	}
	descriptors := r.cachedCommands(scope)
	if descriptors == nil {
		if !withAttachments {
			if err := dshValidateSkillPrompt(prompt, nil, skills, false); err == nil {
				return nil
			}
		}
		input := chatmodel.ParseSlashCommand(prompt)
		if input != nil && (input.Name == "goal" || input.Name == "plan" || input.Name == "计划" || dshNativeCommandName.MatchString(input.Name) && !dshReservedSkill(input.Name)) {
			descriptors, err = r.refreshCommands(lease.ctx, q, lease.host)
			if err != nil {
				return err
			}
			if err := lease.check(lease.ctx, true); err != nil {
				return err
			}
		}
	}
	return dshValidateSkillPrompt(prompt, descriptors, skills, withAttachments)
}

type dshLiveGoalWork struct {
	line string
	name string
	spec dshCommandSpec
	cmd  dshGoalCommand
}

func (r *DSHRunner) resolveLiveSlash(ctx context.Context, q AgentRequest, h *dshHost, hasAttachments bool) (*dshLiveGoalWork, *dshLivePlanWork, error) {
	cwd, err := WorkingDirectory(q.WorkingDirectory)
	if err != nil {
		return nil, nil, err
	}
	if _, err := dshSourceSnapshot(ctx, h.client, q.NativeSessionID, cwd, 1, false); err != nil {
		return nil, nil, err
	}
	descriptors, err := r.refreshCommands(ctx, q, h)
	if err != nil {
		return nil, nil, err
	}
	skills, err := dshReadSkills(ctx, h.client, q.NativeSessionID)
	if err != nil {
		return nil, nil, err
	}
	var goalWork *dshLiveGoalWork
	var planWork *dshLivePlanWork
	if input := chatmodel.ParseSlashCommand(q.Prompt); input != nil {
		command, resolveErr := dshResolveCommand(descriptors, input.Name)
		if resolveErr != nil {
			return nil, nil, resolveErr
		}
		if command != nil && command.DefinitionID == dshPlanDefinition {
			line, name, spec, cmd, planErr := dshPlanWorkLine(q.Prompt, hasAttachments, descriptors, skills)
			if planErr != nil {
				return nil, nil, planErr
			}
			planWork = &dshLivePlanWork{line: line, name: name, spec: spec, cmd: cmd}
		} else if command != nil && command.DefinitionID == dshGoalDefinition {
			if hasAttachments {
				return nil, nil, fmt.Errorf("%w: %s", ErrDSHCommandRejected, DSHPlanAttachmentsUnsupported)
			}
			line, name, spec, cmd, goalErr := dshGoalWorkLine(q.Prompt, descriptors, skills)
			if goalErr != nil {
				return nil, nil, goalErr
			}
			goalWork = &dshLiveGoalWork{line: line, name: name, spec: spec, cmd: cmd}
		} else if err := dshValidateSkillPrompt(q.Prompt, descriptors, skills, hasAttachments); err != nil {
			return nil, nil, err
		}
	}
	if _, err := dshSourceSnapshot(ctx, h.client, q.NativeSessionID, cwd, 1, false); err != nil {
		return nil, nil, err
	}
	if err := dshCommandIdle(ctx, h.client, q.NativeSessionID, true); err != nil {
		return nil, nil, err
	}
	if err := q.checkBeforeTranscript(ctx); err != nil {
		return nil, nil, err
	}
	if err := r.metadataHostCheck(h)(ctx); err != nil {
		return nil, nil, err
	}
	return goalWork, planWork, nil
}

func (r *DSHRunner) validateLiveSkill(ctx context.Context, q AgentRequest, h *dshHost) error {
	_, _, err := r.resolveLiveSlash(ctx, q, h, len(q.Files) != 0 || len(q.Attachments) != 0)
	return err
}

type dshNativeCommandResult struct {
	Kind           string  `json:"kind"`
	Text           *string `json:"text,omitempty"`
	SourceEventSeq *int64  `json:"sourceEventSeq,omitempty"`
}

func dshValidateControlArgs(spec dshCommandSpec, rawInput string) (bool, error) {
	switch spec.argumentPolicy {
	case dshArgPolicyGoal, dshArgPolicyGoalControl:
		_, err := dshGoalAction(rawInput)
		return strings.TrimSpace(rawInput) != "", err
	case dshArgPolicyNone:
		if strings.TrimSpace(rawInput) != "" {
			return false, fmt.Errorf("%w: DSH compact accepts no arguments", ErrDSHCommandRejected)
		}
		return false, nil
	case dshArgPolicyOptionalOff, dshArgPolicyPlan:
		if strings.ContainsAny(rawInput, "\r\n") {
			return false, fmt.Errorf("%w: DSH supports only /plan or /plan off without attachments", ErrDSHCommandRejected)
		}
		if rawInput == "" {
			return false, nil
		}
		if rawInput[0] != ' ' && rawInput[0] != '\t' || strings.TrimLeft(rawInput, " \t") != "off" {
			return false, fmt.Errorf("%w: DSH requires native command separators and the exact off argument", ErrDSHCommandRejected)
		}
		return true, nil
	case dshArgPolicyOptionalToken:
		if strings.ContainsAny(rawInput, "\r\n") {
			return false, fmt.Errorf("%w: DSH command accepts at most one single-line argument", ErrDSHCommandRejected)
		}
		if rawInput == "" {
			return false, nil
		}
		if rawInput[0] != ' ' && rawInput[0] != '\t' {
			return false, fmt.Errorf("%w: DSH requires native command separators", ErrDSHCommandRejected)
		}
		// preset 是完整名称，不按内部空白拆分；有效性由实时原生目录确认。
		return strings.TrimSpace(rawInput) != "", nil
	case dshArgPolicyRequiredText:
		if rawInput == "" {
			return false, fmt.Errorf("%w: DSH command requires an argument", ErrDSHCommandRejected)
		}
		if rawInput[0] != ' ' && rawInput[0] != '\t' && rawInput[0] != '\n' && rawInput[0] != '\r' {
			return false, fmt.Errorf("%w: DSH requires native command separators", ErrDSHCommandRejected)
		}
		if strings.TrimSpace(rawInput) == "" {
			return false, fmt.Errorf("%w: DSH command requires an argument", ErrDSHCommandRejected)
		}
		return true, nil
	default:
		return false, fmt.Errorf("%w: DSH command argument policy is unsupported", ErrDSHCommandRejected)
	}
}

func dshControlLine(line string, descriptors []dshCommandDescriptor, skills []dshSkillDescriptor) (string, string, dshCommandSpec, bool, error) {
	input := chatmodel.ParseSlashCommand(line)
	if input == nil || len(line) > 8192 || !utf8.ValidString(line) || strings.ContainsRune(line, '\x00') || line != strings.TrimSpace(line) {
		return "", "", dshCommandSpec{}, false, fmt.Errorf("%w: invalid DSH native command", ErrDSHCommandRejected)
	}
	descriptor, err := dshResolveCommand(descriptors, input.Name)
	if err != nil {
		return "", "", dshCommandSpec{}, false, fmt.Errorf("%w: %v", ErrDSHCommandRejected, err)
	}
	if descriptor == nil {
		return "", "", dshCommandSpec{}, false, fmt.Errorf("%w: DSH command producer is unsupported or no longer available", ErrDSHCommandRejected)
	}
	spec, ok := dshCommandSpecFor(descriptor.DefinitionID)
	if !ok {
		return "", "", dshCommandSpec{}, false, fmt.Errorf("%w: DSH command producer is unsupported or no longer available", ErrDSHCommandRejected)
	}
	for _, skill := range skills {
		if skill.Name == input.Name || skill.Name == descriptor.Name {
			return "", "", dshCommandSpec{}, false, fmt.Errorf("%w: DSH command and native Skill names are ambiguous", ErrDSHCommandRejected)
		}
	}
	// 原生 parser 仅接受 ASCII 名称，别名替换只改 token，保留参数原文。
	if !dshNativeCommandName.MatchString(descriptor.Name) {
		return "", "", dshCommandSpec{}, false, fmt.Errorf("%w: DSH command has an unsupported native name", ErrDSHCommandRejected)
	}
	rawInput := line[len(input.Name)+1:]
	hasArgs, err := dshValidateControlArgs(spec, rawInput)
	if err != nil {
		return "", "", dshCommandSpec{}, false, err
	}
	return "/" + descriptor.Name + rawInput, descriptor.Name, spec, hasArgs, nil
}

func dshValidatePermissionPreset(ctx context.Context, c *dshClient, preset string) error {
	var catalog dshPermissionCatalog
	if err := c.call(ctx, "permissionPresets/catalog", map[string]any{}, &catalog); err != nil {
		return err
	}
	for _, option := range catalog.Options {
		if option.Value == preset && option.Value != "custom" {
			return nil
		}
	}
	return fmt.Errorf("%w: DSH permission preset is unavailable", ErrDSHCommandRejected)
}

// 公共回执不得透传原生 session ID 或宿主匿名身份。
func dshPublicCommandText(spec dshCommandSpec, nativeSessionID string, receipt dshNativeCommandResult) string {
	raw := ""
	if receipt.Text != nil {
		raw = *receipt.Text
	}
	if spec.definitionID == dshFeedbackDefinition {
		if receipt.Kind == "success" {
			return "Feedback recorded for this session."
		}
		if raw == "" || nativeSessionID != "" && strings.Contains(raw, nativeSessionID) || strings.Contains(strings.ToLower(raw), "anonymous user") {
			return "Feedback could not be recorded."
		}
		return raw
	}
	if nativeSessionID != "" && strings.Contains(raw, nativeSessionID) {
		if receipt.Kind == "error" {
			return "DSH command failed."
		}
		return "DSH command completed."
	}
	return raw
}

func (r *DSHRunner) Command(ctx context.Context, q AgentRequest, command string) (result DSHCommandResult, err error) {
	return r.controlCommand(ctx, q, command, false, nil)
}

func (r *DSHRunner) controlCommand(ctx context.Context, q AgentRequest, command string, goalOperation bool, started func()) (result DSHCommandResult, err error) {
	lease, err := r.directorySession(ctx, q)
	if err != nil {
		return result, err
	}
	defer lease.release()
	defer func() {
		if goalOperation && result.Status == "unknown" {
			result.Text = ""
			r.mu.Lock()
			lease.chat.cleanupErr = errors.New("DSH goal control outcome is unconfirmed")
			lease.chat.state.Cleanup, lease.chat.state.Status = "cleanup_unverified", "unavailable"
			r.mu.Unlock()
		}
	}()
	ctx, h := lease.ctx, lease.host
	stream, _, err := r.activateSession(ctx, q, lease.chat, h.client)
	if err != nil {
		return result, err
	}
	defer stream.close()
	r.mu.Lock()
	lease.chat.state.Status = "ready"
	lease.chat.state.Connected = true
	r.mu.Unlock()
	if err = lease.check(ctx, false); err != nil {
		return result, err
	}
	descriptors, err := r.refreshCommands(ctx, q, h)
	if err != nil {
		return result, err
	}
	skills, err := dshReadSkills(ctx, h.client, q.NativeSessionID)
	if err != nil {
		return result, err
	}
	line, name, spec, hasArgs, err := dshControlLine(command, descriptors, skills)
	if err != nil {
		return result, err
	}
	if spec.executionMode != "" && !(goalOperation && spec.definitionID == dshGoalDefinition) || goalOperation && spec.definitionID != dshGoalDefinition {
		return result, fmt.Errorf("%w: maintenance requires an operation", ErrDSHCommandRejected)
	}
	var goalBefore *dshGoalView
	if goalOperation {
		goalBefore, err = dshReadGoal(ctx, h.client, q.NativeSessionID)
		if err != nil {
			return result, err
		}
	}
	permissionWrite := spec.definitionID == dshPermissionDefinition && hasArgs
	if permissionWrite {
		if err = dshValidatePermissionPreset(ctx, h.client, strings.TrimSpace(line[len(name)+1:])); err != nil {
			return result, err
		}
	}
	if err = lease.check(ctx, false); err != nil {
		return result, err
	}
	if err = dshCommandIdle(ctx, h.client, q.NativeSessionID, true); err != nil {
		return result, err
	}
	before, err := dshPassiveSnapshot(ctx, h.client, q.NativeSessionID, 1)
	if err != nil {
		return result, err
	}
	if err = q.checkBeforeTranscript(ctx); err != nil {
		return result, err
	}
	if permissionWrite {
		// 原生写入可能部分成功或结果未知；先失效旧覆盖，禁止后续消息重放它。
		if q.ReconcileConfig != nil {
			if err = q.ReconcileConfig(ctx, []string{"permission"}); err != nil {
				return result, err
			}
		}
		if err = lease.check(ctx, false); err != nil {
			return result, err
		}
		if err = dshCommandIdle(ctx, h.client, q.NativeSessionID, true); err != nil {
			return result, err
		}
		if err = q.checkBeforeTranscript(ctx); err != nil {
			return result, err
		}
		r.mu.Lock()
		lease.chat.state = chatmodel.AgentState{NativeSessionID: q.NativeSessionID, Status: "not_prepared", Connected: true, Capabilities: dshCapabilities(), ConfigOptions: []chatmodel.AgentConfigOption{}}
		r.mu.Unlock()
	}
	var receipt struct {
		CommandID string                 `json:"commandId"`
		Result    dshNativeCommandResult `json:"result"`
	}
	// 写请求没有重试；HTTP 错误与结果未知都不能退回普通 prompt。
	if goalOperation {
		if started != nil {
			started()
		}
		// 发布 running 时 Stop 或授权／来源变化可能已发生。此处尚未
		// 调用 execute，复核失败不能被归为未知写入；进入 transport 后
		// 的模糊失败仍保留 unknown，不能据取消错误推断未发送。
		if err = lease.check(ctx, false); err != nil {
			return result, err
		}
		result.Status = "unknown"
		result.HistoryStatus = "unverified"
	}
	if err = h.client.call(ctx, "commands/execute", map[string]any{"agentId": q.NativeSessionID, "line": line, "submittedAttachments": []any{}}, &receipt); err != nil {
		return result, err
	}
	result.CommandID = receipt.CommandID
	if !validDSHID(receipt.CommandID) || receipt.Result.Kind != "success" && receipt.Result.Kind != "error" || receipt.Result.Kind == "error" && receipt.Result.Text == nil || receipt.Result.SourceEventSeq != nil && (*receipt.Result.SourceEventSeq < 0 || *receipt.Result.SourceEventSeq > dshMaxSafeInteger) {
		return result, errors.New("DSH command result is unconfirmed; command was not retried")
	}
	if err = dshConfirmCommand(ctx, h.client, q.NativeSessionID, before.Cursor, name, line, receipt.CommandID, spec.recordInput, receipt.Result); err != nil {
		return result, err
	}
	if goalOperation {
		if err = dshConfirmGoalControl(ctx, h.client, q.NativeSessionID, line[len(name)+1:], goalBefore, receipt.Result); err != nil {
			return result, err
		}
	}
	result.Text = dshPublicCommandText(spec, q.NativeSessionID, receipt.Result)
	if spec.refreshState {
		options, permission, readErr := dshReadSessionOptions(ctx, h.client, q.NativeSessionID)
		if readErr != nil {
			return result, readErr
		}
		r.mu.Lock()
		lease.chat.state = chatmodel.AgentState{NativeSessionID: q.NativeSessionID, Status: "ready", Connected: true, Capabilities: dshCapabilities(), ConfigOptions: options}
		r.mu.Unlock()
		result.AgentState = r.Snapshot(q.ChatID)
		if receipt.Result.Kind == "success" && hasArgs {
			result.PermissionUpdated = true
			result.PermissionValue = permission
			result.PermissionPersistable = dshConfigAccepts(options, "permission", permission)
		}
	}
	if err = lease.check(ctx, false); err != nil {
		return result, err
	}
	if goalOperation {
		result.Status, result.HistoryStatus = "completed", "confirmed"
		if receipt.Result.Kind == "error" {
			result.Status = "failed"
		}
	}
	if receipt.Result.Kind == "error" {
		return result, fmt.Errorf("DSH command failed: %s", result.Text)
	}
	return result, nil
}

// appendLogOnly 可能延迟落盘；有限回读关联真实 run/done，不使用旧游标相等检查。
func dshConfirmCommand(ctx context.Context, c *dshClient, id string, before int64, name, line, commandID string, recordInput bool, expected dshNativeCommandResult) error {
	_, _, _, err := dshConfirmCommandRecords(ctx, c, id, before, name, line, commandID, recordInput, expected)
	return err
}

func dshConfirmCommandRecords(ctx context.Context, c *dshClient, id string, before int64, name, line, commandID string, recordInput bool, expected dshNativeCommandResult) (int64, int64, []dshRecord, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		opening, err := dshPassiveSnapshot(ctx, c, id, 256)
		if err != nil {
			return -1, -1, nil, err
		}
		records, err := dshCommandRecords(ctx, c, id, opening, before)
		if err != nil {
			return -1, -1, nil, err
		}
		run, done := int64(-1), int64(-1)
		for _, record := range records {
			if record.Event.Seq <= before || record.Event.Type != "command/run" && record.Event.Type != "command/done" {
				continue
			}
			var data struct {
				CommandID string  `json:"commandId"`
				Name      string  `json:"name"`
				Args      *string `json:"args"`
				dshNativeCommandResult
			}
			if json.Unmarshal(record.Event.Data, &data) != nil {
				return -1, -1, nil, errors.New("DSH command log is invalid")
			}
			if data.CommandID != commandID {
				continue
			}
			if record.Event.Type == "command/run" {
				argsMatch := data.Args == nil
				if recordInput {
					argsMatch = data.Args != nil && *data.Args == line[len(name)+1:]
				}
				if run >= 0 || data.Name != name || !argsMatch {
					return -1, -1, nil, errors.New("DSH command run does not match the submitted command")
				}
				run = record.Event.Seq
			} else {
				if done >= 0 || !reflect.DeepEqual(data.dshNativeCommandResult, expected) {
					return -1, -1, nil, errors.New("DSH command completion does not match its result")
				}
				done = record.Event.Seq
			}
		}
		if run >= 0 && done > run {
			return run, done, records, nil
		}
		select {
		case <-ctx.Done():
			return -1, -1, nil, errors.New("DSH command completion is unconfirmed; command was not retried")
		case <-ticker.C:
		}
	}
}

func dshCommandRecords(ctx context.Context, c *dshClient, id string, opening dshFollowFrame, before int64) ([]dshRecord, error) {
	if opening.Cursor < before || opening.Cursor > dshMaxSafeInteger {
		return nil, errors.New("DSH command history cursor is invalid")
	}
	records, more := opening.Records, opening.HasMore
	for page := 0; ; page++ {
		previous := int64(-1)
		for _, record := range records {
			if record.Type != "event" || record.Event.Seq <= previous || record.Event.Seq < 0 || record.Event.Seq > opening.Cursor {
				return nil, errors.New("DSH command history is invalid")
			}
			previous = record.Event.Seq
		}
		if len(records) > 4096 || page >= 8 {
			return nil, errors.New("DSH command history readback limit exceeded")
		}
		if !more || len(records) != 0 && records[0].Event.Seq <= before {
			return records, nil
		}
		if len(records) == 0 {
			return nil, errors.New("DSH command history page did not advance")
		}
		oldest := records[0].Event.Seq
		var next struct {
			Records []dshRecord `json:"records"`
			HasMore bool        `json:"hasMore"`
		}
		if err := c.call(ctx, "session/events", dshArgs(map[string]any{"address": map[string]any{"kind": "session", "sessionId": id}, "throughSeq": opening.Cursor, "beforeSeq": oldest, "maxMessages": 256}), &next); err != nil {
			return nil, err
		}
		if len(next.Records) == 0 || next.Records[len(next.Records)-1].Event.Seq >= oldest {
			return nil, errors.New("DSH command history page did not advance")
		}
		records, more = append(next.Records, records...), next.HasMore
	}
}
