//go:build js && wasm && sidecar_page

package main

import "github.com/urnetwork/sidecar"

// What the sign-out would lose for everyone.
type testLosesSidecar struct {
	inboxes []*sidecar.InboxKeys
}

func (self *testLosesSidecar) ReviewLogout() (*sidecar.SidecarLogoutReview, error) {
	return &sidecar.SidecarLogoutReview{Inboxes: self.inboxes}, nil
}
