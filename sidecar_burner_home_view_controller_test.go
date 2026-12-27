//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_burner_home_view_controller_test.go -- Burner's home (B1, B2 and B9)
// over the tests' own mailbox: what it says of whose mail it is, the lists, the
// codes, creating an address and an inbox, and what an approval may do.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// The mailbox with what the home asks beside the desk.
type testMailHome struct {
	*testMailbox
	status    *sidecarDeskStatus
	statusErr error
	codes     []*sidecarDeskMailedCode
	// what is answered of a name, "" for available
	reasons    map[string]string
	createErr  error
	preference error
	// an address that was made is not in the list
	unlisted bool
	// an approval that makes the address: the ids, whether a withdrawal works,
	// and what ends the wait
	approvals bool
	withdraws bool
	approve   chan error
	// how long a withdrawal takes, as where a daemon holds the approval
	withdrawDelay time.Duration

	statusReads int
	codeReads   int
	asked       []string

	profileName  string
	profileErr   error
	profileReads int

	// what turning mail's rules on answers, once a value comes where it waits
	rulesErr  error
	rulesWait chan struct{}
}

func newTestMailHome(count int) *testMailHome {
	return &testMailHome{
		testMailbox: newTestMailbox(count),
		status:      &sidecarDeskStatus{enabled: true, indexer: SidecarMailIndexerStanding},
		reasons:     map[string]string{},
		withdraws:   true,
		approve:     make(chan error, 1),
	}
}

func (self *testMailHome) readStatus(ctx context.Context) (*sidecarDeskStatus, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.statusReads += 1
	if self.statusErr != nil {
		return nil, self.statusErr
	}
	return self.status, nil
}

func (self *testMailHome) turnOnMailRules(ctx context.Context) error {
	var wait chan struct{}
	self.do(func() {
		self.asked = append(self.asked, "rules")
		wait = self.rulesWait
	})
	if wait != nil {
		<-wait
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.rulesErr == nil {
		status := *self.status
		status.rules = nil
		self.status = &status
	}
	return self.rulesErr
}

func (self *testMailHome) readProfileName(ctx context.Context) (string, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.profileReads += 1
	return self.profileName, self.profileErr
}

func (self *testMailHome) readMailedCodes(ctx context.Context, sinceMillis int64) ([]*sidecarDeskMailedCode, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.codeReads += 1
	codes := []*sidecarDeskMailedCode{}
	for _, code := range self.codes {
		if sinceMillis <= code.timeMillis {
			codes = append(codes, code)
		}
	}
	return codes, nil
}

func (self *testMailHome) checkAddress(ctx context.Context, localPart string) (*sidecarDeskAddressCheck, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.asked = append(self.asked, "check "+localPart)
	reason := self.reasons[localPart]
	if reason == "error" {
		return nil, &sidecarReadError{id: "MAIL_UNAVAILABLE"}
	}
	return &sidecarDeskAddressCheck{address: localPart + "@net.example", available: reason == "", reason: reason}, nil
}

func (self *testMailHome) createAddress(ctx context.Context, localPart string, pending func(approvalId string)) (string, error) {
	err, approvals := func() (error, bool) {
		self.lock.Lock()
		defer self.lock.Unlock()
		how := "create "
		if pending != nil {
			how = "create on approval "
		}
		self.presses = append(self.presses, ctx)
		self.asked = append(self.asked, how+localPart)
		return self.createErr, self.approvals
	}()
	if approvals {
		if pending == nil {
			return "", &sidecarMailRefusal{approvalId: "approval"}
		}
		pending("approval")
		err = <-self.approve
	}
	if err != nil {
		return "", err
	}
	address := localPart + "@net.example"
	self.do(func() {
		if self.unlisted {
			return
		}
		book := *self.book
		book.addresses = append(slices.Clone(book.addresses), &sidecarDeskAddress{
			address: address, kind: sidecarDeskKindId, known: true, mine: true,
			sidecarDeskPreference: sidecarDeskPreference{inAllInboxes: true, notify: true},
		})
		self.book = &book
	})
	self.tell(true)
	return address, nil
}

func (self *testMailHome) withdrawApproval(approvalId string) bool {
	var delay time.Duration
	self.do(func() { delay = self.withdrawDelay })
	time.Sleep(delay)
	self.lock.Lock()
	defer self.lock.Unlock()
	self.asked = append(self.asked, "withdraw "+approvalId)
	if self.withdraws {
		self.approve <- &sidecarMailRefusal{code: "MAIL_REFUSED"}
	}
	return self.withdraws
}

func (self *testMailHome) setPreference(ctx context.Context, address string, change *sidecarDeskPreferenceChange) error {
	self.lock.Lock()
	defer self.lock.Unlock()
	text := "set " + address
	if change.displayName != nil {
		text += " name=" + *change.displayName
	}
	if change.inAllInboxes != nil {
		text += fmt.Sprintf(" all=%t", *change.inAllInboxes)
	}
	self.asked = append(self.asked, text)
	return self.preference
}

// What was asked since the last call of it, but for the checks of names.
func (self *testMailHome) takeAsked() string {
	self.lock.Lock()
	defer self.lock.Unlock()
	asked := slices.DeleteFunc(self.asked, func(text string) bool {
		return strings.HasPrefix(text, "check ")
	})
	self.asked = nil
	return strings.Join(asked, ", ")
}

// The home, and an app that follows it.
type testBurnerHome struct {
	*SidecarBurnerHomeViewController
	box        *testMailHome
	app        *sidecarTestApp[SidecarBurnerHomeSnapshot]
	inboxes    sidecarTestHolder[SidecarBurnerInboxRow]
	groups     sidecarTestHolder[SidecarBurnerInboxRow]
	categories sidecarTestHolder[SidecarBurnerCategoryRow]
	burned     sidecarTestHolder[SidecarBurnerCategoryRow]
}

func newTestBurnerHome(t *testing.T, ownerCtx context.Context, box *testMailHome) *testBurnerHome {
	desk := newSidecarMailDesk(ownerCtx, box, defaultSidecarMailDeskSettings())
	self := &testBurnerHome{
		SidecarBurnerHomeViewController: newSidecarBurnerHomeViewController(ownerCtx, box, desk, defaultSidecarBurnerHomeSettings()),
		box:                             box,
	}
	self.app = &sidecarTestApp[SidecarBurnerHomeSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarBurnerHomeSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarBurnerHomeSnapshot) {
			self.inboxes.apply(t, snapshot.InboxList, snapshot.Inboxes.getAll(), nil)
			self.groups.apply(t, snapshot.GroupList, snapshot.Groups.getAll(), nil)
			self.categories.apply(t, snapshot.CategoryList, snapshot.Categories.getAll(), nil)
			self.burned.apply(t, snapshot.BurnedList, snapshot.Burned.getAll(), nil)
		},
	}
	self.AddListener(self)
	return self
}

