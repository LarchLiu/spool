package workspace

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"spool/internal/tailnet"
)

const tsNetAuthKeyPrefix = "tskey-auth-"

type tailnetConnection interface {
	Listener() net.Listener
	Origin() string
	Close() error
}

type tailnetOpener func(context.Context, string, tailnet.Options, func(tailnet.Status)) (tailnetConnection, error)

type tailnetLoginConnection interface {
	ReauthenticateURL(context.Context) (string, error)
	Close() error
}

type tailnetRuntime struct {
	ctx          context.Context
	cancel       context.CancelFunc
	mu           sync.Mutex
	status       tailnet.Status
	authRevision uint64
	loginURL     func(context.Context) (string, error)
	enrolling    bool
	loginOnly    bool
	settings     Settings
	ingress      *httpIngress
	dial         func(context.Context, string, string) (net.Conn, error)
}

func (r *tailnetRuntime) setLogin(login func(context.Context) (string, error)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.loginURL = login
}

func (r *tailnetRuntime) snapshot() tailnet.Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

func (r *tailnetRuntime) report(status tailnet.Status) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if status.URL == "" {
		status.URL = r.status.URL
	}
	r.status = status
}

func sameTailnetSettings(a, b Settings) bool {
	return a.TSNetEnabled == b.TSNetEnabled && (!a.TSNetEnabled || a.TSNetHostname == b.TSNetHostname && a.TSNetPort == b.TSNetPort)
}

func (s *Service) startTailnetLocked(settings Settings) {
	if s.tailnet != nil {
		s.tailnet.cancel()
		s.tailnet.ingress.close()
	}
	ctx, cancel := context.WithCancel(s.ctx)
	runtime := &tailnetRuntime{ctx: ctx, cancel: cancel, status: tailnet.Status{State: "Starting"}, settings: settings, ingress: s.newIngressLocked(), authRevision: s.tailnetAuthRevision}
	authKey := s.tailnetAuthKey
	s.tailnet = runtime
	server := s.server
	open := s.openTailnet
	if open == nil {
		open = func(ctx context.Context, root string, options tailnet.Options, report func(tailnet.Status)) (tailnetConnection, error) {
			endpoint, err := tailnet.Start(ctx, root, options, report)
			if err != nil {
				return nil, err
			}
			runtime.setLogin(endpoint.LoginURL)
			if err := endpoint.Up(ctx); err != nil {
				_ = endpoint.Close()
				return nil, err
			}
			return endpoint, nil
		}
	}
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		defer runtime.ingress.close()
		// A restart may already have returned while the old node is closing.
		// Never open two nodes against the same persistent state directory.
		s.tailnetMu.Lock()
		defer s.tailnetMu.Unlock()
		if ctx.Err() != nil {
			return
		}
		connection, err := open(ctx, s.Store.Root(), tailnet.Options{Hostname: settings.TSNetHostname, Port: settings.TSNetPort, AuthKey: authKey}, runtime.report)
		if err != nil {
			if ctx.Err() == nil {
				runtime.report(tailnet.Status{State: "Error", Error: tailnet.RedactSecrets(err.Error(), authKey)})
			}
			return
		}
		defer func() {
			if err := connection.Close(); err != nil {
				log.Printf("event=tsnet_shutdown_failed error=%q", tailnet.RedactSecrets(err.Error(), authKey))
			}
		}()
		if !s.attachTailnet(runtime, server, connection, ctx) {
			return
		}
		<-ctx.Done()
	}()
}

