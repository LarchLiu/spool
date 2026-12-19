package agent

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

func TestDSHHostPlanningDoesNotWaitForRendering(t *testing.T) {
	fixture := newDSHFixture(t)
	client := fixture.client(t)
	id := "session-independent-planning"
	stream, err := client.open(t.Context(), "session/follow", dshArgs(map[string]any{"address": map[string]any{"kind": "session", "sessionId": id}, "maxMessages": 1000}))
	if err != nil {
		t.Fatal(err)
	}
	var opening dshFollowFrame
	if err := stream.next(t.Context(), &opening); err != nil {
		t.Fatal(err)
	}
	states := make(chan bool, 8)
	planning := newDSHHostPlanning(AgentRequest{SetHostPlanning: func(value bool) { states <- value }}, opening.Cursor, false, false)
	defer planning.close()
	_, stop := startDSHFollowReader(stream, planning.observe)
	defer stop()
	if <-states {
		t.Fatal("initial state must permit writes")
	}
	// 不消费渲染通道；规划限制仍必须即时同步并按原生顺序解除。
	fixture.publish(id, []dshRecord{
		dshTestRecord(0, "turn/start", `{"turn":0}`),
		dshTestRecord(1, "plan/mode", `{"active":true}`),
		dshTestRecord(2, "plan/mode", `{"active":false}`),
		dshTestRecord(3, "permission/preset", `{"preset":"read-only"}`),
		dshTestRecord(4, "permission/preset", `{"preset":" "}`),
	})
	for _, want := range []bool{true, false, true} {
		select {
		case got := <-states:
			if got != want {
				t.Fatalf("planning=%v, want %v", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("planning callback waited for the blocked rendering consumer")
		}
	}
	select {
	case value := <-states:
		t.Fatalf("empty permission preset changed planning to %v", value)
	default:
	}
}

func TestDSHHostPlanningDisconnectFailsClosed(t *testing.T) {
	states := []bool{}
	planning := newDSHHostPlanning(AgentRequest{SetHostPlanning: func(value bool) { states = append(states, value) }}, -1, false, false)
	planning.observe(dshFollowIncoming{err: errors.New("disconnected")})
	if len(states) != 2 || states[0] || !states[1] {
		t.Fatalf("disconnect did not restrict host writes: %v", states)
	}
	planning.close()
	planning.observe(dshFollowIncoming{frame: dshFollowFrame{Type: "event", Event: dshTestRecord(0, "plan/mode", `{"active":false}`).Event}})
	if len(states) != 2 {
		t.Fatal("ended observer changed the grant")
	}
}

func TestDSHLibraryLargeCatalogUsesPagedDiscovery(t *testing.T) {
	skills := make([]library.Entry, 20)
	for i := range skills {
		skills[i] = testDSHLibrarySkillEntry(t, chatmodel.NewID(), "large-catalog", "private-body", true, true)
		skills[i].Description = strings.Repeat("界", 1300)
	}
	if err := ValidateDSHLibraryRuntime(library.Runtime{Skills: skills}); err != nil {
		t.Fatal(err)
	}
	for _, prompt := range []string{"hello", "/library:" + skills[0].ID + " inspect"} {
		wrapped, err := dshLibraryPrompt(AgentRequest{Prompt: prompt, Library: library.Runtime{Skills: skills}})
		if err != nil {
			t.Fatal(err)
		}
		if len(wrapped) > 64<<10 || !strings.Contains(wrapped, `"source":"library.skills"`) || strings.Contains(wrapped, "private-body") {
			t.Fatalf("large catalog was not bounded or leaked instructions: %d bytes", len(wrapped))
		}
		if stripDSHLibraryPrompt(wrapped) != prompt {
			t.Fatal("large catalog changed the user message")
		}
		if strings.HasPrefix(prompt, "/library:") && !strings.Contains(wrapped, skills[0].Revision) {
			t.Fatal("explicit Skill revision was lost in paginated metadata")
		}
	}
}

func TestDSHRequestReleasedAndLibraryDispatchUsesActiveBackend(t *testing.T) {
	dsh := NewDSHRunner()
	t.Cleanup(func() { _ = dsh.Close() })
	id := chatmodel.NewID()
	skill := testDSHLibrarySkillEntry(t, chatmodel.NewID(), "dispatch-skill", "body", true, true)
	request := AgentRequest{ChatID: id, Backend: chatmodel.BackendDSH, Prompt: "inspect", Library: library.Runtime{Skills: []library.Entry{skill}}, MCP: &MCPServer{URL: "http://127.0.0.1:1/mcp", Token: "private-token"}, BeforeTranscript: func(context.Context) error { return nil }}
	chat, _, release, err := dsh.reserve(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if chat.request.MCP != nil || len(chat.request.Library.Skills) != 0 || chat.request.BeforeTranscript != nil {
		t.Fatal("released chat retained credentials, Skill bodies or callbacks")
	}
	directory := t.TempDir()
	acp := &ACPRunner{chats: map[string]*acpChat{id: {busy: true, process: &acpProcess{ctx: t.Context(), done: make(chan struct{}), library: &agentLibrary{skills: map[string]library.Entry{filepath.Join(directory, "SKILL.md"): skill}}}}}}
	runner := &Runner{DSH: dsh, ACP: acp, chats: map[string]*runnerChat{id: {backend: chatmodel.Backend("acp:fixture"), busy: true}}}
	got, err := runner.LibrarySkillDirectory(id, skill.ID, skill.Revision)
	if err != nil || got != directory {
		t.Fatalf("historical DSH chat intercepted active ACP Skill: %q %v", got, err)
	}
}

func TestDSHMCPSessionDisconnectedSyncRequiresConfirmedUnmount(t *testing.T) {
	for _, failUnmount := range []bool{false, true} {
		t.Run(map[bool]string{false: "confirmed", true: "unverified"}[failUnmount], func(t *testing.T) {
			fixture := newDSHMCPSessionFixture(t)
			runner := fixture.runner(t, true)
			id := chatmodel.NewID()
			fixture.mu.Lock()
			fixture.syncErr = &DSHMCPBridgeError{Code: "mount_timeout", Message: "partial mount"}
			if failUnmount {
				fixture.unmountErr = &DSHMCPBridgeError{Code: "cleanup_unverified", Message: "helper still alive"}
			}
			fixture.beforeBridge = func(call dshMCPSessionBridgeCall) {
				if call.Action == "sync" {
					runner.host.client.fail(errors.New("mux disconnected after partial mount"))
				}
			}
			fixture.mu.Unlock()
			_, err := runner.Run(t.Context(), AgentRequest{ChatID: id, Backend: chatmodel.BackendDSH, WorkingDirectory: fixture.base.cwd, Prompt: "hello", MCP: &MCPServer{URL: "http://127.0.0.1:1/mcp", Token: "secret"}}, nil)
			if err == nil {
				t.Fatal("expected sync failure")
			}
			fixture.mu.Lock()
			unmounted := false
			for _, call := range fixture.calls {
				unmounted = unmounted || call.Action == "unmount"
			}
			fixture.mu.Unlock()
			if !unmounted {
				t.Fatal("disconnected mux suppressed HTTP cleanup")
			}
			runner.mu.Lock()
			chat := runner.chats[id]
			mounted, cleanup := chat.mcpMounted, runner.bridgeCleanupErr[chat.session]
			runner.mu.Unlock()
			if mounted != failUnmount || (cleanup != nil) != failUnmount {
				t.Fatalf("cleanup certainty lost: mounted=%v cleanup=%v", mounted, cleanup)
			}
		})
	}
}

func TestDSHMCPUnmountBudgetIncludesQueuedStartup(t *testing.T) {
	if got := dshBridgeCleanupTimeout([]DSHMCPServerSpec{{}, {StartupTimeoutMs: 20000, CloseTimeoutMs: 3000}}); got < 38*time.Second+dshBridgeDefaultCallTimeout {
		t.Fatalf("unmount deadline omits pending serialized startup: %v", got)
	}
	fixture := newDSHMCPSessionFixture(t)
	runner := fixture.runner(t, true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	syncStarted, cleanupStarted, finish := make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-finish:
		default:
			close(finish)
		}
	}()
	fixture.mu.Lock()
	fixture.beforeBridge = func(call dshMCPSessionBridgeCall) {
		switch call.Action {
		case "sync":
			close(syncStarted)
			<-finish
		case "unmount":
			close(cleanupStarted)
			<-finish
		}
	}
	fixture.mu.Unlock()
	id := chatmodel.NewID()
	done := make(chan error, 1)
	go func() {
		_, err := runner.Run(ctx, AgentRequest{ChatID: id, Backend: chatmodel.BackendDSH, WorkingDirectory: fixture.base.cwd, Prompt: "hello", MCP: &MCPServer{URL: "http://127.0.0.1:1/mcp", Token: "secret"}}, nil)
		done <- err
	}()
	select {
	case <-syncStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("sync did not start")
	}
	cancel()
	select {
	case <-cleanupStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("cleanup did not queue after cancellation")
	}
	close(finish)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected canceled sync")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued cleanup did not finish")
	}
	snapshot := runner.Snapshot(id)
	if snapshot.Cleanup != "" || snapshot.Status == "unavailable" {
		t.Fatalf("confirmed queued unmount permanently fenced chat: %+v", snapshot)
	}
}
