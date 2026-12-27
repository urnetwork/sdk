//go:build sidecar_alone

package main

// desktop_host.go -- Windows' and Linux's Sidecar: one host from the app's start to its end, which follows the sign-in by itself,
// has the shell and ur's daemon in the app's own process (in_app.go), or the person's own ur where one runs, and asks the app to
// sign out. windows app/src/App/SdkHost.cpp, linux app/src/SdkHost.cpp: StartDesktopLocked and Logout, and app/src/sidecar/Host.cpp.

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"time"

	"github.com/urnetwork/sdk"
)

// How long the host may take to see a sign-in that the app has: it asks nobody for it.
const desktopSeesTimeout = 30 * time.Second

// As the app starts, before anybody's sign-in is read.
func (self *app) openDesktop() {
	self.desktop = sdk.NewSidecarDesktopHost(sdk.DefaultSidecarDesktopHostSettings(), nil)
	self.desktop.AddListener(self)
	self.desktop.SetPageOpener(&pageOpener{app: self})
	self.desktop.SetLocale("en")
	self.desktop.SetForeground(!self.config.Behind)
	self.desktop.SetNetworkSpace(self.space)
}

type desktopSidecar struct {
	host *sdk.SidecarDesktopHost
	// the network that the person is signed in to
	networkId string
}

// The host has the sign-in that the app just kept, or already asks to end it.
func (self *app) desktopSignedIn(device sdk.Device) (runningSidecar, error) {
	kept, err := self.space.GetAsyncLocalState().GetLocalState().GetAuthStateSnapshot()
	if err != nil {
		return nil, err
	}
	// a desktop's app keeps the sign-in of its client alone, and not the account's
	signedIn, err := kept.ParseByClientJwt()
	if err != nil {
		return nil, err
	}
	networkId := signedIn.NetworkId.String()
	self.desktop.SetDevice(device)
	for end := time.Now().Add(desktopSeesTimeout); ; {
		said := self.desktop.GetSnapshot()
		if said.SignedIn && said.NetworkId == networkId || said.SignOutId != 0 {
			return &desktopSidecar{host: self.desktop, networkId: networkId}, nil
		}
		if !time.Now().Before(end) {
			return nil, errors.New("the app's host doesn't see that somebody signed in")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A value of the host's own pages, or of the hold on ur's daemon: its lost keys and what helps.
func (self *desktopSidecar) handle() any {
	if daemon := self.host.GetDaemon(); daemon != nil {
		return daemon
	}
	return nil
}

func (self *desktopSidecar) shell() *sdk.SidecarShellViewController { return self.host.GetShell() }

func (self *desktopSidecar) sidecar() *sdk.Sidecar {
	return self.host.GetSidecar(self.host.GetSnapshot().SessionId)
}

func (self *desktopSidecar) snapshot() any { return self.host.GetSnapshot() }

func (self *desktopSidecar) foreground(on bool) { self.host.SetForeground(on) }

func (self *desktopSidecar) signingOut() {
	self.host.BeginSignOut()
	self.host.SetDevice(nil)
}

func (self *desktopSidecar) signedOut() { self.host.SignedOut() }

func (self *desktopSidecar) close() error { return closeDesktop(self.host) }

func closeDesktop(host *sdk.SidecarDesktopHost) error {
	closed := make(resultCallback, 1)
	host.Close(closed)
	select {
	case <-closed:
	case <-time.After(30 * time.Second):
		return errors.New("the app's host has not closed")
	}
	if !sdk.CloseSidecarInApp(sdk.SidecarInAppCloseMillis) {
		return errors.New("the app's daemon has not ended")
	}
	return nil
}

func (self *app) DesktopHostChanged() {
	self.ShellChanged()
	go self.signOutIfAsked()
}

// The host asks once for each sign-out: another device or the server ended the sign-in, or the network is gone for the person.
// linux MainWindow.cpp: signOutAsked_
func (self *app) signOutIfAsked() {
	self.signInLock.Lock()
	defer self.signInLock.Unlock()
	asked := self.desktop.GetSnapshot().SignOutId
	if asked == 0 || asked == self.signOutAsked {
		return
	}
	self.signOutAsked = asked
	self.stateLock.Lock()
	running, _ := self.running.(*desktopSidecar)
	self.stateLock.Unlock()
	if running == nil {
		self.desktop.SignedOut()
		return
	}
	// the server's own answer says nothing where the server ended the sign-in
	if err := self.endSignIn(); err != nil {
		fmt.Fprintln(os.Stderr, "the sign-out that the host asked for:", err)
	}
	self.ended.end(running.networkId)
}

// Waits until the sign-out that follows a deletion is done, and says what the sign-in page says of it.
func (self *app) awaitDeletedSignOut() (*sdk.SidecarResult, error) {
	for end := time.Now().Add(callTimeout); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		self.stateLock.Lock()
		running := self.running
		self.stateLock.Unlock()
		if running == nil {
			notice := self.desktop.GetSnapshot().SignOutNoticeId
			return &sdk.SidecarResult{Ok: notice == sdk.SidecarSignOutNoticeNone, Code: notice}, nil
		}
	}
	return nil, errors.New("the app isn't signed out after the deletion")
}

// The listener that a page takes for the end of a Team: the desktops give none, since their host hears of it.
func (self *app) teamListener(wants reflect.Type) reflect.Value {
	if self.desktop != nil {
		return reflect.Zero(wants)
	}
	return reflect.ValueOf(self.ended)
}
