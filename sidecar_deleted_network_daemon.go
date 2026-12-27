//go:build !ios_extension && !js && !sidecar_http

package sdk

// sidecar_deleted_network_daemon.go -- the page of a deleted network on a computer where nobody is signed in any more,
// also after the app was quit: the daemon has the network's state, and an app runs or attaches to one only for a person who
// is signed in. The page starts the services in the app where this computer still has something of that network, and
// nothing else starts them. They stop once it is erased or the page is closed, unless somebody signed in meanwhile. An
// erase under way goes on first.

import (
	"context"
	"sync"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The page for the app's sign-in screen: networkId is the network whose sign-in ended because it was deleted, which the app
// keeps for its next starts, with kindId and networkName as Sidecar.OpenDeletedNetworkViewController takes them. It shows
// nothing where nothing of that network is here. It ends with its Close, or with this SidecarDaemon's.
func (self *SidecarDaemon) OpenDeletedNetworkViewController(networkId string, kindId string, networkName string) *SidecarDeletedNetworkViewController {
	id, err := connect.ParseId(networkId)
	if err != nil {
		return newSidecarDeletedNetworkViewController(self.ctx, sidecarNoDeletedSource{})
	}
	// an erase under way outlives the page and this SidecarDaemon: source.end closes the Sidecar
	owner, backend, err := self.openIn(context.WithoutCancel(self.ctx), sidecarDaemonIdentity{sidecarPerson: sidecarPerson{networkId: id}})
	if err != nil {
		return newSidecarDeletedNetworkViewController(self.ctx, sidecarNoDeletedSource{})
	}
	source := &sidecarDaemonDeletedSource{
		sidecarOwnDeletedSource: newSidecarOwnDeletedSource(owner, kindId, networkName), daemon: self, backend: backend, networkId: id,
	}
	// the page needs no keychain, and a deleted network's opens no more
	page := newSidecarDeletedNetworkViewController(context.WithValue(self.ctx, sidecarViewUserKey{}, nil), source)
	context.AfterFunc(page.ctx, source.leave)
	owner.followRemote(backend)
	return page
}

// The page of a daemon that nothing of the network can be asked of.
type sidecarNoDeletedSource struct{}

// See sidecarDeletedNetworkSource.
func (self sidecarNoDeletedSource) networks() []sidecarDeletedNetwork { return nil }

// See sidecarDeletedNetworkSource.
func (self sidecarNoDeletedSource) unsaved(ctx context.Context, id string) (*sidecarUnsavedSessions, error) {
	return nil, errSidecarNoSidecar
}

// See sidecarDeletedNetworkSource.
func (self sidecarNoDeletedSource) erase(id string, done func(err error)) {
	go done(errSidecarNoDeletedNetwork)
}

// See sidecarDeletedNetworkSource.
func (self sidecarNoDeletedSource) listen(changed func()) (stop func()) { return func() {} }

type sidecarDaemonDeletedSource struct {
	*sidecarOwnDeletedSource
	daemon    *SidecarDaemon
	backend   *sidecarRemoteBackend
	networkId connect.Id

	// startServices is once at a time
	startLock sync.Mutex

	leaveLock sync.Mutex
	erasing   bool
	left      bool
}

// See sidecarDeletedNetworkSource. The page is shown, so the services have to be there.
func (self *sidecarDaemonDeletedSource) listen(changed func()) (stop func()) {
	go connect.HandleError(self.startServices)
	return self.sidecarOwnDeletedSource.listen(changed)
}

// Runs the services in the app where nobody is signed in and something of the network is here. What can't start shows
// nothing, and the page asks again when it is shown again.
func (self *sidecarDaemonDeletedSource) startServices() {
	self.startLock.Lock()
	defer self.startLock.Unlock()
	daemon := self.daemon
	if !daemon.settings.InApp || daemon.settings.NoStart || !daemon.host.hasInApp() || daemon.host.isInApp() || !self.isSignedOut() || self.hasLeft() {
		return
	}
	if kept, err := daemon.host.keepsNetwork(daemon.instance(), sidecar.Id(self.networkId)); err != nil || !kept {
		return
	}
	func() {
		ctx, cancel := context.WithTimeout(self.owner.ctx, daemon.tuning.StartTimeout)
		defer cancel()
		// another daemon than the app's own answers just as well
		if _, err := daemon.startInApp(ctx); err == nil {
			// it was asked while nothing ran, and the next time is a while off
			self.backend.refresh(ctx)
		}
	}()
	if self.hasLeft() {
		self.stopServices()
	}
}

// See sidecarDeletedNetworkSource.
func (self *sidecarDaemonDeletedSource) erase(id string, done func(err error)) {
	func() {
		self.leaveLock.Lock()
		defer self.leaveLock.Unlock()
		self.erasing = true
	}()
	self.sidecarOwnDeletedSource.erase(id, func(err error) {
		left := func() bool {
			self.leaveLock.Lock()
			defer self.leaveLock.Unlock()
			self.erasing = false
			return self.left
		}()
		if err == nil {
			err = eraseSidecarKeptPurchases(self.daemon.localState, []sidecar.Id{sidecar.Id(self.networkId)})
		}
		done(err)
		if left {
			self.end()
		} else if err == nil {
			self.stopServices()
		}
	})
}

// The page was closed.
func (self *sidecarDaemonDeletedSource) leave() {
	erasing := func() bool {
		self.leaveLock.Lock()
		defer self.leaveLock.Unlock()
		self.left = true
		return self.erasing
	}()
	if !erasing {
		self.end()
	}
}

func (self *sidecarDaemonDeletedSource) end() {
	self.owner.Close()
	self.stopServices()
}

// The services in the app are for whoever is signed in, and for this page.
func (self *sidecarDaemonDeletedSource) stopServices() {
	if self.isSignedOut() {
		self.daemon.stopInApp()
	}
}

func (self *sidecarDaemonDeletedSource) isSignedOut() bool {
	return self.daemon.person() == sidecarPerson{}
}

func (self *sidecarDaemonDeletedSource) hasLeft() bool {
	self.leaveLock.Lock()
	defer self.leaveLock.Unlock()
	return self.left
}
