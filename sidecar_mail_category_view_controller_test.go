//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_category_view_controller_test.go -- a category's screens against a
// vault of the test's own: what may be seen and when it is gone, and that what a
// person asks for is written once.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

const (
	testMailLabel     = "otter-52"
	testMailShop      = "shop@otter-52.net.example"
	testMailLogin     = "33333333-3333-3333-3333-333333333333"
	testMailPassword  = "example password"
	testMailOldPrefix = "Until Jan 1, 2000:"
)

// A one-time code of the tests' vault, or of its mail.
type sidecarDeskCode struct {
	code string
	// a login's, which entryId names, or a message's
	fromLogin bool
	entryId   string
	// where the message came
	address string
	// when it was made or received, and when it ends, 0 for not known
	timeMillis    int64
	expiresMillis int64
}

// A mailbox with a vault. It writes what it is asked at once, and answers as
// writeErr says.
type testMailVault struct {
	*testMailbox
	secrets map[string]*sidecarDeskSecrets
	codes   []*sidecarDeskCode
	uses    []*SidecarMailUse

	asksItself bool
	secretErr  error
	// what a write answers; it is made all the same where made is true
	writeErr error
	made     bool
	// a write answers once this closes, nil for at once
	writeWait chan struct{}
	drawErr   error
	draws     int
	rules     []sidecarDeskPasswordRules
	created   *sidecarDeskCreated

	secretReads []string
	codeReads   int
	writes      []string

	// the end of the login, its review and where its act is
	endReview  sidecar.MailLoginEndReview
	endSteps   sidecar.MailLoginEndState
	endReviews int
}

func newTestMailVault() *testMailVault {
	self := &testMailVault{
		testMailbox: newTestMailbox(100),
		secrets: map[string]*sidecarDeskSecrets{
			testMailLogin: {password: testMailPassword, notes: "some notes", live: true},
		},
		created: &sidecarDeskCreated{address: "store@crane-7.net.example", label: "crane-7", entryId: "44444444-4444-4444-4444-444444444444"},
	}
	self.setLogins(testMailSiteOf(testMailLogin, "Corner Shop"))
	mailAt := self.mailAt
	self.mailAt = func(i int) *sidecarDeskMail {
		mail := mailAt(i)
		if i%2 == 0 {
			mail.address = testMailShop
			mail.burnerLabel = testMailLabel
			mail.categoryLabel = testMailLabel
		}
		return mail
	}
	return self
}

func testMailSiteOf(entryId string, title string) *sidecarDeskSite {
	return &sidecarDeskSite{
		entryId: entryId, address: testMailShop, title: title, username: "shopper", hasPassword: true, hasNotes: true, hasCode: true,
	}
}

// Puts another book in place of the one there is, with the category changed.
func (self *testMailVault) setCategory(change func(category *sidecarDeskCategory)) {
	self.do(func() {
		book := *self.book
		category := *book.categories[0]
		change(&category)
		book.categories = []*sidecarDeskCategory{&category}
		self.book = &book
	})
}

func (self *testMailVault) setLogins(sites ...*sidecarDeskSite) {
	self.setCategory(func(category *sidecarDeskCategory) {
		category.sites = sites
	})
}

func (self *testMailVault) readSecrets(ctx context.Context, entryId string) (*sidecarDeskSecrets, error) {
	var delay time.Duration
	self.do(func() {
		self.secretReads = append(self.secretReads, entryId)
		delay = self.delay
	})
	if err := sidecarViewWait(ctx, delay); err != nil {
		return nil, err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.secretErr != nil {
		return nil, self.secretErr
	}
	secrets, ok := self.secrets[entryId]
	if !ok {
		return nil, &sidecarReadError{id: "MAIL_INVALID"}
	}
	copied := *secrets
	return &copied, nil
}

// Whether the person is asked by the vault, as a daemon does.
func (self *testMailVault) unlocksItself() bool {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.asksItself
}

func (self *testMailVault) readSecret(ctx context.Context, entryId string, secret string) (*sidecarDeskSecret, error) {
	if secret == SidecarMailSecretCode {
		now := time.Now().UnixMilli()
		self.lock.Lock()
		defer self.lock.Unlock()
		self.codeReads += 1
		if self.secretErr != nil {
			return nil, self.secretErr
		}
		for _, code := range self.codes {
			if code.fromLogin && code.entryId == entryId && now < code.expiresMillis {
				return &sidecarDeskSecret{text: code.code, expiresMillis: code.expiresMillis}, nil
			}
		}
		return &sidecarDeskSecret{}, nil
	}
	secrets, err := self.readSecrets(ctx, entryId)
	if err != nil {
		return nil, err
	}
	if secret == SidecarMailSecretNotes {
		return &sidecarDeskSecret{text: secrets.notes}, nil
	}
	return &sidecarDeskSecret{text: secrets.password}, nil
}

func (self *testMailVault) rotatePassword(ctx context.Context, entryId string, password string, note string) error {
	return sidecarMailRotatePassword(ctx, entryId, password, note, self.readSecrets, self.putLogin)
}

func (self *testMailVault) readCodes(ctx context.Context, sinceMillis int64) ([]*sidecarDeskCode, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.codeReads += 1
	return self.codes, nil
}

func (self *testMailVault) readUses(ctx context.Context, entryId string) ([]*SidecarMailUse, error) {
	var delay time.Duration
	self.do(func() { delay = self.delay })
	if err := sidecarViewWait(ctx, delay); err != nil {
		return nil, err
	}
	return self.uses, nil
}

func (self *testMailVault) drawPassword(ctx context.Context, rules *sidecarDeskPasswordRules) (string, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.drawErr != nil {
		return "", self.drawErr
	}
	self.draws += 1
	self.rules = append(self.rules, *rules)
	return fmt.Sprintf("drawn %d", self.draws), nil
}

// Writes one thing: change makes it.
func (self *testMailVault) write(ctx context.Context, what string, change func()) error {
	var delay time.Duration
	var wait chan struct{}
	self.do(func() {
		self.presses = append(self.presses, ctx)
		self.writes = append(self.writes, what)
		delay = self.flagDelay
		wait = self.writeWait
	})
	if err := sidecarViewWait(ctx, delay); err != nil {
		return err
	}
	if wait != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wait:
		}
	}
	err, made := func() (error, bool) {
		self.lock.Lock()
		defer self.lock.Unlock()
		return self.writeErr, self.writeErr == nil || self.made
	}()
	if made {
		change()
		self.tell(true)
	}
	return err
}

func (self *testMailVault) setCategoryPaused(ctx context.Context, address string, paused bool) error {
	return self.write(ctx, fmt.Sprintf("pause %s %t", address, paused), func() {
		self.setCategory(func(category *sidecarDeskCategory) {
			category.state = sidecarDeskCategoryLive
			if paused {
				category.state = sidecarDeskCategoryPaused
			}
		})
	})
}

func (self *testMailVault) burnCategory(ctx context.Context, address string) error {
	return self.write(ctx, "burn "+address, func() {
		self.setCategory(func(category *sidecarDeskCategory) {
			category.state = sidecarDeskCategoryBurned
		})
	})
}

func (self *testMailVault) rotateAddress(ctx context.Context, address string, stopNow bool) (*sidecarDeskRotated, error) {
	rotated := &sidecarDeskRotated{address: "shop@wren-3.net.example", label: "wren-3", previousAddress: address, endsMillis: 1000}
	if stopNow {
		rotated.endsMillis = 0
	}
	err := self.write(ctx, fmt.Sprintf("rotate %s %t", address, stopNow), func() {
		self.setCategory(func(category *sidecarDeskCategory) {
			history := []*sidecarDeskCategoryAddress{}
			for _, before := range category.history {
				copied := *before
				if copied.current {
					copied.current = false
					copied.rotatedMillis = time.Now().UnixMilli()
					copied.endsMillis = rotated.endsMillis
				}
				history = append(history, &copied)
			}
			category.history = append(history, &sidecarDeskCategoryAddress{
				address: rotated.address, label: rotated.label, current: true, state: sidecarDeskCategoryLive,
			})
			category.label = rotated.label
			category.currentAddress = rotated.address
		})
	})
	if err != nil {
		return nil, err
	}
	return rotated, nil
}

