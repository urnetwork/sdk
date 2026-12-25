//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !windows

package sdk

// sidecar_lost_keys_daemon_test.go -- the page of lost keys over ur daemon: it shows what the daemon says is lost and who
// lets a new device in, each act is one call with the phones' codes, and the code, the pass and the app's token cross once
// each, only in the call they are for, once the daemon has named the signed-in person. What the page does with an answer
// is sidecar_lost_keys_view_controller_test.go's; the daemon's own half is sidecar's daemon_keys_lost_test.go.

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

const testLostKeysPass = "a synthetic pass"

// What the fake daemon answers the page's own two calls with.
type testLostKeysDaemon struct {
	*testingSidecarDaemon
	view *SidecarLostKeysViewController

	// under the daemon's lock
	lost         sidecar.DaemonLostKeys
	admission    *sidecar.DaemonDeviceAdmission
	admissionErr error
	unlockErr    error
	// from before the page's call
	old bool
}

// A page that is open over a daemon with lost keys. change sets what the daemon answers from the start.
func openTestLostKeysDaemon(t *testing.T, memberId string, answer func(method string) (any, error), change func(test *testLostKeysDaemon)) *testLostKeysDaemon {
	t.Helper()
	if answer == nil {
		answer = func(method string) (any, error) { return nil, nil }
	}
	self := &testLostKeysDaemon{
		testingSidecarDaemon: newTestingKeysLostDaemon(t, memberId, answer),
		lost:                 sidecar.DaemonLostKeys{SidecarId: sidecar.NewId(), RecoveryCopy: true, PassOpens: true},
		admission:            &sidecar.DaemonDeviceAdmission{By: string(sidecar.SidecarAdmitterDevice)},
	}
	if change != nil {
		change(self)
	}
	self.set(func() {
		acts := self.daemon.answer
		self.daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
			refuse := func(err error) (any, *sidecar.DaemonRpcError, bool) {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: err.Error()}, true
			}
			switch {
			case request.Method == sidecar.DaemonMethodKeychainStartOverAdmission && !self.old:
				if self.admissionErr != nil {
					return refuse(self.admissionErr)
				}
				params := &sidecar.DaemonKeychainStartOverAdmissionParams{}
				if err := json.Unmarshal(request.Params, params); err != nil {
					return refuse(err)
				}
				reply := &sidecar.DaemonKeychainStartOverAdmissionReply{Lost: self.lost}
				if len(params.ByJwt) != 0 {
					reply.Admission = self.admission
				}
				return reply, nil, true
			case request.Method == sidecarControlMethodUnlock:
				if self.unlockErr != nil {
					return refuse(self.unlockErr)
				}
				return map[string]any{}, nil, true
			}
			return acts(request)
		}
	})
	self.view = self.hold.OpenLostKeysViewController(true)
	t.Cleanup(self.view.Close)
	self.view.Start()
	return self
}

func (self *testLostKeysDaemon) set(change func()) {
	self.daemon.stateLock.Lock()
	defer self.daemon.stateLock.Unlock()
	change()
}

// The page's first snapshot that is as asked.
func (self *testLostKeysDaemon) shows(what string, is func(snapshot *SidecarLostKeysSnapshot) bool) *SidecarLostKeysSnapshot {
	self.t.Helper()
	for end := time.Now().Add(testSidecarTimeout); ; time.Sleep(time.Millisecond) {
		snapshot := self.view.GetSnapshot()
		if is(snapshot) {
			return snapshot
		}
		if end.Before(time.Now()) {
			self.t.Fatalf("%s: %s", what, sidecarTestJson(self.t, snapshot))
		}
	}
}

