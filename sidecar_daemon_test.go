//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !windows

// SidecarDaemon over the fake daemon's real socket (sidecar_remote_test.go) and a stand-in for the installed ur: every
// reason and its action, the hold through a daemon's end and return, starts, and the actions. The real daemon is
// sidecar's cli/app_daemon_e2e_test.go.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The desktop's host with this test's release and ur.
type testingSidecarDaemonHost struct {
	sidecarDaemonDesktop
	sandboxed bool

	stateLock sync.Mutex
	urPath    string
	stamp     string
	commands  []string
	run       func(command string) (*sidecarDaemonUrAnswer, error)
}

func (self *testingSidecarDaemonHost) version() string { return testRemoteDaemonVersion }

func (self *testingSidecarDaemonHost) canStart() bool { return !self.sandboxed }

func (self *testingSidecarDaemonHost) findUr(urPath string) (string, string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.urPath, self.stamp
}

func (self *testingSidecarDaemonHost) runUr(ctx context.Context, path string, args []string) (*sidecarDaemonUrAnswer, error) {
	command := args[2]
	run := func() func(command string) (*sidecarDaemonUrAnswer, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.commands = append(self.commands, strings.Join(args, " "))
		return self.run
	}()
	if run == nil {
		return nil, errors.New("no ur")
	}
	return run(command)
}

func (self *testingSidecarDaemonHost) ran() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.commands)
}

func (self *testingSidecarDaemonHost) install(run func(command string) (*sidecarDaemonUrAnswer, error)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.urPath, self.stamp, self.run = "/test/ur", self.stamp+"+", run
}

// More looks than an app makes in two minutes: LookMinInterval doubles to LookMaxInterval, which is eight.
const testingSidecarDaemonLookCount = 10

type testingSidecarDaemonListener chan struct{}

func (self testingSidecarDaemonListener) OnSidecarDaemonChanged() {
	select {
	case self <- struct{}{}:
	default:
	}
}

// One hold over a daemon of the api's network that is not listening yet.
type testingSidecarDaemon struct {
	t       *testing.T
	api     *Api
	daemon  *testRemoteDaemon
	host    *testingSidecarDaemonHost
	hold    *SidecarDaemon
	changes testingSidecarDaemonListener
}

func newTestingSidecarDaemon(t *testing.T, api *Api, settings *SidecarDaemonSettings) *testingSidecarDaemon {
	t.Helper()
	daemon := newTestRemoteDaemon(t, testRemoteSocketPath(t))
	if networkId, ok := credentialNetworkId(api.GetByJwt()); ok {
		daemon.networkId = sidecar.Id(networkId)
	}
	tuning := defaultSidecarDaemonTuning()
	tuning.LookMinInterval, tuning.LookMaxInterval = 5*time.Millisecond, 20*time.Millisecond
	host := &testingSidecarDaemonHost{}
	hold := newSidecarDaemon(api, nil, nil, settings, tuning, host, sidecarDaemonSocketDial(daemon.socketPath, testRemoteDaemonVersion))
	self := &testingSidecarDaemon{t: t, api: api, daemon: daemon, host: host, hold: hold, changes: make(testingSidecarDaemonListener, 1)}
	hold.AddListener(self.changes)
	return self
}

// Ends the hold and its loop, before the daemon's own cleanup, which would have the hold start it again.
func (self *testingSidecarDaemon) close() {
	self.hold.Close()
	select {
	case <-self.hold.done:
	case <-time.After(testSidecarTimeout):
		self.t.Error("the hold's loop did not end")
	}
}

// Waits for what no listener tells.
func (self *testingSidecarDaemon) eventually(what string, is func() bool) {
	self.t.Helper()
	for end := time.Now().Add(testSidecarTimeout); !is(); time.Sleep(time.Millisecond) {
		if end.Before(time.Now()) {
			self.t.Fatalf("%s: %+v", what, self.hold.GetSnapshot())
		}
	}
}

// The first snapshot that is as asked, off the listener.
func (self *testingSidecarDaemon) until(what string, is func(snapshot *SidecarDaemonSnapshot) bool) *SidecarDaemonSnapshot {
	self.t.Helper()
	deadline := time.After(testSidecarTimeout)
	version := int64(0)
	for {
		snapshot := self.hold.GetSnapshot()
		if snapshot.Version < version {
			self.t.Fatalf("version went back from %d: %+v", version, snapshot)
		}
		version = snapshot.Version
		if is(snapshot) {
			return snapshot
		}
		select {
		case <-self.changes:
		case <-deadline:
			self.t.Fatalf("%s: %+v", what, snapshot)
		}
	}
}

func (self *testingSidecarDaemon) untilReason(reason string, action string) *SidecarDaemonSnapshot {
	self.t.Helper()
	snapshot := self.until(reason, func(snapshot *SidecarDaemonSnapshot) bool {
		return snapshot.State == SidecarDaemonStateUnavailable && snapshot.Reason == reason
	})
	if snapshot.Action != action || self.hold.GetSidecar() != nil {
		self.t.Fatalf("%s's action is %q, want %q; sidecar %v", reason, snapshot.Action, action, self.hold.GetSidecar())
	}
	return snapshot
}

func (self *testingSidecarDaemon) untilState(state string) *SidecarDaemonSnapshot {
	self.t.Helper()
	return self.until(state, func(snapshot *SidecarDaemonSnapshot) bool { return snapshot.State == state })
}

// The looks go on, more of them than an app makes in two minutes, and nothing that is shown changes, not for a moment
// either: each change moves Version.
func (self *testingSidecarDaemon) staysAsShown(shown *SidecarDaemonSnapshot, dials *atomic.Int64) {
	self.t.Helper()
	looked := dials.Load()
	self.eventually("the looks go on", func() bool { return looked+testingSidecarDaemonLookCount <= dials.Load() })
	if now := self.hold.GetSnapshot(); now.Version != shown.Version {
		self.t.Fatalf("%+v became %+v", shown, now)
	}
}

func (self *testRemoteDaemon) setExtra(name string, value any) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.statusExtra = map[string]any{name: value}
}

func testingSidecarDaemonApi(t *testing.T) *Api {
	return newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
}

