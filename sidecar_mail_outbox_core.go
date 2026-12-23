//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_mail_outbox_core.go -- the Outbox (sidecar_mail_outbox.go) of the member
// signed in to an Api. An app closes its Sidecar in the background, and what the
// person wrote stays for the next one, so the Outbox is kept with the Api and not
// with the Sidecar.

import (
	"context"
	"sync"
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
}{held: map[*Api]*sidecarMailOutboxHeld{}}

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
