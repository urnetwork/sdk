//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_indexer_view_controller_test.go -- the mail indexer's screen
// against devices of the test's own: that nothing offers a second one, that an
// act is of the review that was shown and is made once, and that what is not
// known is never said.

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

const (
	testIndexerEnclave = "44444444-4444-4444-4444-444444444444"
	testIndexerDevice  = "55555555-5555-5555-5555-555555555555"
	testIndexerMember  = "66666666-6666-6666-6666-666666666666"
)

type testMailIndexer struct {
	*testMailbox
	status     *sidecarDeskStatus
	statusErr  error
	allowed    bool
	own        bool
	seller     bool
	allowErr   error
	store      *sidecarDeskStore
	storeErr   error
	machines   []*sidecarDeskMachine
	machineErr error
	reserves   []*sidecarDeskReserve
	reserveErr error
	search     []*sidecarDeskSearchIndexer
	// changes a review on its way
	reviewed func(review *sidecarDeskIndexerReview)
	writeErr error
	unfunded bool
	waiting  time.Duration
	// its settings, nil for the apps' own
	settings *sidecarMailIndexerSettings

	statusReads  int
	machineReads int
	reviews      int
	writes       []string
}

func newTestMailIndexer(indexer string) *testMailIndexer {
	return &testMailIndexer{
		testMailbox: newTestMailbox(0),
		status:      &sidecarDeskStatus{enabled: true, receiving: true, serving: true, indexer: indexer},
		store:       &sidecarDeskStore{sidecarId: testIndexerDevice, name: "nas", freeBytes: 1 << 40},
		machines: []*sidecarDeskMachine{{
			enclaveId: testIndexerEnclave, name: "mail-indexer", state: "running", shape: "cpu-1", provider: "hippius",
			disclosure: "Hippius can read its memory.", hourNanoUsd: 6_000_000,
		}},
		reserves: []*sidecarDeskReserve{{enclaveId: testIndexerEnclave, periodEndMillis: 1000, renews: true, open: true}},
		search: []*sidecarDeskSearchIndexer{
			{sidecarId: testIndexerDevice, name: "nas", state: "online", own: true},
			{sidecarId: testIndexerEnclave, name: "mail-indexer", state: "elsewhere", memberId: testIndexerMember, member: "Ana"},
		},
	}
}

func (self *testMailIndexer) readStatus(ctx context.Context) (*sidecarDeskStatus, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.statusReads += 1
	return self.status, self.statusErr
}

func (self *testMailIndexer) canSetUpStore(ctx context.Context) (sidecarDeskStoreSetup, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return sidecarDeskStoreSetup{allowed: self.allowed, own: self.own, seller: self.seller}, self.allowErr
}

func (self *testMailIndexer) readStore(ctx context.Context) (*sidecarDeskStore, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.store, self.storeErr
}

func (self *testMailIndexer) readMachines(ctx context.Context) ([]*sidecarDeskMachine, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.machineReads += 1
	return self.machines, self.machineErr
}

func (self *testMailIndexer) readReserves(ctx context.Context) ([]*sidecarDeskReserve, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.reserves, self.reserveErr
}

func (self *testMailIndexer) readSearchIndexers(ctx context.Context) ([]*sidecarDeskSearchIndexer, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.search, nil
}

func (self *testMailIndexer) write(ctx context.Context, what string) error {
	self.lock.Lock()
	self.writes = append(self.writes, what)
	delay, err := self.waiting, self.writeErr
	self.lock.Unlock()
	if err := sidecarViewWait(ctx, delay); err != nil {
		return err
	}
	return err
}

func (self *testMailIndexer) setStore(ctx context.Context, sidecarId string) error {
	return self.write(ctx, "store "+sidecarId)
}

func (self *testMailIndexer) setReserve(ctx context.Context, enclaveId string, on bool) (bool, error) {
	return !self.unfunded, self.write(ctx, fmt.Sprintf("reserve %t", on))
}

func (self *testMailIndexer) allowSearch(ctx context.Context, memberId string, allow bool) error {
	return self.write(ctx, fmt.Sprintf("allow %s %t", memberId, allow))
}

