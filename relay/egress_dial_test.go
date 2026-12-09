package relay

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"testing"
	"time"
)

const egressTestTarget = "fcm.googleapis.com:443"

func egressLookupFixture(t *testing.T, addresses ...string) func(context.Context, string, string) ([]netip.Addr, error) {
	t.Helper()
	return func(_ context.Context, network, host string) ([]netip.Addr, error) {
		if network != "ip" || (host != "fcm.googleapis.com." && host != "oauth2.googleapis.com.") {
			t.Errorf("lookup(%q, %q): want an absolute allowlisted hostname", network, host)
		}
		out := make([]netip.Addr, 0, len(addresses))
		for _, address := range addresses {
			out = append(out, netip.MustParseAddr(address))
		}
		return out, nil
	}
}

func TestGoogleEgressDialPublicAddressesOnly(t *testing.T) {
	local := []string{
		"0.0.0.0", "0.0.0.1", "10.0.0.1", "100.64.0.1", "127.0.0.1", "169.254.169.254", "172.16.0.1", "192.168.1.1",
		"192.0.2.1", "192.88.99.1", "198.18.0.1", "198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "255.255.255.255",
		"::", "::1", "::ffff:127.0.0.1", "::ffff:8.8.8.8%eth0", "64:ff9b::a00:1", "64:ff9b:1::1", "100::1", "2001:db8::1",
		"2001::1", "2002:a00:1::1", "3fff::1", "fc00::1", "fe80::1", "fec0::1", "ff00::1", "2607:f8b0::1%eth0",
	}
	for _, selectedProxy := range []*url.URL{nil, {Scheme: "http", Host: "127.0.0.1:4567"}} {
		d := egressDialer{
			lookup: egressLookupFixture(t, local...),
			dial: func(_ context.Context, _, dst string) (net.Conn, error) {
				t.Errorf("non-public result reached the dialer: %s", dst)
				return nil, errors.New("unexpected dial")
			},
		}
		if _, err := d.dialGoogle(t.Context(), egressTestTarget, func(*url.URL) (*url.URL, error) { return selectedProxy, nil }); !errors.Is(err, errEgressAddress) {
			t.Fatalf("non-public resolution returned %v", err)
		}
	}
	var destinations []string
	d := egressDialer{
		lookup: egressLookupFixture(t, append(local, "::ffff:8.8.8.8", "8.8.8.8", "2607:f8b0::1")...),
		dial: func(_ context.Context, network, dst string) (net.Conn, error) {
			if network != "tcp" {
				t.Errorf("network = %q, want tcp", network)
			}
			destinations = append(destinations, dst)
			return nil, errors.New("fixture detail, must not escape")
		},
	}
	conn, err := d.dialGoogle(t.Context(), egressTestTarget, func(u *url.URL) (*url.URL, error) {
		if u.Scheme != "https" || u.Host != egressTestTarget {
			t.Errorf("proxy policy got %s, want original HTTPS authority", u)
		}
		return nil, nil // e.g. selected by NO_PROXY
	})
	if conn != nil || !errors.Is(err, errEgressConnect) || !reflect.DeepEqual(destinations, []string{"8.8.8.8:443", "[2607:f8b0::1]:443"}) {
		t.Fatalf("dialed %v with result %v, %v", destinations, conn, err)
	}
}

func TestGoogleEgressDialDeniesUnknownTargetAndPolicyFailure(t *testing.T) {
	// These cannot reach a lookup or dial (both intentionally nil).
	d := egressDialer{}
	if _, err := d.dialGoogle(t.Context(), "example.invalid:443", nil); !errors.Is(err, errEgressDestination) {
		t.Fatalf("unsupported destination returned %v", err)
	}
	if _, err := d.dialGoogle(t.Context(), egressTestTarget, func(*url.URL) (*url.URL, error) {
		return nil, errors.New("private proxy failure detail")
	}); !errors.Is(err, errEgressProxyPolicy) {
		t.Fatalf("failed policy returned %v", err)
	}
	if _, err := d.dialGoogle(t.Context(), egressTestTarget, func(*url.URL) (*url.URL, error) {
		return &url.URL{Scheme: "unsupported", Host: "proxy.invalid", User: url.UserPassword("fixture", "secret")}, nil
	}); !errors.Is(err, errEgressProxyPolicy) {
		t.Fatalf("unsupported proxy returned %v", err)
	}
}

