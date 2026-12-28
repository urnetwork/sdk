//go:build !sidecar_page

package sdk

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/dtls/v3"
	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
)

// Dialer is the method interface of net.Dialer. Device implementations use
// their user-space packet path. Contexts bound establishment; cancellation
// after success does not close the connection. Closing the owning Device does.
//
//gomobile:noexport
type Dialer interface {
	Dial(network, address string) (net.Conn, error)
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// TLSDialer extends Device with TLS over TCP and DTLS over UDP.
//
//gomobile:noexport
type TLSDialer interface {
	DialTls(network, address string, config *tls.Config) (net.Conn, error)
	DialTlsContext(ctx context.Context, network, address string, config *tls.Config) (net.Conn, error)
}

// SocketTLSOptions is the portable TLS configuration used by JS and C.
// RootCAPEM, when supplied, replaces the default trust roots. Verification is
// always enabled. Native Go callers can supply a full tls.Config for TCP.
type SocketTLSOptions struct {
	ServerName string   `json:"serverName,omitempty"`
	RootCAPEM  string   `json:"rootCAPEM,omitempty"`
	NextProtos []string `json:"nextProtos,omitempty"`
}

//gomobile:noexport
func (o *SocketTLSOptions) TLSConfig() (*tls.Config, error) {
	c := &tls.Config{MinVersion: tls.VersionTLS12}
	if o == nil {
		return c, nil
	}
	c.ServerName = o.ServerName
	c.NextProtos = append([]string(nil), o.NextProtos...)
	if o.RootCAPEM != "" {
		c.RootCAs = x509.NewCertPool()
		if !c.RootCAs.AppendCertsFromPEM([]byte(o.RootCAPEM)) {
			return nil, errors.New("invalid root CA PEM")
		}
	}
	return c, nil
}

type deviceSockets struct {
	mu     sync.Mutex
	tun    *connect.Tun
	closed bool
	conns  map[*deviceSocketConn]struct{}
	done   chan struct{}
	// stops the close at the device's end, so an owner closed before the
	// device (the speed check's, each pass) is not kept until then
	stopCloseWithDevice func() bool
}

func (s *deviceSockets) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	tun := s.tun
	conns := make([]*deviceSocketConn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	stopCloseWithDevice := s.stopCloseWithDevice
	s.stopCloseWithDevice = nil
	s.mu.Unlock()
	if stopCloseWithDevice != nil {
		stopCloseWithDevice()
	}
	for _, c := range conns {
		_ = c.Close()
	}
	if tun != nil {
		_ = tun.Close()
	}
}

func (d *DeviceLocal) socketTun() (*connect.Tun, error) {
	return d.privateSocketTun(&d.sockets, d.sendPacketsNoCopy, func() *connect.TunSettings {
		settings := connect.DefaultTunSettings()
		settings.DialRace = 1 // address-family racing already happens inside the TUN
		return settings
	})
}

// One private TUN per socket owner, created on first use with the owner's
// tunSettings. Its outbound pump hands each burst to send, which takes the
// pooled packets. The developer sockets send with the device's route; the
// tunnel-only sockets (socket_tunnel_only.go) send through the remote route
// alone.
func (d *DeviceLocal) privateSocketTun(
	s *deviceSockets,
	send func(packets [][]byte) int,
	tunSettings func() *connect.TunSettings,
) (*connect.Tun, error) {
	// Use the same lock order as live resolver updates: device, then sockets.
	d.stateLock.Lock()
	defer d.stateLock.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || d.ctx.Err() != nil {
		return nil, net.ErrClosed
	}
	if s.tun != nil {
		return s.tun, nil
	}
	settings := tunSettings()
	settings.Log = d.logger()
	// the sockets' lookups hold to the device's post quantum setting, read
	// at each lookup (connect DohSettings.PostQuantumRequired)
	if settings.DohSettings == nil {
		settings.DohSettings = connect.DefaultDohSettings()
	}
	settings.DohSettings.PostQuantumRequired = d.postQuantumEncryption.Load
	// All resolver traffic uses this same device. In particular, never use
	// the host resolver fallback while a provider is unavailable.
	resolver := socketResolverSettings(d.dnsResolverSettingsWithLock())
	tun, err := connect.CreateTunWithResolver(d.ctx, settings, resolver)
	if err != nil {
		return nil, err
	}
	// the tunnel nat holds the tun's addresses from its first packet until
	// its pump stops, and each connection leaves from an entry of its own
	unmapTunnelNat, err := d.tunnelNat.Map(tun.LocalAddresses())
	if err != nil {
		_ = tun.Close()
		return nil, err
	}
	s.tun, s.conns = tun, make(map[*deviceSocketConn]struct{})
	local := tun.LocalAddresses()
	unsub := d.AddReceivePacketsCallback(func(_ connect.TransferPath, _ protocol.ProvideMode, _ *connect.IpPath, packets [][]byte) {
		receiveSocketTunPackets(tun, local, packets)
	})
	s.stopCloseWithDevice = context.AfterFunc(d.ctx, s.close)
	s.done = make(chan struct{})
	go func() {
		defer close(s.done)
		// after the last send, though a packet sent after the release would
		// not leave: the tunnel nat drops a source it does not hold
		defer unmapTunnelNat()
		defer unsub()
		defer s.close()
		packets := make([][]byte, 32)
		for {
			n, err := tun.ReadBatch(packets)
			if err != nil {
				return
			}
			send(packets[:n])
			clear(packets[:n])
		}
	}()
	return tun, nil
}

func socketResolverSettings(settings *DnsResolverSettings) *connect.DnsResolverSettings {
	if settings == nil {
		settings = GetDefaultDnsResolverSettings()
	}
	resolver := settings.toConnect()
	resolver.RemoteDohUrlsIpv4 = append(resolver.RemoteDohUrlsIpv4, resolver.LocalDohUrlsIpv4...)
	resolver.RemoteDohUrlsIpv6 = append(resolver.RemoteDohUrlsIpv6, resolver.LocalDohUrlsIpv6...)
	resolver.RemoteDnsIpv4 = append(resolver.RemoteDnsIpv4, resolver.LocalDnsIpv4...)
	resolver.RemoteDnsIpv6 = append(resolver.RemoteDnsIpv6, resolver.LocalDnsIpv6...)
	resolver.EnableRemoteDoh = resolver.EnableRemoteDoh || resolver.EnableLocalDoh
	resolver.EnableRemoteDns = resolver.EnableRemoteDns || resolver.EnableLocalDns
	resolver.EnableLocalDoh, resolver.EnableLocalDns = false, false
	return resolver
}

func (s *deviceSockets) setResolver(settings *DnsResolverSettings) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tun != nil && !s.closed {
		s.tun.SetDnsResolverSettings(socketResolverSettings(settings), connect.DefaultTunSettings().DohRequestTimeout)
	}
}

