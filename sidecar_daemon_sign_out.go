//go:build !ios_extension && !js && !sidecar_http

package sdk

// sidecar_daemon_sign_out.go -- the sign-out of a computer (owner decisions 1250 and 1276), by the page and the steps of a
// phone's (sidecar_sign_out_view_controller.go). Who runs the ur services decides what it means, and is asked of the
// services themselves, never of the page:
//
//	the app        the question says what would be lost. After the yes this computer leaves the network, and the services
//	               stop: signed out, nothing of them goes on
//	the person's   their own ur, which their agents and terminals use. This computer stays in the network with everything
//	own ur         here, so the page says that and how to take it out, SidecarSignOutNotHere, before it asks of any
//	               storage. SignOutAndLeave signs out of the app alone
//	nobody         no answer in SignOutTimeout, SidecarSignOutNoAnswer: TryAgain, or SignOutAndLeave. Never a sign-out
//	answers        that nobody was asked about
//
// It ends without a question only where the services said that this computer is in no network of the person's, or where the
// system can't run them. Once it is answered, whichever way, the services in the app stop and aren't started again for that
// sign-in. The stop is the process's, so it goes on where the app closes its SidecarDaemon at SidecarSignOutStepDone.

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

const (
	sidecarControlMethodLogout        = "logout"
	sidecarControlMethodLogoutStorage = "logout.storage"
	sidecarControlMethodLogoutReview  = "logout.review"
)

// status's word for the only device that can open what the person has in the network.
const sidecarControlOnlyDeviceAccess = string(sidecar.SidecarOnlyDeviceAccess)

// The bound of the sign-out itself, which ends the sessions here and erases the storage before it answers.
const sidecarDaemonSignOutBound = 5 * time.Minute

// The services didn't say yet what the sign-out needs to know: they are asked again in a moment.
var errSidecarSignOutWaits = errors.New("the ur services didn't answer yet")

// The core's errors that a daemon's refusal of a sign-out can carry.
var sidecarSignOutDaemonErrs = []error{
	sidecar.ErrSidecarErasePending, sidecar.ErrSidecarLogoutStorageOwn, sidecar.ErrSidecarLogoutStorageShared, sidecar.ErrSidecarLogoutStorageUnknown,
	sidecar.ErrSidecarNoIdentity, sidecar.ErrSidecarStoreLocked, sidecar.ErrSidecarStartOverPending, sidecar.ErrSidecarLogoutPending,
	sidecar.ErrSidecarLogoutUnverified, sidecar.ErrSidecarLogoutReviewStale,
}

// logout's params.
type sidecarControlLogoutParams struct {
	Network string `json:"network"`
	// the review the person was shown, "" where it said that nothing can be told
	ReviewSha256          string `json:"review_sha256,omitempty"`
	DeleteStorage         bool   `json:"delete_storage,omitempty"`
	KeepUnreadableStorage bool   `json:"keep_unreadable_storage,omitempty"`
}

// Sign out, for a desktop app. It ends with the SidecarDaemon.
func (self *SidecarDaemon) OpenSignOutViewController() *SidecarSignOutViewController {
	return newSidecarSignOutViewController(self.ctx, &sidecarDaemonSignOutSource{daemon: self})
}

// Whether the app may sign the person out of itself now. No until the sign-out's question was answered, but where the
// services said that this computer is in no network of theirs. What the server ended needs no question.
func (self *SidecarDaemon) MaySignOut() bool {
	person := self.person()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || person == (sidecarPerson{}) || self.leaving == person {
		return true
	}
	if self.snapshot.State != SidecarDaemonStateUnavailable {
		return false
	}
	switch self.snapshot.Reason {
	case SidecarDaemonReasonSignedOut, SidecarDaemonReasonUnsupported, SidecarDaemonReasonNotPaired, SidecarDaemonReasonOtherSignIn:
		return true
	}
	return false
}

// The sign-out was answered: the services in this app stop, and nothing starts them again for this sign-in.
func (self *SidecarDaemon) leave() {
	person := self.person()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.leaving = person
		self.leaveCount++
	}()
	self.stopInApp()
	self.lookNow()
}

// Whether person's sign-out was answered. Nobody's never is.
func (self *SidecarDaemon) isLeaving(person sidecarPerson) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return person != (sidecarPerson{}) && self.leaving == person
}

// How many sign-outs were answered by now. One more than a look began with ends what that look would start.
func (self *SidecarDaemon) leavesNow() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.leaveCount
}

// Another sign-in, or none: the next one is asked again.
func (self *SidecarDaemon) forgetLeaving(person sidecarPerson) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.leaving != person {
		self.leaving = sidecarPerson{}
	}
}

