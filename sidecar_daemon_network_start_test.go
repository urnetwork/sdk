//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !windows

package sdk

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A hold over a paired daemon that says how its network's start stands. The daemon takes a pairing, which ends the
// start, unless it refuses.
type testingStartingDaemon struct {
	*testingSidecarDaemon
	device *testRemoteDeviceApi
	// both under the daemon's stateLock
	networkStart string
	refuse       bool
	// what a pairing leaves
	after string
	// see passes
	passed atomic.Int64
}

func newTestingStartingDaemon(t *testing.T, networkStart string) *testingStartingDaemon {
	t.Helper()
	daemon := newTestRemoteDaemon(t, testRemoteSocketPath(t))
	device := newTestBoundRemoteDeviceApi(t, daemon)
	test := newTestingSidecarDaemon(t, device.api, nil)
	daemon.networkId = test.daemon.networkId
	test.daemon = daemon
	test.hold.dial = sidecarDaemonSocketDial(daemon.socketPath, testRemoteDaemonVersion)
	self := &testingStartingDaemon{testingSidecarDaemon: test, device: device, networkStart: networkStart, after: SidecarDaemonNetworkStartStarted}
	daemon.set("online", "", 1)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodStatus:
			return map[string]any{"state": daemon.state, "generation": daemon.generation, "networks": []map[string]any{{
				"network_id": daemon.networkId, "sidecar_id": daemon.sidecarId, "state": daemon.state, "generation": daemon.generation,
				"network_start": self.networkStart,
			}}}, nil, true
		case sidecar.DaemonMethodPair:
			if self.refuse {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "no"}, true
			}
			self.networkStart = self.after
			return nil, nil, false
		}
		return testingEmptyEvents(request)
	}
	return self
}

func (self *testingStartingDaemon) setNetworkStart(networkStart string) {
	self.daemon.stateLock.Lock()
	defer self.daemon.stateLock.Unlock()
	self.networkStart = networkStart
}

func (self *testingStartingDaemon) untilNetworkStart(networkStart string) *SidecarDaemonSnapshot {
	self.t.Helper()
	return self.until("the start "+networkStart, func(snapshot *SidecarDaemonSnapshot) bool {
		return snapshot.State == SidecarDaemonStateReady && snapshot.NetworkStart == networkStart && snapshot.Busy == ""
	})
}

// Has the hold look count times more, one after the other.
func (self *testingStartingDaemon) looks(count int) {
	self.t.Helper()
	seen := func() int {
		loud, quiet := self.daemon.loudAndQuiet(sidecarControlMethodStatus)
		return loud + quiet
	}
	for range count {
		before := seen()
		self.hold.lookNow()
		self.eventually("another look", func() bool { return before < seen() })
	}
}

// Has the hold's clock go on by wait, on top of the time that passes.
func (self *testingStartingDaemon) passes(wait time.Duration) {
	self.passed.Add(int64(wait))
}

// What the daemon says of the network's start is in the snapshot beside a Sidecar, which a page needs to start it, and
// nothing is paired for it. Without this person's Sidecar nothing is said.
func TestSidecarDaemonShowsTheNetworkStart(t *testing.T) {
	test := newTestingStartingDaemon(t, "")
	defer test.close()
	test.hold.now = func() time.Time { return time.Now().Add(time.Duration(test.passed.Load())) }
	test.daemon.start()
	test.hold.start()
	for _, networkStart := range []string{"", SidecarDaemonNetworkStartAbsent, SidecarDaemonNetworkStartAsked, SidecarDaemonNetworkStartStarted} {
		test.setNetworkStart(networkStart)
		test.hold.lookNow()
		if test.untilNetworkStart(networkStart); test.hold.GetSidecar() == nil {
			t.Fatalf("no Sidecar at %q", networkStart)
		}
		test.looks(2)
	}
	if minted := test.device.minted(); len(minted) != 0 {
		t.Fatalf("%d clients were minted that nobody asked for", len(minted))
	}

	// not right after a start, where a daemon that isn't paired is waited for
	test.passes(test.hold.tuning.IdentityTimeout)
	test.daemon.set("unenrolled", "", 0)
	test.hold.lookNow()
	if snapshot := test.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair); snapshot.NetworkStart != "" {
		t.Fatalf("not paired: %+v", snapshot)
	}
	test.daemon.setMember(sidecar.NewId().String())
	test.daemon.set("online", "", 1)
	test.hold.lookNow()
	if snapshot := test.untilReason(SidecarDaemonReasonOtherSignIn, ""); snapshot.NetworkStart != "" {
		t.Fatalf("another person's: %+v", snapshot)
	}
}