func (self *testBurnerHome) BurnerHomeChanged() {
	self.app.changed()
}

// Runs calls and gives the home a moment, shorter than any of its waits but the
// typing's.
func (self *testBurnerHome) act(calls ...func()) *SidecarBurnerHomeSnapshot {
	for _, call := range calls {
		call()
	}
	time.Sleep(500 * time.Millisecond)
	synctest.Wait()
	return self.app.read()
}

func (self *testBurnerHome) inboxText() string {
	texts := []string{}
	for _, row := range self.inboxes.rows {
		text := row.Kind
		if row.Address != "" {
			text += " " + row.Address
		}
		if row.Unread != nil && 0 < row.Unread.Count {
			text += fmt.Sprintf(" %d", row.Unread.Count)
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, ", ")
}

func (self *testBurnerHome) categoryText() string {
	texts := []string{}
	for _, row := range self.categories.rows {
		texts = append(texts, row.Key)
	}
	return strings.Join(texts, " ")
}

func testBurnerCodeText(snapshot *SidecarBurnerHomeSnapshot) string {
	texts := []string{}
	for _, code := range snapshot.Codes.getAll() {
		texts = append(texts, code.CategoryKey+" "+code.CodeText)
	}
	return strings.Join(texts, ", ")
}

// Before an address of the person's own there is admin@ alone (B2).
func testMailFirstBook() *sidecarDeskBook {
	book := testMailBook()
	book.addresses = book.addresses[:1]
	book.groups = nil
	book.categories = nil
	book.place = &sidecarDeskPlace{mode: "store"}
	return book
}

// All inboxes stands over more than one inbox, and otherwise says nothing that
// the one does not (B1).
func TestBurnerHomeAllInboxesFromTheSecondOn(t *testing.T) {
	for _, vector := range []struct {
		change func(book *sidecarDeskBook)
		text   string
	}{
		{func(book *sidecarDeskBook) {}, "all 5, main sam@net.example 5"},
		{func(book *sidecarDeskBook) { book.groups = nil }, "main sam@net.example 5"},
		// a group that is kept out of it leaves the one
		{func(book *sidecarDeskBook) { book.groups[0].inAllInboxes = false }, "main sam@net.example 5"},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			box := newTestMailHome(4)
			box.book.addresses = slices.DeleteFunc(box.book.addresses, func(address *sidecarDeskAddress) bool { return address.address == testMailAdmin })
			vector.change(box.book)
			home := newTestBurnerHome(t, ownerCtx, box)
			defer home.Close()
			home.act(home.Start)
			if got := home.inboxText(); got != vector.text {
				t.Errorf("the inboxes are %s, not %s", got, vector.text)
			}
		})
	}
}

