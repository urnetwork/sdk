//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_burner_logins_test.go -- the logins that no category opens (B1, B5 and
// B6): Burner is the person's password manager with mail off too, so a saved login
// is on the home, is found, and opens, whatever became of the mail.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const (
	testLoginBank  = "66666666-6666-6666-6666-666666666666"
	testLoginAtlas = "77777777-7777-7777-7777-777777777777"
	testLoginNote  = "88888888-8888-8888-8888-888888888888"
)

// Logins with no address, in the order the vault gives them.
func testLogins() []*sidecarDeskSite {
	return []*sidecarDeskSite{
		{entryId: testLoginBank, title: "bank", username: "sam", urls: []string{"https://bank.example/in"}, hasPassword: true, hasCode: true},
		{entryId: testLoginAtlas, title: "Atlas", username: "sam@net.example", hasPassword: true, hasNotes: true},
		{entryId: testLoginNote, username: "router", hasNotes: true},
	}
}

// The book as the core answers it where the person's mailbox stands and mail is
// off: the vault is read, and nothing else of the mail is.
func testMailOffBook(sites ...*sidecarDeskSite) *sidecarDeskBook {
	return &sidecarDeskBook{
		place:   &sidecarDeskPlace{mode: sidecarDeskPlaceOff},
		entries: sites,
		people:  []*sidecarDeskPerson{{memberId: "01", role: "owner", me: true}},
		unavailable: map[string]string{
			sidecarDeskPartAddresses: sidecarMailErrorNoMailbox, sidecarDeskPartGroups: sidecarMailErrorNoMailbox,
			sidecarDeskPartCategories: sidecarMailErrorNoMailbox,
		},
	}
}

func testLoginNames(snapshot *SidecarBurnerHomeSnapshot) string {
	names := []string{}
	for _, login := range snapshot.Logins.getAll() {
		name := login.Name
		if name == "" {
			name = "(" + login.Username + ")"
		}
		if login.Group == SidecarMailLoginArchived {
			name += " archived"
		}
		names = append(names, name)
	}
	return strings.Join(names, ", ")
}

func (self *testMailHome) setBook(book *sidecarDeskBook) {
	self.do(func() { self.book = book })
	self.tell(true)
}

func TestBurnerHomeKeepsTheLoginsWithMailOff(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(0)
		box.status = &sidecarDeskStatus{enabled: false, indexer: SidecarMailIndexerUnknown}
		box.book = testMailOffBook(testLogins()...)
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		home.act(home.Start)
		now := home.GetSnapshot()
		if now.Body != SidecarBurnerHomeOff || now.LoginCount != 3 || testLoginNames(now) != "Atlas, bank, (router)" {
			t.Fatalf("with mail off the home is %q with %d logins: %s", now.Body, now.LoginCount, testLoginNames(now))
		}
		if bank := now.Logins.Get(1); bank.PageKey == "" || !bank.HasPassword || !bank.HasCode || bank.HasNotes || bank.Username != "sam" {
			t.Errorf("a login is %+v", bank)
		}
		// nothing that needs mail
		if now.CanWrite || now.CanAddInbox || now.Create != nil || now.InboxCount != 0 || now.GroupCount != 0 || now.CategoryCount != 0 ||
			now.Codes.Len() != 0 {
			t.Errorf("with mail off the home offers mail: %+v", now)
		}
		if errorIds := now.InboxesErrorId + now.GroupsErrorId + now.CategoriesErrorId + now.LoginsErrorId; errorIds != "" {
			t.Errorf("with mail off the home fails with %s", errorIds)
		}
		if now.AddLoginKey == "" || now.LoginsNeedMail {
			t.Errorf("a login is added with %q, needs mail %t", now.AddLoginKey, now.LoginsNeedMail)
		}

		for _, vector := range [][2]string{{"BANK.example", "bank"}, {"sam", "Atlas, bank"}, {"router", "(router)"}, {"nothing", ""}, {"", "Atlas, bank, (router)"}} {
			home.act(func() { home.Search(vector[0]) })
			if now = home.GetSnapshot(); testLoginNames(now) != vector[1] || now.LoginCount != 3 {
				t.Errorf("a search for %q finds %s of %d", vector[0], testLoginNames(now), now.LoginCount)
			}
		}
	})
}

