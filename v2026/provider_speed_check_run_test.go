//go:build !ios_extension

package sdk

import (
	"context"
	"sync"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// A device whose exits read like a remote device's right after the app opens
// with the connection up: no read before the test starts, then the last read,
// which still holds an earlier pass, finished, then the test's own pass. It
// has no runs (a device process too old to have them), so its passes carry
// none.
type testingEarlierPassDevice struct {
	stateLock sync.Mutex
	// the reads after the test starts, the last one repeating
	reads     [][]*Exit
	readIndex int
	testing   bool
	locations []*ConnectedProviderLocation
}

func (self *testingEarlierPassDevice) TestConnectedProviders() int32 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.testing = true
	return int32(len(self.locations))
}

func (self *testingEarlierPassDevice) TestConnectedProvidersRun(runId int64) int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.testing = true
	// a pass with no run
	return 0
}

func (self *testingEarlierPassDevice) StopTestingConnectedProviders() bool {
	return true
}

func (self *testingEarlierPassDevice) GetExits() *ExitList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	exits := NewExitList()
	if !self.testing {
		// nothing read yet
		return exits
	}
	exits.addAll(self.reads[min(self.readIndex, len(self.reads)-1)]...)
	self.readIndex += 1
	return exits
}

func (self *testingEarlierPassDevice) GetConnectedProviderLocations() *ConnectedProviderLocationList {
	locations := NewConnectedProviderLocationList()
	locations.addAll(self.locations...)
	return locations
}

func (self *testingEarlierPassDevice) AddConnectedProviderLocationChangeListener(listener ConnectedProviderLocationChangeListener) Sub {
	return newSub(func() {})
}

func (self *testingEarlierPassDevice) GetConnectEnabled() bool {
	return true
}

func (self *testingEarlierPassDevice) AddConnectChangeListener(listener ConnectChangeListener) Sub {
	return newSub(func() {})
}

func (self *testingEarlierPassDevice) GetPerformanceProfile() *PerformanceProfile {
	return nil
}

func (self *testingEarlierPassDevice) RemoveConnectedProvider(clientId *Id) {}

// A test takes only its own pass's results (owner, 2026-12-09: "Fix it
// properly"). Right after the app opens with the connection up, or right
// after a stop, a remote device's last read of the exits still holds an
// earlier pass, finished: the test took it for its own and ended at once with
// that pass's results. Here the device has no runs, so the test knows its
// pass only by its start after the test's and by seeing it run: the earlier
// pass, never seen running, is not taken.
func TestProviderSpeedCheckIgnoresAnEarlierPassInTheLastRead(t *testing.T) {
	a, b := NewId(), NewId()
	earlier := testingCompleted([]*Exit{
		testingProgressExit(a, 100, ProviderSpeedStateDone, 20, 1_000_000),
		testingProgressExit(b, 100, ProviderSpeedStateDone, 21, 1_000_000),
	}, 150)
	device := &testingEarlierPassDevice{
		reads: [][]*Exit{
			earlier,
			{
				testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0),
				testingProgressExit(b, 200, ProviderSpeedStateTestingLatency, 0, 0),
			},
			testingCompleted([]*Exit{
				testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000),
				testingProgressExit(b, 200, ProviderSpeedStateDone, 31, 6_000_000),
			}, 300),
		},
	}
	for _, providerId := range []*Id{a, b} {
		device.locations = append(device.locations, &ConnectedProviderLocation{ClientId: providerId, Country: "Somewhere"})
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()

	vc.TestConnectedProviders()
	testingSpeedCheckCompletes(t, vc, listener)
	speeds := map[connect.Id]int64{}
	for _, row := range vc.GetResults().getAll() {
		speeds[row.ClientId.toConnectId()] = row.SpeedBytesPerSecond
	}
	if speeds[a.toConnectId()] != 5_000_000 || speeds[b.toConnectId()] != 6_000_000 {
		t.Fatalf("the test ended with speeds %v: the earlier pass's, not its own", speeds)
	}
	// it saw its own pass run before it ended
	sawRunning := false
	for _, state := range listener.states(a) {
		sawRunning = sawRunning || state == ProviderSpeedStateTestingLatency
	}
	if !sawRunning {
		t.Fatalf("a's states %v: the test never showed its own pass running", listener.states(a))
	}
}