func TestBurnerHomeListsWhatIsThePersons(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(4)
		box.book.categories = append(box.book.categories,
			&sidecarDeskCategory{label: "gone-1", state: sidecarDeskCategoryBurned},
			&sidecarDeskCategory{
				label: "kite-7", domain: "kite-7.net.example", state: sidecarDeskCategoryPaused,
				sites: []*sidecarDeskSite{
					{title: "A", hasPassword: true}, {title: "A", hasNotes: true}, {title: "B"}, {title: "C"}, {title: "D", burned: true, hasCode: true},
				},
			},
		)
		box.book.groups[0].members = append(box.book.groups[0].members,
			&sidecarDeskMember{memberId: "02", addresses: []string{testMailSam}},
			&sidecarDeskMember{memberId: "03", addresses: []string{testMailSam, testMailAdmin}},
			&sidecarDeskMember{memberId: "04", addresses: []string{testMailSam, testMailSam}},
		)
		box.book.groups = append(box.book.groups, box.book.groups[0], &sidecarDeskGroup{address: "others@net.example", repoId: "3"})
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		if now := home.act(); now.Body != SidecarBurnerHomeNone || now.Read.State != SidecarReadLoading || testMailHeld(box, &box.bookReads) != 0 {
			t.Errorf("a hidden home is %+v", now)
		}
		now := home.act(home.Start)
		if now.Body != SidecarBurnerHomeMail || now.Create != nil || !now.CanAddInbox || !now.CanWrite || now.Receiver != nil {
			t.Errorf("the home is %+v", now)
		}
		if got := home.inboxText(); got != "all 5, main sam@net.example 5, admin admin@net.example" {
			t.Errorf("the inboxes are %s", got)
		}
		if len(home.groups.rows) != 1 {
			t.Fatalf("%d groups show", len(home.groups.rows))
		}
		group := home.groups.rows[0]
		if !group.You || strings.Join(group.People.getAll(), " ") != "sam sam" || group.OthersCount != 1 || group.RepoId != testMailGroup {
			t.Errorf("the group is %+v with %v", group, group.People.getAll())
		}
		if got := home.categoryText(); got != "otter-52 kite-7" || now.BurnedCount != 1 || len(home.burned.rows) != 0 {
			t.Errorf("the categories are %s with %d burned", got, now.BurnedCount)
		}
		// the address the sites are given now, not the one before the rotation
		if row := home.categories.rows[0]; row.Address != "shop@otter-52.net.example" || row.Unread.Count != 2 {
			t.Errorf("a category is %+v", row)
		}
		row := home.categories.rows[1]
		if strings.Join(row.Sites.getAll(), " ") != "A B" || row.MoreSitesCount != 1 || row.SiteCount != 4 ||
			!row.HasPassword || !row.HasNotes || row.HasCode || !row.Paused {
			t.Errorf("a paused category is %+v", row)
		}
		if home.act(func() { home.SetBurnedOpen(true) }); len(home.burned.rows) != 1 || !home.burned.rows[0].Burned {
			t.Error("the burned categories do not open")
		}

		now = home.act(func() { home.Search(" Corner ") })
		if home.categoryText() != "otter-52" || len(home.inboxes.rows) != 0 || now.CategoryCount != 2 || now.InboxCount != 3 || !now.CanWrite {
			t.Errorf("a search finds %s of %d", home.categoryText(), now.CategoryCount)
		}
		home.act(func() { home.Search("") })
		home.app.checkGiven()
	})
}

func TestBurnerHomeSaysWhereTheMailIs(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(4)
		place := func(place *sidecarDeskPlace, change func(book *sidecarDeskBook)) func() {
			return func() {
				book := testMailFirstBook()
				book.place = place
				change(book)
				box.do(func() { box.book = book })
				box.tell(true)
			}
		}
		none := func(book *sidecarDeskBook) { book.addresses = nil }
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()

		// another device's mail: whose, and never a first address
		elsewhere := &sidecarDeskPlace{mode: "elsewhere", receiver: "sam-laptop", receiverOnline: true, offers: []string{"pair", "store_indexer"}}
		now := home.act(place(elsewhere, none), home.Start)
		if now.Body != SidecarBurnerHomeElsewhere || now.Create != nil || now.CanAddInbox || now.CanWrite || len(home.inboxes.rows) != 0 {
			t.Errorf("mail on another device is %+v", now)
		}
		if now.Receiver == nil || now.Receiver.Name != "sam-laptop" || !now.Receiver.CanPair || !now.Receiver.CanStoreIndexer {
			t.Errorf("its receiver is %+v", now.Receiver)
		}
		if home.act(home.CreateAddress, home.OpenNewInbox); box.takeAsked() != "" {
			t.Error("an address was asked for on another device's mail")
		}

		// paired with it: the home as usual
		now = home.act(place(&sidecarDeskPlace{mode: "paired", receiver: "sam-laptop", offlineSinceMillis: 5}, func(book *sidecarDeskBook) {}))
		if now.Body != SidecarBurnerHomeMail || now.Create == nil || now.Receiver.Online || now.Receiver.OfflineSinceMillis != 5 {
			t.Errorf("paired mail is %+v", now)
		}

		if now = home.act(place(&sidecarDeskPlace{mode: "off"}, none)); now.Body != SidecarBurnerHomeOff || now.Create != nil {
			t.Errorf("mail that is off is %+v", now)
		}
		if now = home.act(place(nil, func(book *sidecarDeskBook) {
			book.unavailable = map[string]string{sidecarDeskPartAddresses: "MAIL_NO_MAILBOX"}
			book.addresses = nil
		})); now.Body != SidecarBurnerHomeOff {
			t.Errorf("a network with no mailbox is %+v", now)
		}
		// where the mail is could not be read, or whose the addresses are: nobody is
		// asked to make one
		for _, part := range []string{sidecarDeskPartPlace, sidecarDeskPartPeople, sidecarDeskPartAddresses} {
			now = home.act(place(nil, func(book *sidecarDeskBook) {
				book.unavailable = map[string]string{part: "MAIL_UNAVAILABLE"}
			}))
			if now.Create != nil || now.CanAddInbox {
				t.Errorf("with no %s an address is asked for", part)
			}
			if named := now.InboxesErrorId == "MAIL_UNAVAILABLE"; named != (part != sidecarDeskPartPlace) {
				t.Errorf("with no %s the inboxes say %q", part, now.InboxesErrorId)
			}
		}
	})
}

func TestBurnerHomeWaitsForTheStatusWithNoAddress(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(4)
		box.book = testMailFirstBook()
		box.book.addresses = nil
		box.status = &sidecarDeskStatus{enabled: false, indexer: SidecarMailIndexerUnknown}
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		if now := home.act(home.Start); now.Body != SidecarBurnerHomeOff {
			t.Errorf("a network with no address and mail off is %+v", now)
		}
		// a status that failed says nothing of the mail, and the place does
		other := newTestMailHome(4)
		other.book = box.book
		other.statusErr = &sidecarReadError{id: "MAIL_UNAVAILABLE"}
		second := newTestBurnerHome(t, ownerCtx, other)
		defer second.Close()
		if now := second.act(second.Start); now.Body != SidecarBurnerHomeMail || now.Create == nil {
			t.Errorf("with no status the home is %+v", now)
		}
	})
}