func TestGoogleEgressHTTPConnect(t *testing.T) {
	for _, scheme := range []string{"http", "https"} {
		t.Run(scheme, func(t *testing.T) {
			const numericTarget = "[2607:f8b0::1]:443"
			const auth = "Basic Zml4dHVyZTpzZWNyZXQ="
			payload := bytes.Repeat([]byte("fixture"), 6000) // larger than the header read limit
			proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodConnect || r.Host != numericTarget || r.RequestURI != numericTarget || r.Header.Get("Proxy-Authorization") != auth {
					t.Error("incorrect numeric CONNECT authority or missing proxy authentication")
					http.Error(w, "invalid CONNECT request", http.StatusBadRequest)
					return
				}
				conn, _, err := http.NewResponseController(w).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.Close()
				_, _ = conn.Write(append([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"), payload...))
			}))
			proxy.Config.ErrorLog = log.New(io.Discard, "", 0)
			var roots *x509.CertPool
			if scheme == "https" {
				proxy.StartTLS()
				roots = x509.NewCertPool()
				roots.AddCert(proxy.Certificate())
			} else {
				proxy.Start()
			}
			t.Cleanup(proxy.Close)
			proxyURL, err := url.Parse(proxy.URL)
			if err != nil {
				t.Fatal(err)
			}
			proxyURL.User = url.UserPassword("fixture", "secret")
			policy := func(*url.URL) (*url.URL, error) { return proxyURL, nil }
			d := egressDialer{
				lookup: egressLookupFixture(t, "2607:f8b0::1"),
				dial: func(ctx context.Context, network, target string) (net.Conn, error) {
					if target != proxyURL.Host {
						return nil, errors.New("no direct dial permitted in proxy fixture")
					}
					return (&net.Dialer{}).DialContext(ctx, network, proxy.Listener.Addr().String())
				},
				proxyTLSRoots: roots,
			}
			conn, err := d.dialGoogle(t.Context(), egressTestTarget, policy)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			got, err := io.ReadAll(conn)
			if err != nil || !bytes.Equal(payload, got) {
				t.Fatalf("tunnel payload: read %d bytes of %d: %v", len(got), len(payload), err)
			}
			if scheme == "https" {
				// Trusted certificate, but with a different name. An adapter keeps
				// this fixture local even with a different proxy URL authority.
				proxyURL.Host = net.JoinHostPort("wrong-name.invalid", proxyURL.Port())
				if conn, err := d.dialGoogle(t.Context(), egressTestTarget, policy); !errors.Is(err, errEgressProxy) {
					if conn != nil {
						conn.Close()
					}
					t.Fatalf("proxy with mismatched certificate returned %v", err)
				}
			}
		})
	}
}

func TestGoogleEgressProxyFailureDoesNotFallBack(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "private proxy response detail", http.StatusProxyAuthRequired)
	}))
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)
	proxyURL.User = url.UserPassword("fixture", "secret")
	var attempts int
	d := egressDialer{
		lookup: egressLookupFixture(t, "8.8.8.8"),
		dial: func(ctx context.Context, network, dst string) (net.Conn, error) {
			attempts++
			if dst != proxyURL.Host {
				t.Errorf("proxy refusal caused dial to %s", dst)
				return nil, errors.New("fixture forbids direct dial")
			}
			return (&net.Dialer{}).DialContext(ctx, network, dst)
		},
	}
	if _, err := d.dialGoogle(t.Context(), egressTestTarget, func(*url.URL) (*url.URL, error) { return proxyURL, nil }); attempts != 1 || err != errEgressProxy {
		t.Fatalf("proxy refusal: %d attempts, %v", attempts, err)
	}
}

