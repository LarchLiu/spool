package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	chatmodel "spool/internal/model"
)

// This fixture speaks the fixed rc.3 Remote contract through the real transport.
// It owns no provider process, provider home, or persistent developer data.
type dshSessionFixture struct {
	f                 *dshFixture
	items             []dshSessionSummary
	archived          map[string]bool
	children          map[string]bool
	cwd               map[string]string
	projectedCWD      map[string]string
	queue             map[string]bool
	pendingInput      map[string]bool
	missingState      bool
	listFailure       bool
	missingArchives   bool
	wrongArchiveReply bool
	archiveMutated    bool
	archiveReadError  bool
	archiveReadChange bool
	forkReadFailure   bool
	forkAttachFailure bool
	forkWrongCWD      bool
	forkWrongHistory  bool
	forkExtraHistory  bool
	pageSize          int
}

func newDSHSessionFixture(t *testing.T) (*dshFixture, *dshSessionFixture, *DSHRunner) {
	t.Helper()
	f := newDSHFixture(t)
	m := &dshSessionFixture{f: f, items: []dshSessionSummary{}, archived: map[string]bool{}, children: map[string]bool{}, cwd: map[string]string{}, queue: map[string]bool{}, pendingInput: map[string]bool{}}
	f.metadata = m
	return f, m, f.runner(t)
}

func (m *dshSessionFixture) add(id string, stamp int64, records []dshRecord) {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	m.items = append(m.items, dshSessionSummary{SessionID: id, UpdatedAt: stamp, CWD: m.f.cwd})
	m.f.records[id] = records
}

