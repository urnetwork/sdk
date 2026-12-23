//go:build !ios_extension && !sidecar_page

package sdk

import (
	"strings"
)

// The line a v1 claims read that failed shows (SnClaims), on every app's
// Unclaimed tile and claim dialog (owner, 2026-12-08: "Fix now, through the
// SDK"; Android's behaviour for every app). A failed read keeps the claims the
// last good read listed and says why, with the line its error's kind names in
// the app's own words. Before, Android said so by the error's code, Apple kept
// the claims and said nothing, Windows blanked them and showed the sdk's
// message as it came, and Linux blanked them and said "Something went wrong"
// for all but an unreachable rpc.
//
// A piece the earnings view controller is to own once it exists: the apps
// hand in the read's error and draw the kind.

// The kind of a failed claims read's error (SnClaimsReadErrorKind). Untyped,
// so gomobile exports them on every app platform.
const (
	// the chain, its rpc or what the operator publishes could not be read, or
	// the read came back with no answer at all: try again
	SnClaimsReadErrorKindUnreachable = "unreachable"
	// no wallet is connected, or this device's state is unavailable
	SnClaimsReadErrorKindConnectWallet = "connect_wallet"
	// any other failure: the error's own words, its message
	SnClaimsReadErrorKindOther = "other"
)

// The kind of a failed claims read's error, by its SnErrorCode* (code) and its
// message. A failure with neither (no answer came back) is unreachable; one
// with no code but words of its own shows them.
func SnClaimsReadErrorKind(code string, message string) string {
	switch strings.TrimSpace(code) {
	case SnErrorCodeChainRpcUnreachable,
		SnErrorCodeChainRpcError,
		SnErrorCodeChainNotConfigured,
		SnErrorCodeArtifactUnavailable,
		SnErrorCodeLedgerUnavailable:
		return SnClaimsReadErrorKindUnreachable
	case SnErrorCodeConnectWalletFirst, SnErrorCodeLocalState:
		return SnClaimsReadErrorKindConnectWallet
	case "":
		if strings.TrimSpace(message) == "" {
			return SnClaimsReadErrorKindUnreachable
		}
		return SnClaimsReadErrorKindOther
	default:
		return SnClaimsReadErrorKindOther
	}
}
