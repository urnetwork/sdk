//go:build !ios_extension && !js

package sdk

// sidecar_team_types.go -- the core's types that a Team's answers have. A browser's build, which has no core, has its
// own of the same fields (sidecar_team_types_js.go).

import (
	"github.com/urnetwork/sidecar"
)

type sidecarTeamId = sidecar.Id

// What a link says of the device that lets its person in.
type sidecarTeamInviter = sidecar.SidecarInviter

// GET /network/dns, a verified domain in it, and a CNAME that the domain owes.
type (
	sidecarTeamDns          = sidecar.NetworkDns
	sidecarTeamCustomDomain = sidecar.DnsCustomDomain
	sidecarTeamDkimCname    = sidecar.DnsDkimCname
)
