//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension && !windows

package sdk

// The page of a computer that waits, and the group of what it keeps, over ur daemon (sidecar_waiting_view_source_daemon.go,
// sidecar_kept_storage_daemon.go, sidecar_take_back_view_source_daemon.go), against a fake ur.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

const testWaitingSafetyNumber = "012345678901234567890123456789012345678901234567890123456789"

// The app's Sidecar on a fake ur whose computer waits, and what network.waiting got.
type testWaitingUr struct {
	*testRecoveryUr
	asked []*sidecar.DaemonNetworkWaitingParams
}

func newTestWaitingUr(t *testing.T) *testWaitingUr {
	t.Helper()
	self := &testWaitingUr{testRecoveryUr: newTestRecoveryUr(t)}
	recovery := self.answer
	self.locked(func() {
		self.replies[sidecar.DaemonMethodNetworkWaiting] = &sidecar.DaemonNetworkWaitingReply{
			State: string(sidecar.SidecarWaitWaiting), SidecarId: "the computer", SafetyNumber: testWaitingSafetyNumber, KeepsOldDevice: true,
			Admission: &sidecar.DaemonDeviceAdmission{By: string(sidecar.SidecarAdmitterDevice), Code: true, CodeWaitMs: (72 * time.Hour).Milliseconds()},
		}
		self.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
			if request.Method == sidecar.DaemonMethodNetworkWaiting {
				params := &sidecar.DaemonNetworkWaitingParams{}
				if err := json.Unmarshal(request.Params, params); err != nil {
					t.Error(err)
				}
				self.asked = append(self.asked, params)
			}
			return recovery(request)
		}
	})
	return self
}

func (self *testWaitingUr) locked(act func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	act()
}

func (self *testWaitingUr) open(t *testing.T) *SidecarWaitingViewController {
	t.Helper()
	_, remote := self.app.backends()
	view := newSidecarWaitingViewController(t.Context(), &sidecarWaitingDaemonSource{owner: self.app, remote: remote}, &testTeamMember{},
		&sidecarWaitingSettings{AskInterval: 20 * time.Millisecond, TryTimeout: testSidecarTimeout, TryInterval: 10 * time.Millisecond})
	t.Cleanup(view.Close)
	view.Start()
	return view
}

func testWaitingUntil(t *testing.T, view *SidecarWaitingViewController, what string, is func(snapshot *SidecarWaitingSnapshot) bool) *SidecarWaitingSnapshot {
	t.Helper()
	for end := time.Now().Add(testSidecarTimeout); ; time.Sleep(time.Millisecond) {
		if snapshot := view.GetSnapshot(); is(snapshot) {
			return snapshot
		} else if end.Before(time.Now()) {
			t.Fatalf("%s: %+v", what, snapshot)
		}
	}
}

func TestSidecarWaitingOverUrShowsWhoLetsItIn(t *testing.T) {
	ur := newTestWaitingUr(t)
	view := ur.open(t)
	snapshot := testWaitingUntil(t, view, "waiting", func(snapshot *SidecarWaitingSnapshot) bool { return snapshot.StateId == SidecarWaitingToBeLetIn })
	connect.AssertEqual(t, snapshot.ById, SidecarWaitingByDevice)
	connect.AssertEqual(t, snapshot.SafetyNumber, sidecarSafetyNumberLines(testWaitingSafetyNumber))
	connect.AssertEqual(t, snapshot.UrCommand, "ur approve device the computer")
	connect.AssertEqual(t, []bool{snapshot.HasOldDevice, snapshot.CanEnterCode}, []bool{true, true})
	connect.AssertEqual(t, snapshot.CodeWaitHours, 72)

	// an answer that says nothing leaves what the page knew
	ur.locked(func() {
		ur.replies[sidecar.DaemonMethodNetworkWaiting] = &sidecar.DaemonNetworkWaitingReply{Unread: true}
	})
	asked := func() (count int) {
		ur.locked(func() { count = len(ur.asked) })
		return count
	}
	for before, end := asked(), time.Now().Add(testSidecarTimeout); asked() < before+3; time.Sleep(time.Millisecond) {
		if end.Before(time.Now()) {
			t.Fatal("the page stopped asking")
		}
	}
	connect.AssertEqual(t, view.GetSnapshot().StateId, SidecarWaitingToBeLetIn)

	ur.locked(func() {
		ur.replies[sidecar.DaemonMethodNetworkWaiting] = &sidecar.DaemonNetworkWaitingReply{State: string(sidecar.SidecarWaitAdmitted)}
	})
	testWaitingUntil(t, view, "let in", func(snapshot *SidecarWaitingSnapshot) bool { return snapshot.StateId == SidecarWaitingLetIn })
	ur.locked(func() {
		connect.AssertEqual(t, ur.asked[0].ExpectedMemberId, ur.memberId.String())
		// a person looks, so the log is asked and not only the daemon
		connect.AssertEqual(t, slices.ContainsFunc(ur.asked, func(params *sidecar.DaemonNetworkWaitingParams) bool { return params.Ask }), true)
		connect.AssertEqual(t, slices.ContainsFunc(ur.asked, func(params *sidecar.DaemonNetworkWaitingParams) bool { return params.Read }), false)
	})
}

