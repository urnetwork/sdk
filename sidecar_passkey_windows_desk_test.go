//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/urnetwork/sidecar"
)

// A vault behind a prompt that answers at once, or waits for its context.
type testWindowsPasskeySource struct {
	entries []*SidecarVaultEntry
	away    bool
	asks    bool
	unlock  func(ctx context.Context) error

	made    []*sidecar.MailVaultEntryUpdate
	dropped []sidecar.Id
	created []*sidecar.MailPasskeyCreateArgs
	used    []*sidecar.MailPasskeyAssertionArgs
}

var testWindowsPasskeyMadeId = sidecar.Id{0xee}

func (self *testWindowsPasskeySource) current() bool { return !self.away }

func (self *testWindowsPasskeySource) unlocksItself() bool { return self.asks }

func (self *testWindowsPasskeySource) listen(book func(), inbox func()) Sub {
	return newSub(func() {})
}

func (self *testWindowsPasskeySource) readQuickLogins(ctx context.Context) ([]*SidecarVaultEntry, error) {
	return self.entries, ctx.Err()
}

func (self *testWindowsPasskeySource) makePasskeyLogin(ctx context.Context, update *sidecar.MailVaultEntryUpdate) (sidecar.Id, error) {
	self.made = append(self.made, update)
	return testWindowsPasskeyMadeId, nil
}

func (self *testWindowsPasskeySource) dropPasskeyLogin(ctx context.Context, entryId sidecar.Id) error {
	self.dropped = append(self.dropped, entryId)
	return ctx.Err()
}

func (self *testWindowsPasskeySource) makePasskey(ctx context.Context, args *sidecar.MailPasskeyCreateArgs) (*sidecar.MailPasskeyRegistration, error) {
	self.created = append(self.created, args)
	if err := self.unlock(ctx); err != nil {
		return nil, err
	}
	return &sidecar.MailPasskeyRegistration{CredentialId: sidecar.Id{9}, RpId: args.RpId, UserHandle: args.UserHandle, AuthenticatorData: []byte("data")}, nil
}

func (self *testWindowsPasskeySource) usePasskey(ctx context.Context, args *sidecar.MailPasskeyAssertionArgs) (*sidecar.MailPasskeyAssertion, error) {
	self.used = append(self.used, args)
	if err := self.unlock(ctx); err != nil {
		return nil, err
	}
	return &sidecar.MailPasskeyAssertion{CredentialId: sidecar.Id(args.AllowCredentialIds[0]), AuthenticatorData: []byte("data"), Signature: []byte("signature"), UserHandle: []byte("user")}, nil
}

func testWindowsPasskeyLogin(number byte, site string, user string, passkey bool) *SidecarVaultEntry {
	urls := NewStringList()
	urls.Add("https://" + site)
	entry := &SidecarVaultEntry{EntryId: newId([16]byte{number}), State: sidecarDeskCategoryLive, Title: site, Username: user, Urls: urls}
	if passkey {
		credentialId := sidecar.Id{number, 1}
		entry.HasPasskey, entry.PasskeyRpId, entry.PasskeyUserName = true, site, user
		entry.PasskeyCredentialId, entry.PasskeyUserHandle = sidecarMailPasskeyText(credentialId[:]), sidecarMailPasskeyText([]byte(user))
	}
	return entry
}

func newTestWindowsPasskeys(entries ...*SidecarVaultEntry) (*SidecarWindowsPasskeys, *testWindowsPasskeySource) {
	source := &testWindowsPasskeySource{entries: entries, asks: true, unlock: func(ctx context.Context) error { return ctx.Err() }}
	return newSidecarWindowsPasskeys(context.Background(), source), source
}

func testWindowsPasskeyCreate(site string, user string) *SidecarWindowsPasskeyRequest {
	request := NewSidecarWindowsPasskeyRequest(site, make([]byte, 32))
	request.SetUser([]byte("handle"), user)
	request.AddAlgorithm(-257)
	request.AddAlgorithm(-7)
	return request
}

type testWindowsPasskeyChooser struct {
	choose   int
	accounts []string
}

func (self *testWindowsPasskeyChooser) ChooseAccount(rpId string, accounts *StringList) int {
	self.accounts = accounts.getAll()
	return self.choose
}

