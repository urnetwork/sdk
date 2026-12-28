//go:build !ios_extension && !js && !sidecar_http

package sdk

// sidecar_desktop_host_deleted.go -- the end of a deleted network on a computer (owner decisions 1170, 1172, 1181), by the
// rules of a phone (sidecar_app_host_deleted.go):
//
//	here      the person had their account or their Team deleted in this app, whichever page asked (api_network_end.go). What
//	          this computer keeps of that network goes at once, by the sign-in that sent the deletion: a member of a Team who
//	          deleted their own account is in another network than the one signed in to. The sign-out follows the answer
//	elsewhere the server ended the sign-in because its network is gone. Nothing is erased; the sign-in page offers it
//	          (OpenDeletedNetworkViewController), and only the person's yes there does it
//	kept      which networks are gone, and of whom, stands in a small file of the app's state, which a sign-out keeps. It is
//	          written before anything is erased, so an app that ends on the way goes on at its next start, with each of them
//	erased    by ur's daemon alone, which asks the server itself first (HearNetworkDeleted), and only the sidecar of the person
//	          who said so: a colleague's of the same Team stays. Where nobody is signed in the services in the app run for it
//
// What is over leaves the file: erased, never here, a colleague's, or signed in to again.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// What the app keeps on file of a network that was deleted. No secret.
type sidecarDesktopDeletedNetwork struct {
	NetworkId string `json:"network_id"`
	// who the person was in it, by which their sidecar is told from a colleague's
	MemberId string `json:"member_id"`
	ClientId string `json:"client_id,omitempty"`
	// what the page says was deleted
	NetworkName string `json:"network_name,omitempty"`
	Team        bool   `json:"team,omitempty"`
	// the person said on this computer that it goes
	Confirmed bool `json:"confirmed,omitempty"`
}

// Who asks for the erase after the app was started anew: without their sign-in, which is on no file. ur's daemon then asks
// the server with this computer's own.
func (self *sidecarDesktopDeletedNetwork) person() sidecarDeletionPerson {
	person := sidecarDeletionPerson{team: self.Team}
	person.networkId, _ = sidecar.ParseId(self.NetworkId)
	person.memberId, _ = sidecar.ParseId(self.MemberId)
	person.clientId, _ = sidecar.ParseId(self.ClientId)
	return person
}

// One deleted network as the host follows it, on its goroutine alone.
type sidecarDesktopDeletion struct {
	record sidecarDesktopDeletedNetwork
	person sidecarDeletionPerson
	// Runs from the person's yes to the first answer; then what is left, if anything
	erase sidecarDeletedNetworkErase
	// ends the erase's tries, nil while there are none
	cancel context.CancelFunc
	// told once, at the next answer
	waiting []func(err error)
}

// The sign-out that waits until this computer was cleared of what the person had deleted.
type sidecarDesktopDeletedSignOut struct {
	signIn   *sidecarDesktopSignIn
	noticeId string
	open     map[*sidecarDesktopDeletion]bool
	timer    *time.Timer
}

type sidecarDesktopDeletions struct {
	listeners *connect.CallbackList[func()]

	// all below is the host's goroutine's own, but for shown, which is under its stateLock

	space     *sidecarDesktopDeletedSpace
	list      []*sidecarDesktopDeletion
	signOut   *sidecarDesktopDeletedSignOut
	deletedId string
	shown     []sidecarDeletedNetwork
}

func newSidecarDesktopDeletions() sidecarDesktopDeletions {
	return sidecarDesktopDeletions{listeners: connect.NewCallbackList[func()]()}
}

// Takes what earlier runs of the app left on file, and goes on with what the person confirmed.
func (self *SidecarDesktopHost) readDeletions() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.deletions.space = &sidecarDesktopDeletedSpace{ctx: ctx, cancel: cancel, daemon: self.quiet, tuning: self.tuning}
	for _, record := range self.localState.sidecarDeletedNetworks() {
		person := record.person()
		if person.networkId == (sidecar.Id{}) || self.signIn != nil && sidecar.Id(self.signIn.networkId) == person.networkId {
			continue
		}
		if self.deletions.space.keepsNothing(person.networkId) &&
			// the app may have ended before the purchases went too
			(!record.Confirmed || eraseSidecarKeptPurchasesOfPerson(self.localState, person) == nil) {
			continue
		}
		deletion := &sidecarDesktopDeletion{record: record, person: person}
		self.deletions.list = append(self.deletions.list, deletion)
		if record.Confirmed {
			self.beginErase(deletion)
		}
	}
	self.deletionsChanged()
}

