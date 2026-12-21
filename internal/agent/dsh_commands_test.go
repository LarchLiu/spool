package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	chatmodel "spool/internal/model"
)

// 真实安装包的目录契约检查不发送 prompt，所有 home 和会话均归当前测试所有。
func TestDSHInstalledCommands(t *testing.T) {
	binary := os.Getenv("SPOOL_DSH_TEST_BIN")
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for an isolated installed command check")
	}
	root := t.TempDir()
	for _, name := range []string{"home", "dsh", "xdg", "workspace"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("USERPROFILE", filepath.Join(root, "home"))
	t.Setenv("DSH_HOME", filepath.Join(root, "dsh"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "xdg"))
	for _, key := range []string{"DEEPSEEK_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "DEEPSEEK_AUTH_TOKEN"} {
		t.Setenv(key, "")
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		t.Error("命令目录检查不得调用模型")
		http.Error(w, "model calls are disabled", http.StatusForbidden)
	}))
	defer provider.Close()
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	r := NewDSHRunner()
	r.ConfigureDSH(binary, "")
	defer r.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: filepath.Join(root, "workspace")}
	state, err := r.Prepare(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.NativeSessionID = state.NativeSessionID
	commands, ready, err := r.Commands(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]chatmodel.SlashCommand{}
	for _, command := range commands {
		if command.Kind == "control" {
			found[command.Name] = command
		}
	}
	if !ready || found["plan"].ArgumentHint != "[off|<message>]" || found["plan"].ArgumentPolicy != dshArgPolicyPlan ||
		found["permission"].ArgumentHint != "[preset]" || found["permission"].ArgumentPolicy != dshArgPolicyOptionalToken ||
		found["feedback"].ArgumentHint != "<text>" || found["feedback"].ArgumentPolicy != dshArgPolicyRequiredText {
		t.Fatalf("真实命令目录缺少已核实命令: ready=%t commands=%+v", ready, commands)
	}
	r.forgetCommands(q.ChatID)
	commands, ready, err = r.Commands(ctx, q)
	if err != nil || ready {
		t.Fatalf("缓存缺失时 GET 不应恢复控制目录: ready=%t err=%v", ready, err)
	}
	if _, err := r.Prepare(ctx, q); err != nil {
		t.Fatalf("显式准备未恢复控制目录: %v", err)
	}
	// 空会话在 Host 重开后仍应可被动发现 Skills，再显式准备控制目录。
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = NewDSHRunner()
	r.ConfigureDSH(binary, "")
	defer r.Close()
	commands, ready, err = r.Commands(ctx, q)
	if err != nil || ready {
		t.Fatalf("重开空会话的被动命令目录失败: ready=%t err=%v commands=%+v", ready, err, commands)
	}
	state, err = r.Prepare(ctx, q)
	if err != nil || state.NativeSessionID != q.NativeSessionID {
		t.Fatalf("重开空会话准备失败或改变原生身份: state=%+v err=%v", state, err)
	}
	commands, ready, err = r.Commands(ctx, q)
	if err != nil || !ready {
		t.Fatalf("重开空会话准备后目录未就绪: ready=%t err=%v commands=%+v", ready, err, commands)
	}
	if err := r.ArchiveSession(ctx, q); err != nil {
		t.Fatalf("真实空会话归档收尾失败: %v", err)
	}
	rows, err := r.ListSessions(ctx, ListSessionsOptions{})
	if err != nil || len(rows) != 1 || rows[0].ID != q.NativeSessionID || !rows[0].Archived {
		t.Fatalf("真实空会话归档后目录不匹配: rows=%+v err=%v", rows, err)
	}
	if err := r.UnarchiveSession(ctx, q); err != nil {
		t.Fatalf("真实空会话恢复失败: %v", err)
	}
	for _, line := range []string{"/plan", "/plan off"} {
		result, err := r.Command(ctx, q, line)
		if err != nil || result.CommandID == "" || result.Text == "" {
			t.Fatalf("真实命令 %s 执行或日志确认失败: %+v, %v", line, result, err)
		}
		t.Logf("真实命令 %s: %s", line, result.Text)
	}
	readPerm, err := r.Command(ctx, q, "/permission")
	if err != nil || readPerm.CommandID == "" || readPerm.Text == "" || readPerm.AgentState == nil || readPerm.PermissionUpdated {
		t.Fatalf("真实命令 /permission 只读查询失败: %+v, %v", readPerm, err)
	}
	t.Logf("真实命令 /permission: %s", readPerm.Text)
	setPerm, err := r.Command(ctx, q, "/permission read-only")
	if err != nil || setPerm.CommandID == "" || setPerm.AgentState == nil || !setPerm.PermissionUpdated || setPerm.PermissionValue != "read-only" || !setPerm.PermissionPersistable {
		t.Fatalf("真实命令 /permission read-only 失败: %+v, %v", setPerm, err)
	}
	t.Logf("真实命令 /permission read-only: %s", setPerm.Text)
	permConfirmed := false
	for _, option := range setPerm.AgentState.ConfigOptions {
		if option.ID == "permission" && option.CurrentValue == "read-only" {
			permConfirmed = true
		}
	}
	if !permConfirmed {
		t.Fatalf("真实命令 /permission 回读状态未反映新权限: %+v", setPerm.AgentState.ConfigOptions)
	}
	fb, err := r.Command(ctx, q, "/feedback isolated test note\nsecond line")
	if err != nil || fb.CommandID == "" || fb.Text != "Feedback recorded for this session." {
		t.Fatalf("真实命令 /feedback 失败: %+v, %v", fb, err)
	}
	// 在同一个隔离存储中加入最小旧格式日志，检验真实 Host 的目标预检。
	oldID := "session-11111111-1111-4111-8111-111111111111"
	var sessionDir string
	if err := filepath.WalkDir(filepath.Join(root, "dsh"), func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && entry.Name() == q.NativeSessionID {
			sessionDir = path
		}
		return nil
	}); err != nil || sessionDir == "" {
		t.Fatalf("无法定位隔离原生存储: %v", err)
	}
	oldDir := filepath.Join(filepath.Dir(sessionDir), oldID)
	if err := os.Mkdir(oldDir, 0700); err != nil {
		t.Fatal(err)
	}
	header, err := json.Marshal(map[string]any{"type": "session", "version": 3, "id": oldID, "cwd": q.WorkingDirectory, "createdAt": 1, "isSeeded": false, "delegationDepth": 0})
	if err != nil {
		t.Fatal(err)
	}
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	oldData := encoder.EncodeAll(append(header, '\n'), nil)
	encoder.Close()
	oldPath := filepath.Join(oldDir, "session.v3.jsonl.zstd")
	if err := os.WriteFile(oldPath, oldData, 0600); err != nil {
		t.Fatal(err)
	}
	old := q
	old.ChatID, old.NativeSessionID = chatmodel.NewID(), oldID
	if err := r.ValidateSession(ctx, old); err == nil || err.Error() != "DSH metadata source is not an ordinary current-format session" {
		t.Fatalf("真实旧格式来源未被预检拒绝: %v", err)
	}
	if entries, err := os.ReadDir(oldDir); err != nil || len(entries) != 1 || entries[0].Name() != "session.v3.jsonl.zstd" {
		t.Fatalf("旧格式预检改变了原生文件: %v %v", entries, err)
	}
	if after, err := os.ReadFile(oldPath); err != nil || !bytes.Equal(after, oldData) {
		t.Fatalf("旧格式预检改写了日志: %v", err)
	}
	if _, ready, err := r.Commands(ctx, q); err != nil || !ready {
		t.Fatalf("其他旧格式来源阻断当前目标: ready=%t err=%v", ready, err)
	}
	if strings.Contains(fb.Text, q.NativeSessionID) || strings.Contains(strings.ToLower(fb.Text), "anonymous user") {
		t.Fatalf("真实命令 /feedback 泄露原生宿主身份: %q", fb.Text)
	}
	t.Logf("真实命令 /feedback: %s", fb.Text)
	history, err := r.History(ctx, q.NativeSessionID)
	if err != nil || len(history.Turns) != 0 {
		t.Fatalf("原生控制不应创建模型回合: turns=%d err=%v", len(history.Turns), err)
	}
}

