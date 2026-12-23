//go:build !ios_extension && !js && !ios && !android

package sdk

// The phone app's sidecar host over a script of the phone: when the Sidecar opens, pauses and closes, what each start
// tells it, when it enrolls and unlocks, and where the sidecar stands. Ported from Android's SidecarLifecycleTest, with
// the pause (owner decision 197).

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

const (
	testAppNetworkId      = "2f0c9a4e-7b1d-4c3a-9e5f-0a1b2c3d4e5f"
	testAppOtherNetworkId = "9d8c7b6a-5f4e-4d3c-8b2a-1f0e9d8c7b6a"
	testAppClientId       = "11111111-2222-4333-8444-555555555555"
	testAppOtherClientId  = "66666666-7777-4888-9999-aaaaaaaaaaaa"
	testAppInstance       = "2f0c9a4e7b1d4c3a9e5f0a1b2c3d4e5f"
	testAppOtherInstance  = "9d8c7b6a5f4e4d3c8b2a1f0e9d8c7b6a"
)

// A device of one sign-in: the host reads its ids alone.
type testAppDevice struct {
	Device
	networkId string
	clientId  string
}

func newTestAppDevice() *testAppDevice {
	return &testAppDevice{networkId: testAppNetworkId, clientId: testAppClientId}
}

// One Sidecar as the host drives it. Every field is under its platform's stateLock.
type testAppRole struct {
	platform *testAppPlatform
	device   *testAppDevice
	owner    *Sidecar

	said    sidecarAppCore
	calls   []string
	served  sidecarAppServices
	changed func()
	enrolls []func(*SidecarResult, error)
	unlocks []func(*SidecarResult, error)
	closed  func()
}

func (self *testAppRole) call(call string) {
	self.platform.set(func() { self.calls = append(self.calls, call) })
}

// What the host did since the last ask.
func (self *testAppRole) called() string {
	calls := ""
	self.platform.settledSet(func() {
		calls = strings.Join(self.calls, " ")
		self.calls = nil
	})
	return calls
}

func (self *testAppRole) isClosed() (closed bool) {
	self.platform.settledSet(func() { closed = self.closed != nil })
	return
}

// The close has finished, and the state directory is free.
func (self *testAppRole) finishClose() {
	var closed func()
	self.platform.settledSet(func() { closed = self.closed })
	closed()
	synctest.Wait()
}

// The core is in another state, and says so.
func (self *testAppRole) says(stateId string, reasonId string) {
	var changed func()
	self.platform.settledSet(func() {
		self.said.stateId, self.said.reasonId = stateId, reasonId
		changed = self.changed
	})
	changed()
	synctest.Wait()
}

func (self *testAppRole) core() (core sidecarAppCore) {
	self.platform.set(func() { core = self.said })
	return
}

func (self *testAppRole) enroll(device Device, answer func(*SidecarResult, error)) {
	self.call("enroll")
	self.platform.set(func() { self.enrolls = append(self.enrolls, answer) })
}

func (self *testAppRole) unlock(answer func(*SidecarResult, error)) {
	self.call("unlock")
	self.platform.set(func() { self.unlocks = append(self.unlocks, answer) })
}

func (self *testAppRole) setForwardingDevice(device Device) {
	self.call("forwarding")
	self.platform.set(func() { self.device = device.(*testAppDevice) })
}

func (self *testAppRole) serve(services sidecarAppServices) {
	self.platform.set(func() { self.served = services })
}

func (self *testAppRole) checkClock() {
	self.call("clock")
}

func (self *testAppRole) setForeground(on bool) {
	self.call(map[bool]string{true: "front", false: "back"}[on])
}

func (self *testAppRole) grant(kindId string, budget time.Duration) func() {
	self.call(fmt.Sprintf("%s:%v", kindId, budget))
	return func() { self.call("end-" + kindId) }
}

func (self *testAppRole) listen(changed func()) {
	self.platform.set(func() { self.changed = changed })
}

func (self *testAppRole) close(closed func()) {
	self.call("close")
	self.platform.set(func() { self.closed = closed })
}

func (self *testAppRole) sidecar() *Sidecar {
	return self.owner
}

type testAppOpened struct {
	role *testAppRole
	err  error
}

// One open that the host asked for, which the test answers.
type testAppOpen struct {
	account  *sidecarAppAccount
	instance string
	kindId   string
	answer   chan testAppOpened
}

type testAppPlatform struct {
	stateLock sync.Mutex
	opens     []*testAppOpen
	records   map[string]string
	checked   []Device
	// how far the phone's clock is ahead of the timers, which stand still while the OS holds the process
	held time.Duration
	over bool
}

func (self *testAppPlatform) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testAppPlatform) settledSet(change func()) {
	synctest.Wait()
	self.set(change)
}

func (self *testAppPlatform) account(device Device) *sidecarAppAccount {
	signedIn, ok := device.(*testAppDevice)
	if !ok || signedIn.networkId == "" {
		return nil
	}
	return &sidecarAppAccount{networkId: signedIn.networkId, clientId: signedIn.clientId, device: device}
}

func (self *testAppPlatform) open(account *sidecarAppAccount, instance string, kindId string) (sidecarAppRole, error) {
	open := &testAppOpen{account: account, instance: instance, kindId: kindId, answer: make(chan testAppOpened, 1)}
	self.set(func() {
		if self.over {
			open.answer <- testAppOpened{err: errors.New("the test is over")}
		}
		self.opens = append(self.opens, open)
	})
	opened := <-open.answer
	if opened.err != nil {
		return nil, opened.err
	}
	return opened.role, nil
}

func (self *testAppPlatform) enrolledUnder(instance string) (clientId string) {
	self.set(func() { clientId = self.records[instance] })
	return
}

func (self *testAppPlatform) setEnrolledUnder(instance string, clientId string) {
	self.set(func() { self.records[instance] = clientId })
}

func (self *testAppPlatform) checkDeviceClock(device Device) {
	self.set(func() { self.checked = append(self.checked, device) })
}

func (self *testAppPlatform) now() (now time.Time) {
	self.set(func() { now = time.Now().Add(self.held) })
	return
}

