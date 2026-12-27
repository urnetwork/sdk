//go:build !ios_extension && !js

// Signing out on a phone (owner decision 1187), around the Sidecar's own sign-out (sidecar_sign_out.go).
//
//	asked   the open Sidecar signs out by what the person agreed to. That it does is on file beside the state directory
//	        first, for the core's mark is inside a directory that nobody may open again. A refusal takes the word back,
//	        and everything goes on
//	done    this sign-in opens and enrolls nothing more, though the app still has it: SignedOut stands in the snapshot
//	        until the app has signed out too, also after a restart
//	left    what is still here goes once the Sidecar has closed, or at the app's next start. A word without a mark, as
//	        after a kill before the core heard of it, is taken back, and nothing is erased. The word goes at last with
//	        this phone's next sign-in
//
// It is not the erase of a deleted network (sidecar_app_host_deleted.go): that place is never opened again, and here the
// person may sign in again. What storage may stay here only the core knows, so the core alone finishes it.

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The code of a sign-out that was refused because this phone has something of the person's network and its Sidecar can't be
// opened now: nothing has changed. Signing out of the app alone leaves it here.
const SidecarSignOutNotOpen = "sign_out_not_open"

// What a phone keeps on file of a sign-out until nothing of it is left. No secret.
type sidecarAppSignOutRecord struct {
	NetworkId string `json:"network_id"`
	// the sign-in that signed out: a later one of the same person is another
	ClientId string `json:"client_id"`
	// the core signed out; then, nothing of it is left here
	Done     bool `json:"done,omitempty"`
	Finished bool `json:"finished,omitempty"`

	// the state directory it stands beside, which names the file
	instance string
}

// One sign-out as the host follows it.
type sidecarAppSignOut struct {
	record sidecarAppSignOutRecord
	// it is this run's, and the core hasn't answered
	asked bool
	// the core was asked
	begun                 bool
	review                string
	deleteStorage         bool
	keepUnreadableStorage bool
	waiting               []func(result *SidecarResult, err error)
	// going on with what is left, and why that left something, nil for none
	finishing bool
	refusal   error
}

// Signs this phone out of the network of the person signed in, with the arguments and the answers of Sidecar.signOut, and
// SidecarSignOutNotOpen. review is that of Sidecar.ReviewSignOut, which the person has confirmed, and "" where there was none
// to be had: SidecarSignOutChanged where another one stands by now. After Ok the app signs out of itself; what is still here goes by itself. Ok with nothing done
// where this phone has nothing of theirs.
func (self *SidecarAppHost) SignOut(review string, deleteStorage bool, keepUnreadableStorage bool, callback SidecarResultCallback) {
	answer := func(result *SidecarResult, err error) {
		if callback != nil {
			callback.Result(result, err)
		}
	}
	self.update(func() {
		account := self.account
		if account == nil || account.namesNobody() {
			self.step(func() { answer(&SidecarResult{Code: SidecarSignOutNotEnrolled}, nil) })
			return
		}
		instance := self.place.instance
		signOut := self.signOuts[instance]
		switch {
		case signOut == nil || signOut.record.ClientId != account.clientId:
			signOut = &sidecarAppSignOut{
				record: sidecarAppSignOutRecord{NetworkId: account.networkId.String(), ClientId: account.clientId, instance: instance},
				asked:  true, review: review, deleteStorage: deleteStorage, keepUnreadableStorage: keepUnreadableStorage,
			}
			self.signOuts[instance] = signOut
		case !signOut.asked:
			// it has signed out already
			self.step(func() { answer(&SidecarResult{Ok: true}, nil) })
			return
		}
		// a second tap hears what the first one does
		signOut.waiting = append(signOut.waiting, answer)
	})
}

// The sign-out of the sign-in that this phone has now, nil for none.
func (self *SidecarAppHost) signOutWithLock() *sidecarAppSignOut {
	if self.account == nil {
		return nil
	}
	signOut := self.signOuts[self.place.instance]
	if signOut == nil || signOut.record.ClientId != self.account.clientId {
		return nil
	}
	return signOut
}

