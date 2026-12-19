package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"spool/internal/builtinskills"
	chatmodel "spool/internal/model"
	"spool/internal/netproxy"
)

const (
	defaultAgentIdleTimeout = 15 * time.Minute
	agentExitGracePeriod    = 5 * time.Second
)

type CLIRunner struct {
	// IdleTimeout only applies between completed turns, never to running tasks.
	// Use SetIdleTimeout to change it once the runner is in use.
	IdleTimeout      time.Duration
	mu               sync.Mutex
	chats            map[string]*chatProcess
	processSlots     map[string]chan struct{} // startup through exit/cleanup, independent of chats
	closed           bool
	runs             sync.WaitGroup
	processes        sync.WaitGroup
	catalogMu        sync.Mutex
	catalog          chatmodel.CodexCatalog
	catalogKey       string
	catalogUntil     time.Time
	catalogErr       error
	catalogCancel    context.CancelFunc
	binaryOverrides  map[chatmodel.Backend]string
	permissionMu     sync.Mutex
	permissions      map[string]permissionCacheEntry
	permissionCancel context.CancelFunc
}

type chatProcess struct {
	backend             chatmodel.Backend
	binary              string
	directory           string
	writableDirectories []string
	proxyEnvironment    []string
	summaryOnly         bool
	notesOnly           bool
	stageReadOnly       bool
	systemPrompt        string
	mcp                 MCPServer
	libraryRevision     string
	ctx                 context.Context
	cancel              context.CancelFunc
	process             *agentProcess
	busy                bool
	timer               *time.Timer
	idleSince           time.Time
	deadline            time.Time
}

func NewCLIRunner() *CLIRunner {
	return &CLIRunner{IdleTimeout: defaultAgentIdleTimeout, chats: make(map[string]*chatProcess)}
}

// SetIdleTimeout updates idle reclamation without stopping running turns. Idle
// chats keep their original idle start time; busy chats use it after completion.
func (r *CLIRunner) SetIdleTimeout(idle time.Duration) {
	if idle <= 0 {
		idle = defaultAgentIdleTimeout
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.IdleTimeout == idle {
		return
	}
	r.IdleTimeout = idle
	for id, chat := range r.chats {
		if !chat.busy && chat.timer != nil {
			r.scheduleIdleLocked(id, chat)
		}
	}
}

func (r *CLIRunner) scheduleIdleLocked(chatID string, chat *chatProcess) {
	if chat.timer != nil {
		chat.timer.Stop()
	}
	idle := r.IdleTimeout
	if idle <= 0 {
		idle = defaultAgentIdleTimeout
	}
	chat.deadline = chat.idleSince.Add(idle)
	chat.timer = time.AfterFunc(time.Until(chat.deadline), func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		// A stopped timer callback may already be waiting for the lock.
		if r.chats[chatID] == chat && !chat.busy && !time.Now().Before(chat.deadline) {
			delete(r.chats, chatID)
			chat.cancel()
		}
	})
}

