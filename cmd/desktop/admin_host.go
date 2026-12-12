package main

import (
	"context"
	"errors"
	"strconv"

	"github.com/egoist/mygo"
	"spool/internal/workspace"
)

func (p *panel) configureAdminHost() {
	p.service.ConfigureAdminHost(workspace.AdminHost{
		DesktopSettings: true,
		Version:         desktopVersion(), Updates: p.updates,
		NotificationsSupported: p.notificationsSupported,
		NotificationsChanged: func(enabled bool) {
			p.window.Update(func() {
				if !p.quitting {
					p.applyDesktopNotificationsPreference(enabled)
				}
			})
		},
		TestNotification: p.testAdminNotification,
		StartupGet:       p.getAdminStartup,
		StartupSet:       p.setAdminStartup,
		SettingsChanged: func() {
			p.window.Update(func() {
				if p.quitting {
					return
				}
				if settings, err := p.service.Store.Settings(); err == nil {
					p.settings = settings
					p.idle, p.historyCache = strconv.Itoa(settings.IdleMinutes), strconv.Itoa(settings.HistoryCacheMiB)
				}
				if preferences, err := p.service.Store.UIPreferences(""); err == nil && preferences != p.preferences {
					p.preferences = preferences
					p.applyPresentation()
				}
				if preferences, err := p.service.Store.UpdatePreferences(); err == nil {
					p.updatePreferences = preferences
				}
			})
		},
	})
}

// This internal callback is authorized by the service administrator dispatcher;
// it is not exposed as a WebView bridge method or an unauthenticated endpoint.
func (p *panel) testAdminNotification(ctx context.Context) error {
	reply := make(chan error, 1)
	p.window.Update(func() {
		if ctx.Err() != nil || p.quitting {
			reply <- errors.New("Desktop is stopping")
			return
		}
		show := p.notificationShow
		if show == nil {
			show = func(opts mygo.NotificationOptions) error { return mygo.NewNotification(opts).Show() }
		}
		reply <- showSystemTest(p.notificationsSupported, mygo.NotificationOptions{ID: "spool-notification-test", Title: p.tr("Spool - Test notification"), Body: p.tr("System notifications are working on this desktop.")}, show)
	})
	select {
	case err := <-reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
