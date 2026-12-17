package hotspot

// listener.go — the screen in front of the proxy servers. A listener is bound
// to one hotspot address only; the screen also closes, before the proxy reads
// a byte, every accepted connection whose source is outside that address's
// subnet, every connection over the proxy's connection cap, and every
// connection from a blocked address or from a new address past the device
// limit (devices.go). The subnet check matters because an address bind alone
// does not pin the interface: a host that accepts a packet for its address on
// any interface would also accept one sent to the hotspot address from
// elsewhere. An admitted connection counts its bytes into its device.

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
)

// The default bind: tcp4 at exactly the hotspot address and port.
func listenTcp4(ctx context.Context, address netip.AddrPort) (net.Listener, error) {
	listenConfig := net.ListenConfig{}
	return listenConfig.Listen(ctx, "tcp4", address.String())
}

// Counts the connections the proxy serves, over all its listeners. Safe for
// concurrent use.
type hotspotProxyConnectionBudget struct {
	stateLock sync.Mutex
	// non-positive is no cap
	maxConnectionCount int
	connectionCount    int
}

func newHotspotProxyConnectionBudget(maxConnectionCount int) *hotspotProxyConnectionBudget {
	return &hotspotProxyConnectionBudget{
		maxConnectionCount: maxConnectionCount,
	}
}

// Takes one connection from the budget, false when it is spent.
func (self *hotspotProxyConnectionBudget) acquire() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if 0 < self.maxConnectionCount && self.maxConnectionCount <= self.connectionCount {
		return false
	}
	self.connectionCount += 1
	return true
}

func (self *hotspotProxyConnectionBudget) release() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.connectionCount -= 1
}

func (self *hotspotProxyConnectionBudget) count() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.connectionCount
}

// A listener that hands the proxy only admitted connections. The proxy server
// owns the listener; closing it closes the bound listener.
type hotspotProxyScreeningListener struct {
	net.Listener
	// the subnet of the hotspot address: the sources admitted
	sourcePrefix netip.Prefix
	budget       *hotspotProxyConnectionBudget
	// the devices: a blocked address, or a new one past the device limit, is
	// refused, and an admitted connection counts into its device. Nil admits
	// by subnet and budget alone.
	devices *hotspotProxyDevices
	// connections closed by the screen, for the status and tests
	refusedCount *atomic.Int64
}

// Returns the next admitted connection. A refused one is closed here and never
// reaches the proxy. Returns the bound listener's error, which is how a close
// ends the serve loop.
func (self *hotspotProxyScreeningListener) Accept() (net.Conn, error) {
	for {
		conn, err := self.Listener.Accept()
		if err != nil {
			return nil, err
		}
		refuse := func() {
			// counted before the close, so a peer that sees the close sees the count
			self.refusedCount.Add(1)
			conn.Close()
		}
		source, ok := self.admittedSource(conn.RemoteAddr())
		if !ok || !self.budget.acquire() {
			refuse()
			continue
		}
		admitted := &hotspotProxyConn{
			Conn:    conn,
			budget:  self.budget,
			devices: self.devices,
		}
		if self.devices != nil && !self.devices.admit(source, admitted) {
			self.budget.release()
			refuse()
			continue
		}
		if tcpConn, ok := conn.(*net.TCPConn); ok {
			// keep the half-close the relays pass a clean end of stream with
			return &hotspotProxyTcpConn{
				hotspotProxyConn: admitted,
				tcpConn:          tcpConn,
			}, nil
		}
		return admitted, nil
	}
}

// Whether the source is in the hotspot subnet. A source that is not a tcp
// address is refused.
func (self *hotspotProxyScreeningListener) admits(remoteAddr net.Addr) bool {
	_, ok := self.admittedSource(remoteAddr)
	return ok
}

// The source address, when it is in the hotspot subnet.
func (self *hotspotProxyScreeningListener) admittedSource(remoteAddr net.Addr) (netip.Addr, bool) {
	tcpAddr, ok := remoteAddr.(*net.TCPAddr)
	if !ok {
		return netip.Addr{}, false
	}
	source := tcpAddr.AddrPort().Addr().Unmap()
	if !self.sourcePrefix.Contains(source) {
		return netip.Addr{}, false
	}
	return source, true
}

// An admitted connection, which counts its bytes into its device and returns
// its place in the budget once, at its first close. The proxy closes a
// hijacked connection itself, and the http server closes the others. A read
// is the device's bytes up and a write its bytes down, each one atomic add
// with no lock and no lookup.
type hotspotProxyConn struct {
	net.Conn
	budget *hotspotProxyConnectionBudget
	// nil for a connection no devices track
	devices *hotspotProxyDevices
	// set as it is admitted, before the proxy reads a byte
	device    *hotspotProxyDevice
	closeOnce sync.Once
}

func (self *hotspotProxyConn) Read(b []byte) (int, error) {
	n, err := self.Conn.Read(b)
	if 0 < n && self.device != nil {
		self.device.bytesUp.Add(int64(n))
	}
	return n, err
}

func (self *hotspotProxyConn) Write(b []byte) (int, error) {
	n, err := self.Conn.Write(b)
	if 0 < n && self.device != nil {
		self.device.bytesDown.Add(int64(n))
	}
	return n, err
}

func (self *hotspotProxyConn) Close() error {
	err := self.Conn.Close()
	self.closeOnce.Do(func() {
		self.budget.release()
		if self.devices != nil {
			self.devices.release(self)
		}
	})
	return err
}

// An admitted tcp connection, which keeps the tcp half-closes that the
// proxies' relays find by interface.
type hotspotProxyTcpConn struct {
	*hotspotProxyConn
	tcpConn *net.TCPConn
}

func (self *hotspotProxyTcpConn) CloseWrite() error {
	return self.tcpConn.CloseWrite()
}

func (self *hotspotProxyTcpConn) CloseRead() error {
	return self.tcpConn.CloseRead()
}
