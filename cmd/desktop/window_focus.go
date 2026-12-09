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
