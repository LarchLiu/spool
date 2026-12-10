package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

type permissionCacheEntry struct {
	catalog chatmodel.PermissionCatalog
	until   time.Time
}

// Probe in the actual project, not the server's cwd. No inference or persistent
// settings writes are needed to discover these session-local capabilities.
func (r *CLIRunner) PermissionModes(ctx context.Context, backend chatmodel.Backend, directory string) (chatmodel.PermissionCatalog, error) {
	return r.PermissionModesWithLibrary(ctx, backend, directory, "", library.Runtime{})
}

// 项目身份和资源版本同时进入目录缓存，避免两个项目共用目录时串用技能。
func (r *CLIRunner) PermissionModesWithLibrary(ctx context.Context, backend chatmodel.Backend, directory, projectID string, resources library.Runtime) (chatmodel.PermissionCatalog, error) {
	binary, err := r.Binary(backend)
	if err != nil {
		return chatmodel.PermissionCatalog{}, fmt.Errorf("resolve %s executable: %w", backend.Label(), err)
	}
	directory, err = WorkingDirectory(directory)
	if err != nil {
		return chatmodel.PermissionCatalog{}, fmt.Errorf("resolve project directory: %w", err)
	}
	r.permissionMu.Lock()
	defer r.permissionMu.Unlock()
	key := string(backend) + "\x00" + binary + "\x00" + directory + "\x00" + projectID + "\x00" + libraryRuntimeKey(AgentRequest{Library: resources})
	if entry, ok := r.permissions[key]; ok && time.Now().Before(entry.until) {
		return entry.catalog, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return chatmodel.PermissionCatalog{}, fmt.Errorf("agent runner is closed")
	}
	r.permissionCancel = cancel
	r.processes.Add(1)
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.permissionCancel = nil
		r.mu.Unlock()
		r.processes.Done()
	}()
	// 目录探测只加载 Skill，不因打开菜单而启动 Library MCP。
	resources.MCPs = nil
	p, err := startAgentProcess(ctx, AgentRequest{Backend: backend, Binary: binary, WorkingDirectory: directory, Library: resources})
	if err != nil {
		return chatmodel.PermissionCatalog{}, fmt.Errorf("start permission discovery: %w", err)
	}
	defer func() { cancel(); <-p.done }()
	catalog := chatmodel.PermissionCatalog{Backend: backend, Default: chatmodel.DefaultPermissionMode(backend)}
	if backend == chatmodel.BackendClaude {
		var initialization map[string]any
		if initialization, err = p.claudeControl(ctx, map[string]any{"subtype": "initialize", "hooks": nil}); err != nil {
			return catalog, fmt.Errorf("initialize Claude permission discovery: %w", err)
		}
		if err = p.validateClaudeLibrary(ctx, initialization); err != nil {
			return catalog, err
		}
		catalog.Commands = p.discoverClaudeMenuCommands(ctx, initialization)
		for _, mode := range []string{"manual", "auto", "acceptEdits", "plan", "dontAsk", "bypassPermissions"} {
			response, e := p.claudeControl(ctx, map[string]any{"subtype": "set_permission_mode", "mode": mode})
			option := chatmodel.PermissionMode{ID: mode, Available: e == nil}
			if e == nil {
				applied := stringValue(response["mode"])
				if applied != "" && applied != mode && !(mode == "manual" && applied == "default") {
					option.Available = false
				}
			}
			if !option.Available {
				// Do not expose native diagnostics containing local policy paths.
				option.Reason = "Not available with this CLI version, account or project policy"
			}
			catalog.Modes = append(catalog.Modes, option)
		}
	} else {
		catalog.Commands = codexCommands()
		if err = p.initializeCodex(ctx); err != nil {
			return catalog, fmt.Errorf("initialize Codex permission discovery: %w", err)
		}
		skills, e := p.codexSkills(ctx, directory)
		if e != nil {
			return catalog, e
		}
		for _, skill := range skills {
			catalog.Commands = append(catalog.Commands, skill.command)
		}
		config, e := p.codexRPC(ctx, "config/read", map[string]any{"includeLayers": false, "cwd": directory})
		if e != nil {
			return catalog, fmt.Errorf("read Codex project configuration: %w", e)
		}
		requirements, e := p.codexRPC(ctx, "configRequirements/read", map[string]any{})
		if e != nil {
			return catalog, fmt.Errorf("read Codex permission requirements: %w", e)
		}
		required, _ := requirements["requirements"].(map[string]any)
		autoEnabled := false
		cursor := ""
		for page := 0; page < 16; page++ {
			params := map[string]any{"limit": 100}
			if cursor != "" {
				params["cursor"] = cursor
			}
			flags, e := p.codexRPC(ctx, "experimentalFeature/list", params)
			if e != nil {
				break
			}
			items, _ := flags["data"].([]any)
			for _, item := range items {
				flag, _ := item.(map[string]any)
				if flag["name"] == "guardian_approval" {
					autoEnabled, _ = flag["enabled"].(bool)
				}
			}
			next := stringValue(flags["nextCursor"])
			if next == "" || next == cursor {
				break
			}
			cursor = next
		}
		if features, ok := required["featureRequirements"].(map[string]any); ok && features["guardian_approval"] == false {
			autoEnabled = false
		}
		catalog.Policy, catalog.Sandbox = "on-request", "workspace-write"
		for _, mode := range []string{"ask", "auto", "fullAccess"} {
			settings := codexPermissionMode(mode)
			available := allowsValue(required, "allowedApprovalsReviewers", settings.reviewer) &&
				allowsValue(required, "allowedApprovalPolicies", settings.policy) &&
				allowsValue(required, "allowedSandboxModes", settings.sandbox)
			option := chatmodel.PermissionMode{ID: mode, Available: available}
			if !available {
				option.Reason = "Restricted by project or administrator policy"
			}
			if mode == "auto" && !autoEnabled {
				option.Available = false
				option.Reason = "Not available with this CLI version, account or project policy"
			}
			catalog.Modes = append(catalog.Modes, option)
		}
		if nestedString(config, "config", "approvals_reviewer") == "auto_review" {
			catalog.Default = "auto"
		}
	}
	if catalog.Validate(catalog.Default) != nil {
		catalog.Default = ""
		for _, mode := range catalog.Modes {
			if mode.Available && mode.ID != "fullAccess" {
				catalog.Default = mode.ID
				break
			}
		}
	}
	catalog.Current = catalog.Default
	if r.permissions == nil {
		r.permissions = make(map[string]permissionCacheEntry)
	}
	// Bound cache growth when an administrator changes project directories.
	if len(r.permissions) >= 128 {
		clear(r.permissions)
	}
	r.permissions[key] = permissionCacheEntry{catalog, time.Now().Add(30 * time.Second)}
	return catalog, nil
}

