//go:build linux && !android

// Package chatwebview creates the chat's system WebView with microphone capture
// enabled. It does not grant permissions or trust the page's native bridge.
package chatwebview

import (
	"errors"
	"fmt"
	"log"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/egoist/mygo"
)

// MyGo 0.10 does not expose WebKitSettings or its WebView handle. Discover the
// newly created widget through GTK's public container API, on the UI thread,
// rather than depending on MyGo's private Go structs or GTK's widget layout.
// Like Window.NewWebView, New must be called on the UI thread.
func New(window *mygo.Window, options mygo.WebViewOptions) (*mygo.WebView, error) {
	view, _, err := newLinuxChatWebView(window, options)
	return view, err
}

func newLinuxChatWebView(window *mygo.Window, options mygo.WebViewOptions) (*mygo.WebView, uintptr, error) {
	return linuxMedia.newChatWebView(window.NativeHandle, func() (*mygo.WebView, error) {
		return window.NewWebView(options)
	})
}

func (m *linuxMediaAPI) newChatWebView(root func() uintptr, create func() (*mygo.WebView, error)) (*mygo.WebView, uintptr, error) {
	mediaErr := m.load()
	var before map[uintptr]bool
	if mediaErr == nil {
		before = m.views(root())
	}
	view, err := create()
	if err != nil {
		return nil, 0, err
	}
	if mediaErr == nil {
		var widget uintptr
		widget, mediaErr = m.enableNewView(root(), before)
		if mediaErr == nil {
			return view, widget, nil
		}
	}
	log.Printf("Linux chat microphone unavailable: %v", mediaErr)
	return view, 0, nil
}

func (m *linuxMediaAPI) enableNewView(root uintptr, before map[uintptr]bool) (uintptr, error) {
	var widget uintptr
	for current := range m.views(root) {
		if !before[current] {
			if widget != 0 {
				return 0, errors.New("could not identify the chat WebView")
			}
			widget = current
		}
	}
	if widget == 0 {
		return 0, errors.New("could not find the chat WebView")
	}
	settings := m.settings(widget)
	if settings == 0 {
		return 0, errors.New("could not find the chat WebView settings")
	}
	m.setMedia(settings, true)
	if !m.mediaEnabled(settings) {
		return 0, errors.New("WebKit did not enable media capture")
	}
	return widget, nil
}

type gtkWidgetList struct {
	widget     uintptr
	next, prev *gtkWidgetList
}

var linuxMedia linuxMediaAPI

type linuxMediaAPI struct {
	once          sync.Once
	err           error
	isType        func(uintptr, uintptr) bool
	containerType func() uintptr
	webViewType   func() uintptr
	children      func(uintptr) *gtkWidgetList
	freeList      func(*gtkWidgetList)
	settings      func(uintptr) uintptr
	setMedia      func(uintptr, bool)
	mediaEnabled  func(uintptr) bool
}

func (m *linuxMediaAPI) load() error {
	m.once.Do(func() {
		var handles []uintptr
		open := func(names ...string) uintptr {
			for _, name := range names {
				if handle, err := purego.Dlopen(name, purego.RTLD_NOW|purego.RTLD_LOCAL); err == nil {
					handles = append(handles, handle)
					return handle
				}
			}
			m.err = fmt.Errorf("could not load %s for microphone recording", names[0])
			return 0
		}
		gtk := open("libgtk-3.so.0")
		gobject := open("libgobject-2.0.so.0")
		glib := open("libglib-2.0.so.0")
		webkit := open("libwebkit2gtk-4.1.so.0", "libwebkit2gtk-4.0.so.37")
		defer func() {
			if m.err != nil {
				for _, handle := range handles {
					_ = purego.Dlclose(handle)
				}
			}
		}()
		if m.err != nil {
			return
		}
		for _, binding := range []struct {
			library uintptr
			name    string
			target  any
		}{
			{gobject, "g_type_check_instance_is_a", &m.isType},
			{gtk, "gtk_container_get_type", &m.containerType},
			{gtk, "gtk_container_get_children", &m.children},
			{glib, "g_list_free", &m.freeList},
			{webkit, "webkit_web_view_get_type", &m.webViewType},
			{webkit, "webkit_web_view_get_settings", &m.settings},
			{webkit, "webkit_settings_set_enable_media_stream", &m.setMedia},
			{webkit, "webkit_settings_get_enable_media_stream", &m.mediaEnabled},
		} {
			address, err := purego.Dlsym(binding.library, binding.name)
			if err != nil {
				m.err = fmt.Errorf("microphone recording: %w", err)
				return
			}
			purego.RegisterFunc(binding.target, address)
		}
	})
	return m.err
}

// views only walks native containers; it never enters a WebView's own children.
func (m *linuxMediaAPI) views(root uintptr) map[uintptr]bool {
	result := make(map[uintptr]bool)
	var walk func(uintptr)
	walk = func(widget uintptr) {
		if m.isType(widget, m.webViewType()) {
			result[widget] = true
			return
		}
		if !m.isType(widget, m.containerType()) {
			return
		}
		children := m.children(widget)
		defer m.freeList(children)
		for child := children; child != nil; child = child.next {
			walk(child.widget)
		}
	}
	walk(root)
	return result
}
