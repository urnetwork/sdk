//go:build !ios_extension && !js && !sidecar_http

// "Keep running in the background" (§18.4's desktop rows; owner decision 1098): a desktop app's switch in Settings, off at
// first, by which this computer's daemon starts when the person signs in to it, from the app's own ur, and stays. The
// daemon keeps it, since a sandboxed app may not (sidecar's cli/app_daemon_sign_in.go), so it is read and set while the
// SidecarDaemon is attached. It says nothing of the app's own "Launch URnetwork on system startup".

package sdk

import (
	"context"
)

// SidecarDaemonSnapshot.Background.
const (
	// No switch: a phone, an app that came with no ur (the App Store's, an AppImage, a Flatpak), or a computer with no
	// service manager. Also before the daemon was first asked.
	SidecarDaemonBackgroundNone = ""
	SidecarDaemonBackgroundOff  = "off"
	SidecarDaemonBackgroundOn   = "on"
	// The person's own ur keeps the daemon running, by `ur install-daemon`. The app shows it on and changes nothing.
	SidecarDaemonBackgroundOwnUr = "own_ur"
)

// SidecarDaemonSnapshot.BackgroundError.
const (
	// This computer indexes the network's mail and files, which needs the daemon: that is turned off first.
	SidecarDaemonBackgroundErrorIndexer = "indexer"
	SidecarDaemonBackgroundErrorFailed  = "failed"
)

// SidecarDaemonSnapshot.Busy during SetBackground.
const SidecarDaemonActionBackground = "background"

// The daemon's methods, their params and their reply.
const (
	sidecarControlMethodBackground    = "daemon.background"
	sidecarControlMethodBackgroundSet = "daemon.background.set"
)

type sidecarDaemonBackgroundParams struct {
	AppUr string `json:"app_ur"`
	On    bool   `json:"on,omitempty"`
}

type sidecarDaemonBackgroundReply struct {
	State   string `json:"state"`
	Refusal string `json:"refusal"`
}

// Turns the switch on or off, as the person pressed it. Only while State is ready, Busy is "" and Background is the
// other of on and off; the snapshot's Background moves once the daemon has done it, and BackgroundError says why it did
// not. No running work is touched either way.
func (self *SidecarDaemon) SetBackground(on bool) {
	from, to := SidecarDaemonBackgroundOn, SidecarDaemonBackgroundOff
	if on {
		from, to = to, from
	}
	var attached *sidecarDaemonAttached
	begun := self.change(func(snapshot *SidecarDaemonSnapshot) bool {
		person := self.person()
		if snapshot.State != SidecarDaemonStateReady || snapshot.Busy != "" || snapshot.Background != from ||
			self.attached == nil || self.attached.identity.sidecarPerson != person {
			return false
		}
		attached = self.attached
		self.actionPerson = person
		snapshot.Busy, snapshot.BackgroundError = SidecarDaemonActionBackground, ""
		return true
	})
	if !begun {
		return
	}
	go func() {
		reply, err := traceWithReturnError(func() (*sidecarDaemonBackgroundReply, error) {
			path, _ := self.host.findUr(self.settings.UrPath)
			reply := &sidecarDaemonBackgroundReply{}
			err := attached.backend.call(self.ctx, sidecarControlMethodBackgroundSet, &sidecarDaemonBackgroundParams{AppUr: path, On: on}, true, reply)
			return reply, err
		})
		self.change(func(snapshot *SidecarDaemonSnapshot) bool {
			snapshot.Busy = ""
			if self.attached != attached {
				// another hold, maybe another person's
				return true
			}
			if err != nil {
				snapshot.BackgroundError = SidecarDaemonBackgroundErrorFailed
				return true
			}
			snapshot.Background = sidecarDaemonBackgroundOf(reply.State)
			switch {
			case snapshot.Background == to:
			case reply.Refusal == SidecarDaemonBackgroundErrorIndexer:
				snapshot.BackgroundError = SidecarDaemonBackgroundErrorIndexer
			default:
				snapshot.BackgroundError = SidecarDaemonBackgroundErrorFailed
			}
			return true
		})
		self.lookNow()
	}()
}

// The switch as the daemon at backend has it for this app, nil where it does not say.
func (self *SidecarDaemon) lookBackground(ctx context.Context, backend *sidecarRemoteBackend) *string {
	background := SidecarDaemonBackgroundNone
	path, _ := self.host.findUr(self.settings.UrPath)
	if path == "" {
		return &background
	}
	reply := &sidecarDaemonBackgroundReply{}
	if err := backend.call(ctx, sidecarControlMethodBackground, &sidecarDaemonBackgroundParams{AppUr: path}, false, reply); err != nil {
		return nil
	}
	background = sidecarDaemonBackgroundOf(reply.State)
	return &background
}

// A state this app knows.
func sidecarDaemonBackgroundOf(state string) string {
	switch state {
	case SidecarDaemonBackgroundOff, SidecarDaemonBackgroundOn, SidecarDaemonBackgroundOwnUr:
		return state
	}
	return SidecarDaemonBackgroundNone
}
