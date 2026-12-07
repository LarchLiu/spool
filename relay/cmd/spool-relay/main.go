package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"spool/relay"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:28080", "HTTP listen address (put a TLS reverse proxy in front)")
	adminListen := flag.String("admin-listen", "127.0.0.1:28081", "private administrative HTTP listen address")
	proxyListen := flag.String("proxy-listen", "127.0.0.1:28082", "private Caddy/Traefik integration listen address; never publish to the Internet")
	dataDir := flag.String("data-dir", "relay-data", "persistent Relay data directory")
	requireTokenFlag := flag.Bool("require-registration-token", true, "require a per-server token (defaults to RELAY_REQUIRE_REGISTRATION_TOKEN, or true when unset)")
	cert := flag.String("tls-cert", "", "optional public TLS certificate PEM")
	key := flag.String("tls-key", "", "optional public TLS key PEM")
	hosts := flag.Int("max-hosts", 100, "maximum registered Spool servers")
	connections := flag.Int("max-connections", 4096, "maximum active data connections")
	perHost := flag.Int("max-connections-per-host", 128, "maximum data connections per Spool server")
	automatic := flag.Int("automatic-registrations-per-hour", 5, "new servers one client network may enroll per hour without a token")
	fcmClientConfig := flag.String("fcm-client-config", os.Getenv("SPOOL_RELAY_FCM_CLIENT_CONFIG"), "path to the Firebase Android google-services.json file (defaults to SPOOL_RELAY_FCM_CLIENT_CONFIG)")
	flag.Parse()
	requireToken, err := registrationTokenRequired(flag.CommandLine, *requireTokenFlag, os.Getenv("RELAY_REQUIRE_REGISTRATION_TOKEN"))
	if err != nil {
		log.Fatal(err)
	}
	push, err := loadPushSender(os.Getenv("SPOOL_RELAY_FCM_CREDENTIALS"), *fcmClientConfig)
	if err != nil {
		log.Fatal(err)
	}
	broker, err := relay.NewServer(relay.ServerOptions{
		PushSender: push,
		AdminToken: os.Getenv("SPOOL_RELAY_ADMIN_TOKEN"), DataDir: *dataDir,
		AllowUnregisteredHosts: !requireToken, MaxHosts: *hosts,
		MaxConnections: *connections, MaxConnectionsPerHost: *perHost,
		AutomaticRegistrationsPerHour: *automatic,
		PublicURL:                     os.Getenv("RELAY_PUBLIC_URL"),
		TraefikToken:                  os.Getenv("RELAY_TRAEFIK_TOKEN"), TraefikResolver: os.Getenv("RELAY_TRAEFIK_RESOLVER"),
		ProxyUpstream: os.Getenv("RELAY_PROXY_UPSTREAM"),
	})
	if err != nil {
		log.Fatal(err)
	}
	if (*cert == "") != (*key == "") {
		log.Fatal("both tls-cert and tls-key are required")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	server := &http.Server{Addr: *listen, Handler: broker, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 8192}
	admin := &http.Server{Addr: *adminListen, Handler: broker.AdminHandler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	proxy := &http.Server{Addr: *proxyListen, Handler: broker.ProxyHandler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	publicListener, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	defer publicListener.Close()
	adminListener, err := net.Listen("tcp", *adminListen)
	if err != nil {
		log.Fatal(err)
	}
	go func() {
		if err := admin.Serve(adminListener); err != nil && err != http.ErrServerClosed {
			log.Printf("administrative listener failed: %v", err)
			cancel()
		}
	}()
	proxyListener, err := net.Listen("tcp", *proxyListen)
	if err != nil {
		log.Fatal(err)
	}
	go func() {
		if err := proxy.Serve(proxyListener); err != nil && err != http.ErrServerClosed {
			log.Printf("proxy integration listener failed: %v", err)
			cancel()
		}
	}()
	defer proxy.Close()
	go func() { <-ctx.Done(); broker.Close(); server.Close(); admin.Close(); proxy.Close() }()
	defer func() {
		if err := broker.Close(); err != nil {
			log.Printf("relay traffic: %v", err)
		}
	}()
	defer admin.Close()
	log.Printf("Spool relay registration: require_registration_token=%t", requireToken)
	log.Printf("Spool relay administration listening on %s", adminListener.Addr())
	log.Printf("Spool relay listening on %s", *listen)
	broker.StartProxyDetectionWhenReady()
	if *cert != "" {
		err = server.ServeTLS(publicListener, *cert, *key)
	} else {
		err = server.Serve(publicListener)
	}
	if err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func loadPushSender(credentialsPath, clientConfigPath string) (relay.PushSender, error) {
	if credentialsPath == "" {
		if clientConfigPath != "" {
			return nil, errors.New("SPOOL_RELAY_FCM_CLIENT_CONFIG requires SPOOL_RELAY_FCM_CREDENTIALS")
		}
		return nil, nil
	}
	credentials, err := os.ReadFile(credentialsPath)
	if err != nil {
		return nil, errors.New("could not read Firebase credentials")
	}
	if clientConfigPath == "" {
		return relay.NewFCMSender(context.Background(), credentials)
	}
	clientConfig, err := os.ReadFile(clientConfigPath)
	if err != nil {
		return nil, errors.New("could not read Firebase Android client configuration")
	}
	return relay.NewFCMSenderWithClientConfig(context.Background(), credentials, clientConfig)
}

func registrationTokenRequired(flags *flag.FlagSet, required bool, environment string) (bool, error) {
	explicit := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "require-registration-token" {
			explicit = true
		}
	})
	if explicit || strings.TrimSpace(environment) == "" {
		return required, nil
	}
	value, err := strconv.ParseBool(strings.TrimSpace(environment))
	if err != nil {
		return false, fmt.Errorf("RELAY_REQUIRE_REGISTRATION_TOKEN must be true or false")
	}
	return value, nil
}
