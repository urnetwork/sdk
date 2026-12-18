package sdk

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

const dialLedgerTestMib = 1024 * 1024

// A device at the iOS 32-MiB target whose settings give it a dial ledger of
// dialMemoryByteCount, or none for 0. A device that provides is an app's own,
// not a hosted one, as on iOS.
func dialLedgerTestSettings(dialMemoryByteCount int64, allowProvider bool) *DeviceLocalSettings {
	settings := DefaultLowMemoryDeviceLocalSettings()
	settings.MemoryTargetByteCount = 32 * dialLedgerTestMib
	settings.HostedIncompatible = !allowProvider
	settings.AllowProvider = allowProvider
	settings.DisableLogging = true
	settings.DialMemoryByteCount = dialMemoryByteCount
	if dialMemoryByteCount <= 0 {
		settings.connectLedgerTargetFraction = 0
	}
	return settings
}

// The device owns one ledger of carrier dials in flight, taken out of its
// transfer root, and every carrier it builds, its windows' and its
// provider's, reserves from that ledger before it dials (connect
// transport_dial_memory.go). So a tunnel start or a kick of every carrier
// dials at most what the ledger holds at once, and the dials' memory is part
// of the device's total. Another device has its own ledger. Before, no dial
// reserved anything: the storm's handshakes were outside every ledger.
func TestDeviceLocalCarrierDialsShareTheDevicesDialLedger(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	device := newSettingsOwnershipDevice(t, fixture, dialLedgerTestSettings(dialLedgerTestMib, true), true)
	ledger := device.transferMemory.dialBudget()
	if ledger == nil {
		t.Fatal("the device built no dial ledger")
	}
	if got := ledger.TotalByteCount(); got != dialLedgerTestMib {
		t.Fatalf("the dial ledger holds %d, want %d", got, dialLedgerTestMib)
	}
	_, clientShare, _, providerShare := deviceMemoryShares(device.settings)
	// the dial ledger, and the flows' ledger beside it, come out of the root
	if got, want := device.transferMemory.root.TotalByteCount(), clientShare+providerShare-dialLedgerTestMib-device.transferMemory.flowBudget().TotalByteCount(); got != want {
		t.Fatalf("the transfer root holds %d, want %d: the dial ledger comes out of it", got, want)
	}
	if got := device.windowPlatformTransportSettings().DialMemoryBudget; got != ledger {
		t.Fatal("the device's window carriers do not dial from its ledger")
	}
	if device.provider == nil {
		t.Fatal("the device built no provider")
	}
	if got := device.provider.platformTransportSettings.DialMemoryBudget; got != ledger {
		t.Fatal("the device's provider carriers do not dial from its ledger")
	}
	if !ledger.TryReserve(256 * 1024) {
		t.Fatal("the ledger refused one dial")
	}
	// the device's own carriers may be dialing too, inside the same ledger
	usage := device.MemoryUsed()
	if usage.DialLedgerBudgetByteCount != dialLedgerTestMib ||
		usage.DialLedgerUsedByteCount < 256*1024 || dialLedgerTestMib < usage.DialLedgerUsedByteCount {
		t.Fatalf("the memory usage reports a dial ledger of %d using %d, want %d using from %d to its total",
			usage.DialLedgerBudgetByteCount, usage.DialLedgerUsedByteCount, dialLedgerTestMib, 256*1024)
	}
	ledger.Release(256 * 1024)

	other := newSettingsOwnershipDevice(t, fixture, dialLedgerTestSettings(dialLedgerTestMib, false), true)
	if other.transferMemory.dialBudget() == nil || other.transferMemory.dialBudget() == ledger {
		t.Fatal("a second device shares the first one's dial ledger")
	}

	unledgered := newSettingsOwnershipDevice(t, fixture, dialLedgerTestSettings(0, false), true)
	if unledgered.transferMemory.dialBudget() != nil || unledgered.windowPlatformTransportSettings().DialMemoryBudget != nil {
		t.Fatal("a device without a dial ledger setting built one")
	}
	_, clientShare, _, providerShare = deviceMemoryShares(unledgered.settings)
	// less the flows' ledger beside it
	flowShare := unledgered.transferMemory.flowBudget().TotalByteCount()
	if got := unledgered.transferMemory.root.TotalByteCount(); got != clientShare+providerShare-flowShare {
		t.Fatalf("a device without a dial ledger has a root of %d, want its whole %d less the flows' %d", got, clientShare+providerShare, flowShare)
	}
}

