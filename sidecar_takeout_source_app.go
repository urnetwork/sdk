//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_takeout_source_app.go -- where an app's readable copy goes, and who asked for the person's yes.
//
//	phone    the core is the app's own. ZIP files in the folder that the person picked, through SetStorageFolders' seam. The
//	         app asks for the device's unlock right before the call
//	Mac      the same with a core of the app's own, but a folder of files, by its path
//	computer the daemon has the core, also one that runs in the app: it opens the folder by its path, and asks for the
//	         computer's unlock itself (sidecar's daemon_takeout.go)

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The largest ZIP file of a phone's copy.
const sidecarTakeoutPhonePartByteCount = 1000 * 1000 * 1000

// See sidecarTakeoutSource.
func (self *sidecarTakeoutCoreSource) host() sidecarTakeoutHost {
	host := sidecarTakeoutHost{appUnlocks: self.here() != nil}
	if mobileRuntime() {
		host.partByteCount = sidecarTakeoutPhonePartByteCount
	}
	return host
}

// The core opens the place again after a restart.
func (self *sidecarTakeoutCoreSource) canGoOn(copy *sidecar.TakeoutCopy) bool {
	return true
}

// Nothing of a copy waits for an app.
func (self *sidecarTakeoutCoreSource) cancelled() {}

func (self *sidecarTakeoutCoreSource) followFiles(ctx context.Context, changed func()) {}

func (self *sidecarTakeoutCoreSource) waiting() *SidecarTakeoutFile {
	return nil
}

func (self *sidecarTakeoutCoreSource) saved(key string) {}

func (self *sidecarTakeoutCoreSource) placeOf(takeout *sidecar.Takeout, dir string, name string) (*sidecar.TakeoutPlace, error) {
	partByteCount := self.host().partByteCount
	if partByteCount == 0 {
		place, err := takeout.DirPlace(dir)
		if err != nil {
			return nil, sidecarTakeoutRefusalOf(err)
		}
		return place, nil
	}
	folder, err := self.owner.pickedStorageFolder(dir)
	if err != nil {
		return nil, &sidecarTakeoutRefusal{id: SidecarTakeoutErrorFolder}
	}
	return &sidecar.TakeoutPlace{Folder: folder, Id: dir, Name: name, ArchiveByteCount: partByteCount}, nil
}

// The app asked for the unlock right before, or has none to ask for.
func (self *sidecarTakeoutCoreSource) consent(ctx context.Context, takeout *sidecar.Takeout, ask *sidecarTakeoutAsk, goesOn bool) (sidecar.TakeoutConsent, error) {
	if ask.cannotUnlock {
		return sidecarTakeoutTyped(ask.word)
	}
	return sidecar.TakeoutConsentUnlock, nil
}

// Asks the daemon that has the member's core. paramsOf makes the params for the network that it is paired with.
func (self *sidecarTakeoutCoreSource) call(ctx context.Context, method string, confirmed bool, paramsOf func(network string) any) (*sidecar.DaemonTakeoutReply, error) {
	_, remote := self.owner.viewBackends()
	if remote == nil {
		return nil, errSidecarViewUnavailable
	}
	reply, err := sidecarDaemonCall[sidecar.DaemonTakeoutReply](ctx, remote, method, confirmed, paramsOf)
	switch {
	case sidecarGitMissing(err):
		// a daemon of an earlier version
		return nil, errSidecarViewNotBuilt()
	case err != nil:
		if self.owner.GetState() == sidecarRemoteStateOffline {
			return nil, &sidecarReadError{offline: true, cause: err}
		}
		return nil, err
	case reply == nil:
		return nil, errors.New("takeout: the daemon answered nothing")
	case reply.Refusal == sidecar.TakeoutProblemWord:
		return nil, errSidecarTakeoutAsksWord
	case reply.Refusal == sidecar.TakeoutProblemUnlock && reply.UnlockReason != "":
		id, known := sidecarUnlockIds[string(reply.UnlockReason)]
		if !known {
			id = SidecarUnlockFailed
		}
		return nil, &sidecarTakeoutRefusal{id: id}
	case reply.Refusal != sidecar.TakeoutProblemNone:
		return nil, &sidecarTakeoutRefusal{id: sidecarTakeoutErrorOfProblem(reply.Refusal)}
	}
	return reply, nil
}

func sidecarTakeoutParams(network string) any {
	return &sidecar.DaemonTakeoutParams{Network: network}
}

func (self *sidecarTakeoutCoreSource) remoteStanding(ctx context.Context) (*sidecar.TakeoutStanding, error) {
	reply, err := self.call(ctx, sidecar.DaemonMethodTakeoutStatus, false, sidecarTakeoutParams)
	if err != nil {
		return nil, err
	}
	return reply.Takeout, nil
}

func (self *sidecarTakeoutCoreSource) remoteMeasure(ctx context.Context) error {
	_, err := self.call(ctx, sidecar.DaemonMethodTakeoutMeasure, false, sidecarTakeoutParams)
	return err
}

func (self *sidecarTakeoutCoreSource) remoteRoom(ctx context.Context, ask *sidecarTakeoutAsk) (*sidecar.TakeoutRoom, error) {
	reply, err := self.call(ctx, sidecar.DaemonMethodTakeoutRoom, true, func(network string) any {
		return &sidecar.DaemonTakeoutPlaceParams{Network: network, Dir: ask.place, Logins: ask.logins}
	})
	if err != nil {
		return nil, err
	}
	if reply.Room == nil {
		return nil, errors.New("takeout: the daemon answered no room")
	}
	return reply.Room, nil
}

// The computer asks for the person's unlock before the daemon answers.
func (self *sidecarTakeoutCoreSource) remoteBegin(ctx context.Context, ask *sidecarTakeoutAsk) error {
	_, err := self.call(ctx, sidecar.DaemonMethodTakeoutStart, true, func(network string) any {
		return &sidecar.DaemonTakeoutStartParams{Network: network, Dir: ask.place, Logins: ask.logins, Word: ask.word}
	})
	return err
}

func (self *sidecarTakeoutCoreSource) remoteGoOn(ctx context.Context, ask *sidecarTakeoutAsk) error {
	_, err := self.call(ctx, sidecar.DaemonMethodTakeoutGoOn, true, func(network string) any {
		return &sidecar.DaemonTakeoutStartParams{Network: network, Dir: ask.place, Word: ask.word}
	})
	return err
}

func (self *sidecarTakeoutCoreSource) remoteCancel(ctx context.Context) error {
	_, err := self.call(ctx, sidecar.DaemonMethodTakeoutCancel, true, sidecarTakeoutParams)
	return err
}

func (self *sidecarTakeoutCoreSource) remoteClear(ctx context.Context, stopped bool) error {
	method := sidecar.DaemonMethodTakeoutClearDone
	if stopped {
		method = sidecar.DaemonMethodTakeoutClearStopped
	}
	_, err := self.call(ctx, method, true, sidecarTakeoutParams)
	return err
}
