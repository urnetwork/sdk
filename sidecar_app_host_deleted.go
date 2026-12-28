//go:build !ios_extension && !js

// The end of a deleted network on a phone (owner decisions 1170, 1172, 1181): what this phone keeps of an account or a
// team that was deleted, and its erase.
//
//	here      the person confirmed the deletion on this phone. Once the server has answered that it is done, the app calls
//	          EraseDeletedNetwork with the network that answer named, and what this person keeps of it goes
//	elsewhere another phone or person deleted it. This phone hears it from the server's refusal of its own sign-in
//	          (AuthLogoutCauseNetworkDeleted), signs out, and erases nothing. The page the app shows then
//	          (OpenDeletedNetworkViewController) offers to erase, and only the person's yes there does it: whoever got into
//	          an account and deleted it must not reach the copies on every device
//	kept      the Sidecar closes with the sign-in, so which networks are gone stands in a small file beside each person's
//	          state directory. It is written before anything is erased, so a phone that stops on the way goes on at the
//	          app's next start, and it stays as a mark that this place is never opened again
//	erased    by the core alone, once nothing has the state open (sidecar.EraseSidecarState). Another person's state of the
//	          same team is another directory, which only they can have erased

package sdk

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// What a phone keeps on file of a network that was deleted. No secret.
type sidecarAppDeletedNetwork struct {
	NetworkId string `json:"network_id"`
	// whose state it is, as their sign-in named them
	MemberId string `json:"member_id,omitempty"`
	ClientId string `json:"client_id,omitempty"`
	// what the page says was deleted
	NetworkName string `json:"network_name,omitempty"`
	Team        bool   `json:"team,omitempty"`
	// the person said on this phone that it goes; then, that it is gone
	Confirmed bool `json:"confirmed,omitempty"`
	Erased    bool `json:"erased,omitempty"`

	// the state directory it stands beside, which names the file
	instance string
}

// One deleted network as the host follows it.
type sidecarAppDeletion struct {
	record sidecarAppDeletedNetwork
	// the core is at it
	running bool
	// why the last try left something, nil for none
	refusal error
	// told once when it is gone or a try left something
	waiting []func(err error)
}

var errSidecarAppNotSignedIn = errors.New("nobody is signed in on this phone")

// Erases what the person signed in keeps on this phone of networkId, once the server has answered that its deletion, which
// they confirmed here, is done: their own account's network, whether or not they are signed in to it now, or the team they
// deleted. Call it before the app signs out. When it returns, the erase is written down and goes on by itself, at the app's
// next start too, and the Sidecar of that network is closed for good. Only a state that an earlier build left, of which
// this phone doesn't know yet whose it is, takes a moment more. callback hears when it is gone, or why something is left;
// it may be nil.
func (self *SidecarAppHost) EraseDeletedNetwork(networkId string, callback SidecarResultCallback) {
	answer := func(err error) {
		if callback != nil {
			callback.Result(sidecarResultOf("", err), nil)
		}
	}
	record, unclaimed, err := self.deletedHere(networkId)
	if err != nil {
		go trace(func() { answer(err) })
		return
	}
	if unclaimed == nil {
		// a file that can't be written leaves the erase to this run of the app, which still does it
		self.platform.keepDeletedNetwork(record)
		self.update(func() { self.confirmDeletionWithLock(record, answer) })
		return
	}
	go trace(func() {
		place, err := self.platform.claim(unclaimed)
		if err != nil {
			answer(err)
			return
		}
		record.instance = place.instance
		self.platform.keepDeletedNetwork(record)
		self.update(func() {
			if self.account != nil && self.account.person() == unclaimed.person() {
				self.placeWithLock(place)
			}
			self.confirmDeletionWithLock(record, answer)
		})
	})
}

// The record of the network that the person signed in had deleted here. unclaimed is who has to be asked for, where an
// earlier build's state may be theirs or a colleague's.
func (self *SidecarAppHost) deletedHere(networkId string) (record sidecarAppDeletedNetwork, unclaimed *sidecarAppAccount, err error) {
	deletedId, err := sidecar.ParseId(networkId)
	if err != nil || deletedId == (sidecar.Id{}) {
		return record, nil, errSidecarNoDeletedNetwork
	}
	account := func() *sidecarAppAccount {
		self.signInLock.Lock()
		defer self.signInLock.Unlock()
		return self.platform.account(self.device)
	}()
	if account == nil {
		return record, nil, errSidecarAppNotSignedIn
	}
	if account.networkId != deletedId {
		// a member of a team deleted their own account: its network is another one, where they are its user
		account = &sidecarAppAccount{networkId: deletedId, memberId: account.userId, clientId: account.clientId, device: account.device}
	}
	if account.namesNobody() {
		return record, nil, errSidecarAppNotSignedIn
	}
	place := self.placeOf(account)
	record = newSidecarAppDeletedNetwork(account, place.instance)
	record.Confirmed = true
	if place.unclaimed {
		unclaimed = account
	}
	return record, unclaimed, nil
}

