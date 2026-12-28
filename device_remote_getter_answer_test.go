// Every getter of a DeviceRemote answers at once while the device process
// holds every rpc (device_remote_getter_read.go). The apps call the getters on
// their main thread, and a getter that waited for its own rpc froze that
// thread for as long as the device process took to answer: the residual of the
// apple launch hang, whose main thread waited in the Go runtime under a getter.
//
// The transport is held rather than slow: once the remote has synced, no
// answer of the device process reaches it until the test releases the gate, so
// a getter that waits for its rpc does not return at all. The bound only ends a
// broken run; a passing getter returns without waiting on anything.
package sdk

import (
	"bytes"
	"context"
	"net"
	"net/rpc"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Ends a broken run. A getter that answers from the remote's own state
// returns in microseconds; one that waits for its rpc never returns while the
// gate is held.
const deviceRemoteGetterTestBound = 5 * time.Second

// Holds the device process's answers on their way to the remote while held.
// An answer already being read when the gate closes is kept too, until the
// release, so no answer slips through. It also tells when the remote has
// written a call's request, the barrier for a call the device then holds.
type deviceRpcAnswerGate struct {
	stateLock sync.Mutex
	held      bool
	release   chan struct{}
	// the service methods watched for, each closed once its request is written
	serviceMethodWrittens map[string]chan struct{}
	// the service methods whose next request breaks the stream instead of
	// reaching the device process
	failServiceMethods map[string]bool
}

func newDeviceRpcAnswerGate() *deviceRpcAnswerGate {
	return &deviceRpcAnswerGate{
		release:               make(chan struct{}),
		serviceMethodWrittens: map[string]chan struct{}{},
	}
}

// Closed once the remote has written a request for `serviceMethod`. The
// device rpc writes a request's header, which names its service method, and
// its body in one write.
func (self *deviceRpcAnswerGate) requestWritten(serviceMethod string) <-chan struct{} {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	written := make(chan struct{})
	self.serviceMethodWrittens[serviceMethod] = written
	return written
}

func (self *deviceRpcAnswerGate) wrote(b []byte) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for serviceMethod, written := range self.serviceMethodWrittens {
		if bytes.Contains(b, []byte(serviceMethod)) {
			close(written)
			delete(self.serviceMethodWrittens, serviceMethod)
		}
	}
}

func (self *deviceRpcAnswerGate) hold() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.held = true
}

// Idempotent.
func (self *deviceRpcAnswerGate) open() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.held {
		self.held = false
		close(self.release)
	}
}

func (self *deviceRpcAnswerGate) wait() {
	self.stateLock.Lock()
	held := self.held
	release := self.release
	self.stateLock.Unlock()
	if held {
		<-release
	}
}

// The forward stream of the remote: it writes the remote's calls and reads
// the device process's answers, which the gate holds.
type gatedDeviceRpcConn struct {
	net.Conn
	gate *deviceRpcAnswerGate
}

func (self *gatedDeviceRpcConn) Read(b []byte) (int, error) {
	self.gate.wait()
	n, err := self.Conn.Read(b)
	self.gate.wait()
	return n, err
}

func (self *gatedDeviceRpcConn) Write(b []byte) (int, error) {
	if self.gate.failsWrite(b) {
		// the device process goes away as the request is sent: it never has it
		self.Conn.Close()
		return 0, net.ErrClosed
	}
	n, err := self.Conn.Write(b)
	self.gate.wrote(b[:n])
	return n, err
}

type gatedDeviceRpcDialer struct {
	deviceRpcDialer
	gate *deviceRpcAnswerGate
}

func (self *gatedDeviceRpcDialer) Dial(ctx context.Context) (net.Conn, net.Conn, error) {
	forward, reverse, err := self.deviceRpcDialer.Dial(ctx)
	if err != nil {
		return nil, nil, err
	}
	return &gatedDeviceRpcConn{Conn: forward, gate: self.gate}, reverse, nil
}

