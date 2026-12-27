//go:build !ios_extension && !js

package sdk

// The browsers that may ask Burner, the search window over its logins and the page of a
// saved passkey, over sources that stand in. Names and secrets are synthetic.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

type testBrowsersSource struct {
	sidecarTestMember
	stateLock sync.Mutex
	lists     sidecarBrowsersRead
	readErr   error
	actErr    error
	acts      []string
	reads     int
	changed   func()
}

func (self *testBrowsersSource) listenBrowsers(changed func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.changed = changed
	return newSub(func() {})
}

func (self *testBrowsersSource) copied() *sidecarBrowsersRead {
	return &sidecarBrowsersRead{blocked: self.lists.blocked, browsers: slices.Clone(self.lists.browsers), waiting: slices.Clone(self.lists.waiting)}
}

func (self *testBrowsersSource) readBrowsers(ctx context.Context) (*sidecarBrowsersRead, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.reads += 1
	return self.copied(), self.readErr
}

func (self *testBrowsersSource) actOnBrowser(ctx context.Context, act string, id string) (*sidecarBrowsersRead, error) {
	// the person's own time at the prompt
	if err := sidecarViewWait(ctx, time.Second); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.acts = append(self.acts, act+" "+id)
	if self.actErr != nil {
		return nil, self.actErr
	}
	is := func(browser *SidecarBrowser) bool { return browser.Id == id }
	if at := slices.IndexFunc(self.lists.waiting, is); 0 <= at {
		if act == SidecarBrowserActAllow {
			self.lists.browsers = append(self.lists.browsers, &SidecarBrowser{Id: id, Name: self.lists.waiting[at].Name})
		}
		self.lists.waiting = slices.Delete(slices.Clone(self.lists.waiting), at, at+1)
	}
	if act == SidecarBrowserActRemove {
		self.lists.browsers = slices.DeleteFunc(slices.Clone(self.lists.browsers), is)
	}
	return self.copied(), nil
}

func (self *testBrowsersSource) readPasskeyUse(ctx context.Context, entryId string) (*sidecarPasskeyUse, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if entryId != "login-1" {
		return nil, self.readErr
	}
	return &sidecarPasskeyUse{site: "shop.example", username: "mara", url: "https://shop.example", ready: len(self.lists.browsers) != 0, canConnect: true}, self.readErr
}

// A browser that asks shows its number, and is allowed, turned down and removed by the
// person's act alone.
func TestSidecarBrowsersFollowThePersonsActs(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testBrowsersSource{}
		vc := newSidecarBrowsersViewController(ownerCtx, source, defaultSidecarBrowsersSettings())
		vc.Start()
		defer vc.Close()
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadEmpty)
		connect.AssertEqual(t, snapshot.Stores.Len(), 3)

		until := time.Now().Add(5 * time.Minute).UnixMilli()
		source.lists.waiting = []*SidecarBrowser{{Id: "a", Name: "Fire\nfox", Code: "481 502", UntilMillis: until}, {Id: "b", Name: "Google Chrome", Code: "100 200", UntilMillis: until}}
		source.changed()
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Waiting.Len(), 2)
		connect.AssertEqual(t, snapshot.Waiting.Get(0).Code, "481 502")
		connect.AssertEqual(t, strings.Contains(snapshot.Waiting.Get(0).Name, "\n"), false)

		// the person closes the prompt: no refusal, and the browser still asks
		source.actErr = &sidecarMailRefusal{code: SidecarUnlockDeclined}
		vc.Allow("a")
		vc.Allow("a")
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().Waiting.Get(0).CanAct, false)
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, source.acts, []string{"allow a"})
		connect.AssertEqual(t, snapshot.Waiting.Get(0).Task.State, SidecarMailTaskNone)
		connect.AssertEqual(t, snapshot.Waiting.Get(0).CanAct, true)

		source.actErr = nil
		vc.Allow("a")
		vc.Refuse("b")
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Waiting.Len(), 0)
		connect.AssertEqual(t, snapshot.Browsers.Len(), 1)
		connect.AssertEqual(t, snapshot.Browsers.Get(0).Id, "a")

		// one that doesn't ask can't be allowed, and one that has the right goes by the person's act
		vc.Allow("a")
		vc.Remove("c")
		vc.Remove("a")
		sidecarViewSettle()
		connect.AssertEqual(t, source.acts, []string{"allow a", "allow a", "refuse b", "remove a"})
		connect.AssertEqual(t, vc.GetSnapshot().Browsers.Len(), 0)
	})
}

