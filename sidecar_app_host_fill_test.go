//go:build !ios_extension && !js && !ios && !android

package sdk

// The sealed copy that the AutoFill extension fills from, around a scripted Sidecar and a scripted system: when it is
// written, that everything goes as the person leaves, and that nothing they saved is lost on the way.

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/fill"
)

// The system and its keychain, under the platform's stateLock.
type testFillHost struct {
	platform   *testAppPlatform
	folder     string
	statusId   string
	unlock     *ecdh.PrivateKey
	secrets    map[string]string
	broken     bool
	identities []string
	turnedOn   int
}

func (self *testFillHost) Folder() string { return self.folder }
func (self *testFillHost) SystemStatus() (statusId string) {
	self.platform.set(func() { statusId = self.statusId })
	return
}
func (self *testFillHost) UnlockKey(create bool) (key []byte) {
	self.platform.set(func() {
		if self.unlock == nil && create {
			self.unlock, _ = ecdh.P256().GenerateKey(rand.Reader)
		}
		if self.unlock != nil {
			key = self.unlock.PublicKey().Bytes()
		}
	})
	return
}
func (self *testFillHost) RemoveUnlockKey() bool {
	self.platform.set(func() { self.unlock = nil })
	return true
}
func (self *testFillHost) PutSecret(name string, valueBase64 string) int32 {
	self.platform.set(func() { self.secrets[name] = valueBase64 })
	return SidecarKeyStoreOk
}
func (self *testFillHost) GetSecret(name string) (secret *SidecarSecret) {
	self.platform.set(func() {
		value, ok := self.secrets[name]
		switch {
		case self.broken:
			secret = &SidecarSecret{Status: SidecarSecretLocked}
		case ok:
			secret = &SidecarSecret{Status: SidecarSecretPresent, ValueBase64: value}
		default:
			secret = &SidecarSecret{Status: SidecarSecretAbsent}
		}
	})
	return
}
func (self *testFillHost) DeleteSecret(name string) int32 {
	self.platform.set(func() { delete(self.secrets, name) })
	return SidecarKeyStoreOk
}
func (self *testFillHost) SetIdentities(identities *SidecarFillIdentityList) bool {
	self.platform.set(func() {
		self.identities = []string{}
		for _, identity := range identities.getAll() {
			self.identities = append(self.identities, identity.KindId+" "+identity.Origin+identity.RpId+" "+identity.Label)
		}
	})
	return true
}
func (self *testFillHost) TurnOn() {
	self.platform.set(func() { self.turnedOn, self.statusId = self.turnedOn+1, SidecarFillSystemOn })
}

// The vault of one person, under the platform's stateLock.
type testFillVault struct {
	platform *testAppPlatform
	logins   []*fill.Login
	spares   []string
	saved    []string
	refusal  error
	noSpares error
	copies   int
	changed  func()
}

func (self *testFillVault) fillCopy(ctx context.Context, args *sidecar.MailFillCopyArgs) (made *sidecar.MailFillCopy, err error) {
	self.platform.set(func() {
		if self.refusal != nil {
			err = self.refusal
			return
		}
		mark := []byte(strconv.Itoa(len(self.logins)) + " " + strconv.Itoa(len(self.spares)))
		made = &sidecar.MailFillCopy{Mark: mark, LoginCount: len(self.logins), SpareCount: len(self.spares), Unchanged: slices.Equal(mark, args.Known)}
		if made.Unchanged {
			return
		}
		self.copies += 1
		made.Identities = fill.Identities(self.logins, "acme.root.example")
		made.Sealed, err = fill.SealCopy(&fill.Copy{Made: 1, Zone: "acme.root.example", Spares: slices.Clone(self.spares), Logins: self.logins}, args.Keys, fill.DefaultCopySettings())
	})
	return
}

func (self *testFillVault) saveFilled(ctx context.Context, saved *fill.Saved) (err error) {
	self.platform.set(func() {
		if err = self.refusal; err == nil && !slices.Contains(self.saved, saved.Username) {
			self.saved = append(self.saved, saved.Username)
			self.logins = append(self.logins, &fill.Login{
				Id: saved.Id, Username: saved.Username, Origins: []string{saved.Origin}, HasPassword: true, Secrets: &fill.Secrets{Password: saved.Password},
			})
		}
	})
	return
}

func (self *testFillVault) keepSpares(ctx context.Context, held int, count int) (made int, err error) {
	self.platform.set(func() {
		if err = self.noSpares; err == nil {
			made = count - held
			for range made {
				self.spares = append(self.spares, "otter-"+strconv.Itoa(4800+len(self.spares)))
			}
		}
	})
	return
}

