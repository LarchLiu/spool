package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
	"spool/internal/testutil/agentfixture"
	"spool/sdk/acp"
)

func acpPublicFixture(t *testing.T) (AgentRequest, ACPProfile) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("unsupported ACP process platform")
	}
	fixture := agentfixture.New(t)
	profile := AntigravityProfile(fixture.Binary)
	profile.Args = []string{"--spool-acp-fixture"}
	profile.Env = []string{"HOME=" + fixture.Directory, "SPOOL_TEST_ACP_FEATURES=1"}
	profile.RemoveEnv = []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "DEEPSEEK_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS"}
	return AgentRequest{ChatID: fixture.ID, TurnID: chatmodel.NewID(), Backend: profile.Backend, WorkingDirectory: fixture.Directory, Prompt: "features"}, profile
}

func TestACPPublicPrepareConfigurationAndRun(t *testing.T) {
	request, profile := acpPublicFixture(t)
	runner := acpTestRunner(t, profile)
	request.Model = "provider/模型"
	request.ReasoningEffort = "off"
	request.ConfigOptions = chatmodel.AgentConfigSettings{"actual-speed-id": json.RawMessage("false")}
	state, err := runner.Prepare(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if state.SessionID == "" || !state.Connected || len(state.ConfigOptions) != 3 || state.ConfigOptions[2].CurrentValue.Boolean {
		t.Fatal(state)
	}
	if fixtureCount(t, request, "session/prompt") != 0 || fixtureCount(t, request, "session/new") != 1 {
		t.Fatal("prepare submitted a model prompt")
	}
	public := PublicAgentState(state)
	if public.Status != "ready" || !public.Capabilities.Config || public.ConfigOptions[2].CurrentValue != false {
		t.Fatal(public)
	}
	if runtime.GOOS == "darwin" && public.Cleanup != "process-group-limited" {
		t.Fatal(public)
	}
	request.NativeSessionID = state.SessionID
	result, _ := runACPFixture(t, runner, request)
	if result.Text != "features" || result.SessionID != state.SessionID || fixtureCount(t, request, "initialize") != 1 {
		t.Fatal(result)
	}
}

func TestACPPublicUnsupportedDynamicOptionsNeverPrompt(t *testing.T) {
	for _, change := range []func(*AgentRequest){
		func(r *AgentRequest) { r.Model = "unadvertised-model" },
		func(r *AgentRequest) { r.ReasoningEffort = "unadvertised-effort" },
		func(r *AgentRequest) {
			r.ConfigOptions = chatmodel.AgentConfigSettings{"unadvertised-option": json.RawMessage("false")}
		},
	} {
		request, profile := acpPublicFixture(t)
		change(&request)
		runner := acpTestRunner(t, profile)
		if _, err := runner.Run(t.Context(), request, nil); err == nil {
			t.Fatal("unadvertised configuration was accepted")
		}
		if fixtureCount(t, request, "initialize") != 1 || fixtureCount(t, request, "session/new") != 1 || fixtureCount(t, request, "session/prompt") != 0 {
			t.Fatal("dynamic option validation skipped discovery or submitted a prompt")
		}
	}
}

func TestACPPublicInheritedConfigurationReconcilesBeforePrompt(t *testing.T) {
	for _, test := range []struct {
		name     string
		saved    chatmodel.AgentConfigSettings
		explicit chatmodel.AgentConfigSettings
		invalid  []string
		fast     bool
	}{
		{name: "仅移除失效项并保留false", saved: chatmodel.AgentConfigSettings{"gone": json.RawMessage(`"old"`), "model": json.RawMessage(`"removed"`), "effort": json.RawMessage(`"removed"`), "actual-speed-id": json.RawMessage(`false`)}, invalid: []string{"effort", "gone", "model"}},
		{name: "无效类型只修复继承项", saved: chatmodel.AgentConfigSettings{"actual-speed-id": json.RawMessage(`"invalid"`)}, invalid: []string{"actual-speed-id"}, fast: true},
		{name: "本次有效选择覆盖旧值", saved: chatmodel.AgentConfigSettings{"gone": json.RawMessage(`false`), "actual-speed-id": json.RawMessage(`"invalid"`)}, explicit: chatmodel.AgentConfigSettings{"actual-speed-id": json.RawMessage(`false`)}, invalid: []string{"gone"}},
		{name: "显式空对象不重新应用旧覆盖", saved: chatmodel.AgentConfigSettings{"actual-speed-id": json.RawMessage(`false`)}, explicit: chatmodel.AgentConfigSettings{}, fast: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			request, profile := acpPublicFixture(t)
			request.ConfigDefaults, request.ConfigOptions = test.saved, test.explicit
			called := 0
			request.ReconcileConfig = func(ctx context.Context, invalid []string) error {
				called++
				if ctx.Err() != nil || fixtureCount(t, request, "session/prompt") != 0 {
					t.Fatal("协调必须在有效准入之后、prompt 之前")
				}
				slices.Sort(invalid)
				if !slices.Equal(invalid, test.invalid) {
					t.Fatalf("invalid=%v want=%v", invalid, test.invalid)
				}
				return nil
			}
			runner := acpTestRunner(t, profile)
			result, err := runner.Run(t.Context(), request, nil)
			if err != nil || called != 1 || fixtureCount(t, request, "session/prompt") != 1 {
				t.Fatalf("result=%+v err=%v called=%d", result, err, called)
			}
			if result.ACPState == nil || result.ACPState.ConfigOptions[2].CurrentValue.Boolean != test.fast {
				t.Fatal("有效配置或默认值被误改", result.ACPState)
			}
		})
	}
}

