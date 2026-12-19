package sdk

// The stats the device reports to the app, polled and pushed for as long as it
// runs: the contract stats and details (deviceContractTracker, the transfer
// stats of the connect windows) and the transport delay window. Each report is
// built fresh from state bounded by what is live, never by how many polls or
// events came before: a closed contract is reported once as a tombstone and
// then forgotten with its sequence mark, and the delay window keeps at most
// transportDelayWindowMaxSampleCount samples and reuses its evaluation buffers.
// The reverse rpc's notification queue (DeviceLocalRpc) has its own test in
// memory_bound_device_rpc_test.go.
//
// TestDeviceLocalContractStatsSequenceDiscard pins one contract's tombstone
// and sequence eviction and TestTransportDelayWindowSampleBound the sample
// cap at one past it; the block action window's count and age bounds are
// pinned by TestDeviceLocalBlockActionHistoryReleasesExpiredRows and
// TestDeviceLocalBlockActionSnapshotOwnsRowsUntilReleased. These tests drive
// thousands of contracts and tens of thousands of samples through the polls.

import (
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Contracts opened and closed through the tracker, 64, 1024 and 8192 of them,
// at most 16 open at once, both directions, with every report built at each
// emit and a poll (flushPending) an epoch after each batch:
// the tracker holds at most the open contracts and the one tombstone just
// reported, a sequence mark for each, and each details report lists only
// those, whatever the number of contracts so far. Closing the rest and
// settling leaves it empty.
func TestMemoryBoundContractStatsForgetClosedContracts(t *testing.T) {
	tracker := newDeviceContractTracker()
	const epoch = time.Second
	const liveCount = 16
	reports := testing_everyContractReport()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	path := connect.TransferPath{SourceId: connect.NewId(), DestinationId: connect.NewId()}

	type liveContract struct {
		contractId connect.Id
		receive    bool
		sequence   uint64
	}
	live := []*liveContract{}
	event := func(contract *liveContract, open bool) *connect.ContractStatsEvent {
		contract.sequence += 1
		return &connect.ContractStatsEvent{
			ContractId:         contract.contractId,
			Path:               path,
			TransferByteCount:  1024 * 1024,
			UsedByteCount:      ByteCount(contract.sequence) * 1024,
			UsedByteCountDelta: 1024,
			Open:               open,
			Receive:            contract.receive,
			Sequence:           contract.sequence,
		}
	}
	check := func(opened int) {
		t.Helper()
		tracked := len(tracker.egressContracts) + len(tracker.ingressContracts)
		if liveCount+1 < tracked || tracked < len(tracker.lastSeenSequences) {
			t.Fatalf("after %d contracts the tracker holds %d contracts and %d sequence marks, want at most %d open and one tombstone",
				opened, tracked, len(tracker.lastSeenSequences), liveCount)
		}
		egressDetails, ingressDetails := tracker.details(false), tracker.details(true)
		if egressDetails.Len() != len(tracker.egressContracts) || ingressDetails.Len() != len(tracker.ingressContracts) {
			t.Fatalf("after %d contracts the details list %d and %d, the tracker holds %d and %d", opened,
				egressDetails.Len(), ingressDetails.Len(), len(tracker.egressContracts), len(tracker.ingressContracts))
		}
	}

	opened := 0
	for _, count := range []int{64, 1024, 8192} {
		for opened < count {
			contract := &liveContract{contractId: connect.NewId(), receive: opened%2 == 1}
			events := []*connect.ContractStatsEvent{event(contract, true)}
			live = append(live, contract)
			if liveCount < len(live) {
				events = append(events, event(live[0], false))
				live = live[1:]
			}
			// a batch that moves bytes on every open contract, then the poll
			for _, contract := range live[:len(live)-1] {
				events = append(events, event(contract, true))
			}
			egressStats, ingressStats, egressDetails, ingressDetails := tracker.updateAt(now, events, epoch, reports)
			if egressStats == nil || ingressStats == nil || egressDetails == nil || ingressDetails == nil {
				t.Fatalf("contract %d: a batch an epoch after the last built no reports", opened)
			}
			// the poll an epoch later, and the next batch an epoch after it
			now = now.Add(epoch)
			tracker.flushPendingAt(now, epoch, reports)
			now = now.Add(epoch)
			opened += 1
		}
		check(opened)
	}

	// the rest close, and two emits settle the tombstones
	events := []*connect.ContractStatsEvent{}
	for _, contract := range live {
		events = append(events, event(contract, false))
	}
	tracker.updateAt(now, events, epoch, reports)
	for range 2 {
		now = now.Add(epoch)
		tracker.flushPendingAt(now, epoch, reports)
	}
	if len(tracker.egressContracts) != 0 || len(tracker.ingressContracts) != 0 || len(tracker.lastSeenSequences) != 0 {
		t.Fatalf("after every contract closed the tracker holds %d, %d contracts and %d sequence marks",
			len(tracker.egressContracts), len(tracker.ingressContracts), len(tracker.lastSeenSequences))
	}
	if stats := tracker.stats(false); *stats != (ContractStats{}) {
		t.Fatalf("after every contract closed the stats report %+v", stats)
	}
}

// Samples from a new connection each, 256 a second, 1, 4 and 16 times the
// window's sample cap, with an evaluation (the device's poll) every second:
// the window keeps at most transportDelayWindowMaxSampleCount samples, its
// evaluation buffers stay within twice that, and its seconds within the
// timeout, whatever the number of samples.
func TestMemoryBoundTransportDelayWindowBuffersStayCappedAcrossPolls(t *testing.T) {
	window, multi := testTransportDelayWindow()
	base := testTransportDelayBase()
	const samplesPerSecond = 256
	maxSecondCount := int(window.windowTimeout/time.Second) + 2

	added := 0
	for _, capacities := range []int{1, 4, 16} {
		for added < capacities*transportDelayWindowMaxSampleCount {
			endTime := base.Add(time.Duration(added) * time.Second / samplesPerSecond)
			testTransportDelayAdd(t, window, multi, testTransportDelayQueue(
				connect.NewId(), connect.TransportTypeH1, endTime, testTransportDelayNoQueueDelay, 0,
			))
			added += 1
			if added%samplesPerSecond == 0 {
				window.evaluate(endTime)
				window.stateLock.Lock()
				sampleCount, sampleCap := len(window.samples), cap(window.samples)
				sortedCap := cap(window.sortedSamples)
				upCount, downCount := len(window.upSeconds), len(window.downSeconds)
				secondsCap := max(cap(window.upSeconds), cap(window.downSeconds), cap(window.scoreSeconds))
				window.stateLock.Unlock()
				if transportDelayWindowMaxSampleCount < sampleCount ||
					2*transportDelayWindowMaxSampleCount < sampleCap || 2*transportDelayWindowMaxSampleCount < sortedCap {
					t.Fatalf("after %d samples the window holds %d samples in %d, sorted in %d; want at most %d",
						added, sampleCount, sampleCap, sortedCap, transportDelayWindowMaxSampleCount)
				}
				if maxSecondCount < upCount || maxSecondCount < downCount || 2*transportDelayWindowMaxSampleCount < secondsCap {
					t.Fatalf("after %d samples the window reads %d and %d seconds in buffers of %d, want at most %d seconds",
						added, upCount, downCount, secondsCap, maxSecondCount)
				}
			}
		}
	}
	t.Logf("%d samples at %d a second: at most %d kept", added, samplesPerSecond, transportDelayWindowMaxSampleCount)
}