func (r *CLIRunner) reserve(request AgentRequest) (*chatProcess, error) {
	if !request.Backend.Native() {
		return nil, fmt.Errorf("unsupported native agent backend")
	}
	proxyEnvironment, err := netproxy.Environment([]string{})
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, fmt.Errorf("agent runner is closed")
	}
	if r.chats == nil {
		r.chats = make(map[string]*chatProcess)
	}
	chat := r.chats[request.ChatID]
	mcp := requestMCP(request)
	if chat != nil {
		if chat.busy && chat.ctx.Err() == nil {
			return nil, fmt.Errorf("chat already has a running turn")
		}
		if chat.timer != nil {
			chat.timer.Stop()
		}
		dead := false
		if chat.process != nil {
			select {
			case <-chat.process.done:
				dead = true
			default:
			}
		}
		if dead || chat.ctx.Err() != nil || chat.backend != request.Backend || chat.binary != request.Binary || chat.directory != request.WorkingDirectory || chat.summaryOnly != request.SummaryOnly || chat.notesOnly != request.NotesOnly || chat.stageReadOnly != request.StageReadOnly || chat.systemPrompt != request.SystemPrompt || chat.mcp != mcp || chat.libraryRevision != libraryRuntimeKey(request) || !slices.Equal(chat.writableDirectories, request.WritableDirectories) || !slices.Equal(chat.proxyEnvironment, proxyEnvironment) {
			// A stopped or reconfigured chat can reserve a new turn immediately.
			// Its CLI will still wait for the old process slot to be released.
			chat.cancel()
			chat = nil
		}
	}
	if chat == nil {
		ctx, cancel := context.WithCancel(context.Background())
		chat = &chatProcess{backend: request.Backend, binary: request.Binary, directory: request.WorkingDirectory, writableDirectories: slices.Clone(request.WritableDirectories), proxyEnvironment: proxyEnvironment, ctx: ctx, cancel: cancel}
		chat.summaryOnly, chat.notesOnly = request.SummaryOnly, request.NotesOnly
		chat.stageReadOnly, chat.systemPrompt = request.StageReadOnly, request.SystemPrompt
		chat.mcp = mcp
		chat.libraryRevision = libraryRuntimeKey(request)
		r.chats[request.ChatID] = chat
	}
	chat.busy = true
	r.runs.Add(1)
	return chat, nil
}

// Stop cancels the persistent provider process for a chat. It is deliberately
// separate from Run's request context so the web stop action can terminate a
// turn without waiting for the CLI to finish reaping its children.
func (r *CLIRunner) Stop(chatID string) {
	r.mu.Lock()
	chat := r.chats[chatID]
	r.mu.Unlock()
	if chat != nil {
		chat.cancel()
	}
}

func (r *CLIRunner) release(chatID string, chat *chatProcess, reusable bool) {
	r.mu.Lock()
	chat.busy = false
	if chat.process != nil {
		select {
		case <-chat.process.done:
			reusable = false
		default:
		}
	}
	if r.closed || !reusable || chat.ctx.Err() != nil {
		if r.chats[chatID] == chat {
			delete(r.chats, chatID)
		}
		chat.cancel()
	} else {
		chat.idleSince = time.Now()
		r.scheduleIdleLocked(chatID, chat)
	}
	stopped := chat.ctx.Err() != nil
	r.mu.Unlock()
	if stopped && chat.process != nil {
		<-chat.process.done
	}
	r.runs.Done()
}