func TestACPPublicInheritedConfigurationDoesNotHideExplicitOrProfileErrors(t *testing.T) {
	for _, profileError := range []bool{false, true} {
		t.Run(fmt.Sprint(profileError), func(t *testing.T) {
			request, profile := acpPublicFixture(t)
			request.ConfigDefaults = chatmodel.AgentConfigSettings{"gone": json.RawMessage(`false`)}
			if profileError {
				profile.SessionConfig = []acp.ConfigSetting{{ConfigID: "gone", Value: acp.BooleanValue(false)}}
			} else {
				request.ConfigOptions = chatmodel.AgentConfigSettings{"actual-speed-id": json.RawMessage(`"invalid"`)}
			}
			request.ReconcileConfig = func(context.Context, []string) error { t.Fatal("失败配置不能提交协调结果"); return nil }
			if _, err := acpTestRunner(t, profile).Run(t.Context(), request, nil); err == nil || fixtureCount(t, request, "session/prompt") != 0 {
				t.Fatal("显式配置/profile 校验被放宽", err)
			}
		})
	}
}

func TestACPPublicConfigurationReconciliationFailureNeverPrompts(t *testing.T) {
	for _, phase := range []string{"admission", "storage", "cancel", "prepare-operation"} {
		t.Run(phase, func(t *testing.T) {
			request, profile := acpPublicFixture(t)
			request.ConfigDefaults = chatmodel.AgentConfigSettings{"gone": json.RawMessage(`false`)}
			denied := errors.New("configuration write denied")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			called := 0
			request.ReconcileConfig = func(context.Context, []string) error {
				called++
				if phase == "cancel" {
					cancel()
					return nil
				}
				return denied
			}
			if phase == "admission" {
				request.BeforeTranscript = func(context.Context) error { return denied }
			}
			if phase == "prepare-operation" {
				request.prepareOnly = true
				request.acpOperation = func(context.Context, *acpProcess) error { return denied }
			}
			_, err := acpTestRunner(t, profile).Run(ctx, request, nil)
			if err == nil || fixtureCount(t, request, "session/prompt") != 0 {
				t.Fatal("失败或取消后提交了 prompt", err)
			}
			if (phase == "admission" || phase == "prepare-operation") && called != 0 {
				t.Fatal("准入/Prepare 操作失败前提前提交了配置")
			}
		})
	}
}

func TestACPPublicAnonymousSegmentsKeepOriginalTurnAcrossReuse(t *testing.T) {
	request, profile := acpPublicFixture(t)
	runner := acpTestRunner(t, profile)
	log := &acpObservedLog{}
	if err := runner.SetChatHooks(request.ChatID, ACPChatHooks{OnEvent: log.emit}); err != nil {
		t.Fatal(err)
	}
	request.Prompt = "first"
	firstID := request.TurnID
	first, _ := runACPFixture(t, runner, request)
	request.NativeSessionID = first.SessionID
	request.TurnID, request.Prompt = chatmodel.NewID(), "second"
	second, _ := runACPFixture(t, runner, request)
	if first.Text != "Hello first tail" || second.Text != "Hello second tail" || fixtureCount(t, request, "initialize") != 1 {
		t.Fatal(first, second)
	}
	texts := map[string]string{}
	owners := map[string]string{}
	for _, e := range log.snapshot() {
		if e.Event.Type != "delta" {
			continue
		}
		if e.Event.Part == nil || e.EntityID == "" {
			t.Fatal("missing canonical text", e)
		}
		if previous, known := owners[e.EntityID]; known && previous != e.TurnID {
			t.Fatal("segment changed original owner", e)
		}
		owners[e.EntityID] = e.TurnID
		texts[e.TurnID] += e.Event.Text
	}
	if texts[firstID] != first.Text || texts[request.TurnID] != second.Text || texts[""] != "" {
		t.Fatal("anonymous segments lost their accepted turn", texts)
	}
}