func (s *deviceSockets) closeAndWait() {
	s.close()
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

const socketTunReceiveScratchPacketCount = 8

// Routes borrowed packets synchronously and leaves the observer slice intact.
// The IP header identifies fragments so gVisor can reassemble their datagrams.
func receiveSocketTunPackets(tun *connect.Tun, local []netip.Addr, packets [][]byte) {
	start, end, count := 0, 0, 0
	for index, packet := range packets {
		if slices.Contains(local, socketPacketDestination(packet)) {
			if count == 0 {
				start = index
			}
			end = index + 1
			count++
		}
	}
	if count == 0 {
		return
	}
	matching := packets[start:end]
	if len(matching) != count {
		if socketTunReceiveScratchPacketCount < count {
			// Preserve the original run boundaries on larger gapped inputs.
			runStart := 0
			for index, packet := range matching {
				if !slices.Contains(local, socketPacketDestination(packet)) {
					if runStart < index {
						_, _ = tun.WriteBatch(matching[runStart:index])
					}
					runStart = index + 1
				}
			}
			_, _ = tun.WriteBatch(matching[runStart:])
			return
		}
		var scratch [socketTunReceiveScratchPacketCount][]byte
		selected := 0
		for _, packet := range matching {
			if slices.Contains(local, socketPacketDestination(packet)) {
				scratch[selected] = packet
				selected++
			}
		}
		matching = scratch[:selected]
	}
	// Small writes avoid the TCP batch's extra finite-tail scheduler yield.
	if count <= 2 {
		for _, packet := range matching {
			_, _ = tun.Write(packet)
		}
		return
	}
	_, _ = tun.WriteBatch(matching)
}

func socketPacketDestination(packet []byte) netip.Addr {
	if len(packet) >= 20 && packet[0]>>4 == 4 {
		return netip.AddrFrom4([4]byte(packet[16:20]))
	}
	if len(packet) >= 40 && packet[0]>>4 == 6 {
		return netip.AddrFrom16([16]byte(packet[24:40]))
	}
	return netip.Addr{}
}

//gomobile:noexport
func (d *DeviceLocal) Dial(network, address string) (net.Conn, error) {
	return d.DialContext(context.Background(), network, address)
}

//gomobile:noexport
func (d *DeviceLocal) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return d.dialSocket(ctx, &d.sockets, d.socketTun, network, address)
}

