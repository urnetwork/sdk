//go:build !js

// The cross-process lease on an install's one connect client.
//
// On macOS the app runs the provider while the VPN is off and the packet
// tunnel extension runs it while the VPN is on (docs/MACOS-APP-PROVIDER.md).
// The two are separate processes, and an install must never run two connect
// clients at once: the platform takes (client_id, instance_id) as one
// in-memory instance, so two processes under it would split one instance's
// traffic between them. The lease is what keeps them apart.
//
// The lease is a loopback listener. Holding it means having bound
// 127.0.0.1:port, where the port and an authentication key are drawn from the
// install's instance id, so the app and the extension agree on both without
// sharing any storage. That works across the sandbox and across the root
// boundary of the direct build's system extension, and the kernel releases the
// port when a process dies, so a crash on either side frees the lease.
//
// A process builds its device only after it holds the lease, and gives the
// lease up only after that device's close has completed (ClientLeaseHold), so
// the old client is gone before the new one starts.
//
// A process that finds the lease held asks the holder to release it, with a
// challenge and answer keyed by the lease key: the holder sends a nonce, the
// requester answers with its role under an hmac of the nonce, and the holder
// answers with its decision under an hmac of both. The app honors the tunnel's
// request (it closes its device and then releases); the tunnel refuses every
// request, since the VPN keeps the client until it stops. An endpoint that
// cannot answer under the key is not this install's.
package sdk

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The roles a lease is taken in. The app gives the lease up to the tunnel;
// the tunnel gives it up to nobody.
const (
	ClientLeaseRoleApp    = "app"
	ClientLeaseRoleTunnel = "tunnel"
)

// Protocol facts of the release request.
const clientLeaseProtocolVersion byte = 1

var clientLeaseMagic = [4]byte{'U', 'R', 'C', 'L'}

const (
	clientLeaseRoleByteApp    byte = 1
	clientLeaseRoleByteTunnel byte = 2
)

const (
	clientLeaseAnswerReleasing byte = 1
	clientLeaseAnswerRefused   byte = 2
)

const clientLeaseNonceSize = 32

// What one release request learned about the holder.
type clientLeaseRequestOutcome int

const (
	// no answer under the install's key: the endpoint is not this install's,
	// or it did not answer in time
	clientLeaseRequestUnknown clientLeaseRequestOutcome = iota
	// this install's holder will release once its device has closed
	clientLeaseRequestReleasing
	// this install's holder keeps the lease
	clientLeaseRequestRefused
)

var errClientLeaseClosed = errors.New("client lease is closed")

// Another process of this install holds the client and answered that it keeps
// it, or did not release it within the wait.
var errClientLeaseHeldByInstall = errors.New("the client is held by another process of this install")

type clientLeaseSettings struct {
	// The loopback address both processes bind. They must bind this exact
	// address: a specific bind is exclusive, a wildcard one is not.
	HostName string
	// The lease port is drawn from [PortRangeStart, PortRangeStart + PortRangeCount)
	// by the instance id, so both processes of an install agree on it and two
	// installs on one machine rarely meet. Below the ephemeral range, and
	// beside the device rpc's 12000-12100.
	PortRangeStart int
	PortRangeCount int
	// Bounds one release request end to end: dial, challenge and answer.
	RequestTimeout time.Duration
	// Between bind attempts while another process holds the lease.
	AcquireRetryInterval time.Duration
	// After Acquire went ahead without the lease, the background attempts back
	// off from AcquireRetryInterval to this.
	BackgroundRetryMaxInterval time.Duration
	// The most release requests a holder serves at once. A connection beyond
	// it is closed unanswered, so a flood cannot grow the holder's work.
	MaxConcurrentRequests int
}

func defaultClientLeaseSettings() *clientLeaseSettings {
	return &clientLeaseSettings{
		HostName:                   "127.0.0.1",
		PortRangeStart:             12200,
		PortRangeCount:             800,
		RequestTimeout:             2 * time.Second,
		AcquireRetryInterval:       250 * time.Millisecond,
		BackgroundRetryMaxInterval: 30 * time.Second,
		MaxConcurrentRequests:      4,
	}
}

