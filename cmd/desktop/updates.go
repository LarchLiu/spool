package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"spool/internal/appupdate"
)

var signedUpdatesReady, signedUpdatesError = configureSignedUpdates()

func configureSignedUpdates() (bool, error) {
	// Keep Spool's live proxy policy for metadata and archive requests.
	source, err := appupdate.NewSignedSource(http.DefaultClient)
	if err != nil || source == nil {
		return false, err
	}
	mygo.Updater.SetSource(source)
	return true, nil
}

func (p *panel) initUpdates() {
	p.updates = appupdate.New(appupdate.Options{
		Enabled: signedUpdatesReady && signedUpdatesError == nil && mygo.Updater.Enabled(),
		Log:     p.updateLog,
		Check: func(ctx context.Context) (*appupdate.Release, error) {
			up, err := mygo.Updater.Check(ctx)
			if err != nil || up == nil {
				return nil, err
			}
			return &appupdate.Release{Version: up.Version, Notes: up.Notes, Install: up.Install}, nil
		},
		Acquire: p.service.AcquireUpdate,
		Events:  p.service.UpdateEvents(),
		Restart: func() { p.window.Update(p.autoRestartForUpdate) },
		RequestedRestart: func(prepare func() (func(), error)) {
			p.window.Update(func() {
				if !p.quitting && p.updateRelease == nil {
					_ = p.restartForUpdateWith(prepare)
				}
			})
		},
		ReleaseNotes: func(ctx context.Context, current, target string) ([]appupdate.ReleaseNotes, error) {
			return appupdate.FetchReleaseNotes(ctx, http.DefaultClient, appupdate.Repository(), current, target)
		},
		Preferences: func() (appupdate.Preferences, error) {
			p, err := p.service.Store.UpdatePreferences()
			return appupdate.Preferences{AutomaticChecks: p.AutomaticChecks, AutomaticInstalls: p.AutomaticInstalls, CheckInterval: time.Duration(p.CheckIntervalMinutes) * time.Minute}, err
		},
	})
}

func (p *panel) updateLog(phase, version string, err error) {
	log.Printf("update: %s %s %s", phase, version, appupdate.SafeError(err))
	if p.updateDiagnostics != nil {
		if e := p.updateDiagnostics.Record(phase, version, err); e != nil {
			log.Printf("write update log: %v", e)
		}
	}
}

func (p *panel) showUpdates() {
	if p.quitting || p.window == nil {
		return
	}
	p.selectTab("About")
	p.showMainWindow()
}

