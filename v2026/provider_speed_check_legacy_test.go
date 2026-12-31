package sdk

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A provider that never answers the synthetic speed address is tried once:
// the first download whose connection gets no answer settles it (legacy), and
// the provider's later downloads, one per exit of its, never start. The test
// had tried each exit in turn, every one waiting out the download's timeout,
// and ended with no result: five exits, five downloads that answered nothing.
func TestSpeedDownloadExitsTryAProviderThatNeverAnswersOnce(t *testing.T) {
	silent := connect.NewId()
	measurements := []*connect.ExitMeasurement{}
	for range 5 {
		measurements = append(measurements, &connect.ExitMeasurement{ProviderClientId: silent, SampleCount: 5, LatencyMillis: 40})
	}
	speedCheck := newDeviceSpeedCheck(defaultDeviceSpeedCheckSettings())
	speedCheck.begin([]connect.Id{silent}, time.UnixMilli(1_700_000_000_000))
	speedCheck.latencyMeasured(measurements[0])

	dials := 0
	dial := func(ctx context.Context, address string) (net.Conn, error) {
		dials += 1
		// the connection's timeout, as a tun dial reports it
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: testingSpeedDialTimeout{}}
	}
	pin := func(netip.Addr, connect.Id) func() { return func() {} }
	speeds := speedDownloadExits(context.Background(), measurements, pin, dial, defaultSpeedDownloadSettings(), time.Now, nil, speedCheck, nil, nil)
	if len(speeds) != 0 {
		t.Fatalf("speeds %v for a provider that answered nothing", speeds)
	}
	if dials != 1 {
		t.Fatalf("dialed %d times: a provider that never answers is tried once", dials)
	}
	exits := NewExitList()
	exits.Add(&Exit{ProviderClientId: newId(silent)})
	speedCheck.annotate(exits)
	if exit := exits.Get(0); exit.TestState != ProviderSpeedStateDone || exit.TestSpeedProgress != 1 || exit.TestSpeedBytesPerSecond != 0 {
		t.Fatalf("after its one download: %+v", exit)
	}
}

// Until a download's first byte its progress does not move, however long the
// connection takes (owner, 2026-12-09: "Fill on data only"). The ring had
// filled on the download's timeout: a tenth after 0.8 s of the 8 s timeout,
// nearly all of it after 7 s, with no byte received.
func TestDeviceSpeedCheckDownloadProgressNeedsBytes(t *testing.T) {
	speedCheck := newDeviceSpeedCheck(defaultDeviceSpeedCheckSettings())
	now := time.UnixMilli(1_700_000_000_000)
	speedCheck.now = func() time.Time {
		return now
	}
	provider := connect.NewId()
	speedCheck.begin([]connect.Id{provider}, now)
	speedCheck.latencyMeasured(&connect.ExitMeasurement{ProviderClientId: provider, SampleCount: 5, LatencyMillis: 30})
	speedCheck.downloadStarting(context.Background(), provider)
	for _, wait := range []time.Duration{800 * time.Millisecond, 7 * time.Second} {
		now = now.Add(wait)
		exits := NewExitList()
		exits.Add(&Exit{ProviderClientId: newId(provider)})
		speedCheck.annotate(exits)
		if progress := exits.Get(0).TestSpeedProgress; progress != 0 {
			t.Fatalf("progress %v after %v with no byte", progress, wait)
		}
	}
}
