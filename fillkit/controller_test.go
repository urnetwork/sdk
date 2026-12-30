package fillkit

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar/fill"
)

// The device's key: each request counts one unlock, however often its context asks after it.
type testDeviceKey struct {
	private  *ecdh.PrivateKey
	lock     sync.Mutex
	statusId string
	asked    int
}

func (self *testDeviceKey) PublicKey() []byte { return self.private.PublicKey().Bytes() }

func (self *testDeviceKey) SharedSecret(peer []byte) *Unlocked {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.asked += 1
	if self.statusId != "" {
		return NewUnlocked(self.statusId, nil)
	}
	public, err := ecdh.P256().NewPublicKey(peer)
	if err != nil {
		return NewUnlocked(UnlockFailed, nil)
	}
	secret, err := self.private.ECDH(public)
	if err != nil {
		return NewUnlocked(UnlockFailed, nil)
	}
	return NewUnlocked(UnlockOk, secret)
}

func (self *testDeviceKey) answer(statusId string) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.statusId = statusId
}

func (self *testDeviceKey) askedCount() int {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.asked
}

type testWorld struct {
	t        testing.TB
	dir      string
	stampKey []byte
	key      *testDeviceKey
	app      *ecdh.PrivateKey
	store    *fill.Store
	settings *controllerSettings
	passkey  *fill.Passkey
}

func newTestWorld(t testing.TB) *testWorld {
	t.Helper()
	world := &testWorld{t: t, dir: filepath.Join(t.TempDir(), "fill"), stampKey: bytes.Repeat([]byte{4}, fill.StampKeyByteCount), key: &testDeviceKey{}, settings: defaultControllerSettings()}
	var err error
	if world.key.private, err = ecdh.P256().GenerateKey(rand.Reader); err != nil {
		t.Fatal(err)
	}
	if world.app, err = ecdh.P256().GenerateKey(rand.Reader); err != nil {
		t.Fatal(err)
	}
	if world.passkey, err = fill.NewPasskey(); err != nil {
		t.Fatal(err)
	}
	world.store = fill.NewStore(world.dir, world.stampKey)
	return world
}

func (self *testWorld) write(contents *fill.Copy) {
	self.t.Helper()
	file, err := fill.SealCopy(contents, &fill.Keys{Fill: self.key.PublicKey(), App: self.app.PublicKey().Bytes()}, self.store.Copy)
	if err != nil {
		self.t.Fatal(err)
	}
	if err := self.store.WriteCopy(file); err != nil {
		self.t.Fatal(err)
	}
}

func (self *testWorld) writeLogins() {
	self.t.Helper()
	self.write(&fill.Copy{Made: 1, Zone: "acme.root.example", Spares: []string{"otter-4821"}, Addresses: []string{"news@fern-1200.acme.root.example"}, Logins: []*fill.Login{
		{Id: fill.Id{1}, Title: "Shop", Username: "shop@reed-7012.acme.root.example", Origins: []string{"https://shop.example"}, HasPassword: true, HasTotp: true, Updated: 3,
			Secrets: &fill.Secrets{Password: "synthetic shop", Totp: &fill.Totp{Secret: []byte("12345678901234567890"), Algorithm: fill.TotpSha1, Digits: 6, Period: 30}}},
		{Id: fill.Id{2}, Title: "Shop, work", Username: "work", Origins: []string{"https://shop.example"}, HasPassword: true, Updated: 2, Secrets: &fill.Secrets{Password: "synthetic work"}},
		{Id: fill.Id{3}, Title: "Bank", Username: "pat", Origins: []string{"https://bank.example"}, Updated: 1,
			Passkey: &fill.LoginPasskey{RpId: "bank.example", Id: self.passkey.Id, UserHandle: []byte("a handle"), UserName: "pat"},
			Secrets: &fill.Secrets{PasskeyKey: self.passkey.PrivateKey}},
	}})
}