func (p *panel) updatesView(c *ui.Context) {
	state := p.updates.State()
	ui.Text(c, p.tr("Current version: {version}", "version", desktopVersion())).Bold()
	p.runtimeSettingsView(c)
	if p.updateDiagnostics != nil {
		ui.Text(c, p.tr("Update log: {path}", "path", p.updateDiagnostics.Path)).Wrap().FontSize(11)
		if ui.Button(c, p.tr("Show update log")).Clicked() {
			mygo.Shell.ShowItemInFolder(p.updateDiagnostics.Path)
		}
	}
	if !state.Enabled {
		ui.Text(c, p.tr("Updates are unavailable in development builds or read-only installations. Install an official release in a writable location.")).Wrap()
		p.aboutRepository(c)
		return
	}
	if !state.LastCheck.IsZero() {
		ui.Text(c, p.tr("Last checked: {time}", "time", state.LastCheck.Local().Format("2006-01-02 15:04"))).FontSize(12)
	}
	if state.Error != "" {
		phase := map[string]string{"check": "Update check failed.", "install": "Update installation failed.", "restart": "Update restart failed."}[state.ErrorPhase]
		if phase != "" {
			ui.Text(c, p.tr(phase)).Bold()
		}
		ui.Text(c, p.tr(state.Error)).Wrap()
		ui.Text(c, p.tr("Check your network and installation permissions, then retry. Signature failures are never bypassed.")).Wrap().FontSize(12)
	}
	switch {
	case state.Checking:
		ui.Text(c, p.tr("Checking for updates...")).Wrap()
	case state.Installing:
		ui.Text(c, p.tr("Installing update. New chat responses are temporarily paused.")).Wrap()
		if state.Total > 0 {
			ui.Text(c, fmt.Sprintf("%.0f%% (%d / %d MB)", float64(state.Downloaded)*100/float64(state.Total), state.Downloaded/(1024*1024), state.Total/(1024*1024))).FontSize(12)
		}
	case state.RequestedVersion != "" && !state.Installed:
		ui.Text(c, p.tr("Update queued. Waiting for all chats to finish.")).Wrap()
	case state.Installed:
		if p.updatePreferences.AutomaticInstalls || state.RequestedRestart {
			ui.Text(c, p.tr("Update installed. The app will restart automatically when no chats are running.")).Wrap()
		} else {
			ui.Text(c, p.tr("Update installed. Restart when all chats have finished, or use it on the next launch.")).Wrap()
		}
	case state.Version != "":
		ui.Text(c, p.tr("Update {version} is available.", "version", state.Version)).Bold()
	case !state.LastCheck.IsZero():
		ui.Text(c, p.tr("You are up to date.")).Wrap()
	}
	busy := state.Checking || state.Installing || state.RequestedVersion != ""
	ui.Row(c).Gap(10).Children(func() {
		if ui.Button(c, p.tr("Check for updates")).Disabled(busy || state.Installed).Clicked() {
			go p.updates.Check()
		}
		if state.Version != "" && !state.Installed {
			if ui.PrimaryButton(c, p.tr("Install update")).Disabled(busy).Clicked() {
				go p.updates.Install()
			}
		}
		if state.Installed {
			if ui.PrimaryButton(c, p.tr("Restart to update")).Disabled(p.updateRelease != nil).Clicked() {
				_ = p.restartForUpdate()
			}
		}
	})
	previous := p.updatePreferences
	ui.Checkbox(c, &p.updatePreferences.AutomaticChecks, p.tr("Automatically check for updates"))
	intervals := []int{30, 60, 360, 720, 1440}
	labels := []string{p.tr("30 minutes"), p.tr("1 hour"), p.tr("6 hours"), p.tr("12 hours"), p.tr("24 hours")}
	selected := labels[3]
	for i, interval := range intervals {
		if interval == p.updatePreferences.CheckIntervalMinutes {
			selected = labels[i]
		}
	}
	oldInterval := selected
	ui.Select(c, &selected, labels).Label(p.tr("Check interval")).Disabled(!p.updatePreferences.AutomaticChecks)
	if selected != oldInterval {
		for i, label := range labels {
			if selected == label {
				p.updatePreferences.CheckIntervalMinutes = intervals[i]
			}
		}
	}
	ui.Checkbox(c, &p.updatePreferences.AutomaticInstalls, p.tr("Automatically install updates and restart when no chats are running"))
	if previous != p.updatePreferences {
		if err := p.service.Store.SaveUpdatePreferences(p.updatePreferences); err != nil {
			p.updatePreferences = previous
			p.message = err.Error()
		}
	}
	if state.Notes != "" {
		ui.Text(c, p.tr("Release notes")).Bold()
		ui.Text(c, state.Notes).Wrap().FontSize(13)
	}
	p.aboutRepository(c)
}

func (p *panel) aboutRepository(c *ui.Context) {
	ui.Text(c, p.tr("GitHub repository")).Bold()
	if ui.Button(c, "GitHub - LarchLiu/spool").Clicked() {
		p.openChatLink("https://github.com/LarchLiu/spool")
	}
}

// Runs on the UI thread, including while the main window is hidden.
func (p *panel) autoRestartForUpdate() {
	if p.quitting || p.updateRelease != nil {
		return
	}
	// Recheck the saved preference after dispatch, not the UI's cached copy.
	preferences, err := p.service.Store.UpdatePreferences()
	if err != nil || !preferences.AutomaticInstalls {
		return
	}
	_ = p.restartForUpdate()
}

func (p *panel) restartForUpdate() error {
	return p.restartForUpdateWith(p.updates.PrepareRestart)
}

func (p *panel) restartForUpdateWith(prepare func() (func(), error)) error {
	if p.updateRelease != nil {
		return fmt.Errorf("update restart is already in progress")
	}
	release, err := prepare()
	if err != nil {
		return err
	}
	if p.updateDiagnostics != nil {
		if err := p.updateDiagnostics.RequestRestart(p.updates.State().Version); err != nil {
			release()
			p.updates.RestartFailed(err)
			return err
		}
	}
	p.updateRelease = release
	if p.updateRelaunch != nil {
		p.updateRelaunch()
	} else {
		mygo.App.Relaunch()
	}
	return nil
}