// secret crossed in count calls of method and in no other request, each after the daemon named the person, and neither
// snapshot has it. In clear too: a refusal could say it back.
func (self *testLostKeysDaemon) crossed(name string, secret string, method string, count int) {
	self.t.Helper()
	sent, named, crossings := base64.StdEncoding.EncodeToString([]byte(secret)), false, 0
	for _, request := range self.daemon.seen() {
		named = named || request.Method == sidecarControlMethodEnrollment
		if !strings.Contains(string(request.line), sent) && !strings.Contains(string(request.line), secret) {
			continue
		}
		crossings += 1
		if request.Method != method || !named {
			self.t.Errorf("%s holds %s, with the person named before: %t", request.Method, name, named)
		}
	}
	if crossings != count {
		self.t.Errorf("%s crossed %d times, want %d", name, crossings, count)
	}
	for _, snapshot := range []string{sidecarTestJson(self.t, self.view.GetSnapshot()), sidecarTestJson(self.t, self.hold.GetSnapshot())} {
		if strings.Contains(snapshot, sent) || strings.Contains(snapshot, secret) {
			self.t.Errorf("a snapshot holds %s", name)
		}
	}
}

// What is lost is read without the app's token and without counting as a use of the keychain; who lets a new device in is
// asked with the token.
func TestSidecarLostKeysOverTheDaemonShowsWhatItSays(t *testing.T) {
	test := openTestLostKeysDaemon(t, "", nil, func(test *testLostKeysDaemon) {
		test.lost.PassOpens = false
		test.admission = &sidecar.DaemonDeviceAdmission{By: string(sidecar.SidecarAdmitterAdmin), CodeNeeded: true, CodeWaitMs: (72 * time.Hour).Milliseconds()}
	})
	snapshot := test.shows("both answers", func(snapshot *SidecarLostKeysSnapshot) bool { return snapshot.CanUnlock && snapshot.AdmitterId != "" })
	if !snapshot.HasCodeField || snapshot.HasPassField || snapshot.AdmitterId != SidecarLostKeysAdmitterAdmin || !snapshot.CodeNeeded ||
		snapshot.CodeWaitSeconds != 259200 || !snapshot.CanStartNew || snapshot.Offline {
		t.Errorf("shows %s", sidecarTestJson(t, snapshot))
	}
	withToken, without := 0, 0
	for _, request := range test.daemon.seen() {
		if request.Method != sidecar.DaemonMethodKeychainStartOverAdmission {
			continue
		}
		if !request.UrQuiet || request.UrConfirmed {
			t.Errorf("a read is quiet: %t, confirmed: %t", request.UrQuiet, request.UrConfirmed)
		}
		if strings.Contains(string(request.Params), "by_jwt") {
			withToken += 1
		} else {
			without += 1
		}
	}
	if without == 0 {
		t.Error("what is lost was asked only with the app's token")
	}
	test.crossed("the app's token", test.api.GetByJwt(), sidecar.DaemonMethodKeychainStartOverAdmission, withToken)
}

// Where the daemon couldn't ask api, what is lost is shown all the same, and starting new isn't offered.
func TestSidecarLostKeysOverTheDaemonKnowsNobodyWithoutTheServer(t *testing.T) {
	test := openTestLostKeysDaemon(t, "", nil, func(test *testLostKeysDaemon) { test.admission = nil })
	snapshot := test.shows("no answer of api's", func(snapshot *SidecarLostKeysSnapshot) bool { return snapshot.CanUnlock && snapshot.Offline })
	if snapshot.AdmitterId != "" || snapshot.CanStartNew || !snapshot.HasCodeField || !snapshot.HasPassField {
		t.Errorf("shows %s", sidecarTestJson(t, snapshot))
	}
}

