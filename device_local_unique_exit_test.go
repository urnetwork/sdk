package sdk

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// One request the controller made of the fake platform, answered by the test.
type testingUniqueExitRequest struct {
	name string
	args *connect.ClientExitArgs
	// a rotation's idempotent operation
	operation *connect.IdempotentOperation
	answer    chan testingUniqueExitAnswer
}

type testingUniqueExitAnswer struct {
	result *connect.ClientExitResult
	err    error
}

// A platform whose every request waits for the test to answer it, so the
// controller's requests come one at a time in a fixed order.
type testingUniqueExitApi struct {
	requests chan *testingUniqueExitRequest
}

func newTestingUniqueExitApi() *testingUniqueExitApi {
	return &testingUniqueExitApi{requests: make(chan *testingUniqueExitRequest)}
}

func (self *testingUniqueExitApi) ask(ctx context.Context, name string, args *connect.ClientExitArgs, operation *connect.IdempotentOperation) (*connect.ClientExitResult, error) {
	request := &testingUniqueExitRequest{name: name, args: args, operation: operation, answer: make(chan testingUniqueExitAnswer, 1)}
	select {
	case self.requests <- request:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case answer := <-request.answer:
		return answer.result, answer.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (self *testingUniqueExitApi) setClientExit(ctx context.Context, args *connect.ClientExitArgs) (*connect.ClientExitResult, error) {
	return self.ask(ctx, "set", args, nil)
}

func (self *testingUniqueExitApi) getClientExit(ctx context.Context) (*connect.ClientExitResult, error) {
	return self.ask(ctx, "get", nil, nil)
}

func (self *testingUniqueExitApi) rotateClientExit(ctx context.Context, operation *connect.IdempotentOperation) (*connect.ClientExitResult, error) {
	return self.ask(ctx, "rotate", nil, operation)
}

func (self *testingUniqueExitApi) releaseClientExit(ctx context.Context) (*connect.ClientExitResult, error) {
	return self.ask(ctx, "release", nil, nil)
}

// Waits for the next request, which must be name, and answers it.
func (self *testingUniqueExitApi) expect(t *testing.T, name string, result *connect.ClientExitResult) *testingUniqueExitRequest {
	t.Helper()
	select {
	case request := <-self.requests:
		if request.name != name {
			t.Fatalf("the controller asked %s, want %s", request.name, name)
		}
		request.answer <- testingUniqueExitAnswer{result: result}
		return request
	case <-time.After(10 * time.Second):
		t.Fatalf("the controller did not ask %s", name)
		return nil
	}
}

type testingUniqueExitHeldStore struct {
	stateLock sync.Mutex
	held      bool
}

func (self *testingUniqueExitHeldStore) getUniqueExitHeld() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.held
}

func (self *testingUniqueExitHeldStore) setUniqueExitHeld(held bool) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.held = held
	return nil
}

// A controller over the fake platform, with the pin changes and statuses it
// reports.
type testingUniqueExit struct {
	controller *deviceUniqueExit
	api        *testingUniqueExitApi
	store      *testingUniqueExitHeldStore
	pinChanges chan struct{}

	stateLock sync.Mutex
	statuses  []string
	rotations []string
}

func newTestingUniqueExit(t *testing.T, pollInterval time.Duration, held bool) *testingUniqueExit {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	fixture := &testingUniqueExit{
		api:        newTestingUniqueExitApi(),
		store:      &testingUniqueExitHeldStore{held: held},
		pinChanges: make(chan struct{}, 16),
	}
	settings := defaultDeviceUniqueExitSettings()
	settings.PollInterval = pollInterval
	settings.MinPollInterval = pollInterval
	settings.RetryInterval = pollInterval
	fixture.controller = newDeviceUniqueExit(
		ctx,
		settings,
		fixture.api,
		fixture.store,
		func() {
			fixture.pinChanges <- struct{}{}
		},
		func(status string) func() {
			fixture.stateLock.Lock()
			defer fixture.stateLock.Unlock()
			fixture.statuses = append(fixture.statuses, status)
			return nil
		},
		func(rotationState string) func() {
			fixture.stateLock.Lock()
			defer fixture.stateLock.Unlock()
			fixture.rotations = append(fixture.rotations, rotationState)
			return nil
		},
	)
	return fixture
}

