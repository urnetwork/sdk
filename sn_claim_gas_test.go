//go:build !ios_extension

package sdk

// The claim dialogs' gas (owner, 2026-12-08: "Hold only if one claim can't be
// paid"): Claim is held only after a claim came back needs_gas, or while a
// known balance is below one claim's 0.02 TAO; a balance that could not be
// read never holds it; and the top-up asks for 0.02 TAO for each claim still
// to send. Before, the apps held Claim at a known 0.015 (Android, Linux's v1),
// at 0.02 × the claimable epochs with an unknown balance counted as 0
// (Apple), and only at a known 0 or less (Windows).

import (
	"testing"
)

func TestSnClaimNeedsGasHoldsOnlyWhenOneClaimCannotBePaid(t *testing.T) {
	cases := []struct {
		claimNeededGas bool
		balanceKnown   bool
		balanceTao     float64
		want           bool
	}{
		// a known balance that pays for one claim: Claim, the sdk's preflight
		// sending the epochs one at a time until the gas runs out (Android's
		// 0.015 held nothing at 0.018, Apple held 0.02 with two epochs)
		{balanceKnown: true, balanceTao: 0.02, want: false},
		{balanceKnown: true, balanceTao: 0.5, want: false},
		// a known balance under one claim's gas: the top-up (Windows held only
		// at 0 or less)
		{balanceKnown: true, balanceTao: 0.018, want: true},
		{balanceKnown: true, balanceTao: 0.0149, want: true},
		{balanceKnown: true, balanceTao: 0, want: true},
		// a balance the chain did not answer for: never held (Apple counted it
		// as 0 and held Claim)
		{balanceKnown: false, balanceTao: 0, want: false},
		// a claim came back needs_gas: held, whatever the balance read says
		{claimNeededGas: true, balanceKnown: true, balanceTao: 0.5, want: true},
		{claimNeededGas: true, balanceKnown: false, want: true},
	}
	for _, c := range cases {
		if got := SnClaimNeedsGas(c.claimNeededGas, c.balanceKnown, c.balanceTao); got != c.want {
			t.Errorf("SnClaimNeedsGas(%v, %v, %v) = %v, want %v", c.claimNeededGas, c.balanceKnown, c.balanceTao, got, c.want)
		}
	}
}

func TestSnClaimGasTopUpAsksForEachClaimStillToSend(t *testing.T) {
	cases := []struct {
		pendingClaimCount int64
		want              float64
	}{
		// at least one claim's gas, even with nothing left to send
		{pendingClaimCount: -1, want: 0.02},
		{pendingClaimCount: 0, want: 0.02},
		{pendingClaimCount: 1, want: 0.02},
		// three epochs: three claims, each signed and paid on its own
		{pendingClaimCount: 3, want: 0.06},
	}
	for _, c := range cases {
		got := SnClaimGasTopUpTao(c.pendingClaimCount)
		if diff := got - c.want; diff < -1e-12 || 1e-12 < diff {
			t.Errorf("SnClaimGasTopUpTao(%d) = %v, want %v", c.pendingClaimCount, got, c.want)
		}
	}
}

// The one claim's gas covers what the sdk signs a claim with at 5 gwei, legacy
// pricing (sn VERSION2-LAUNCH.md §2.6): the floor of a v1 claim and of a v2
// claim at 1.1 × the node's price, the limit the gas key must hold.
func TestSnClaimGasCoversASignedClaimAtFiveGwei(t *testing.T) {
	settings := defaultSnClaimGasSettings()
	for _, floor := range []uint64{snClaimGasFloor, snLedgerClaimGasFloor} {
		limitTao := float64(floor) * 1.1 * 5e9 / 1e18
		if settings.TaoPerClaim < limitTao {
			t.Errorf("one claim's gas %v TAO is below a %d gas claim at 5 gwei, %v TAO", settings.TaoPerClaim, floor, limitTao)
		}
	}
}

// A setting of no gas holds Claim only after a claim came back needs_gas.
func TestSnClaimNeedsGasWithNoGasSettingHoldsOnlyOnNeedsGas(t *testing.T) {
	settings := &snClaimGasSettings{TaoPerClaim: 0}
	if snClaimNeedsGasWithSettings(false, true, 0, settings) {
		t.Error("a known empty balance held Claim with no gas to count")
	}
	if !snClaimNeedsGasWithSettings(true, true, 0, settings) {
		t.Error("a claim that came back needs_gas did not hold Claim")
	}
	if got := snClaimGasTopUpTaoWithSettings(3, settings); got != 0 {
		t.Errorf("the top-up asked for %v TAO with no gas to count", got)
	}
}
