package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func dshPlanTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func dshPlanDescriptor(attachments bool) dshCommandDescriptor {
	raw := json.RawMessage(`false`)
	if attachments {
		raw = json.RawMessage(`true`)
	}
	return dshCommandDescriptor{
		DefinitionID: dshPlanDefinition,
		Name:         "plan",
		Description:  "Native plan mode",
		Input: &struct {
			Hint        string          `json:"hint"`
			Attachments json.RawMessage `json:"attachments,omitempty"`
		}{Hint: "[off|message]", Attachments: raw},
	}
}

func TestDSHPlanWorkParsingAndAttachmentAdmission(t *testing.T) {
	descriptors := []dshCommandDescriptor{dshPlanDescriptor(true)}
	skills := []dshSkillDescriptor{{Name: "review-code", Description: "Review code"}}

	t.Run("accepts message, multiline, alias, and attachments", func(t *testing.T) {
		for _, tc := range []struct {
			line           string
			hasAttachments bool
			wantLine       string
			wantMessage    string
		}{
			{"/plan design the migration", false, "/plan design the migration", "design the migration"},
			{"/plan\nline 1\nline 2", false, "/plan\nline 1\nline 2", "line 1\nline 2"},
			{"/计划 设计迁移方案", false, "/plan 设计迁移方案", "设计迁移方案"},
			{"/plan", true, "/plan", ""},
			{"/plan   ", true, "/plan", ""},
			{"/plan check these files", true, "/plan check these files", "check these files"},
			{"/plan OFF", false, "/plan OFF", "OFF"}, // rc.3 checks rawInput.trim() === 'off' case-sensitively
		} {
			line, name, spec, cmd, err := dshPlanWorkLine(tc.line, tc.hasAttachments, descriptors, skills)
			if err != nil {
				t.Fatalf("%q (attachments=%v): unexpected error: %v", tc.line, tc.hasAttachments, err)
			}
			if line != tc.wantLine || name != "plan" || spec.definitionID != dshPlanDefinition || cmd.action != "work" || cmd.message != tc.wantMessage {
				t.Fatalf("%q: got line=%q name=%q cmd=%+v", tc.line, line, name, cmd)
			}
		}
	})

	t.Run("rejects controls, /plan off with attachments, and unsupported descriptors", func(t *testing.T) {
		if _, _, _, _, err := dshPlanWorkLine("/plan", false, descriptors, skills); !errors.Is(err, ErrDSHCommandRejected) || !strings.Contains(err.Error(), DSHPlanControlUseEndpoint) {
			t.Fatalf("plain /plan without attachments should route to control: %v", err)
		}
		if _, _, _, _, err := dshPlanWorkLine("/plan off", false, descriptors, skills); !errors.Is(err, ErrDSHCommandRejected) || !strings.Contains(err.Error(), DSHPlanControlUseEndpoint) {
			t.Fatalf("/plan off without attachments should route to control: %v", err)
		}
		if _, _, _, _, err := dshPlanWorkLine("/plan off", true, descriptors, skills); !errors.Is(err, ErrDSHCommandRejected) || !strings.Contains(err.Error(), DSHPlanOffNoAttachments) {
			t.Fatalf("/plan off with attachments must fail with native message: %v", err)
		}
		noAttach := []dshCommandDescriptor{dshPlanDescriptor(false)}
		if _, _, _, _, err := dshPlanWorkLine("/plan check image", true, noAttach, skills); !errors.Is(err, ErrDSHCommandRejected) || !strings.Contains(err.Error(), DSHPlanAttachmentsUnsupported) {
			t.Fatalf("descriptor without input.attachments=true must reject attachments: %v", err)
		}
		if _, _, _, _, err := dshPlanWorkLine("/plan check", false, descriptors, []dshSkillDescriptor{{Name: "plan"}}); !errors.Is(err, ErrDSHCommandRejected) {
			t.Fatalf("ambiguous skill/plan name should fail: %v", err)
		}
		for _, badOff := range []string{"/plan 　off", "/plan \voff", "/plan \foff", "/plan\noff", "/plan\r\noff"} {
			if _, _, _, _, err := dshPlanWorkLine(badOff, false, descriptors, skills); !errors.Is(err, ErrDSHCommandRejected) || strings.Contains(err.Error(), DSHPlanControlUseEndpoint) {
				t.Fatalf("%q should be rejected for non-horizontal whitespace rather than routed to control: %v", badOff, err)
			}
		}
	})

	t.Run("ValidateSkill allows plan work and rejects attachments for other commands/skills", func(t *testing.T) {
		f, r := newDSHCommandsFixture(t)
		f.descriptors = []dshCommandDescriptor{dshPlanDescriptor(true), {DefinitionID: dshGoalDefinition, Name: "goal", Description: "Goal"}}
		q := dshMetadataRequest(f.f)
		if err := r.ValidateSkill(t.Context(), q, "/plan inspect", true); err != nil {
			t.Fatalf("ValidateSkill should allow /plan with attachments on cold cache: %v", err)
		}
		if err := r.ValidateSkill(t.Context(), q, "/计划 规划方案", true); err != nil {
			t.Fatalf("ValidateSkill should allow /计划 alias: %v", err)
		}
		if err := r.ValidateSkill(t.Context(), q, "/plan off", true); !errors.Is(err, ErrDSHCommandRejected) || !strings.Contains(err.Error(), DSHPlanOffNoAttachments) {
			t.Fatalf("ValidateSkill should reject /plan off with attachments: %v", err)
		}
		if err := r.ValidateSkill(t.Context(), q, "/review-code", true); !errors.Is(err, ErrDSHCommandRejected) || !strings.Contains(err.Error(), DSHPlanAttachmentsUnsupported) {
			t.Fatalf("ValidateSkill should reject skill with attachments: %v", err)
		}
		if err := r.ValidateSkill(t.Context(), q, "/goal ship it", true); !errors.Is(err, ErrDSHCommandRejected) || !strings.Contains(err.Error(), DSHPlanAttachmentsUnsupported) {
			t.Fatalf("ValidateSkill should reject /goal with attachments: %v", err)
		}
	})
}

