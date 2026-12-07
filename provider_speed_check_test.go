//go:build !ios_extension

package sdk

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

func testingSpeedExit(providerId *Id, testedMillis int64, latencyMillis float64, goodput int64) *Exit {
	exit := &Exit{
		ProviderClientId:      providerId,
		GoodputBytesPerSecond: goodput,
	}
	if 0 < testedMillis {
		exit.TestedMillis = testedMillis
		exit.TestSampleCount = 5
		exit.TestLatencyMillis = latencyMillis
	}
	return exit
}

func testingResultIds(results []*ProviderSpeedResult) []string {
	ids := []string{}
	for _, result := range results {
		ids = append(ids, result.ClientId.String())
	}
	return ids
}

// Slow is relative to the set: a latency over twice the median, or a speed
// under half the median. A provider with nothing measured is never slow, and
// the rows follow the provider list's order.
func TestProviderSpeedResultsJudgeAgainstTheSet(t *testing.T) {
	settings := defaultProviderSpeedCheckSettings()
	a, b, c, d, e := NewId(), NewId(), NewId(), NewId(), NewId()
	const baseline = 1000
	exits := []*Exit{
		testingSpeedExit(a, 2000, 40, 4_000_000),
		testingSpeedExit(b, 2000, 50, 5_000_000),
		// the latency is over twice the median (47.5)
		testingSpeedExit(c, 2000, 120, 6_000_000),
		// the speed is under half the median (4.5 MB/s)
		testingSpeedExit(d, 2000, 45, 1_000_000),
		// tested before this pass, and idle: nothing measured
		testingSpeedExit(e, 900, 900, 0),
		// a bare exit with no provider is no row
		{TestedMillis: 2000, TestSampleCount: 5, TestLatencyMillis: 5000},
	}
	locations := []*ConnectedProviderLocation{
		{ClientId: e, CountryCode: "aa", City: "City E"},
		{ClientId: d},
		{ClientId: c},
		{ClientId: b},
		{ClientId: a},
	}
	results := providerSpeedResults(exits, baseline, locations, settings)
	if ids := testingResultIds(results); !slices.Equal(ids, []string{e.String(), d.String(), c.String(), b.String(), a.String()}) {
		t.Fatalf("rows out of the list's order: %v", ids)
	}
	slow := map[string]bool{}
	for _, result := range results {
		slow[result.ClientId.String()] = result.Slow
	}
	if !slow[c.String()] || !slow[d.String()] || slow[a.String()] || slow[b.String()] || slow[e.String()] {
		t.Fatalf("slow %v", slow)
	}
	if row := results[0]; row.HasLatency || row.HasSpeed || row.CountryCode != "aa" || row.City != "City E" {
		t.Fatalf("the unmeasured row %+v", row)
	}
	if row := results[2]; !row.HasLatency || row.LatencyMillis != 120 || !row.HasSpeed || row.SpeedBytesPerSecond != 6_000_000 {
		t.Fatalf("a measured row %+v", row)
	}
}

// Removing takes the slowest first and keeps at least the fewest providers.
func TestSlowProvidersRemovalKeepsTheFewest(t *testing.T) {
	settings := defaultProviderSpeedCheckSettings()
	a, b, c, d, e := NewId(), NewId(), NewId(), NewId(), NewId()
	exits := []*Exit{
		testingSpeedExit(a, 2000, 40, 0),
		testingSpeedExit(b, 2000, 50, 0),
		testingSpeedExit(c, 2000, 400, 0),
		testingSpeedExit(d, 2000, 300, 0),
		testingSpeedExit(e, 2000, 60, 0),
	}
	results := providerSpeedResults(exits, 1000, nil, settings)
	// the median is 60: c (400) and d (300) are slow, c the slowest
	if ids := slowProvidersToRemove(results, 2, settings); len(ids) != 2 || ids[0].Cmp(c) != 0 || ids[1].Cmp(d) != 0 {
		t.Fatalf("removed %v", ids)
	}
	if ids := slowProvidersToRemove(results, 4, settings); len(ids) != 1 || ids[0].Cmp(c) != 0 {
		t.Fatalf("with four kept, removed %v", ids)
	}
	if ids := slowProvidersToRemove(results, 5, settings); len(ids) != 0 {
		t.Fatalf("with all kept, removed %v", ids)
	}
	// Fixed IP's one exit is never removed
	fixed := providerSpeedResults([]*Exit{testingSpeedExit(a, 2000, 900, 0)}, 1000, nil, settings)
	if ids := slowProvidersToRemove(fixed, speedCheckMinKeep(&PerformanceProfile{
		WindowType: WindowTypeQuality, WindowSize: &WindowSizeSettings{WindowSizeMin: 1, WindowSizeMax: 1},
	}), settings); len(ids) != 0 {
		t.Fatalf("removed the fixed exit: %v", ids)
	}
}

