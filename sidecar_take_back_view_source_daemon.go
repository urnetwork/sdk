//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_take_back_view_source_daemon.go -- the way back to a kept device on a computer whose sidecar ur daemon runs. It
// opens from the SidecarDaemon, since none need be attached for it: the new device may still wait to be paired. The act is
// the hold's own (sidecar_keys_lost_daemon.go), so its next look attaches to the device that is back.

import (
	"context"
	"time"

	"github.com/urnetwork/sidecar"
)

// Sidecar.OpenTakeBackViewController for the person this hold is signed in as. Close it with the page; it ends with the
// hold too.
func (self *SidecarDaemon) OpenTakeBackViewController() *SidecarTakeBackViewController {
	return newSidecarTakeBackViewController(self.ctx, &sidecarTakeBackDaemonSource{hold: self}, newSidecarAccountRowsMember(self.api))
}

type sidecarTakeBackDaemonSource struct {
	hold *SidecarDaemon
}

// See sidecarTakeBackSource. Only the person whose devices they are is told.
func (self *sidecarTakeBackDaemonSource) kept(ctx context.Context) (*sidecarTakeBackRead, error) {
	identity, reason := self.hold.identity()
	if reason != "" {
		return nil, &sidecarReadError{state: SidecarReadUnavailable, id: reason}
	}
	owner, backend, err := self.hold.open(identity)
	if err != nil {
		return nil, err
	}
	defer owner.Close()
	// the page asks by itself, which is no use of the keychain
	ctx = sidecarQuiet(ctx)
	status, err := backend.refreshStatus(ctx)
	if err != nil {
		return nil, err
	}
	row := status.networkOf(newId(identity.networkId).String())
	if row == nil || len(row.KeptDevices) == 0 {
		return nil, nil
	}
	if enrollment, read := owner.readEnrollmentIn(ctx); !read || enrollment.MemberId != identity.memberId.String() {
		return nil, &sidecarReadError{state: SidecarReadUnavailable, id: SidecarErrorOtherMember}
	}
	read := &sidecarTakeBackRead{
		refusalId: sidecarDaemonTakeBackRefusal(row.TakeBackState),
		nextTryIn: time.Duration(status.PassRetryAfterMs) * time.Millisecond,
	}
	for _, device := range row.KeptDevices {
		if device != nil && device.SidecarId != nil {
			read.devices = append(read.devices, sidecarTakeBackDevice{
				id: sidecar.Id(device.SidecarId.id), atMillis: device.RetainedAtMillis,
				codeOpens: device.CodeOpens, passOpens: device.PassOpens, opens: device.Opens,
			})
		}
	}
	if storage, err := (&sidecarStorageRemoteBackend{remote: backend}).status(ctx); err == nil {
		read.staysSince = sidecarStorageIsHere(storage)
	}
	return read, nil
}

// See sidecarTakeBackSource. It goes on where the page closed.
func (self *sidecarTakeBackDaemonSource) takeBack(ctx context.Context, secret *sidecarTakeBackSecret) *SidecarResult {
	answers := make(sidecarKeysLostAnswer, 1)
	// the hold clears its own copy
	self.hold.takeBackStartOver(secret.clone(), answers)
	select {
	case result := <-answers:
		return result
	case <-ctx.Done():
		return nil
	}
}

// See sidecarTakeBackSource.
func (self *sidecarTakeBackDaemonSource) watch(changed func()) Sub {
	return self.hold.AddListener(sidecarTakeBackDaemonChanges(changed))
}

type sidecarTakeBackDaemonChanges func()

func (self sidecarTakeBackDaemonChanges) OnSidecarDaemonChanged() { self() }