func (m *dshSessionFixture) archiveIDs() []string {
	ids := make([]string, 0, len(m.archived))
	for id := range m.archived {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (m *dshSessionFixture) workspaceBaseline() any {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	ids := m.archiveIDs()
	if m.missingArchives {
		ids = nil
	}
	if m.archiveMutated && m.archiveReadError {
		ids = nil
	}
	if m.archiveMutated && m.archiveReadChange {
		ids = []string{"unrelated-archive"}
	}
	return map[string]any{"type": "baseline", "value": map[string]any{"items": []any{}, "archivedSessionIds": ids, "pinnedSessionIds": []any{}}}
}

func (m *dshSessionFixture) follow(id string, opening map[string]any) map[string]any {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	header := opening["header"].(map[string]any)
	if cwd, ok := m.cwd[id]; ok {
		header["cwd"] = cwd
	}
	if cwd, ok := m.projectedCWD[id]; ok {
		opening["projections"] = map[string]any{"kind": "baseline", "values": map[string]any{"workingDirectory": cwd}}
	}
	for _, item := range m.items {
		if item.SessionID == id {
			header["origin"], header["parentSession"], header["createdAt"] = item.Origin, item.ParentSessionID, item.UpdatedAt
		}
	}
	if m.children[id] && m.forkReadFailure {
		delete(opening, "header")
	}
	if m.children[id] && m.forkWrongCWD {
		header["cwd"] = m.f.cwd + "/other"
	}
	if m.pageSize > 0 {
		records := opening["records"].([]dshRecord)
		if len(records) > m.pageSize {
			opening["records"] = records[len(records)-m.pageSize:]
			opening["hasMore"] = true
		}
	}
	return opening
}

func (m *dshSessionFixture) projections(id string, value any) any {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	if _, exists := m.f.records[id]; !exists {
		return nil
	}
	for _, item := range m.items {
		if item.SessionID == id && item.FormatStatus != "" && item.FormatStatus != "current" {
			return map[string]any{"kind": item.FormatStatus, "values": map[string]any{}}
		}
	}
	return value
}

func (m *dshSessionFixture) state(id string, value any) any {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	if m.missingState {
		return map[string]any{}
	}
	state := value.(map[string]any)
	if m.queue[id] {
		state["queue"] = []any{map[string]any{"id": "queued-input"}}
	}
	if m.pendingInput[id] {
		state["pendingInput"] = []any{"inbox-input"}
	}
	return state
}

func (m *dshSessionFixture) rpc(method string, args map[string]json.RawMessage) (any, any) {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	bad := func() (any, any) {
		return nil, map[string]any{"code": "gateway/bad-request", "message": "fixture rejected metadata contract"}
	}
	if method == "session/list" {
		if len(args) != 1 || string(args["_request"]) != "{}" || m.listFailure {
			return bad()
		}
		return map[string]any{"items": m.items}, nil
	}
	var q struct {
		SessionID      string `json:"sessionId"`
		AllowMigration *bool  `json:"allowMigration"`
		AtSeq          *int64 `json:"atSeq"`
		Address        struct {
			SessionID string `json:"sessionId"`
		} `json:"address"`
		BeforeSeq int64 `json:"beforeSeq"`
	}
	if len(args) != 1 || json.Unmarshal(args["request"], &q) != nil {
		return bad()
	}
	if method == "session/events" {
		records := m.f.records[q.Address.SessionID]
		end := 0
		for end < len(records) && records[end].Event.Seq < q.BeforeSeq {
			end++
		}
		return map[string]any{"records": records[:end], "hasMore": false}, nil
	}
	if method == "session/fork" {
		if q.AllowMigration == nil || *q.AllowMigration {
			return bad()
		}
		id := fmt.Sprintf("child-%d", len(m.children))
		boundary, err := dshForkBoundary(q.SessionID, "", m.f.records[q.SessionID])
		if err != nil {
			return bad()
		}
		if q.AtSeq != nil {
			boundary = *q.AtSeq
		}
		records := []dshRecord{}
		for _, record := range m.f.records[q.SessionID] {
			if record.Event.Seq > boundary {
				break
			}
			if record.Event.Type == "user/message" {
				var message map[string]any
				_ = json.Unmarshal(record.Event.Data, &message)
				message["id"] = id + ":" + message["id"].(string)
				record.Event.Data, _ = json.Marshal(message)
			}
			records = append(records, record)
		}
		if m.forkWrongHistory {
			records[1].Event.Data = json.RawMessage(`{"id":"wrong","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"different"}]}`)
		}
		if m.forkExtraHistory {
			records = append(records, dshTestRecord(int64(len(records)), "step/end", `{"turn":0,"step":0}`))
		}
		m.f.records[id], m.children[id] = records, true
		m.items = append(m.items, dshSessionSummary{SessionID: id, UpdatedAt: 100, CWD: m.f.cwd})
		if m.forkAttachFailure {
			return nil, map[string]any{"code": "session/workspace-attach-failed", "message": "workspace attachment failed", "details": map[string]any{"sessionId": id, "workspaceId": "workspace"}}
		}
		return map[string]any{"sessionId": id}, nil
	}
	var request map[string]json.RawMessage
	_ = json.Unmarshal(args["request"], &request)
	if len(request) != 1 || request["sessionId"] == nil {
		return bad()
	}
	if method == "workspace/archiveSession" {
		m.archived[q.SessionID] = true
	} else {
		delete(m.archived, q.SessionID)
	}
	m.archiveMutated = true
	ids := m.archiveIDs()
	if m.wrongArchiveReply {
		ids = append(ids, "unrelated-new-id")
	}
	return map[string]any{"archivedSessionIds": ids}, nil
}

func dshForkFixtureRecords() []dshRecord {
	var records []dshRecord
	for turn := 0; turn < 2; turn++ {
		seq := int64(len(records))
		records = append(records,
			dshTestRecord(seq, "turn/start", fmt.Sprintf(`{"turn":%d}`, turn)),
			dshTestRecord(seq+1, "user/message", fmt.Sprintf(`{"id":"input-%d","role":"user","source":{"kind":"user","rpcId":"receipt-%d"},"content":[{"type":"text","text":"repeated prompt"}]}`, turn, turn)),
			dshTestRecord(seq+2, "assistant/message", fmt.Sprintf(`{"turn":%d,"step":0,"message":{"id":"answer-%d","role":"assistant","content":[{"type":"text","text":"answer"}]}}`, turn, turn)),
			dshTestRecord(seq+3, "turn/end", fmt.Sprintf(`{"turn":%d,"reason":{"kind":"completed"}}`, turn)),
		)
	}
	return append(records, dshTestRecord(8, "step/end", `{"turn":1,"step":0}`))
}

func dshMetadataRequest(f *dshFixture) AgentRequest {
	return AgentRequest{ChatID: "source-chat", Backend: chatmodel.BackendDSH, NativeSessionID: "source-session", WorkingDirectory: f.cwd}
}

func dshCountRPC(f *dshFixture, method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, request := range f.requests {
		if request == method {
			n++
		}
	}
	return n
}

func assertDSHMetadataPassive(t *testing.T, f *dshFixture) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, method := range f.requests {
		if method == "session/prompt" || method == "session/create" || method == "session/cancel" || method == "session/selectModel" || method == "permissionPresets/set" || strings.Contains(method, "delete") {
			t.Fatalf("metadata operation used %s", method)
		}
	}
	for _, open := range f.opens {
		if open.Endpoint == "workspace/follow" && len(open.Args) != 0 {
			t.Fatalf("workspace follow invented arguments: %v", open.Args)
		}
		if open.Endpoint != "session/follow" {
			continue
		}
		var request map[string]json.RawMessage
		_ = json.Unmarshal(open.Args["request"], &request)
		if request["activate"] != nil || request["assistantStream"] != nil {
			t.Fatalf("metadata follow activated source: %v", request)
		}
	}
}

func TestDSHNativeMetadataRetainsCapabilitiesWithoutPrepare(t *testing.T) {
	for _, operation := range []string{"fork", "archive", "unarchive", "validate"} {
		t.Run(operation, func(t *testing.T) {
			f, m, r := newDSHSessionFixture(t)
			m.add("source-session", 10, dshForkFixtureRecords())
			q := dshMetadataRequest(f)
			var err error
			switch operation {
			case "fork":
				_, err = r.ForkNativeSession(t.Context(), q)
			case "archive":
				err = r.ArchiveSession(t.Context(), q)
			case "unarchive":
				m.archived[q.NativeSessionID] = true
				err = r.UnarchiveSession(t.Context(), q)
			case "validate":
				err = r.ValidateSession(t.Context(), q)
			}
			if err != nil {
				t.Fatal(err)
			}
			state := r.Snapshot(q.ChatID)
			if state == nil || state.Status != "not_prepared" || state.NativeSessionID != q.NativeSessionID || !reflect.DeepEqual(state.Capabilities, dshCapabilities()) {
				t.Fatalf("passive metadata lost unprepared session capabilities: %+v", state)
			}
			assertDSHMetadataPassive(t, f)
		})
	}
}

func TestDSHForkBoundaryStopsBeforeWhitespaceAppend(t *testing.T) {
	records := dshForkFixtureRecords()
	pending := dshTestRecord(9, "user/message", `{"id":"next-input","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"next prompt"}]}`)
	pending.Event.SurfaceOp = json.RawMessage(" \n\t\"append\" \r\n")
	records = append(records, pending)
	boundary, err := dshForkBoundary("source-session", "", records)
	if err != nil || boundary != 8 {
		t.Fatalf("fork included the next pending input: boundary=%d, err=%v", boundary, err)
	}
}

func TestDSHForkInputIDsComparesMetadataJSONValues(t *testing.T) {
	for _, field := range []string{"surfaceOp", "sourceEventSeqs"} {
		for _, test := range []struct {
			name   string
			source string
			target string
			equal  bool
		}{
			{"string-whitespace", `"append"`, " \n\t\"append\" \r", true},
			{"object-key-order", `{"op":"replace","fromSeq":0}`, " {\n\"fromSeq\": 0, \"op\": \"replace\" } ", true},
			{"array-whitespace", `[0,1]`, " [ 0,\n 1 ] ", true},
			{"changed-value", `"append"`, `"replace"`, false},
			{"changed-object", `{"op":"replace","fromSeq":0}`, `{"op":"replace","fromSeq":1}`, false},
			{"array-order", `[0,1]`, `[1,0]`, false},
			{"missing", "", "", true},
			{"null", `null`, " null ", true},
			{"missing-null", "", `null`, false},
			{"null-missing", `null`, "", false},
			{"invalid-identical", `{`, `{`, false},
			{"invalid-source", `[`, `[0]`, false},
			{"invalid-target", `[0]`, `[`, false},
			{"whitespace-only", " \n", " \n", false},
		} {
			t.Run(field+"/"+test.name, func(t *testing.T) {
				source := dshForkFixtureRecords()
				target := append([]dshRecord(nil), source[:4]...)
				if field == "surfaceOp" {
					source[1].Event.SurfaceOp = json.RawMessage(test.source)
					target[1].Event.SurfaceOp = json.RawMessage(test.target)
				} else {
					source[1].Event.SourceEventSeqs = json.RawMessage(test.source)
					target[1].Event.SourceEventSeqs = json.RawMessage(test.target)
				}
				ids, err := dshForkInputIDs("source-session", "child-session", source, target, 3)
				if (err == nil) != test.equal {
					t.Fatalf("metadata equality=%v, ids=%v, err=%v", test.equal, ids, err)
				}
				if test.equal && ids["input-0"] != "input-0" {
					t.Fatalf("equivalent metadata lost input identity: %v", ids)
				}
			})
		}
	}
}

func TestDSHNativeForkWholeAndReply(t *testing.T) {
	for _, reply := range []bool{false, true} {
		t.Run(fmt.Sprintf("reply=%v", reply), func(t *testing.T) {
			f, m, r := newDSHSessionFixture(t)
			m.add("source-session", 10, dshForkFixtureRecords())
			m.pageSize = 2 // Exercise complete history through production paging.
			q := dshMetadataRequest(f)
			if reply {
				q.ForkThroughTurn = dshIdentity(q.NativeSessionID, "turn", 0)
			}
			fork, err := r.ForkNativeSession(t.Context(), q)
			if err != nil {
				t.Fatal(err)
			}
			if fork.ID != "child-0" || fork.InputIDs["input-0"] != "child-0:input-0" || fork.InputIDs[dshIdentity(q.NativeSessionID, "turn", 0)] != dshIdentity(fork.ID, "turn", 0) {
				t.Fatalf("missing native identity mapping: %+v", fork)
			}
			if reply && fork.InputIDs["input-1"] != "" || !reply && fork.InputIDs["input-1"] != "child-0:input-1" {
				t.Fatalf("incorrect inclusive prefix: %v", fork.InputIDs)
			}
			f.mu.Lock()
			for i, method := range f.requests {
				if method != "session/fork" {
					continue
				}
				var request map[string]json.RawMessage
				_ = json.Unmarshal(f.args[i]["request"], &request)
				if request["origin"] != nil || string(request["allowMigration"]) != "false" || reply && string(request["atSeq"]) != "3" || !reply && request["atSeq"] != nil {
					t.Errorf("incorrect native fork request: %v", request)
				}
			}
			f.mu.Unlock()
			assertDSHMetadataPassive(t, f)
		})
	}
}

func TestDSHNativeForkRejectsUnverifiedSource(t *testing.T) {
	for _, mode := range []string{"cross-session", "sequence", "archived", "missing-archives", "running", "queue", "pending-input", "unknown", "wrong-cwd", "unknown-state", "migration", "side"} {
		t.Run(mode, func(t *testing.T) {
			f, m, r := newDSHSessionFixture(t)
			m.add("source-session", 10, dshForkFixtureRecords())
			q := dshMetadataRequest(f)
			switch mode {
			case "cross-session":
				q.ForkThroughTurn = dshIdentity("another-session", "turn", 0)
			case "sequence":
				q.ForkThroughTurn = "3"
			case "archived":
				m.archived[q.NativeSessionID] = true
			case "missing-archives":
				m.missingArchives = true
			case "running":
				f.pending[q.NativeSessionID] = true
			case "queue":
				m.queue[q.NativeSessionID] = true
			case "pending-input":
				m.pendingInput[q.NativeSessionID] = true
			case "unknown":
				q.NativeSessionID = "unknown-session"
			case "wrong-cwd":
				q.WorkingDirectory += "/other"
			case "unknown-state":
				m.missingState = true
			case "migration":
				m.items[0].FormatStatus = "migration-required"
			case "side":
				m.items[0].Origin = "side"
			}
			if fork, err := r.ForkNativeSession(t.Context(), q); err == nil || fork.ID != "" {
				t.Fatalf("unverified source accepted: %+v, %v", fork, err)
			}
			if dshCountRPC(f, "session/fork") != 0 {
				t.Fatal("rejected source was forked")
			}
			assertDSHMetadataPassive(t, f)
		})
	}
}

func TestDSHNativeForkPreservesCreatedIdentityOnReadbackFailure(t *testing.T) {
	for _, mode := range []string{"header", "cwd", "history", "extra-history", "extra-reply-history", "authorization", "generation", "workspace-attachment"} {
		t.Run(mode, func(t *testing.T) {
			f, m, r := newDSHSessionFixture(t)
			m.add("source-session", 10, dshForkFixtureRecords())
			q := dshMetadataRequest(f)
			switch mode {
			case "header":
				m.forkReadFailure = true
			case "cwd":
				m.forkWrongCWD = true
			case "history":
				m.forkWrongHistory = true
			case "extra-history", "extra-reply-history":
				m.forkExtraHistory = true
				if mode == "extra-reply-history" {
					q.ForkThroughTurn = dshIdentity(q.NativeSessionID, "turn", 0)
				}
			case "workspace-attachment":
				m.forkAttachFailure = true
			case "authorization", "generation":
				q.BeforeTranscript = func(context.Context) error {
					if dshCountRPC(f, "session/fork") == 0 {
						return nil
					}
					if mode == "generation" {
						r.ConfigureDSH(r.hostBinary, "changed-home")
						return nil
					}
					return errors.New("authorization changed")
				}
			}
			fork, err := r.ForkNativeSession(t.Context(), q)
			if err == nil || fork.ID != "child-0" || dshCountRPC(f, "session/fork") != 1 {
				t.Fatalf("partial success was lost or replayed: %+v, %v", fork, err)
			}
			if mode == "extra-history" || mode == "extra-reply-history" {
				f.mu.Lock()
				target := append([]dshRecord(nil), f.records[fork.ID]...)
				f.mu.Unlock()
				if _, _, historyErr := projectDSHHistory(fork.ID, target); historyErr != nil {
					t.Fatalf("extra child history is not valid: %v", historyErr)
				}
			}
			assertDSHMetadataPassive(t, f)
		})
	}
}

func TestDSHNativeArchiveRoundTripAndDispatch(t *testing.T) {
	f, m, dsh := newDSHSessionFixture(t)
	m.add("source-session", 10, dshForkFixtureRecords())
	m.add("other-session", 5, nil)
	m.archived["other-session"] = true
	r := NewRunner(nil, nil)
	r.DSH = dsh
	q := dshMetadataRequest(f)
	if chatmodel.BackendDSH.Native() {
		t.Fatal("DSH changed CLI Native semantics")
	}
	if err := r.ArchiveSession(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	if fork, err := r.ForkNativeSession(t.Context(), q); err == nil || fork.ID != "" {
		t.Fatalf("archived source was forked: %+v %v", fork, err)
	}
	if err := r.UnarchiveSession(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m.archived, map[string]bool{"other-session": true}) {
		t.Fatalf("archive operation changed another chat: %v", m.archived)
	}
	if fork, err := r.ForkNativeSession(t.Context(), q); err != nil || fork.ID == "" {
		t.Fatalf("DSH fork dispatch failed: %+v %v", fork, err)
	}
	if rows, err := r.DSHListSessions(t.Context(), ListSessionsOptions{Limit: 1}); err != nil || len(rows) < 2 {
		t.Fatalf("DSH list wrapper lost archives: %v %v", rows, err)
	}
	assertDSHMetadataPassive(t, f)
}

func TestDSHNativeArchiveRejectsPendingAndUnknownState(t *testing.T) {
	for _, archive := range []bool{false, true} {
		for _, mode := range []string{"running", "queue", "pending-input", "unknown", "cwd", "missing-archives", "wrong-reply", "readback-error", "readback-changed", "authorization", "source-busy", "chat-binding", "unknown-state"} {
			t.Run(fmt.Sprintf("archive=%v/%s", archive, mode), func(t *testing.T) {
				f, m, r := newDSHSessionFixture(t)
				m.add("source-session", 10, dshForkFixtureRecords())
				q := dshMetadataRequest(f)
				switch mode {
				case "running":
					f.pending[q.NativeSessionID] = true
				case "queue":
					m.queue[q.NativeSessionID] = true
				case "pending-input":
					m.pendingInput[q.NativeSessionID] = true
				case "unknown":
					q.NativeSessionID = "unknown-session"
				case "cwd":
					q.WorkingDirectory += "/other"
				case "missing-archives":
					m.missingArchives = true
				case "wrong-reply":
					m.wrongArchiveReply = true
				case "readback-error":
					m.archiveReadError = true
				case "readback-changed":
					m.archiveReadChange = true
				case "authorization":
					q.BeforeTranscript = func(context.Context) error { return errors.New("denied") }
				case "source-busy":
					r.sessions[q.NativeSessionID] = "other-chat"
				case "chat-binding":
					r.chats[q.ChatID] = &dshChat{session: "different-session"}
				case "unknown-state":
					m.missingState = true
				}
				err := r.setSessionArchived(t.Context(), q, archive)
				if err == nil {
					t.Fatal("unverified archive operation succeeded")
				}
				if mode != "wrong-reply" && mode != "readback-error" && mode != "readback-changed" && dshCountRPC(f, "workspace/archiveSession")+dshCountRPC(f, "workspace/unarchiveSession") != 0 {
					t.Fatal("rejected metadata source was mutated")
				}
				assertDSHMetadataPassive(t, f)
			})
		}
	}
}

func TestDSHNativeListFiltersRootsAndKeepsCompleteArchives(t *testing.T) {
	f, m, r := newDSHSessionFixture(t)
	for _, id := range []string{"new", "old", "side", "subagent", "parented", "missing-cwd", "other-project"} {
		m.add(id, int64(len(m.items)+1), nil)
	}
	m.items[2].Origin, m.items[3].Origin = "side", "subagent"
	m.items[4].ParentSessionID = "parent"
	m.items[5].CWD = ""
	m.items[6].CWD = t.TempDir()
	m.archived["old"] = true
	m.archived["unlisted-archive"] = true
	m.items[0].Projections = &dshProjection{}
	title := "Native title"
	m.items[0].Projections.Values.Title = &title
	rows, err := r.ListSessions(t.Context(), ListSessionsOptions{Directory: f.cwd, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	if !reflect.DeepEqual(ids, []string{"missing-cwd", "old", "unlisted-archive"}) || !rows[1].Archived || !rows[2].Archived {
		t.Fatalf("root filter or archive coverage failed: %+v", rows)
	}
	all, err := r.ListSessions(t.Context(), ListSessionsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range all {
		if row.ID == "new" && (row.Title != title || !row.TitleAuthoritative || row.Generation == "") {
			t.Fatalf("native title/generation was lost: %+v", row)
		}
	}
	if dshCountRPC(f, "session/list") != 2 {
		t.Fatal("directory was redundantly listed")
	}
	assertDSHMetadataPassive(t, f)
}

func TestDSHNativeUnarchiveRestoresSourceMissingFromOrdinaryList(t *testing.T) {
	f, m, r := newDSHSessionFixture(t)
	m.archived["source-session"] = true
	m.archived["other-archive"] = true
	f.records["source-session"] = nil
	if err := r.UnarchiveSession(t.Context(), dshMetadataRequest(f)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m.archived, map[string]bool{"other-archive": true}) {
		t.Fatalf("unlisted archive restoration changed unrelated sessions: %v", m.archived)
	}
	assertDSHMetadataPassive(t, f)
}

func TestDSHNativeMetadataRechecksBeforeMutation(t *testing.T) {
	for _, operation := range []string{"fork", "archive", "unarchive"} {
		for _, mode := range []string{"authorization", "history", "generation"} {
			t.Run(operation+"/"+mode, func(t *testing.T) {
				f, m, r := newDSHSessionFixture(t)
				m.add("source-session", 10, dshForkFixtureRecords())
				q := dshMetadataRequest(f)
				checks := 0
				q.BeforeTranscript = func(context.Context) error {
					checks++
					if checks < 3 {
						return nil
					}
					switch mode {
					case "authorization":
						return errors.New("permission revoked before mutation")
					case "history":
						f.mu.Lock()
						f.records[q.NativeSessionID] = append(f.records[q.NativeSessionID], dshTestRecord(9, "step/end", `{"turn":1,"step":0}`))
						f.mu.Unlock()
					case "generation":
						r.ConfigureDSH(r.hostBinary, "changed-home")
					}
					return nil
				}
				var err error
				if operation == "fork" {
					_, err = r.ForkNativeSession(t.Context(), q)
				} else {
					err = r.setSessionArchived(t.Context(), q, operation == "archive")
				}
				if err == nil || dshCountRPC(f, "session/fork")+dshCountRPC(f, "workspace/archiveSession")+dshCountRPC(f, "workspace/unarchiveSession") != 0 {
					t.Fatalf("changed source was mutated: %v", err)
				}
				assertDSHMetadataPassive(t, f)
			})
		}
	}
}

func TestDSHNativeDispatchRejectsBusyAuthorizedSourceChat(t *testing.T) {
	f, _, dsh := newDSHSessionFixture(t)
	r := NewRunner(nil, nil)
	r.DSH = dsh
	q := dshMetadataRequest(f)
	r.chats[q.ChatID] = &runnerChat{backend: chatmodel.BackendDSH, busy: true}
	if _, err := r.ForkNativeSession(t.Context(), q); err == nil {
		t.Fatal("fork bypassed common chat admission")
	}
	if err := r.ArchiveSession(t.Context(), q); err == nil {
		t.Fatal("archive bypassed common chat admission")
	}
	if err := r.UnarchiveSession(t.Context(), q); err == nil {
		t.Fatal("unarchive bypassed common chat admission")
	}
	if len(f.requests) != 0 {
		t.Fatal("busy source dispatched native work")
	}
}

func TestDSHNativeValidateSessionPassivelyChecksBindingBoundary(t *testing.T) {
	for _, mode := range []string{"idle", "archived", "cold-archived", "missing-archives", "running", "queue", "pending-input", "unknown-state", "unknown-source", "cwd", "migration", "side", "parented", "authorization", "history-changed", "source-busy", "chat-busy"} {
		t.Run(mode, func(t *testing.T) {
			f, m, dsh := newDSHSessionFixture(t)
			m.add("source-session", 10, dshForkFixtureRecords())
			r := NewRunner(nil, nil)
			r.DSH = dsh
			q := dshMetadataRequest(f)
			switch mode {
			case "archived", "cold-archived":
				m.archived[q.NativeSessionID] = true
				if mode == "cold-archived" {
					m.items = []dshSessionSummary{}
				}
			case "missing-archives":
				m.missingArchives = true
			case "running":
				f.pending[q.NativeSessionID] = true
			case "queue":
				m.queue[q.NativeSessionID] = true
			case "pending-input":
				m.pendingInput[q.NativeSessionID] = true
			case "unknown-state":
				m.missingState = true
			case "unknown-source":
				q.NativeSessionID = "unknown-session"
			case "cwd":
				q.WorkingDirectory = t.TempDir()
			case "migration":
				m.items[0].FormatStatus = "migration-required"
			case "side":
				m.items[0].Origin = "side"
			case "parented":
				m.items[0].ParentSessionID = "parent-session"
			case "authorization":
				q.BeforeTranscript = func(context.Context) error { return errors.New("binding permission revoked") }
			case "history-changed":
				checks := 0
				q.BeforeTranscript = func(context.Context) error {
					checks++
					if checks == 3 {
						f.mu.Lock()
						f.records[q.NativeSessionID] = append(f.records[q.NativeSessionID], dshTestRecord(9, "step/end", `{"turn":1,"step":0}`))
						f.mu.Unlock()
					}
					return nil
				}
			case "source-busy":
				dsh.sessions[q.NativeSessionID] = "other-chat"
			case "chat-busy":
				r.chats[q.ChatID] = &runnerChat{backend: chatmodel.BackendDSH, busy: true}
			}
			err := r.DSHValidateSession(t.Context(), q)
			if (err == nil) != (mode == "idle") {
				t.Fatalf("binding validation accepted wrong native state: %v", err)
			}
			assertDSHMetadataPassive(t, f)
			if dshCountRPC(f, "session/fork")+dshCountRPC(f, "workspace/archiveSession")+dshCountRPC(f, "workspace/unarchiveSession") != 0 {
				t.Fatal("binding validation mutated native session metadata")
			}
		})
	}
}

func TestDSHNativeListFailsClosed(t *testing.T) {
	for _, mode := range []string{"list-rpc", "archives", "unknown-format", "invalid-cwd", "duplicate"} {
		t.Run(mode, func(t *testing.T) {
			f, m, r := newDSHSessionFixture(t)
			m.add("source-session", 1, nil)
			switch mode {
			case "list-rpc":
				m.listFailure = true
			case "archives":
				m.missingArchives = true
			case "unknown-format":
				m.items[0].FormatStatus = "future"
			case "invalid-cwd":
				m.items[0].CWD = "relative"
			case "duplicate":
				m.items = append(m.items, m.items[0])
			}
			if rows, err := r.ListSessions(t.Context(), ListSessionsOptions{}); err == nil || len(rows) != 0 {
				t.Fatalf("incomplete directory reported success: %v %v", rows, err)
			}
			assertDSHMetadataPassive(t, f)
		})
	}
}

func TestDSHNativeListIsolatesMigrationRequiredMetadata(t *testing.T) {
	f, m, r := newDSHSessionFixture(t)
	m.add("current-session", 10, nil)
	m.add("old-session", 20, nil)
	m.items[1].FormatStatus = "migration-required"
	m.items[1].CWD = t.TempDir()
	m.archived["old-session"] = true
	rows, err := r.ListSessions(t.Context(), ListSessionsOptions{})
	if err != nil || len(rows) != 2 || rows[0].ID != "current-session" || rows[1].ID != "old-session" || !rows[1].RequiresMigration || !rows[1].Archived {
		t.Fatalf("旧格式阻断了当前目录或丢失归档元信息: rows=%+v err=%v", rows, err)
	}
	rows, err = r.ListSessions(t.Context(), ListSessionsOptions{Directory: f.cwd})
	if err != nil || len(rows) != 1 || rows[0].ID != "current-session" {
		t.Fatalf("其他项目旧格式阻断了目录: rows=%+v err=%v", rows, err)
	}
	if dshCountRPC(f, "session/follow") != 0 {
		t.Fatal("目录读取访问了旧格式历史")
	}
	q := dshMetadataRequest(f)
	q.NativeSessionID, q.WorkingDirectory = "old-session", m.items[1].CWD
	if err := r.ValidateSession(t.Context(), q); err == nil {
		t.Fatal("旧格式来源可被导入")
	}
	m.items[1].CWD = filepath.Join(t.TempDir(), "removed-project")
	rows, err = r.ListSessions(t.Context(), ListSessionsOptions{})
	if err != nil || len(rows) != 2 || !rows[1].RequiresMigration || !rows[1].Archived {
		t.Fatalf("已移除的旧项目阻断了当前目录: rows=%+v err=%v", rows, err)
	}
	assertDSHMetadataPassive(t, f)
}

func TestDSHNativeBoundOperationsDoNotListSessions(t *testing.T) {
	for _, operation := range []string{"validate", "fork", "archive", "unarchive", "archive-ids"} {
		t.Run(operation, func(t *testing.T) {
			f, m, r := newDSHSessionFixture(t)
			m.add("source-session", 10, dshForkFixtureRecords())
			m.listFailure = true
			q := dshMetadataRequest(f)
			var err error
			switch operation {
			case "validate":
				err = r.ValidateSession(t.Context(), q)
			case "fork":
				_, err = r.ForkNativeSession(t.Context(), q)
			case "archive":
				err = r.ArchiveSession(t.Context(), q)
			case "unarchive":
				m.archived[q.NativeSessionID] = true
				err = r.UnarchiveSession(t.Context(), q)
			case "archive-ids":
				m.archived["unrelated-session"] = true
				dispatch := NewRunner(nil, nil)
				dispatch.DSH = r
				var ids []string
				ids, err = dispatch.DSHArchivedSessionIDs(t.Context())
				if err == nil && !reflect.DeepEqual(ids, []string{"unrelated-session"}) {
					t.Fatalf("归档集合不完整: %v", ids)
				}
			}
			if err != nil || dshCountRPC(f, "session/list") != 0 {
				t.Fatalf("目标操作依赖全局目录: %v", err)
			}
			assertDSHMetadataPassive(t, f)
		})
	}
}

func TestDSHNativeTargetFormatPreflightRejectsBeforeFollow(t *testing.T) {
	for _, format := range []string{"migration-required", "future"} {
		t.Run(format, func(t *testing.T) {
			f, m, r := newDSHSessionFixture(t)
			m.add("source-session", 10, nil)
			m.items[0].FormatStatus = format
			m.listFailure = true
			if err := r.ValidateSession(t.Context(), dshMetadataRequest(f)); err == nil {
				t.Fatal("非当前格式通过目标预检")
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, open := range f.opens {
				if open.Endpoint == "session/follow" {
					t.Fatal("格式拒绝前打开了会话历史")
				}
			}
		})
	}
}

func TestDSHNativeTargetRejectsNonCurrentSnapshotHeader(t *testing.T) {
	for _, version := range []int{0, 3, 5} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			f, m, r := newDSHSessionFixture(t)
			m.add("source-session", 10, nil)
			f.followSnapshot = func(_ string, opening map[string]any) {
				opening["header"].(map[string]any)["version"] = version
			}
			if err := r.ArchiveSession(t.Context(), dshMetadataRequest(f)); err == nil {
				t.Fatal("非 v4 快照通过来源校验")
			}
			if dshCountRPC(f, "workspace/archiveSession") != 0 {
				t.Fatal("来源校验失败后写入归档")
			}
		})
	}
}

func TestDSHNativeListGenerationIncludesEffectiveStorageHome(t *testing.T) {
	f, m, r := newDSHSessionFixture(t)
	m.add("source-session", 1, nil)
	first, err := r.ListSessions(t.Context(), ListSessionsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r.host.home = t.TempDir() // Same native id and cwd, different effective store.
	second, err := r.ListSessions(t.Context(), ListSessionsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if first[0].Generation == second[0].Generation {
		t.Fatal("DSH metadata generation crossed storage homes")
	}
	assertDSHMetadataPassive(t, f)
}
