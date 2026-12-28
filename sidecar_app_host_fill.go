//go:build !ios_extension && !js

// The logins that Apple's AutoFill extension fills in other apps (DESIGN-UI.md B8; Q-UI-10, Q-UI-127). The extension is a
// process of its own, where no Sidecar can run, so the app keeps a sealed copy for it in the folder that both share
// (sidecar/fill has the format, fillkit is what the extension runs).
//
//	on        while the system asks Burner to fill, which the person decides in the system's settings, and somebody is
//	          signed in whose Sidecar is open here. The copy is sealed to a key of the device's chip that takes the person's
//	          unlock for each use, so writing one asks nobody and reading one always does
//	fresh     each time the app opens, comes to the front, or changes a login, and every few minutes while it runs. What the
//	          core answers for an unchanged vault is short, and nothing is written then
//	saved     what the extension saved goes into the vault first. An item leaves the folder once the copy has it too, so it
//	          can be filled at every moment. One that can't be written waits, and nothing drops it
//	ahead     a few new addresses are made before they are wanted, since the extension can make none
//	erased    the key first, which ends every copy of the copy, then the copy and what the system may suggest: once the
//	          person signs out or is signed out, the device is removed, another person signs in, or filling is turned off.
//	          What they saved and no vault has stays, sealed to the app's own key, and goes into their vault when they are
//	          back (fill.Store.SetOwner). It goes for good with the network, or with what they left here
//
// Nothing here logs a site, an account or a secret (I-7, I-13).

package sdk

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/fill"
)

// Whether the system asks Burner to fill (SidecarFillHost.SystemStatus).
const (
	SidecarFillSystemOn  = "on"
	SidecarFillSystemOff = "off"
	// The device has no passcode, so nothing could ask the person before a fill.
	SidecarFillSystemNoPasscode = "no_passcode"
	// This device or this build has no AutoFill extension.
	SidecarFillSystemUnavailable = "unavailable"
)

// The names that a SidecarFillHost keeps secrets under.
const (
	// The app and its extension read it, and nobody else.
	SidecarFillSecretShared = "fill_shared"
	// The app alone reads it.
	SidecarFillSecretApp = "fill_app"
)

// The kinds of a SidecarFillIdentity.
const (
	SidecarFillIdentityPassword = fill.IdentityPassword
	SidecarFillIdentityPasskey  = fill.IdentityPasskey
	SidecarFillIdentityCode     = fill.IdentityCode
)

// One login as the system may suggest it before the person unlocked anything. It names no account. Immutable.
type SidecarFillIdentity struct {
	// a SidecarFillIdentity* value
	KindId string
	// what the extension gets back for it
	LoginId string
	// the site, https://<host>, for a password and a code
	Origin string
	// for a passkey, whose request the system matches by them
	RpId       string
	PasskeyId  []byte
	UserHandle []byte
	// tells it from the site's others, "" for the only one: the app then says that it is a Burner login
	Label string
}

type SidecarFillIdentityList struct {
	exportedList[*SidecarFillIdentity]
}

func NewSidecarFillIdentityList() *SidecarFillIdentityList {
	return &SidecarFillIdentityList{exportedList: *newExportedList[*SidecarFillIdentity]()}
}

// What only the app can do for its AutoFill extension. Called on Go threads, one call at a time, and each may wait for the
// system.
type SidecarFillHost interface {
	// The folder that the app shares with the extension, absolute, "" for none. Nothing in it is backed up.
	Folder() string
	// A SidecarFillSystem* value, "" where the system doesn't answer.
	SystemStatus() string
	// The public half of the key that the copy is sealed to, SEC 1's uncompressed P-256 point: a key of the device's chip
	// that the extension can use too, and whose every use asks the person. With create it is made where there is none.
	// Empty for none.
	UnlockKey(create bool) []byte
	// Deletes that key, so that no copy opens any more. True once there is none.
	RemoveUnlockKey() bool
	// A secret under a SidecarFillSecret* name, which stays on this device and asks nobody. As SidecarKeyStore's.
	PutSecret(name string, valueBase64 string) int32
	GetSecret(name string) *SidecarSecret
	DeleteSecret(name string) int32
	// Gives the system all that it may suggest, in place of what it had. An empty list takes everything back.
	SetIdentities(identities *SidecarFillIdentityList) bool
	// Shows the system's own question or page where the person turns Burner on for filling.
	TurnOn()
}