// The space's: what is still to be done of it stands on its file.
func (self *SidecarDesktopHost) leaveDeletions() {
	self.endDeletedSignOut(false)
	if self.deletions.space != nil {
		self.deletions.space.cancel()
	}
	self.deletions.space, self.deletions.list, self.deletions.deletedId = nil, nil, ""
	self.showDeletions()
}

// The person had networkId deleted here by signIn, and the server did it. "" where nobody could say which it was: then
// nothing is erased, and the sign-in ends all the same.
func (self *SidecarDesktopHost) deletedHere(signIn *sidecarDesktopSignIn, networkId string) {
	if self.deletions.signOut == nil {
		self.deletions.signOut = &sidecarDesktopDeletedSignOut{signIn: signIn, open: map[*sidecarDesktopDeletion]bool{}}
	}
	signOut := self.deletions.signOut
	person := sidecarDeletionPersonIn(signIn.byJwt, networkId)
	person.clientId = sidecar.Id(signIn.clientId)
	if person.networkId == (sidecar.Id{}) {
		self.endDeletedSignOut(true)
		return
	}
	record := sidecarDesktopDeletedNetwork{
		NetworkId: person.networkId.String(), MemberId: person.memberId.String(), Team: person.team, Confirmed: true,
	}
	if person.clientId != (sidecar.Id{}) {
		record.ClientId = person.clientId.String()
	}
	if person.networkId == sidecar.Id(signIn.networkId) {
		record.NetworkName = signIn.networkName
	}
	self.deletions.deletedId = record.NetworkId
	deletion := self.deletionOf(record.NetworkId)
	if deletion == nil {
		deletion = &sidecarDesktopDeletion{}
		self.deletions.list = append(self.deletions.list, deletion)
	}
	deletion.record, deletion.person = record, person
	signOut.open[deletion] = true
	if signOut.timer == nil {
		signOut.timer = time.AfterFunc(self.tuning.EraseTimeout, func() {
			self.do(func() {
				if self.deletions.signOut == signOut {
					// it goes on by itself
					signOut.noticeId = SidecarSignOutNoticeEraseWaits
					self.endDeletedSignOut(true)
				}
			})
		})
	}
	self.deletionsChanged()
	self.beginErase(deletion)
}

// The server ended signIn because its network is gone. The sign-in page may offer to erase it now.
func (self *SidecarDesktopHost) deletedElsewhere(signIn *sidecarDesktopSignIn) {
	networkId := sidecar.Id(signIn.networkId)
	if self.deletionOf(networkId.String()) != nil || self.deletions.space.keepsNothing(networkId) {
		return
	}
	record := sidecarDesktopDeletedNetwork{
		NetworkId: networkId.String(), MemberId: signIn.memberId.String(), NetworkName: signIn.networkName, Team: signIn.team,
	}
	if signIn.clientId != (connect.Id{}) {
		record.ClientId = signIn.clientId.String()
	}
	self.deletions.list = append(self.deletions.list, &sidecarDesktopDeletion{record: record, person: record.person()})
	self.deletionsChanged()
}

// Somebody signed in to networkId, so it stands, or stands again.
func (self *SidecarDesktopHost) networkStands(networkId connect.Id) {
	self.deletions.deletedId = ""
	deletion := self.deletionOf(networkId.String())
	if deletion != nil && (self.deletions.signOut == nil || !self.deletions.signOut.open[deletion]) {
		self.dropDeletion(deletion)
	}
}

// Nobody is signed in any more: the services in the app stop, but for an erase or the page of one.
func (self *SidecarDesktopHost) nobodySignedIn() {
	if space := self.deletions.space; space != nil {
		go connect.HandleError(space.settle)
	}
}