func TestDSHPlanRunAttachmentEncodingSteerAndCleanup(t *testing.T) {
	t.Run("inline image base64 and file receipt preserve order, support mid-turn steer, and avoid duplicating root user part", func(t *testing.T) {
		f, _ := newDSHCommandsFixture(t)
		f.descriptors = []dshCommandDescriptor{dshPlanDescriptor(true)}
		var (
			mu            sync.Mutex
			uploadedNames []string
			submitted     []map[string]any
			steerReqID    string
		)
		turnStarted := make(chan struct{}, 1)
		steerConsumed := make(chan struct{}, 1)

		f.f.server.Close()
		f.f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			switch req.URL.Path {
			case "/api/session/uploadFileBinary":
				data, _ := io.ReadAll(req.Body)
				name := req.URL.Query().Get("name")
				if req.URL.Query().Get("mediaType") != "" {
					t.Errorf("command file upload should not send image mediaType: %s", req.URL.RawQuery)
				}
				mu.Lock()
				uploadedNames = append(uploadedNames, name)
				mu.Unlock()
				sum := sha256.Sum256(data)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok": true,
					"value": map[string]any{
						"receiptId": "rcpt-file-1",
						"file": map[string]any{
							"attachmentId": fmt.Sprintf("sha256:%x", sum),
							"name":         name,
							"bytes":        len(data),
						},
					},
				})
			case "/api/commands/execute":
				var env struct {
					RPCID   string `json:"rpcId"`
					Payload struct {
						Args struct {
							AgentID              string           `json:"agentId"`
							Line                 string           `json:"line"`
							SubmittedAttachments []map[string]any `json:"submittedAttachments"`
						} `json:"args"`
					} `json:"payload"`
				}
				_ = json.NewDecoder(req.Body).Decode(&env)
				mu.Lock()
				submitted = append([]map[string]any(nil), env.Payload.Args.SubmittedAttachments...)
				mu.Unlock()
				id := env.Payload.Args.AgentID
				cmdID := "cmd-plan-work-1"
				planMsgID := "plan-user-msg-1"
				f.f.mu.Lock()
				start := int64(len(f.f.records[id]))
				runJSON, _ := json.Marshal(map[string]any{"commandId": cmdID, "name": "plan", "args": " check image and notes", "source": map[string]any{"kind": "user"}})
				spliceInJSON, _ := json.Marshal(map[string]any{
					"target": "next-step", "start": 0, "removedCount": 0,
					"inserted": []map[string]any{{"id": planMsgID, "source": map[string]any{"kind": "user"}}},
				})
				doneJSON, _ := json.Marshal(map[string]any{"commandId": cmdID, "kind": "success"})
				claimJSON, _ := json.Marshal(map[string]any{"target": "next-step", "start": 0, "removedCount": 1, "inserted": []any{}})
				userJSON, _ := json.Marshal(map[string]any{
					"id": planMsgID, "role": "user",
					"content": []map[string]any{{"type": "text", "text": "check image and notes"}},
					"source":  map[string]any{"kind": "user"},
				})
				events := []dshRecord{
					dshTestRecord(start, "command/run", string(runJSON)),
					dshTestRecord(start+1, "plan/mode", `{"active":true}`),
					dshTestRecord(start+2, "agent/inbox/spliced", string(spliceInJSON)),
					dshTestRecord(start+3, "command/done", string(doneJSON)),
					dshTestRecord(start+4, "turn/start", `{"turn":1}`),
					dshTestRecord(start+5, "agent/inbox/spliced", string(claimJSON)),
					dshTestRecord(start+6, "user/message", string(userJSON)),
				}
				f.f.pending[id] = true
				f.f.mu.Unlock()
				f.f.publish(id, events)
				select {
				case turnStarted <- struct{}{}:
				default:
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{
					"ok":    true,
					"value": map[string]any{"commandId": cmdID, "result": dshNativeCommandResult{Kind: "success"}},
				}})
			case "/api/session/prompt":
				var env struct {
					RPCID   string `json:"rpcId"`
					Payload struct {
						Args struct {
							Request struct {
								SessionID string `json:"sessionId"`
								RequestID string `json:"requestId"`
								Mode      string `json:"mode"`
							} `json:"request"`
						} `json:"args"`
					} `json:"payload"`
				}
				_ = json.NewDecoder(req.Body).Decode(&env)
				id := env.Payload.Args.Request.SessionID
				mu.Lock()
				steerReqID = env.Payload.Args.Request.RequestID
				mu.Unlock()
				f.f.mu.Lock()
				start := int64(len(f.f.records[id]))
				steerIn, _ := json.Marshal(map[string]any{
					"target": "next-step", "start": 0, "removedCount": 0,
					"inserted": []map[string]any{{"id": "steer-msg-1", "source": map[string]any{"kind": "user", "rpcId": env.Payload.Args.Request.RequestID}}},
				})
				steerClaim, _ := json.Marshal(map[string]any{"target": "next-step", "start": 0, "removedCount": 1, "inserted": []any{}})
				steerUser, _ := json.Marshal(map[string]any{
					"id": "steer-msg-1", "role": "user",
					"content": []map[string]any{{"type": "text", "text": "include rollback plan"}},
					"source":  map[string]any{"kind": "user", "rpcId": env.Payload.Args.Request.RequestID},
				})
				asst := dshTestRecord(start+3, "assistant/message", `{"turn":1,"step":0,"message":{"id":"asst-plan-1","role":"assistant","source":{"kind":"model","model":"deepseek"},"content":[{"type":"text","text":"Plan ready with rollback."}]},"stream":[]}`)
				turnEnd := dshTestRecord(start+4, "turn/end", `{"turn":1,"reason":{"kind":"completed"}}`)
				events := []dshRecord{
					dshTestRecord(start, "agent/inbox/spliced", string(steerIn)),
					dshTestRecord(start+1, "agent/inbox/spliced", string(steerClaim)),
					dshTestRecord(start+2, "user/message", string(steerUser)),
					asst, turnEnd,
				}
				f.f.pending[id] = false
				f.f.mu.Unlock()
				f.f.publish(id, events)
				select {
				case steerConsumed <- struct{}{}:
				default:
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": true, "value": map[string]any{"accepted": true}}})
			default:
				f.serve(w, req)
			}
		}))

		r := f.f.runner(t)
		dir := t.TempDir()
		pngBytes := dshPlanTestPNG(t)
		imgPath := filepath.Join(dir, "diagram.png")
		txtBytes := []byte("migration checklist")
		txtPath := filepath.Join(dir, "notes.txt")
		if err := os.WriteFile(imgPath, pngBytes, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(txtPath, txtBytes, 0600); err != nil {
			t.Fatal(err)
		}
		q := dshMetadataRequest(f.f)
		q.TurnID = "turn-plan-1"
		q.Prompt = "/plan check image and notes"
		imgAtt := chatmodel.AgentAttachment{Attachment: chatmodel.Attachment{Name: "diagram.png", MediaType: "image/png", Size: len(pngBytes)}, Path: imgPath}
		txtAtt := chatmodel.AgentAttachment{Attachment: chatmodel.Attachment{Name: "notes.txt", MediaType: "text/plain", Size: len(txtBytes)}, Path: txtPath}
		q.Files = []chatmodel.AgentAttachment{imgAtt, txtAtt}
		q.Attachments = []chatmodel.AgentAttachment{imgAtt}

		done := make(chan struct{})
		var (
			res AgentResult
			err error
		)
		go func() {
			defer close(done)
			res, err = r.Run(t.Context(), q, nil)
		}()
		select {
		case <-turnStarted:
		case <-done:
			t.Fatalf("plan run exited early before starting turn: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("plan turn did not start")
		}
		// Wait briefly for Run to set run.closed=false after commands/execute returns.
		deadline := time.Now().Add(3 * time.Second)
		for {
			steerErr := r.Steer(t.Context(), SteerRequest{ChatID: q.ChatID, TurnID: q.TurnID, Prompt: "include rollback plan"})
			if errors.Is(steerErr, ErrSteerPending) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("mid-turn steer during /plan failed: %v", steerErr)
			}
			time.Sleep(15 * time.Millisecond)
		}
		select {
		case <-steerConsumed:
		case <-time.After(5 * time.Second):
			t.Fatal("steer was not consumed")
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("plan run did not complete")
		}
		if err != nil {
			t.Fatalf("plan run failed: %v", err)
		}
		if res.TurnID == "" || res.Steered != 1 || !strings.Contains(res.Text, "Plan ready with rollback.") {
			t.Fatalf("unexpected plan run result: %+v", res)
		}
		if res.DSHHistoryState == nil || res.DSHHistoryState.Cursor <= 0 {
			t.Fatalf("expected updated DSHHistoryState in result: %+v", res.DSHHistoryState)
		}
		mu.Lock()
		gotUploads := append([]string(nil), uploadedNames...)
		gotSubmitted := append([]map[string]any(nil), submitted...)
		gotSteerReq := steerReqID
		mu.Unlock()
		if len(gotUploads) != 1 || gotUploads[0] != "notes.txt" {
			t.Fatalf("only non-image file should upload binary: %v", gotUploads)
		}
		if len(gotSubmitted) != 2 || gotSubmitted[0]["type"] != "image" || gotSubmitted[0]["data"] != base64.StdEncoding.EncodeToString(pngBytes) || gotSubmitted[0]["name"] != "diagram.png" ||
			gotSubmitted[1]["type"] != "file" || gotSubmitted[1]["receiptId"] != "rcpt-file-1" {
			t.Fatalf("submittedAttachments order/format mismatch: %#v", gotSubmitted)
		}
		// Ensure root plan user message is NOT duplicated in output parts, while steered user part IS kept.
		userParts := 0
		for _, part := range res.Parts {
			if part.Role == "user" {
				userParts++
				if part.ClientMessageID != gotSteerReq {
					t.Fatalf("unexpected root user part leaked into outputParts: %+v", part)
				}
			}
		}
		if userParts != 1 {
			t.Fatalf("expected exactly 1 steered user part in outputParts, got %d (%+v)", userParts, res.Parts)
		}
	})

	t.Run("unconfirmed execute failure recovers plan root item and sets cleanup_unverified", func(t *testing.T) {
		f, _ := newDSHCommandsFixture(t)
		f.descriptors = []dshCommandDescriptor{dshPlanDescriptor(true)}
		var removedItems []string
		f.f.server.Close()
		f.f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			switch req.URL.Path {
			case "/api/commands/execute":
				id := "source-session"
				f.f.mu.Lock()
				start := int64(len(f.f.records[id]))
				runJSON, _ := json.Marshal(map[string]any{"commandId": "cmd-drop", "name": "plan", "args": " ship plan", "source": map[string]any{"kind": "user"}})
				spliceJSON, _ := json.Marshal(map[string]any{
					"target": "next-step", "start": 0, "removedCount": 0,
					"inserted": []map[string]any{{"id": "plan-drop-msg-1", "source": map[string]any{"kind": "user"}}},
				})
				f.f.records[id] = append(f.f.records[id],
					dshTestRecord(start, "command/run", string(runJSON)),
					dshTestRecord(start+1, "plan/mode", `{"active":true}`),
					dshTestRecord(start+2, "agent/inbox/spliced", string(spliceJSON)),
				)
				queueJSON, _ := json.Marshal([]map[string]any{{"id": "plan-drop-msg-1", "rpcId": "", "placement": "next-step", "content": []any{}}})
				f.queueOverride = queueJSON
				f.f.mu.Unlock()
				http.Error(w, "connection reset after enqueue", http.StatusInternalServerError)
			case "/api/session/cancel":
				var env struct{ RPCID string `json:"rpcId"` }
				_ = json.NewDecoder(req.Body).Decode(&env)
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": true}})
			case "/api/session/updateQueue":
				var env struct {
					RPCID   string `json:"rpcId"`
					Payload struct {
						Args struct {
							Request struct {
								ItemID string `json:"itemId"`
							} `json:"request"`
						} `json:"args"`
					} `json:"payload"`
				}
				_ = json.NewDecoder(req.Body).Decode(&env)
				f.f.mu.Lock()
				removedItems = append(removedItems, env.Payload.Args.Request.ItemID)
				f.queueOverride = json.RawMessage(`[]`)
				f.f.mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": true, "value": map[string]any{"accepted": true}}})
			default:
				f.serve(w, req)
			}
		}))
		r := f.f.runner(t)
		q := dshMetadataRequest(f.f)
		q.Prompt = "/plan ship plan"
		if _, err := r.Run(t.Context(), q, nil); err == nil {
			t.Fatal("expected dropped execute error")
		}
		f.f.mu.Lock()
		gotRemoved := append([]string(nil), removedItems...)
		f.f.mu.Unlock()
		if len(gotRemoved) != 1 || gotRemoved[0] != "plan-drop-msg-1" {
			t.Fatalf("cancelRunSession did not recover and remove plan root item: %v", gotRemoved)
		}
		if snap := r.Snapshot(q.ChatID); snap == nil || snap.Cleanup != "cleanup_unverified" {
			t.Fatalf("expected cleanup_unverified after unknown write: %+v", snap)
		}
	})

	t.Run("business error with zero side effects stays ready without cleanup_unverified", func(t *testing.T) {
		f, _ := newDSHCommandsFixture(t)
		f.descriptors = []dshCommandDescriptor{dshPlanDescriptor(true)}
		f.f.server.Close()
		f.f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path != "/api/commands/execute" {
				f.serve(w, req)
				return
			}
			var env struct {
				RPCID   string `json:"rpcId"`
				Payload struct {
					Args struct {
						AgentID string `json:"agentId"`
					} `json:"args"`
				} `json:"payload"`
			}
			_ = json.NewDecoder(req.Body).Decode(&env)
			id := env.Payload.Args.AgentID
			cmdID := "cmd-plan-err"
			errText := "Attachments cannot accompany /plan off."
			f.f.mu.Lock()
			start := int64(len(f.f.records[id]))
			runJSON, _ := json.Marshal(map[string]any{"commandId": cmdID, "name": "plan", "args": " bad", "source": map[string]any{"kind": "user"}})
			doneJSON, _ := json.Marshal(map[string]any{"commandId": cmdID, "kind": "error", "text": errText})
			f.f.records[id] = append(f.f.records[id],
				dshTestRecord(start, "command/run", string(runJSON)),
				dshTestRecord(start+1, "command/done", string(doneJSON)),
			)
			f.f.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{
				"ok":    true,
				"value": map[string]any{"commandId": cmdID, "result": dshNativeCommandResult{Kind: "error", Text: &errText}},
			}})
		}))
		r := f.f.runner(t)
		q := dshMetadataRequest(f.f)
		q.Prompt = "/plan bad"
		if _, err := r.Run(t.Context(), q, nil); err == nil || !strings.Contains(err.Error(), "Attachments cannot accompany /plan off.") {
			t.Fatalf("expected sanitized plan command error: %v", err)
		}
		if snap := r.Snapshot(q.ChatID); snap == nil || snap.Cleanup != "" || snap.Status != "ready" {
			t.Fatalf("clean business error should remain ready: %+v", snap)
		}
	})

	t.Run("dshConfirmPlanWork validates plan/mode active field", func(t *testing.T) {
		splice := dshTestRecord(2, "agent/inbox/spliced", `{"target":"next-step","start":0,"removedCount":0,"inserted":[{"id":"plan-msg-1","source":{"kind":"user"}}]}`)
		okRes := dshNativeCommandResult{Kind: "success"}
		if id, err := dshConfirmPlanWork([]dshRecord{dshTestRecord(1, "plan/mode", `{"active":true}`), splice}, 0, 3, okRes); err != nil || id != "plan-msg-1" {
			t.Fatalf("expected valid active=true plan/mode to confirm, got id=%q err=%v", id, err)
		}
		if id, err := dshConfirmPlanWork([]dshRecord{splice}, 0, 3, okRes); err != nil || id != "plan-msg-1" {
			t.Fatalf("already-active plan mode without new plan/mode event should confirm, got id=%q err=%v", id, err)
		}
		for _, bad := range []string{`{"active":false}`, `{"enabled":true}`, `{}`, `{broken`} {
			if _, err := dshConfirmPlanWork([]dshRecord{dshTestRecord(1, "plan/mode", bad), splice}, 0, 3, okRes); err == nil {
				t.Fatalf("expected invalid plan/mode payload %s to fail", bad)
			}
		}
	})

	t.Run("large inline image attachments exceeding 16 MiB base64 succeed and local request errors do not poison cleanup", func(t *testing.T) {
		f, _ := newDSHCommandsFixture(t)
		f.descriptors = []dshCommandDescriptor{dshPlanDescriptor(true)}
		var seenBodyBytes atomic.Int64
		f.f.server.Close()
		f.f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path != "/api/commands/execute" {
				f.serve(w, req)
				return
			}
			raw, _ := io.ReadAll(req.Body)
			seenBodyBytes.Store(int64(len(raw)))
			var env struct {
				RPCID   string `json:"rpcId"`
				Payload struct {
					Args struct {
						AgentID string `json:"agentId"`
					} `json:"args"`
				} `json:"payload"`
			}
			_ = json.Unmarshal(raw, &env)
			id := env.Payload.Args.AgentID
			cmdID := "cmd-big-img"
			planMsgID := "plan-big-msg"
			f.f.mu.Lock()
			start := int64(len(f.f.records[id]))
			runJSON, _ := json.Marshal(map[string]any{"commandId": cmdID, "name": "plan", "args": " check big images", "source": map[string]any{"kind": "user"}})
			spliceInJSON, _ := json.Marshal(map[string]any{"target": "next-step", "start": 0, "removedCount": 0, "inserted": []map[string]any{{"id": planMsgID, "source": map[string]any{"kind": "user"}}}})
			doneJSON, _ := json.Marshal(map[string]any{"commandId": cmdID, "kind": "success"})
			claimJSON, _ := json.Marshal(map[string]any{"target": "next-step", "start": 0, "removedCount": 1, "inserted": []any{}})
			userJSON, _ := json.Marshal(map[string]any{"id": planMsgID, "role": "user", "content": []map[string]any{{"type": "text", "text": "check big images"}}, "source": map[string]any{"kind": "user"}})
			asst := dshTestRecord(start+7, "assistant/message", `{"turn":1,"step":0,"message":{"id":"asst-big-1","role":"assistant","source":{"kind":"model","model":"deepseek"},"content":[{"type":"text","text":"Big images analyzed."}]},"stream":[]}`)
			turnEnd := dshTestRecord(start+8, "turn/end", `{"turn":1,"reason":{"kind":"completed"}}`)
			events := []dshRecord{
				dshTestRecord(start, "command/run", string(runJSON)),
				dshTestRecord(start+1, "plan/mode", `{"active":true}`),
				dshTestRecord(start+2, "agent/inbox/spliced", string(spliceInJSON)),
				dshTestRecord(start+3, "command/done", string(doneJSON)),
				dshTestRecord(start+4, "turn/start", `{"turn":1}`),
				dshTestRecord(start+5, "agent/inbox/spliced", string(claimJSON)),
				dshTestRecord(start+6, "user/message", string(userJSON)),
				asst, turnEnd,
			}
			f.f.pending[id] = false
			f.f.mu.Unlock()
			f.f.publish(id, events)
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{
				"ok":    true,
				"value": map[string]any{"commandId": cmdID, "result": dshNativeCommandResult{Kind: "success"}},
			}})
		}))

		// Build 4 uncompressed ~3.68 MiB PNGs (~14.7 MiB raw, ~19.6 MiB base64 > 16 MiB dshMaxMessage).
		img := image.NewNRGBA(image.Rect(0, 0, 960, 960))
		var buf bytes.Buffer
		if err := (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		pngBytes := buf.Bytes()
		dir := t.TempDir()
		var files []chatmodel.AgentAttachment
		for i := range 4 {
			name := fmt.Sprintf("shot-%d.png", i)
			p := filepath.Join(dir, name)
			if err := os.WriteFile(p, pngBytes, 0600); err != nil {
				t.Fatal(err)
			}
			files = append(files, chatmodel.AgentAttachment{Attachment: chatmodel.Attachment{Name: name, MediaType: "image/png", Size: len(pngBytes)}, Path: p})
		}
		r := f.f.runner(t)
		q := dshMetadataRequest(f.f)
		q.TurnID = "turn-big-plan"
		q.Prompt = "/plan check big images"
		q.Files = files
		q.Attachments = files
		res, err := r.Run(t.Context(), q, nil)
		if err != nil {
			t.Fatalf("large /plan images failed: %v", err)
		}
		if seenBodyBytes.Load() <= dshMaxMessage {
			t.Fatalf("expected commands/execute body > %d bytes, got %d", dshMaxMessage, seenBodyBytes.Load())
		}
		if !strings.Contains(res.Text, "Big images analyzed.") {
			t.Fatalf("unexpected result: %+v", res)
		}

		// Verify local request size error returns dshLocalRequestError without transmitting bytes.
		h, unref, err := r.acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer unref()
		oversized := strings.Repeat("a", dshMaxCommandRequest+1024)
		localErr := h.client.call(t.Context(), "commands/execute", map[string]any{"agentId": "source-session", "line": oversized}, nil)
		var localReq dshLocalRequestError
		if !errors.As(localErr, &localReq) || !strings.Contains(localErr.Error(), "DSH request is too large") {
			t.Fatalf("expected dshLocalRequestError for oversized commands/execute, got %v", localErr)
		}
	})

	t.Run("unconfirmed execute that was already consumed recovers planRootID and preserves partial reply", func(t *testing.T) {
		f, _ := newDSHCommandsFixture(t)
		f.descriptors = []dshCommandDescriptor{dshPlanDescriptor(true)}
		f.f.server.Close()
		f.f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			switch req.URL.Path {
			case "/api/commands/execute":
				id := "source-session"
				f.f.mu.Lock()
				start := int64(len(f.f.records[id]))
				runJSON, _ := json.Marshal(map[string]any{"commandId": "cmd-consumed", "name": "plan", "args": " partial plan", "source": map[string]any{"kind": "user"}})
				spliceInJSON, _ := json.Marshal(map[string]any{"target": "next-step", "start": 0, "removedCount": 0, "inserted": []map[string]any{{"id": "plan-consumed-msg", "source": map[string]any{"kind": "user"}}}})
				doneJSON, _ := json.Marshal(map[string]any{"commandId": "cmd-consumed", "kind": "success"})
				claimJSON, _ := json.Marshal(map[string]any{"target": "next-step", "start": 0, "removedCount": 1, "inserted": []any{}})
				userJSON, _ := json.Marshal(map[string]any{"id": "plan-consumed-msg", "role": "user", "content": []map[string]any{{"type": "text", "text": "partial plan"}}, "source": map[string]any{"kind": "user"}})
				asst := dshTestRecord(start+7, "assistant/message", `{"turn":1,"step":0,"message":{"id":"asst-partial-1","role":"assistant","source":{"kind":"model","model":"deepseek"},"content":[{"type":"text","text":"Partial plan output."}]},"stream":[]}`)
				turnEnd := dshTestRecord(start+8, "turn/end", `{"turn":1,"reason":{"kind":"aborted"}}`)
				f.f.records[id] = append(f.f.records[id],
					dshTestRecord(start, "command/run", string(runJSON)),
					dshTestRecord(start+1, "plan/mode", `{"active":true}`),
					dshTestRecord(start+2, "agent/inbox/spliced", string(spliceInJSON)),
					dshTestRecord(start+3, "command/done", string(doneJSON)),
					dshTestRecord(start+4, "turn/start", `{"turn":1}`),
					dshTestRecord(start+5, "agent/inbox/spliced", string(claimJSON)),
					dshTestRecord(start+6, "user/message", string(userJSON)),
					asst, turnEnd,
				)
				f.queueOverride = json.RawMessage(`[]`)
				f.f.pending[id] = false
				f.f.mu.Unlock()
				http.Error(w, "connection dropped after consumption", http.StatusInternalServerError)
			case "/api/session/cancel":
				var env struct{ RPCID string `json:"rpcId"` }
				_ = json.NewDecoder(req.Body).Decode(&env)
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": true}})
			default:
				f.serve(w, req)
			}
		}))
		r := f.f.runner(t)
		q := dshMetadataRequest(f.f)
		q.TurnID = "turn-plan-consumed"
		q.Prompt = "/plan partial plan"
		res, err := r.Run(t.Context(), q, nil)
		if err == nil {
			t.Fatal("expected dropped execute error")
		}
		if !strings.Contains(res.Text, "Partial plan output.") {
			t.Fatalf("expected partial assistant reply to be preserved after planRootID recovery, got %+v", res)
		}
		if res.DSHHistoryState == nil || res.DSHHistoryState.Cursor <= 0 {
			t.Fatalf("expected updated DSHHistoryState to be preserved, got %+v", res.DSHHistoryState)
		}
	})

	t.Run("cancelRunSession retries planRootID recovery when durable log is not flushed on first poll", func(t *testing.T) {
		f, _ := newDSHCommandsFixture(t)
		f.descriptors = []dshCommandDescriptor{dshPlanDescriptor(true)}
		var (
			stateCount   atomic.Int32
			removedItems []string
			flushed      atomic.Bool
		)
		f.f.server.Close()
		f.f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			switch req.URL.Path {
			case "/api/commands/execute":
				queueJSON, _ := json.Marshal([]map[string]any{{"id": "plan-delayed-msg", "rpcId": "", "placement": "next-step", "content": []any{}}})
				f.f.mu.Lock()
				f.queueOverride = queueJSON
				f.f.mu.Unlock()
				http.Error(w, "dropped before flush", http.StatusInternalServerError)
			case "/api/session/cancel":
				var env struct{ RPCID string `json:"rpcId"` }
				_ = json.NewDecoder(req.Body).Decode(&env)
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": true}})
			case "/api/session/state":
				if stateCount.Add(1) >= 3 && flushed.CompareAndSwap(false, true) {
					id := "source-session"
					f.f.mu.Lock()
					start := int64(len(f.f.records[id]))
					runJSON, _ := json.Marshal(map[string]any{"commandId": "cmd-delayed", "name": "plan", "args": " delayed flush", "source": map[string]any{"kind": "user"}})
					spliceJSON, _ := json.Marshal(map[string]any{"target": "next-step", "start": 0, "removedCount": 0, "inserted": []map[string]any{{"id": "plan-delayed-msg", "source": map[string]any{"kind": "user"}}}})
					f.f.records[id] = append(f.f.records[id],
						dshTestRecord(start, "command/run", string(runJSON)),
						dshTestRecord(start+1, "plan/mode", `{"active":true}`),
						dshTestRecord(start+2, "agent/inbox/spliced", string(spliceJSON)),
					)
					f.f.mu.Unlock()
				}
				f.serve(w, req)
			case "/api/session/updateQueue":
				var env struct {
					RPCID   string `json:"rpcId"`
					Payload struct {
						Args struct {
							Request struct {
								ItemID string `json:"itemId"`
							} `json:"request"`
						} `json:"args"`
					} `json:"payload"`
				}
				_ = json.NewDecoder(req.Body).Decode(&env)
				f.f.mu.Lock()
				removedItems = append(removedItems, env.Payload.Args.Request.ItemID)
				f.queueOverride = json.RawMessage(`[]`)
				f.f.mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": true, "value": map[string]any{"accepted": true}}})
			default:
				f.serve(w, req)
			}
		}))
		r := f.f.runner(t)
		q := dshMetadataRequest(f.f)
		q.Prompt = "/plan delayed flush"
		_, err := r.Run(t.Context(), q, nil)
		if err == nil {
			t.Fatal("expected dropped execute error")
		}
		if strings.Contains(err.Error(), "unowned input") {
			t.Fatalf("cancelRunSession should have retried instead of aborting on first poll: %v", err)
		}
		f.f.mu.Lock()
		gotRemoved := append([]string(nil), removedItems...)
		f.f.mu.Unlock()
		if len(gotRemoved) != 1 || gotRemoved[0] != "plan-delayed-msg" {
			t.Fatalf("expected delayed plan root item to be removed after retry, got %v", gotRemoved)
		}
	})

	t.Run("fast assistant-stream burst exceeding 128 frames during commands/execute does not break shared mux", func(t *testing.T) {
		f, _ := newDSHCommandsFixture(t)
		f.descriptors = []dshCommandDescriptor{dshPlanDescriptor(true)}
		f.f.server.Close()
		f.f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path != "/api/commands/execute" {
				f.serve(w, req)
				return
			}
			var env struct {
				RPCID   string `json:"rpcId"`
				Payload struct {
					Args struct {
						AgentID string `json:"agentId"`
					} `json:"args"`
				} `json:"payload"`
			}
			_ = json.NewDecoder(req.Body).Decode(&env)
			id := env.Payload.Args.AgentID
			cmdID := "cmd-fast-stream"
			planMsgID := "plan-fast-msg"
			f.f.mu.Lock()
			start := int64(len(f.f.records[id]))
			var target dshFixtureStream
			for _, s := range f.f.streams {
				if s.session == id {
					target = s
					break
				}
			}
			runJSON, _ := json.Marshal(map[string]any{"commandId": cmdID, "name": "plan", "args": " fast burst", "source": map[string]any{"kind": "user"}})
			spliceInJSON, _ := json.Marshal(map[string]any{"target": "next-step", "start": 0, "removedCount": 0, "inserted": []map[string]any{{"id": planMsgID, "source": map[string]any{"kind": "user"}}}})
			doneJSON, _ := json.Marshal(map[string]any{"commandId": cmdID, "kind": "success"})
			claimJSON, _ := json.Marshal(map[string]any{"target": "next-step", "start": 0, "removedCount": 1, "inserted": []any{}})
			userJSON, _ := json.Marshal(map[string]any{"id": planMsgID, "role": "user", "content": []map[string]any{{"type": "text", "text": "fast burst"}}, "source": map[string]any{"kind": "user"}})
			preEvents := []dshRecord{
				dshTestRecord(start, "command/run", string(runJSON)),
				dshTestRecord(start+1, "plan/mode", `{"active":true}`),
				dshTestRecord(start+2, "agent/inbox/spliced", string(spliceInJSON)),
				dshTestRecord(start+3, "command/done", string(doneJSON)),
				dshTestRecord(start+4, "turn/start", `{"turn":1}`),
				dshTestRecord(start+5, "agent/inbox/spliced", string(claimJSON)),
				dshTestRecord(start+6, "user/message", string(userJSON)),
			}
			f.f.mu.Unlock()
			f.f.publish(id, preEvents)

			// Push > 128 assistant-stream frames BEFORE commands/execute even replies.
			f.f.send(target, map[string]any{"type": "assistant-stream", "frame": map[string]any{"type": "start", "attemptId": "fast-1", "revision": 0, "index": 0}})
			for i := range 180 {
				chunk := fmt.Sprintf(`{"type":"text-delta","index":0,"text":"tok%d "}`, i)
				f.f.send(target, map[string]any{"type": "assistant-stream", "frame": map[string]any{"type": "chunk", "attemptId": "fast-1", "revision": i + 1, "index": i, "chunk": json.RawMessage(chunk)}})
			}
			f.f.send(target, map[string]any{"type": "assistant-stream", "frame": map[string]any{"type": "end", "attemptId": "fast-1", "revision": 181, "index": 180}})

			asst := dshTestRecord(start+7, "assistant/message", `{"turn":1,"step":0,"message":{"id":"asst-fast-1","role":"assistant","source":{"kind":"model","model":"deepseek"},"content":[{"type":"text","text":"Fast burst completed."}]},"stream":[]}`)
			turnEnd := dshTestRecord(start+8, "turn/end", `{"turn":1,"reason":{"kind":"completed"}}`)
			f.f.mu.Lock()
			f.f.pending[id] = false
			f.f.mu.Unlock()
			f.f.publish(id, []dshRecord{asst, turnEnd})

			_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{
				"ok":    true,
				"value": map[string]any{"commandId": cmdID, "result": dshNativeCommandResult{Kind: "success"}},
			}})
		}))
		r := f.f.runner(t)
		q := dshMetadataRequest(f.f)
		q.TurnID = "turn-fast-burst"
		q.Prompt = "/plan fast burst"
		res, err := r.Run(t.Context(), q, nil)
		if err != nil {
			t.Fatalf("fast assistant-stream burst during commands/execute should not fail: %v", err)
		}
		if !strings.Contains(res.Text, "Fast burst completed.") {
			t.Fatalf("unexpected fast burst result: %+v", res)
		}
		if r.host == nil || r.host.client.ctx.Err() != nil {
			t.Fatalf("shared mux connection should remain healthy after fast burst")
		}
	})
}