type testListener chan struct{}

func (self testListener) Changed() {
	select {
	case self <- struct{}{}:
	default:
	}
}

type testPage struct {
	*Controller
	t       testing.TB
	changed testListener
}

func (self *testWorld) open(request *Request) *testPage {
	self.t.Helper()
	page := &testPage{Controller: newController(self.settings, self.dir, self.stampKey, self.key, request), t: self.t, changed: make(testListener, 1)}
	page.SetListener(page.changed)
	self.t.Cleanup(page.Close)
	page.Start()
	return page
}

// Waits for the page that is says is right.
func (self *testPage) until(what string, is func(now *Snapshot) bool) *Snapshot {
	self.t.Helper()
	timeout := time.After(20 * time.Second)
	for {
		now := self.GetSnapshot()
		if is(now) {
			return now
		}
		select {
		case <-self.changed:
		case <-timeout:
			self.t.Fatalf("no %s: the page is %q, the problem %q, %d rows", what, now.StateId, now.ProblemId, now.Rows.Len())
		}
	}
}

func (self *testPage) state(stateId string) *Snapshot {
	self.t.Helper()
	return self.until(stateId, func(now *Snapshot) bool { return now.StateId == stateId })
}

func testRowsOf(now *Snapshot) []string {
	rows := []string{}
	for index := range now.Rows.Len() {
		row := now.Rows.Get(index)
		rows = append(rows, row.KindId+" "+row.Title)
	}
	return rows
}

func siteRequest(kindId string, url string) *Request {
	request := NewRequest(kindId)
	request.AddService(ServiceUrl, url)
	return request
}

// Nothing is read or shown before the unlock, every request asks for one, and only this site's logins are listed.
func TestALoginIsFilledAfterAnUnlock(t *testing.T) {
	world := newTestWorld(t)
	world.writeLogins()
	world.key.answer(UnlockCanceled)
	page := world.open(siteRequest(RequestLogins, "https://shop.example/login?next=1"))
	now := page.until("refused unlock", func(now *Snapshot) bool { return now.ProblemId == ProblemUnlockCanceled })
	if now.StateId != StateLocked || now.Unlocking || now.Rows.Len() != 0 || now.Site != "shop.example" {
		t.Fatalf("a page that is locked: %+v", now)
	}
	page.Choose(RowPassword + " " + fill.Id{1}.String())
	page.SignUp()
	world.key.answer(UnlockLockedOut)
	page.Unlock()
	page.until("locked device", func(now *Snapshot) bool { return now.ProblemId == ProblemUnlockLocked })
	world.key.answer("")
	page.Unlock()
	now = page.until("list", func(now *Snapshot) bool { return now.StateId == StateList && 0 < now.Rows.Len() })
	if rows := testRowsOf(now); !slices.Equal(rows, []string{"password Shop", "password Shop, work"}) {
		t.Fatalf("rows %q", rows)
	}
	page.Search("nobody")
	page.until("empty search", func(now *Snapshot) bool { return now.EmptyId == EmptySearch })
	page.Search("WORK shop")
	now = page.until("search", func(now *Snapshot) bool { return now.Rows.Len() == 1 })
	page.Choose("password " + fill.Id{3}.String())
	page.Choose(now.Rows.Get(0).Id)
	outcome := page.state(StateDone).Outcome
	if outcome.KindId != OutcomePassword || outcome.Username != "work" || outcome.Password != "synthetic work" {
		t.Fatalf("filled %q for %q", outcome.KindId, outcome.Username)
	}
	asked := world.key.askedCount()
	world.open(siteRequest(RequestLogins, "https://shop.example")).until("list", func(now *Snapshot) bool { return 0 < now.Rows.Len() })
	if world.key.askedCount() != asked+1 {
		t.Fatal("the next request asked for no unlock")
	}
	// another site, a parent and a child of it, have no login here
	for _, url := range []string{"https://www.shop.example", "https://evilshop.example", "https://other.example"} {
		if now := world.open(siteRequest(RequestLogins, url)).state(StateList); now.EmptyId != EmptyNothing && now.Rows.Len() != 0 {
			t.Errorf("%s lists %q", url, testRowsOf(now))
		}
	}
}