// Turning mail on broke off, so its addresses can't be read: the home says that mail
// is off, which the network itself says, and not that it couldn't load. Where the
// network's word was not read, or it has mail on, the failure stands.
func TestBurnerHomeSaysMailIsOffWhereTurningItOnBrokeOff(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(0)
		box.status = &sidecarDeskStatus{off: true, indexer: SidecarMailIndexerUnknown}
		box.book = testMailOffBook()
		box.book.unavailable = map[string]string{
			sidecarDeskPartAddresses: "MAIL_REFUSED", sidecarDeskPartGroups: "MAIL_REFUSED", sidecarDeskPartCategories: "MAIL_REFUSED",
			sidecarDeskPartVault: sidecarMailErrorNoMailbox,
		}
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		now := home.act(home.Start)
		if now.Body != SidecarBurnerHomeOff || !now.LoginsNeedMail || now.InboxesErrorId+now.GroupsErrorId+now.CategoriesErrorId+now.LoginsErrorId != "" {
			t.Errorf("where the network says mail is off the home is %+v", now)
		}
		for name, status := range map[string]*sidecarDeskStatus{"not read": {}, "on": {enabled: true}} {
			box.do(func() { box.status = status })
			if now = home.act(home.Refresh); now.Body != SidecarBurnerHomeMail || now.InboxesErrorId != "MAIL_REFUSED" || now.Create != nil {
				t.Errorf("where the network's word is %s the home is %+v", name, now)
			}
		}
	})
}

func TestBurnerHomeWithMailOffAndNoLogins(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(0)
		box.status = &sidecarDeskStatus{enabled: false, indexer: SidecarMailIndexerUnknown}
		box.book = testMailOffBook()
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		if now := home.act(home.Start); now.Body != SidecarBurnerHomeOff || now.LoginCount != 0 || now.AddLoginKey == "" || now.LoginsNeedMail || now.LoginsErrorId != "" {
			t.Errorf("a mailbox with no login is %+v", now)
		}

		// a network that never had mail has no vault: that is no error, and no login
		// can be added
		never := testMailOffBook()
		never.unavailable[sidecarDeskPartVault] = sidecarMailErrorNoMailbox
		now := home.act(func() { box.setBook(never) })
		if now.Body != SidecarBurnerHomeOff || !now.LoginsNeedMail || now.AddLoginKey != "" || now.LoginsErrorId != "" || now.LoginCount != 0 {
			t.Errorf("a network that never had mail is %+v", now)
		}

		// nor is mail to be turned on where the network has it on and this device no
		// mailbox yet
		box.do(func() { box.status = &sidecarDeskStatus{enabled: true, indexer: SidecarMailIndexerUnknown} })
		if now = home.act(home.Refresh); now.Body != SidecarBurnerHomeOff || now.LoginsNeedMail || now.AddLoginKey != "" {
			t.Errorf("a device with no mailbox yet is %+v", now)
		}
		box.do(func() { box.status = &sidecarDeskStatus{enabled: false, indexer: SidecarMailIndexerUnknown} })
		home.act(home.Refresh)

		// a vault that can't be read says so, whatever the mail is
		for _, errorId := range []string{"MAIL_UNAVAILABLE", SidecarMailErrorNotConsented} {
			unreadable := testMailOffBook()
			unreadable.unavailable[sidecarDeskPartVault] = errorId
			now = home.act(func() { box.setBook(unreadable) })
			if now.Body != SidecarBurnerHomeOff || now.LoginsErrorId != errorId || now.LoginsNeedMail || now.AddLoginKey != "" {
				t.Errorf("a vault that fails with %s is %+v", errorId, now)
			}
		}

		// nor is one added where this page holds no secrets, or by a book that may be old
		inApp := testMailOffBook(testLogins()...)
		inApp.secretsBlocked = SidecarMailSecretsInApp
		if now = home.act(func() { box.setBook(inApp) }); now.AddLoginKey != "" || now.LoginCount != 3 {
			t.Errorf("a page with no secrets is %+v", now)
		}
	})
}

