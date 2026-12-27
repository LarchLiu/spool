package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	"spool/internal/workspace"
)

func validatePersonalizationSmoke(report string, enabled bool, history string) error {
	if !enabled {
		return nil
	}
	if report == "" {
		return fmt.Errorf("--personalization-smoke requires --release-smoke")
	}
	if history != "" {
		return fmt.Errorf("--personalization-smoke cannot be combined with --smoke-release-history")
	}
	return nil
}

// 独立显式路径，不增加必跑包装 startup smoke 的工作量或改变其报告契约。
func (p *panel) smokePersonalization(report string, result chan<- error) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	checks, err := p.probePersonalization(ctx, report)
	if err == nil {
		plugins := "not-covered: anonymous probe does not sign in"
		capture := "production settings WebView only; parent window snapshots omit native child views"
		if os.Getenv("SPOOL_PERSONALIZATION_PLUGIN_SMOKE") == "1" {
			plugins = "wiki, kanban, meetings: isolated synthetic login, presentation broadcasts, destroy/reopen and settings write rejection"
			capture = "production independent plugin windows"
		}
		data, marshalErr := json.Marshal(map[string]any{
			"version": mygo.App.Version(), "target": runtime.GOOS + "-" + runtime.GOARCH,
			"native": true, "personalization_smoke": true, "checks": checks,
			"authenticated_plugin_windows": plugins,
			"capture_scope":                capture,
		})
		err = marshalErr
		if err == nil {
			err = os.WriteFile(report, data, 0o600)
		}
	}
	result <- err
	mygo.App.Quit()
}