// Another member's ur and one without the call say so, and no way back is offered.
func TestSidecarLostKeysOverTheDaemonWhereThereIsNoPage(t *testing.T) {
	for _, check := range []struct {
		name   string
		member string
		change func(test *testLostKeysDaemon)
		state  string
		id     string
	}{
		{name: "another member's ur", member: sidecar.NewId().String(), state: SidecarReadUnavailable, id: SidecarErrorOtherMember},
		{name: "an ur without the call", change: func(test *testLostKeysDaemon) { test.old = true }, state: SidecarReadUnavailable, id: SidecarErrorUnsupported},
		{name: "nothing lost", change: func(test *testLostKeysDaemon) { test.admissionErr = sidecar.ErrSidecarStartOverNothingLost }, state: SidecarReadEmpty},
	} {
		t.Run(check.name, func(t *testing.T) {
			test := openTestLostKeysDaemon(t, check.member, nil, check.change)
			snapshot := test.shows(check.state, func(snapshot *SidecarLostKeysSnapshot) bool { return snapshot.Read.State == check.state })
			if snapshot.Read.ErrorId != check.id || snapshot.CanUnlock || snapshot.CanStartNew || snapshot.HasCodeField || snapshot.HasPassField {
				t.Errorf("shows %s", sidecarTestJson(t, snapshot))
			}
			if check.member != "" {
				test.crossed("the app's token", test.api.GetByJwt(), "", 0)
			}
		})
	}
}

func TestSidecarLostKeysOverTheDaemonOpensWithTheCode(t *testing.T) {
	words := string(testSidecarRecoveryInput(t, false))
	for _, check := range []struct {
		name  string
		reply any
		err   error
		state string
		code  string
	}{
		{name: "opened", reply: &sidecar.DaemonKeychainRecoverReply{State: "offline"}, state: SidecarLostKeysOpened},
		{name: "another code", err: sidecar.ErrRecoveryCopyKey, state: SidecarLostKeysChoose, code: SidecarCodeRecoveryUnlockWrongCode},
		{name: "too many tries", err: sidecar.ErrSidecarPassLimited, state: SidecarLostKeysChoose, code: SidecarCodeRecoveryTooMany},
	} {
		t.Run(check.name, func(t *testing.T) {
			test := openTestLostKeysDaemon(t, "", func(method string) (any, error) { return check.reply, check.err }, nil)
			test.shows("the code's field", func(snapshot *SidecarLostKeysSnapshot) bool { return snapshot.CanUnlock })
			input := []byte(words)
			test.view.Unlock(input)
			clear(input)
			snapshot := test.shows("the end", func(snapshot *SidecarLostKeysSnapshot) bool {
				return snapshot.TryCount == 1 && snapshot.StateId != SidecarLostKeysOpening
			})
			if snapshot.StateId != check.state || snapshot.CodeErrorId != check.code || snapshot.PassErrorId != "" {
				t.Errorf("shows %s", sidecarTestJson(t, snapshot))
			}
			test.crossed("the code", words, sidecar.DaemonMethodKeychainRecover, 1)
		})
	}
}

func TestSidecarLostKeysOverTheDaemonOpensWithThePass(t *testing.T) {
	for _, check := range []struct {
		name  string
		err   error
		state string
		code  string
	}{
		{name: "opened", state: SidecarLostKeysOpened},
		{name: "a wrong pass", err: sidecar.ErrSidecarPassRefused, state: SidecarLostKeysChoose, code: SidecarCodeLostKeysWrongPass},
		{name: "too many tries", err: sidecar.ErrSidecarPassLimited, state: SidecarLostKeysChoose, code: SidecarCodeRecoveryTooMany},
		{name: "an agent's program", err: sidecar.ErrDaemonUnlockRefused, state: SidecarLostKeysChoose, code: SidecarCodeRecoveryRefused},
	} {
		t.Run(check.name, func(t *testing.T) {
			test := openTestLostKeysDaemon(t, "", nil, func(test *testLostKeysDaemon) { test.unlockErr = check.err })
			test.shows("the pass's field", func(snapshot *SidecarLostKeysSnapshot) bool { return snapshot.CanUnlock && snapshot.HasPassField })
			input := []byte(testLostKeysPass)
			test.view.UnlockWithPass(input)
			clear(input)
			snapshot := test.shows("the end", func(snapshot *SidecarLostKeysSnapshot) bool {
				return snapshot.TryCount == 1 && snapshot.StateId != SidecarLostKeysOpening
			})
			if snapshot.StateId != check.state || snapshot.PassErrorId != check.code || snapshot.CodeErrorId != "" {
				t.Errorf("shows %s", sidecarTestJson(t, snapshot))
			}
			test.crossed("the pass", testLostKeysPass, sidecarControlMethodUnlock, 1)
		})
	}
}