func (r *CLIRunner) Run(ctx context.Context, request AgentRequest, emit func(AgentEvent) error) (AgentResult, error) {
	if err := validateLibrarySkillRequest(request); err != nil {
		return AgentResult{}, err
	}
	if err := validateMeetingNotesRequest(request); err != nil {
		return AgentResult{}, err
	}
	command, err := chatmodel.ParseGoalCommand(request.Prompt)
	if err != nil {
		return AgentResult{}, err
	}
	if command != nil {
		if len(request.Attachments) > 0 {
			return AgentResult{}, fmt.Errorf("Goal commands do not accept attachments")
		}
		// Historical file hints must not turn a local slash command into a prompt.
		request.Files = nil
		request.Prompt = "/goal"
		if command.Action == "clear" {
			request.Prompt += " clear"
		} else if command.Action == "set" {
			request.Prompt += " " + command.Objective
		}
	}
	if slash := chatmodel.ParseSlashCommand(request.Prompt); slash != nil {
		if len(request.Attachments) > 0 {
			return AgentResult{}, fmt.Errorf("Agent commands do not accept attachments")
		}
		request.Files = nil
		request.Prompt = "/" + slash.Name
		if slash.Arguments != "" {
			request.Prompt += " " + slash.Arguments
		}
	}
	if (len(request.Prompt) == 0 && len(request.Attachments) == 0) || len(request.Prompt) > chatmodel.MaxMessageBytes {
		return AgentResult{}, fmt.Errorf("message must be nonempty and at most 128 KB")
	}
	if !request.Backend.Native() {
		return AgentResult{}, fmt.Errorf("unsupported agent backend")
	}
	if err := chatmodel.ValidatePermissionMode(request.Backend, request.PermissionMode); err != nil {
		return AgentResult{}, err
	}
	if !chatmodel.ValidID(request.ChatID) {
		return AgentResult{}, fmt.Errorf("invalid chat ID")
	}
	if err := chatmodel.ValidateCodexOptions(chatmodel.CodexOptions{Model: request.Model, ReasoningEffort: request.ReasoningEffort}); err != nil {
		return AgentResult{}, err
	}
	if request.Backend == chatmodel.BackendClaude {
		if err := chatmodel.ValidateClaudeEffort(request.ReasoningEffort); err != nil {
			return AgentResult{}, err
		}
	}
	if request.NativeSessionID != "" && !chatmodel.ValidID(request.NativeSessionID) {
		return AgentResult{}, fmt.Errorf("invalid provider session ID")
	}
	// Application-owned commands are expanded per request, after validating the
	// user's input and before native slash routing. No CLI skill is installed.
	request.Prompt, err = builtinskills.Expand(request.Prompt)
	if err != nil {
		return AgentResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return AgentResult{}, contextError(ctx)
	}
	if emit == nil {
		emit = func(AgentEvent) error { return nil }
	}
	directory, err := WorkingDirectory(request.WorkingDirectory)
	if err != nil {
		return AgentResult{}, err
	}
	request.WorkingDirectory = directory
	request.WritableDirectories = slices.Clone(request.WritableDirectories)
	for i, path := range request.WritableDirectories {
		request.WritableDirectories[i], err = WorkingDirectory(path)
		if err != nil {
			return AgentResult{}, fmt.Errorf("agent writable directory: %w", err)
		}
	}
	chat, err := r.reserve(request)
	if err != nil {
		return AgentResult{}, err
	}
	reusable := false
	defer func() { r.release(request.ChatID, chat, reusable && !request.ReapAfterTurn) }()
	// Register cancellation before starting the provider, not after it has
	// started. Detach successful reusable processes before releasing them.
	stop := context.AfterFunc(ctx, chat.cancel)
	defer stop()
	if err := r.startReservedProcess(ctx, chat, request); err != nil {
		if ctx.Err() != nil {
			return AgentResult{}, contextError(ctx)
		}
		return AgentResult{}, err
	}
	var result AgentResult
	if request.Backend == chatmodel.BackendClaude {
		result, err, reusable = chat.process.runClaude(ctx, request, emit)
	} else {
		result, err, reusable = chat.process.runCodex(ctx, request, emit)
	}
	if err == nil && request.NotesOnly && !request.ephemeralMeetingSession() && ctx.Err() == nil {
		// A successful protocol result can precede flushing the native transcript.
		// The persistent notes result is read from that file; let the CLI exit
		// normally on EOF before release enforces process-group cleanup.
		_ = chat.process.stdin.Close()
		flush := time.NewTimer(time.Second)
		defer flush.Stop()
		select {
		case <-chat.process.done:
		case <-flush.C:
		case <-ctx.Done():
		}
	}
	if ctx.Err() != nil {
		return result, contextError(ctx)
	}
	return result, err
}

func (r *CLIRunner) startReservedProcess(ctx context.Context, chat *chatProcess, request AgentRequest) error {
	if chat.process != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		return chat.ctx.Err()
	}
	chatID := request.ChatID
	slot, err := r.acquireProcessSlot(ctx, chat, chatID)
	if err != nil {
		return err
	}
	process, err := startAgentProcess(chat.ctx, request)
	if err != nil {
		r.mu.Lock()
		r.releaseProcessSlotLocked(chatID, slot)
		r.mu.Unlock()
		return err
	}
	r.watchProcess(chatID, chat, slot, process)
	return nil
}

func (r *CLIRunner) watchProcess(chatID string, chat *chatProcess, slot chan struct{}, process *agentProcess) {
	r.mu.Lock()
	chat.process = process
	r.processes.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.processes.Done()
		<-process.done
		r.mu.Lock()
		defer r.mu.Unlock()
		r.releaseProcessSlotLocked(chatID, slot)
		if r.chats[chatID] == chat && !chat.busy {
			if chat.timer != nil {
				chat.timer.Stop()
			}
			delete(r.chats, chatID)
			chat.cancel()
		}
	}()
}

