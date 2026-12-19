//go:build !ios_extension && sidecar_http && !js

// The HTTP facade has no native member scope. Keep its existing Team view without the privileged read.

package sdk

import "context"

// The aggregate preserves its existing routes and session answers in the HTTP facade.
func (self *SidecarTeam) prepareSettings(context.Context, *Api, string, *sidecarTeamState) func() *sidecarTeamRefusal {
	return nil
}

// The HTTP facade cannot pin an enrolled device's signed administrator role.
type sidecarTeamMailPolicyReview struct{}

// Approval is unavailable without the native member scope.
func (self *SidecarTeam) changeMailPolicy(string, string, bool) (string, error) {
	return sidecarTeamJson(&sidecarTeamRefusal{Code: sidecarTeamCodeUnavailable, Message: "Use an enrolled device to review this mail host."})
}