func (self *testAppPlatform) after(wait time.Duration, call func()) func() {
	timer := time.AfterFunc(wait, call)
	return func() { timer.Stop() }
}

type testAppShell struct {
	stateLock sync.Mutex
	open      bool
	listener  SidecarShellListener
	attached  *Sidecar
}

func (self *testAppShell) IsOpen() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.open
}

func (self *testAppShell) AddListener(listener SidecarShellListener) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.listener = listener
	return newSub(func() {})
}

func (self *testAppShell) AttachSidecar(owner *Sidecar) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.attached = owner
}

func (self *testAppShell) shows() *Sidecar {
	synctest.Wait()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.attached
}

// The gate opens or closes, and says so.
func (self *testAppShell) setOpen(open bool) {
	listener := func() SidecarShellListener {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.open = open
		return self.listener
	}()
	listener.ShellChanged()
}

type testAppHost struct {
	*SidecarAppHost
	t        *testing.T
	platform *testAppPlatform
	shell    *testAppShell
	device   *testAppDevice
	told     int
}

// See SidecarAppHostListener.
func (self *testAppHost) HostChanged() {
	self.platform.set(func() { self.told += 1 })
}

// Runs test over a host whose shell is open and whose phone is signed in, enrolled and unlocked, with the app in the
// background.
func testSidecarAppHost(t *testing.T, test func(t *testing.T, host *testAppHost)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		platform := &testAppPlatform{records: map[string]string{testAppInstance: testAppClientId}}
		host := &testAppHost{
			SidecarAppHost: newSidecarAppHost(DefaultSidecarAppHostSettings(), platform),
			t:              t,
			platform:       platform,
			shell:          &testAppShell{open: true},
			device:         newTestAppDevice(),
		}
		sub := host.AddListener(host)
		defer sub.Close()
		host.setShell(host.shell)
		host.SetDevice(host.device)
		host.SetUserUnlocked(true)
		test(t, host)
		host.Close()
		// what is still to open answers
		platform.settledSet(func() {
			platform.over = true
			for _, open := range platform.opens {
				select {
				case open.answer <- testAppOpened{err: errors.New("the test is over")}:
				default:
				}
			}
		})
	})
}

// Where the last snapshot says it stands, and why.
func (self *testAppHost) state() string {
	synctest.Wait()
	snapshot := self.GetSnapshot()
	return strings.TrimSuffix(snapshot.StateId+" "+snapshot.ReasonId, " ")
}

// The app's Sidecar, nil for none.
func (self *testAppHost) app() *Sidecar {
	return self.GetSidecar(self.GetSnapshot().SessionId)
}

// The Sidecar that serves a window, nil for none.
func (self *testAppHost) window(kindId string) *Sidecar {
	snapshot := self.GetSnapshot()
	return self.GetSidecar(map[string]int64{
		SidecarAppWindowFill:   snapshot.FillSessionId,
		SidecarAppWindowSearch: snapshot.SearchSessionId,
		SidecarAppWindowWake:   snapshot.WakeSessionId,
	}[kindId])
}

func (self *testAppHost) openCount() (count int) {
	self.platform.settledSet(func() { count = len(self.platform.opens) })
	return
}

func (self *testAppHost) lastOpen() *testAppOpen {
	self.t.Helper()
	if self.openCount() == 0 {
		self.t.Fatal("nothing opened")
	}
	return self.platform.opens[len(self.platform.opens)-1]
}

// Answers the last open with a core that says this of itself.
func (self *testAppHost) openedWith(core sidecarAppCore) *testAppRole {
	self.t.Helper()
	role := &testAppRole{platform: self.platform, owner: &Sidecar{}, said: core}
	self.lastOpen().answer <- testAppOpened{role: role}
	synctest.Wait()
	return role
}

func (self *testAppHost) opened(stateId string, reasonId string) *testAppRole {
	self.t.Helper()
	return self.openedWith(sidecarAppCore{stateId: stateId, reasonId: reasonId})
}

// The app comes to the front and its Sidecar opens.
func (self *testAppHost) front(stateId string, reasonId string) *testAppRole {
	self.t.Helper()
	self.SetForeground(true)
	return self.opened(stateId, reasonId)
}

func testAppAfter(wait time.Duration) {
	time.Sleep(wait)
	synctest.Wait()
}

func TestSidecarAppHostOpensOnlyWithAllItNeeds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		platform := &testAppPlatform{records: map[string]string{}}
		host := &testAppHost{SidecarAppHost: newSidecarAppHost(DefaultSidecarAppHostSettings(), platform), t: t, platform: platform}
		connect.AssertEqual(t, host.state(), "off")
		host.setShell(&testAppShell{open: true})
		connect.AssertEqual(t, host.state(), "not_signed_in")
		host.SetDevice(newTestAppDevice())
		connect.AssertEqual(t, host.state(), "paused")
		host.SetForeground(true)
		// the state directory and the keys are closed until the phone's first unlock
		connect.AssertEqual(t, host.state(), "locked")
		connect.AssertEqual(t, host.openCount(), 0)
		host.SetUserUnlocked(true)
		connect.AssertEqual(t, host.state(), "starting")
		connect.AssertEqual(t, host.openCount(), 1)
		role := host.opened("offline", "")
		connect.AssertEqual(t, host.state(), "offline")
		connect.AssertEqual(t, host.app() == role.owner, true)
		sessionId := host.GetSnapshot().SessionId
		connect.AssertEqual(t, host.IsOpen(sessionId), true)
		connect.AssertEqual(t, host.IsOpen(0), false)
		connect.AssertEqual(t, []string{host.GetSnapshot().NetworkId, host.GetSnapshot().ClientId, host.GetSnapshot().Instance},
			[]string{testAppNetworkId, testAppClientId, testAppInstance})
		host.Close()
		connect.AssertEqual(t, host.state(), "off")
		connect.AssertEqual(t, role.isClosed(), true)
		connect.AssertEqual(t, host.IsOpen(sessionId), false)
		// for good
		host.SetForeground(false)
		host.SetForeground(true)
		connect.AssertEqual(t, host.openCount(), 1)
	})
}