// A start this computer made ends with one pairing that nobody presses, seen without an event, and the Sidecar stays.
func TestSidecarDaemonPairsAgainAfterAStart(t *testing.T) {
	test := newTestingStartingDaemon(t, SidecarDaemonNetworkStartAsked)
	defer test.close()
	test.daemon.start()
	test.hold.start()
	before := test.untilNetworkStart(SidecarDaemonNetworkStartAsked)
	owner := test.hold.GetSidecar()
	test.setNetworkStart(SidecarDaemonNetworkStartReturn)
	after := test.untilNetworkStart(SidecarDaemonNetworkStartStarted)
	if after.ActionError != "" || after.Generation != before.Generation || test.hold.GetSidecar() != owner {
		t.Fatalf("paired again: %+v, was %+v", after, before)
	}
	test.hold.Retry()
	test.looks(2)
	if minted := test.device.minted(); len(minted) != 1 || !slices.Equal(test.daemon.paired(), minted) {
		t.Fatalf("minted %d, paired %d", len(minted), len(test.daemon.paired()))
	}
}

// The Sidecar of the page that starts the network stays while the daemon's client is replaced, which the daemon tells as
// not paired for a moment, and also where the start's end is told before the new client runs. It doesn't stay over a
// daemon that keeps saying so.
func TestSidecarDaemonStaysWhileAStartReplacesTheClient(t *testing.T) {
	test := newTestingStartingDaemon(t, SidecarDaemonNetworkStartAbsent)
	defer test.close()
	now := time.Now()
	clock := sync.Mutex{}
	test.hold.now = func() time.Time {
		clock.Lock()
		defer clock.Unlock()
		return now
	}
	// no pairing of the hold's own ends the start here
	test.hold.tuning.ReturnMaxCount = 0
	test.daemon.start()
	test.hold.start()
	before := test.untilNetworkStart(SidecarDaemonNetworkStartAbsent)
	owner := test.hold.GetSidecar()
	stays := func(moment string) {
		t.Helper()
		if snapshot := test.hold.GetSnapshot(); test.hold.GetSidecar() != owner || snapshot.Generation != before.Generation || snapshot.State != SidecarDaemonStateReady {
			t.Fatalf("%s: %+v", moment, snapshot)
		}
	}
	for _, step := range []struct{ during, after string }{
		{SidecarDaemonNetworkStartAsked, SidecarDaemonNetworkStartAsked},
		{SidecarDaemonNetworkStartReturn, SidecarDaemonNetworkStartReturn},
		{SidecarDaemonNetworkStartStarted, SidecarDaemonNetworkStartStarted},
	} {
		test.setNetworkStart(step.during)
		test.daemon.set("unenrolled", "refused", 1)
		test.looks(2)
		stays("not paired at " + step.during)
		// the server refused the old client first, and with it went the enrollment
		test.daemon.set("unenrolled", "refused", 0)
		test.looks(2)
		stays("not enrolled at " + step.during)
		test.daemon.set("online", "", 2)
		test.setNetworkStart(step.after)
		test.hold.lookNow()
		test.untilNetworkStart(step.after)
		stays("paired at " + step.after)
	}
	pass := func(wait time.Duration) {
		clock.Lock()
		defer clock.Unlock()
		now = now.Add(wait)
	}

	// a look read the start's end before the server refused the old client
	test.daemon.set("unenrolled", "refused", 0)
	test.looks(2)
	stays("not enrolled once the end was read")
	test.daemon.set("online", "", 3)
	test.hold.lookNow()
	test.untilNetworkStart(SidecarDaemonNetworkStartStarted)
	stays("paired once the end was read")

	test.setNetworkStart(SidecarDaemonNetworkStartAsked)
	test.hold.lookNow()
	test.untilNetworkStart(SidecarDaemonNetworkStartAsked)
	test.daemon.set("unenrolled", "refused", 2)
	test.looks(2)
	stays("not paired at last")
	pass(test.hold.tuning.IdentityTimeout)
	test.hold.lookNow()
	test.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)

	// long after a start a daemon that isn't paired is taken at its word
	test.daemon.set("online", "", 4)
	test.setNetworkStart(SidecarDaemonNetworkStartStarted)
	test.hold.lookNow()
	test.untilNetworkStart(SidecarDaemonNetworkStartStarted)
	pass(test.hold.tuning.IdentityTimeout)
	test.daemon.set("unenrolled", "refused", 4)
	test.hold.lookNow()
	test.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)
}

