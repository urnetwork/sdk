//go:build !ios_extension && !sidecar_page

package sdk

// The v1 claims total Earnings shows (owner, 2026-12-08, through the
// coordinator: a total never read shows "-" on every app, and every app keeps
// the last known total while a claims read is out): unknown until a claims
// read answers, then the answer's, which a later read keeps while it is out
// and when it fails (SnClaimsReadErrorKind says why it failed). Android and
// Apple showed 0 before any read had answered, Windows and Linux "-", and
// Linux "-" again while each read was out.
type SnClaimsTotal struct {
	// a claims read has answered: until one has, every app draws the total
	// as "-", never 0; after that the total shows, a read out or not
	Known bool `json:"known"`
	// the total claimable of the last answer; 0 while unknown
	ClaimableRao int64 `json:"claimable_rao"`
	// a claims read is out (SnClaimsTotalReadStarted); the total stays the
	// last answer's until it ends
	Reading bool `json:"reading"`
}

// SnClaimsTotalReadStarted is the total while a claims read is out: the total
// `before` it (nil is unknown), never blanked by the read.
func SnClaimsTotalReadStarted(before *SnClaimsTotal) *SnClaimsTotal {
	if before == nil || !before.Known {
		return &SnClaimsTotal{Reading: true}
	}
	return &SnClaimsTotal{Known: true, ClaimableRao: before.ClaimableRao, Reading: true}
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
