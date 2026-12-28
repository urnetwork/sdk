//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

// While the requests can't be read in time, as when a device catches up with a record hundreds of runs write to, the
// list keeps the authority items and the requests it read whole before, and says that more may wait. A decision on one
// it can't check signs nothing and may be tried again; one decided here meanwhile is gone.
func TestPendingSaysThatItsRequestsAreUnread(t *testing.T) {
	world := newTestSidecarWorld(t)
	local := world.open(t)
	backend := &testApprovalsBackend{}
	settings := defaultSidecarApprovalsSettings()
	settings.PendingRefreshInterval = 0
	local.stateLock.Lock()
	local.approvalsBackend, local.approvalsSettings = backend, settings
	local.stateLock.Unlock()
	approvals := local.GetApprovals()
	item := func(kind string, source sidecarApprovalSource) *SidecarApprovalItem {
		return &SidecarApprovalItem{ApprovalId: NewId(), Kind: kind, source: source,
			Decisions: newSidecarDecisionList([]string{SidecarDecisionApprove, SidecarDecisionDeny})}
	}
	admission := item(SidecarApprovalKindAdmission, sidecarApprovalSourceAuthority)
	first, second := item(SidecarApprovalKindRequest, sidecarApprovalSourceRequest), item(SidecarApprovalKindRequest, sidecarApprovalSourceRequest)
	// what a decision on each names as shown
	first.RequestSha256, second.RequestSha256 = testShownSha256, testShownSha256
	access := item(SidecarApprovalKindAccessRequest, sidecarApprovalSourceAccess)
	unread := func(sources ...sidecarApprovalSource) {
		backend.stateLock.Lock()
		defer backend.stateLock.Unlock()
		backend.unread = sources
	}
	// the ids listed, in order
	listed := func(want ...*SidecarApprovalItem) {
		t.Helper()
		pending := approvals.GetPending()
		if pending == nil || pending.Len() != len(want) {
			t.Fatalf("%d items wanted: %+v", len(want), pending)
		}
		for i, each := range want {
			if pending.Get(i).ApprovalId.Cmp(each.ApprovalId) != 0 {
				t.Fatalf("item %d: %+v", i, pending.Get(i))
			}
		}
	}

	// never read yet: the authority items alone, and the app knows that this is not all
	backend.set(admission, first, second, access)
	unread(sidecarApprovalSourceRequest, sidecarApprovalSourceAccess)
	listed(admission)
	if !approvals.GetPendingUnread() {
		t.Fatal("a list without its requests reads as whole")
	}

	unread()
	listed(admission, first, second, access)
	if approvals.GetPendingUnread() {
		t.Fatal("a whole list reads as one that lacks requests")
	}

	// the requests can't be read: those read before stand, in their place before the access request
	unread(sidecarApprovalSourceRequest)
	listed(admission, first, second, access)
	if !approvals.GetPendingUnread() {
		t.Fatal("requests of an earlier read stand as the newest")
	}
	if result := testRequestDecide(t, approvals, sidecar.Id(first.ApprovalId.id), SidecarDecisionApprove); result.Ok || result.Code != SidecarCodeUnavailable {
		t.Fatalf("a decision on a request that can't be read: %+v", result)
	}
	backend.stateLock.Lock()
	decided := len(backend.decided)
	backend.stateLock.Unlock()
	if decided != 0 {
		t.Fatal("a request that could not be read was decided")
	}

	unread()
	if result := testRequestDecide(t, approvals, sidecar.Id(first.ApprovalId.id), SidecarDecisionApprove); !result.Ok {
		t.Fatalf("the same decision once the request was read: %+v", result)
	}
	unread(sidecarApprovalSourceRequest)
	listed(admission, second, access)

	// a read that came through settles it: another device answered the second meanwhile
	unread()
	backend.set(admission, access)
	listed(admission, access)
	unread(sidecarApprovalSourceRequest)
	listed(admission, access)

	// an app paired with another network lists nothing it read of the one before, however long this one can't be read
	unread()
	listed(admission, access)
	backend.set(admission)
	backend.stateLock.Lock()
	backend.of = sidecarApprovalsReader{network: NewId().String()}
	backend.stateLock.Unlock()
	unread(sidecarApprovalSourceRequest, sidecarApprovalSourceAccess)
	listed(admission)
	if !approvals.GetPendingUnread() {
		t.Fatal("the other network's requests read as none")
	}

	// so does one that logged out and came back as another device of the same network
	unread()
	backend.set(admission, access)
	backend.stateLock.Lock()
	backend.of.sidecarId = NewId().String()
	backend.stateLock.Unlock()
	listed(admission, access)
	backend.stateLock.Lock()
	backend.of.sidecarId = ""
	backend.stateLock.Unlock()
	unread(sidecarApprovalSourceRequest, sidecarApprovalSourceAccess)
	listed(admission, access)
	backend.stateLock.Lock()
	backend.of.sidecarId = NewId().String()
	backend.stateLock.Unlock()
	listed(admission)

	// a read the pairing cut in two is made again, and lists nothing where another pairing cuts that one too
	unread()
	backend.set(admission, access)
	paired := func(again func()) func() {
		return func() {
			backend.of, backend.items = sidecarApprovalsReader{network: NewId().String()}, []*SidecarApprovalItem{admission}
			backend.midRead = again
		}
	}
	backend.stateLock.Lock()
	backend.midRead = paired(nil)
	backend.stateLock.Unlock()
	listed(admission)
	backend.stateLock.Lock()
	backend.midRead = paired(paired(nil))
	backend.stateLock.Unlock()
	if pending := approvals.GetPending(); pending != nil {
		t.Fatalf("a read of two networks: %+v", pending)
	}
	listed(admission)
}

