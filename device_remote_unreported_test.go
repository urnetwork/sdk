//go:build !ios_extension

// A value the device reports no change of reaches the screen that shows it,
// whether the screen opens before the connection or after it
// (device_remote_unreported.go). Until 2026-12-18 repeated reports of other
// values, and the read storms (device_remote_read_storm_test.go), made the
// screens read again and hid that nothing told them.
package sdk

import (
	"bytes"
	"context"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// Dials once the test lets it.
type waitingDeviceRpcDialer struct {
	deviceRpcDialer
	release chan struct{}
}

func (self *waitingDeviceRpcDialer) Dial(ctx context.Context) (net.Conn, net.Conn, error) {
	select {
	case <-self.release:
		return self.deviceRpcDialer.Dial(ctx)
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

// A device process and a remote to it, whose connection waits for `open`,
// which returns once they have synced.
func newHeldDeviceRemote(t *testing.T) (deviceLocal *DeviceLocal, deviceRemote *DeviceRemote, open func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clientId := connect.NewId()
	instanceId := NewId()
	rpcSettings := defaultDeviceRpcSettings()
	deviceLocal, err = newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", instanceId, testDeviceLocalSettingsRpc(), clientId)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(deviceLocal.Close)
	dialer := &waitingDeviceRpcDialer{
		deviceRpcDialer: testing_deviceRpcDialer(rpcSettings),
		release:         make(chan struct{}),
	}
	deviceRemote, err = newDeviceRemoteWithOverrides(networkSpace, byJwt, instanceId, rpcSettings, clientId, dialer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(deviceRemote.Close)
	release := sync.OnceFunc(func() { close(dialer.release) })
	open = func() {
		t.Helper()
		release()
		deviceRemote.Sync()
		if !deviceRemote.waitForSync(10 * time.Second) {
			t.Fatal("the remote did not sync with the device process")
		}
	}
	return deviceLocal, deviceRemote, open
}

// The identity screen over `device`, which reads the device's own key as it is
// told, and nothing else does.
func openIdentityScreen(t *testing.T, device Device) (ownKey func() []byte) {
	t.Helper()
	vc := newPostQuantumIdentityViewController(t.Context(), device)
	t.Cleanup(vc.Close)
	var own atomic.Pointer[PostQuantumIdentityRow]
	sub := vc.AddPostQuantumIdentityListener(stormTestListener(func() {
		own.Store(vc.GetOwnIdentity())
	}))
	t.Cleanup(sub.Close)
	vc.Start()
	return func() []byte {
		if row := own.Load(); row != nil {
			return row.PublicKey
		}
		return nil
	}
}

func testIdentityScreenGetsTheOwnKey(t *testing.T, deviceLocal *DeviceLocal, ownKey func() []byte) {
	t.Helper()
	publicKey := deviceLocal.GetPublicIdentityKey()
	if len(publicKey) == 0 {
		t.Fatal("the device has no key: the test shows nothing")
	}
	if !testing_waitFor(deviceRemoteGetterTestBound, func() bool { return bytes.Equal(ownKey(), publicKey) }) {
		t.Fatalf("the identity screen shows %d bytes of a key, want the device's own", len(ownKey()))
	}
}

// The screen opens before the connection, where a getter reads nothing, and
// the device has no provider whose report would make it read again.
func TestDeviceRemoteIdentityScreenOpenedBeforeTheConnectionGetsTheOwnKey(t *testing.T) {
	deviceLocal, deviceRemote, open := newHeldDeviceRemote(t)
	ownKey := openIdentityScreen(t, deviceRemote)
	if 0 < len(ownKey()) {
		t.Fatal("the screen has a key before the connection")
	}
	open()
	testIdentityScreenGetsTheOwnKey(t, deviceLocal, ownKey)
}

// The screen opens once connected, before the first read of the key lands.
func TestDeviceRemoteIdentityScreenOpenedAfterTheConnectionGetsTheOwnKey(t *testing.T) {
	deviceLocal, deviceRemote, open := newHeldDeviceRemote(t)
	open()
	testIdentityScreenGetsTheOwnKey(t, deviceLocal, openIdentityScreen(t, deviceRemote))
}

// The tell of the key ends with it: the screen reads it once more, and no
// more until the key changes, which it is told too.
func TestDeviceRemoteTellsItsOwnIdentityKeyOnlyWhenItChanges(t *testing.T) {
	var publicKey stormTestShared[[]byte]
	publicKey.set(testing_identityKey(9))
	backend := &stormTestDeviceRpc{
		providerIdentities: func(int) []*ProviderIdentityRpc { return nil },
		publicIdentityKey:  publicKey.get,
	}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		vc := newPostQuantumIdentityViewController(remote.ctx, remote)
		defer vc.Close()
		var tells atomic.Int32
		var own stormTestShared[*PostQuantumIdentityRow]
		sub := vc.AddPostQuantumIdentityListener(stormTestListener(func() {
			tells.Add(1)
			own.update(func(*PostQuantumIdentityRow) *PostQuantumIdentityRow {
				return vc.GetOwnIdentity()
			})
			vc.GetProviderIdentityRows()
		}))
		defer sub.Close()
		vc.Start()
		time.Sleep(time.Minute)
		synctest.Wait()
		if own := own.get(); own == nil || !bytes.Equal(own.PublicKey, publicKey.get()) {
			t.Fatal("the screen was not told the device's own key")
		}
		// as it opened, and the key
		if tells := tells.Load(); tells != 2 {
			t.Errorf("the screen was told %d times in a minute of one key, want 2", tells)
		}
		// the first read, and the one after the tell
		if calls := backend.callCount("GetPublicIdentityKey"); calls != 2 {
			t.Errorf("the key was read %d times in a minute while nothing changed, want 2", calls)
		}
		// the first read, and after the tell the screen's and the controller's
		if calls := backend.callCount("GetProviderIdentities"); 3 < calls {
			t.Errorf("the providers were read %d times in a minute while nothing changed, want at most 3", calls)
		}

		publicKey.set(testing_identityKey(8))
		remote.GetPublicIdentityKey()
		time.Sleep(time.Minute)
		synctest.Wait()
		if tells := tells.Load(); tells != 3 || !bytes.Equal(own.get().PublicKey, publicKey.get()) {
			t.Errorf("the screen was told %d times in all, want 3 with the device's new key last", tells)
		}
	})
}

// The sharing limits were changed elsewhere, or are read for the first time:
// the screen that shows them hears of the status alone, and is told it with
// the limits once their read lands. It then reads them once more.
func TestDeviceRemoteTellsTheShareLimitsItsReadBrings(t *testing.T) {
	want := ProvideShareLimits{MaxBytesPerSecond: 1024 * 1024, MonthlyByteCount: 4 * 1024 * 1024 * 1024}
	backend := &stormTestDeviceRpc{provideShareLimits: want}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		var shown stormTestShared[ProvideShareLimits]
		var tells atomic.Int32
		// as the apps do: the limits are read again when the status's differ
		// from the ones shown
		sub := remote.AddProvideShareStatusChangeListener(shareStatusTestListener(func(status *ProvideShareStatus) {
			tells.Add(1)
			shown.update(func(shown ProvideShareLimits) ProvideShareLimits {
				if status.MaxBytesPerSecond != shown.MaxBytesPerSecond || status.MonthlyByteCount != shown.MonthlyByteCount {
					return *remote.GetProvideShareLimits()
				}
				return shown
			})
		}))
		defer sub.Close()
		opened := shown.update(func(ProvideShareLimits) ProvideShareLimits {
			return *remote.GetProvideShareLimits()
		})
		if opened != (ProvideShareLimits{}) {
			t.Fatal("the screen opened with the limits: the test opens no fresh remote")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if shown := shown.get(); shown != want {
			t.Errorf("the screen shows the limits %+v, want the device's %+v", shown, want)
		}
		if tells := tells.Load(); tells != 1 {
			t.Errorf("the screen was told %d times, want 1", tells)
		}
		if calls := backend.callCount("GetProvideShareLimits"); calls != 2 {
			t.Errorf("the limits were read %d times in a minute while nothing changed, want 2", calls)
		}
	})
}

type shareStatusTestListener func(status *ProvideShareStatus)

func (self shareStatusTestListener) ProvideShareStatusChanged(status *ProvideShareStatus) {
	self(status)
}

// Limits changed elsewhere reach the remote in the device's status, and the
// limits it answers are those at once, also as the listener is told, so a
// change of one starts from the other as it is. A write of the app's own that
// is pending stands.
func TestDeviceRemoteShareStatusBringsItsLimits(t *testing.T) {
	first := ProvideShareLimits{MaxBytesPerSecond: 1024, MonthlyByteCount: 2048}
	second := ProvideShareLimits{MaxBytesPerSecond: 4096, MonthlyByteCount: 8192}
	backend := &stormTestDeviceRpc{provideShareLimits: first}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		remote.lastKnownState.ProvideShareLimits.Set(&first)
		var told stormTestTold[ProvideShareLimits]
		sub := remote.AddProvideShareStatusChangeListener(stormTestListener(func() {
			told.add(*remote.GetProvideShareLimits())
		}))
		defer sub.Close()

		backend.stateLock.Lock()
		backend.provideShareLimits = second
		backend.stateLock.Unlock()
		status := &ProvideShareStatus{MaxBytesPerSecond: second.MaxBytesPerSecond, MonthlyByteCount: second.MonthlyByteCount}
		if err := remote.reports.ProvideShareStatusChanged(status, nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if told := told.get(); len(told) == 0 || told[0] != second {
			t.Errorf("as it was told a status the listener read the limits %+v, want the status's %+v", told, second)
		}

		pending := ProvideShareLimits{MaxBytesPerSecond: 1, MonthlyByteCount: 2}
		func() {
			remote.stateLock.Lock()
			defer remote.stateLock.Unlock()
			remote.state.ProvideShareLimits.Set(&pending)
		}()
		if err := remote.reports.ProvideShareStatusChanged(status, nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if limits := *remote.GetProvideShareLimits(); limits != pending {
			t.Errorf("a status from before a pending write answered the limits %+v, want the write's %+v", limits, pending)
		}
	})
}

// An extender setting the device has the other way from the default the row
// opened with is told with the status the row follows, once, and then read
// once more: a mac whose user turned the extender off showed it as on.
func TestDeviceRemoteTellsTheExtenderSettingsItsReadsBring(t *testing.T) {
	provideStatus := func(remote *DeviceRemote, listener stormTestListener) Sub {
		return remote.AddExtenderProvideStatusChangeListener(listener)
	}
	cases := []struct {
		method string
		listen func(remote *DeviceRemote, listener stormTestListener) Sub
		read   func(remote *DeviceRemote) bool
		want   bool
	}{
		{method: "GetProvideExtender", listen: provideStatus, read: (*DeviceRemote).GetProvideExtender, want: false},
		{method: "GetMeasurementsEnabled", listen: provideStatus, read: (*DeviceRemote).GetMeasurementsEnabled, want: false},
		{method: "GetProvideExtenderPortMapping", listen: provideStatus, read: (*DeviceRemote).GetProvideExtenderPortMapping, want: true},
		{
			method: "GetAlwaysUseExtenders",
			listen: func(remote *DeviceRemote, listener stormTestListener) Sub {
				return remote.AddExtenderStatusChangeListener(listener)
			},
			read: (*DeviceRemote).GetAlwaysUseExtenders,
			want: true,
		},
	}
	for _, c := range cases {
		runStormTest(t, &stormTestDeviceRpc{}, func(t *testing.T, remote *DeviceRemote) {
			var tells atomic.Int32
			var shown stormTestShared[bool]
			sub := c.listen(remote, func() {
				tells.Add(1)
				shown.update(func(bool) bool { return c.read(remote) })
			})
			defer sub.Close()
			if opened := shown.update(func(bool) bool { return c.read(remote) }); opened == c.want {
				t.Fatalf("%s: the row opened with the device's setting: the test shows nothing", c.method)
			}
			time.Sleep(time.Minute)
			synctest.Wait()
			if shown, tells := shown.get(), tells.Load(); shown != c.want || tells != 1 {
				t.Errorf("%s: the row shows %t after %d tells, want the device's %t after 1", c.method, shown, tells, c.want)
			}
		})
	}
}

// A setting the app wrote is what it shows: while the write is pending the
// device's is not told over it.
func TestDeviceRemoteTellsNoUnreportedValueOverAPendingWrite(t *testing.T) {
	runStormTest(t, &stormTestDeviceRpc{}, func(t *testing.T, remote *DeviceRemote) {
		var told stormTestTold[bool]
		sub := remote.AddExtenderProvideStatusChangeListener(stormTestListener(func() {
			told.add(remote.GetProvideExtender())
		}))
		defer sub.Close()
		remote.GetProvideExtender()
		func() {
			remote.stateLock.Lock()
			defer remote.stateLock.Unlock()
			// as a write makes it, before the read above can land
			remote.state.ProvideExtender.Set(true)
			remote.stateRevision += 1
		}()
		time.Sleep(time.Minute)
		synctest.Wait()
		if told := told.get(); 0 < len(told) {
			t.Errorf("the row was told %v over its pending write", told)
		}
	})
}

// The provider rows opened before the device said that a stay keeps its
// extender: the listeners they follow are told once it has, and read it once
// more.
func TestDeviceRemoteTellsThatAStayKeepsItsExtender(t *testing.T) {
	backend := &stormTestDeviceRpc{}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		var told stormTestTold[bool]
		remote.connectedProviderLocationChangeListeners.Add(stormTestListener(func() {
			told.add(remote.GetSupportsExtenderPin())
		}))
		if remote.GetSupportsExtenderPin() {
			t.Fatal("the remote knew the answer before its first read")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if told := told.get(); len(told) != 1 || !told[0] {
			t.Errorf("the listener read %v as it was told, want true once", told)
		}
		if calls := backend.callCount("GetSupportsExtenderPin"); calls != 2 {
			t.Errorf("%d requests in a minute while nothing changed, want 2", calls)
		}
	})
}