// A copy that the app last checked more than a day ago fills no login below the root of networks' names, whose address may be
// another network's by now, and the rest as before. What the person saved here since is for the site as it is.
func TestAnOldCopyFillsNothingBelowTheRoot(t *testing.T) {
	const below, outside = "https://ravenwood.root.example", "https://shop.example"
	world := newTestWorld(t)
	write := func(checked time.Time) {
		world.write(&fill.Copy{Made: 1, Root: "root.example", Checked: checked.UnixMilli(), Logins: []*fill.Login{
			{Id: fill.Id{1}, Title: "Shop", Username: "pat", Origins: []string{below, outside}, HasPassword: true, Updated: 3, Secrets: &fill.Secrets{Password: "synthetic shop"}},
		}})
	}
	rows := func(url string) []string {
		return testRowsOf(world.open(siteRequest(RequestLogins, url)).until("answer", func(now *Snapshot) bool {
			return now.StateId == StateList && (0 < now.Rows.Len() || now.EmptyId == EmptyNothing)
		}))
	}
	write(time.Now().Add(-time.Hour))
	if got := rows(below); !slices.Equal(got, []string{"password Shop"}) {
		t.Fatalf("checked an hour ago: %q", got)
	}
	write(time.Now().Add(-fill.CheckedMaxAge - time.Hour))
	if got := rows(below); len(got) != 0 {
		t.Fatalf("checked more than a day ago: %q", got)
	}
	if got := rows(outside); !slices.Equal(got, []string{"password Shop"}) {
		t.Fatalf("elsewhere: %q", got)
	}
}

func TestWhatCannotBeFilledSaysWhy(t *testing.T) {
	world := newTestWorld(t)
	if now := world.open(siteRequest(RequestLogins, "https://shop.example")).state(StateNotSetUp); now.Unlocking {
		t.Fatal("asks for an unlock with nothing to open")
	}
	world.open(NewRequest(RequestSetup)).state(StateNotSetUp)
	world.writeLogins()
	world.open(NewRequest(RequestSetup)).state(StateReady)
	app := NewRequest(RequestLogins)
	app.SetAppName("An app")
	app.AddService(ServiceApp, "example.app")
	page := world.open(app)
	if now := page.state(StateNoSite); now.Site != "An app" {
		t.Fatalf("the app is %q", now.Site)
	}
	page.Cancel()
	if outcome := page.state(StateDone).Outcome; outcome.KindId != OutcomeCanceled || outcome.ReasonId != CancelNotFound {
		t.Fatalf("ends with %q", outcome.ReasonId)
	}
	world.open(siteRequest(RequestLogins, "http://shop.example")).state(StateNoSite)
	if world.key.askedCount() != 0 {
		t.Fatal("asked for an unlock for nothing")
	}
	// a copy for a key that is gone, and one that somebody else put there
	other := newTestWorld(t)
	world.key = other.key
	world.open(siteRequest(RequestLogins, "https://shop.example")).state(StateNotSetUp)
	world.stampKey = bytes.Repeat([]byte{5}, fill.StampKeyByteCount)
	world.open(siteRequest(RequestLogins, "https://shop.example")).state(StateNotSetUp)
}

