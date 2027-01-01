package workspace

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"spool/internal/adbbridge"
	"spool/internal/agent"
	"spool/internal/asr"
	chatmodel "spool/internal/model"
	"spool/internal/netproxy"
	"spool/internal/tailnet"
	"spool/internal/voxl"
	"spool/relay"
)

type Service struct {
	Store               *Store
	Registry            *Registry
	mu                  sync.Mutex
	server              *http.Server
	web                 *httpIngress
	activeSettings      Settings
	webError            string
	webProxyTransport   http.RoundTripper
	webProxyJob         *webProxyDetectionJob
	webProxyCheck       *WebProxyCheck
	openTCPListener     func(network, address string) (net.Listener, error)
	relayError          string
	app                 *App
	runner              *agent.Runner
	ctx                 context.Context
	cancel              context.CancelFunc
	workers             sync.WaitGroup
	lease               string
	lastError           string
	closed              bool
	updating            bool
	runningAddress      string
	localAddress        string
	tailnet             *tailnetRuntime
	tailnetMu           sync.Mutex
	openTailnet         tailnetOpener
	openTailnetLogin    func(context.Context, string, tailnet.Options, func(tailnet.Status)) (tailnetLoginConnection, error)
	enrollTailnet       func(context.Context, string, tailnet.Options, func(tailnet.Status)) error
	tailnetAuthKey      string
	tailnetAuthRevision uint64
	networkProxy        netproxy.Options
	networkProxyReady   bool
	networkProxyError   string
	desktop             *voxl.Manager
	asr                 *asr.Manager
	voiceStorageErr     error
	voiceReclaimPending bool
	adb                 *adbbridge.Manager
	relay               *relayRuntime
	relayRegistering    bool
	relayDevices        *relay.Devices
	descriptionCalls    map[string]*descriptionCall
	adminHost           AdminHost
	adminHostMu         sync.RWMutex
	adminPairings       map[string]adminRelayPairing

	// 递增代次，避免异步代理发现覆盖后续保存的设置。
	networkProxyRevision uint64

	adminOperationsMu       sync.Mutex
	adminOperationCalls     map[adminOperationRequestKey]*adminOperationCall
	adminOperationTerminals map[string]adminOperation
}
type ServiceStatus struct {
	Running                  bool
	RestartRequired          bool
	PendingChanges           []string
	WebError                 string
	WebDetecting             bool
	WebProxyCheck            *WebProxyCheck
	Address                  string
	Error                    string
	Online                   []PresenceUser
	TSNet                    tailnet.Status
	TSNetOutboundReady       bool
	TSNetAuthKeySet          bool
	Voxl                     voxl.Status
	ASR                      asr.Status
	RemoteDesktopConnections map[string]int
	ADB                      ADBBridgeStatus
	Relay                    RelayStatus
}

func OpenService(root string) (*Service, error) {
	return openService(root, serviceRuntime)
}

// OpenAdministration acquires the same exclusive runtime lease without probing
// provider CLIs in the background. Local one-shot commands should not start
// agents or scan native sessions just to edit saved configuration.
func OpenAdministration(root string) (*Service, error) {
	return openService(root, serviceAdministration)
}

type serviceMode int

const (
	serviceRuntime serviceMode = iota
	serviceAdministration
)

const runtimeLeaseDuration = 30 * time.Second

func openService(root string, mode serviceMode) (*Service, error) {
	store, err := OpenStore(root)
	if err != nil {
		return nil, err
	}
	return openServiceWithStore(store, mode)
}