// Stops the services this process runs, and returns at once. A SidecarDaemon that closes meanwhile stops nothing of it.
func (self *SidecarDaemon) stopInApp() {
	if !self.settings.InApp {
		return
	}
	host := self.host
	go connect.HandleError(func() {
		ctx, cancel := context.WithTimeout(context.Background(), SidecarInAppCloseMillis*time.Millisecond)
		defer cancel()
		host.stopInApp(ctx)
	})
}

// See sidecarSignOutAsker.
func (self *SidecarDaemon) isSignedIn(networkId connect.Id, memberId connect.Id) bool {
	return self.person() == sidecarPerson{networkId: networkId, memberId: memberId}
}

type sidecarDaemonSignOutSource struct {
	daemon *SidecarDaemon

	stateLock sync.Mutex
	// who was asked
	person sidecarPerson
}

// See sidecarSignOutSource. What the services have is only theirs to say, so read finds it out.
func (self *sidecarDaemonSignOutSource) enrolled() bool {
	_, signedIn := credentialNetworkId(self.daemon.api.GetByJwt())
	return signedIn
}

// See sidecarSignOutSource.
func (self *sidecarDaemonSignOutSource) answered() { self.daemon.leave() }

// See sidecarSignOutSource.
func (self *sidecarDaemonSignOutSource) read(ctx context.Context) (*sidecarSignOutRead, error) {
	person := self.daemon.person()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.person = person
	}()
	hold, err := self.hold(ctx, person)
	if err != nil {
		return nil, err
	}
	defer hold.owner.Close()
	read, err := readSidecarSignOut(ctx, func(ctx context.Context) (*sidecarUnsavedSessions, error) {
		return readSidecarUnsavedSessions(ctx, nil, hold.backend, hold.networkId)
	}, func(ctx context.Context) (*SidecarSignOutStorage, error) {
		// a session of its own: the other read has the app's one
		session := newSidecarRemoteSession(hold.backend)
		defer session.close()
		held := &sidecar.SidecarLogoutStorage{}
		if err := session.call(ctx, sidecarControlMethodLogoutStorage, &sidecarControlNetworkParams{Network: hold.networkId}, false, held); err != nil {
			return nil, sidecarDaemonSignOutErr(err)
		}
		return newSidecarSignOutStorage(held), nil
	}, hold.losses)
	if err != nil {
		return nil, err
	}
	read.lastDevice = hold.onlyDevice == sidecarControlOnlyDeviceAccess
	if status, err := (&sidecarStorageRemoteBackend{remote: hold.backend}).status(ctx); err == nil {
		read.where = sidecarStorageWhereOf(status)
	}
	return read, nil
}

// See sidecarSignOutSource. The services are asked again who they are for: since the question another person may have
// signed in, and ur may have taken the place of the app's own.
func (self *sidecarDaemonSignOutSource) signOut(ctx context.Context, shown *sidecarSignOutLosses, deleteStorage bool, keepUnreadableStorage bool) (*SidecarResult, error) {
	person := func() sidecarPerson {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.person
	}()
	if person != self.daemon.person() {
		// nobody asked them
		return newSidecarSignOutResult(sidecar.ErrSidecarLogoutStorageUnknown), nil
	}
	return sidecarSignOutAsShown(ctx, shown, func(ctx context.Context) (*sidecarSignOutLosses, error) {
		hold, err := self.hold(ctx, person)
		if err != nil {
			return nil, err
		}
		defer hold.owner.Close()
		return hold.losses(ctx)
	}, func(ctx context.Context, review string) (*SidecarResult, error) {
		return newSidecarSignOutResult(self.leaveNetwork(ctx, person, &sidecarControlLogoutParams{
			ReviewSha256: review, DeleteStorage: deleteStorage, KeepUnreadableStorage: keepUnreadableStorage,
		})), nil
	})
}

// What the sign-out takes along beside the storage.
func (self *sidecarDaemonSignOutHold) losses(ctx context.Context) (*sidecarSignOutLosses, error) {
	session := newSidecarRemoteSession(self.backend)
	defer session.close()
	reply := &sidecarControlLogoutReviewReply{}
	if err := session.call(ctx, sidecarControlMethodLogoutReview, &sidecarControlNetworkParams{Network: self.networkId}, false, reply); err != nil {
		return nil, sidecarDaemonSignOutErr(err)
	}
	return reply.losses(), nil
}

func (self *sidecarDaemonSignOutSource) leaveNetwork(ctx context.Context, person sidecarPerson, params *sidecarControlLogoutParams) error {
	hold, err := self.hold(ctx, person)
	if err != nil {
		return err
	}
	defer hold.owner.Close()
	params.Network = hold.networkId
	err = func() error {
		ctx, cancel := context.WithTimeout(ctx, sidecarDaemonSignOutBound)
		defer cancel()
		session := newSidecarRemoteSession(hold.backend)
		defer session.close()
		return session.call(ctx, sidecarControlMethodLogout, params, true, nil)
	}()
	if !sidecarRemoteUnanswered(err) {
		return sidecarDaemonSignOutErr(err)
	}
	// it may be signed out: what the services say next tells, ErrSidecarNoIdentity where it is
	again, err := self.hold(ctx, person)
	if err != nil {
		return err
	}
	again.owner.Close()
	return errSidecarSignOutNoAnswer
}