// Each start that the server refuses ends with a pairing of its own, however often the person asks again.
func TestSidecarDaemonPairsAgainAfterEveryRefusedStart(t *testing.T) {
	test := newTestingStartingDaemon(t, SidecarDaemonNetworkStartAbsent)
	defer test.close()
	test.after = SidecarDaemonNetworkStartAbsent
	test.daemon.start()
	test.hold.start()
	starts := test.hold.tuning.ReturnMaxCount + 2
	for i := range starts {
		test.untilNetworkStart(SidecarDaemonNetworkStartAbsent)
		test.setNetworkStart(SidecarDaemonNetworkStartReturn)
		test.hold.lookNow()
		test.eventually("the pairing", func() bool { return len(test.daemon.paired()) == i+1 })
	}
	if snapshot := test.untilNetworkStart(SidecarDaemonNetworkStartAbsent); snapshot.ActionError != "" || snapshot.Generation != 1 {
		t.Fatalf("after %d refused starts: %+v", starts, snapshot)
	}
	test.looks(2)
	if minted := test.device.minted(); len(minted) != starts {
		t.Fatalf("%d clients for %d starts", len(minted), starts)
	}
}

// A daemon that takes no pairing after a start gets no more clients than ReturnMaxCount, each removed again, until the
// person presses Retry. The pages stay usable meanwhile.
func TestSidecarDaemonPairingsAfterAStartAreBounded(t *testing.T) {
	test := newTestingStartingDaemon(t, SidecarDaemonNetworkStartReturn)
	defer test.close()
	test.refuse = true
	test.hold.tuning.ReturnInterval = time.Millisecond
	most := test.hold.tuning.ReturnMaxCount
	refused := func(count int) {
		t.Helper()
		test.eventually("the refused pairings", func() bool {
			return len(test.device.minted()) == count && test.hold.GetSnapshot().Busy == ""
		})
		test.looks(3)
		snapshot := test.hold.GetSnapshot()
		if len(test.device.minted()) != count || snapshot.State != SidecarDaemonStateReady || snapshot.ActionError != SidecarDaemonErrorPairRefused || test.hold.GetSidecar() == nil {
			t.Fatalf("%d clients, not %d: %+v", len(test.device.minted()), count, snapshot)
		}
		removed := 0
		for _, path := range test.device.seenPaths() {
			if path == "/network/remove-client" {
				removed++
			}
		}
		if removed != count {
			t.Fatalf("%d of %d clients were removed", removed, count)
		}
	}
	test.daemon.start()
	test.hold.start()
	refused(most)
	test.hold.Retry()
	refused(2 * most)
}

// Two pairings after a start are ReturnInterval apart, whatever wakes the hold between them.
func TestSidecarDaemonPairingsAfterAStartRest(t *testing.T) {
	test := newTestingStartingDaemon(t, SidecarDaemonNetworkStartReturn)
	defer test.close()
	test.refuse = true
	test.hold.tuning.ReturnInterval = time.Hour
	test.daemon.start()
	test.hold.start()
	test.until("the refusal", func(snapshot *SidecarDaemonSnapshot) bool {
		return snapshot.ActionError == SidecarDaemonErrorPairRefused
	})
	test.looks(5)
	if minted := test.device.minted(); len(minted) != 1 {
		t.Fatalf("%d clients within the interval", len(minted))
	}
}

// An event that says only that a start, or what is lost with this computer, is another one now: whoever hears it finds
// the daemon's new row.
func TestSidecarRemoteReadsTheRowAnEventMeans(t *testing.T) {
	test := newTestingStartingDaemon(t, SidecarDaemonNetworkStartAbsent)
	// the hold never starts here, so it has no loop to wait for
	defer test.hold.Close()
	test.daemon.start()
	rows := []sidecarControlNetworkStatus{}
	var backend *sidecarRemoteBackend
	backend = newSidecarRemoteBackend(t.Context(), sidecarDaemonSocketDial(test.daemon.socketPath, testRemoteDaemonVersion), defaultSidecarRemoteSettings(), nil,
		func(event *sidecarControlEvent, fresh bool) {
			row, ok := backend.networkRow()
			if !ok {
				t.Errorf("no row at %s", event.Kind)
			}
			rows = append(rows, row)
		})
	defer backend.close()
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	if _, ok := backend.networkRow(); ok {
		t.Fatal("a row before any status")
	}
	if err := backend.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	networkId, sidecarId := newId(connect.Id(test.daemon.networkId)), newId(connect.Id(test.daemon.sidecarId))
	for i, kind := range []string{sidecarControlEventKindNetworkStart, sidecarControlEventKindOnlyDevice} {
		start := []string{SidecarDaemonNetworkStartAsked, SidecarDaemonNetworkStartStarted}[i]
		test.setNetworkStart(start)
		backend.applyEvents([]*sidecarControlEvent{{Kind: kind, NetworkId: networkId, OriginSidecarId: sidecarId, Generation: 1}})
		if len(rows) != i+1 || rows[i].NetworkStart != start {
			t.Fatalf("%s told %+v, want %s", kind, rows, start)
		}
	}
}
