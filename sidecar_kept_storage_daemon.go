//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_kept_storage_daemon.go -- the storage that a computer keeps beside the one in use, whose sidecar ur daemon runs
// (ur storage kept). The group opens from the SidecarDaemon, since a computer that isn't paired keeps some too, and asks on
// a session of its own. Nothing here is another person's: whoever signs out in the app takes this computer out of the
// network (sidecar_daemon_sign_out.go).

import (
	"context"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarControlMethodStorageKept       = "storage.kept"
	sidecarControlMethodStorageKeptDelete = "storage.kept.delete"
)

// storage.kept's reply.
type sidecarControlStorageKept struct {
	Kept []*sidecar.SidecarKeptStorage `json:"kept"`
}

type sidecarControlStorageKeptParams struct {
	Key string `json:"key"`
}

// The core's errors that a refused deletion can carry.
var sidecarKeptStorageDaemonErrs = []error{
	sidecar.ErrSidecarNoKeptStorage, sidecar.ErrSidecarKeptStorageShared, sidecar.ErrSidecarKeptStorageUnread, sidecar.ErrSidecarStoreLocked,
	sidecar.ErrSidecarNoIdentity, sidecar.ErrSidecarErasePending, sidecar.ErrSidecarActMode,
}

// Sidecar.OpenKeptStorageViewController for this computer. Close it with the page; it ends with the SidecarDaemon too.
func (self *SidecarDaemon) OpenKeptStorageViewController() *SidecarKeptStorageViewController {
	return openSidecarKeptStorageViewController(self.ctx, &sidecarDaemonKeptStorageSource{hold: self})
}

type sidecarDaemonKeptStorageSource struct {
	hold *SidecarDaemon
}

func (self *sidecarDaemonKeptStorageSource) call(ctx context.Context, method string, params any, confirmed bool, reply any) error {
	identity, reason := self.hold.identity()
	if reason != "" {
		return sidecar.ErrSidecarNoIdentity
	}
	owner, backend, err := self.hold.open(identity)
	if err != nil {
		return err
	}
	defer owner.Close()
	session := newSidecarRemoteSession(backend)
	defer session.close()
	return sidecarRemoteKnown(session.call(ctx, method, params, confirmed, reply), sidecarKeptStorageDaemonErrs...)
}

// See sidecarKeptStorageSource.
func (self *sidecarDaemonKeptStorageSource) kept(ctx context.Context) ([]*sidecarKeptStorageRead, error) {
	// the page asks by itself, which is no use of the keychain
	ctx = sidecarQuiet(ctx)
	reply, status := &sidecarControlStorageKept{}, &sidecarControlStatus{}
	if err := self.call(ctx, sidecarControlMethodStorageKept, struct{}{}, false, reply); err != nil {
		return nil, err
	}
	reads := []*sidecarKeptStorageRead{}
	if len(reply.Kept) == 0 {
		return reads, nil
	}
	if err := self.call(ctx, sidecarControlMethodStatus, struct{}{}, false, status); err != nil {
		return nil, err
	}
	setAside := map[string]bool{}
	for i := range status.Networks {
		for _, device := range status.Networks[i].KeptDevices {
			if device != nil && device.SidecarId != nil {
				setAside[device.SidecarId.String()] = device.SetAside
			}
		}
	}
	for _, kept := range reply.Kept {
		if kept == nil || kept.Key == "" {
			continue
		}
		read := &sidecarKeptStorageRead{
			key: kept.Key, reasonId: string(kept.Reason), keptAtMillis: kept.KeptAtMs, byteCount: kept.ByteCount, canUse: kept.CanUse, canDelete: true,
		}
		if kept.OldSidecarId != (sidecar.Id{}) {
			read.oldSidecarId = kept.OldSidecarId.String()
			read.setAside = setAside[read.oldSidecarId]
		}
		reads = append(reads, read)
	}
	return reads, nil
}

// See sidecarKeptStorageSource.
func (self *sidecarDaemonKeptStorageSource) remove(ctx context.Context, key string) (*SidecarResult, error) {
	err := self.call(ctx, sidecarControlMethodStorageKeptDelete, &sidecarControlStorageKeptParams{Key: key}, true, nil)
	return newSidecarSignOutResult(err), nil
}