func TestACPPublicAnonymousLateSegmentRemainsOriginal(t *testing.T) {
	log := &acpObservedLog{}
	p, _ := observedProcess(t, ACPChatHooks{OnEvent: log.emit})
	old := observedTurn(p, nil)
	old.request.TurnID = "original-turn"
	subagentUpdate(t, p, "root", `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"first"}}`)
	p.mu.Lock()
	p.observer.mu.Lock()
	p.observer.detachLocked(old)
	p.observer.mu.Unlock()
	p.mu.Unlock()
	old.cancel()
	subagentUpdate(t, p, "root", `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":" late"}}`)
	current := observedTurn(p, nil)
	current.request.TurnID = "next-turn"
	p.mu.Lock()
	events, delivery, err := p.observer.beginFrontLocked(current)
	p.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	<-delivery.previous
	err = p.observer.publish(p.ctx, events)
	p.observer.delivered(delivery)
	if err != nil {
		t.Fatal(err)
	}
	subagentUpdate(t, p, "root", `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"next"}}`)
	ids := map[string]string{}
	for _, e := range log.snapshot() {
		if e.Event.Type != "delta" {
			continue
		}
		ids[e.Event.Text] = e.EntityID
		want := "original-turn"
		if e.Event.Text == "next" {
			want = "next-turn"
		}
		if e.TurnID != want {
			t.Fatal("late segment migrated", e)
		}
	}
	if ids["first"] == "" || ids["first"] != ids[" late"] || ids["first"] == ids["next"] {
		t.Fatal(ids)
	}
	current.cancel()
}

func TestACPPublicAnonymousRunBoundaryPreservesSplitSecret(t *testing.T) {
	log := &acpObservedLog{}
	p, _ := observedProcess(t, ACPChatHooks{OnEvent: log.emit})
	old := observedTurn(p, nil)
	old.request.TurnID = "old-turn"
	subagentUpdate(t, p, "root", `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"safe fixture-"}}`)
	p.mu.Lock()
	p.observer.mu.Lock()
	p.observer.detachLocked(old)
	p.observer.mu.Unlock()
	p.mu.Unlock()
	old.cancel()
	old.finish()
	before := len(log.snapshot())
	current := observedTurn(p, nil)
	current.request.TurnID = "new-turn"
	p.mu.Lock()
	events, delivery, err := p.observer.beginFrontLocked(current)
	p.mu.Unlock()
	if err != nil || len(events) != 1 || events[0].event.Type != "model" || len(log.snapshot()) != before {
		t.Fatal("Run boundary flushed persistent redaction", events, err)
	}
	<-delivery.previous
	err = p.observer.publish(p.ctx, events)
	p.observer.delivered(delivery)
	if err != nil {
		t.Fatal(err)
	}
	subagentUpdate(t, p, "root", `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"secret tail"}}`)
	if current.snapshot().Text != "[redacted] tail" {
		t.Fatal("front view leaked split suffix", current.snapshot())
	}
	ids := map[string]string{}
	for _, e := range log.snapshot() {
		if e.Event.Type != "delta" {
			continue
		}
		if strings.Contains(e.Event.Text, "fixture-") || strings.Contains(e.Event.Text, "secret") || e.Event.Part == nil || strings.Contains(e.Event.Part.Text, "secret") {
			t.Fatal("canonical stream leaked split secret", e)
		}
		ids[e.TurnID] = e.EntityID
	}
	if ids["old-turn"] == "" || ids["new-turn"] == "" || ids["old-turn"] == ids["new-turn"] {
		t.Fatal("Run boundary reused original anonymous identity", ids)
	}
	current.cancel()
}

func TestACPPublicNativeGuardsAndInterfaces(t *testing.T) {
	native := NewCLIRunner()
	t.Cleanup(func() { _ = native.Close() })
	native.ConfigureBinaries(map[chatmodel.Backend]string{chatmodel.BackendAntigravity: "/bin/sh"})
	if _, err := native.Binary(chatmodel.BackendAntigravity); err == nil {
		t.Fatal("ACP fell through native binary override")
	}
	if _, err := native.Run(t.Context(), AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendAntigravity, Prompt: "hello"}, nil); err == nil {
		t.Fatal("ACP fell through native Run")
	}
	if _, err := native.ForkNativeSession(t.Context(), AgentRequest{Backend: chatmodel.BackendAntigravity, NativeSessionID: chatmodel.NewID()}); err == nil {
		t.Fatal("ACP fell through native fork")
	}
	r := NewRunner(native, nil)
	if _, err := r.Binary("acp:missing"); err == nil {
		t.Fatal("unknown profile was accepted")
	}
	var _ AgentRunner = r
	var _ SessionRenamer = r
	var _ SessionArchiver = r
	var _ SessionDeleter = r
	var _ interface {
		Steer(context.Context, SteerRequest) error
	} = r
	var _ interface {
		ForkNativeSession(context.Context, AgentRequest) (ForkedSession, error)
	} = r
}

