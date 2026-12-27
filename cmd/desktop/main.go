package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/ja"
	_ "github.com/egoist/mygo/locales/zh-Hans"
	"github.com/egoist/mygo/ui"

	"spool"
	"spool/android/transport/spoolnet"
	"spool/internal/adbbridge"
	"spool/internal/appupdate"
	"spool/internal/diagnostics"
	chatmodel "spool/internal/model"
	"spool/internal/workspace"
)

type panel struct {
	service                *workspace.Service
	window                 *mygo.Window
	windowChrome           windowChrome
	typography             *desktopTypographyHost
	appearance             *desktopAppearanceHost
	themeLibrary           *desktopThemeLibraryHost
	chatView               *mygo.WebView
	chatPresentedView      *mygo.WebView
	chatURL                string
	chatFailed             bool
	chatLoaded             bool
	chatStarting           bool
	fileAccessPending      bool
	attachmentDropPending  bool
	screenshotCancel       context.CancelFunc
	screenshotSourceWindow *mygo.Window
	screenshotDone         <-chan struct{}
	screenshotAuthorizing  bool
	screenshotWindows      []*mygo.Window
	screenshotEditor       *screenshotEditorSession
	attachmentDragView     *mygo.WebView
	attachmentDrag         desktopAttachmentDrag
	settingsView           *mygo.WebView
	settingsFailed         bool
	devFrontend            *desktopDevFrontend
	servers                desktopServers
	serversPath            string
	serverGateway          *desktopServerGateway
	serverChats            map[string]*desktopServerChat
	serverSessions         map[string]*mygo.Session
	sessionsEphemeral      bool
	smokeSession           *mygo.Session
	personalizationSmoke   bool
	serverTabTransition    *desktopTabTransition
	chatGeneration         uint64
	serverNetworks         *desktopServerNetworks
	serverDialog           *mygo.WebView
	serverDialogID         string
	serverDialogGeneration uint64
	serverDialogRequested  bool
	serverDialogOpen       bool
	serverDialogFailed     bool
	serverDialogHeight     float32
	serverPairing          *spoolnet.PairingSession
	quitting               bool
	quittingAtomic         atomic.Bool
	meetingRecorder        *desktopMeetingRecorder
	quitWaiting            bool
	systemSessionEnding    bool
	backgroundActivity     desktopBackgroundActivity
	tray                   *mygo.Tray
	logo                   *ui.Bitmap
	preferences            workspace.UIPreferences
	startup                desktopLoginItem
	startupState           desktopStartupState
	appliedPreferences     workspace.UIPreferences
	tab                    string
	message                string
	busy                   bool
	settings               workspace.Settings
	port, idle             string
	historyCache           string
	serviceFieldFocus      map[string]bool
	serviceFieldCommit     func()
	webAdvanced            bool
	users                  []workspace.User
	projects               []workspace.Project
	agents                 []workspace.AgentInfo
	status                 workspace.ServiceStatus
	user                   workspace.UserInput
	project                workspace.Project
	issueInterval          string
	issueLabel             string
	github                 githubCLICheck
	githubPath             string
	projectGit             githubRepositoryCheck
	directoryPicker        directoryPicker
	members                map[string]bool
	agentPaths             map[chatmodel.Backend]string
	agentEnabled           map[chatmodel.Backend]bool
	agentCleanupAccepted   map[chatmodel.Backend]bool
	updates                *appupdate.Controller
	updatePreferences      workspace.UpdatePreferences
	updateRelease          func()
	updateRelaunch         func()
	updateDiagnostics      *appupdate.Diagnostics
	runtimeDiagnostics     *diagnostics.Session
	notificationEvents     *workspace.DesktopNotificationSubscription
	notificationsEnabled   bool
	notificationsSupported bool
	notificationSession    [32]byte
	notificationReader     desktopNotificationReader
	notificationRevision   uint64
	notificationRefresh    bool
	pendingNotification    *notificationTarget
	localNotificationIDs   desktopNotificationIDs
	sessionNotifications   []sessionNotification
	notificationShow       func(mygo.NotificationOptions) error
	notificationClear      func()
	notificationRemove     func(string)
	notificationCookies    func(string) ([]mygo.Cookie, error)
	notificationFocused    func() bool
	notificationChat       string
	federation             desktopFederation
}