// Every reason a daemon that answers can give, by what its status and enrollment say.
func TestSidecarDaemonAnsweredReasons(t *testing.T) {
	otherNetwork := sidecar.NewId()
	for _, c := range []struct {
		name   string
		set    func(daemon *testRemoteDaemon)
		reason string
		action string
	}{
		{"not hosted", func(daemon *testRemoteDaemon) { daemon.networkId = otherNetwork; daemon.set("online", "", 1) }, SidecarDaemonReasonNotPaired, SidecarDaemonActionPair},
		{"signed in again", func(daemon *testRemoteDaemon) { daemon.set("unenrolled", "expired", 1) }, SidecarDaemonReasonNotPaired, SidecarDaemonActionPair},
		{"keys lost", func(daemon *testRemoteDaemon) { daemon.set("unenrolled", "keystore_lost", 1) }, SidecarDaemonReasonKeystoreLost, ""},
		{"keys lost, beside a network that is back", func(daemon *testRemoteDaemon) {
			daemon.set("online", "", 1)
			daemon.setExtra("networks", []map[string]any{
				{"network_id": otherNetwork, "state": "online", "generation": 1},
				{"network_id": daemon.networkId, "state": "unenrolled", "reason": "keystore_lost", "generation": 1},
			})
		}, SidecarDaemonReasonKeystoreLost, ""},
		{"locked", func(daemon *testRemoteDaemon) { daemon.set("locked", "", 1) }, SidecarDaemonReasonLocked, SidecarDaemonActionUnlock},
		{"locked, not hosted", func(daemon *testRemoteDaemon) { daemon.networkId = otherNetwork; daemon.set("locked", "", 0) }, SidecarDaemonReasonLocked, SidecarDaemonActionUnlock},
		{"revoked", func(daemon *testRemoteDaemon) { daemon.set("revoked", "signed", 1) }, SidecarDaemonReasonRevoked, ""},
		{"revoked without proof", func(daemon *testRemoteDaemon) { daemon.set("revoked", "", 1) }, SidecarDaemonReasonNotPaired, SidecarDaemonActionPair},
		{"no sidecar", func(daemon *testRemoteDaemon) { daemon.setExtra("no_sidecar", "the key store failed") }, SidecarDaemonReasonNoSidecar, SidecarDaemonActionRetry},
		{"status refused", func(daemon *testRemoteDaemon) {
			daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcTimeout, Message: "too slow"}, true
			}
		}, SidecarDaemonReasonFailed, SidecarDaemonActionRetry},
	} {
		t.Run(c.name, func(t *testing.T) {
			test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)
			defer test.close()
			c.set(test.daemon)
			test.daemon.start()
			test.hold.start()
			test.untilReason(c.reason, c.action)
			if ran := test.host.ran(); len(ran) != 0 {
				t.Fatalf("ur ran beside a daemon that answers: %v", ran)
			}
		})
	}
}

// How many of the requests for method the daemon has seen are the person's own, and how many are quiet.
func (self *testRemoteDaemon) loudAndQuiet(method string) (int, int) {
	loud, quiet := 0, 0
	for _, request := range self.seen() {
		switch {
		case request.Method != method:
		case request.UrQuiet:
			quiet++
		default:
			loud++
		}
	}
	return loud, quiet
}

// Opening the app and pressing Retry use the daemon's keychain, as another person's sign-in does. A look that time alone
// brings, or a renewed token, is nobody's: it would keep the keychain from ever closing again.
func TestSidecarDaemonLooksQuietly(t *testing.T) {
	test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)
	defer test.close()
	test.daemon.set("revoked", "signed", 1)
	test.daemon.start()
	test.hold.start()
	test.untilReason(SidecarDaemonReasonRevoked, "")
	looks := func(loud int) {
		t.Helper()
		_, before := test.daemon.loudAndQuiet(sidecarControlMethodStatus)
		test.eventually("three more quiet looks", func() bool {
			_, quiet := test.daemon.loudAndQuiet(sidecarControlMethodStatus)
			return before+3 <= quiet
		})
		for _, method := range []string{sidecarControlMethodStatus, sidecarControlMethodEnrollment} {
			if count, _ := test.daemon.loudAndQuiet(method); count != loud {
				t.Fatalf("%d requests for %s use the keychain, not %d", count, method, loud)
			}
		}
	}
	looks(1)
	networkId, _ := credentialNetworkId(test.api.GetByJwt())
	userId, err := ParseId(credentialTestUserId)
	if err != nil {
		t.Fatal(err)
	}
	test.api.SetByJwt(testingSidecarPersonToken(t, networkId, NewId(), testingSidecarMember{userId: userId}))
	looks(1)
	test.hold.Retry()
	test.eventually("a look of the person's", func() bool {
		loud, _ := test.daemon.loudAndQuiet(sidecarControlMethodEnrollment)
		return 1 < loud
	})
	looks(2)
}

// An app that opens beside a daemon whose keychain the idle time closed never says locked: its first look opens it. Once
// attached, the next idle lock leaves the Sidecar and its state, and no look of the hold's opens it again.
func TestSidecarDaemonOpensAnIdleLockedKeychain(t *testing.T) {
	test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)
	defer test.close()
	daemon := test.daemon
	daemon.set("offline", "", 1)
	idleLocked := true
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if !request.UrQuiet && request.Method != sidecarControlMethodEvents {
			idleLocked = false
		}
		if !idleLocked || request.Method != sidecarControlMethodStatus {
			return testingEmptyEvents(request)
		}
		return map[string]any{"state": "locked", "idle_locked": true, "generation": 1, "networks": []map[string]any{{
			"network_id": daemon.networkId, "sidecar_id": daemon.sidecarId, "state": "locked", "idle_locked": true, "generation": 1,
		}}}, nil, true
	}
	seen := &testingSidecarDaemonReasons{hold: test.hold}
	test.hold.AddListener(seen)
	daemon.start()
	test.hold.start()
	ready := test.untilState(SidecarDaemonStateReady)

	func() {
		daemon.stateLock.Lock()
		defer daemon.stateLock.Unlock()
		idleLocked = true
	}()
	owner := test.hold.GetSidecar()
	loud, quiet := daemon.loudAndQuiet(sidecarControlMethodStatus)
	test.hold.lookNow()
	test.eventually("a look at the closed keychain", func() bool {
		_, count := daemon.loudAndQuiet(sidecarControlMethodStatus)
		return quiet < count
	})
	if count, _ := daemon.loudAndQuiet(sidecarControlMethodStatus); count != loud {
		t.Fatalf("a look of the hold's own opened the keychain: %d, was %d", count, loud)
	}
	if snapshot := test.hold.GetSnapshot(); snapshot.State != SidecarDaemonStateReady || snapshot.Generation != ready.Generation || test.hold.GetSidecar() != owner {
		t.Fatalf("after an idle lock: %+v, was %+v", snapshot, ready)
	}
	for _, reason := range seen.list() {
		if strings.Contains(reason, SidecarDaemonReasonLocked) {
			t.Fatalf("the app was shown an idle lock: %v", seen.list())
		}
	}
}