// A remote synced with a device process in this test process, whose answers
// pass the gate until the test holds it.
func newGatedDeviceRemote(t *testing.T) (*DeviceLocal, *DeviceRemote, *deviceRpcAnswerGate) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	clientId := connect.NewId()
	instanceId := NewId()
	rpcSettings := defaultDeviceRpcSettings()
	deviceLocal, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", instanceId, testDeviceLocalSettingsRpc(), clientId)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(deviceLocal.Close)
	gate := newDeviceRpcAnswerGate()
	dialer := &gatedDeviceRpcDialer{
		deviceRpcDialer: testing_deviceRpcDialer(rpcSettings),
		gate:            gate,
	}
	deviceRemote, err := newDeviceRemoteWithOverrides(networkSpace, byJwt, instanceId, rpcSettings, clientId, dialer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(deviceRemote.Close)
	// the gate opens before the remote closes, so nothing it held outlives the test
	t.Cleanup(gate.open)
	// The remote dials as it is made, so no Sync: one that lands after the run
	// loop took its first sync request replaces that session as soon as it is
	// up, and the session the test then holds is the next one, whose sync the
	// gate holds and which carries the test's first calls instead of their rpcs
	if !deviceRemote.waitForSync(10 * time.Second) {
		t.Fatal("the remote did not sync with the device process")
	}
	return deviceLocal, deviceRemote, gate
}

// The reads of a DeviceRemote: every exported method named Get, and the reads
// named otherwise. Not GetConnectLocationChecked, a live observation by its
// contract, which answers an error rather than a value the remote knows: no
// app calls it, and none may on a main thread.
func deviceRemoteGetterNames() []string {
	otherReads := []string{
		"ProbeSuiteRunning",
	}
	liveReads := []string{
		"GetConnectLocationChecked",
	}
	remoteType := reflect.TypeOf((*DeviceRemote)(nil))
	var names []string
	for i := 0; i < remoteType.NumMethod(); i += 1 {
		name := remoteType.Method(i).Name
		if slices.Contains(liveReads, name) {
			continue
		}
		if strings.HasPrefix(name, "Get") || slices.Contains(otherReads, name) {
			names = append(names, name)
		}
	}
	return names
}

// Calls the read `name` with zero arguments.
func callDeviceRemoteGetter(remote *DeviceRemote, name string) {
	method := reflect.ValueOf(remote).MethodByName(name)
	methodType := method.Type()
	args := make([]reflect.Value, methodType.NumIn())
	for i := range args {
		args[i] = reflect.Zero(methodType.In(i))
	}
	method.Call(args)
}

// Calls every read of `remote` at once, and returns the reads that have not
// answered once the bound ends a broken run: each waits on something the
// device process holds. A read that answers from the remote's own state
// returns in microseconds; a waiting one is still waiting when the test opens
// the gate.
func deviceRemoteGettersWaiting(remote *DeviceRemote) []string {
	names := deviceRemoteGetterNames()
	var stateLock sync.Mutex
	nameAnswered := map[string]bool{}
	var answers sync.WaitGroup
	for _, name := range names {
		answers.Add(1)
		go func() {
			defer answers.Done()
			callDeviceRemoteGetter(remote, name)
			stateLock.Lock()
			defer stateLock.Unlock()
			nameAnswered[name] = true
		}()
	}
	answered := make(chan struct{})
	go func() {
		defer close(answered)
		answers.Wait()
	}()
	select {
	case <-answered:
	case <-time.After(deviceRemoteGetterTestBound):
	}

	stateLock.Lock()
	defer stateLock.Unlock()
	var waiting []string
	for _, name := range names {
		if !nameAnswered[name] {
			waiting = append(waiting, name)
		}
	}
	return waiting
}

func TestDeviceRemoteGettersAnswerWhileTheDeviceProcessHoldsEveryRpc(t *testing.T) {
	_, deviceRemote, gate := newGatedDeviceRemote(t)
	names := deviceRemoteGetterNames()
	for _, name := range []string{"GetConnectEnabled", "GetTunnelStarted", "GetContractStatus", "ProbeSuiteRunning"} {
		if !slices.Contains(names, name) {
			t.Fatalf("the getters found do not include %s: the enumeration is broken", name)
		}
	}

	gate.hold()

	if waiting := deviceRemoteGettersWaiting(deviceRemote); 0 < len(waiting) {
		t.Fatalf("%d of %d getters waited for the device process's answer: %s",
			len(waiting), len(names), strings.Join(waiting, ", "))
	}
}

