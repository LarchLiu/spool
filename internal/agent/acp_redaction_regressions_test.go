package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

func TestACPMessageRawTextUsesCrossBlockRedaction(t *testing.T) {
	log := &acpObservedLog{}
	p, _ := observedProcess(t, ACPChatHooks{OnEvent: log.emit})
	subagentUpdate(t, p, "root", `{"sessionUpdate":"session_message","messageId":"m","content":[{"type":"text","text":"before fixture-","_meta":{"label":"visible","number":9007199254740993}},{"type":"text","text":"secret after","annotations":{"audience":["user"]}}]}`)
	var message *acp.SessionMessageSnapshot
	for _, event := range log.snapshot() {
		if event.Message != nil {
			message = event.Message
			if event.Event.Part == nil || event.Event.Part.Text != "before [redacted] after" {
				t.Fatal("展示正文未正确脱敏", event.Event)
			}
		}
	}
	if message == nil || message.Content == nil || len(*message.Content) != 2 {
		t.Fatal("缺少结构化消息", message)
	}
	body, err := json.Marshal(message)
	if err != nil || strings.Contains(string(body), "fixture-") || strings.Contains(string(body), "secret") {
		t.Fatal("Raw 重新暴露了跨 block 凭据", string(body), err)
	}
	if !strings.Contains(string(body), `"number":9007199254740993`) || !strings.Contains(string(body), `"label":"visible"`) || !strings.Contains(string(body), `"audience":["user"]`) {
		t.Fatal("脱敏丢失了扩展字段或数字精度", string(body))
	}
	var roundTrip acp.SessionMessageSnapshot
	if err := json.Unmarshal(body, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if got := (*roundTrip.Content)[0].Text + (*roundTrip.Content)[1].Text; got != "before [redacted] after" {
		t.Fatal("结构化消息序列化恢复了原始正文", got)
	}
	snapshot, err := p.client.Registry.Snapshot("root")
	if err != nil || len(snapshot.Messages) != 1 || (*snapshot.Messages[0].Content)[0].Text != "before fixture-" {
		t.Fatal("宿主脱敏修改了 SDK 原始快照", snapshot, err)
	}
}

func TestACPNumericCredentialsAreRedactedBeforePublication(t *testing.T) {
	for _, number := range []string{"123456789", "-123456789", "1.23456789e+8"} {
		t.Run(number, func(t *testing.T) {
			p, turn, events := acpEventTurn(t, ACPProfile{Env: []string{"PROVIDER_PASSWORD=" + number}})
			raw := json.RawMessage(`{"password":` + number + `,"nested":[` + number + `],"precise":9007199254740993}`)
			title := "tool"
			call := acp.ToolCall{SessionUpdate: "tool_call", ToolCallID: "tool", Title: &title, RawInput: raw, RawOutput: raw}
			acpTestUpdate(t, turn, call)
			var approval chatmodel.ApprovalRequest
			turn.request.Approve = func(_ context.Context, value chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
				approval = value
				return chatmodel.ApprovalResponse{Decision: "once"}, nil
			}
			prepared := p.prepareRequest(t.Context(), acpPermissionMessage(t, call))
			_, rpcErr := prepared.Run()
			prepared.Done()
			if rpcErr != nil {
				t.Fatal(rpcErr)
			}
			check := func(body string) {
				t.Helper()
				if !json.Valid([]byte(body)) || strings.Contains(body, number) || !strings.Contains(body, `"password":"[redacted]"`) || !strings.Contains(body, `"precise":9007199254740993`) {
					t.Fatal("数字凭据未脱敏或普通数值精度丢失", body)
				}
			}
			check(approval.Detail)
			for _, event := range *events {
				if event.Part != nil {
					check(event.Part.Text)
				}
			}
			for _, part := range turn.snapshot().Parts {
				check(part.Text)
			}
			check(string(sanitizeACPJSON(raw, turn.protected)))
		})
	}
}

func TestACPRootMetadataKeepsCredentialStream(t *testing.T) {
	metadata := []struct {
		name string
		raw  string
	}{
		{"plan", `{"sessionUpdate":"plan","entries":[]}`},
		{"plan_update", `{"sessionUpdate":"plan_update","plan":{"type":"markdown","planId":"p","content":"updated"}}`},
		{"plan_removed", `{"sessionUpdate":"plan_removed","planId":"p"}`},
		{"usage_update", `{"sessionUpdate":"usage_update","used":1,"size":2}`},
		{"session_info_update", `{"sessionUpdate":"session_info_update","title":"updated"}`},
		{"config_option_update", `{"sessionUpdate":"config_option_update","configOptions":[]}`},
	}
	for _, update := range metadata {
		for _, kind := range []string{"agent_message_chunk", "agent_thought_chunk"} {
			t.Run(update.name+"/"+kind, func(t *testing.T) {
				p := stateProcess(t)
				if err := applyState(t, p, "root", `{"sessionUpdate":"plan_update","plan":{"type":"markdown","planId":"p","content":"initial"}}`); err != nil {
					t.Fatal(err)
				}
				var events []AgentEvent
				turn := newACPTurn(t.Context(), func() {}, AgentRequest{}, func(event AgentEvent) error { events = append(events, event); return nil }, p)
				p.active = turn
				for _, chunk := range []string{"before f", "ixture-secret after"} {
					body, err := json.Marshal(acpTextUpdate(chunk, kind, "m"))
					if err != nil {
						t.Fatal(err)
					}
					if err := applyState(t, p, "root", string(body)); err != nil {
						t.Fatal(err)
					}
					if chunk == "before f" {
						if err := applyState(t, p, "root", update.raw); err != nil {
							t.Fatal(err)
						}
					}
				}
				turn.finish()
				var live strings.Builder
				var partID string
				for _, event := range events {
					if event.Part != nil && (event.Part.Kind == "text" || event.Part.Kind == "thinking") {
						live.WriteString(event.Part.Text)
						if partID != "" && partID != event.Part.ID {
							t.Fatal("metadata 拆分了同一正文消息")
						}
						partID = event.Part.ID
					}
				}
				if live.String() != "before [redacted] after" || turn.snapshot().Parts[0].Text != live.String() {
					t.Fatal("metadata 清空了脱敏流", live.String(), turn.snapshot())
				}
			})
		}
	}
}

func TestACPDiagnosticRedactsTruncatedCredentialPrefixes(t *testing.T) {
	secret := "credential-" + strings.Repeat("a1b2c3", 84)
	profile := ACPProfile{Env: []string{"PROVIDER_API_KEY=" + secret}}
	for _, boundary := range []string{"error", "stderr", "error-before-stderr", "outer-clip"} {
		t.Run(boundary, func(t *testing.T) {
			var p *acpProcess
			cause := errors.New("prompt failed: " + secret[:len(secret)/2])
			switch boundary {
			case "stderr":
				cause = errors.New("prompt failed")
				p = &acpProcess{profile: profile}
				p.stderr.buffer.limit = maxStderrBytes
				_, _ = p.stderr.Write([]byte(strings.Repeat("x", maxStderrBytes-len(secret)/2) + secret))
			case "error-before-stderr":
				p = &acpProcess{profile: profile}
				p.stderr.buffer.limit = maxStderrBytes
				_, _ = p.stderr.Write([]byte("safe diagnostic"))
			case "outer-clip":
				cause = errors.New(strings.Repeat("x", maxStderrBytes-8) + secret)
			}
			got := sanitizeACPError(cause, profile, MCPServer{}, p)
			if !errors.Is(got, cause) || strings.Contains(got.Error(), secret[:16]) {
				t.Fatalf("诊断泄露了凭据前缀或丢失错误链：%q", chatmodel.Clip(got.Error(), 96))
			}
			if boundary != "outer-clip" && !strings.Contains(got.Error(), "[redacted]") {
				t.Fatalf("截断前缀未被遮蔽：%q", chatmodel.Clip(got.Error(), 96))
			}
			if p != nil {
				internal := p.internalError(cause)
				if !errors.Is(internal, cause) || internal.Error() != got.Error() {
					t.Fatal("内部查询与 Run 的诊断脱敏不一致")
				}
			}
		})
	}
}