func main() {
	if diagnostics.RunCrashMonitor() {
		return
	}
	if err := runDesktop(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func runDesktop() (runErr error) {
	// MyGo regenerates bindings before every dev rebuild, even while the old
	// app owns the database. Generation must not start services or acquire locks.
	if os.Getenv("MYGO_GENERATE") != "" {
		mygo.BindAs("DesktopSettings", &desktopSettings{})
		mygo.BindAs("DesktopServers", &desktopServerSettings{})
		mygo.BindAs("DesktopScreenshot", &desktopScreenshot{})
		return mygo.App.Run()
	}
	development := mygo.IsDev()
	root := flag.String("data-dir", workspace.DefaultDataDir(development), "Data directory (database in db/spool.sqlite)")
	smoke := flag.String("release-smoke", "", "Probe the packaged desktop using fresh temporary data; write a JSON report")
	personalizationSmoke := flag.Bool("personalization-smoke", false, "Run only the opt-in personalization probe; requires --release-smoke")
	smokeHistoryPath := flag.String("smoke-release-history", "", "ReleaseHistory JSON fixture for --release-smoke screenshots only")
	flag.Parse()
	if err := validatePersonalizationSmoke(*smoke, *personalizationSmoke, *smokeHistoryPath); err != nil {
		return err
	}
	var smokeHistory *appupdate.ReleaseHistory
	if *smokeHistoryPath != "" {
		if *smoke == "" {
			return fmt.Errorf("--smoke-release-history requires --release-smoke")
		}
		var err error
		smokeHistory, err = loadSmokeReleaseHistory(*smokeHistoryPath)
		if err != nil {
			return err
		}
	}
	if *smoke != "" {
		temporary, err := smokeData()
		if err != nil {
			return err
		}
		defer os.RemoveAll(temporary)
		defer func() {
			if data, e := os.ReadFile(filepath.Join(temporary, "log", "update.log")); e == nil {
				_ = os.WriteFile(*smoke+".log", data, 0o600)
			}
		}()
		*root = temporary
	}
	mygo.App.SetName("Spool")
	if development {
		mygo.App.SetName("Spool Dev")
	}
	if *smoke != "" {
		mygo.App.SetName("Spool Smoke")
		mygo.App.SetPath(mygo.PathUserData, filepath.Join(*root, "native"))
	}
	mygo.App.SetLanguages("en", "zh-CN", "ja")
	if *smoke == "" && !mygo.App.RequestSingleInstanceLock() {
		log.Print("Spool is already running; focusing the existing desktop instance")
		return nil
	}
	logs, logErr := diagnostics.Start(*root, "desktop", mygo.App.Version(), development)
	if logErr != nil {
		log.Printf("event=file_logging_unavailable error=%q", logErr)
	}
	defer func() {
		if runErr != nil {
			log.Printf("event=desktop_failed error=%q", runErr)
		}
		if logs != nil {
			_ = logs.Close()
		}
	}()
	mygo.Intercept(desktopIPCDiagnostics(log.Default()))
	if signedUpdatesError != nil {
		log.Printf("Signed updates disabled: %v", signedUpdatesError)
	}
	updateLog, err := appupdate.OpenDiagnostics(*root, mygo.App.Version())
	if err != nil {
		log.Printf("Update diagnostics unavailable: %v", err)
	}
	defer func() {
		if runErr != nil && updateLog != nil {
			_ = updateLog.Record("startup_failed", mygo.App.Version(), runErr)
		}
	}()
	service, err := workspace.OpenService(*root)
	if err != nil {
		if updateLog != nil {
			_ = updateLog.Record("startup_failed", mygo.App.Version(), err)
		}
		if *smoke != "" {
			return err
		}
		return showStartupFailure(*root, err, logs)
	}
	defer service.Close()
	devURL := os.Getenv("MYGO_DEV_URL")
	if *smoke != "" {
		devURL = ""
	}
	devFrontend, err := startDesktopDevFrontend(development, devURL, service.LocalWebURL)
	if err != nil {
		return err
	}
	defer devFrontend.close()
	p := &panel{service: service, devFrontend: devFrontend, sessionsEphemeral: *smoke != "", tab: "Service", project: workspace.Project{AllowExternalFiles: true}, members: map[string]bool{}, agentPaths: map[chatmodel.Backend]string{}, agentEnabled: map[chatmodel.Backend]bool{}}
	if *smoke != "" {
		p.isolateSmokeStartup()
		p.personalizationSmoke = *personalizationSmoke
	}
	if err = p.prepareDesktopServers(); err != nil {
		return err
	}
	defer p.serverGateway.close()
	defer p.serverNetworks.close()
	if desktopMeetingCaptureSupported() {
		p.meetingRecorder, err = newDesktopMeetingRecorder(filepath.Join(service.Store.Root(), "meeting-recordings"))
		if err != nil {
			log.Print("event=desktop_meeting_recorder_unavailable")
		} else {
			defer func() {
				// 系统结束时 OnQuit 已完成有界等待，不能在这里再无限等待。
				if !p.systemSessionEnding {
					p.meetingRecorder.shutdown()
				}
			}()
		}
	}
	if *smoke != "" {
		// Release probes must not change the installed app's Notification Center.
		p.notificationClear = func() {}
		p.notificationRemove = func(string) {}
	}
	githubContext, cancelGitHub := context.WithCancel(context.Background())
	defer cancelGitHub()
	p.github.ctx = githubContext
	p.updateDiagnostics = updateLog
	p.runtimeDiagnostics = logs
	p.logo, err = ui.DecodeBitmap(spool.AppIcon())
	if err != nil {
		return err
	}
	p.load()
	p.typography, err = newDesktopTypographyHost(service.Store, func(fn func()) { p.window.Update(fn) }, p.broadcastDesktopTypography)
	if err != nil {
		return err
	}
	p.appearance, err = newDesktopAppearanceHost(service.Store, func(fn func()) { p.window.Update(fn) }, p.broadcastDesktopAppearancePreferences)
	if err != nil {
		return err
	}
	p.themeLibrary = newDesktopThemeLibraryHost(service.Store, func(fn func()) { p.window.Update(fn) }, p.broadcastDesktopThemeLibrary)
	p.initUpdates()
	assets, err := settingsAssets()
	if err != nil {
		return err
	}
	if err := mygo.Protocol.Handle("mygo", assets); err != nil {
		return err
	}
	mygo.BindAs("DesktopSettings", &desktopSettings{panel: p})
	mygo.BindAs("DesktopServers", &desktopServerSettings{panel: p})
	mygo.BindAs("DesktopScreenshot", &desktopScreenshot{panel: p})
	mygo.Theme.SetSource(mygo.ThemeSource(p.preferences.Theme))
	p.startOnLaunch()
	done := make(chan struct{})
	smokeResult := make(chan error, 1)
	var shutdownErr error
	mygo.App.OnQuit(func() {
		p.finishMeetingShutdown()
		if p.screenshotCancel != nil {
			p.closeScreenshotWindows()
			p.screenshotCancel()
			// A normal quit has already awaited this off the UI thread. OS
			// session termination cannot defer quit or wait for native UI cleanup.
			if !p.screenshotAuthorizing {
				<-p.screenshotDone
			}
		}
		if p.notificationEvents != nil {
			p.notificationEvents.Close()
		}
		p.updateLog("shutdown_started", "", nil)
		cancelGitHub()
		close(done)
		p.updates.Close()
		for _, chat := range p.serverChats {
			chat.downloads.close()
		}
		devFrontend.close()
		p.serverGateway.close()
		if p.serverPairing != nil {
			p.serverPairing.Close()
		}
		p.serverNetworks.close()
		// MyGo relaunches after OnQuit, before main's deferred cleanup.
		if err := service.Close(); err != nil {
			shutdownErr = err
			p.updateLog("shutdown_failed", "", err)
		} else {
			p.updateLog("shutdown_completed", "", nil)
		}
		if p.updateRelease != nil {
			p.updateRelease()
		}
		p.backgroundActivity.close()
	})
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		if p.updates.State().Installing && !e.SessionEnding {
			e.PreventDefault()
			p.showUpdates()
			p.message = "Wait for the update to finish before quitting."
			return
		}
		p.prepareDesktopQuit(e, mygo.RunOnMain, mygo.App.Quit, func() { mygo.App.Relaunch() })
	})
	mygo.App.OnNotificationClick(p.openSystemNotification)
	mygo.App.WhenReady(func() {
		p.applyPresentation()
		mygo.App.OnLocaleChanged(func(string) { p.updateNativeLabels() })
		opts := mygo.WindowOptions{Title: p.windowTitle(), Width: 1280, Height: 860, MinWidth: 480, MinHeight: 580, StateKey: "main", Content: ui.View(p.view), Page: mygo.PageOptions{Session: p.smokeSession}}
		configureWindowChrome(&opts, runtime.GOOS)
		p.window = mygo.NewWindow(opts)
		p.window.OnFileDrop(p.receiveAttachmentDrop)
		p.notificationsSupported = mygo.NotificationsSupported()
		p.configureAdminHost()
		if runtime.GOOS == "darwin" && p.notificationsSupported {
			// 接收新事件前先清除先前运行留下的标题。MyGo 独立捕获启动点击的 ID，
			// 不依赖通知列表，OnNotificationClick 仍可处理该点击。
			p.clearSystemNotifications()
		}
		p.notificationEvents = service.SubscribeDesktopNotifications()
		p.watchDesktopNotifications(done)
		p.setDesktopNotificationFocused(p.window.IsFocused())
		watchDesktopPresentationWindow(p.window, p.refreshDesktopTypography)
		p.window.OnFocus(func() {
			p.setDesktopNotificationFocused(true)
			p.restoreDesktopFocus()
			if p.tab == "Appearance" {
				p.refreshStartupAsync()
			}
		})
		p.window.OnRestore(func() {
			p.restoreDesktopFocus()
		})
		p.window.OnBlur(func() {
			p.clearAttachmentDrag()
			p.setDesktopNotificationFocused(false)
		})
		p.window.OnHide(func() {
			p.clearAttachmentDrag()
			p.setDesktopNotificationFocused(false)
		})
		mygo.Theme.OnUpdated(p.broadcastDesktopAppearance)
		if err := p.loadSettingsView(); err != nil {
			p.settingsFailed = true
			p.message = err.Error()
			log.Printf("event=desktop_settings_failed error=%q", err)
		}
		p.prepareServerDialog()
		p.refreshDesktopNotificationSession()
		// 等待互信来源验证或来源账号已不匹配时，仍正常打开上次的聊天界面。
		if p.tab == "Chat" {
			p.openChat()
		}
		p.connectEnabledDesktopServers()
		p.resumePendingNotification()
		p.refreshBackgroundActivity()
		p.refreshGitHubCLI()
		p.window.OnClose(func(e *mygo.CloseEvent) {
			if !p.quitting {
				e.PreventDefault()
				p.window.Hide()
				mygo.App.Dock.Hide()
			}
		})
		mygo.App.OnSecondInstance(func([]string, string) { p.activateMainWindowIfNotCapturing() })
		mygo.App.OnActivate(func(visible bool) {
			if !visible {
				p.activateMainWindowIfNotCapturing()
			}
		})
		var e error
		p.tray, e = mygo.NewTray(mygo.TrayOptions{Icon: spool.TrayIcon(), IconIsTemplate: false, ToolTip: "Spool · " + p.tr("Web service"), Menu: p.trayMenu()})
		if e != nil {
			p.message = p.tr("Tray unavailable") + ": " + e.Error()
			log.Printf("event=tray_creation_failed error=%q", e)
		} else {
			configureTrayPrimaryClick(p.tray, runtime.GOOS, p.activateMainWindowIfNotCapturing)
		}
		go func() {
			p.window.Update(func() {
				log.Print("event=desktop_ready")
				if updateLog != nil {
					if e := updateLog.Ready(); e != nil {
						p.message = e.Error()
						log.Print(e)
					}
				}
			})
		}()
		if *smoke == "" {
			p.updates.Start()
		} else {
			p.window.Show()
			if p.personalizationSmoke {
				go p.smokePersonalization(*smoke, smokeResult)
			} else {
				go p.smoke(*smoke, smokeResult, smokeHistory)
			}
		}

		go func() {
			ticker := time.NewTicker(3 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-ticker.C:
					status := service.Status()
					agents, _ := service.Store.Agents()
					projects, _ := service.Store.Projects()
					p.window.Update(func() {
						p.status, p.agents, p.projects = status, agents, projects
						p.refreshBackgroundActivity()
						p.sendUpdateAvailability(p.chatView)
						p.checkDesktopServerHealth()
						p.advanceDesktopFederation()
					})
				}
			}

		}()
	})
	if err = mygo.App.Run(); err != nil {
		return err
	}
	if *smoke != "" {
		if shutdownErr != nil {
			return shutdownErr
		}
		select {
		case err = <-smokeResult:
			return err
		default:
			return fmt.Errorf("desktop exited before the release probe completed")
		}
	}
	return nil
}
func (p *panel) load() {
	p.preferences, _ = p.service.Store.UIPreferences("")
	if enabled, err := p.service.Store.DesktopNotificationsEnabled(); err == nil && enabled != p.notificationsEnabled {
		if p.window == nil {
			p.notificationsEnabled = enabled
		} else {
			p.applyDesktopNotificationsPreference(enabled)
		}
	}
	p.settings, _ = p.service.Store.Settings()
	p.sendDesktopServers()
	p.port = strconv.Itoa(p.settings.Port)
	p.idle = strconv.Itoa(p.settings.IdleMinutes)
	p.historyCache = strconv.Itoa(p.settings.HistoryCacheMiB)
	p.users, _ = p.service.Store.Users()
	p.projects, _ = p.service.Store.Projects()
	p.agents, _ = p.service.Store.Agents()
	p.status = p.service.Status()
	p.refreshBackgroundActivity()
	p.updatePreferences, _ = p.service.Store.UpdatePreferences()
	p.githubPath, _ = p.service.Store.GitHubCLIPath()
	for _, a := range p.agents {
		p.agentPaths[a.Backend] = a.Executable
		p.agentEnabled[a.Backend] = a.Enabled
	}
}
func (p *panel) action(fn func() error) {
	if p.busy {
		return
	}
	p.flushServiceSetting()
	p.busy = true
	p.message = "Working…"
	go func() {
		err := fn()
		if err != nil {
			log.Printf("event=desktop_action_failed error=%q", err)
		}
		p.window.Update(func() {
			p.busy = false
			if err != nil {
				p.message = err.Error()
			} else {
				p.message = "Saved"
				p.load()
				p.applyPresentation()
			}
		})
	}()
}
func (p *panel) view(c *ui.Context) {
	if p.attachmentDragView != nil && (p.tab != "Chat" || p.serverDialogOpen ||
		p.chatView != p.attachmentDragView || p.chatPresentedView != p.attachmentDragView) {
		p.clearAttachmentDrag()
	}
	if p.serverDialogRequested && !p.serverDialogOpen && p.serverDialog != nil {
		// Give the editor its measured size behind the workspace so its first
		// native backing frame is ready before the modal is revealed.
		width, height := c.Size()
		w, h := p.serverDialogSize(width, height)
		c.Key("preparing-server-settings")
		ui.WebView(c, p.serverDialog).Absolute().Left((width-w)/2).Top((height-h)/2).Size(w, h)
	}
	p.mainContent(c)
	p.webPanelContent(c)
	p.serverDialogContent(c)
}

