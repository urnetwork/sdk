//go:build !js

package sdk

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Lease settings on one free loopback port, so every lease of a test meets on
// it the way the app and the tunnel of one install do.
func testingClientLeaseSettings(t *testing.T) *clientLeaseSettings {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()

	settings := defaultClientLeaseSettings()
	settings.PortRangeStart = port
	settings.PortRangeCount = 1
	settings.RequestTimeout = 2 * time.Second
	settings.AcquireRetryInterval = 5 * time.Millisecond
	settings.BackgroundRetryMaxInterval = 20 * time.Millisecond
	return settings
}

func testingClientLease(t *testing.T, instanceId *Id, role string, settings *clientLeaseSettings) *ClientLease {
	t.Helper()
	lease, err := newClientLease(context.Background(), instanceId, role, settings)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lease.Close)
	return lease
}

// Waits for the lease's held state to become `held`. The state is a monitor,
// so this wakes on the change itself; the bound only fails a broken test.
func testingWaitHeld(t *testing.T, lease *ClientLease, held bool) {
	t.Helper()
	deadline := time.After(testingScaled(10 * time.Second))
	for {
		value, changed := lease.held.Get()
		if value == held {
			return
		}
		select {
		case <-changed:
		case <-deadline:
			t.Fatalf("lease held = %v, want %v", value, held)
		}
	}
}

type testingReleaseRequests struct {
	requests chan struct{}
}

func newTestingReleaseRequests() *testingReleaseRequests {
	return &testingReleaseRequests{requests: make(chan struct{}, 16)}
}

func (self *testingReleaseRequests) ClientLeaseReleaseRequested() {
	self.requests <- struct{}{}
}

func TestClientLeaseEndpointIsFixedByTheInstance(t *testing.T) {
	settings := defaultClientLeaseSettings()
	instanceId := NewId()
	port, key := clientLeaseEndpoint(instanceId, settings)
	samePort, sameKey := clientLeaseEndpoint(instanceId, settings)
	connect.AssertEqual(t, samePort, port)
	connect.AssertEqual(t, sameKey, key)
	connect.AssertEqual(t, settings.PortRangeStart <= port && port < settings.PortRangeStart+settings.PortRangeCount, true)

	_, otherKey := clientLeaseEndpoint(NewId(), settings)
	connect.AssertNotEqual(t, otherKey, key)
	// the key is not the instance id itself
	connect.AssertNotEqual(t, key, sha256.Sum256(instanceId.id[:]))
}

func TestClientLeaseExcludesASecondProcess(t *testing.T) {
	settings := testingClientLeaseSettings(t)
	instanceId := NewId()
	app := testingClientLease(t, instanceId, ClientLeaseRoleApp, settings)
	tunnel := testingClientLease(t, instanceId, ClientLeaseRoleTunnel, settings)

	appHold := app.TryAcquire()
	connect.AssertEqual(t, appHold != nil, true)
	connect.AssertEqual(t, app.GetHeld(), true)
	connect.AssertEqual(t, tunnel.TryAcquire() == nil, true)
	connect.AssertEqual(t, tunnel.GetHeld(), false)

	appHold.End()
	connect.AssertEqual(t, app.GetHeld(), false)
	tunnelHold := tunnel.TryAcquire()
	connect.AssertEqual(t, tunnelHold != nil, true)
	connect.AssertEqual(t, app.TryAcquire() == nil, true)
	tunnelHold.End()
}

// The root of one client per install: the lease outlives the device's close,
// so the next process cannot start its client while the last one still runs.
func TestClientLeaseHoldEndsOnlyAfterTheDeviceCloseCompletes(t *testing.T) {
	settings := testingClientLeaseSettings(t)
	instanceId := NewId()
	app := testingClientLease(t, instanceId, ClientLeaseRoleApp, settings)
	tunnel := testingClientLease(t, instanceId, ClientLeaseRoleTunnel, settings)

	hold := app.TryAcquire()
	deviceDone := make(chan struct{})
	connect.AssertEqual(t, hold.bindDone(deviceDone), true)
	// bound: an explicit release cannot end it, and it binds once
	hold.End()
	connect.AssertEqual(t, hold.bindDone(make(chan struct{})), false)
	connect.AssertEqual(t, app.GetHeld(), true)
	connect.AssertEqual(t, tunnel.TryAcquire() == nil, true)

	close(deviceDone)
	testingWaitHeld(t, app, false)
	connect.AssertEqual(t, tunnel.TryAcquire() != nil, true)
}

