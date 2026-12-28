//go:build !ios_extension && !js && !ios && !android

package sdk

// The phone app's sidecar host over a script of the phone: when the Sidecar opens, pauses and closes, what each start
// tells it, when it enrolls and unlocks, and where the sidecar stands. Ported from Android's SidecarLifecycleTest, with
// the pause (owner decision 197).

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	testAppMemberId       = "31415926-5358-4979-8323-846264338327"
	testAppOtherMemberId  = "27182818-2845-4904-9523-536028747135"
	testAppClientId       = "11111111-2222-4333-8444-555555555555"
	testAppOtherClientId  = "66666666-7777-4888-9999-aaaaaaaaaaaa"
	// the state an earlier build kept for testAppNetworkId, whoever of it signed in
	testAppSharedInstance = "2f0c9a4e7b1d4c3a9e5f0a1b2c3d4e5f"
)

var (
	testAppInstance      = sidecar.SidecarInstanceForMember(testAppId(testAppNetworkId), testAppId(testAppMemberId))
	testAppOtherInstance = sidecar.SidecarInstanceForMember(testAppId(testAppOtherNetworkId), testAppId(testAppMemberId))
	// another person of the first network
	testAppOtherMembersInstance = sidecar.SidecarInstanceForMember(testAppId(testAppNetworkId), testAppId(testAppOtherMemberId))
)

// Zero for text that is no id.
func testAppId(text string) sidecar.Id {
	id, _ := sidecar.ParseId(text)
	return id
}

// A device of one sign-in: the host reads its ids alone.
type testAppDevice struct {
	Device
	networkId string
	memberId  string
	clientId  string
	// who they are in their own account's network, "" for a sign-in that says nothing of it
	userId string
	// a team member's sign-in, and what the network is called
	team        bool
	networkName string
	// the app's, nil for none
	space *NetworkSpace
}

func (self *testAppDevice) GetNetworkSpace() *NetworkSpace { return self.space }

func newTestAppDevice() *testAppDevice {
	return &testAppDevice{networkId: testAppNetworkId, memberId: testAppMemberId, clientId: testAppClientId}
}

// Another person of the same network, signed in through a device client of their own.
func newTestAppOtherMembersDevice() *testAppDevice {
	return &testAppDevice{networkId: testAppNetworkId, memberId: testAppOtherMemberId, clientId: testAppOtherClientId}
}

// What the core says in a state of memberId's sidecar: whose it is, wherever one is recorded.
func newTestAppCore(memberId string, stateId string, reasonId string) sidecarAppCore {
	core := sidecarAppCore{stateId: stateId, reasonId: reasonId, enrolled: stateId != "unenrolled" || reasonId != ""}
	if core.enrolled {
		core.memberId = memberId
	}
	return core
}

// One Sidecar as the host drives it. Every field is under its platform's stateLock.
type testAppRole struct {
	platform *testAppPlatform
	// whose place it opened in
	memberId string
	device   *testAppDevice
	owner    *Sidecar

	said    sidecarAppCore
	calls   []string
	served  sidecarAppServices
	changed func()
	enrolls []func(*SidecarResult, error)
	unlocks []func(*SidecarResult, error)
	uses    []func(*SidecarResult, error)
	closed  func()
	// it has work that its end would cut
	working bool
	// an enclave of the person's own waits to be let in
	makingEnclave bool
	sendingMail   bool
	// each sign-out it was asked for, which the test answers
	signOuts []func(*SidecarResult, error)
	// each hold of what wakes the phone, which the test answers
	holds []func(whole bool)
	// each read of what waits, which the test answers, and what hears of it in the open app, nil once nothing does
	reads []func(waiting *sidecarAppWaiting)
	seen  func(waiting *sidecarAppWaiting)
	// for each read, whether it was asked for the news about the network's name
	namesAsked []bool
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

// The core is in another state, and hasn't said so.
func (self *testAppRole) moves(stateId string, reasonId string) {
	self.platform.settledSet(func() { self.said = newTestAppCore(self.memberId, stateId, reasonId) })
}

// The core is in another state, and says so.
func (self *testAppRole) says(stateId string, reasonId string) {
	self.moves(stateId, reasonId)
	self.tells()
}

// The core says all of this of itself now.
func (self *testAppRole) saysAll(core sidecarAppCore) {
	self.platform.settledSet(func() { self.said = core })
	self.tells()
}

// The core says that something of its state changed.
func (self *testAppRole) tells() {
	var changed func()
	self.platform.settledSet(func() { changed = self.changed })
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

func (self *testAppRole) signOut(networkId string, review string, deleteStorage bool, keepUnreadableStorage bool, answer func(*SidecarResult, error)) {
	if networkId != testAppNetworkId {
		self.call("of " + networkId)
	}
	if review != testAppSignOutReview {
		self.call("by " + review)
	}
	self.call(fmt.Sprintf("sign-out:%t:%t", deleteStorage, keepUnreadableStorage))
	self.platform.set(func() { self.signOuts = append(self.signOuts, answer) })
}

func (self *testAppRole) use(answer func(*SidecarResult, error)) {
	self.call("use")
	self.platform.set(func() { self.uses = append(self.uses, answer) })
}

// The idle time closes its keychain, and it says so.
func (self *testAppRole) idles() {
	self.platform.settledSet(func() { self.said.stateId, self.said.reasonId, self.said.idle = "locked", "", true })
	self.tells()
}

func (self *testAppRole) setForwardingDevice(device Device) {
	self.call("forwarding")
	self.platform.set(func() { self.device = device.(*testAppDevice) })
}

func (self *testAppRole) serve(services sidecarAppServices) {
	self.platform.set(func() { self.served = services })
}

func (self *testAppRole) askLog() {
	self.call("log")
}

func (self *testAppRole) checkClock() {
	self.call("clock")
}

func (self *testAppRole) busy() (working bool) {
	self.platform.set(func() { working = self.working })
	return working
}

func (self *testAppRole) losesEnclave() (making bool) {
	self.platform.set(func() { making = self.makingEnclave })
	return making
}

func (self *testAppRole) stopsMail() (sending bool) {
	self.platform.set(func() { sending = self.sendingMail })
	return sending
}

func (self *testAppRole) setMetered(metered bool) {
	self.call(fmt.Sprintf("metered:%t", metered))
}

func (self *testAppRole) holdWakes(wanted sidecarAppNotifications, answer func(whole bool)) {
	self.call(map[sidecarAppNotifications]string{
		{approvals: true, mail: true}: "hold-wakes", {approvals: true}: "hold-approvals", {mail: true}: "hold-mail", {}: "end-wakes",
		{finishes: true}: "hold-finishes", {security: true}: "hold-security", {approvals: true, security: true}: "hold-approvals-security",
	}[wanted])
	self.platform.set(func() { self.holds = append(self.holds, answer) })
}

func (self *testAppRole) waiting(ctx context.Context, asksName bool, answer func(waiting *sidecarAppWaiting)) {
	self.call("read")
	self.platform.set(func() { self.namesAsked = append(self.namesAsked, asksName) })
	self.platform.set(func() { self.reads = append(self.reads, answer) })
}

func (self *testAppRole) followWaiting(seen func(waiting *sidecarAppWaiting)) func() {
	self.platform.set(func() { self.seen = seen })
	return func() { self.platform.set(func() { self.seen = nil }) }
}

// Answers the last hold.
func (self *testAppRole) held(whole bool) {
	var answer func(whole bool)
	self.platform.settledSet(func() { answer = self.holds[len(self.holds)-1] })
	answer(whole)
	synctest.Wait()
}

func (self *testAppRole) setForeground(on bool) {
	self.call(map[bool]string{true: "front", false: "back"}[on])
}

func (self *testAppRole) freeModels() {
	self.call("free")
}

func (self *testAppRole) grant(kindId string, budget time.Duration) func() {
	self.call(fmt.Sprintf("%s:%v", kindId, budget))
	return func() { self.call("end-" + kindId) }
}

func (self *testAppRole) workOn(budget time.Duration, ownModels bool) func() {
	self.call(fmt.Sprintf("work:%v:%t", budget, ownModels))
	return func() { self.call("end-work") }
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
	// the real one's files beside the state directories
	phone     *sidecarAppPhone
	stateLock sync.Mutex
	opens     []*testAppOpen
	checked   []Device
	// whose the state of testAppSharedInstance is, or why it doesn't say, and how often it was asked
	sharedMemberId string
	claimErr       error
	claimCount     int
	// each ask whether the account has a way to sign in, which the test answers
	guestReads []func(guest bool, err error)
	// how often the device client of an instance was written down
	enrolledCount int
	// how far the phone's clock is ahead of the timers, which stand still while the OS holds the process
	held time.Duration
	over bool
	// why the server ended each device's sign-in, and who listens for it
	causes  map[Device]string
	follows map[Device][]func(cause string)
	// each erase the host asked for, which the test answers
	erases []*testAppErase
	// what it counts of unsaved work, and how often it was asked
	unsaved      *sidecar.SidecarUnsavedWork
	unsavedErr   error
	countedCount int
	// what going on with a sign-out finds, and how often it did
	signOutEnded   bool
	finishErr      error
	finishedCount  int
	keepSignOutErr error
}

type testAppErase struct {
	record sidecarAppDeletedNetwork
	answer chan error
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
	return &sidecarAppAccount{
		networkId: testAppId(signedIn.networkId), memberId: testAppId(signedIn.memberId), clientId: signedIn.clientId, device: device,
		networkName: signedIn.networkName, team: signedIn.team, userId: testAppId(signedIn.userId),
	}
}

func (self *testAppPlatform) place(account *sidecarAppAccount) sidecarAppPlace {
	return self.phone.place(account)
}

func (self *testAppPlatform) teamJoins() *sidecarTeamJoins { return self.phone.teamJoins() }

func (self *testAppPlatform) claim(account *sidecarAppAccount) (place sidecarAppPlace, err error) {
	self.set(func() {
		self.claimCount += 1
		place = self.phone.ownPlace(account)
		if err = self.claimErr; err != nil {
			place = sidecarAppPlace{}
		} else if testAppId(self.sharedMemberId) == account.memberId {
			place = sidecarAppPlace{instance: testAppSharedInstance, enrolledUnder: self.phone.enrolledUnder(testAppSharedInstance)}
		}
	})
	return
}

// How often it was asked whose the earlier build's state is.
func (self *testAppPlatform) claims() (count int) {
	self.settledSet(func() { count = self.claimCount })
	return
}

// An earlier build kept the state of memberId, enrolled under clientId, by the network alone.
func (self *testAppPlatform) keepShared(t *testing.T, memberId string, clientId string) {
	t.Helper()
	if err := os.MkdirAll(self.phone.stateDir(testAppSharedInstance), 0o700); err != nil {
		t.Fatal(err)
	}
	self.phone.setEnrolledUnder(testAppSharedInstance, clientId)
	self.set(func() { self.sharedMemberId = memberId })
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
	return opened.role, os.MkdirAll(self.phone.stateDir(instance), 0o700)
}

func (self *testAppPlatform) setEnrolledUnder(instance string, clientId string) {
	self.set(func() { self.enrolledCount += 1 })
	self.phone.setEnrolledUnder(instance, clientId)
}

func (self *testAppPlatform) signInCause(device Device) (cause string) {
	self.set(func() { cause = self.causes[device] })
	return
}

func (self *testAppPlatform) followSignIn(device Device, ended func(cause string)) Sub {
	self.set(func() {
		if self.follows == nil {
			self.follows = map[Device][]func(cause string){}
		}
		self.follows[device] = append(self.follows[device], ended)
	})
	return newSub(func() { self.set(func() { delete(self.follows, device) }) })
}

// The server ends the device's sign-in with cause, and whoever follows it hears so.
func (self *testAppPlatform) ends(device Device, cause string) {
	var follows []func(cause string)
	self.settledSet(func() {
		if self.causes == nil {
			self.causes = map[Device]string{}
		}
		self.causes[device] = cause
		follows = self.follows[device]
	})
	for _, ended := range follows {
		ended(cause)
	}
	synctest.Wait()
}

func (self *testAppPlatform) deletedNetworks() []sidecarAppDeletedNetwork {
	return self.phone.deletedNetworks()
}

func (self *testAppPlatform) keepDeletedNetwork(record sidecarAppDeletedNetwork) error {
	return self.phone.keepDeletedNetwork(record)
}

func (self *testAppPlatform) keepsState(instance string) bool {
	return self.phone.keepsState(instance)
}

func (self *testAppPlatform) signOuts() []sidecarAppSignOutRecord {
	return self.phone.signOuts()
}

func (self *testAppPlatform) keepSignOut(record sidecarAppSignOutRecord) error {
	if self.keepSignOutErr != nil {
		return self.keepSignOutErr
	}
	return self.phone.keepSignOut(record)
}

func (self *testAppPlatform) dropSignOut(instance string) error {
	return self.phone.dropSignOut(instance)
}

func (self *testAppPlatform) finishSignOut(record sidecarAppSignOutRecord) (ended bool, err error) {
	self.set(func() {
		self.finishedCount += 1
		ended, err = self.signOutEnded, self.finishErr
	})
	return
}

func (self *testAppPlatform) told(instance string) *sidecarAppToldRecord {
	return self.phone.told(instance)
}

func (self *testAppPlatform) keepTold(instance string, record *sidecarAppToldRecord) error {
	return self.phone.keepTold(instance, record)
}

func (self *testAppPlatform) noticeSettings(instance string) sidecarAppNoticeSettings {
	return self.phone.noticeSettings(instance)
}

func (self *testAppPlatform) keepNoticeSettings(instance string, settings sidecarAppNoticeSettings) error {
	return self.phone.keepNoticeSettings(instance, settings)
}

func (self *testAppPlatform) leftStorage(except string) ([]sidecar.SidecarStateStorage, bool, error) {
	return self.phone.leftStorage(except)
}

func (self *testAppPlatform) states() ([]string, error) { return self.phone.states() }

func (self *testAppPlatform) left(instance string) (sidecar.SidecarStateLeft, error) {
	return self.phone.left(instance)
}

func (self *testAppPlatform) eraseLeft(instance string, networkIds []sidecar.Id) (bool, error) {
	return self.phone.eraseLeft(instance, networkIds)
}

// How often it went on with a sign-out.
func (self *testAppPlatform) finished() (count int) {
	self.settledSet(func() { count = self.finishedCount })
	return
}

func (self *testAppPlatform) unsavedWork(ctx context.Context, record sidecarAppDeletedNetwork) (unsaved *sidecar.SidecarUnsavedWork, err error) {
	self.set(func() {
		self.countedCount += 1
		unsaved, err = self.unsaved, self.unsavedErr
	})
	return
}

func (self *testAppPlatform) erase(record sidecarAppDeletedNetwork) error {
	erase := &testAppErase{record: record, answer: make(chan error, 1)}
	self.set(func() {
		if self.over {
			erase.answer <- errors.New("the test is over")
		}
		self.erases = append(self.erases, erase)
	})
	if err := <-erase.answer; err != nil {
		return err
	}
	return self.phone.keepDeletedNetwork(sidecarAppDeletedNetwork{NetworkId: record.NetworkId, Erased: true, instance: record.instance})
}

// The erases the host asked for so far.
func (self *testAppPlatform) erased() (erases []*testAppErase) {
	self.settledSet(func() { erases = slices.Clone(self.erases) })
	return
}

func (self *testAppPlatform) checkDeviceClock(device Device) {
	self.set(func() { self.checked = append(self.checked, device) })
}

func (self *testAppPlatform) readGuest(device Device, answer func(guest bool, err error)) {
	self.set(func() { self.guestReads = append(self.guestReads, answer) })
}

// How often it was read, and the last read's answer.
func (self *testAppPlatform) guestRead() (count int, answer func(guest bool, err error)) {
	self.settledSet(func() {
		if count = len(self.guestReads); 0 < count {
			answer = self.guestReads[count-1]
		}
	})
	return
}

func (self *testAppPlatform) now() (now time.Time) {
	self.set(func() { now = time.Now().Add(self.held) })
	return
}

func (self *testAppPlatform) after(wait time.Duration, call func()) func() {
	timer := time.AfterFunc(wait, call)
	return func() { timer.Stop() }
}

// A phone on which testAppMemberId set the sidecar up through testAppClientId.
func newTestAppPlatform(t *testing.T) *testAppPlatform {
	phone := newSidecarAppPhone(&SidecarAppHostSettings{StateRoot: filepath.Join(t.TempDir(), "sidecar")}, nil, nil)
	phone.setEnrolledUnder(testAppInstance, testAppClientId)
	return &testAppPlatform{phone: phone}
}

type testAppShell struct {
	stateLock sync.Mutex
	open      bool
	listener  SidecarShellListener
	attached  *Sidecar
	// how often it was given a Sidecar
	givenCount int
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
	if owner != nil {
		self.givenCount += 1
	}
}

func (self *testAppShell) given() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.givenCount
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
	// each snapshot the app read as it was told
	read []*SidecarAppHostSnapshot
}

// See SidecarAppHostListener.
func (self *testAppHost) HostChanged() {
	snapshot := self.GetSnapshot()
	self.platform.set(func() {
		self.told += 1
		self.read = append(self.read, snapshot)
	})
}

// No snapshot since the last ask led to a Sidecar or named one, and the shell was given none.
func (self *testAppHost) requireNothingShown(given int) {
	self.t.Helper()
	var read []*SidecarAppHostSnapshot
	self.platform.settledSet(func() { read, self.read = self.read, nil })
	for _, snapshot := range append(read, self.GetSnapshot()) {
		if snapshot.SessionId != 0 || snapshot.FillSessionId != 0 || snapshot.SearchSessionId != 0 || snapshot.WakeSessionId != 0 ||
			snapshot.NetworkId+snapshot.ClientId+snapshot.Instance+snapshot.SidecarId != "" || snapshot.Runs {
			self.t.Fatalf("a snapshot shows %+v", *snapshot)
		}
	}
	for sessionId := range int64(10) {
		if self.GetSidecar(sessionId) != nil {
			self.t.Fatalf("session %d has a Sidecar", sessionId)
		}
	}
	connect.AssertEqual(self.t, self.shell.given(), given)
}

// Runs test over a host whose shell is open and whose phone is signed in, enrolled and unlocked, with the app in the
// background.
func testSidecarAppHost(t *testing.T, test func(t *testing.T, host *testAppHost)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		platform := newTestAppPlatform(t)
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
		host.end()
	})
}

