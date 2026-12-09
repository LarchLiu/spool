package relay

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	errEgressDestination = errors.New("egress destination is not allowed")
	errEgressAddress     = errors.New("egress destination has no usable public address")
	errEgressProxyPolicy = errors.New("egress proxy policy is unavailable or invalid")
	errEgressConnect     = errors.New("could not connect to egress destination")
	errEgressProxy       = errors.New("could not establish egress proxy tunnel")
	errEgressClientHello = errors.New("invalid egress TLS ClientHello")
)

func dialGoogleEgress(ctx context.Context, target string, proxy func(*url.URL) (*url.URL, error)) (net.Conn, error) {
	return (egressDialer{
		lookup: net.DefaultResolver.LookupNetIP,
		dial:   (&net.Dialer{}).DialContext,
	}).dialGoogle(ctx, target, proxy)
}

type egressDialer struct {
	lookup        func(context.Context, string, string) ([]netip.Addr, error)
	dial          func(context.Context, string, string) (net.Conn, error)
	proxyTLSRoots *x509.CertPool // nil uses the normal system trust store
}

func (d egressDialer) dialGoogle(ctx context.Context, target string, proxy func(*url.URL) (*url.URL, error)) (net.Conn, error) {
	if !validEgressTarget(target) {
		return nil, errEgressDestination
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Match bypass rules against the original HTTPS authority, not an address
	// returned by DNS. Spool hosts inject their active netproxy policy here.
	destination := &url.URL{Scheme: "https", Host: target}
	if proxy == nil {
		proxy = func(u *url.URL) (*url.URL, error) {
			return http.ProxyFromEnvironment(&http.Request{URL: u})
		}
	}
	proxyURL, err := proxy(destination)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, errEgressProxyPolicy
	}
	var proxyAddr string
	if proxyURL != nil {
		proxyAddr = egressProxyAddr(proxyURL)
		if proxyAddr == "" {
			return nil, errEgressProxyPolicy
		}
	}
	// Resolve only in the host, without a DNS search suffix. The result of
	// validation is what goes on the wire, including for SOCKS5h and CONNECT.
	host, _, _ := net.SplitHostPort(target)
	ips, err := d.lookup(ctx, "ip", host+".")
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, errEgressAddress
	}
	seen := make(map[netip.Addr]bool)
	var public []netip.Addr
	for _, ip := range ips {
		if !publicEgressIP(ip) {
			continue
		}
		ip = ip.Unmap()
		if !seen[ip] {
			seen[ip] = true
			public = append(public, ip)
		}
	}
	if len(public) == 0 {
		return nil, errEgressAddress
	}
	deadline, _ := ctx.Deadline()
	for i, ip := range public {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Leave time for alternative addresses if the first one is unreachable.
		budget := time.Until(deadline) / time.Duration(len(public)-i)
		attempt, cancelAttempt := context.WithTimeout(ctx, max(time.Second, budget))
		addr := netip.AddrPortFrom(ip, 443)
		var conn net.Conn
		if proxyURL == nil {
			conn, err = d.dial(attempt, "tcp", addr.String())
		} else {
			conn, err = d.dialProxy(attempt, proxyURL, proxyAddr, addr)
		}
		cancelAttempt()
		if err == nil {
			if ctx.Err() != nil {
				conn.Close()
				return nil, ctx.Err()
			}
			return conn, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Never include upstream errors, proxy URLs/userinfo or response text, and
	// never try a direct connection when a proxy was selected.
	if proxyURL != nil {
		return nil, errEgressProxy
	}
	return nil, errEgressConnect
}

var egressIPv6Global = netip.MustParsePrefix("2000::/3")

// Special-use space inside the global-unicast shape that still isn't a usable
// Internet destination for this tunnel. IPv6 outside the allocated global range
// (including known NAT64 prefixes) is denied outright.
var egressSpecialNetworks = [...]netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.31.196.0/24"),
	netip.MustParsePrefix("192.52.193.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.175.48.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2620:4f:8000::/48"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicEgressIP(ip netip.Addr) bool {
	if ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip.Is6() && !egressIPv6Global.Contains(ip)) {
		return false
	}
	for _, prefix := range egressSpecialNetworks {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func egressProxyAddr(u *url.URL) string {
	host, port := u.Hostname(), u.Port()
	if host == "" || u.Opaque != "" || strings.HasSuffix(u.Host, ":") {
		return ""
	}
	var defaultPort string
	switch u.Scheme {
	case "", "http":
		defaultPort = "80"
	case "https":
		defaultPort = "443"
	case "socks5", "socks5h":
		defaultPort = "1080"
	default:
		return ""
	}
	if port == "" {
		port = defaultPort
	} else if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return ""
	}
	return net.JoinHostPort(host, port)
}

func (d egressDialer) dialProxy(ctx context.Context, proxy *url.URL, proxyAddr string, target netip.AddrPort) (net.Conn, error) {
	raw, err := d.dial(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	ok := false
	defer func() {
		if !ok {
			stop()
			raw.Close()
		}
	}()
	if deadline, hasDeadline := ctx.Deadline(); hasDeadline {
		if err := raw.SetDeadline(deadline); err != nil {
			return nil, err
		}
	}
	var conn net.Conn = raw
	switch proxy.Scheme {
	case "https":
		tlsConn := tls.Client(raw, &tls.Config{ServerName: proxy.Hostname(), RootCAs: d.proxyTLSRoots})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return nil, err
		}
		// Tunnel cancellation must immediately close the socket rather than
		// waiting for a blocked outer TLS close_notify write.
		conn = &egressProxyTLSConn{Conn: tlsConn, raw: raw}
		fallthrough
	case "", "http":
		conn, err = connectEgressHTTPProxy(conn, proxy.User, target.String())
	case "socks5", "socks5h":
		err = connectEgressSOCKSProxy(conn, proxy.User, target)
	}
	if err != nil {
		return nil, err
	}
	if err := raw.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	if !stop() {
		return nil, ctx.Err()
	}
	ok = true
	return conn, nil
}

type egressProxyTLSConn struct {
	net.Conn
	raw net.Conn
}

func (c *egressProxyTLSConn) Close() error { return c.raw.Close() }

func connectEgressHTTPProxy(conn net.Conn, user *url.Userinfo, target string) (net.Conn, error) {
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: target}, Host: target}
	if user != nil {
		password, _ := user.Password()
		req.Header = http.Header{"Proxy-Authorization": {"Basic " + base64.StdEncoding.EncodeToString([]byte(user.Username()+":"+password))}}
	}
	if err := req.Write(conn); err != nil {
		return nil, err
	}
	// Bound the proxy response header. Keep any tunnel bytes the header reader
	// has already fetched, without limiting the subsequent raw stream.
	r := bufio.NewReader(io.LimitReader(conn, 32<<10))
	resp, err := http.ReadResponse(r, req)
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errEgressProxy
	}
	if r.Buffered() == 0 {
		return conn, nil
	}
	return &egressBufferedConn{Conn: conn, r: r}, nil
}

type egressBufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *egressBufferedConn) Read(b []byte) (int, error) {
	if c.r.Buffered() > 0 {
		return c.r.Read(b)
	}
	return c.Conn.Read(b)
}

func connectEgressSOCKSProxy(conn net.Conn, user *url.Userinfo, target netip.AddrPort) error {
	greeting := []byte{5, 1, 0} // SOCKS5, one method, no authentication
	if user != nil {
		greeting = []byte{5, 2, 0, 2} // also offer username/password
	}
	var reply [4]byte
	if _, err := conn.Write(greeting); err != nil {
		return err
	}
	if _, err := io.ReadFull(conn, reply[:2]); err != nil || reply[0] != 5 {
		return errEgressProxy
	}
	switch reply[1] {
	case 0:
	case 2:
		if user == nil {
			return errEgressProxy
		}
		username := user.Username()
		password, _ := user.Password()
		if len(username) < 1 || len(username) > 255 || len(password) > 255 {
			return errEgressProxy
		}
		auth := append([]byte{1, byte(len(username))}, username...)
		auth = append(auth, byte(len(password)))
		auth = append(auth, password...)
		if _, err := conn.Write(auth); err != nil {
			return err
		}
		if _, err := io.ReadFull(conn, reply[:2]); err != nil || reply[0] != 1 || reply[1] != 0 {
			return errEgressProxy
		}
	default:
		return errEgressProxy
	}
	addressType := byte(1) // IPv4
	if target.Addr().Is6() {
		addressType = 4 // IPv6; never use the domain-name address type for CONNECT
	}
	request := append([]byte{5, 1, 0, addressType}, target.Addr().AsSlice()...)
	request = binary.BigEndian.AppendUint16(request, target.Port())
	if _, err := conn.Write(request); err != nil {
		return err
	}
	if _, err := io.ReadFull(conn, reply[:]); err != nil || reply[0] != 5 || reply[1] != 0 || reply[2] != 0 {
		return errEgressProxy
	}
	var boundLen int
	switch reply[3] {
	case 1:
		boundLen = 4
	case 4:
		boundLen = 16
	case 3:
		if _, err := io.ReadFull(conn, reply[:1]); err != nil || reply[0] == 0 {
			return errEgressProxy
		}
		boundLen = int(reply[0])
	default:
		return errEgressProxy
	}
	var bound [255 + 2]byte
	_, err := io.ReadFull(conn, bound[:boundLen+2]) // bounded address and port
	return err
}

