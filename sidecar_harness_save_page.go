//go:build js && sidecar_page && !ios_extension

package sdk

// sidecar_harness_save_page.go -- what a person saves on ur.io's page for their agents. The core decides which of
// these saves takes the browser's own key, and asks it over what is saved.

import (
	"context"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The browser's key as a sheet of the key origin's own asks for it, beside what that sheet says.
type sidecarSheetPresenceKey struct{}

// Asks on the screen that saved: closing it ends the question, and nothing is saved. What turns automatic approvals on is
// asked for by the key origin's own sheet alone, whose words the page can't change.
func (self *Sidecar) pageSavePresence(ctx context.Context, step *sidecar.HarnessSaveStep) sidecar.SidecarPresenceCheck {
	if asked, _ := ctx.Value(sidecarSaveAskedKey{}).(*bool); asked != nil {
		*asked = true
	}
	presence, inSheet := ctx.Value(sidecarSheetPresenceKey{}).(SidecarPagePresence)
	if step.Save == sidecar.HarnessSaveApprovals && !inSheet {
		return nil
	}
	if !inSheet {
		presence = self.pagePresence()
	}
	return func(message []byte) (*bridge.WebAuthnEvidence, error) {
		if presence == nil || !presence.Held() {
			return nil, errSidecarPresenceNoSigner
		}
		openCtx, cancel := sidecarViewOpenCtx(ctx)
		defer cancel()
		if err := openCtx.Err(); err != nil {
			return nil, err
		}
		check := presence.Check(openCtx, string(step.Save), step.Accepts)
		if check == nil {
			return nil, errSidecarPresenceNoSigner
		}
		return check(message)
	}
}