// Closes the host, and what is still to open or to erase answers.
func (self *testAppHost) end() {
	self.Close()
	self.platform.settledSet(func() {
		self.platform.over = true
		for _, open := range self.platform.opens {
			select {
			case open.answer <- testAppOpened{err: errors.New("the test is over")}:
			default:
			}
		}
		for _, erase := range self.platform.erases {
			select {
			case erase.answer <- errors.New("the test is over"):
			default:
			}
		}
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
	open := self.lastOpen()
	role := &testAppRole{platform: self.platform, memberId: open.account.memberId.String(), owner: &Sidecar{}, said: core}
	open.answer <- testAppOpened{role: role}
	synctest.Wait()
	return role
}

func (self *testAppHost) opened(stateId string, reasonId string) *testAppRole {
	self.t.Helper()
	return self.openedWith(newTestAppCore(self.lastOpen().account.memberId.String(), stateId, reasonId))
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
		platform := newTestAppPlatform(t)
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

// A Sidecar that ended by itself, since its person took a start over back, makes room for another one, which is open once
// the state directory is free.
func TestSidecarAppHostOpensAnotherForOneThatEnded(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		first := host.front("online", "")
		before := host.GetSnapshot()
		first.platform.settledSet(func() {
			first.said = newTestAppCore(testAppMemberId, "unenrolled", "")
			first.said.closed = true
		})
		first.tells()
		if !first.isClosed() || host.app() != nil || host.shell.shows() != nil {
			t.Fatal("the one that ended is still shown")
		}
		connect.AssertEqual(t, host.openCount(), 1)
		first.finishClose()
		connect.AssertEqual(t, host.openCount(), 2)
		second := host.opened("online", "")
		connect.AssertEqual(t, host.state(), SidecarAppHostOnline)
		after := host.GetSnapshot()
		if host.app() != second.owner || after.SessionId <= before.SessionId || after.Instance != before.Instance {
			t.Fatalf("%+v after %+v", *after, *before)
		}
		// neither is set up again: the network has the device it had
		for _, role := range []*testAppRole{first, second} {
			if calls := role.called(); strings.Contains(calls, "enroll") {
				t.Errorf("the host asked %q", calls)
			}
		}
	})
}

// What a quit would cut is asked of the Sidecar that is open, and of none that has closed: an enclave that waits to be let
// in is no agent's turn, an agent's turn is no such enclave, and a mail that is being sent is neither.
func TestSidecarAppHostSaysWhatAQuitCuts(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		check := func(busy bool, losesEnclave bool, stopsMail bool) {
			t.Helper()
			connect.AssertEqual(t, host.IsBusy(), busy)
			connect.AssertEqual(t, host.QuitLosesEnclave(), losesEnclave)
			connect.AssertEqual(t, host.QuitStopsMail(), stopsMail)
		}
		check(false, false, false)
		role := host.front("online", "")
		check(false, false, false)
		role.platform.settledSet(func() { role.makingEnclave = true })
		check(false, true, false)
		role.platform.settledSet(func() { role.makingEnclave, role.working = false, true })
		check(true, false, false)
		role.platform.settledSet(func() { role.working, role.sendingMail = false, true })
		check(false, false, true)
	})
}