func (self *testMailVault) putLogin(ctx context.Context, change *sidecarDeskLoginChange) error {
	parts := []string{"put " + change.entryId}
	for _, field := range []struct {
		name  string
		value *string
	}{
		{"address", change.address}, {"name", change.name}, {"url", change.url}, {"username", change.username},
		{"password", change.password}, {"notes", change.notes},
	} {
		if field.value != nil {
			parts = append(parts, fmt.Sprintf("%s=%q", field.name, *field.value))
		}
	}
	return self.write(ctx, strings.Join(parts, " "), func() {
		self.do(func() {
			entryId := change.entryId
			if entryId == "" {
				entryId = "55555555-5555-5555-5555-555555555555"
			}
			secrets := &sidecarDeskSecrets{live: true}
			if held, ok := self.secrets[entryId]; ok {
				*secrets = *held
			}
			if change.password != nil {
				secrets.password = *change.password
			}
			if change.notes != nil {
				secrets.notes = *change.notes
			}
			self.secrets[entryId] = secrets
		})
		self.setCategory(func(category *sidecarDeskCategory) {
			sites := []*sidecarDeskSite{}
			site := testMailSiteOf(change.entryId, "")
			for _, held := range category.sites {
				if held.entryId == change.entryId {
					copied := *held
					site = &copied
				} else {
					sites = append(sites, held)
				}
			}
			if change.entryId == "" {
				site.entryId = "55555555-5555-5555-5555-555555555555"
				site.username = ""
			}
			if change.name != nil {
				site.title = *change.name
			}
			if change.address != nil {
				site.address = *change.address
			}
			if change.username != nil {
				site.username = *change.username
			}
			category.sites = append(sites, site)
		})
	})
}

func (self *testMailVault) createCategory(ctx context.Context, site string) (*sidecarDeskCreated, error) {
	err := self.write(ctx, "create "+site, func() {})
	if err != nil {
		return nil, err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	created := *self.created
	return &created, nil
}

func (self *testMailVault) takeWrites() []string {
	self.lock.Lock()
	defer self.lock.Unlock()
	writes := self.writes
	self.writes = nil
	return writes
}

func (self *testMailVault) checkWrites(t *testing.T, writes ...string) {
	t.Helper()
	if got := self.takeWrites(); !slices.Equal(got, writes) {
		t.Fatalf("wrote %q, not %q", got, writes)
	}
}

func openTestMailCategory(ctx context.Context, vault *testMailVault) *SidecarMailCategoryViewController {
	desk := newSidecarMailDesk(ctx, vault, defaultSidecarMailDeskSettings())
	category := newSidecarMailCategoryViewController(ctx, vault, desk, defaultSidecarMailCategorySettings())
	category.ShowCategory(testMailLabel)
	category.Start()
	sidecarViewSettle()
	return category
}

// The snapshot as an app that prints it would show it.
func testMailCategoryText(t *testing.T, category *SidecarMailCategoryViewController) string {
	t.Helper()
	text, err := json.Marshal(category.GetSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// Asks for a secret, and unlocks the device where the controller asks for that.
func testMailReveal(category *SidecarMailCategoryViewController, entryId string, secret string) {
	category.Reveal(entryId, secret)
	testMailUnlock(category)
}

func testMailShowNotes(category *SidecarMailCategoryViewController) {
	category.ShowLoginNotes()
	testMailUnlock(category)
}

// Settles in a moment, while what takes longer still shows or still waits.
func testMailSettle() {
	time.Sleep(100 * time.Millisecond)
	synctest.Wait()
}

func testMailUnlock(category *SidecarMailCategoryViewController) {
	testMailSettle()
	if unlock := category.GetSnapshot().Unlock; unlock != nil {
		category.Unlocked(unlock.Number, true)
		testMailSettle()
	}
}

func TestMailCategoryShows(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		category := openTestMailCategory(ctx, vault)
		snapshot := category.GetSnapshot()
		if snapshot.Read.State != SidecarReadContent || snapshot.Label != testMailLabel || snapshot.State != SidecarMailCategoryLive || !snapshot.CanManage {
			t.Fatalf("it shows %+v, read %+v", snapshot, snapshot.Read)
		}
		if snapshot.LoginCount != 1 || snapshot.Logins.Len() != 1 || snapshot.LoginsByGroup || snapshot.CanSearchLogins {
			t.Fatalf("%d logins, %d rows", snapshot.LoginCount, snapshot.Logins.Len())
		}
		login := snapshot.Logins.Get(0)
		if login.Name != "Corner Shop" || login.Group != SidecarMailLoginCurrent || !login.CanRotate || !login.HasCode {
			t.Fatalf("a login is %+v", login)
		}
		if snapshot.Addresses.Len() != 2 || !snapshot.Addresses.Get(0).Current || snapshot.Addresses.Get(1).Label != "heron-11" {
			t.Fatalf("%d addresses", snapshot.Addresses.Len())
		}
		// the latest of its inbox alone, and no secret was read
		if snapshot.Mail.Len() != 3 || snapshot.MailRead.State != SidecarReadContent {
			t.Fatalf("%d messages, read %+v", snapshot.Mail.Len(), snapshot.MailRead)
		}
		requests := vault.takeRequests()
		if len(requests) != 1 || requests[0].category != testMailLabel || requests[0].limit != 3 {
			t.Fatalf("asked for %+v", requests)
		}
		if len(testMailHeld(vault, &vault.secretReads)) != 0 || testMailHeld(vault, &vault.codeReads) != 0 {
			t.Fatal("a secret was read that nobody asked for")
		}

		// a change of the inbox reads it again, once
		vault.tell(false)
		sidecarViewSettle()
		if requests := vault.takeRequests(); len(requests) != 1 {
			t.Fatalf("asked %d times", len(requests))
		}

		// an earlier label finds the same category
		category.ShowCategory("heron-11")
		sidecarViewSettle()
		if snapshot := category.GetSnapshot(); snapshot.Label != testMailLabel || snapshot.LoginCount != 1 {
			t.Fatalf("heron-11 is %+v", snapshot)
		}
		category.ShowCategory("no-such")
		sidecarViewSettle()
		if snapshot := category.GetSnapshot(); snapshot.Read.State != SidecarReadEmpty || snapshot.CanManage {
			t.Fatalf("a category there is not is %+v", snapshot.Read)
		}
	})
}

func TestMailCategoryRevealsWhatWasAskedFor(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		category := openTestMailCategory(ctx, vault)
		testMailReveal(category, testMailLogin, SidecarMailSecretPassword)
		testMailSettle()
		reveal := category.GetSnapshot().Reveal
		if reveal == nil || reveal.EntryId != testMailLogin || reveal.Read.State != SidecarReadContent {
			t.Fatalf("it shows %+v", reveal)
		}
		if text := category.RevealedText(reveal.Number); text != testMailPassword {
			t.Fatalf("the password is %q", text)
		}
		if category.RevealedText(reveal.Number+1) != "" || category.RevealedText(0) != "" {
			t.Fatal("another reveal's number answers this one")
		}
		if strings.Contains(testMailCategoryText(t, category), testMailPassword) {
			t.Fatal("the password is in the snapshot")
		}

		// it is gone with the screen before Stop returns, and does not come back
		category.Stop()
		if category.RevealedText(reveal.Number) != "" {
			t.Fatal("the password outlived the screen")
		}
		category.Start()
		testMailSettle()
		if category.GetSnapshot().Reveal != nil || category.RevealedText(reveal.Number) != "" || len(testMailHeld(vault, &vault.secretReads)) != 1 {
			t.Fatal("the password came back by itself")
		}

		// asked for twice it hides
		testMailReveal(category, testMailLogin, SidecarMailSecretNotes)
		testMailSettle()
		number := category.GetSnapshot().Reveal.Number
		testMailReveal(category, testMailLogin, SidecarMailSecretNotes)
		testMailSettle()
		if category.GetSnapshot().Reveal != nil || category.RevealedText(number) != "" {
			t.Fatal("it did not hide")
		}

		// nothing shows of a login there is not, nor of a field it has not
		testMailReveal(category, "66666666-6666-6666-6666-666666666666", SidecarMailSecretPassword)
		testMailReveal(category, testMailLogin, "passkey")
		testMailSettle()
		if category.GetSnapshot().Reveal != nil || len(testMailHeld(vault, &vault.secretReads)) != 2 {
			t.Fatalf("read %q", testMailHeld(vault, &vault.secretReads))
		}
	})
}

