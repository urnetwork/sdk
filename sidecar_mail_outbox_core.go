//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_mail_outbox_core.go -- the Outbox (sidecar_mail_outbox.go) of the member
// signed in to an Api. An app closes its Sidecar in the background, and what the
// person wrote stays for the next one, so the Outbox is kept with the Api and not
// with the Sidecar.

import (
	"context"
	"slices"
	"sync"

	"github.com/urnetwork/connect"
)

// The Outbox of one sign-in and enrollment.
type sidecarMailOutboxHeld struct {
	outbox     *sidecarMailOutbox
	enrollment sidecarViewEnrollment
}

// The Outboxes by the Api that their members are signed in to, each until its
// Api ends.
var sidecarMailOutboxes = struct {
	stateLock sync.Mutex
	held      map[*Api]*sidecarMailOutboxHeld
	// told of each change of any of them
	listeners *connect.CallbackList[func()]
}{held: map[*Api]*sidecarMailOutboxHeld{}, listeners: connect.NewCallbackList[func()]()}

func (self *Sidecar) mailOutboxOf(api *Api, source sidecarMailOutboxSource) *sidecarMailOutbox {
	enrollment, enrolled := sidecarViewEnrollmentOf(self)
	if api == nil || !enrolled {
		// nobody's: it takes nothing, and what another holds stays there
		return newSidecarMailOutbox(self.ctx, newSidecarViewMember(self, api), defaultSidecarMailOutboxSettings())
	}
	return sidecarMailOutboxOf(api, enrollment, source)
}

// The Outbox of the member signed in to api under an enrollment, sending from now
// by source: the same one until they sign out, or this device is enrolled anew.
func sidecarMailOutboxOf(api *Api, enrollment sidecarViewEnrollment, source sidecarMailOutboxSource) *sidecarMailOutbox {
	outbox, replaced := func() (*sidecarMailOutbox, *sidecarMailOutbox) {
		sidecarMailOutboxes.stateLock.Lock()
		defer sidecarMailOutboxes.stateLock.Unlock()
		held := sidecarMailOutboxes.held[api]
		if held != nil && held.enrollment.is(&enrollment) && held.outbox.checkMember() {
			return held.outbox, nil
		}
		// a Sidecar that closed does not end it, so the enrollment is the one it
		// opened with
		member := newSidecarViewSignedIn(api, func() (sidecarViewEnrollment, bool) {
			return enrollment, true
		})
		made := &sidecarMailOutboxHeld{
			outbox:     newSidecarMailOutbox(api.ctx, member, defaultSidecarMailOutboxSettings()),
			enrollment: enrollment,
		}
		sidecarMailOutboxes.held[api] = made
		made.outbox.listen(sidecarMailOutboxesChanged)
		if held == nil {
			context.AfterFunc(api.ctx, func() {
				sidecarMailOutboxes.stateLock.Lock()
				defer sidecarMailOutboxes.stateLock.Unlock()
				delete(sidecarMailOutboxes.held, api)
			})
			return made.outbox, nil
		}
		return made.outbox, held.outbox
	}()
	if replaced != nil {
		// what waits for an approval of the enrollment before goes no more
		replaced.do(replaced.leave)
		replaced.Close()
	}
	outbox.attach(source)
	return outbox
}

func sidecarMailOutboxesChanged() {
	for _, listener := range sidecarMailOutboxes.listeners.Get() {
		connect.HandleError(listener)
	}
}

// Calls changed after a change of any member's Outbox until the answer is called. It starts none.
func sidecarMailListenSending(changed func()) func() {
	callbackId := sidecarMailOutboxes.listeners.Add(changed)
	return func() {
		sidecarMailOutboxes.listeners.Remove(callbackId)
	}
}

// Whether a message of the member enrolled here is being sent now: not one that waits for its approval, nor one that is
// on its way elsewhere.
func sidecarMailSending(owner *Sidecar) bool {
	enrollment, enrolled := sidecarViewEnrollmentOf(owner)
	return enrolled && sidecarMailSendingUnder(&enrollment)
}

func sidecarMailSendingUnder(enrollment *sidecarViewEnrollment) bool {
	outboxes := func() []*sidecarMailOutbox {
		sidecarMailOutboxes.stateLock.Lock()
		defer sidecarMailOutboxes.stateLock.Unlock()
		outboxes := []*sidecarMailOutbox{}
		for _, held := range sidecarMailOutboxes.held {
			if held.enrollment.is(enrollment) {
				outboxes = append(outboxes, held.outbox)
			}
		}
		return outboxes
	}()
	return slices.ContainsFunc(outboxes, func(outbox *sidecarMailOutbox) bool {
		return slices.ContainsFunc(outbox.current().sends, func(send *sidecarMailSend) bool {
			return send.stage == SidecarMailOutboxSending
		})
	})
}
