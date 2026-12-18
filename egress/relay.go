package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The relay. Both local proxies carry their connections to the hosted HTTPS
// proxy (HOSTED-PROXIES.md), over TLS to `<token>.<host>:<port>`, where the
// token in the host name is the proxy's only credential:
//
//   - the local HTTP proxy is a byte pipe: what a client sends to an HTTP
//     proxy (absolute-form requests, CONNECT) is what the hosted HTTPS proxy
//     takes, so the egress reads nothing of it unless a local password is set,
//     and then only the first request's head, to check and remove the
//     Proxy-Authorization header;
//   - the local SOCKS5 proxy answers SOCKS5 itself (CONNECT only, IPv4, IPv6
//     and host names, so names are looked up at the exit as with socks5h) and
//     opens each connection as a CONNECT through the hosted HTTPS proxy, which
//     every plan has.

const maxHeadBytes = 64 << 10

// Upstream is the hosted HTTPS proxy.
type Upstream struct {
	addr      string
	tlsConfig *tls.Config
	// dial is net.Dialer's DialContext; tests replace it.
	dial func(ctx context.Context, network string, addr string) (net.Conn, error)
}

func newUpstream(httpsProxyUrl string, roots *x509.CertPool) (*Upstream, error) {
	u, err := url.Parse(httpsProxyUrl)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return nil, errors.New("the api gave a proxy address the egress can't use")
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return &Upstream{
		addr: net.JoinHostPort(u.Hostname(), port),
		tlsConfig: &tls.Config{
			ServerName: u.Hostname(),
			RootCAs:    roots,
			MinVersion: tls.VersionTLS12,
		},
		dial: (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	}, nil
}

func (self *Upstream) open(ctx context.Context) (net.Conn, error) {
	raw, err := self.dial(ctx, "tcp", self.addr)
	if err != nil {
		return nil, err
	}
	conn := tls.Client(raw, self.tlsConfig.Clone())
	hctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := conn.HandshakeContext(hctx); err != nil {
		raw.Close()
		return nil, err
	}
	return conn, nil
}

// Auth is the local password, required only when a listener is beyond
// localhost. Any user name is accepted.
type Auth struct {
	Password string
}

func (self *Auth) enabled() bool {
	return self != nil && self.Password != ""
}

func (self *Auth) check(password string) bool {
	return subtle.ConstantTimeCompare([]byte(password), []byte(self.Password)) == 1
}

// pipe copies both ways until both sides are done.
func pipe(a net.Conn, b net.Conn, aBuffered []byte) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if 0 < len(aBuffered) {
			if _, err := b.Write(aBuffered); err != nil {
				return
			}
		}
		io.Copy(b, a)
		closeWrite(b)
	}()
	go func() {
		defer wg.Done()
		io.Copy(a, b)
		closeWrite(a)
	}()
	wg.Wait()
	a.Close()
	b.Close()
}

func closeWrite(c net.Conn) {
	switch v := c.(type) {
	case *net.TCPConn:
		v.CloseWrite()
	case *tls.Conn:
		v.CloseWrite()
	default:
		c.Close()
	}
}

// readHead reads an HTTP head, through the empty line, as raw lines.
func readHead(r *bufio.Reader) ([]string, error) {
	var lines []string
	n := 0
	for {
		line, err := r.ReadString('\n')
		n += len(line)
		if maxHeadBytes < n {
			return nil, errors.New("head too large")
		}
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
		if line == "\r\n" || line == "\n" {
			return lines, nil
		}
	}
}

func headerValue(line string, name string) (string, bool) {
	k, v, ok := strings.Cut(line, ":")
	if !ok || !strings.EqualFold(strings.TrimSpace(k), name) {
		return "", false
	}
	return strings.TrimSpace(v), true
}

func basicPassword(value string) (string, bool) {
	scheme, encoded, ok := strings.Cut(value, " ")
	if !ok || !strings.EqualFold(scheme, "basic") {
		return "", false
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return "", false
	}
	_, password, ok := strings.Cut(string(b), ":")
	return password, ok
}

// ServeHTTPProxy serves the local HTTP proxy on l.
func ServeHTTPProxy(ctx context.Context, l net.Listener, upstream *Upstream, auth *Auth, logf func(string, ...any)) {
	serve(ctx, l, func(conn net.Conn) { handleHTTP(ctx, conn, upstream, auth, logf) })
}

