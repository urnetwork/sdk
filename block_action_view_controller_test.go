package sdk

import (
	"context"
	"sync"
	"testing"

	"github.com/urnetwork/connect"
)

// a minimal local device for view controller tests.
// no destination or network is needed since the tests only exercise
// device state and listeners.
func testing_newViewControllerDevice(t testing.TB, ctx context.Context) (*DeviceLocal, error) {
	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		return nil, err
	}
	settings := DefaultDeviceLocalSettings()
	settings.DisableLogging = true
	settings.Verbose = false
	return newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", NewId(), settings, connect.NewId())
}

type testing_localOverrideAppIdsListener struct {
	stateLock sync.Mutex
	count     int
}

func (self *testing_localOverrideAppIdsListener) LocalOverrideAppIdsChanged() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.count += 1
}

func (self *testing_localOverrideAppIdsListener) getCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.count
}
