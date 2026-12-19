package spoolnet

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestAgentProfilesHTTPAndSSEAdvertiseWithoutJSONChanges(t *testing.T) {
	client := nativeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Spool-Client-Capabilities") != "agent-profiles-v1, dsh-native-v1, dsh-compact-v1, dsh-goal-v1, dsh-goal-work-v1, dsh-plan-work-v1, dsh-library-v1" {
			t.Errorf("缺少公共 Agent 格式协商：%v", r.Header)
		}
		if r.URL.Path == "/api/chats/chat/events" {
			if r.URL.Query().Get("tool_details") != "lazy" {
				t.Error("缺少按需工具详情")
			}
			if r.URL.Query().Get("agent_profiles") != "1" || r.URL.Query().Get("dsh_native") != "1" || r.URL.Query().Get("dsh_compact") != "1" || r.URL.Query().Get("dsh_goal") != "1" || r.URL.Query().Get("dsh_goal_work") != "1" || r.URL.Query().Get("dsh_plan_work") != "1" || r.URL.Query().Get("dsh_library") != "1" {
				t.Error("SSE 缺少显式 Agent 格式协商")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "event: snapshot\ndata: {\"backend\":\"acp:antigravity\"}\n\n")
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if len(body) != 2 || body["backend"] != "codex" || body["project_id"] != "project" {
			t.Errorf("原生请求被加入新字段：%v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{}`)
	})
	if _, err := client.Request("POST", "/api/chats", `{"project_id":"project","backend":"codex"}`, "csrf", "en"); err != nil {
		t.Fatal(err)
	}
	events := make(eventRecorder, 4)
	stream, err := client.SubscribeChat("chat", "en", events)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stream.Close)
	select {
	case event := <-events:
		if event[0] != "snapshot" {
			t.Fatalf("SSE结果：%v", event)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SSE 未返回")
	}
}

func TestAgentProfilesWorkspaceAdvertisesWithoutExtendingStrictHello(t *testing.T) {
	checked := make(chan struct{}, 1)
	client := nativeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Spool-Client-Capabilities") != "agent-profiles-v1, dsh-native-v1, dsh-compact-v1, dsh-goal-v1, dsh-goal-work-v1, dsh-plan-work-v1, dsh-library-v1" {
			t.Error("WebSocket 缺少公共 Agent 格式协商")
		}
		if r.URL.Query().Get("agent_profiles") != "1" || r.URL.Query().Get("dsh_native") != "1" || r.URL.Query().Get("dsh_compact") != "1" || r.URL.Query().Get("dsh_goal") != "1" || r.URL.Query().Get("dsh_goal_work") != "1" || r.URL.Query().Get("dsh_plan_work") != "1" || r.URL.Query().Get("dsh_library") != "1" {
			t.Error("WebSocket 缺少显式 Agent 格式协商")
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Error(err)
			return
		}
		var hello map[string]any
		if err := json.Unmarshal(data, &hello); err != nil {
			t.Error(err)
		}
		if len(hello) != 3 || hello["type"] != "hello" || hello["csrf"] != "csrf" || hello["visible"] != true {
			t.Errorf("严格 hello 被改变：%s", data)
		}
		checked <- struct{}{}
	})
	stream, err := client.SubscribeWorkspace("csrf", "en", make(eventRecorder, 4))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stream.Close)
	select {
	case <-checked:
	case <-time.After(5 * time.Second):
		t.Fatal("WebSocket 未完成握手")
	}
}
