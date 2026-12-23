//go:build !ios_extension && !sidecar_page

package sdk

// The claim dialogs' gas: when a v1 or v2 claim dialog shows the gas key's
// top-up and holds Claim, and what the top-up asks the user to send (owner,
// 2026-12-08: "Hold only if one claim can't be paid"). Every app asks
// SnClaimNeedsGas and SnClaimGasTopUpTao, so the four apps hold Claim at one
// threshold. Before, each app had its own: a known balance under 0.015 TAO
// (Android, and Linux's v1 dialog), under 0.02 TAO for each claimable epoch
// with a balance that could not be read counted as 0 (Apple), at or under 0
// (Windows), and under 0.02 TAO (Linux's v2 dialog).
//
// Claim is held only when one claim cannot be paid: a claim came back
// needs_gas, or the gas key's balance is known and below one claim's gas. A
// balance that could not be read never holds Claim. The sdk's preflight
// decides then: it refuses each claim the gas key cannot pay for, needs_gas,
// and sends nothing for it (snSendClaim, snLedgerClaimEngine). So the v1
// epochs go out one at a time until the gas runs out, and the v2 accounts go
// in one batch, or alone, the largest first, when the gas key cannot pay for
// the batch.
//
// These are pieces the earnings view controller is to own once it exists:
// the apps hand in what they read and draw what comes back.

// snClaimGasSettings holds the gas the claim dialogs count for a claim.
type snClaimGasSettings struct {
	// One claim's gas, in TAO. Claim is held while a known balance is under
	// it, and the top-up asks for it once for each claim still to send. The
	// sdk signs a v2 claim at max(eth_estimateGas + 25%, 2,600,000) gas
	// (snLedgerClaimGasFloor) and a v1 claim at max(estimate + 25%,
	// 2,700,000) (snClaimGasFloor), with legacy pricing at 1.1 × the node's
	// gas price, and sends it only while the gas key holds that limit × the
	// price. At 5 gwei that is 0.0143 TAO for v2 and 0.0149 for v1, so 0.02
	// holds a claim up to about 7 gwei (sn VERSION2-LAUNCH.md §2.6, "App gas
	// key"; VERSION2-FINAL.md §11). A non-positive value holds Claim only
	// after a claim came back needs_gas.
	TaoPerClaim float64
}

func defaultSnClaimGasSettings() *snClaimGasSettings {
	return &snClaimGasSettings{
		TaoPerClaim: 0.02,
	}
}

// Whether a claim dialog shows the gas key's top-up and holds Claim: a claim
// of the dialog's came back needs_gas (claimNeededGas), or the gas key's
// balance is known (balanceKnown) and below one claim's gas (balanceTao). An
// unknown balance never holds Claim: the sdk's preflight refuses a claim the
// gas key cannot pay for, and sends nothing for it.
func SnClaimNeedsGas(claimNeededGas bool, balanceKnown bool, balanceTao float64) bool {
	return snClaimNeedsGasWithSettings(claimNeededGas, balanceKnown, balanceTao, defaultSnClaimGasSettings())
}

func snClaimNeedsGasWithSettings(claimNeededGas bool, balanceKnown bool, balanceTao float64, settings *snClaimGasSettings) bool {
	if claimNeededGas {
		return true
	}
	return balanceKnown && balanceTao < settings.TaoPerClaim
}

// The TAO the top-up asks the user to send to the gas key's mirror: one
// claim's gas for each claim still to send (pendingClaimCount: each v1 epoch,
// and each v2 account, the claim moves), and at least one claim's. It is what
// the claims can need, not what the key lacks: the balance the key holds is
// not taken off, as no app's hint ever took it off.
func SnClaimGasTopUpTao(pendingClaimCount int64) float64 {
	return snClaimGasTopUpTaoWithSettings(pendingClaimCount, defaultSnClaimGasSettings())
}

func snClaimGasTopUpTaoWithSettings(pendingClaimCount int64, settings *snClaimGasSettings) float64 {
	return settings.TaoPerClaim * float64(max(pendingClaimCount, 1))
}
