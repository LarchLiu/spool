//go:build !darwin || ios

package main

import "github.com/egoist/mygo"

func defaultDesktopLoginItem() desktopLoginItem {
	return mainThreadLoginItem{mygo.App}
}