func (self *SidecarDesktopHost) deletionOf(networkId string) *sidecarDesktopDeletion {
	i := slices.IndexFunc(self.deletions.list, func(deletion *sidecarDesktopDeletion) bool { return deletion.record.NetworkId == networkId })
	if i < 0 {
		return nil
	}
	return self.deletions.list[i]
}

func (self *SidecarDesktopHost) dropDeletion(deletion *sidecarDesktopDeletion) {
	if deletion.cancel != nil {
		deletion.cancel()
	}
	self.deletions.list = slices.DeleteFunc(self.deletions.list, func(one *sidecarDesktopDeletion) bool { return one == deletion })
	self.deletionsChanged()
}

// Starts the erase that the person confirmed, once deletion is on file.
func (self *SidecarDesktopHost) beginErase(deletion *sidecarDesktopDeletion) {
	if deletion.cancel != nil {
		return
	}
	space, person := self.deletions.space, deletion.person
	ctx, cancel := context.WithCancel(space.ctx)
	deletion.cancel, deletion.erase = cancel, sidecarDeletedNetworkEraseRuns
	// with nobody signed in, or once their sign-out is certain, the services run for this alone
	starts := self.signIn == nil || self.deletions.signOut != nil && self.deletions.signOut.open[deletion]
	go connect.HandleError(func() {
		defer cancel()
		space.erase(ctx, person, starts, func(err error) {
			self.do(func() {
				if ctx.Err() == nil || self.deletions.space == space && slices.Contains(self.deletions.list, deletion) {
					self.eraseAnswered(deletion, err)
				}
			})
		})
		self.do(func() {
			if self.deletions.space == space {
				deletion.cancel = nil
			}
		})
	})
}

// What one try came to. Another may follow by itself.
func (self *SidecarDesktopHost) eraseAnswered(deletion *sidecarDesktopDeletion, err error) {
	noticeId := SidecarSignOutNoticeNone
	switch {
	case err == nil, errors.Is(err, errSidecarErasesOther):
		// nothing of theirs is here
		self.deletions.list = slices.DeleteFunc(self.deletions.list, func(one *sidecarDesktopDeletion) bool { return one == deletion })
		err = nil
	case sidecarDesktopEraseGoesOn(err):
		deletion.erase, noticeId = sidecarDeletedNetworkEraseWaits, SidecarSignOutNoticeEraseWaits
	default:
		deletion.erase, noticeId = sidecarDeletedNetworkEraseFailed, SidecarSignOutNoticeEraseFailed
	}
	self.deletionsChanged()
	waiting := deletion.waiting
	deletion.waiting = nil
	for _, answer := range waiting {
		answer(err)
	}
	if signOut := self.deletions.signOut; signOut != nil && signOut.open[deletion] {
		delete(signOut.open, deletion)
		if signOut.noticeId != SidecarSignOutNoticeEraseFailed && noticeId != SidecarSignOutNoticeNone {
			signOut.noticeId = noticeId
		}
		if len(signOut.open) == 0 {
			self.endDeletedSignOut(true)
		}
	}
}

// Whether what an erase left goes by itself: the host tries again, or ur's daemon goes on.
func sidecarDesktopEraseGoesOn(err error) bool {
	return sidecarDesktopErasePending(err) || sidecarDesktopEraseUnheard(err)
}

func sidecarDesktopErasePending(err error) bool {
	return sidecarEraseResultOf(err).Code == SidecarErrorErasePending
}

// The server couldn't be asked, or ur's daemon couldn't.
func sidecarDesktopEraseUnheard(err error) bool {
	return errors.Is(err, errSidecarRemoteNotSent) || errors.Is(err, errSidecarRemoteOffline) || sidecarEraseResultOf(err).Code == SidecarErrorDeletionUnheard
}

// This computer was cleared, or will be: the sign-out of who asked for it follows, where asks. The server's own word on the
// sign-in comes through again.
func (self *SidecarDesktopHost) endDeletedSignOut(asks bool) {
	signOut := self.deletions.signOut
	self.deletions.signOut = nil
	if signOut != nil {
		if signOut.timer != nil {
			signOut.timer.Stop()
		}
		if asks {
			self.askSignOut(signOut.signIn, signOut.noticeId, "")
		}
	}
	releases := self.releases
	self.releases = nil
	for _, release := range releases {
		// it tells the app's listeners
		go connect.HandleError(release)
	}
}