func TestACPPublicNativeTranscriptAndConversionGuards(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "session.jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	backend := chatmodel.BackendAntigravity
	if _, err := OpenSessionTranscript(backend, path); !errors.Is(err, errNativeSessionAddress) {
		t.Fatal("ACP opened a native transcript", err)
	}
	if _, err := ResolveSessionTranscriptPath(backend, path); !errors.Is(err, errNativeSessionAddress) {
		t.Fatal("ACP resolved a native transcript", err)
	}
	if _, err := FindSessionTranscript(backend, path, directory); !errors.Is(err, errNativeSessionAddress) {
		t.Fatal("ACP searched native history", err)
	}
	if _, err := SessionTranscriptRoot(backend); !errors.Is(err, errNativeSessionAddress) {
		t.Fatal("ACP selected a provider home", err)
	}
	if _, err := nativeSessionHome(backend); err == nil {
		t.Fatal("ACP selected default Codex home")
	}
	if IsStandardSessionTranscript(backend, "session", path) {
		t.Fatal("ACP was labeled as native")
	}
	if _, err := ParseSessionTranscript(backend, path); err == nil {
		t.Fatal("ACP parsed native history")
	}
	if _, err := ReadSessionTurnAt(backend, nil, NativeTurn{}); err == nil {
		t.Fatal("ACP read native turn offsets")
	}
	for _, pair := range [][2]chatmodel.Backend{{chatmodel.BackendCodex, backend}, {backend, chatmodel.BackendClaude}} {
		if _, err := ConvertSession(pair[0], pair[1], path, directory, ""); err == nil {
			t.Fatal("ACP crossed public native conversion")
		}
		transcript := &SessionTranscript{backend: pair[0]}
		if _, err := transcript.Convert(t.Context(), pair[1], directory, ""); err == nil {
			t.Fatal("ACP crossed handle native conversion")
		}
	}
}

func TestACPPublicUnknownCapabilitiesAndBoolean(t *testing.T) {
	state := PublicAgentState(nil)
	if state.ConfigOptions == nil || state.Connected || state.Capabilities != (chatmodel.AgentCapabilities{}) {
		t.Fatal(state)
	}
	snapshot := &ACPStateSnapshot{Connected: true, Capabilities: chatmodel.AgentCapabilities{Config: true}, ConfigOptions: []acp.ConfigOption{
		{ID: "fast", Name: "Fast", Description: "Speed setting", Type: "boolean", CurrentValue: acp.BooleanValue(false), Meta: json.RawMessage(`{"private":"secret"}`)},
		{ID: "model", Name: "Model", Type: "select", CurrentValue: acp.SelectValue("one"), Options: &acp.SelectOptions{Groups: []acp.SelectGroup{{Name: "Models", Group: "m", Options: []acp.SelectOption{{Value: "one", Name: "One"}}}}}},
	}}
	public := PublicAgentState(snapshot)
	body, _ := json.Marshal(public)
	if public.ConfigOptions[0].CurrentValue != false || public.ConfigOptions[0].Description != "Speed setting" || public.ConfigOptions[1].Options[0].Group != "Models" || strings.Contains(string(body), "secret") {
		t.Fatal(string(body))
	}
	public.ConfigOptions[1].Options[0].Name = "Changed"
	if snapshot.ConfigOptions[1].Options.Groups[0].Options[0].Name != "One" {
		t.Fatal("public state was mutable")
	}
	snapshot.ConfigOptions = nil
	if PublicAgentState(snapshot).ConfigOptions == nil || len(PublicAgentState(snapshot).ConfigOptions) != 0 {
		t.Fatal("empty snapshot did not clear options")
	}
}

func TestACPPublicAntigravityAdvertisesNativeBinding(t *testing.T) {
	p, _ := observedProcess(t, ACPChatHooks{OnEvent: func(context.Context, ACPChatEvent) error { return nil }})
	p.profile.Backend = chatmodel.BackendAntigravity
	state := &ACPStateSnapshot{}
	p.decorateACPState(state)
	public := PublicAgentState(state)
	if !public.Capabilities.HistoryBind {
		t.Fatal(public.Capabilities)
	}
	p.profile.Backend = chatmodel.Backend("fixture-acp")
	p.decorateACPState(state)
	if state.Capabilities.HistoryBind {
		t.Fatal(state.Capabilities)
	}
}