// A new passkey goes to the site's login of the same user, else to a new one.
func TestSidecarWindowsPasskeyCreateFindsItsLogin(t *testing.T) {
	passkeys, source := newTestWindowsPasskeys(
		testWindowsPasskeyLogin(1, "other.example.com", "Mo", false),
		testWindowsPasskeyLogin(2, "shop.example.org", "Someone", false),
		testWindowsPasskeyLogin(3, "shop.example.org", "mo", true),
		testWindowsPasskeyLogin(4, "www.example.org", "MO", false),
	)
	reply := passkeys.Create(testWindowsPasskeyCreate("shop.example.org", "mo"), "one")
	if reply.Outcome() != SidecarWindowsPasskeyDone || reply.AuthenticatorData() != hex.EncodeToString([]byte("data")) || len(source.made) != 0 ||
		len(source.created) != 1 || source.created[0].EntryId != (sidecar.Id{4}) || source.created[0].Client.UserVerified {
		t.Fatalf("the site's login of that user did not get it: %q, %+v", reply.Outcome(), source.created)
	}
	reply = passkeys.Create(testWindowsPasskeyCreate("new.example.net", "mo"), "two")
	if reply.Outcome() != SidecarWindowsPasskeyDone || len(source.made) != 1 || *source.made[0].Username != "mo" ||
		!slices.Equal(*source.made[0].Urls, []string{"https://new.example.net"}) || source.created[1].EntryId != testWindowsPasskeyMadeId || len(source.dropped) != 0 {
		t.Fatalf("a new site got no login of its own: %q", reply.Outcome())
	}
}

// What the person refuses, and what Windows takes back, leaves no login behind.
func TestSidecarWindowsPasskeyCreateLeavesNothingBehind(t *testing.T) {
	passkeys, source := newTestWindowsPasskeys()
	source.unlock = func(ctx context.Context) error { return &sidecarReadError{id: SidecarUnlockDeclined} }
	if reply := passkeys.Create(testWindowsPasskeyCreate("example.net", "mo"), "one"); reply.Outcome() != SidecarWindowsPasskeyCancelled || len(source.dropped) != 1 {
		t.Fatalf("the person said no: %q, %d dropped", reply.Outcome(), len(source.dropped))
	}
	source.unlock = func(ctx context.Context) error { return &sidecarReadError{id: SidecarUnlockTooMany} }
	if reply := passkeys.Create(testWindowsPasskeyCreate("example.net", "mo"), "two"); reply.Outcome() != SidecarWindowsPasskeyFailed || reply.ErrorId() != SidecarUnlockTooMany {
		t.Fatalf("no prompt came: %q %q", reply.Outcome(), reply.ErrorId())
	}
	synctest.Test(t, func(t *testing.T) {
		source.unlock = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
		source.dropped = nil
		answered := make(chan *SidecarWindowsPasskeyReply, 1)
		go func() { answered <- passkeys.Create(testWindowsPasskeyCreate("example.net", "mo"), "three") }()
		synctest.Wait()
		if reply := passkeys.Create(testWindowsPasskeyCreate("example.net", "mo"), "four"); reply.Outcome() != SidecarWindowsPasskeyBusy {
			t.Errorf("two questions at once: %q", reply.Outcome())
		}
		passkeys.Cancel("four")
		synctest.Wait()
		select {
		case <-answered:
			t.Error("another question's end ended this one")
		default:
		}
		passkeys.Cancel("three")
		if reply := <-answered; reply.Outcome() != SidecarWindowsPasskeyCancelled || !slices.Equal(source.dropped, []sidecar.Id{testWindowsPasskeyMadeId}) {
			t.Errorf("Windows took it back: %q, %v dropped", reply.Outcome(), source.dropped)
		}
		passkeys.Cancel("five")
		if reply := passkeys.Create(testWindowsPasskeyCreate("example.net", "mo"), "five"); reply.Outcome() != SidecarWindowsPasskeyCancelled || len(source.dropped) != 1 {
			t.Errorf("Windows took it back before it came: %q", reply.Outcome())
		}
	})
}

// The prompt opens over the window that asks, and over the app's own again after it, whatever became of the question.
func TestSidecarWindowsPasskeyAsksOverItsWindow(t *testing.T) {
	SetSidecarInAppPromptWindow(7)
	t.Cleanup(func() { SetSidecarInAppPromptWindow(0) })
	passkeys, source := newTestWindowsPasskeys()
	for _, test := range []struct {
		window int64
		over   uint64
		err    error
	}{{window: 9, over: 9}, {window: 9, over: 9, err: &sidecarReadError{id: SidecarUnlockDeclined}}, {over: 7}} {
		over := uint64(0)
		source.unlock = func(ctx context.Context) error {
			over = sidecarInAppPromptOver()
			// the app comes to the front meanwhile
			SetSidecarInAppPromptWindow(8)
			return test.err
		}
		request := testWindowsPasskeyCreate("example.net", "mo")
		if test.window != 0 {
			request.SetWindow(test.window)
		}
		passkeys.Create(request, "one")
		if over != test.over || sidecarInAppPromptOver() != 8 {
			t.Fatalf("%+v: the prompt was over %d, and the next is over %d", test, over, sidecarInAppPromptOver())
		}
		SetSidecarInAppPromptWindow(7)
	}
}