func (p *panel) mainContent(c *ui.Context) {
	if p.tab == "Chat" {
		p.syncWindowChrome(c.TitleBar())
		if p.settingsView != nil && !p.settingsFailed {
			// Size the preloaded settings page behind chat. An unplaced WebView
			// has a zero viewport, so revealing it would briefly show the narrow
			// sidebar before WebKit paints the full window layout.
			ui.Box(c).Fill().Children(func() {
				c.Key("preloaded-settings")
				ui.WebView(c, p.settingsView).Absolute().Top(0).Right(0).Bottom(0).Left(0).Disabled(true)
				c.Key("chat-content")
				ui.Box(c).Absolute().Top(0).Right(0).Bottom(0).Left(0).Background(c.Theme().Background).Children(func() {
					p.chatContent(c)
				})
			})
		} else {
			p.chatContent(c)
		}
		return
	}
	p.syncWindowChrome(c.TitleBar())
	if p.settingsView != nil && !p.settingsFailed {
		ui.WebView(c, p.settingsView).Fill()
		return
	}
	ui.Row(c).Fill().Children(func() {
		ui.Column(c).Width(176).FillHeight().Padding(22).Gap(10).Children(func() {
			if p.logo != nil {
				ui.Image(c, p.logo).Size(36, 36)
			}
			ui.Text(c, "Spool").Bold().FontSize(16)
			ui.Text(c, p.tr("Control Center")).FontSize(12)
			for _, tab := range []string{"Chat", "Service", "Server trust", "People", "Projects", "Agents", "Online", "Appearance", "Network", "About"} {
				c.Key("tab-" + tab)
				button := ui.Button
				if p.tab == tab {
					button = ui.PrimaryButton
				}
				if button(c, p.tr(settingsSectionLabel(tab))).FillWidth().Clicked() {
					if tab == "Chat" {
						p.openChat()
					} else {
						p.selectTab(tab)
					}
				}
			}
			ui.Text(c, p.tr("Local agent workspace")).Wrap().FontSize(11)
		})
		ui.Scroll(c).Fill().Children(func() {
			ui.Column(c).FillWidth().Padding(28).Gap(16).Children(func() {
				ui.Text(c, p.tr(settingsSectionLabel(p.tab))).Bold().FontSize(27)
				if p.message != "" {
					ui.Text(c, p.tr(p.message)).Wrap().FontSize(12)
				}
				if state := p.updates.State(); state.Version != "" && p.tab != "About" {
					ui.Text(c, p.tr("Update {version} is available.", "version", state.Version)).Wrap().FontSize(12)
					if state.Error != "" {
						ui.Text(c, p.tr(state.Error)).Wrap().FontSize(12)
					}
				}
				switch p.tab {
				case "Service":
					p.serviceView(c)
				case "Server trust":
					ui.Text(c, p.tr("Server trust requires the settings WebView. Use the spool-server federation CLI when the service is stopped.")).Wrap()
				case "People":
					p.peopleView(c)
				case "Projects":
					p.projectView(c)
				case "Agents":
					p.agentView(c)
				case "Online":
					p.onlineView(c)
				case "Network":
					p.networkView(c)
				case "Appearance":
					p.appearanceView(c)
				case "About":
					p.updatesView(c)
				}
			})
		})
	})
}
func (p *panel) field(c *ui.Context, label string, value *string) {
	label = p.tr(label)
	ui.Column(c).FillWidth().Gap(5).Children(func() { ui.Text(c, label).FontSize(12); ui.TextInput(c, value).FillWidth().Label(label) })
}
func (p *panel) serviceView(c *ui.Context) {
	p.serviceSettingField(c, "Server name", &p.settings.ServerName, func(settings *workspace.Settings, value string) error { settings.ServerName = value; return nil })
	status := "Stopped"
	if p.status.Running {
		status = "Running"
	}
	ui.Text(c, p.tr(status)).Bold()
	if ui.Checkbox(c, &p.settings.AutoStart, p.tr("Start Spool service on application launch")).Disabled(p.busy).Changed() {
		autoStart := p.settings.AutoStart
		p.saveServiceSetting(func(settings *workspace.Settings) error { settings.AutoStart = autoStart; return nil })
	}
	if p.status.Error != "" {
		ui.Text(c, p.status.Error).Wrap()
	}
	ui.Row(c).Gap(10).Children(func() {
		if ui.PrimaryButton(c, p.tr("Start service")).Disabled(p.busy || p.status.Running).Clicked() {
			p.action(p.service.Start)
		}
		if ui.Button(c, p.tr("Stop service")).Disabled(p.busy || !p.status.Running).Clicked() {
			p.action(p.service.Stop)
		}
	})
	p.pendingServiceChanges(c)
	if p.status.Running && p.status.Address != "" {
		ui.Row(c).Gap(8).Children(func() {
			if ui.Button(c, p.tr("Open address")).Clicked() {
				address := strings.Replace(p.status.Address, "0.0.0.0:", "127.0.0.1:", 1)
				address = strings.Replace(address, "[::]:", "[::1]:", 1)
				p.openChatLink("http://" + address)
			}
			ui.Text(c, p.status.Address).Selectable().Wrap()
		})
	}
	if ui.Checkbox(c, &p.settings.WebEnabled, p.tr("Enable Web access")).Disabled(p.busy).Changed() {
		enabled := p.settings.WebEnabled
		p.saveServiceSetting(func(settings *workspace.Settings) error { settings.WebEnabled = enabled; return nil })
	}
	allowLAN := p.settings.Host != "localhost" && !net.ParseIP(p.settings.Host).IsLoopback()
	if ui.Checkbox(c, &allowLAN, p.tr("Allow LAN access")).Disabled(p.busy || !p.settings.WebEnabled).Changed() {
		host := "127.0.0.1"
		if allowLAN {
			host = "0.0.0.0"
		}
		p.settings.Host = host
		p.saveServiceSetting(func(settings *workspace.Settings) error { settings.Host = host; return nil })
	}
	p.serviceSettingFieldWithDisabled(c, "Web port", &p.port, !p.settings.WebEnabled, func(settings *workspace.Settings, value string) (err error) {
		settings.Port, err = strconv.Atoi(value)
		return err
	})
	p.serviceSettingFieldWithDisabled(c, "Public URL", &p.settings.PublicURL, !p.settings.WebEnabled, func(settings *workspace.Settings, value string) error { settings.PublicURL = value; return nil })
	ui.Text(c, p.tr("Changes to the public HTTPS address or HTTP port are checked automatically. Apply changes to activate them; Web access is checked again after starting.")).Wrap().FontSize(12)
	detectLabel := "Detect"
	if p.status.WebDetecting {
		detectLabel = "Detecting…"
	}
	if ui.Button(c, p.tr(detectLabel)).Disabled(p.busy || p.status.WebDetecting || !p.settings.WebEnabled || !p.status.Running || strings.TrimSpace(p.settings.PublicURL) == "").Clicked() {
		address := p.settings.PublicURL
		p.action(func() error { return p.service.BeginWebProxyDetection(address) })
	}
	if check := p.status.WebProxyCheck; check != nil && check.Succeeded && check.Preflight && !p.status.WebDetecting && check.PublicURL == p.settings.PublicURL && check.Host == p.settings.Host && check.Port == p.settings.Port {
		ui.Text(c, p.tr("Preflight succeeded. Apply changes to activate this configuration.")).Wrap().FontSize(12)
	}
	if p.status.WebError != "" {
		ui.Text(c, p.tr(p.status.WebError)).Wrap().FontSize(12)
	}
	ui.Collapsible(c, p.tr("Advanced settings"), &p.webAdvanced, func() {
		if p.settings.WebDetectedOrigin == p.settings.PublicURL && p.settings.WebDetectedProxy != "" {
			ui.Text(c, p.tr("Detected proxy address")+": "+p.settings.WebDetectedProxy).Selectable().Wrap().FontSize(12)
		}
		p.serviceSettingFieldWithDisabled(c, "Web trusted proxies", &p.settings.WebTrustedProxies, !p.settings.WebEnabled, func(settings *workspace.Settings, value string) error { settings.WebTrustedProxies = value; return nil })
	})
	if p.settings.PublicURL != "" && ui.Button(c, p.tr("Open address")).Disabled(!p.settings.WebEnabled).Clicked() {
		p.openChatLink(p.settings.PublicURL)
	}
	ui.Text(c, p.tr("Remote desktop")).Bold()
	ui.Text(c, p.status.Voxl.Directory).Selectable().Wrap().FontSize(12)
	if p.status.Voxl.Application != "" {
		ui.Text(c, p.tr("Allow Voxl Helper in System Settings > Privacy & Security > Screen Recording and Accessibility. Connect again after granting access.")).Wrap().FontSize(12)
		ui.Text(c, p.status.Voxl.Application).Selectable().Wrap().FontSize(12)
	}
	ui.Text(c, p.tr("Only authorized users can connect while Spool is running. voxl starts on demand and stops when the last connection closes. Turning this off disconnects everyone.")).Wrap().FontSize(12)
	if !p.status.Voxl.Installed || p.status.Voxl.UpgradeAvailable {
		label := "Install voxl"
		if p.status.Voxl.UpgradeAvailable {
			label = "Upgrade voxl"
		}
		if ui.Button(c, p.tr(label)).Disabled(p.busy || p.status.Voxl.Installing || p.status.Voxl.Running).Clicked() {
			p.action(func() error { return p.service.BeginVoxlInstall() })
		}
	}
	if p.status.Voxl.Installed {
		enabled := p.settings.RemoteDesktopEnabled
		if ui.Checkbox(c, &enabled, p.tr("Enable remote desktop")).Disabled(p.busy || p.status.Voxl.Installing).Changed() {
			p.action(func() error { return p.service.SetRemoteDesktopEnabled(enabled) })
		}
	}
	if p.status.Voxl.Installing {
		step := p.status.Voxl.InstallStep
		if step == "" {
			step = "Installing voxl…"
		}
		ui.Text(c, p.tr(step)).Wrap()
	} else if p.status.Voxl.Running {
		ui.Text(c, p.tr("Running")).Wrap()
	} else if !p.status.Voxl.Installed && p.status.Voxl.UpgradeAvailable {
		ui.Text(c, p.tr("Upgrade required")).Wrap()
	} else if p.settings.RemoteDesktopEnabled && p.status.Running && p.status.Voxl.Installed {
		ui.Text(c, p.tr("Waiting for connection")).Wrap()
	}
	if p.status.Voxl.Error != "" {
		for _, line := range strings.Split(p.status.Voxl.Error, "\n") {
			ui.Text(c, p.tr(line)).Wrap()
		}
	}
	ui.Text(c, p.tr("ADB bridge")).Bold()
	ui.Text(c, p.tr("Authorized users can share an Android device they have with them with adb on this computer. Every agent and program running as this computer's user can then install apps on that device and control it. Turning this off disconnects every shared device.")).Wrap().FontSize(12)
	if p.status.ADB.Path == "" {
		ui.Text(c, p.tr("adb was not found on this computer. Install Android SDK Platform-Tools to use the ADB bridge.")).Wrap().FontSize(12)
	} else {
		ui.Text(c, p.status.ADB.Path).Selectable().Wrap().FontSize(12)
	}
	adbBridge := p.settings.ADBBridgeEnabled
	if ui.Checkbox(c, &adbBridge, p.tr("Enable ADB bridge")).Disabled(p.busy).Changed() {
		p.action(func() error { return p.service.SetADBBridgeEnabled(adbBridge) })
	}
	for _, device := range p.status.ADB.Devices {
		owner := device.Owner
		for _, u := range p.users {
			if u.ID == device.Owner {
				owner = u.Nickname
			}
		}
		transport := "USB"
		if device.Transport == adbbridge.TransportWireless {
			transport = p.tr("Wireless debugging")
		}
		ui.Text(c, device.Serial+" · "+transport+" · "+owner).Selectable().Wrap().FontSize(12)
	}
	ui.Text(c, "SQLite · "+p.service.Store.DatabasePath()).Wrap().FontSize(12)
	if p.runtimeDiagnostics != nil {
		ui.Text(c, p.tr("Application log")+": "+p.runtimeDiagnostics.Path).Selectable().Wrap().FontSize(12)
		if ui.Button(c, p.tr("Show application log")).Clicked() {
			mygo.Shell.ShowItemInFolder(p.runtimeDiagnostics.Path)
		}
		if p.runtimeDiagnostics.PreviousCrashPath != "" {
			ui.Text(c, p.tr("A previous crash report is available.")).Wrap()
			if ui.Button(c, p.tr("Show crash report")).Clicked() {
				mygo.Shell.ShowItemInFolder(p.runtimeDiagnostics.PreviousCrashPath)
			}
		}
	}
}

