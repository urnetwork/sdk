//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_cloud_machines_erase.go -- how the machines' page deletes one: what
// costs money first, then the free rest, and what the cloud kept.

import (
	"context"
)

// Deletes the machine that is open. signsIn is a delete that goes on after the
// cloud's sign-in, both on one press.
func (self *SidecarCloudMachinesViewController) erase(key string, withStore bool, removed bool, signsIn bool) {
	var erased *sidecarCloudErased
	cloudId := ""
	if machine := self.current().machine; machine != nil {
		cloudId = machine.CloudId
	}
	left, paged, done := context.Background(), func(open func() bool, opened bool) {}, func() {}
	if signsIn {
		left, paged, done = self.beginSignIn()
	}
	if !self.actThen(key, SidecarCloudMachineActDelete, SidecarCloudMachineNoticeDeleted, func(ctx context.Context) error {
		if signsIn {
			if err := self.signInWithin(ctx, left, key, paged); err != nil {
				return err
			}
		}
		answer, err := self.source.erase(ctx, key, withStore, removed)
		if err == nil {
			erased = answer
		}
		return err
	}, func() {
		done()
		self.change(func(state *sidecarCloudMachinesViewState) { state.erased, state.erasedCloudId = erased, cloudId })
	}) {
		done()
	}
}

// The sign-in's run on its page: left ends with CancelSignIn, and done takes the
// page away.
func (self *SidecarCloudMachinesViewController) beginSignIn() (left context.Context, paged func(open func() bool, opened bool), done func()) {
	// ends when the page closes, not when it is hidden: the browser hides it
	left, cancel := context.WithCancel(self.ctx)
	self.cancelSignIn = cancel
	paged = func(open func() bool, opened bool) {
		self.do(func() {
			if left.Err() != nil {
				return
			}
			self.openSignInPage = open
			self.change(func(state *sidecarCloudMachinesViewState) { state.signInPageId = sidecarSignInPageOf(opened) })
		})
	}
	done = func() {
		cancel()
		self.cancelSignIn, self.openSignInPage = nil, nil
		self.change(func(state *sidecarCloudMachinesViewState) { state.signInPageId = SidecarSignInPageNone })
	}
	return left, paged, done
}

// Signs in to key's cloud, until left ends: then the person left it.
func (self *SidecarCloudMachinesViewController) signInWithin(ctx context.Context, left context.Context, key string, paged func(open func() bool, opened bool)) error {
	ctx, end := context.WithCancel(ctx)
	defer end()
	defer context.AfterFunc(left, end)()
	err := self.source.signInTo(ctx, key, paged)
	if err != nil && left.Err() != nil {
		err = errSidecarCloudLeft
	}
	return err
}

// Goes on with the delete of a machine that costs nothing any more
// (SidecarCloudMachineEmptied). Google's rest takes the person's sign-in, which
// this opens first.
func (self *SidecarCloudMachinesViewController) FinishDelete(key string) {
	self.do(func() {
		state := self.current()
		if state.machine == nil || state.machine.Key != key || state.machine.StateId != SidecarCloudMachineEmptied || state.actId != "" || self.cancelSignIn != nil {
			return
		}
		signsIn := state.machine.CloudId == SidecarCloudGoogle
		if signsIn {
			signInCloudIds := self.source.signInCloudIds()
			self.change(func(state *sidecarCloudMachinesViewState) { state.signInCloudIds = signInCloudIds })
		}
		if signsIn && !self.current().canSignIn() {
			self.change(func(state *sidecarCloudMachinesViewState) {
				state.dropNotice()
				state.noticeId, state.noticeErrorId = SidecarCloudMachineNoticeRefused, SidecarCloudErrorNoBrowser
			})
			return
		}
		self.erase(key, true, false, signsIn)
	})
}

// Hands in the link that AWS's console shows in the stack's outputs, for a person
// whose browser didn't open the app with it. Only while CanPasteLink.
func (self *SidecarCloudMachinesViewController) SetConsoleLink(link string) {
	self.do(func() {
		if state := self.current(); state.actId != SidecarCloudMachineActSignIn {
			return
		}
		errorId := ""
		if !self.source.takeConsoleLink(link) {
			errorId = SidecarCloudErrorConsoleLink
		}
		self.change(func(state *sidecarCloudMachinesViewState) { state.linkErrorId = errorId })
	})
}