// Who is signed in is asked before anything is dialed.
func TestSidecarDaemonSignedOut(t *testing.T) {
	for _, c := range []struct {
		name   string
		jwt    string
		reason string
		action string
	}{
		{"signed out", "", SidecarDaemonReasonSignedOut, SidecarDaemonActionSignIn},
		{"no client yet", credentialTestNetworkJwt(t, credentialTestNetworkId), SidecarDaemonReasonNoDevice, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			api := testingSidecarDaemonApi(t)
			api.SetByJwt(c.jwt)
			test := newTestingSidecarDaemon(t, api, nil)
			defer test.close()
			test.daemon.start()
			test.hold.start()
			test.untilReason(c.reason, c.action)
			if len(test.daemon.seen()) != 0 {
				t.Fatal("the daemon was asked with nobody signed in")
			}
		})
	}
}

// The hold attaches the network's sidecar, keeps the same one while the daemon ends and returns, and starts the daemon.
func TestSidecarDaemonHoldsThroughARestart(t *testing.T) {
	test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)
	defer test.close()
	daemon := test.daemon
	daemon.set("online", "", 1)
	daemon.answer = testingEmptyEvents
	starts := make(chan struct{}, 16)
	// the hold sees the sessions end before stop is through with the socket
	var daemonLock sync.Mutex
	test.host.install(func(command string) (*sidecarDaemonUrAnswer, error) {
		starts <- struct{}{}
		daemonLock.Lock()
		defer daemonLock.Unlock()
		daemon.start()
		return &sidecarDaemonUrAnswer{Result: sidecarDaemonUrResultRunning, UrVersion: testRemoteDaemonVersion}, nil
	})
	test.hold.start()
	snapshot := test.untilState(SidecarDaemonStateReady)
	<-starts
	owner := test.hold.GetSidecar()
	if owner == nil || snapshot.Generation != 1 || snapshot.Reason != "" || snapshot.Action != "" || snapshot.AppVersion != testRemoteDaemonVersion {
		t.Fatalf("attached: %+v %v", snapshot, owner)
	}
	backend := owner.remote.(*sidecarRemoteBackend)
	test.eventually("the events session", backend.eventsCarry)

	func() {
		daemonLock.Lock()
		defer daemonLock.Unlock()
		daemon.stop()
	}()
	<-starts
	test.eventually("the daemon back", func() bool {
		return test.hold.GetSnapshot().State == SidecarDaemonStateReady && backend.eventsCarry()
	})
	if test.hold.GetSidecar() != owner || test.hold.GetSnapshot().Generation != 1 {
		t.Fatal("a daemon's restart gave another Sidecar")
	}
	for _, ran := range test.host.ran() {
		if ran != "--instance=default app-daemon start --app-version="+testRemoteDaemonVersion {
			t.Fatalf("ur ran %q", ran)
		}
	}

	// logged out from a terminal: the hold ends, and the Sidecar closes with it
	daemon.set("unenrolled", "", 0)
	test.hold.Retry()
	test.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)
	select {
	case <-owner.ctx.Done():
	case <-time.After(testSidecarTimeout):
		t.Fatal("the ended Sidecar stayed open")
	}

	// and paired again, another Sidecar
	daemon.set("online", "", 1)
	test.hold.Retry()
	snapshot = test.untilState(SidecarDaemonStateReady)
	if test.hold.GetSidecar() == owner || snapshot.Generation != 2 {
		t.Fatalf("paired again: %+v", snapshot)
	}
	test.hold.Close()
	if test.hold.GetSidecar() != nil {
		t.Fatal("a closed hold answers its Sidecar")
	}
}