func (p *panel) runtimeSettingsView(c *ui.Context) {
	ui.Text(c, p.tr("Runtime")).Bold()
	p.serviceSettingField(c, "Release completed agents after idle minutes", &p.idle, func(settings *workspace.Settings, value string) (err error) {
		settings.IdleMinutes, err = strconv.Atoi(value)
		return err
	})
	ui.Text(c, p.tr("Changes apply immediately without restarting services or interrupting active tasks.")).Wrap().FontSize(12)
	p.serviceSettingField(c, "History cache size (MiB)", &p.historyCache, func(settings *workspace.Settings, value string) (err error) {
		settings.HistoryCacheMiB, err = strconv.Atoi(value)
		return err
	})
	ui.Text(c, p.tr("Shared by all chats. Changes are saved automatically and apply immediately. A larger session is kept whole; history is never truncated.")).Wrap().FontSize(12)
	p.pendingServiceChanges(c)
}

func (p *panel) networkView(c *ui.Context) {
	if ui.Checkbox(c, &p.settings.ProxyEnabled, p.tr("Enable proxy")).Disabled(p.busy).Changed() {
		enabled := p.settings.ProxyEnabled
		p.saveServiceSetting(func(settings *workspace.Settings) error { settings.ProxyEnabled = enabled; return nil })
	}
	ui.Text(c, p.tr("Allow proxies for Spool's built-in requests. Turn off to connect directly, ignoring system, custom and environment proxies.")).Wrap().FontSize(12)
	if ui.Checkbox(c, &p.settings.UseSystemProxy, p.tr("Use system proxy")).Disabled(p.busy || !p.settings.ProxyEnabled).Changed() {
		useProxy := p.settings.UseSystemProxy
		p.saveServiceSetting(func(settings *workspace.Settings) error { settings.UseSystemProxy = useProxy; return nil })
	}
	ui.Text(c, p.tr("Use macOS system HTTP/HTTPS proxies, including updates and Tailscale. Environment proxies take priority; custom settings below are ignored while this is on.")).Wrap().FontSize(12)
	customDisabled := !p.settings.ProxyEnabled || p.settings.UseSystemProxy
	p.serviceSettingFieldWithDisabled(c, "Proxy URL", &p.settings.ProxyURL, customDisabled, func(settings *workspace.Settings, value string) error { settings.ProxyURL = value; return nil })
	ui.Text(c, p.tr("Custom HTTP(S) or SOCKS5 proxy for Spool's built-in requests. Used when proxy is enabled and system proxy is off. Leave blank to inherit environment proxies.")).Wrap().FontSize(12)
	p.serviceSettingFieldWithDisabled(c, "No proxy", &p.settings.NoProxy, customDisabled, func(settings *workspace.Settings, value string) error { settings.NoProxy = value; return nil })
	ui.Text(c, p.tr("Comma-separated hosts or IP ranges that should bypass the proxy. Leave blank to inherit NO_PROXY. Loopback always connects directly.")).Wrap().FontSize(12)
	p.pendingServiceChanges(c)
}

