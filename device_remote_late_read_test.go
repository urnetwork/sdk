// A read answer that a newer change overtook is not recorded
// (deviceRemoteReadRpc, device_remote_rpc_unlocked.go).
//
// DeviceRemote's rpcs run without stateLock, so a read's answer can land after
// a write that the device applied later. The split rules, the dns settings and
// the blocker a read answers are also saved for the next device
// (device_remote_saved_settings.go): recorded over a newer write, the older
// answer was saved over it too, and the next session put the old setting back
// on the device.
//
// The orderings are barriers: the device service holds a read's answer, once
// taken, until it has the write, or holds the write until the answer has
// landed, or makes a report during the read. A getter's read runs in the
// background (device_remote_getter_read.go), and the checks wait for it to
// end. Timers only bound a broken run.
package sdk

import (
	"context"
	"net"
	"net/rpc"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// A device service that applies a write at once, and holds its first read
// after taking the read's answer.
type lateReadDeviceRpc struct {
	entered chan struct{}
	release chan struct{}
	// when set, a write is applied once this is closed
	writeRelease chan struct{}

	stateLock      sync.Mutex
	readCount      int
	overrides      []*BlockActionOverrideRpc
	dns            *DnsResolverSettingsRpc
	blockerEnabled bool
	// in place of holding the first read, runs in each read after it took its
	// answer, with the count of the reads so far
	inRead func(readCount int)
}

func lateReadAnswer[T any](self *lateReadDeviceRpc, answer func() T) T {
	var taken T
	readCount, inRead := func() (int, func(int)) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.readCount += 1
		taken = answer()
		return self.readCount, self.inRead
	}()
	if inRead != nil {
		inRead(readCount)
	} else if readCount == 1 {
		close(self.entered)
		<-self.release
	}
	return taken
}

func (self *lateReadDeviceRpc) awaitWriteRelease() {
	if self.writeRelease != nil {
		<-self.writeRelease
	}
}

func (self *lateReadDeviceRpc) GetBlockActionOverrides(_ RpcNoArg, result **DeviceRemoteBlockActionOverrides) error {
	*result = &DeviceRemoteBlockActionOverrides{
		BlockActionOverrides: lateReadAnswer(self, func() []*BlockActionOverrideRpc { return self.overrides }),
	}
	return nil
}

func (self *lateReadDeviceRpc) SetBlockActionOverrides(overrides *DeviceRemoteBlockActionOverrides, _ RpcVoid) error {
	self.awaitWriteRelease()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.overrides = overrides.BlockActionOverrides
	return nil
}

func (self *lateReadDeviceRpc) GetDnsResolverSettings(_ RpcNoArg, result **DeviceRemoteDnsResolverSettings) error {
	*result = &DeviceRemoteDnsResolverSettings{
		DnsResolverSettings: lateReadAnswer(self, func() *DnsResolverSettingsRpc { return self.dns }),
	}
	return nil
}

func (self *lateReadDeviceRpc) SetDnsResolverSettings(settings *DeviceRemoteDnsResolverSettings, _ RpcVoid) error {
	self.awaitWriteRelease()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.dns = settings.DnsResolverSettings
	return nil
}

func (self *lateReadDeviceRpc) GetBlockerEnabled(_ RpcNoArg, result *bool) error {
	*result = lateReadAnswer(self, func() bool { return self.blockerEnabled })
	return nil
}

func (self *lateReadDeviceRpc) SetBlockerEnabled(blockerEnabled bool, _ RpcVoid) error {
	self.awaitWriteRelease()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.blockerEnabled = blockerEnabled
	return nil
}

// A remote connected to backend, whose saves go to the space's local state.
func newLateReadRemote(t *testing.T, networkSpace *NetworkSpace) (*DeviceRemote, *lateReadDeviceRpc, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	clientConn, serverConn := net.Pipe()
	backend := &lateReadDeviceRpc{
		entered: make(chan struct{}),
		release: make(chan struct{}),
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
		networkSpace:    networkSpace,
		service:         service,
		remoteConnected: true,
	}
	// The pipe stands in for the device, but the remote still needs the
	// constructor's sign-in to save what it learns for the next session.
	remote.queueSavedSettings(nil)
	release := sync.OnceFunc(func() {
		close(backend.release)
	})
	t.Cleanup(func() {
		release()
		cancel()
		service.Close()
		serverConn.Close()
		// the getters' reads end with the service
		remote.backgroundWorkers.Wait()
	})
	return remote, backend, release
}