// 夹具使用真实 Remote transport，只拥有测试私有目录与本地 HTTP 服务。
type dshCommandsFixture struct {
	f                  *dshFixture
	metadata           *dshSessionFixture
	descriptors        []dshCommandDescriptor
	skills             []dshSkillDescriptor
	cold               map[string]bool
	listFailure        bool
	listWait           <-chan struct{}
	skillFailure       bool
	afterSkills        func()
	businessError      bool
	wrongLog           bool
	noLogs             bool
	httpFailure        bool
	stall              bool
	planContext        bool
	queueOverride      json.RawMessage
	started            chan struct{}
	permission         string
	permissionPresets  []string
	modelsFailure      bool
	projectionOverride json.RawMessage
	directoryOverride  map[string]json.RawMessage
	commandResult      func(id, line string, input *chatmodel.SlashCommandInput) (text, kind string, recordInput bool)
}

func newDSHCommandsFixture(t *testing.T) (*dshCommandsFixture, *DSHRunner) {
	t.Helper()
	f := newDSHFixture(t)
	m := &dshSessionFixture{f: f, items: []dshSessionSummary{}, archived: map[string]bool{}, children: map[string]bool{}, cwd: map[string]string{}, queue: map[string]bool{}, pendingInput: map[string]bool{}}
	f.metadata = m
	invocable := false
	fixture := &dshCommandsFixture{f: f, metadata: m, descriptors: []dshCommandDescriptor{{DefinitionID: dshPlanDefinition, Name: "plan", Description: "Native plan mode"}}, skills: []dshSkillDescriptor{{Name: "review-code", Description: "Review the code", ModelInvocable: &invocable}}, cold: map[string]bool{}}
	// 创建客户端之前更换服务，避免并发改写运行中的 Handler。
	f.server.Close()
	f.server = httptest.NewServer(http.HandlerFunc(fixture.serve))
	m.add("source-session", 1, []dshRecord{})
	return fixture, f.runner(t)
}