// The fewest kept: Web and Streaming's minimum window, else the default.
func TestSpeedCheckMinKeep(t *testing.T) {
	cases := []struct {
		profile *PerformanceProfile
		want    int
	}{
		{profile: nil, want: 2},
		{profile: DefaultPerformanceProfile(), want: 2},
		{profile: &PerformanceProfile{WindowType: WindowTypeSpeed, WindowSize: &WindowSizeSettings{WindowSizeMin: 3, WindowSizeMax: 6}}, want: 3},
		{profile: &PerformanceProfile{WindowType: WindowTypeQuality, WindowSize: &WindowSizeSettings{WindowSizeMin: 0, WindowSizeMax: 6}}, want: 1},
	}
	for _, c := range cases {
		if got := speedCheckMinKeep(c.profile); got != c.want {
			t.Errorf("%+v: %d, want %d", c.profile, got, c.want)
		}
	}
}

// A device whose pass completes on the n-th read of its exits.
type testingSpeedCheckDevice struct {
	stateLock     sync.Mutex
	exits         []*Exit
	tested        []*Exit
	readsToFinish int
	reads         int
	removed       []*Id
	testCount     int32
	profile       *PerformanceProfile
}

func (self *testingSpeedCheckDevice) TestConnectedProviders() int32 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.reads = 0
	return self.testCount
}

func (self *testingSpeedCheckDevice) GetExits() *ExitList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.reads += 1
	exits := NewExitList()
	if self.readsToFinish <= self.reads && self.tested != nil {
		exits.addAll(self.tested...)
	} else {
		exits.addAll(self.exits...)
	}
	return exits
}

func (self *testingSpeedCheckDevice) GetConnectedProviderLocations() *ConnectedProviderLocationList {
	return NewConnectedProviderLocationList()
}

func (self *testingSpeedCheckDevice) GetPerformanceProfile() *PerformanceProfile {
	return self.profile
}

func (self *testingSpeedCheckDevice) RemoveConnectedProvider(clientId *Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removed = append(self.removed, clientId)
}

type testingSpeedCheckListener struct {
	changes chan struct{}
}

func (self *testingSpeedCheckListener) ProviderSpeedCheckChanged() {
	select {
	case self.changes <- struct{}{}:
	default:
	}
}

// A test runs until the device's pass reports newer results, then shows the
// rows; removing the slow providers asks the device to remove them.
func TestProviderSpeedCheckViewControllerRunsATest(t *testing.T) {
	a, b, c := NewId(), NewId(), NewId()
	device := &testingSpeedCheckDevice{
		exits: []*Exit{
			testingSpeedExit(a, 500, 10, 0),
			testingSpeedExit(b, 500, 10, 0),
			testingSpeedExit(c, 500, 10, 0),
		},
		tested: []*Exit{
			testingSpeedExit(a, 2000, 40, 0),
			testingSpeedExit(b, 2000, 50, 0),
			testingSpeedExit(c, 2000, 400, 0),
		},
		readsToFinish: 3,
		testCount:     3,
		profile:       &PerformanceProfile{WindowType: WindowTypeQuality, WindowSize: &WindowSizeSettings{WindowSizeMin: 2, WindowSizeMax: 4}},
	}
	settings := defaultProviderSpeedCheckSettings()
	settings.PollInterval = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := &ProviderSpeedCheckViewController{
		ctx:       ctx,
		cancel:    cancel,
		device:    device,
		settings:  settings,
		listeners: connect.NewCallbackList[ProviderSpeedCheckListener](),
	}
	listener := &testingSpeedCheckListener{changes: make(chan struct{}, 1)}
	sub := vc.AddListener(listener)
	defer sub.Close()

	vc.TestConnectedProviders()
	deadline := time.After(10 * time.Second)
	for vc.GetRunning() || !vc.GetTested() {
		select {
		case <-listener.changes:
		case <-deadline:
			t.Fatal("the test did not complete")
		}
	}
	results := vc.GetResults().getAll()
	if len(results) != 3 || !vc.GetHasSlowProviders() {
		t.Fatalf("rows %v", testingResultIds(results))
	}
	if removed := vc.RemoveSlowProviders(); removed != 1 {
		t.Fatalf("removed %d", removed)
	}
	device.stateLock.Lock()
	defer device.stateLock.Unlock()
	if len(device.removed) != 1 || device.removed[0].Cmp(c) != 0 {
		t.Fatalf("the device was asked to remove %v", device.removed)
	}
	if vc.GetHasSlowProviders() || vc.GetResults().Len() != 2 {
		t.Fatal("the removed row stayed")
	}
}