// A listener's app shows the list it heard last. Once the app is paired with another network, whose requests can't be read
// yet, as before its device is admitted, that list is not to stand: it hears an empty one that says it is not whole.
func TestPendingListenerDropsAnotherNetworksList(t *testing.T) {
	world := newTestSidecarWorld(t)
	local := world.open(t)
	backend := &testApprovalsBackend{of: sidecarApprovalsReader{network: NewId().String(), sidecarId: NewId().String()}}
	settings := defaultSidecarApprovalsSettings()
	settings.PendingRefreshInterval, settings.UnreadRetryInterval = 0, time.Millisecond
	local.stateLock.Lock()
	local.approvalsBackend, local.approvalsSettings = backend, settings
	local.stateLock.Unlock()
	item := &SidecarApprovalItem{ApprovalId: NewId(), Kind: SidecarApprovalKindRequest, source: sidecarApprovalSourceRequest,
		Decisions: newSidecarDecisionList([]string{SidecarDecisionDeny})}
	backend.set(item)
	listener := &testApprovalsListener{lists: make(chan *SidecarApprovalList, 1024)}
	approvals := local.GetApprovals()
	sub := approvals.AddPendingListener(listener)
	defer sub.Close()
	listener.next(t, 1)
	if approvals.GetPendingUnread() {
		t.Fatal("a whole list reads as one that lacks requests")
	}

	backend.stateLock.Lock()
	backend.of, backend.err = sidecarApprovalsReader{network: NewId().String()}, sidecar.ErrSidecarActNoAuthority
	backend.stateLock.Unlock()
	approvals.wakeListeners()
	listener.next(t, 0)
	if !approvals.GetPendingUnread() {
		t.Fatal("the other network's requests read as none")
	}

	// and hears its own as soon as they read, with nobody waking the reader
	backend.stateLock.Lock()
	backend.err = nil
	backend.stateLock.Unlock()
	listener.next(t, 1)

	// a pairing as a list is handed on leaves that list the network's it was read of. The wake after it waits for the
	// pairing: the Sidecar's own events wake the reader too, so a list heard alone may be of a read before it
	paired := make(chan struct{})
	backend.stateLock.Lock()
	backend.afterRead = func() {
		backend.of, backend.err = sidecarApprovalsReader{network: NewId().String()}, sidecar.ErrSidecarActNoAuthority
		close(paired)
	}
	backend.stateLock.Unlock()
	approvals.wakeListeners()
	select {
	case <-paired:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the reader never read again")
	}
	listener.next(t, 1)
	approvals.wakeListeners()
	listener.next(t, 0)

	// and a device whose identity became known as it read is told from the one that logs in after it. That login comes as
	// the same read ends: one that an event asks for in between would know the first device from its start
	backend.stateLock.Lock()
	first := backend.of.network
	backend.err = nil
	backend.midRead = func() {
		backend.of.sidecarId, backend.midRead = NewId().String(), nil
	}
	backend.afterRead = func() {
		backend.of, backend.err = sidecarApprovalsReader{network: first, sidecarId: NewId().String()}, sidecar.ErrSidecarActNoAuthority
	}
	backend.stateLock.Unlock()
	listener.next(t, 1)
	approvals.wakeListeners()
	listener.next(t, 0)
}