func (self *testingUniqueExit) expectPinChange(t *testing.T) {
	t.Helper()
	select {
	case <-self.pinChanges:
	case <-time.After(10 * time.Second):
		t.Fatal("the pin did not change")
	}
}

func (self *testingUniqueExit) status() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if len(self.statuses) == 0 {
		return ExitFilterStatusNone
	}
	return self.statuses[len(self.statuses)-1]
}

func testingClientExit(providerClientId connect.Id, state string) *connect.ClientExit {
	return &connect.ClientExit{
		ExitId:           connect.NewId(),
		ProviderClientId: providerClientId,
		State:            state,
		ReplaceMode:      uniqueExitReplaceAuto,
	}
}

func testingUniqueExitWant() uniqueExitWant {
	return uniqueExitWant{uniqueIp: true, enabled: true, locationId: connect.NewId()}
}

// Unique IP is on for a place, under a profile that asks for it, with the
// profile's exit class; a destination that names a provider keeps its exit.
func TestUniqueExitWantOfTheProfileAndTheDestination(t *testing.T) {
	locationId, locationGroupId, clientId := connect.NewId(), connect.NewId(), connect.NewId()
	profile := &PerformanceProfile{UniqueIp: true, ResidentialOnly: true}

	if want := uniqueExitWantOf(&PerformanceProfile{}, []*connect.ProviderSpec{{LocationId: &locationId}}); want != (uniqueExitWant{}) {
		t.Fatalf("off: %+v", want)
	}
	want := uniqueExitWantOf(profile, []*connect.ProviderSpec{{LocationId: &locationId}})
	if !want.uniqueIp || !want.enabled || want.locationId != locationId || want.exitClass != connect.ExitClassResidential {
		t.Fatalf("a location: %+v", want)
	}
	args := want.args()
	if args.LocationId == nil || *args.LocationId != locationId || args.LocationGroupId != nil ||
		args.ExitClass != connect.ExitClassResidential || args.Replace != "auto" {
		t.Fatalf("a location's args: %+v", args)
	}
	want = uniqueExitWantOf(&PerformanceProfile{UniqueIp: true}, []*connect.ProviderSpec{{LocationGroupId: &locationGroupId}})
	if !want.enabled || want.locationGroupId != locationGroupId || want.exitClass != "" {
		t.Fatalf("a group: %+v", want)
	}
	want = uniqueExitWantOf(profile, []*connect.ProviderSpec{{BestAvailable: true}})
	if args := want.args(); !want.enabled || args.LocationId != nil || args.LocationGroupId != nil {
		t.Fatalf("best available: %+v %+v", want, args)
	}
	// a provider by name, or no destination: on, with nothing to ask for
	for _, specs := range [][]*connect.ProviderSpec{{{ClientId: &clientId}}, {}} {
		if want := uniqueExitWantOf(profile, specs); !want.uniqueIp || want.enabled {
			t.Fatalf("%d specs: %+v", len(specs), want)
		}
	}
}