// Mail that comes on while the home is open brings its lists, and takes no login
// away: one that a category holds is there, and the others stay.
func TestBurnerHomeKeepsTheLoginsAsMailComesOn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(0)
		box.status = &sidecarDeskStatus{enabled: false, indexer: SidecarMailIndexerUnknown}
		box.book = testMailOffBook(testLogins()...)
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		home.act(home.Start)

		on := testMailBook()
		on.categories[0].sites = testLogins()[:1]
		on.entries = testLogins()[1:]
		box.do(func() { box.status = &sidecarDeskStatus{enabled: true, indexer: SidecarMailIndexerStanding} })
		home.act(func() { box.setBook(on) })
		now := home.GetSnapshot()
		if now.Body != SidecarBurnerHomeMail || now.CategoryCount != 1 || now.LoginCount != 2 || testLoginNames(now) != "Atlas, (router)" || !now.CanWrite {
			t.Errorf("with mail on the home is %q, %d categories, %d logins: %s", now.Body, now.CategoryCount, now.LoginCount, testLoginNames(now))
		}
		if now.AddLoginKey != "" {
			t.Error("with mail on a login is added with no address")
		}
		home.act(func() { home.Search("atlas") })
		if now = home.GetSnapshot(); testLoginNames(now) != "Atlas" || now.Categories.Len() != 0 {
			t.Errorf("a search finds %s and %d categories", testLoginNames(now), now.Categories.Len())
		}
	})
}

// A login that was changed is found and sorted by its new name at once, and no more
// by the old one: the home keeps the names it made of a book, and each read of the
// vault is another book.
func TestBurnerHomeFindsAChangedLoginByItsNewName(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(0)
		box.status = &sidecarDeskStatus{enabled: false, indexer: SidecarMailIndexerUnknown}
		box.book = testMailOffBook(testLogins()...)
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		home.act(home.Start)
		find := func(query string, names string) {
			t.Helper()
			home.act(func() { home.Search(query) })
			if now := home.GetSnapshot(); testLoginNames(now) != names {
				t.Errorf("a search for %q finds %q, not %q", query, testLoginNames(now), names)
			}
		}
		find("bank", "bank")

		// changed while the search shows it
		changed := testLogins()
		changed[0].title, changed[0].username, changed[0].urls = "A Ledger", "sam.two", []string{"https://ledger.example/in"}
		home.act(func() { box.setBook(testMailOffBook(changed...)) })
		if now := home.GetSnapshot(); testLoginNames(now) != "" || now.LoginCount != 3 {
			t.Errorf("by its old name it is still found: %q of %d", testLoginNames(now), now.LoginCount)
		}
		find("ledger", "A Ledger")
		find("sam.two", "A Ledger")
		find("", "A Ledger, Atlas, (router)")
	})
}

// Where only the status says that mail is off, the lists follow it with the same
// book, and a burned category's logins are the last.
func TestBurnerHomeFollowsTheStatusWithItsLogins(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(0)
		box.status = &sidecarDeskStatus{enabled: false, indexer: SidecarMailIndexerUnknown}
		logins := testLogins()
		box.book = testMailBook()
		box.book.addresses = nil
		box.book.groups = nil
		box.book.categories = []*sidecarDeskCategory{
			{label: "kite-0001", state: sidecarDeskCategoryBurned, sites: logins[:1]}, {label: "kite-0002", state: sidecarDeskCategoryLive, sites: logins[1:2]},
		}
		box.book.entries = logins[2:]
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		home.act(home.Start)
		now := home.GetSnapshot()
		if now.Body != SidecarBurnerHomeOff || testLoginNames(now) != "Atlas, (router), bank archived" || now.CategoryCount != 0 {
			t.Fatalf("with mail off by the status the home is %q: %s", now.Body, testLoginNames(now))
		}
		if bank := now.Logins.Get(2); bank.HasCode || bank.CanRotate {
			t.Errorf("a login of a burned category is %+v", bank)
		}
		if logins[0].burned {
			t.Error("the book was changed")
		}
		box.do(func() { box.status = &sidecarDeskStatus{enabled: true, indexer: SidecarMailIndexerNone} })
		home.act(home.Refresh)
		if now = home.GetSnapshot(); now.Body != SidecarBurnerHomeMail || now.CategoryCount != 1 || now.BurnedCount != 1 || testLoginNames(now) != "(router)" {
			t.Errorf("with mail on by the status the home is %q, %d categories: %s", now.Body, now.CategoryCount, testLoginNames(now))
		}
	})
}

