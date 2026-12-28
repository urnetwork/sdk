//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_this_name.go -- "Storage full on" for the device that holds the store itself. The network's config names a
// device only once an admin gave it a name, so until then this device takes the one that the account's list has for it.

import (
	"context"
	"sync"
)

// Safe for concurrent use. The zero value names nothing.
type sidecarThisName struct {
	stateLock sync.Mutex
	api       *Api
	name      string
}

// Whose list names this device.
func (self *sidecarThisName) readFrom(api *Api) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.api != api {
		self.api, self.name = api, ""
	}
}

// status with this device's name where it needs one, asked for once. The status stands without it where the list gives no
// answer.
func (self *sidecarThisName) read(ctx context.Context, status *SidecarStorageStatus) *SidecarStorageStatus {
	named := self.put(status)
	if !sidecarStorageFullUnnamed(named) {
		return named
	}
	self.stateLock.Lock()
	api := self.api
	self.stateLock.Unlock()
	if api == nil {
		return status
	}
	self.keep(api, sidecarAccountDeviceName(ctx, api))
	return self.put(status)
}

func (self *sidecarThisName) keep(api *Api, name string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.api == api {
		self.name = name
	}
}

// status with the name that was read, asking nothing. The status itself is not changed: others may hold it.
func (self *sidecarThisName) put(status *SidecarStorageStatus) *SidecarStorageStatus {
	self.stateLock.Lock()
	name := self.name
	self.stateLock.Unlock()
	if name == "" || !sidecarStorageFullUnnamed(status) {
		return status
	}
	named := *status
	named.Holder = name
	return &named
}

func sidecarStorageFullUnnamed(status *SidecarStorageStatus) bool {
	return status != nil && status.Full && status.HolderThis && status.Holder == ""
}