// Writes what is still to be done on file, and tells the page.
func (self *SidecarDesktopHost) deletionsChanged() {
	records := []sidecarDesktopDeletedNetwork{}
	for _, deletion := range self.deletions.list {
		records = append(records, deletion.record)
	}
	// a file that can't be written leaves the rest to this run of the app
	self.localState.setSidecarDeletedNetworks(records)
	self.showDeletions()
}

func (self *SidecarDesktopHost) showDeletions() {
	shown := []sidecarDeletedNetwork{}
	for _, deletion := range self.deletions.list {
		network := sidecarDeletedNetwork{
			id: deletion.record.NetworkId, networkId: deletion.record.NetworkId, kindId: SidecarDeletedNetworkAccount,
			name: sidecarShownText(deletion.record.NetworkName), erase: deletion.erase,
		}
		if deletion.record.Team {
			network.kindId = SidecarDeletedNetworkTeam
		}
		shown = append(shown, network)
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.deletions.shown = shown
	}()
	for _, changed := range self.deletions.listeners.Get() {
		trace(changed)
	}
}

// --- the calls, off the host's goroutine ---

// What the erases of one space ask with. Safe for concurrent use.
type sidecarDesktopDeletedSpace struct {
	ctx    context.Context
	cancel context.CancelFunc
	// opens no hold, and starts nothing by itself
	daemon *SidecarDaemon
	tuning *sidecarDesktopHostTuning

	// the services in the app start and stop under it, one at a time
	servicesLock sync.Mutex
	// how many have use for them
	servicesCount int
}

// Whether this computer has nothing of networkId by its own state file. False where that can't be read.
func (self *sidecarDesktopDeletedSpace) keepsNothing(networkId sidecar.Id) bool {
	kept, err := self.daemon.host.keepsNetwork(self.daemon.instance(), networkId)
	return err == nil && !kept
}

// Has the services in the app run until release, where starts and something of networkId is here. What can't start is seen
// by the calls.
func (self *sidecarDesktopDeletedSpace) useServices(networkId sidecar.Id, starts bool) (release func()) {
	daemon := self.daemon
	if !daemon.settings.InApp {
		return func() {}
	}
	self.servicesLock.Lock()
	defer self.servicesLock.Unlock()
	self.servicesCount += 1
	if starts && !daemon.settings.NoStart && daemon.host.hasInApp() && !daemon.host.isInApp() && !self.keepsNothing(networkId) {
		ctx, cancel := context.WithTimeout(self.ctx, daemon.tuning.StartTimeout)
		defer cancel()
		daemon.startInApp(ctx)
	}
	return sync.OnceFunc(func() {
		func() {
			self.servicesLock.Lock()
			defer self.servicesLock.Unlock()
			self.servicesCount -= 1
		}()
		self.settle()
	})
}

// Stops the services in the app where nobody is signed in and nothing has use for them.
func (self *sidecarDesktopDeletedSpace) settle() {
	self.servicesLock.Lock()
	defer self.servicesLock.Unlock()
	if !self.daemon.settings.InApp || 0 < self.servicesCount || self.daemon.person() != (sidecarPerson{}) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), SidecarInAppCloseMillis*time.Millisecond)
	defer cancel()
	self.daemon.host.stopInApp(ctx)
}

// Calls ur's daemon over a session of its own, which no sign-out ends.
func (self *sidecarDesktopDeletedSpace) call(ctx context.Context, networkId sidecar.Id, act func(ctx context.Context, call sidecarEraseCall) error) error {
	identity := sidecarDaemonIdentity{sidecarPerson: sidecarPerson{networkId: connect.Id(networkId)}}
	owner, backend, err := self.daemon.openIn(context.WithoutCancel(ctx), identity)
	if err != nil {
		return err
	}
	defer owner.Close()
	return withSidecarEraseCalls(ctx, backend, act)
}