func (r *CLIRunner) acquireProcessSlot(ctx context.Context, chat *chatProcess, chatID string) (chan struct{}, error) {
	for {
		r.mu.Lock()
		// Check cancellation and claim the slot under the same lock as reserve.
		// A canceled, detached reservation must not start behind a newer turn.
		if err := ctx.Err(); err != nil {
			r.mu.Unlock()
			return nil, err
		}
		if err := chat.ctx.Err(); err != nil {
			r.mu.Unlock()
			return nil, err
		}
		previous := r.processSlots[chatID]
		if previous == nil {
			if r.processSlots == nil {
				r.processSlots = make(map[string]chan struct{})
			}
			slot := make(chan struct{})
			r.processSlots[chatID] = slot
			r.mu.Unlock()
			return slot, nil
		}
		r.mu.Unlock()
		// Same-chat replacements (including prompt and MCP changes) can resume
		// the same native session. Wait for its writer and private files to be
		// cleaned up. A canceled waiter never takes ownership of this barrier.
		select {
		case <-previous:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-chat.ctx.Done():
			return nil, chat.ctx.Err()
		}
	}
}

func (r *CLIRunner) releaseProcessSlotLocked(chatID string, slot chan struct{}) {
	delete(r.processSlots, chatID)
	close(slot)
}

func (r *CLIRunner) Close() error {
	r.mu.Lock()
	r.closed = true
	if r.catalogCancel != nil {
		r.catalogCancel()
	}
	if r.permissionCancel != nil {
		r.permissionCancel()
	}
	for _, chat := range r.chats {
		if chat.timer != nil {
			chat.timer.Stop()
		}
		chat.cancel()
	}
	r.chats = make(map[string]*chatProcess)
	r.mu.Unlock()
	r.runs.Wait()
	// Include processes already removed by an idle timer but still being reaped.
	r.processes.Wait()
	return nil
}

// Each provider has its own protocol state, but shares the pipe transport.
// Only one turn owns these fields at a time; process termination is concurrent.
type agentProcess struct {
	cmd                 *exec.Cmd
	stdin               io.WriteCloser
	messages            chan map[string]any
	done                chan struct{}
	ctx                 context.Context
	stderr              synchronizedBuffer
	waitErr             error
	initialized         bool
	claudeGoalSupported bool
	codexNotesOnly      bool
	codexModelReceiver  string // verified once when this native thread is opened
	codexPlanning       bool
	codexPlanningEpoch  uint64
	codexResumePlanning *codexPlanningState
	codexRestrictWrites func()
	codexHostPlanning   func(bool)
	claudeCommands      []chatmodel.SlashCommand
	library             *agentLibrary
	sessionID           string
	model               string
	selectedModel       string
	effort              string
	nextID              int
	queued              []map[string]any
	permissionMode      string
	approve             chatmodel.ApprovalHandler
	// Replaces both waits of a finished Claude turn for its tasks; tests shorten them.
	taskWait time.Duration
	// A steering request writes while the turn that owns the process reads.
	writeMu       sync.Mutex
	steerMu       sync.Mutex
	steerActive   bool
	steerAppTurn  string
	steerTurn     string
	steerThread   string
	steerSeq      int
	steerWaiters  map[string]steerWaiter
	steerPending  []pendingSteer
	steerRejected []string
}

// claudePromptTempBase uses the test runner's owned scratch space when present.
// Outside that wrapper each provider process gets its own OS temp directory.
func claudePromptTempBase() (base string, wrapped bool, err error) {
	base, err = filepath.Abs(os.TempDir())
	if err != nil {
		return "", false, err
	}
	run := os.Getenv("SPOOL_RUN_ROOT")
	return base, filepath.IsAbs(run) && base == filepath.Join(run, "tmp"), nil
}