func TestMailCategoryDropsALateSecret(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		category := openTestMailCategory(ctx, vault)
		vault.do(func() { vault.delay = time.Second })

		// the answer comes after the screen is gone, and after a change of the book
		testMailReveal(category, testMailLogin, SidecarMailSecretPassword)
		time.Sleep(time.Millisecond)
		number := category.GetSnapshot().Reveal.Number
		category.Stop()
		time.Sleep(2 * time.Second)
		if category.RevealedText(number) != "" {
			t.Fatal("a late password shows on a screen that is gone")
		}
		vault.do(func() { vault.delay = 0 })
		category.Start()
		testMailSettle()

		testMailReveal(category, testMailLogin, SidecarMailSecretPassword)
		testMailSettle()
		number = category.GetSnapshot().Reveal.Number
		vault.setLogins(testMailSiteOf(testMailLogin, "Another Shop"))
		vault.tell(true)
		testMailSettle()
		if category.GetSnapshot().Reveal != nil || category.RevealedText(number) != "" {
			t.Fatal("a password stayed while its login changed")
		}

		// another member's screen has nothing of this one's
		testMailReveal(category, testMailLogin, SidecarMailSecretPassword)
		testMailSettle()
		number = category.GetSnapshot().Reveal.Number
		vault.do(func() { vault.left = true })
		if category.RevealedText(number) != "" {
			t.Fatal("a password shows after its member left")
		}
		testMailSettle()
		if snapshot := category.GetSnapshot(); snapshot.Read.State != SidecarReadNotAllowed || snapshot.Reveal != nil || snapshot.Logins.Len() != 0 {
			t.Fatalf("after its member left it shows %+v", snapshot)
		}
	})
}

// Stop clears on the caller's thread what an action made before it has yet to
// use.
func TestMailCategoryStopsAheadOfItsActions(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		category := openTestMailCategory(ctx, vault)
		category.OpenLoginForm("")
		category.EditLoginPassword("typed")
		testMailReveal(category, testMailLogin, SidecarMailSecretPassword)
		testMailSettle()

		// another category's form has none of it, and Stop is not undone by a move
		// that was made before it
		opens := false
		category.do(func() {
			category.Stop()
			category.ShowCategory("other")
			category.do(func() {
				opens = category.secretsOpen
				if category.draft != nil {
					t.Error("what was typed for the last category stays")
				}
			})
		})
		testMailSettle()
		if opens || category.secretsOpen {
			t.Error("a hidden screen answers secrets")
		}
		// nor by a start
		category.do(func() {
			category.Start()
			category.Stop()
		})
		category.do(func() { opens = category.secretsOpen })
		testMailSettle()
		if opens {
			t.Error("a start opened a screen that was hidden again")
		}

		// what is on its way when Stop clears the form and the reveal ends quietly
		category.ShowCategory(testMailLabel)
		category.Start()
		testMailSettle()
		category.OpenLoginForm(testMailLogin)
		testMailReveal(category, testMailLogin, SidecarMailSecretPassword)
		testMailSettle()
		ran := 0
		category.do(func() {
			category.Stop()
			category.readReveal(0)
			ran += 1
		})
		category.do(func() {
			category.checkNewLogin(1)
			ran += 1
		})
		testMailSettle()
		if ran != 2 || category.GetSnapshot().Reveal != nil {
			t.Errorf("%d of 2 actions ended", ran)
		}
	})
}

func TestMailCategoryAsksForTheSendersAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		vault.uses = []*SidecarMailUse{{Domain: "shop.example"}}
		category := openTestMailCategory(ctx, vault)
		vault.do(func() { vault.delay = time.Second })
		category.ShowUses(testMailLogin)
		time.Sleep(time.Millisecond)
		category.Stop()
		category.Start()
		sidecarViewSettle()
		if snapshot := category.GetSnapshot(); snapshot.UsedEntryId != "" {
			t.Fatalf("a read that ended with the screen is %+v", snapshot.UsedRead)
		}
		category.ShowUses(testMailLogin)
		sidecarViewSettle()
		if snapshot := category.GetSnapshot(); snapshot.UsedRead.State != SidecarReadContent || snapshot.Used.Len() != 1 {
			t.Fatalf("the senders are %+v", snapshot.UsedRead)
		}
	})
}

func TestMailCategoryCodeEndsAndTheNextComes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		category := openTestMailCategory(ctx, vault)
		code := func(text string, live time.Duration) *sidecarDeskCode {
			return &sidecarDeskCode{entryId: testMailLogin, fromLogin: true, code: text, expiresMillis: time.Now().Add(live).UnixMilli()}
		}
		fromMail := code("999999", time.Hour)
		fromMail.fromLogin = false
		vault.do(func() { vault.codes = []*sidecarDeskCode{fromMail, code("123456", 900*time.Millisecond)} })
		testMailReveal(category, testMailLogin, SidecarMailSecretCode)
		time.Sleep(10 * time.Millisecond)
		reveal := category.GetSnapshot().Reveal
		if category.RevealedText(reveal.Number) != "123456" || reveal.ExpiresMillis == 0 {
			t.Fatalf("the code is %q, %+v", category.RevealedText(reveal.Number), reveal)
		}
		vault.do(func() { vault.codes = []*sidecarDeskCode{code("654321", 2*time.Second)} })
		time.Sleep(time.Second)
		reveal = category.GetSnapshot().Reveal
		if category.RevealedText(reveal.Number) != "654321" {
			t.Fatalf("the next code is %q", category.RevealedText(reveal.Number))
		}
		// with none it is asked for again, in a while
		vault.do(func() { vault.codes = nil })
		time.Sleep(2 * time.Second)
		if reveal := category.GetSnapshot().Reveal; reveal.Read.State != SidecarReadEmpty || category.RevealedText(reveal.Number) != "" {
			t.Fatalf("a code that ended shows: %+v", reveal.Read)
		}
		reads := testMailHeld(vault, &vault.codeReads)
		time.Sleep(16 * time.Second)
		if testMailHeld(vault, &vault.codeReads) != reads+1 {
			t.Fatalf("read %d times more", testMailHeld(vault, &vault.codeReads)-reads)
		}
		category.HideReveal()
		time.Sleep(time.Minute)
		if testMailHeld(vault, &vault.codeReads) != reads+1 {
			t.Fatal("a code nobody sees is read")
		}
	})
}

func TestMailCategoryPausesAndBurnsOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		category := openTestMailCategory(ctx, vault)
		category.SetPaused(false)
		testMailSettle()
		vault.checkWrites(t)

		vault.do(func() { vault.flagDelay = time.Second })
		category.SetPaused(true)
		category.SetPaused(true)
		category.Burn(testMailLabel)
		time.Sleep(time.Millisecond)
		if snapshot := category.GetSnapshot(); snapshot.Task.State != SidecarMailTaskRunning || snapshot.CanManage {
			t.Fatalf("while it is paused: %+v", snapshot.Task)
		}
		testMailSettle()
		time.Sleep(2 * time.Second)
		vault.checkWrites(t, "pause otter-52 true")
		if snapshot := category.GetSnapshot(); snapshot.State != SidecarMailCategoryPaused || snapshot.Task.State != SidecarMailTaskDone {
			t.Fatalf("it is %q, %+v", snapshot.State, snapshot.Task)
		}
		vault.do(func() { vault.flagDelay = 0 })

		// burned only as the one that was shown, and as itself for good
		category.Burn("heron-11")
		category.Burn("")
		testMailSettle()
		vault.checkWrites(t)
		category.Burn(testMailLabel)
		testMailSettle()
		vault.checkWrites(t, "burn otter-52")
		snapshot := category.GetSnapshot()
		if snapshot.State != SidecarMailCategoryBurned || snapshot.CanManage || snapshot.CanAddLogin {
			t.Fatalf("a burned one is %+v", snapshot)
		}
		login := snapshot.Logins.Get(0)
		if login.Group != SidecarMailLoginArchived || login.CanRotate || login.HasCode || !login.HasPassword {
			t.Fatalf("its login is %+v", login)
		}
		category.SetPaused(true)
		category.Burn(testMailLabel)
		testMailReveal(category, testMailLogin, SidecarMailSecretCode)
		testMailSettle()
		vault.checkWrites(t)
		// the password of a burned one is still the person's
		testMailReveal(category, testMailLogin, SidecarMailSecretPassword)
		testMailSettle()
		if reveal := category.GetSnapshot().Reveal; reveal == nil || category.RevealedText(reveal.Number) != testMailPassword {
			t.Fatalf("it shows %+v", reveal)
		}
	})
}