// What each state lets a screen do.
func TestSidecarAppHostTellsAScreenWhatItMayDo(t *testing.T) {
	for _, c := range []struct {
		stateId   string
		reasonId  string
		runs      bool
		shows     bool
		forgets   bool
		sidecarId string
		// "" for what the core says
		state string
	}{
		{stateId: "online", runs: true, shows: true, sidecarId: "a-sidecar"},
		{stateId: "offline", runs: true, shows: true, sidecarId: "a-sidecar"},
		// its keychain opens
		{stateId: "locked", shows: true, state: "starting"},
		{stateId: "revoked", forgets: true, sidecarId: "a-sidecar"},
		{stateId: "unenrolled", reasonId: "session_ended", forgets: true, sidecarId: "a-sidecar"},
		{stateId: "unenrolled", reasonId: "keystore_lost", sidecarId: "a-sidecar"},
	} {
		t.Run(c.stateId+c.reasonId, func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				host.SetForeground(true)
				core := newTestAppCore(testAppMemberId, c.stateId, c.reasonId)
				core.sidecarId = "a-sidecar"
				host.openedWith(core)
				connect.AssertEqual(t, host.state(), cmp.Or(c.state, strings.TrimSuffix(c.stateId+" "+c.reasonId, " ")))
				snapshot := host.GetSnapshot()
				connect.AssertEqual(t, []bool{snapshot.Runs, snapshot.Shows, snapshot.Forgets}, []bool{c.runs, c.shows, c.forgets})
				connect.AssertEqual(t, []string{snapshot.CoreStateId, snapshot.CoreReasonId, snapshot.SidecarId}, []string{c.stateId, c.reasonId, c.sidecarId})

				host.SetForeground(false)
				snapshot = host.GetSnapshot()
				connect.AssertEqual(t, snapshot.StateId, SidecarAppHostPaused)
				connect.AssertEqual(t, []bool{snapshot.Runs, snapshot.Shows, snapshot.Forgets}, []bool{false, true, false})
			})
		})
	}
}

// The app offers what brings the person back where only a new sign-in does, and never signs a guest out.
func TestSidecarAppHostOffersANewSignIn(t *testing.T) {
	ended := func(host *testAppHost) { host.front("unenrolled", "session_ended") }
	unknown := func(host *testAppHost) {
		host.SetDevice(&testAppDevice{networkId: testAppNetworkId, clientId: testAppClientId})
		host.SetForeground(true)
	}
	for _, c := range []struct {
		name    string
		stand   func(host *testAppHost)
		stateId string
	}{
		{name: "the session ended", stand: ended, stateId: "unenrolled session_ended"},
		{name: "the sign-in names nobody", stand: unknown, stateId: "unavailable person_unknown"},
	} {
		t.Run(c.name, func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				c.stand(host)
				connect.AssertEqual(t, host.state(), c.stateId)
				// one read each time, whatever else happens, and nothing is offered before the server answers
				read := func(want int) (answer func(guest bool, err error)) {
					t.Helper()
					host.CheckClock()
					count, answer := host.platform.guestRead()
					connect.AssertEqual(t, count, want)
					return answer
				}
				offers := func(want string) {
					t.Helper()
					connect.AssertEqual(t, host.GetSnapshot().SignInActId, want)
					connect.AssertEqual(t, host.state(), c.stateId)
				}
				answer := read(1)
				offers("")
				answer(false, errors.New("offline"))
				read(1)
				offers("")

				// the person comes back, and is a guest
				host.SetForeground(false)
				connect.AssertEqual(t, host.GetSnapshot().SignInActId, "")
				host.SetForeground(true)
				answer = read(2)
				answer(true, nil)
				offers(SidecarAppHostActAddSignIn)

				// they add a sign-in in the app, which renews the credential
				host.SignInChanged()
				late, answer := answer, read(3)
				offers(SidecarAppHostActAddSignIn)
				answer(false, nil)
				offers(SidecarAppHostActSignInAgain)
				late(true, nil)
				offers(SidecarAppHostActSignInAgain)

				// a read that fails takes back nothing the server said
				host.SignInChanged()
				read(4)(false, errors.New("offline"))
				offers(SidecarAppHostActSignInAgain)

				host.SetDevice(nil)
				connect.AssertEqual(t, host.GetSnapshot().SignInActId, "")
			})
		})
	}
}

// A host that keeps running is never away, so a read that failed is made again as the person comes back or tries again.
func TestSidecarAppHostThatKeepsRunningAsksForASignInAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		settings := DefaultSidecarAppHostSettings()
		settings.KeepRunning = true
		platform := newTestAppPlatform(t)
		host := &testAppHost{SidecarAppHost: newSidecarAppHost(settings, platform), t: t, platform: platform}
		host.setShell(&testAppShell{open: true})
		host.SetDevice(newTestAppDevice())
		host.SetUserUnlocked(true)
		host.front("unenrolled", "session_ended")
		connect.AssertEqual(t, host.state(), "unenrolled session_ended")
		read := func(want int) (answer func(guest bool, err error)) {
			t.Helper()
			synctest.Wait()
			count, answer := platform.guestRead()
			connect.AssertEqual(t, count, want)
			return answer
		}
		answer := read(1)
		// one that is still out is not made twice
		host.Retry()
		read(1)
		answer(false, errors.New("the server is away"))
		host.CheckClock()
		read(1)
		connect.AssertEqual(t, host.GetSnapshot().SignInActId, "")

		host.SetForeground(false)
		read(1)
		host.SetForeground(true)
		read(2)(false, errors.New("the server is away"))
		host.Retry()
		read(3)(false, nil)
		connect.AssertEqual(t, host.GetSnapshot().SignInActId, SidecarAppHostActSignInAgain)
		host.Retry()
		read(3)
		host.end()
	})
}

// The new sign-in is there, and its enrollment mends what the last one's end left.
func TestSidecarAppHostOffersNoSignInAfterANewOne(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.platform.phone.setEnrolledUnder(testAppOtherInstance, testAppOtherClientId)
		host.SetDevice(&testAppDevice{networkId: testAppOtherNetworkId, memberId: testAppMemberId, clientId: testAppClientId})
		role := host.front("unenrolled", "session_ended")
		connect.AssertEqual(t, role.called(), "forwarding front clock enroll")
		connect.AssertEqual(t, host.state(), "unenrolled session_ended")
		count, _ := host.platform.guestRead()
		connect.AssertEqual(t, count, 0)
	})
}

// One person's answer never shows a button to the next one.
func TestSidecarAppHostAnswersANewSignInForItsOwnAccount(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetDevice(&testAppDevice{networkId: testAppNetworkId, clientId: testAppClientId})
		host.SetForeground(true)
		_, first := host.platform.guestRead()
		// the next account's sign-in names nobody either
		host.SetDevice(&testAppDevice{networkId: testAppNetworkId, clientId: testAppOtherClientId})
		count, second := host.platform.guestRead()
		connect.AssertEqual(t, count, 2)
		first(false, nil)
		connect.AssertEqual(t, host.GetSnapshot().SignInActId, "")
		second(true, nil)
		connect.AssertEqual(t, host.GetSnapshot().SignInActId, SidecarAppHostActAddSignIn)
	})
}

// Every other state is mended without one, or by nothing the app can offer.
func TestSidecarAppHostOffersNoSignInElsewhere(t *testing.T) {
	for _, c := range [][2]string{
		{"online"}, {"offline"}, {"locked"}, {"revoked"}, {"unenrolled"}, {"unenrolled", "expired"}, {"unenrolled", "refused"},
		{"unenrolled", "parent_lost"}, {"unenrolled", "keystore_lost"},
	} {
		t.Run(strings.Join(c[:], " "), func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				host.front(c[0], c[1])
				count, _ := host.platform.guestRead()
				connect.AssertEqual(t, count, 0)
				connect.AssertEqual(t, host.GetSnapshot().SignInActId, "")
			})
		})
	}
}

func TestSidecarAppHostRunsEachNetworkInItsOwnInstance(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.front("online", "")
		connect.AssertEqual(t, host.lastOpen().instance, testAppInstance)
		// another network's directory is another: it doesn't wait for this one's close
		host.SetDevice(&testAppDevice{networkId: testAppOtherNetworkId, memberId: testAppMemberId, clientId: testAppOtherClientId})
		connect.AssertEqual(t, host.openCount(), 2)
		connect.AssertEqual(t, host.lastOpen().instance, testAppOtherInstance)
	})
}

// A team is one network of several people: a Sidecar of one, open or paused, closes and is never another's.
func TestSidecarAppHostRunsEachPersonInTheirOwnInstance(t *testing.T) {
	for _, paused := range []bool{false, true} {
		t.Run(fmt.Sprintf("paused %v", paused), func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				first := host.front("online", "")
				first.owner = &Sidecar{}
				first.called()
				host.SetForeground(!paused)
				host.SetDevice(newTestAppOtherMembersDevice())
				connect.AssertEqual(t, first.isClosed(), true)
				connect.AssertEqual(t, host.app() == nil, true)
				host.SetForeground(true)
				connect.AssertEqual(t, host.openCount(), 2)
				connect.AssertEqual(t, host.lastOpen().instance, testAppOtherMembersInstance)
				second := host.opened("unenrolled", "")
				connect.AssertEqual(t, second.called(), "forwarding front clock enroll")
				connect.AssertEqual(t, host.GetSnapshot().Instance, testAppOtherMembersInstance)

				// and back, under a new sign-in
				device := newTestAppDevice()
				device.clientId = testAppOtherClientId
				host.SetDevice(device)
				connect.AssertEqual(t, second.isClosed(), true)
				connect.AssertEqual(t, host.openCount(), 2)
				first.finishClose()
				connect.AssertEqual(t, host.lastOpen().instance, testAppInstance)
				connect.AssertEqual(t, host.opened("offline", "").called(), "forwarding front clock enroll")
			})
		})
	}
}

// The same device client under another person is no same sign-in either.
func TestSidecarAppHostTellsPeopleApartByTheirOwnId(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		first := host.front("online", "")
		device := newTestAppDevice()
		device.memberId = testAppOtherMemberId
		host.SetDevice(device)
		connect.AssertEqual(t, first.isClosed(), true)
		connect.AssertEqual(t, host.lastOpen().instance, testAppOtherMembersInstance)
	})
}