// A refusal with the core's errors it carries, or that there was no answer.
func sidecarDaemonSignOutErr(err error) error {
	if sidecarRemoteUnanswered(err) {
		return errors.Join(errSidecarSignOutNoAnswer, err)
	}
	return sidecarRemoteKnown(err, sidecarSignOutDaemonErrs...)
}

// The services of this app, which said that this computer is in the person's network.
type sidecarDaemonSignOutHold struct {
	owner      *Sidecar
	backend    *sidecarRemoteBackend
	networkId  string
	onlyDevice string
}

// Waits for the services to say whose this computer is. ErrSidecarNoIdentity: not person's, or there can be no services
// here. errSidecarSignOutNotHere: the person's own ur runs them. The caller closes the hold's owner.
func (self *sidecarDaemonSignOutSource) hold(ctx context.Context, person sidecarPerson) (*sidecarDaemonSignOutHold, error) {
	if person == (sidecarPerson{}) {
		if self.enrolled() {
			// a sign-in that names nobody
			return nil, errSidecarSignOutUnread
		}
		return nil, sidecar.ErrSidecarNoIdentity
	}
	waitCtx, cancel := context.WithTimeout(ctx, self.daemon.tuning.SignOutTimeout)
	defer cancel()
	for asked := false; ; {
		hold, err := self.look(waitCtx, person)
		if !errors.Is(err, errSidecarSignOutWaits) {
			return hold, err
		}
		if !asked {
			asked = true
			// services that wouldn't stay up are started once more
			self.daemon.Retry()
		}
		if sidecarViewWait(waitCtx, self.daemon.tuning.LookMinInterval) != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, errSidecarSignOutNoAnswer
		}
	}
}

// One look at who answers now.
func (self *sidecarDaemonSignOutSource) look(ctx context.Context, person sidecarPerson) (*sidecarDaemonSignOutHold, error) {
	daemon := self.daemon
	if daemon.settings.InApp && !daemon.host.hasInApp() {
		return nil, sidecar.ErrSidecarNoIdentity
	}
	owner, backend, err := daemon.open(sidecarDaemonIdentity{sidecarPerson: person})
	if err != nil {
		return nil, self.noneAnswers(err)
	}
	hold, err := func() (*sidecarDaemonSignOutHold, error) {
		status, err := backend.refreshStatus(ctx)
		if err != nil {
			return nil, self.noneAnswers(err)
		}
		// in this order: the app's own answer on the socket before their start has ended
		if daemon.GetSnapshot().Busy == SidecarDaemonActionStart {
			return nil, errSidecarSignOutWaits
		}
		own := !daemon.settings.InApp || !daemon.host.isInApp()
		networkId := newId(person.networkId).String()
		row := status.networkOf(networkId)
		enrollment, read := owner.readEnrollmentIn(ctx)
		mine := enrollment.MemberId != "" && enrollment.MemberId == person.memberId.String()
		reason, _ := sidecarDaemonStatusReason(backend, status, newId(person.networkId))
		switch {
		case person.other(&enrollment):
			return nil, sidecar.ErrSidecarNoIdentity
		case !mine && !enrollment.Enrolled && reason == SidecarDaemonReasonNotPaired && (read || row == nil):
			return nil, sidecar.ErrSidecarNoIdentity
		case own:
			return nil, errSidecarSignOutNotHere
		case reason == SidecarDaemonReasonLocked && !mine:
			return nil, sidecar.ErrSidecarStoreLocked
		case reason == SidecarDaemonReasonNoSidecar:
			return nil, errSidecarSignOutUnread
		case !mine:
			// they don't say yet whose it is
			return nil, errSidecarSignOutWaits
		}
		hold := &sidecarDaemonSignOutHold{owner: owner, backend: backend, networkId: networkId}
		if row != nil {
			hold.onlyDevice = row.OnlyDevice
		}
		return hold, nil
	}()
	if err != nil {
		owner.Close()
	}
	return hold, err
}

// What it means that status didn't answer.
func (self *sidecarDaemonSignOutSource) noneAnswers(err error) error {
	switch reason, _ := self.daemon.host.reasonOf(err); reason {
	case SidecarDaemonReasonUnsupported:
		return sidecar.ErrSidecarNoIdentity
	case SidecarDaemonReasonOtherVersion:
		// the app's own services are always of its release
		return errSidecarSignOutNotHere
	case SidecarDaemonReasonRefused:
		return errSidecarSignOutUnread
	}
	return errSidecarSignOutWaits
}