// A person asked to set an indexer up could buy a second, so nobody is asked
// where it is not known that none stands, or who they are.
func TestBurnerHomeAsksForAnIndexerOnlyWhereNoneStands(t *testing.T) {
	for _, vector := range []struct {
		indexer string
		err     error
		role    string
		part    string
		shown   string
		ask     string
	}{
		{SidecarMailIndexerStanding, nil, "owner", "", SidecarMailIndexerStanding, SidecarBurnerAskNone},
		{SidecarMailIndexerNone, nil, "owner", "", SidecarMailIndexerNone, SidecarBurnerAskSetUp},
		{SidecarMailIndexerNone, nil, "admin", "", SidecarMailIndexerNone, SidecarBurnerAskSetUp},
		{SidecarMailIndexerNone, nil, "member", "", SidecarMailIndexerNone, SidecarBurnerAskAdmin},
		{SidecarMailIndexerNone, nil, "guest", "", SidecarMailIndexerNone, SidecarBurnerAskNone},
		{SidecarMailIndexerNone, nil, "owner", sidecarDeskPartPeople, SidecarMailIndexerNone, SidecarBurnerAskNone},
		{SidecarMailIndexerUnknown, nil, "owner", "", SidecarMailIndexerUnknown, SidecarBurnerAskNone},
		{SidecarMailIndexerNone, &sidecarReadError{}, "owner", "", SidecarMailIndexerUnknown, SidecarBurnerAskNone},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			box := newTestMailHome(4)
			box.status = &sidecarDeskStatus{enabled: true, indexer: vector.indexer}
			box.statusErr = vector.err
			box.book.people[0].role = vector.role
			if vector.part != "" {
				box.book.unavailable = map[string]string{vector.part: "MAIL_UNAVAILABLE"}
			}
			home := newTestBurnerHome(t, ownerCtx, box)
			defer home.Close()
			if now := home.act(home.Start); now.Indexer != vector.shown || now.IndexerAsk != vector.ask {
				t.Errorf("%+v shows %s and asks %q", vector, now.Indexer, now.IndexerAsk)
			}
		})
	}
}

func TestBurnerHomeKeepsTheIndexerToTheLastRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(4)
		box.status = &sidecarDeskStatus{enabled: true, storageFull: true, indexer: SidecarMailIndexerNone}
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		if now := home.act(home.Start); now.IndexerAsk != SidecarBurnerAskSetUp || !now.StorageFull {
			t.Fatalf("the home is %+v", now)
		}
		// a book that is being read again says nothing of the person's role
		box.do(func() { box.delay = time.Minute })
		box.tell(true)
		if now := home.act(); now.IndexerAsk != SidecarBurnerAskNone {
			t.Error("an indexer is asked for by a role that may have changed")
		}
		box.do(func() { box.delay = 0 })
		time.Sleep(time.Minute)
		now := home.act()
		if now.IndexerAsk != SidecarBurnerAskSetUp {
			t.Error("the role read again asks nothing")
		}
		box.do(func() { box.statusErr = &sidecarReadError{} })
		// each minute the status is read again, and one that failed claims nothing
		time.Sleep(time.Minute)
		if now = home.act(); now.Indexer != SidecarMailIndexerUnknown || now.IndexerAsk != SidecarBurnerAskNone || !now.StorageFull {
			t.Errorf("after a status that failed the home says %+v", now)
		}
		box.do(func() {
			box.statusErr = nil
			box.status = &sidecarDeskStatus{enabled: true, indexer: SidecarMailIndexerStanding}
		})
		time.Sleep(time.Minute)
		if now = home.act(); now.Indexer != SidecarMailIndexerStanding || now.StorageFull {
			t.Errorf("after a status that was read the home says %+v", now)
		}
		// hidden for long, it is asked again before it says anything
		home.act(home.Stop)
		reads := testMailHeld(box, &box.statusReads)
		time.Sleep(time.Hour)
		if home.act(); testMailHeld(box, &box.statusReads) != reads {
			t.Error("a hidden home reads the status")
		}
	})
}

func TestBurnerHomeShowsLiveCodesAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(4)
		now := time.Now().UnixMilli()
		box.book.categories = []*sidecarDeskCategory{
			{
				label: "otter-52", domain: "otter-52.net.example", state: sidecarDeskCategoryLive,
				sites: []*sidecarDeskSite{{entryId: "1", title: "Shop"}, {entryId: "2", title: "Forum"}, {entryId: "3", burned: true}},
			},
			{label: "kite-7", state: sidecarDeskCategoryPaused, sites: []*sidecarDeskSite{{entryId: "4", title: "Bank"}}},
			{label: "gone-1", domain: "gone-1.net.example", state: sidecarDeskCategoryBurned},
		}
		box.codes = []*sidecarDeskMailedCode{
			{code: "2222222", address: "x@otter-52.net.example", timeMillis: now - 1000},
			{code: "333", address: "x@kite-7.net.example", timeMillis: now - (10 * time.Minute).Milliseconds() + 5000},
			// in the order of the source, which has the newest first, and three a category
			{code: "888", address: "x@otter-52.net.example"},
			{code: "444", address: "X@Otter-52.other.example", timeMillis: now},
			{code: "555", address: "y@otter-52.net.example", timeMillis: now},
			{code: "556", address: "y@otter-52.net.example", timeMillis: now},
			{code: "666", address: "x@gone-1.net.example", timeMillis: now},
			{code: "777", address: testMailSam, timeMillis: now},
		}
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		snapshot := home.act(home.Start)
		if got := testBurnerCodeText(snapshot); got != "otter-52 222 2222, kite-7 333, otter-52 444, otter-52 555" {
			t.Errorf("the codes are %s", got)
		}
		rows := slices.Clone(home.categories.rows)
		time.Sleep(5 * time.Second)
		if got := testBurnerCodeText(home.act()); got != "otter-52 222 2222, otter-52 444, otter-52 555" {
			t.Errorf("after one ended the codes are %s", got)
		}
		if !slices.Equal(rows, home.categories.rows) {
			t.Error("the end of a code gave the categories anew")
		}
		// a code tells no end of its own: ten minutes
		time.Sleep(10 * time.Minute)
		if got := testBurnerCodeText(home.act()); got != "" {
			t.Errorf("after they all ended the codes are %s", got)
		}
		reads := testMailHeld(box, &box.codeReads)
		time.Sleep(time.Hour)
		if home.act(); testMailHeld(box, &box.codeReads) != reads {
			t.Errorf("with no live code they were read %d times", testMailHeld(box, &box.codeReads)-reads)
		}

		// hidden, none is held, nor in a version the app has
		box.do(func() {
			box.codes = []*sidecarDeskMailedCode{{code: "121212", address: "x@otter-52.net.example", timeMillis: time.Now().UnixMilli()}}
		})
		box.tell(false)
		if got := testBurnerCodeText(home.act()); got != "otter-52 121 212" {
			t.Errorf("the new code is %q", got)
		}
		home.Stop()
		if home.GetSnapshot().Codes.Len() != 0 {
			t.Error("a hidden home holds a code")
		}
		home.act()
		if len(home.codesRead) != 0 {
			t.Error("a hidden home holds a code that it read")
		}
	})
}

func TestBurnerHomeCreatesTheFirstAddress(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(4)
		box.book = testMailFirstBook()
		box.reasons["sam"] = SidecarAddressCheckTaken
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		now := home.act(func() { home.SetProfileName("Sám O'Neil@work") }, home.Start)
		if now.Create == nil || now.Create.Text != "sam.oneil" || now.Create.Suffix != "@net.example" || !now.Create.CanCreate {
			t.Fatalf("the form is %+v", now.Create)
		}
		if got := home.inboxText(); got != "admin admin@net.example" || now.CanAddInbox {
			t.Errorf("the inboxes are %s", got)
		}
		fill := now.Create.FillNumber

		// one check once the typing rests, and none for a name before it
		box.do(func() { box.asked = nil })
		home.EditName("S")
		time.Sleep(100 * time.Millisecond)
		home.EditName("Sa")
		time.Sleep(100 * time.Millisecond)
		now = home.act(func() { home.EditName("Sa m") })
		if got := strings.Join(testMailHeld(box, &box.asked), ", "); got != "check sam" {
			t.Errorf("typing asked %s", got)
		}
		if now.Create.Check != SidecarAddressCheckTaken || now.Create.CanCreate || now.Create.FillNumber != fill {
			t.Errorf("a name that is taken is %+v", now.Create)
		}
		if home.act(home.CreateAddress); box.takeAsked() != "" {
			t.Error("a name that is taken was asked for")
		}
		// what the person typed is theirs
		if now = home.act(func() { home.EditName("") }, func() { home.SetProfileName("Kim") }); now.Create.Text != "" || now.Create.Check != SidecarAddressCheckNone {
			t.Errorf("an emptied name is %+v", now.Create)
		}

		box.reasons["nas"] = "error"
		if now = home.act(func() { home.EditName("nas") }); now.Create.Check != SidecarAddressCheckFailed || now.Create.CheckErrorId != "MAIL_UNAVAILABLE" {
			t.Errorf("a name that could not be checked is %+v", now.Create)
		}
		delete(box.reasons, "nas")
		if now = home.act(home.CheckNameAgain); !now.Create.CanCreate {
			t.Errorf("a name checked again is %+v", now.Create)
		}
		box.takeAsked()
		now = home.act(home.CreateAddress, home.CreateAddress)
		if got := box.takeAsked(); got != "create nas" || now.Create != nil || home.inboxText() != "all 5, main nas@net.example, admin admin@net.example" {
			t.Errorf("it asked %s and shows %s", got, home.inboxText())
		}
	})
}

// The home reads the profile's name itself for Create your address, once a visit
// and only where it would use it (B2).
func TestBurnerHomeReadsTheProfileName(t *testing.T) {
	for _, vector := range []struct {
		name  string
		first bool
		read  string
		err   error
		// what is done before the screen starts
		given string
		typed string

		text  string
		reads int
	}{
		{name: "the profile's", first: true, read: "Sam O'Neil", text: "sam.oneil", reads: 1},
		{name: "none", first: true, reads: 1},
		{name: "an error is no error to the person", first: true, err: errors.New("offline"), reads: 1},
		{name: "the app gave it", first: true, read: "Sam", given: "Kim", text: "kim"},
		{name: "the person typed", first: true, read: "Sam", typed: "nas", text: "nas"},
		{name: "there is an address", read: "Sam"},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			box := newTestMailHome(4)
			if vector.first {
				box.book = testMailFirstBook()
			}
			box.profileName, box.profileErr = vector.read, vector.err
			home := newTestBurnerHome(t, ownerCtx, box)
			defer home.Close()
			now := home.act(func() {
				if vector.given != "" {
					home.SetProfileName(vector.given)
				}
				if vector.typed != "" {
					home.EditName(vector.typed)
				}
			}, home.Start, home.Refresh)
			text := ""
			if now.Create != nil {
				text = now.Create.Text
			}
			if text != vector.text || testMailHeld(box, &box.profileReads) != vector.reads {
				t.Errorf("%s: the name is %q after %d reads", vector.name, text, testMailHeld(box, &box.profileReads))
			}
			if vector.first && (now.Create == nil || now.Create.CheckErrorId != "") {
				t.Errorf("%s: the form is %+v", vector.name, now.Create)
			}
		})
	}
}