// The port and key of an instance's lease. Both are fixed by the instance id
// alone, which both processes of an install already hold.
func clientLeaseEndpoint(instanceId *Id, settings *clientLeaseSettings) (port int, key [32]byte) {
	portHash := sha256.Sum256(append([]byte("urnetwork client lease port v1"), instanceId.id[:]...))
	count := max(settings.PortRangeCount, 1)
	port = settings.PortRangeStart + int(binary.BigEndian.Uint32(portHash[:4])%uint32(count))
	key = sha256.Sum256(append([]byte("urnetwork client lease key v1"), instanceId.id[:]...))
	return
}

// Fires on the holder when this install's tunnel asks for the client and the
// holder's role gives it up. It runs on the request's own goroutine and must
// return promptly: the owner closes its device and the lease releases when the
// close has completed.
type ClientLeaseReleaseRequestListener interface {
	ClientLeaseReleaseRequested()
}

// One process's view of an instance's lease. Safe for concurrent use. Reuse
// one ClientLease per instance in a process: a device that replaces another in
// the same process takes a new hold while the old one still runs, so the lease
// is never let go in between.
type ClientLease struct {
	ctx      context.Context
	cancel   context.CancelFunc
	settings *clientLeaseSettings
	log      connect.Logger

	role    byte
	address string
	port    int
	key     [32]byte

	stateLock  sync.Mutex
	listener   net.Listener
	holds      int
	closed     bool
	background bool
	held       *connect.MonitorValue[bool]

	requestSlots           chan struct{}
	releaseRequestListener *connect.CallbackList[ClientLeaseReleaseRequestListener]
}

// The lease of the client `instanceId` names, taken in `role`
// (ClientLeaseRoleApp or ClientLeaseRoleTunnel). Holds nothing until
// TryAcquire or Acquire.
func NewClientLease(instanceId *Id, role string) (*ClientLease, error) {
	return newClientLease(context.Background(), instanceId, role, defaultClientLeaseSettings())
}

func newClientLease(ctx context.Context, instanceId *Id, role string, settings *clientLeaseSettings) (*ClientLease, error) {
	if instanceId == nil {
		return nil, errors.New("client lease needs an instance id")
	}
	var roleByte byte
	switch role {
	case ClientLeaseRoleApp:
		roleByte = clientLeaseRoleByteApp
	case ClientLeaseRoleTunnel:
		roleByte = clientLeaseRoleByteTunnel
	default:
		return nil, fmt.Errorf("unknown client lease role %q", role)
	}
	port, key := clientLeaseEndpoint(instanceId, settings)
	cancelCtx, cancel := context.WithCancel(ctx)
	return &ClientLease{
		ctx:                    cancelCtx,
		cancel:                 cancel,
		settings:               settings,
		log:                    connect.DefaultLogger(),
		role:                   roleByte,
		address:                net.JoinHostPort(settings.HostName, fmt.Sprintf("%d", port)),
		port:                   port,
		key:                    key,
		held:                   connect.NewMonitorValue(false),
		requestSlots:           make(chan struct{}, max(settings.MaxConcurrentRequests, 1)),
		releaseRequestListener: connect.NewCallbackList[ClientLeaseReleaseRequestListener](),
	}, nil
}

// The loopback port of the lease, for logs.
func (self *ClientLease) GetPort() int {
	return self.port
}

// Whether this process holds the lease now.
func (self *ClientLease) GetHeld() bool {
	return self.held.Value()
}

func (self *ClientLease) AddReleaseRequestListener(listener ClientLeaseReleaseRequestListener) Sub {
	callbackId := self.releaseRequestListener.Add(listener)
	return newSub(func() {
		self.releaseRequestListener.Remove(callbackId)
	})
}