func (m *dshCommandsFixture) serve(w http.ResponseWriter, r *http.Request) {
	method := strings.TrimPrefix(r.URL.Path, "/api/")
	m.f.mu.Lock()
	handled := method == "commands/list" || method == "commands/execute" || method == "skills/list" || method == "session/state" ||
		method == "session/projections" && (m.permission != "" || m.projectionOverride != nil) ||
		method == "models/catalog" && m.modelsFailure || method == "permissionPresets/catalog" && m.permissionPresets != nil
	m.f.mu.Unlock()
	if !handled {
		m.f.serve(w, r)
		return
	}
	var envelope struct {
		Type    string `json:"type"`
		RPCID   string `json:"rpcId"`
		Method  string `json:"method"`
		Payload struct {
			Args map[string]json.RawMessage `json:"args"`
		} `json:"payload"`
	}
	if json.NewDecoder(r.Body).Decode(&envelope) != nil || envelope.Type != "client-request" || envelope.Method != method {
		http.Error(w, "invalid envelope", http.StatusBadRequest)
		return
	}
	if _, err := r.Cookie("dsh-fixture"); err != nil {
		http.Error(w, "cookie", http.StatusForbidden)
		return
	}
	if method == "commands/list" && m.listWait != nil {
		select {
		case <-m.listWait:
		case <-r.Context().Done():
			return
		}
	}
	args := envelope.Payload.Args
	m.f.mu.Lock()
	m.f.requests = append(m.f.requests, method)
	m.f.args = append(m.f.args, args)
	var value any
	var failure any
	bad := func() { failure = map[string]any{"code": "fixture/rejected", "message": "invalid fixed contract"} }
	var id string
	if method == "commands/list" || method == "commands/execute" {
		_ = json.Unmarshal(args["agentId"], &id)
	} else if method != "models/catalog" && method != "permissionPresets/catalog" {
		var request struct {
			SessionID string `json:"sessionId"`
		}
		if len(args) != 1 || json.Unmarshal(args["request"], &request) != nil {
			bad()
		}
		id = request.SessionID
	}
	switch method {
	case "models/catalog":
		bad()
	case "permissionPresets/catalog":
		options := []any{}
		for _, preset := range m.permissionPresets {
			options = append(options, map[string]any{"value": preset, "name": preset})
		}
		value = map[string]any{"options": options, "defaultPreset": "workspace-write"}
	case "session/projections":
		value = map[string]any{"kind": "sequenced", "asOfSeq": 0, "values": map[string]any{"workingDirectory": m.f.cwd, "permissions": map[string]any{"currentValue": m.permission}, "modelSelection": map[string]any{"lastUsed": nil, "next": nil}}}
		if m.projectionOverride != nil {
			value = m.projectionOverride
		}
	case "commands/list":
		if len(args) != 1 || id == "" || m.listFailure {
			bad()
		}
		value = m.descriptors
	case "skills/list":
		if id == "" || m.skillFailure {
			bad()
		}
		value = map[string]any{"skills": m.skills}
		if m.afterSkills != nil {
			m.afterSkills()
		}
	case "session/state":
		active := !m.cold[id]
		for _, open := range m.f.opens {
			if open.Endpoint != "session/follow" {
				continue
			}
			var request struct {
				Activate bool `json:"activate"`
				Address  struct {
					SessionID string `json:"sessionId"`
				} `json:"address"`
			}
			if json.Unmarshal(open.Args["request"], &request) == nil && request.Activate && request.Address.SessionID == id {
				active = true
			}
		}
		var queue any = []any{}
		if !active {
			queue = nil
		}
		if m.planContext && len(m.f.records[id]) > 0 {
			queue = []any{map[string]any{"id": "plan-notice", "placement": "context", "content": []any{map[string]any{"type": "text", "text": "Plan mode changed"}}}}
		}
		if m.metadata.queue[id] {
			queue = []any{map[string]any{"id": "queued"}}
		}
		if m.queueOverride != nil {
			queue = m.queueOverride
		}
		pending := []any{}
		if m.metadata.pendingInput[id] {
			pending = []any{"pending"}
		}
		value = map[string]any{"cursor": len(m.f.records[id]) - 1, "active": active, "running": m.f.pending[id], "queue": queue, "pendingInput": pending}
		if m.metadata.missingState {
			value = map[string]any{}
		}
	case "commands/execute":
		var line string
		var attachments []json.RawMessage
		if len(args) != 3 || id == "" || json.Unmarshal(args["line"], &line) != nil || json.Unmarshal(args["submittedAttachments"], &attachments) != nil || attachments == nil || len(attachments) != 0 {
			bad()
		}
		if m.httpFailure {
			m.f.mu.Unlock()
			http.Error(w, "strict HTTP failure", http.StatusInternalServerError)
			return
		}
		if m.stall {
			started := m.started
			m.f.mu.Unlock()
			close(started)
			<-r.Context().Done()
			return
		}
		start := int64(len(m.f.records[id]))
		commandID := fmt.Sprintf("command-%s-%d", id, start)
		text, kind, recordInput := "Native plan changed", "success", true
		if m.businessError {
			text, kind = "Native plan rejected", "error"
		}
		input := chatmodel.ParseSlashCommand(line)
		if input == nil {
			bad()
		} else {
			if m.commandResult != nil {
				text, kind, recordInput = m.commandResult(id, line, input)
			}
			result := dshNativeCommandResult{Kind: kind, Text: &text}
			value = map[string]any{"commandId": commandID, "result": result}
			if !m.noLogs {
				runPayload := map[string]any{"commandId": commandID, "name": input.Name, "source": map[string]any{"kind": "user"}}
				if recordInput {
					runPayload["args"] = line[len(input.Name)+1:]
				}
				run, _ := json.Marshal(runPayload)
				logID := commandID
				if m.wrongLog {
					logID += "-wrong"
				}
				done, _ := json.Marshal(map[string]any{"commandId": logID, "kind": kind, "text": text})
				m.f.records[id] = append(m.f.records[id], dshTestRecord(start, "command/run", string(run)), dshTestRecord(start+1, "command/done", string(done)))
			}
		}
	}
	if override := m.directoryOverride[method]; override != nil {
		value = override
	}
	m.f.mu.Unlock()
	result := map[string]any{"ok": failure == nil, "value": value}
	if failure != nil {
		result["error"] = failure
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": envelope.RPCID, "result": result})
}

func TestDSHCommandsColdDirectoryIsPassive(t *testing.T) {
	f, r := newDSHCommandsFixture(t)
	q := dshMetadataRequest(f.f)
	f.cold[q.NativeSessionID] = true
	commands, ready, err := r.Commands(context.Background(), q)
	if err != nil || ready || len(commands) != 1 || commands[0].Name != "review-code" || commands[0].Kind != "skill" {
		t.Fatalf("cold directory: %+v, %v", commands, err)
	}
	if dshCountRPC(f.f, "commands/list") != 0 {
		t.Fatal("GET restored Agent through commands/list")
	}
	assertDSHMetadataPassive(t, f.f)
	if err := r.ValidateSession(context.Background(), q); err == nil {
		t.Fatal("old metadata lease accepted inactive queue=null")
	}
}

func TestDSHCommandsUnpreparedDoesNotAcquire(t *testing.T) {
	r := NewDSHRunner()
	q := AgentRequest{ChatID: "new-chat", Backend: chatmodel.BackendDSH}
	commands, ready, err := r.Commands(context.Background(), q)
	if err != nil || ready || len(commands) != 0 || r.host != nil || len(r.chats) != 0 {
		t.Fatalf("unprepared directory created state: %+v, %v", commands, err)
	}
	if _, err := r.Command(context.Background(), q, "/plan"); err == nil {
		t.Fatal("control created a replacement source")
	}
}

func TestDSHCommandsPrepareCachesOnlyScopedControls(t *testing.T) {
	f, r := newDSHCommandsFixture(t)
	q := dshMetadataRequest(f.f)
	f.descriptors = append(f.descriptors, dshCommandDescriptor{Name: "export", DefinitionID: "plugin/export", Description: "Unsupported"})
	state, err := r.Prepare(context.Background(), q)
	if err != nil || !state.Capabilities.Commands || !state.Capabilities.NativeSkills {
		t.Fatalf("prepare: %+v, %v", state, err)
	}
	before := dshCountRPC(f.f, "commands/list")
	commands, ready, err := r.Commands(context.Background(), q)
	if err != nil || !ready || len(commands) != 2 || commands[0].Name != "plan" || commands[0].ArgumentHint != "[off|<message>]" || commands[0].ArgumentPolicy != dshArgPolicyPlan || !reflect.DeepEqual(commands[0].Aliases, []string{"计划"}) {
		t.Fatalf("prepared directory: %+v, %v", commands, err)
	}
	if dshCountRPC(f.f, "commands/list") != before {
		t.Fatal("GET refreshed commands")
	}
	f.metadata.add("other-session", 2, []dshRecord{})
	other := q
	other.ChatID, other.NativeSessionID = "other-chat", "other-session"
	commands, ready, err = r.Commands(context.Background(), other)
	if err != nil || ready || len(commands) != 1 || commands[0].Kind != "skill" {
		t.Fatalf("cross-chat cache leaked: %+v, %v", commands, err)
	}
	r.mu.Lock()
	r.host.clientID = "generation-2"
	r.mu.Unlock()
	commands, ready, err = r.Commands(context.Background(), q)
	if err != nil || ready || len(commands) != 1 || commands[0].Kind != "skill" {
		t.Fatalf("generation cache leaked: %+v, %v", commands, err)
	}
}

func TestDSHCommandsReadinessTracksDiscoveryAndScope(t *testing.T) {
	f, r := newDSHCommandsFixture(t)
	q := dshMetadataRequest(f.f)
	// 成功发现的空原生目录仍然就绪；未支持的 producer 保持隐藏。
	for _, descriptors := range [][]dshCommandDescriptor{{}, {{DefinitionID: "plugin/plan", Name: "plan"}}} {
		f.descriptors = descriptors
		if _, err := r.Prepare(t.Context(), q); err != nil {
			t.Fatal(err)
		}
		commands, ready, err := r.Commands(t.Context(), q)
		if err != nil || !ready || len(commands) != 1 || commands[0].Kind != "skill" {
			t.Fatalf("successful discovery not marked ready: commands=%+v ready=%t err=%v", commands, ready, err)
		}
	}
	f.listFailure = true
	// Prepare 已成功激活，不因目录发现失败而重放配置写入；GET 不恢复 Agent。
	if _, err := r.Prepare(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	f.f.mu.Lock()
	f.f.opens, f.f.requests, f.f.args = nil, nil, nil
	f.f.mu.Unlock()
	before := dshCountRPC(f.f, "commands/list")
	commands, ready, err := r.Commands(t.Context(), q)
	if err != nil || ready || len(commands) != 1 || commands[0].Kind != "skill" || dshCountRPC(f.f, "commands/list") != before {
		t.Fatalf("GET 不应重读缺失的控制目录: commands=%+v ready=%t err=%v", commands, ready, err)
	}
	f.f.mu.Lock()
	f.listFailure = false
	f.descriptors = []dshCommandDescriptor{{DefinitionID: dshPlanDefinition, Name: "plan"}}
	f.f.mu.Unlock()
	commands, ready, err = r.Commands(t.Context(), q)
	if err != nil || ready || len(commands) != 1 || dshCountRPC(f.f, "commands/list") != before {
		t.Fatalf("上游恢复后 GET 仍须保持被动: commands=%+v ready=%t err=%v", commands, ready, err)
	}
	assertDSHMetadataPassive(t, f.f)
	if _, err := r.Prepare(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	commands, ready, err = r.Commands(t.Context(), q)
	if err != nil || !ready || len(commands) != 2 || commands[0].Name != "plan" || dshCountRPC(f.f, "commands/list") != before+1 {
		t.Fatalf("显式准备未恢复目录: commands=%+v ready=%t err=%v", commands, ready, err)
	}
	r.mu.Lock()
	r.host.clientID = "replacement-generation"
	r.mu.Unlock()
	commands, ready, err = r.Commands(t.Context(), q)
	if err != nil || ready || len(commands) != 1 {
		t.Fatalf("stale scope was ready: commands=%+v ready=%t err=%v", commands, ready, err)
	}
}

func TestDSHCommandsRediscoveryDoesNotReactivateInactiveSource(t *testing.T) {
	f, r := newDSHCommandsFixture(t)
	q := dshMetadataRequest(f.f)
	if _, err := r.Prepare(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	r.forgetCommands(q.ChatID)
	f.f.mu.Lock()
	f.cold[q.NativeSessionID] = true
	f.f.opens = nil
	f.f.mu.Unlock()
	before := dshCountRPC(f.f, "commands/list")
	commands, ready, err := r.Commands(t.Context(), q)
	if err != nil || ready || len(commands) != 1 || commands[0].Kind != "skill" || dshCountRPC(f.f, "commands/list") != before {
		t.Fatalf("目录恢复激活了冷来源: commands=%+v ready=%t err=%v", commands, ready, err)
	}
	assertDSHMetadataPassive(t, f.f)
}

func TestDSHCommandsConfigureSkipsDiscovery(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		t.Run(fmt.Sprintf("prepared=%t", prepared), func(t *testing.T) {
			f, native := newDSHCommandsFixture(t)
			r := &Runner{DSH: native, chats: map[string]*runnerChat{}}
			q := dshMetadataRequest(f.f)
			if prepared {
				if _, err := r.DSHPrepare(t.Context(), q); err != nil {
					t.Fatal(err)
				}
			}
			before := dshCountRPC(f.f, "commands/list")
			if before != map[bool]int{false: 0, true: 1}[prepared] {
				t.Fatalf("explicit preparation discoveries=%d", before)
			}
			f.listFailure = true
			q.ConfigDefaults = dshConfigRegressionSettings(dshModelID("fixture", "first"), "high")
			q.ConfigOptions = dshConfigRegressionSettings(dshModelID("fixture", "second"), "")
			q.ConfigOptions["permission"] = json.RawMessage(`"read-only"`)
			var reconciled []string
			q.ReconcileConfig = func(_ context.Context, invalid []string) error {
				reconciled = append([]string{}, invalid...)
				if len(dshConfigRegressionWrites(f.f)) != 2 {
					t.Error("configuration reconciled before native writes succeeded")
				}
				return nil
			}
			state, err := r.DSHConfigure(t.Context(), q)
			if err != nil || state == nil || state.Status != "ready" || !state.Connected || state.NativeSessionID != q.NativeSessionID {
				t.Fatalf("configure state=%+v err=%v", state, err)
			}
			if len(state.ConfigOptions) != 2 || state.ConfigOptions[0].CurrentValue != dshModelID("fixture", "second") || state.ConfigOptions[1].CurrentValue != "read-only" || !reflect.DeepEqual(reconciled, []string{"reasoning_effort"}) {
				t.Fatalf("configured options=%+v reconciled=%v", state.ConfigOptions, reconciled)
			}
			if dshCountRPC(f.f, "commands/list") != before || dshCountRPC(f.f, "session/create") != 0 || dshCountRPC(f.f, "session/prompt") != 0 {
				t.Fatal("configuration rediscovered commands or created native input")
			}
			commands, ready, err := r.DSHCommands(t.Context(), q)
			want := 1
			if prepared {
				want = 2
			}
			if err != nil || ready != prepared || len(commands) != want || prepared && commands[0].Name != "plan" {
				t.Fatalf("configuration changed scoped command cache: %+v err=%v", commands, err)
			}
			if dshCountRPC(f.f, "commands/list") != before {
				t.Fatal("reading commands rediscovered the directory")
			}
		})
	}
}

func TestDSHCommandsConfigurePreservesPreparationChecks(t *testing.T) {
	for _, boundary := range []string{"authorization", "directory", "running", "queue", "pending-input", "schema"} {
		t.Run(boundary, func(t *testing.T) {
			f, native := newDSHCommandsFixture(t)
			r := &Runner{DSH: native, chats: map[string]*runnerChat{}}
			q := dshMetadataRequest(f.f)
			q.ConfigOptions = dshConfigRegressionSettings(dshModelID("fixture", "second"), "")
			q.ReconcileConfig = func(context.Context, []string) error {
				t.Error("reconciled rejected configuration")
				return nil
			}
			switch boundary {
			case "authorization":
				q.BeforeTranscript = func(context.Context) error { return errors.New("access denied") }
			case "directory":
				q.WorkingDirectory = t.TempDir()
			case "running":
				f.f.pending[q.NativeSessionID] = true
			case "queue":
				f.metadata.queue[q.NativeSessionID] = true
			case "pending-input":
				f.metadata.pendingInput[q.NativeSessionID] = true
			case "schema":
				q.ConfigOptions["reasoning_effort"] = json.RawMessage(`"high"`)
			}
			if _, err := r.DSHConfigure(t.Context(), q); err == nil {
				t.Fatal("configuration bypassed preparation checks")
			}
			if len(dshConfigRegressionWrites(f.f)) != 0 || dshCountRPC(f.f, "commands/list") != 0 {
				t.Fatal("rejected configuration wrote state or rediscovered commands")
			}
		})
	}
}

func TestDSHCommandsCacheBoundedAndFailureClears(t *testing.T) {
	f, r := newDSHCommandsFixture(t)
	q := dshMetadataRequest(f.f)
	for i := 0; i < dshCommandCacheLimit+3; i++ {
		q.ChatID = fmt.Sprintf("chat-%d", i)
		if _, err := r.refreshCommands(context.Background(), q, r.host); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.commandCatalog) != dshCommandCacheLimit {
		t.Fatalf("unbounded cache: %d", len(r.commandCatalog))
	}
	f.f.mu.Lock()
	f.listFailure = true
	f.f.mu.Unlock()
	if _, err := r.refreshCommands(context.Background(), q, r.host); err == nil {
		t.Fatal("accepted failed directory")
	}
	if _, exists := r.commandCatalog[q.ChatID]; exists {
		t.Fatal("failure retained stale commands")
	}
}

func TestDSHCommandsControlWireAndNativeLogs(t *testing.T) {
	for _, line := range []string{"/plan", "/plan off", "/plan   off", "/计划 off", "/计划\t off"} {
		t.Run(line, func(t *testing.T) {
			f, r := newDSHCommandsFixture(t)
			q := dshMetadataRequest(f.f)
			result, err := r.Command(context.Background(), q, line)
			if err != nil || result.CommandID == "" || result.Text != "Native plan changed" {
				t.Fatalf("control: %+v, %v", result, err)
			}
			if dshCountRPC(f.f, "commands/execute") != 1 || dshCountRPC(f.f, "session/create") != 0 || dshCountRPC(f.f, "session/prompt") != 0 {
				t.Fatal("control used prompt/create or retried")
			}
			f.f.mu.Lock()
			defer f.f.mu.Unlock()
			for i, method := range f.f.requests {
				if method != "commands/execute" {
					continue
				}
				args := f.f.args[i]
				var actual string
				_ = json.Unmarshal(args["line"], &actual)
				if actual != strings.Replace(line, "计划", "plan", 1) || len(args) != 3 || string(args["agentId"]) != `"source-session"` || string(args["submittedAttachments"]) != "[]" || args["signal"] != nil {
					t.Fatalf("wire: %v", args)
				}
			}
		})
	}
}

func TestDSHCommandsPlanContextAllowsNextControlAndPreparation(t *testing.T) {
	f, r := newDSHCommandsFixture(t)
	f.planContext = true
	q := dshMetadataRequest(f.f)
	for _, line := range []string{"/plan", "/plan off"} {
		if _, err := r.Command(t.Context(), q, line); err != nil {
			t.Fatal("计划通知不应阻止控制命令", line, err)
		}
	}
	if _, err := r.Prepare(t.Context(), q); err != nil {
		t.Fatal("计划通知不应阻止下次准备", err)
	}
	commands, ready, err := r.Commands(t.Context(), q)
	if err != nil || !ready || len(commands) != 2 {
		t.Fatalf("计划通知不应阻止读取目录: ready=%t commands=%d err=%v", ready, len(commands), err)
	}
	if dshCountRPC(f.f, "session/prompt") != 0 || dshCountRPC(f.f, "session/updateQueue") != 0 {
		t.Fatal("控制操作不能触发推理或清除原生通知")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	q.Prompt = "hello"
	result, err := r.Run(ctx, q, nil)
	if err != nil || result.Text != "hello back" || dshCountRPC(f.f, "session/prompt") != 1 {
		t.Fatalf("原生通知不能阻止下一轮输入和完成确认: result=%+v err=%v", result, err)
	}
}

func TestDSHCommandsQueuedUserAndUnknownItemsRemainBusy(t *testing.T) {
	for _, test := range []struct{ name, queue string }{
		{"queued", `[{"id":"user-input","placement":"queued","content":[]}]`},
		{"steering", `[{"id":"user-input","placement":"steering","content":[]}]`},
		{"unknown-placement", `[{"id":"unknown-input","placement":"future","content":[]}]`},
		{"missing-placement", `[{"id":"unknown-input","content":[]}]`},
		{"missing-id", `[{"placement":"context","content":[]}]`},
		{"missing-content", `[{"id":"notice","placement":"context"}]`},
		{"null-content", `[{"id":"notice","placement":"context","content":null}]`},
		{"context-with-user-rpc", `[{"id":"notice","placement":"context","rpcId":"user-request","content":[]}]`},
		{"mixed-context-and-user", `[{"id":"notice","placement":"context","content":[]},{"id":"user-input","placement":"queued","content":[]}]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			f, r := newDSHCommandsFixture(t)
			f.queueOverride = json.RawMessage(test.queue)
			q := dshMetadataRequest(f.f)
			if _, _, err := r.Commands(t.Context(), q); err != nil {
				t.Fatal("只读目录不应依赖队列空闲", err)
			}
			if _, err := r.Command(t.Context(), q, "/plan"); err == nil {
				t.Fatal("待执行或未知队列项不能执行控制命令")
			}
			if _, err := r.Prepare(t.Context(), q); err == nil {
				t.Fatal("待执行或未知队列项不能准备会话")
			}
			if dshCountRPC(f.f, "commands/execute") != 0 || dshCountRPC(f.f, "session/prompt") != 0 || dshCountRPC(f.f, "session/updateQueue") != 0 {
				t.Fatal("不能执行命令、发送输入或清除待执行队列")
			}
		})
	}
}

func TestDSHCommandsControlUsesScopedProducerName(t *testing.T) {
	for _, name := range []string{"planning", "goal", "mcp", "wiki"} {
		t.Run(name, func(t *testing.T) {
			f, r := newDSHCommandsFixture(t)
			q := dshMetadataRequest(f.f)
			f.descriptors[0].Name = name
			f.descriptors = append(f.descriptors, dshCommandDescriptor{Name: "plan", DefinitionID: "plugin/plan"})
			if _, err := r.Command(t.Context(), q, "/plan off"); err == nil || dshCountRPC(f.f, "commands/execute") != 0 {
				t.Fatal("alias bypassed the exact scoped producer", err)
			}
			for _, line := range []string{"/" + name + " off", "/计划 off"} {
				if result, err := r.Command(t.Context(), q, line); err != nil || result.CommandID == "" {
					t.Fatal("verified renamed control failed", line, result, err)
				}
			}
			commands, ready, err := r.Commands(t.Context(), q)
			if err != nil || !ready || len(commands) != 2 || commands[0].Name != name || commands[0].Kind != "control" || commands[0].Scope != "native" || !commands[0].Builtin || !reflect.DeepEqual(commands[0].Aliases, []string{"计划"}) {
				t.Fatal("native directory lost the verified producer identity", commands, err)
			}
			f.f.mu.Lock()
			defer f.f.mu.Unlock()
			executed := 0
			for i, method := range f.f.requests {
				if method != "commands/execute" {
					continue
				}
				var actual string
				if json.Unmarshal(f.f.args[i]["line"], &actual) != nil || actual != "/"+name+" off" {
					t.Fatal("control did not use the effective native token", f.f.args[i])
				}
				executed++
			}
			if executed != 2 {
				t.Fatal("renamed control was retried or skipped", executed)
			}
		})
	}
}

func TestDSHCommandsControlRestoresOnlyVerifiedColdIdentity(t *testing.T) {
	f, r := newDSHCommandsFixture(t)
	q := dshMetadataRequest(f.f)
	f.cold[q.NativeSessionID] = true
	result, err := r.Command(context.Background(), q, "/plan off")
	if err != nil || result.CommandID == "" || dshCountRPC(f.f, "session/create") != 0 {
		t.Fatalf("cold control replaced source: %+v, %v", result, err)
	}
	if state := r.Snapshot(q.ChatID); state == nil || state.NativeSessionID != q.NativeSessionID {
		t.Fatalf("cold control lost canonical identity: %+v", state)
	}
}

func TestDSHCommandsNativeNameAndAliasPrecedence(t *testing.T) {
	descriptors := []dshCommandDescriptor{{DefinitionID: dshPlanDefinition, Name: "planning"}, {DefinitionID: "plugin/plan", Name: "plan"}}
	if _, _, _, _, err := dshControlLine("/plan off", descriptors, nil); err == nil {
		t.Fatal("English alias bypassed exact scoped producer")
	}
	line, name, spec, hasArgs, err := dshControlLine("/计划   off", descriptors, nil)
	if err != nil || name != "planning" || line != "/planning   off" || spec.definitionID != dshPlanDefinition || !hasArgs {
		t.Fatalf("definition alias did not preserve native line: %q, %q, %+v, %v, %v", line, name, spec, hasArgs, err)
	}
	commands := dshDirectory(descriptors, nil)
	if len(commands) != 1 || commands[0].ArgumentHint != "[off|<message>]" || commands[0].ArgumentPolicy != dshArgPolicyPlan || !reflect.DeepEqual(commands[0].Aliases, []string{"计划"}) {
		t.Fatalf("directory advertised unsupported prompt input/alias: %+v", commands)
	}
}

func TestDSHCommandsDisplayNamesFollowVerifiedProducers(t *testing.T) {
	descriptors := []dshCommandDescriptor{
		{DefinitionID: dshPermissionDefinition, Name: "access", Description: "Custom permission description"},
		{DefinitionID: dshFeedbackDefinition, Name: "report", Description: "Record feedback about this session"},
		{DefinitionID: "plugin/feedback", Name: "feedback", Description: "Plugin-owned description"},
	}
	commands := dshDirectory(descriptors, []dshSkillDescriptor{{Name: "custom-skill", Description: "Skill-owned description"}})
	if len(commands) != 3 {
		t.Fatalf("unexpected directory: %+v", commands)
	}
	for i, expected := range []struct{ name, displayName, description string }{
		{"access", "Permission preset", "Custom permission description"},
		{"report", "Feedback", "Record feedback about this session"},
		{"custom-skill", "", "Skill-owned description"},
	} {
		if command := commands[i]; command.Name != expected.name || command.NativeName != expected.name ||
			command.DisplayName != expected.displayName || command.Description != expected.description {
			t.Fatalf("display name changed native identity or description: %+v", command)
		}
	}
}

func TestDSHCommandsControlRejectsProducerArgumentsAndAmbiguity(t *testing.T) {
	cases := []struct {
		name, line string
		change     func(*dshCommandsFixture, *AgentRequest)
	}{
		{"unknown", "/export", nil},
		{"prompt", "/plan explain", nil},
		{"case", "/plan OFF", nil},
		{"newline", "/plan\noff", nil},
		{"native-separator", "/plan off", nil},
		{"shadow", "/plan", func(f *dshCommandsFixture, _ *AgentRequest) { f.descriptors[0].DefinitionID = "plugin/plan" }},
		{"alias-shadow", "/计划", func(f *dshCommandsFixture, _ *AgentRequest) {
			f.descriptors = append(f.descriptors, dshCommandDescriptor{Name: "计划", DefinitionID: "plugin/plan"})
		}},
		{"skill-conflict", "/plan", func(f *dshCommandsFixture, _ *AgentRequest) {
			value := true
			f.skills = append(f.skills, dshSkillDescriptor{Name: "plan", ModelInvocable: &value})
		}},
		{"directory-failed", "/plan", func(f *dshCommandsFixture, _ *AgentRequest) { f.listFailure = true }},
		{"input", "/plan", func(_ *dshCommandsFixture, q *AgentRequest) { q.Prompt = "not empty" }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			f, r := newDSHCommandsFixture(t)
			q := dshMetadataRequest(f.f)
			if test.change != nil {
				test.change(f, &q)
			}
			if _, err := r.Command(context.Background(), q, test.line); err == nil {
				t.Fatal("accepted unsupported control")
			}
			if dshCountRPC(f.f, "commands/execute") != 0 || dshCountRPC(f.f, "session/create") != 0 || dshCountRPC(f.f, "session/prompt") != 0 {
				t.Fatal("rejected control reached mutation")
			}
		})
	}
}

func TestDSHCommandsBoundSourceDoesNotListSessions(t *testing.T) {
	for _, operation := range []string{"directory", "command", "skill"} {
		t.Run(operation, func(t *testing.T) {
			f, r := newDSHCommandsFixture(t)
			f.metadata.listFailure = true
			q := dshMetadataRequest(f.f)
			var err error
			switch operation {
			case "directory":
				_, _, err = r.Commands(t.Context(), q)
			case "command":
				_, err = r.Command(t.Context(), q, "/plan")
			case "skill":
				err = r.ValidateSkill(t.Context(), q, "/review-code inspect")
			}
			if err != nil || dshCountRPC(f.f, "session/list") != 0 {
				t.Fatalf("已绑定来源依赖全局目录: %v", err)
			}
		})
	}
}

func TestDSHCommandsSourceAndIdleBoundaries(t *testing.T) {
	for _, boundary := range []string{"cwd", "projected-cwd", "empty-projected-cwd", "origin", "format", "archived", "queue", "pending", "running", "unknown-state", "unknown-source", "revoked"} {
		t.Run(boundary, func(t *testing.T) {
			f, r := newDSHCommandsFixture(t)
			q := dshMetadataRequest(f.f)
			switch boundary {
			case "cwd":
				f.metadata.cwd[q.NativeSessionID] = f.f.cwd + "/other"
			case "projected-cwd":
				f.metadata.projectedCWD = map[string]string{q.NativeSessionID: f.f.cwd + "/other"}
			case "empty-projected-cwd":
				f.metadata.projectedCWD = map[string]string{q.NativeSessionID: ""}
			case "origin":
				f.metadata.items[0].Origin = "fork"
			case "format":
				f.metadata.items[0].FormatStatus = "legacy"
			case "archived":
				f.metadata.archived[q.NativeSessionID] = true
			case "queue":
				f.metadata.queue[q.NativeSessionID] = true
			case "pending":
				f.metadata.pendingInput[q.NativeSessionID] = true
			case "running":
				f.f.pending[q.NativeSessionID] = true
			case "unknown-state":
				f.metadata.missingState = true
			case "unknown-source":
				delete(f.f.records, q.NativeSessionID)
			case "revoked":
				q.BeforeTranscript = func(context.Context) error { return errors.New("control revoked") }
			}
			_, _, err := r.Commands(context.Background(), q)
			readable := boundary == "queue" || boundary == "pending" || boundary == "running" || boundary == "unknown-state"
			if readable && err != nil || !readable && err == nil {
				t.Fatalf("directory source boundary %s: %v", boundary, err)
			}
			if _, err := r.Command(context.Background(), q, "/plan"); err == nil {
				t.Fatal("control accepted invalid source")
			}
			assertDSHMetadataPassive(t, f.f)
		})
	}
}

func TestDSHCommandsBusinessFailureAndUnknownCompletionNeverRetry(t *testing.T) {
	for _, failure := range []string{"business", "HTTP", "wrong-log", "missing-log"} {
		t.Run(failure, func(t *testing.T) {
			f, r := newDSHCommandsFixture(t)
			switch failure {
			case "business":
				f.businessError = true
			case "HTTP":
				f.httpFailure = true
			case "wrong-log":
				f.wrongLog = true
			case "missing-log":
				f.noLogs = true
			}
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			result, err := r.Command(ctx, dshMetadataRequest(f.f), "/plan")
			if err == nil {
				t.Fatalf("accepted failed result: %+v", result)
			}
			if failure == "business" && (result.CommandID == "" || result.Text != "Native plan rejected") {
				t.Fatalf("lost native failure identity: %+v", result)
			}
			if dshCountRPC(f.f, "commands/execute") != 1 || dshCountRPC(f.f, "session/prompt") != 0 {
				t.Fatal("control retried or fell back to prompt")
			}
		})
	}
}

func TestDSHCommandsReservedSkillsNeverReachPrompt(t *testing.T) {
	for _, name := range []string{"wiki", "mcp", "mcps", "goal", "plan"} {
		t.Run(name, func(t *testing.T) {
			f, r := newDSHCommandsFixture(t)
			f.skills[0].Name = name
			q := dshMetadataRequest(f.f)
			commands, ready, err := r.Commands(t.Context(), q)
			if err != nil || ready || len(commands) != 0 {
				t.Fatalf("reserved Skill appeared in directory: %+v, %v", commands, err)
			}
			q.Prompt = "/" + name
			if err := r.ValidateSkill(t.Context(), q, q.Prompt); err == nil {
				t.Fatal("reserved Skill passed admission")
			}
			if _, err := r.Run(t.Context(), q, nil); err == nil || dshCountRPC(f.f, "session/prompt") != 0 {
				t.Fatal("reserved Skill reached model input", err)
			}
		})
	}
}

func TestDSHCommandsSkillAdmissionAndLivePrompt(t *testing.T) {
	f, r := newDSHCommandsFixture(t)
	q := dshMetadataRequest(f.f)
	q.Prompt = " /review-code  inspect this file\nwith care "
	if err := r.ValidateSkill(context.Background(), q, q.Prompt); err != nil {
		t.Fatal(err)
	}
	assertDSHMetadataPassive(t, f.f)
	if dshCountRPC(f.f, "commands/list") != 0 {
		t.Fatal("admission restored Agent")
	}
	result, err := r.Run(context.Background(), q, nil)
	if err != nil || result.SessionID != q.NativeSessionID {
		t.Fatalf("Skill run: %+v, %v", result, err)
	}
	f.f.mu.Lock()
	defer f.f.mu.Unlock()
	for i, method := range f.f.requests {
		if method != "session/prompt" {
			continue
		}
		var request struct {
			Content []struct{ Type, Text string } `json:"content"`
		}
		if json.Unmarshal(f.f.args[i]["request"], &request) != nil || len(request.Content) != 1 || request.Content[0].Text != q.Prompt {
			t.Fatalf("Skill body changed: %s", f.f.args[i]["request"])
		}
		return
	}
	t.Fatal("native Skill did not reach session/prompt")
}

func TestDSHCommandsSkillUnknownStaleConflictAndOrdinaryText(t *testing.T) {
	for _, mode := range []string{"unknown", "invalid-case", "stale", "conflict", "catalog-failed", "ordinary"} {
		t.Run(mode, func(t *testing.T) {
			f, r := newDSHCommandsFixture(t)
			q := dshMetadataRequest(f.f)
			q.Prompt = "/review-code inspect"
			switch mode {
			case "unknown":
				q.Prompt = "/unknown inspect"
			case "invalid-case":
				q.Prompt = "/Review-code inspect"
			case "stale":
				if err := r.ValidateSkill(context.Background(), q, q.Prompt); err != nil {
					t.Fatal(err)
				}
				f.f.mu.Lock()
				f.skills = []dshSkillDescriptor{}
				f.f.mu.Unlock()
			case "conflict":
				f.descriptors = append(f.descriptors, dshCommandDescriptor{Name: "review-code", DefinitionID: "plugin/review"})
			case "catalog-failed":
				f.listFailure = true
			case "ordinary":
				q.Prompt = "explain /review-code without invoking it"
				f.listFailure = true
			}
			_, err := r.Run(context.Background(), q, nil)
			if mode == "ordinary" {
				if err != nil || dshCountRPC(f.f, "session/prompt") != 1 {
					t.Fatalf("ordinary text broken: %v", err)
				}
			} else if err == nil || dshCountRPC(f.f, "session/prompt") != 0 {
				t.Fatalf("invalid Skill reached prompt: %v", err)
			}
		})
	}
}

func TestDSHCommandsOrdinaryPromptDoesNotWaitForDiscovery(t *testing.T) {
	f, r := newDSHCommandsFixture(t)
	f.listWait = make(chan struct{})
	q := dshMetadataRequest(f.f)
	q.Prompt = "explain the project"
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if _, err := r.Run(ctx, q, nil); err != nil {
		t.Fatalf("ordinary prompt waited for optional discovery: %v", err)
	}
	if got := dshCountRPC(f.f, "session/prompt"); got != 1 {
		t.Fatalf("prompt submissions = %d, want 1", got)
	}
	if got := dshCountRPC(f.f, "commands/list"); got != 0 {
		t.Fatalf("ordinary prompt discovered commands %d times", got)
	}
}

func TestDSHCommandsStopPreservesHostAndOtherChat(t *testing.T) {
	f, r := newDSHCommandsFixture(t)
	q := dshMetadataRequest(f.f)
	f.stall, f.started = true, make(chan struct{})
	done := make(chan error, 1)
	go func() { _, err := r.Command(context.Background(), q, "/plan"); done <- err }()
	select {
	case <-f.started:
	case <-time.After(3 * time.Second):
		t.Fatal("control did not start")
	}
	r.Stop(q.ChatID)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Stop reported success")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Stop did not release command")
	}
	if r.host == nil || r.host.client.ctx.Err() != nil {
		t.Fatal("Stop destroyed shared Host")
	}
	f.f.mu.Lock()
	f.stall = false
	f.f.mu.Unlock()
	f.metadata.add("other-session", 2, []dshRecord{})
	q.ChatID, q.NativeSessionID = "other-chat", "other-session"
	if _, err := r.Command(context.Background(), q, "/plan off"); err != nil {
		t.Fatalf("other chat lost Host: %v", err)
	}
}

func TestDSHCommandsPermissionReadWriteAndStateSync(t *testing.T) {
	f, r := newDSHCommandsFixture(t)
	f.descriptors = append(f.descriptors, dshCommandDescriptor{
		DefinitionID: dshPermissionDefinition,
		Name:         "permission",
		Description:  "Switch the permission preset",
	})
	f.permission = "workspace-write"
	f.commandResult = func(id, line string, input *chatmodel.SlashCommandInput) (string, string, bool) {
		if input.Arguments == "" {
			return "current preset " + f.permission, "success", true
		}
		f.permission = input.Arguments
		return "preset " + input.Arguments, "success", true
	}
	q := dshMetadataRequest(f.f)
	if _, err := r.Prepare(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	commands, ready, err := r.Commands(context.Background(), q)
	if err != nil || !ready {
		t.Fatalf("commands ready=%t err=%v", ready, err)
	}
	var permCmd *chatmodel.SlashCommand
	for i := range commands {
		if commands[i].Name == "permission" {
			permCmd = &commands[i]
		}
	}
	if permCmd == nil || permCmd.ArgumentHint != "[preset]" || permCmd.ArgumentPolicy != dshArgPolicyOptionalToken || len(permCmd.Aliases) != 0 {
		t.Fatalf("unexpected permission descriptor: %+v", permCmd)
	}
	readRes, err := r.Command(context.Background(), q, "/permission")
	if err != nil || readRes.AgentState == nil || readRes.PermissionUpdated || readRes.Text != "current preset workspace-write" {
		t.Fatalf("read /permission failed: %+v, %v", readRes, err)
	}
	writeRes, err := r.Command(context.Background(), q, "/permission read-only")
	if err != nil || writeRes.AgentState == nil || !writeRes.PermissionUpdated || writeRes.PermissionValue != "read-only" || !writeRes.PermissionPersistable {
		t.Fatalf("write /permission read-only failed: %+v, %v", writeRes, err)
	}
	autoRes, err := r.Command(context.Background(), q, "/permission auto")
	if err != nil || autoRes.AgentState == nil || !autoRes.PermissionUpdated || autoRes.PermissionValue != "auto" || autoRes.PermissionPersistable {
		t.Fatalf("write /permission auto should be non-persistable: %+v, %v", autoRes, err)
	}
	for _, invalid := range []string{"/permission read-only extra", "/permission\nread-only", "/permission read-only"} {
		before := dshCountRPC(f.f, "commands/execute")
		if _, err := r.Command(context.Background(), q, invalid); !errors.Is(err, ErrDSHCommandRejected) || dshCountRPC(f.f, "commands/execute") != before {
			t.Fatalf("invalid permission %q was not rejected before execute: err=%v", invalid, err)
		}
	}
}

func TestDSHCommandsFeedbackRedactionAndRecordInputFalse(t *testing.T) {
	f, r := newDSHCommandsFixture(t)
	f.descriptors = append(f.descriptors, dshCommandDescriptor{
		DefinitionID: dshFeedbackDefinition,
		Name:         "feedback",
		Description:  "Record feedback about this session",
	})
	q := dshMetadataRequest(f.f)
	for _, bad := range []string{"/feedback", "/feedback   ", "/feedback note"} {
		if _, err := r.Command(context.Background(), q, bad); !errors.Is(err, ErrDSHCommandRejected) {
			t.Fatalf("invalid feedback %q was not rejected: %v", bad, err)
		}
	}
	if dshCountRPC(f.f, "commands/execute") != 0 {
		t.Fatal("invalid feedback reached commands/execute")
	}

	// recordInput=false 严格要求 command/run 不包含 args；如果日志违规记录了 args，必须拒绝确认。
	f.commandResult = func(id, line string, input *chatmodel.SlashCommandInput) (string, string, bool) {
		return "Feedback recorded for session " + id + "\nAnonymous user: anon-secret-123.", "success", true
	}
	if _, err := r.Command(context.Background(), q, "/feedback unexpected logged args"); err == nil {
		t.Fatal("accepted feedback command/run that violated recordInput:false by recording args")
	}

	// 正常 recordInput=false：确认原始日志，且公共回执不得泄露原生 session ID 或 anonymous user ID。
	f.commandResult = func(id, line string, input *chatmodel.SlashCommandInput) (string, string, bool) {
		return "Feedback recorded for session " + id + "\nAnonymous user: anon-secret-123.", "success", false
	}
	res, err := r.Command(context.Background(), q, "/feedback line one\nline two")
	if err != nil || res.CommandID == "" || res.Text != "Feedback recorded for this session." {
		t.Fatalf("feedback failed or leaked raw text: %+v, %v", res, err)
	}
	if strings.Contains(res.Text, q.NativeSessionID) || strings.Contains(res.Text, "anon-secret-123") {
		t.Fatalf("feedback public output leaked host identity: %q", res.Text)
	}
}
