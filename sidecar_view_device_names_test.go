//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"errors"
	"testing"

	"github.com/urnetwork/connect"
)

// The names stay while the list can't be read, and go with the enrollment they were read under, also where that changed
// while the list was on its way.
func TestSidecarHoldsTheDeviceNamesOfItsEnrollment(t *testing.T) {
	networkId, err := ParseId(credentialTestNetworkId)
	if err != nil {
		t.Fatal(err)
	}
	backend := newSidecarRemoteBackend(t.Context(), func(context.Context) (sidecarControlChannel, error) {
		return nil, errors.New("no daemon answers")
	}, defaultSidecarRemoteSettings(), nil, nil)
	t.Cleanup(backend.close)
	say := func(state string, generation int64) {
		backend.stateLock.Lock()
		defer backend.stateLock.Unlock()
		backend.networkId = networkId
		backend.status.state, backend.status.generation = state, generation
	}
	names := newSidecarDeviceNameStore(&Sidecar{ctx: t.Context(), remote: backend})
	studioId, phoneId := NewId(), NewId()
	list := func(devices ...*SidecarDevice) func() ([]*SidecarDevice, error) {
		return func() ([]*SidecarDevice, error) { return devices, nil }
	}
	studio, phone := &SidecarDevice{SidecarId: studioId, Name: "Studio"}, &SidecarDevice{SidecarId: phoneId, Name: "Phone"}

	say(sidecarRemoteStateOnline, 1)
	connect.AssertEqual(t, "", names.nameOf(studioId.String()))
	devices, err := names.reading(list(studio, phone, nil, &SidecarDevice{Name: "no id"}))
	connect.AssertEqual(t, true, err == nil && len(devices) == 4)
	connect.AssertEqual(t, "Studio", names.nameOf(studioId.String()))

	failure := errors.New("no store")
	say(sidecarRemoteStateOffline, 1)
	devices, err = names.reading(func() ([]*SidecarDevice, error) { return nil, failure })
	connect.AssertEqual(t, true, devices == nil && err == failure)
	connect.AssertEqual(t, "Studio", names.nameOf(studioId.String()))

	names.reading(list(phone))
	connect.AssertEqual(t, []string{"", "Phone"}, []string{names.nameOf(studioId.String()), names.nameOf(phoneId.String())})

	say(sidecarRemoteStateOnline, 2)
	connect.AssertEqual(t, "", names.nameOf(phoneId.String()))
	devices, err = names.reading(func() ([]*SidecarDevice, error) {
		say(sidecarRemoteStateOnline, 3)
		return []*SidecarDevice{studio}, nil
	})
	connect.AssertEqual(t, true, err == nil && len(devices) == 1)
	connect.AssertEqual(t, "", names.nameOf(studioId.String()))

	names.reading(list(studio))
	say(sidecarRemoteStateLocked, 3)
	connect.AssertEqual(t, "", names.nameOf(studioId.String()))
}