func (self *testFillVault) follow(ctx context.Context, changed func()) {
	self.platform.set(func() { self.changed = changed })
	context.AfterFunc(ctx, func() { self.platform.set(func() { self.changed = nil }) })
}

type testFill struct {
	*testAppHost
	system *testFillHost
	vault  *testFillVault
	store  *fill.Store
}

// Runs test over a host whose app has an AutoFill extension that is turned on.
func testSidecarFill(t *testing.T, test func(t *testing.T, host *testFill)) {
	t.Helper()
	testSidecarAppHost(t, func(t *testing.T, appHost *testAppHost) {
		folder := filepath.Join(t.TempDir(), "fill")
		host := &testFill{
			testAppHost: appHost,
			system:      &testFillHost{platform: appHost.platform, folder: folder, statusId: SidecarFillSystemOn, secrets: map[string]string{}},
			vault: &testFillVault{platform: appHost.platform, logins: []*fill.Login{
				{Id: fill.Id{1}, Username: "somebody", Origins: []string{"https://shop.example"}, HasPassword: true, Secrets: &fill.Secrets{Password: "synthetic"}},
			}},
			store: fill.NewStore(folder, nil),
		}
		host.setFill(func() *sidecarAppFill {
			return newSidecarAppFill(host.ctx, host.system, defaultSidecarAppFillSettings(), func(owner *Sidecar) sidecarAppFillLogins { return host.vault })
		})
		test(t, host)
	})
}

// Lets the looks run that were asked for.
func (self *testFill) settle() {
	testAppAfter(3 * time.Second)
}

func (self *testFill) secret(name string) []byte {
	value, err := base64.StdEncoding.DecodeString(self.system.secrets[name])
	if err != nil {
		self.t.Fatal(err)
	}
	return value
}

// The copy as the extension opens it, after an unlock.
func (self *testFill) open() (opened *fill.OpenedCopy, done func()) {
	self.t.Helper()
	self.store.StampKey = self.secret(SidecarFillSecretShared)
	opened, done, err := self.store.Open(self.system.unlock)
	if err != nil {
		self.t.Fatal(err)
	}
	return opened, done
}

// Saves a new login as the extension does.
func (self *testFill) saves(username string) {
	self.t.Helper()
	self.store.StampKey = self.secret(SidecarFillSecretShared)
	if err := self.store.Save(&fill.Saved{Id: fill.NewId(), Made: 5, Origin: "https://new.example", Username: username, Password: "synthetic " + username}); err != nil {
		self.t.Fatal(err)
	}
}

func (self *testFill) requireErased() {
	self.t.Helper()
	self.platform.settledSet(func() {
		if self.store.HasCopy() || self.system.unlock != nil || len(self.system.identities) != 0 {
			self.t.Errorf("left: a copy %v, a key %v, %q", self.store.HasCopy(), self.system.unlock != nil, self.system.identities)
		}
	})
}