func TestACPPublicIdentitySurvivesDetachAndReplay(t *testing.T) {
	log := &acpObservedLog{}
	p, _ := observedProcess(t, ACPChatHooks{OnEvent: log.emit})
	old := observedTurn(p, nil)
	old.request.TurnID = "old-turn"
	subagentUpdate(t, p, "root", `{"sessionUpdate":"agent_message_chunk","messageId":"old-message","content":{"type":"text","text":"old "}}`)
	p.mu.Lock()
	p.observer.mu.Lock()
	p.observer.detachLocked(old)
	p.observer.mu.Unlock()
	p.mu.Unlock()
	old.cancel()
	current := observedTurn(p, nil)
	current.request.TurnID = "new-turn"
	subagentUpdate(t, p, "root", `{"sessionUpdate":"agent_message_chunk","messageId":"old-message","content":{"type":"text","text":"late"}}`)
	subagentUpdate(t, p, "root", `{"sessionUpdate":"agent_message_chunk","messageId":"new-message","content":{"type":"text","text":"new"}}`)
	subagentUpdate(t, p, "root", `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"anonymous"}}`)
	seenOld, seenNew, seenAnonymous := false, false, false
	for _, e := range log.snapshot() {
		if e.Generation == "" {
			t.Fatal("missing generation")
		}
		if e.Event.Type != "delta" {
			continue
		}
		switch e.Event.Text {
		case "late":
			seenOld = true
			if e.TurnID != "old-turn" || e.EntityID != "old-message" {
				t.Fatal(e)
			}
		case "new":
			seenNew = true
			if e.TurnID != "new-turn" || e.EntityID != "new-message" {
				t.Fatal(e)
			}
		case "anonymous":
			seenAnonymous = true
			if e.TurnID != "new-turn" || !strings.HasPrefix(e.EntityID, "segment:") || e.Event.Part == nil || e.Event.Part.ID == "" {
				t.Fatal(e)
			}
		}
	}
	if !seenOld || !seenNew || !seenAnonymous {
		t.Fatal(log.snapshot())
	}
	p.mu.Lock()
	p.replaying = true
	p.mu.Unlock()
	subagentUpdate(t, p, "root", `{"sessionUpdate":"agent_message_chunk","messageId":"replayed","content":{"type":"text","text":"replay"}}`)
	events := log.snapshot()
	if !events[len(events)-1].Replay {
		t.Fatal("lost replay admission")
	}
	current.cancel()
}

func TestACPPublicAuthenticationError(t *testing.T) {
	for _, test := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{&acp.RPCError{Code: acp.AuthRequired, Message: "private account"}, true},
		{fmt.Errorf("wrapped: %w", &acp.RPCError{Code: acp.AuthRequired}), true},
		{sanitizeACPError(&acp.RPCError{Code: acp.AuthRequired}, ACPProfile{}, MCPServer{}, nil), true},
		{&acp.RPCError{Code: acp.InternalError, Message: "Authentication required"}, false},
		{errors.New("Authentication required"), false},
	} {
		if got := IsACPAuthenticationError(test.err); got != test.want {
			t.Fatalf("authentication gate = %v, want %v", got, test.want)
		}
	}
}