// Support's form names what keeps this person from their sidecar: also while it starts again, not once it is there, and
// never another person's.
func TestSidecarDaemonHelpReason(t *testing.T) {
	api := testingSidecarDaemonApi(t)
	jwt := api.GetByJwt()
	hold := newSidecarDaemon(api, nil, nil, nil, defaultSidecarDaemonTuning(), &testingSidecarDaemonHost{}, nil)
	defer hold.Close()
	requires := func(when string, state string, reasonId string) {
		t.Helper()
		if snapshot := hold.GetSnapshot(); snapshot.State != state || snapshot.HelpReasonId != reasonId {
			t.Fatalf("%s: %s with %q", when, snapshot.State, snapshot.HelpReasonId)
		}
	}
	requires("at first", SidecarDaemonStateStarting, "")
	hold.apply(&sidecarDaemonLook{pending: true})
	requires("while it starts", SidecarDaemonStateStarting, "")
	hold.apply(&sidecarDaemonLook{reason: SidecarDaemonReasonNotInstalled, action: SidecarDaemonActionInstall})
	requires("no ur", SidecarDaemonStateUnavailable, SidecarDaemonReasonNotInstalled)
	hold.apply(&sidecarDaemonLook{pending: true})
	requires("it starts again", SidecarDaemonStateStarting, SidecarDaemonReasonNotInstalled)
	hold.apply(&sidecarDaemonLook{reason: SidecarDaemonReasonLocked, action: SidecarDaemonActionUnlock})
	requires("locked", SidecarDaemonStateUnavailable, SidecarDaemonReasonLocked)

	// another person's start says nothing of it, nor does nobody's
	api.SetByJwt(testingNetworkMenuClientToken(t, NewId()))
	hold.apply(&sidecarDaemonLook{pending: true})
	requires("another person", SidecarDaemonStateStarting, "")
	hold.apply(&sidecarDaemonLook{reason: SidecarDaemonReasonRefused})
	requires("theirs", SidecarDaemonStateUnavailable, SidecarDaemonReasonRefused)
	api.SetByJwt("")
	hold.apply(&sidecarDaemonLook{reason: SidecarDaemonReasonSignedOut, action: SidecarDaemonActionSignIn})
	requires("signed out", SidecarDaemonStateUnavailable, "")

	// with a sidecar there is none, and the next loss starts from none
	api.SetByJwt(jwt)
	identity, _ := hold.identity()
	hold.apply(&sidecarDaemonLook{reason: SidecarDaemonReasonNoDaemon})
	owner, backend, err := hold.open(identity)
	if err != nil {
		t.Fatal(err)
	}
	hold.apply(&sidecarDaemonLook{readableSignIns: NewSidecarDaemonReadableSignInList(),
		attached: &sidecarDaemonAttached{owner: owner, backend: backend, identity: identity}})
	if snapshot := hold.GetSnapshot(); snapshot.HelpReasonId != "" || snapshot.Generation != 1 {
		t.Fatalf("with a sidecar: %+v", snapshot)
	}
}

// events answers a cursor and then nothing, as a quiet daemon does, without holding the fake's lock.
func testingEmptyEvents(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
	return map[string]any{"cursor": "1", "events": []any{}}, nil, request.Method == sidecarControlMethodEvents
}

// No ur: not_installed. A sandboxed app, or one that may not start: no_daemon. Nothing runs in any of them.
func TestSidecarDaemonNoneAnswers(t *testing.T) {
	for _, c := range []struct {
		name      string
		installed bool
		sandboxed bool
		noStart   bool
		reason    string
		action    string
	}{
		{"not installed", false, false, false, SidecarDaemonReasonNotInstalled, SidecarDaemonActionInstall},
		{"sandboxed", false, true, false, SidecarDaemonReasonNoDaemon, SidecarDaemonActionRetry},
		{"look only", true, false, true, SidecarDaemonReasonNoDaemon, SidecarDaemonActionRetry},
	} {
		t.Run(c.name, func(t *testing.T) {
			test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), &SidecarDaemonSettings{NoStart: c.noStart})
			defer test.close()
			test.host.sandboxed = c.sandboxed
			if c.installed {
				test.host.install(nil)
			}
			test.hold.start()
			test.untilReason(c.reason, c.action)
			if ran := test.host.ran(); len(ran) != 0 {
				t.Fatalf("ur ran: %v", ran)
			}
		})
	}
}

// A sandboxed app has the system open its ur: a failure where that could not be asked, and a hold once a daemon answers.
// Nothing runs in the app's own sandbox.
func TestSidecarDaemonStartsThroughTheApp(t *testing.T) {
	test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)
	defer test.close()
	test.host.sandboxed = true
	test.host.install(nil)
	daemon := test.daemon
	daemon.set("online", "", 1)
	daemon.answer = testingEmptyEvents
	test.hold.SetStarter(testingSidecarDaemonStarter(func() bool { return false }))
	test.hold.start()
	test.untilReason(SidecarDaemonReasonStartFailed, SidecarDaemonActionRetry)

	test.hold.SetStarter(testingSidecarDaemonStarter(func() bool {
		daemon.start()
		return true
	}))
	test.hold.Retry()
	test.untilState(SidecarDaemonStateReady)
	if ran := test.host.ran(); len(ran) != 0 {
		t.Fatalf("a sandboxed app ran ur itself: %v", ran)
	}
}

type testingSidecarDaemonStarter func() bool

func (self testingSidecarDaemonStarter) StartUr() bool {
	return self()
}

// A daemon that does not stay up is started StartMaxCount times and then only at Retry.
func TestSidecarDaemonStartsAreBounded(t *testing.T) {
	test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)
	defer test.close()
	test.host.install(func(command string) (*sidecarDaemonUrAnswer, error) {
		return &sidecarDaemonUrAnswer{Result: sidecarDaemonUrResultRunning, UrVersion: testRemoteDaemonVersion}, nil
	})
	test.hold.start()
	test.untilReason(SidecarDaemonReasonStartFailed, SidecarDaemonActionRetry)
	count := test.hold.tuning.StartMaxCount
	time.Sleep(10 * test.hold.tuning.LookMaxInterval)
	if ran := test.host.ran(); len(ran) != count {
		t.Fatalf("%d starts, want %d", len(ran), count)
	}
	test.daemon.set("online", "", 1)
	test.host.install(func(command string) (*sidecarDaemonUrAnswer, error) {
		test.daemon.start()
		return &sidecarDaemonUrAnswer{Result: sidecarDaemonUrResultRunning, UrVersion: testRemoteDaemonVersion}, nil
	})
	test.hold.Retry()
	test.untilState(SidecarDaemonStateReady)
	if ran := test.host.ran(); len(ran) != count+1 {
		t.Fatalf("%d starts after Retry, want %d", len(ran), count+1)
	}
}