func TestDSHInstalledPlanWorkLifecycle(t *testing.T) {
	binary := os.Getenv("SPOOL_DSH_TEST_BIN")
	if binary == "" {
		t.Skip("set SPOOL_DSH_TEST_BIN for isolated installed plan work verification")
	}
	root := t.TempDir()
	for _, name := range []string{"home", "dsh", "xdg", "workspace"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for key, value := range map[string]string{"HOME": "home", "USERPROFILE": "home", "DSH_HOME": "dsh", "XDG_CONFIG_HOME": "xdg"} {
		t.Setenv(key, filepath.Join(root, value))
	}
	for _, key := range []string{"DEEPSEEK_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "DEEPSEEK_AUTH_TOKEN"} {
		t.Setenv(key, "")
	}

	var (
		mu             sync.Mutex
		seenBodies     []string
		holdForStop    atomic.Bool
		holdStarted    = make(chan struct{}, 2)
	)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		raw, err := io.ReadAll(req.Body)
		if err != nil || len(raw) == 0 {
			http.Error(w, "invalid model request", 400)
			return
		}
		var reqBody struct {
			Messages []json.RawMessage `json:"messages"`
		}
		lastMsg := string(raw)
		if json.Unmarshal(raw, &reqBody) == nil && len(reqBody.Messages) > 0 {
			lastMsg = string(reqBody.Messages[len(reqBody.Messages)-1])
		}
		mu.Lock()
		seenBodies = append(seenBodies, lastMsg)
		call := len(seenBodies)
		mu.Unlock()
		if holdForStop.Load() && strings.Contains(lastMsg, "long running task") {
			select {
			case holdStarted <- struct{}{}:
			default:
			}
			<-req.Context().Done()
			return
		}
		reply := fmt.Sprintf("Plan reply %d.", call)
		switch {
		case strings.Contains(lastMsg, "补充灰度步骤"):
			reply = "Plan alias reply."
		case strings.Contains(lastMsg, "draft the rollout plan"):
			if strings.Contains(lastMsg, "spec.txt") && strings.Contains(lastMsg, "image/png") {
				reply = "Plan with image and file reply."
			} else {
				reply = "Plan missing attachments."
			}
		case strings.Contains(lastMsg, "spec.txt"):
			reply = "Plan attachment-only reply."
		}
		writeAnthropicSSE(w, fmt.Sprintf("msg-plan-%d", call), []map[string]any{{"type": "text", "text": reply}}, "end_turn")
	}))
	defer provider.Close()
	t.Setenv("DEEPSEEK_BASE_URL", provider.URL)
	t.Setenv("DEEPSEEK_API_KEY", "fixture-only")

	r := NewDSHRunner()
	r.ConfigureDSH(binary, "")
	defer r.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	wsDir := filepath.Join(root, "workspace")
	q := AgentRequest{ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: wsDir}
	state, err := r.Prepare(ctx, q)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	q.NativeSessionID = state.NativeSessionID

	// 1. Live directory advertises /plan with policy="plan" and hint="[off|<message>]".
	commands, ready, err := r.Commands(ctx, q)
	if err != nil || !ready {
		t.Fatalf("commands: ready=%v err=%v", ready, err)
	}
	var planCmd *chatmodel.SlashCommand
	for i := range commands {
		if commands[i].Name == "plan" {
			planCmd = &commands[i]
			break
		}
	}
	if planCmd == nil || planCmd.ArgumentPolicy != dshArgPolicyPlan || planCmd.ArgumentHint != "[off|<message>]" {
		t.Fatalf("unexpected live /plan descriptor: %+v", planCmd)
	}

	// 2. /plan <message> with both image and file attachments executes a real plan-mode turn.
	pngBytes := dshPlanTestPNG(t)
	imgPath := filepath.Join(root, "spec.png")
	txtBytes := []byte("plan-file-sentinel-xyz")
	txtPath := filepath.Join(root, "spec.txt")
	if err := os.WriteFile(imgPath, pngBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(txtPath, txtBytes, 0600); err != nil {
		t.Fatal(err)
	}
	imgAtt := chatmodel.AgentAttachment{Attachment: chatmodel.Attachment{Name: "spec.png", MediaType: "image/png", Size: len(pngBytes)}, Path: imgPath}
	txtAtt := chatmodel.AgentAttachment{Attachment: chatmodel.Attachment{Name: "spec.txt", MediaType: "text/plain", Size: len(txtBytes)}, Path: txtPath}

	planReq := q
	planReq.TurnID = chatmodel.NewID()
	planReq.Prompt = "/plan draft the rollout plan"
	planReq.Files = []chatmodel.AgentAttachment{imgAtt, txtAtt}
	planReq.Attachments = []chatmodel.AgentAttachment{imgAtt}
	res, err := r.Run(ctx, planReq, nil)
	if err != nil {
		t.Fatalf("/plan with attachments failed: %v", err)
	}
	if res.TurnID == "" || !strings.Contains(res.Text, "Plan with image and file reply.") {
		t.Fatalf("unexpected /plan result: %+v", res)
	}
	if res.DSHHistoryState == nil || res.DSHHistoryState.Cursor <= 0 {
		t.Fatalf("expected updated DSHHistoryState after /plan <message>: %+v", res.DSHHistoryState)
	}
	lastPlanMode := func() (bool, bool) {
		t.Helper()
		h, unref, err := r.acquire(ctx)
		if err != nil {
			t.Fatalf("acquire: %v", err)
		}
		defer unref()
		records, err := dshReadRunRecords(ctx, h.client, q.NativeSessionID)
		if err != nil {
			t.Fatalf("read records: %v", err)
		}
		found, enabled := false, false
		for _, rec := range records {
			if rec.Event.Type == "plan/mode" {
				var data struct {
					Active bool `json:"active"`
				}
				if json.Unmarshal(rec.Event.Data, &data) == nil {
					found, enabled = true, data.Active
				}
			}
		}
		return found, enabled
	}
	if found, enabled := lastPlanMode(); !found || !enabled {
		t.Fatalf("expected durable plan/mode enabled=true after /plan <message>, got found=%v enabled=%v", found, enabled)
	}
	history, err := r.History(ctx, q.NativeSessionID)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	var imagePartID, filePartID string
	for _, part := range history.Parts {
		if part.Kind == "image" && part.NativeAttachment != nil {
			imagePartID = part.ID
		}
		if part.Kind == "file" && part.NativeAttachment != nil {
			filePartID = part.ID
		}
	}
	if imagePartID == "" || filePartID == "" {
		t.Fatalf("expected both image and file parts in native history, got %+v", history.Parts)
	}
	if _, gotFile, err := r.Attachment(ctx, q.NativeSessionID, filePartID, wsDir); err != nil || !bytes.Equal(gotFile, txtBytes) {
		t.Fatalf("readback of /plan file attachment failed: %v (%q)", err, string(gotFile))
	}
	if _, gotImg, err := r.Attachment(ctx, q.NativeSessionID, imagePartID, wsDir); err != nil || !bytes.Equal(gotImg, pngBytes) {
		t.Fatalf("readback of /plan image attachment failed: %v", err)
	}

	// 3. /plan with attachments only (no text) and /计划 alias both work.
	attOnly := q
	attOnly.TurnID = chatmodel.NewID()
	attOnly.Prompt = "/plan"
	attOnly.Files = []chatmodel.AgentAttachment{txtAtt}
	res2, err := r.Run(ctx, attOnly, nil)
	if err != nil || !strings.Contains(res2.Text, "Plan attachment-only reply.") {
		t.Fatalf("/plan attachment-only failed: %+v, %v", res2, err)
	}

	aliasReq := q
	aliasReq.TurnID = chatmodel.NewID()
	aliasReq.Prompt = "/计划 补充灰度步骤"
	res3, err := r.Run(ctx, aliasReq, nil)
	if err != nil || !strings.Contains(res3.Text, "Plan alias reply.") {
		t.Fatalf("/计划 alias failed: %+v, %v", res3, err)
	}

	// 4. /plan off with attachments is rejected before sending.
	badOff := q
	badOff.TurnID = chatmodel.NewID()
	badOff.Prompt = "/plan off"
	badOff.Files = []chatmodel.AgentAttachment{txtAtt}
	if _, err := r.Run(ctx, badOff, nil); !errors.Is(err, ErrDSHCommandRejected) || !strings.Contains(err.Error(), DSHPlanOffNoAttachments) {
		t.Fatalf("/plan off with attachment should be rejected: %v", err)
	}

	// 5. Stop cancels an active /plan <message> turn cleanly without cleanup_unverified.
	holdForStop.Store(true)
	stopReq := q
	stopReq.TurnID = chatmodel.NewID()
	stopReq.Prompt = "/plan long running task"
	stopDone := make(chan error, 1)
	go func() {
		_, runErr := r.Run(ctx, stopReq, nil)
		stopDone <- runErr
	}()
	select {
	case <-holdStarted:
	case <-time.After(15 * time.Second):
		t.Fatal("held /plan turn never called model")
	}
	if err := r.StopAndWait(ctx, q.ChatID); err != nil {
		t.Fatalf("StopAndWait failed: %v", err)
	}
	if err := <-stopDone; err == nil {
		t.Fatal("stopped /plan turn should return cancellation error")
	}
	if snap := r.Snapshot(q.ChatID); snap == nil || snap.Cleanup != "" || snap.Status != "ready" {
		t.Fatalf("stopped /plan turn left unclean state: %+v", snap)
	}

	// 6. Short control /plan off exits plan mode cleanly.
	if _, err := r.Command(ctx, q, "/plan off"); err != nil {
		t.Fatalf("/plan off control failed: %v", err)
	}
	if found, enabled := lastPlanMode(); !found || enabled {
		t.Fatalf("expected durable plan/mode enabled=false after /plan off, got found=%v enabled=%v", found, enabled)
	}
}