// Erases what person has here, and tells answer what each try came to: again after a while where nobody could be asked, and
// once more when what the daemon still had to do is done. It returns when nothing more comes of it.
func (self *sidecarDesktopDeletedSpace) erase(ctx context.Context, person sidecarDeletionPerson, starts bool, answer func(err error)) {
	defer self.useServices(person.networkId, starts)()
	waits := func(wait time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
			return true
		}
	}
	for wait := self.tuning.RetryWait; ; wait *= 2 {
		_, err := traceWithReturnError(func() (any, error) { return nil, self.eraseOnce(ctx, person) })
		answer(self.erasedOf(person, err))
		if sidecarDesktopErasePending(err) {
			for end := time.Now().Add(self.tuning.PendingWait); time.Now().Before(end); {
				if !waits(self.tuning.PendingLook) {
					return
				}
				if self.keepsNothing(person.networkId) {
					answer(self.erasedOf(person, nil))
					return
				}
			}
			return
		}
		if !sidecarDesktopEraseUnheard(err) || self.tuning.RetryMaxWait < wait || !waits(wait) {
			return
		}
	}
}

// What a try that came to err comes to with the purchases that the app keeps: they go once nothing of person's is here, before
// it leaves the file.
func (self *sidecarDesktopDeletedSpace) erasedOf(person sidecarDeletionPerson, err error) error {
	if err != nil && !errors.Is(err, errSidecarErasesOther) {
		return err
	}
	if keptErr := eraseSidecarKeptPurchasesOfPerson(self.daemon.localState, person); keptErr != nil {
		return keptErr
	}
	return err
}

func (self *sidecarDesktopDeletedSpace) eraseOnce(ctx context.Context, person sidecarDeletionPerson) error {
	if person.networkId == (sidecar.Id{}) || person.memberId == (sidecar.Id{}) {
		return errSidecarNoDeletedNetwork
	}
	keepsNothing := self.keepsNothing(person.networkId)
	err := self.call(ctx, person.networkId, func(ctx context.Context, call sidecarEraseCall) error {
		return eraseSidecarDaemonNetwork(ctx, call, person)
	})
	if keepsNothing && errors.Is(err, errSidecarRemoteNotSent) {
		// no services run, and there is nothing for them
		return nil
	}
	return err
}

// Counts what is unsaved of person's sidecar. errSidecarErasesOther where the one here is a colleague's, and
// errSidecarNoDeletedNetwork where nothing is left of it.
func (self *sidecarDesktopDeletedSpace) unsaved(ctx context.Context, person sidecarDeletionPerson) (*sidecarUnsavedSessions, error) {
	defer self.useServices(person.networkId, true)()
	if self.keepsNothing(person.networkId) {
		return nil, errSidecarNoDeletedNetwork
	}
	var unsaved *sidecarUnsavedSessions
	err := self.call(ctx, person.networkId, func(ctx context.Context, call sidecarEraseCall) error {
		enrollment, err := person.enrollment(ctx, call)
		if err != nil {
			return err
		}
		if enrollment != nil && !person.owns(enrollment) {
			return errSidecarErasesOther
		}
		unsaved, err = readSidecarDaemonUnsaved(ctx, call, person.networkId.String())
		return err
	})
	return unsaved, err
}

// --- the page ---

// The page for the app's sign-in screen, for every network that is gone and of which this computer still keeps something:
// open it there at each start of the app and after each sign-out. It shows nothing where there is none. Close it when the
// screen goes; an erase goes on.
func (self *SidecarDesktopHost) OpenDeletedNetworkViewController() *SidecarDeletedNetworkViewController {
	return newSidecarDeletedNetworkViewController(self.ctx, &sidecarDesktopDeletedSource{host: self})
}

type sidecarDesktopDeletedSource struct {
	host *SidecarDesktopHost
}

// See sidecarDeletedNetworkSource.
func (self *sidecarDesktopDeletedSource) networks() []sidecarDeletedNetwork {
	self.host.stateLock.Lock()
	defer self.host.stateLock.Unlock()
	return self.host.deletions.shown
}