func TestMailCategoryNeverAsksAgainByItself(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		category := openTestMailCategory(ctx, vault)
		for _, vector := range []struct {
			err  error
			task SidecarMailTask
		}{
			{&sidecarMailRefusal{approvalId: "approval"}, SidecarMailTask{State: SidecarMailTaskWaiting, ApprovalId: "approval"}},
			{&sidecarMailRefusal{code: "MAIL_OFF"}, SidecarMailTask{State: SidecarMailTaskRefused, ErrorId: "MAIL_OFF"}},
			{&sidecarMailRefusal{code: "MAIL_TIMEOUT", unknown: true}, SidecarMailTask{State: SidecarMailTaskUnknown, ErrorId: "MAIL_TIMEOUT"}},
			{fmt.Errorf("a failure of no kind"), SidecarMailTask{State: SidecarMailTaskUnknown}},
		} {
			vault.do(func() { vault.writeErr = vector.err })
			bookReads := testMailHeld(vault, &vault.bookReads)
			category.SetPaused(true)
			sidecarViewSettle()
			time.Sleep(time.Hour)
			vault.checkWrites(t, "pause otter-52 true")
			if task := category.GetSnapshot().Task; *task != vector.task {
				t.Fatalf("%v is %+v", vector.err, task)
			}
			if testMailHeld(vault, &vault.bookReads) == bookReads {
				t.Fatal("what stands was not read again")
			}
			category.DismissTask()
			sidecarViewSettle()
			if task := category.GetSnapshot().Task; task.State != SidecarMailTaskNone {
				t.Fatalf("dismissed it is %+v", task)
			}
		}
	})
}

func TestMailCategoryIsClosedWhereTheVaultIs(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		vault.book.unavailable = map[string]string{sidecarDeskPartVault: "MAIL_NOT_CONSENTED"}
		category := openTestMailCategory(ctx, vault)
		testMailReveal(category, testMailLogin, SidecarMailSecretPassword)
		category.OpenLoginForm("")
		category.OpenLoginForm(testMailLogin)
		category.OpenPasswordRotation(testMailLogin)
		testMailSettle()
		snapshot := category.GetSnapshot()
		if snapshot.VaultErrorId != "MAIL_NOT_CONSENTED" || snapshot.Logins.Len() != 0 || snapshot.CanAddLogin || snapshot.CanEditLogins {
			t.Fatalf("it shows %+v", snapshot)
		}
		if snapshot.Reveal != nil || snapshot.Form != nil || snapshot.PasswordRotation != nil || len(testMailHeld(vault, &vault.secretReads)) != 0 {
			t.Fatal("a login opened that cannot be read")
		}
		if !snapshot.CanManage {
			t.Fatal("the address can be paused without the vault")
		}

		// a book that cannot be read now closes the changes, and shows what it knew
		vault.do(func() { vault.bookErr = &sidecarReadError{offline: true} })
		vault.tell(true)
		testMailSettle()
		category.SetPaused(true)
		testMailSettle()
		vault.checkWrites(t)
		if snapshot := category.GetSnapshot(); snapshot.CanManage {
			t.Fatal("it can be changed offline")
		}
	})
}

// On ur.io's page the logins are listed, and say what they hold, but no secret is
// read, changed or made (DESIGN.md 18.8), whatever the page asks for.
func TestMailCategoryKeepsSecretsOutOfAPage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		vault.book.secretsBlocked = SidecarMailSecretsInApp
		category := openTestMailCategory(ctx, vault)
		snapshot := category.GetSnapshot()
		if snapshot.SecretsBlocked != SidecarMailSecretsInApp || snapshot.VaultErrorId != "" || snapshot.CanEditLogins || snapshot.CanAddLogin ||
			!snapshot.CanManage || snapshot.Logins.Len() == 0 {
			t.Fatalf("it is %+v", snapshot)
		}
		held := false
		for i := range snapshot.Logins.Len() {
			login := snapshot.Logins.Get(i)
			held = held || login.HasPassword
			if login.CanRotate {
				t.Errorf("%s can get another password", login.Name)
			}
		}
		if !held {
			t.Error("no login says that it has a password")
		}
		for _, secret := range []string{SidecarMailSecretPassword, SidecarMailSecretNotes, SidecarMailSecretCode} {
			category.Reveal(testMailLogin, secret)
		}
		category.OpenLoginForm(testMailLogin)
		category.OpenLoginForm("")
		category.OpenPasswordRotation(testMailLogin)
		testMailSettle()
		if now := category.GetSnapshot(); now.Unlock != nil || now.Reveal != nil || now.Form != nil || now.PasswordRotation != nil {
			t.Errorf("it opened %+v", now)
		}
		if len(testMailHeld(vault, &vault.secretReads)) != 0 {
			t.Errorf("secrets were read %d times", len(testMailHeld(vault, &vault.secretReads)))
		}
		vault.checkWrites(t)

		desk := newSidecarMailDesk(ctx, vault, defaultSidecarMailDeskSettings())
		made := newSidecarNewCategoryViewController(ctx, vault, desk, defaultSidecarNewCategorySettings())
		defer made.Close()
		made.Start()
		sidecarViewSettle()
		made.EditSite("other.example")
		made.Create()
		sidecarViewSettle()
		if now := made.GetSnapshot(); now.SecretsBlocked != SidecarMailSecretsInApp || now.Created == nil || now.Created.CanAddPassword {
			t.Fatalf("the new one is %+v", now.Created)
		}
		made.AddPassword()
		sidecarViewSettle()
		vault.checkWrites(t, "create other.example")
	})
}

func TestMailCategoryLoginForm(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		category := openTestMailCategory(ctx, vault)

		// a new one needs a site and a password, and is for the address now
		category.OpenLoginForm("")
		category.EditLoginPassword("new password")
		testMailSettle()
		if form := category.GetSnapshot().Form; form == nil || form.Address != testMailShop || form.CanSave {
			t.Fatalf("the form is %+v", form)
		}
		category.EditLoginName("two\nlines")
		category.SaveLogin()
		testMailSettle()
		vault.checkWrites(t)
		category.EditLoginName(" store.example ")
		category.SaveLogin()
		category.SaveLogin()
		testMailSettle()
		vault.checkWrites(t, `put  address="shop@otter-52.net.example" name="store.example" url="store.example" password="new password"`)
		if form := category.GetSnapshot().Form; form.Task.State != SidecarMailTaskDone || form.CanSave {
			t.Fatalf("saved it is %+v", form)
		}
		if strings.Contains(testMailCategoryText(t, category), "new password") {
			t.Fatal("the password typed is in the snapshot")
		}
		category.CloseLoginForm()

		// a change writes what was changed alone, and notes only once they were seen
		category.OpenLoginForm(testMailLogin)
		category.EditLoginNotes("typed before they were seen")
		testMailSettle()
		form := category.GetSnapshot().Form
		if form.Username != "shopper" || !form.HasPassword || form.Notes != nil || form.CanSave || len(testMailHeld(vault, &vault.secretReads)) != 0 {
			t.Fatalf("the form is %+v", form)
		}
		testMailShowNotes(category)
		testMailSettle()
		if notes := category.LoginNotes(); notes != "some notes" {
			t.Fatalf("the notes are %q", notes)
		}
		if category.GetSnapshot().Form.CanSave {
			t.Fatal("nothing was changed and it can be saved")
		}
		category.EditLoginNotes("")
		category.SaveLogin()
		testMailSettle()
		vault.checkWrites(t, "put "+testMailLogin+` notes=""`)
		category.CloseLoginForm()
		testMailSettle()
		if category.LoginNotes() != "" || category.GetSnapshot().Form != nil {
			t.Fatal("the notes outlived the form")
		}
	})
}

// A login changed on another device keeps what is not typed here.
func TestMailCategoryPasswordAloneKeepsTheRest(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		category := openTestMailCategory(ctx, vault)
		category.OpenLoginForm(testMailLogin)
		testMailShowNotes(category)
		testMailSettle()
		site := testMailSiteOf(testMailLogin, "Corner Shop")
		site.username = "changed on another device"
		vault.setLogins(site)
		vault.tell(true)
		testMailSettle()
		if form := category.GetSnapshot().Form; form == nil || form.CanSave {
			t.Fatalf("the form is %+v", form)
		}
		category.EditLoginPassword("new password")
		category.SaveLogin()
		testMailSettle()
		vault.checkWrites(t, "put "+testMailLogin+` password="new password"`)

		// and one deleted there closes its form
		category.CloseLoginForm()
		category.OpenLoginForm(testMailLogin)
		testMailSettle()
		vault.setLogins()
		vault.tell(true)
		testMailSettle()
		if form := category.GetSnapshot().Form; form != nil {
			t.Fatalf("the form of no login is %+v", form)
		}
	})
}