func claudeAppendPromptFile(ctx context.Context, prompt string) (string, func(), error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	directory, err := claudePromptScratchDir()
	if err != nil {
		return "", nil, fmt.Errorf("create private Claude system prompt directory: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(directory) }
	path := filepath.Join(directory, "append-system-prompt.txt")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		_, writeErr := file.WriteString(prompt)
		err = errors.Join(writeErr, file.Close())
	}
	if err != nil {
		cleanup()
		return "", nil, fmt.Errorf("write Claude system prompt file: %w", err)
	}
	if err := ctx.Err(); err != nil {
		cleanup()
		return "", nil, err
	}
	return path, cleanup, nil
}

func startAgentProcess(ctx context.Context, request AgentRequest) (*agentProcess, error) {
	if err := validateMeetingNotesRequest(request); err != nil {
		return nil, err
	}
	if request.StageReadOnly && request.Backend != chatmodel.BackendCodex && !request.NotesOnly {
		return nil, fmt.Errorf("unsupported_bot_policy: this backend has no verified read-only review policy")
	}
	var startupFiles []func()
	cleanupStartupFiles := func() {
		for _, cleanup := range startupFiles {
			cleanup()
		}
	}
	started := false
	defer func() {
		if !started {
			cleanupStartupFiles()
		}
	}()
	mcp := requestMCP(request)
	if err := validateMCP(mcp); err != nil {
		return nil, err
	}
	resources, cleanup, err := prepareAgentLibrary(ctx, request)
	if err != nil {
		return nil, err
	}
	startupFiles = append(startupFiles, cleanup)
	args := []string{"app-server", "--listen", "stdio://", "--config", "sandbox_workspace_write.network_access=false"}
	if request.MeetingReceiver != "" {
		args = append(args, "--config", `openai_base_url="`+request.MeetingReceiver+`"`)
	}
	if request.Backend == chatmodel.BackendClaude {
		args = []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--include-partial-messages"}
		if request.NotesOnly {
			args = append(args, "--permission-mode", claudeNotesPermissionMode, "--permission-prompts", "none",
				"--safe-mode", "--tools", "", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`,
				"--disable-slash-commands", "--settings", `{"disableAllHooks":true}`, "--system-prompt", request.SystemPrompt)
		} else {
			args = append(args, "--permission-mode", "acceptEdits", "--permission-prompts", "host", "--allow-dangerously-skip-permissions")
			if !request.SummaryOnly {
				// 仅选择 host 不会建立审批通道；显式使用 stdio 才会收到 can_use_tool。
				args = append(args, "--permission-prompt-tool", "stdio")
			}
		}
		for _, directory := range request.WritableDirectories {
			args = append(args, "--add-dir", directory)
		}
		if request.NativeSessionID != "" {
			args = append(args, "--resume", request.NativeSessionID)
		}
		if request.SummaryOnly {
			args = append(args, "--tools", "", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`, "--disable-slash-commands", "--no-session-persistence")
			args = append(args, "--system-prompt", request.SystemPrompt)
		}
		if request.ephemeralMeetingSession() {
			args = append(args, "--no-session-persistence")
		}
		if !request.SummaryOnly && !request.NotesOnly && request.SystemPrompt != "" {
			path, cleanup, err := claudeAppendPromptFile(ctx, request.SystemPrompt)
			if err != nil {
				return nil, err
			}
			startupFiles = append(startupFiles, cleanup)
			args = append(args, "--append-system-prompt-file", path)
		}
		if resources != nil {
			for _, plugin := range resources.plugins {
				args = append(args, "--plugin-dir", plugin)
			}
		}
		if mcp != (MCPServer{}) || resources != nil && len(resources.servers) != 0 {
			var path string
			var cleanup func()
			var err error
			if resources != nil && len(resources.servers) != 0 {
				path, cleanup, err = claudeLibraryMCPConfig(mcp, resources)
			} else {
				path, cleanup, err = claudeMCPConfig(mcp)
			}
			if err != nil {
				return nil, err
			}
			startupFiles = append(startupFiles, cleanup)
			args = append(args, "--mcp-config", path)
		}
	}
	cmd := exec.CommandContext(ctx, request.Binary, args...)
	cmd.Dir = request.WorkingDirectory
	configureAgentCommand(cmd)
	env, err := netproxy.Environment(cmd.Environ())
	if err != nil {
		return nil, err
	}
	cmd.Env = slices.DeleteFunc(env, func(value string) bool { return strings.HasPrefix(value, "SPOOL_AGENT_MCP_AUTHORIZATION=") })
	if mcp != (MCPServer{}) {
		if request.Backend == chatmodel.BackendCodex {
			cmd.Env = append(cmd.Env, "SPOOL_AGENT_MCP_AUTHORIZATION=Bearer "+mcp.Token)
		} else if !slices.ContainsFunc(cmd.Env, func(value string) bool { return strings.HasPrefix(value, "MCP_TOOL_TIMEOUT=") }) {
			cmd.Env = append(cmd.Env, "MCP_TOOL_TIMEOUT=250000")
		}
	}
	if resources != nil {
		cmd.Env = append(cmd.Env, resources.headerEnv...)
	}
	cmd.WaitDelay = agentExitGracePeriod
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	reader, writer := io.Pipe()
	claude := request.Backend == chatmodel.BackendClaude
	capacity := 256
	if claude {
		capacity = maxApprovalBacklog
	}
	process := &agentProcess{cmd: cmd, stdin: stdin, messages: make(chan map[string]any, capacity), done: make(chan struct{}), ctx: ctx, library: resources}
	process.stderr.buffer.limit = maxStderrBytes
	cmd.Stdout = writer
	cmd.Stderr = &process.stderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = reader.Close()
		_ = writer.Close()
		return nil, fmt.Errorf("start %s CLI: %w", request.Backend.Label(), err)
	}
	started = true
	readDone := make(chan error, 1)
	go func() {
		defer close(process.messages)
		defer reader.Close()
		err := readJSONLines(reader, func(line []byte) error {
			var message map[string]any
			if err := json.Unmarshal(line, &message); err != nil {
				return nil
			}
			if claude {
				// 钩子确认属于进程，而不是某个用户轮次。CLI 空闲时也可以自动唤醒。
				var err error
				message, err = process.receiveClaudeTaskHook(message)
				if message == nil || err != nil {
					return err
				}
				select {
				case process.messages <- message:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				default:
					// 无消费方时不能堵在旧消息上，导致后续钩子等待超时。
					return fmt.Errorf("too many unread Claude CLI events")
				}
			}
			select {
			case process.messages <- message:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		if err != nil {
			// A failed read cannot leave a process stuck on stdout.
			if cmd.Cancel != nil {
				_ = cmd.Cancel()
			} else {
				_ = cmd.Process.Kill()
			}
		}
		readDone <- err
	}()
	go func() {
		waitErr := cmd.Wait()
		_ = writer.Close()
		readErr := <-readDone
		// Reap tool children even when the parent CLI exits on its own.
		if cmd.Cancel != nil {
			_ = cmd.Cancel()
		} else {
			_ = cmd.Process.Kill()
		}
		_ = stdin.Close()
		process.waitErr = errors.Join(waitErr, readErr)
		// The file-backed Claude arguments belong to the reusable process,
		// not to an individual turn. Remove them before reporting process exit.
		cleanupStartupFiles()
		close(process.done)
	}()
	return process, nil
}

func (p *agentProcess) write(value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_, err = fmt.Fprintf(p.stdin, "%s\n", data)
	return err
}

func (p *agentProcess) read(ctx context.Context) (map[string]any, error) {
	select {
	case <-ctx.Done():
		return nil, contextError(ctx)
	case <-p.ctx.Done():
		return nil, contextError(p.ctx)
	case value, ok := <-p.messages:
		if !ok {
			<-p.done
			if p.waitErr != nil {
				return nil, processError("Agent CLI", p.waitErr, p.stderr.String())
			}
			return nil, fmt.Errorf("agent CLI exited before completing its turn")
		}
		return value, nil
	}
}

type synchronizedBuffer struct {
	mu     sync.Mutex
	buffer limitedBuffer
}

func (b *synchronizedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(data)
}

func (b *synchronizedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}