// RegisterTSNetAuthKey runs enrollment now, without stopping the local HTTP
// service or attaching a new ingress. Restart explicitly activates the saved
// identity later. Only one node may touch the persistent state at a time.
func (s *Service) RegisterTSNetAuthKey(ctx context.Context, key string) error {
	key = strings.TrimSpace(key)
	if err := validateTSNetAuthKey(key); err != nil || key == "" {
		return fmt.Errorf("invalid Tailscale Auth Key")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return fmt.Errorf("service is closed")
	}
	settings, err := s.Store.Settings()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if !settings.TSNetEnabled {
		s.mu.Unlock()
		return fmt.Errorf("Enable embedded Tailscale before using an Auth Key.")
	}
	if s.tailnet != nil {
		state := s.tailnet.snapshot()
		if state.State == "Registered" || state.State == "Running" && state.URL != "" {
			s.mu.Unlock()
			return fmt.Errorf("This Tailscale node is already registered. No Auth Key is required.")
		}
		if s.tailnet.enrolling && s.tailnet.ctx.Err() == nil {
			s.mu.Unlock()
			return fmt.Errorf("Tailscale registration is already in progress.")
		}
		s.tailnet.cancel()
		s.tailnet.ingress.close()
	}
	enrollCtx, cancel := context.WithCancel(s.ctx)
	stop := context.AfterFunc(ctx, cancel)
	runtime := &tailnetRuntime{ctx: enrollCtx, cancel: cancel, enrolling: true, settings: settings, status: tailnet.Status{State: "Registering"}, authRevision: s.tailnetAuthRevision}
	s.tailnet = runtime
	enroll := s.enrollTailnet
	if enroll == nil {
		enroll = tailnet.Enroll
	}
	s.workers.Add(1)
	s.mu.Unlock()
	defer s.workers.Done()
	defer cancel()
	defer stop()
	s.tailnetMu.Lock()
	defer s.tailnetMu.Unlock()
	if enrollCtx.Err() == nil {
		err = enroll(enrollCtx, s.Store.Root(), tailnet.Options{Hostname: settings.TSNetHostname, Port: settings.TSNetPort, AuthKey: key}, func(status tailnet.Status) {
			status.Error = tailnet.RedactSecrets(status.Error, key)
			if status.State != "NeedsMachineAuth" && status.State != "Error" {
				status.State = "Registering"
			}
			status.AuthURL, status.URL = "", ""
			runtime.report(status)
		})
	}
	if enrollCtx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("Tailscale registration timed out. Check network access or device approval, then retry.")
		} else {
			err = fmt.Errorf("Tailscale registration was canceled. Try again when the service is ready.")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tailnet != runtime {
		return fmt.Errorf("Tailscale registration was canceled. Try again when the service is ready.")
	}
	if err == nil {
		err = checkAdminExecution(ctx)
	}
	if err != nil {
		err = errors.New(tailnet.RedactSecrets(err.Error(), key))
		runtime.report(tailnet.Status{State: "Error", Error: err.Error()})
		return err
	}
	s.tailnetAuthKey = ""
	runtime.report(tailnet.Status{State: "Registered"})
	return nil
}

// Only locally saved routes can require an outbound node. Merely receiving a
// trust request must not bring up Tailscale or enable an HTTPS listener.
func (s *Store) federationNeedsOutboundTailnet() (bool, error) {
	var needed bool
	err := s.db.QueryRow(`SELECT EXISTS(
		SELECT 1 FROM federation_peers WHERE json_extract(config,'$.transport')='tailscale'
		UNION ALL
		SELECT 1 FROM federation_trust_routes t JOIN federation_trust_requests r ON r.id=t.request_id
		WHERE r.outgoing=1 AND r.decision='' AND r.expires_at>? AND json_extract(t.config,'$.transport')='tailscale'
	)`, time.Now().Unix()).Scan(&needed)
	return needed, err
}

func (s *Service) ensureFederationTailnetLocked(settings Settings) {
	if settings.TSNetEnabled {
		return
	}
	if runtime := s.tailnet; runtime != nil && runtime.loginOnly && runtime.ctx.Err() == nil && runtime.snapshot().State != "Error" {
		if s.app != nil && runtime.dial != nil {
			s.app.federationTailnet.Store(runtime)
		}
		return
	}
	if needed, err := s.Store.federationNeedsOutboundTailnet(); err != nil {
		log.Printf("event=federation_tailnet_routes_unavailable error=%q", err)
	} else if needed {
		s.startTailnetLoginLocked(settings)
	}
}

// EnsureFederationTailnet applies a newly saved control route without changing
// the running service's ingress configuration or forcing a new login.
func (s *Service) EnsureFederationTailnet() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed && s.app != nil {
		s.ensureFederationTailnetLocked(s.activeSettings)
	}
}