// What each state lets a screen do.
func TestSidecarAppHostTellsAScreenWhatItMayDo(t *testing.T) {
	for _, c := range []struct {
		stateId  string
		reasonId string
		runs     bool
		shows    bool
		forgets  bool
	}{
		{stateId: "online", runs: true, shows: true},
		{stateId: "offline", runs: true, shows: true},
		{stateId: "locked"},
		{stateId: "revoked", forgets: true},
		{stateId: "unenrolled", reasonId: "session_ended", forgets: true},
		{stateId: "unenrolled", reasonId: "keystore_lost"},
	} {
		t.Run(c.stateId+c.reasonId, func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				host.SetForeground(true)
				host.openedWith(sidecarAppCore{stateId: c.stateId, reasonId: c.reasonId, sidecarId: "a-sidecar"})
				connect.AssertEqual(t, host.state(), strings.TrimSuffix(c.stateId+" "+c.reasonId, " "))
				snapshot := host.GetSnapshot()
				connect.AssertEqual(t, []bool{snapshot.Runs, snapshot.Shows, snapshot.Forgets}, []bool{c.runs, c.shows, c.forgets})
				connect.AssertEqual(t, []string{snapshot.CoreStateId, snapshot.CoreReasonId, snapshot.SidecarId}, []string{c.stateId, c.reasonId, "a-sidecar"})

				host.SetForeground(false)
				snapshot = host.GetSnapshot()
				connect.AssertEqual(t, snapshot.StateId, SidecarAppHostPaused)
				connect.AssertEqual(t, []bool{snapshot.Runs, snapshot.Shows, snapshot.Forgets}, []bool{false, true, false})
			})
		})
	}
}

func TestSidecarAppHostRunsEachNetworkInItsOwnInstance(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.front("online", "")
		connect.AssertEqual(t, host.lastOpen().instance, testAppInstance)
		// another network's directory is another: it doesn't wait for this one's close
		host.SetDevice(&testAppDevice{networkId: testAppOtherNetworkId, clientId: testAppOtherClientId})
		connect.AssertEqual(t, host.openCount(), 2)
		connect.AssertEqual(t, host.lastOpen().instance, testAppOtherInstance)
		host.SetDevice(&testAppDevice{networkId: "../other", clientId: testAppOtherClientId})
		connect.AssertEqual(t, host.state(), "unavailable open_failed")
		connect.AssertEqual(t, host.openCount(), 2)
	})
}

func TestSidecarAppHostTellsEachStartWhatItNeeds(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		connect.AssertEqual(t, role.called(), "forwarding front clock")
		connect.AssertEqual(t, role.device == host.device, true)

		// the same sign-in on another device object moves the VPN component, with no new open
		moved := newTestAppDevice()
		host.SetDevice(moved)
		connect.AssertEqual(t, role.called(), "forwarding")
		connect.AssertEqual(t, role.device == moved, true)
		connect.AssertEqual(t, host.openCount(), 1)

		host.CheckClock()
		connect.AssertEqual(t, role.called(), "clock")
		connect.AssertEqual(t, host.platform.checked, []Device{moved})
	})
}

func TestSidecarAppHostEnrolls(t *testing.T) {
	for _, c := range []struct {
		name string
		// the client its record names
		enrolledUnder string
		stateId       string
		reasonId      string
		enrolls       bool
	}{
		{name: "a fresh one", stateId: "unenrolled", enrolls: true},
		{name: "an enrolled one", enrolledUnder: testAppClientId, stateId: "offline"},
		{name: "one of another sign-in", enrolledUnder: testAppOtherClientId, stateId: "offline", enrolls: true},
		{name: "expired", enrolledUnder: testAppClientId, stateId: "unenrolled", reasonId: "expired", enrolls: true},
		{name: "refused", enrolledUnder: testAppClientId, stateId: "unenrolled", reasonId: "refused", enrolls: true},
		{name: "its parent is lost", enrolledUnder: testAppClientId, stateId: "unenrolled", reasonId: "parent_lost", enrolls: true},
		{name: "the person ended it", enrolledUnder: testAppClientId, stateId: "unenrolled", reasonId: "session_ended"},
		{name: "ended, then a new sign-in", enrolledUnder: testAppOtherClientId, stateId: "unenrolled", reasonId: "session_ended", enrolls: true},
		{name: "a lost key store", enrolledUnder: testAppOtherClientId, stateId: "unenrolled", reasonId: "keystore_lost"},
		{name: "a reason unknown here", enrolledUnder: testAppOtherClientId, stateId: "unenrolled", reasonId: "newer"},
		{name: "revoked", enrolledUnder: testAppOtherClientId, stateId: "revoked"},
	} {
		t.Run(c.name, func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				// a network the host has not read yet
				host.platform.set(func() { host.platform.records[testAppOtherInstance] = c.enrolledUnder })
				host.SetDevice(&testAppDevice{networkId: testAppOtherNetworkId, clientId: testAppClientId})
				role := host.front(c.stateId, c.reasonId)
				if !c.enrolls {
					connect.AssertEqual(t, role.called(), "forwarding front clock")
					return
				}
				connect.AssertEqual(t, role.called(), "forwarding front clock enroll")
				// once a session, however often it says that it isn't
				role.says(c.stateId, c.reasonId)
				connect.AssertEqual(t, role.called(), "")
				role.platform.set(func() { role.said.stateId, role.said.reasonId = "offline", "" })
				role.enrolls[0](&SidecarResult{Ok: true, Value: "a-sidecar"}, nil)
				connect.AssertEqual(t, host.state(), "offline")
				host.platform.settledSet(func() {
					connect.AssertEqual(t, host.platform.records[testAppOtherInstance], testAppClientId)
				})
				role.says("unenrolled", "expired")
				connect.AssertEqual(t, role.called(), "")
			})
		})
	}
}

// The core knows its parent better than the record does.
func TestSidecarAppHostTakesTheParentTheCoreNames(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetDevice(&testAppDevice{networkId: testAppOtherNetworkId, clientId: testAppClientId})
		host.SetForeground(true)
		role := host.openedWith(sidecarAppCore{stateId: "online", parentClientId: testAppClientId})
		connect.AssertEqual(t, role.called(), "forwarding front clock")
		host.platform.settledSet(func() {
			connect.AssertEqual(t, host.platform.records[testAppOtherInstance], testAppClientId)
		})
	})
}