func openServiceWithStore(store *Store, mode serviceMode) (*Service, error) {
	fail := func(e error) (*Service, error) { store.Close(); return nil, e }
	cleanupRetiredTasks, err := store.lockRetiredTaskCleanup()
	if err != nil {
		return fail(err)
	}
	if _, err = store.db.Exec(`CREATE TABLE IF NOT EXISTS runtime_lease(id INTEGER PRIMARY KEY CHECK(id=1),token TEXT NOT NULL,expires_at INTEGER NOT NULL)`); err != nil {
		return fail(err)
	}
	lease := randomToken()
	now := time.Now()
	res, err := store.db.Exec(`INSERT INTO runtime_lease VALUES(1,?,?) ON CONFLICT(id) DO UPDATE SET token=excluded.token,expires_at=excluded.expires_at WHERE expires_at<?`, lease, now.Add(runtimeLeaseDuration).UnixMilli(), now.UnixMilli())
	if err != nil {
		return fail(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fail(err)
	}
	if n != 1 {
		return fail(fmt.Errorf("this database is already managed by another running instance; after a crash wait up to 30 seconds"))
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{Store: store, Registry: NewRegistry(store), ctx: ctx, cancel: cancel, lease: lease}
	s.desktop = voxl.New(filepath.Join(store.Root(), "voxl"), func() { store.changes.publish(changeRemoteDesktop) })
	s.asr = asr.New(filepath.Join(store.Root(), "asr"), func() { store.changes.publish(changeASR) })
	// Outlives service restarts so a returning device keeps its adb serial.
	s.adb = adbbridge.New()
	settings, err := store.Settings()
	if err == nil {
		s.asr.SetEnabled(settings.ASREnabled)
		_, err = s.loadRelayRegistrationsLocked()
	}
	if err == nil {
		s.applyNetworkSettingsLocked(settings)
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	if err = store.SetInterrupted(); err != nil {
		s.Close()
		return nil, err
	}
	if _, err = store.db.Exec(`UPDATE admin_operations SET status='interrupted' WHERE status IN ('accepted','running')`); err != nil {
		s.Close()
		return nil, err
	}
	if err = s.reclaimVoiceLocked(); err != nil {
		s.Close()
		return nil, err
	}
	if cleanupRetiredTasks {
		if err = store.cleanupRetiredTasks(lease); err != nil {
			s.Close()
			return nil, err
		}
	}
	if mode == serviceRuntime {
		s.workers.Add(1)
		go func() { defer s.workers.Done(); s.Registry.Run(ctx) }()
		// 未启用系统代理时也保留事件订阅，便于稍后切换模式而无需重建服务。
		s.workers.Add(1)
		go s.watchSystemProxy(ctx)
	}
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				res, e := store.db.Exec(`UPDATE runtime_lease SET expires_at=? WHERE id=1 AND token=?`, time.Now().Add(runtimeLeaseDuration).UnixMilli(), lease)
				var affected int64
				if e == nil {
					affected, e = res.RowsAffected()
				}
				if e != nil || affected != 1 {
					s.mu.Lock()
					firstFailure := s.lastError != "database lease renewal failed; service stopped"
					s.lastError = "database lease renewal failed; service stopped"
					s.mu.Unlock()
					if firstFailure {
						log.Printf("event=database_lease_lost affected=%d error=%v", affected, e)
					}
					if err := s.Stop(); err != nil {
						log.Printf("event=service_stop_failed error=%q", err)
					}
				}
			}
		}
	}()
	return s, nil
}
func (s *Service) applyRuntimeSettingsLocked(settings Settings) {
	if s.relay != nil {
		s.relay.host.SetEgressEnabled(settings.allowsRelayEgress(s.relay.host.URL))
	}
	dshBridgeChanged := s.activeSettings.DSHMCPBridgeEnabled != settings.DSHMCPBridgeEnabled
	s.activeSettings.ADBBridgeEnabled, s.activeSettings.ASREnabled, s.activeSettings.DSHMCPBridgeEnabled = settings.ADBBridgeEnabled, settings.ASREnabled, settings.DSHMCPBridgeEnabled
	if s.app != nil {
		s.app.configMu.Lock()
		s.app.settings.ASREnabled = settings.ASREnabled
		s.app.settings.DSHMCPBridgeEnabled = settings.DSHMCPBridgeEnabled
		s.app.configMu.Unlock()
		s.app.setADBBridgeEnabled(settings.ADBBridgeEnabled)
	}
	if s.runner != nil {
		s.applyAgentIdleMinutesLocked(settings.IdleMinutes)
		s.runner.ConfigureDSHMCPBridge(settings.DSHMCPBridgeEnabled)
	}
	if dshBridgeChanged && s.Store != nil {
		s.Store.changes.publish(changeAgents)
	}
	if s.asr != nil {
		s.asr.SetEnabled(settings.ASREnabled)
		s.Store.changes.publish(changeASR)
	}
}

// SetDSHMCPBridgeEnabled 是管理员显式切换 DSH session-scoped MCP 桥接的本地管理入口。
func (s *Service) SetDSHMCPBridgeEnabled(enabled bool) error {
	return s.updateSettingsWithOptions(func(settings *Settings) error {
		settings.DSHMCPBridgeEnabled = enabled
		return nil
	}, nil, saveSettingsOptions{dshMCPBridgeSet: true})
}