// One attempt to take the lease, with no wait and no request to the holder.
// A hold when this process holds the lease, else nil. The app takes the lease
// this way: it waits for the tunnel to give it up rather than asking.
func (self *ClientLease) TryAcquire() *ClientLeaseHold {
	hold, err := self.bindHold()
	if err != nil {
		return nil
	}
	return hold
}

// Takes the lease, asking the holder to release it, for up to
// `timeoutMilliseconds`. The tunnel takes the lease this way before it builds
// its device.
//
// When this install's holder answered and still holds the lease at the end of
// the wait, this fails with errClientLeaseHeldByInstall and the caller must
// not start its client. When no holder ever answered under the install's key,
// the port is held by something that is not this install, so no client of
// this install can be running behind it: this returns a hold, the caller
// starts its client, and the lease keeps trying to bind in the background so
// it is held as soon as the port frees (GetHeld).
func (self *ClientLease) Acquire(timeoutMilliseconds int64) (*ClientLeaseHold, error) {
	return self.acquire(time.Duration(timeoutMilliseconds) * time.Millisecond)
}

func (self *ClientLease) acquire(timeout time.Duration) (*ClientLeaseHold, error) {
	deadline := time.Now().Add(timeout)
	installAnswered := false
	for {
		hold, err := self.bindHold()
		if err != nil {
			return nil, err
		}
		if hold != nil {
			return hold, nil
		}
		switch self.requestRelease() {
		case clientLeaseRequestReleasing, clientLeaseRequestRefused:
			installAnswered = true
		}
		if !time.Now().Before(deadline) {
			if installAnswered {
				return nil, errClientLeaseHeldByInstall
			}
			self.log.Infof("[lease]port %d is held outside this install; starting without the lease and retrying in the background\n", self.port)
			hold, err := self.unboundHold()
			if err != nil {
				return nil, err
			}
			self.startBackgroundAcquire()
			return hold, nil
		}
		select {
		case <-self.ctx.Done():
			return nil, errClientLeaseClosed
		case <-time.After(min(self.settings.AcquireRetryInterval, max(time.Until(deadline), 0))):
		}
	}
}

// A hold on the lease when this process holds it or can bind it now, else
// nil; an error only once the lease is closed. Finding the lease held and
// counting the new hold are one step under stateLock, so a hold that ends
// meanwhile cannot let the port go under the new one.
func (self *ClientLease) bindHold() (*ClientLeaseHold, error) {
	hold, err := func() (*ClientLeaseHold, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return nil, errClientLeaseClosed
		}
		if self.listener != nil {
			return self.newHoldWithLock(), nil
		}
		return nil, nil
	}()
	if err != nil || hold != nil {
		return hold, err
	}

	listener, err := net.Listen("tcp", self.address)
	if err != nil {
		// held by another process, or the address is unusable
		return nil, nil
	}
	hold, installed, err := func() (*ClientLeaseHold, bool, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return nil, false, errClientLeaseClosed
		}
		if self.listener == nil {
			self.listener = listener
			self.held.Set(true)
			return self.newHoldWithLock(), true, nil
		}
		// another bind of this process installed its listener first
		return self.newHoldWithLock(), false, nil
	}()
	if !installed {
		listener.Close()
		return hold, err
	}
	self.log.Infof("[lease]holding port %d\n", self.port)
	go self.serve(listener)
	return hold, nil
}

// Binds the lease port for the holds that already exist, from the background
// attempts. Whether to stop trying: the port is held, no hold is left, or the
// lease is closed. A listener is never installed for zero holds, so the last
// hold's end cannot be followed by a bind that nobody lets go.
func (self *ClientLease) bindForHolds() bool {
	wanted := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return !self.closed && self.listener == nil && 0 < self.holds
	}()
	if !wanted {
		return true
	}
	listener, err := net.Listen("tcp", self.address)
	if err != nil {
		return false
	}
	installed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || self.listener != nil || self.holds == 0 {
			return false
		}
		self.listener = listener
		self.held.Set(true)
		return true
	}()
	if !installed {
		listener.Close()
		return true
	}
	self.log.Infof("[lease]holding port %d after starting without it\n", self.port)
	go self.serve(listener)
	return true
}