func TestSidecarAppHostAnEnrollmentThatIsRefused(t *testing.T) {
	for _, c := range []struct {
		name    string
		result  *SidecarResult
		err     error
		state   string
		message string
	}{
		{name: "outside the preview", result: &SidecarResult{Code: "not_preview", Message: "not yet"}, state: "unavailable not_preview", message: "not yet"},
		{name: "refused", result: &SidecarResult{Code: "too_many", Message: "too many devices"}, state: "unavailable enroll_refused", message: "too many devices"},
		{name: "failed", err: errors.New("no network"), state: "unavailable enroll_refused", message: "no network"},
		{name: "waits for people", result: &SidecarResult{Ok: true, Value: "approval_pending:1"}, state: "unavailable enroll_refused"},
		{name: "no answer", state: "unavailable enroll_refused"},
	} {
		t.Run(c.name, func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				role := host.front("unenrolled", "expired")
				connect.AssertEqual(t, host.state(), "unenrolled expired")
				role.enrolls[0](c.result, c.err)
				connect.AssertEqual(t, host.state(), c.state)
				connect.AssertEqual(t, host.GetSnapshot().Message, c.message)
			})
		})
	}
}

func TestSidecarAppHostUnlocksOnce(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("locked", "")
		connect.AssertEqual(t, role.called(), "forwarding front clock unlock")
		connect.AssertEqual(t, host.state(), "locked")
		role.says("locked", "")
		connect.AssertEqual(t, role.called(), "")
		// the phone is unlocked and the keychain is still locked: the key store failed
		role.unlocks[0](&SidecarResult{Message: "no key"}, nil)
		connect.AssertEqual(t, host.state(), "unavailable keystore_failed")
		connect.AssertEqual(t, host.GetSnapshot().Message, "no key")
		role.says("offline", "")
		connect.AssertEqual(t, host.state(), "offline")
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("locked", "")
		role.platform.set(func() { role.said.stateId = "offline" })
		role.unlocks[0](&SidecarResult{Ok: true, Value: "offline"}, nil)
		connect.AssertEqual(t, host.state(), "offline")
	})
}

func TestSidecarAppHostAnOpenThatFailsIsTriedAsThePersonComesBack(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetForeground(true)
		host.lastOpen().answer <- testAppOpened{err: errors.New("the disk is full")}
		connect.AssertEqual(t, host.state(), "unavailable open_failed")
		connect.AssertEqual(t, host.GetSnapshot().Message, "the disk is full")
		host.SignInChanged()
		connect.AssertEqual(t, host.openCount(), 1)
		host.SetForeground(false)
		connect.AssertEqual(t, host.state(), "paused")
		host.SetForeground(true)
		connect.AssertEqual(t, host.openCount(), 2)
		host.opened("online", "")
		connect.AssertEqual(t, host.state(), "online")
	})
}

// "Try again" asks once more for what was refused, whichever of the three it was, and so does each return.
func TestSidecarAppHostTriesWhatWasRefusedAgain(t *testing.T) {
	refused := &SidecarResult{Code: "too_many"}
	retries := map[string]func(host *testAppHost){
		"asked": func(host *testAppHost) { host.Retry() },
		"back": func(host *testAppHost) {
			host.SetForeground(false)
			host.SetForeground(true)
		},
	}
	for name, retry := range retries {
		t.Run(name, func(t *testing.T) {
			// what goes out again: a return says that the app is in front too
			called := map[string]string{"asked": "", "back": "back front clock "}[name]
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				host.SetForeground(true)
				host.lastOpen().answer <- testAppOpened{err: errors.New("the disk is full")}
				connect.AssertEqual(t, host.state(), "unavailable open_failed")
				connect.AssertEqual(t, host.GetSnapshot().CanRetry, true)
				retry(host)
				connect.AssertEqual(t, host.openCount(), 2)
				connect.AssertEqual(t, host.state(), "starting")
				connect.AssertEqual(t, host.GetSnapshot().CanRetry, false)
			})
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				role := host.front("unenrolled", "expired")
				role.called()
				role.enrolls[0](refused, nil)
				connect.AssertEqual(t, host.state(), "unavailable enroll_refused")
				connect.AssertEqual(t, host.GetSnapshot().CanRetry, true)
				retry(host)
				connect.AssertEqual(t, role.called(), called+"enroll")
				connect.AssertEqual(t, host.state(), "unenrolled expired")
				connect.AssertEqual(t, host.GetSnapshot().CanRetry, false)
				// refused again, and still to be tried
				role.enrolls[1](refused, nil)
				connect.AssertEqual(t, host.GetSnapshot().CanRetry, true)
				connect.AssertEqual(t, host.openCount(), 1)
			})
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				role := host.front("locked", "")
				role.called()
				role.unlocks[0](&SidecarResult{Message: "no key"}, nil)
				connect.AssertEqual(t, host.state(), "unavailable keystore_failed")
				connect.AssertEqual(t, host.GetSnapshot().CanRetry, true)
				retry(host)
				connect.AssertEqual(t, role.called(), called+"unlock")
				connect.AssertEqual(t, host.state(), "locked")
				connect.AssertEqual(t, host.GetSnapshot().CanRetry, false)
			})
		})
	}
}

func TestSidecarAppHostRepeatsNothingElse(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		// nothing is open, and then it opens
		host.Retry()
		host.SetForeground(true)
		host.Retry()
		connect.AssertEqual(t, host.openCount(), 1)
		role := host.opened("unenrolled", "")
		connect.AssertEqual(t, role.called(), "forwarding front clock enroll")
		// under way
		host.Retry()
		connect.AssertEqual(t, role.called(), "")
		role.enrolls[0](&SidecarResult{Code: "not_preview"}, nil)
		connect.AssertEqual(t, host.state(), "unavailable not_preview")
		connect.AssertEqual(t, host.GetSnapshot().CanRetry, false)
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("locked", "")
		connect.AssertEqual(t, role.called(), "forwarding front clock unlock")
		host.Retry()
		connect.AssertEqual(t, role.called(), "")
		role.platform.set(func() { role.said.stateId = "online" })
		role.unlocks[0](&SidecarResult{Ok: true}, nil)
		connect.AssertEqual(t, host.state(), "online")
		// done
		host.Retry()
		connect.AssertEqual(t, role.called(), "")
		connect.AssertEqual(t, host.openCount(), 1)
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("unenrolled", "")
		role.enrolls[0](&SidecarResult{Code: "too_many"}, nil)
		connect.AssertEqual(t, host.state(), "unavailable enroll_refused")
		role.called()
		// a paused one is asked nothing
		host.SetForeground(false)
		host.Retry()
		connect.AssertEqual(t, role.called(), "back")
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.front("dormant", "")
		connect.AssertEqual(t, host.state(), "unavailable unknown_state")
		connect.AssertEqual(t, host.GetSnapshot().CanRetry, false)
	})
}

