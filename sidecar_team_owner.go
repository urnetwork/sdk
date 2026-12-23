//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// IsOwnerForMemberWithApi checks one role in the current signed config, this
// device's own or that of the ur daemon the Sidecar is attached to, which it
// then asks, so never call it on an app's main thread.
// It neither opens the Team directory nor installs the supplied API. The
// server checks the live role, exact name and membership again on TeamDelete.
// A lock that another call holds is no answer: the check waits for it, at most
// the settings' CallTimeout, so call it away from the main thread.
func (self *SidecarTeam) IsOwnerForMemberWithApi(api *Api, expectedNetworkId string, expectedMemberId string) bool {
	owner, _ := traceWithReturn(func() bool {
		if self == nil || api == nil || api.ctx == nil || api.ctx.Err() != nil || self.ctx.Err() != nil {
			return false
		}
		memberId, err := ParseId(expectedMemberId)
		if err != nil || memberId.id == ([16]byte{}) || memberId.String() != expectedMemberId {
			return false
		}
		ctx, cancel := self.memberReadContext(api)
		defer cancel()
		for {
			owner, settled := self.signedOwner(ctx, cancel, api, expectedNetworkId, memberId)
			if settled {
				return owner
			}
			if sidecarViewWait(ctx, self.settings.OwnerCheckRetryWait) != nil {
				return false
			}
		}
	})
	return owner
}

// One look at the signed role. It is not settled when a lock was held or the
// scope moved before the answer: the next look captures it anew. cancel ends
// ctx when the credential's store closes.
func (self *SidecarTeam) signedOwner(ctx context.Context, cancel context.CancelFunc, api *Api, expectedNetworkId string, memberId *Id) (owner bool, settled bool) {
	read, refusal := self.captureMemberScope(api, memberId, nil)
	if refusal != nil {
		return false, !refusal.busy
	}
	if read.credential.networkId.String() != expectedNetworkId {
		return false, true
	}
	if stop := read.cancelOnStoreClose(cancel); stop != nil {
		defer stop()
	}
	if refusal := read.captureConfig(ctx, memberId); refusal != nil {
		return false, !refusal.busy
	}
	if role, signed := read.signedRole(sidecar.Id(memberId.id)); !signed || role != "owner" {
		return false, true
	}
	current := read.refusal(ctx, nil) == nil
	return current, current
}