// Another release is named and never attached, started over or stopped; a restart is offered only where this app's ur
// says it brings up the app's release.
func TestSidecarDaemonOtherVersion(t *testing.T) {
	for _, c := range []struct {
		name    string
		daemon  string
		answer  *sidecarDaemonUrAnswer
		action  string
		release string
	}{
		{"older daemon", "2026.12.1+5", nil, SidecarDaemonActionUpdateUr, "2026.12.1+5"},
		{"newer daemon", "2027.1.2+5", nil, SidecarDaemonActionUpdateApp, "2027.1.2+5"},
		{"the package is updated", "2026.12.1+5", &sidecarDaemonUrAnswer{Result: "other_version", UrVersion: "2026.12.20+7", Restart: true}, SidecarDaemonActionRestart, "2026.12.1+5"},
		{"the package is not", "2026.12.1+5", &sidecarDaemonUrAnswer{Result: "other_version", UrVersion: "2026.12.1+5", Restart: true}, SidecarDaemonActionUpdateUr, "2026.12.1+5"},
	} {
		t.Run(c.name, func(t *testing.T) {
			test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)
			defer test.close()
			host := &testingReleaseHost{testingSidecarDaemonHost: test.host, release: "2026.12.20+7"}
			test.hold.host = host
			dials := atomic.Int64{}
			test.hold.dial = func(ctx context.Context) (sidecarControlChannel, error) {
				dials.Add(1)
				return nil, &sidecar.DaemonHelloRefusal{Code: sidecar.DaemonHelloErrorVersionSkew, Version: c.daemon}
			}
			restarts := make(chan struct{}, 1)
			if c.answer != nil {
				test.host.install(func(command string) (*sidecarDaemonUrAnswer, error) {
					if command == "restart" {
						restarts <- struct{}{}
						return &sidecarDaemonUrAnswer{Result: sidecarDaemonUrResultRunning}, nil
					}
					return c.answer, nil
				})
			}
			test.hold.start()
			snapshot := test.untilReason(SidecarDaemonReasonOtherVersion, c.action)
			if snapshot.DaemonVersion != c.release {
				t.Fatalf("the daemon's release: %+v", snapshot)
			}
			test.staysAsShown(snapshot, &dials)
			test.hold.Restart()
			if c.action == SidecarDaemonActionRestart {
				<-restarts
			}
			test.until("the restart's end", func(snapshot *SidecarDaemonSnapshot) bool { return snapshot.Busy == "" })
			for _, ran := range test.host.ran() {
				if strings.Contains(ran, " start ") {
					t.Fatalf("a daemon was started beside another release's: %q", ran)
				}
			}
		})
	}
}

type testingReleaseHost struct {
	*testingSidecarDaemonHost
	release string
}

func (self *testingReleaseHost) version() string { return self.release }

// This app's ur starts nothing where it is another release, or where a newer one last ran the instance.
func TestSidecarDaemonStartRefused(t *testing.T) {
	for _, c := range []struct {
		name   string
		answer *sidecarDaemonUrAnswer
		action string
	}{
		{"ur is older", &sidecarDaemonUrAnswer{Result: sidecarDaemonUrResultOtherVersion, UrVersion: "2026.12.1+5"}, SidecarDaemonActionUpdateUr},
		{"a newer ur ran it", &sidecarDaemonUrAnswer{Result: sidecarDaemonUrResultNewerState, UrVersion: "2026.12.20+7", DaemonVersion: "2027.1.1+9"}, SidecarDaemonActionUpdateApp},
	} {
		t.Run(c.name, func(t *testing.T) {
			test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)
			defer test.close()
			test.hold.host = &testingReleaseHost{testingSidecarDaemonHost: test.host, release: "2026.12.20+7"}
			test.host.install(func(command string) (*sidecarDaemonUrAnswer, error) { return c.answer, nil })
			test.hold.start()
			test.untilReason(SidecarDaemonReasonOtherVersion, c.action)
		})
	}
}

// What refused a start stays on show, and that ur is asked again only at Retry or once it is another one.
func TestSidecarDaemonStartRefusedStays(t *testing.T) {
	test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)
	defer test.close()
	test.hold.host = &testingReleaseHost{testingSidecarDaemonHost: test.host, release: "2026.12.20+7"}
	refuse := func(command string) (*sidecarDaemonUrAnswer, error) {
		return &sidecarDaemonUrAnswer{Result: sidecarDaemonUrResultOtherVersion, UrVersion: "2026.12.1+5"}, nil
	}
	dials := atomic.Int64{}
	dial := test.hold.dial
	test.hold.dial = func(ctx context.Context) (sidecarControlChannel, error) {
		dials.Add(1)
		return dial(ctx)
	}
	// the looks go on, and neither the snapshot nor the count of starts moves
	stays := func(what string, starts int) {
		t.Helper()
		test.eventually(what+" asks its ur", func() bool { return len(test.host.ran()) == starts })
		shown := test.until(what, func(snapshot *SidecarDaemonSnapshot) bool {
			return snapshot.State == SidecarDaemonStateUnavailable && snapshot.Busy == ""
		})
		if shown.Reason != SidecarDaemonReasonOtherVersion || shown.Action != SidecarDaemonActionUpdateUr || shown.DaemonVersion != "2026.12.1+5" {
			t.Fatalf("%s: %+v", what, shown)
		}
		test.staysAsShown(shown, &dials)
		if ran := len(test.host.ran()); ran != starts {
			t.Fatalf("%s: %d starts, want %d", what, ran, starts)
		}
	}
	test.host.install(refuse)
	test.hold.start()
	stays("the first refusal", 1)
	test.hold.Retry()
	stays("Retry", 2)
	test.host.install(refuse)
	stays("another ur", 3)
	test.daemon.set("online", "", 1)
	test.host.install(func(command string) (*sidecarDaemonUrAnswer, error) {
		test.daemon.start()
		return &sidecarDaemonUrAnswer{Result: sidecarDaemonUrResultRunning, UrVersion: "2026.12.20+7"}, nil
	})
	test.untilState(SidecarDaemonStateReady)
}

// Pairing from a sign-in's tokens alone, with no device: the daemon takes the child, the hold attaches, and no token is
// in a snapshot. Pressed while it is not offered, it does nothing.
func TestSidecarDaemonPairs(t *testing.T) {
	daemon := newTestRemoteDaemon(t, testRemoteSocketPath(t))
	device := newTestBoundRemoteDeviceApi(t, daemon)
	test := newTestingSidecarDaemon(t, device.api, nil)
	defer test.close()
	daemon.networkId = test.daemon.networkId
	daemon.answer = testingEmptyEvents
	test.hold.dial = sidecarDaemonSocketDial(daemon.socketPath, testRemoteDaemonVersion)
	daemon.start()
	test.hold.Pair()
	test.hold.start()
	test.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)
	if len(device.minted()) != 0 {
		t.Fatal("a pairing nobody was offered minted a client")
	}
	test.hold.Pair()
	snapshot := test.untilState(SidecarDaemonStateReady)
	if snapshot.ActionError != "" || snapshot.Generation != 1 {
		t.Fatalf("paired: %+v", snapshot)
	}
	minted := device.minted()
	if len(minted) != 1 || !slices.Equal(daemon.paired(), minted) {
		t.Fatalf("minted %d, paired %d", len(minted), len(daemon.paired()))
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil || strings.Contains(string(encoded), minted[0]) {
		t.Fatal("the child's token is in the snapshot")
	}
}