func TestACPPublicRestoreTypedAndReplay(t *testing.T) {
	for _, mode := range []string{"resume", "load", "unavailable", "failed"} {
		t.Run(mode, func(t *testing.T) {
			log := &acpObservedLog{}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p := &acpProcess{ctx: ctx, cancel: cancel, initialized: true, creatingSession: true, profile: ACPProfile{Backend: "acp:restore", AllowResume: true, AllowLoad: true}}
			p.client.Registry = acp.NewSessionRegistry(acp.RegistryLimits{})
			p.observer = newACPObserver(nil, chatmodel.NewID(), ACPChatHooks{OnEvent: log.emit})
			p.observer.p = p
			p.client.InitializeResult.AgentCapabilities.LoadSession = mode != "unavailable"
			if mode == "resume" || mode == "failed" {
				p.client.InitializeResult.AgentCapabilities.SessionCapabilities.Resume = &acp.Capability{}
			}
			cr, sw := io.Pipe()
			sr, cw := io.Pipe()
			p.connection = acp.NewConnection(cr, cw, p.client.NotificationHandler(acp.Handler{Notification: p.notification, PrepareRequest: p.prepareRequest}), acp.Limits{})
			p.client.Connection = p.connection
			methods := make(chan string, 3)
			var peer *acp.Connection
			peer = acp.NewConnection(sr, sw, acp.Handler{Request: func(ctx context.Context, r acp.Request) (any, *acp.RPCError) {
				methods <- r.Method
				if mode == "failed" {
					return nil, &acp.RPCError{Code: acp.InvalidParams, Message: "session missing"}
				}
				var params map[string]any
				if json.Unmarshal(r.Params, &params) != nil || params["sessionId"] != "opaque-session" || params["cwd"] != "/fixture" || mode == "load" && params["mcpServers"] == nil {
					return nil, &acp.RPCError{Code: acp.InvalidParams, Message: "invalid restore contract"}
				}
				if err := peer.Notify(ctx, "session/update", acp.SessionUpdate{SessionID: "opaque-session", Update: json.RawMessage(`{"sessionUpdate":"agent_message_chunk","messageId":"saved-message","content":{"type":"text","text":"saved"}}`)}); err != nil {
					return nil, &acp.RPCError{Code: acp.InternalError}
				}
				return acp.SessionLifecycleResult{}, nil
			}}, acp.Limits{})
			t.Cleanup(func() { _ = peer.Close(); _ = p.connection.Close() })
			result, err := p.openSession(t.Context(), "opaque-session", "/fixture", []acp.HTTPMCPServer{})
			if mode == "unavailable" || mode == "failed" {
				if err == nil {
					t.Fatal("restore failure silently created a new session")
				}
			} else {
				if err != nil || result.SessionID != "opaque-session" {
					t.Fatal(result, err)
				}
				if err := p.bindSession(result); err != nil {
					t.Fatal(err)
				}
				if err := p.observer.bind(t.Context()); err != nil {
					t.Fatal(err)
				}
				seen := false
				for _, e := range log.snapshot() {
					if e.Event.Type == "delta" {
						seen = true
						if !e.Replay || e.EntityID != "saved-message" || e.TurnID != "" {
							t.Fatal(e)
						}
					}
				}
				if !seen || p.replaying {
					t.Fatal("missing or unfinished replay", log.snapshot())
				}
			}
			close(methods)
			count := 0
			for method := range methods {
				count++
				want := "session/resume"
				if mode == "load" {
					want = "session/load"
				}
				if method != want {
					t.Fatal(method, want)
				}
			}
			if mode == "unavailable" && count != 0 || mode != "unavailable" && count != 1 {
				t.Fatal(count)
			}
		})
	}
}

