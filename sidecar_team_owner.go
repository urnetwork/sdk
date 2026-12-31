//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"time"

	"github.com/urnetwork/sidecar"
)

// IsOwnerForMemberWithApi checks one role in the current signed config, this
// device's own or that of the ur daemon the Sidecar is attached to, which it
// then asks, so never call it on an app's main thread.
// It neither opens the Team directory nor installs the supplied API. The
// server checks the live role, exact name and membership again on TeamDelete.
//
// An app hears one bool, and on false it takes the Owner's acts off the screen
// and closes the prompt the person types the team's name in. So a check that
// met a lock other work holds for a moment, or a config that moved on, does not
// answer: it is made again from the start, for at most OwnerCheckTimeout.
func (self *SidecarTeam) IsOwnerForMemberWithApi(api *Api, expectedNetworkId string, expectedMemberId string) bool {
	expectedNetworkId = idTextOf(expectedNetworkId)
	expectedMemberId = idTextOf(expectedMemberId)
	owner, _ := traceWithReturn(func() bool {
		if self == nil || api == nil || api.ctx == nil || api.ctx.Err() != nil || self.ctx.Err() != nil {
			return false
		}
		memberId, err := ParseId(expectedMemberId)
		if err != nil || memberId.id == ([16]byte{}) {
			return false
		}
		ctx, cancel := self.memberReadContext(api)
		defer cancel()
		again, stop := context.WithTimeout(ctx, self.settings.OwnerCheckTimeout)
		defer stop()
		for {
			owner, settled := self.checkSignedOwner(ctx, api, expectedNetworkId, memberId)
			if settled {
				return owner
			}
			if self.testingOwnerCheckUnsettled != nil {
				self.testingOwnerCheckUnsettled()
			}
			select {
			case <-again.Done():
				return false
			case <-time.After(self.settings.OwnerCheckPause):
			}
		}
	})
	return owner
}

// One whole check. Not settled, it says nothing of the role, and owner is false.
func (self *SidecarTeam) checkSignedOwner(ctx context.Context, api *Api, expectedNetworkId string, memberId *Id) (owner bool, settled bool) {
	read, refusal := self.captureMemberScope(api, memberId, nil)
	if refusal != nil {
		return false, !refusal.unsettled
	}
	if read.credential.networkId.String() != expectedNetworkId {
		return false, true
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if stop := read.cancelOnStoreClose(cancel); stop != nil {
		defer stop()
	}
	if refusal := read.captureConfig(ctx, memberId); refusal != nil {
		return false, !refusal.unsettled
	}
	role, signed := read.signedRole(sidecar.Id(memberId.id))
	if refusal := read.refusal(ctx, nil); refusal != nil {
		return false, !refusal.unsettled
	}
	return signed && role == "owner", true
}