func (self *testMailIndexer) reviewIndexer(ctx context.Context, act sidecarDeskIndexerAct) (*sidecarDeskIndexerReview, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.reviews += 1
	review := &sidecarDeskIndexerReview{act: act, name: act.name, provider: sidecar.EnclaveProviderCathedral, eligible: true, origin: fmt.Sprintf("review %d", self.reviews)}
	if self.reviewed != nil {
		self.reviewed(review)
	}
	return review, nil
}

func (self *testMailIndexer) confirmIndexer(ctx context.Context, review *sidecarDeskIndexerReview) error {
	return self.write(ctx, fmt.Sprintf("confirm %s %v", review.act.kind, review.origin))
}

// The screen on source, started.
func (self *testMailIndexer) start(ctx context.Context) *SidecarMailIndexerViewController {
	desk := newSidecarMailDesk(ctx, self, defaultSidecarMailDeskSettings())
	settings := self.settings
	if settings == nil {
		settings = defaultSidecarMailIndexerSettings()
	}
	view := newSidecarMailIndexerViewController(ctx, self, desk, settings)
	view.Start()
	sidecarViewWaitABit()
	return view
}

func sidecarViewWaitABit() {
	time.Sleep(time.Second)
}

func (self *testMailIndexer) made() []string {
	self.lock.Lock()
	defer self.lock.Unlock()
	return slices.Clone(self.writes)
}

func testIndexerOptions(snapshot *SidecarMailIndexerSnapshot) []string {
	ids := []string{}
	for _, option := range snapshot.Options.getAll() {
		ids = append(ids, option.Id)
	}
	return ids
}

// Only an answer that there is none offers one.
func TestMailIndexerIsOfferedOnlyWhereNoneStands(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailIndexer(SidecarMailIndexerNone)
		view := source.start(ctx)
		snapshot := view.GetSnapshot()
		if snapshot.Indexer != SidecarMailIndexerNone || snapshot.Ask != SidecarBurnerAskSetUp ||
			!slices.Equal(testIndexerOptions(snapshot), []string{SidecarMailIndexerCloud}) || snapshot.Store != nil {
			t.Fatalf("with none it offers %q (%+v)", testIndexerOptions(snapshot), snapshot)
		}

		source.do(func() { source.statusErr = &sidecarReadError{id: "MAIL_UNAVAILABLE"} })
		view.Refresh()
		sidecarViewWaitABit()
		snapshot = view.GetSnapshot()
		if snapshot.Indexer != SidecarMailIndexerUnknown || snapshot.Ask != SidecarBurnerAskNone || snapshot.Options.Len() != 0 || !snapshot.Read.CanRetry {
			t.Fatalf("not known it offers %q (%+v)", testIndexerOptions(snapshot), snapshot)
		}

		source.do(func() {
			source.statusErr = nil
			source.status = &sidecarDeskStatus{enabled: true, indexer: SidecarMailIndexerUnknown}
		})
		view.Refresh()
		sidecarViewWaitABit()
		if snapshot := view.GetSnapshot(); snapshot.Indexer != SidecarMailIndexerUnknown || snapshot.Options.Len() != 0 {
			t.Fatalf("told nothing it offers %q", testIndexerOptions(snapshot))
		}

		source.do(func() { source.status = &sidecarDeskStatus{enabled: true, indexer: SidecarMailIndexerStanding} })
		view.Refresh()
		sidecarViewWaitABit()
		snapshot = view.GetSnapshot()
		if snapshot.Indexer != SidecarMailIndexerStanding || snapshot.Options.Len() != 0 || snapshot.Machines.Len() != 1 || !snapshot.CanChange {
			t.Fatalf("standing it is %+v", snapshot)
		}
		view.Close()
	})
}