// One sign-in follows another with nothing between: a screen lets go of the last person's until the next one's is open.
func TestSidecarAppHostForgetsTheLastPersonAtOnce(t *testing.T) {
	otherNetwork := newTestAppDevice()
	otherNetwork.networkId = testAppOtherNetworkId
	again := newTestAppDevice()
	again.clientId = testAppOtherClientId
	for _, c := range []struct {
		name    string
		device  *testAppDevice
		forgets bool
	}{
		{name: "another person", device: newTestAppOtherMembersDevice(), forgets: true},
		{name: "another network", device: otherNetwork, forgets: true},
		{name: "the same person again", device: again},
	} {
		t.Run(c.name, func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				host.SetForeground(true)
				// nobody was here before
				connect.AssertEqual(t, host.GetSnapshot().Forgets, false)
				first := host.opened("online", "")
				host.SetDevice(c.device)
				says := func() []bool {
					snapshot := host.GetSnapshot()
					return []bool{snapshot.Runs, snapshot.Shows, snapshot.Forgets}
				}
				connect.AssertEqual(t, host.state(), "starting")
				connect.AssertEqual(t, says(), []bool{false, true, c.forgets})
				host.SetForeground(false)
				connect.AssertEqual(t, says(), []bool{false, true, c.forgets})
				host.SetForeground(true)
				first.finishClose()
				host.opened("online", "")
				connect.AssertEqual(t, says(), []bool{true, true, false})
			})
		})
	}
}

func TestSidecarAppHostOpensNoneForASignInThatNamesNobody(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		first := host.front("online", "")
		device := newTestAppDevice()
		device.memberId = ""
		host.SetDevice(device)
		connect.AssertEqual(t, first.isClosed(), true)
		connect.AssertEqual(t, host.state(), "unavailable person_unknown")
		snapshot := host.GetSnapshot()
		connect.AssertEqual(t, []bool{snapshot.CanRetry, snapshot.Runs, snapshot.Shows, snapshot.Forgets}, []bool{false, false, false, true})
		host.Retry()
		host.SetForeground(false)
		host.SetWindow(SidecarAppWindowFill, 25000)
		first.finishClose()
		connect.AssertEqual(t, host.openCount(), 1)
		connect.AssertEqual(t, host.state(), "unavailable person_unknown")
	})
}

// Another member's sidecar in this person's place: the core names whose it is, at once or once it is unlocked, or
// refuses to go on with it, and one whose keys are lost is no exception. Nothing of it is shown, run or written down, no
// button is offered, and only another sign-in asks again.
func TestSidecarAppHostClosesAnotherMembersSidecar(t *testing.T) {
	refused := sidecarResultOf("", fmt.Errorf("enroll: %w", sidecar.ErrSidecarOtherMember))
	connect.AssertEqual(t, refused.Code, SidecarErrorOtherMember)
	theirs := newTestAppCore(testAppOtherMemberId, "online", "")
	theirs.sidecarId, theirs.parentClientId = "theirs", testAppClientId
	// what an earlier build recorded names nobody until the keychain does
	locked := newTestAppCore("", "locked", "")
	locked.parentClientId = testAppClientId
	nameless := theirs
	nameless.stateId, nameless.reasonId, nameless.memberId = "unenrolled", "expired", ""
	lost := newTestAppCore("", "unenrolled", "keystore_lost")
	lost.parentClientId = testAppOtherClientId
	for _, c := range []struct {
		name string
		core sidecarAppCore
		// what it is asked for, and what it says then
		calls   string
		answers func(role *testAppRole)
	}{
		{name: "named", core: theirs},
		{name: "named while it is locked", core: newTestAppCore(testAppOtherMemberId, "locked", "")},
		{name: "its keys are lost", core: newTestAppCore(testAppOtherMemberId, "unenrolled", "keystore_lost")},
		{name: "its keys are lost, and only its sign-in is known", core: lost},
		{name: "its keys are lost, and nothing is known", core: newTestAppCore("", "unenrolled", "keystore_lost")},
		{name: "started over, and not finished", core: sidecarAppCore{stateId: "unenrolled", memberId: testAppOtherMemberId}},
		{name: "named once unlocked", core: locked, calls: "unlock", answers: func(role *testAppRole) {
			role.platform.set(func() { role.said = theirs })
			role.unlocks[0](&SidecarResult{Ok: true}, nil)
		}},
		{name: "refused", core: nameless, calls: "forwarding front clock enroll", answers: func(role *testAppRole) {
			role.enrolls[0](refused, nil)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				host.platform.phone.setEnrolledUnder(testAppOtherInstance, testAppOtherClientId)
				host.SetDevice(&testAppDevice{networkId: testAppOtherNetworkId, memberId: testAppMemberId, clientId: testAppClientId})
				host.SetForeground(true)
				role := host.openedWith(c.core)
				if c.answers != nil {
					connect.AssertEqual(t, role.called(), c.calls)
					host.requireNothingShown(0)
					c.answers(role)
				}
				connect.AssertEqual(t, role.called(), "close")
				host.requireNothingShown(0)
				connect.AssertEqual(t, host.state(), "unavailable other_sign_in")
				snapshot := host.GetSnapshot()
				connect.AssertEqual(t, []bool{snapshot.CanRetry, snapshot.Shows, snapshot.Forgets}, []bool{false, false, true})
				connect.AssertEqual(t, snapshot.SignInActId, "")

				role.finishClose()
				host.Retry()
				host.SetForeground(false)
				host.SetWindow(SidecarAppWindowFill, 25000)
				host.SetForeground(true)
				connect.AssertEqual(t, host.openCount(), 1)
				connect.AssertEqual(t, host.state(), "unavailable other_sign_in")
				// neither as this sign-in's nor as this person's
				connect.AssertEqual(t, host.platform.phone.enrolledUnder(testAppOtherInstance), testAppOtherClientId)
				host.platform.settledSet(func() { connect.AssertEqual(t, host.platform.enrolledCount, 0) })
				connect.AssertEqual(t, host.lastPerson, sidecarAppPerson{})

				host.SetDevice(newTestAppDevice())
				host.opened("online", "")
				connect.AssertEqual(t, host.state(), "online")
			})
		})
	}
	// api can know better than the core, whose own token named this person
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.platform.phone.setEnrolledUnder(testAppOtherInstance, testAppOtherClientId)
		host.SetDevice(&testAppDevice{networkId: testAppOtherNetworkId, memberId: testAppMemberId, clientId: testAppClientId})
		role := host.front("online", "")
		role.enrolls[0](refused, nil)
		connect.AssertEqual(t, role.isClosed(), true)
		connect.AssertEqual(t, host.state(), "unavailable other_sign_in")
		connect.AssertEqual(t, host.shell.shows() == nil, true)
		connect.AssertEqual(t, host.platform.phone.enrolledUnder(testAppOtherInstance), testAppOtherClientId)
	})
}

// This person's own whose keys are lost is shown, for only they can bring it back: named by the record, or by the sign-in
// it was set up under where an earlier build named nobody. So is a start over of theirs, which goes on.
func TestSidecarAppHostShowsItsOwnPersonALostSidecar(t *testing.T) {
	unnamed := newTestAppCore("", "unenrolled", "keystore_lost")
	unnamed.parentClientId = testAppClientId
	for _, c := range []struct {
		name  string
		core  sidecarAppCore
		calls string
	}{
		{name: "named", core: newTestAppCore(testAppMemberId, "unenrolled", "keystore_lost"), calls: "forwarding front clock"},
		{name: "known by its sign-in", core: unnamed, calls: "forwarding front clock"},
		{name: "started over", core: sidecarAppCore{stateId: "unenrolled", memberId: testAppMemberId}, calls: "forwarding front clock enroll"},
	} {
		t.Run(c.name, func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				host.SetForeground(true)
				role := host.openedWith(c.core)
				connect.AssertEqual(t, role.called(), c.calls)
				connect.AssertEqual(t, host.app() == role.owner, true)
				connect.AssertEqual(t, host.GetSnapshot().CoreReasonId, c.core.reasonId)
			})
		})
	}
}

// Until the core has said whose it is nobody has the Sidecar, and it is told nothing that would let it run, show or ask
// anything: it has no shell, screen, browser, device or window, and stays paused.
func TestSidecarAppHostHandsNothingOverBeforeItKnowsWhoseItIs(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetConnectHost(&testAppConnectHost{})
		host.SetLocale("de-AT")
		locked := newTestAppCore(testAppMemberId, "locked", "")
		locked.parentClientId = testAppClientId
		host.SetForeground(true)
		role := host.openedWith(locked)
		connect.AssertEqual(t, role.called(), "unlock")
		// whatever the app reports meanwhile
		host.CheckClock()
		host.SetLocale("fr")
		host.setShell(host.shell)
		role.tells()
		host.SetForeground(false)
		host.SetWindow(SidecarAppWindowWake, 25000)
		host.SetWindow(SidecarAppWindowFill, 25000)
		host.SetForeground(true)
		connect.AssertEqual(t, role.called(), "")
		host.requireNothingShown(0)
		host.platform.settledSet(func() { connect.AssertEqual(t, role.served, sidecarAppServices{}) })
		connect.AssertEqual(t, host.openCount(), 1)

		role.moves("offline", "")
		role.unlocks[0](&SidecarResult{Ok: true}, nil)
		connect.AssertEqual(t, role.called(), "forwarding front clock")
		connect.AssertEqual(t, host.app() == role.owner, true)
		connect.AssertEqual(t, host.shell.shows() == role.owner, true)
		host.platform.settledSet(func() { connect.AssertEqual(t, role.served.locale, "fr") })
	})
	// a window's waits for the same
	for _, kindId := range []string{SidecarAppWindowFill, SidecarAppWindowSearch, SidecarAppWindowWake} {
		testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
			host.SetWindow(kindId, 25000)
			role := host.openedWith(newTestAppCore(testAppMemberId, "locked", ""))
			connect.AssertEqual(t, role.called(), "")
			host.requireNothingShown(0)
			role.says("offline", "")
			connect.AssertEqual(t, host.window(kindId) == role.owner, true)
		})
	}
}

// One that is open and names nobody is nobody's to see. "Try again" opens it anew.
func TestSidecarAppHostShowsNoneThatNamesNobody(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetForeground(true)
		role := host.openedWith(sidecarAppCore{stateId: "offline", enrolled: true, sidecarId: "whose"})
		connect.AssertEqual(t, host.state(), "unavailable open_failed")
		connect.AssertEqual(t, host.GetSnapshot().CanRetry, true)
		connect.AssertEqual(t, role.called(), "")
		host.requireNothingShown(0)
		host.Retry()
		connect.AssertEqual(t, role.called(), "close")
		role.finishClose()
		connect.AssertEqual(t, host.openCount(), 2)
		host.opened("offline", "")
		connect.AssertEqual(t, host.state(), "offline")
	})
}

