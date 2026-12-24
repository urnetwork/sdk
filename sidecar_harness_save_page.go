//go:build js && sidecar_page && !ios_extension

package sdk

// sidecar_harness_save_page.go -- what a person saves on ur.io's page for all of their agents. The core decides which
// of these saves takes the browser's own key, and asks it over what is saved.

import (
	"context"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A save the person confirmed on a screen of this page.
func (self *Sidecar) harnessSaveArgs() *sidecar.MemberHarnessConfigUpdateArgs {
	return &sidecar.MemberHarnessConfigUpdateArgs{Origin: sidecar.SidecarActConfirmed, Presence: self.pageSavePresence}
}

// Asks on the screen that saved: closing it ends the question, and nothing is saved.
func (self *Sidecar) pageSavePresence(ctx context.Context, save sidecar.HarnessSave) sidecar.SidecarPresenceCheck {
	presence := self.pagePresence()
	return func(message []byte) (*bridge.WebAuthnEvidence, error) {
		if presence == nil || !presence.Held() {
			return nil, errSidecarPresenceNoSigner
		}
		openCtx, cancel := sidecarViewOpenCtx(ctx)
		defer cancel()
		if err := openCtx.Err(); err != nil {
			return nil, err
		}
		check := presence.Check(openCtx, string(save))
		if check == nil {
			return nil, errSidecarPresenceNoSigner
		}
		return check(message)
	}
}