// An app whose daemon ur paired follows the network of the daemon's status, and its approvals with it.
func TestApprovalsReaderFollowsAnUnpairedDaemon(t *testing.T) {
	first, second, sidecarId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	backend := &sidecarRemoteBackend{}
	of := func(networkId sidecar.Id) sidecarApprovalsReader {
		backend.stateLock.Lock()
		defer backend.stateLock.Unlock()
		backend.statusFirstNetwork.NetworkId, backend.status.sidecarId = newId([16]byte(networkId)), newId([16]byte(sidecarId))
		return sidecarApprovalsReader{network: networkId.String(), sidecarId: sidecarId.String()}
	}
	approvals := &sidecarApprovalsRemoteBackend{remote: backend}
	if approvals.reader() != (sidecarApprovalsReader{}) {
		t.Errorf("before a status: %+v", approvals.reader())
	}
	for _, networkId := range []sidecar.Id{first, second} {
		if want := of(networkId); approvals.reader() != want || approvals.network() != "" {
			t.Errorf("the daemon's own network: %+v, and calls name %q", approvals.reader(), approvals.network())
		}
	}
	if !(sidecarApprovalsReader{network: first.String()}).movedTo(approvals.reader()) {
		t.Error("another network of the daemon's reads as the same")
	}

	// an app that paired itself follows the network it bound, whichever the daemon names first
	backend.stateLock.Lock()
	backend.networkId = newId([16]byte(first))
	backend.stateLock.Unlock()
	if network := approvals.reader().network; network != first.String() || approvals.network() != network {
		t.Errorf("the network the app bound: %q, and calls name %q", network, approvals.network())
	}
}

// A listener hears the list again by itself, soon after one that lacked requests. No event of a core and no refresh wakes
// the reader here, and the clock is the bubble's, so what brings the second list is the wait after the first alone.
func TestPendingListenerReadsAgainAfterAnUnreadList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		settings := defaultSidecarApprovalsSettings()
		settings.PendingRefreshInterval, settings.UnreadRetryInterval = 0, 2*time.Second
		backend := &testApprovalsBackend{unread: []sidecarApprovalSource{sidecarApprovalSourceRequest}}
		backend.set(&SidecarApprovalItem{ApprovalId: NewId(), Kind: SidecarApprovalKindRequest, source: sidecarApprovalSourceRequest,
			Decisions: newSidecarDecisionList([]string{SidecarDecisionDeny})})
		approvals := newSidecarApprovals(t.Context(), backend, settings, nil)
		defer approvals.close()
		listener := &testApprovalsListener{lists: make(chan *SidecarApprovalList, 64)}
		defer approvals.AddPendingListener(listener).Close()
		listener.next(t, 0)
		// the reader waits before what its next read finds changes
		synctest.Wait()
		heard := time.Now()
		backend.stateLock.Lock()
		backend.unread = nil
		backend.stateLock.Unlock()
		listener.next(t, 1)
		if waited := time.Since(heard); waited != settings.UnreadRetryInterval {
			t.Errorf("the list was read again after %s, not %s", waited, settings.UnreadRetryInterval)
		}
	})
}

// A phone reads its requests from its own log. While that log can't be read the list keeps its authority items, and says
// that requests may wait, never that there are none; a device that reads no record has none, which is a whole answer.
func TestPendingUnreadFromTheDevicesOwnLog(t *testing.T) {
	local, authority, log := newTestRequestPhone(t, nil)
	approvals := local.GetApprovals()
	admissionId, _ := openTestAdmission(t, local, authority)
	requestId := newId([16]byte(log.file(t, sidecar.NewId(), authority.memberId, "192.0.2.1", false).ApprovalId()))
	for step, want := range []struct {
		log    error
		ids    []*Id
		unread bool
	}{
		{errors.New("the log has not arrived"), []*Id{admissionId}, true},
		{nil, []*Id{admissionId, requestId}, false},
		{errors.New("the log has not arrived"), []*Id{admissionId, requestId}, true},
		{sidecar.ErrRecordNotReader, []*Id{admissionId}, false},
	} {
		log.fail(want.log)
		pending := approvals.GetPending()
		if pending == nil {
			t.Fatalf("read %d answered nothing", step)
		}
		ids := []*Id{}
		for _, item := range pending.getAll() {
			ids = append(ids, item.ApprovalId)
		}
		if !slices.EqualFunc(ids, want.ids, func(id *Id, wanted *Id) bool { return id.Cmp(wanted) == 0 }) || approvals.GetPendingUnread() != want.unread {
			t.Errorf("read %d: %v, unread %t; want %v, %t", step, ids, approvals.GetPendingUnread(), want.ids, want.unread)
		}
	}
}

