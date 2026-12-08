package sdk

// The v1 claims total Earnings shows (owner, 2026-12-08, through the
// coordinator: a total never read shows "-" on every app): unknown until a
// claims read answers, then the answer's, which a failed read keeps
// (SnClaimsReadErrorKind says why the read failed). Android and Apple showed
// 0 before any read had answered, Windows and Linux "-".
type SnClaimsTotal struct {
	// a claims read has answered: until one has, every app draws the total
	// as "-", never 0
	Known bool `json:"known"`
	// the total claimable of the last answer; 0 while unknown
	ClaimableRao int64 `json:"claimable_rao"`
}

// SnClaimsTotalAfterRead is the total once a claims read ends: the read's
// own `claimableRao` when it answered, else the total `before` it (nil is
// unknown), which a failed read keeps.
func SnClaimsTotalAfterRead(before *SnClaimsTotal, answered bool, claimableRao int64) *SnClaimsTotal {
	if answered {
		return &SnClaimsTotal{Known: true, ClaimableRao: claimableRao}
	}
	if before == nil || !before.Known {
		return &SnClaimsTotal{}
	}
	return &SnClaimsTotal{Known: true, ClaimableRao: before.ClaimableRao}
}
