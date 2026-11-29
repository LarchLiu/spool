package main

import (
	"net/url"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	chatmodel "spool/internal/model"
)

// Window containers are host-owned; each registered plugin has an independent
// page entry. The module never gets a reference to the main chat's state.
const desktopProjectPluginPath = "/__desktop/project-plugin"

type projectPluginRequest struct{ ID, Project, Account, Conversation string }

var desktopProjectPlugins = map[string]string{"wiki": "wiki.html"}

func projectPluginNavigation(address, target string) (projectPluginRequest, bool) {
	var request projectPluginRequest
	if !chatNavigationAllowed(address, target) {
		return request, false
	}
	u, err := url.Parse(target)
	if err != nil || u.Path != desktopProjectPluginPath || u.RawPath != "" || u.Fragment != "" {
		return request, false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q["plugin"]) != 1 || len(q["project"]) != 1 || len(q["account"]) != 1 {
		return request, false
	}
	conversation := q.Get("conversation")
	if !(len(q) == 3 || len(q) == 4 && len(q["conversation"]) == 1 && chatmodel.ValidID(conversation)) {
		return request, false
	}
	request = projectPluginRequest{q.Get("plugin"), q.Get("project"), q.Get("account"), conversation}
	_, ok := desktopProjectPlugins[request.ID]
	return request, ok && chatmodel.ValidID(request.Project) && chatmodel.ValidID(request.Account)
}
func projectPluginPageURL(address string, request projectPluginRequest) string {
	page, ok := desktopProjectPlugins[request.ID]
	if !ok || !chatmodel.ValidID(request.Project) || !chatmodel.ValidID(request.Account) || !chatNavigationAllowed(address, address) {
		return ""
	}
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/" + page
	u.RawPath, u.RawQuery, u.Fragment = "", "", ""
	u.ForceQuery = false
	q := url.Values{"project": {request.Project}, "account": {request.Account}}
	if request.Conversation != "" {
		if !chatmodel.ValidID(request.Conversation) {
			return ""
		}
		q.Set("conversation", request.Conversation)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// Reader navigation may add a document and heading without changing the
// host-owned project/account binding. Capture still belongs to its exact page.
func projectPluginPageBound(address, current string) bool {
	if !chatNavigationAllowed(address, current) {
		return false
	}
	entry, err := url.Parse(address)
	if err != nil {
		return false
	}
	page, err := url.Parse(current)
	if err != nil || page.Path != entry.Path || page.RawPath != "" {
		return false
	}
	query, err := url.ParseQuery(page.RawQuery)
	if err != nil || len(query["doc"]) > 1 {
		return false
	}
	query.Del("doc")
	return query.Encode() == entry.Query().Encode()
}

func closeDesktopProjectPlugins(chat *desktopServerChat) {
	// OnClosed removes the entry. Work on a copy because callbacks can run inline.
	windows := make([]*mygo.Window, 0, len(chat.projectPlugins))
	for _, window := range chat.projectPlugins {
		windows = append(windows, window)
	}
	for _, window := range windows {
		if !window.IsDestroyed() {
			window.Close()
		}
	}
}
func (p *panel) openProjectPlugin(id string, chat *desktopServerChat, request projectPluginRequest) {
	if p.quitting || p.serverChats[id] != chat || !chat.authenticated {
		return
	}
	key := request.ID + ":" + request.Account + ":" + request.Project
	if window := chat.projectPlugins[key]; window != nil && !window.IsDestroyed() {
		if request.Conversation != "" {
			_ = desktopNotificationOpen.EmitPage(window.Page(), notificationTarget{
				URL: "/?" + url.Values{"chat": {request.Conversation}}.Encode(), User: request.Account,
			})
		}
		window.Show()
		if window.IsMinimized() {
			window.Restore()
		}
		window.Focus()
		return
	}
	address := projectPluginPageURL(chat.address, request)
	if address == "" {
		return
	}
	address += "&" + url.Values{"server": {p.remoteDesktopServerName(id)}}.Encode()
	options := desktopPageOptions(desktopWindowPreload)
	options.Session = chat.session
	windowOptions := mygo.WindowOptions{Title: "Wiki · " + p.remoteDesktopServerName(id) + " · Spool", Width: 1280, Height: 850, MinWidth: 480, MinHeight: 400, BackgroundColor: "light-dark(#ffffff, #242423)", Page: options}
	configureWindowChrome(&windowOptions, runtime.GOOS)
	window := mygo.NewWindow(windowOptions)
	if chat.projectPlugins == nil {
		chat.projectPlugins = map[string]*mygo.Window{}
	}
	chat.projectPlugins[key] = window
	window.OnClosed(func() {
		if p.screenshotSourceWindow == window && p.screenshotCancel != nil {
			p.screenshotCancel()
		}
		if chat.projectPlugins[key] == window {
			delete(chat.projectPlugins, key)
		}
	})
	page := window.Page()
	page.OnWillNavigate(func(event *mygo.NavigateEvent) {
		if capture, reserved, ok := screenshotNavigation(address, event.URL); reserved {
			event.PreventDefault()
			sourceAddress := page.URL()
			if ok && event.UserInitiated && window.IsFocused() && projectPluginPageBound(address, sourceAddress) {
				p.takeScreenshotFrom(screenshotOrigin{window, page, func() bool {
					return !p.quitting && p.serverChats[id] == chat && chat.authenticated && chat.projectPlugins[key] == window && page.URL() == sourceAddress
				}}, capture)
			}
			return
		}
		if failure, ok := desktopRenderErrorNavigation(address, event.URL); ok {
			event.PreventDefault()
			logDesktopRenderFailure("project-plugin:"+request.ID, failure)
			return
		}
		// Wiki navigation stays in the module. Links to the web go through the host.
		u, err := url.Parse(event.URL)
		entry, _ := url.Parse(address)
		if err != nil || !chatNavigationAllowed(address, event.URL) || u.Path != entry.Path {
			event.PreventDefault()
		}
	})
	page.SetWindowOpenHandler(func(request mygo.WindowOpenRequest) *mygo.WindowOptions { p.openChatLink(request.URL); return nil })
	if err := page.LoadURL(address); err != nil {
		window.Close()
		p.chatError(err)
	}
}