// The copy comes with the open Sidecar, and again only as something changed. New addresses are made for it while the person
// has the app in front.
func TestSidecarFillCopyFollowsTheVault(t *testing.T) {
	testSidecarFill(t, func(t *testing.T, host *testFill) {
		host.settle()
		if host.store.HasCopy() || host.system.unlock != nil {
			t.Fatal("a copy of nobody's logins")
		}
		host.front("online", "")
		host.settle()
		opened, done := host.open()
		connect.AssertEqual(t, len(opened.Logins), 1)
		connect.AssertEqual(t, len(opened.Spares), 3)
		done()
		connect.AssertEqual(t, host.system.identities, []string{"password https://shop.example "})
		copies := host.vault.copies
		testAppAfter(time.Hour)
		connect.AssertEqual(t, host.vault.copies, copies)

		// what the extension saved comes into the vault, and leaves the folder once the copy has it
		host.saves("new")
		host.FillChanged()
		host.settle()
		connect.AssertEqual(t, host.vault.saved, []string{"new"})
		connect.AssertEqual(t, len(host.store.SavedIds()), 0)
		opened, done = host.open()
		connect.AssertEqual(t, len(opened.Logins), 2)
		done()

		// a change on an open page
		host.platform.settledSet(func() {
			host.vault.logins = append(host.vault.logins, &fill.Login{Id: fill.Id{3}, Origins: []string{"https://bank.example"}, HasPassword: true, Secrets: &fill.Secrets{Password: "p"}})
		})
		host.vault.changed()
		host.settle()
		opened, done = host.open()
		connect.AssertEqual(t, len(opened.Logins), 3)
		done()

		// nobody stands in the folder by name, and no secret can be read there
		filepath.WalkDir(host.system.folder, func(path string, entry os.DirEntry, err error) error {
			if content, readErr := os.ReadFile(path); readErr == nil {
				for _, name := range []string{"somebody", "synthetic", "shop.example", testAppMemberId, testAppInstance} {
					if slices.Contains([]string{entry.Name(), string(content)}, name) {
						t.Errorf("%s says %q", entry.Name(), name)
					}
				}
			}
			return err
		})

		// a refusal of the vault leaves what fills now
		host.vault.refusal = sidecar.ErrEvsHolderOffline
		host.saves("later")
		host.FillChanged()
		host.settle()
		if !host.store.HasCopy() || len(host.store.SavedIds()) != 1 {
			t.Fatal("a receiver that is away takes the logins along")
		}
		connect.AssertEqual(t, host.fill.getState().problemId, SidecarFillProblemReceiverAway)
		connect.AssertEqual(t, host.fill.getState().waitingCount, 1)
		// a keychain that can't answer makes no second key, which would lose what waits
		host.vault.refusal = nil
		app := host.system.secrets[SidecarFillSecretApp]
		host.platform.settledSet(func() { host.system.broken = true })
		host.FillChanged()
		host.settle()
		connect.AssertEqual(t, len(host.store.SavedIds()), 1)
		connect.AssertEqual(t, host.system.secrets[SidecarFillSecretApp], app)
		host.platform.settledSet(func() { host.system.broken = false })
		testAppAfter(11 * time.Minute)
		connect.AssertEqual(t, host.vault.saved, []string{"new", "later"})

		// a system that doesn't answer hasn't turned filling off
		host.platform.settledSet(func() { host.system.statusId = "" })
		host.FillChanged()
		host.settle()
		if !host.store.HasCopy() || host.system.unlock == nil || host.fill.getState().systemId != SidecarFillSystemOn {
			t.Fatal("no answer of the system took the logins along")
		}
	})
}

// Turned off in the system's settings, nothing is left but what waits for the vault, and that goes into it.
func TestSidecarFillTurnedOff(t *testing.T) {
	testSidecarFill(t, func(t *testing.T, host *testFill) {
		host.front("online", "")
		host.settle()
		host.saves("new")
		host.platform.settledSet(func() { host.system.statusId = SidecarFillSystemOff })
		host.FillChanged()
		host.settle()
		host.requireErased()
		connect.AssertEqual(t, host.vault.saved, []string{"new"})
		connect.AssertEqual(t, len(host.store.SavedIds()), 0)

		page := host.OpenFillSettingsViewController()
		page.Start()
		host.settle()
		if now := page.GetSnapshot(); now.StateId != SidecarFillOff || !now.CanTurnOn {
			t.Fatalf("the page says %q", now.StateId)
		}
		page.TurnOn()
		host.settle()
		now := page.GetSnapshot()
		if now.StateId != SidecarFillOn || now.LoginCount != 2 || now.CanTurnOn || now.CheckedAtMillis == 0 || now.ProblemId != "" {
			t.Fatalf("the page says %+v", *now)
		}
		connect.AssertEqual(t, host.system.turnedOn, 1)
		page.Close()
		for statusId, stateId := range map[string]string{SidecarFillSystemNoPasscode: SidecarFillNoPasscode, SidecarFillSystemUnavailable: SidecarFillUnavailable} {
			host.platform.settledSet(func() { host.system.statusId = statusId })
			host.FillChanged()
			host.settle()
			page := host.OpenFillSettingsViewController()
			page.Start()
			host.settle()
			connect.AssertEqual(t, page.GetSnapshot().StateId, stateId)
			page.Close()
		}
	})
}

// A sign-out writes what waits first. Then the copy, its key and the suggestions are gone, and so are the app's keys.
func TestSidecarFillEndsWithTheSignIn(t *testing.T) {
	testSidecarFill(t, func(t *testing.T, host *testFill) {
		role := host.front("online", "")
		host.settle()
		host.saves("new")
		results := host.signsOut(false, false)
		host.settle()
		connect.AssertEqual(t, host.vault.saved, []string{"new"})
		role.answersSignOut(t, &SidecarResult{Ok: true})
		connect.AssertEqual(t, (<-results).Ok, true)
		host.settle()
		host.requireErased()
		connect.AssertEqual(t, len(host.system.secrets), 0)
	})
}