// The device connects through its exit's provider and keeps it in every
// state the platform reads, connects again when the provider changes, and is
// held until the first exit comes.
func TestUniqueExitPinsTheProviderInEveryState(t *testing.T) {
	fixture := newTestingUniqueExit(t, time.Millisecond, false)
	want := testingUniqueExitWant()
	fixture.controller.update(want)
	if pin := fixture.controller.pin(want); !pin.engaged || !pin.held() {
		t.Fatalf("before an exit: %+v", pin)
	}

	first, second := connect.NewId(), connect.NewId()
	request := fixture.api.expect(t, "set", &connect.ClientExitResult{Exit: testingClientExit(first, "assigned")})
	if request.args.LocationId == nil || *request.args.LocationId != want.locationId || request.args.Replace != "auto" {
		t.Fatalf("asked %+v", request.args)
	}
	fixture.expectPinChange(t)
	if pin := fixture.controller.pin(want); pin.providerClientId != first || pin.held() {
		t.Fatalf("assigned: %+v", pin)
	}
	specs := fixture.controller.pin(want).specs([]*connect.ProviderSpec{{LocationId: &want.locationId}})
	if len(specs) != 1 || specs[0].ClientId == nil || *specs[0].ClientId != first || specs[0].LocationId != nil {
		t.Fatalf("the connection's specs: %+v", specs)
	}
	if !fixture.store.getUniqueExitHeld() {
		t.Fatal("the exit was not marked")
	}

	fixture.api.expect(t, "get", &connect.ClientExitResult{Exit: testingClientExit(first, "replacing")})
	fixture.api.expect(t, "get", &connect.ClientExitResult{Exit: testingClientExit(second, "assigned")})
	fixture.expectPinChange(t)
	if pin := fixture.controller.pin(want); pin.providerClientId != second {
		t.Fatalf("moved: %+v", pin)
	}
	fixture.api.expect(t, "get", &connect.ClientExitResult{Exit: testingClientExit(second, "no_supply")})
	// the next read is asked once the no_supply answer is taken
	fixture.api.expect(t, "get", &connect.ClientExitResult{Exit: testingClientExit(second, "no_supply")})
	if pin := fixture.controller.pin(want); pin.providerClientId != second {
		t.Fatalf("no supply: %+v", pin)
	}
	if status := fixture.status(); status != ExitFilterStatusNoUniqueSupply {
		t.Fatalf("no supply status %q", status)
	}
	select {
	case <-fixture.pinChanges:
		t.Fatal("the pin changed without a new provider")
	default:
	}
}

// The platform keeps the exit beside a refusal, and the device stays on it and
// asks for its destination again; with no exit at all it is held.
func TestUniqueExitKeepsItsExitBesideARefusal(t *testing.T) {
	fixture := newTestingUniqueExit(t, time.Millisecond, false)
	want := testingUniqueExitWant()
	fixture.controller.update(want)
	held := connect.NewId()

	fixture.api.expect(t, "set", &connect.ClientExitResult{
		Exit:  testingClientExit(held, "assigned"),
		Error: &connect.ClientExitError{Message: "too often", RateLimited: true},
	})
	fixture.expectPinChange(t)
	fixture.api.expect(t, "set", &connect.ClientExitResult{
		Exit:  testingClientExit(held, "assigned"),
		Error: &connect.ClientExitError{Message: "none there", NoUniqueSupply: true},
	})
	if pin := fixture.controller.pin(want); pin.providerClientId != held {
		t.Fatalf("kept beside a refusal: %+v", pin)
	}
	fixture.api.expect(t, "set", &connect.ClientExitResult{
		Error: &connect.ClientExitError{Message: "none there", NoUniqueSupply: true},
	})
	fixture.expectPinChange(t)
	fixture.api.expect(t, "set", &connect.ClientExitResult{
		Error: &connect.ClientExitError{Message: "none there", NoUniqueSupply: true},
	})
	if pin := fixture.controller.pin(want); !pin.held() {
		t.Fatalf("without an exit: %+v", pin)
	}
	fixture.stateLock.Lock()
	statuses := slices.Clone(fixture.statuses)
	fixture.stateLock.Unlock()
	if !slices.Equal(statuses, []string{ExitFilterStatusUniqueRateLimited, ExitFilterStatusNoUniqueSupply}) {
		t.Fatalf("statuses %v", statuses)
	}
}

// Not on UR Pro: the device drops the pin, releases the exit and asks no more
// until its destination changes.
func TestUniqueExitUpgradeRequiredDropsThePinAndReleases(t *testing.T) {
	fixture := newTestingUniqueExit(t, time.Millisecond, false)
	want := testingUniqueExitWant()
	fixture.controller.update(want)
	fixture.api.expect(t, "set", &connect.ClientExitResult{
		Error: &connect.ClientExitError{Message: "pro", UpgradeRequired: true},
	})
	fixture.expectPinChange(t)
	fixture.api.expect(t, "release", &connect.ClientExitResult{})
	if pin := fixture.controller.pin(want); pin.engaged {
		t.Fatalf("refused: %+v", pin)
	}
	if status := fixture.status(); status != ExitFilterStatusUpgradeRequired {
		t.Fatalf("status %q", status)
	}
	if fixture.controller.rotate() {
		t.Fatal("a refused want rotated")
	}
	// the same want again asks nothing; another asks again
	fixture.controller.update(want)
	if fixture.controller.rotate() {
		t.Fatal("the refused want started over")
	}
	other := testingUniqueExitWant()
	fixture.controller.update(other)
	fixture.api.expect(t, "set", &connect.ClientExitResult{Exit: testingClientExit(connect.NewId(), "assigned")})
	if pin := fixture.controller.pin(other); !pin.engaged {
		t.Fatalf("another want: %+v", pin)
	}
}

