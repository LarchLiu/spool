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

// 序号属于当前宿主会话；未知存储版本只暴露默认只读视图。
type desktopAppearanceSnapshot struct {
	Preferences workspace.AppearancePreferences `json:"preferences"`
	Sequence    uint64                          `json:"sequence"`
	ReadOnly    bool                            `json:"read_only,omitempty"`
}

var desktopAppearancePreferencesChanged = mygo.NewEvent[desktopAppearanceSnapshot]("spool:appearance-preferences-changed")

type desktopAppearanceStore interface {
	DesktopAppearance() (workspace.AppearancePreferences, bool, error)
	UpdateDesktopAppearance(string, json.RawMessage) (workspace.AppearancePreferences, error)
	ResetDesktopAppearance(string) (workspace.AppearancePreferences, error)
}

type desktopAppearanceResult struct {
	snapshot desktopAppearanceSnapshot
	err      error
}

type desktopAppearanceRequest struct {
	group      string
	patch      json.RawMessage
	reset      bool
	savedTheme string
	authorize  func() error
	reply      chan desktopAppearanceResult
}

// 与字号宿主一样，worker 请求串行入队，在 UI 线程保存前重新验证私有设置页。
type desktopAppearanceHost struct {
	queueMu   sync.Mutex
	pending   []desktopAppearanceRequest
	scheduled bool
	stateMu   sync.Mutex
	snapshot  desktopAppearanceSnapshot
	store     desktopAppearanceStore
	dispatch  func(func())
	publish   func(desktopAppearanceSnapshot)
}

func newDesktopAppearanceHost(store desktopAppearanceStore, dispatch func(func()), publish func(desktopAppearanceSnapshot)) (*desktopAppearanceHost, error) {
	preferences, readOnly, err := store.DesktopAppearance()
	if err != nil {
		return nil, err
	}
	return &desktopAppearanceHost{store: store, dispatch: dispatch, publish: publish,
		snapshot: desktopAppearanceSnapshot{Preferences: preferences, Sequence: 1, ReadOnly: readOnly}}, nil
}

// 深拷贝可选配色，避免调用方修改已接受的宿主快照。
func cloneDesktopAppearance(snapshot desktopAppearanceSnapshot) desktopAppearanceSnapshot {
	if colors := snapshot.Preferences.Palette.CustomColors; colors != nil {
		copy := *colors
		if colors.Light != nil {
			light := *colors.Light
			copy.Light = &light
		}
		if colors.Dark != nil {
			dark := *colors.Dark
			copy.Dark = &dark
		}
		snapshot.Preferences.Palette.CustomColors = &copy
	}
	return snapshot
}

func (h *desktopAppearanceHost) Snapshot() desktopAppearanceSnapshot {
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	return cloneDesktopAppearance(h.snapshot)
}

func (h *desktopAppearanceHost) enqueue(group string, patch json.RawMessage, reset bool, authorize func() error) <-chan desktopAppearanceResult {
	reply := make(chan desktopAppearanceResult, 1)
	h.queueMu.Lock()
	h.pending = append(h.pending, desktopAppearanceRequest{group: group, patch: append(json.RawMessage(nil), patch...), reset: reset, authorize: authorize, reply: reply})
	start := !h.scheduled
	h.scheduled = true
	h.queueMu.Unlock()
	if start {
		h.dispatch(h.drain)
	}
	return reply
}

func (h *desktopAppearanceHost) enqueueSavedTheme(id string, authorize func() error) <-chan desktopAppearanceResult {
	reply := make(chan desktopAppearanceResult, 1)
	h.queueMu.Lock()
	h.pending = append(h.pending, desktopAppearanceRequest{savedTheme: id, group: "palette", authorize: authorize, reply: reply})
	start := !h.scheduled
	h.scheduled = true
	h.queueMu.Unlock()
	if start {
		h.dispatch(h.drain)
	}
	return reply
}

