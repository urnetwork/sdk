//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_page_joins.go -- the invited people who ask to be let in, on ur.io. Only the device that made an invite
// can check the proof of the person's own device (sidecar's TakeMemberJoins), so the browser that invited reads the
// joins, with its own credential and never the person's sign-in. What the server lists proves nothing: a join whose
// proof isn't the invite's is no item. One that is waits under Approvals, for the number to be compared and the passkey.

import (
	"context"
	"time"
)

// How long one read of the joins may take.
const sidecarTeamPageJoinsTimeout = 30 * time.Second

// Reads the joins of the invites that this browser made, and nothing where it made none. One that fails is read again
// with the next look.
func (self *Sidecar) readTeamJoins(ctx context.Context) {
	core, _ := self.viewBackends()
	if core == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPageJoinsTimeout)
	defer cancel()
	core.ReadMemberJoins(ctx)
}
