//go:build !ios_extension && !js

// The paired mail wake's app side (§15.4's paired mail, §18.7's wake pushes; QD-1684, which moved the wake into v1;
// STORAGE-814.md T83; the core's mail_remote_wake.go): a Community receiver files new mail for its member and asks api
// to wake that member's paired devices whose apps are closed, an EVS_HEAD_CHANGED hint on the member's mailbox topic,
// which reaches the app as a vendor wake of topic class evs, {"t":"evs","v":...} (the owner's 2026-12-08 answer to
// storage-mail-paired-wake-kind, which dropped a mail class of its own). The payload names no repo, so an app's push
// handler calls the inbox's Wake at every evs wake.
//
//	local   the core's MailClient.WakeRemote asks the receiver for changes once, as the mail view's poll does while
//	        it is open, dropping its remote cache's views where the receiver's mailbox moved; where this device reads
//	        the mail from its own store, the place local, it asks nothing
//	remote  ur daemon holds its own poll. Pin the selected network before dispatch and check the selection
//	        again before returning counts. The place must still permit a fresh read and the
//	        count itself must have come from that live read (QD-1995).
//	answer  once, within WakeTimeout, inside the window an OS gives a background push: Ok with the inbox's State JSON
//	        in Value (sidecar_mail_inbox.go: the unread counts and the newest message's id and time), from which the
//	        app composes its own notification, so neither a subject nor a sender reaches Apple or Google; the inbox's
//	        listeners hear of a move as of an action's change. A refusal: MAIL_ON_RECEIVER where this device is no
//	        longer paired with the receiver, EVS_HOLDER_OFFLINE while the receiver is away, so the app composes nothing
//	        from a cache it could not refresh, and MAIL_UNAVAILABLE for a mail closed or not yet bound
//
// Nothing here logs an address, a subject or the receiver (I-13).

package sdk

import (
	"context"
	"crypto/sha256"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The vendor wake's topic class for a repo's change, the t of §18.7's payload (§6.8's evs:<repo_id> with its id
// stripped): an app's push handler calls GetMail().Inbox().Wake for a payload of this class. A format value.
const SidecarWakeClassEvs = "evs"

// A backend whose core asks the paired receiver at a wake: the local one's. The remote backend's daemon polls on its
// own, and a test's backend may have none.
type sidecarMailWakeBackend interface {
	wakeRemote(ctx context.Context) (*sidecar.MailRemoteWakeRead, error)
}

// The core's paired wake (MailClient.WakeRemote).
func (self *sidecarMailCoreBackend) wakeRemote(ctx context.Context) (*sidecar.MailRemoteWakeRead, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.WakeRemote(ctx)
}

// The app's vendor wake of class evs (the file's comment): asks the paired receiver once and answers the inbox's state,
// or the refusal.
func (self *SidecarMailInbox) Wake(callback SidecarResultCallback) {
	trace(func() {
		var pinned *sidecarMailRemoteBackend
		if remote, ok := self.mail.backend.(*sidecarMailRemoteBackend); ok {
			selection := remote.networkSelection()
			pinned = &sidecarMailRemoteBackend{remote: remote.remote, bookSelection: &selection}
		}
		go func() {
			result, err := traceWithReturnError(func() (*SidecarResult, error) {
				return self.wake(pinned), nil
			})
			if callback != nil {
				callback.Result(result, err)
			}
		}()
	})
}

// See Wake.
func (self *SidecarMailInbox) wake(pinned *sidecarMailRemoteBackend) *SidecarResult {
	if err := self.mail.callErr(); err != nil {
		return sidecarMailResultOf("", err)
	}
	ctx, cancel := context.WithTimeout(self.mail.ctx, self.mail.settings.WakeTimeout)
	defer cancel()
	backend, err := self.mail.readBackend()
	if err != nil {
		return sidecarMailResultOf("", err)
	}
	if pinned != nil {
		if pinned.network() == "" || pinned.networkSelection() != *pinned.bookSelection {
			return sidecarMailResultOf("", errSidecarMailUnavailable)
		}
		backend = pinned
	}
	moved := false
	if paired, ok := backend.(sidecarMailWakeBackend); ok {
		read, err := paired.wakeRemote(ctx)
		if err != nil {
			return sidecarMailResultOf("", err)
		}
		if read == nil {
			return sidecarMailResultOf("", errSidecarMailReadEmpty)
		}
		moved = read.Moved
	}
	unread, readErr := backend.unread(ctx)
	// Ordinary reads can use the offline cache. A wake must not turn that cache into a notification.
	if placer, ok := backend.(sidecarMailPlaceBackend); ok {
		place, err := placer.mailPlace(ctx)
		switch {
		case err != nil:
			readErr = err
		case place == nil:
			readErr = errSidecarMailReadEmpty
		case place.Kind == sidecar.MailPlaceOnReceiver:
			readErr = sidecar.ErrMailOnReceiver
		case place.Kind == sidecar.MailPlaceRemote && !place.Online:
			readErr = sidecar.ErrEvsHolderOffline
		case place.Kind != sidecar.MailPlaceLocal && place.Kind != sidecar.MailPlaceRemote:
			readErr = errSidecarMailUnavailable
		}
		if readErr != nil {
			unread = nil
		}
	}
	if ctx.Err() != nil || (pinned != nil && pinned.networkSelection() != *pinned.bookSelection) {
		return sidecarMailResultOf("", errSidecarMailUnavailable)
	}
	// Another successful call can restore the online state after a cached read.
	// Older daemons cannot verify the origin of this count.
	if readErr == nil {
		if unread == nil || unread.Fresh == nil {
			return sidecarMailResultOf("", errSidecarMailUnavailable)
		}
		if !*unread.Fresh {
			return sidecarMailResultOf("", sidecar.ErrEvsHolderOffline)
		}
	}
	if sidecarVaultWaiting(readErr) != "" {
		return sidecarMailResultOf("", readErr)
	}
	switch sidecarMailCodeOf(readErr) {
	case sidecarMailCodeHolderOffline, sidecarMailCodeOnReceiver, sidecarMailCodeUnavailable:
		return sidecarMailResultOf("", readErr)
	}
	encoded, err := json.Marshal(sidecarMailInboxStateOf(unread, readErr))
	if err != nil {
		return sidecarMailResultOf("", err)
	}
	// the state the app now holds, which the refresh compares its next read with, as State's
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.stateSha256 = sha256.Sum256(encoded)
	}()
	if moved {
		self.change()
	}
	return sidecarMailResultOf(string(encoded), nil)
}