func (p *panel) pendingServiceChanges(c *ui.Context) {
	for _, target := range p.status.PendingChanges {
		title := map[string]string{"web": "Web access", "relay": "Spool Relay", "tsnet": "Tailscale"}[target]
		ui.Text(c, p.tr(title)).Bold()
		ui.Row(c).Gap(10).Children(func() {
			if ui.Button(c, p.tr("Cancel")).Disabled(p.busy).Clicked() {
				p.action(func() error { return p.service.CancelServiceChanges(target) })
			}
			if ui.Button(c, p.tr("Apply changes")).Disabled(p.busy).Clicked() {
				p.action(func() error { return p.service.ApplyServiceChanges(target) })
			}
		})
	}
}

func (p *panel) saveServiceSetting(update func(*workspace.Settings) error) {
	// This local write must not disable the next field or reload other drafts
	// when focus moves between inputs in the native fallback.
	err := p.service.UpdateSettings(update)
	if err != nil {
		p.message = err.Error()
		return
	}
	p.message = "Saved"
	p.status = p.service.Status()
}

func (p *panel) flushServiceSetting() {
	if commit := p.serviceFieldCommit; commit != nil {
		p.serviceFieldCommit = nil
		commit()
	}
}

func (p *panel) serviceSettingField(c *ui.Context, label string, value *string, update func(*workspace.Settings, string) error) {
	p.serviceSettingFieldWithDisabled(c, label, value, false, update)
}