func newSidecarAppDeletedNetwork(account *sidecarAppAccount, instance string) sidecarAppDeletedNetwork {
	return sidecarAppDeletedNetwork{
		NetworkId: account.networkId.String(), MemberId: account.memberId.String(), ClientId: account.clientId,
		NetworkName: account.networkName, Team: account.team, instance: instance,
	}
}

// Where the state of account's person is, as the host knows it since it asked whose an earlier build's is.
func (self *SidecarAppHost) placeOf(account *sidecarAppAccount) sidecarAppPlace {
	place, ok := func() (sidecarAppPlace, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.place, self.account != nil && self.account.person() == account.person()
	}()
	if ok {
		return place
	}
	return self.platform.place(account)
}

// The server ended account's sign-in because its network was deleted. Nothing is erased: the page may offer it now.
func (self *SidecarAppHost) networkDeleted(account *sidecarAppAccount) {
	if account.namesNobody() {
		return
	}
	place := self.placeOf(account)
	if place.unclaimed || !self.platform.keepsState(place.instance) {
		// nothing here is known to be this person's
		return
	}
	known := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if account.sameSignIn(self.account) {
			// its network may have got a name or become a Team since the sign-in
			account = self.account
		}
		return self.deletions[place.instance] != nil
	}()
	if known {
		return
	}
	record := newSidecarAppDeletedNetwork(account, place.instance)
	self.platform.keepDeletedNetwork(record)
	self.update(func() {
		if self.deletions[record.instance] == nil {
			self.deletions[record.instance] = &sidecarAppDeletion{record: record}
			self.deletionsChangedWithLock()
		}
	})
}

// Follows why the server ends account's sign-in on its device, in place of the one before. signInLock is held.
func (self *SidecarAppHost) followSignInWithLock(account *sidecarAppAccount) {
	if self.signInSub != nil {
		self.signInSub.Close()
	}
	self.signInAccount = account
	self.signInSub = self.platform.followSignIn(account.device, func(cause string) {
		self.leave(account)
		self.signInEnded(account, cause)
	})
	// it may have ended before it was followed
	self.signInEnded(account, self.platform.signInCause(account.device))
}

// Ends that: the device is another's now. Its last word is read once more, for the app may drop a device before the host
// hears why its sign-in ended. signInLock is held.
func (self *SidecarAppHost) endSignInWithLock() {
	account := self.signInAccount
	if account == nil {
		return
	}
	self.signInSub.Close()
	self.signInSub, self.signInAccount = nil, nil
	self.signInEnded(account, self.platform.signInCause(account.device))
}

func (self *SidecarAppHost) signInEnded(account *sidecarAppAccount, cause string) {
	if cause == AuthLogoutCauseNetworkDeleted {
		self.networkDeleted(account)
	}
}

// Takes what earlier runs of the app left on file, the first time the phone's files can be read: before anything opens.
func (self *SidecarAppHost) readDeletions() {
	read := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.deletionsRead
	}()
	if read {
		return
	}
	records, signOuts := self.platform.deletedNetworks(), self.platform.signOuts()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.deletionsRead = true
	self.readSignOutsWithLock(signOuts)
	for _, record := range records {
		if self.deletions[record.instance] == nil {
			self.deletions[record.instance] = &sidecarAppDeletion{record: record}
		}
	}
	self.step(self.eraseEndedKeptPurchases)
	self.deletionsChangedWithLock()
}

// Takes the person's yes for record, and answers waiting once.
func (self *SidecarAppHost) confirmDeletionWithLock(record sidecarAppDeletedNetwork, waiting func(err error)) {
	deletion := self.deletions[record.instance]
	if deletion == nil {
		deletion = &sidecarAppDeletion{}
		self.deletions[record.instance] = deletion
	}
	if deletion.record.Erased {
		self.step(func() { waiting(nil) })
		return
	}
	deletion.record, deletion.refusal = record, nil
	deletion.waiting = append(deletion.waiting, waiting)
	self.deletionsChangedWithLock()
}

// Whether the place of the person signed in is one whose network is gone and that nothing may open.
func (self *SidecarAppHost) endedWithLock() bool {
	deletion := self.deletions[self.place.instance]
	return deletion != nil && (deletion.record.Confirmed || deletion.record.Erased)
}

// Starts each erase the person confirmed whose state nothing has open.
func (self *SidecarAppHost) eraseWithLock() {
	if self.closed || !self.unlocked {
		return
	}
	for instance, deletion := range self.deletions {
		if !deletion.record.Confirmed || deletion.record.Erased || deletion.running || deletion.refusal != nil || self.inUseWithLock(instance) {
			continue
		}
		deletion.running = true
		self.busy[instance] += 1
		record := deletion.record
		go func() {
			_, err := traceWithReturnError(func() (any, error) { return nil, self.eraseDeleted(record) })
			self.update(func() { self.erasedWithLock(deletion, err) })
		}()
	}
}