// How the copy is kept.
type sidecarAppFillSettings struct {
	// How long after a look the next one comes by itself, while a Sidecar is open: 10 minutes.
	againAfter time.Duration
	// The least time between two looks, so that changes that come together are one: 1 second.
	settle time.Duration
	// How many new addresses wait for a site, 3, and how long after a refusal they are asked for again: 1 hour.
	spareCount      int
	spareAgainAfter time.Duration
	// How long a sign-out waits for what was saved to go into the vault: 10 seconds. What is left waits for the person.
	signOutWait time.Duration
}

func defaultSidecarAppFillSettings() *sidecarAppFillSettings {
	return &sidecarAppFillSettings{
		againAfter: 10 * time.Minute, settle: time.Second, spareCount: 3, spareAgainAfter: time.Hour, signOutWait: 10 * time.Second,
	}
}

// The logins of the member whose Sidecar is open. Safe for concurrent use.
type sidecarAppFillLogins interface {
	fillCopy(ctx context.Context, args *sidecar.MailFillCopyArgs) (*sidecar.MailFillCopy, error)
	saveFilled(ctx context.Context, saved *fill.Saved) error
	// makes addresses ahead until count wait, of which held do, and answers how many it made
	keepSpares(ctx context.Context, held int, count int) (int, error)
	// calls changed after the member's logins may have changed, until ctx ends
	follow(ctx context.Context, changed func())
}

// What the app reported, as the copy follows it.
type sidecarAppFillPlace struct {
	// whose it is, as the state directories name them, "" while nobody is known
	owner string
	// they are signed in no more, or this device isn't theirs any more
	gone bool
	// their Sidecar, nil while it isn't open
	sidecar *Sidecar
	front   bool
}

// What the settings page shows of it.
type sidecarAppFillState struct {
	// "" before the first look
	systemId string
	// the copy is there
	ready bool
	// what it holds, and when it was last found right; zero where this run of the app doesn't know
	loginCount int
	checkedAt  time.Time
	more       bool
	// how many things that the extension saved are in no vault
	waitingCount int
	// why the last look brought no copy, a SidecarFillProblem* value
	problemId string
}

type sidecarAppFill struct {
	ctx      context.Context
	host     SidecarFillHost
	settings *sidecarAppFillSettings
	loginsOf func(owner *Sidecar) sidecarAppFillLogins

	listeners *connect.CallbackList[func()]
	wake      chan struct{}

	stateLock sync.Mutex
	place     sidecarAppFillPlace
	state     sidecarAppFillState
	// owners whose network is deleted, or whose things the person erased
	erased []string

	// held for one look, which the fields below belong to
	lookLock sync.Mutex
	// the mark of the copy that is there, nil for one of an earlier run
	mark []byte
	// the key and the suggestions are gone, as far as this run knows
	forgotten bool
	// no address is asked for before
	sparesAt time.Time
	// ends the follow of followed's logins
	followed   *Sidecar
	stopFollow context.CancelFunc
}

func newSidecarAppFill(ctx context.Context, host SidecarFillHost, settings *sidecarAppFillSettings, loginsOf func(owner *Sidecar) sidecarAppFillLogins) *sidecarAppFill {
	self := &sidecarAppFill{
		ctx: ctx, host: host, settings: settings, loginsOf: loginsOf, listeners: connect.NewCallbackList[func()](), wake: make(chan struct{}, 1),
	}
	go self.run()
	return self
}

// --- what the app reports ---

// What fills the person's logins in other apps, on Apple's systems. Set once, as the app starts.
func (self *SidecarAppHost) SetFillHost(fillHost SidecarFillHost) {
	self.setFill(func() *sidecarAppFill {
		return newSidecarAppFill(self.ctx, fillHost, defaultSidecarAppFillSettings(), sidecarAppFillLoginsOf)
	})
}