// Whether this sign-in has signed out, or may have before the app's last end: it opens nothing.
func (self *SidecarAppHost) signedOutWithLock() bool {
	signOut := self.signOutWithLock()
	return signOut != nil && !signOut.asked
}

// Asks the open Sidecar once it has said whose it is, answers a sign-out that no Sidecar can do, and goes on with what is
// left of the others.
func (self *SidecarAppHost) followSignOutsWithLock() {
	if signOut := self.signOutWithLock(); signOut != nil && signOut.asked && !signOut.begun {
		self.beginSignOutWithLock(signOut)
	}
	for instance, signOut := range self.signOuts {
		if signOut.asked && !signOut.begun && signOut != self.signOutWithLock() {
			// its sign-in ended while the Sidecar was still opening: nothing was asked of a core
			code := SidecarSignOutNotOpen
			if self.account == nil {
				code = SidecarSignOutNotEnrolled
			}
			self.signOutAnsweredWithLock(signOut, &SidecarResult{Code: code}, nil)
			continue
		}
		if signOut.record.Finished {
			// no sign-in says nothing: the app may not have read its own yet
			if self.account != nil && self.account.clientId != signOut.record.ClientId {
				delete(self.signOuts, instance)
				self.step(func() { self.platform.dropSignOut(instance) })
			}
			continue
		}
		if self.closed || !self.unlocked || signOut.asked || signOut.finishing || signOut.refusal != nil || 0 < self.busy[instance] {
			continue
		}
		if self.session != nil && self.session.role != nil && self.session.instance == instance {
			// the person's next sign-in has this state open, and what is left goes once it has closed
			continue
		}
		signOut.finishing = true
		self.busy[instance] += 1
		record := signOut.record
		go func() {
			ended, err := traceWithReturnError(func() (bool, error) { return self.platform.finishSignOut(record) })
			self.update(func() { self.finishedSignOutWithLock(signOut, ended, err) })
		}()
	}
}

func (self *SidecarAppHost) beginSignOutWithLock(signOut *sidecarAppSignOut) {
	answers := func(result *SidecarResult) {
		self.update(func() {
			// nothing was asked of a core, so nothing is left to go on with
			signOut.record.Finished = result.Ok
			self.signOutAnsweredWithLock(signOut, result, nil)
		})
	}
	session := self.session
	switch {
	case session == nil || session.openRefusal != nil:
		// also where the state in this place is another member's
		signOut.begun = true
		instance, others := signOut.record.instance, self.othersAccount.sameSignIn(self.account)
		self.step(func() {
			if !others && self.platform.keepsState(instance) {
				answers(&SidecarResult{Code: SidecarSignOutNotOpen, Message: "the sidecar on this phone can't be opened now"})
				return
			}
			answers(&SidecarResult{Ok: true})
		})
	case !session.shown && (session.unlock == sidecarAppUnlockFailed || session.unlock == sidecarAppUnlockLate):
		// it can't say whose it is before the person unlocks it
		signOut.begun = true
		self.step(func() {
			answers(&SidecarResult{Code: SidecarSignOutLocked, Message: "the keys on this phone are locked"})
		})
	case session.isCutOff():
		signOut.begun = true
		self.step(func() {
			answers(&SidecarResult{Code: SidecarSignOutNotOpen, Message: "the sidecar on this phone was never set up to its end"})
		})
	case session.kindId == sidecarAppSessionApp && session.shown:
		signOut.begun = true
		role, record := session.role, signOut.record
		self.step(func() {
			if err := self.platform.keepSignOut(record); err != nil {
				// without it a kill could leave what the person was told is gone
				self.update(func() {
					self.signOutAnsweredWithLock(signOut, &SidecarResult{Code: SidecarSignOutFailed, Message: err.Error()}, nil)
				})
				return
			}
			self.saveFilledBefore(func() {
				role.signOut(record.NetworkId, signOut.review, signOut.deleteStorage, signOut.keepUnreadableStorage, func(result *SidecarResult, err error) {
					self.update(func() { self.signOutAnsweredWithLock(signOut, result, err) })
				})
			})
		})
	}
}

