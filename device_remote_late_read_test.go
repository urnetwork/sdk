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
// taken, until the write has returned, or makes a report during the read. A
// getter's read runs in the background (device_remote_getter_read.go), and
// the checks wait for it to end. Timers only bound a broken run.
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

func (self *lateReadDeviceRpc) GetBlockActionOverrides(_ RpcNoArg, result **DeviceRemoteBlockActionOverrides) error {
	*result = &DeviceRemoteBlockActionOverrides{
		BlockActionOverrides: lateReadAnswer(self, func() []*BlockActionOverrideRpc { return self.overrides }),
	}
	return nil
}

func (self *lateReadDeviceRpc) SetBlockActionOverrides(overrides *DeviceRemoteBlockActionOverrides, _ RpcVoid) error {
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

// Reads while the device holds the read's answer, writes meanwhile, and lets
// the answer, from before the write, land after it. Returns once the read has
// ended.
func testingLateRead(t *testing.T, remote *DeviceRemote, backend *lateReadDeviceRpc, release func(), read func(), write func()) {
	t.Helper()
	runs := lateReadBackgroundRuns(remote)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		read()
	}()
	waitDeviceRemoteUnlocked(t, readDone, "the getter waited for its read")
	waitDeviceRemoteUnlocked(t, backend.entered, "the read never reached the device service")
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		write()
	}()
	waitDeviceRemoteUnlocked(t, writeDone, "the write waited for the read's rpc")
	// A setter returns when it queues its write. Hold the earlier answer
	// until the device has applied the write and the remote has settled it.
	testingDeviceRemoteWritesDelivered(t, remote)
	release()
	select {
	case <-runs:
	case <-time.After(deviceRemoteUnlockedTestGuard):
		t.Fatal("the read did not end")
	}
}

// The user replaces the split rules while a read of the old rules is in
// flight.
func TestDeviceRemoteLateReadDoesNotReplaceANewerSplitRulesWrite(t *testing.T) {
	networkSpace, byJwt := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()
	remote, backend, release := newLateReadRemote(t, networkSpace)
	backend.overrides = newBlockActionOverridesRpc(
		newSavedSettingsTestSplitRules(newSavedSettingsTestSplitRule("old.example", true)),
	)

	// the user replaces the rules while a read is in flight
	written := newSavedSettingsTestSplitRules(newSavedSettingsTestSplitRule("new.example", true))
	want := savedSettingsTestRuleKeys(written)
	testingLateRead(t, remote, backend, release, func() {
		remote.GetBlockActionOverrides()
	}, func() {
		remote.SetBlockActionOverrides(written)
	})
	waitForSavedSettingsTestSaves(t, networkSpace)

	remote.stateLock.Lock()
	known := savedSettingsTestRuleRpcKeys(remote.lastKnownState.BlockActionOverrides.Get(nil))
	remote.stateLock.Unlock()
	if !slices.Equal(known, want) {
		t.Errorf("the read's answer from before the write replaced it: %v known, want %v", known, want)
	}
	if saved := savedSettingsTestRuleKeys(localState.GetBlockActionOverrides()); !slices.Equal(saved, want) {
		t.Errorf("the read's answer from before the write was saved over it: %v saved, want %v", saved, want)
	}
	// what the next session gives its device
	syncRequest := newTestDeviceRemoteWithNoServiceInSpace(t, networkSpace, byJwt).takeSyncRequest()
	if next := savedSettingsTestRuleRpcKeys(syncRequest.State.BlockActionOverrides.Get(nil)); !slices.Equal(next, want) {
		t.Errorf("the next device is given %v, want the write's %v", next, want)
	}
}

// The user turns the blocker on while a read of it, off, is in flight.
func TestDeviceRemoteLateReadDoesNotReplaceANewerBlockerWrite(t *testing.T) {
	networkSpace, _ := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()
	remote, backend, release := newLateReadRemote(t, networkSpace)
	backend.blockerEnabled = false

	testingLateRead(t, remote, backend, release, func() {
		remote.GetBlockerEnabled()
	}, func() {
		remote.SetBlockerEnabled(true)
	})
	waitForSavedSettingsTestSaves(t, networkSpace)

	remote.stateLock.Lock()
	known := remote.lastKnownState.BlockerEnabled.Get(false)
	remote.stateLock.Unlock()
	if !known {
		t.Error("the read's answer from before the write replaced it: the blocker is known off, want on")
	}
	if !savedSettingsTestBlockerSaved(localState) || !localState.GetBlockerEnabled() {
		t.Error("the read's answer from before the write was saved over it: the blocker is saved off, want on")
	}
}

// The user picks a dns preset while a read of the old settings is in flight.
func TestDeviceRemoteLateReadDoesNotReplaceANewerDnsSettingsWrite(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	networkSpace, _ := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()
	remote, backend, release := newLateReadRemote(t, networkSpace)
	backend.dns = newDnsResolverSettingsRpc(&DnsResolverSettings{})

	written := newSavedSettingsTestPresetDnsSettings(t)
	testingLateRead(t, remote, backend, release, func() {
		remote.GetDnsResolverSettings()
	}, func() {
		remote.SetDnsResolverSettings(written)
	})
	waitForSavedSettingsTestSaves(t, networkSpace)

	// the settings carry a personal id: compared, never printed
	remote.stateLock.Lock()
	known := remote.lastKnownState.DnsResolverSettings.Get(nil)
	remote.stateLock.Unlock()
	if known == nil || known.toDnsResolverSettings().PresetId != written.PresetId {
		t.Error("the read's answer from before the write replaced it in what the remote knows")
	}
	if saved := localState.GetDnsResolverSettings(); saved == nil || saved.PresetId != written.PresetId {
		t.Error("the read's answer from before the write was saved over it")
	}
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