// See sidecarDeletedNetworkSource. A sidecar that turns out to be a colleague's, or gone, leaves the page.
func (self *sidecarDesktopDeletedSource) unsaved(ctx context.Context, id string) (*sidecarUnsavedSessions, error) {
	type found struct {
		space  *sidecarDesktopDeletedSpace
		person sidecarDeletionPerson
	}
	finds := make(chan *found, 1)
	self.host.do(func() {
		if deletion := self.host.deletionOf(id); deletion != nil {
			finds <- &found{space: self.host.deletions.space, person: deletion.person}
		} else {
			finds <- nil
		}
	})
	var one *found
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case one = <-finds:
	}
	if one == nil {
		return nil, errSidecarNoDeletedNetwork
	}
	readCtx, cancel := context.WithTimeout(ctx, sidecarDeletedNetworkUnsavedTimeout+one.space.daemon.tuning.StartTimeout)
	defer cancel()
	unsaved, err := one.space.unsaved(readCtx, one.person)
	if errors.Is(err, errSidecarErasesOther) || errors.Is(err, errSidecarNoDeletedNetwork) {
		self.host.do(func() {
			if deletion := self.host.deletionOf(id); deletion != nil && deletion.cancel == nil {
				self.host.dropDeletion(deletion)
			}
		})
	}
	return unsaved, err
}

// See sidecarDeletedNetworkSource.
func (self *sidecarDesktopDeletedSource) erase(id string, done func(err error)) {
	self.host.do(func() {
		deletion := self.host.deletionOf(id)
		if deletion == nil {
			done(nil)
			return
		}
		deletion.record.Confirmed = true
		deletion.waiting = append(deletion.waiting, done)
		self.host.deletionsChanged()
		self.host.beginErase(deletion)
	})
}

// See sidecarDeletedNetworkSource. The services stay between the count and the person's yes, and go with the last network that
// is left, while the page still says so.
func (self *sidecarDesktopDeletedSource) listen(changed func()) (stop func()) {
	host := self.host
	var stateLock sync.Mutex
	stopped := false
	release := func() {}
	letGo := func() {
		used := func() func() {
			stateLock.Lock()
			defer stateLock.Unlock()
			stopped = true
			return release
		}()
		go connect.HandleError(used)
	}
	// whose services the page has, the host's goroutine's own
	var held *sidecarDesktopDeletedSpace
	id := host.deletions.listeners.Add(func() {
		changed()
		if held != nil && held == host.deletions.space && len(host.deletions.list) == 0 {
			letGo()
		}
	})
	host.do(func() {
		space := host.deletions.space
		if space == nil || len(host.deletions.list) == 0 || host.signIn != nil {
			return
		}
		held = space
		networkId := host.deletions.list[0].person.networkId
		go connect.HandleError(func() {
			used := space.useServices(networkId, true)
			gone := func() bool {
				stateLock.Lock()
				defer stateLock.Unlock()
				release = used
				return stopped
			}()
			if gone {
				used()
			}
		})
	})
	return func() {
		host.deletions.listeners.Remove(id)
		letGo()
	}
}

// --- the file ---

// The networks that are gone and still have something here, none for a file that can't be read.
func (self *LocalState) sidecarDeletedNetworks() []sidecarDesktopDeletedNetwork {
	records := []sidecarDesktopDeletedNetwork{}
	if self == nil {
		return records
	}
	encoded, err := os.ReadFile(filepath.Join(self.localStorageDir, sidecarDeletedFileName))
	if err != nil || json.Unmarshal(encoded, &records) != nil {
		return []sidecarDesktopDeletedNetwork{}
	}
	return records
}

// Writes the file whole, so that an app that ends on the way leaves the one before. No records, no file.
func (self *LocalState) setSidecarDeletedNetworks(records []sidecarDesktopDeletedNetwork) error {
	if self == nil {
		return nil
	}
	path := filepath.Join(self.localStorageDir, sidecarDeletedFileName)
	if len(records) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	encoded, err := json.Marshal(records)
	if err != nil {
		return err
	}
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, encoded) {
		return nil
	}
	next := path + ".next"
	if err := os.WriteFile(next, encoded, LocalStorageFilePermissions); err != nil {
		return err
	}
	return os.Rename(next, path)
}