func TestACPPublicProfileChangesStopIdleOnly(t *testing.T) {
	request, profile := acpPublicFixture(t)
	runner := acpTestRunner(t, profile)
	if _, err := runner.Prepare(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	p := runner.chats[request.ChatID].process
	runner.mu.Unlock()
	if err := runner.ConfigureProfiles([]ACPProfile{profile}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.done:
		t.Fatal("unchanged profile stopped the session")
	default:
	}
	changed := profile
	changed.Revision += "-changed"
	if err := runner.ConfigureProfiles([]ACPProfile{changed}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.done:
	default:
		t.Fatal("changed profile did not wait for old process")
	}
	if _, err := runner.Prepare(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	p = runner.chats[request.ChatID].process
	runner.mu.Unlock()
	if err := runner.ConfigureProfiles(nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.done:
	default:
		t.Fatal("disabled profile retained process")
	}
}

func TestACPPublicDispatcherSwitchesAndIdleCompatibility(t *testing.T) {
	request, profile := acpPublicFixture(t)
	acpRunner := acpTestRunner(t, profile)
	native := newTestRunner(t)
	runner := NewRunner(native, acpRunner)
	t.Cleanup(func() { _ = runner.Close() })
	runner.SetIdleTimeout(2 * time.Minute)
	if runner.IdleTimeout != 2*time.Minute || native.IdleTimeout != runner.IdleTimeout || acpRunner.idle != runner.IdleTimeout {
		t.Fatal("idle settings diverged")
	}
	if _, err := runner.Prepare(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	acpRunner.mu.Lock()
	oldACP := acpRunner.chats[request.ChatID].process
	acpRunner.mu.Unlock()
	nativeRequest := newAgentFixture(t, chatmodel.BackendCodex)
	nativeRequest.ChatID = request.ChatID
	native.ConfigureBinaries(map[chatmodel.Backend]string{nativeRequest.Backend: nativeRequest.Binary})
	if _, err := runner.Run(t.Context(), nativeRequest, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-oldACP.done:
	default:
		t.Fatal("native started before ACP cleanup")
	}
	oldNative := currentProcess(t, native, request.ChatID)
	if _, err := runner.Prepare(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	select {
	case <-oldNative.done:
	default:
		t.Fatal("ACP started before native cleanup")
	}
	if err := runner.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Prepare(t.Context(), request); err == nil {
		t.Fatal("closed dispatcher restarted")
	}
}

func TestRunnerStopDoesNotWaitForCallbacks(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude, chatmodel.BackendAntigravity} {
		t.Run(string(backend), func(t *testing.T) {
			var request AgentRequest
			var acpRunner *ACPRunner
			native := newTestRunner(t)
			if backend.IsACP() {
				var profile ACPProfile
				request, profile = acpPublicFixture(t)
				request.Prompt = "block"
				acpRunner = acpTestRunner(t, profile)
				// callback 门控等待不应消耗协议取消的宽限时间。
				acpRunner.cancelGrace = 3 * time.Second
			} else {
				request = newAgentFixture(t, backend)
				request.Prompt = "block-task"
				native.ConfigureBinaries(map[chatmodel.Backend]string{backend: request.Binary})
			}
			runner := NewRunner(native, acpRunner)
			t.Cleanup(func() { _ = runner.Close() })
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			t.Cleanup(cancel)
			entered, resume := make(chan struct{}), make(chan struct{})
			var enterOnce, resumeOnce sync.Once
			t.Cleanup(func() { resumeOnce.Do(func() { close(resume) }) })
			type outcome struct {
				result AgentResult
				err    error
			}
			finished := make(chan outcome, 1)
			go func() {
				result, err := runner.Run(ctx, request, func(e AgentEvent) error {
					if e.Type == "delta" {
						enterOnce.Do(func() { close(entered); <-resume })
					}
					return nil
				})
				finished <- outcome{result, err}
			}()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("turn did not reach the gated callback")
			}
			var nativeProcess *agentProcess
			var acpProcess *acpProcess
			if backend.Native() {
				nativeProcess = currentProcess(t, native, request.ChatID)
			} else {
				acpProcess = currentACPProcess(t, acpRunner, request.ChatID)
				// 对端输出可能先于宿主发布 prompt 写入确认；单 writer 的下一帧完成
				// 才能确保 Stop 测试的是已提交回合，而非未确认写入的安全断连。
				if err := acpProcess.connection.Notify(ctx, "fixture/write-barrier", nil); err != nil {
					t.Fatal("ACP prompt submission barrier failed", err)
				}
			}
			stopped := make(chan struct{})
			go func() { runner.Stop(request.ChatID); close(stopped) }()
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Fatal("Stop waited for the running callback")
			}
			select {
			case <-finished:
				t.Fatal("turn finished before its callback was released")
			default:
			}
			if _, err := runner.Run(ctx, request, nil); err == nil {
				t.Fatal("Stop admitted another turn before the old callback finished")
			}
			var cleanupDone chan error
			if backend.Native() {
				cleanupDone = make(chan error, 1)
				go func() { cleanupDone <- runner.StopAndWait(ctx, request.ChatID) }()
				select {
				case err := <-cleanupDone:
					t.Fatal("StopAndWait did not wait for the native callback", err)
				case <-time.After(20 * time.Millisecond):
				}
			}
			if backend.IsACP() {
				// Stop 不等待协议处理；回调仍阻塞时确认对端已收到取消。
				waitACPFile(t, request, "acp-cancel-seen")
			}
			resumeOnce.Do(func() { close(resume) })
			var result AgentResult
			select {
			case outcome := <-finished:
				if !errors.Is(outcome.err, context.Canceled) {
					t.Fatal("Stop did not cancel the turn", outcome.err)
				}
				result = outcome.result
			case <-ctx.Done():
				t.Fatal("cancelled turn did not finish")
			}
			if backend.Native() {
				select {
				case err := <-cleanupDone:
					if err != nil {
						t.Fatal(err)
					}
				case <-ctx.Done():
					t.Fatal("StopAndWait did not finish native cleanup")
				}
				select {
				case <-nativeProcess.done:
				default:
					t.Fatal("native cleanup returned before process exit")
				}
				return
			}
			if count := fixtureCount(t, request, "session/cancel"); count != 1 {
				t.Fatalf("ACP Stop protocol cancellation count = %d; connection error = %v", count, acpProcess.connection.Err())
			}
			select {
			case <-acpProcess.done:
				t.Fatal("ACP Stop reaped the reusable connection")
			default:
			}
			request.NativeSessionID, request.TurnID, request.Prompt = result.SessionID, chatmodel.NewID(), "features"
			if _, err := runner.Run(ctx, request, nil); err != nil || fixtureCount(t, request, "initialize") != 1 {
				t.Fatal("ACP connection was not reused after Stop", err)
			}
			if err := runner.StopAndWait(ctx, request.ChatID); err != nil {
				t.Fatal(err)
			}
			select {
			case <-acpProcess.done:
			default:
				t.Fatal("StopAndWait did not reap the ACP connection")
			}
		})
	}
}

func TestRunnerStopCancelsStartupAdmission(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendAntigravity} {
		t.Run(string(backend), func(t *testing.T) {
			runner := NewRunner(nil, acpTestRunner(t, AntigravityProfile(binary)))
			t.Cleanup(func() { _ = runner.Close() })
			runner.Native.ConfigureBinaries(map[chatmodel.Backend]string{chatmodel.BackendCodex: binary})
			request := AgentRequest{ChatID: chatmodel.NewID(), Backend: backend}
			callCtx, release, err := runner.admit(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)
			stopped := make(chan struct{})
			go func() { runner.Stop(request.ChatID); close(stopped) }()
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Fatal("Stop waited for startup admission to release")
			}
			if !errors.Is(callCtx.Err(), context.Canceled) {
				t.Fatal("Stop missed the adapter startup window")
			}
			if _, _, err := runner.admit(t.Context(), request); err == nil {
				t.Fatal("Stop admitted a turn before startup cancellation finished")
			}
		})
	}
}