// Answers release requests on the held port until the listener closes.
func (self *ClientLease) serve(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		select {
		case self.requestSlots <- struct{}{}:
			go func() {
				defer func() { <-self.requestSlots }()
				self.answer(conn)
			}()
		default:
			conn.Close()
		}
	}
}

// One release request, on the holder.
func (self *ClientLease) answer(conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(self.settings.RequestTimeout))

	var nonce [clientLeaseNonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return
	}
	hello := make([]byte, 0, len(clientLeaseMagic)+1+clientLeaseNonceSize)
	hello = append(hello, clientLeaseMagic[:]...)
	hello = append(hello, clientLeaseProtocolVersion)
	hello = append(hello, nonce[:]...)
	if _, err := conn.Write(hello); err != nil {
		return
	}

	request := make([]byte, 1+sha256.Size)
	if _, err := io.ReadFull(conn, request); err != nil {
		return
	}
	requesterRole := request[0]
	requestMac := request[1:]
	if !hmac.Equal(requestMac, clientLeaseRequestMac(self.key, requesterRole, nonce)) {
		// not this install's key: no answer at all, so nothing here can be
		// mistaken for this install's holder
		return
	}

	answer := clientLeaseAnswerRefused
	if self.role == clientLeaseRoleByteApp && requesterRole == clientLeaseRoleByteTunnel {
		answer = clientLeaseAnswerReleasing
		// the owner is told before the answer goes out, so "releasing" is
		// only ever said once the release is under way
		self.log.Infof("[lease]the tunnel asked for the client on port %d\n", self.port)
		for _, listener := range self.releaseRequestListener.Get() {
			listener.ClientLeaseReleaseRequested()
		}
	}
	reply := make([]byte, 0, 1+sha256.Size)
	reply = append(reply, answer)
	reply = append(reply, clientLeaseAnswerMac(self.key, answer, nonce, requestMac)...)
	conn.Write(reply)
}

// One release request, on the requester.
func (self *ClientLease) requestRelease() clientLeaseRequestOutcome {
	dialer := net.Dialer{Timeout: self.settings.RequestTimeout}
	conn, err := dialer.DialContext(self.ctx, "tcp", self.address)
	if err != nil {
		return clientLeaseRequestUnknown
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(self.settings.RequestTimeout))

	hello := make([]byte, len(clientLeaseMagic)+1+clientLeaseNonceSize)
	if _, err := io.ReadFull(conn, hello); err != nil {
		return clientLeaseRequestUnknown
	}
	if [4]byte(hello[:4]) != clientLeaseMagic || hello[4] != clientLeaseProtocolVersion {
		return clientLeaseRequestUnknown
	}
	nonce := [clientLeaseNonceSize]byte(hello[5:])

	requestMac := clientLeaseRequestMac(self.key, self.role, nonce)
	request := make([]byte, 0, 1+sha256.Size)
	request = append(request, self.role)
	request = append(request, requestMac...)
	if _, err := conn.Write(request); err != nil {
		return clientLeaseRequestUnknown
	}

	reply := make([]byte, 1+sha256.Size)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return clientLeaseRequestUnknown
	}
	answer := reply[0]
	if !hmac.Equal(reply[1:], clientLeaseAnswerMac(self.key, answer, nonce, requestMac)) {
		return clientLeaseRequestUnknown
	}
	switch answer {
	case clientLeaseAnswerReleasing:
		return clientLeaseRequestReleasing
	case clientLeaseAnswerRefused:
		return clientLeaseRequestRefused
	default:
		return clientLeaseRequestUnknown
	}
}

func clientLeaseRequestMac(key [32]byte, role byte, nonce [clientLeaseNonceSize]byte) []byte {
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte("urnetwork client lease release"))
	mac.Write([]byte{clientLeaseProtocolVersion, role})
	mac.Write(nonce[:])
	return mac.Sum(nil)
}