// A new login whose answer did not come is looked for, never made twice.
func TestMailCategoryNewLoginIsMadeOnce(t *testing.T) {
	for _, made := range []bool{true, false} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			vault := newTestMailVault()
			category := openTestMailCategory(ctx, vault)
			vault.do(func() {
				vault.writeErr = &sidecarMailRefusal{code: "MAIL_TIMEOUT", unknown: true}
				vault.made = made
			})
			category.OpenLoginForm("")
			category.EditLoginName("store.example")
			category.EditLoginPassword("new password")
			category.SaveLogin()
			sidecarViewSettle()
			if len(vault.takeWrites()) != 1 {
				t.Fatal("it was not asked for once")
			}
			state := SidecarMailTaskRefused
			if made {
				state = SidecarMailTaskDone
			}
			form := category.GetSnapshot().Form
			if form.Task.State != state || form.CanSave == made {
				t.Fatalf("made %t, it is %+v, can save %t", made, form.Task, form.CanSave)
			}
		})
	}
}

func TestMailCategoryRotatesItsAddress(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		category := openTestMailCategory(ctx, vault)
		category.OpenAddressRotation()
		category.RotateAddress("heron-11")
		sidecarViewSettle()
		vault.checkWrites(t)

		// refused, the mode is the person's to change; waiting, it is not
		vault.do(func() { vault.writeErr = &sidecarMailRefusal{code: "MAIL_OFF"} })
		category.SetStopNow(true)
		category.RotateAddress(testMailLabel)
		sidecarViewSettle()
		vault.checkWrites(t, "rotate shop@otter-52.net.example true")
		category.SetStopNow(false)
		vault.do(func() { vault.writeErr = &sidecarMailRefusal{approvalId: "approval"} })
		category.RotateAddress(testMailLabel)
		sidecarViewSettle()
		vault.checkWrites(t, "rotate shop@otter-52.net.example false")
		category.SetStopNow(true)
		sidecarViewSettle()
		rotation := category.GetSnapshot().AddressRotation
		if rotation.Task.State != SidecarMailTaskWaiting || !rotation.ModeLocked || rotation.StopNow || !rotation.CanRotate {
			t.Fatalf("it waits as %+v, %+v", rotation, rotation.Task)
		}

		vault.do(func() { vault.writeErr = nil })
		category.RotateAddress(testMailLabel)
		sidecarViewSettle()
		vault.checkWrites(t, "rotate shop@otter-52.net.example false")
		snapshot := category.GetSnapshot()
		rotation = snapshot.AddressRotation
		if rotation == nil || rotation.Task.State != SidecarMailTaskDone || rotation.Address != "shop@wren-3.net.example" ||
			rotation.PreviousAddress != testMailShop || rotation.EndsMillis != 1000 || rotation.CanRotate {
			t.Fatalf("it is %+v", rotation)
		}
		// the screen stays on the category, whose logins are to be told
		if snapshot.Label != "wren-3" || snapshot.Addresses.Len() != 3 || snapshot.Logins.Get(0).Group != SidecarMailLoginEarlier {
			t.Fatalf("it shows %+v", snapshot)
		}
		category.RotateAddress(testMailLabel)
		category.RotateAddress("wren-3")
		category.CloseAddressRotation()
		category.MoveLogin(testMailLogin)
		sidecarViewSettle()
		vault.checkWrites(t, "put "+testMailLogin+` address="shop@wren-3.net.example"`)
		if login := category.GetSnapshot().Logins.Get(0); login.Group != SidecarMailLoginCurrent {
			t.Fatalf("moved it is %+v", login)
		}
		category.MoveLogin(testMailLogin)
		sidecarViewSettle()
		vault.checkWrites(t)
	})
}

// ur.io's page has no login's secret, and still says that a site has the category's new address: that names the address, and
// the username where it was the address before, and nothing else of the login.
func TestMailCategoryMovesALoginInAPage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		vault.book.secretsBlocked = SidecarMailSecretsInApp
		site := testMailSiteOf(testMailLogin, "Corner Shop")
		site.username = testMailShop
		vault.setLogins(site)
		category := openTestMailCategory(ctx, vault)
		category.MoveLogin(testMailLogin)
		sidecarViewSettle()
		vault.checkWrites(t)

		category.OpenAddressRotation()
		category.RotateAddress(testMailLabel)
		sidecarViewSettle()
		vault.checkWrites(t, "rotate shop@otter-52.net.example false")
		category.MoveLogin(testMailLogin)
		sidecarViewSettle()
		vault.checkWrites(t, "put "+testMailLogin+` address="shop@wren-3.net.example" username="shop@wren-3.net.example"`)
		if snapshot := category.GetSnapshot(); snapshot.Logins.Get(0).Group != SidecarMailLoginCurrent || snapshot.CanEditLogins || snapshot.Task.State == SidecarMailTaskRefused {
			t.Fatalf("moved it is %+v, %+v", snapshot.Logins.Get(0), snapshot.Task)
		}
	})
}

// A rotation whose answer did not come: the book says whether it was made.
func TestMailCategoryRotationWithNoAnswer(t *testing.T) {
	for _, made := range []bool{true, false} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			vault := newTestMailVault()
			site := testMailSiteOf(testMailLogin, "Corner Shop")
			site.username = testMailShop
			vault.setLogins(site)
			category := openTestMailCategory(ctx, vault)
			vault.do(func() {
				vault.writeErr = &sidecarMailRefusal{code: "MAIL_TIMEOUT", unknown: true}
				vault.made = made
			})
			category.OpenAddressRotation()
			category.RotateAddress(testMailLabel)
			sidecarViewSettle()
			vault.checkWrites(t, "rotate shop@otter-52.net.example false")
			rotation := category.GetSnapshot().AddressRotation
			if made {
				if rotation == nil || rotation.Task.State != SidecarMailTaskDone || rotation.Address != "shop@wren-3.net.example" || rotation.EndsMillis != 1000 {
					t.Fatalf("made, it is %+v", rotation)
				}
				// a username that is the address moves with it
				vault.do(func() { vault.writeErr = nil })
				category.MoveLogin(testMailLogin)
				sidecarViewSettle()
				vault.checkWrites(t, "put "+testMailLogin+` address="shop@wren-3.net.example" username="shop@wren-3.net.example"`)
				return
			}
			if rotation.Task.State != SidecarMailTaskUnknown || !rotation.CanRotate || !rotation.ModeLocked {
				t.Fatalf("not made, it is %+v", rotation)
			}
		})
	}
}

func TestMailCategoryRotatesAPassword(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		category := openTestMailCategory(ctx, vault)
		category.OpenPasswordRotation(testMailLogin)
		sidecarViewSettle()
		rotation := category.GetSnapshot().PasswordRotation
		if rotation == nil || rotation.Name != "Corner Shop" || rotation.Drawn.State != SidecarReadContent || !rotation.CanRotate || !rotation.CanDraw {
			t.Fatalf("it is %+v", rotation)
		}
		if password := category.NewPassword(); password != "drawn 1" {
			t.Fatalf("it drew %q", password)
		}
		category.SetPasswordRules(500, false, true, false)
		category.RedrawPassword()
		sidecarViewSettle()
		if rules := testMailHeld(vault, &vault.rules); rules[len(rules)-1] != (sidecarDeskPasswordRules{length: 64, digits: true}) {
			t.Fatalf("it drew by %+v", rules)
		}
		password := category.NewPassword()
		if password == "drawn 1" || strings.Contains(testMailCategoryText(t, category), password) {
			t.Fatalf("the password is %q, and may be in the snapshot", password)
		}

		category.RotatePassword(" ")
		sidecarViewSettle()
		vault.checkWrites(t)
		category.RotatePassword(testMailOldPrefix)
		category.RotatePassword(testMailOldPrefix)
		sidecarViewSettle()
		vault.checkWrites(t, fmt.Sprintf("put %s password=%q notes=%q", testMailLogin, password, "some notes\n"+testMailOldPrefix+" "+testMailPassword))
		rotation = category.GetSnapshot().PasswordRotation
		if rotation.Task.State != SidecarMailTaskDone || rotation.CanRotate || rotation.CanDraw || category.NewPassword() != password {
			t.Fatalf("set, it is %+v", rotation)
		}
		if strings.Contains(testMailCategoryText(t, category), testMailPassword) {
			t.Fatal("the old password is in the snapshot")
		}
		category.Stop()
		if category.NewPassword() != "" {
			t.Fatal("the new password outlived the screen")
		}
		category.Start()
		sidecarViewSettle()
		if category.NewPassword() != "" || category.GetSnapshot().PasswordRotation != nil {
			t.Fatal("a rotation that is done came back")
		}
	})
}