func handleHTTP(ctx context.Context, conn net.Conn, upstream *Upstream, auth *Auth, logf func(string, ...any)) {
	var first []byte
	if auth.enabled() {
		conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		r := bufio.NewReader(conn)
		lines, err := readHead(r)
		if err != nil {
			conn.Close()
			return
		}
		conn.SetReadDeadline(time.Time{})
		authorized := false
		var head bytes.Buffer
		for i, line := range lines {
			if 0 < i {
				if value, ok := headerValue(line, "Proxy-Authorization"); ok {
					if password, ok := basicPassword(value); ok && auth.check(password) {
						authorized = true
					}
					// never forwarded: the password is for this egress only
					continue
				}
			}
			head.WriteString(line)
		}
		if !authorized {
			io.WriteString(conn, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"urnetwork-egress\"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			conn.Close()
			return
		}
		first = head.Bytes()
		if n := r.Buffered(); 0 < n {
			rest, _ := r.Peek(n)
			first = append(first, rest...)
		}
	}
	up, err := upstream.open(ctx)
	if err != nil {
		logf("http: the hosted proxy did not answer: %v", err)
		io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		conn.Close()
		return
	}
	pipe(conn, up, first)
}

// ServeSOCKS5 serves the local SOCKS5 proxy on l.
func ServeSOCKS5(ctx context.Context, l net.Listener, upstream *Upstream, auth *Auth, logf func(string, ...any)) {
	serve(ctx, l, func(conn net.Conn) { handleSOCKS5(ctx, conn, upstream, auth, logf) })
}

const (
	socksVersion       = 5
	socksNoAuth        = 0x00
	socksUserPass      = 0x02
	socksNoAcceptable  = 0xff
	socksCmdConnect    = 0x01
	socksAtypIPv4      = 0x01
	socksAtypDomain    = 0x03
	socksAtypIPv6      = 0x04
	socksSucceeded     = 0x00
	socksGeneralFail   = 0x01
	socksHostUnreach   = 0x04
	socksConnRefused   = 0x05
	socksCmdNotSupport = 0x07
	socksAtypNotSupp   = 0x08
)

func socksReply(conn net.Conn, code byte) {
	conn.Write([]byte{socksVersion, code, 0x00, socksAtypIPv4, 0, 0, 0, 0, 0, 0})
}

func handleSOCKS5(ctx context.Context, conn net.Conn, upstream *Upstream, auth *Auth, logf func(string, ...any)) {
	conn.SetDeadline(time.Now().Add(60 * time.Second))
	r := bufio.NewReader(conn)
	fail := func() { conn.Close() }

	var greeting [2]byte
	if _, err := io.ReadFull(r, greeting[:]); err != nil || greeting[0] != socksVersion {
		fail()
		return
	}
	methods := make([]byte, greeting[1])
	if _, err := io.ReadFull(r, methods); err != nil {
		fail()
		return
	}
	want := byte(socksNoAuth)
	if auth.enabled() {
		want = socksUserPass
	}
	if bytes.IndexByte(methods, want) < 0 {
		conn.Write([]byte{socksVersion, socksNoAcceptable})
		fail()
		return
	}
	conn.Write([]byte{socksVersion, want})

	if auth.enabled() {
		// RFC 1929
		var h [2]byte
		if _, err := io.ReadFull(r, h[:]); err != nil || h[0] != 0x01 {
			fail()
			return
		}
		user := make([]byte, h[1])
		if _, err := io.ReadFull(r, user); err != nil {
			fail()
			return
		}
		var plen [1]byte
		if _, err := io.ReadFull(r, plen[:]); err != nil {
			fail()
			return
		}
		password := make([]byte, plen[0])
		if _, err := io.ReadFull(r, password); err != nil {
			fail()
			return
		}
		if !auth.check(string(password)) {
			conn.Write([]byte{0x01, 0x01})
			fail()
			return
		}
		conn.Write([]byte{0x01, 0x00})
	}

	var req [4]byte
	if _, err := io.ReadFull(r, req[:]); err != nil || req[0] != socksVersion {
		fail()
		return
	}
	var host string
	switch req[3] {
	case socksAtypIPv4:
		var a [4]byte
		if _, err := io.ReadFull(r, a[:]); err != nil {
			fail()
			return
		}
		host = net.IP(a[:]).String()
	case socksAtypIPv6:
		var a [16]byte
		if _, err := io.ReadFull(r, a[:]); err != nil {
			fail()
			return
		}
		host = net.IP(a[:]).String()
	case socksAtypDomain:
		var n [1]byte
		if _, err := io.ReadFull(r, n[:]); err != nil {
			fail()
			return
		}
		name := make([]byte, n[0])
		if _, err := io.ReadFull(r, name); err != nil {
			fail()
			return
		}
		host = string(name)
	default:
		socksReply(conn, socksAtypNotSupp)
		fail()
		return
	}
	var portBytes [2]byte
	if _, err := io.ReadFull(r, portBytes[:]); err != nil {
		fail()
		return
	}
	port := binary.BigEndian.Uint16(portBytes[:])
	if req[1] != socksCmdConnect {
		// BIND and UDP ASSOCIATE are not carried
		socksReply(conn, socksCmdNotSupport)
		fail()
		return
	}
	target := net.JoinHostPort(host, strconv.Itoa(int(port)))

	up, err := upstream.open(ctx)
	if err != nil {
		logf("socks5: the hosted proxy did not answer: %v", err)
		socksReply(conn, socksGeneralFail)
		fail()
		return
	}
	fmt.Fprintf(up, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	upr := bufio.NewReader(up)
	lines, err := readHead(upr)
	if err != nil || len(lines) == 0 {
		socksReply(conn, socksGeneralFail)
		up.Close()
		fail()
		return
	}
	status := strings.Fields(lines[0])
	if len(status) < 2 || status[1] != "200" {
		code := byte(socksGeneralFail)
		if 1 < len(status) {
			switch status[1] {
			case "502", "504":
				code = socksHostUnreach
			case "403", "407":
				code = socksConnRefused
			}
		}
		socksReply(conn, code)
		up.Close()
		fail()
		return
	}
	socksReply(conn, socksSucceeded)
	conn.SetDeadline(time.Time{})

	var upBuffered []byte
	if n := upr.Buffered(); 0 < n {
		upBuffered, _ = upr.Peek(n)
		upBuffered = append([]byte(nil), upBuffered...)
	}
	if 0 < len(upBuffered) {
		if _, err := conn.Write(upBuffered); err != nil {
			up.Close()
			fail()
			return
		}
	}
	var clientBuffered []byte
	if n := r.Buffered(); 0 < n {
		clientBuffered, _ = r.Peek(n)
		clientBuffered = append([]byte(nil), clientBuffered...)
	}
	pipe(conn, up, clientBuffered)
}

func serve(ctx context.Context, l net.Listener, handle func(net.Conn)) {
	go func() {
		<-ctx.Done()
		l.Close()
	}()
	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		go handle(conn)
	}
}