const (
	maxEgressHelloRecord  = 1 << 14 // TLSPlaintext limit
	maxEgressHelloBody    = 1 << 16 // Go's TLS handshake limit
	maxEgressHelloRecords = 64      // bound framing overhead for fragmented hellos
)

// readEgressClientHello inspects only the first handshake, without becoming a
// TLS endpoint. The caller bounds read time. Replay only the accepted raw bytes
// and leave all subsequent records unread for the stream forwarder.
func readEgressClientHello(conn net.Conn, target string) ([]byte, error) {
	if !validEgressTarget(target) {
		return nil, errEgressDestination
	}
	host, _, _ := net.SplitHostPort(target)
	var wire, hello []byte
	var header [5]byte
	for range maxEgressHelloRecords {
		if _, err := io.ReadFull(conn, header[:]); err != nil || header[0] != 22 || header[1] != 3 || header[2] < 1 || header[2] > 3 {
			return nil, errEgressClientHello
		}
		n := int(binary.BigEndian.Uint16(header[3:]))
		if n == 0 || n > maxEgressHelloRecord || len(hello)+n > maxEgressHelloBody+4 {
			return nil, errEgressClientHello
		}
		wire = append(wire, header[:]...)
		start := len(wire)
		wire = append(wire, make([]byte, n)...)
		if _, err := io.ReadFull(conn, wire[start:]); err != nil {
			return nil, errEgressClientHello
		}
		hello = append(hello, wire[start:]...)
		if hello[0] != 1 { // ClientHello
			return nil, errEgressClientHello
		}
		if len(hello) < 4 {
			continue
		}
		want := 4 + (int(hello[1])<<16 | int(hello[2])<<8 | int(hello[3]))
		if want > maxEgressHelloBody+4 || len(hello) > want {
			return nil, errEgressClientHello
		}
		if len(hello) == want {
			if egressHelloNamesTarget(hello[4:], host) {
				return wire, nil
			}
			return nil, errEgressClientHello
		}
	}
	return nil, errEgressClientHello
}

func egressHelloNamesTarget(hello egressTLSBytes, host string) bool {
	legacy := hello.take(2 + 32) // version and random
	if legacy == nil || legacy[0] != 3 || legacy[1] < 1 || legacy[1] > 3 {
		return false
	}
	if sessionID := hello.vector(1); sessionID == nil || len(sessionID) > 32 {
		return false
	}
	if ciphers := hello.vector(2); len(ciphers) < 2 || len(ciphers)%2 != 0 {
		return false
	}
	if len(hello.vector(1)) == 0 { // compression methods
		return false
	}
	extensions := hello.vector(2)
	if extensions == nil || len(hello) != 0 {
		return false
	}
	seen := make(map[uint16]bool)
	var matched bool
	for len(extensions) > 0 {
		tag := extensions.take(2)
		value := extensions.vector(2)
		if tag == nil || value == nil {
			return false
		}
		kind := binary.BigEndian.Uint16(tag)
		if seen[kind] {
			return false
		}
		seen[kind] = true
		switch kind {
		case 0:
			names := value.vector(2) // server_name_list
			nameType := names.take(1)
			name := names.vector(2)
			if len(value) != 0 || len(names) != 0 || nameType == nil || nameType[0] != 0 || string(name) != host {
				return false
			}
			matched = true
		case 0xfe0d, 0xfd00, 0xffce: // ECH, ECH outer extensions, legacy encrypted SNI
			return false
		}
	}
	return matched
}

type egressTLSBytes []byte

func (b *egressTLSBytes) take(n int) egressTLSBytes {
	if len(*b) < n {
		return nil
	}
	v := (*b)[:n]
	*b = (*b)[n:]
	return v
}

func (b *egressTLSBytes) vector(lengthBytes int) egressTLSBytes {
	size := b.take(lengthBytes)
	if size == nil {
		return nil
	}
	if lengthBytes == 1 {
		return b.take(int(size[0]))
	}
	return b.take(int(binary.BigEndian.Uint16(size)))
}
