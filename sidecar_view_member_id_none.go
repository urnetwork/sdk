//go:build !ios_extension && ((sidecar_http && !js) || (js && sidecar_page))

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// See sidecar_view_member.go's, whose id a daemon holds to its own: these builds reach no daemon.
func sidecarViewMemberId(member sidecarViewMember) sidecar.Id {
	return sidecar.Id{}
}