// The app ids of the split rules, which the windows app hands its driver: at
// the first call those of the rules the sync brought, and as a change of the
// rules is told those of the new ones. They answered nothing at first, and then
// the ids from before each change.
func TestDeviceRemoteLocalOverrideAppIdsAreOfTheRulesItAnswers(t *testing.T) {
	rules := func(appId string) []*BlockActionOverrideRpc {
		return []*BlockActionOverrideRpc{{
			OverrideId:    connect.NewId(),
			AppIds:        []string{appId},
			RouteOverride: &RouteOverride{Local: true},
		}}
	}
	var current stormTestShared[[]*BlockActionOverrideRpc]
	current.set(rules("app.first"))
	backend := &stormTestDeviceRpc{overrides: current.get}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		remote.lastKnownState.BlockActionOverrides.Set(current.get())
		included := func() []string {
			appIds := remote.GetLocalOverrideAppIds()
			if appIds == nil {
				return nil
			}
			return appIds.Included.getAll()
		}
		var told stormTestTold[[]string]
		sub := remote.AddBlockActionOverridesChangeListener(stormTestListener(func() {
			told.add(included())
		}))
		defer sub.Close()
		if appIds := included(); !slices.Equal(appIds, []string{"app.first"}) {
			t.Errorf("the first call answered the apps %v, want the synced rules' app", appIds)
		}
		time.Sleep(2 * stormTestChangedInterval)
		synctest.Wait()

		current.set(rules("app.second"))
		if err := remote.reports.BlockActionOverridesChanged(&DeviceRemoteBlockActionOverrides{BlockActionOverrides: current.get()}, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * stormTestChangedInterval)
		synctest.Wait()
		if told := told.get(); len(told) != 1 || !slices.Equal(told[0], []string{"app.second"}) {
			t.Errorf("as it was told the new rules the listener read the apps %v, want the new app once", told)
		}
	})
}

