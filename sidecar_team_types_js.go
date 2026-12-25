//go:build !ios_extension && js && !sidecar_page

package sdk

// sidecar_team_types_js.go -- see sidecar_team_types.go: the fields that a Team's screens read.

import (
	"github.com/urnetwork/connect"
)

type sidecarTeamId = connect.Id

// No browser is such a device (sidecar_team_joins_js.go).
type sidecarTeamInviter struct{}

type sidecarTeamDns struct {
	CustomDomains []sidecarTeamCustomDomain `json:"custom_domains,omitempty"`
}

type sidecarTeamCustomDomain struct {
	Domain              string                 `json:"domain"`
	AcmeChallengeTarget string                 `json:"acme_challenge_target"`
	DkimCnames          []sidecarTeamDkimCname `json:"dkim_cnames,omitempty"`
}

type sidecarTeamDkimCname struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}
