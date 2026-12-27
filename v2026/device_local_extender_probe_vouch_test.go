//go:build !ios && !android && !js

package sdk

import (
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A peer whose record the space directory's cap let go for room is co-signed
// by the role's server: the operator vouched for its key, and the record left
// for room, not for trust, so the gate the role serves keeps its key
// (connect ExtenderDirectory.ServeProbePeers, GEOMAP §2.4, D26). Before, the
// role's gate asked whether the directory still held the record
// (IsActiveKey), and refused the peer as an unknown pinger: with 512 records
// held of some five thousand extenders, nine peers in ten.
func TestDeviceLocalProviderExtenderCosignsAPeerTheCapEvicted(t *testing.T) {
	fixture := newTestProvideExtenderFixture(t, nil)
	fixture.waitStatus("both families activated", func(status *ExtenderProvideStatus) bool {
		return status.ActivatedV4 && status.ActivatedV6
	})
	publicKey := fixture.extender().publicKey
	directory := fixture.networkSpace.extenderDirectory
	ownRecordDeadline := time.After(60 * time.Second)
	for {
		_, update := directory.ChangeMonitor().Get()
		if directory.IsActiveKey(publicKey) {
			break
		}
		select {
		case <-update:
		case <-ownRecordDeadline:
			t.Fatal("this extender's own record never became active")
		}
	}

	peer := newTestProvideExtenderPeer(t, "198.51.100.31", connect.ExtenderPingCosigned)
	fixture.applyPeerRecord(peer)
	// this extender's own record is kept, so a cap of one evicts the peer's
	directory.SetMaxActiveRecordCount(1)
	if directory.IsActiveKey(peer.publicKey) {
		t.Fatal("the cap kept the peer's record")
	}

	// a loaded host can stretch the interval the server observes past the
	// claim, which is refused as below observed; that says nothing of the
	// verifier, so the probe is made again
	var probe *connect.ExtenderLatencyProbe
	for range 3 {
		probe = fixture.probeExtender(peer.attestor())
		if probe.Reason != connect.ExtenderProbeVerdictReasonRttBelowObserved {
			break
		}
	}
	if probe.Outcome != connect.ExtenderPingCosigned {
		t.Fatalf(
			"a probe by a peer the cap evicted came to %q, reason %d, expected a co-signature",
			probe.Outcome,
			probe.Reason,
		)
	}

	// a peer whose record never reached the directory is still unknown
	unknownPeer := newTestProvideExtenderPeer(t, "198.51.100.32", connect.ExtenderPingCosigned)
	probe = fixture.probeExtender(unknownPeer.attestor())
	if probe.Outcome != connect.ExtenderPingRejected ||
		probe.Reason != connect.ExtenderProbeVerdictReasonUnknownPinger {
		t.Fatalf(
			"a probe by an extender with no record came to %q, reason %d, expected an unknown pinger",
			probe.Outcome,
			probe.Reason,
		)
	}
}
