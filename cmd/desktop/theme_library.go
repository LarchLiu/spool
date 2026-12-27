package main

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"

	"github.com/egoist/mygo"
	"spool/internal/workspace"
)

type desktopThemeLibrarySnapshot struct {
	Themes   []workspace.ThemeLibraryRecord `json:"themes"`
	Sequence uint64                         `json:"sequence"`
	ReadOnly bool                           `json:"read_only,omitempty"`
	Error    string                         `json:"error,omitempty"`
}
type desktopThemeLibraryResult struct {
	desktopThemeLibrarySnapshot
	Record *workspace.ThemeLibraryRecord `json:"record,omitempty"`
}

var desktopThemeLibraryChanged = mygo.NewEvent[desktopThemeLibrarySnapshot]("spool:theme-library-changed")

type desktopThemeLibraryStore interface {
	DesktopThemeLibrary() ([]workspace.ThemeLibraryRecord, bool, error)
	CreateDesktopTheme(json.RawMessage) ([]workspace.ThemeLibraryRecord, *workspace.ThemeLibraryRecord, error)
	ChangeDesktopTheme(string, string, string, uint64) ([]workspace.ThemeLibraryRecord, *workspace.ThemeLibraryRecord, error)
}
type desktopThemeLibraryReply struct {
	result desktopThemeLibraryResult
	err    error
}
type desktopThemeLibraryRequest struct {
	kind, id, name string
	revision       uint64
	theme          json.RawMessage
	authorize      func() error
	reply          chan desktopThemeLibraryReply
}
type desktopThemeLibraryHost struct {
	queueMu   sync.Mutex
	pending   []desktopThemeLibraryRequest
	scheduled bool
	stateMu   sync.Mutex
	snapshot  desktopThemeLibrarySnapshot
	store     desktopThemeLibraryStore
	dispatch  func(func())
	publish   func(desktopThemeLibrarySnapshot)
}

func newDesktopThemeLibraryHost(store desktopThemeLibraryStore, dispatch func(func()), publish func(desktopThemeLibrarySnapshot)) *desktopThemeLibraryHost {
	themes, readOnly, err := store.DesktopThemeLibrary()
	snapshot := desktopThemeLibrarySnapshot{Themes: themes, Sequence: 1, ReadOnly: readOnly}
	if themes == nil {
		snapshot.Themes = []workspace.ThemeLibraryRecord{}
	}
	if err != nil {
		snapshot.Error = "无法读取本地主题库。"
	}
	return &desktopThemeLibraryHost{snapshot: snapshot, store: store, dispatch: dispatch, publish: publish}
}
func cloneDesktopThemeLibrary(value desktopThemeLibrarySnapshot) desktopThemeLibrarySnapshot {
	raw, _ := json.Marshal(value)
	var result desktopThemeLibrarySnapshot
	_ = json.Unmarshal(raw, &result)
	return result
}
func (h *desktopThemeLibraryHost) Snapshot() desktopThemeLibrarySnapshot {
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	return cloneDesktopThemeLibrary(h.snapshot)
}

