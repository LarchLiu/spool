package main

import (
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

var titlebarChanged = mygo.NewEvent[windowChrome]("spool:titlebar")
var desktopAppearance = mygo.NewEvent[string]("spool:appearance")
var desktopUpdateAvailable = mygo.NewEvent[bool]("spool:update-available")

func desktopPageOptions(preload string) mygo.PageOptions {
	return mygo.PageOptions{
		PreloadScript: preload,
		// MyGo 0.7.2 made these gestures opt-in. Preserve the system WebView
		// behavior used by Spool before that change, including macOS's defaults.
		PinchZoom:       runtime.GOOS == "windows" || runtime.GOOS == "linux",
		SwipeNavigation: runtime.GOOS == "windows",
	}
}

// 只读宿主快照与账户主题、语言独立。
// 浏览器存储或默认值不能替代宿主初值和回放值。
const desktopTypographyPreload = `{
  let snapshot;
  Object.defineProperty(window, "spoolDesktopTypography", {get: () => snapshot});
  window.mygo?.on("spool:typography-changed", value => {
    if (!value || !["small", "normal", "large"].includes(value.text_size) ||
        !Number.isSafeInteger(value.sequence) || value.sequence < 1 ||
        (snapshot && value.sequence <= snapshot.sequence)) return;
    snapshot = Object.freeze({text_size: value.text_size, sequence: value.sequence});
    window.dispatchEvent(new CustomEvent("spool:typography-changed", {detail: snapshot}));
  });
}
`

// 截图编辑器只共享排版，不接入聊天的导航标记。
const desktopScreenshotPreload = desktopTypographyPreload + `Object.defineProperty(window, "spoolDesktop", {value: true});
`

const desktopWindowPreload = desktopTypographyPreload + `Object.defineProperty(window, "spoolDesktop", {value: true});
Object.defineProperty(window, "spoolServerNavigationAck", {value: true});
Object.defineProperty(window, "spoolNativeWebPanel", {value: true});
window.mygo?.on("spool:web-panel", state => {
  window.dispatchEvent(new CustomEvent("spool:web-panel", {detail: state}));
});
window.mygo?.on("spool:servers", servers => {
  window.spoolServers = servers;
  window.dispatchEvent(new Event("spool:servers-changed"));
});
window.mygo?.on("spool:server-selected", () => {
  window.dispatchEvent(new Event("spool:server-selected"));
});
window.mygo?.on("spool:server-navigation-ack", path => {
  window.dispatchEvent(new CustomEvent("spool:server-navigation-ack", {detail: path}));
});
window.mygo?.on("spool:meeting-reply", reply => {
  window.dispatchEvent(new CustomEvent("spool:meeting-reply", {detail: reply}));
});
window.mygo?.on("spool:server-recover", () => {
  window.dispatchEvent(new Event("spool:server-recover"));
});
window.mygo?.on("spool:server-ready-ack", state => {
  window.dispatchEvent(new CustomEvent("spool:server-ready-ack", {detail: state}));
});
window.mygo?.on("spool:server-state-ack", state => {
  window.dispatchEvent(new CustomEvent("spool:server-state-ack", {detail: state}));
});
window.mygo?.on("spool:federation", state => {
  window.dispatchEvent(new CustomEvent("spool:federation", {detail: state}));
});
window.mygo?.on("spool:file-access-result", result => {
  window.dispatchEvent(new CustomEvent("spool:file-access-result", {detail: result}));
});
window.mygo?.on("spool:attachment-drop", delivery => {
  window.spoolAttachmentDrop?.receive(delivery);
});
window.mygo?.on("spool:attachment-drag", state => {
  window.spoolAttachmentDrop?.hover(state);
});
window.mygo?.on("spool:screenshot", result => {
  window.dispatchEvent(new CustomEvent("spool:screenshot", {detail: result}));
});
window.mygo?.on("spool:download-scope", scope => {
  if (typeof scope === "string" && /^[A-Za-z0-9]{26}$/.test(scope)) window.spoolDownloadScope = scope;
});
window.mygo?.on("spool:download", result => {
  window.dispatchEvent(new CustomEvent("spool:download", {detail: result}));
});
window.mygo?.on("spool:notification-open", target => {
  window.spoolNotificationTarget = target;
  window.dispatchEvent(new Event("spool:notification-changed"));
});
window.mygo?.on("spool:session-notification", notification => {
  window.spoolSessionNotifications = [...(window.spoolSessionNotifications || []), notification].slice(-128);
  window.dispatchEvent(new Event("spool:session-notification-changed"));
});
window.mygo?.on("spool:session-view", chat => {
  window.spoolViewedChat = chat;
  window.dispatchEvent(new Event("spool:session-view-changed"));
});
window.spoolSessionForeground = false;
window.mygo?.on("spool:session-foreground", focused => {
  if (typeof focused !== "boolean" || window.spoolSessionForeground === focused) return;
  window.spoolSessionForeground = focused;
  window.dispatchEvent(new Event("spool:session-foreground-changed"));
});
window.mygo?.on("spool:update-available", available => {
  const next = available === true;
  if (window.spoolUpdateAvailable === next) return;
  window.spoolUpdateAvailable = next;
  window.dispatchEvent(new Event("spool:update-changed"));
});
if (window.mygo?.platform === "win32") {
  window.mygo.on("spool:appearance", theme => {
    if (theme !== "light" && theme !== "dark") return;
    window.spoolDesktopTheme = theme;
    window.dispatchEvent(new Event("spool:appearance-changed"));
  });
}
if (window.mygo?.platform === "darwin") {
  let left = 80;
  const apply = () => {
    const root = document.documentElement;
    if (!root) return;
    root.dataset.desktopPlatform = "darwin";
    root.style.setProperty("--desktop-controls-left", left + "px");
  };
  window.mygo.on("spool:titlebar", value => {
    if (typeof value?.left !== "number" || !Number.isFinite(value.left) || value.left < 0) return;
    left = value.left;
    apply();
  });
  apply();
  document.addEventListener("DOMContentLoaded", apply, {once: true});
}`

type windowChrome struct {
	Left float32 `json:"left"`
}

func configureWindowChrome(opts *mygo.WindowOptions, platform string) {
	if platform == "darwin" {
		opts.TitleBarStyle = mygo.TitleBarHidden
		opts.TrafficLightPosition = &mygo.Point{X: 16, Y: 20}
	}
}

func (p *panel) syncWindowChrome(bar ui.TitleBar) {
	if runtime.GOOS != "darwin" || p.windowChrome.Left == bar.Left {
		return
	}
	// Embedded WebViews do not receive MyGo's window-titlebar CSS variables.
	// Forward the actual inset, including zero when traffic lights hide in fullscreen.
	p.windowChrome.Left = bar.Left
	for _, view := range []*mygo.WebView{p.chatView, p.settingsView} {
		p.sendWindowChrome(view)
	}
}

func (p *panel) sendWindowChrome(view *mygo.WebView) {
	if runtime.GOOS == "darwin" && view != nil {
		_ = titlebarChanged.EmitPage(view.Page(), p.windowChrome)
	}
}

func (p *panel) sendUpdateAvailability(view *mygo.WebView) {
	if view == nil || p.updates == nil {
		return
	}
	state := p.updates.State()
	_ = desktopUpdateAvailable.EmitPage(view.Page(), state.Enabled && state.Version != "")
}

func (p *panel) sendDesktopAppearance(view *mygo.WebView) {
	if runtime.GOOS != "windows" || view == nil {
		return
	}
	theme := "light"
	if mygo.Theme.IsDark() {
		theme = "dark"
	}
	_ = desktopAppearance.EmitPage(view.Page(), theme)
}

func (p *panel) broadcastDesktopAppearance() {
	// MyGo 0.6.4 updates top-level WebView2 windows, but not embedded views.
	for _, view := range []*mygo.WebView{p.chatView, p.settingsView, p.serverDialog} {
		p.sendDesktopAppearance(view)
	}
}