func (self *SidecarAppHost) setFill(create func() *sidecarAppFill) {
	self.update(func() {
		if self.fill == nil && !self.closed {
			self.fill = create()
			self.fill.setPlace(self.fillPlaceWithLock())
			self.fill.look()
		}
	})
}

// Something about filling may have changed: the extension saved a login, or the person comes back from the system's
// settings.
func (self *SidecarAppHost) FillChanged() {
	if fill := self.fillNow(); fill != nil {
		fill.look()
	}
}

// The app has nobody signed in, which it says as it starts: before it reads its sign-in, a host without one says nothing.
// What was left for filling by a sign-in that ended as the app did goes.
func (self *SidecarAppHost) NobodySignedIn() {
	self.update(func() { self.accountRead = true })
}

func (self *SidecarAppHost) fillNow() *sidecarAppFill {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.fill
}

// Tells the copy whose it is now. For each update of the host.
func (self *SidecarAppHost) followFillWithLock() {
	if self.account != nil {
		self.accountRead = true
	}
	if self.fill == nil {
		return
	}
	self.fill.setPlace(self.fillPlaceWithLock())
	for instance, deletion := range self.deletions {
		// also one that an earlier run of the app was at
		if (deletion.record.Confirmed || deletion.record.Erased) && !self.fillErased[instance] {
			if self.fillErased == nil {
				self.fillErased = map[string]bool{}
			}
			self.fillErased[instance] = true
			self.fill.eraseOwner(instance)
		}
	}
}

func (self *SidecarAppHost) fillPlaceWithLock() sidecarAppFillPlace {
	if self.account == nil {
		return sidecarAppFillPlace{gone: self.accountRead}
	}
	if self.account.namesNobody() || self.place.unclaimed || self.place.instance == "" {
		return sidecarAppFillPlace{}
	}
	place := sidecarAppFillPlace{owner: self.place.instance, front: self.inFront}
	session := self.session
	switch {
	case self.endedWithLock(), self.signedOutWithLock(), self.othersAccount.sameSignIn(self.account):
		place.gone = true
	case session == nil || !session.shown || session.core == nil:
	case session.core.stateId == SidecarAppHostRevoked && !session.core.waiting:
		place.gone = true
	case session.kindId == sidecarAppSessionApp && (session.core.stateId == SidecarAppHostOnline || session.core.stateId == SidecarAppHostOffline):
		place.sidecar = session.role.sidecar()
	}
	return place
}

// Writes what the extension saved into the vault, before the sign-out ends the Sidecar, and then calls then. What can't be
// written waits for the person's return.
func (self *SidecarAppHost) saveFilledBefore(then func()) {
	fill := self.fillNow()
	if fill == nil {
		then()
		return
	}
	go func() {
		trace(func() {
			ctx, cancel := context.WithTimeout(self.ctx, fill.settings.signOutWait)
			defer cancel()
			fill.save(ctx)
		})
		self.update(func() { self.step(then) })
	}()
}

// What was left in the state of instance is erased, and with it what waited for its person.
func (self *SidecarAppHost) eraseFillWithLock(instance string) {
	if self.fill != nil {
		self.fill.eraseOwner(instance)
	}
}

// --- the looks ---

// Takes place, and looks again where it is another.
func (self *sidecarAppFill) setPlace(place sidecarAppFillPlace) {
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		changed := self.place != place
		self.place = place
		return changed
	}()
	if changed {
		self.look()
	}
}

func (self *sidecarAppFill) eraseOwner(owner string) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.erased = append(self.erased, owner)
	}()
	self.look()
}

// Looks again soon.
func (self *sidecarAppFill) look() {
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

func (self *sidecarAppFill) placeNow() sidecarAppFillPlace {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.place
}

func (self *sidecarAppFill) getState() sidecarAppFillState {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.state
}

func (self *sidecarAppFill) setState(state sidecarAppFillState) {
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		changed := self.state != state
		self.state = state
		return changed
	}()
	if changed {
		for _, listener := range self.listeners.Get() {
			trace(listener)
		}
	}
}

func (self *sidecarAppFill) run() {
	defer trace(self.unfollow)
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.wake:
		case <-time.After(self.settings.againAfter):
		}
		trace(func() { self.lookNow(self.ctx) })
		select {
		case <-self.ctx.Done():
			return
		case <-time.After(self.settings.settle):
		}
	}
}