// Signals the end of each background run of the remote, of any key, on the
// returned channel, which keeps up to 16.
func lateReadBackgroundRuns(remote *DeviceRemote) <-chan struct{} {
	runs := make(chan struct{}, 16)
	remote.stateLock.Lock()
	defer remote.stateLock.Unlock()
	remote.testingAfterBackground = func(string) {
		select {
		case runs <- struct{}{}:
		default:
		}
	}
	return runs
}

// Runs test for the two orders in which a read's answer from before a write can
// land: once the device has the write, and while the write is still queued.
func testingLateReadOrders(t *testing.T, test func(t *testing.T, queued bool)) {
	t.Helper()
	t.Run("delivered", func(t *testing.T) {
		test(t, false)
	})
	t.Run("queued", func(t *testing.T) {
		test(t, true)
	})
}

// Reads while the device holds the read's answer, writes meanwhile, and lets
// the answer, from before the write, land: after the device has the write, or,
// when queued, before the write is delivered, and then runs whileQueued.
// Returns once the read has ended and the device has the write.
func testingLateRead(
	t *testing.T,
	remote *DeviceRemote,
	backend *lateReadDeviceRpc,
	release func(),
	queued bool,
	read func(),
	write func(),
	whileQueued func(),
) {
	t.Helper()
	releaseWrite := func() {}
	if queued {
		backend.writeRelease = make(chan struct{})
		releaseWrite = sync.OnceFunc(func() {
			close(backend.writeRelease)
		})
		t.Cleanup(releaseWrite)
		// the second read follows the first at once
		remote.settings.GetterReadChangedInterval = 0
	}
	runs := lateReadBackgroundRuns(remote)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		read()
	}()
	waitDeviceRemoteUnlocked(t, readDone, "the getter waited for its read")
	waitDeviceRemoteUnlocked(t, backend.entered, "the read never reached the device service")
	if queued {
		// the write overtakes the read in flight, whose answer is dropped. A
		// getter called meanwhile gets a read after it, which starts with the
		// write queued and takes the answer from before the write
		read()
	}
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		write()
	}()
	waitDeviceRemoteUnlocked(t, writeDone, "the write waited for the read's rpc")
	if !queued {
		// a write returns before the device has it (device_remote_write_queue.go)
		testingDeviceRemoteWritesDelivered(t, remote)
	}
	release()
	select {
	case <-runs:
	case <-time.After(deviceRemoteUnlockedTestGuard):
		t.Fatal("the read did not end")
	}
	if !queued {
		return
	}
	readCount := func() int {
		backend.stateLock.Lock()
		defer backend.stateLock.Unlock()
		return backend.readCount
	}()
	if readCount < 2 {
		t.Fatalf("the device was read %d times with the write queued, want a second read", readCount)
	}
	whileQueued()
	releaseWrite()
	testingDeviceRemoteWritesDelivered(t, remote)
}

// The user replaces the split rules while a read of the old rules is in
// flight.
func TestDeviceRemoteLateReadDoesNotReplaceANewerSplitRulesWrite(t *testing.T) {
	testingLateReadOrders(t, func(t *testing.T, queued bool) {
		networkSpace, byJwt := newSavedSettingsTestSpace(t)
		localState := networkSpace.GetAsyncLocalState().GetLocalState()
		remote, backend, release := newLateReadRemote(t, networkSpace)
		backend.overrides = newBlockActionOverridesRpc(
			newSavedSettingsTestSplitRules(newSavedSettingsTestSplitRule("old.example", true)),
		)

		// the user replaces the rules while a read is in flight
		written := newSavedSettingsTestSplitRules(newSavedSettingsTestSplitRule("new.example", true))
		want := savedSettingsTestRuleKeys(written)
		check := func() {
			t.Helper()
			waitForSavedSettingsTestSaves(t, networkSpace)
			if saved := savedSettingsTestRuleKeys(localState.GetBlockActionOverrides()); !slices.Equal(saved, want) {
				t.Errorf("the read's answer from before the write was saved over it: %v saved, want %v", saved, want)
			}
			if got := savedSettingsTestRuleKeys(remote.GetBlockActionOverrides()); !slices.Equal(got, want) {
				t.Errorf("the getter answers %v, want the write's %v", got, want)
			}
		}
		testingLateRead(t, remote, backend, release, queued, func() {
			remote.GetBlockActionOverrides()
		}, func() {
			remote.SetBlockActionOverrides(written)
		}, check)

		remote.stateLock.Lock()
		known := savedSettingsTestRuleRpcKeys(remote.lastKnownState.BlockActionOverrides.Get(nil))
		remote.stateLock.Unlock()
		if !slices.Equal(known, want) {
			t.Errorf("the read's answer from before the write replaced it: %v known, want %v", known, want)
		}
		check()
		// what the next session gives its device
		syncRequest := newTestDeviceRemoteWithNoServiceInSpace(t, networkSpace, byJwt).takeSyncRequest()
		if next := savedSettingsTestRuleRpcKeys(syncRequest.State.BlockActionOverrides.Get(nil)); !slices.Equal(next, want) {
			t.Errorf("the next device is given %v, want the write's %v", next, want)
		}
	})
}