// While mail is off for the network the sheet says so, and who can turn it on, whatever else could not be read.
func TestMailIndexerSaysThatMailIsOff(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailIndexer(SidecarMailIndexerUnknown)
		source.status = &sidecarDeskStatus{off: true, turnedOff: true, indexer: SidecarMailIndexerUnknown}
		view := source.start(ctx)
		snapshot := view.GetSnapshot()
		if !snapshot.MailOff || snapshot.MailOffAsk != SidecarBurnerAskSetUp || !snapshot.MailTurnedOff || snapshot.Options.Len() != 0 {
			t.Fatalf("with mail off an Owner reads %+v", snapshot)
		}

		// a mailbox the network has not says the same, though the status could not be read
		book := *source.book
		book.unavailable = map[string]string{sidecarDeskPartAddresses: sidecarMailErrorNoMailbox}
		people := []*sidecarDeskPerson{}
		for _, person := range book.people {
			own := *person
			if own.me {
				own.role = "member"
			}
			people = append(people, &own)
		}
		book.people = people
		source.do(func() {
			source.book = &book
			source.status, source.statusErr = nil, &sidecarReadError{id: sidecarMailErrorNoMailbox}
		})
		view.Close()
		view = source.start(ctx)
		if snapshot := view.GetSnapshot(); !snapshot.MailOff || snapshot.MailOffAsk != SidecarBurnerAskAdmin || snapshot.MailTurnedOff {
			t.Fatalf("with mail off a member reads %+v", snapshot)
		}
		view.Close()

		source = newTestMailIndexer(SidecarMailIndexerUnknown)
		source.statusErr = &sidecarReadError{id: "MAIL_UNAVAILABLE"}
		view = source.start(ctx)
		if snapshot := view.GetSnapshot(); snapshot.MailOff {
			t.Fatalf("a status that can't be read says that mail is off: %+v", snapshot)
		}
		view.Close()
	})
}

// The ways a member, an Admin and a Community network's Owner have. Where the devices' files can't move to a computer yet,
// the core allows none, and a network that keeps its own storage is still told from one whose storage is URnetwork's: it's
// shown no seller, whose enclave has no disk for it.
func TestMailIndexerWays(t *testing.T) {
	for _, test := range []struct {
		name    string
		role    string
		mode    string
		allowed bool
		own     bool
		// a seller's enclave is switched on, which no app's is yet
		sellers bool
		ask     string
		// who can put a computer of the network's own there, where it needs one
		computerAsk string
		ways        []string
	}{
		{"an admin", "admin", sidecarDeskPlaceStore, false, false, false, SidecarBurnerAskSetUp, SidecarBurnerAskNone, []string{SidecarMailIndexerCloud}},
		{"an admin, once sellers have one", "admin", sidecarDeskPlaceStore, false, false, true, SidecarBurnerAskSetUp, SidecarBurnerAskNone,
			[]string{SidecarMailIndexerCloud, SidecarMailIndexerSellers}},
		// a computer in a cloud would receive none of these networks' mail
		{"an admin of a network with its own storage", "admin", sidecarDeskPlaceStore, false, true, true, SidecarBurnerAskSetUp, SidecarBurnerAskOwner, []string{}},
		{"an admin of one that has no mail yet", "admin", sidecarDeskPlaceOff, false, true, true, SidecarBurnerAskSetUp, SidecarBurnerAskOwner, []string{}},
		{"an owner whose files can't move yet", "owner", sidecarDeskPlaceStore, false, true, true, SidecarBurnerAskSetUp, SidecarBurnerAskSetUp,
			[]string{SidecarMailIndexerMove}},
		{"a member", "member", sidecarDeskPlaceStore, false, false, true, SidecarBurnerAskAdmin, SidecarBurnerAskNone, []string{}},
		{"a member of a network with its own storage", "member", sidecarDeskPlaceStore, false, true, true, SidecarBurnerAskAdmin, SidecarBurnerAskOwner, []string{}},
		{"an owner with a computer", "owner", sidecarDeskPlacePaired, true, true, true, SidecarBurnerAskSetUp, SidecarBurnerAskNone,
			[]string{SidecarMailIndexerComputer, SidecarMailIndexerCloud, SidecarMailIndexerMove}},
		{"an owner not paired", "owner", sidecarDeskPlaceElsewhere, false, true, true, SidecarBurnerAskSetUp, SidecarBurnerAskNone,
			[]string{SidecarMailIndexerPair, SidecarMailIndexerMove}},
		{"a member not paired", "member", sidecarDeskPlaceElsewhere, false, true, false, SidecarBurnerAskAdmin, SidecarBurnerAskNone, []string{SidecarMailIndexerPair}},
	} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			source := newTestMailIndexer(SidecarMailIndexerNone)
			source.allowed, source.own = test.allowed, test.own
			// a seller has a computer now
			source.seller = test.sellers
			source.book.people = []*sidecarDeskPerson{{memberId: "01", role: test.role, me: true}}
			source.book.place = &sidecarDeskPlace{mode: test.mode, receiver: "sam-laptop"}
			view := source.start(ctx)
			snapshot := view.GetSnapshot()
			if snapshot.Ask != test.ask || snapshot.ComputerAsk != test.computerAsk || !slices.Equal(testIndexerOptions(snapshot), test.ways) || (snapshot.Store != nil) != test.allowed {
				t.Errorf("%s: asks %q, for a computer %q, and has %q", test.name, snapshot.Ask, snapshot.ComputerAsk, testIndexerOptions(snapshot))
			}
			view.Close()
		})
	}
}