// Brings everything to where place says it should be. A step that fails leaves the next look to try again.
func (self *sidecarAppFill) lookNow(ctx context.Context) {
	self.lookLock.Lock()
	defer self.lookLock.Unlock()
	place := self.placeNow()
	self.follow(place)
	state := self.getState()
	state.problemId = ""
	defer func() { self.setState(state) }()

	folder := self.host.Folder()
	systemId := self.host.SystemStatus()
	// the system didn't answer: nothing is known to have changed, and nothing goes for it
	unknown := systemId == ""
	if !unknown {
		state.systemId = systemId
	}
	if folder == "" {
		state.systemId = SidecarFillSystemUnavailable
	}
	if state.systemId == SidecarFillSystemUnavailable {
		state = sidecarAppFillState{systemId: state.systemId}
		return
	}
	store := fill.NewStore(folder, nil)
	self.eraseOwners(store)
	if !unknown && state.systemId != SidecarFillSystemOn || place.gone || place.owner != "" && !self.isOwner(store, place.owner) {
		self.forget(store)
	}
	switch {
	case place.gone:
		// what they saved is put aside for them
		err := store.SetOwner("")
		if err == nil && !store.HasSaved() {
			self.host.DeleteSecret(SidecarFillSecretApp)
			self.host.DeleteSecret(SidecarFillSecretShared)
		}
		state = sidecarAppFillState{systemId: state.systemId}
		if err != nil {
			state.problemId = SidecarFillProblemFailed
		}
		return
	case place.owner == "":
		return
	}
	if err := store.SetOwner(place.owner); err != nil {
		state.problemId = SidecarFillProblemFailed
		return
	}
	state.ready, state.waitingCount = store.HasCopy(), len(store.SavedIds())
	if place.sidecar == nil || state.systemId != SidecarFillSystemOn && state.waitingCount == 0 {
		return
	}
	logins := self.loginsOf(place.sidecar)
	appKey, err := self.secrets(store)
	if err != nil {
		state.problemId = SidecarFillProblemFailed
		return
	}
	written, problem := self.saveInto(ctx, store, appKey, logins)
	if state.systemId == SidecarFillSystemOn {
		made, err := self.refresh(ctx, store, appKey, logins)
		if err != nil {
			// the copy that is there still fills, and what was written stays beside it
			state.problemId = sidecarFillProblemOf(err)
			return
		}
		state.ready, state.loginCount, state.more, state.checkedAt = true, made.LoginCount, made.More, time.Now()
		if place.front {
			self.makeSpares(ctx, logins, made.SpareCount)
		}
	}
	for _, id := range written {
		store.DropSaved(id)
	}
	state.waitingCount = len(store.SavedIds())
	if problem != nil {
		state.problemId = sidecarFillProblemOf(problem)
	}
}

// Whether owner's things are in the folder, or nobody's.
func (self *sidecarAppFill) isOwner(store *fill.Store, owner string) bool {
	mine, err := store.IsOwner(owner)
	return err == nil && mine
}

// Ends the copy for good: without the key it opens for nobody, wherever it is.
func (self *sidecarAppFill) forget(store *fill.Store) {
	if self.forgotten && !store.HasCopy() {
		return
	}
	removed := self.host.RemoveUnlockKey()
	erased := store.EraseCopy() == nil
	taken := self.host.SetIdentities(NewSidecarFillIdentityList())
	self.mark, self.forgotten = nil, removed && erased && taken
}

func (self *sidecarAppFill) eraseOwners(store *fill.Store) {
	erased := func() []string {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return slices.Clone(self.erased)
	}()
	for _, owner := range erased {
		if self.isOwner(store, owner) {
			self.forget(store)
		}
		if err := store.EraseOwner(owner); err != nil {
			continue
		}
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.erased = slices.DeleteFunc(self.erased, func(other string) bool { return other == owner })
		}()
	}
}

var errSidecarAppFillSecret = errors.New("no keys for filling on this device")