// With no connection a test completes at once with no rows.
func TestProviderSpeedCheckWithNoConnection(t *testing.T) {
	device := &testingSpeedCheckDevice{testCount: 0}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := &ProviderSpeedCheckViewController{
		ctx: ctx, cancel: cancel, device: device,
		settings: defaultProviderSpeedCheckSettings(), listeners: connect.NewCallbackList[ProviderSpeedCheckListener](),
	}
	vc.TestConnectedProviders()
	if vc.GetRunning() || !vc.GetTested() || vc.GetResults().Len() != 0 {
		t.Fatal("a test with no connection did not complete empty")
	}
}

// The device keeps one pass at a time and puts its results on each exit of
// the measured provider.
func TestDeviceSpeedCheckAnnotatesTheExits(t *testing.T) {
	speedCheck := newDeviceSpeedCheck(defaultDeviceSpeedCheckSettings())
	if !speedCheck.start() || speedCheck.start() {
		t.Fatal("a second pass started while one runs")
	}
	provider := connect.NewId()
	other := connect.NewId()
	measuredTime := time.UnixMilli(1_700_000_000_000)
	speedCheck.finish([]*connect.ExitMeasurement{
		{ProviderClientId: provider, SampleCount: 4, LostCount: 1, LatencyMillis: 33, JitterMillis: 2},
	}, map[connect.Id]float64{provider: 2_500_000.5}, measuredTime)
	exits := NewExitList()
	exits.Add(&Exit{ProviderClientId: newId(provider)})
	exits.Add(&Exit{ProviderClientId: newId(other)})
	exits.Add(&Exit{})
	speedCheck.annotate(exits)
	measured := exits.Get(0)
	if measured.TestedMillis != measuredTime.UnixMilli() || measured.TestSampleCount != 4 ||
		measured.TestLostCount != 1 || measured.TestLatencyMillis != 33 || measured.TestJitterMillis != 2 ||
		measured.TestSpeedBytesPerSecond != 2_500_000 {
		t.Fatalf("measured exit %+v", measured)
	}
	if exits.Get(1).TestedMillis != 0 || exits.Get(2).TestedMillis != 0 {
		t.Fatal("an exit of another provider took the measurement")
	}
	if !speedCheck.start() {
		t.Fatal("a finished pass left the next one blocked")
	}
}