// A network with its own storage isn't told to set up a computer beside a paired
// one that has its mail and answers, nor while the mail's place can't be read.
func TestMailIndexerAsksForNoComputerBesideOne(t *testing.T) {
	for _, test := range []struct {
		name        string
		place       *sidecarDeskPlace
		unavailable map[string]string
		computerAsk string
	}{
		{"paired and answering", &sidecarDeskPlace{mode: sidecarDeskPlacePaired, receiver: "home-server", receiverOnline: true}, nil, SidecarBurnerAskNone},
		{"paired and away", &sidecarDeskPlace{mode: sidecarDeskPlacePaired, receiver: "sam-laptop"}, nil, SidecarBurnerAskSetUp},
		{"a place that can't be read", nil, map[string]string{sidecarDeskPartPlace: "MAIL_UNAVAILABLE"}, SidecarBurnerAskNone},
	} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			source := newTestMailIndexer(SidecarMailIndexerNone)
			source.own = true
			source.book.people = []*sidecarDeskPerson{{memberId: "01", role: "owner", me: true}}
			source.book.place, source.book.unavailable = test.place, test.unavailable
			view := source.start(ctx)
			defer view.Close()
			if snapshot := view.GetSnapshot(); snapshot.Ask != SidecarBurnerAskSetUp || snapshot.ComputerAsk != test.computerAsk {
				t.Errorf("%s: asks %q, for a computer %q", test.name, snapshot.Ask, snapshot.ComputerAsk)
			}
		})
	}
}

// A member who may not read whether a store can be set up here is told once: whom
// to ask. An Owner is told that it cannot be read.
func TestMailIndexerTellsAMemberOnce(t *testing.T) {
	for role, state := range map[string]string{"member": SidecarReadContent, "owner": SidecarReadNotAllowed} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			source := newTestMailIndexer(SidecarMailIndexerNone)
			source.allowErr = &sidecarReadError{state: SidecarReadNotAllowed}
			source.book.people = []*sidecarDeskPerson{{memberId: "01", role: role, me: true}}
			source.book.place = &sidecarDeskPlace{mode: sidecarDeskPlaceStore}
			view := source.start(ctx)
			defer view.Close()
			if snapshot := view.GetSnapshot(); snapshot.OptionsRead.State != state || snapshot.Options.Len() != 0 ||
				(snapshot.Ask == SidecarBurnerAskAdmin) != (role == "member") {
				t.Errorf("a %s is asked %q beside %+v", role, snapshot.Ask, snapshot.OptionsRead)
			}
		})
	}
}

// The computer is set up once, as it was shown, and a refusal is not sent again.
func TestMailIndexerStoreIsSetUpOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailIndexer(SidecarMailIndexerNone)
		source.allowed = true
		source.waiting = 10 * time.Second
		source.writeErr = &sidecarMailRefusal{code: "STORAGE_REFUSED"}
		view := source.start(ctx)
		if store := view.GetSnapshot().Store; store == nil || store.SidecarId != testIndexerDevice || store.Name != "nas" || store.FreeBytes != 1<<40 {
			t.Fatalf("the computer is %+v", store)
		}
		view.SetUpStore(testIndexerEnclave)
		view.SetUpStore(testIndexerDevice)
		view.SetUpStore(testIndexerDevice)
		view.Refresh()
		time.Sleep(time.Second)
		if store := view.GetSnapshot().Store; store.Task.State != SidecarMailTaskRunning {
			t.Fatalf("under way it is %+v", store.Task)
		}
		time.Sleep(20 * time.Second)
		store := view.GetSnapshot().Store
		if store.Task.State != SidecarMailTaskRefused || store.Task.ErrorId != "STORAGE_REFUSED" || store.SidecarId != testIndexerDevice {
			t.Fatalf("refused it is %+v, %+v", store, store.Task)
		}
		view.Refresh()
		sidecarViewWaitABit()
		if made := source.made(); !slices.Equal(made, []string{"store " + testIndexerDevice}) {
			t.Fatalf("it wrote %q", made)
		}
		view.Close()
	})
}