// A new identity that was interrupted names nobody until its enrollment is done, which is asked for and shown after.
func TestSidecarAppHostFinishesAnInterruptedEnrollment(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetForeground(true)
		role := host.openedWith(sidecarAppCore{stateId: "unenrolled", enrolled: true})
		connect.AssertEqual(t, role.called(), "forwarding front clock enroll")
		connect.AssertEqual(t, host.state(), "unenrolled")
		host.requireNothingShown(0)
		role.moves("offline", "")
		role.enrolls[0](&SidecarResult{Ok: true, Value: "a-sidecar"}, nil)
		connect.AssertEqual(t, host.state(), "offline")
		connect.AssertEqual(t, host.app() == role.owner, true)
	})
}

// The state an earlier build named by the network alone is asked whose it is, and is that person's from there on.
func TestSidecarAppHostAnEarlierBuildsState(t *testing.T) {
	for _, c := range []struct {
		name string
		// whose it is, and the device client it was enrolled under
		memberId string
		clientId string
		claims   int
		instance string
		calls    string
	}{
		{name: "this sign-in's", memberId: testAppOtherMemberId, clientId: testAppOtherClientId, instance: testAppSharedInstance,
			calls: "forwarding front clock"},
		{name: "of another sign-in of the same person", memberId: testAppOtherMemberId, clientId: testAppClientId, claims: 1,
			instance: testAppSharedInstance, calls: "forwarding front clock enroll"},
		{name: "another person's", memberId: testAppMemberId, clientId: testAppClientId, claims: 1,
			instance: testAppOtherMembersInstance, calls: "forwarding front clock enroll"},
		{name: "nobody's", claims: 1, instance: testAppOtherMembersInstance, calls: "forwarding front clock enroll"},
	} {
		t.Run(c.name, func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				host.platform.keepShared(t, c.memberId, c.clientId)
				host.SetDevice(newTestAppOtherMembersDevice())
				host.SetForeground(true)
				connect.AssertEqual(t, host.openCount(), 1)
				connect.AssertEqual(t, host.lastOpen().instance, c.instance)
				role := host.opened("offline", "")
				connect.AssertEqual(t, role.called(), c.calls)
				connect.AssertEqual(t, host.platform.claims(), c.claims)
				if c.instance == testAppSharedInstance {
					return
				}
				// this person has a state of their own now, so the earlier one is left alone
				host.SetDevice(nil)
				role.finishClose()
				host.SetDevice(newTestAppOtherMembersDevice())
				connect.AssertEqual(t, host.openCount(), 2)
				connect.AssertEqual(t, host.lastOpen().instance, testAppOtherMembersInstance)
				connect.AssertEqual(t, host.platform.claims(), c.claims)
			})
		})
	}
}

// While nobody can tell whose it is, nobody gets it, and nobody gets another in its place.
func TestSidecarAppHostAnEarlierBuildsStateThatDoesNotSay(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetDevice(nil)
		host.platform.keepShared(t, testAppMemberId, testAppOtherClientId)
		host.platform.set(func() { host.platform.claimErr = errors.New("the key store is locked") })
		host.SetDevice(host.device)
		host.SetWindow(SidecarAppWindowFill, 25000)
		connect.AssertEqual(t, host.platform.claims(), 0)
		host.SetWindow(SidecarAppWindowFill, 0)
		host.SetForeground(true)
		connect.AssertEqual(t, host.state(), "unavailable open_failed")
		connect.AssertEqual(t, host.GetSnapshot().Message, "the key store is locked")
		connect.AssertEqual(t, host.openCount(), 0)
		host.platform.settledSet(func() { host.platform.claimErr = nil })
		host.Retry()
		connect.AssertEqual(t, host.openCount(), 1)
		connect.AssertEqual(t, host.lastOpen().instance, testAppSharedInstance)
	})
}

// It is asked only after a Sidecar that still closes there has finished.
func TestSidecarAppHostAsksWhoseAStateIsOnceItIsFree(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetDevice(nil)
		host.platform.keepShared(t, testAppMemberId, testAppClientId)
		host.SetDevice(host.device)
		first := host.front("online", "")
		connect.AssertEqual(t, host.lastOpen().instance, testAppSharedInstance)
		host.SetDevice(newTestAppOtherMembersDevice())
		connect.AssertEqual(t, first.isClosed(), true)
		connect.AssertEqual(t, host.platform.claims(), 0)
		connect.AssertEqual(t, host.state(), "starting")
		first.finishClose()
		connect.AssertEqual(t, host.platform.claims(), 1)
		connect.AssertEqual(t, host.lastOpen().instance, testAppOtherMembersInstance)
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
		{name: "one of another sign-in of the same person", enrolledUnder: testAppOtherClientId, stateId: "offline", enrolls: true},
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
				host.platform.phone.setEnrolledUnder(testAppOtherInstance, c.enrolledUnder)
				host.SetDevice(&testAppDevice{networkId: testAppOtherNetworkId, memberId: testAppMemberId, clientId: testAppClientId})
				role := host.front(c.stateId, c.reasonId)
				if !c.enrolls {
					connect.AssertEqual(t, role.called(), "forwarding front clock")
					return
				}
				connect.AssertEqual(t, role.called(), "forwarding front clock enroll")
				// once a session, however often it says that it isn't
				role.says(c.stateId, c.reasonId)
				connect.AssertEqual(t, role.called(), "")
				role.moves("offline", "")
				role.enrolls[0](&SidecarResult{Ok: true, Value: "a-sidecar"}, nil)
				connect.AssertEqual(t, host.state(), "offline")
				synctest.Wait()
				connect.AssertEqual(t, host.platform.phone.enrolledUnder(testAppOtherInstance), testAppClientId)
				role.says("unenrolled", "expired")
				connect.AssertEqual(t, role.called(), "")
			})
		})
	}
}

// The core knows its parent better than the record does.
func TestSidecarAppHostTakesTheParentTheCoreNames(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetDevice(&testAppDevice{networkId: testAppOtherNetworkId, memberId: testAppMemberId, clientId: testAppClientId})
		host.SetForeground(true)
		core := newTestAppCore(testAppMemberId, "online", "")
		core.parentClientId = testAppClientId
		role := host.openedWith(core)
		connect.AssertEqual(t, role.called(), "forwarding front clock")
		synctest.Wait()
		connect.AssertEqual(t, host.platform.phone.enrolledUnder(testAppOtherInstance), testAppClientId)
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
		{name: "a team not paid for", result: &SidecarResult{Code: SidecarErrorTeamUnpaid, Message: "pay first"}, state: "unavailable team_unpaid", message: "pay first"},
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
		connect.AssertEqual(t, role.called(), "unlock")
		role.says("locked", "")
		connect.AssertEqual(t, role.called(), "")
		// the phone is unlocked and the keychain is still locked: the key store failed
		role.unlocks[0](&SidecarResult{Message: "no key"}, nil)
		connect.AssertEqual(t, host.state(), "unavailable keystore_failed")
		connect.AssertEqual(t, host.GetSnapshot().Message, "no key")
		role.says("offline", "")
		connect.AssertEqual(t, host.state(), "offline")
		connect.AssertEqual(t, role.called(), "forwarding front clock")
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("locked", "")
		role.moves("offline", "")
		role.unlocks[0](&SidecarResult{Ok: true, Value: "offline"}, nil)
		connect.AssertEqual(t, host.state(), "offline")
	})
}

// The phone is unlocked, so the person is told nothing they would have to do while its key store answers.
func TestSidecarAppHostSaysStartingWhileItsKeychainOpens(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("locked", "")
		connect.AssertEqual(t, host.state(), "starting")
		testAppAfter(sidecarAppUnlockWait / 2)
		connect.AssertEqual(t, host.state(), "starting")
		role.moves("offline", "")
		role.unlocks[0](&SidecarResult{Ok: true}, nil)
		connect.AssertEqual(t, host.state(), "offline")

		// it locks again while nobody uses it: a wait of its own, whatever is left of the first one
		role.called()
		role.says("locked", "")
		connect.AssertEqual(t, role.called(), "unlock")
		testAppAfter(sidecarAppUnlockWait * 3 / 4)
		connect.AssertEqual(t, host.state(), "starting")
		role.moves("offline", "")
		role.unlocks[1](&SidecarResult{Ok: true}, nil)
		connect.AssertEqual(t, host.state(), "offline")
	})
}

// A key store that never answers doesn't leave "Starting" for ever, and is asked again by the person alone.
func TestSidecarAppHostSaysLockedWhenTheKeyStoreDoesNotAnswer(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("locked", "")
		testAppAfter(sidecarAppUnlockWait - time.Second)
		connect.AssertEqual(t, host.state(), "starting")
		testAppAfter(time.Second)
		connect.AssertEqual(t, host.state(), "locked")
		role.says("locked", "")
		connect.AssertEqual(t, role.called(), "unlock")
		// the person can ask again, and is told the same if nothing answers
		connect.AssertEqual(t, host.GetSnapshot().CanRetry, true)
		host.Retry()
		connect.AssertEqual(t, host.state(), "starting")
		connect.AssertEqual(t, role.called(), "unlock")
		testAppAfter(sidecarAppUnlockWait)
		connect.AssertEqual(t, host.state(), "locked")
		connect.AssertEqual(t, host.GetSnapshot().CanRetry, true)
		// the first one's answer still counts
		role.moves("offline", "")
		role.unlocks[0](&SidecarResult{Ok: true}, nil)
		connect.AssertEqual(t, host.state(), "offline")
	})
}

// Nobody touched the app for a while: the page stays as it was, and the next touch opens the keychain without a word.
func TestSidecarAppHostKeepsThePageWhileItsKeychainRests(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		sessionId := host.GetSnapshot().SessionId
		role.called()
		role.idles()
		connect.AssertEqual(t, host.state(), "online")
		connect.AssertEqual(t, host.GetSnapshot().Shows, true)
		// not by itself, or the keys would never leave memory
		testAppAfter(time.Hour)
		connect.AssertEqual(t, role.called(), "")

		host.Used()
		host.Used()
		connect.AssertEqual(t, role.called(), "use")
		connect.AssertEqual(t, host.state(), "online")
		role.says("offline", "")
		role.uses[0](&SidecarResult{Ok: true}, nil)
		connect.AssertEqual(t, host.state(), "offline")
		connect.AssertEqual(t, host.GetSnapshot().SessionId, sessionId)
		role.says("online", "")

		// the next idle time is one more of the same
		role.idles()
		host.Used()
		connect.AssertEqual(t, role.called(), "use")
	})
}

// Every touch reports itself, and few of them reach the core.
func TestSidecarAppHostCountsATouchNowAndThen(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.Used()
		role := host.front("online", "")
		role.called()
		touch := func() string {
			host.Used()
			called := role.called()
			for _, answer := range role.uses {
				answer(&SidecarResult{Ok: true}, nil)
			}
			role.uses = nil
			return called
		}
		connect.AssertEqual(t, touch(), "use")
		connect.AssertEqual(t, touch(), "")
		testAppAfter(sidecarAppUseInterval - time.Second)
		connect.AssertEqual(t, touch(), "")
		testAppAfter(time.Second)
		connect.AssertEqual(t, touch(), "use")
		// one that locked in between counts at once
		role.idles()
		connect.AssertEqual(t, touch(), "use")
	})
}

