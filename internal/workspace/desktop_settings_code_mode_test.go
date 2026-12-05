package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestDesktopCodeModeSettings(t *testing.T) {
	service, initial := settingsService(t)
	a := service.app
	store := a.store
	owner := testUser(t, store, "desktop-owner")
	project := testProject(t, store, owner)
	chat, err := store.CreateChat(owner.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	token, id, err := store.login(owner.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveUIPreferences(owner.ID, UIPreferences{"light", "ja"}); err != nil {
		t.Fatal(err)
	}
	id.privateDesktopIngress = true
	grant := agentMCPGrant{identity: id, chat: chat.ID, ctx: t.Context()}
	var last DesktopCodeModeChange
	var approve func() bool
	var prompts, applied int
	service.ConfigureDesktopCodeMode("1.2.3-test", func(_ context.Context, hash string, change DesktopCodeModeChange) bool {
		if hash != id.TokenHash || change.RepairMeetingTranscription {
			t.Fatal("设置确认绑定到了错误的会话或操作")
		}
		prompts++
		last = change
		return approve != nil && approve()
	}, func() { applied++ })
	service.SetDesktopCodeModeSession(token)
	turn, err := store.beginTurnBy(chat.ID, "Change the local appearance", chatmodel.BackendCodex, "ask", nil, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.liveMu.Lock()
	a.live[chat.ID] = turn
	a.liveMu.Unlock()
	config, release, err := a.agentMCPGrant(t.Context(), id, chat.ID, turn.ID)
	if err != nil || config == nil {
		t.Fatalf("未接入 Code Mode: %v", err)
	}
	defer release()
	m := federationCodeModeFixture{remoteFixture: remoteFixture{a: a}, config: config}
	invoke := func(cap, args string) (json.RawMessage, string) {
		t.Helper()
		code := fmt.Sprintf(`return await api.call(%q, %s);`, cap, args)
		res := m.rpc(t.Context(), config.Token, "tools/call", map[string]any{"name": "execute", "arguments": map[string]string{"code": code}})
		var result federationCodeModeResponse
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &result) != nil || len(result.Error) != 0 || len(result.Result.Content) != 1 {
			t.Fatalf("错误的工具响应: %d %s", res.Code, res.Body.String())
		}
		if result.Result.IsError {
			return nil, result.Result.Content[0].Text
		}
		return result.Result.Structured.Result, ""
	}
	body, failure := invoke("settings.get", `{}`)
	var saved struct {
		DesktopCodeModeSettings
		Version string `json:"version"`
	}
	if failure != "" || json.Unmarshal(body, &saved) != nil || saved.Version != "1.2.3-test" || saved.Theme != "system" ||
		saved.Language != "system" || saved.IdleMinutes != initial.IdleMinutes || saved.HistoryCacheMiB != initial.HistoryCacheMiB || strings.Contains(string(body), "proxy") {
		t.Fatalf("读取本机设置: %s %s", body, failure)
	}
	public := grant
	public.identity.privateDesktopIngress = false
	if len(a.desktopSettingsCodeModeCapabilities(public)) != 0 {
		t.Fatal("同一登录的普通网络入口发现了本机设置")
	}
	_, other, err := store.login(owner.Username, "test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	other.privateDesktopIngress = true
	public.identity = other
	if len(a.desktopSettingsCodeModeCapabilities(public)) != 0 {
		t.Fatal("同一用户的其他登录发现了本机设置")
	}
	for _, args := range []string{`{}`, `{"theme":"blue"}`, `{"language":"fr"}`, `{"history_cache_mib":1025}`, `{"idle_minutes":0}`, `{"host":"0.0.0.0"}`} {
		if _, failure := invoke("settings.update", args); failure == "" || prompts != 0 {
			t.Fatalf("无效设置到达了确认: %s", args)
		}
	}
	if _, failure := invoke("settings.update", `{"theme":"light"}`); failure == "" || prompts != 1 || applied != 0 {
		t.Fatal("拒绝后仍修改了设置")
	}
	// 人工设置在弹窗期间发生变化，整批变更不得部分落盘。
	approve = func() bool {
		if err := store.SaveUIPreferences("", UIPreferences{"system", "ja"}); err != nil {
			t.Fatal(err)
		}
		return true
	}
	if _, failure := invoke("settings.update", `{"theme":"dark","idle_minutes":24}`); !strings.Contains(failure, "changed while") || applied != 0 {
		t.Fatalf("覆盖了弹窗期间的新设置: %s", failure)
	}
	pending := initial
	pending.Port = pending.Port%65535 + 1
	if err := service.SaveSettings(pending); err != nil {
		t.Fatal(err)
	}
	approve = func() bool { return true }
	body, failure = invoke("settings.update", `{"theme":"dark","language":"zh-CN","idle_minutes":24,"history_cache_mib":96}`)
	if failure != "" || !strings.Contains(string(body), `"changed":true`) || applied != 1 || last.Before.Language != "ja" || last.After.Theme != "dark" {
		t.Fatalf("批准后的设置未提交: %s %s (%+v)", body, failure, last)
	}
	if got, _ := store.UIPreferences(""); got != (UIPreferences{"dark", "zh-CN"}) {
		t.Fatalf("本机外观没有保存: %+v", got)
	}
	if got, _ := store.UIPreferences(owner.ID); got != (UIPreferences{"light", "ja"}) {
		t.Fatalf("改动了账号的 Web 偏好: %+v", got)
	}
	if got, _ := store.Settings(); got.Port != pending.Port || got.IdleMinutes != 24 || got.HistoryCacheMiB != 96 {
		t.Fatalf("设置未保存或覆盖了待应用网络配置: %+v", got)
	}
	if service.app != a || service.runner.IdleTimeout != 24*time.Minute || store.historyCache.maxBytes != 96<<20 || !service.Status().RestartRequired {
		t.Fatal("设置未立即应用，或意外重启了服务")
	}
	// Manual edits do not depend on the now-stale control-center snapshot.
	if err := service.UpdateSettings(func(s *Settings) error { s.AutoStart = false; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateDesktopUIPreferences(func(p *UIPreferences) error { p.Language = "en"; return nil }); err != nil {
		t.Fatal(err)
	}
	if got, err := store.UIPreferences(""); err != nil || got != (UIPreferences{"dark", "en"}) {
		t.Fatalf("manual language edit overwrote the committed Desktop theme: %+v, %v", got, err)
	}
	if got, err := store.UIPreferences(owner.ID); err != nil || got != (UIPreferences{"light", "ja"}) {
		t.Fatalf("manual language edit affected the Web account: %+v, %v", got, err)
	}
	if got, err := store.Settings(); err != nil || got.AutoStart || got.IdleMinutes != 24 || got.HistoryCacheMiB != 96 || got.Port != pending.Port {
		t.Fatalf("manual setting overwrote committed or pending values: %+v, %v", got, err)
	}
	if _, failure := invoke("settings.update", `{"theme":"dark"}`); failure != "" || applied != 1 || prompts != 3 {
		t.Fatal("未变化的设置重复确认或保存")
	}
	approve = func() bool {
		service.SetDesktopCodeModeSession("")
		service.SetDesktopCodeModeSession(token)
		return true
	}
	if _, failure := invoke("settings.update", `{"theme":"light"}`); failure == "" || applied != 1 {
		t.Fatal("切换本机登录后仍提交旧确认")
	}
	approve = func() bool { return true }
	a.applyDesktopSettings = func(ctx context.Context, app *App, identity authIdentity, change DesktopCodeModeChange, commit desktopCodeModeCommit) error {
		return service.applyDesktopCodeModeSettings(ctx, app, identity, change, func(write func() error) error {
			// The confirmation and SQL writes have already succeeded. Restrict
			// immediately before committing, not just while showing the prompt.
			a.restrictAgentMCPWrites(config, turn.ID)
			return commit(write)
		})
	}
	if _, failure := invoke("settings.update", `{"theme":"light","idle_minutes":8}`); !strings.Contains(failure, errDesktopCodeModeDenied.Error()) || applied != 1 || prompts != 5 {
		t.Fatalf("plan transition did not reject the pending settings commit: %s", failure)
	}
	if settings, err := readDesktopCodeModeSettings(store.db.QueryRowContext, t.Context()); err != nil || settings.Theme != "dark" || settings.IdleMinutes != 24 || service.runner.IdleTimeout != 24*time.Minute {
		t.Fatalf("restricted write did not roll back all settings: %+v, %v", settings, err)
	}
	res := m.rpc(t.Context(), config.Token, "tools/call", map[string]any{"name": "search", "arguments": map[string]any{"menu": "本机设置"}})
	var response federationCodeModeResponse
	var directory codeModeSearchResult
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &response) != nil || json.Unmarshal(response.Result.Structured.Result, &directory) != nil || directory.Total != 1 || directory.Capabilities[0].ID != "settings.get" {
		t.Fatalf("计划模式未按只读列出设置: %s", res.Body.String())
	}
	if _, failure := invoke("settings.update", `{"theme":"light"}`); failure == "" || applied != 1 || prompts != 5 {
		t.Fatal("计划模式调用了本机设置写入")
	}
}