// A connect view that opens its grid adds a listener to the remote's window
// monitor (ConnectViewController.setGridForGeneration), an rpc to the
// device process. The add held stateLock across that rpc, so every getter
// waited while the device process took to answer it; the source check for an
// rpc under stateLock missed it, since its type argument has brackets of its
// own. Here the device process holds the add's answer, and every getter must
// answer meanwhile, those that read nothing from the device process too.
func TestDeviceRemoteGettersAnswerWhileTheDeviceProcessHoldsAWindowMonitorAdd(t *testing.T) {
	_, deviceRemote, gate := newGatedDeviceRemote(t)
	names := deviceRemoteGetterNames()
	for _, name := range []string{"GetClientJwt", "GetAuthLogoutCause", "GetConnectEnabled"} {
		if !slices.Contains(names, name) {
			t.Fatalf("the getters found do not include %s: the enumeration is broken", name)
		}
	}

	addWritten := gate.requestWritten("DeviceLocalRpc.AddWindowMonitorEventListener")
	gate.hold()
	addReturned := make(chan func())
	go func() {
		addReturned <- deviceRemote.windowMonitor().AddMonitorEventCallback(func(
			windowExpandEvent *connect.WindowExpandEvent,
			providerEvents map[connect.Id]*connect.ProviderEvent,
			reset bool,
		) {
		})
	}()
	select {
	case <-addWritten:
	case <-time.After(deviceRemoteGetterTestBound):
		t.Fatal("the window monitor's add never reached the device process")
	}

	waiting := deviceRemoteGettersWaiting(deviceRemote)
	select {
	case <-addReturned:
		t.Fatal("the window monitor's add returned before the device process answered it")
	default:
	}
	if 0 < len(waiting) {
		t.Fatalf("%d of %d getters waited while the device process held the window monitor's add: %s",
			len(waiting), len(names), strings.Join(waiting, ", "))
	}

	gate.open()
	select {
	case unsub := <-addReturned:
		unsub()
	case <-time.After(deviceRemoteGetterTestBound):
		t.Fatal("the window monitor's add did not return once the device process answered it")
	}
}

// Signals the end of the background work of `key` on the returned channel,
// which keeps up to 16.
func deviceRemoteBackgroundRuns(remote *DeviceRemote, key string) <-chan struct{} {
	runs := make(chan struct{}, 16)
	remote.stateLock.Lock()
	defer remote.stateLock.Unlock()
	remote.testingAfterBackground = func(runKey string) {
		if runKey != key {
			return
		}
		select {
		case runs <- struct{}{}:
		default:
		}
	}
	return runs
}

func waitDeviceRemoteBackgroundRun(t *testing.T, runs <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-runs:
	case <-time.After(deviceRemoteGetterTestBound):
		t.Fatal(what)
	}
}

type routeLocalChangeListenerFunc func(routeLocal bool)

func (self routeLocalChangeListenerFunc) RouteLocalChanged(routeLocal bool) {
	self(routeLocal)
}

// A getter answers what the remote knew at once, also while the device
// process holds the read it started, and answers what that read learned once
// it lands.
func TestDeviceRemoteGetterAnswersWhatItsBackgroundReadLearned(t *testing.T) {
	deviceLocal, deviceRemote, gate := newGatedDeviceRemote(t)
	runs := deviceRemoteBackgroundRuns(deviceRemote, "DeviceLocalRpc.GetRouteLocal")

	initial := deviceRemote.GetRouteLocal()
	waitDeviceRemoteBackgroundRun(t, runs, "the getter's first read never ran")

	// nothing follows route local, so the device reports none of this
	deviceLocal.SetRouteLocal(!initial)
	gate.hold()
	if routeLocal := deviceRemote.GetRouteLocal(); routeLocal != initial {
		t.Fatalf("with the read held the getter answered %t, want %t, what the remote knew", routeLocal, initial)
	}
	gate.open()
	waitDeviceRemoteBackgroundRun(t, runs, "the held read never landed")
	if routeLocal := deviceRemote.GetRouteLocal(); routeLocal != !initial {
		t.Fatalf("after its read landed the getter answered %t, want the device's %t", routeLocal, !initial)
	}
}