// Gives store the key that the app and its extension share, and answers the app's own. Each is made once, and never again
// because one could not be read: what waits is sealed to the app's.
func (self *sidecarAppFill) secrets(store *fill.Store) (*ecdh.PrivateKey, error) {
	secret := func(name string, create func() []byte) ([]byte, error) {
		kept := self.host.GetSecret(name)
		switch {
		case kept != nil && kept.Status == SidecarSecretPresent:
			value, err := base64.StdEncoding.DecodeString(kept.ValueBase64)
			if err != nil || len(value) != 32 {
				return nil, errSidecarAppFillSecret
			}
			return value, nil
		case kept == nil || kept.Status != SidecarSecretAbsent:
			return nil, errSidecarAppFillSecret
		}
		value := create()
		if self.host.PutSecret(name, base64.StdEncoding.EncodeToString(value)) != SidecarKeyStoreOk {
			return nil, errSidecarAppFillSecret
		}
		return value, nil
	}
	stampKey, err := secret(SidecarFillSecretShared, func() []byte {
		value := make([]byte, fill.StampKeyByteCount)
		rand.Read(value)
		return value
	})
	if err != nil {
		return nil, err
	}
	scalar, err := secret(SidecarFillSecretApp, func() []byte {
		key, err := ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			return nil
		}
		return key.Bytes()
	})
	if err != nil {
		return nil, err
	}
	store.StampKey = stampKey
	return ecdh.P256().NewPrivateKey(scalar)
}

// Writes what the extension saved into the vault, and answers what the vault has now. problem is why something is left.
func (self *sidecarAppFill) saveInto(ctx context.Context, store *fill.Store, appKey *ecdh.PrivateKey, logins sidecarAppFillLogins) (written []fill.Id, problem error) {
	items := []*fill.Saved{}
	for _, id := range store.SavedIds() {
		saved, err := store.ReadSaved(id, appKey)
		switch {
		case err == nil:
			items = append(items, saved)
		case errors.Is(err, fill.ErrSavedInvalid):
			// nothing of this app's: only somebody who has neither key can have put it there
			written = append(written, id)
		default:
			problem = err
		}
	}
	// a login before the passkey that was made for it
	slices.SortStableFunc(items, func(a *fill.Saved, b *fill.Saved) int { return int(max(-1, min(1, a.Made-b.Made))) })
	for _, saved := range items {
		if err := logins.saveFilled(ctx, saved); err != nil {
			problem = err
			continue
		}
		written = append(written, saved.Id)
	}
	return written, problem
}

// What a sign-out waits for: the items alone, and no new copy.
func (self *sidecarAppFill) save(ctx context.Context) {
	self.lookLock.Lock()
	defer self.lookLock.Unlock()
	place := self.placeNow()
	folder := self.host.Folder()
	if place.sidecar == nil || place.gone || folder == "" {
		return
	}
	store := fill.NewStore(folder, nil)
	if !self.isOwner(store, place.owner) || len(store.SavedIds()) == 0 {
		return
	}
	appKey, err := self.secrets(store)
	if err != nil {
		return
	}
	written, _ := self.saveInto(ctx, store, appKey, self.loginsOf(place.sidecar))
	for _, id := range written {
		store.DropSaved(id)
	}
}

var errSidecarAppFillNoKey = errors.New("no key of this device to seal to")

// Writes the copy anew where anything changed, and tells the system what it may suggest.
func (self *sidecarAppFill) refresh(ctx context.Context, store *fill.Store, appKey *ecdh.PrivateKey, logins sidecarAppFillLogins) (*sidecar.MailFillCopy, error) {
	self.forgotten = false
	keys := &fill.Keys{Fill: self.host.UnlockKey(true), App: appKey.PublicKey().Bytes()}
	if keys.Check() != nil {
		return nil, errSidecarAppFillNoKey
	}
	known := self.mark
	if held, err := store.Keys(); err != nil || !slices.Equal(held.Fill, keys.Fill) || !slices.Equal(held.App, keys.App) {
		known = nil
	}
	made, err := logins.fillCopy(ctx, &sidecar.MailFillCopyArgs{Keys: keys, Known: known})
	if err != nil {
		return nil, err
	}
	if made.Unchanged {
		return made, nil
	}
	self.mark = nil
	if err := store.WriteCopy(made.Sealed); err != nil {
		return nil, err
	}
	identities := NewSidecarFillIdentityList()
	for _, identity := range made.Identities {
		identities.Add(&SidecarFillIdentity{
			KindId: identity.Kind, LoginId: identity.LoginId.String(), Origin: identity.Origin, RpId: identity.RpId,
			PasskeyId: identity.PasskeyId, UserHandle: identity.UserHandle, Label: identity.Label,
		})
	}
	if self.host.SetIdentities(identities) {
		// without them the extension's own page still has every login, and the next look tells the system again
		self.mark = made.Mark
	}
	return made, nil
}