// Keep the node alive for outbound calls and browser authorization while the
// HTTPS entry is off. Publishing an ingress still requires explicit Apply.
func (s *Service) startTailnetLoginLocked(settings Settings) {
	if s.tailnet != nil {
		s.tailnet.cancel()
		s.tailnet.ingress.close()
	}
	ctx, cancel := context.WithCancel(s.ctx)
	runtime := &tailnetRuntime{ctx: ctx, cancel: cancel, loginOnly: true, settings: settings, authRevision: s.tailnetAuthRevision, status: tailnet.Status{State: "Starting"}}
	s.tailnet = runtime
	open := s.openTailnetLogin
	if open == nil {
		open = func(ctx context.Context, root string, options tailnet.Options, report func(tailnet.Status)) (tailnetLoginConnection, error) {
			return tailnet.Start(ctx, root, options, report)
		}
	}
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		s.tailnetMu.Lock()
		defer s.tailnetMu.Unlock()
		if ctx.Err() != nil {
			return
		}
		node, err := open(ctx, s.Store.Root(), tailnet.Options{Hostname: settings.TSNetHostname, Port: settings.TSNetPort}, func(status tailnet.Status) {
			if status.State == "Running" {
				status.State = "Registered"
			}
			status.URL = ""
			runtime.report(status)
		})
		if err != nil {
			if ctx.Err() == nil {
				runtime.report(tailnet.Status{State: "Error", Error: tailnet.RedactSecrets(err.Error(), "")})
			}
			return
		}
		defer node.Close()
		// 已登录的本机节点也可用于跨服出站，不必开启入站 HTTPS。
		if dialer, ok := node.(interface {
			DialContext(context.Context, string, string) (net.Conn, error)
		}); ok {
			s.mu.Lock()
			if ctx.Err() == nil && s.tailnet == runtime {
				runtime.dial = dialer.DialContext
				if s.app != nil {
					s.app.federationTailnet.Store(runtime)
				}
			}
			s.mu.Unlock()
		}
		runtime.setLogin(node.ReauthenticateURL)
		<-ctx.Done()
	}()
}

// TSNetLoginURL works while Up is still waiting for enrollment. The native
// bridge calls it on a worker, never on the UI thread or under the service lock.
func (s *Service) TSNetLoginURL(ctx context.Context) (string, error) {
	s.mu.Lock()
	runtime, authKey := s.tailnet, s.tailnetAuthKey
	if s.closed {
		s.mu.Unlock()
		return "", fmt.Errorf("service is closed")
	}
	if s.Store != nil {
		settings, err := s.Store.Settings()
		if err != nil {
			s.mu.Unlock()
			return "", err
		}
		if runtime == nil || runtime.ctx.Err() != nil || (!settings.TSNetEnabled && (!runtime.loginOnly || runtime.snapshot().State == "Error")) {
			s.startTailnetLoginLocked(settings)
			runtime = s.tailnet
		}
	}
	s.mu.Unlock()
	return tailnetRuntimeLoginURL(ctx, runtime, authKey)
}

var errAdminTailnetApplyRequired = errors.New("Tailscale runtime uses different saved hostname or port. Apply admin.settings.service.apply with target=tsnet before signing in.")

// 管理员批准针对保存的节点身份，不能静默复用另一 hostname/port 的旧节点。
func (s *Service) adminTailnetLoginRuntimeLocked(ctx context.Context, approved Settings, start bool) (*tailnetRuntime, error) {
	if s.closed || s.updating {
		return nil, errors.New("Host is stopping or updating")
	}
	if err := checkAdminExecution(ctx); err != nil {
		return nil, err
	}
	settings, err := s.Store.Settings()
	if err != nil {
		return nil, err
	}
	if settings.TSNetHostname != approved.TSNetHostname || settings.TSNetPort != approved.TSNetPort || settings.TSNetEnabled != approved.TSNetEnabled {
		return nil, errors.New("Settings changed during confirmation; read admin.settings.get and retry")
	}
	runtime := s.tailnet
	if runtime != nil && runtime.ctx.Err() == nil && (runtime.settings.TSNetHostname != settings.TSNetHostname || runtime.settings.TSNetPort != settings.TSNetPort) {
		return nil, errAdminTailnetApplyRequired
	}
	if start && (runtime == nil || runtime.ctx.Err() != nil || (!settings.TSNetEnabled && (!runtime.loginOnly || runtime.snapshot().State == "Error"))) {
		s.startTailnetLoginLocked(settings)
		runtime = s.tailnet
	}
	return runtime, nil
}