// Every platform with a ledger gives the device a connect ledger of a
// thirty-second of its target (connectLedgerTargetFraction): 1 MiB at the iOS
// packet tunnel's and the hosted proxies' 32 MiB, 2 MiB at Android's 64.
// A device with no ledger (no target, or not the low-memory profile) has
// none.
func TestDialLedgerIsSizedFromTheTargetOnEveryPlatform(t *testing.T) {
	for _, c := range []struct {
		goos   string
		target ByteCount
		want   ByteCount
	}{
		// an explicit zero target is no target, and no ledger
		{goos: "ios", target: 0, want: 0},
		{goos: "ios", target: 32 * dialLedgerTestMib, want: dialLedgerTestMib},
		{goos: "ios", target: 24 * dialLedgerTestMib, want: 3 * dialLedgerTestMib / 4},
		{goos: "android", target: 64 * dialLedgerTestMib, want: 2 * dialLedgerTestMib},
		{goos: "darwin", target: 128 * dialLedgerTestMib, want: 0},
		{goos: "windows", target: 0, want: 0},
		{goos: "linux", target: 0, want: 0},
	} {
		settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(c.target, c.goos)
		if got := deviceConnectLedgerByteCount(settings); got != c.want {
			t.Errorf("%s at %d: connect ledger %d, want %d", c.goos, c.target, got, c.want)
		}
	}
	if got := deviceConnectLedgerByteCount(DefaultLowMemoryDeviceLocalSettings()); got != dialLedgerTestMib {
		t.Errorf("the hosted proxies' low-memory settings have a connect ledger of %d, want %d", got, dialLedgerTestMib)
	}
}

// The API answers the device's strategy reads (its own, and the app's calls
// the device relays, DeviceLocalRpc.HttpGetRaw and HttpPostRaw) hold their
// bodies in the device's connect ledger beside its carrier dials. An answer
// with no Content-Length larger than the ledger is read anyway, and the
// capacity the ledger refused shows in the device's memory usage. An answer
// of the whole ledger with a Content-Length holds only the answers' half of
// it, the rest counted, so the dials keep room. The device gives the ledger
// back when it closes; a device without a ledger leaves the strategy reading
// with none. Before, every answer was read outside any ledger.
func TestDeviceLocalApiAnswersReadIntoTheDevicesConnectLedger(t *testing.T) {
	const kib = 1024
	answer := bytes.Repeat([]byte{0x6a}, 1536*kib)
	sizedAnswer := bytes.Repeat([]byte{0x6b}, dialLedgerTestMib)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/synthetic-answer":
			// larger than the server buffers: sent with no Content-Length
			w.WriteHeader(http.StatusOK)
			w.Write(answer)
		case "/synthetic-sized-answer":
			w.Header().Set("Content-Length", strconv.Itoa(len(sizedAnswer)))
			w.WriteHeader(http.StatusOK)
			w.Write(sizedAnswer)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	fixture := testingAuthClientShapeSpaceWithApiUrl(t, server.URL)
	device := newSettingsOwnershipDevice(t, fixture, dialLedgerTestSettings(dialLedgerTestMib, false), true)
	ledger := device.transferMemory.dialBudget()
	if ledger == nil {
		t.Fatal("the device built no connect ledger")
	}
	if got := device.clientStrategy.ResponseBodyBudget(); got != ledger {
		t.Fatal("the device's strategy does not read its API answers into the device's connect ledger")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	read, err := connect.HttpGetWithStrategyRaw(ctx, device.clientStrategy, server.URL+"/synthetic-answer", "")
	if err != nil || !bytes.Equal(read, answer) {
		t.Fatalf("the answer read %d bytes, %v; want the %d sent", len(read), err, len(answer))
	}
	// the ledger holds 1 MiB at most, so at least the rest of the answer was
	// read past it
	if got := device.MemoryUsed().DialLedgerResponseBodyOverflowByteCount; got < int64(len(answer))-dialLedgerTestMib {
		t.Fatalf("the memory usage reports %d read past the ledger, want at least %d", got, int64(len(answer))-dialLedgerTestMib)
	}
	// an answer of the whole ledger with a Content-Length reserves only what
	// the answers' half of it has room for beside its request's own charge
	// (connect ApiRequestMemoryByteCount, of which the answer's first
	// ApiRequestAnswerByteCount is its part), and the rest is counted, so the
	// device's dials keep room while it is read
	overflowByteCount := device.MemoryUsed().DialLedgerResponseBodyOverflowByteCount
	read, err = connect.HttpGetWithStrategyRaw(ctx, device.clientStrategy, server.URL+"/synthetic-sized-answer", "")
	if err != nil || !bytes.Equal(read, sizedAnswer) {
		t.Fatalf("the sized answer read %d bytes, %v; want the %d sent", len(read), err, len(sizedAnswer))
	}
	strategySettings := connect.DefaultClientStrategySettings()
	readByteCount := int64(dialLedgerTestMib/2 - strategySettings.ApiRequestMemoryByteCount + strategySettings.ApiRequestAnswerByteCount)
	if got := device.MemoryUsed().DialLedgerResponseBodyOverflowByteCount - overflowByteCount; got != dialLedgerTestMib-readByteCount {
		t.Fatalf("the 1-MiB answer counted %d past its share of the 1-MiB ledger, want the %d it could not reserve beside its request", got, dialLedgerTestMib-readByteCount)
	}

	device.Close()
	if got := device.clientStrategy.ResponseBodyBudget(); got != nil {
		t.Fatal("the device closed and its strategy still reads into its ledger")
	}

	unledgered := newSettingsOwnershipDevice(t, fixture, dialLedgerTestSettings(0, false), true)
	if got := unledgered.clientStrategy.ResponseBodyBudget(); got != nil {
		t.Fatal("a device without a connect ledger gave its strategy one")
	}
	if got := unledgered.MemoryUsed().DialLedgerResponseBodyOverflowByteCount; got != 0 {
		t.Fatalf("a device without a connect ledger reports %d read past one", got)
	}
}
