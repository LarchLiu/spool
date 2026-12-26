package main

import (
	"context"
	"net/url"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	chatmodel "spool/internal/model"
)

// Window containers are host-owned; each registered plugin has an independent
// page entry. The module never gets a reference to the main chat's state.
const desktopProjectPluginPath = "/__desktop/project-plugin"

type projectPluginRequest struct{ ID, Project, Account, Conversation, Thread string }

var desktopProjectPlugins = map[string]string{"wiki": "wiki.html", "kanban": "kanban.html", "meetings": "meetings.html"}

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
	item := q.Get("item")
	optional := 0
	if conversation != "" {
		if len(q["conversation"]) != 1 || !chatmodel.ValidID(conversation) {
			return request, false
		}
		optional++
	}
	if item != "" {
		if q.Get("plugin") != "kanban" || len(q["item"]) != 1 || !chatmodel.ValidID(item) {
			return request, false
		}
		optional++
	}
	if len(q) != 3+optional {
		return request, false
	}
	request = projectPluginRequest{ID: q.Get("plugin"), Project: q.Get("project"), Account: q.Get("account"), Conversation: conversation, Thread: item}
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
	if request.Thread != "" {
		if request.ID != "kanban" || !chatmodel.ValidID(request.Thread) {
			return ""
		}
		q.Set("item", request.Thread)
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

func projectPluginChatNavigation(address, target string, request projectPluginRequest) (notificationTarget, bool) {
	if (request.ID != "meetings" && request.ID != "kanban") || !chatNavigationAllowed(address, target) {
		return notificationTarget{}, false
	}
	base, _ := url.Parse(address)
	u, _ := url.Parse(target)
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || u.Path != strings.TrimRight(base.Path, "/")+"/" || u.RawPath != "" || u.Fragment != "" {
		return notificationTarget{}, false
	}
	chat := len(query) == 1 && len(query["chat"]) == 1 && chatmodel.ValidID(query.Get("chat"))
	draft := request.ID == "kanban" && len(query) == 3 && len(query["project"]) == 1 &&
		len(query["account"]) == 1 && len(query["kanban_item"]) == 1 &&
		query.Get("project") == request.Project && query.Get("account") == request.Account &&
		chatmodel.ValidID(query.Get("kanban_item"))
	if !chat && !draft {
		return notificationTarget{}, false
	}
	return notificationTarget{URL: "/?" + query.Encode(), User: request.Account}, true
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
		if request.Thread != "" {
			_ = desktopNotificationOpen.EmitPage(window.Page(), notificationTarget{URL: "/?" + url.Values{"item": {request.Thread}, "project": {request.Project}}.Encode(), User: request.Account})
		}
		if request.Conversation != "" {
			query := url.Values{"chat": {request.Conversation}}
			if request.ID == "meetings" {
				query = url.Values{"project": {request.Project}, "meeting": {request.Conversation}}
			}
			_ = desktopNotificationOpen.EmitPage(window.Page(), notificationTarget{
				URL: "/?" + query.Encode(), User: request.Account,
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
	label := "Wiki"
	switch request.ID {
	case "kanban":
		label = "Kanban"
	case "meetings":
		label = p.tr("meetings.title")
	}
	windowOptions := mygo.WindowOptions{Title: label + " · " + p.remoteDesktopServerName(id) + " · Spool", Width: 1280, Height: 850, MinWidth: 480, MinHeight: 400, BackgroundColor: "light-dark(#ffffff, #242423)", Page: options}
	configureWindowChrome(&windowOptions, runtime.GOOS)
	window := mygo.NewWindow(windowOptions)
	if chat.projectPlugins == nil {
		chat.projectPlugins = map[string]*mygo.Window{}
	}
	chat.projectPlugins[key] = window
	p.trackDesktopTypographyWindow(window)
	pageCtx, cancelPage := context.WithCancel(context.Background())
	window.OnClosed(func() {
		cancelPage()
		if p.screenshotSourceWindow == window && p.screenshotCancel != nil {
			p.screenshotCancel()
		}
		if chat.projectPlugins[key] == window {
			delete(chat.projectPlugins, key)
		}
	})
	page := window.Page()
	openWorkspace := func(target notificationTarget) {
		if p.quitting || chat.view == nil || !chat.authenticated || p.serverChats[id] != chat {
			return
		}
		if err := p.selectDesktopServer(id); err != nil {
			p.chatError(err)
			return
		}
		_ = desktopNotificationOpen.EmitPage(chat.view.Page(), target)
	}
	page.OnWillNavigate(func(event *mygo.NavigateEvent) {
		if target, ok := projectPluginChatNavigation(chat.address, event.URL, request); ok && request.ID == "kanban" {
			event.PreventDefault()
			if projectPluginPageBound(address, page.URL()) {
				p.window.Update(func() { openWorkspace(target) })
			}
			return
		}
		if request.ID == "meetings" && p.handleDesktopMeetingNavigation(pageCtx, chat.address, page, true, event) {
			return
		}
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
	page.SetWindowOpenHandler(func(open mygo.WindowOpenRequest) *mygo.WindowOptions {
		target, ok := notificationTarget{}, false
		if (request.ID == "kanban" && projectPluginPageBound(address, page.URL())) || desktopMeetingPageAllowed(chat.address, page.URL(), request.Project, request.Account, true) {
			target, ok = projectPluginChatNavigation(chat.address, open.URL, request)
		}
		if ok && chat.view != nil && chat.authenticated && p.serverChats[id] == chat {
			p.window.Update(func() { openWorkspace(target) })
			return nil
		}
		p.openChatLink(open.URL)
		return nil
	})
	if err := page.LoadURL(address); err != nil {
		window.Close()
		p.chatError(err)
	}
}
