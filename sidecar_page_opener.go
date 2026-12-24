//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_page_opener.go -- the browser seam of a desktop app (DESIGN-COMPUTE.md
// §25.5's Desktops): who opens a sign-in's page on a computer where `ur daemon`
// runs the sign-in and takes the provider's answer on its own loopback port.
//
// The app opens the page, not ur and not the sdk. On Linux the app's process
// leaves outside the tunnel, and a browser born under it, or under an ur it
// started, would too: only the app's own launcher starts one that does not. A
// sandboxed Mac app may open an address, and an ur that somebody started over ssh
// has no screen.
//
// SetConnectHost is the phones' seam, whose session captures the answer itself.

import (
	"net/url"
)

// Opens a page in the person's browser.
type SidecarPageOpener interface {
	// Hands pageUrl, an https address, to the app's launcher and returns at once:
	// false where nothing could be opened. Called on a Go thread. The address is
	// the person's sign-in, so it is in no log.
	OpenPage(pageUrl string) bool
}

// Sets what opens a sign-in's page in this desktop app, nil for nothing. Without
// one the app can begin no sign-in through ur.
func (self *Sidecar) SetPageOpener(opener SidecarPageOpener) {
	trace(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.pageOpener = opener
	})
}

func (self *Sidecar) pageOpenerNow() SidecarPageOpener {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.pageOpener
}

// Whether address is a page a browser may be sent to: https, on a host, with
// nobody's name in it. ur holds the host to the provider's.
func sidecarPageAddress(address string) bool {
	target, err := url.Parse(address)
	return err == nil && target.Scheme == "https" && target.Hostname() != "" && target.User == nil && target.Opaque == ""
}