// A listener seeds itself from the getters. When the device changed the value
// while nothing followed it, the seed is what the remote knew before, and the
// read the seed started tells the listener the device's value.
func TestDeviceRemoteGetterReadTellsAListenerTheDeviceValueAfterAStaleSeed(t *testing.T) {
	deviceLocal, deviceRemote, _ := newGatedDeviceRemote(t)
	runs := deviceRemoteBackgroundRuns(deviceRemote, "DeviceLocalRpc.GetRouteLocal")

	initial := deviceRemote.GetRouteLocal()
	waitDeviceRemoteBackgroundRun(t, runs, "the getter's first read never ran")

	// nothing follows route local, so the device reports none of this
	deviceLocal.SetRouteLocal(!initial)

	told := make(chan bool, 4)
	sub := deviceRemote.AddRouteLocalChangeListener(routeLocalChangeListenerFunc(func(routeLocal bool) {
		told <- routeLocal
	}))
	defer sub.Close()
	// the seed: what the remote knew, or already what its read learned
	deviceRemote.GetRouteLocal()

	select {
	case routeLocal := <-told:
		if routeLocal != !initial {
			t.Fatalf("the listener was told %t, want the device's %t", routeLocal, !initial)
		}
	case <-time.After(deviceRemoteGetterTestBound):
		t.Fatal("the listener was never told the device's value its seed missed")
	}
}

// A device service whose route local reads each wait until released.
type countedDeviceRpc struct {
	stateLock sync.Mutex
	calls     int
	entered   chan struct{}
	release   chan struct{}
}

func (self *countedDeviceRpc) GetRouteLocal(_ RpcNoArg, routeLocal *bool) error {
	self.stateLock.Lock()
	self.calls += 1
	self.stateLock.Unlock()
	self.entered <- struct{}{}
	<-self.release
	*routeLocal = true
	return nil
}

func (self *countedDeviceRpc) callCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.calls
}

// A getter called while its read is out starts no other read: the calls
// share one read, and one more read follows it, which starts after the last
// call, so the last caller's answer is no older than its call.
func TestDeviceRemoteGetterReadsOneAtATimeAndOnceMoreAfterACallDuringIt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	clientConn, serverConn := net.Pipe()
	backend := &countedDeviceRpc{
		entered: make(chan struct{}, 4),
		release: make(chan struct{}, 4),
	}
	server := rpc.NewServer()
	if err := server.RegisterName("DeviceLocalRpc", backend); err != nil {
		t.Fatal(err)
	}
	go server.ServeConn(serverConn)
	service := &rpcClientWithTimeout{
		ctx:         ctx,
		log:         connect.NewNoopLogger(),
		timeout:     time.Minute,
		closeClient: clientConn.Close,
		client:      newDeviceRpcClient(clientConn),
	}
	remote := &DeviceRemote{
		ctx:             ctx,
		log:             connect.NewNoopLogger(),
		settings:        defaultDeviceRpcSettings(),
		service:         service,
		remoteConnected: true,
	}
	// what the remote knows, as from its sync: the device answers otherwise
	remote.lastKnownState.RouteLocal.Set(false)
	runs := deviceRemoteBackgroundRuns(remote, "DeviceLocalRpc.GetRouteLocal")
	t.Cleanup(func() {
		close(backend.release)
		cancel()
		service.Close()
		serverConn.Close()
		remote.backgroundWorkers.Wait()
	})

	if remote.GetRouteLocal() {
		t.Fatal("the getter answered the device before any read landed")
	}
	select {
	case <-backend.entered:
	case <-time.After(deviceRemoteGetterTestBound):
		t.Fatal("the getter's read never reached the device service")
	}
	for i := 0; i < 10; i += 1 {
		remote.GetRouteLocal()
	}
	if calls := backend.callCount(); calls != 1 {
		t.Fatalf("%d reads reached the device service while the first was out, want 1", calls)
	}

	backend.release <- struct{}{}
	select {
	case <-backend.entered:
	case <-time.After(deviceRemoteGetterTestBound):
		t.Fatal("no read followed the calls made while the first was out")
	}
	backend.release <- struct{}{}
	waitDeviceRemoteBackgroundRun(t, runs, "the reads never ended")
	if calls := backend.callCount(); calls != 2 {
		t.Fatalf("%d reads reached the device service, want the first and one after it", calls)
	}
	if !remote.GetRouteLocal() {
		t.Fatal("the getter did not answer what its reads learned")
	}
}