// A browser that gave up goes from the list by itself, and a member who left sees none.
func TestSidecarBrowsersEndByThemselves(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testBrowsersSource{lists: sidecarBrowsersRead{waiting: []*SidecarBrowser{{Id: "a", Name: "Firefox", UntilMillis: time.Now().Add(90 * time.Second).UnixMilli()}}}}
		vc := newSidecarBrowsersViewController(ownerCtx, source, defaultSidecarBrowsersSettings())
		vc.Start()
		defer vc.Close()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Waiting.Len(), 1)
		reads := source.reads
		source.lists.waiting = nil
		sidecarViewSettle()
		connect.AssertEqual(t, source.reads, reads+1)
		connect.AssertEqual(t, vc.GetSnapshot().Waiting.Len(), 0)

		source.lists.browsers = []*SidecarBrowser{{Id: "a", Name: "Firefox"}}
		source.gone.Store(true)
		vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Browsers.Len(), 0)
		connect.AssertEqual(t, vc.GetSnapshot().Read.State, SidecarReadNotAllowed)
	})
}

type testQuickLoginSource struct {
	sidecarTestMember
	entries []*SidecarVaultEntry
	secret  sidecarDeskSecret
	err     error
	itself  bool
	reads   []string
}

func (self *testQuickLoginSource) readQuickLogins(ctx context.Context) ([]*SidecarVaultEntry, error) {
	return self.entries, nil
}

func (self *testQuickLoginSource) readSecret(ctx context.Context, entryId string, secret string) (*sidecarDeskSecret, error) {
	self.reads = append(self.reads, secret)
	read := self.secret
	return &read, self.err
}

func (self *testQuickLoginSource) unlocksItself() bool {
	return self.itself
}

func testQuickEntry(title string, username string, site string) *SidecarVaultEntry {
	entry := &SidecarVaultEntry{EntryId: newId(connect.NewId()), State: sidecarDeskCategoryLive, Title: title, Username: username, HasPassword: true, HasTotp: true, Urls: NewStringList()}
	entry.Urls.Add(site)
	return entry
}

func testQuickLoginShown(t *testing.T, source *testQuickLoginSource, test func(t *testing.T, vc *SidecarQuickLoginViewController, ids []string)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		vc := newSidecarQuickLoginViewController(ownerCtx, source, defaultSidecarQuickLoginSettings())
		vc.Start()
		sidecarViewSettle()
		ids := []string{}
		for _, entry := range source.entries {
			ids = append(ids, entry.EntryId.String())
		}
		test(t, vc, ids)
		vc.Close()
	})
}

// What is typed finds a login by its title, its user name and its site, the best first. A
// burned login is in no list.
func TestSidecarQuickLoginFinds(t *testing.T) {
	burned := testQuickEntry("Shop of old", "mara.o", "https://old.example")
	burned.State = "burned"
	source := &testQuickLoginSource{entries: []*SidecarVaultEntry{
		testQuickEntry("Workshop", "mara.w", "https://work.example"), testQuickEntry("Shop", "mara", "https://www.shop.example/login"),
		testQuickEntry("", "mara.b", "bank.example"), burned,
	}}
	testQuickLoginShown(t, source, func(t *testing.T, vc *SidecarQuickLoginViewController, ids []string) {
		titles := func(query string) []string {
			vc.SetQuery(query)
			sidecarViewSettle()
			found := []string{}
			snapshot := vc.GetSnapshot()
			for i := range snapshot.Logins.Len() {
				found = append(found, snapshot.Logins.Get(i).Title)
			}
			return found
		}
		connect.AssertEqual(t, titles(""), []string{"bank.example", "Shop", "Workshop"})
		connect.AssertEqual(t, titles("shop"), []string{"Shop", "Workshop"})
		connect.AssertEqual(t, titles(" MARA  bank "), []string{"bank.example"})
		connect.AssertEqual(t, titles("nothing"), []string{})
		connect.AssertEqual(t, vc.GetSnapshot().Read.State, SidecarReadContent)
	})
}