func (p *panel) personalizationUI(ctx context.Context, fn func() error) error {
	reply := make(chan error, 1)
	p.window.Update(func() {
		if err := ctx.Err(); err != nil {
			reply <- err
			return
		}
		reply <- fn()
	})
	select {
	case err := <-reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// 每次从真实 Store 读取，不把宿主缓存或浏览器状态误认为已落盘结果。
func (p *panel) personalizationPersisted() ([]byte, error) {
	appearance, readOnly, err := p.service.Store.DesktopAppearance()
	if err != nil {
		return nil, err
	}
	themes, libraryReadOnly, err := p.service.Store.DesktopThemeLibrary()
	if err != nil {
		return nil, err
	}
	preferences, err := p.service.Store.UIPreferences("")
	if err != nil {
		return nil, err
	}
	return json.Marshal([]any{appearance, readOnly, themes, libraryReadOnly, preferences})
}

func (p *panel) capturePersonalization(view *mygo.WebView, report, name string) error {
	image, err := view.CapturePage()
	if err != nil {
		return err
	}
	// 原生子 WebView 不一定进入父窗口的页面快照；只保留实际设置页的像素。
	return os.WriteFile(report+"-p5-"+name+".png", image, 0o600)
}

func (p *panel) probePersonalization(ctx context.Context, report string) ([]string, error) {
	var settings, chat, dialog *mygo.WebView
	checks := []string{}
	phase := func(name string, fn func() error) error {
		started := time.Now()
		log.Printf("event=personalization_smoke_phase_started phase=%q", name)
		if err := fn(); err != nil {
			log.Printf("event=personalization_smoke_phase_failed phase=%q", name)
			return fmt.Errorf("personalization %s: %w", name, err)
		}
		checks = append(checks, name)
		log.Printf("event=personalization_smoke_phase_completed phase=%q duration_ms=%d", name, time.Since(started).Milliseconds())
		return nil
	}
	if err := phase("isolated production settings", func() error {
		if err := p.personalizationUI(ctx, func() error {
			if !p.personalizationSmoke || !p.sessionsEphemeral || p.smokeSession == nil || !p.smokeSession.IsEphemeral() || !p.github.disabled {
				return fmt.Errorf("personalization probe requires isolated smoke initialization")
			}
			settings, chat, dialog = p.settingsView, p.chatView, p.serverDialog
			return nil
		}); err != nil {
			return err
		}
		for settings == nil || chat == nil || dialog == nil {
			select {
			case <-ctx.Done():
				return fmt.Errorf("production settings, anonymous chat and dialog were not preloaded: %w", ctx.Err())
			case <-time.After(100 * time.Millisecond):
			}
			if err := p.personalizationUI(ctx, func() error {
				settings, chat, dialog = p.settingsView, p.chatView, p.serverDialog
				return nil
			}); err != nil {
				return err
			}
		}
		if err := openSmokeLogin(ctx, chat.Page()); err != nil {
			return err
		}
		if _, err := chat.Page().EvalContext(ctx, `document.querySelector('a.desktop-settings').click();`); err != nil {
			return err
		}
		if err := waitChatScript(ctx, settings.Page(), `return !!document.querySelector('[data-section="Appearance"]');`); err != nil {
			return err
		}
		// 仅更改临时工作区的语言，后续均点击生产 DOM，不替换设置桥或存储。
		if _, err := settings.Page().EvalContext(ctx, `await mygo.call('DesktopSettings.Execute', {kind:'save-appearance', preferences_patch:{language:'en'}}); document.querySelector('[data-section="Appearance"]').click();`); err != nil {
			return err
		}
		if err := waitChatScript(ctx, settings.Page(), `return !!document.querySelector('.theme-library-panel') && [...document.querySelectorAll('.theme-library-panel button')].some(b => b.textContent === 'Edit custom colors');`); err != nil {
			return err
		}
		for _, view := range []*mygo.WebView{settings, chat, dialog} {
			if err := waitChatScript(ctx, view.Page(), `return !!window.spoolDesktopThemeLibrary && !!window.spoolDesktopAppearancePreferences;`); err != nil {
				return err
			}
			if _, err := view.Page().EvalContext(ctx, personalizationObserveScript); err != nil {
				return err
			}
		}
		_, err := settings.Page().EvalContext(ctx, personalizationDOMScript)
		return err
	}); err != nil {
		return checks, err
	}

	// 独立窗口验收不依赖编辑器流程；仍须同时显式开启 personalization-smoke。
	if os.Getenv("SPOOL_PERSONALIZATION_PLUGIN_SMOKE") == "1" {
		if err := phase("authenticated independent plugin windows", func() error {
			return p.probePersonalizationPlugins(ctx, settings, chat, report)
		}); err != nil {
			return checks, err
		}
		return checks, nil
	}
	baseline, err := p.personalizationPersisted()
	if err != nil {
		return checks, err
	}
	unchanged := func() error {
		next, err := p.personalizationPersisted()
		if err == nil && !bytes.Equal(next, baseline) {
			return fmt.Errorf("preview/cancel unexpectedly changed persisted preferences or theme library")
		}
		return err
	}
	if err := phase("preview draft and input identity", func() error {
		page := settings.Page()
		if _, err := page.EvalContext(ctx, `p5Click(document.querySelector('.theme-library-panel'), 'Edit custom colors');`); err != nil {
			return err
		}
		if err := waitChatScript(ctx, page, `return !!document.querySelector('.theme-editor-dialog[open]') && document.querySelectorAll('.theme-draft-preview textarea').length === 2;`); err != nil {
			return err
		}
		if _, err := page.EvalContext(ctx, `p5Click(document.querySelector('.theme-variant-toggle'), 'Light variant');`); err != nil {
			return err
		}
		if err := waitChatScript(ctx, page, `return p5Button(document.querySelector('.theme-variant-toggle'), 'Light variant').getAttribute('aria-pressed') === 'true';`); err != nil {
			return err
		}
		if _, err := page.EvalContext(ctx, personalizationDraftScript); err != nil {
			return err
		}
		if err := waitChatScript(ctx, page, `return document.querySelector('.theme-color-field input[type="text"]').getAttribute('aria-invalid') === 'true';`); err != nil {
			return err
		}
		if err := unchanged(); err != nil {
			return err
		}
		if _, err := page.EvalContext(ctx, `
			const d=document.querySelector('.theme-editor-dialog');
			if (!p5Button(d.querySelector('footer'), 'Save to library').disabled || !p5Button(d.querySelector('footer'), 'Apply colors').disabled) throw Error('invalid draft is writable');
			p5Click(d.querySelector('.theme-variant-toggle'), 'Dark variant');
		`); err != nil {
			return err
		}
		if _, err := page.EvalContext(ctx, `p5Click(document.querySelector('.theme-variant-toggle'), 'Light variant');`); err != nil {
			return err
		}
		if err := waitChatScript(ctx, page, `return document.querySelector('.theme-color-field input[type="text"]').value === '#12';`); err != nil {
			return err
		}
		if _, err := page.EvalContext(ctx, `
			const fields=document.querySelectorAll('.theme-color-field input[type="text"]');
			p5Set(fields[0], p5Accent);
			p5Set(fields[1], '#FCFCFC'); p5Set(fields[1], '#FBFCFD');
			// 有效输入排队到动画帧；用生产变体控件冲刷后台 WebView 的草稿。
			p5Click(document.querySelector('.theme-variant-toggle'), 'Dark variant');
			p5Click(document.querySelector('.theme-variant-toggle'), 'Light variant');
		`); err != nil {
			return err
		}
		previewCtx, cancelPreview := context.WithTimeout(ctx, 10*time.Second)
		err := waitChatScript(previewCtx, page, `return document.querySelector('[data-theme-preview="light"]').style.getPropertyValue('--surface') === '#FBFCFD' && !p5Button(document.querySelector('.theme-editor-dialog footer'), 'Save to library').disabled;`)
		cancelPreview()
		if err != nil {
			detail, _ := page.EvalContext(ctx, `return {surface:document.querySelector('[data-theme-preview="light"]').style.getPropertyValue('--surface'), disabled:p5Button(document.querySelector('.theme-editor-dialog footer'), 'Save to library').disabled, fields:[...document.querySelectorAll('.theme-color-field input[type="text"]')].map(i=>({value:i.value,invalid:i.getAttribute('aria-invalid')})), conflicts:document.querySelector('.theme-editor-conflicts')?.textContent, alerts:[...document.querySelectorAll('.theme-editor-dialog [role="alert"]')].map(n=>n.textContent)};`)
			return fmt.Errorf("draft preview/readability: %w; detail: %v", err, detail)
		}
		if _, err := page.EvalContext(ctx, personalizationInputCheckScript); err != nil {
			return err
		}
		if err := unchanged(); err != nil {
			return err
		}
		if err := p.capturePersonalization(settings, report, "editor"); err != nil {
			return err
		}
		if _, err := page.EvalContext(ctx, `p5Click(document.querySelector('.theme-editor-dialog footer'), 'Cancel');`); err != nil {
			return err
		}
		if err := waitChatScript(ctx, page, `return !document.querySelector('.theme-editor-dialog');`); err != nil {
			return err
		}
		return unchanged()
	}); err != nil {
		return checks, err
	}

	if err := phase("save and apply through production controls", func() error {
		page := settings.Page()
		if _, err := page.EvalContext(ctx, `p5Click(document.querySelector('.theme-library-panel'), 'Edit custom colors');`); err != nil {
			return err
		}
		if err := waitChatScript(ctx, page, `return !!document.querySelector('.theme-editor-dialog[open]');`); err != nil {
			return err
		}
		if _, err := page.EvalContext(ctx, `p5Click(document.querySelector('.theme-variant-toggle'), 'Light variant');`); err != nil {
			return err
		}
		if _, err := page.EvalContext(ctx, `p5Set(document.querySelector('.theme-editor-fields > label input'), 'P5 native smoke'); p5Set(document.querySelectorAll('.theme-color-field input[type="text"]')[1], '#FBFCFD'); p5Click(document.querySelector('.theme-variant-toggle'), 'Dark variant'); p5Click(document.querySelector('.theme-variant-toggle'), 'Light variant');`); err != nil {
			return err
		}
		if err := waitChatScript(ctx, page, `return document.querySelector('[data-theme-preview="light"]').style.getPropertyValue('--surface') === '#FBFCFD';`); err != nil {
			return err
		}
		if _, err := page.EvalContext(ctx, `p5Click(document.querySelector('.theme-editor-dialog footer'), 'Save to library');`); err != nil {
			return err
		}
		if err := waitChatScript(ctx, page, `return !document.querySelector('.theme-editor-dialog') && document.querySelectorAll('[data-saved-theme]').length === 1;`); err != nil {
			return err
		}
		appearance, _, err := p.service.Store.DesktopAppearance()
		if err != nil || appearance.Palette.ThemeStyle == "custom" {
			return fmt.Errorf("save-to-library must not apply colors: %v", err)
		}
		if _, err := page.EvalContext(ctx, `window.p5SavedID=document.querySelector('[data-saved-theme]').dataset.savedTheme; p5Click(document.querySelector('[data-saved-theme]'), 'Apply theme');`); err != nil {
			return err
		}
		if err := waitChatScript(ctx, page, `return !!document.querySelector('[data-saved-theme] [aria-label="Selected"]') && window.spoolDesktopAppearancePreferences.preferences.palette.active_theme_id === p5SavedID;`); err != nil {
			return err
		}
		appearance, _, err = p.service.Store.DesktopAppearance()
		records, readOnly, libraryErr := p.service.Store.DesktopThemeLibrary()
		if err != nil || libraryErr != nil || readOnly || len(records) != 1 || appearance.Palette.ActiveThemeID != records[0].ID {
			return fmt.Errorf("save/apply did not persist the same local theme: %v, %v", err, libraryErr)
		}
		return p.capturePersonalization(settings, report, "saved")
	}); err != nil {
		return checks, err
	}

	if err := phase("library rename duplicate and export", func() error {
		page := settings.Page()
		if _, err := page.EvalContext(ctx, `p5Click(document.querySelector('[data-saved-theme]'), 'Rename theme');`); err != nil {
			return err
		}
		if err := waitChatScript(ctx, page, `return !!document.querySelector('dialog.personalization-confirm[open] input');`); err != nil {
			return err
		}
		if _, err := page.EvalContext(ctx, `p5Set(document.querySelector('dialog.personalization-confirm input'), 'P5 renamed'); p5Click(document.querySelector('dialog.personalization-confirm'), 'Save');`); err != nil {
			return err
		}
		if err := waitChatScript(ctx, page, `return !document.querySelector('dialog.personalization-confirm') && document.querySelector('[data-saved-theme] strong')?.textContent === 'P5 renamed';`); err != nil {
			return err
		}
		if _, err := page.EvalContext(ctx, `p5Click(document.querySelector('[data-saved-theme]'), 'Duplicate theme');`); err != nil {
			return err
		}
		if err := waitChatScript(ctx, page, `return document.querySelectorAll('[data-saved-theme]').length === 2 && ![...document.querySelectorAll('.theme-library-panel button')].some(b=>b.disabled);`); err != nil {
			return err
		}
		// 只截获生产下载生成的 Blob，避免原生保存框向用户下载目录写文件。
		_, err := page.EvalContext(ctx, personalizationExportScript)
		return err
	}); err != nil {
		return checks, err
	}

	if err := phase("managed page broadcasts and write rejection", func() error {
		expected, err := json.Marshal(p.themeLibrary.Snapshot())
		if err != nil {
			return err
		}
		for _, view := range []*mygo.WebView{settings, chat, dialog} {
			if err := waitChatScript(ctx, view.Page(), fmt.Sprintf(`const expected=%s; const value=window.spoolDesktopThemeLibrary; return value?.sequence === expected.sequence && JSON.stringify(value.themes) === JSON.stringify(expected.themes) && p5ThemeEvents.length >= 3 && p5ThemeEvents.every((s,i,a)=>i===0||s>a[i-1]);`, expected)); err != nil {
				return err
			}
			if _, err := view.Page().EvalContext(ctx, personalizationFrozenScript); err != nil {
				return err
			}
		}
		for _, view := range []*mygo.WebView{chat, dialog} {
			if _, err := view.Page().EvalContext(ctx, personalizationRejectScript); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return checks, err
	}

	if err := phase("new settings webview and anonymous chat reload", func() error {
		before, err := p.personalizationPersisted()
		if err != nil {
			return err
		}
		if err := p.personalizationUI(ctx, func() error {
			old := p.settingsView
			p.settingsView = nil
			old.Destroy()
			if err := p.loadSettingsView(); err != nil {
				return err
			}
			settings = p.settingsView
			p.window.Invalidate()
			return chat.Page().LoadURL(p.chatURL)
		}); err != nil {
			return err
		}
		if err := waitChatScript(ctx, chat.Page(), `return typeof window.p5ThemeEvents === 'undefined';`); err != nil {
			return err
		}
		if err := openSmokeLogin(ctx, chat.Page()); err != nil {
			return err
		}
		if err := waitChatScript(ctx, settings.Page(), `return document.querySelectorAll('[data-saved-theme]').length === 2 && !!document.querySelector('[data-saved-theme] [aria-label="Selected"]');`); err != nil {
			return err
		}
		expected, _ := json.Marshal(p.themeLibrary.Snapshot())
		for _, view := range []*mygo.WebView{settings, chat} {
			if err := waitChatScript(ctx, view.Page(), fmt.Sprintf(`const expected=%s; const value=window.spoolDesktopThemeLibrary; return value?.sequence === expected.sequence && JSON.stringify(value.themes) === JSON.stringify(expected.themes) && !!window.spoolDesktopAppearancePreferences.preferences.palette.active_theme_id;`, expected)); err != nil {
				return err
			}
		}
		after, err := p.personalizationPersisted()
		if err != nil || !bytes.Equal(before, after) {
			return fmt.Errorf("webview recovery changed persisted state: %v", err)
		}
		if _, err := settings.Page().EvalContext(ctx, personalizationDOMScript); err != nil {
			return err
		}
		return p.capturePersonalization(settings, report, "restored")
	}); err != nil {
		return checks, err
	}

	if err := phase("delete active theme and keep duplicate", func() error {
		page := settings.Page()
		before, _, err := p.service.Store.DesktopAppearance()
		if err != nil {
			return err
		}
		if _, err := page.EvalContext(ctx, `const selected=document.querySelector('[data-saved-theme] [aria-label="Selected"]').closest('[data-saved-theme]'); p5Click(selected, 'Delete theme');`); err != nil {
			return err
		}
		if err := waitChatScript(ctx, page, `return !!document.querySelector('dialog.personalization-confirm[open]');`); err != nil {
			return err
		}
		if _, err := page.EvalContext(ctx, `p5Click(document.querySelector('dialog.personalization-confirm .personalization-actions'), 'Delete theme');`); err != nil {
			return err
		}
		if err := waitChatScript(ctx, page, `return !document.querySelector('dialog.personalization-confirm') && document.querySelectorAll('[data-saved-theme]').length === 1 && !document.querySelector('[data-saved-theme] [aria-label="Selected"]') && document.querySelector('.theme-library-panel [role="status"]')?.textContent.includes('selected theme is missing') && document.documentElement.dataset.appearanceThemeStyle === 'spool';`); err != nil {
			return err
		}
		records, _, err := p.service.Store.DesktopThemeLibrary()
		appearance, _, appearanceErr := p.service.Store.DesktopAppearance()
		// 缺失主题仅派生为经典显示，保留原 ID 与配色副本，不擅自改写偏好。
		if err != nil || appearanceErr != nil || len(records) != 1 || records[0].ID == before.Palette.ActiveThemeID || appearance.Palette.ActiveThemeID != before.Palette.ActiveThemeID || appearance.Palette.ThemeStyle != before.Palette.ThemeStyle {
			return fmt.Errorf("active removal lost saved colors or the independent duplicate: %v, %v", err, appearanceErr)
		}
		return nil
	}); err != nil {
		return checks, err
	}
	return checks, nil
}

// 合成身份只属于显式探针的临时 Store 和原生私有 Session，不查询默认 Cookie。
func (p *panel) probePersonalizationPlugins(ctx context.Context, settings, chatView *mygo.WebView, report string) (probeErr error) {
	var chat *desktopServerChat
	if err := p.personalizationUI(ctx, func() error {
		chat = p.serverChats[localDesktopServer]
		run := os.Getenv("SPOOL_RUN_ROOT")
		rel, err := filepath.Rel(run, p.service.Store.Root())
		if !p.personalizationSmoke || !p.sessionsEphemeral || chat == nil || chat.view != chatView || chat.session != p.smokeSession || !chat.session.IsEphemeral() || run == "" || err != nil || !filepath.IsLocal(rel) {
			return fmt.Errorf("plugin probe requires an owned run and isolated local chat")
		}
		return nil
	}); err != nil {
		return err
	}
	waitUI := func(waitCtx context.Context, ready func() bool) error {
		for {
			var done bool
			if err := p.personalizationUI(waitCtx, func() error { done = ready(); return nil }); err != nil {
				return err
			}
			if done {
				return nil
			}
			select {
			case <-waitCtx.Done():
				return waitCtx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	closeWindows := func(closeCtx context.Context) error {
		if err := p.personalizationUI(closeCtx, func() error { closeDesktopProjectPlugins(chat); return nil }); err != nil {
			return err
		}
		return waitUI(closeCtx, func() bool { return len(chat.projectPlugins) == 0 && p.desktopWindowCount() == 1 })
	}
	defer func() {
		// 失败或超时也先等待自有窗口关闭，再由正式入口关闭服务并删除临时根目录。
		closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := closeWindows(closeCtx); err != nil {
			if probeErr == nil {
				probeErr = fmt.Errorf("plugin window cleanup: %w", err)
			} else {
				log.Print("event=personalization_plugin_cleanup_failed")
			}
		}
	}()
	admin := false
	user, err := p.service.Store.SaveUser(workspace.UserInput{Username: "p5-plugin-fixture", Nickname: "P5 synthetic reader", Password: "p5-private-password-123", Admin: &admin})
	if err != nil {
		return err
	}
	// 项目与私有 Store 是同一自有 run 下的兄弟目录，不能绕过生产私有文件保护。
	directory := filepath.Join(os.Getenv("SPOOL_RUN_ROOT"), "p5-plugin-project")
	wiki := filepath.Join(directory, "docs", "business-wiki")
	if err := os.MkdirAll(wiki, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(wiki, "index.md"), []byte("# P5 isolated Wiki\n\nSynthetic plugin presentation fixture.\n"), 0o600); err != nil {
		return err
	}
	project, err := p.service.Store.SaveProject(workspace.Project{Name: "P5 isolated project", Path: directory, Members: []string{user.ID}})
	if err != nil {
		return err
	}
	if _, err := chatView.Page().EvalContext(ctx, personalizationDOMScript+fmt.Sprintf(`
		window.p5SessionAck=false;
		window.addEventListener('spool:server-navigation-ack', async e=>{
			const u=new URL(e.detail,location.href);
			if(u.pathname!=='/__desktop/session-changed' && (u.pathname!=='/__desktop/view' || u.searchParams.get('session')!=='changed')) return;
			const response=await fetch('/api/me');
			if(response.ok && (await response.json()).user.id===%q) window.p5SessionAck=true;
		});
		p5Set(document.querySelector('input[name="username"]'), 'p5-plugin-fixture');
		p5Set(document.querySelector('input[name="password"]'), 'p5-private-password-123');
		document.querySelector('input[name="password"]').form.requestSubmit();
	`, user.ID)); err != nil {
		return err
	}
	if err := waitChatScript(ctx, chatView.Page(), fmt.Sprintf(`const response=await fetch('/api/me'); return response.ok && (await response.json()).user.id === %q && !document.querySelector('input[name="password"]');`, user.ID)); err != nil {
		return fmt.Errorf("synthetic production login: %w", err)
	}
	if err := waitUI(ctx, func() bool { return chat.authenticated }); err != nil {
		return fmt.Errorf("native authenticated chat: %w", err)
	}
	// 登录的原生账号刷新会关闭旧插件；确认生产 ACK 后才能打开本轮窗口。
	if err := waitChatScript(ctx, chatView.Page(), `return window.p5SessionAck===true;`); err != nil {
		return fmt.Errorf("native session-change acknowledgement: %w", err)
	}
	log.Print("event=personalization_plugin_login_completed")
	if _, err := settings.Page().EvalContext(ctx, `await mygo.call('DesktopSettings.CreateTheme', {version:1,name:'P5 isolated plugin theme',base:'spool'});`); err != nil {
		return err
	}
	if err := waitChatScript(ctx, settings.Page(), `return window.spoolDesktopThemeLibrary?.themes.length===1;`); err != nil {
		return err
	}
	types := []struct{ id, selector string }{{"wiki", ".wiki-article"}, {"kanban", ".tf-board"}, {"meetings", ".meeting-room"}}
	open := func(id string) (*mygo.Window, error) {
		query := url.Values{"plugin": {id}, "project": {project.ID}, "account": {user.ID}}
		// 走聊天页的正式保留路由与原生导航守卫，不直接设置 authenticated 或替换窗口工厂。
		if _, err := chatView.Page().EvalContext(ctx, fmt.Sprintf(`location.href=%q;`, desktopProjectPluginPath+"?"+query.Encode())); err != nil {
			return nil, err
		}
		var window *mygo.Window
		err := waitUI(ctx, func() bool {
			window = chat.projectPlugins[id+":"+user.ID+":"+project.ID]
			return window != nil && !window.IsDestroyed()
		})
		return window, err
	}
	windows := make([]*mygo.Window, 0, len(types))
	for _, plugin := range types {
		window, err := open(plugin.id)
		if err != nil {
			return fmt.Errorf("open %s: %w", plugin.id, err)
		}
		windows = append(windows, window)
		if err := waitChatScript(ctx, window.Page(), fmt.Sprintf(`const node=document.querySelector(%q), query=new URL(location.href).searchParams; const response=await fetch('/api/me'); return node?.getBoundingClientRect().width>0 && query.get('project')===%q && query.get('account')===%q && response.ok && (await response.json()).user.id===%q && !!window.spoolDesktopTypography && !!window.spoolDesktopAppearancePreferences && !!window.spoolDesktopThemeLibrary;`, plugin.selector, project.ID, user.ID, user.ID)); err != nil {
			return fmt.Errorf("authenticated %s presentation: %w", plugin.id, err)
		}
		if _, err := window.Page().EvalContext(ctx, personalizationObserveScript+`
			window.p5TypographyEvents=[]; window.p5AppearanceEvents=[];
			window.addEventListener('spool:typography-changed', e=>p5TypographyEvents.push(e.detail.sequence));
			window.addEventListener('spool:appearance-preferences-changed', e=>p5AppearanceEvents.push(e.detail.sequence));
		`); err != nil {
			return err
		}
	}
	if err := p.personalizationUI(ctx, func() error {
		if len(chat.projectPlugins) != 3 || p.desktopWindowCount() != 4 || windows[0] == windows[1] || windows[0] == windows[2] || windows[1] == windows[2] {
			return fmt.Errorf("plugins did not create three independent owned windows")
		}
		return nil
	}); err != nil {
		return err
	}
	if _, err := settings.Page().EvalContext(ctx, `
		const record=window.spoolDesktopThemeLibrary.themes[0];
		await mygo.call('DesktopSettings.RenameTheme', record.id, 'P5 plugin broadcast', record.revision);
		await mygo.call('DesktopSettings.SetTypography', 'large');
		await mygo.call('DesktopSettings.UpdateAppearance', 'palette', {theme_style:'custom',custom_colors:{base:'spool',light:{background:'#192A3B'},dark:{background:'#192A3B'}}});
	`); err != nil {
		return err
	}
	baseline, err := p.personalizationPersisted()
	if err != nil {
		return err
	}
	for i, window := range windows {
		current, err := open(types[i].id)
		if err != nil || current != window {
			return fmt.Errorf("%s reuse of managed window: %v", types[i].id, err)
		}
		liveCtx, cancelLive := context.WithTimeout(ctx, 10*time.Second)
		err = waitChatScript(liveCtx, window.Page(), `return window.spoolDesktopTypography.text_size==='large' && document.documentElement.dataset.textSize==='large' && window.spoolDesktopAppearancePreferences.preferences.palette.theme_style==='custom' && window.spoolDesktopAppearancePreferences.preferences.palette.custom_colors.dark.background==='#192A3B' && document.documentElement.dataset.appearanceThemeStyle==='spool' && document.documentElement.dataset.appearancePaletteFallback==='false' && getComputedStyle(document.documentElement).getPropertyValue('--surface').trim()==='#192A3B' && window.spoolDesktopThemeLibrary.themes[0].theme.name==='P5 plugin broadcast' && p5ThemeEvents.length===1 && p5TypographyEvents.length===1 && p5AppearanceEvents.length===1;`)
		cancelLive()
		if err != nil {
			detail, _ := window.Page().EvalContext(ctx, `return {typography:window.spoolDesktopTypography,appearance:window.spoolDesktopAppearancePreferences,library:window.spoolDesktopThemeLibrary,dataset:{...document.documentElement.dataset},surface:getComputedStyle(document.documentElement).getPropertyValue('--surface').trim(),themeEvents:p5ThemeEvents,typographyEvents:p5TypographyEvents,appearanceEvents:p5AppearanceEvents};`)
			return fmt.Errorf("%s live presentation broadcast: %w; detail: %v", types[i].id, err, detail)
		}
		if _, err := window.Page().EvalContext(ctx, personalizationFrozenScript+personalizationRejectScript); err != nil {
			return fmt.Errorf("%s settings write boundary: %w", types[i].id, err)
		}
		image, err := window.CapturePage()
		if err != nil {
			return err
		}
		if err := os.WriteFile(report+"-p5-plugin-"+types[i].id+".png", image, 0o600); err != nil {
			return err
		}
	}
	after, err := p.personalizationPersisted()
	if err != nil || !bytes.Equal(baseline, after) {
		return fmt.Errorf("plugin settings rejection changed persisted state: %v", err)
	}
	log.Print("event=personalization_plugin_broadcast_and_rejection_completed")
	if err := closeWindows(ctx); err != nil {
		return err
	}
	for i, plugin := range types {
		window, err := open(plugin.id)
		if err != nil {
			return err
		}
		if window == windows[i] || !windows[i].IsDestroyed() {
			return fmt.Errorf("%s did not destroy and replace its window", plugin.id)
		}
		if err := waitChatScript(ctx, window.Page(), fmt.Sprintf(`return !!document.querySelector(%q) && typeof window.p5ThemeEvents==='undefined' && window.spoolDesktopTypography?.text_size==='large' && document.documentElement.dataset.textSize==='large' && window.spoolDesktopThemeLibrary?.themes[0]?.theme.name==='P5 plugin broadcast' && window.spoolDesktopAppearancePreferences?.preferences.palette.custom_colors.dark.background==='#192A3B' && getComputedStyle(document.documentElement).getPropertyValue('--surface').trim()==='#192A3B';`, plugin.selector)); err != nil {
			return fmt.Errorf("%s recreated initial snapshot: %w", plugin.id, err)
		}
	}
	log.Print("event=personalization_plugin_reopen_completed")
	return nil
}

const personalizationObserveScript = `
window.p5ThemeEvents=[];
window.addEventListener('spool:theme-library-changed', e => p5ThemeEvents.push(e.detail.sequence));
`

const personalizationDOMScript = `
window.p5Button=(root,text)=>{
  const button=[...root.querySelectorAll('button')].find(b=>b.textContent.trim()===text);
  if(!button) throw Error('missing production control: '+text);
  return button;
};
window.p5Click=(root,text)=>{const button=p5Button(root,text); if(button.disabled) throw Error('disabled production control: '+text); button.click();};
window.p5Set=(input,value)=>{
  const type=input instanceof HTMLTextAreaElement ? HTMLTextAreaElement : HTMLInputElement;
  Object.getOwnPropertyDescriptor(type.prototype,'value').set.call(input,value);
  input.dispatchEvent(new Event('input',{bubbles:true}));
};
`

const personalizationDraftScript = `
const d=document.querySelector('.theme-editor-dialog');
window.p5Inputs=[...d.querySelectorAll('.theme-draft-preview textarea')];
p5Inputs.forEach((input,i)=>{p5Set(input,'P5 isolated preview '+i); input.setSelectionRange(3,9);});
p5Set(d.querySelector('.theme-editor-fields > label input'),'P5 unsaved draft');
window.p5Accent=d.querySelector('.theme-color-field input[type="text"]').value;
p5Set(d.querySelector('.theme-color-field input[type="text"]'),'#12');
`

const personalizationInputCheckScript = `
const current=[...document.querySelectorAll('.theme-draft-preview textarea')];
if(current.length!==2 || current.some((input,i)=>input!==p5Inputs[i] || input.value!=='P5 isolated preview '+i || input.selectionStart!==3 || input.selectionEnd!==9)) throw Error('preview input identity, draft or selection was lost');
if(document.querySelector('.theme-editor-fields > label input').value!=='P5 unsaved draft') throw Error('theme draft name was lost');
if(document.querySelectorAll('.theme-draft-preview .composer').length!==2 || document.querySelectorAll('.theme-draft-preview .user-message').length!==2 || document.querySelectorAll('.theme-draft-preview pre').length!==2) throw Error('production preview components are missing');
`

const personalizationExportScript = `
const create=URL.createObjectURL, revoke=URL.revokeObjectURL, click=HTMLAnchorElement.prototype.click;
let blob, download;
try {
  URL.createObjectURL=value=>{blob=value; return 'blob:p5-isolated-export';};
  URL.revokeObjectURL=()=>{};
  HTMLAnchorElement.prototype.click=function(){download=this.download;};
  p5Click(document.querySelector('[data-saved-theme]'),'Export theme');
  if(!(blob instanceof Blob)||download!=='theme.json') throw Error('production export did not produce a theme file');
  const text=await blob.text(), value=JSON.parse(text);
  const allowed=['version','name','base','light','dark'], roles=['accent','background','sidebar','elevated','input','text','muted','border'];
  if(value.version!==1 || value.name!=='P5 renamed' || Object.keys(value).some(k=>!allowed.includes(k))) throw Error('theme export leaked non-theme metadata');
  for(const mode of ['light','dark']) if(value[mode] && Object.entries(value[mode]).some(([k,v])=>!roles.includes(k)||!/^#[0-9A-F]{6}$/.test(v))) throw Error('theme export contains non-color fields');
} finally {
  URL.createObjectURL=create; URL.revokeObjectURL=revoke; HTMLAnchorElement.prototype.click=click;
}
`

const personalizationFrozenScript = `
const value=window.spoolDesktopThemeLibrary, raw=JSON.stringify(value);
if(!Object.isFrozen(value)||!Object.isFrozen(value.themes)||!value.themes.every(r=>Object.isFrozen(r)&&Object.isFrozen(r.theme))) throw Error('managed theme snapshot is mutable');
try {value.themes[0].theme.name='not-authoritative';} catch {}
try {window.spoolDesktopThemeLibrary={sequence:99999,themes:[]};} catch {}
if(JSON.stringify(window.spoolDesktopThemeLibrary)!==raw) throw Error('page replaced authoritative theme library');
`

const personalizationRejectScript = `
const record=window.spoolDesktopThemeLibrary.themes[0];
const commands=[['Snapshot'],['Typography'],['SetTypography','small'],['Appearance'],['ResetAppearance','palette'],['ThemeLibrary'],['CreateTheme',record.theme],['RenameTheme',record.id,'forbidden',record.revision],['DuplicateTheme',record.id,record.revision],['RemoveTheme',record.id,record.revision],['ApplySavedTheme',record.id],['UpdateAppearance','palette',{theme_style:'paper'}]];
for(const [method,...args] of commands){
  let rejected=false;
  try {await mygo.call('DesktopSettings.'+method,...args);} catch {rejected=true;}
  if(!rejected) throw Error('managed page gained settings permission: '+method);
}
`