func (self *sidecarAppFill) makeSpares(ctx context.Context, logins sidecarAppFillLogins, held int) {
	if self.settings.spareCount <= held || time.Now().Before(self.sparesAt) {
		return
	}
	made, err := logins.keepSpares(ctx, held, self.settings.spareCount)
	if err != nil {
		// the plan's limit, or the network's rules: a login still takes one of the person's addresses, or a typed name
		self.sparesAt = time.Now().Add(self.settings.spareAgainAfter)
	}
	if 0 < made {
		self.look()
	}
}

// Hears the changes of the logins while the person has the app in front.
func (self *sidecarAppFill) follow(place sidecarAppFillPlace) {
	wanted := place.sidecar
	if !place.front || place.gone {
		wanted = nil
	}
	if self.followed == wanted {
		return
	}
	self.endFollow()
	if wanted != nil {
		ctx, cancel := context.WithCancel(self.ctx)
		self.followed, self.stopFollow = wanted, cancel
		self.loginsOf(wanted).follow(ctx, self.look)
	}
}

func (self *sidecarAppFill) endFollow() {
	if self.stopFollow != nil {
		self.stopFollow()
	}
	self.followed, self.stopFollow = nil, nil
}

func (self *sidecarAppFill) unfollow() {
	self.lookLock.Lock()
	defer self.lookLock.Unlock()
	self.endFollow()
}

// --- an open Sidecar's logins ---

// The mail of one open Sidecar.
type sidecarAppFillMail struct {
	owner *Sidecar
}

func sidecarAppFillLoginsOf(owner *Sidecar) sidecarAppFillLogins {
	return &sidecarAppFillMail{owner: owner}
}

func (self *sidecarAppFillMail) client() (*sidecar.MailClient, error) {
	if client := self.owner.attachedMail(); client != nil {
		return client, nil
	}
	return nil, sidecar.ErrMailUnbound
}

// See sidecarAppFillLogins.
func (self *sidecarAppFillMail) fillCopy(ctx context.Context, args *sidecar.MailFillCopyArgs) (*sidecar.MailFillCopy, error) {
	client, err := self.client()
	if err != nil {
		return nil, err
	}
	return client.FillCopy(ctx, args)
}

// See sidecarAppFillLogins. An open page of Burner shows it at once.
func (self *sidecarAppFillMail) saveFilled(ctx context.Context, saved *fill.Saved) error {
	client, err := self.client()
	if err != nil {
		return err
	}
	if err := client.SaveFilled(ctx, saved); err != nil {
		return err
	}
	if mail := self.owner.GetMail(); mail != nil {
		mail.Book().change()
	}
	return nil
}

// See sidecarAppFillLogins. The person started it as they turned Burner on for filling.
func (self *sidecarAppFillMail) keepSpares(ctx context.Context, held int, count int) (int, error) {
	client, err := self.client()
	if err != nil {
		return 0, err
	}
	return client.KeepSpareBurners(sidecarMailPersonActs(ctx), held, count, sidecar.MailConfigActionArgs{})
}

type sidecarAppFillBookListener func()

// See SidecarMailBookListener.
func (self sidecarAppFillBookListener) OnBookChanged() { self() }

// See sidecarAppFillLogins.
func (self *sidecarAppFillMail) follow(ctx context.Context, changed func()) {
	mail := self.owner.GetMail()
	if mail == nil {
		return
	}
	context.AfterFunc(ctx, mail.Book().AddListener(sidecarAppFillBookListener(changed)).Close)
}