// An approval makes an address by itself only where the person chose that on this
// device before they pressed Create (QD-2011; owner, 2026-12-22).
func TestBurnerHomeCreatesOnApprovalOnlyWhereAsked(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(4)
		box.book = testMailFirstBook()
		box.approvals = true
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		home.act(home.Start, func() { home.EditName("sam") })
		now := home.act(home.CreateAddress)
		if got := box.takeAsked(); got != "create sam" || now.Create.Result != SidecarAddressResultWaiting || !now.Create.CanCreate {
			t.Errorf("it asked %s and shows %+v", got, now.Create)
		}
		if !now.OffersSendWhenApproved || now.SendWhenApproved {
			t.Error("the choice is not offered, or on before anybody made it")
		}
		// pressed again after the approval
		box.do(func() { box.approvals = false })
		if home.act(home.CreateAddress); box.takeAsked() != "create sam" || home.current().book.addresses[1].address != testMailSam {
			t.Error("the second press made nothing")
		}
	})
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(4)
		box.book = testMailFirstBook()
		box.approvals = true
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		home.act(home.Start, func() { home.EditName("sam") })
		now := home.act(func() { home.SetSendWhenApproved(true) }, home.CreateAddress)
		if now.Create.Result != SidecarAddressResultOnApproval || now.Create.CanCreate || now.Create.Creating {
			t.Errorf("one the approval makes is %+v", now.Create)
		}
		// another name withdraws it, and its answer is not the new name's
		now = home.act(func() { home.EditName("kim") })
		if got := box.takeAsked(); got != "create on approval sam, withdraw approval" || now.Create.Text != "kim" ||
			now.Create.Result != SidecarAddressResultNone || !now.Create.CanCreate {
			t.Errorf("it asked %s and shows %+v", got, now.Create)
		}
		// one that is used already is still that name's
		home.act(home.CreateAddress)
		box.do(func() { box.withdraws = false })
		now = home.act(func() { home.EditName("lee") })
		if now.Create.Text != "kim" || now.Create.Result != SidecarAddressResultOnApproval {
			t.Errorf("a name that is on its way is %+v", now.Create)
		}
		box.approve <- nil
		if now = home.act(); now.Create != nil || home.inboxText() != "all 5, main kim@net.example, admin admin@net.example" {
			t.Errorf("the approval made %s", home.inboxText())
		}
	})
}

// A daemon takes seconds to withdraw an approval: the person types on, and the
// name is theirs once it is sure that the other is not made.
func TestBurnerHomeWaitsForNoWithdrawal(t *testing.T) {
	waits := func(t *testing.T, ownerCtx context.Context) (*testMailHome, *testBurnerHome) {
		box := newTestMailHome(4)
		box.book = testMailFirstBook()
		box.approvals = true
		home := newTestBurnerHome(t, ownerCtx, box)
		home.act(home.Start, func() { home.EditName("sam") })
		home.act(func() { home.SetSendWhenApproved(true) }, home.CreateAddress)
		box.takeAsked()
		box.do(func() { box.withdrawDelay = 5 * time.Second })
		return box, home
	}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box, home := waits(t, ownerCtx)
		defer home.Close()
		now := home.act(func() { home.EditName("k") })
		if now.Create.Text != "sam" || now.Create.Result != SidecarAddressResultOnApproval || now.Create.CanCreate {
			t.Errorf("while it is withdrawn the form is %+v", now.Create)
		}
		fillNumber := now.Create.FillNumber
		// typed on, by way of the name that waits, and the screen goes on
		now = home.act(func() { home.EditName("sam") }, func() { home.EditName("kim") }, func() { home.SetSendWhenApproved(false) })
		if now.SendWhenApproved || now.Create.FillNumber != fillNumber || box.takeAsked() != "" {
			t.Errorf("the screen waits for the withdrawal: %+v", now.Create)
		}
		time.Sleep(5 * time.Second)
		now = home.act()
		if got := box.takeAsked(); got != "withdraw approval" || now.Create.Text != "kim" || now.Create.Result != SidecarAddressResultNone ||
			now.Create.FillNumber != fillNumber || !now.Create.CanCreate {
			t.Errorf("it asked %s and shows %+v", got, now.Create)
		}
	})
	// the approval is given while it is being withdrawn: the address is made
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box, home := waits(t, ownerCtx)
		defer home.Close()
		box.do(func() { box.withdraws = false })
		before := home.act(func() { home.EditName("kim") })
		box.approve <- nil
		time.Sleep(5 * time.Second)
		if now := home.act(); now.Create != nil || home.inboxText() != "all 5, main sam@net.example 5, admin admin@net.example" {
			t.Errorf("after %+v it shows %s", before.Create, home.inboxText())
		}
	})
	// it is used already and still waits for its answer: the name is put back
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box, home := waits(t, ownerCtx)
		defer home.Close()
		box.do(func() { box.withdraws = false })
		before := home.act(func() { home.EditName("kim") })
		time.Sleep(5 * time.Second)
		now := home.act()
		if now.Create.Text != "sam" || now.Create.Result != SidecarAddressResultOnApproval || now.Create.FillNumber == before.Create.FillNumber {
			t.Errorf("a name that is on its way is %+v", now.Create)
		}
		box.approve <- nil
		home.act()
	})
}