func (s *Service) applyAgentIdleMinutesLocked(minutes int) {
	if s.activeSettings.IdleMinutes != minutes {
		s.runner.SetIdleTimeout(time.Duration(minutes) * time.Minute)
	}
	s.activeSettings.IdleMinutes = minutes
	s.app.configMu.Lock()
	s.app.settings.IdleMinutes = minutes
	s.app.configMu.Unlock()
}

func (s *Service) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startLocked()
}

func (s *Service) startLocked() error {
	if s.closed {
		return fmt.Errorf("service is closed")
	}
	if s.updating {
		return ErrUpdateInProgress
	}
	if s.server != nil {
		return nil
	}
	settings, err := s.Store.Settings()
	if err != nil {
		return err
	}
	return s.startWithSettingsLocked(settings)
}

func (s *Service) startWithSettingsLocked(settings Settings) error {
	s.stopWebProxyDetectionLocked()
	if err := settings.validateLocal(); err != nil {
		return err
	}
	if s.voiceReclaimPending || s.voiceStorageErr != nil {
		if err := s.reclaimVoiceLocked(); err != nil {
			return err
		}
	}
	s.applyNetworkSettingsLocked(settings)
	// The desktop keeps a stable private entry when other listeners restart.
	localListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		s.lastError = err.Error()
		return err
	}
	agents, err := s.Store.Agents()
	if err != nil {
		localListener.Close()
		return err
	}
	acpRunner, err := agent.NewACPRunner(acpProfiles(agents)...)
	if err != nil {
		localListener.Close()
		return err
	}
	runner := agent.NewRunner(agent.NewCLIRunner(), acpRunner)
	runner.ConfigureBinaries(agentBinaries(agents))
	for _, info := range agents {
		if info.Backend == chatmodel.BackendDSH {
			runner.ConfigureDSH(info.Executable, "")
		}
	}
	runner.ConfigureDSHMCPBridge(settings.DSHMCPBridgeEnabled)
	runner.SetIdleTimeout(time.Duration(settings.IdleMinutes) * time.Minute)
	app := NewApp(s.Store, runner, "", "")
	// Refresh DSH through the service-owned Host, never a second same-home process.
	for _, info := range agents {
		if info.Backend == chatmodel.BackendDSH && info.Enabled {
			if err := s.Registry.refreshDSH(s.ctx, info); err != nil {
				log.Printf("event=dsh_discovery_failed")
			}
		}
	}
	app.settings = settings
	app.configureRelayWeb(settings)
	app.desktop = s.desktop
	app.asr = s.asr
	app.voiceStorageUnavailable = s.voiceStorageErr != nil
	if s.asr != nil {
		s.asr.SetEnabled(settings.ASREnabled)
	}
	app.adb = s.adb
	app.startLocalSessionSync()
	app.startIssueScheduler(s.lease)
	app.startMeetingWorker()
	app.startFederation()
	app.adminService = s
	app.startWorkMandateRuntime(s.ctx)
	server := &http.Server{Handler: app, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 1 << 20,
		BaseContext: privateDesktopBaseContext(localListener),
	}
	s.server = server
	s.app = app
	s.runner = runner
	s.lastError = ""
	s.activeSettings = settings
	s.localAddress = localListener.Addr().String()
	s.serveLocked(server, localListener)
	if err := s.startWebLocked(settings); err != nil {
		_ = s.stopLocked()
		s.lastError = err.Error()
		return err
	}
	s.webError, s.relayError = "", ""
	if settings.RelayEnabled {
		if err := s.startRelayLocked(settings, settings); err != nil {
			s.stopLocked()
			s.lastError = err.Error()
			return err
		}
	}
	if settings.TSNetEnabled {
		s.startTailnetLocked(settings)
	} else {
		s.ensureFederationTailnetLocked(settings)
	}
	s.desktop.SetEnabled(s.ctx, settings.RemoteDesktopEnabled)
	log.Printf("event=service_started address=%q", s.runningAddress)
	s.startWebProxyDetectionLocked(settings)
	return nil
}

// ServeListener adds an ingress to the running service, sharing its App and
// shutdown lifecycle. Ownership transfers only on success; Stop closes it.
// A subsequent Start/Restart does not recreate caller-supplied listeners.
func (s *Service) ServeListener(listener net.Listener) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.server == nil {
		return fmt.Errorf("chat service is not running")
	}
	if listener == nil {
		return fmt.Errorf("listener is required")
	}
	s.serveLocked(s.server, listener)
	return nil
}