func (self *SidecarAppHost) erasedWithLock(deletion *sidecarAppDeletion, err error) {
	instance := deletion.record.instance
	self.freeWithLock(instance)
	deletion.running, deletion.refusal = false, err
	if err == nil {
		deletion.record.Erased = true
		// no window opens for a device that is no more
		self.enrolled[instance] = ""
	}
	waiting := deletion.waiting
	deletion.waiting = nil
	for _, answer := range waiting {
		self.step(func() { answer(err) })
	}
	self.deletionsChangedWithLock()
}

// Lets each erase that left something try again.
func (self *SidecarAppHost) retryErasesWithLock() {
	for _, deletion := range self.deletions {
		if deletion.refusal != nil {
			deletion.refusal = nil
			self.deletionsChangedWithLock()
		}
	}
}

func (self *SidecarAppHost) deletionsChangedWithLock() {
	self.step(func() {
		for _, changed := range self.deletionListeners.Get() {
			trace(changed)
		}
	})
}

// --- the page ---

// The page of a phone that was signed out because the account or the team is gone, and the erase it offers: open it where
// the app's sign-in screen shows, at each start of the app. It ends with its Close.
func (self *SidecarAppHost) OpenDeletedNetworkViewController() *SidecarDeletedNetworkViewController {
	return newSidecarDeletedNetworkViewController(self.ctx, &sidecarAppDeletedSource{host: self})
}

type sidecarAppDeletedSource struct {
	host *SidecarAppHost
}

// See sidecarDeletedNetworkSource. In the order of their places, which stays the same from one start to the next.
func (self *sidecarAppDeletedSource) networks() []sidecarDeletedNetwork {
	self.host.stateLock.Lock()
	defer self.host.stateLock.Unlock()
	networks := []sidecarDeletedNetwork{}
	for instance, deletion := range self.host.deletions {
		record := &deletion.record
		if record.Erased {
			continue
		}
		network := sidecarDeletedNetwork{id: instance, networkId: record.NetworkId, name: sidecarShownText(record.NetworkName), kindId: SidecarDeletedNetworkAccount}
		if record.Team {
			network.kindId = SidecarDeletedNetworkTeam
		}
		switch {
		case deletion.refusal != nil:
			network.erase = sidecarDeletedNetworkEraseFailed
		case record.Confirmed:
			network.erase = sidecarDeletedNetworkEraseRuns
		}
		networks = append(networks, network)
	}
	slices.SortFunc(networks, func(a sidecarDeletedNetwork, b sidecarDeletedNetwork) int { return strings.Compare(a.id, b.id) })
	return networks
}

// See sidecarDeletedNetworkSource. The folders are read once nothing has the state open, and nothing opens or erases it
// until they are.
func (self *sidecarAppDeletedSource) unsaved(ctx context.Context, id string) (*sidecarUnsavedSessions, error) {
	record, err := self.host.holdDeletion(ctx, id)
	if err != nil {
		return nil, err
	}
	defer self.host.update(func() { self.host.freeWithLock(id) })
	readCtx, cancel := context.WithTimeout(ctx, sidecarDeletedNetworkUnsavedTimeout)
	defer cancel()
	return newSidecarUnsavedSessions(self.host.platform.unsavedWork(readCtx, record))
}

// Waits until nothing has the state in instance, and holds it for the caller.
func (self *SidecarAppHost) holdDeletion(ctx context.Context, instance string) (sidecarAppDeletedNetwork, error) {
	for {
		freed := self.freed.NotifyChannel()
		record, held, err := func() (sidecarAppDeletedNetwork, bool, error) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			deletion := self.deletions[instance]
			if deletion == nil || self.closed {
				return sidecarAppDeletedNetwork{}, false, errSidecarNoDeletedNetwork
			}
			if self.inUseWithLock(instance) {
				return sidecarAppDeletedNetwork{}, false, nil
			}
			self.busy[instance] += 1
			return deletion.record, true, nil
		}()
		if held || err != nil {
			return record, err
		}
		select {
		case <-ctx.Done():
			return record, ctx.Err()
		case <-freed:
		}
	}
}

// See sidecarDeletedNetworkSource.
func (self *sidecarAppDeletedSource) erase(id string, done func(err error)) {
	record, ok := func() (sidecarAppDeletedNetwork, bool) {
		self.host.stateLock.Lock()
		defer self.host.stateLock.Unlock()
		deletion := self.host.deletions[id]
		if deletion == nil {
			return sidecarAppDeletedNetwork{}, false
		}
		return deletion.record, true
	}()
	if !ok {
		done(nil)
		return
	}
	record.Confirmed = true
	self.host.platform.keepDeletedNetwork(record)
	self.host.update(func() { self.host.confirmDeletionWithLock(record, done) })
}

// See sidecarDeletedNetworkSource.
func (self *sidecarAppDeletedSource) listen(changed func()) (stop func()) {
	id := self.host.deletionListeners.Add(changed)
	return func() { self.host.deletionListeners.Remove(id) }
}
