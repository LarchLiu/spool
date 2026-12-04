//go:build !linux || android

package chatwebview

import "github.com/egoist/mygo"

func New(window *mygo.Window, options mygo.WebViewOptions) (*mygo.WebView, error) {
	return window.NewWebView(options)
}