// Refresh 在私有设置页的 UI 请求中重读存储，不把宿主缓存当作恢复结果。
func (h *desktopThemeLibraryHost) Refresh() desktopThemeLibrarySnapshot {
	themes, readOnly, err := h.store.DesktopThemeLibrary()
	h.stateMu.Lock()
	next := h.snapshot
	if err != nil {
		next.Error = "无法读取本地主题库。"
	} else {
		next.Error, next.ReadOnly = "", readOnly
		if !readOnly {
			if themes == nil {
				themes = []workspace.ThemeLibraryRecord{}
			}
			next.Themes = themes
		}
	}
	changed := !reflect.DeepEqual(next, h.snapshot)
	if changed {
		next.Sequence++
		h.snapshot = next
	}
	snapshot := cloneDesktopThemeLibrary(h.snapshot)
	h.stateMu.Unlock()
	if changed {
		h.publish(cloneDesktopThemeLibrary(snapshot))
	}
	return snapshot
}
func (h *desktopThemeLibraryHost) enqueue(request desktopThemeLibraryRequest) <-chan desktopThemeLibraryReply {
	request.reply = make(chan desktopThemeLibraryReply, 1)
	request.theme = append(json.RawMessage(nil), request.theme...)
	h.queueMu.Lock()
	h.pending = append(h.pending, request)
	start := !h.scheduled
	h.scheduled = true
	h.queueMu.Unlock()
	if start {
		h.dispatch(h.drain)
	}
	return request.reply
}
func (h *desktopThemeLibraryHost) drain() {
	for {
		h.queueMu.Lock()
		if len(h.pending) == 0 {
			h.scheduled = false
			h.queueMu.Unlock()
			return
		}
		request := h.pending[0]
		h.pending[0] = desktopThemeLibraryRequest{}
		h.pending = h.pending[1:]
		h.queueMu.Unlock()
		if err := request.authorize(); err != nil {
			request.reply <- desktopThemeLibraryReply{err: err}
			continue
		}
		var themes []workspace.ThemeLibraryRecord
		var record *workspace.ThemeLibraryRecord
		var err error
		if request.kind == "create" {
			themes, record, err = h.store.CreateDesktopTheme(request.theme)
		} else {
			themes, record, err = h.store.ChangeDesktopTheme(request.kind, request.id, request.name, request.revision)
		}
		if err != nil {
			request.reply <- desktopThemeLibraryReply{err: err}
			continue
		}
		h.stateMu.Lock()
		changed := !reflect.DeepEqual(themes, h.snapshot.Themes) || h.snapshot.Error != "" || h.snapshot.ReadOnly
		h.snapshot.Themes, h.snapshot.Error, h.snapshot.ReadOnly = themes, "", false
		if changed {
			h.snapshot.Sequence++
		}
		snapshot := cloneDesktopThemeLibrary(h.snapshot)
		h.stateMu.Unlock()
		if changed {
			h.publish(cloneDesktopThemeLibrary(snapshot))
		}
		if record != nil {
			for i := range snapshot.Themes {
				if snapshot.Themes[i].ID == record.ID {
					copy := snapshot.Themes[i]
					record = &copy
					break
				}
			}
		}
		request.reply <- desktopThemeLibraryReply{result: desktopThemeLibraryResult{snapshot, record}}
	}
}
func (s *desktopSettings) ThemeLibrary(ctx context.Context) (desktopThemeLibrarySnapshot, error) {
	return settingsUI(ctx, s.panel, func() (desktopThemeLibrarySnapshot, error) {
		if s.panel.themeLibrary == nil {
			return desktopThemeLibrarySnapshot{}, errors.New("desktop theme library is unavailable")
		}
		return s.panel.themeLibrary.Refresh(), nil
	})
}
func (s *desktopSettings) CreateTheme(ctx context.Context, theme json.RawMessage) (desktopThemeLibraryResult, error) {
	return s.changeThemeLibrary(ctx, desktopThemeLibraryRequest{kind: "create", theme: theme})
}
func (s *desktopSettings) RenameTheme(ctx context.Context, id, name string, revision uint64) (desktopThemeLibraryResult, error) {
	return s.changeThemeLibrary(ctx, desktopThemeLibraryRequest{kind: "rename", id: id, name: name, revision: revision})
}
func (s *desktopSettings) DuplicateTheme(ctx context.Context, id string, revision uint64) (desktopThemeLibraryResult, error) {
	return s.changeThemeLibrary(ctx, desktopThemeLibraryRequest{kind: "duplicate", id: id, revision: revision})
}
func (s *desktopSettings) RemoveTheme(ctx context.Context, id string, revision uint64) (desktopThemeLibraryResult, error) {
	return s.changeThemeLibrary(ctx, desktopThemeLibraryRequest{kind: "remove", id: id, revision: revision})
}
func (s *desktopSettings) changeThemeLibrary(ctx context.Context, request desktopThemeLibraryRequest) (desktopThemeLibraryResult, error) {
	p := s.panel
	if p == nil || p.window == nil || p.themeLibrary == nil {
		return desktopThemeLibraryResult{}, errors.New("desktop theme library is unavailable")
	}
	request.authorize = func() error {
		_, err := settingsPageUIRequest(ctx, p, func() (bool, error) { return true, nil })
		return err
	}
	reply := p.themeLibrary.enqueue(request)
	select {
	case result := <-reply:
		return result.result, result.err
	case <-ctx.Done():
		return desktopThemeLibraryResult{}, ctx.Err()
	}
}
func (s *desktopSettings) ApplySavedTheme(ctx context.Context, id string) (desktopAppearanceSnapshot, error) {
	p := s.panel
	if p == nil || p.window == nil || p.appearance == nil {
		return desktopAppearanceSnapshot{}, errors.New("desktop appearance is unavailable")
	}
	reply := p.appearance.enqueueSavedTheme(id, func() error {
		_, err := settingsPageUIRequest(ctx, p, func() (bool, error) { return true, nil })
		return err
	})
	select {
	case result := <-reply:
		return result.snapshot, result.err
	case <-ctx.Done():
		return desktopAppearanceSnapshot{}, ctx.Err()
	}
}
func (p *panel) sendDesktopThemeLibrary(page *mygo.Page) {
	if p.themeLibrary != nil {
		p.sendDesktopThemeLibrarySnapshot(page, p.themeLibrary.Snapshot())
	}
}
func (p *panel) sendDesktopThemeLibrarySnapshot(page *mygo.Page, snapshot desktopThemeLibrarySnapshot) {
	if page == nil {
		return
	}
	deliverDesktopPresentation(snapshot, page.URL(), func(current string) bool { return p.desktopPresentationPageAllowed(page, current) }, func(snapshot desktopThemeLibrarySnapshot) { _ = desktopThemeLibraryChanged.EmitPage(page, snapshot) })
}
func (p *panel) broadcastDesktopThemeLibrary(snapshot desktopThemeLibrarySnapshot) {
	p.forEachDesktopPresentationPage(func(page *mygo.Page) { p.sendDesktopThemeLibrarySnapshot(page, snapshot) })
}