// Dials through the private TUN of the socket owner s, which socketTun
// returns, and tracks the connection in s so closing the device closes it.
func (d *DeviceLocal) dialSocket(
	ctx context.Context,
	s *deviceSockets,
	socketTun func() (*connect.Tun, error),
	network string,
	address string,
) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := socketNetwork(network); err != nil {
		return nil, err
	}
	tun, err := socketTun()
	if err != nil {
		return nil, err
	}
	var c net.Conn
	host, _, splitErr := net.SplitHostPort(address)
	_, literalErr := netip.ParseAddr(host)
	if network == "udp" && splitErr == nil && literalErr != nil {
		c, err = dialHappyUDP(ctx, network, address, tun.DialContext)
	} else {
		c, err = tun.DialContext(ctx, network, address)
	}
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || d.ctx.Err() != nil || ctx.Err() != nil {
		_ = c.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, net.ErrClosed
	}
	conn := &deviceSocketConn{Conn: c, owner: s, local: c.LocalAddr(), remote: c.RemoteAddr()}
	s.conns[conn] = struct{}{}
	return conn, nil
}

type deviceSocketConn struct {
	net.Conn
	owner         *deviceSockets
	once          sync.Once
	closed        atomic.Bool
	addrMu        sync.Mutex
	local, remote net.Addr
}

func (c *deviceSocketConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	return n, c.connError("read", err)
}

func (c *deviceSocketConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	return n, c.connError("write", err)
}

// The error as net.Conn documents it. The TUN's connections report a passed
// deadline with a timeout that is not os.ErrDeadlineExceeded, and a use after
// Close as io.EOF or as an error of their own instead of net.ErrClosed.
// os.ErrDeadlineExceeded is a timeout to net.Error too.
func (c *deviceSocketConn) connError(op string, err error) error {
	if err == nil {
		return nil
	}
	documented := net.ErrClosed
	if !c.closed.Load() {
		var netError net.Error
		if !errors.As(err, &netError) || !netError.Timeout() {
			return err
		}
		documented = os.ErrDeadlineExceeded
	}
	if errors.Is(err, documented) {
		return err
	}
	var opError *net.OpError
	if errors.As(err, &opError) {
		documentedOpError := *opError
		documentedOpError.Err = documented
		return &documentedOpError
	}
	remote := c.RemoteAddr()
	opError = &net.OpError{Op: op, Source: c.LocalAddr(), Addr: remote, Err: documented}
	if remote != nil {
		opError.Net = remote.Network()
	}
	return opError
}

func (c *deviceSocketConn) LocalAddr() net.Addr {
	c.addrMu.Lock()
	defer c.addrMu.Unlock()
	if addr := c.Conn.LocalAddr(); addr != nil {
		c.local = addr
	}
	return c.local
}
func (c *deviceSocketConn) RemoteAddr() net.Addr {
	c.addrMu.Lock()
	defer c.addrMu.Unlock()
	if addr := c.Conn.RemoteAddr(); addr != nil {
		c.remote = addr
	}
	return c.remote
}

func (c *deviceSocketConn) Close() error {
	var err error
	c.once.Do(func() {
		_ = c.LocalAddr()
		_ = c.RemoteAddr()
		// before the close wakes a waiting read or write
		c.closed.Store(true)
		err = c.Conn.Close()
		c.owner.mu.Lock()
		delete(c.owner.conns, c)
		c.owner.mu.Unlock()
	})
	return err
}
func (c *deviceSocketConn) CloseRead() error  { return socketHalfClose(c.Conn, true) }
func (c *deviceSocketConn) CloseWrite() error { return socketHalfClose(c.Conn, false) }

func socketHalfClose(c net.Conn, read bool) error {
	if read {
		if x, ok := c.(interface{ CloseRead() error }); ok {
			return x.CloseRead()
		}
	} else {
		if x, ok := c.(interface{ CloseWrite() error }); ok {
			return x.CloseWrite()
		}
	}
	return errors.New("half-close is unsupported for this connection")
}

func socketNetwork(network string) error {
	switch network {
	case "tcp", "tcp4", "tcp6", "udp", "udp4", "udp6":
		return nil
	}
	return net.UnknownNetworkError(network)
}

//gomobile:noexport
func (d *DeviceLocal) DialTls(network, address string, config *tls.Config) (net.Conn, error) {
	return d.DialTlsContext(context.Background(), network, address, config)
}

//gomobile:noexport
func (d *DeviceLocal) DialTlsContext(ctx context.Context, network, address string, config *tls.Config) (net.Conn, error) {
	return dialSocketTLS(ctx, d.DialContext, network, address, config)
}