func (s *Service) listenTCPLocked(address string) (net.Listener, error) {
	listen := s.openTCPListener
	if listen == nil {
		listen = net.Listen
	}
	return listen("tcp", address)
}

// httpReadyListener 在首次 Accept 时通知调用者，此时 http.Server 已登记监听器。
// 只有登记完成后才能返回启动成功，保证紧接着的 Close 同步释放已绑定端口。
type httpReadyListener struct {
	net.Listener
	ready chan struct{}
	once  sync.Once
}

func (l *httpReadyListener) Accept() (net.Conn, error) {
	l.once.Do(func() { close(l.ready) })
	return l.Listener.Accept()
}

func (s *Service) serveLocked(server *http.Server, listener net.Listener) {
	ready := &httpReadyListener{Listener: listener, ready: make(chan struct{})}
	finished := make(chan struct{})
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		err := server.Serve(ready)
		// 提前退出时也必须解锁启动方；错误上报需要的 Service.mu 由启动方持有。
		close(finished)
		if err != nil && err != http.ErrServerClosed && !errors.Is(err, net.ErrClosed) {
			log.Printf("event=http_server_failed error=%q", err)
			s.mu.Lock()
			s.lastError = err.Error()
			s.mu.Unlock()
		}
	}()
	select {
	case <-ready.ready:
	case <-finished:
	}
}

func (s *Service) Stop() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopLocked()
}

// Restart is explicit: saving settings alone never interrupts running tasks.
func (s *Service) Restart() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.updating {
		return ErrUpdateInProgress
	}
	if err := s.stopLocked(); err != nil {
		return err
	}
	return s.startLocked()
}

func (s *Service) stopLocked() error {
	s.clearAdminPairingsLocked()
	for _, call := range s.descriptionCalls {
		call.cancel()
	}
	s.stopWebProxyDetectionLocked()
	s.webProxyCheck = nil
	if s.relay != nil {
		s.relay.close()
		s.relay = nil
	}
	if s.desktop != nil {
		s.desktop.SetEnabled(s.ctx, false)
	}
	if s.tailnet != nil {
		s.tailnet.cancel()
		s.tailnet.ingress.close()
		s.tailnet = nil
	}
	if s.server == nil {
		return nil
	}
	s.web.close()
	s.web = nil
	server, app := s.server, s.app
	s.server = nil
	s.app = nil
	s.runner = nil
	s.localAddress = ""
	_ = server.Close()
	closeErr := app.Close()
	var mandateErr error
	if closeErr == nil {
		if _, ok := app.runner.(interface{ Close() error }); ok {
			mandateErr = app.markWorkMandateHostClosed(context.Background())
		}
	}
	return errors.Join(closeErr, mandateErr, s.reclaimVoiceLocked())
}

func (s *Service) reclaimVoiceLocked() error {
	filesErr, dbErr := s.Store.reclaimQueuedVoice(s.lease)
	s.voiceReclaimPending = dbErr != nil
	if filesErr != nil && (s.voiceStorageErr == nil || filesErr.Error() != s.voiceStorageErr.Error()) {
		log.Printf("event=voice_storage_cleanup_failed error=%q", filesErr)
	}
	s.voiceStorageErr = filesErr
	if dbErr != nil {
		return fmt.Errorf("reclaim queued voice: %w", dbErr)
	}
	return nil
}

func (s *Service) Status() ServiceStatus {
	asrStatus := s.localASRStatus()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked(asrStatus)
}

