//go:build !ios_extension && !js && sidecar_http

package sdk

// sidecar_tls_sign_in_there_none.go -- this build has no harness, so it reaches no other device of the person's own.

import (
	"github.com/urnetwork/sidecar"
)

const sidecarTlsSignInReachesOthers = false

func sidecarTlsSignInThereOf(owner *Sidecar) func(member sidecarViewMember, publisherId sidecar.Id) sidecarTlsSignInThereDevice {
	return nil
}