const shareTestSpeed = int64(1024 * 1024)
const shareTestBudget = int64(8 * 1024 * 1024 * 1024)

// A picker of one sharing limit, over a device that has both set. The remote
// knows neither before its first sync, and a change of one left the other as
// the remote answered it then: no limit.
func TestDeviceRemoteShareLimitChangedBeforeTheFirstSyncKeepsTheOther(t *testing.T) {
	cases := []struct {
		name   string
		change func(remote *DeviceRemote)
		want   ProvideShareLimits
	}{
		{
			name:   "the speed",
			change: func(remote *DeviceRemote) { remote.SetProvideShareMaxBytesPerSecond(2048) },
			want:   ProvideShareLimits{MaxBytesPerSecond: 2048, MonthlyByteCount: shareTestBudget},
		},
		{
			name:   "the budget",
			change: func(remote *DeviceRemote) { remote.SetProvideShareMonthlyByteCount(0) },
			want:   ProvideShareLimits{MaxBytesPerSecond: shareTestSpeed},
		},
		{
			name: "one after the other",
			change: func(remote *DeviceRemote) {
				remote.SetProvideShareMaxBytesPerSecond(2048)
				remote.SetProvideShareMonthlyByteCount(4096)
			},
			want: ProvideShareLimits{MaxBytesPerSecond: 2048, MonthlyByteCount: 4096},
		},
		{
			name: "both at once after one",
			change: func(remote *DeviceRemote) {
				remote.SetProvideShareMaxBytesPerSecond(2048)
				remote.SetProvideShareLimits(NewProvideShareLimits(0, 4096))
			},
			want: ProvideShareLimits{MonthlyByteCount: 4096},
		},
	}
	for _, c := range cases {
		func() {
			deviceLocal, deviceRemote, open := newHeldDeviceRemote(t)
			// the next case uses the same rpc address
			defer deviceLocal.Close()
			defer deviceRemote.Close()
			deviceLocal.SetProvideShareLimits(NewProvideShareLimits(shareTestSpeed, shareTestBudget))
			c.change(deviceRemote)
			open()
			if !testing_waitFor(deviceRemoteGetterTestBound, func() bool { return *deviceLocal.GetProvideShareLimits() == c.want }) {
				t.Errorf("%s: the device has the limits %+v, want %+v", c.name, *deviceLocal.GetProvideShareLimits(), c.want)
			}
			if !testing_waitFor(deviceRemoteGetterTestBound, func() bool { return *deviceRemote.GetProvideShareLimits() == c.want }) {
				t.Errorf("%s: the app shows the limits %+v, want %+v", c.name, *deviceRemote.GetProvideShareLimits(), c.want)
			}
		}()
	}
}

// The limits were changed elsewhere, by a command line or another window, and
// nothing told the remote, which follows no status: a change of one is made
// over the limits the device has.
func TestDeviceRemoteShareLimitChangedAfterAChangeElsewhereKeepsTheOther(t *testing.T) {
	deviceLocal, deviceRemote, open := newHeldDeviceRemote(t)
	deviceLocal.SetProvideShareLimits(NewProvideShareLimits(shareTestSpeed, shareTestBudget))
	open()
	deviceLocal.SetProvideShareLimits(NewProvideShareLimits(4096, 8192))
	deviceRemote.SetProvideShareMaxBytesPerSecond(2048)
	want := ProvideShareLimits{MaxBytesPerSecond: 2048, MonthlyByteCount: 8192}
	if !testing_waitFor(deviceRemoteGetterTestBound, func() bool { return *deviceLocal.GetProvideShareLimits() == want }) {
		t.Errorf("the device has the limits %+v, want %+v", *deviceLocal.GetProvideShareLimits(), want)
	}
}
