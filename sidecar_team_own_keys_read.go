//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// What the core reads of the switch in the Team's rules.
func sidecarTeamOwnKeysRead(members *sidecar.MemberProviderKeys) *sidecarTeamOwnKeysNow {
	now := &sidecarTeamOwnKeysNow{allowed: members.Allowed != sidecar.MemberProviderKeysNone, some: members.Allowed == sidecar.MemberProviderKeysSome}
	switch members.Reason {
	case "":
	case sidecar.MemberProviderKeysNotDevice:
		now.reason = SidecarTeamNotHere
	default:
		now.reason = SidecarTeamNotRole
	}
	return now
}