func TestMailIndexerMachine(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailIndexer(SidecarMailIndexerStanding)
		view := source.start(ctx)
		machine := view.GetSnapshot().Machines.Get(0)
		if machine.State != "running" || machine.MonthNanoUsd != 4_320_000_000 || machine.Disclosure == "" || !machine.ReserveKnown ||
			machine.ReservedUntilMillis != 1000 || !machine.ReserveRenews {
			t.Fatalf("the machine is %+v", machine)
		}
		// what is not certain is not said
		source.do(func() {
			changed := *source.machines[0]
			changed.state = "unavailable"
			changed.hourNanoUsd = 1 << 62
			source.machines = []*sidecarDeskMachine{&changed}
			source.reserves = append(source.reserves, source.reserves[0])
		})
		view.Refresh()
		sidecarViewWaitABit()
		machine = view.GetSnapshot().Machines.Get(0)
		if machine.State != "" || machine.HourNanoUsd != 0 || machine.MonthNanoUsd != 0 || machine.ReserveKnown || machine.ReservedUntilMillis != 0 {
			t.Fatalf("not known the machine is %+v", machine)
		}
		// a refresh that failed keeps what is shown, and lets nothing change it
		source.do(func() { source.machineErr = &sidecarReadError{offline: true} })
		view.Refresh()
		sidecarViewWaitABit()
		snapshot := view.GetSnapshot()
		if snapshot.Machines.Len() != 1 || snapshot.CanChange || snapshot.MachineRead.Stale != SidecarStaleOffline {
			t.Fatalf("offline it is %+v, %+v", snapshot, snapshot.MachineRead)
		}
		view.ReviewStop(testIndexerEnclave)
		sidecarViewWaitABit()
		if view.GetSnapshot().Review != nil || testMailHeld(source, &source.reviews) != 0 {
			t.Fatal("an act was reviewed while offline")
		}
		view.Close()
	})
}

// A review is confirmed as it was shown, once.
func TestMailIndexerConfirmsWhatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailIndexer(SidecarMailIndexerStanding)
		source.waiting = 5 * time.Second
		view := source.start(ctx)
		view.ReviewStop(testIndexerEnclave)
		sidecarViewWaitABit()
		first := view.GetSnapshot().Review
		if first == nil || !first.CanConfirm || first.Kind != SidecarMailIndexerStop || first.Number == 0 {
			t.Fatalf("the review is %+v", first)
		}
		view.ReviewDelete(testIndexerEnclave)
		sidecarViewWaitABit()
		second := view.GetSnapshot().Review
		// the first one is no longer what shows
		view.Confirm(first.Number)
		sidecarViewWaitABit()
		if made := source.made(); len(made) != 0 {
			t.Fatalf("a review that does not show was confirmed: %q", made)
		}
		view.Confirm(second.Number)
		view.Confirm(second.Number)
		view.CloseReview()
		sidecarViewWaitABit()
		if task := view.GetSnapshot().Machines.Get(0).Task; task.State != SidecarMailTaskRunning {
			t.Fatalf("under way the machine is %+v", task)
		}
		// nothing more of it meanwhile
		view.ReviewStop(testIndexerEnclave)
		view.SetReserve(testIndexerEnclave, false)
		time.Sleep(10 * time.Second)
		if made := source.made(); !slices.Equal(made, []string{"confirm delete review 2"}) {
			t.Fatalf("it wrote %q", made)
		}
		snapshot := view.GetSnapshot()
		if snapshot.Review != nil || snapshot.Machines.Get(0).Task.State != SidecarMailTaskDone {
			t.Fatalf("done it is %+v", snapshot)
		}
		view.Close()
	})
}

