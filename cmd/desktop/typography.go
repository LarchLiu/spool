package main

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"spool/internal/workspace"
)

// 序号属于当前宿主会话，不写入数据库，也不是布局度量版本。
type desktopTypographySnapshot struct {
	TextSize string `json:"text_size"`
	Sequence uint64 `json:"sequence"`
}

var desktopTypographyChanged = mygo.NewEvent[desktopTypographySnapshot]("spool:typography-changed")

type desktopTypographyStore interface {
	DesktopTypography() (workspace.DesktopTypography, error)
	SaveDesktopTypography(workspace.DesktopTypography) error
}

type desktopTypographyResult struct {
	snapshot desktopTypographySnapshot
	err      error
}

type desktopTypographyRequest struct {
	mode      string
	authorize func() error
	reply     chan desktopTypographyResult
}

// 绑定方法虽在独立 worker 上运行，请求仍按接收顺序入队。
// UI 线程依次执行，保存前重新核对调用页权限。
// 提交后的宿主状态不归某个 worker 或渲染页面所有。
type desktopTypographyHost struct {
	queueMu   sync.Mutex
	pending   []desktopTypographyRequest
	scheduled bool
	stateMu   sync.Mutex
	snapshot  desktopTypographySnapshot
	store     desktopTypographyStore
	dispatch  func(func())
	publish   func(desktopTypographySnapshot)
}

func newDesktopTypographyHost(store desktopTypographyStore, dispatch func(func()), publish func(desktopTypographySnapshot)) (*desktopTypographyHost, error) {
	choice, err := store.DesktopTypography()
	if err != nil {
		return nil, err
	}
	return &desktopTypographyHost{store: store, dispatch: dispatch, publish: publish,
		snapshot: desktopTypographySnapshot{TextSize: choice.TextSize, Sequence: 1}}, nil
}

func (h *desktopTypographyHost) Snapshot() desktopTypographySnapshot {
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	return h.snapshot
}

func (h *desktopTypographyHost) enqueue(mode string, authorize func() error) <-chan desktopTypographyResult {
	reply := make(chan desktopTypographyResult, 1)
	h.queueMu.Lock()
	h.pending = append(h.pending, desktopTypographyRequest{mode, authorize, reply})
	start := !h.scheduled
	h.scheduled = true
	h.queueMu.Unlock()
	if start {
		h.dispatch(h.drain)
	}
	return reply
}

func (h *desktopTypographyHost) drain() {
	for {
		h.queueMu.Lock()
		if len(h.pending) == 0 {
			h.scheduled = false
			h.queueMu.Unlock()
			return
		}
		request := h.pending[0]
		h.pending[0] = desktopTypographyRequest{}
		h.pending = h.pending[1:]
		h.queueMu.Unlock()
		if err := request.authorize(); err != nil {
			request.reply <- desktopTypographyResult{h.Snapshot(), err}
			continue
		}
		snapshot, err := h.set(request.mode)
		request.reply <- desktopTypographyResult{snapshot, err}
	}
}

func (h *desktopTypographyHost) set(mode string) (desktopTypographySnapshot, error) {
	choice := workspace.DesktopTypography{TextSize: mode}
	if err := choice.Validate(); err != nil {
		return h.Snapshot(), err
	}
	h.stateMu.Lock()
	if mode == h.snapshot.TextSize {
		snapshot := h.snapshot
		h.stateMu.Unlock()
		return snapshot, nil
	}
	if err := h.store.SaveDesktopTypography(choice); err != nil {
		snapshot := h.snapshot
		h.stateMu.Unlock()
		return snapshot, err
	}
	h.snapshot.TextSize = mode
	h.snapshot.Sequence++
	snapshot := h.snapshot
	h.stateMu.Unlock()
	// 广播属于已接受的宿主操作，不是第二次设置页请求。
	// 写入页取消或关闭后，也不能阻止已成功保存的状态发布。
	h.publish(snapshot)
	return snapshot, nil
}

func (s *desktopSettings) Typography(ctx context.Context) (desktopTypographySnapshot, error) {
	return settingsUI(ctx, s.panel, func() (desktopTypographySnapshot, error) {
		if s.panel.typography == nil {
			return desktopTypographySnapshot{}, errors.New("desktop typography is unavailable")
		}
		return s.panel.typography.Snapshot(), nil
	})
}

func (s *desktopSettings) SetTypography(ctx context.Context, mode string) (desktopTypographySnapshot, error) {
	p := s.panel
	if p == nil || p.window == nil || p.typography == nil {
		return desktopTypographySnapshot{}, errors.New("desktop typography is unavailable")
	}
	reply := p.typography.enqueue(mode, func() error {
		_, err := settingsPageUIRequest(ctx, p, func() (bool, error) { return true, nil })
		return err
	})
	select {
	case result := <-reply:
		return result.snapshot, result.err
	case <-ctx.Done():
		return desktopTypographySnapshot{}, ctx.Err()
	}
}

// 仅向当前服务器路径下的受管 Spool 入口发送字号快照。
// 同源下载、原文预览和其他 Relay 路径不能接收。
func desktopTypographyDocumentAllowed(address, current string) bool {
	if !chatNavigationAllowed(address, current) {
		return false
	}
	base, err := url.Parse(address)
	if err != nil || base.RawPath != "" {
		return false
	}
	page, err := url.Parse(current)
	if err != nil || page.RawPath != "" {
		return false
	}
	root := strings.TrimSuffix(base.Path, "/")
	switch page.Path {
	case root, root + "/", root + "/index.html", root + "/wiki.html", root + "/kanban.html", root + "/meetings.html", root + "/remote-desktop.html":
		return true
	}
	return false
}

