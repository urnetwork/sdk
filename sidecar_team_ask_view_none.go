//go:build !ios_extension && !sidecar_page && (sidecar_http || js)

package sdk

// Asking to join on the builds that hold no Team config: none of it is there.

import "context"

func (self *sidecarTeamNoSource) wholeInvite(invite string) bool {
	return false
}

func (self *sidecarTeamNoSource) askDevice(ctx context.Context) (*sidecarTeamAskDevice, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) ask(ctx context.Context, invite string) error {
	return errSidecarTeamNotBuilt()
}