func TestBurnerHomeSaysWhyAnAddressWasNotMade(t *testing.T) {
	for _, vector := range []struct {
		err    *sidecarMailRefusal
		result string
		id     string
		check  string
	}{
		{&sidecarMailRefusal{code: "MAIL_TAKEN"}, SidecarAddressResultRefused, "MAIL_TAKEN", SidecarAddressCheckTaken},
		{&sidecarMailRefusal{code: "MAIL_NO_MAILBOX"}, SidecarAddressResultRefused, "MAIL_NO_MAILBOX", SidecarAddressCheckAvailable},
		{&sidecarMailRefusal{code: "MAIL_UNAVAILABLE", unknown: true}, SidecarAddressResultUnknown, "", SidecarAddressCheckAvailable},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			box := newTestMailHome(4)
			box.book = testMailFirstBook()
			box.createErr = vector.err
			home := newTestBurnerHome(t, ownerCtx, box)
			defer home.Close()
			home.act(home.Start, func() { home.EditName("sam") })
			reads := testMailHeld(box, &box.bookReads)
			now := home.act(home.CreateAddress)
			if form := now.Create; form.Result != vector.result || form.ResultErrorId != vector.id || form.Check != vector.check || form.Creating {
				t.Errorf("%+v shows %+v", vector, form)
			}
			if testMailHeld(box, &box.bookReads) == reads {
				t.Error("the addresses were not read again")
			}
			// never by itself again
			time.Sleep(time.Hour)
			if home.act(); box.takeAsked() != "create sam" {
				t.Error("an address was asked for again")
			}
		})
	}
}

// The wait for the list goes on where the home was hidden during it.
func TestBurnerHomeWaitsForTheListAgainOnceItShows(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(4)
		box.book = testMailFirstBook()
		box.unlisted = true
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		home.act(home.Start, func() { home.EditName("sam") })
		if now := home.act(home.CreateAddress); now.Create == nil || !now.Create.Creating {
			t.Fatalf("made, and not in the list yet, the form is %+v", now.Create)
		}
		home.act(home.Stop)
		time.Sleep(time.Hour)
		if now := home.act(home.Start); now.Create == nil || !now.Create.Creating {
			t.Errorf("as it shows again the form is %+v", now.Create)
		}
		time.Sleep(time.Minute)
		if now := home.act(); now.Create == nil || now.Create.Creating || now.Create.Text != "" {
			t.Errorf("a minute after it shows again the form is %+v", now.Create)
		}
	})
}

func TestBurnerHomeNewInbox(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(4)
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		home.act(home.Start)
		now := home.act(home.OpenNewInbox)
		if now.NewInbox == nil || now.NewInbox.Form.Text != "" || !now.NewInbox.InAllInboxes || now.NewInbox.Form.Suffix != "@net.example" {
			t.Fatalf("New inbox opens as %+v", now.NewInbox)
		}
		// as every inbox is: nothing to set
		now = home.act(func() { home.EditNewInbox("shop") }, func() { time.Sleep(time.Second) }, home.CreateInbox)
		if got := box.takeAsked(); got != "create shop" || now.NewInbox != nil || now.InboxCount != 4 {
			t.Errorf("it asked %s and shows %+v", got, now.NewInbox)
		}

		// made, and its settings not saved: the inbox is never made again
		box.do(func() { box.preference = &sidecarMailRefusal{code: "MAIL_UNAVAILABLE"} })
		home.act(home.OpenNewInbox, func() { home.EditNewInbox("news") }, func() { home.SetNewInboxSettings(" Letters ", false) })
		now = home.act(home.CreateInbox)
		if now.NewInbox == nil || now.NewInbox.Settings != SidecarNewInboxSettingsFailed || now.NewInbox.SettingsErrorId != "MAIL_UNAVAILABLE" ||
			now.NewInbox.Address != "news@net.example" {
			t.Errorf("settings that were not saved are %+v", now.NewInbox)
		}
		box.do(func() { box.preference = nil })
		now = home.act(home.CreateInbox, home.SaveNewInboxSettings)
		want := "create news, set news@net.example name=Letters all=false, set news@net.example name=Letters all=false"
		if got := box.takeAsked(); got != want || now.NewInbox != nil {
			t.Errorf("it asked %s and shows %+v", got, now.NewInbox)
		}

		// closing it withdraws what an approval would make
		box.do(func() { box.approvals = true })
		home.act(home.OpenNewInbox, func() { home.EditNewInbox("kids") })
		home.act(func() { home.SetSendWhenApproved(true) }, home.CreateInbox)
		if now = home.act(home.CloseNewInbox); now.NewInbox != nil || box.takeAsked() != "create on approval kids, withdraw approval" {
			t.Errorf("closed, New inbox is %+v", now.NewInbox)
		}
		if now = home.act(home.OpenNewInbox); now.NewInbox.Form.Text != "" || now.NewInbox.DisplayName != "" {
			t.Errorf("opened again, New inbox is %+v", now.NewInbox)
		}
	})
}