// Another sign-in's Sidecar is enrolled again. What was refused with no network is asked once more when the network is
// back; what was refused with one waits for the person.
func TestSidecarAppHostEnrollsAgainOnceOnline(t *testing.T) {
	for _, stateId := range []string{"offline", "online"} {
		t.Run(stateId, func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				host.platform.set(func() { host.platform.records[testAppOtherInstance] = testAppOtherClientId })
				host.SetDevice(&testAppDevice{networkId: testAppOtherNetworkId, clientId: testAppClientId})
				role := host.front(stateId, "")
				connect.AssertEqual(t, role.called(), "forwarding front clock enroll")
				role.enrolls[0](nil, errors.New("no answer"))
				role.says(stateId, "")
				connect.AssertEqual(t, role.called(), "")
				role.says("online", "")
				if stateId == "online" {
					connect.AssertEqual(t, role.called(), "")
					return
				}
				connect.AssertEqual(t, role.called(), "enroll")
				role.enrolls[1](nil, errors.New("no answer"))
				role.says("online", "")
				connect.AssertEqual(t, role.called(), "")
				// each return asks once more
				host.SetForeground(false)
				host.SetForeground(true)
				connect.AssertEqual(t, role.called(), "back front clock enroll")
				role.enrolls[2](&SidecarResult{Ok: true}, nil)
				host.SetForeground(false)
				host.SetForeground(true)
				connect.AssertEqual(t, role.called(), "back front clock")
			})
		})
	}
}

func TestSidecarAppHostAStateUnknownHereIsNeverTakenForOneThatRuns(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.front("dormant", "")
		connect.AssertEqual(t, host.state(), "unavailable unknown_state")
		connect.AssertEqual(t, host.GetSnapshot().Runs, false)
	})
}

// A sign-out, a shell that closed and a phone whose files are closed again each end it at once, in front and while it is
// paused.
func TestSidecarAppHostClosesAtOnce(t *testing.T) {
	for _, paused := range []bool{false, true} {
		for _, c := range []struct {
			name  string
			ends  func(host *testAppHost)
			state string
		}{
			{name: "sign-out", ends: func(host *testAppHost) { host.SetDevice(nil) }, state: "not_signed_in"},
			{name: "the sign-in ends", ends: func(host *testAppHost) {
				host.device.networkId = ""
				host.SignInChanged()
			}, state: "not_signed_in"},
			{name: "the shell closes", ends: func(host *testAppHost) { host.shell.setOpen(false) }, state: "off"},
			{name: "no shell", ends: func(host *testAppHost) { host.setShell(nil) }, state: "off"},
			{name: "the phone's files", ends: func(host *testAppHost) { host.SetUserUnlocked(false) }, state: map[bool]string{false: "locked", true: "paused"}[paused]},
		} {
			t.Run(fmt.Sprintf("%s, paused %v", c.name, paused), func(t *testing.T) {
				testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
					role := host.front("online", "")
					connect.AssertEqual(t, host.shell.shows() == role.owner, true)
					sessionId := host.GetSnapshot().SessionId
					if paused {
						host.SetForeground(false)
					}
					role.called()
					c.ends(host)
					// no caller has it once the report returned
					connect.AssertEqual(t, host.IsOpen(sessionId), false)
					connect.AssertEqual(t, host.GetSnapshot().SessionId, int64(0))
					connect.AssertEqual(t, host.state(), c.state)
					connect.AssertEqual(t, role.called(), "close")
					connect.AssertEqual(t, host.shell.shows() == nil, true)
				})
			})
		}
	}
}

func TestSidecarAppHostDropsWhatAClosedOneAnswers(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("unenrolled", "")
		host.device.clientId = testAppOtherClientId
		host.SignInChanged()
		connect.AssertEqual(t, host.state(), "starting")
		role.platform.set(func() { role.said.stateId = "online" })
		role.enrolls[0](&SidecarResult{Ok: true}, nil)
		role.changed()
		connect.AssertEqual(t, host.state(), "starting")
		connect.AssertEqual(t, host.GetSnapshot().CoreStateId, "")
	})
}

// Another Sidecar of the instance opens as soon as the last one has answered that its close is done, and not before.
func TestSidecarAppHostWaitsForTheClosesAnswer(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		host.shell.setOpen(false)
		host.shell.setOpen(true)
		connect.AssertEqual(t, host.state(), "starting")
		testAppAfter(time.Hour)
		connect.AssertEqual(t, host.openCount(), 1)
		role.finishClose()
		connect.AssertEqual(t, host.openCount(), 2)
		connect.AssertEqual(t, host.opened("online", "").called(), "forwarding front clock")
	})
}

func TestSidecarAppHostClosesOneThatOpensTooLate(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetForeground(true)
		host.shell.setOpen(false)
		host.shell.setOpen(true)
		connect.AssertEqual(t, host.openCount(), 1)
		late := host.opened("online", "")
		connect.AssertEqual(t, late.called(), "close")
		connect.AssertEqual(t, host.state(), "starting")
		connect.AssertEqual(t, host.openCount(), 1)
		late.finishClose()
		connect.AssertEqual(t, host.openCount(), 2)
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetForeground(true)
		host.shell.setOpen(false)
		host.shell.setOpen(true)
		// one that failed holds nothing
		host.lastOpen().answer <- testAppOpened{err: errors.New("busy")}
		connect.AssertEqual(t, host.openCount(), 2)
		connect.AssertEqual(t, host.state(), "starting")
	})
}