// The user turns the blocker on while a read of it, off, is in flight.
func TestDeviceRemoteLateReadDoesNotReplaceANewerBlockerWrite(t *testing.T) {
	testingLateReadOrders(t, func(t *testing.T, queued bool) {
		networkSpace, _ := newSavedSettingsTestSpace(t)
		localState := networkSpace.GetAsyncLocalState().GetLocalState()
		remote, backend, release := newLateReadRemote(t, networkSpace)
		backend.blockerEnabled = false

		check := func() {
			t.Helper()
			waitForSavedSettingsTestSaves(t, networkSpace)
			if !savedSettingsTestBlockerSaved(localState) || !localState.GetBlockerEnabled() {
				t.Error("the read's answer from before the write was saved over it: the blocker is saved off, want on")
			}
			if !remote.GetBlockerEnabled() {
				t.Error("the getter answers that the blocker is off, want the write's on")
			}
		}
		testingLateRead(t, remote, backend, release, queued, func() {
			remote.GetBlockerEnabled()
		}, func() {
			remote.SetBlockerEnabled(true)
		}, check)

		remote.stateLock.Lock()
		known := remote.lastKnownState.BlockerEnabled.Get(false)
		remote.stateLock.Unlock()
		if !known {
			t.Error("the read's answer from before the write replaced it: the blocker is known off, want on")
		}
		check()
	})
}

// The device's report of a change, made while a read of the older value is in
// flight.
func TestDeviceRemoteLateReadDoesNotReplaceANewerReport(t *testing.T) {
	networkSpace, _ := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()
	remote, backend, _ := newLateReadRemote(t, networkSpace)
	backend.inRead = func(readCount int) {
		if readCount == 1 {
			// the first read took its answer, off; the device turns the blocker
			// on and reports it
			func() {
				backend.stateLock.Lock()
				defer backend.stateLock.Unlock()
				backend.blockerEnabled = true
			}()
			remote.blockerEnabledReported(true, remote.reportArrival())
		}
	}

	runs := lateReadBackgroundRuns(remote)
	remote.GetBlockerEnabled()
	select {
	case <-runs:
	case <-time.After(deviceRemoteUnlockedTestGuard):
		t.Fatal("the read did not end")
	}
	waitForSavedSettingsTestSaves(t, networkSpace)

	remote.stateLock.Lock()
	known := remote.lastKnownState.BlockerEnabled.Get(false)
	remote.stateLock.Unlock()
	if !known {
		t.Error("the read's answer from before the report replaced it: the blocker is known off, want on")
	}
	if !savedSettingsTestBlockerSaved(localState) || !localState.GetBlockerEnabled() {
		t.Error("the read's answer from before the report was saved over it: the blocker is saved off, want on")
	}
}

// A read that each of its answers is overtaken records none, and the getter
// keeps answering what the remote knew.
func TestDeviceRemoteReadOvertakenOnEveryAttemptRecordsNothing(t *testing.T) {
	networkSpace, _ := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()
	remote, backend, _ := newLateReadRemote(t, networkSpace)
	backend.blockerEnabled = true
	backend.inRead = func(int) {
		// a report of another setting
		remote.tunnelChanged(true)
	}

	runs := lateReadBackgroundRuns(remote)
	remote.GetBlockerEnabled()
	select {
	case <-runs:
	case <-time.After(deviceRemoteUnlockedTestGuard):
		t.Fatal("the read did not end")
	}
	waitForSavedSettingsTestSaves(t, networkSpace)
	remote.stateLock.Lock()
	defer remote.stateLock.Unlock()
	if remote.lastKnownState.BlockerEnabled.IsSet {
		t.Error("an overtaken read recorded its answer")
	}
	if savedSettingsTestBlockerSaved(localState) {
		t.Error("an overtaken read saved its answer")
	}
	if backend.readCount < 1 || deviceRemoteReadAttemptCount < backend.readCount {
		t.Errorf("the read asked %d times, want at most %d", backend.readCount, deviceRemoteReadAttemptCount)
	}
}