func (h *desktopAppearanceHost) drain() {
	for {
		h.queueMu.Lock()
		if len(h.pending) == 0 {
			h.scheduled = false
			h.queueMu.Unlock()
			return
		}
		request := h.pending[0]
		h.pending[0] = desktopAppearanceRequest{}
		h.pending = h.pending[1:]
		h.queueMu.Unlock()
		if err := request.authorize(); err != nil {
			request.reply <- desktopAppearanceResult{h.Snapshot(), err}
			continue
		}
		snapshot, err := h.set(request.group, request.patch, request.reset, request.savedTheme)
		request.reply <- desktopAppearanceResult{snapshot, err}
	}
}

func (h *desktopAppearanceHost) set(group string, patch json.RawMessage, reset bool, savedTheme string) (desktopAppearanceSnapshot, error) {
	h.stateMu.Lock()
	if h.snapshot.ReadOnly {
		snapshot := cloneDesktopAppearance(h.snapshot)
		h.stateMu.Unlock()
		return snapshot, workspace.ErrDesktopAppearanceReadOnly
	}
	var preferences workspace.AppearancePreferences
	var err error
	if savedTheme != "" {
		if store, ok := h.store.(interface {
			ApplyDesktopSavedTheme(string) (workspace.AppearancePreferences, error)
		}); ok {
			preferences, err = store.ApplyDesktopSavedTheme(savedTheme)
		} else {
			err = errors.New("desktop theme library is unavailable")
		}
	} else if reset {
		preferences, err = h.store.ResetDesktopAppearance(group)
	} else {
		preferences, err = h.store.UpdateDesktopAppearance(group, patch)
	}
	if err != nil || reflect.DeepEqual(preferences, h.snapshot.Preferences) {
		snapshot := cloneDesktopAppearance(h.snapshot)
		h.stateMu.Unlock()
		return snapshot, err
	}
	h.snapshot.Preferences = preferences
	h.snapshot.Sequence++
	snapshot := cloneDesktopAppearance(h.snapshot)
	h.stateMu.Unlock()
	// 成功提交的发布不依赖写入页继续存活；失败和重复提交不发布。
	h.publish(cloneDesktopAppearance(snapshot))
	return snapshot, nil
}

func (s *desktopSettings) Appearance(ctx context.Context) (desktopAppearanceSnapshot, error) {
	return settingsUI(ctx, s.panel, func() (desktopAppearanceSnapshot, error) {
		if s.panel.appearance == nil {
			return desktopAppearanceSnapshot{}, errors.New("desktop appearance is unavailable")
		}
		return s.panel.appearance.Snapshot(), nil
	})
}

func (s *desktopSettings) UpdateAppearance(ctx context.Context, group string, patch json.RawMessage) (desktopAppearanceSnapshot, error) {
	return s.changeAppearance(ctx, group, patch, false)
}

func (s *desktopSettings) ResetAppearance(ctx context.Context, group string) (desktopAppearanceSnapshot, error) {
	return s.changeAppearance(ctx, group, nil, true)
}

func (s *desktopSettings) changeAppearance(ctx context.Context, group string, patch json.RawMessage, reset bool) (desktopAppearanceSnapshot, error) {
	p := s.panel
	if p == nil || p.window == nil || p.appearance == nil {
		return desktopAppearanceSnapshot{}, errors.New("desktop appearance is unavailable")
	}
	reply := p.appearance.enqueue(group, patch, reset, func() error {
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

func (p *panel) sendDesktopAppearancePreferences(page *mygo.Page) {
	if p.appearance != nil {
		p.sendDesktopAppearancePreferencesSnapshot(page, p.appearance.Snapshot())
	}
}

func (p *panel) sendDesktopAppearancePreferencesSnapshot(page *mygo.Page, snapshot desktopAppearanceSnapshot) {
	if page == nil {
		return
	}
	deliverDesktopPresentation(snapshot, page.URL(), func(current string) bool {
		return p.desktopPresentationPageAllowed(page, current)
	}, func(snapshot desktopAppearanceSnapshot) {
		_ = desktopAppearancePreferencesChanged.EmitPage(page, snapshot)
	})
}

func (p *panel) broadcastDesktopAppearancePreferences(snapshot desktopAppearanceSnapshot) {
	p.forEachDesktopPresentationPage(func(page *mygo.Page) {
		p.sendDesktopAppearancePreferencesSnapshot(page, snapshot)
	})
}