func TestACPPublicStopWaitsForAdmissionAndCleanup(t *testing.T) {
	request, profile := acpPublicFixture(t)
	acpRunner := acpTestRunner(t, profile)
	runner := NewRunner(nil, acpRunner)
	t.Cleanup(func() { _ = runner.Close() })
	callCtx, release, err := runner.admit(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { finished <- runner.StopAndWait(t.Context(), request.ChatID) }()
	select {
	case <-callCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("stop missed startup admission")
	}
	if _, err := runner.Prepare(t.Context(), request); err == nil {
		t.Fatal("new preparation overtook stop")
	}
	select {
	case <-finished:
		t.Fatal("stop did not wait for admitted call")
	default:
	}
	release()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("stop did not finish")
	}
	if _, err := runner.Prepare(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	acpRunner.mu.Lock()
	p := acpRunner.chats[request.ChatID].process
	acpRunner.mu.Unlock()
	if err := runner.StopAndWait(t.Context(), request.ChatID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.done:
	default:
		t.Fatal("stop returned before process cleanup")
	}
	if err := runner.SetChatHooks(request.ChatID, ACPChatHooks{OnEvent: func(context.Context, ACPChatEvent) error { return nil }}); err != nil {
		t.Fatal("stop retained an old connection", err)
	}
	acpRunner.mu.Lock()
	acpRunner.cleanupBlocked = map[string]error{request.ChatID: errors.New("cleanup_unverified")}
	acpRunner.mu.Unlock()
	if err := runner.StopAndWait(t.Context(), request.ChatID); err == nil || !strings.Contains(err.Error(), "cleanup_unverified") {
		t.Fatal("stop hid cleanup failure", err)
	}
}

func TestACPPublicUnverifiedCleanupBlocksRestart(t *testing.T) {
	request, profile := acpPublicFixture(t)
	runner := acpTestRunner(t, profile)
	runner.cleanupBlocked = map[string]error{request.ChatID: errors.New("cleanup_unverified")}
	if _, err := runner.Prepare(t.Context(), request); err == nil {
		t.Fatal("unverified cleanup allowed a new process")
	}
	if _, err := os.Stat(filepath.Join(request.WorkingDirectory, "fixture-log.jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("blocked chat started an agent", err)
	}
	combined := NewRunner(nil, runner)
	t.Cleanup(func() { _ = combined.Close() })
	combined.Native.ConfigureBinaries(map[chatmodel.Backend]string{chatmodel.BackendCodex: profile.Executable})
	request.Backend = chatmodel.BackendCodex
	if _, err := combined.Run(t.Context(), request, nil); err == nil || !strings.Contains(err.Error(), "cleanup_unverified") {
		t.Fatal("native switching bypassed unverified ACP cleanup", err)
	}
	if len(combined.Native.chats) != 0 {
		t.Fatal("blocked native process was admitted")
	}
}

func TestACPPublicPrepareRejectsBusy(t *testing.T) {
	request, profile := acpPublicFixture(t)
	acpRunner := acpTestRunner(t, profile)
	runner := NewRunner(nil, acpRunner)
	t.Cleanup(func() { _ = runner.Close() })
	request.Prompt = "block"
	entered := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := runner.Run(ctx, request, func(e AgentEvent) error {
			if e.Type == "session" {
				close(entered)
			}
			return nil
		})
		finished <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("runner did not start")
	}
	if _, err := runner.Prepare(t.Context(), request); err == nil {
		t.Fatal("prepare changed a running turn")
	}
	stopCtx, stopCancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer stopCancel()
	if err := runner.StopAndWait(stopCtx, request.ChatID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stop did not finish")
	}
}