func TestBurnerHomeGivesNothingOfAnotherMember(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(4)
		box.approvals = true
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		home.act(home.Start)
		home.act(home.OpenNewInbox, func() { home.EditNewInbox("shop") })
		home.act(func() { home.SetSendWhenApproved(true) }, home.CreateInbox)
		box.do(func() { box.left = true })
		now := home.act(home.Refresh)
		if now.Body != SidecarBurnerHomeNone || now.Read.State != SidecarReadNotAllowed || now.NewInbox != nil || now.InboxCount != 0 ||
			len(home.inboxes.rows) != 0 || now.Codes.Len() != 0 {
			t.Errorf("another member is shown %+v", now)
		}
		if got := box.takeAsked(); got != "create on approval shop, withdraw approval" {
			t.Errorf("the approval of the member who left: %s", got)
		}
	})
	// and where the screen closed first, which nothing asks anything of any more
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(4)
		box.approvals = true
		home := newTestBurnerHome(t, ownerCtx, box)
		home.act(home.Start)
		home.act(home.OpenNewInbox, func() { home.EditNewInbox("shop") })
		home.act(func() { home.SetSendWhenApproved(true) }, home.CreateInbox)
		home.Close()
		time.Sleep(time.Hour)
		if got := box.takeAsked(); got != "create on approval shop" {
			t.Errorf("a screen that closed took back what the person asked for: %s", got)
		}
		box.do(func() { box.left = true })
		time.Sleep(2 * time.Second)
		if got := box.takeAsked(); got != "withdraw approval" {
			t.Errorf("the approval of the member who left after the screen: %s", got)
		}
	})
}

func TestMailSuggestedName(t *testing.T) {
	for _, vector := range [][2]string{
		{"Sam", "sam"}, {"  Sám  Ortiz ", "sam.ortiz"}, {"sam@net.example", "sam"}, {"O'Neil", "oneil"}, {"O’Neil", "oneil"},
		{"..a..b..", "a.b"}, {"日本", ""}, {"", ""}, {"ﬁn", "fin"}, {strings.Repeat("a", 63) + ".b", strings.Repeat("a", 63)},
	} {
		if name := sidecarMailSuggestedName(vector[0]); name != vector[1] {
			t.Errorf("%q suggests %q", vector[0], name)
		}
	}
	for _, vector := range [][2]string{
		{" Sam\tO ", "samo"}, {"SAM_1", "sam_1"}, {strings.Repeat("A", 70), strings.Repeat("a", 64)},
	} {
		if name := SidecarMailNameOf(vector[0]); name != vector[1] {
			t.Errorf("%q is written %q", vector[0], name)
		}
	}
}

// 1,000 categories of 4 logins, 100 live codes: the home shows a page, and one
// change crosses one row.
func TestBurnerHomeCostsNoMoreWithManyCategories(t *testing.T) {
	cost := func(categoryCount int) sidecarUpdateCost {
		var cost sidecarUpdateCost
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			box := newTestMailHome(4)
			nowMillis := time.Now().UnixMilli()
			box.book.categories = nil
			for i := range categoryCount {
				category := &sidecarDeskCategory{label: fmt.Sprintf("kite-%04d", i), state: sidecarDeskCategoryLive}
				for j := range 4 {
					category.sites = append(category.sites, &sidecarDeskSite{entryId: fmt.Sprintf("%d-%d", i, j), title: fmt.Sprintf("Site %d", j)})
				}
				box.book.categories = append(box.book.categories, category)
			}
			for i := range 100 {
				box.codes = append(box.codes, &sidecarDeskMailedCode{
					code: "123456", address: fmt.Sprintf("x@kite-%04d.net.example", i), timeMillis: nowMillis + 1<<40,
				})
			}
			home := newTestBurnerHome(t, ownerCtx, box)
			defer home.Close()
			now := home.act(home.Start)
			if len(home.categories.rows) != 100 || now.CategoryCount != categoryCount || now.Codes.Len() != 100 {
				t.Fatalf("it opens with %d of %d categories and %d codes", len(home.categories.rows), now.CategoryCount, now.Codes.Len())
			}
			if testMailHeld(box, &box.bookReads) != 1 || testMailHeld(box, &box.unreadReads) != 1 || testMailHeld(box, &box.statusReads) != 1 || testMailHeld(box, &box.codeReads) != 1 {
				t.Errorf("it opens with %d, %d, %d and %d reads", testMailHeld(box, &box.bookReads), testMailHeld(box, &box.unreadReads), testMailHeld(box, &box.statusReads), testMailHeld(box, &box.codeReads))
			}
			if calls := home.app.calls(); 5 < calls {
				t.Errorf("opening told the app %d times", calls)
			}
			home.app.keepNone = true
			rowCount := home.categories.addedRowCount
			updateCount := 0
			cost = measureSidecarUpdate(t, func(i int) {
				updateCount += 1
				box.do(func() {
					unread := *box.unread
					unread.categories = map[string]int{"kite-0007": i + 1}
					box.unread = &unread
				})
				box.tell(false)
				time.Sleep(time.Second)
				synctest.Wait()
			})
			if crossed := home.categories.addedRowCount - rowCount; crossed != updateCount {
				t.Errorf("%d changes of a count crossed %d rows", updateCount, crossed)
			}
			if now = home.act(home.LoadMoreCategories); categoryCount != 100 && len(home.categories.rows) != 200 {
				t.Errorf("more is %d categories", len(home.categories.rows))
			}
		})
		return cost
	}
	small := cost(100)
	large := cost(1000)
	// the whole book is looked through for each count, without a copy of it
	checkSidecarUpdateCost(t, "one count changes on the home", small, large)
}
