//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_answer_devices.go -- the names of the devices to answer an agent's request on, where this one can't (§16.6).

import (
	"cmp"
	"slices"

	"github.com/urnetwork/sidecar"
)

// How many devices are named at most, and how many before "or another of your devices" where there are more.
const (
	sidecarAnswerDevicesMaxCount  = 3
	sidecarAnswerDevicesMoreCount = 2
)

// The devices to name for a request. The zero value is not known: then no device is named. Immutable.
type sidecarAnswerDevices struct {
	names []string
	// there are others beside those named
	more bool
}

func (self sidecarAnswerDevices) equal(other sidecarAnswerDevices) bool {
	return self.more == other.more && slices.Equal(self.names, other.names)
}

func (self sidecarAnswerDevices) list() *StringList {
	names := NewStringList()
	names.addAll(self.names...)
	return names
}

// The member's devices that can answer a request that requesterId filed. Without this device, without the one that asks,
// which would need a presence key for its own request, and without any that the groups let go of, since it hears of no
// request. The core does not know when a device was last there, so the one added last comes first, and nothing says that
// a device is on.
func sidecarAnswerDevicesOf(devices []*SidecarDevice, requesterId *Id) sidecarAnswerDevices {
	able := slices.DeleteFunc(slices.Clone(devices), func(device *SidecarDevice) bool {
		return device == nil || !device.CanApprove || device.This || device.State != SidecarDeviceLive ||
			requesterId != nil && device.SidecarId != nil && device.SidecarId.id == requesterId.id
	})
	slices.SortStableFunc(able, func(a *SidecarDevice, b *SidecarDevice) int {
		return cmp.Compare(b.AdmittedMillis, a.AdmittedMillis)
	})
	names := []string{}
	for _, device := range able {
		if name := sidecarAskedLine(device.Name); name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if sidecarAnswerDevicesMaxCount < len(names) {
		return sidecarAnswerDevices{names: names[:sidecarAnswerDevicesMoreCount], more: true}
	}
	return sidecarAnswerDevices{names: names}
}

// The member's devices as the core lists them.
func sidecarDevicesOf(memberDevices []sidecar.MemberDevice) []*SidecarDevice {
	devices := []*SidecarDevice{}
	for _, memberDevice := range memberDevices {
		devices = append(devices, &SidecarDevice{
			SidecarId:        newId([16]byte(memberDevice.SidecarId)),
			Name:             memberDevice.Name,
			This:             memberDevice.This,
			ReadOnly:         memberDevice.ReadOnly,
			Ephemeral:        memberDevice.Ephemeral,
			CanApprove:       memberDevice.CanApprove,
			State:            memberDevice.State,
			RevokeReason:     memberDevice.RevokeReason,
			AdmittedMillis:   sidecarMillisOf(memberDevice.AdmittedAt),
			LastChangeMillis: sidecarMillisOf(memberDevice.LastChange),

			KeepsFilesFromMillis: sidecarMillisOf(memberDevice.KeepsFilesFrom),
			LetIn:                sidecarDeviceLetInOf(memberDevice.LetIn),
		})
	}
	return devices
}