func TestBurnerHomeShowsManyLoginsByPages(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailHome(0)
		sites := []*sidecarDeskSite{}
		for i := range 250 {
			sites = append(sites, &sidecarDeskSite{entryId: fmt.Sprintf("%d", i), title: fmt.Sprintf("Site %03d", 249-i)})
		}
		box.book = testMailOffBook(sites...)
		home := newTestBurnerHome(t, ownerCtx, box)
		defer home.Close()
		home.act(home.Start)
		for _, count := range []int{100, 200, 250, 250} {
			now := home.GetSnapshot()
			if now.Logins.Len() != count || now.LoginCount != 250 || now.LoginList.HasOlder != (count < 250) || now.Logins.Get(0).Name != "Site 000" {
				t.Fatalf("%d of %d logins, the first %q, more %t", now.Logins.Len(), now.LoginCount, now.Logins.Get(0).Name, now.LoginList.HasOlder)
			}
			home.act(home.LoadMoreLogins)
		}
	})
}

func testManyLogins(count int) *sidecarDeskBook {
	sites := []*sidecarDeskSite{}
	for i := range count {
		sites = append(sites, &sidecarDeskSite{
			entryId: fmt.Sprintf("%d", i), title: fmt.Sprintf("Site %d", i*7919%count), username: fmt.Sprintf("sam+%d@net.example", i),
			urls: []string{fmt.Sprintf("https://site-%d.example/account/signin", i)}, hasPassword: true,
		})
	}
	return testMailOffBook(sites...)
}

// A letter typed in the search costs what it finds, not what is saved: the logins
// are sorted once for each book.
func TestBurnerHomeSearchCostsNoMoreWithManyLogins(t *testing.T) {
	cost := func(count int) sidecarUpdateCost {
		var cost sidecarUpdateCost
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			box := newTestMailHome(0)
			box.book = testManyLogins(count)
			home := newTestBurnerHome(t, ownerCtx, box)
			defer home.Close()
			home.act(home.Start)
			home.app.keepNone = true
			cost = measureSidecarUpdate(t, func(i int) {
				// one login, or none
				home.Search([]string{"site-42.example", "nothing"}[i%2])
				time.Sleep(time.Second)
				synctest.Wait()
			})
			home.act(func() { home.Search("site-42.example") })
			if now := home.GetSnapshot(); now.LoginCount != count || now.Logins.Len() != 1 {
				t.Errorf("a search finds %d of %d", now.Logins.Len(), now.LoginCount)
			}
		})
		return cost
	}
	checkSidecarUpdateCost(t, "a letter in the search of the logins", cost(100), cost(5000))
}

// What a letter takes with 5,000 logins saved, and what a new book takes, which
// each letter would take if the logins were sorted for it.
func BenchmarkBurnerHomeOfManyLogins(b *testing.B) {
	for _, vector := range []struct {
		name    string
		newBook bool
	}{{name: "letter"}, {name: "book", newBook: true}} {
		b.Run(vector.name, func(b *testing.B) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			box := newTestMailHome(0)
			home := newSidecarBurnerHomeViewController(ctx, box, newSidecarMailDesk(ctx, box, defaultSidecarMailDeskSettings()), defaultSidecarBurnerHomeSettings())
			defer home.Close()
			state := sidecarBurnerHomeState{book: testManyLogins(5000)}
			home.workOut(&state)
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				if vector.newBook {
					book := *state.book
					state.book = &book
				}
				state.query = "site"[:1+i%4]
				home.workOut(&state)
			}
			if state.loginCount != 5000 || len(state.logins.rows) != 100 {
				b.Fatalf("%d logins, %d rows", state.loginCount, len(state.logins.rows))
			}
		})
	}
}

// A vault whose logins stand under no category.
type testMailLooseVault struct {
	*testMailVault
}

func (self *testMailLooseVault) putLogin(ctx context.Context, change *sidecarDeskLoginChange) error {
	if change.entryId != "" || change.address != nil {
		return self.testMailVault.putLogin(ctx, change)
	}
	return self.write(ctx, fmt.Sprintf("new %q %q", *change.name, *change.password), func() {
		self.do(func() {
			book := *self.book
			book.entries = append(slices.Clone(book.entries), &sidecarDeskSite{entryId: "99999999-9999-9999-9999-999999999999", title: *change.name, hasPassword: true})
			self.book = &book
		})
	})
}