// Nothing is asked of the person, and nothing made, for what Burner doesn't answer.
func TestSidecarWindowsPasskeyRefusesBeforeThePrompt(t *testing.T) {
	excluded := testWindowsPasskeyCreate("shop.example.org", "mo")
	heldId := sidecar.Id{3, 1}
	excluded.AddCredential(heldId[:])
	noEs256 := NewSidecarWindowsPasskeyRequest("example.net", make([]byte, 32))
	noEs256.AddAlgorithm(-257)
	silent := testWindowsPasskeyCreate("example.net", "mo")
	silent.SetWithoutPerson()
	for _, test := range []struct {
		name    string
		request *SidecarWindowsPasskeyRequest
		outcome string
	}{
		{name: "an excluded one", request: excluded, outcome: SidecarWindowsPasskeyHeld},
		{name: "another kind of key", request: noEs256, outcome: SidecarWindowsPasskeyUnsupported},
		{name: "nobody there", request: silent, outcome: SidecarWindowsPasskeyUnsupported},
		{name: "an approval key", request: testWindowsPasskeyCreate("ur.io", "mo"), outcome: SidecarWindowsPasskeyUnsupported},
		{name: "none", request: nil, outcome: SidecarWindowsPasskeyUnsupported},
		{name: "no hash", request: NewSidecarWindowsPasskeyRequest("example.net", nil), outcome: SidecarWindowsPasskeyFailed},
	} {
		passkeys, source := newTestWindowsPasskeys(testWindowsPasskeyLogin(3, "shop.example.org", "mo", true))
		if reply := passkeys.Create(test.request, "one"); reply.Outcome() != test.outcome || len(source.made)+len(source.created) != 0 {
			t.Errorf("%s: %q, %d made", test.name, reply.Outcome(), len(source.made))
		}
	}
	passkeys, source := newTestWindowsPasskeys()
	source.asks = false
	if reply := passkeys.Create(testWindowsPasskeyCreate("example.net", "mo"), "one"); reply.Outcome() != SidecarWindowsPasskeyFailed || len(source.made) != 0 {
		t.Errorf("a vault that asks nobody: %q", reply.Outcome())
	}
	source.asks, source.away = true, true
	if reply := passkeys.Create(testWindowsPasskeyCreate("example.net", "mo"), "one"); reply.Outcome() != SidecarWindowsPasskeyFailed || len(source.made) != 0 {
		t.Errorf("nobody signed in: %q", reply.Outcome())
	}
}