// Many reads against a stream of writes: each write is read back by its writer,
// and the last one stands, known and saved.
func TestDeviceRemoteConcurrentReadsKeepTheLastWrite(t *testing.T) {
	networkSpace, _ := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()
	remote, backend, _ := newLateReadRemote(t, networkSpace)
	backend.inRead = func(int) {}

	const writeCount = 50
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var readers sync.WaitGroup
	for range 6 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for ctx.Err() == nil {
				remote.GetBlockerEnabled()
				remote.GetBlockActionOverrides()
				remote.GetClientJwt()
			}
		}()
	}

	var last []string
	lastBlockerEnabled := false
	for i := range writeCount {
		rules := newSavedSettingsTestSplitRules()
		for range i % 4 {
			rules.Add(newSavedSettingsTestSplitRule("rule.example", true))
		}
		remote.SetBlockActionOverrides(rules)
		last = savedSettingsTestRuleKeys(rules)
		if got := savedSettingsTestRuleKeys(remote.GetBlockActionOverrides()); !slices.Equal(got, last) {
			t.Fatalf("write %d: the writer read back %d rules, want its %d", i, len(got), len(last))
		}
		lastBlockerEnabled = i%2 == 0
		remote.SetBlockerEnabled(lastBlockerEnabled)
		if got := remote.GetBlockerEnabled(); got != lastBlockerEnabled {
			t.Fatalf("write %d: the writer read back blocker %t, want its %t", i, got, lastBlockerEnabled)
		}
	}
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		readers.Wait()
		// No more getters can start work. Join the reads they started
		// and the writer before draining their saves.
		remote.backgroundWorkers.Wait()
	}()
	waitDeviceRemoteUnlocked(t, done, "the concurrent readers or the remote workers did not finish")
	testingDeviceRemoteWritesDelivered(t, remote)
	waitForSavedSettingsTestSaves(t, networkSpace)

	remote.stateLock.Lock()
	known := savedSettingsTestRuleRpcKeys(remote.lastKnownState.BlockActionOverrides.Get(nil))
	knownBlockerEnabled := remote.lastKnownState.BlockerEnabled.Get(!lastBlockerEnabled)
	remote.stateLock.Unlock()
	if !slices.Equal(known, last) || knownBlockerEnabled != lastBlockerEnabled {
		t.Errorf("known after the last write: %d rules, blocker %t, want %d, %t", len(known), knownBlockerEnabled, len(last), lastBlockerEnabled)
	}
	if saved := savedSettingsTestRuleKeys(localState.GetBlockActionOverrides()); !slices.Equal(saved, last) {
		t.Errorf("saved after the last write: %d rules, want its %d", len(saved), len(last))
	}
	if !savedSettingsTestBlockerSaved(localState) || localState.GetBlockerEnabled() != lastBlockerEnabled {
		t.Errorf("saved after the last write: blocker %t, want %t", localState.GetBlockerEnabled(), lastBlockerEnabled)
	}
}

// A panic in an rpc leaves the locks as a return does, so the caller's release
// stands: the panic is the caller's to recover.
func TestDeviceRemoteRpcPanicLeavesTheLocksAsAReturnDoes(t *testing.T) {
	networkSpace, _ := newSavedSettingsTestSpace(t)
	remote, _, _ := newLateReadRemote(t, networkSpace)
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the rpc's panic did not reach the caller")
			}
		}()
		defer remote.lockCommand()()
		deviceRemoteRpcVoid(remote, func(*rpcClient, func()) error {
			panic("rpc")
		})
	}()
	if !remote.commandLock.TryLock() {
		t.Fatal("a panic in an rpc left commandLock held")
	}
	remote.commandLock.Unlock()
	if !remote.stateLock.TryLock() {
		t.Fatal("a panic in an rpc left stateLock held")
	}
	remote.stateLock.Unlock()
}