func TestGoogleEgressSOCKSConnect(t *testing.T) {
	for _, tc := range []struct {
		scheme, ip string
		atyp       byte
	}{
		{"socks5", "8.8.8.8", 1},
		{"socks5h", "2607:f8b0::1", 4},
	} {
		t.Run(tc.scheme, func(t *testing.T) {
			proxyURL := &url.URL{Scheme: tc.scheme, Host: "127.0.0.1:1080", User: url.UserPassword("user", "pass")}
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer server.Close()
				exchange := func(expect, response []byte) bool {
					got := make([]byte, len(expect))
					if _, err := io.ReadFull(server, got); err != nil || !bytes.Equal(got, expect) {
						t.Errorf("unexpected SOCKS5 fixture request: %v", err)
						return false
					}
					_, err := server.Write(response)
					return err == nil
				}
				if !exchange([]byte{5, 2, 0, 2}, []byte{5, 2}) ||
					!exchange([]byte{1, 4, 'u', 's', 'e', 'r', 4, 'p', 'a', 's', 's'}, []byte{1, 0}) {
					return
				}
				request := append([]byte{5, 1, 0, tc.atyp}, netip.MustParseAddr(tc.ip).AsSlice()...)
				request = binary.BigEndian.AppendUint16(request, 443)
				if exchange(request, []byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}) {
					_, _ = io.WriteString(server, "tunnel fixture")
				}
			}()
			d := egressDialer{
				lookup: egressLookupFixture(t, tc.ip),
				dial: func(_ context.Context, network, dst string) (net.Conn, error) {
					if network != "tcp" || dst != proxyURL.Host {
						return nil, errors.New("invalid SOCKS proxy destination")
					}
					return client, nil
				},
			}
			conn, err := d.dialGoogle(t.Context(), egressTestTarget, func(*url.URL) (*url.URL, error) { return proxyURL, nil })
			if err == nil {
				_ = conn.SetReadDeadline(time.Now().Add(time.Second))
				b, readErr := io.ReadAll(conn)
				if readErr != nil || string(b) != "tunnel fixture" {
					t.Errorf("read tunnel: %q, %v", b, readErr)
				}
			} else {
				t.Error(err)
			}
			client.Close()
			<-done
		})
	}
}

func TestGoogleEgressDialProxyCancellation(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	proxyURL := &url.URL{Scheme: "http", Host: "127.0.0.1:1080"}
	d := egressDialer{
		lookup: egressLookupFixture(t, "8.8.8.8"),
		dial: func(context.Context, string, string) (net.Conn, error) {
			close(started)
			return client, nil // peer isn't reading the CONNECT request
		},
	}
	done := make(chan error, 1)
	go func() {
		_, err := d.dialGoogle(ctx, egressTestTarget, func(*url.URL) (*url.URL, error) { return proxyURL, nil })
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("proxy dial did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected canceled dial, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("proxy handshake did not stop on cancellation")
	}
}

func egressClientHelloFixture(t *testing.T, serverName string) []byte {
	t.Helper()
	client, server := net.Pipe()
	defer server.Close()
	defer client.Close()
	_ = server.SetReadDeadline(time.Now().Add(time.Second))
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_ = tls.Client(client, &tls.Config{ServerName: serverName}).HandshakeContext(t.Context())
	}()
	defer func() { server.Close(); <-finished }()
	var header [5]byte
	if _, err := io.ReadFull(server, header[:]); err != nil || header[0] != 22 {
		t.Fatalf("read TLS fixture header: %v", err)
	}
	body := make([]byte, binary.BigEndian.Uint16(header[3:]))
	if _, err := io.ReadFull(server, body); err != nil {
		t.Fatalf("read TLS fixture body: %v", err)
	}
	return body
}

