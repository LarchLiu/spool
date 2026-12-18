package workspace

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"testing"
	"time"
)

// reserveServicePort keeps the socket bound until the service takes ownership.
// Later restarts and unreserved addresses still use real net.Listen calls.
func reserveServicePort(t *testing.T, service *Service, host string) int {
	t.Helper()
	return reserveServiceListener(t, service, host).Addr().(*net.TCPAddr).Port
}

func reserveServiceListener(t *testing.T, service *Service, host string) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	// Both this cleanup and listener handoff serialize on the service lock.
	t.Cleanup(func() {
		service.mu.Lock()
		defer service.mu.Unlock()
		if listener != nil {
			_ = listener.Close()
		}
	})
	port := listener.Addr().(*net.TCPAddr).Port
	address := net.JoinHostPort(host, strconv.Itoa(port))
	service.mu.Lock()
	defer service.mu.Unlock()
	previous := service.openTCPListener
	if previous == nil {
		previous = net.Listen
	}
	service.openTCPListener = func(network, requested string) (net.Listener, error) {
		if network == "tcp" && requested == address && listener != nil {
			reserved := listener
			listener = nil
			return reserved, nil
		}
		return previous(network, requested)
	}
	return listener
}

func reserveRelayPort(t *testing.T, service *Service) int {
	t.Helper()
	return reserveServicePort(t, service, "")
}

func TestReservedServiceListenersStayBoundUntilStartup(t *testing.T) {
	for _, entry := range []string{"web", "relay"} {
		t.Run(entry, func(t *testing.T) {
			service, settings := settingsService(t)
			host := settings.Host
			if entry == "relay" {
				host = ""
			}
			reserved := reserveServiceListener(t, service, host)
			port := reserved.Addr().(*net.TCPAddr).Port
			address := net.JoinHostPort(host, strconv.Itoa(port))
			requireReserved := func() {
				t.Helper()
				if listener, err := net.Listen("tcp", address); err == nil {
					_ = listener.Close()
					t.Fatal("another listener took the reserved port")
				}
			}
			requireReserved()
			if entry == "relay" {
				t.Setenv("SPOOL_RELAY_REGISTRATION_TOKEN", "")
				broker, token := testRelayBroker(t)
				public := httptest.NewServer(broker)
				t.Cleanup(public.Close)
				settings.RelayURL, settings.RelayLANPort = public.URL, port
				if err := service.SaveSettings(settings); err != nil {
					t.Fatal(err)
				}
				if err := service.RegisterRelay(t.Context(), public.URL, token); err != nil {
					t.Fatal(err)
				}
				requireReserved() // Registration must never release the LAN socket.
				settings.RelayEnabled = true
			} else {
				settings.Port = port
			}
			if err := service.SaveSettings(settings); err != nil {
				t.Fatal(err)
			}
			if err := service.ApplyServiceChanges(entry); err != nil {
				t.Fatal("service failed to take ownership of reserved listener", err)
			}
			if entry == "relay" {
				waitTailnet(t, service, func(status ServiceStatus) bool { return status.Relay.State == "connected" })
			} else {
				requireServiceHealth(t, "http://"+address)
			}
			requireReserved()
			if err := service.Stop(); err != nil {
				t.Fatal(err)
			}
			if err := reserved.(*net.TCPListener).SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
				t.Fatal("service stop did not close its listener", err)
			}
		})
	}
}

func TestUnusedServicePortReservationIsCleanedUp(t *testing.T) {
	t.Parallel()
	var reserved net.Listener
	t.Run("unused", func(t *testing.T) {
		service, settings := settingsService(t)
		reserved = reserveServiceListener(t, service, settings.Host)
	})
	if reserved == nil {
		t.Fatal("listener reservation failed")
	}
	if err := reserved.(*net.TCPListener).SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatal("unused reservation was not closed by test cleanup", err)
	}
}

func TestServiceListenerImmediateCloseReleasesPort(t *testing.T) {
	// 单线程调度放大 Serve 尚未开始、Close 已返回的窗口，无需靠随机时序复现。
	previous := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(previous)
	service := &Service{}
	t.Cleanup(service.workers.Wait)
	for range 20 {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := listener.Addr().String()
		server := &http.Server{}
		t.Cleanup(func() { _ = server.Close(); _ = listener.Close() })
		service.serveLocked(server, listener)
		if err := server.Close(); err != nil {
			t.Fatal(err)
		}
		rebound, err := net.Listen("tcp", address)
		if err != nil {
			t.Fatalf("Close returned before releasing %s: %v", address, err)
		}
		_ = rebound.Close()
	}
}

func TestServiceListenerPreservesPrivateDesktopIdentity(t *testing.T) {
	t.Parallel()
	private, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = private.Close() })
	external, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = external.Close() })
	service := &Service{}
	server := &http.Server{
		BaseContext: privateDesktopBaseContext(private),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			isPrivate, _ := r.Context().Value(privateDesktopIngressKey{}).(bool)
			w.Header().Set("X-Private-Desktop", strconv.FormatBool(isPrivate))
			w.WriteHeader(http.StatusNoContent)
		}),
	}
	t.Cleanup(func() { _ = server.Close(); service.workers.Wait() })
	service.serveLocked(server, private)
	service.serveLocked(server, external)
	client := &http.Client{Timeout: 3 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	for _, tc := range []struct {
		listener net.Listener
		private  bool
	}{{private, true}, {external, false}} {
		response, err := client.Get("http://" + tc.listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if got := response.Header.Get("X-Private-Desktop"); got != strconv.FormatBool(tc.private) {
			t.Fatalf("private Desktop identity = %q, want %t", got, tc.private)
		}
	}
}

func TestServiceListenerClosedServerDoesNotBlockStartup(t *testing.T) {
	t.Parallel()
	service := &Service{}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	server := &http.Server{}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		service.serveLocked(server, listener)
		service.workers.Wait()
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Serve exiting before Accept blocked startup")
	}
	if err := listener.(*net.TCPListener).SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatal("failed Serve did not release its listener", err)
	}
}