// The words cross in the one call that takes them, and the page shows where they stand then. A signed request whose post
// was lost goes out again without them.
func TestSidecarWaitingOverUrTakesTheCodeOnce(t *testing.T) {
	ur := newTestWaitingUr(t)
	view := ur.open(t)
	testWaitingUntil(t, view, "the code's field", func(snapshot *SidecarWaitingSnapshot) bool { return snapshot.CanEnterCode })
	ur.locked(func() {
		ur.replies[sidecar.DaemonMethodRecoveryRecover] = &sidecar.DaemonRecoverReply{Phase: string(sidecar.SidecarRecoveryPending), Proposal: true}
		ur.replies[sidecar.DaemonMethodNetworkWaiting] = &sidecar.DaemonNetworkWaitingReply{
			State:    string(sidecar.SidecarWaitWaiting),
			Recovery: &sidecar.DaemonWaitingRecovery{Phase: string(sidecar.SidecarRecoveryPending), Proposal: true},
		}
	})
	words := testSidecarRecoveryInput(t, false)
	typed := string(words)
	view.EnterCode(words)
	clear(words)
	snapshot := testWaitingUntil(t, view, "sent", func(snapshot *SidecarWaitingSnapshot) bool { return snapshot.CodeId == SidecarWaitingCodeSent })
	connect.AssertEqual(t, snapshot.CodesUsed, 1)
	connect.AssertEqual(t, snapshot.ErrorId, "")
	testWaitingUntil(t, view, "posted again", func(*SidecarWaitingSnapshot) bool {
		posted := false
		ur.locked(func() {
			posted = slices.ContainsFunc(ur.asked, func(params *sidecar.DaemonNetworkWaitingParams) bool { return params.Post })
		})
		return posted
	})
	// where the log took it and it lacks a signature, the page names no time
	ur.locked(func() {
		ur.replies[sidecar.DaemonMethodNetworkWaiting] = &sidecar.DaemonNetworkWaitingReply{
			State: string(sidecar.SidecarWaitWaiting), Activator: string(sidecar.SidecarWaitActivatorServer),
			Recovery: &sidecar.DaemonWaitingRecovery{Phase: string(sidecar.SidecarRecoveryPending), Proposal: true, ActivatesAfterMs: 1_800_000_000_000, NeedsSignature: true},
		}
	})
	snapshot = testWaitingUntil(t, view, "a signature", func(snapshot *SidecarWaitingSnapshot) bool { return snapshot.CodeId == SidecarWaitingCodeSignature })
	connect.AssertEqual(t, snapshot.CodeAtMillis, int64(0))
	recovered := 0
	for _, request := range ur.seen() {
		if request.Method == sidecar.DaemonMethodRecoveryRecover {
			recovered += 1
			params := &sidecar.DaemonRecoverParams{}
			if err := json.Unmarshal(request.Params, params); err != nil || string(params.Words) != typed {
				t.Errorf("the words that crossed aren't the typed ones, or %v", err)
			}
		} else if strings.Contains(string(request.Params), `"words"`) {
			t.Errorf("%s carries words", request.Method)
		}
	}
	connect.AssertEqual(t, recovered, 1)
}

// What another person's ur says is no answer, and neither is that of one without the call.
func TestSidecarWaitingOverUrReadsOnWhereNothingIsSaid(t *testing.T) {
	for name, edit := range map[string]func(ur *testWaitingUr){
		"an ur without the call": func(ur *testWaitingUr) { delete(ur.replies, sidecar.DaemonMethodNetworkWaiting) },
		"another member's ur": func(ur *testWaitingUr) {
			ur.refusals[sidecar.DaemonMethodNetworkWaiting] = sidecar.ErrSidecarOtherMember
		},
	} {
		t.Run(name, func(t *testing.T) {
			ur := newTestWaitingUr(t)
			ur.locked(func() { edit(ur) })
			view := ur.open(t)
			testWaitingUntil(t, view, "three asks", func(*SidecarWaitingSnapshot) bool {
				count := 0
				ur.locked(func() { count = len(ur.asked) })
				return 3 <= count
			})
			connect.AssertEqual(t, view.GetSnapshot().StateId, SidecarWaitingReading)
		})
	}
}