// Notes when each read began, on the clock of the test's bubble.
type testTimedApprovalsBackend struct {
	testApprovalsBackend
	began chan time.Time
}

func (self *testTimedApprovalsBackend) pending(ctx context.Context, preview bool) (*sidecarApprovalsPending, error) {
	self.began <- time.Now()
	return self.testApprovalsBackend.pending(ctx, preview)
}

// While a source stays unread the listeners' reader asks again ever later, each wait twice the one before, so an app left
// open beside a daemon that cannot read does not keep asking it; a read that is whole again sets the wait back.
func TestPendingListenerAsksEverLaterWhileASourceStaysUnread(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		settings := defaultSidecarApprovalsSettings()
		settings.UnreadRetryInterval, settings.PendingRefreshInterval = 2*time.Second, time.Minute
		backend := &testTimedApprovalsBackend{began: make(chan time.Time, 64)}
		unread := func(sources ...sidecarApprovalSource) {
			backend.stateLock.Lock()
			defer backend.stateLock.Unlock()
			backend.unread = sources
		}
		unread(sidecarApprovalSourceRequest)
		started := time.Now()
		approvals := newSidecarApprovals(t.Context(), backend, settings, nil)
		defer approvals.close()
		listener := &testApprovalsListener{lists: make(chan *SidecarApprovalList, 64)}
		defer approvals.AddPendingListener(listener).Close()
		// the seconds after started at which the next count reads began
		next := func(count int) []int {
			seconds := []int{}
			for range count {
				seconds = append(seconds, int((<-backend.began).Sub(started)/time.Second))
			}
			return seconds
		}
		if reads := next(5); !slices.Equal(reads, []int{0, 2, 6, 14, 30}) {
			t.Fatalf("the reads while a source stays unread began after %v s", reads)
		}
		// the read at 30 s is over before what the next one finds changes
		synctest.Wait()
		unread()
		if reads := next(1); !slices.Equal(reads, []int{60}) {
			t.Fatalf("the refresh's own read began after %v s", reads)
		}
		synctest.Wait()
		unread(sidecarApprovalSourceRequest)
		if reads := next(4); !slices.Equal(reads, []int{120, 122, 126, 134}) {
			t.Fatalf("the reads once a source is unread again began after %v s", reads)
		}
	})
}

// A desktop whose daemon could not read its requests lists the authority items and says so; a daemon without a record
// has none, which is a whole answer.
func TestPendingUnreadThroughTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	authorityId, requestId := sidecar.NewId(), sidecar.NewId()
	states := []string{"unread", "read", "unread", "no record"}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodApprovalsList:
			return map[string]any{"items": []map[string]any{{"approval_id": authorityId, "kind": "admission", "decisions": []string{"approve", "deny"}}}}, nil, true
		case sidecarControlMethodApprovalsAppRequests:
			state := states[0]
			states = states[1:]
			switch state {
			case "unread":
				return map[string]any{"items": []map[string]any{}, "unread": true}, nil, true
			case "read":
				return map[string]any{"items": []map[string]any{{"approval_id": requestId, "entry_id": sidecar.NewId(), "sidecar_id": sidecar.NewId(),
					"kind": "dns_set", "text": "request: dns_set", "channel": "device", "decisions": []string{"approve", "deny"}}}}, nil, true
			}
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "no record"}, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	approvals := remote.GetApprovals()
	for step, want := range []struct {
		ids    []sidecar.Id
		unread bool
	}{
		{[]sidecar.Id{authorityId}, true},
		{[]sidecar.Id{authorityId, requestId}, false},
		{[]sidecar.Id{authorityId, requestId}, true},
		{[]sidecar.Id{authorityId}, false},
	} {
		ids := []sidecar.Id{}
		pending := approvals.GetPending()
		if pending == nil {
			t.Fatalf("read %d answered nothing", step)
		}
		for _, item := range pending.getAll() {
			ids = append(ids, sidecar.Id(item.ApprovalId.id))
		}
		if !slices.Equal(ids, want.ids) || approvals.GetPendingUnread() != want.unread {
			t.Errorf("read %d: %v, unread %t; want %v, %t", step, ids, approvals.GetPendingUnread(), want.ids, want.unread)
		}
	}
}