func (s *Service) checkAdminTSNetLogin(ctx context.Context, approved Settings) error {
	if !s.mu.TryLock() {
		return errors.New("Host is busy; retry with the same request_id")
	}
	defer s.mu.Unlock()
	_, err := s.adminTailnetLoginRuntimeLocked(ctx, approved, false)
	return err
}

func (s *Service) adminTSNetLoginURL(ctx context.Context, approved Settings) (string, error) {
	s.mu.Lock()
	runtime, err := s.adminTailnetLoginRuntimeLocked(ctx, approved, true)
	authKey := s.tailnetAuthKey
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	return tailnetRuntimeLoginURL(ctx, runtime, authKey)
}

func tailnetRuntimeLoginURL(ctx context.Context, runtime *tailnetRuntime, authKey string) (string, error) {
	if runtime == nil {
		return "", fmt.Errorf("Tailscale is not running. Start the service first.")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(runtime.ctx, cancel)
	defer stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if runtime.ctx.Err() != nil {
			return "", fmt.Errorf("Tailscale service was restarted or stopped. Try signing in again.")
		}
		runtime.mu.Lock()
		status, login := runtime.status, runtime.loginURL
		runtime.mu.Unlock()
		if tailnet.IsLoginURL(status.AuthURL) {
			return status.AuthURL, nil
		}
		if status.State == "Error" {
			return "", errors.New(status.Error)
		}
		if login != nil {
			address, err := login(ctx)
			if runtime.ctx.Err() != nil {
				return "", fmt.Errorf("Tailscale service was restarted or stopped. Try signing in again.")
			}
			if errors.Is(err, context.DeadlineExceeded) {
				break
			}
			if err != nil {
				return "", errors.New(tailnet.RedactSecrets(err.Error(), authKey))
			}
			if !tailnet.IsLoginURL(address) {
				return "", fmt.Errorf("Tailscale returned an invalid login link.")
			}
			return address, nil
		}
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.Canceled) {
				return "", ctx.Err()
			}
			return "", fmt.Errorf("Tailscale did not provide a login link. Check network access to Tailscale and try again, or use an Auth Key.")
		case <-ticker.C:
		}
	}
	return "", fmt.Errorf("Tailscale did not provide a login link. Check network access to Tailscale and try again, or use an Auth Key.")
}

func (s *Service) attachTailnet(runtime *tailnetRuntime, server *http.Server, connection tailnetConnection, ctx context.Context) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil || s.server != server || s.tailnet != runtime {
		return false
	}
	origin := connection.Origin()
	// TLS requests already pass the app's same-origin check against their Host.
	// Publish this ingress separately; never replace the configured proxy origin.
	if runtime.authRevision == s.tailnetAuthRevision {
		s.tailnetAuthKey = ""
	}
	if endpoint, ok := connection.(interface {
		DialContext(context.Context, string, string) (net.Conn, error)
	}); ok {
		runtime.dial = endpoint.DialContext
		s.app.federationTailnet.Store(runtime)
	}
	s.serveLocked(runtime.ingress.server, connection.Listener())
	runtime.report(tailnet.Status{State: "Running", URL: origin})
	log.Printf("Spool Tailnet HTTPS: %s (Spool account login is still required)", origin)
	return true
}

// SetTSNetAuthKey stages an enrollment key in memory, not in Settings or SQLite.
// Applying it is an explicit service start/restart, so active turns are not
// silently interrupted when the user edits credentials.
func (s *Service) SetTSNetAuthKey(key string) error {
	key = strings.TrimSpace(key)
	if err := validateTSNetAuthKey(key); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("service is closed")
	}
	if s.tailnetAuthKey != key {
		s.tailnetAuthKey = key
		s.tailnetAuthRevision++
	}
	return nil
}

func validateTSNetAuthKey(key string) error {
	if key != "" && (!strings.HasPrefix(key, tsNetAuthKeyPrefix) || len(key) <= len(tsNetAuthKeyPrefix) || len(key) > 512 || strings.ContainsAny(key, " \t\r\n")) {
		return fmt.Errorf("invalid Tailscale Auth Key")
	}
	return nil
}
