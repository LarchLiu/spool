package main

import (
	"errors"

	"github.com/egoist/mygo"
)

type desktopLoginItem interface {
	OpenAtLogin() bool
	SetOpenAtLogin(bool) error
}

func (p *panel) loginItem() desktopLoginItem {
	if p.startup != nil {
		return p.startup
	}
	return mygo.App
}

func (p *panel) setOpenAtLogin(enabled bool) error {
	item := p.loginItem()
	if item.OpenAtLogin() == enabled {
		return nil
	}
	if err := item.SetOpenAtLogin(enabled); err != nil {
		return err
	}
	// 系统可在应用之外禁用登录项，以实际生效状态为准。
	if item.OpenAtLogin() != enabled {
		return errors.New("The system did not apply the startup setting. Check your system's login items.")
	}
	return nil
}