// A password that the vault did not confirm is the one asked for again, as long
// as its screen shows. Hidden, the screen keeps that nobody knows, and not the
// password.
func TestMailCategoryKeepsAPasswordThatMayBeSet(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		category := openTestMailCategory(ctx, vault)
		category.OpenPasswordRotation(testMailLogin)
		sidecarViewSettle()
		vault.do(func() { vault.writeErr = &sidecarMailRefusal{code: "MAIL_TIMEOUT", unknown: true} })
		category.RotatePassword(testMailOldPrefix)
		sidecarViewSettle()
		if rotation := category.GetSnapshot().PasswordRotation; rotation.Task.State != SidecarMailTaskUnknown || rotation.CanDraw || !rotation.CanRotate {
			t.Fatalf("it is %+v", rotation)
		}
		category.RedrawPassword()
		category.SetPasswordRules(8, true, true, true)
		sidecarViewSettle()
		if testMailHeld(vault, &vault.draws) != 1 || category.NewPassword() != "drawn 1" {
			t.Fatal("another password was drawn")
		}

		// a try that cannot read the vault says nothing of the one before
		vault.do(func() { vault.secretErr = &sidecarReadError{id: "MAIL_OFF"} })
		category.RotatePassword(testMailOldPrefix)
		sidecarViewSettle()
		if rotation := category.GetSnapshot().PasswordRotation; rotation.Task.State != SidecarMailTaskUnknown || rotation.CanDraw {
			t.Fatalf("it is %+v", rotation)
		}

		category.Stop()
		sidecarViewSettle()
		if category.NewPassword() != "" {
			t.Fatal("a password is answered while its screen is hidden")
		}
		vault.do(func() { vault.secretErr = nil })
		category.Start()
		sidecarViewSettle()
		rotation := category.GetSnapshot().PasswordRotation
		if rotation == nil || rotation.Task.State != SidecarMailTaskUnknown || rotation.HasPassword || rotation.CanRotate || !rotation.CanDraw {
			t.Fatalf("back it is %+v", rotation)
		}
		if category.NewPassword() != "" {
			t.Fatal("the password came back with the screen")
		}
		vault.takeWrites()
		category.RotatePassword(testMailOldPrefix)
		sidecarViewSettle()
		vault.checkWrites(t)

		// another is drawn, and set as any
		vault.do(func() { vault.writeErr = nil })
		category.RedrawPassword()
		sidecarViewSettle()
		if rotation := category.GetSnapshot().PasswordRotation; !rotation.HasPassword || !rotation.CanRotate || rotation.Task.State != SidecarMailTaskNone {
			t.Fatalf("drawn again it is %+v", rotation)
		}
		category.RotatePassword(testMailOldPrefix)
		sidecarViewSettle()
		if writes := vault.takeWrites(); len(writes) != 1 || !strings.Contains(writes[0], `password="drawn 2"`) {
			t.Fatalf("wrote %q", writes)
		}
	})
}

// A change that is under way as its screen hides is made, and what came of it
// shows when the screen does. The controller holds its password no more.
func TestMailCategoryKeepsWhatCameOfAPassword(t *testing.T) {
	for name, vector := range map[string]struct {
		err   error
		state string
		draws bool
	}{
		"set":         {nil, SidecarMailTaskDone, false},
		"refused":     {&sidecarMailRefusal{code: "MAIL_OFF"}, SidecarMailTaskRefused, true},
		"unconfirmed": {&sidecarMailRefusal{code: "MAIL_TIMEOUT", unknown: true}, SidecarMailTaskUnknown, true},
	} {
		t.Run(name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
				vault := newTestMailVault()
				category := openTestMailCategory(ctx, vault)
				category.OpenPasswordRotation(testMailLogin)
				sidecarViewSettle()
				answer := make(chan struct{})
				vault.do(func() {
					vault.writeErr = vector.err
					vault.writeWait = answer
				})
				// it hides as Rotate is pressed
				category.RotatePassword(testMailOldPrefix)
				category.Stop()
				sidecarViewSettle()
				if category.newPassword != "" {
					t.Fatal("the password outlived the screen")
				}
				category.Start()
				sidecarViewSettle()
				if rotation := category.GetSnapshot().PasswordRotation; rotation == nil || rotation.Task.State != SidecarMailTaskRunning ||
					rotation.HasPassword || rotation.CanDraw || rotation.CanRotate {
					t.Fatalf("under way it is %+v", rotation)
				}
				category.Stop()
				close(answer)
				sidecarViewSettle()
				category.Start()
				sidecarViewSettle()
				if writes := vault.takeWrites(); len(writes) != 1 || !strings.Contains(writes[0], `password="drawn 1"`) {
					t.Fatalf("wrote %q", writes)
				}
				rotation := category.GetSnapshot().PasswordRotation
				if rotation == nil || rotation.Task.State != vector.state || rotation.HasPassword || rotation.CanDraw != vector.draws || rotation.CanRotate {
					t.Fatalf("back it is %+v", rotation)
				}
				if category.NewPassword() != "" || category.newPassword != "" {
					t.Fatal("the password came back with the screen")
				}
			})
		})
	}
}

// An answer that did not come for a password that was set: the vault is asked,
// and the old one is not written to the notes twice.
func TestMailCategoryFindsThePasswordThatWasSet(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		category := openTestMailCategory(ctx, vault)
		vault.do(func() {
			vault.writeErr = &sidecarMailRefusal{code: "MAIL_TIMEOUT", unknown: true}
			vault.made = true
		})
		category.OpenPasswordRotation(testMailLogin)
		category.RotatePassword(testMailOldPrefix)
		sidecarViewSettle()
		// asked before one was drawn, nothing was written
		vault.checkWrites(t)
		category.RotatePassword(testMailOldPrefix)
		sidecarViewSettle()
		if len(vault.takeWrites()) != 1 || category.GetSnapshot().PasswordRotation.Task.State != SidecarMailTaskDone {
			t.Fatalf("it is %+v", category.GetSnapshot().PasswordRotation.Task)
		}
		notes := ""
		vault.do(func() { notes = vault.secrets[testMailLogin].notes })
		if strings.Count(notes, testMailPassword) != 1 {
			t.Fatalf("the notes are %q", notes)
		}

		// one that this device cannot draw is not available, and sets nothing
		vault.do(func() { vault.drawErr = &sidecarReadError{state: SidecarReadUnavailable, id: "MAIL_UNAVAILABLE"} })
		category.ClosePasswordRotation()
		category.OpenPasswordRotation(testMailLogin)
		category.RotatePassword(testMailOldPrefix)
		sidecarViewSettle()
		rotation := category.GetSnapshot().PasswordRotation
		if rotation.Drawn.State != SidecarReadUnavailable || rotation.CanRotate || category.NewPassword() != "" {
			t.Fatalf("it is %+v", rotation.Drawn)
		}
		vault.checkWrites(t)
	})
}

func TestMailCategoryLoginsBySize(t *testing.T) {
	for _, vector := range []struct {
		count   int
		grouped bool
		search  bool
		rows    int
	}{
		{12, false, false, 12}, {13, true, false, 13}, {100, true, false, 100}, {101, true, true, 100}, {5000, true, true, 100},
	} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			vault := newTestMailVault()
			sites := []*sidecarDeskSite{}
			for i := range vector.count {
				site := testMailSiteOf(fmt.Sprintf("%08d-0000-0000-0000-000000000000", i), fmt.Sprintf("Shop %04d", i))
				switch i % 3 {
				case 0:
					site.burned = true
				case 1:
					site.address = "shop@heron-11.net.example"
				}
				site.updatedMillis = time.Now().Add(-time.Duration(i) * 24 * time.Hour).UnixMilli()
				sites = append(sites, site)
			}
			vault.setLogins(sites...)
			category := openTestMailCategory(ctx, vault)
			snapshot := category.GetSnapshot()
			if snapshot.LoginCount != vector.count || snapshot.LoginsByGroup != vector.grouped || snapshot.CanSearchLogins != vector.search ||
				snapshot.Logins.Len() != vector.rows {
				t.Fatalf("%d logins show %d rows, grouped %t, searched %t", vector.count, snapshot.Logins.Len(), snapshot.LoginsByGroup, snapshot.CanSearchLogins)
			}
			days := []string{}
			dayCount := 0
			for _, day := range snapshot.LoginDays.getAll() {
				days = append(days, day.Day)
				dayCount += day.Count
			}
			switch {
			case !vector.grouped && 0 < len(days):
				t.Fatalf("a few logins are under %q", days)
			case vector.grouped && dayCount != snapshot.Logins.Len():
				t.Fatalf("%d of %d logins are under %q", dayCount, snapshot.Logins.Len(), days)
			case vector.grouped && vector.count <= 100 && (days[0] != SidecarDayYesterday || days[len(days)-1] != SidecarMailLoginArchived):
				t.Fatalf("the logins are under %q", days)
			}
			if !vector.search {
				return
			}
			category.SearchLogins("shop 0100")
			sidecarViewSettle()
			if snapshot := category.GetSnapshot(); snapshot.Logins.Len() != 1 || snapshot.Logins.Get(0).Name != "Shop 0100" || snapshot.LoginCount != vector.count {
				t.Fatalf("found %d", snapshot.Logins.Len())
			}
			category.SearchLogins("")
			category.LoadMoreLogins()
			sidecarViewSettle()
			if rows := category.GetSnapshot().Logins.Len(); rows != min(vector.count, 200) {
				t.Fatalf("after another page %d rows", rows)
			}
		})
	}
}

