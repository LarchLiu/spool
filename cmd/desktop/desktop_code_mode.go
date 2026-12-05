package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"spool/internal/workspace"
)

// WebView 桥不暴露此回调。原生对话框始终绑定到当前本机 WebView 的登录。
func (p *panel) confirmDesktopCodeMode(window *mygo.Window) func(context.Context, string, workspace.DesktopCodeModeChange) bool {
	promptOpen := false // 只在主线程访问。
	type desktopSession struct {
		chat      *desktopServerChat
		address   string
		selection string
		revision  uint64
	}
	current := func() desktopSession {
		chat := p.serverChats[localDesktopServer]
		if p.quitting || !window.IsVisible() || p.selectedDesktopServer() != localDesktopServer || p.tab != "Chat" ||
			p.serverDialogOpen || chat == nil || chat.view == nil || chat.view != p.chatPresentedView ||
			!chat.loaded || chat.failed || chat.renderFailed || !chatNavigationAllowed(chat.address, chat.committedAddress) {
			return desktopSession{}
		}
		return desktopSession{chat, chat.address, p.desktopSelectionToken(), p.notificationRevision}
	}
	return func(ctx context.Context, tokenHash string, change workspace.DesktopCodeModeChange) bool {
		readSession := func() desktopSession {
			reply := make(chan desktopSession, 1)
			window.Update(func() {
				if ctx.Err() == nil {
					reply <- current()
				}
			})
			select {
			case s := <-reply:
				return s
			case <-ctx.Done():
				return desktopSession{}
			}
		}
		matchesCookie := func(address string) bool {
			// WebKit waits for cookies by pumping a nested event loop on the
			// UI thread. Do the lookup off the UI and bound the caller's wait.
			reply := make(chan bool, 1)
			go func() {
				cookies, err := desktopSessionCookies(address)
				if err != nil || len(cookies) != 1 || !cookies[0].HTTPOnly {
					reply <- false
					return
				}
				hash := sha256.Sum256([]byte(cookies[0].Value))
				reply <- subtle.ConstantTimeCompare([]byte(hex.EncodeToString(hash[:])), []byte(tokenHash)) == 1
			}()
			select {
			case ok := <-reply:
				return ok
			case <-ctx.Done():
				return false
			}
		}
		session := readSession()
		if session.chat == nil || !matchesCookie(session.address) {
			return false
		}
		approved := waitDesktopCodeModePrompt(ctx, window.Update, func(done func(bool)) func() {
			if promptOpen || current() != session || !window.IsFocused() {
				done(false)
				return nil
			}
			promptOpen = true
			opts := desktopCodeModeDialog(change, p.tr)
			return showDesktopCodeModePrompt(window, opts, func(approved bool) {
				promptOpen = false
				done(approved && current() == session)
			})
		})
		return approved && matchesCookie(session.address) && readSession() == session && ctx.Err() == nil
	}
}

// All access to the prompt handle is serialized by the UI dispatcher. Each
// cancellation closes only its own window, even if another request has started.
func waitDesktopCodeModePrompt(ctx context.Context, dispatch func(func()), show func(func(bool)) func()) bool {
	reply := make(chan bool, 1)
	var closePrompt func()
	dispatch(func() {
		if ctx.Err() == nil {
			closePrompt = show(func(approved bool) { reply <- approved })
		}
	})
	select {
	case approved := <-reply:
		return approved && ctx.Err() == nil
	case <-ctx.Done():
		dispatch(func() {
			if closePrompt != nil {
				closePrompt()
			}
		})
		return false
	}
}

func showDesktopCodeModePrompt(parent *mygo.Window, opts mygo.MessageOptions, done func(bool)) func() {
	var prompt *mygo.Window
	approved := false
	content := ui.View(func(c *ui.Context) {
		if c.Shortcut(0, ui.KeyEscape) {
			prompt.Close()
			return
		}
		ui.Column(c).Fill().Padding(20).Gap(14).Children(func() {
			ui.Scroll(c).Fill().Children(func() { ui.Text(c, opts.Message).Wrap() })
			ui.Row(c).Gap(8).Children(func() {
				ui.Spacer(c).Grow(1)
				if ui.Button(c, opts.Buttons[0]).AutoFocus().Clicked() {
					prompt.Close()
				}
				if ui.Button(c, opts.Buttons[1]).Clicked() {
					approved = true
					prompt.Close()
				}
			})
		})
	})
	prompt = mygo.NewWindow(mygo.WindowOptions{
		Title: opts.Title, Parent: parent, Modal: true, Hidden: true, Content: content,
		Width: 520, Height: 270, DisableResize: true, DisableMinimize: true, DisableMaximize: true,
	})
	prompt.OnClosed(func() { done(approved) })
	prompt.Show()
	return prompt.Destroy
}

// 持久化完成后刷新当前原生界面及其 WebView，不等待 UI 线程处理。
func (p *panel) refreshDesktopCodeModeSettings() {
	p.window.Update(func() {
		if p.quitting {
			return
		}
		if preferences, err := p.service.Store.UIPreferences(""); err == nil {
			p.preferences = preferences
			p.applyPresentation()
		}
		if settings, err := p.service.Store.Settings(); err == nil {
			p.settings.IdleMinutes, p.settings.HistoryCacheMiB = settings.IdleMinutes, settings.HistoryCacheMiB
			p.idle, p.historyCache = strconv.Itoa(settings.IdleMinutes), strconv.Itoa(settings.HistoryCacheMiB)
		}
	})
}

func desktopCodeModeDialog(change workspace.DesktopCodeModeChange, translate func(string, ...string) string) mygo.MessageOptions {
	opts := mygo.MessageOptions{Type: mygo.MessageQuestion, DefaultButton: 0, CancelButton: 0}
	if change.RepairMeetingTranscription {
		opts.Title = translate("Repair meeting transcription resources")
		opts.Message = translate("An agent asked to repair meeting transcription by downloading and reinstalling the local ASR runtime and the SenseVoiceSmall and Silero VAD models. This replaces the existing ASR installation, including voice input resources. Separate speaker diarization resources are not reinstalled. Allow the reinstall?")
		opts.Buttons = []string{translate("Cancel"), opts.Title}
		return opts
	}
	before, after := change.Before, change.After
	opts.Title = translate("Change local Desktop settings")
	lines := []string{translate("An agent asked to change these settings on this computer:")}
	line := func(label, old, new string) {
		if old != new {
			lines = append(lines, fmt.Sprintf("%s: %s → %s", translate(label), old, new))
		}
	}
	theme := func(value string) string {
		return translate(map[string]string{"system": "Follow system", "light": "Light", "dark": "Dark"}[value])
	}
	language := func(value string) string {
		if value == "system" {
			return translate("Follow system")
		}
		return map[string]string{"en": "English", "zh-CN": "简体中文", "ja": "日本語"}[value]
	}
	line("Theme", theme(before.Theme), theme(after.Theme))
	line("Language", language(before.Language), language(after.Language))
	line("Release completed agents after idle minutes", strconv.Itoa(before.IdleMinutes), strconv.Itoa(after.IdleMinutes))
	line("History cache size (MiB)", strconv.Itoa(before.HistoryCacheMiB), strconv.Itoa(after.HistoryCacheMiB))
	opts.Message = strings.Join(lines, "\n")
	opts.Buttons = []string{translate("Cancel"), translate("Apply changes")}
	return opts
}
