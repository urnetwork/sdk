//go:build !ios_extension && sidecar_http && !js

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// See sidecar_view_member.go's: nobody is signed in to this build's views.
func sidecarViewMemberId(member sidecarViewMember) sidecar.Id {
	return sidecar.Id{}
}