// A login whose change is not known has no heading, and the last day ends while
// the screen shows (B6).
func TestMailCategoryLoginDays(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		sites := []*sidecarDeskSite{}
		now := time.Now()
		for i, changed := range []time.Time{
			now, now.Add(-24 * time.Hour), now.Add(-3 * 24 * time.Hour), now.Add(-90 * 24 * time.Hour), now.Add(-90 * 24 * time.Hour), {}, now,
		} {
			site := testMailSiteOf(fmt.Sprintf("%08d-0000-0000-0000-000000000000", i), fmt.Sprintf("Shop %04d", i))
			if !changed.IsZero() {
				site.updatedMillis = changed.UnixMilli()
			} else {
				site.updatedMillis = 0
			}
			site.burned = i == 6
			sites = append(sites, site)
		}
		vault.setLogins(sites...)
		desk := newSidecarMailDesk(ctx, vault, defaultSidecarMailDeskSettings())
		settings := defaultSidecarMailCategorySettings()
		settings.LoginMediumCount = 5
		category := newSidecarMailCategoryViewController(ctx, vault, desk, settings)
		category.ShowCategory(testMailLabel)
		category.Start()
		sidecarViewSettle()
		daysOf := func() string {
			days := []string{}
			for _, day := range category.GetSnapshot().LoginDays.getAll() {
				days = append(days, fmt.Sprintf("%s %d", day.Day, day.Count))
			}
			return strings.Join(days, ", ")
		}
		month := now.Add(-90 * 24 * time.Hour).UTC().Format("2006-01")
		if days := daysOf(); days != "today 1, yesterday 1, week 1, "+month+" 2,  1, archived 1" {
			t.Fatalf("the logins are under %q", days)
		}
		time.Sleep(24 * time.Hour)
		if days := daysOf(); !strings.HasPrefix(days, "yesterday 1, week 2, ") {
			t.Fatalf("a day later they are under %q", days)
		}
		category.Close()
	})
}

func TestNewCategoryIsMadeOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		desk := newSidecarMailDesk(ctx, vault, defaultSidecarMailDeskSettings())
		made := newSidecarNewCategoryViewController(ctx, vault, desk, defaultSidecarNewCategorySettings())
		made.Start()
		made.EditSite("  ")
		made.Create()
		sidecarViewSettle()
		vault.checkWrites(t)
		if snapshot := made.GetSnapshot(); snapshot.CanCreate || snapshot.Choices.Len() != 1 || snapshot.Choices.Get(0).Address != testMailShop {
			t.Fatalf("it is %+v", snapshot)
		}

		vault.do(func() { vault.writeErr = &sidecarMailRefusal{approvalId: "approval"} })
		made.EditSite(" store.example ")
		made.Create()
		made.Create()
		sidecarViewSettle()
		time.Sleep(time.Hour)
		vault.checkWrites(t, "create store.example")
		if snapshot := made.GetSnapshot(); snapshot.Task.State != SidecarMailTaskWaiting || snapshot.Created != nil || !snapshot.CanCreate {
			t.Fatalf("it is %+v", snapshot.Task)
		}

		// its login was not written: the same site again, and no other
		vault.do(func() {
			vault.writeErr = nil
			vault.created.loginMissing = true
		})
		made.Create()
		sidecarViewSettle()
		if snapshot := made.GetSnapshot(); snapshot.Created == nil || !snapshot.Created.LoginMissing || !snapshot.CanCreate || snapshot.Created.CanAddPassword {
			t.Fatalf("it is %+v", snapshot.Created)
		}
		vault.do(func() { vault.created.loginMissing = false })
		made.EditSite("other.example")
		made.Create()
		sidecarViewSettle()
		vault.checkWrites(t, "create store.example", "create store.example")
		if snapshot := made.GetSnapshot(); snapshot.CanCreate || snapshot.Created.Address != "store@crane-7.net.example" {
			t.Fatalf("it is %+v", snapshot.Created)
		}

		made.AddPassword()
		made.AddPassword()
		sidecarViewSettle()
		vault.checkWrites(t, `put 44444444-4444-4444-4444-444444444444 username="store@crane-7.net.example" password="drawn 1"`)
		if made.NewPassword() != "drawn 1" || !made.GetSnapshot().Created.HasPassword {
			t.Fatal("the password does not show")
		}
		made.Stop()
		if made.NewPassword() != "" {
			t.Fatal("the password outlived the screen")
		}
	})
}

// Mail that another device receives while it is away: nothing is made here.
func TestNewCategoryNeedsItsReceiver(t *testing.T) {
	for _, vector := range []struct {
		place     *sidecarDeskPlace
		canCreate bool
	}{
		{nil, true},
		{&sidecarDeskPlace{mode: sidecarDeskPlaceElsewhere}, false},
		{&sidecarDeskPlace{mode: sidecarDeskPlacePaired, receiverOnline: true}, true},
		{&sidecarDeskPlace{mode: sidecarDeskPlacePaired}, false},
	} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			vault := newTestMailVault()
			vault.book.place = vector.place
			desk := newSidecarMailDesk(ctx, vault, defaultSidecarMailDeskSettings())
			made := newSidecarNewCategoryViewController(ctx, vault, desk, defaultSidecarNewCategorySettings())
			made.Start()
			made.EditSite("store.example")
			sidecarViewSettle()
			if snapshot := made.GetSnapshot(); snapshot.CanCreate != vector.canCreate {
				t.Fatalf("with %+v it can: %t", vector.place, snapshot.CanCreate)
			}
		})
	}
}

// A secret is read once the person unlocked the device for it, and each look asks
// again.
func TestMailCategoryAsksToUnlock(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		vault.codes = []*sidecarDeskCode{
			{entryId: testMailLogin, fromLogin: true, code: "123456", expiresMillis: time.Now().Add(time.Hour).UnixMilli()},
		}
		category := openTestMailCategory(ctx, vault)
		reads := func() int {
			vault.lock.Lock()
			defer vault.lock.Unlock()
			return len(vault.secretReads) + vault.codeReads
		}
		last := int64(0)
		for i, secret := range []string{SidecarMailSecretPassword, SidecarMailSecretNotes, SidecarMailSecretCode, SidecarMailSecretPassword} {
			category.Reveal(testMailLogin, secret)
			testMailSettle()
			snapshot := category.GetSnapshot()
			unlock := snapshot.Unlock
			if unlock == nil || unlock.EntryId != testMailLogin || unlock.Secret != secret || unlock.Name != "Corner Shop" || unlock.Number <= last {
				t.Fatalf("for the %s it asks %+v", secret, unlock)
			}
			if snapshot.Reveal != nil || reads() != i {
				t.Fatalf("the %s was read before the unlock", secret)
			}
			// the answer to another ask is none to this one
			category.Unlocked(last, true)
			category.Unlocked(unlock.Number+1, true)
			testMailSettle()
			if category.GetSnapshot().Reveal != nil {
				t.Fatalf("another unlock shows the %s", secret)
			}
			category.Unlocked(unlock.Number, true)
			category.Unlocked(unlock.Number, true)
			testMailSettle()
			snapshot = category.GetSnapshot()
			if snapshot.Unlock != nil || snapshot.Reveal == nil || snapshot.Reveal.Secret != secret || category.RevealedText(snapshot.Reveal.Number) == "" || reads() != i+1 {
				t.Fatalf("unlocked, the %s is %+v", secret, snapshot.Reveal)
			}
			last = unlock.Number
		}

		// refused, or asked for something else meanwhile, nothing shows
		category.Reveal(testMailLogin, SidecarMailSecretNotes)
		testMailSettle()
		refused := category.GetSnapshot().Unlock
		category.Unlocked(refused.Number, false)
		category.Unlocked(refused.Number, true)
		testMailSettle()
		if snapshot := category.GetSnapshot(); snapshot.Unlock != nil || snapshot.Reveal != nil || reads() != 4 {
			t.Fatalf("refused, it shows %+v", snapshot.Reveal)
		}
		category.Reveal(testMailLogin, SidecarMailSecretNotes)
		testMailSettle()
		earlier := category.GetSnapshot().Unlock
		category.Reveal(testMailLogin, SidecarMailSecretPassword)
		category.Unlocked(earlier.Number, true)
		testMailSettle()
		if snapshot := category.GetSnapshot(); snapshot.Reveal != nil || snapshot.Unlock == nil || snapshot.Unlock.Secret != SidecarMailSecretPassword {
			t.Fatalf("the unlock for the notes shows %+v", snapshot.Reveal)
		}
		category.HideReveal()
		testMailSettle()
		if category.GetSnapshot().Unlock != nil || reads() != 4 {
			t.Fatal("it still asks once closed")
		}
	})
}