// The key store is really locked, or fails: the page says so, and always has a button that asks again.
func TestSidecarAppHostSaysWhyAUseIsRefused(t *testing.T) {
	for _, c := range []struct {
		name   string
		result *SidecarResult
		state  string
	}{
		{"locked", &SidecarResult{Code: sidecarAppCodeLocked, Message: "the store is locked"}, "locked"},
		{"failed", &SidecarResult{Message: "no key"}, "unavailable keystore_failed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				role := host.front("online", "")
				role.idles()
				host.Used()
				role.called()
				role.uses[0](c.result, nil)
				connect.AssertEqual(t, host.state(), c.state)
				connect.AssertEqual(t, host.GetSnapshot().CanRetry, true)
				// a touch doesn't ask it over and over
				host.Used()
				connect.AssertEqual(t, role.called(), "")
				host.Retry()
				connect.AssertEqual(t, role.called(), "unlock")
				connect.AssertEqual(t, host.state(), "starting")
				role.moves("online", "")
				role.unlocks[0](&SidecarResult{Ok: true}, nil)
				connect.AssertEqual(t, host.state(), "online")
				connect.AssertEqual(t, host.GetSnapshot().CanRetry, false)
			})
		})
	}
}

// A key store that never answers a use doesn't leave a page standing that nothing can read.
func TestSidecarAppHostSaysLockedWhenAUseIsNotAnswered(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		role.idles()
		host.Used()
		role.called()
		testAppAfter(sidecarAppUnlockWait - time.Second)
		connect.AssertEqual(t, host.state(), "online")
		testAppAfter(time.Second)
		connect.AssertEqual(t, host.state(), "locked")
		connect.AssertEqual(t, host.GetSnapshot().CanRetry, true)
		host.Retry()
		connect.AssertEqual(t, role.called(), "unlock")
		role.moves("online", "")
		role.uses[0](&SidecarResult{Ok: true}, nil)
		connect.AssertEqual(t, host.state(), "online")
	})
}

// A message that wakes the app is a use, and so is the person's return.
func TestSidecarAppHostUsesItsKeychainForAMessageAndAReturn(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		role.idles()
		role.called()
		host.SetWindow(SidecarAppWindowWake, 10_000)
		connect.AssertEqual(t, role.called(), "use")
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		role.idles()
		host.SetForeground(false)
		role.called()
		host.SetForeground(true)
		if calls := role.called(); !strings.Contains(calls, "use") {
			t.Fatalf("the return was no use: %s", calls)
		}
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
				// it was never told that the app is in front
				connect.AssertEqual(t, role.called(), "unlock")
				connect.AssertEqual(t, host.state(), "starting")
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
		connect.AssertEqual(t, role.called(), "unlock")
		host.Retry()
		connect.AssertEqual(t, role.called(), "")
		role.moves("online", "")
		role.unlocks[0](&SidecarResult{Ok: true}, nil)
		connect.AssertEqual(t, host.state(), "online")
		connect.AssertEqual(t, role.called(), "forwarding front clock")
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
				host.platform.phone.setEnrolledUnder(testAppOtherInstance, testAppOtherClientId)
				host.SetDevice(&testAppDevice{networkId: testAppOtherNetworkId, memberId: testAppMemberId, clientId: testAppClientId})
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

// A set-up that failed because the phone had no network goes on by itself once it has one, once, whether the core was
// ever set up or not. One that the server refused, or that failed with a network, waits for the person.
func TestSidecarAppHostSetsUpOnceTheNetworkIsBack(t *testing.T) {
	failed := errors.New("no route")
	for _, state := range [][2]string{{"unenrolled", ""}, {"unenrolled", "expired"}} {
		setUp := strings.TrimSuffix(state[0]+" "+state[1], " ")
		t.Run(setUp, func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				host.SetOffline(true)
				role := host.front(state[0], state[1])
				connect.AssertEqual(t, role.called(), "forwarding front clock enroll")
				// said before the attempt has failed
				connect.AssertEqual(t, host.state(), "unavailable no_connection")
				role.enrolls[0](nil, failed)
				connect.AssertEqual(t, host.state(), "unavailable no_connection")
				connect.AssertEqual(t, host.GetSnapshot().Message, "")
				connect.AssertEqual(t, host.GetSnapshot().CanRetry, true)
				// said again, and still without one
				host.SetOffline(true)
				connect.AssertEqual(t, role.called(), "")
				host.SetOffline(false)
				connect.AssertEqual(t, role.called(), "enroll")
				connect.AssertEqual(t, host.state(), setUp)
				host.SetOffline(false)
				connect.AssertEqual(t, role.called(), "")
				role.platform.set(func() { role.said.stateId, role.said.reasonId = "online", "" })
				role.enrolls[1](&SidecarResult{Ok: true}, nil)
				connect.AssertEqual(t, host.state(), "online")
				host.SetOffline(true)
				host.SetOffline(false)
				connect.AssertEqual(t, role.called(), "")
			})
		})
	}
	// the network came back before the failure was heard
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetOffline(true)
		role := host.front("unenrolled", "")
		role.called()
		host.SetOffline(false)
		connect.AssertEqual(t, role.called(), "")
		role.enrolls[0](nil, failed)
		connect.AssertEqual(t, role.called(), "enroll")
		// and this one failed with a network
		role.enrolls[1](nil, failed)
		connect.AssertEqual(t, role.called(), "")
		connect.AssertEqual(t, host.state(), "unavailable enroll_refused")
		connect.AssertEqual(t, host.GetSnapshot().CanRetry, true)
		host.SetOffline(true)
		connect.AssertEqual(t, host.state(), "unavailable enroll_refused")
		host.SetOffline(false)
		connect.AssertEqual(t, role.called(), "")
	})
	// the server was reached
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("unenrolled", "")
		role.called()
		host.SetOffline(true)
		role.enrolls[0](&SidecarResult{Code: "too_many", Message: "too many devices"}, nil)
		connect.AssertEqual(t, host.state(), "unavailable enroll_refused")
		host.SetOffline(false)
		connect.AssertEqual(t, role.called(), "")
	})
	// nothing is set up while the person is away
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetOffline(true)
		role := host.front("unenrolled", "")
		role.enrolls[0](nil, failed)
		role.called()
		host.SetForeground(false)
		host.SetOffline(false)
		connect.AssertEqual(t, role.called(), "back")
		host.SetForeground(true)
		connect.AssertEqual(t, role.called(), "front clock enroll")
	})
}

// A set-up that the server doesn't answer says so, and is asked again by itself after 10 seconds, then 20, up to 5
// minutes. The page stays as it is meanwhile.
func TestSidecarAppHostAsksAServerThatDoesNotAnswerAgain(t *testing.T) {
	silent := &SidecarResult{Code: SidecarErrorNoAnswer, Message: "http request attempts exhausted"}
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("unenrolled", "")
		connect.AssertEqual(t, role.called(), "forwarding front clock enroll")
		wait := sidecarAppEnrollAgainMin
		for i := range 8 {
			role.enrolls[i](silent, nil)
			connect.AssertEqual(t, host.state(), "unavailable no_answer")
			connect.AssertEqual(t, host.GetSnapshot().Message, "")
			connect.AssertEqual(t, host.GetSnapshot().CanRetry, true)
			time.Sleep(wait - time.Second)
			connect.AssertEqual(t, role.called(), "")
			time.Sleep(time.Second)
			connect.AssertEqual(t, role.called(), "enroll")
			connect.AssertEqual(t, host.state(), "unavailable no_answer")
			wait = min(2*wait, sidecarAppEnrollAgainMax)
		}
		connect.AssertEqual(t, wait, sidecarAppEnrollAgainMax)
		// asked while one is under way: the page says so, and no other goes out
		host.Retry()
		connect.AssertEqual(t, role.called(), "")
		connect.AssertEqual(t, host.state(), "unenrolled")
		role.enrolls[8](silent, nil)
		connect.AssertEqual(t, host.state(), "unavailable no_answer")
		// asked between two: at once, and the waits start over
		host.Retry()
		connect.AssertEqual(t, role.called(), "enroll")
		role.enrolls[9](silent, nil)
		time.Sleep(sidecarAppEnrollAgainMin)
		connect.AssertEqual(t, role.called(), "enroll")
		role.platform.set(func() { role.said.stateId, role.said.reasonId = "online", "" })
		role.enrolls[10](&SidecarResult{Ok: true}, nil)
		connect.AssertEqual(t, host.state(), "online")
		time.Sleep(2 * sidecarAppEnrollAgainMax)
		connect.AssertEqual(t, role.called(), "")
	})
	// a certificate it doesn't trust: asked again as well, and the page doesn't say that nothing answered
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("unenrolled", "")
		role.called()
		role.enrolls[0](&SidecarResult{Code: SidecarErrorServerUntrusted, Message: "x509"}, nil)
		connect.AssertEqual(t, host.state(), "unavailable enroll_refused")
		connect.AssertEqual(t, host.GetSnapshot().CanRetry, true)
		time.Sleep(sidecarAppEnrollAgainMin)
		connect.AssertEqual(t, role.called(), "enroll")
	})
	// the first device of a Team that nobody has paid for: it gets in by itself once somebody has, wherever they paid
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		unpaid := &SidecarResult{Code: SidecarErrorTeamUnpaid, Message: "pay first"}
		role := host.front("unenrolled", "")
		role.called()
		role.enrolls[0](unpaid, nil)
		connect.AssertEqual(t, host.state(), "unavailable team_unpaid")
		time.Sleep(sidecarAppEnrollAgainMin)
		connect.AssertEqual(t, role.called(), "enroll")
		connect.AssertEqual(t, host.state(), "unavailable team_unpaid")
		role.enrolls[1](unpaid, nil)
		// a try that the lost network keeps back is made once it returns
		host.SetOffline(true)
		time.Sleep(2 * sidecarAppEnrollAgainMin)
		connect.AssertEqual(t, role.called(), "")
		host.SetOffline(false)
		connect.AssertEqual(t, role.called(), "enroll")
		role.platform.set(func() { role.said.stateId, role.said.reasonId = "online", "" })
		role.enrolls[2](&SidecarResult{Ok: true}, nil)
		connect.AssertEqual(t, host.state(), "online")
	})
	// one that failed here, or that the server refused, waits for the person
	for _, refusal := range []*SidecarResult{{Message: "the disk is full"}, {Code: "too_many"}} {
		testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
			role := host.front("unenrolled", "")
			role.called()
			role.enrolls[0](refusal, nil)
			connect.AssertEqual(t, host.state(), "unavailable enroll_refused")
			time.Sleep(2 * sidecarAppEnrollAgainMax)
			connect.AssertEqual(t, role.called(), "")
			host.SetOffline(true)
			connect.AssertEqual(t, host.state(), "unavailable enroll_refused")
			host.SetOffline(false)
			connect.AssertEqual(t, role.called(), "")
		})
	}
}