// The daemon's status says which page the app shows.
func TestSidecarDaemonSaysThatTheComputerWaits(t *testing.T) {
	for _, check := range []struct {
		row   sidecarControlNetworkStatus
		waits bool
		by    string
	}{
		{row: sidecarControlNetworkStatus{}},
		{row: sidecarControlNetworkStatus{LogUnread: true}},
		{row: sidecarControlNetworkStatus{WaitState: string(sidecar.SidecarWaitNoFirstDevice)}},
		{row: sidecarControlNetworkStatus{WaitState: string(sidecar.SidecarWaitWaiting)}, waits: true},
		{row: sidecarControlNetworkStatus{WaitState: string(sidecar.SidecarWaitWaiting), WaitBy: string(sidecar.SidecarAdmitterCode)}, waits: true, by: SidecarWaitingByCode},
		{row: sidecarControlNetworkStatus{WaitState: string(sidecar.SidecarWaitAdmitted)}},
		{row: sidecarControlNetworkStatus{WaitState: string(sidecar.SidecarWaitAdmitted), WaitRecovers: true}, waits: true},
		{row: sidecarControlNetworkStatus{WaitState: string(sidecar.SidecarWaitRevoked), WaitRecovers: true}, waits: true, by: SidecarWaitingRemoved},
	} {
		if waits, by := check.row.waitsToBeLetIn(); waits != check.waits || waits && by != check.by {
			t.Errorf("%+v: %t by %q", check.row, waits, by)
		}
	}
}

type testStorageStartBackend struct {
	sidecarBackend
	row sidecarControlNetworkStatus
}

func (self *testStorageStartBackend) networkRow() (sidecarControlNetworkStatus, bool) {
	return self.row, true
}

// Which storage a computer goes on in after a start over is the daemon's status to say, by the core's own words.
func TestSidecarStorageStartIsTheDaemons(t *testing.T) {
	connect.AssertEqual(t, SidecarStorageStartJoined, string(sidecar.SidecarStorageStartJoined))
	connect.AssertEqual(t, SidecarStorageStartOwn, string(sidecar.SidecarStorageStartOwn))
	for _, startId := range []string{"", SidecarStorageStartOwn, SidecarStorageStartJoined} {
		row := sidecarControlNetworkStatus{}
		if err := json.Unmarshal([]byte(`{"state":"online","storage_start":"`+startId+`"}`), &row); err != nil {
			t.Fatal(err)
		}
		owner := &Sidecar{ctx: t.Context(), remote: &testStorageStartBackend{row: row}}
		connect.AssertEqual(t, owner.StorageStartId(), startId)
	}
}

