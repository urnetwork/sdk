//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_view_device_names.go -- the names of the member's devices as a screen last read them. While the storage moves
// the list can't be read, and what fails then says which device it waits for.

import (
	"sync/atomic"
)

// The names one Sidecar holds, of the enrollment they were read under. Replaced whole by each list that is read, and by
// nothing else: an app needs no name before it showed one.
type sidecarDeviceNameStore struct {
	owner *Sidecar
	held  atomic.Pointer[sidecarHeldDeviceNames]
}

// Immutable.
type sidecarHeldDeviceNames struct {
	enrollment sidecarViewEnrollment
	// by the device's id
	names map[string]string
}

func newSidecarDeviceNameStore(owner *Sidecar) *sidecarDeviceNameStore {
	return &sidecarDeviceNameStore{owner: owner}
}

// What read answers, whose names are held then. An answer that came as another enrollment began is held for neither.
func (self *sidecarDeviceNameStore) reading(read func() ([]*SidecarDevice, error)) ([]*SidecarDevice, error) {
	if self == nil {
		return read()
	}
	before, enrolled := sidecarViewEnrollmentOf(self.owner)
	devices, err := read()
	if err != nil || !enrolled {
		return devices, err
	}
	enrollment, enrolled := sidecarViewEnrollmentOf(self.owner)
	if !enrolled || !before.is(&enrollment) {
		return devices, nil
	}
	names := map[string]string{}
	for _, device := range devices {
		if device != nil && device.SidecarId != nil && device.Name != "" {
			names[device.SidecarId.String()] = device.Name
		}
	}
	self.held.Store(&sidecarHeldDeviceNames{enrollment: enrollment, names: names})
	return devices, nil
}

// The name of the member's device deviceId; "" for one that isn't held, and once another enrollment began. From memory.
func (self *sidecarDeviceNameStore) nameOf(deviceId string) string {
	held := self.held.Load()
	if held == nil {
		return ""
	}
	enrollment, enrolled := sidecarViewEnrollmentOf(self.owner)
	if !enrolled || !held.enrollment.is(&enrollment) {
		return ""
	}
	return held.names[deviceId]
}
