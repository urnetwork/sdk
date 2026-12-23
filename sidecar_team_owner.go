//go:build !ios_extension && !sidecar_http && !js

package sdk

import "github.com/urnetwork/sidecar"

// IsOwnerForMemberWithApi checks one role in the current signed config, this
// device's own or that of the ur daemon the Sidecar is attached to, which it
// then asks, so never call it on an app's main thread.
// It neither opens the Team directory nor installs the supplied API. The
// server checks the live role, exact name and membership again on TeamDelete.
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
		read, refusal := self.captureMemberScope(api, memberId, nil)
		if refusal != nil || read.credential.networkId.String() != expectedNetworkId {
			return false
		}
		if stop := read.cancelOnStoreClose(cancel); stop != nil {
			defer stop()
		}
		if read.captureConfig(ctx, memberId) != nil {
			return false
		}
		role, signed := read.signedRole(sidecar.Id(memberId.id))
		return signed && role == "owner" && read.refusal(ctx, nil) == nil
	})
	return owner
}