// A call after the decision to finish must start its own read, even before
// the old worker returns. A call during a read instead gets one more run of
// that worker. Exercise both sides of that boundary directly.
func TestDeviceRemoteBackgroundReadHandoff(t *testing.T) {
	const key = "DeviceLocalRpc.GetRouteLocal"
	remote := &DeviceRemote{backgroundKeyAgains: map[string]bool{key: false}}
	queue := func(work func() bool) {
		remote.stateLock.Lock()
		defer remote.stateLock.Unlock()
		deviceRemoteBackgroundWithLock(remote, key, work)
	}

	if !remote.runBackgroundRead(key, func() bool {
		for range 2 {
			queue(func() bool {
				t.Error("a second worker started during the read")
				return false
			})
		}
		return false
	}) {
		t.Fatal("the worker dropped a call made during the read")
	}
	if remote.runBackgroundRead(key, func() bool { return false }) {
		t.Fatal("the coalesced calls started more than one additional read")
	}

	// The retiring worker has no further run. A caller already holding
	// the next turn must be able to start its own worker.
	reads := 0
	queue(func() bool {
		reads += 1
		return false
	})
	remote.backgroundWorkers.Wait()
	if reads != 1 {
		t.Fatalf("the next caller started %d reads, want one", reads)
	}
}

// Neither a close nor a panic leaves a pending request or an occupied key.
// A failed worker still reports completion once.
func TestDeviceRemoteBackgroundReadInterrupted(t *testing.T) {
	const key = "DeviceLocalRpc.GetRouteLocal"
	for _, closed := range []bool{true, false} {
		remote := &DeviceRemote{backgroundKeyAgains: map[string]bool{key: true}, closed: closed}
		ended := deviceRemoteBackgroundRuns(remote, key)
		if closed {
			if remote.runBackgroundRead(key, func() bool { return false }) {
				t.Fatal("a closed remote scheduled another run")
			}
		} else {
			func() {
				defer func() {
					if failure := recover(); failure != "interrupted" {
						t.Fatalf("unexpected read failure %v", failure)
					}
				}()
				remote.runBackgroundRead(key, func() bool { panic("interrupted") })
			}()
		}
		if _, running := remote.backgroundKeyAgains[key]; running {
			t.Fatal("the interrupted worker kept its key")
		}
		if len(ended) != 1 {
			t.Fatalf("an interrupted worker reported %d completions, want one", len(ended))
		}
	}
}

// Answers `get` once the background reads it starts have landed: what the
// getter answers after its read, as the device answers it. For the tests that
// check a value the device holds, which a getter answers once its read in the
// background lands (device_remote_getter_read.go). It returns with no read in
// flight, so what the test does next (a close, a replacement) meets none. The
// bound ends a broken run.
func testingDeviceRemoteGetAfterRead[T any](t *testing.T, remote *DeviceRemote, get func() T) T {
	t.Helper()
	ended := make(chan struct{}, 64)
	previous := func() func(string) {
		remote.stateLock.Lock()
		defer remote.stateLock.Unlock()
		previous := remote.testingAfterBackground
		remote.testingAfterBackground = func(key string) {
			if previous != nil {
				previous(key)
			}
			select {
			case ended <- struct{}{}:
			default:
			}
		}
		return previous
	}()
	defer func() {
		remote.stateLock.Lock()
		defer remote.stateLock.Unlock()
		remote.testingAfterBackground = previous
	}()

	settle := func() {
		for {
			idle := func() bool {
				remote.stateLock.Lock()
				defer remote.stateLock.Unlock()
				return len(remote.backgroundKeyAgains) == 0
			}()
			if idle {
				return
			}
			select {
			case <-ended:
			case <-time.After(deviceRemoteGetterTestBound):
				t.Fatal("a getter's read in the background did not land")
			}
		}
	}
	get()
	settle()
	answer := get()
	// the read that answer started, of the same state
	settle()
	return answer
}

// Waits until `get` answers `want`, which the device's reports and the
// getter's reads in the background bring it to, and reports whether it did.
// For a check after a burst of writes, whose reports can land after the last
// write and are each kept as they land. The bound ends a broken run.
func testingDeviceRemoteConverges[T any](get func() T, want T) bool {
	return testing_waitFor(deviceRemoteGetterTestBound, func() bool {
		return reflect.DeepEqual(get(), want)
	})
}