func TestSidecarAppHostMovesToAnotherShell(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		next := &testAppShell{open: true}
		host.setShell(next)
		connect.AssertEqual(t, host.shell.shows() == nil, true)
		connect.AssertEqual(t, next.shows() == role.owner, true)
		connect.AssertEqual(t, role.isClosed(), false)
	})
}

// --- the pause ---

// While the person is away the Sidecar is told so, keeps its session, and is asked nothing.
func TestSidecarAppHostPauses(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		sessionId := host.GetSnapshot().SessionId
		role.called()

		host.SetForeground(false)
		connect.AssertEqual(t, host.state(), "paused")
		connect.AssertEqual(t, role.called(), "back")
		connect.AssertEqual(t, host.app() == role.owner, true)
		connect.AssertEqual(t, host.GetSnapshot().SessionId, sessionId)
		connect.AssertEqual(t, host.shell.shows() == role.owner, true)

		// neither an unlock nor an enrollment, nor another device's forwarding, nor a clock check
		role.says("locked", "")
		role.says("unenrolled", "expired")
		host.SetUserUnlocked(true)
		host.SetDevice(newTestAppDevice())
		host.CheckClock()
		host.SignInChanged()
		connect.AssertEqual(t, role.called(), "")
		role.says("online", "")

		testAppAfter(time.Minute)
		host.SetForeground(true)
		connect.AssertEqual(t, role.called(), "forwarding front clock")
		connect.AssertEqual(t, host.state(), "online")
		connect.AssertEqual(t, host.app() == role.owner, true)
		connect.AssertEqual(t, host.GetSnapshot().SessionId, sessionId)
		connect.AssertEqual(t, host.openCount(), 1)
	})
}

// It closes a few minutes after the person left, and each time away counts anew.
func TestSidecarAppHostClosesAfterAFewMinutes(t *testing.T) {
	keep := time.Duration(DefaultSidecarAppHostSettings().PauseKeepMillis) * time.Millisecond
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		host.SetForeground(false)
		testAppAfter(keep - time.Second)
		host.SetForeground(true)
		host.SetForeground(false)
		testAppAfter(keep - time.Second)
		host.SetForeground(false)
		connect.AssertEqual(t, role.isClosed(), false)
		testAppAfter(time.Second)
		connect.AssertEqual(t, role.isClosed(), true)
		connect.AssertEqual(t, host.app() == nil, true)
		connect.AssertEqual(t, host.state(), "paused")
		connect.AssertEqual(t, host.GetSnapshot().Shows, true)

		role.finishClose()
		connect.AssertEqual(t, host.openCount(), 1)
		host.SetForeground(true)
		connect.AssertEqual(t, host.state(), "starting")
		connect.AssertEqual(t, host.openCount(), 2)
	})
}

// A process the OS holds runs no timer: one that was away for longer than the pause closes on the way back.
func TestSidecarAppHostMeasuresThePauseOfAHeldProcess(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		host.SetForeground(false)
		testAppAfter(time.Second)
		host.platform.set(func() { host.platform.held = time.Hour })
		host.SetForeground(true)
		connect.AssertEqual(t, role.isClosed(), true)
		connect.AssertEqual(t, host.state(), "starting")
		connect.AssertEqual(t, host.openCount(), 1)
		role.finishClose()
		connect.AssertEqual(t, host.openCount(), 2)
	})
}

func TestSidecarAppHostClosesWhenMemoryIsShort(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		host.LowMemory()
		connect.AssertEqual(t, role.isClosed(), false)
		host.SetForeground(false)
		connect.AssertEqual(t, role.isClosed(), false)
		host.LowMemory()
		connect.AssertEqual(t, role.isClosed(), true)
	})
}

// The person leaves while it opens: it stays paused, and nothing runs until the person is back.
func TestSidecarAppHostOpensPausedForOneWhoLeft(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetForeground(true)
		host.SetForeground(false)
		role := host.opened("unenrolled", "")
		connect.AssertEqual(t, role.called(), "")
		connect.AssertEqual(t, host.state(), "paused")
		host.SetForeground(true)
		connect.AssertEqual(t, role.called(), "forwarding front clock enroll")
		connect.AssertEqual(t, host.openCount(), 1)
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		// one that waits for the last one's close isn't opened in the background
		role := host.front("online", "")
		host.shell.setOpen(false)
		host.shell.setOpen(true)
		host.SetForeground(false)
		role.finishClose()
		connect.AssertEqual(t, host.openCount(), 1)
		host.SetForeground(true)
		connect.AssertEqual(t, host.openCount(), 2)
	})
}

// --- the background's windows ---

func TestSidecarAppHostOpensAWindowsOwnSidecar(t *testing.T) {
	for _, kindId := range []string{SidecarAppWindowFill, SidecarAppWindowSearch, SidecarAppWindowWake} {
		t.Run(kindId, func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				host.SetWindow(kindId, 25000)
				connect.AssertEqual(t, host.lastOpen().kindId, kindId)
				connect.AssertEqual(t, host.window(kindId) == nil, true)
				role := host.opened("offline", "")
				connect.AssertEqual(t, host.window(kindId) == role.owner, true)
				if kindId == SidecarAppWindowFill {
					connect.AssertEqual(t, role.called(), "fill:25s")
				} else {
					connect.AssertEqual(t, role.called(), "")
				}
				// no screen sees it
				connect.AssertEqual(t, host.state(), "paused")
				connect.AssertEqual(t, host.app() == nil, true)
				connect.AssertEqual(t, host.shell.shows() == nil, true)
				connect.AssertEqual(t, host.GetSnapshot().SessionId, int64(0))

				host.SetWindow(kindId, 0)
				connect.AssertEqual(t, host.window(kindId) == nil, true)
				connect.AssertEqual(t, role.called(), "close")
			})
		})
	}
}