func openTestMailLogins(t *testing.T, ctx context.Context, key string) (*testMailLooseVault, *SidecarMailCategoryViewController) {
	vault := &testMailLooseVault{testMailVault: newTestMailVault()}
	vault.do(func() {
		vault.book = testMailOffBook(testLogins()...)
		vault.secrets[testLoginBank] = &sidecarDeskSecrets{password: testMailPassword, live: true}
	})
	desk := newSidecarMailDesk(ctx, vault, defaultSidecarMailDeskSettings())
	category := newSidecarMailCategoryViewController(ctx, vault, desk, defaultSidecarMailCategorySettings())
	category.ShowCategory(key)
	if now := category.GetSnapshot(); now.Name != "" && sidecarMailLoginsKeyed(key) {
		t.Errorf("before it is read the page is called %q", now.Name)
	}
	category.Start()
	sidecarViewSettle()
	return vault, category
}

func TestMailCategoryOpensALoginWithMailOff(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault, category := openTestMailLogins(t, ctx, sidecarMailLoginKey+testLoginBank)
		defer category.Close()
		now := category.GetSnapshot()
		if now.Read.State != SidecarReadContent || now.State != SidecarMailCategoryLogins || now.Name != "bank" || now.LoginCount != 1 || now.Logins.Len() != 1 {
			t.Fatalf("a login opens as %+v, read %+v", now, now.Read)
		}
		if now.CanManage || now.Addresses.Len() != 0 || now.CanAddLogin || !now.CanEditLogins || now.MailUnread != nil || now.Mail.Len() != 0 {
			t.Errorf("a login with no category offers %+v", now)
		}
		if requests := vault.takeRequests(); len(requests) != 0 {
			t.Errorf("its mail was asked for: %+v", requests)
		}

		// the password asks for an unlock, as everywhere
		category.Reveal(testLoginBank, SidecarMailSecretPassword)
		testMailSettle()
		now = category.GetSnapshot()
		if now.Unlock == nil || now.Unlock.Name != "bank" || now.Reveal != nil {
			t.Fatalf("a password shows without an unlock: %+v", now)
		}
		category.Unlocked(now.Unlock.Number, true)
		testMailSettle()
		if now = category.GetSnapshot(); now.Reveal == nil || category.RevealedText(now.Reveal.Number) != testMailPassword {
			t.Fatalf("the password does not show: %+v", now.Reveal)
		}

		// it goes while its page is open
		vault.do(func() { vault.book = testMailOffBook(testLogins()[1:]...) })
		vault.tell(true)
		sidecarViewSettle()
		if now = category.GetSnapshot(); now.Read.State != SidecarReadEmpty || now.Reveal != nil || now.Logins.Len() != 0 ||
			now.Name != "" || now.State != SidecarMailCategoryLogins {
			t.Errorf("a login that is gone shows %+v, read %+v", now, now.Read)
		}
		// and a vault that can't be read is not a login that is gone
		vault.do(func() {
			vault.book = testMailOffBook()
			vault.book.unavailable[sidecarDeskPartVault] = "MAIL_UNAVAILABLE"
		})
		vault.tell(true)
		sidecarViewSettle()
		if now = category.GetSnapshot(); now.Read.State != SidecarReadContent || now.VaultErrorId != "MAIL_UNAVAILABLE" {
			t.Errorf("a vault that can't be read shows %+v, read %+v", now, now.Read)
		}
	})
}

// A login of a category that was burned is the vault's own entry, whichever page it
// is opened on: what may still be changed of it is, and its password is not rotated.
func TestMailCategoryTreatsABurnedLoginAlikeOnBothPages(t *testing.T) {
	for _, key := range []string{testMailLabel, sidecarMailLoginKey + testLoginBank} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			vault, category := openTestMailLogins(t, ctx, key)
			defer category.Close()
			vault.do(func() {
				// mail is off, and what the categories were is still known
				vault.book = testMailBook()
				vault.book.place = &sidecarDeskPlace{mode: sidecarDeskPlaceOff}
				vault.book.addresses = nil
				vault.book.categories[0].state = sidecarDeskCategoryBurned
				vault.book.categories[0].sites = testLogins()[:1]
			})
			vault.tell(true)
			sidecarViewSettle()
			now := category.GetSnapshot()
			if now.Logins.Len() != 1 {
				t.Fatalf("%s has %d logins", key, now.Logins.Len())
			}
			if login := now.Logins.Get(0); login.Key != testLoginBank || login.Group != SidecarMailLoginArchived || login.CanRotate || login.HasCode || now.CanManage {
				t.Errorf("on %s a burned login is %+v", key, login)
			}

			category.OpenPasswordRotation(testLoginBank)
			category.Reveal(testLoginBank, SidecarMailSecretCode)
			testMailSettle()
			if now = category.GetSnapshot(); now.PasswordRotation != nil || now.Unlock != nil {
				t.Errorf("on %s a burned login's password is rotated, or its code asked for: %+v", key, now)
			}
			vault.checkWrites(t)

			category.OpenLoginForm(testLoginBank)
			category.EditLoginUsername("sam.two")
			category.EditLoginPassword("typed")
			category.SaveLogin()
			sidecarViewSettle()
			vault.checkWrites(t, "put "+testLoginBank+` username="sam.two" password="typed"`)
			if now = category.GetSnapshot(); now.Logins.Len() != 1 || now.Logins.Get(0).Username != "sam.two" || now.Logins.Get(0).Group != SidecarMailLoginArchived {
				t.Errorf("on %s after Save it shows %+v", key, now.Logins.getAll())
			}
		})
	}
}