func clientLeaseAnswerMac(key [32]byte, answer byte, nonce [clientLeaseNonceSize]byte, requestMac []byte) []byte {
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte("urnetwork client lease answer"))
	mac.Write([]byte{clientLeaseProtocolVersion, answer})
	mac.Write(nonce[:])
	mac.Write(requestMac)
	return mac.Sum(nil)
}

// Keeps binding until the lease is held, the last hold ends or the lease
// closes. Started when Acquire went ahead with the port held outside this
// install. Each attempt also asks the holder, so a holder of this install that
// took the port meanwhile gives it up.
func (self *ClientLease) startBackgroundAcquire() {
	started := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.background || self.closed {
			return false
		}
		self.background = true
		return true
	}()
	if !started {
		return
	}
	go func() {
		defer func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.background = false
		}()
		interval := self.settings.AcquireRetryInterval
		for {
			if self.bindForHolds() {
				return
			}
			self.requestRelease()
			select {
			case <-self.ctx.Done():
				return
			case <-time.After(interval):
			}
			interval = min(2*interval, max(self.settings.BackgroundRetryMaxInterval, self.settings.AcquireRetryInterval))
		}
	}()
}

func (self *ClientLease) newHoldWithLock() *ClientLeaseHold {
	self.holds += 1
	return &ClientLeaseHold{lease: self}
}

// A hold with the port not bound, for a client that goes ahead while the port
// is held outside this install.
func (self *ClientLease) unboundHold() (*ClientLeaseHold, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return nil, errClientLeaseClosed
	}
	return self.newHoldWithLock(), nil
}

// Lets the port go. The listener is closed before held reads false, so a
// lease that reads not held has its port free. Closing a listener does not
// wait on its accept loop, so this is safe under stateLock. Must be called
// with stateLock.
func (self *ClientLease) unbindWithLock() bool {
	if self.listener == nil {
		return false
	}
	self.listener.Close()
	self.listener = nil
	self.held.Set(false)
	return true
}

// Ends one hold. The lease is let go when no hold is left.
func (self *ClientLease) endHold() {
	released := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.holds -= 1
		if 0 < self.holds {
			return false
		}
		self.holds = 0
		return self.unbindWithLock()
	}()
	if released {
		self.log.Infof("[lease]released port %d\n", self.port)
	}
}

// Lets the lease go at once, holds or not, and stops every attempt. Only for
// a process that runs no device under the lease any more.
func (self *ClientLease) Close() {
	self.cancel()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.closed = true
	self.unbindWithLock()
}

// The right of one device to run the install's client. A hold is either bound
// to the device it was taken for, and ends when that device's close has
// completed, or released when no device was built. Safe for concurrent use;
// each ending happens once.
type ClientLeaseHold struct {
	lease *ClientLease

	stateLock sync.Mutex
	bound     bool
	ended     bool
}

// Binds this hold to `device`: the hold ends, and the lease is let go when it
// was the last, once the device's close has completed, never before. False
// when the hold has already ended or been bound.
func (self *ClientLeaseHold) BindDevice(device *DeviceLocal) bool {
	if device == nil {
		return false
	}
	return self.bindDone(device.lifecycleDone)
}

// Binds this hold to the close of whatever `done` closes for.
func (self *ClientLeaseHold) bindDone(done <-chan struct{}) bool {
	bound := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ended || self.bound {
			return false
		}
		self.bound = true
		return true
	}()
	if !bound {
		return false
	}
	go func() {
		<-done
		self.end()
	}()
	return true
}

// Ends a hold that no device was built under. A no-op once the hold is bound
// to a device, which ends it itself. Not named Release: gomobile would give
// Objective-C a release selector.
func (self *ClientLeaseHold) End() {
	release := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return !self.bound
	}()
	if release {
		self.end()
	}
}

func (self *ClientLeaseHold) end() {
	ended := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ended {
			return false
		}
		self.ended = true
		return true
	}()
	if ended {
		self.lease.endHold()
	}
}