// Unique IP off releases the exit; a mark from an earlier run is released by
// the first update, and a disconnect keeps the exit.
func TestUniqueExitOffReleases(t *testing.T) {
	marked := newTestingUniqueExit(t, time.Millisecond, true)
	marked.controller.update(uniqueExitWant{})
	marked.api.expect(t, "release", &connect.ClientExitResult{})
	for i := 0; marked.store.getUniqueExitHeld(); i += 1 {
		if 1000 <= i {
			t.Fatal("the mark outlived the release")
		}
		time.Sleep(time.Millisecond)
	}

	fixture := newTestingUniqueExit(t, time.Hour, false)
	// off with no mark: nothing to release, so the first request is the set
	fixture.controller.update(uniqueExitWant{})
	want := testingUniqueExitWant()
	fixture.controller.update(want)
	provider := connect.NewId()
	fixture.api.expect(t, "set", &connect.ClientExitResult{Exit: testingClientExit(provider, "assigned")})
	fixture.expectPinChange(t)

	// disconnected: the exit stays for the next connect
	idle := uniqueExitWant{uniqueIp: true}
	fixture.controller.update(idle)
	if pin := fixture.controller.pin(want); pin.providerClientId != provider {
		t.Fatalf("kept across a disconnect: %+v", pin)
	}
	fixture.controller.update(uniqueExitWant{})
	fixture.api.expect(t, "release", &connect.ClientExitResult{})
	if pin := fixture.controller.pin(want); pin.engaged && pin.providerClientId != (connect.Id{}) {
		t.Fatalf("off kept the exit: %+v", pin)
	}
}

// A rotation asks the platform at once and connects through the new exit.
func TestUniqueExitRotate(t *testing.T) {
	fixture := newTestingUniqueExit(t, time.Hour, false)
	if fixture.controller.rotate() {
		t.Fatal("rotated while off")
	}
	want := testingUniqueExitWant()
	fixture.controller.update(want)
	fixture.api.expect(t, "set", &connect.ClientExitResult{Exit: testingClientExit(connect.NewId(), "assigned")})
	fixture.expectPinChange(t)
	if !fixture.controller.rotate() {
		t.Fatal("did not rotate")
	}
	rotated := connect.NewId()
	fixture.api.expect(t, "rotate", &connect.ClientExitResult{Exit: testingClientExit(rotated, "assigned")})
	fixture.expectPinChange(t)
	if pin := fixture.controller.pin(want); pin.providerClientId != rotated {
		t.Fatalf("rotated: %+v", pin)
	}
}

// Unique IP's status stands over the exit filter's, and outlives a new
// connection's start over.
// Each rotate signal the loop takes is one rotation, sent as an idempotent
// operation of its own. A rotation that failed is never sent again: the loop
// reads the exit next, and only the next signal rotates again, under a new
// operation with a new key.
func TestUniqueExitRotationIsOneOperationPerSignal(t *testing.T) {
	fixture := newTestingUniqueExit(t, time.Hour, false)
	// read the exit at once after a failed request
	fixture.controller.settings.RetryInterval = time.Millisecond
	want := testingUniqueExitWant()
	providerClientId := connect.NewId()
	fixture.controller.update(want)
	fixture.api.expect(t, "set", &connect.ClientExitResult{Exit: testingClientExit(providerClientId, "assigned")})
	fixture.expectPinChange(t)

	if !fixture.controller.rotate() {
		t.Fatal("did not rotate")
	}
	var failed *testingUniqueExitRequest
	select {
	case failed = <-fixture.api.requests:
	case <-time.After(10 * time.Second):
		t.Fatal("the controller did not rotate")
	}
	if failed.name != "rotate" || failed.operation == nil {
		t.Fatalf("the controller asked %s with operation %v, want a rotation with its operation", failed.name, failed.operation)
	}
	failed.answer <- testingUniqueExitAnswer{err: errors.New("synthetic transport failure")}
	// the failed rotation is not sent again
	fixture.api.expect(t, "get", &connect.ClientExitResult{Exit: testingClientExit(providerClientId, "assigned")})

	if !fixture.controller.rotate() {
		t.Fatal("did not rotate again")
	}
	rotated := connect.NewId()
	next := fixture.api.expect(t, "rotate", &connect.ClientExitResult{Exit: testingClientExit(rotated, "assigned")})
	fixture.expectPinChange(t)
	if next.operation == nil || next.operation == failed.operation || next.operation.Key() == failed.operation.Key() {
		t.Fatal("the next rotation was sent under the failed rotation's operation")
	}
	if pin := fixture.controller.pin(want); pin.providerClientId != rotated {
		t.Fatalf("rotated: %+v", pin)
	}
}