func (p *panel) serviceSettingFieldWithDisabled(c *ui.Context, label string, value *string, disabled bool, update func(*workspace.Settings, string) error) {
	disabled = disabled || p.busy
	if p.serviceFieldFocus == nil {
		p.serviceFieldFocus = make(map[string]bool)
	}
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, p.tr(label)).FontSize(12)
		previous := *value
		input := ui.TextInput(c, value).FillWidth().Label(p.tr(label)).Disabled(disabled)
		if !disabled && previous != *value && (label == "Web port" || label == "Public URL" || label == "Web trusted proxies") {
			if check := p.status.WebProxyCheck; check != nil {
				p.service.CancelWebProxyDetection(check.ID)
				p.status = p.service.Status()
			}
		}
		submitted := input.Submitted()
		wasFocused := p.serviceFieldFocus[label]
		p.serviceFieldFocus[label] = input.Focused()
		commit := func() {
			committed := *value
			p.saveServiceSetting(func(settings *workspace.Settings) error { return update(settings, committed) })
		}
		if !disabled && input.Focused() {
			p.serviceFieldCommit = commit
		}
		if !p.busy && (submitted || (wasFocused && !input.Focused())) {
			commit()
		}
	})
}

var remoteDesktopIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m9 10 3-3 3 3M12 7v7"/><rect x="2" y="3" width="20" height="14" rx="2"/><path d="M12 17v4M8 21h8"/></svg>`))