func (self *SidecarAppHost) signOutAnsweredWithLock(signOut *sidecarAppSignOut, result *SidecarResult, err error) {
	instance := signOut.record.instance
	signOut.asked = false
	if err == nil && result != nil && result.Ok {
		signOut.record.Done = true
		delete(self.told, instance)
		if !signOut.record.Finished {
			self.keepSignOutWithLock(signOut)
		}
	} else {
		if self.signOuts[instance] == signOut {
			delete(self.signOuts, instance)
		}
		self.step(func() { self.platform.dropSignOut(instance) })
	}
	waiting := signOut.waiting
	signOut.waiting = nil
	for _, answer := range waiting {
		self.step(func() { answer(result, err) })
	}
}

func (self *SidecarAppHost) finishedSignOutWithLock(signOut *sidecarAppSignOut, ended bool, err error) {
	instance := signOut.record.instance
	self.freeWithLock(instance)
	signOut.finishing, signOut.refusal = false, err
	switch {
	case self.signOuts[instance] != signOut:
		// the person's next sign-in has signed out since, and its word stands there
	case err != nil:
		// the next return of the person tries again
	case ended || signOut.record.Done:
		// also where the app ended before it heard that the core was done
		signOut.record.Done, signOut.record.Finished = true, true
		self.keepSignOutWithLock(signOut)
	default:
		// the core never heard of it
		delete(self.signOuts, instance)
		self.step(func() { self.platform.dropSignOut(instance) })
	}
}

func (self *SidecarAppHost) keepSignOutWithLock(signOut *sidecarAppSignOut) {
	record := signOut.record
	self.step(func() { self.platform.keepSignOut(record) })
	if self.enrolled[record.instance] == record.ClientId {
		// no window opens for a device that is no more
		self.setEnrolledWithLock(record.instance, "")
	}
}

func (self *SidecarAppHost) retrySignOutsWithLock() {
	for _, signOut := range self.signOuts {
		signOut.refusal = nil
	}
}

// Takes what earlier runs of the app left on file; see readDeletions.
func (self *SidecarAppHost) readSignOutsWithLock(records []sidecarAppSignOutRecord) {
	for _, record := range records {
		if self.signOuts[record.instance] == nil {
			self.signOuts[record.instance] = &sidecarAppSignOut{record: record}
		}
	}
}

// --- the phone's ---

const sidecarAppSignOutSuffix = ".signed_out"

func (self *sidecarAppPhone) signOuts() []sidecarAppSignOutRecord {
	records := []sidecarAppSignOutRecord{}
	for instance, record := range readSidecarAppFiles[sidecarAppSignOutRecord](self, sidecarAppSignOutSuffix) {
		if record.NetworkId == "" || record.ClientId == "" {
			continue
		}
		record.instance = instance
		records = append(records, record)
	}
	return records
}

func (self *sidecarAppPhone) keepSignOut(record sidecarAppSignOutRecord) error {
	return self.keepFileBeside(record.instance, sidecarAppSignOutSuffix, &record)
}

func (self *sidecarAppPhone) dropSignOut(instance string) error {
	return self.removeFileBeside(instance, sidecarAppSignOutSuffix)
}

func (self *sidecarAppPhone) finishSignOut(record sidecarAppSignOutRecord) (ended bool, err error) {
	for _, suffix := range []string{sidecarAppToldSuffix, sidecarAppNoticesSuffix} {
		if err := self.removeFileBeside(record.instance, suffix); err != nil {
			return false, err
		}
	}
	if !self.keepsState(record.instance) {
		return true, nil
	}
	networkId, err := sidecar.ParseId(record.NetworkId)
	if err != nil {
		return false, err
	}
	args, err := self.instanceArgs(record.instance)
	if err != nil {
		return false, err
	}
	return sidecar.ResumeSidecarStateErase(context.Background(), args, sidecarAppNoWorkspaceDirectory, networkId)
}