func TestSidecarAppHostOpensNoWindowForAnotherSignIn(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetWindow("camera", 25000)
		connect.AssertEqual(t, host.openCount(), 0)
		host.device.clientId = testAppOtherClientId
		host.SignInChanged()
		host.SetWindow(SidecarAppWindowFill, 25000)
		connect.AssertEqual(t, host.openCount(), 0)
		host.device.clientId = testAppClientId
		host.shell.setOpen(false)
		connect.AssertEqual(t, host.openCount(), 0)
		host.shell.setOpen(true)
		connect.AssertEqual(t, host.openCount(), 1)
		// a window that ended before its Sidecar opened
		host.SetWindow(SidecarAppWindowFill, 0)
		connect.AssertEqual(t, host.opened("offline", "").called(), "close")
	})
}

// A paused Sidecar serves a fill and a wake itself, for that long, and is paused again.
func TestSidecarAppHostAPausedOneServesAWindow(t *testing.T) {
	keep := time.Duration(DefaultSidecarAppHostSettings().PauseKeepMillis) * time.Millisecond
	for _, kindId := range []string{SidecarAppWindowFill, SidecarAppWindowWake} {
		t.Run(kindId, func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				role := host.front("online", "")
				host.SetWindow(kindId, 25000)
				// in front it serves everything
				connect.AssertEqual(t, host.window(kindId) == nil, true)
				connect.AssertEqual(t, role.called(), "forwarding front clock")
				host.SetWindow(kindId, 0)
				host.SetForeground(false)
				role.called()

				host.SetWindow(kindId, 25000)
				connect.AssertEqual(t, role.called(), kindId+":25s")
				connect.AssertEqual(t, host.window(kindId) == role.owner, true)
				connect.AssertEqual(t, host.openCount(), 1)
				connect.AssertEqual(t, host.state(), "paused")
				host.SetWindow(kindId, 0)
				connect.AssertEqual(t, role.called(), "end-"+kindId)
				connect.AssertEqual(t, host.window(kindId) == nil, true)
				connect.AssertEqual(t, host.app() == role.owner, true)

				// one that is still served as the pause runs out ends first
				testAppAfter(keep - time.Second)
				host.SetWindow(kindId, 25000)
				testAppAfter(2 * time.Second)
				connect.AssertEqual(t, role.called(), kindId+":25s")
				host.SetWindow(kindId, 0)
				connect.AssertEqual(t, role.called(), "end-"+kindId+" close")
			})
		})
	}
}

// A search may take minutes, so it has a Sidecar of its own, which serves a wake too.
func TestSidecarAppHostASearchReplacesAPausedOne(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		host.SetForeground(false)
		host.SetWindow(SidecarAppWindowSearch, 600000)
		connect.AssertEqual(t, role.isClosed(), true)
		connect.AssertEqual(t, host.openCount(), 1)
		role.finishClose()
		connect.AssertEqual(t, host.lastOpen().kindId, SidecarAppWindowSearch)
		search := host.opened("online", "")
		host.SetWindow(SidecarAppWindowWake, 25000)
		connect.AssertEqual(t, host.window(SidecarAppWindowWake) == search.owner, true)
		connect.AssertEqual(t, search.called(), "")

		// back in front, the app has its own once that one has closed
		host.SetForeground(true)
		connect.AssertEqual(t, search.isClosed(), true)
		connect.AssertEqual(t, host.window(SidecarAppWindowSearch) == nil, true)
		search.finishClose()
		connect.AssertEqual(t, host.lastOpen().kindId, sidecarAppSessionApp)
	})
}

// --- cost ---

// The app hears of a change of the snapshot and of nothing else, so its own reports can come as often as they like.
func TestSidecarAppHostPerfTellsOnlyChanges(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		told := 0
		host.platform.settledSet(func() { told = host.told })
		version := host.GetSnapshot().Version
		for range 1000 {
			host.SignInChanged()
			host.SetForeground(true)
			host.SetUserUnlocked(true)
			role.says("online", "")
		}
		host.platform.settledSet(func() { connect.AssertEqual(t, host.told, told) })
		connect.AssertEqual(t, host.GetSnapshot().Version, version)
	})
}

// --- the sdk's own Sidecar ---

// The sdk's Sidecar without the calls that need a server.
type testAppLocalRole struct {
	*sidecarAppLocal
}

func (self *testAppLocalRole) enroll(device Device, answer func(*SidecarResult, error)) {}

func (self *testAppLocalRole) setForwardingDevice(device Device) {}

type testAppLocalPlatform struct {
	*testAppPlatform
	openLocal func(instance string, kindId string) (sidecarAppRole, error)
}

func (self *testAppLocalPlatform) open(account *sidecarAppAccount, instance string, kindId string) (sidecarAppRole, error) {
	return self.openLocal(instance, kindId)
}

type testAppConnectHost struct {
	SidecarConnectHost
}

type testAppCloudKeyHost struct {
	SidecarCloudKeyHost
}

// Each Sidecar of the app has the app's browser, its key hardware and the person's language, now and when they change; one
// that serves a window has none of them.
func TestSidecarAppHostServesEachSidecar(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		connectHost, cloudKeyHost := &testAppConnectHost{}, &testAppCloudKeyHost{}
		host.SetLocale("de-AT")
		host.SetConnectHost(connectHost)
		host.SetCloudKeyHost(cloudKeyHost)
		served := func(role *testAppRole) (services sidecarAppServices) {
			host.platform.settledSet(func() { services = role.served })
			return
		}

		host.SetWindow(SidecarAppWindowSearch, 60_000)
		window := host.opened("offline", "")
		if services := served(window); services != (sidecarAppServices{}) {
			t.Fatalf("a window's has %v", services)
		}
		host.SetForeground(true)
		synctest.Wait()
		window.finishClose()
		first := host.opened("online", "")
		if services := served(first); services != (sidecarAppServices{connectHost: connectHost, cloudKeyHost: cloudKeyHost, locale: "de-AT"}) {
			t.Fatalf("the app's has %v", services)
		}
		host.SetLocale("fr")
		host.SetConnectHost(nil)
		if services := served(first); services != (sidecarAppServices{cloudKeyHost: cloudKeyHost, locale: "fr"}) {
			t.Fatalf("after a change it has %v", services)
		}
	})
}