// The system's prompt can hide the screen. What was unlocked then shows, once, if
// the screen comes back within the minute.
func TestMailCategoryUnlockHidesTheScreen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		category := openTestMailCategory(ctx, vault)
		ask := func() int64 {
			category.HideReveal()
			category.Reveal(testMailLogin, SidecarMailSecretPassword)
			testMailSettle()
			return category.GetSnapshot().Unlock.Number
		}
		shows := func() bool {
			testMailSettle()
			reveal := category.GetSnapshot().Reveal
			return reveal != nil && category.RevealedText(reveal.Number) == testMailPassword
		}

		number := ask()
		category.Stop()
		time.Sleep(10 * time.Second)
		category.Unlocked(number, true)
		testMailSettle()
		if len(testMailHeld(vault, &vault.secretReads)) != 0 {
			t.Fatal("a hidden screen read the password")
		}
		category.Start()
		if !shows() {
			t.Fatal("what was unlocked does not show")
		}
		category.Stop()
		category.Start()
		if shows() || category.GetSnapshot().Unlock != nil {
			t.Fatal("one unlock shows it twice")
		}

		// its answer can also come after the screen did
		number = ask()
		category.Stop()
		time.Sleep(10 * time.Second)
		category.Start()
		testMailSettle()
		time.Sleep(5 * time.Minute)
		if unlock := category.GetSnapshot().Unlock; unlock == nil || unlock.Number != number {
			t.Fatalf("it asks %+v", unlock)
		}
		category.Unlocked(number, true)
		if !shows() {
			t.Fatal("an unlock that came after the screen does not count")
		}

		// too late, for either
		number = ask()
		category.Stop()
		time.Sleep(2 * time.Minute)
		category.Start()
		testMailSettle()
		if category.GetSnapshot().Unlock != nil {
			t.Fatal("it still asks after two minutes")
		}
		category.Unlocked(number, true)
		if shows() {
			t.Fatal("an ask that ended still shows the password")
		}
		number = ask()
		category.Stop()
		category.Unlocked(number, true)
		time.Sleep(2 * time.Minute)
		category.Start()
		if shows() {
			t.Fatal("an unlock of two minutes ago still shows the password")
		}

		// nor for another member, or another category
		number = ask()
		category.ShowCategory("other")
		category.Unlocked(number, true)
		category.ShowCategory(testMailLabel)
		if shows() || category.GetSnapshot().Unlock != nil {
			t.Fatal("an unlock outlived its category")
		}
		number = ask()
		category.Stop()
		category.Unlocked(number, true)
		testMailSettle()
		vault.do(func() { vault.left = true })
		category.Start()
		if shows() || category.GetSnapshot().Unlock != nil {
			t.Fatal("an unlock outlived its member")
		}
	})
}

// Where the vault asks the person itself, the app does not, and nothing opens
// that prompt but a press.
func TestMailCategoryLeavesTheUnlockToTheVault(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		vault.asksItself = true
		category := openTestMailCategory(ctx, vault)
		vault.do(func() {
			vault.codes = []*sidecarDeskCode{
				{entryId: testMailLogin, fromLogin: true, code: "123456", expiresMillis: time.Now().Add(20 * time.Second).UnixMilli()},
			}
		})
		category.Reveal(testMailLogin, SidecarMailSecretCode)
		testMailSettle()
		if snapshot := category.GetSnapshot(); snapshot.Unlock != nil || snapshot.Reveal == nil || category.RevealedText(snapshot.Reveal.Number) != "123456" {
			t.Fatalf("the code is %+v", snapshot.Reveal)
		}
		time.Sleep(21 * time.Second)
		if category.GetSnapshot().Reveal != nil {
			t.Fatal("a code that ended shows")
		}
		time.Sleep(5 * time.Minute)
		if testMailHeld(vault, &vault.codeReads) != 1 {
			t.Fatalf("the person was asked %d times for one press", testMailHeld(vault, &vault.codeReads))
		}

		// they said no: it closes. Any other end is said, and not tried again
		for _, errorId := range []string{SidecarUnlockDeclined, SidecarUnlockEnded, SidecarUnlockTimedOut} {
			vault.do(func() { vault.secretErr = &sidecarReadError{id: errorId} })
			category.Reveal(testMailLogin, SidecarMailSecretPassword)
			testMailSettle()
			if category.GetSnapshot().Reveal != nil {
				t.Fatalf("after %s it shows %+v", errorId, category.GetSnapshot().Reveal.Read)
			}
		}
		reads := len(testMailHeld(vault, &vault.secretReads))
		vault.do(func() { vault.secretErr = &sidecarReadError{id: SidecarUnlockOtherAsked} })
		category.Reveal(testMailLogin, SidecarMailSecretPassword)
		time.Sleep(5 * time.Minute)
		if reveal := category.GetSnapshot().Reveal; reveal == nil || reveal.Read.ErrorId != SidecarUnlockOtherAsked || len(testMailHeld(vault, &vault.secretReads)) != reads+1 {
			t.Fatalf("where something else asked it shows %+v", reveal)
		}
	})
}

// A secret hides by itself after a minute, whatever it is.
func TestMailCategoryHidesASecretAfterAMinute(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		category := openTestMailCategory(ctx, vault)
		code := &sidecarDeskCode{entryId: testMailLogin, fromLogin: true, code: "123456", expiresMillis: time.Now().Add(time.Hour).UnixMilli()}
		for _, secret := range []string{SidecarMailSecretPassword, SidecarMailSecretNotes, SidecarMailSecretCode} {
			vault.do(func() { vault.codes = []*sidecarDeskCode{code} })
			testMailReveal(category, testMailLogin, secret)
			number := category.GetSnapshot().Reveal.Number
			time.Sleep(57 * time.Second)
			if category.RevealedText(number) == "" {
				t.Fatalf("the %s hid too soon", secret)
			}
			time.Sleep(3 * time.Second)
			if category.GetSnapshot().Reveal != nil || category.RevealedText(number) != "" {
				t.Fatalf("the %s still shows", secret)
			}
		}
	})
}

func TestMailCategoryUnlocksTheFormsNotes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault := newTestMailVault()
		category := openTestMailCategory(ctx, vault)
		category.OpenLoginForm(testMailLogin)
		category.EditLoginUsername("typed")
		category.ShowLoginNotes()
		testMailSettle()
		unlock := category.GetSnapshot().Unlock
		if unlock == nil || unlock.Secret != SidecarMailSecretNotes || category.LoginNotes() != "" || len(testMailHeld(vault, &vault.secretReads)) != 0 {
			t.Fatalf("for the form's notes it asks %+v", unlock)
		}
		category.Unlocked(unlock.Number, true)
		testMailSettle()
		if snapshot := category.GetSnapshot(); category.LoginNotes() != "some notes" || snapshot.Reveal != nil || snapshot.Unlock != nil || !snapshot.Form.CanSave {
			t.Fatalf("unlocked, the notes are %q", category.LoginNotes())
		}

		// what a closed form asked for shows nowhere
		category.OpenLoginForm(testMailLogin)
		category.ShowLoginNotes()
		testMailSettle()
		unlock = category.GetSnapshot().Unlock
		category.CloseLoginForm()
		category.Unlocked(unlock.Number, true)
		category.OpenLoginForm(testMailLogin)
		testMailSettle()
		if snapshot := category.GetSnapshot(); category.LoginNotes() != "" || snapshot.Unlock != nil || snapshot.Reveal != nil {
			t.Fatalf("a closed form's unlock shows %q", category.LoginNotes())
		}

		// a new login has none to unlock
		category.CloseLoginForm()
		category.OpenLoginForm("")
		category.ShowLoginNotes()
		testMailSettle()
		if category.GetSnapshot().Unlock != nil {
			t.Fatal("it asks to unlock a login that is not there yet")
		}
	})
}
