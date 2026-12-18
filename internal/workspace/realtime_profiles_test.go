package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/coder/websocket"

	chatmodel "spool/internal/model"
)

func TestRealtimeProfileIDsIgnoreOrderDevicesAndVisibility(t *testing.T) {
	t.Parallel()
	want := realtimeProfileIDs([]PresenceUser{{ID: "a"}, {ID: "b"}})
	got := realtimeProfileIDs([]PresenceUser{{ID: "b", Devices: 2, State: "away"}, {ID: "a", State: "online"}, {ID: "a"}})
	if got != want || realtimeProfileIDs([]PresenceUser{{ID: "a"}}) == want {
		t.Fatal("成员集合未规范化，或成员变化未更新签名")
	}
}

func makeProfileQueryUnavailable(t *testing.T, a *App) {
	t.Helper()
	// 只破坏本测试私有数据库中的 profiles 依赖，认证与 presence 仍可正常读取。
	if _, err := a.store.db.Exec(`DROP TABLE turn_input_actors`); err != nil {
		t.Fatal(err)
	}
}

func realtimeProfilesMustClose(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		_, body, err := conn.Read(ctx)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("profiles 失效后未重新查询并关闭连接")
			}
			return
		}
		var message realtimeMessage
		if err := json.Unmarshal(body, &message); err != nil {
			t.Fatal(err)
		}
		if message.Type == "profiles" {
			t.Fatal("查询失败后仍发送了旧 profiles", string(message.Data))
		}
		if message.Type == "ping" {
			realtimeWrite(t, conn, realtimeInput{Type: "pong", Visible: true})
		}
	}
}

func TestRealtimeProfilesStablePresenceSkipsSQL(t *testing.T) {
	a, server, alice, _, cookie, csrf := realtimeFixture(t, func(a *App) { a.realtimePing = 20 * time.Millisecond })
	identity, err := a.store.authenticate(cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	// 在订阅之前完成首次 Local 来源初始化，避免把启动通知当作 heartbeat。
	if _, err := a.store.UserNavigation(alice.ID); err != nil {
		t.Fatal(err)
	}
	conn := realtimeConnect(t, server, cookie, csrf, true)
	realtimeReady(t, conn)
	makeProfileQueryUnavailable(t, a)
	for i := 0; i < 3; i++ {
		realtimeUntil(t, conn, func(message realtimeMessage) bool {
			if message.Type == "profiles" {
				t.Fatal("相同成员的 heartbeat 重复发送 profiles")
			}
			return message.Type == "ping"
		})
	}
	a.presence.Touch(identity, "extra-device", false)
	t.Cleanup(func() { a.presence.Disconnect(alice.ID, "extra-device") })
	realtimeUntil(t, conn, func(message realtimeMessage) bool {
		if message.Type == "profiles" {
			t.Fatal("设备或可见性变化重新查询了 profiles")
		}
		if message.Type != "presence" {
			return false
		}
		var people []PresenceUser
		if err := json.Unmarshal(message.Data, &people); err != nil {
			t.Fatal(err)
		}
		return len(people) == 1 && people[0].ID == alice.ID && people[0].Devices == 2
	})
	// 新连接不能借用另一连接的缓存，必须获取自己的授权快照。
	fresh := realtimeConnect(t, server, cookie, csrf, true)
	realtimeProfilesMustClose(t, fresh)
}

func TestRealtimeProfilesInvalidationRequeriesSQL(t *testing.T) {
	for _, change := range []string{"profiles", "navigation", "auth", "refresh", "join", "leave"} {
		t.Run(change, func(t *testing.T) {
			a, server, alice, _, cookie, csrf := realtimeFixture(t, func(a *App) { a.realtimePing = 20 * time.Millisecond })
			bob := testUser(t, a.store, "bob")
			bobCookie, _ := loginRequest(t, a, bob.Username)
			bobIdentity, err := a.store.authenticate(bobCookie.Value)
			if err != nil {
				t.Fatal(err)
			}
			if change == "leave" {
				a.presence.Touch(bobIdentity, "bob-device", true)
			}
			t.Cleanup(func() { a.presence.Disconnect(bob.ID, "bob-device") })
			if _, err := a.store.UserNavigation(alice.ID); err != nil {
				t.Fatal(err)
			}
			conn := realtimeConnect(t, server, cookie, csrf, true)
			realtimeReady(t, conn)
			makeProfileQueryUnavailable(t, a)
			switch change {
			case "profiles":
				a.store.changes.publish(changeProfiles)
			case "navigation":
				a.store.changes.publish(changeNavigation)
			case "auth":
				a.store.changes.publish(changeAuth)
			case "refresh":
				realtimeWrite(t, conn, realtimeInput{Type: "refresh", Visible: true})
			case "join":
				a.presence.Touch(bobIdentity, "bob-device", true)
			case "leave":
				a.presence.Disconnect(bob.ID, "bob-device")
			}
			realtimeProfilesMustClose(t, conn)
		})
	}
}

func TestRealtimeProfilesRefreshAfterOfflineAvatarAndAccessChanges(t *testing.T) {
	t.Parallel()
	a, server, alice, project, cookie, csrf := realtimeFixture(t)
	bob := testUser(t, a.store, "bob")
	project.Members = append(project.Members, bob.ID)
	project.SharedChats = true
	if _, err := a.store.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.CreateChat(bob.ID, project.ID, chatmodel.BackendCodex); err != nil {
		t.Fatal(err)
	}
	conn := realtimeConnect(t, server, cookie, csrf, true)
	read := func(match func(ProfileSnapshot) bool) ProfileSnapshot {
		t.Helper()
		var result ProfileSnapshot
		realtimeUntil(t, conn, func(message realtimeMessage) bool {
			if message.Type != "profiles" {
				return false
			}
			if err := json.Unmarshal(message.Data, &result); err != nil {
				t.Fatal(err)
			}
			return match(result)
		})
		return result
	}
	before := read(func(snapshot ProfileSnapshot) bool { return len(snapshot.People) == 2 })
	realtimeReady(t, conn)
	if err := a.store.SaveAvatar(bob.ID, Avatar{Style: "thumbs", Seed: "offline-update"}); err != nil {
		t.Fatal(err)
	}
	after := read(func(snapshot ProfileSnapshot) bool {
		for _, person := range snapshot.People {
			if person.ID == bob.ID && person.Avatar.Seed == "offline-update" {
				return true
			}
		}
		return false
	})
	if after.Revision <= before.Revision {
		t.Fatal("资料变化没有推进快照 revision")
	}
	project.SharedChats = false
	if _, err := a.store.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	read(func(snapshot ProfileSnapshot) bool {
		return len(snapshot.People) == 1 && snapshot.People[0].ID == alice.ID
	})
}
