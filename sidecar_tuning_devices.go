//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_tuning_devices.go -- the person's other computers as the tuning's pages
// offer them: the devices of the harnesses screen, whose rules for who may open
// one hold here too.

import (
	"cmp"
	"context"
	"slices"
	"strings"
)

type sidecarTuningDevicesAnswer struct {
	devices  []*SidecarTuningDevice
	deniedBy string
}

type sidecarTuningDevices interface {
	// by their names
	list(ctx context.Context) (*sidecarTuningDevicesAnswer, error)
	// calls changed, on any goroutine, when they may have changed
	watch(changed func()) Sub
	// the tunings of the one with this key
	source(deviceKey string) sidecarTuningSource
}

type sidecarTuningHarnesses struct {
	owner     *Sidecar
	own       *sidecarTuningBackend
	harnesses sidecarHarnessesSource
}

func newSidecarTuningDevices(owner *Sidecar, own *sidecarTuningBackend) *sidecarTuningHarnesses {
	return &sidecarTuningHarnesses{owner: owner, own: own, harnesses: newSidecarHarnessesSource(owner, own.signedIn)}
}

func (self *sidecarTuningHarnesses) list(ctx context.Context) (*sidecarTuningDevicesAnswer, error) {
	listed, err := self.harnesses.list(ctx)
	if err != nil {
		return nil, err
	}
	return sidecarTuningDevicesOf(listed), nil
}

func sidecarTuningDevicesOf(listed *sidecarHarnessesAnswer) *sidecarTuningDevicesAnswer {
	answer := &sidecarTuningDevicesAnswer{deniedBy: listed.devicesDeniedBy}
	for _, row := range listed.rows {
		if row.Kind == SidecarHarnessDevice {
			answer.devices = append(answer.devices, &SidecarTuningDevice{Key: row.Key, Name: row.Name, Status: row.Status, DeniedBy: row.DeniedBy})
		}
	}
	slices.SortFunc(answer.devices, func(a *SidecarTuningDevice, b *SidecarTuningDevice) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.Key, b.Key))
	})
	return answer
}

func (self *sidecarTuningHarnesses) watch(changed func()) Sub {
	return self.harnesses.watch(changed)
}

func (self *sidecarTuningHarnesses) source(deviceKey string) sidecarTuningSource {
	return newSidecarTuningThere(self.own, deviceKey, func() (*sidecarHarnessCaller, error) {
		return self.owner.harnessCaller(self.own.signedIn)
	}, defaultSidecarTuningThereSettings())
}