func (p *panel) desktopTypographyPageAllowed(page *mygo.Page, current string) bool {
	return p.desktopPresentationPageAllowed(page, current)
}

// 字号与外观快照共用受管页验证，不授予任何写入或截图动作权限。
func (p *panel) desktopPresentationPageAllowed(page *mygo.Page, current string) bool {
	if page == nil || p.quitting {
		return false
	}
	if p.settingsView != nil && p.settingsView.Page() == page {
		return p.settingsDocumentAllowed(current)
	}
	if p.serverDialog != nil && p.serverDialog.Page() == page {
		return p.serverDialogDocumentAllowed(current)
	}
	// 截图排版不扩展 token 或控制桥权限。
	// 只匹配原控制桥的精确页面和活动编辑器自有页面。
	if editor := p.screenshotEditor; editor != nil && editor.ctx.Err() == nil && editor.pages[page] != nil {
		return current == screenshotPageURL
	}
	for _, chat := range p.serverChats {
		if chat.view != nil && chat.view.Page() == page {
			return desktopTypographyDocumentAllowed(chat.address, current)
		}
		if chat.remoteDesktop != nil && chat.remoteDesktop.Page() == page {
			return desktopTypographyDocumentAllowed(chat.address, current)
		}
		for _, window := range chat.projectPlugins {
			if window.Page() == page {
				return desktopTypographyDocumentAllowed(chat.address, current)
			}
		}
	}
	return false
}

func deliverDesktopTypography(snapshot desktopTypographySnapshot, current string, allowed func(string) bool, send func(desktopTypographySnapshot)) bool {
	return deliverDesktopPresentation(snapshot, current, allowed, send)
}

func deliverDesktopPresentation[T any](snapshot T, current string, allowed func(string) bool, send func(T)) bool {
	if !allowed(current) {
		return false
	}
	send(snapshot)
	return true
}

func (p *panel) sendDesktopTypography(page *mygo.Page) {
	if p.typography != nil {
		p.sendDesktopTypographySnapshot(page, p.typography.Snapshot())
	}
}

func (p *panel) sendDesktopTypographySnapshot(page *mygo.Page, snapshot desktopTypographySnapshot) {
	if page == nil {
		return
	}
	deliverDesktopTypography(snapshot, page.URL(), func(current string) bool {
		return p.desktopTypographyPageAllowed(page, current)
	}, func(snapshot desktopTypographySnapshot) {
		_ = desktopTypographyChanged.EmitPage(page, snapshot)
	})
}

type desktopTypographyPageLifecycle interface {
	OnDidNavigate(func(string)) func()
	OnDidFinishLoad(func()) func()
}

func watchDesktopTypographyPage(page desktopTypographyPageLifecycle, refresh func()) {
	// 导航提交时回放，加载完成时再次补齐重载和渲染器恢复的引擎差异。
	// 消费方先订阅再读取注入快照，拒绝旧序号和重复序号。
	page.OnDidNavigate(func(string) { refresh() })
	page.OnDidFinishLoad(refresh)
}

func (p *panel) sendDesktopPresentation(page *mygo.Page) {
	p.sendDesktopTypography(page)
	p.sendDesktopThemeLibrary(page)
	p.sendDesktopAppearancePreferences(page)
}

func (p *panel) trackDesktopTypographyPage(page *mygo.Page) {
	watchDesktopTypographyPage(page, func() { p.sendDesktopPresentation(page) })
}

type desktopPresentationWindowLifecycle interface {
	OnFocus(func()) func()
	OnShow(func()) func()
	OnRestore(func()) func()
}

func watchDesktopPresentationWindow(window desktopPresentationWindowLifecycle, refresh func()) {
	window.OnFocus(refresh)
	window.OnShow(refresh)
	window.OnRestore(refresh)
}

func (p *panel) trackDesktopTypographyWindow(window *mygo.Window) {
	page := window.Page()
	p.trackDesktopTypographyPage(page)
	watchDesktopPresentationWindow(window, func() { p.sendDesktopPresentation(page) })
}

func (p *panel) refreshDesktopTypography() {
	if p.themeLibrary != nil {
		p.broadcastDesktopThemeLibrary(p.themeLibrary.Snapshot())
	}
	if p.typography != nil {
		p.broadcastDesktopTypography(p.typography.Snapshot())
	}
	if p.appearance != nil {
		p.broadcastDesktopAppearancePreferences(p.appearance.Snapshot())
	}
}

func (p *panel) broadcastDesktopTypography(snapshot desktopTypographySnapshot) {
	p.forEachDesktopPresentationPage(func(page *mygo.Page) { p.sendDesktopTypographySnapshot(page, snapshot) })
}

// 共用已登记且仍存活的页面清单，最终发送前还需验证当前文档。
func (p *panel) forEachDesktopPresentationPage(send func(*mygo.Page)) {
	if p.quitting {
		return
	}
	for _, view := range []*mygo.WebView{p.settingsView, p.serverDialog} {
		if view != nil && !view.IsDestroyed() {
			send(view.Page())
		}
	}
	for _, window := range p.screenshotWindows {
		if !window.IsDestroyed() {
			send(window.Page())
		}
	}
	for _, chat := range p.serverChats {
		if chat.view != nil && !chat.view.IsDestroyed() {
			send(chat.view.Page())
		}
		if chat.remoteDesktop != nil && !chat.remoteDesktop.IsDestroyed() {
			send(chat.remoteDesktop.Page())
		}
		for _, window := range chat.projectPlugins {
			if !window.IsDestroyed() {
				send(window.Page())
			}
		}
	}
}