// The login that was tapped above the keyboard is filled at once, if it is still that site's.
func TestTheChosenLogin(t *testing.T) {
	world := newTestWorld(t)
	world.writeLogins()
	at := time.Unix(59, 0)
	world.settings.now = func() time.Time { return at.Add(-20 * time.Second) }
	chosen := func(url string, id fill.Id, fillId string) *testPage {
		request := siteRequest(RequestLogin, url)
		request.SetLogin(id.String(), fillId)
		return world.open(request)
	}
	if outcome := chosen("https://shop.example", fill.Id{1}, FillPassword).state(StateDone).Outcome; outcome.Password != "synthetic shop" || outcome.Username != "shop@reed-7012.acme.root.example" {
		t.Fatalf("filled %q", outcome.KindId)
	}
	// RFC 6238's vector: 94287082 at 59 s, the last six digits here
	if outcome := chosen("https://shop.example", fill.Id{1}, FillCode).state(StateDone).Outcome; outcome.KindId != OutcomeCode || outcome.Code != "287082" {
		t.Fatalf("the code %q", outcome.Code)
	}
	for _, page := range []*testPage{
		chosen("https://bank.example", fill.Id{1}, FillPassword), chosen("https://shop.example", fill.Id{9}, FillPassword), chosen("https://shop.example", fill.Id{2}, FillCode),
	} {
		page.until("login that is gone", func(now *Snapshot) bool { return now.StateId == StateList && now.ProblemId == ProblemLoginGone })
	}
	codes := world.open(siteRequest(RequestCodes, "https://shop.example"))
	if rows := testRowsOf(codes.until("codes", func(now *Snapshot) bool { return 0 < now.Rows.Len() })); !slices.Equal(rows, []string{"code Shop"}) {
		t.Fatalf("codes %q", rows)
	}
	// half a second from its end, a code gives way to the next
	world.settings.now = func() time.Time { return at.Add(500 * time.Millisecond) }
	waited := chosen("https://shop.example", fill.Id{1}, FillCode)
	waited.until("wait", func(now *Snapshot) bool { return now.WaitingForCode || now.StateId == StateDone })
	next, _, err := (&fill.Totp{Secret: []byte("12345678901234567890"), Algorithm: fill.TotpSha1, Digits: 6, Period: 30}).Code(time.Unix(60, 0))
	if err != nil {
		t.Fatal(err)
	}
	if outcome := waited.state(StateDone).Outcome; outcome.Code != next {
		t.Fatalf("the code %q, not the next one", outcome.Code)
	}
}