func egressFixtureRecord(body []byte) []byte {
	return append(binary.BigEndian.AppendUint16([]byte{22, 3, 1}, uint16(len(body))), body...)
}

type egressFixtureReader struct {
	net.Conn
	*bytes.Reader
}

func (r egressFixtureReader) Read(b []byte) (int, error) { return r.Reader.Read(b) }

func TestReadEgressClientHelloReplaysFragmentedHandshake(t *testing.T) {
	body := egressClientHelloFixture(t, "fcm.googleapis.com")
	wire := append(egressFixtureRecord(body[:2]), egressFixtureRecord(body[2:9])...)
	wire = append(wire, egressFixtureRecord(body[9:])...)
	next := []byte{20, 3, 3, 0, 1, 1} // a later record, not part of the replay
	r := bytes.NewReader(append(bytes.Clone(wire), next...))
	got, err := readEgressClientHello(egressFixtureReader{Reader: r}, egressTestTarget)
	if err != nil || !bytes.Equal(got, wire) {
		t.Fatalf("replay of accepted fragmented ClientHello: got %d bytes, want %d, err=%v", len(got), len(wire), err)
	}
	if remaining, _ := io.ReadAll(r); !bytes.Equal(remaining, next) {
		t.Fatal("ClientHello inspection consumed the following record")
	}
}

// Append a synthetic extension to an actual TLS ClientHello fixture, retaining
// valid envelope lengths so tests exercise extension validation rather than EOF.
func egressFixtureAddExtension(t *testing.T, body []byte, kind uint16, data []byte) []byte {
	t.Helper()
	b := append([]byte(nil), body...)
	i := 4 + 2 + 32
	i += 1 + int(b[i])
	i += 2 + int(binary.BigEndian.Uint16(b[i:]))
	i += 1 + int(b[i])
	binary.BigEndian.PutUint16(b[i:], uint16(len(b)-i-2+4+len(data)))
	b = binary.BigEndian.AppendUint16(b, kind)
	b = binary.BigEndian.AppendUint16(b, uint16(len(data)))
	b = append(b, data...)
	b[1] = byte((len(b) - 4) >> 16)
	binary.BigEndian.PutUint16(b[2:], uint16(len(b)-4))
	return b
}

func TestReadEgressClientHelloRejectsInvalidInput(t *testing.T) {
	valid := egressClientHelloFixture(t, "fcm.googleapis.com")
	wire := egressFixtureRecord(valid)
	var fragmented []byte
	for i := range valid {
		fragmented = append(fragmented, egressFixtureRecord(valid[i:i+1])...)
	}
	tests := map[string][]byte{
		"wrong allowed SNI":   egressFixtureRecord(egressClientHelloFixture(t, "oauth2.googleapis.com")),
		"nonexact SNI":        egressFixtureRecord(egressClientHelloFixture(t, "FCM.googleapis.com")),
		"missing SNI":         egressFixtureRecord(egressClientHelloFixture(t, "127.0.0.1")),
		"ECH extension":       egressFixtureRecord(egressFixtureAddExtension(t, valid, 0xfe0d, []byte{0})),
		"duplicate SNI":       egressFixtureRecord(egressFixtureAddExtension(t, valid, 0, nil)),
		"oversized record":    {22, 3, 1, 0x40, 1},
		"oversized handshake": egressFixtureRecord([]byte{1, 1, 0, 1}),
		"non-handshake":       {23, 3, 3, 0, 1, 1},
		"truncated":           wire[:len(wire)-1],
		"excess fragments":    fragmented,
	}
	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := readEgressClientHello(egressFixtureReader{Reader: bytes.NewReader(input)}, egressTestTarget)
			if !errors.Is(err, errEgressClientHello) || got != nil {
				t.Fatalf("invalid hello: got %d replay bytes, error %v", len(got), err)
			}
		})
	}
}