// A device that replaces another in the same process takes its hold while the
// old one still closes, so the lease is never free in between.
func TestClientLeaseIsHeldUntilTheLastHoldEnds(t *testing.T) {
	settings := testingClientLeaseSettings(t)
	instanceId := NewId()
	tunnel := testingClientLease(t, instanceId, ClientLeaseRoleTunnel, settings)
	app := testingClientLease(t, instanceId, ClientLeaseRoleApp, settings)

	oldHold := tunnel.TryAcquire()
	newHold, err := tunnel.Acquire(1000)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, newHold != nil, true)

	// the old device's hold ends: the new one keeps the port
	oldHold.End()
	connect.AssertEqual(t, tunnel.GetHeld(), true)
	connect.AssertEqual(t, app.TryAcquire() == nil, true)
	// ending a hold twice cannot end another's
	oldHold.End()
	connect.AssertEqual(t, tunnel.GetHeld(), true)

	newHold.End()
	connect.AssertEqual(t, tunnel.GetHeld(), false)
	connect.AssertEqual(t, app.TryAcquire() != nil, true)
}

// The tunnel asks, the app's holder is told, and the tunnel gets the lease
// only once the app has let it go.
func TestClientLeaseAppHolderReleasesToTheTunnel(t *testing.T) {
	settings := testingClientLeaseSettings(t)
	instanceId := NewId()
	app := testingClientLease(t, instanceId, ClientLeaseRoleApp, settings)
	tunnel := testingClientLease(t, instanceId, ClientLeaseRoleTunnel, settings)
	requests := newTestingReleaseRequests()
	app.AddReleaseRequestListener(requests)

	appHold := app.TryAcquire()
	type acquired struct {
		hold *ClientLeaseHold
		err  error
	}
	tunnelAcquired := make(chan acquired, 1)
	go func() {
		hold, err := tunnel.Acquire(10000)
		tunnelAcquired <- acquired{hold: hold, err: err}
	}()

	select {
	case <-requests.requests:
	case <-time.After(testingScaled(10 * time.Second)):
		t.Fatal("the app's holder was not asked")
	}
	// asked but not yet released: the tunnel does not hold it
	connect.AssertEqual(t, tunnel.GetHeld(), false)
	connect.AssertEqual(t, app.GetHeld(), true)

	appHold.End()
	var result acquired
	select {
	case result = <-tunnelAcquired:
	case <-time.After(testingScaled(10 * time.Second)):
		t.Fatal("the tunnel did not take the client")
	}
	connect.AssertEqual(t, result.err, nil)
	connect.AssertEqual(t, result.hold != nil, true)
	connect.AssertEqual(t, tunnel.GetHeld(), true)
}

// The VPN keeps the client until it stops: a tunnel holder refuses, and a
// requester that heard this install's refusal does not start its client.
func TestClientLeaseTunnelHolderRefuses(t *testing.T) {
	settings := testingClientLeaseSettings(t)
	instanceId := NewId()
	tunnel := testingClientLease(t, instanceId, ClientLeaseRoleTunnel, settings)
	requests := newTestingReleaseRequests()
	tunnel.AddReleaseRequestListener(requests)
	tunnel.TryAcquire()

	nextTunnel := testingClientLease(t, instanceId, ClientLeaseRoleTunnel, settings)
	hold, err := nextTunnel.Acquire(100)
	connect.AssertEqual(t, errors.Is(err, errClientLeaseHeldByInstall), true)
	connect.AssertEqual(t, hold == nil, true)
	connect.AssertEqual(t, len(requests.requests), 0)

	app := testingClientLease(t, instanceId, ClientLeaseRoleApp, settings)
	connect.AssertEqual(t, app.requestRelease(), clientLeaseRequestRefused)
	connect.AssertEqual(t, nextTunnel.requestRelease(), clientLeaseRequestRefused)
}

func TestClientLeaseAppHolderRefusesAnotherApp(t *testing.T) {
	settings := testingClientLeaseSettings(t)
	instanceId := NewId()
	app := testingClientLease(t, instanceId, ClientLeaseRoleApp, settings)
	requests := newTestingReleaseRequests()
	app.AddReleaseRequestListener(requests)
	app.TryAcquire()

	otherApp := testingClientLease(t, instanceId, ClientLeaseRoleApp, settings)
	connect.AssertEqual(t, otherApp.requestRelease(), clientLeaseRequestRefused)
	tunnel := testingClientLease(t, instanceId, ClientLeaseRoleTunnel, settings)
	connect.AssertEqual(t, tunnel.requestRelease(), clientLeaseRequestReleasing)
	connect.AssertEqual(t, len(requests.requests), 1)
}