func TestSidecarWindowsPasskeySignIn(t *testing.T) {
	burned := testWindowsPasskeyLogin(5, "example.org", "gone", true)
	burned.State = sidecarDeskCategoryBurned
	passkeys, source := newTestWindowsPasskeys(
		testWindowsPasskeyLogin(1, "example.org", "zoe", true), testWindowsPasskeyLogin(2, "example.org", "mo", true),
		testWindowsPasskeyLogin(3, "shop.example.org", "mo", true), testWindowsPasskeyLogin(4, "example.org", "ann", false), burned,
	)
	request := func(ids ...sidecar.Id) *SidecarWindowsPasskeyRequest {
		request := NewSidecarWindowsPasskeyRequest("example.org", make([]byte, 32))
		for _, id := range ids {
			request.AddCredential(id[:])
		}
		return request
	}
	chooser := &testWindowsPasskeyChooser{choose: 1}
	reply := passkeys.SignIn(request(), "one", chooser)
	if reply.Outcome() != SidecarWindowsPasskeyDone || !slices.Equal(chooser.accounts, []string{"mo", "zoe"}) || source.used[0].EntryId != (sidecar.Id{1}) ||
		reply.Signature() != hex.EncodeToString([]byte("signature")) || reply.UserHandle() != hex.EncodeToString([]byte("user")) ||
		reply.CredentialId() != hex.EncodeToString(source.used[0].AllowCredentialIds[0]) {
		t.Fatalf("the account that was chosen: %q of %v, %+v", reply.Outcome(), chooser.accounts, source.used)
	}
	chooser.accounts = nil
	if reply := passkeys.SignIn(request(sidecar.Id{2, 1}, sidecar.Id{7}), "one", chooser); reply.Outcome() != SidecarWindowsPasskeyDone || chooser.accounts != nil || source.used[1].EntryId != (sidecar.Id{2}) {
		t.Errorf("the one that the site named: %q", reply.Outcome())
	}
	for _, id := range []sidecar.Id{{3, 1}, {5, 1}, {7}} {
		if reply := passkeys.SignIn(request(id), "one", chooser); reply.Outcome() != SidecarWindowsPasskeyNone {
			t.Errorf("%v: %q", id, reply.Outcome())
		}
	}
	for _, choose := range []int{-1, 2} {
		if reply := passkeys.SignIn(request(), "one", &testWindowsPasskeyChooser{choose: choose}); reply.Outcome() != SidecarWindowsPasskeyCancelled {
			t.Errorf("%d chosen: %q", choose, reply.Outcome())
		}
	}
	source.unlock = func(ctx context.Context) error { return sidecar.ErrMailPasskeyAbsent }
	if reply := passkeys.SignIn(request(sidecar.Id{2, 1}), "one", nil); reply.Outcome() != SidecarWindowsPasskeyNone {
		t.Errorf("a passkey that went meanwhile: %q", reply.Outcome())
	}
	source.unlock = func(ctx context.Context) error { return errors.New("no") }
	if reply := passkeys.SignIn(request(sidecar.Id{2, 1}), "one", nil); reply.Outcome() != SidecarWindowsPasskeyFailed || reply.Signature() != "" {
		t.Errorf("a vault that fails: %q", reply.Outcome())
	}
}

// Two logins of one user name are told apart.
func TestSidecarWindowsPasskeyAccountNames(t *testing.T) {
	a, b, c := testWindowsPasskeyLogin(1, "example.org", "mo", true), testWindowsPasskeyLogin(2, "example.org", "mo", true), testWindowsPasskeyLogin(3, "example.org", "", true)
	a.Title, b.Title = "Work", "Home"
	names := sidecarWindowsPasskeyAccounts([]*SidecarVaultEntry{a, b, c}).getAll()
	if !slices.Contains(names, "mo (Work)") || !slices.Contains(names, "mo (Home)") || !slices.Contains(names, "example.org") {
		t.Errorf("the accounts are %v", names)
	}
}

func TestSidecarWindowsPasskeyChanges(t *testing.T) {
	passkeys, source := newTestWindowsPasskeys(
		testWindowsPasskeyLogin(1, "example.org", "mo", true), testWindowsPasskeyLogin(2, "example.net", "zoe", true),
		testWindowsPasskeyLogin(3, "example.com", "ann", false), testWindowsPasskeyLogin(4, "ur.io", "mo", true),
	)
	names := func(list *SidecarWindowsPasskeyCredentialList) []string {
		names := []string{}
		for _, credential := range list.getAll() {
			names = append(names, credential.RpId+" "+credential.UserName)
		}
		return names
	}
	first := passkeys.Changes(nil)
	if !slices.Equal(names(first.Add), []string{"example.org mo", "example.net zoe"}) || first.Remove.Len() != 0 {
		t.Fatalf("an empty list: %v, %v", names(first.Add), names(first.Remove))
	}
	if got := first.Add.Get(0); got.UserHandle != hex.EncodeToString([]byte("mo")) || len(got.CredentialId) != 32 {
		t.Errorf("the ids are not in hex: %+v", got)
	}
	held := first.Add
	if again := passkeys.Changes(held); again.Add.Len() != 0 || again.Remove.Len() != 0 {
		t.Errorf("nothing changed: %v, %v", names(again.Add), names(again.Remove))
	}
	source.entries[0].PasskeyUserName = "mo again"
	source.entries = source.entries[:1]
	if after := passkeys.Changes(held); !slices.Equal(names(after.Remove), []string{"example.org mo", "example.net zoe"}) || !slices.Equal(names(after.Add), []string{"example.org mo again"}) {
		t.Errorf("one renamed and one gone: %v, %v", names(after.Add), names(after.Remove))
	}
	source.away = true
	if passkeys.Changes(held) != nil {
		t.Error("the list changes with nobody signed in")
	}
}