// A pairing the daemon refuses says so by id and is offered again.
func TestSidecarDaemonPairRefused(t *testing.T) {
	for want, answer := range map[string]func() (any, *sidecar.DaemonRpcError){
		SidecarDaemonErrorPairRefused: func() (any, *sidecar.DaemonRpcError) {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "no"}
		},
		// the first device of a Team that nobody paid for yet: the same press works once it is paid
		SidecarDaemonErrorPairTeamUnpaid: func() (any, *sidecar.DaemonRpcError) {
			return &sidecar.DaemonPairRefusal{Refused: sidecar.SidecarApiCodeTeamUnpaid}, nil
		},
	} {
		t.Run(want, func(t *testing.T) {
			daemon := newTestRemoteDaemon(t, testRemoteSocketPath(t))
			device := newTestBoundRemoteDeviceApi(t, daemon)
			test := newTestingSidecarDaemon(t, device.api, nil)
			defer test.close()
			daemon.networkId = test.daemon.networkId
			daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
				if request.Method != sidecar.DaemonMethodPair {
					return nil, nil, false
				}
				reply, refusal := answer()
				return reply, refusal, true
			}
			test.hold.dial = sidecarDaemonSocketDial(daemon.socketPath, testRemoteDaemonVersion)
			daemon.start()
			test.hold.start()
			test.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)
			test.hold.Pair()
			snapshot := test.until("the refusal", func(snapshot *SidecarDaemonSnapshot) bool { return snapshot.ActionError != "" })
			if snapshot.ActionError != want || snapshot.Busy != "" || snapshot.Action != SidecarDaemonActionPair {
				t.Fatalf("refused: %+v", snapshot)
			}
		})
	}
}

// A pairing that the daemon refuses as another member's: the state says whose this computer's ur is, and offers no second
// try. Once that person's sidecar is gone from it, a pairing is offered again.
func TestSidecarDaemonPairOfAnotherMembers(t *testing.T) {
	daemon := newTestRemoteDaemon(t, testRemoteSocketPath(t))
	device := newTestBoundRemoteDeviceApi(t, daemon)
	test := newTestingSidecarDaemon(t, device.api, nil)
	defer test.close()
	daemon.networkId = test.daemon.networkId
	var gone atomic.Bool
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecar.DaemonMethodPair:
			return &sidecar.DaemonPairRefusal{Refused: sidecar.SidecarApiCodeOtherMember}, nil, true
		case sidecarControlMethodEnrollment:
			// it stands as this person's by all the daemon knows, and api knows better
			enrollment := &sidecar.SidecarEnrollment{Version: sidecar.SidecarEnrollmentVersion}
			if !gone.Load() {
				enrollment.Enrolled, enrollment.Generation, enrollment.MemberId = true, 3, credentialTestUserId
			}
			return enrollment, nil, true
		}
		return nil, nil, false
	}
	test.hold.dial = sidecarDaemonSocketDial(daemon.socketPath, testRemoteDaemonVersion)
	daemon.start()
	test.hold.start()
	test.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)
	test.hold.Pair()
	snapshot := test.untilReason(SidecarDaemonReasonOtherSignIn, "")
	if snapshot.ActionError != "" || snapshot.Busy != "" {
		t.Fatalf("refused: %+v", snapshot)
	}
	test.hold.Retry()
	gone.Store(true)
	test.hold.Retry()
	test.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)
	if minted := device.minted(); len(minted) != 1 {
		t.Fatalf("%d clients minted for one press", len(minted))
	}
}