//gomobile:noexport
func (d *DeviceRemote) DialTls(network, address string, config *tls.Config) (net.Conn, error) {
	return d.DialTlsContext(context.Background(), network, address, config)
}

//gomobile:noexport
func (d *DeviceRemote) DialTlsContext(ctx context.Context, network, address string, config *tls.Config) (net.Conn, error) {
	return dialSocketTLS(ctx, d.DialContext, network, address, config)
}

func dialSocketTLS(ctx context.Context, dial connect.DialContextFunction, network, address string, config *tls.Config) (net.Conn, error) {
	if err := socketNetwork(network); err != nil {
		return nil, err
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if config == nil {
		config = &tls.Config{}
	} else {
		config = config.Clone()
	}
	if config.ServerName == "" {
		config.ServerName = host
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return raceSocketFamilies(ctx, network, address, func(ctx context.Context, family string) (net.Conn, error) {
		raw, err := dial(ctx, family, address)
		if err != nil {
			return nil, err
		}
		var secure net.Conn
		if strings.HasPrefix(family, "tcp") {
			c := tls.Client(raw, config)
			err = c.HandshakeContext(ctx)
			secure = c
		} else {
			if config.VerifyConnection != nil || config.GetClientCertificate != nil || len(config.CipherSuites) > 0 || config.MinVersion > tls.VersionTLS12 ||
				(config.MaxVersion != 0 && config.MaxVersion < tls.VersionTLS12) || len(config.CurvePreferences) > 0 ||
				len(config.EncryptedClientHelloConfigList) > 0 || config.EncryptedClientHelloRejectionVerify != nil || config.Time != nil || config.Rand != nil || config.ClientSessionCache != nil {
				_ = raw.Close()
				return nil, errors.New("TLS configuration contains options unsupported by DTLS 1.2")
			}
			c, createErr := dtls.Client(&connectedPacketConn{Conn: raw}, raw.RemoteAddr(), &dtls.Config{
				ServerName: config.ServerName, RootCAs: config.RootCAs,
				Certificates: config.Certificates, SupportedProtocols: config.NextProtos,
				InsecureSkipVerify: config.InsecureSkipVerify, VerifyPeerCertificate: config.VerifyPeerCertificate,
				KeyLogWriter: config.KeyLogWriter,
			})
			err = createErr
			if err == nil {
				err = c.HandshakeContext(ctx)
				secure = c
			}
		}
		if err != nil {
			_ = raw.Close()
			if secure != nil {
				_ = secure.Close()
			}
			return nil, err
		}
		return secure, nil
	}, func(c net.Conn) { _ = c.Close() })
}

// Race handshakes, not UDP connect(), which cannot establish reachability.
// Each attempt resolves its family through the device's TUN resolver.
func raceSocketFamilies[T any](ctx context.Context, network, address string, dial func(context.Context, string) (T, error), closeConn func(T)) (T, error) {
	host, _, err := net.SplitHostPort(address)
	var zero T
	if err != nil {
		return zero, err
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if _, err := netip.ParseAddr(host); err == nil || strings.HasSuffix(network, "4") || strings.HasSuffix(network, "6") {
		return dial(ctx, network)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		conn T
		err  error
	}
	results := make(chan result)
	launch := func(family string) {
		go func() {
			c, err := dial(ctx, family)
			select {
			case results <- result{c, err}:
			case <-ctx.Done():
				if err == nil {
					closeConn(c)
				}
			}
		}()
	}
	launch(network + "6")
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	second, failures := false, 0
	for {
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-timer.C:
			if !second {
				second = true
				launch(network + "4")
			}
		case r := <-results:
			if r.err == nil {
				if ctx.Err() != nil {
					closeConn(r.conn)
					return zero, ctx.Err()
				}
				return r.conn, nil
			}
			failures++
			if failures == 2 {
				return zero, r.err
			}
			if !second {
				timer.Stop()
				second = true
				launch(network + "4")
			}
		}
	}
}

// A connected UDP socket adapted to PacketConn without permitting writes to a
// different peer. This also prevents QUIC/DTLS from opening a host UDP socket.
type connectedPacketConn struct{ net.Conn }

func (c *connectedPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	n, err := c.Read(p)
	return n, c.RemoteAddr(), err
}
func (c *connectedPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	if addr == nil || addr.String() != c.RemoteAddr().String() {
		return 0, fmt.Errorf("connected UDP peer mismatch")
	}
	return c.Write(p)
}

var _ Dialer = (*DeviceLocal)(nil)
var _ Dialer = (*DeviceRemote)(nil)
var _ Dialer = (*net.Dialer)(nil)
var _ TLSDialer = (*DeviceLocal)(nil)
var _ TLSDialer = (*DeviceRemote)(nil)