// A new login: its address made ahead, its password drawn, both kept for the app before the form has them, and filled by the
// next request though the app never ran.
func TestANewLoginIsKeptBeforeItIsFilled(t *testing.T) {
	world := newTestWorld(t)
	world.writeLogins()
	page := world.open(siteRequest(RequestLogins, "https://www.new.example/join"))
	page.until("nothing", func(now *Snapshot) bool { return now.EmptyId == EmptyNothing && now.CanSignUp })
	page.SignUp()
	now := page.until("sign-up", func(now *Snapshot) bool { return now.StateId == StateSignUp && now.CanConfirm })
	if now.Username != "new@otter-4821.acme.root.example" || len(now.Password) != 24 || !now.Rows.Get(0).Selected || now.Rows.Get(0).KindId != RowNewAddress || now.Rows.Len() != 2 {
		t.Fatalf("the new login's page: %q, rows %q", now.Username, testRowsOf(now))
	}
	page.SetPassword("")
	page.until("no password", func(now *Snapshot) bool { return now.ProblemId == ProblemNoPassword && !now.CanConfirm })
	page.DrawPassword()
	page.SetUsername("typed")
	now = page.until("typed name", func(now *Snapshot) bool { return now.Username == "typed" && now.CanConfirm })
	if now.Rows.Get(0).Selected {
		t.Fatal("an address stays chosen beside a typed name")
	}
	page.Choose(now.Rows.Get(0).Id)
	now = page.until("address", func(now *Snapshot) bool { return now.Username == "new@otter-4821.acme.root.example" })
	page.Confirm()
	outcome := page.state(StateDone).Outcome
	if outcome.Username != now.Username || outcome.Password != now.Password {
		t.Fatal("another login was filled than the page showed")
	}
	ids := world.store.SavedIds()
	if len(ids) != 1 || ids[0] != fill.LabelId("otter-4821") {
		t.Fatalf("%d logins wait for the app", len(ids))
	}
	saved, err := world.store.ReadSaved(ids[0], world.app)
	if err != nil || saved.Spare != "otter-4821" || saved.Origin != "https://www.new.example" || saved.Password != outcome.Password || saved.Address != outcome.Username {
		t.Fatalf("what waits for the app: %v", err)
	}
	again := world.open(siteRequest(RequestLogins, "https://www.new.example")).until("saved login", func(now *Snapshot) bool { return now.Rows.Len() == 1 })
	if again.Rows.Get(0).Detail != outcome.Username {
		t.Fatal("the login that was just made can't be filled")
	}
	text := world.open(NewRequest(RequestText)).until("addresses", func(now *Snapshot) bool { return 0 < now.Rows.Len() })
	if rows := testRowsOf(text); !text.NoNewAddress || !slices.Equal(rows, []string{"address new@otter-4821.acme.root.example", "address news@fern-1200.acme.root.example"}) {
		t.Fatalf("addresses %q", rows)
	}
	// too much waits: nothing is filled that isn't kept
	world.store.Saved.MaxCount = 1
	full := world.open(siteRequest(RequestLogins, "https://more.example"))
	full.store.Saved.MaxCount = 1
	full.until("list", func(now *Snapshot) bool { return now.CanSignUp })
	full.SignUp()
	full.state(StateSignUp)
	full.SetUsername("x")
	full.until("typed", func(now *Snapshot) bool { return now.Username == "x" })
	full.Confirm()
	if now := full.until("full", func(now *Snapshot) bool { return now.ProblemId == ProblemFull }); now.StateId != StateSignUp || now.Outcome != nil {
		t.Fatal("filled a login that was not kept")
	}
}

func TestAnAddressForAnyField(t *testing.T) {
	world := newTestWorld(t)
	world.writeLogins()
	page := world.open(NewRequest(RequestText))
	now := page.until("addresses", func(now *Snapshot) bool { return now.Rows.Len() == 2 })
	if now.CanSignUp || now.NoNewAddress {
		t.Fatal("the page of an address offers a login")
	}
	page.Choose(now.Rows.Get(0).Id)
	if outcome := page.state(StateDone).Outcome; outcome.KindId != OutcomeText || outcome.Text != "mail@otter-4821.acme.root.example" {
		t.Fatalf("the text %q", outcome.Text)
	}
	if saved, err := world.store.ReadSaved(fill.LabelId("otter-4821"), world.app); err != nil || saved.Spare != "otter-4821" || saved.Password != "" {
		t.Fatalf("an address that was given out is not told to the app: %v", err)
	}
}

func passkeyRequest(kindId string, rpId string, clientDataHash []byte) *Request {
	request := siteRequest(kindId, "https://"+rpId)
	request.SetPasskey(rpId, clientDataHash)
	return request
}

