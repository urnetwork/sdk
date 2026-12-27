//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_cloud_console_link.go -- the way back from AWS's console. AWS makes the
// stack on a page of its own, whose outputs hold a link to the app
// (ur://cloud/aws). The browser opens the app with it where the system knows the
// app by that link; anywhere else the person copies it and hands it in. Both ways
// end in the one sign-in that waits, and a link of another stack ends nothing.

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// The start of every link of the template's, before the stack's own values.
const sidecarCloudConsoleLinkStart = "ur://cloud/aws#"

// The longest link that is looked at.
const sidecarCloudConsoleLinkMaxLen = 4096

// A sign-in that waits for the console's link.
type sidecarCloudConsoleWait struct {
	stackId sidecar.Id
	link    chan string
	open    func()
}

// Whether link is the one that the outputs of the stack hold. The core reads the
// rest of it.
func sidecarCloudConsoleLinkOf(link string, stackId sidecar.Id) bool {
	fragment, ok := strings.CutPrefix(link, sidecarCloudConsoleLinkStart)
	if !ok || sidecarCloudConsoleLinkMaxLen < len(link) {
		return false
	}
	values, err := url.ParseQuery(fragment)
	return err == nil && values.Get("stack") == "ur-"+stackId.String()
}

// Opens the console's page and waits for its link, from the browser that the app
// opened or handed in. A page that the person closed ends nothing: the stack may be
// made, and its link still come. ctx ends the wait, and so does the page's time.
func (self *SidecarCloudSetup) openConsole(ctx context.Context, host sidecarCloudSignInHost, start *sidecar.CloudSignInStart, stackId sidecar.Id, loopback bool) (string, error) {
	if start.Cloud != sidecar.CloudAws || !sidecarCloudTakesLinks {
		return host.openCloudSignIn(ctx, start, loopback)
	}
	ctx, cancel := context.WithTimeout(ctx, time.UnixMilli(start.ExpiresMs).Sub(self.now()))
	defer cancel()
	wait := &sidecarCloudConsoleWait{stackId: stackId, link: make(chan string, 1)}
	wait.open = func() {
		go func() {
			if answer, err := host.openCloudSignIn(ctx, start, false); err == nil {
				wait.take(answer)
			}
		}()
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.console = wait
	}()
	defer func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.console == wait {
			self.console = nil
		}
	}()
	wait.open()
	select {
	case link := <-wait.link:
		return link, nil
	case <-ctx.Done():
		return "", errSidecarCloudSignInLeft
	}
}

// Hands link to the wait, false for another stack's.
func (self *sidecarCloudConsoleWait) take(link string) bool {
	link = strings.TrimSpace(link)
	if !sidecarCloudConsoleLinkOf(link, self.stackId) {
		return false
	}
	select {
	case self.link <- link:
	default:
		// one is there already
	}
	return true
}

func (self *SidecarCloudSetup) consoleWait() *sidecarCloudConsoleWait {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.console
}

// Hands in the link that AWS's console shows, from the system that opened the app
// with it (ur://cloud/aws...) or from the person. False where no sign-in waits for
// it. An app calls this with every ur://cloud link that it is opened with.
func (self *Sidecar) CloudConsoleLink(link string) bool {
	setup := self.CloudSetup()
	if setup == nil {
		return false
	}
	wait := setup.consoleWait()
	return wait != nil && wait.take(link)
}

// Opens the console's page of the sign-in that waits once more.
func (self *SidecarCloudSetup) openConsoleAgain() {
	if wait := self.consoleWait(); wait != nil {
		wait.open()
	}
}