// Starting new asks once more who lets the device in, sends one call, names the old device, and pairs nothing by itself.
func TestSidecarLostKeysOverTheDaemonStartsNew(t *testing.T) {
	oldId := sidecar.NewId()
	var test *testLostKeysDaemon
	test = openTestLostKeysDaemon(t, "", func(method string) (any, error) {
		// under the daemon's lock
		daemon := test.daemon
		daemon.state, daemon.reason, daemon.generation = "unenrolled", "", 0
		test.admissionErr = sidecar.ErrSidecarStartOverNothingLost
		return &sidecar.DaemonKeychainStartOverReply{NetworkId: daemon.networkId, OldSidecarId: oldId}, nil
	}, nil)
	test.shows("starting new", func(snapshot *SidecarLostKeysSnapshot) bool { return snapshot.CanStartNew })
	test.view.StartNew()
	snapshot := test.shows("the end", func(snapshot *SidecarLostKeysSnapshot) bool { return snapshot.StateId == SidecarLostKeysStarted })
	if snapshot.OldSidecarId != oldId.String() || snapshot.StartErrorId != "" {
		t.Errorf("shows %s", sidecarTestJson(t, snapshot))
	}
	calls := test.keysLostCalls()
	if len(calls) != 1 || calls[0].Method != sidecar.DaemonMethodKeychainStartOver || !calls[0].UrConfirmed {
		t.Errorf("%d calls, want one confirmed start over", len(calls))
	}
	test.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)
	if paired := test.daemon.paired(); len(paired) != 0 {
		t.Errorf("%d pairings nobody asked for", len(paired))
	}
}

// Somebody else lets the device in than the page showed: nothing is given up, and the page shows it to be confirmed.
func TestSidecarLostKeysOverTheDaemonAsksOnceMoreBeforeStartingNew(t *testing.T) {
	test := openTestLostKeysDaemon(t, "", nil, nil)
	test.shows("starting new", func(snapshot *SidecarLostKeysSnapshot) bool { return snapshot.CanStartNew })
	test.set(func() { test.admission = &sidecar.DaemonDeviceAdmission{By: string(sidecar.SidecarAdmitterNobody)} })
	test.view.StartNew()
	snapshot := test.shows("the refusal", func(snapshot *SidecarLostKeysSnapshot) bool { return snapshot.StartErrorId != "" })
	if snapshot.StartErrorId != SidecarCodeStartOverChanged || snapshot.AdmitterId != SidecarLostKeysAdmitterNobody || snapshot.CanStartNew {
		t.Errorf("shows %s", sidecarTestJson(t, snapshot))
	}
	if calls := test.keysLostCalls(); len(calls) != 0 {
		t.Errorf("%d calls, want none", len(calls))
	}
}

// A sign-out ends the hold under an open page: the page asks and sends nothing any more.
func TestSidecarLostKeysOverTheDaemonEndsWithIt(t *testing.T) {
	test := openTestLostKeysDaemon(t, "", nil, nil)
	test.shows("the pass's field", func(snapshot *SidecarLostKeysSnapshot) bool { return snapshot.CanUnlock && snapshot.CanStartNew })
	test.close()
	test.eventually("the view's end", func() bool { return test.view.ctx.Err() != nil })
	test.view.UnlockWithPass([]byte(testLostKeysPass))
	test.view.StartNew()
	test.view.Close()
	test.crossed("the pass", testLostKeysPass, sidecarControlMethodUnlock, 0)
	if calls := test.keysLostCalls(); len(calls) != 0 {
		t.Errorf("%d calls after the end, want none", len(calls))
	}
}