func TestAPasskeySignsIn(t *testing.T) {
	world := newTestWorld(t)
	world.writeLogins()
	hash := sha256.Sum256([]byte("synthetic client data"))
	request := passkeyRequest(RequestLogins, "bank.example", hash[:])
	page := world.open(request)
	now := page.until("passkey", func(now *Snapshot) bool { return 0 < now.Rows.Len() })
	if rows := testRowsOf(now); !slices.Equal(rows, []string{"passkey Bank"}) {
		t.Fatalf("rows %q", rows)
	}
	page.Choose(now.Rows.Get(0).Id)
	outcome := page.state(StateDone).Outcome
	parsed, err := x509.ParsePKIXPublicKey(world.passkey.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(append(slices.Clone(outcome.AuthenticatorData), hash[:]...))
	if outcome.KindId != OutcomePasskey || !bytes.Equal(outcome.PasskeyId, world.passkey.Id[:]) || string(outcome.UserHandle) != "a handle" ||
		!ecdsa.VerifyASN1(parsed.(*ecdsa.PublicKey), digest[:], outcome.Signature) {
		t.Fatal("the site can't take this assertion")
	}
	for name, change := range map[string]func(request *Request){
		"another passkey": func(request *Request) { request.AllowPasskey([]byte("another id here!")) },
		"another site":    func(request *Request) { request.rpId = "shop.example" },
	} {
		request := passkeyRequest(RequestLogins, "bank.example", hash[:])
		change(request)
		if now := world.open(request).state(StateList); slices.Contains(testRowsOf(now), "passkey Bank") {
			t.Errorf("%s is offered this one", name)
		}
	}
}

// An approval key of ur.io's is neither made nor used: the page says so before any unlock. The passwords for ur.io stay.
func TestAnApprovalKeyIsNeverBurners(t *testing.T) {
	world := newTestWorld(t)
	hash := sha256.Sum256([]byte("synthetic client data"))
	login := func(id byte, hasPassword bool) *fill.Login {
		return &fill.Login{
			Id: fill.Id{id}, Title: "ur.io", Username: "pat", Origins: []string{"https://ur.io"}, HasPassword: hasPassword, Updated: 1,
			Passkey: &fill.LoginPasskey{RpId: "ur.io", Id: world.passkey.Id, UserHandle: []byte("a handle"), UserName: "pat"},
			Secrets: &fill.Secrets{Password: "synthetic", PasskeyKey: world.passkey.PrivateKey},
		}
	}
	world.write(&fill.Copy{Made: 1, Logins: []*fill.Login{login(1, true), login(2, false)}})

	register := passkeyRequest(RequestPasskey, "ur.io", hash[:])
	register.SetPasskeyUser([]byte("h"), "pat")
	register.AddAlgorithm(fill.PasskeyAlgorithmEs256)
	chosen := NewRequest(RequestLogin)
	chosen.SetLogin(fill.Id{1}.String(), FillPasskey)
	chosen.SetPasskey("ur.io", hash[:])
	alone := NewRequest(RequestLogins)
	alone.SetPasskey("sidecar.ur.io", hash[:])
	for name, request := range map[string]*Request{"a new one": register, "the one above the keyboard": chosen, "a sign-in": alone} {
		page := world.open(request)
		if now := page.state(StateApprovalKey); now.Site == "" || now.Unlocking {
			t.Errorf("%s: %+v", name, now)
		}
		page.Cancel()
		if outcome := page.state(StateDone).Outcome; outcome.KindId != OutcomeCanceled || outcome.ReasonId != CancelUnsupported {
			t.Errorf("%s ends with %+v", name, outcome)
		}
	}
	if asked := world.key.askedCount(); asked != 0 {
		t.Errorf("the person was asked to unlock %d times", asked)
	}
	now := world.open(passkeyRequest(RequestLogins, "ur.io", hash[:])).until("list", func(now *Snapshot) bool { return 0 < now.Rows.Len() })
	if now.Rows.Len() != 1 || now.Rows.Get(0).KindId != RowPassword {
		t.Errorf("ur.io's logins: %q", testRowsOf(now))
	}
}

func TestANewPasskeyIsKeptBeforeTheSiteHasIt(t *testing.T) {
	world := newTestWorld(t)
	world.writeLogins()
	hash := sha256.Sum256([]byte("synthetic client data"))
	register := func(rpId string, user string, handle string) *Request {
		request := passkeyRequest(RequestPasskey, rpId, hash[:])
		request.SetPasskeyUser([]byte(handle), user)
		request.AddAlgorithm(-257)
		request.AddAlgorithm(fill.PasskeyAlgorithmEs256)
		return request
	}
	other := passkeyRequest(RequestPasskey, "shop.example", hash[:])
	other.SetPasskeyUser([]byte("h"), "work")
	other.AddAlgorithm(-257)
	world.open(other).state(StateUnsupported)

	excluded := register("bank.example", "pat", "a handle")
	excluded.ExcludePasskey(world.passkey.Id[:])
	if outcome := world.open(excluded).state(StateDone).Outcome; outcome.ReasonId != CancelExcluded {
		t.Fatalf("a passkey that stands: %q", outcome.ReasonId)
	}

	// into the login of the same name, whatever its place in the list
	page := world.open(register("shop.example", "work", "h"))
	now := page.until("page", func(now *Snapshot) bool { return now.CanConfirm })
	if rows := testRowsOf(now); !slices.Equal(rows, []string{"login Shop, work", "login Shop", "new_login shop.example"}) || !now.Rows.Get(0).Selected || now.Replaces {
		t.Fatalf("rows %q", rows)
	}
	page.Confirm()
	outcome := page.state(StateDone).Outcome
	if outcome.KindId != OutcomeRegistered || len(outcome.PasskeyId) != 16 || !bytes.HasSuffix(outcome.AttestationObject, outcome.AuthenticatorData) {
		t.Fatalf("the registration %q", outcome.KindId)
	}
	ids := world.store.SavedIds()
	if len(ids) != 1 {
		t.Fatalf("%d passkeys wait for the app", len(ids))
	}
	saved, err := world.store.ReadSaved(ids[0], world.app)
	if err != nil || saved.LoginId != (fill.Id{2}) || !bytes.Equal(saved.Passkey.Id[:], outcome.PasskeyId) || saved.Passkey.Replace {
		t.Fatalf("what waits for the app: %v", err)
	}
	signs := passkeyRequest(RequestLogins, "shop.example", hash[:])
	signs.AllowPasskey(outcome.PasskeyId)
	world.open(signs).until("the new passkey", func(now *Snapshot) bool { return slices.Contains(testRowsOf(now), "passkey Shop, work") })

	// a name that no login has starts with a login of its own, and the same account's passkey is replaced
	if now := world.open(register("shop.example", "somebody", "h2")).until("page", func(now *Snapshot) bool { return now.CanConfirm }); !now.Rows.Get(now.Rows.Len() - 1).Selected {
		t.Fatal("another account's login is chosen")
	}
	replaced := world.open(register("bank.example", "pat", "a handle"))
	if now := replaced.until("page", func(now *Snapshot) bool { return now.CanConfirm }); !now.Replaces || now.Rows.Len() != 1 {
		t.Fatal("a second passkey for one account")
	}
	replaced.Confirm()
	replaced.state(StateDone)
}

// A password that was typed into a form is kept after the person said so, with no unlock, and twice is once.
func TestATypedPasswordIsSaved(t *testing.T) {
	world := newTestWorld(t)
	world.writeLogins()
	for range 2 {
		request := siteRequest(RequestSave, "https://new.example/join")
		request.SetSaved("pat", "synthetic typed", "New")
		request.SetSaveId(bytes.Repeat([]byte{8}, 16))
		page := world.open(request)
		page.until("page", func(now *Snapshot) bool { return now.StateId == StateSave && now.CanConfirm })
		if len(world.store.SavedIds()) != 0 && world.key.askedCount() != 0 {
			t.Fatal("saved before the person said so")
		}
		page.Confirm()
		if outcome := page.state(StateDone).Outcome; outcome.KindId != OutcomeSaved {
			t.Fatalf("ends with %q", outcome.KindId)
		}
	}
	if ids := world.store.SavedIds(); len(ids) != 1 || world.key.askedCount() != 0 {
		t.Fatalf("%d logins for one form, %d unlocks", len(ids), world.key.askedCount())
	}
	if password := MakePassword("maxlength: 12; required: lower; required: digit"); len(password) != 12 || strings.ToLower(password) != password {
		t.Fatalf("a password by the site's rules has %d characters", len(password))
	}
}

func TestAnUnlockEnds(t *testing.T) {
	world := newTestWorld(t)
	world.writeLogins()
	world.settings.unlockKeep = 50 * time.Millisecond
	page := world.open(siteRequest(RequestLogins, "https://shop.example"))
	page.until("list", func(now *Snapshot) bool { return now.StateId == StateList })
	now := page.until("lock", func(now *Snapshot) bool { return now.StateId == StateLocked && !now.Unlocking })
	if now.Rows.Len() != 0 {
		t.Fatal("a locked page shows names")
	}
	page.Choose(RowPassword + " " + fill.Id{1}.String())
	page.Close()
	if now := page.GetSnapshot(); now.Outcome != nil {
		t.Fatal("filled after the lock")
	}
}

// What the Go part of the extension takes of its memory, with the most logins that a copy holds: in a process of its own, as
// the extension is, from its start to the list (build/APPLE_FILL_MEMORY.md).
func TestTheMemoryOfTheLargestCopy(t *testing.T) {
	const dirName, keyName = "FILLKIT_TEST_COPY", "FILLKIT_TEST_KEY"
	if dir := os.Getenv(dirName); dir != "" {
		scalar, err := hex.DecodeString(os.Getenv(keyName))
		if err != nil {
			t.Fatal(err)
		}
		world := &testWorld{t: t, dir: dir, stampKey: bytes.Repeat([]byte{4}, fill.StampKeyByteCount), key: &testDeviceKey{}, settings: defaultControllerSettings()}
		if world.key.private, err = ecdh.P256().NewPrivateKey(scalar); err != nil {
			t.Fatal(err)
		}
		peak := uint64(0)
		stop, stopped := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(stopped)
			for {
				now := runtime.MemStats{}
				runtime.ReadMemStats(&now)
				peak = max(peak, now.Sys-now.HeapReleased)
				select {
				case <-stop:
					return
				case <-time.After(5 * time.Millisecond):
				}
			}
		}()
		began := time.Now()
		page := world.open(siteRequest(RequestLogins, "https://shop7.example"))
		now := page.until("list", func(now *Snapshot) bool { return 0 < now.Rows.Len() })
		took := time.Since(began)
		page.Choose(now.Rows.Get(0).Id)
		page.state(StateDone)
		close(stop)
		<-stopped
		fmt.Printf("the list in %d ms, with at most %d KiB\n", took.Milliseconds(), peak/1024)
		if memoryLimitByteCount < peak {
			t.Errorf("%d KiB is past the limit", peak/1024)
		}
		return
	}
	// what makes the copy is the app, which has the memory
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(math.MaxInt64))
	for _, count := range []int{100, fill.DefaultCopySettings().MaxLoginCount} {
		world := newTestWorld(t)
		contents := &fill.Copy{Made: 1, Zone: "acme.root.example"}
		for index := range count {
			number := strconv.Itoa(index)
			contents.Logins = append(contents.Logins, &fill.Login{
				Id: fill.NewId(), Title: "A synthetic shop " + number, Username: "shop" + number + "@reed-7012.acme.root.example", Origins: []string{"https://shop" + number + ".example"},
				HasPassword: true, HasTotp: true, Updated: int64(index),
				Secrets: &fill.Secrets{Password: strings.Repeat("p", 24), Totp: &fill.Totp{Secret: make([]byte, 20), Algorithm: 1, Digits: 6, Period: 30}},
			})
		}
		world.write(contents)
		executable, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		command := exec.Command(executable, "-test.run", "^"+t.Name()+"$")
		command.Env = append(os.Environ(), dirName+"="+world.dir, keyName+"="+hex.EncodeToString(world.key.private.Bytes()))
		output, err := command.CombinedOutput()
		t.Logf("%d logins: %s", count, output)
		if err != nil {
			t.Fatal(err)
		}
	}
}