func TestUniqueExitStatusStandsOverTheFilters(t *testing.T) {
	status := newDeviceLocalExitFilterStatus()
	generation, _ := status.reset(connect.ExitFilter{ExitClass: connect.ExitClassResidential})
	status.observe(generation, connect.ExitFilterObservation{
		Filter:          connect.ExitFilter{ExitClass: connect.ExitClassResidential},
		UpgradeRequired: true,
	}, nil)
	if got := status.get(); got != ExitFilterStatusUpgradeRequired {
		t.Fatalf("the filter's: %q", got)
	}
	status.setUniqueStatus(ExitFilterStatusNoUniqueSupply)
	if got := status.get(); got != ExitFilterStatusNoUniqueSupply {
		t.Fatalf("unique over the filter's: %q", got)
	}
	status.reset(connect.ExitFilter{})
	if got := status.get(); got != ExitFilterStatusNoUniqueSupply {
		t.Fatalf("after a start over: %q", got)
	}
	status.setUniqueStatus(ExitFilterStatusNone)
	if got := status.get(); got != ExitFilterStatusNone {
		t.Fatalf("cleared: %q", got)
	}
}

// Unique IP has no Fixed IP backup and no exit filter.
func TestUniqueIpProfileDropsTheBackupAndTheFilter(t *testing.T) {
	profile := &PerformanceProfile{
		WindowType:      WindowTypeQuality,
		WindowSize:      &WindowSizeSettings{WindowSizeMin: 1, WindowSizeMax: 1},
		ResidentialOnly: true,
		CarrierId:       "as64496",
		FixedIpBackup:   &FixedIpBackupSpec{LocationId: connect.NewId().String()},
	}
	if toConnectPerformanceProfile(profile).FixedIpBackup == nil || !deviceExitFilter(profile).IsSet() {
		t.Fatal("without Unique IP the backup and the filter apply")
	}
	unique := clonePerformanceProfile(profile)
	unique.UniqueIp = true
	if toConnectPerformanceProfile(unique).FixedIpBackup != nil || deviceExitFilter(unique).IsSet() {
		t.Fatal("Unique IP kept the backup or the filter")
	}
	if performanceProfilesEqual(profile, unique) || performanceProfileValuesEqual(profile, unique) {
		t.Fatal("Unique IP is not a change")
	}
	advanced := advancedProviderSettings{UniqueIp: true}
	if built := buildPerformanceProfile(WindowTypeAuto, false, false, true, advanced, defaultAdvancedProviderSettingsSettings()); !built.UniqueIp {
		t.Fatal("the built profile does not carry Unique IP")
	}
}