// A password is read once the person unlocked for it, and is taken once. A user name takes
// no unlock.
func TestSidecarQuickLoginUnlocksForEachSecret(t *testing.T) {
	source := &testQuickLoginSource{entries: []*SidecarVaultEntry{testQuickEntry("Shop", "mara", "https://shop.example")}, secret: sidecarDeskSecret{text: "synthetic password"}}
	testQuickLoginShown(t, source, func(t *testing.T, vc *SidecarQuickLoginViewController, ids []string) {
		connect.AssertEqual(t, vc.TakeUse() == nil, true)
		vc.Use(ids[0], SidecarQuickUserName, SidecarQuickCopy)
		synctest.Wait()
		use := vc.TakeUse()
		connect.AssertEqual(t, use.Text, "mara")
		connect.AssertEqual(t, use.Secret, false)
		connect.AssertEqual(t, use.ClearSeconds, 0)

		vc.Use(ids[0], SidecarMailSecretPassword, SidecarQuickCopy)
		synctest.Wait()
		unlock := vc.GetSnapshot().Unlock
		connect.AssertEqual(t, unlock != 0 && len(source.reads) == 0 && vc.TakeUse() == nil, true)
		vc.Unlocked(unlock+1, true)
		vc.Unlocked(unlock, false)
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.reads), 0)
		connect.AssertEqual(t, vc.GetSnapshot().Task.State, SidecarMailTaskNone)
		// a late yes to the closed prompt opens nothing
		vc.Unlocked(unlock, true)
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.reads), 0)

		vc.Use(ids[0], SidecarMailSecretPassword, SidecarQuickCopy)
		synctest.Wait()
		vc.Unlocked(vc.GetSnapshot().Unlock, true)
		synctest.Wait()
		use = vc.TakeUse()
		connect.AssertEqual(t, use.Text, "synthetic password")
		connect.AssertEqual(t, use.Secret, true)
		connect.AssertEqual(t, use.ClearSeconds, sidecarQuickClearSeconds)
		connect.AssertEqual(t, vc.TakeUse() == nil, true)
	})
}

// Where ur asks the person itself the window waits for its answer. A code is cleared as it
// ends, what nobody took is gone soon, and a closed prompt says nothing.
func TestSidecarQuickLoginKeepsNothing(t *testing.T) {
	source := &testQuickLoginSource{entries: []*SidecarVaultEntry{testQuickEntry("Shop", "mara", "https://shop.example")}, itself: true}
	testQuickLoginShown(t, source, func(t *testing.T, vc *SidecarQuickLoginViewController, ids []string) {
		source.secret = sidecarDeskSecret{text: "123456", expiresMillis: time.Now().Add(20 * time.Second).UnixMilli()}
		vc.Use(ids[0], SidecarMailSecretCode, SidecarQuickCopy)
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().Unlock, int64(0))
		connect.AssertEqual(t, vc.TakeUse().ClearSeconds, 20)

		vc.Use(ids[0], SidecarMailSecretCode, SidecarQuickCopy)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.TakeUse() == nil, true)

		source.err = &sidecarMailRefusal{code: SidecarUnlockDeclined}
		vc.Use(ids[0], SidecarMailSecretPassword, SidecarQuickCopy)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Task.State, SidecarMailTaskNone)
		source.err = errors.New("synthetic")
		vc.Use(ids[0], SidecarMailSecretPassword, SidecarQuickCopy)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Task.State, SidecarMailTaskRefused)
		connect.AssertEqual(t, vc.TakeUse() == nil, true)

		// the window closes: what was typed and made ready goes
		source.err = nil
		vc.SetQuery("shop")
		vc.Use(ids[0], SidecarMailSecretCode, SidecarQuickCopy)
		synctest.Wait()
		vc.Stop()
		synctest.Wait()
		connect.AssertEqual(t, vc.TakeUse() == nil, true)
		connect.AssertEqual(t, vc.GetSnapshot().Query, "")
	})
}

// The page of a passkey opens its site where a browser is connected, and else says how to
// connect one. It follows the browsers.
func TestSidecarPasskeyUseFollowsTheBrowsers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testBrowsersSource{}
		vc := newSidecarPasskeyUseViewController(ownerCtx, source, "login-1", defaultSidecarViewSettings())
		vc.Start()
		defer vc.Close()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Site, "shop.example")
		connect.AssertEqual(t, vc.GetSnapshot().Ready, false)
		connect.AssertEqual(t, vc.GetSnapshot().CanConnect, true)
		source.lists.browsers = []*SidecarBrowser{{Id: "a", Name: "Firefox"}}
		source.changed()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Ready, true)

		gone := newSidecarPasskeyUseViewController(ownerCtx, source, "login-2", defaultSidecarViewSettings())
		gone.Start()
		defer gone.Close()
		sidecarViewSettle()
		connect.AssertEqual(t, gone.GetSnapshot().Read.State, SidecarReadEmpty)
	})
}

// The page that a passkey opens is one of its own site and https, whatever the login keeps.
func TestSidecarPasskeySite(t *testing.T) {
	for _, one := range []struct {
		urls []string
		site string
	}{
		{nil, "https://shop.example"},
		{[]string{"http://shop.example/login", "https://shop.example/login"}, "https://shop.example/login"},
		{[]string{"login.shop.example"}, "https://login.shop.example"},
		{[]string{"https://shop.example.evil.example", "https://notshop.example", "javascript://shop.example/%0aalert(1)", "https://mara@shop.example"}, "https://shop.example"},
	} {
		connect.AssertEqual(t, sidecarPasskeySite("shop.example", one.urls), one.site)
	}
}