func (p *panel) peopleView(c *ui.Context) {
	ui.Text(c, p.tr("Accounts are created here. Web clients cannot register or administer users.")).Wrap().FontSize(12)
	ui.Column(c).Gap(8).FillWidth().Children(func() {
		if ui.Button(c, p.tr("New person")).Clicked() {
			p.user = workspace.UserInput{}
		}
		for _, u := range p.users {
			u := u
			c.Key(u.ID)
			ui.Row(c).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
				label := u.Nickname
				if u.SourceServerID != "" {
					label += " · " + p.tr("Federated sign-in")
				}
				if u.Disabled {
					label += " (" + p.tr("Disabled") + ")"
				}
				if ui.Button(c, label).FillWidth().Clicked() {
					p.user = workspace.UserInput{ID: u.ID, Username: u.Username, Nickname: u.Nickname, Disabled: u.Disabled, RemoteDesktop: u.RemoteDesktop, ADBBridge: u.ADBBridge}
				}
				if u.RemoteDesktop {
					ui.Icon(c, remoteDesktopIcon).Size(17, 17).Label(p.tr("Remote desktop allowed")).Tooltip(p.tr("Remote desktop allowed"))
					count := p.status.RemoteDesktopConnections[u.ID]
					ui.Box(c).Size(25, 25).Radius(13).Border(1, c.Theme().Border).Center().Tooltip(p.tr("Remote connections · {count}", "count", strconv.Itoa(count))).Children(func() {
						ui.Text(c, strconv.Itoa(count)).FontSize(11)
					})
					if count > 0 && ui.Button(c, p.tr("Disconnect desktop")).Disabled(p.busy).Clicked() {
						p.action(func() error { return p.service.DisconnectRemoteDesktopUser(u.ID) })
					}
				}
			})
		}
	})
	var source string
	for _, user := range p.users {
		if user.ID == p.user.ID {
			source = user.SourceServerID
			break
		}
	}
	if source == "" {
		p.field(c, "Username", &p.user.Username)
		p.field(c, "Display name", &p.user.Nickname)
		ui.Text(c, p.tr("Password (12–72 bytes; blank keeps existing password)")).FontSize(12)
		ui.TextInput(c, &p.user.Password).Password().FillWidth().Label(p.tr("Password"))
	} else {
		ui.Text(c, p.user.Nickname).Wrap()
		ui.Text(c, p.tr("Federation source: {server}", "server", source)).Wrap().FontSize(12)
	}
	ui.Checkbox(c, &p.user.Disabled, p.tr("Disable account"))
	ui.Checkbox(c, &p.user.RemoteDesktop, p.tr("Allow remote desktop connection"))
	ui.Text(c, p.tr("Allows control of this computer's entire desktop, beyond project permissions.")).Wrap().FontSize(12)
	ui.Checkbox(c, &p.user.ADBBridge, p.tr("Allow ADB bridge"))
	ui.Text(c, p.tr("Lets this person add Android devices to this computer's adb, where every agent can use them, beyond project permissions.")).Wrap().FontSize(12)
	if ui.PrimaryButton(c, p.tr("Save person")).Disabled(p.busy).Clicked() {
		input := p.user
		if source != "" {
			input.Username, input.Nickname, input.Password = "", "", ""
		}
		p.user.Password = ""
		p.action(func() error { _, err := p.service.Store.SaveUser(input); return err })
	}
}
func (p *panel) projectView(c *ui.Context) {
	ui.Row(c).Gap(8).Children(func() {
		if ui.Button(c, p.tr("New project")).Disabled(p.directoryPicker.pending).Clicked() {
			p.project = workspace.Project{AllowExternalFiles: true, Issues: workspace.IssuesAutomation{IntervalMinutes: 60, Backend: chatmodel.BackendCodex}}
			p.issueInterval = "60"
			p.issueLabel = ""
			p.members = map[string]bool{}
		}
		for _, project := range p.projects {
			project := project
			c.Key(project.ID)
			if ui.Button(c, project.Name).Disabled(p.directoryPicker.pending).Clicked() {
				p.project = project
				p.project.MemberAccess = map[string]string{}
				for id, access := range project.MemberAccess {
					p.project.MemberAccess[id] = access
				}
				p.project.MemberOwnAccess = map[string]string{}
				for id, access := range project.MemberOwnAccess {
					p.project.MemberOwnAccess[id] = access
				}
				p.project.MemberUpload = map[string]bool{}
				for id, enabled := range project.MemberUpload {
					p.project.MemberUpload[id] = enabled
				}
				p.project.Issues.Labels = project.Issues.IssueLabels()
				p.issueLabel = ""
				p.issueInterval = strconv.Itoa(project.Issues.IntervalMinutes)
				p.members = map[string]bool{}
				for _, id := range project.Members {
					p.members[id] = true
				}
			}
		}
	})
	p.field(c, "Project name", &p.project.Name)
	p.field(c, "Local directory / agent working directory", &p.project.Path)
	if ui.Button(c, p.tr("Choose directory…")).Disabled(p.busy || p.directoryPicker.pending).Clicked() {
		p.directoryPicker.open(mygo.OpenDialogOptions{
			Parent: p.window, Title: p.tr("Project directory"),
			Directory: true, DefaultPath: p.project.Path,
		}, mygo.Dialog.Open, p.window.Update, p.applyProjectDirectory)
	}
	ui.Checkbox(c, &p.project.Archived, p.tr("Archive project (deny new access, keep history)"))
	ui.Text(c, p.tr("People allowed to use this project")).Bold()
	for _, u := range p.users {
		if u.Disabled {
			continue
		}
		c.Key("member-" + u.ID)
		checked := p.members[u.ID]
		ui.Checkbox(c, &checked, u.Nickname+" · "+u.Username)
		p.members[u.ID] = checked
		if checked {
			if p.project.MemberAccess == nil {
				p.project.MemberAccess = map[string]string{}
			}
			if p.project.MemberOwnAccess == nil {
				p.project.MemberOwnAccess = map[string]string{}
			}
			if p.project.MemberUpload == nil {
				p.project.MemberUpload = map[string]bool{}
			}
			ui.Text(c, p.tr("In-app permissions")).FontSize(12)
			ui.Row(c).Gap(8).Children(func() {
				if ui.Button(c, p.tr("Read-only")).Disabled(p.project.MemberOwnAccess[u.ID] == "read-only").Clicked() {
					p.project.MemberOwnAccess[u.ID] = "read-only"
				}
				if ui.Button(c, p.tr("Can create")).Disabled(p.project.MemberOwnAccess[u.ID] != "read-only").Clicked() {
					p.project.MemberOwnAccess[u.ID] = "create"
				}
			})
			ui.Text(c, p.tr("Shared session permissions")).FontSize(12)
			ui.Row(c).Gap(8).Children(func() {
				if ui.Button(c, p.tr("Read-only")).Disabled(p.project.MemberAccess[u.ID] == "read-only").Clicked() {
					p.project.MemberAccess[u.ID] = "read-only"
				}
				if ui.Button(c, p.tr("Can control sessions")).Disabled(p.project.MemberAccess[u.ID] != "read-only").Clicked() {
					p.project.MemberAccess[u.ID] = "control"
				}
			})
			upload := p.project.MemberUpload[u.ID]
			ui.Checkbox(c, &upload, p.tr("Allow file uploads"))
			p.project.MemberUpload[u.ID] = upload
		} else {
			delete(p.project.MemberAccess, u.ID)
			delete(p.project.MemberOwnAccess, u.ID)
			delete(p.project.MemberUpload, u.ID)
		}
	}
	ui.Text(c, p.tr("In-app permissions: read-only allows viewing existing chats; Can create also allows creating and controlling personal chats. Shared session permissions separately control other people's shared chats and shared local sessions. Assigned task permissions are unchanged.")).Wrap().FontSize(12)
	ui.Checkbox(c, &p.project.SharedChats, p.tr("Share in-app sessions"))
	ui.Checkbox(c, &p.project.SharedLocalChats, p.tr("Share local sessions"))
	ui.Checkbox(c, &p.project.AllowExternalFiles, p.tr("Allow viewing external files referenced in sessions"))
	ui.Text(c, p.tr("Members can preview and download external files referenced by the agent in chats they can access. External directories are not browsable. Agent permissions are unchanged.")).Wrap().FontSize(12)
	p.projectIssuesView(c)
	if ui.PrimaryButton(c, p.tr("Save project")).Disabled(p.busy || p.directoryPicker.pending).Clicked() {
		project := p.project
		if err := p.validateIssueEnablement(project); err != nil {
			p.message = err.Error()
			return
		}
		if project.Issues.Enabled {
			interval, err := strconv.Atoi(p.issueInterval)
			if err != nil || interval < 1 || interval > 10080 {
				p.message = p.tr("Issue interval must be between 1 and 10080 minutes")
				return
			}
			project.Issues.IntervalMinutes = interval
		}
		project.Members = nil
		for id, enabled := range p.members {
			if enabled {
				project.Members = append(project.Members, id)
			}
		}
		p.action(func() error { _, err := p.service.Store.SaveProject(project); return err })
	}
	ui.Text(c, p.tr("Choose whether each project member can only view or also control other people's shared chats.")).Wrap().FontSize(12)
	ui.Text(c, p.tr("Members share the actual directory and its filesystem permissions. A project's directory cannot change after chats exist.")).Wrap().FontSize(12)
}
func (p *panel) agentView(c *ui.Context) {
	if ui.Button(c, p.tr("Refresh installation & models")).Disabled(p.busy).Clicked() {
		p.action(func() error { return p.service.Registry.Refresh(context.Background()) })
	}
	for _, a := range p.agents {
		a := a
		c.Key(a.Backend)
		ui.Column(c).FillWidth().Gap(8).Padding(12).Children(func() {
			state := "Not installed"
			if a.Installed {
				state = "Installed"
			}
			ui.Text(c, a.Backend.Label()+" · "+p.tr(state)).Bold()
			enabled := p.agentEnabled[a.Backend]
			ui.Checkbox(c, &enabled, p.tr("Enabled"))
			p.agentEnabled[a.Backend] = enabled
			if p.agentCleanupAccepted == nil {
				p.agentCleanupAccepted = map[chatmodel.Backend]bool{}
			}
			limited := a.Cleanup == "process-group-limited" && enabled && !a.Enabled
			if limited {
				ui.Text(c, p.tr("Detached agent processes cannot be fully cleaned up.")).Wrap().FontSize(12)
				accepted := p.agentCleanupAccepted[a.Backend]
				ui.Checkbox(c, &accepted, p.tr("Enable this trusted agent with limited process cleanup?"))
				p.agentCleanupAccepted[a.Backend] = accepted
			}
			path := p.agentPaths[a.Backend]
			p.field(c, "CLI executable (blank = auto-detect)", &path)
			p.agentPaths[a.Backend] = path
			if ui.Button(c, p.tr("Save {agent}", "agent", a.Backend.Label())).Disabled(p.busy || limited && !p.agentCleanupAccepted[a.Backend]).Clicked() {
				p.action(func() error { return p.service.SaveAgent(a.Backend, enabled, path) })
			}
			ui.Text(c, a.Version).FontSize(12)
			ui.Text(c, a.ResolvedPath).Wrap().FontSize(11)
			if a.Error != "" {
				ui.Text(c, a.Error).Wrap().FontSize(12)
			}
			ui.Text(c, p.tr("{count} models · checked {time}", "count", strconv.Itoa(len(a.Catalog.Models)), "time", time.UnixMilli(a.CheckedAt).Format("15:04:05"))).FontSize(12)
			for _, m := range a.Catalog.Models {
				levels := []string{}
				for _, e := range m.Efforts {
					levels = append(levels, e.Effort)
				}
				ui.Text(c, m.DisplayName+" · "+strings.Join(levels, " / ")).Wrap().FontSize(11)
			}
		})
	}
}
func (p *panel) onlineView(c *ui.Context) {
	ui.Text(c, p.tr("{count} people connected", "count", strconv.Itoa(len(p.status.Online)))).Bold()
	for _, u := range p.status.Online {
		ui.Text(c, u.Nickname+" · "+p.tr(map[string]string{"online": "Online", "away": "Away"}[u.State])+" · "+p.tr("{count} connections", "count", strconv.Itoa(u.Devices)))
	}
}