// A device with Unique IP connects held for its place, then through its
// exit's provider as a client-id destination, and back to its place when
// Unique IP goes off, which releases the exit.
func TestDeviceUniqueIpPinsTheConnection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	var specsLock sync.Mutex
	builtSpecs := [][]*connect.ProviderSpec{}
	settings := testDeviceLocalSettingsRpc()
	settings.EnableRpc = false
	settings.AllowProvider = false
	settings.DisableLogging = true
	settings.GeneratorFunc = func(specs []*connect.ProviderSpec) connect.MultiClientGenerator {
		specsLock.Lock()
		defer specsLock.Unlock()
		builtSpecs = append(builtSpecs, specs)
		return &rpcLeakTestGenerator{}
	}
	device, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", NewId(), settings, connect.NewId())
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	// no dns interception, so nothing races public resolvers
	upgradeMuxSettings := connect.DefaultUpgradeMuxSettings()
	upgradeMuxSettings.Dns = nil
	device.SetUpgradeMuxSettings(upgradeMuxSettings)
	api := newTestingUniqueExitApi()
	device.uniqueExit.api = api
	lastSpecs := func() []*connect.ProviderSpec {
		specsLock.Lock()
		defer specsLock.Unlock()
		if len(builtSpecs) == 0 {
			return nil
		}
		return builtSpecs[len(builtSpecs)-1]
	}
	fingerprint := func() string {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		return device.destinationSpecsFingerprint
	}
	waitFor := func(what string, condition func() bool) {
		t.Helper()
		for i := 0; !condition(); i += 1 {
			if 10000 <= i {
				t.Fatalf("%s did not happen", what)
			}
			time.Sleep(time.Millisecond)
		}
	}

	device.SetPerformanceProfile(&PerformanceProfile{WindowType: WindowTypeAuto, UniqueIp: true})
	locationId := NewId()
	device.SetConnectLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationId: locationId}})
	if !strings.HasSuffix(fingerprint(), uniqueExitHoldFingerprint) {
		t.Fatalf("not held before the exit: %q", fingerprint())
	}
	if specs := lastSpecs(); len(specs) != 1 || specs[0].LocationId == nil || *specs[0].LocationId != locationId.toConnectId() {
		t.Fatalf("held on %+v", specs)
	}

	provider := connect.NewId()
	request := api.expect(t, "set", &connect.ClientExitResult{Exit: testingClientExit(provider, "assigned")})
	if request.args.LocationId == nil || *request.args.LocationId != locationId.toConnectId() {
		t.Fatalf("asked for %+v", request.args)
	}
	waitFor("the pin", func() bool {
		specs := lastSpecs()
		return len(specs) == 1 && specs[0].ClientId != nil && *specs[0].ClientId == provider
	})
	if strings.HasSuffix(fingerprint(), uniqueExitHoldFingerprint) {
		t.Fatal("still held on the exit")
	}
	if location := device.GetConnectLocation(); location == nil || location.ConnectLocationId.LocationId == nil ||
		*location.ConnectLocationId.LocationId != *locationId {
		t.Fatalf("the connect location became %+v", location)
	}

	device.SetPerformanceProfile(&PerformanceProfile{WindowType: WindowTypeAuto})
	api.expect(t, "release", &connect.ClientExitResult{})
	waitFor("the place again", func() bool {
		specs := lastSpecs()
		return len(specs) == 1 && specs[0].LocationId != nil && specs[0].ClientId == nil &&
			!strings.HasSuffix(fingerprint(), uniqueExitHoldFingerprint)
	})
	if status := device.GetExitFilterStatus(); status != ExitFilterStatusNone {
		t.Fatalf("status %q", status)
	}
}

// A held connection's api generator gives no destination.
func TestDeviceUniqueIpHoldsTheApiGenerator(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings := testDeviceLocalSettingsRpc()
	settings.EnableRpc = false
	settings.AllowProvider = false
	settings.DisableLogging = true
	device, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", NewId(), settings, connect.NewId())
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	upgradeMuxSettings := connect.DefaultUpgradeMuxSettings()
	upgradeMuxSettings.Dns = nil
	device.SetUpgradeMuxSettings(upgradeMuxSettings)
	// the platform never answers: the device stays held
	device.uniqueExit.api = newTestingUniqueExitApi()

	device.SetPerformanceProfile(&PerformanceProfile{WindowType: WindowTypeAuto, UniqueIp: true})
	device.SetConnectLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}})
	device.stateLock.Lock()
	apiGenerator := device.apiMultiClientGenerator
	device.stateLock.Unlock()
	if apiGenerator == nil || !apiGenerator.DestinationHold() {
		t.Fatal("the held connection's generator is not held")
	}
	destinations, err := apiGenerator.NextDestinations(4, nil, "quality")
	if err != nil || len(destinations) != 0 {
		t.Fatalf("held: %d destinations, %v", len(destinations), err)
	}
}