// The network goes while the page says that the server didn't answer, and comes back while it is open.
func TestSidecarAppHostSetsUpAsTheNetworkGoesAndReturns(t *testing.T) {
	silent := &SidecarResult{Code: SidecarErrorNoAnswer}
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("unenrolled", "")
		role.called()
		role.enrolls[0](silent, nil)
		connect.AssertEqual(t, host.state(), "unavailable no_answer")
		host.SetOffline(true)
		connect.AssertEqual(t, host.state(), "unavailable no_connection")
		// nothing is asked without a network
		time.Sleep(2 * sidecarAppEnrollAgainMax)
		connect.AssertEqual(t, role.called(), "")
		host.SetOffline(false)
		connect.AssertEqual(t, role.called(), "enroll")
		connect.AssertEqual(t, host.state(), "unenrolled")
		role.enrolls[1](silent, nil)
		connect.AssertEqual(t, host.state(), "unavailable no_answer")
		// the person leaves: it waits for them
		host.SetForeground(false)
		role.called()
		time.Sleep(sidecarAppEnrollAgainMin)
		connect.AssertEqual(t, role.called(), "")
		host.SetForeground(true)
		connect.AssertEqual(t, role.called(), "front clock enroll")
		// the network went and came while it was under way
		host.SetOffline(true)
		host.SetOffline(false)
		role.enrolls[2](silent, nil)
		connect.AssertEqual(t, role.called(), "enroll")
	})
	// one that closes asks nothing more
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("unenrolled", "")
		role.enrolls[0](silent, nil)
		role.called()
		host.SetDevice(nil)
		time.Sleep(2 * sidecarAppEnrollAgainMax)
		connect.AssertEqual(t, strings.Contains(role.called(), "enroll"), false)
	})
	// a set-up device that loses its network is offline, and nothing is set up again
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.platform.phone.setEnrolledUnder(testAppInstance, testAppClientId)
		role := host.front("online", "")
		role.called()
		host.SetOffline(true)
		role.says("offline", "")
		connect.AssertEqual(t, host.state(), "offline")
		host.SetOffline(false)
		role.says("online", "")
		connect.AssertEqual(t, host.state(), "online")
		connect.AssertEqual(t, strings.Contains(role.called(), "enroll"), false)
	})
}

// Support shows its form where no Sidecar can be written with, with the reason, and keeps it while the Sidecar is on its
// way back. It never stays for another person.
func TestSidecarAppHostSaysWhySupportHasNoSidecar(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		connect.AssertEqual(t, host.GetSnapshot().HelpReasonId, "")
		role := host.front("unenrolled", "")
		// it is being set up for the first time
		connect.AssertEqual(t, host.GetSnapshot().HelpReasonId, "")
		role.enrolls[0](&SidecarResult{Code: SidecarErrorNoAnswer}, nil)
		connect.AssertEqual(t, host.GetSnapshot().HelpReasonId, SidecarAppHostNoAnswer)
		host.SetOffline(true)
		connect.AssertEqual(t, host.GetSnapshot().HelpReasonId, SidecarAppHostNoConnection)
		connect.AssertEqual(t, host.GetSnapshot().Offline, true)
		host.SetOffline(false)
		connect.AssertEqual(t, host.GetSnapshot().Offline, false)
		connect.AssertEqual(t, host.state(), "unenrolled")
		connect.AssertEqual(t, host.GetSnapshot().HelpReasonId, SidecarAppHostNoConnection)
		host.SetForeground(false)
		connect.AssertEqual(t, host.GetSnapshot().HelpReasonId, SidecarAppHostNoConnection)
		host.SetForeground(true)
		role.platform.set(func() { role.said.stateId, role.said.reasonId = "online", "" })
		role.enrolls[1](&SidecarResult{Ok: true}, nil)
		connect.AssertEqual(t, host.state(), "online")
		connect.AssertEqual(t, host.GetSnapshot().HelpReasonId, "")
		// the conversation works without a network: what is written waits
		role.says("offline", "")
		connect.AssertEqual(t, host.GetSnapshot().HelpReasonId, "")
	})
	for _, c := range []struct {
		state  [2]string
		reason string
	}{
		{state: [2]string{"unenrolled", "session_ended"}, reason: "session_ended"},
		{state: [2]string{"unenrolled", "keystore_lost"}, reason: "keystore_lost"},
		{state: [2]string{"unenrolled", "expired"}},
		{state: [2]string{"revoked", ""}, reason: "revoked"},
		{state: [2]string{"dormant", ""}, reason: "unknown_state"},
	} {
		testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
			host.platform.phone.setEnrolledUnder(testAppInstance, testAppClientId)
			host.front(c.state[0], c.state[1])
			connect.AssertEqual(t, host.GetSnapshot().HelpReasonId, c.reason)
		})
	}
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetForeground(true)
		host.lastOpen().answer <- testAppOpened{err: errors.New("the disk is full")}
		connect.AssertEqual(t, host.state(), "unavailable open_failed")
		connect.AssertEqual(t, host.GetSnapshot().HelpReasonId, SidecarAppHostOpenFailed)
		host.SetDevice(newTestAppOtherMembersDevice())
		connect.AssertEqual(t, host.state(), "starting")
		connect.AssertEqual(t, host.GetSnapshot().HelpReasonId, "")
		host.SetDevice(nil)
		connect.AssertEqual(t, host.GetSnapshot().HelpReasonId, "")
	})
}

// Who can sign in again is asked once more when the phone was without a network at the first ask, and not after an answer.
func TestSidecarAppHostAsksWhoSignsInOnceTheNetworkIsBack(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetOffline(true)
		host.front("unenrolled", "session_ended")
		count, answer := host.platform.guestRead()
		connect.AssertEqual(t, count, 1)
		answer(false, errors.New("no route"))
		connect.AssertEqual(t, host.GetSnapshot().SignInActId, "")
		host.SetOffline(false)
		count, answer = host.platform.guestRead()
		connect.AssertEqual(t, count, 2)
		answer(false, nil)
		connect.AssertEqual(t, host.GetSnapshot().SignInActId, SidecarAppHostActSignInAgain)
		host.SetOffline(true)
		host.SetOffline(false)
		count, _ = host.platform.guestRead()
		connect.AssertEqual(t, count, 2)
	})
}

// Nobody started the network: the page that does is offered and no screen runs. Once a log stands this device's own
// client takes over from the account's, once.
func TestSidecarAppHostSetsUpTheNetwork(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		connect.AssertEqual(t, role.called(), "forwarding front clock")
		connect.AssertEqual(t, host.state(), "online")
		core := newTestAppCore(testAppMemberId, "online", "")
		core.parentClientId = testAppClientId
		say := func(stateId string, start string, parentClientId string) {
			core.stateId, core.start, core.parentClientId = stateId, start, parentClientId
			role.saysAll(core)
		}
		say("online", SidecarNetworkStartAbsent, testAppClientId)
		connect.AssertEqual(t, host.state(), "set_up")
		snapshot := host.GetSnapshot()
		if snapshot.Runs || snapshot.Shows || snapshot.Forgets || snapshot.CanRetry || host.app() == nil {
			t.Fatalf("a network nobody started shows %+v", *snapshot)
		}
		say("offline", SidecarNetworkStartAsked, "")
		connect.AssertEqual(t, host.state(), "set_up asked")
		connect.AssertEqual(t, role.called(), "")
		// a locked one says so first
		say("locked", SidecarNetworkStartAsked, "")
		connect.AssertEqual(t, host.GetSnapshot().StateId, "starting")
		role.called()
		say("online", SidecarNetworkStartReturn, "")
		connect.AssertEqual(t, host.state(), "online")
		connect.AssertEqual(t, role.called(), "enroll")
		say("online", SidecarNetworkStartReturn, "")
		connect.AssertEqual(t, role.called(), "")
		say("online", "", testAppClientId)
		role.enrolls[0](&SidecarResult{Ok: true, Value: "a-sidecar"}, nil)
		connect.AssertEqual(t, host.state(), "online")
		connect.AssertEqual(t, role.called(), "")
	})
}

// What was opened before the device's own client is back can't use it: the same Sidecar has another number then, once, and
// not while a page still sets the network up, whose person has words to write down.
func TestSidecarAppHostOpensAnewOnceItsOwnClientIsBack(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		first := host.GetSnapshot().SessionId
		owner := host.app()
		core := newTestAppCore(testAppMemberId, "online", "")
		say := func(stateId string, start string, parentClientId string, settingUp bool) {
			core.stateId, core.start, core.parentClientId, core.settingUp = stateId, start, parentClientId, settingUp
			role.saysAll(core)
		}
		say("online", SidecarNetworkStartAsked, "", true)
		say("online", SidecarNetworkStartReturn, "", true)
		say("offline", "", testAppClientId, true)
		if now := host.GetSnapshot().SessionId; now != first {
			t.Fatalf("the page that sets up is opened anew: %d, then %d", first, now)
		}
		say("online", "", testAppClientId, false)
		second := host.GetSnapshot().SessionId
		if second == first || host.GetSidecar(first) != nil || host.GetSidecar(second) != owner || role.isClosed() {
			t.Fatalf("its own client is back, and the pages stay on the one before: %d, then %d", first, second)
		}
		say("offline", "", testAppClientId, false)
		say("online", "", testAppClientId, false)
		connect.AssertEqual(t, host.GetSnapshot().SessionId, second)
	})
}

// A network that runs and this device isn't in: the page that waits is offered, and no screen acts until it is let in.
func TestSidecarAppHostWaitsToBeLetIn(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		core := newTestAppCore(testAppMemberId, "offline", "")
		core.parentClientId, core.waiting = testAppClientId, true
		role.saysAll(core)
		connect.AssertEqual(t, host.state(), "waiting")
		snapshot := host.GetSnapshot()
		if snapshot.Runs || snapshot.Shows || snapshot.Forgets || snapshot.CanRetry || host.app() == nil {
			t.Fatalf("a device that waits shows %+v", *snapshot)
		}
		core.waitingBy = SidecarWaitingByAdmin
		role.saysAll(core)
		connect.AssertEqual(t, host.state(), "waiting admin")
		// its code let it in, and another device removed it before it was used
		core.stateId, core.waitingBy = "revoked", SidecarWaitingRemoved
		role.saysAll(core)
		connect.AssertEqual(t, host.state(), "waiting removed")
		_, answer := host.platform.guestRead()
		answer(false, nil)
		connect.AssertEqual(t, host.GetSnapshot().SignInActId, SidecarAppHostActSignInAgain)
		core.waiting, core.waitingBy = false, ""
		role.saysAll(core)
		connect.AssertEqual(t, host.state(), "revoked")
		connect.AssertEqual(t, host.GetSnapshot().SignInActId, "")
		core.stateId, core.waiting = "offline", true
		// nobody started the network after all
		core.start = SidecarNetworkStartAbsent
		role.saysAll(core)
		connect.AssertEqual(t, host.state(), "set_up")
		core.start, core.waiting, core.stateId = "", false, "online"
		role.saysAll(core)
		connect.AssertEqual(t, host.state(), "online")
	})
}