func (s *Service) statusLocked(asrStatus asr.Status) ServiceStatus {
	settings, err := s.Store.Settings()
	message := s.lastError
	if err != nil {
		message = err.Error()
	}
	online := []PresenceUser{}
	connections := map[string]int{}
	if s.app != nil {
		online = s.app.presence.List(s.Store)
		connections = s.app.remoteDesktopConnections()
	}
	address := ""
	if settings.WebEnabled {
		address = settings.Address()
	}
	pending := s.pendingChangesLocked(settings)
	if s.server != nil {
		address = s.runningAddress
	}
	tailnetStatus := tailnet.Status{State: "Disabled"}
	if settings.TSNetEnabled {
		tailnetStatus.State = "Stopped"
	}
	tailnetOutboundReady := false
	if s.tailnet != nil {
		tailnetStatus = s.tailnet.snapshot()
		tailnetOutboundReady = s.tailnet.ctx.Err() == nil && s.tailnet.dial != nil &&
			(tailnetStatus.State == "Running" || s.tailnet.loginOnly && tailnetStatus.State == "Registered")
	}
	var desktopStatus voxl.Status
	if s.desktop != nil {
		desktopStatus = s.desktop.Status()
	}
	asrStatus = s.withVoiceStorageStatusLocked(asrStatus)
	relayStatus := RelayStatus{State: "disabled"}
	if settings.RelayEnabled {
		relayStatus.State = "stopped"
	}
	if s.relay != nil {
		relayStatus = s.relay.snapshot()
	}
	if s.relayError != "" {
		relayStatus.Error = s.relayError
		if s.relay == nil {
			relayStatus.State = "error"
		}
	}
	relayStatus.RegistrationTokenSet = s.relayRegistrationToken(settings.RelayURL) != ""
	relayStatus.Registered = s.relayRegisteredLocked(settings.RelayURL)
	relayStatus.Registering = s.relayRegistering
	webDetecting := s.webProxyJob != nil
	if s.app != nil {
		s.app.webProxyMu.Lock()
		webDetecting = webDetecting || s.app.webProxyProbe != nil
		s.app.webProxyMu.Unlock()
	}
	return ServiceStatus{Running: s.server != nil, RestartRequired: len(pending) > 0, PendingChanges: pending, WebError: s.webError, WebDetecting: webDetecting, WebProxyCheck: s.webProxyCheck, Address: address, Error: message, Online: online, TSNet: tailnetStatus, TSNetOutboundReady: tailnetOutboundReady, TSNetAuthKeySet: s.tailnetAuthKey != "", Voxl: desktopStatus, ASR: asrStatus, RemoteDesktopConnections: connections, ADB: s.adbBridgeStatusLocked(), Relay: relayStatus}
}
func (s *Service) WebURL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings, _ := s.Store.Settings()
	if s.app != nil {
		settings = s.app.activeSettings()
	}
	if settings.WebEnabled && settings.PublicURL != "" {
		return settings.PublicURL
	}
	if s.tailnet != nil {
		if origin := s.tailnet.snapshot().URL; origin != "" {
			return origin
		}
	}
	if !settings.WebEnabled {
		if s.relay != nil {
			if address := s.relay.snapshot().WebURL; address != "" {
				return address
			}
		}
		if s.server != nil {
			return "http://" + s.localAddress
		}
		return ""
	}
	host := settings.Host
	if host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, fmt.Sprint(settings.Port))
}

// LocalWebURL is the active service's same-origin desktop endpoint. Saved
// listener settings and a public reverse-proxy URL must not redirect it.
func (s *Service) LocalWebURL() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server == nil {
		return "", fmt.Errorf("chat service is not running")
	}
	return "http://" + s.localAddress, nil
}

func loopbackAddress(address string) string {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return ""
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return ""
	}
	if ip.IsUnspecified() {
		host = "::1"
		if ip.To4() != nil {
			host = "127.0.0.1"
		}
	} else if !ip.IsLoopback() {
		return ""
	}
	return net.JoinHostPort(host, port)
}
func (s *Service) SaveAgent(backend chatmodel.Backend, enabled bool, path string) error {
	if err := s.Store.ConfigureAgent(backend, enabled, path); err != nil {
		return err
	}
	all, err := s.Store.Agents()
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.runner != nil {
		s.runner.ConfigureBinaries(agentBinaries(all))
		for _, info := range all {
			if info.Backend == chatmodel.BackendDSH {
				s.runner.ConfigureDSH(info.Executable, "")
			}
		}
		if err = s.runner.ConfigureProfiles(acpProfiles(all)); err != nil {
			s.mu.Unlock()
			return err
		}
	}
	s.mu.Unlock()
	if err = s.Registry.Refresh(s.ctx); err != nil {
		return err
	}
	all, err = s.Store.Agents()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runner != nil {
		return s.runner.ConfigureProfiles(acpProfiles(all))
	}
	return nil
}
func (s *Service) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	err := s.Stop()
	s.workers.Wait()
	// 等执行与取消收尾结束后再做最后一次有界终态恢复，随后才能关闭数据库。
	if e := s.flushAdminOperationTerminals(context.Background()); e != nil {
		log.Printf("event=admin_operation_status_shutdown_failed")
		err = errors.Join(err, e)
	}
	_, e := s.Store.db.Exec(`DELETE FROM runtime_lease WHERE token=?`, s.lease)
	if err == nil {
		err = e
	}
	e = s.Store.Close()
	if err == nil {
		err = e
	}
	return err
}
