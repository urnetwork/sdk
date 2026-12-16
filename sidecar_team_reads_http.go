//go:build !ios_extension && sidecar_http && !js

// The HTTP facade has no native member scope. Keep its existing Team view without the privileged read.

package sdk

import "context"

// The aggregate preserves its existing routes and session answers in the HTTP facade.
func (self *SidecarTeam) prepareSettings(context.Context, *Api, string, *sidecarTeamState) func() *sidecarTeamRefusal {
	return nil
}