// The switch over what starts the daemon at sign-in: read when attached, moved by a press alone, and each way it does not
// move said by id. An app with no ur of its own asks nothing.
func TestSidecarDaemonBackground(t *testing.T) {
	test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)
	defer test.close()
	test.daemon.set("online", "", 1)
	var stateLock sync.Mutex
	state, refusal := SidecarDaemonBackgroundOff, ""
	sets := []string{}
	test.daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != "daemon.background" && request.Method != "daemon.background.set" {
			return testingEmptyEvents(request)
		}
		stateLock.Lock()
		defer stateLock.Unlock()
		var params struct {
			AppUr string `json:"app_ur"`
			On    bool   `json:"on"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil || params.AppUr != "/test/ur" {
			t.Errorf("%s: %s", request.Method, request.Params)
		}
		if request.Method == "daemon.background.set" {
			sets = append(sets, strconv.FormatBool(params.On))
			if !request.UrConfirmed {
				t.Error("a press the daemon is not told is the person's")
			}
			if refusal == "broken" {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "no"}, true
			}
			if refusal == "" {
				state = map[bool]string{true: SidecarDaemonBackgroundOn, false: SidecarDaemonBackgroundOff}[params.On]
			}
		}
		return map[string]any{"state": state, "refusal": refusal}, nil, true
	}
	daemonIs := func(nextState string, nextRefusal string) {
		stateLock.Lock()
		defer stateLock.Unlock()
		state, refusal = nextState, nextRefusal
	}
	pressed := func() int {
		stateLock.Lock()
		defer stateLock.Unlock()
		return len(sets)
	}
	settled := func(background string, backgroundError string) {
		t.Helper()
		test.until(background+" "+backgroundError, func(snapshot *SidecarDaemonSnapshot) bool {
			return snapshot.Busy == "" && snapshot.Background == background && snapshot.BackgroundError == backgroundError
		})
	}
	test.daemon.start()
	test.hold.start()
	if snapshot := test.untilState(SidecarDaemonStateReady); snapshot.Background != SidecarDaemonBackgroundNone {
		t.Fatalf("with no ur of the app's: %+v", snapshot)
	}
	test.hold.SetBackground(true)
	if snapshot := test.hold.GetSnapshot(); snapshot.Busy != "" || pressed() != 0 {
		t.Fatalf("a press on no switch: %+v", snapshot)
	}

	test.host.install(nil)
	test.hold.Retry()
	settled(SidecarDaemonBackgroundOff, "")
	test.hold.SetBackground(false)
	test.hold.SetBackground(true)
	settled(SidecarDaemonBackgroundOn, "")
	if pressed() != 1 {
		t.Fatalf("%d presses reached the daemon", pressed())
	}
	for _, c := range []struct{ refusal, backgroundError string }{
		{"indexer", SidecarDaemonBackgroundErrorIndexer}, {"failed", SidecarDaemonBackgroundErrorFailed}, {"broken", SidecarDaemonBackgroundErrorFailed},
	} {
		daemonIs(SidecarDaemonBackgroundOn, c.refusal)
		test.hold.SetBackground(false)
		if snapshot := test.hold.GetSnapshot(); snapshot.Busy == "" && snapshot.BackgroundError == "" {
			t.Fatalf("a press did nothing: %+v", snapshot)
		}
		settled(SidecarDaemonBackgroundOn, c.backgroundError)
	}
	daemonIs(SidecarDaemonBackgroundOn, "")
	test.hold.SetBackground(false)
	settled(SidecarDaemonBackgroundOff, "")

	// changed outside the app: seen at the next look, and not the app's to change
	daemonIs(SidecarDaemonBackgroundOwnUr, "")
	test.hold.Retry()
	settled(SidecarDaemonBackgroundOwnUr, "")
	before := pressed()
	test.hold.SetBackground(true)
	test.hold.SetBackground(false)
	if pressed() != before || test.hold.GetSnapshot().Busy != "" {
		t.Fatal("the person's own unit was pressed")
	}

	// a state this app does not know is no switch
	daemonIs("later", "")
	test.hold.Retry()
	settled(SidecarDaemonBackgroundNone, "")
}

// The desktop's reading of a dial's failure, on real sockets.
func TestSidecarDaemonDialReasons(t *testing.T) {
	host := newSidecarDaemonHost()
	directory := filepath.Dir(testRemoteSocketPath(t))
	dialReason := func(path string) string {
		ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
		defer cancel()
		_, err := sidecarDaemonSocketDial(path, testRemoteDaemonVersion)(ctx)
		if err == nil {
			t.Fatal("a session opened")
		}
		reason, _ := host.reasonOf(errors.Join(errSidecarRemoteOffline, err))
		return reason
	}
	// short, as a path that no socket can have is another failure
	if reason := dialReason(filepath.Join(directory, "none", "s")); reason != SidecarDaemonReasonNoDaemon {
		t.Fatalf("no socket: %s", reason)
	}
	// a killed daemon's socket
	left := filepath.Join(directory, "left.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: left})
	connect.AssertEqual(t, err, nil)
	listener.SetUnlinkOnClose(false)
	listener.Close()
	if reason := dialReason(left); reason != SidecarDaemonReasonNoDaemon {
		t.Fatalf("a left socket: %s", reason)
	}
	if os.Getuid() != 0 {
		closed := filepath.Join(directory, "closed")
		connect.AssertEqual(t, os.Mkdir(closed, 0), nil)
		if reason := dialReason(filepath.Join(closed, "s")); reason != SidecarDaemonReasonRefused {
			t.Fatalf("a folder this person may not open: %s", reason)
		}
	}
	for err, want := range map[error][2]string{
		&sidecar.DaemonHelloRefusal{Code: sidecar.DaemonHelloErrorVersionSkew, Version: "2"}: {SidecarDaemonReasonOtherVersion, "2"},
		&sidecar.DaemonHelloRefusal{Code: sidecar.DaemonHelloErrorMode, Version: "2"}:        {SidecarDaemonReasonRefused, "2"},
		sidecar.ErrDaemonSocketOwner: {SidecarDaemonReasonRefused, ""},
		context.DeadlineExceeded:     {SidecarDaemonReasonFailed, ""},
	} {
		reason, version := host.reasonOf(err)
		if [2]string{reason, version} != want {
			t.Errorf("%v: %s %s", err, reason, version)
		}
	}
}

// ur's command runs with its answer read, none of the app's own environment, and an answer that is none refused.
func TestSidecarDaemonRunsUr(t *testing.T) {
	directory := t.TempDir()
	write := func(name string, text string) string {
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+text+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	t.Setenv("LD_LIBRARY_PATH", "/app/mount")
	t.Setenv("SYNTHETIC_API_KEY", "synthetic")
	t.Setenv("XDG_RUNTIME_DIR", "/run/test")
	host := &sidecarDaemonDesktop{}
	good := write("ur", `[ -z "$LD_LIBRARY_PATH$SYNTHETIC_API_KEY" ] && [ "$XDG_RUNTIME_DIR" = /run/test ] && [ "$2" = app-daemon ] || exit 1
echo '{"result":"running","ur_version":"3"}'`)
	answer, err := host.runUr(t.Context(), good, []string{"--instance=default", "app-daemon", "start"})
	if err != nil || answer.Result != sidecarDaemonUrResultRunning || answer.UrVersion != "3" {
		t.Fatalf("%+v %v", answer, err)
	}
	for name, text := range map[string]string{"fails": "exit 3", "says": "echo hello", "empty": "echo '{}'", "floods": "head -c 100000 /dev/zero"} {
		if answer, err := host.runUr(t.Context(), write(name, text), nil); err == nil {
			t.Errorf("%s answered %+v", name, answer)
		}
	}
	// a path the app gives is taken; one this system would find must be root's
	if path, stamp := host.findUr(good); path != good || stamp == "" {
		t.Fatalf("the app's own ur: %q %q", path, stamp)
	}
	if path, _ := host.findUr("ur"); path != "" {
		t.Fatalf("a relative path was taken: %q", path)
	}
	if path, _ := host.findUr(good + "-missing"); path != "" {
		t.Fatalf("a path with nothing there was taken: %q", path)
	}
	if os.Getuid() != 0 && sidecarDaemonRootOwned(good) {
		t.Fatal("a file of this person's passes for root's")
	}
	if runtime.GOOS == "linux" && !sidecarDaemonRootOwned("/bin/sh") {
		t.Fatal("the system's shell does not pass for root's")
	}
}

func TestSidecarDaemonVersionCompare(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"2026.12.9+1", "2026.12.10+1", -1}, {"2026.12.10+2", "2026.12.10+1", 1}, {"2026.12.10+1", "2026.12.10+1", 0},
		{"2026.12.10-1", "2026.12.10+1", 0}, {"", "2026.12.10+1", -1}, {"1.2.3+4 extra 9", "1.2.3+4", 0},
	} {
		if got := sidecarDaemonVersionCompare(c.a, c.b); got != c.want {
			t.Errorf("%q against %q: %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

// The states and reasons an app was shown, in order.
type testingSidecarDaemonReasons struct {
	hold *SidecarDaemon

	stateLock sync.Mutex
	shown     []string
}

func (self *testingSidecarDaemonReasons) OnSidecarDaemonChanged() {
	snapshot := self.hold.GetSnapshot()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.shown = append(self.shown, snapshot.State+" "+snapshot.Reason)
}

func (self *testingSidecarDaemonReasons) list() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.shown)
}

// ur daemon ends the network first, which its state says at once, and answers when all of it is gone. The hold closes the
// app's Sidecar meanwhile, and the person still hears what became of the erase.
func TestSidecarEraseIsAnsweredAfterTheHoldLetGo(t *testing.T) {
	for _, c := range []struct {
		name    string
		refusal *sidecar.DaemonRpcError
	}{
		{name: "erased"},
		{name: "not all", refusal: &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrSidecarErasePending.Error()}},
	} {
		t.Run(c.name, func(t *testing.T) {
			test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)
			defer test.close()
			daemon := test.daemon
			daemon.set("online", "", 1)
			daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
				if request.Method == sidecarControlMethodNetworkErase {
					return nil, c.refusal, true
				}
				return testingEmptyEvents(request)
			}
			closed := make(chan struct{})
			daemon.beforeAnswer = func(request testRemoteDaemonRequest, _ net.Conn) {
				if request.Method != sidecarControlMethodNetworkErase {
					return
				}
				daemon.set("unenrolled", "", 0)
				test.hold.Retry()
				select {
				case <-closed:
				case <-time.After(testSidecarTimeout):
				}
			}
			daemon.start()
			test.hold.start()
			test.untilState(SidecarDaemonStateReady)
			owner := test.hold.GetSidecar()
			context.AfterFunc(owner.ctx, func() { close(closed) })

			result := testEraseAnswer(t, owner, test.api, daemon.networkId.String())
			select {
			case <-closed:
			default:
				t.Fatal("the hold kept the Sidecar of a network that ended")
			}
			if c.refusal == nil && !result.Ok || c.refusal != nil && (result.Ok || result.Code != SidecarErrorErasePending || result.Message != c.refusal.Message) {
				t.Fatalf("the person hears %+v", *result)
			}
			erases := slices.DeleteFunc(daemon.seen(), func(request testRemoteDaemonRequest) bool { return request.Method != sidecarControlMethodNetworkErase })
			if len(erases) != 1 || !erases[0].UrConfirmed {
				t.Fatalf("asked %d times", len(erases))
			}
		})
	}
}

// A readable sign-in that comes later is shown with its parts, once for two profiles, with no word for a kind this build
// doesn't know. A look that finds the same changes nothing, and one that finds it gone takes it away with no event.
func TestSidecarDaemonReadableSignIns(t *testing.T) {
	test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)
	defer test.close()
	test.hold.tuning.ReadableSignInInterval = 5 * time.Millisecond
	clean := test.hold.GetSnapshot()
	if clean.ReadableSignIns == nil || clean.ReadableSignIns.Len() != 0 {
		t.Fatalf("shown before anything answered: %+v", clean.ReadableSignIns)
	}
	edge := map[string]any{"kind": "extension", "browser": "Microsoft Edge", "version": "1.4.0", "clean_version": "2.0.0", "off": true, "advice": "ur's own"}
	test.daemon.setExtra("credential_stores", []map[string]any{edge, edge, {"kind": "app", "advice": "ur's own"}, {"kind": "later", "advice": "ur's own"}})
	test.daemon.set("online", "", 1)
	test.daemon.answer = testingEmptyEvents
	test.daemon.start()
	test.hold.start()

	shown := test.until("the readable sign-ins", func(snapshot *SidecarDaemonSnapshot) bool { return snapshot.ReadableSignIns.Len() != 0 })
	want := []SidecarDaemonReadableSignIn{
		{KindId: SidecarDaemonReadableSignInExtension, Browser: "Microsoft Edge", BrowserVersion: "1.4.0", CleanVersion: "2.0.0", Off: true},
		{KindId: SidecarDaemonReadableSignInApp},
	}
	if shown.State != SidecarDaemonStateReady || shown.ReadableSignIns.Len() != len(want) {
		t.Fatalf("%+v shows %d", shown, shown.ReadableSignIns.Len())
	}
	for i, signIn := range shown.ReadableSignIns.getAll() {
		if *signIn != want[i] {
			t.Errorf("row %d is %+v, want %+v", i, signIn, want[i])
		}
	}
	list := shown.ReadableSignIns
	looks := func() (count int) {
		for _, method := range test.daemon.seenMethods() {
			if method == sidecarControlMethodStatus {
				count++
			}
		}
		return count
	}
	looked := looks()
	test.eventually("the looks go on", func() bool { return looked+testingSidecarDaemonLookCount <= looks() })
	if now := test.hold.GetSnapshot(); now.ReadableSignIns != list {
		t.Errorf("the same rows became others: %+v", now.ReadableSignIns.getAll())
	}
	test.daemon.setExtra("credential_stores", []map[string]any{})
	test.until("none is left", func(snapshot *SidecarDaemonSnapshot) bool { return snapshot.ReadableSignIns.Len() == 0 })
}