func allowsValue(required map[string]any, key, value string) bool {
	values, ok := required[key].([]any)
	if !ok {
		return true
	}
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

var errApprovalResolved = errors.New("approval already resolved")

// Other threads keep working while one waits for its owner. This bounds what
// their events may hold in memory, not how long the owner may take.
const maxApprovalBacklog = 1 << 14

// Streamed text arrives a token at a time and dominates a long wait. Fold a
// delta into the one queued just before it when both extend the same text, so
// the backlog grows with what happened rather than with how it was chunked.
func foldQueuedDelta(previous, value map[string]any) bool {
	if method := stringValue(value["method"]); method != "" {
		before, _ := previous["params"].(map[string]any)
		after, _ := value["params"].(map[string]any)
		head, ok := before["delta"].(string)
		tail, also := after["delta"].(string)
		if !ok || !also || method != previous["method"] || value["id"] != nil || len(before) != len(after) {
			return false
		}
		for key, item := range after {
			if key != "delta" && !reflect.DeepEqual(item, before[key]) {
				return false
			}
		}
		before["delta"] = head + tail
		return true
	}
	if value["type"] != "stream_event" || previous["type"] != "stream_event" || value["parent_tool_use_id"] != previous["parent_tool_use_id"] {
		return false
	}
	// 插话被吸收时，首个带 UUID 的流事件可能本身就是 delta。
	// 不能把它并入前一条事件，否则会丢掉归属边界。
	if len(claudeInputIDs(value)) > 0 || stringValue(value["resume_reason"]) != "" {
		return false
	}
	before, _ := previous["event"].(map[string]any)
	after, _ := value["event"].(map[string]any)
	if after["type"] != "content_block_delta" || before["type"] != "content_block_delta" || after["index"] != before["index"] {
		return false
	}
	head, _ := before["delta"].(map[string]any)
	tail, _ := after["delta"].(map[string]any)
	for _, field := range []string{"text", "thinking"} {
		if tail["type"] == field+"_delta" && head["type"] == tail["type"] {
			head[field] = stringValue(head[field]) + stringValue(tail[field])
			return true
		}
	}
	return false
}

// Keep draining stdout while the owner decides, so cancellation and process
// exit cannot leave an unanswerable prompt or block the CLI's pipe. finished
// reports the event that ends the work the request belongs to: a thread's own
// approval must outlast the completion of any other thread.
func (p *agentProcess) awaitApproval(ctx context.Context, handler chatmodel.ApprovalHandler, request chatmodel.ApprovalRequest, cancelled, finished func(map[string]any) bool, consume ...func(map[string]any) (bool, error)) (chatmodel.ApprovalResponse, error) {
	var handle func(map[string]any) (bool, error)
	if len(consume) > 0 {
		handle = consume[0]
	}
	if handle != nil {
		// 上一个审批等待期间，已经收到这次审批的撤销或所属任务的终态。
		for _, value := range p.queued {
			if cancelled(value) || finished(value) {
				return chatmodel.ApprovalResponse{}, errApprovalResolved
			}
		}
	}
	if handler == nil {
		return chatmodel.ApprovalResponse{}, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(p.ctx, cancel)
	defer stop()
	type answer struct {
		response chatmodel.ApprovalResponse
		err      error
	}
	answerC := make(chan answer, 1)
	go func() { response, err := handler(ctx, request); answerC <- answer{response, err} }()
	for {
		select {
		case value := <-answerC:
			return value.response, value.err
		case <-ctx.Done():
			return chatmodel.ApprovalResponse{}, contextError(ctx)
		case value, ok := <-p.messages:
			if !ok {
				return chatmodel.ApprovalResponse{}, fmt.Errorf("agent exited while waiting for approval")
			}
			if p.steerResponse(value) {
				continue
			}
			if cancelled(value) {
				return chatmodel.ApprovalResponse{}, errApprovalResolved
			}
			if handle != nil {
				handled, err := handle(value)
				if err != nil {
					return chatmodel.ApprovalResponse{}, err
				}
				if handled {
					if finished(value) {
						return chatmodel.ApprovalResponse{}, errApprovalResolved
					}
					continue
				}
			}
			if last := len(p.queued) - 1; last >= 0 && foldQueuedDelta(p.queued[last], value) {
				continue
			}
			if len(p.queued) >= maxApprovalBacklog {
				return chatmodel.ApprovalResponse{}, fmt.Errorf("too many events while waiting for approval")
			}
			p.queued = append(p.queued, value)
			if finished(value) {
				return chatmodel.ApprovalResponse{}, errApprovalResolved
			}
		}
	}
}

func approvalDetail(value any) string {
	data, _ := json.MarshalIndent(value, "", "  ")
	return chatmodel.Clip(strings.TrimSpace(string(data)), 16*1024)
}