func TestMailIndexerReviewsThatCannotBeConfirmed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailIndexer(SidecarMailIndexerStanding)
		source.indexerNotice.notice = testNoticeOf(nil)
		view := source.start(ctx)
		for _, test := range []struct {
			name    string
			change  func(review *sidecarDeskIndexerReview)
			review  func()
			errorId string
		}{
			{"a keeper that cannot be", func(review *sidecarDeskIndexerReview) { review.eligible = false }, func() {
				view.ReviewKeeper(testIndexerEnclave, testIndexerDevice)
			}, SidecarMailErrorIndexerKeeper},
			{"a disclosure not accepted", func(review *sidecarDeskIndexerReview) { review.needsDisclosure = true }, func() {
				view.ReviewMailbox(true)
			}, SidecarMailErrorIndexerDisclosure},
			{"a computer at nobody", func(review *sidecarDeskIndexerReview) { review.provider = "" }, func() {
				view.ReviewMailbox(true)
			}, SidecarMailErrorIndexerChanged},
			{"a computer at a seller that the app can't name", func(review *sidecarDeskIndexerReview) { review.provider = "another" }, func() {
				view.ReviewMailbox(true)
			}, SidecarMailErrorIndexerChanged},
			{"another enclave's", func(review *sidecarDeskIndexerReview) { review.act.enclaveId = testIndexerDevice }, func() {
				view.ReviewStop(testIndexerEnclave)
			}, SidecarMailErrorIndexerChanged},
		} {
			source.do(func() { source.reviewed = test.change })
			test.review()
			sidecarViewWaitABit()
			review := view.GetSnapshot().Review
			if review == nil || review.CanConfirm || review.ErrorId != test.errorId {
				t.Errorf("%s: %+v", test.name, review)
				continue
			}
			view.Confirm(review.Number)
		}
		// the mailbox can be taken back with no disclosure
		view.ReviewMailbox(false)
		sidecarViewWaitABit()
		if review := view.GetSnapshot().Review; review == nil || review.ErrorId == SidecarMailErrorIndexerDisclosure {
			t.Errorf("a withdrawal is %+v", review)
		}
		if made := source.made(); len(made) != 0 {
			t.Errorf("it wrote %q", made)
		}
		view.Close()
	})
}

// What was to be confirmed does not wait for whoever opens the screen next.
func TestMailIndexerForgetsAReviewAtStop(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailIndexer(SidecarMailIndexerStanding)
		view := source.start(ctx)
		view.ReviewStop(testIndexerEnclave)
		sidecarViewWaitABit()
		review := view.GetSnapshot().Review
		view.Stop()
		if view.GetSnapshot().Review != nil {
			t.Fatal("a review is kept over a Stop")
		}
		view.Start()
		view.Confirm(review.Number)
		sidecarViewWaitABit()
		snapshot := view.GetSnapshot()
		if len(source.made()) != 0 || snapshot.Machines.Len() != 1 {
			t.Fatalf("it wrote %q, and shows %+v", source.made(), snapshot)
		}
		view.Close()
	})
}

func TestMailIndexerReserve(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailIndexer(SidecarMailIndexerStanding)
		source.unfunded = true
		// the second press comes while the first is on its way
		source.waiting = 100 * time.Millisecond
		view := source.start(ctx)
		view.SetReserve(testIndexerEnclave, true)
		view.SetReserve(testIndexerEnclave, true)
		sidecarViewWaitABit()
		task := view.GetSnapshot().Machines.Get(0).Task
		if task.State != SidecarMailTaskRefused || task.ErrorId != SidecarMailErrorIndexerUnfunded || len(source.made()) != 1 {
			t.Fatalf("not paid for it is %+v after %q", task, source.made())
		}
		view.Close()
	})
}