// What can't be written as the person leaves waits for them, sealed to the app's key alone, and nobody else gets it.
func TestSidecarFillKeepsWhatWaitsForItsPerson(t *testing.T) {
	testSidecarFill(t, func(t *testing.T, host *testFill) {
		role := host.front("online", "")
		host.settle()
		host.saves("new")
		host.vault.refusal = sidecar.ErrEvsHolderOffline
		host.SetDevice(nil)
		role.finishClose()
		host.settle()
		host.requireErased()
		if len(host.store.SavedIds()) != 0 || !host.store.HasSaved() || host.system.secrets[SidecarFillSecretApp] == "" {
			t.Fatal("what waits is lost, or in the open")
		}
		// somebody else signs in
		host.vault.refusal = nil
		host.SetDevice(newTestAppOtherMembersDevice())
		other := host.opened("online", "")
		host.settle()
		connect.AssertEqual(t, len(host.vault.saved), 0)
		_, done := host.open()
		done()
		host.SetDevice(nil)
		other.finishClose()
		host.settle()
		host.requireErased()
		host.SetDevice(host.device)
		host.opened("online", "")
		host.settle()
		connect.AssertEqual(t, host.vault.saved, []string{"new"})
		connect.AssertEqual(t, host.store.HasSaved(), false)
	})
}

// A sign-out that can't read what waits keeps the keys that open it, and says that it failed.
func TestSidecarFillKeepsItsKeysWhereWhatWaitsCantBeRead(t *testing.T) {
	testSidecarFill(t, func(t *testing.T, host *testFill) {
		role := host.front("online", "")
		host.settle()
		saved := filepath.Join(host.store.Dir, "saved")
		if err := os.RemoveAll(saved); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(saved, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		host.SetDevice(nil)
		role.finishClose()
		host.settle()
		if !host.store.HasSaved() || host.system.secrets[SidecarFillSecretApp] == "" || host.fillNow().getState().problemId != SidecarFillProblemFailed {
			t.Fatal("what can't be read counts as nothing")
		}
	})
}

// A device that was removed has nothing of the vault any more, also while the app is open.
func TestSidecarFillEndsWithTheDevice(t *testing.T) {
	testSidecarFill(t, func(t *testing.T, host *testFill) {
		role := host.front("online", "")
		host.settle()
		connect.AssertEqual(t, host.store.HasCopy(), true)
		// a Sidecar that is locked, or starts anew, says nothing of who may fill
		role.says("locked", "")
		host.settle()
		connect.AssertEqual(t, host.store.HasCopy(), true)
		role.says("revoked", "")
		host.settle()
		host.requireErased()
	})
}

// The app was ended between a sign-out and the erasing: its next start says that nobody is signed in.
func TestSidecarFillEndsAtTheNextStart(t *testing.T) {
	testSidecarFill(t, func(t *testing.T, host *testFill) {
		role := host.front("online", "")
		host.settle()
		host.SetDevice(nil)
		role.finishClose()
		host.settle()
		// as the last run left it
		if err := host.store.SetOwner(testAppInstance); err != nil {
			t.Fatal(err)
		}
		host.store.StampKey = make([]byte, fill.StampKeyByteCount)
		key := host.system.UnlockKey(true)
		sealed, err := fill.SealCopy(&fill.Copy{}, &fill.Keys{Fill: key, App: key}, fill.DefaultCopySettings())
		if err == nil {
			err = host.store.WriteCopy(sealed)
		}
		if err != nil {
			t.Fatal(err)
		}
		next := newSidecarAppHost(DefaultSidecarAppHostSettings(), newTestAppPlatform(t))
		defer next.Close()
		next.setFill(func() *sidecarAppFill {
			return newSidecarAppFill(next.ctx, host.system, defaultSidecarAppFillSettings(), func(owner *Sidecar) sidecarAppFillLogins { return host.vault })
		})
		host.settle()
		connect.AssertEqual(t, host.store.HasCopy(), true)
		next.NobodySignedIn()
		host.settle()
		host.requireErased()
	})
}

// The network is gone, and with it what waited for its vault.
func TestSidecarFillEndsWithTheNetwork(t *testing.T) {
	testSidecarFill(t, func(t *testing.T, host *testFill) {
		role := host.front("online", "")
		host.settle()
		host.saves("new")
		host.vault.refusal = sidecar.ErrEvsHolderOffline
		host.EraseDeletedNetwork(testAppNetworkId, nil)
		host.SetDevice(nil)
		role.finishClose()
		host.settle()
		host.requireErased()
		connect.AssertEqual(t, host.store.HasSaved(), false)
	})
}
