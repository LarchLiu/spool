package main

import (
	"runtime"

	"github.com/egoist/mygo"
)

type mainWindowActivation interface {
	IsMinimized() bool
	Restore()
	IsVisible() bool
	Show()
	Focus()
}

// On Windows, left-clicking a MyGo tray icon dispatches OnClick rather than
// opening the tray menu (right-click opens the menu). Leave OnClick unset on
// macOS and Linux so status-item and AppIndicator menus still open immediately
// on primary click.
func configureTrayPrimaryClick(tray *mygo.Tray, platform string, onClick func()) {
	if tray == nil {
		return
	}
	registerTrayPrimaryClick(platform, onClick, tray.OnClick)
}

func registerTrayPrimaryClick(platform string, onClick func(), register func(func()) func()) {
	if platform != "windows" || register == nil || onClick == nil {
		return
	}
	register(onClick)
}

func (p *panel) activateMainWindowIfNotCapturing() {
	if p.screenshotCancel == nil {
		p.showMainWindow()
	}
}

// Restore a minimized window before calling Show so Windows does not activate
// an iconic HWND before SW_RESTORE runs.
func activateMainWindow(w mainWindowActivation) {
	if w.IsMinimized() {
		w.Restore()
	}
	if !w.IsVisible() {
		w.Show()
	}
	w.Focus()
}

func (p *panel) restoreDesktopFocus() {
	if runtime.GOOS != "windows" || p.window == nil {
		return
	}
	// WM_ACTIVATE precedes WM_SETFOCUS, which gives MyGo's native surface the
	// keyboard. Wait until that completes before returning it to WebView2.
	p.window.Update(func() {
		if p.window.IsDestroyed() || !p.window.IsFocused() || !p.window.IsVisible() || p.window.IsMinimized() {
			return
		}
		if view := p.desktopFocusView(); view != nil && !view.IsDestroyed() {
			// Programmatic WebView focus retains the page's active element and
			// selection, including inputs in dialogs inside the chat page.
			view.Focus()
		}
	})
}

func (p *panel) desktopFocusView() *mygo.WebView {
	if p.quitting {
		return nil
	}
	if p.serverDialogOpen {
		return p.serverDialog
	}
	if p.tab != "Chat" {
		if !p.settingsFailed {
			return p.settingsView
		}
		return nil
	}
	chat := p.serverChats[p.selectedDesktopServer()]
	if p.desktopWebPanelVisible(chat) && chat.webPanel.focused {
		return chat.webPanel.view
	}
	// An incoming server can still be loading behind the presented page.
	return p.chatPresentedView
}