// The page of a login stays the login's as mail comes on, and in the category it
// then has.
func TestMailCategoryKeepsALoginAsMailComesOn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault, category := openTestMailLogins(t, ctx, sidecarMailLoginKey+testLoginBank)
		defer category.Close()
		vault.do(func() {
			vault.book = testMailBook()
			vault.book.categories[0].sites = testLogins()[:1]
		})
		vault.tell(true)
		sidecarViewSettle()
		if now := category.GetSnapshot(); now.Read.State != SidecarReadContent || now.Name != "bank" || now.State != SidecarMailCategoryLogins {
			t.Errorf("the login shows %+v, read %+v", now, now.Read)
		}
	})
}

// A login with no name of its own is called by who signs in.
func TestMailCategoryCallsALoginByItsUsername(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		_, category := openTestMailLogins(t, ctx, sidecarMailLoginKey+testLoginNote)
		defer category.Close()
		if now := category.GetSnapshot(); now.Name != "router" || now.Logins.Len() != 1 || now.Logins.Get(0).Name != "" {
			t.Errorf("a login with no name is %+v", now)
		}
	})
}

func TestMailCategoryAddsALoginWithNoAddress(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault, category := openTestMailLogins(t, ctx, sidecarMailLoginsKey)
		defer category.Close()
		now := category.GetSnapshot()
		if now.State != SidecarMailCategoryLogins || now.Name != "" || now.LoginCount != 3 || !now.CanAddLogin || now.CanManage {
			t.Fatalf("the logins are %+v", now)
		}
		category.OpenLoginForm("")
		category.EditLoginName(" Shop ")
		category.EditLoginPassword("typed")
		testMailSettle()
		if form := category.GetSnapshot().Form; form == nil || form.Address != "" || !form.CanSave {
			t.Fatalf("the form is %+v", form)
		}
		category.SaveLogin()
		// a second press while it is on its way
		category.SaveLogin()
		sidecarViewSettle()
		vault.checkWrites(t, `new "Shop" "typed"`)
		if now = category.GetSnapshot(); now.LoginCount != 4 || now.Form == nil || now.Form.Task.State != SidecarMailTaskDone {
			t.Errorf("after it there are %d logins, the form %+v", now.LoginCount, now.Form)
		}
	})
}

func TestMailSearchFindsLoginsWithNoCategory(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailSearch(10)
		source.book.entries = append(testLogins(), &sidecarDeskSite{entryId: "burned", title: "Bank of old", burned: true})
		for i := range 5 {
			source.book.categories = append(source.book.categories, &sidecarDeskCategory{
				label: fmt.Sprintf("wren-%04d", i), state: sidecarDeskCategoryLive, sites: []*sidecarDeskSite{{title: "Router"}},
			})
		}
		view := source.start(ctx)
		defer view.Close()
		for _, vector := range [][2]string{{"bank", "bank"}, {"router", "Router, Router, Router, router"}, {"corner", "Corner Shop"}} {
			testSearchFor(view, vector[0])
			names := []string{}
			for _, found := range view.GetSnapshot().Categories.getAll() {
				names = append(names, found.Name)
				if found.Category == "" {
					t.Errorf("%s opens nothing", found.Name)
				}
			}
			if strings.Join(names, ", ") != vector[1] {
				t.Errorf("%q finds %q", vector[0], names)
			}
			time.Sleep(time.Second)
		}
	})
}
