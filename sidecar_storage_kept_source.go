//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_kept_source.go -- what this device keeps, from its core or from the daemon that has it (sidecar's
// storage_acts.go and daemon_storage.go).

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods and what they carry of it, which a phone's and a page's core lack.
const (
	sidecarMethodStorageStatus      = "storage.status"
	sidecarMethodStorageKeepOffline = "storage.keep_offline"
)

type sidecarStorageKeptWireParams struct {
	Network string      `json:"network,omitempty"`
	RepoId  *sidecar.Id `json:"repo_id,omitempty"`
	Keep    *bool       `json:"keep,omitempty"`
}

type sidecarStorageKeptWireReply struct {
	NotOpen     string       `json:"not_open,omitempty"`
	KeptOffline []sidecar.Id `json:"kept_offline,omitempty"`
	Refusal     *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"refusal,omitempty"`
}

// See sidecarStorageKeptSource.
type sidecarStorageKeptCoreSource struct {
	owner *Sidecar
}

// Why the storage isn't open, as the daemon says it (sidecar's daemonStorageNotOpen).
func sidecarStorageNotOpenOf(err error) string {
	switch {
	case err == nil:
		return SidecarStorageNotOpenNone
	case errors.Is(err, sidecar.ErrStorageUnsupported):
		return SidecarStorageNotOpenUnsupported
	case errors.Is(err, sidecar.ErrStorageHeld):
		return SidecarStorageNotOpenHeld
	case errors.Is(err, sidecar.ErrStorageDiskFull):
		return SidecarStorageNotOpenDiskFull
	case errors.Is(err, sidecar.ErrStorageStoreUnreachable):
		return SidecarStorageNotOpenUnreachable
	}
	return SidecarStorageNotOpenFailed
}

// A daemon's code as the page knows it. A newer one may have others.
func sidecarStorageNotOpenOfCode(code string) string {
	switch code {
	case SidecarStorageNotOpenNone, SidecarStorageNotOpenUnsupported, SidecarStorageNotOpenHeld, SidecarStorageNotOpenDiskFull, SidecarStorageNotOpenUnreachable:
		return code
	}
	return SidecarStorageNotOpenFailed
}

func (self *sidecarStorageKeptCoreSource) kept(ctx context.Context) (*sidecarStorageKept, error) {
	kept := &sidecarStorageKept{offline: map[string]bool{}}
	repoIds := []sidecar.Id{}
	switch here, remote := self.owner.viewBackends(); {
	case here != nil:
		kept.notOpenId = sidecarStorageNotOpenOf(here.StorageOpenError())
		// a cache that can't be read keeps nothing that the page could promise
		repoIds, _ = here.StorageKeptOffline()
	case remote != nil:
		reply, err := sidecarDaemonCall[sidecarStorageKeptWireReply](ctx, remote, sidecarMethodStorageStatus, false, func(network string) any {
			return &sidecarStorageKeptWireParams{Network: network}
		})
		if err != nil {
			return nil, err
		}
		kept.notOpenId, repoIds = sidecarStorageNotOpenOfCode(reply.NotOpen), reply.KeptOffline
	default:
		return nil, errSidecarViewUnavailable
	}
	for _, repoId := range repoIds {
		kept.offline[repoId.String()] = true
	}
	return kept, nil
}

func (self *sidecarStorageKeptCoreSource) keepOffline(ctx context.Context, key string, keep bool) (*SidecarResult, error) {
	repoId, err := sidecar.ParseId(key)
	if err != nil {
		return nil, err
	}
	switch here, remote := self.owner.viewBackends(); {
	case here != nil:
		var refusal *sidecar.StorageRefusalError
		if err := here.SetStorageKeepOffline(repoId, keep); errors.As(err, &refusal) {
			return &SidecarResult{Code: refusal.Code, Message: refusal.Message}, nil
		} else if err != nil {
			return nil, err
		}
		return &SidecarResult{Ok: true}, nil
	case remote != nil:
		reply, err := sidecarDaemonCall[sidecarStorageKeptWireReply](ctx, remote, sidecarMethodStorageKeepOffline, false, func(network string) any {
			return &sidecarStorageKeptWireParams{Network: network, RepoId: &repoId, Keep: &keep}
		})
		if err != nil {
			return nil, err
		}
		if reply.Refusal != nil {
			return &SidecarResult{Code: reply.Refusal.Code, Message: reply.Refusal.Message}, nil
		}
		return &SidecarResult{Ok: true}, nil
	}
	return nil, errSidecarViewUnavailable
}
