//go:build !ios_extension && !js && !sidecar_http

package sdk

import "context"

type sidecarDaemonLeftSource struct {
	// nil for none now
	daemon func(ctx context.Context) *SidecarDaemon
	// nil for a daemon alone, whose app opens another page for another sign-in
	host *SidecarDesktopHost
}

// The page of what earlier sign-ins left on this computer, for a Mac's sign-in form over ur. It ends with its Close, or with
// the daemon.
func (self *SidecarDaemon) OpenLeftDataViewController() *SidecarLeftDataViewController {
	return newSidecarLeftDataViewController(self.ctx, &sidecarDaemonLeftSource{daemon: func(context.Context) *SidecarDaemon { return self }})
}

// The same for the app's sign-in form. It ends with its Close, and may stay open over a change of the network space.
func (self *SidecarDesktopHost) OpenLeftDataViewController() *SidecarLeftDataViewController {
	return newSidecarLeftDataViewController(self.ctx, &sidecarDaemonLeftSource{host: self, daemon: func(ctx context.Context) *SidecarDaemon {
		quiets := make(chan *SidecarDaemon, 1)
		self.do(func() { quiets <- self.quiet })
		select {
		case <-ctx.Done():
			return nil
		case quiet := <-quiets:
			return quiet
		}
	}})
}

type sidecarDesktopLeftSeen struct {
	signedIn  bool
	erasing   bool
	deletedId string
}

func (self *sidecarDaemonLeftSource) follow(changed func()) Sub {
	if self.host == nil {
		return newSub(func() {})
	}
	seen := func() sidecarDesktopLeftSeen {
		now := self.host.GetSnapshot()
		return sidecarDesktopLeftSeen{signedIn: now.SignedIn, erasing: now.Erasing, deletedId: now.DeletedNetworkId}
	}
	return self.host.AddListener(sidecarDesktopHostChanged(sidecarOnceEachChange(seen(), seen, changed)))
}

type sidecarDesktopHostChanged func()

func (self sidecarDesktopHostChanged) DesktopHostChanged() { self() }

func (self *sidecarDaemonLeftSource) leftData(ctx context.Context) (*SidecarLeftData, error) {
	if daemon := self.daemon(ctx); daemon != nil {
		return daemon.leftData()
	}
	return newSidecarLeftData(), nil
}

func (self *sidecarDaemonLeftSource) eraseLeftData(ctx context.Context, ids *StringList) error {
	if daemon := self.daemon(ctx); daemon != nil {
		return daemon.eraseLeftData(ids)
	}
	return errSidecarLeftDataInUse
}