// The storages that ur keeps are listed without another word, and one goes by its key, once, with the person's yes.
func TestSidecarKeptStorageOverTheDaemon(t *testing.T) {
	test := newTestingKeysLostDaemon(t, "", func(method string) (any, error) { return nil, nil })
	leftId, oldId, asideId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	kept := []*sidecar.SidecarKeptStorage{
		{Key: leftId.String(), NetworkId: leftId, Reason: sidecar.SidecarKeptStorageSignOut, KeptAtMs: 1, ByteCount: 10},
		{Key: "old", NetworkId: test.daemon.networkId, Reason: sidecar.SidecarKeptStorageStartOver, OldSidecarId: oldId, CanUse: true, KeptAtMs: 2, ByteCount: 20},
		{Key: "aside", NetworkId: test.daemon.networkId, Reason: sidecar.SidecarKeptStorageStartOver, OldSidecarId: asideId, CanUse: true, KeptAtMs: 3},
	}
	refusal, deletes := error(sidecar.ErrSidecarKeptStorageShared), []testRemoteDaemonRequest{}
	func() {
		test.daemon.stateLock.Lock()
		defer test.daemon.stateLock.Unlock()
		test.daemon.keptDevices = []sidecar.DaemonKeptDevice{{SidecarId: asideId, Opens: true, SetAside: true}, {SidecarId: oldId, CodeOpens: true}}
		answer := test.daemon.answer
		test.daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
			switch request.Method {
			case sidecarControlMethodStorageKept:
				return &sidecarControlStorageKept{Kept: kept}, nil, true
			case sidecarControlMethodStorageKeptDelete:
				deletes = append(deletes, request)
				if refusal != nil {
					return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: refusal.Error()}, true
				}
				kept = kept[:2]
				return struct{}{}, nil, true
			}
			return answer(request)
		}
	}()
	view := test.hold.OpenKeptStorageViewController()
	defer view.Close()
	view.Start()
	rows := func(what string, is func(rows []*SidecarKeptStorageRow) bool) []*SidecarKeptStorageRow {
		t.Helper()
		found := []*SidecarKeptStorageRow{}
		test.eventually(what, func() bool {
			found = view.GetSnapshot().Rows.getAll()
			return is(found)
		})
		return found
	}
	shown := rows("three storages", func(rows []*SidecarKeptStorageRow) bool { return len(rows) == 3 })
	connect.AssertEqual(t, *shown[0], SidecarKeptStorageRow{
		Key: "aside", ReasonId: SidecarKeptStorageStartOver, KeptAtMillis: 3, CanUse: true, OldSidecarId: asideId.String(), SetAside: true, CanDelete: true,
	})
	connect.AssertEqual(t, *shown[1], SidecarKeptStorageRow{
		Key: "old", ReasonId: SidecarKeptStorageStartOver, KeptAtMillis: 2, ByteCount: 20, CanUse: true, OldSidecarId: oldId.String(), CanDelete: true,
	})
	connect.AssertEqual(t, *shown[2], SidecarKeptStorageRow{Key: leftId.String(), ReasonId: SidecarKeptStorageSignOut, KeptAtMillis: 1, ByteCount: 10, CanDelete: true})

	// others use it, so it stays and the row says so
	view.Delete("aside")
	rows("the refusal", func(rows []*SidecarKeptStorageRow) bool {
		return len(rows) == 3 && !rows[0].Deleting && rows[0].ErrorId == SidecarKeptStorageShared
	})
	func() {
		test.daemon.stateLock.Lock()
		defer test.daemon.stateLock.Unlock()
		refusal = nil
	}()
	view.Delete("aside")
	rows("the deletion", func(rows []*SidecarKeptStorageRow) bool { return len(rows) == 2 && rows[0].Key == "old" })
	test.daemon.stateLock.Lock()
	defer test.daemon.stateLock.Unlock()
	connect.AssertEqual(t, len(deletes), 2)
	for _, request := range deletes {
		connect.AssertEqual(t, request.UrConfirmed, true)
		connect.AssertEqual(t, string(request.Params), `{"key":"aside"}`)
	}
}

// The page of a kept device opens where no Sidecar is attached, and says what stands in the way.
func TestSidecarTakeBackPageOverTheDaemon(t *testing.T) {
	oldId := sidecar.NewId()
	var test *testingSidecarDaemon
	test = newTestingKeysLostDaemon(t, "", func(method string) (any, error) {
		// under the daemon's lock
		return &sidecar.DaemonKeychainTakeBackReply{NetworkId: test.daemon.networkId, SidecarId: oldId, State: "online"}, nil
	})
	set := func(change func()) {
		test.daemon.stateLock.Lock()
		defer test.daemon.stateLock.Unlock()
		change()
	}
	set(func() {
		test.daemon.keptDevices = []sidecar.DaemonKeptDevice{{SidecarId: oldId, RetainedAtMillis: 1000, Opens: true, SetAside: true}}
		test.daemon.takeBackState = sidecar.SidecarTakeBackShared
	})
	view := test.hold.OpenTakeBackViewController()
	defer view.Close()
	view.Choose(oldId.String())
	view.Start()
	until := func(what string, is func(snapshot *SidecarTakeBackSnapshot) bool) *SidecarTakeBackSnapshot {
		t.Helper()
		test.eventually(what, func() bool { return is(view.GetSnapshot()) })
		return view.GetSnapshot()
	}
	snapshot := until("what stands in the way", func(snapshot *SidecarTakeBackSnapshot) bool { return snapshot.RefusalId == SidecarCodeTakeBackShared })
	connect.AssertEqual(t, []bool{snapshot.CanTakeBack, snapshot.NeedsNothing}, []bool{false, true})
	set(func() { test.daemon.takeBackState = "" })
	view.Refresh()
	until("the button", func(snapshot *SidecarTakeBackSnapshot) bool { return snapshot.CanTakeBack })
	test.until("what is kept", func(snapshot *SidecarDaemonSnapshot) bool {
		return snapshot.TakeBackOpens && snapshot.TakeBackRefusal == ""
	})
	view.TakeBack()
	until("the old device", func(snapshot *SidecarTakeBackSnapshot) bool { return snapshot.StateId == SidecarTakeBackReturned })
	calls := test.keysLostCalls()
	connect.AssertEqual(t, len(calls), 1)
	connect.AssertEqual(t, strings.Contains(string(calls[0].Params), `"old_sidecar_id":"`+oldId.String()+`"`), true)
}