// A service that did not change is not given again: a new key host ends a cloud sign-in that is under way.
func TestSidecarAppHostGivesTheSidecarWhatChanged(t *testing.T) {
	owner := &Sidecar{}
	role := &sidecarAppLocal{owner: owner}
	connectHost, cloudKeyHost := &testAppConnectHost{}, &testAppCloudKeyHost{}
	role.serve(sidecarAppServices{connectHost: connectHost, cloudKeyHost: cloudKeyHost, locale: "de-AT"})
	cloudSetup := owner.CloudSetup()
	given := func() (SidecarConnectHost, SidecarCloudKeyHost, string) {
		connected, _, _ := owner.computeHosts()
		return connected, cloudSetup.keyHost, owner.disclosureMemoryOf().localeNow()
	}
	if connected, keys, locale := given(); connected != connectHost || keys != cloudKeyHost || locale != "de-AT" {
		t.Fatalf("it has %v, %v, %q", connected, keys, locale)
	}
	// as if another had been set since
	other := &testAppCloudKeyHost{}
	cloudSetup.SetCloudKeyHost(other)
	role.serve(sidecarAppServices{cloudKeyHost: cloudKeyHost, locale: "fr"})
	if connected, keys, locale := given(); connected != nil || keys != other || locale != "fr" {
		t.Fatalf("after a change it has %v, %v, %q", connected, keys, locale)
	}
}

// Over the sdk's Sidecar and a real state directory: it admits work only in front or for a window, is the same one on the
// way back, and opens again as soon as the last one has closed.
func TestSidecarAppHostRunsTheSdksSidecar(t *testing.T) {
	world := newTestSidecarWorld(t)
	owners := []*Sidecar{}
	platform := &testAppLocalPlatform{testAppPlatform: &testAppPlatform{records: map[string]string{testAppInstance: testAppClientId}}}
	phone := newSidecarAppPhone(&SidecarAppHostSettings{StateRoot: world.stateDir, HostClass: SidecarHostClassAndroid}, world.keyStore, nil)
	platform.openLocal = func(instance string, kindId string) (sidecarAppRole, error) {
		settings := phone.sidecarSettings(instance, kindId)
		// the core's part alone, with no component's listener
		settings.Components = NewStringList()
		owner, err := newSidecarLocal(context.Background(), world.space, world.keyStore, nil, settings, &sidecarLocalOptions{
			hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
		})
		if err != nil {
			return nil, err
		}
		platform.set(func() { owners = append(owners, owner) })
		return &testAppLocalRole{sidecarAppLocal: &sidecarAppLocal{owner: owner}}, nil
	}
	host := &testAppHost{SidecarAppHost: newSidecarAppHost(DefaultSidecarAppHostSettings(), platform), t: t, platform: platform.testAppPlatform}
	defer func() {
		host.Close()
		platform.set(func() {
			for _, owner := range owners {
				world.close(t, owner)
			}
		})
	}()
	host.setShell(&testAppShell{open: true})
	host.SetDevice(newTestAppDevice())
	host.SetUserUnlocked(true)
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(testSidecarTimeout); !ok(); time.Sleep(5 * time.Millisecond) {
			if end.Before(time.Now()) {
				t.Fatalf("%s: %+v", what, *host.GetSnapshot())
			}
		}
	}
	runs := func() bool { return host.app() != nil && !host.app().GetPaused() }

	host.SetForeground(true)
	until("it runs in front", runs)
	first := host.app()
	host.SetForeground(false)
	until("it is paused", first.GetPaused)
	connect.AssertEqual(t, host.app() == first, true)

	host.SetWindow(SidecarAppWindowFill, 60000)
	until("a fill has it", func() bool { return host.window(SidecarAppWindowFill) == first })
	connect.AssertEqual(t, first.GetPaused(), false)
	host.SetWindow(SidecarAppWindowFill, 0)
	until("it is paused again", first.GetPaused)

	host.SetForeground(true)
	until("it runs again", runs)
	connect.AssertEqual(t, host.app() == first, true)

	host.SetForeground(false)
	host.LowMemory()
	connect.AssertEqual(t, host.app() == nil, true)
	host.SetForeground(true)
	until("another runs", runs)
	connect.AssertEqual(t, host.app() == first, false)
}

// What each kind of Sidecar opens with (§18.4, §18.5, §18.7).
func TestSidecarAppHostSettingsOfEachKind(t *testing.T) {
	phone := newSidecarAppPhone(&SidecarAppHostSettings{StateRoot: "/state", HostClass: SidecarHostClassIos, MemoryBudgetByteCount: 7, SessionCopyByteCount: 9}, nil, nil)
	for kindId, want := range map[string]struct {
		components []string
		paused     bool
	}{
		sidecarAppSessionApp:   {components: []string{"evs", "mail", "sockets", "tls"}, paused: true},
		SidecarAppWindowFill:   {components: []string{"mail"}, paused: true},
		SidecarAppWindowSearch: {components: []string{"evs", "mail"}},
		SidecarAppWindowWake:   {},
	} {
		settings := phone.sidecarSettings(testAppInstance, kindId)
		connect.AssertEqual(t, settings.StateDir, "/state/"+testAppInstance)
		connect.AssertEqual(t, settings.Instance, testAppInstance)
		connect.AssertEqual(t, settings.HostClass, SidecarHostClassIos)
		connect.AssertEqual(t, settings.MemoryBudgetByteCount, int64(7))
		connect.AssertEqual(t, settings.SessionCopyByteCount, int64(9))
		connect.AssertEqual(t, settings.InitiallyPaused, want.paused)
		if components := settings.Components.getAll(); !slices.Equal(components, want.components) {
			t.Errorf("%s runs %v, want %v", kindId, components, want.components)
		}
	}
}

// The record beside the state directories is one instance's, and a missing one says nothing.
func TestSidecarAppHostKeepsWhichClientEnrolled(t *testing.T) {
	phone := newSidecarAppPhone(&SidecarAppHostSettings{StateRoot: t.TempDir() + "/sidecar"}, nil, nil)
	connect.AssertEqual(t, phone.enrolledUnder(testAppInstance), "")
	phone.setEnrolledUnder(testAppInstance, testAppClientId)
	connect.AssertEqual(t, phone.enrolledUnder(testAppInstance), testAppClientId)
	connect.AssertEqual(t, phone.enrolledUnder(testAppOtherInstance), "")
	connect.AssertEqual(t, phone.account(nil) == nil, true)
}