// A port held outside this install cannot hide a client of it, so the tunnel
// starts, and takes the lease once the port frees.
func TestClientLeaseForeignHolderLetsTheTunnelStartAndRetries(t *testing.T) {
	settings := testingClientLeaseSettings(t)
	address := net.JoinHostPort(settings.HostName, strconv.Itoa(settings.PortRangeStart))
	squatter, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := squatter.Accept()
			if err != nil {
				return
			}
			conn.Write([]byte("not a lease"))
			conn.Close()
		}
	}()

	tunnel := testingClientLease(t, NewId(), ClientLeaseRoleTunnel, settings)
	hold, err := tunnel.Acquire(50)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, hold != nil, true)
	connect.AssertEqual(t, tunnel.GetHeld(), false)

	squatter.Close()
	testingWaitHeld(t, tunnel, true)

	hold.End()
	testingWaitHeld(t, tunnel, false)
}

// Another install's holder on the same port does not answer this install's
// key, and is never told to release.
func TestClientLeaseAnotherInstallIsNotAnswered(t *testing.T) {
	settings := testingClientLeaseSettings(t)
	other := testingClientLease(t, NewId(), ClientLeaseRoleApp, settings)
	requests := newTestingReleaseRequests()
	other.AddReleaseRequestListener(requests)
	other.TryAcquire()

	tunnel := testingClientLease(t, NewId(), ClientLeaseRoleTunnel, settings)
	connect.AssertEqual(t, tunnel.requestRelease(), clientLeaseRequestUnknown)
	connect.AssertEqual(t, len(requests.requests), 0)
	connect.AssertEqual(t, other.GetHeld(), true)
}

// An answer that is not under the install's key is not this install's, even
// when it says it releases.
func TestClientLeaseForgedAnswerIsUnknown(t *testing.T) {
	settings := testingClientLeaseSettings(t)
	address := net.JoinHostPort(settings.HostName, strconv.Itoa(settings.PortRangeStart))
	forger, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer forger.Close()
	go func() {
		conn, err := forger.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		hello := append(append([]byte{}, clientLeaseMagic[:]...), clientLeaseProtocolVersion)
		hello = append(hello, make([]byte, clientLeaseNonceSize)...)
		conn.Write(hello)
		request := make([]byte, 1+sha256.Size)
		io.ReadFull(conn, request)
		reply := append([]byte{clientLeaseAnswerReleasing}, make([]byte, sha256.Size)...)
		conn.Write(reply)
	}()

	tunnel := testingClientLease(t, NewId(), ClientLeaseRoleTunnel, settings)
	connect.AssertEqual(t, tunnel.requestRelease(), clientLeaseRequestUnknown)
}

// A crash closes the holder's listener with the process, and the other side
// takes the lease at once.
func TestClientLeaseCrashFreesTheLease(t *testing.T) {
	settings := testingClientLeaseSettings(t)
	instanceId := NewId()
	app, err := newClientLease(context.Background(), instanceId, ClientLeaseRoleApp, settings)
	if err != nil {
		t.Fatal(err)
	}
	hold := app.TryAcquire()
	// the device never closes: the process dies under it
	hold.bindDone(make(chan struct{}))

	tunnel := testingClientLease(t, instanceId, ClientLeaseRoleTunnel, settings)
	connect.AssertEqual(t, tunnel.TryAcquire() == nil, true)
	app.Close()
	tunnelHold, err := tunnel.Acquire(10000)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, tunnelHold != nil, true)
	connect.AssertEqual(t, tunnel.GetHeld(), true)
}

// A connection beyond the holder's request bound is closed unanswered, so a
// flood cannot grow the holder's work.
func TestClientLeaseRequestsBeyondTheBoundAreClosed(t *testing.T) {
	settings := testingClientLeaseSettings(t)
	settings.MaxConcurrentRequests = 1
	app := testingClientLease(t, NewId(), ClientLeaseRoleApp, settings)
	app.TryAcquire()
	address := net.JoinHostPort(settings.HostName, strconv.Itoa(settings.PortRangeStart))

	first, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	// the hello proves the first request holds the one slot
	hello := make([]byte, len(clientLeaseMagic)+1+clientLeaseNonceSize)
	_, err = io.ReadFull(first, hello)
	connect.AssertEqual(t, err, nil)

	second, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	second.SetDeadline(time.Now().Add(testingScaled(10 * time.Second)))
	_, err = io.ReadFull(second, make([]byte, 1))
	connect.AssertEqual(t, errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF), true)
}

func TestClientLeaseRejectsAnUnknownRole(t *testing.T) {
	_, err := NewClientLease(NewId(), "provider")
	connect.AssertNotEqual(t, err, nil)
	_, err = NewClientLease(nil, ClientLeaseRoleApp)
	connect.AssertNotEqual(t, err, nil)
}

func TestClientLeaseClosedTakesNothing(t *testing.T) {
	settings := testingClientLeaseSettings(t)
	lease := testingClientLease(t, NewId(), ClientLeaseRoleTunnel, settings)
	lease.Close()
	connect.AssertEqual(t, lease.TryAcquire() == nil, true)
	_, err := lease.Acquire(10)
	connect.AssertNotEqual(t, err, nil)
}
