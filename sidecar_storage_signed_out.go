//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_signed_out.go -- Account > Storage on a device that is out of
// its network and still keeps the network's storage
// (SidecarStorageApartSignedOut): it was removed, or our servers refuse it, as
// once another device went on with its storage. What was saved only there is on no other
// device, so the person can still export it. The page has where the storage is,
// ApartId and the export, and nothing else of the network: every other page stays
// SidecarReadNotAllowed there, and this one opens for the same person's sign-in
// alone.

import (
	"context"
	"errors"
)

var errSidecarStorageSignedOut = errors.New("this device was signed out of the network: its storage can be exported, and nothing else")

// Whose page of the storage opens for api, and what it reads: source, or on a
// removed device no more of it than the storage that it keeps.
func (self *Sidecar) storageViewOf(api *Api, source sidecarStorageViewSource) (sidecarViewMember, sidecarStorageViewSource) {
	if removed := newSidecarViewRemovedMember(self, api); removed.current() {
		return removed, &sidecarSignedOutStorageSource{sidecarStorageViewSource: source}
	}
	return newSidecarViewMember(self, api), source
}

// A removed device's part of the source it wraps: following it, reading it again
// and the export are the source's own.
type sidecarSignedOutStorageSource struct {
	sidecarStorageViewSource
}

// The storage that this device keeps, once it was read; not allowed where it
// keeps none.
func (self *sidecarSignedOutStorageSource) reading() (*sidecarStorageReading, error) {
	read, err := self.sidecarStorageViewSource.reading()
	if read == nil || read.status == nil {
		return nil, err
	}
	status := read.status
	if status.Apart != SidecarStorageApartSignedOut {
		return nil, &sidecarReadError{state: SidecarReadNotAllowed}
	}
	return &sidecarStorageReading{
		status: &SidecarStorageStatus{
			Mode: status.Mode, Holder: status.Holder, HolderThis: status.HolderThis, StoreByteCount: status.StoreByteCount, Apart: status.Apart,
		},
		export:    read.export,
		exportDir: read.exportDir,
		signedOut: true,
	}, err
}

func (self *sidecarSignedOutStorageSource) owns(ctx context.Context) (bool, error) {
	return false, nil
}

func (self *sidecarSignedOutStorageSource) setCap(ctx context.Context, partId string, byteCount int64) (*SidecarResult, error) {
	return nil, errSidecarStorageSignedOut
}

func (self *sidecarSignedOutStorageSource) setBackup(ctx context.Context, on bool) (*SidecarResult, error) {
	return nil, errSidecarStorageSignedOut
}

func (self *sidecarSignedOutStorageSource) repositories(ctx context.Context) (*sidecarStorageRepositoriesReading, error) {
	return nil, &sidecarReadError{state: SidecarReadNotAllowed}
}

func (self *sidecarSignedOutStorageSource) makeRepository(ctx context.Context, name string, forTeam bool) (*SidecarStorageRepositoryAnswer, error) {
	return nil, errSidecarStorageSignedOut
}

func (self *sidecarSignedOutStorageSource) kept(ctx context.Context) (*sidecarStorageKept, error) {
	return &sidecarStorageKept{}, nil
}

func (self *sidecarSignedOutStorageSource) keepOffline(ctx context.Context, key string, keep bool) (*SidecarResult, error) {
	return nil, errSidecarStorageSignedOut
}