// The exit's speed fields cross the device rpc.
func TestExitRpcCarriesTheSpeedFields(t *testing.T) {
	exit := &Exit{
		ClientId: NewId(), ProviderClientId: NewId(),
		RttMillis: 21.5, HasRtt: true, JitterMillis: 3.25, HasJitter: true, GoodputBytesPerSecond: 1234567,
		TestedMillis: 1_700_000_000_000, TestSampleCount: 5, TestLostCount: 1, TestLatencyMillis: 33.5, TestJitterMillis: 2.5,
	}
	got := newExitRpc(exit).toExit()
	if got.ProviderClientId == nil || got.ProviderClientId.Cmp(exit.ProviderClientId) != 0 ||
		got.RttMillis != exit.RttMillis || !got.HasRtt || got.JitterMillis != exit.JitterMillis || !got.HasJitter ||
		got.GoodputBytesPerSecond != exit.GoodputBytesPerSecond || got.TestedMillis != exit.TestedMillis ||
		got.TestSampleCount != exit.TestSampleCount || got.TestLostCount != exit.TestLostCount ||
		got.TestLatencyMillis != exit.TestLatencyMillis || got.TestJitterMillis != exit.TestJitterMillis {
		t.Fatalf("crossed as %+v", got)
	}
	if bare := (&Exit{}); newExitRpc(bare).toExit().ProviderClientId != nil {
		t.Fatal("no provider crossed as the zero id")
	}
}

// The test's download is a provider's speed, over the goodput connect
// measured from its traffic; without one the goodput stands.
func TestProviderSpeedPrefersTheTestDownload(t *testing.T) {
	settings := defaultProviderSpeedCheckSettings()
	downloaded, idle := NewId(), NewId()
	exits := []*Exit{
		{ProviderClientId: downloaded, TestedMillis: 2000, TestSampleCount: 5, TestLatencyMillis: 30,
			TestSpeedBytesPerSecond: 9_000_000, GoodputBytesPerSecond: 1_000},
		{ProviderClientId: idle, TestedMillis: 2000, TestSampleCount: 5, TestLatencyMillis: 30,
			GoodputBytesPerSecond: 3_000_000},
	}
	results := providerSpeedResults(exits, 1000, nil, settings)
	if results[0].SpeedBytesPerSecond != 9_000_000 || !results[0].HasSpeed {
		t.Fatalf("the download did not stand: %+v", results[0])
	}
	if results[1].SpeedBytesPerSecond != 3_000_000 || !results[1].HasSpeed {
		t.Fatalf("the goodput did not stand without a download: %+v", results[1])
	}
	// a download from before the test is not this test's
	stale := []*Exit{{ProviderClientId: downloaded, TestedMillis: 900, TestSpeedBytesPerSecond: 9_000_000}}
	if result := providerSpeedResults(stale, 1000, nil, settings)[0]; result.HasSpeed {
		t.Fatalf("an earlier test's download was taken: %+v", result)
	}
}

// Once any provider has a download, only downloads compare: a provider whose
// download did not measure is not slow for the little it carried, and is
// still slow for its latency.
func TestProviderSpeedComparesDownloadsOnly(t *testing.T) {
	settings := defaultProviderSpeedCheckSettings()
	a, b, c, d := NewId(), NewId(), NewId(), NewId()
	exits := []*Exit{
		{ProviderClientId: a, TestedMillis: 2000, TestSampleCount: 5, TestLatencyMillis: 30, TestSpeedBytesPerSecond: 5_000_000},
		{ProviderClientId: b, TestedMillis: 2000, TestSampleCount: 5, TestLatencyMillis: 32, TestSpeedBytesPerSecond: 6_000_000},
		// carried little, never downloaded
		{ProviderClientId: c, TestedMillis: 2000, TestSampleCount: 5, TestLatencyMillis: 31, GoodputBytesPerSecond: 50_000},
		// never downloaded, far away
		{ProviderClientId: d, TestedMillis: 2000, TestSampleCount: 5, TestLatencyMillis: 400, GoodputBytesPerSecond: 50_000},
	}
	results := providerSpeedResults(exits, 1000, nil, settings)
	slow := map[connect.Id]bool{}
	for _, result := range results {
		slow[result.ClientId.toConnectId()] = result.Slow
	}
	if slow[a.toConnectId()] || slow[b.toConnectId()] || slow[c.toConnectId()] || !slow[d.toConnectId()] {
		t.Fatalf("slow %v", slow)
	}
	if !results[2].HasSpeed || results[2].SpeedBytesPerSecond != 50_000 {
		t.Fatalf("the goodput is not shown: %+v", results[2])
	}
	removed := slowProvidersToRemove(results, 1, settings)
	if len(removed) != 1 || removed[0].toConnectId() != d.toConnectId() {
		t.Fatalf("removed %v", removed)
	}
}