// A device that never read its network's log can't say where it stands: it is starting, for a while.
func TestSidecarAppHostThatNeverReadItsLog(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		core := newTestAppCore(testAppMemberId, "online", "")
		core.parentClientId, core.logUnread = testAppClientId, true
		host.SetForeground(true)
		role := host.openedWith(core)
		role.called()
		connect.AssertEqual(t, host.state(), "starting")
		time.Sleep(sidecarAppLogWait - time.Second)
		connect.AssertEqual(t, host.state(), "starting")
		// more of the same starts no wait over
		role.saysAll(core)
		time.Sleep(time.Second)
		connect.AssertEqual(t, host.state(), "unavailable no_answer")
		connect.AssertEqual(t, host.GetSnapshot().CanRetry, true)
		connect.AssertEqual(t, role.called(), "")

		host.Retry()
		connect.AssertEqual(t, host.state(), "starting")
		connect.AssertEqual(t, role.called(), "log")
		host.SetOffline(true)
		time.Sleep(sidecarAppLogWaitOffline)
		connect.AssertEqual(t, host.state(), "unavailable no_connection")
		host.SetOffline(false)
		connect.AssertEqual(t, host.state(), "starting")

		// it was read: what it says stands, whatever the wait came to
		core.logUnread, core.waiting = false, true
		role.saysAll(core)
		connect.AssertEqual(t, host.state(), "waiting")
		core.waiting = false
		role.saysAll(core)
		time.Sleep(sidecarAppLogWait)
		connect.AssertEqual(t, host.state(), "online")

		// the person comes back to another wait
		core.logUnread = true
		role.saysAll(core)
		connect.AssertEqual(t, host.state(), "starting")
		time.Sleep(sidecarAppLogWait)
		connect.AssertEqual(t, host.state(), "unavailable no_answer")
		host.SetForeground(false)
		host.SetForeground(true)
		connect.AssertEqual(t, host.state(), "starting")
	})
}

// A return that was refused leaves the device as it runs, and is asked again as the person comes back.
func TestSidecarAppHostAsksAgainForItsOwnClient(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		core := newTestAppCore(testAppMemberId, "online", "")
		core.start = SidecarNetworkStartReturn
		host.SetForeground(true)
		role := host.openedWith(core)
		connect.AssertEqual(t, role.called(), "forwarding front clock enroll")
		role.enrolls[0](nil, errors.New("no answer"))
		connect.AssertEqual(t, host.state(), "online")
		connect.AssertEqual(t, role.called(), "")
		host.SetForeground(false)
		host.SetForeground(true)
		connect.AssertEqual(t, role.called(), "back front clock enroll")
	})
}

// A start that was cut goes on with the client it has, whoever of its sign-ins the person came back with.
func TestSidecarAppHostACutStartKeepsItsClient(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.platform.phone.setEnrolledUnder(testAppOtherInstance, testAppOtherClientId)
		host.SetDevice(&testAppDevice{networkId: testAppOtherNetworkId, memberId: testAppMemberId, clientId: testAppClientId})
		core := newTestAppCore(testAppMemberId, "online", "")
		core.start = SidecarNetworkStartAsked
		host.SetForeground(true)
		role := host.openedWith(core)
		connect.AssertEqual(t, role.called(), "forwarding front clock")
		connect.AssertEqual(t, host.state(), "set_up asked")
	})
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
		role.moves("online", "")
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
		host.LowMemory()
		role := host.front("online", "")
		role.called()
		host.LowMemory()
		// in front only the models that nothing uses go
		connect.AssertEqual(t, role.called(), "free")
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
				// a search's alone opens running
				connect.AssertEqual(t, role.called(), map[string]string{
					SidecarAppWindowFill: "fill:25s", SidecarAppWindowWake: "wake:25s", SidecarAppWindowSearch: "",
				}[kindId])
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

// A mail that is being sent as the person leaves goes on for as long as the OS gives, past the pause too. Nothing opens
// for one that isn't running.
func TestSidecarAppHostASendGoesOnInTheBackground(t *testing.T) {
	keep := time.Duration(DefaultSidecarAppHostSettings().PauseKeepMillis) * time.Millisecond
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetWindow(SidecarAppWindowSend, 25000)
		connect.AssertEqual(t, host.openCount(), 0)
		host.SetWindow(SidecarAppWindowSend, 0)

		role := host.front("online", "")
		connect.AssertEqual(t, host.GetSnapshot().SendingMail, false)
		core := newTestAppCore(role.memberId, "online", "")
		core.sendingMail = true
		role.saysAll(core)
		connect.AssertEqual(t, host.GetSnapshot().SendingMail, true)
		role.called()

		host.SetForeground(false)
		host.SetWindow(SidecarAppWindowSend, 25000)
		connect.AssertEqual(t, role.called(), "back send:25s")
		connect.AssertEqual(t, host.GetSnapshot().SendingMail, true)
		testAppAfter(keep + time.Second)
		connect.AssertEqual(t, role.isClosed(), false)

		core.sendingMail = false
		role.saysAll(core)
		connect.AssertEqual(t, host.GetSnapshot().SendingMail, false)
		host.SetWindow(SidecarAppWindowSend, 0)
		connect.AssertEqual(t, role.called(), "end-send close")
		connect.AssertEqual(t, host.openCount(), 1)
	})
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
		connectHost, cloudKeyHost, localEngine := &testAppConnectHost{}, &testAppCloudKeyHost{}, &testLocalInferenceHost{name: "app"}
		host.SetLocale("de-AT")
		host.SetConnectHost(connectHost)
		host.SetCloudKeyHost(cloudKeyHost)
		host.SetLocalInferenceHost(localEngine)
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
		if services := served(first); services != (sidecarAppServices{connectHost: connectHost, cloudKeyHost: cloudKeyHost, localEngine: localEngine, locale: "de-AT"}) {
			t.Fatalf("the app's has %v", services)
		}
		host.SetLocale("fr")
		host.SetConnectHost(nil)
		if services := served(first); services != (sidecarAppServices{cloudKeyHost: cloudKeyHost, localEngine: localEngine, locale: "fr"}) {
			t.Fatalf("after a change it has %v", services)
		}
		host.SetGoAppsHidden(true)
		if services := served(first); services != (sidecarAppServices{cloudKeyHost: cloudKeyHost, goAppsHidden: true, localEngine: localEngine, locale: "fr"}) {
			t.Fatalf("without Go apps it has %v", services)
		}
		host.SetGoAppsHidden(false)
		engines := &testHiddenGoAppEngines{}
		host.SetGoAppEngineHostWithDownload(engines)
		if services := served(first); services != (sidecarAppServices{cloudKeyHost: cloudKeyHost, goAppEngines: engines, goAppsDownload: true, localEngine: localEngine, locale: "fr"}) {
			t.Fatalf("with the compiler as a download it has %v", services)
		}
		// asked while a test's Sidecar without a core is open, as an engine asks
		if path := host.GoToolchainPackPath(); path != "" {
			t.Fatalf("the compiler lies at %q", path)
		}
		host.SetGoAppEngineHost(engines)
		if services := served(first); services.goAppsDownload || services.goAppEngines != engines {
			t.Fatalf("with the compiler inside it has %v", services)
		}
	})
}

// Notes the engine its role has as the shell shows its Sidecar.
type testAppEngineShell struct {
	testAppShell
	role   *testAppRole
	engine SidecarLocalInferenceHost
}

func (self *testAppEngineShell) AttachSidecar(owner *Sidecar) {
	if owner != nil {
		self.role.platform.set(func() { self.engine = self.role.served.localEngine })
	}
	self.testAppShell.AttachSidecar(owner)
}

// The app's engine for local models is there before a screen has the Sidecar, so no run starts without it.
func TestSidecarAppHostGivesTheEngineBeforeAScreen(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		localEngine := &testLocalInferenceHost{name: "app"}
		host.SetLocalInferenceHost(localEngine)
		shell := &testAppEngineShell{testAppShell: testAppShell{open: true}}
		host.setShell(shell)
		host.SetForeground(true)
		open := host.lastOpen()
		memberId := open.account.memberId.String()
		shell.role = &testAppRole{platform: host.platform, memberId: memberId, owner: &Sidecar{}, said: newTestAppCore(memberId, "online", "")}
		open.answer <- testAppOpened{role: shell.role}
		if shell.shows() != shell.role.owner {
			t.Fatal("the shell never showed the Sidecar")
		}
		host.platform.settledSet(func() {
			if shell.engine != localEngine {
				t.Errorf("the screen came with the engine %v", shell.engine)
			}
		})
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
	phone := newSidecarAppPhone(&SidecarAppHostSettings{StateRoot: world.stateDir, HostClass: SidecarHostClassAndroid}, world.keyStore, nil)
	phone.setEnrolledUnder(testAppInstance, testAppClientId)
	platform := &testAppLocalPlatform{testAppPlatform: &testAppPlatform{phone: phone}}
	platform.openLocal = func(instance string, kindId string) (sidecarAppRole, error) {
		settings := phone.sidecarSettings(instance, kindId)
		// the core's part alone, with no component's listener
		settings.Components = NewStringList()
		owner, err := newTestSidecarLocal(context.Background(), world.space, world.keyStore, nil, settings, &sidecarLocalOptions{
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
		SidecarAppWindowWake:   {components: []string{"evs", "mail", "sockets", "tls"}, paused: true},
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

// The row to a removed phone's storage stands while the storage does, and shows nobody anything after the sign-out.
func TestSidecarAppHostTellsOfASignedOutStorage(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		connect.AssertEqual(t, host.GetSnapshot().SignedOutStorage, false)
		removed := newTestAppCore(testAppMemberId, "revoked", "signed")
		removed.signedOutStorage = true
		role.saysAll(removed)
		snapshot := host.GetSnapshot()
		connect.AssertEqual(t, snapshot.StateId, SidecarAppHostRevoked)
		connect.AssertEqual(t, snapshot.SignedOutStorage && snapshot.SessionId != 0, true)
		connect.AssertEqual(t, host.GetSidecar(snapshot.SessionId) == role.owner, true)
		host.SetDevice(nil)
		connect.AssertEqual(t, host.GetSnapshot().SignedOutStorage, false)
	})
}