// A list that is empty, or that says two things of a device, says nothing.
func TestMailIndexerSearch(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailIndexer(SidecarMailIndexerStanding)
		view := source.start(ctx)
		snapshot := view.GetSnapshot()
		if snapshot.Search.Len() != 2 || snapshot.Search.Get(0).State != "online" || snapshot.Search.Get(1).State != "" {
			t.Fatalf("who answers is %+v", snapshot.Search.getAll())
		}
		// the second press comes while the first is on its way
		source.do(func() { source.waiting = 100 * time.Millisecond })
		view.AllowSearch(testIndexerMember, true)
		view.AllowSearch(testIndexerMember, true)
		sidecarViewWaitABit()
		// a device of one's own needs no leave, and nothing changes what stands
		view.AllowSearch("", true)
		view.AllowSearch(testIndexerMember, false)
		sidecarViewWaitABit()
		if made := source.made(); !slices.Equal(made, []string{"allow " + testIndexerMember + " true"}) {
			t.Fatalf("it wrote %q", made)
		}
		for _, search := range [][]*sidecarDeskSearchIndexer{nil, {source.search[0], source.search[0]}, {{sidecarId: "", name: "nas"}}, {{sidecarId: "1"}}} {
			source.do(func() { source.search = search })
			view.Refresh()
			sidecarViewWaitABit()
			if snapshot := view.GetSnapshot(); snapshot.SearchRead.State != SidecarReadUnavailable || snapshot.Search.Len() != 0 {
				t.Errorf("%d rows are told: %+v, %+v", len(search), snapshot.SearchRead, snapshot.Search.getAll())
			}
		}
		view.Close()
	})
}

// It is read again while it shows, and not after.
func TestMailIndexerRefreshes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailIndexer(SidecarMailIndexerStanding)
		view := source.start(ctx)
		version := view.GetSnapshot().Version
		time.Sleep(3 * time.Minute)
		if testMailHeld(source, &source.statusReads) != 4 || testMailHeld(source, &source.machineReads) != 4 {
			t.Errorf("in three minutes it read the status %d times and the machines %d", testMailHeld(source, &source.statusReads), testMailHeld(source, &source.machineReads))
		}
		if view.GetSnapshot().Version != version {
			t.Error("a refresh that found nothing new is a change")
		}
		view.Stop()
		time.Sleep(10 * time.Minute)
		if testMailHeld(source, &source.statusReads) != 4 {
			t.Errorf("hidden it read the status %d times", testMailHeld(source, &source.statusReads))
		}
		view.Close()
	})
}

func TestMailIndexerOfAMemberThatLeft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailIndexer(SidecarMailIndexerStanding)
		view := source.start(ctx)
		view.ReviewStop(testIndexerEnclave)
		sidecarViewWaitABit()
		number := view.GetSnapshot().Review.Number
		source.do(func() { source.left = true })
		view.Confirm(number)
		sidecarViewWaitABit()
		snapshot := view.GetSnapshot()
		if snapshot.Read.State != SidecarReadNotAllowed || snapshot.Machines.Len() != 0 || snapshot.Review != nil || snapshot.Options.Len() != 0 || len(source.made()) != 0 {
			t.Fatalf("after the member left it is %+v, and wrote %q", snapshot, source.made())
		}
		view.Close()
	})
}

// Whose the storage is decides what may be offered: while that isn't known nothing is, whoever asks, and it is asked again.
func TestMailIndexerOffersNothingWhileTheStorageIsUnknown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailIndexer(SidecarMailIndexerNone)
		_, source.allowErr = sidecarDeskStoreSetupOf(&SidecarStorageStatus{}, false)
		source.book.people = []*sidecarDeskPerson{{memberId: "01", role: "owner", me: true}}
		view := source.start(ctx)
		snapshot := view.GetSnapshot()
		if snapshot.Indexer != SidecarMailIndexerNone || snapshot.Options.Len() != 0 || snapshot.ComputerAsk != SidecarBurnerAskNone || !snapshot.OptionsRead.CanRetry {
			t.Fatalf("not known it offers %q (%+v)", testIndexerOptions(snapshot), snapshot.OptionsRead)
		}
		source.do(func() { source.own, source.allowErr = true, nil })
		view.Refresh()
		sidecarViewWaitABit()
		if snapshot := view.GetSnapshot(); !slices.Equal(testIndexerOptions(snapshot), []string{SidecarMailIndexerMove}) || snapshot.ComputerAsk != SidecarBurnerAskSetUp {
			t.Fatalf("once known it offers %q, for a computer %q", testIndexerOptions(snapshot), snapshot.ComputerAsk)
		}
		view.Close()
	})
}
