//go:build js && sidecar_page && !ios_extension

package sdk

// sidecar_harness_save_page.go -- what a person saves on ur.io's page for their agents. The core decides which of
// these saves takes the browser's own key, and asks it over what is saved.

import (
	"context"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

type sidecarFramePresenceKey struct{}

// nil inside for a sheet that has no key: it asks nobody, and not the page in its place
type sidecarFramePresence struct{ presence SidecarPagePresence }

// ctx for an act of the key origin's own sheet: the core has one way to ask, which is the page's, and what such an act
// saves is asked through presence, beside the sheet's words.
func withSidecarFramePresence(ctx context.Context, presence SidecarPagePresence) context.Context {
	return context.WithValue(ctx, sidecarFramePresenceKey{}, &sidecarFramePresence{presence: presence})
}

// Asks on the screen that saved: closing it ends the question, and nothing is saved. What turns automatic approvals on is
// asked for by the key origin's own sheet alone, whose words the page can't change.
func (self *Sidecar) pageSavePresence(ctx context.Context, step *sidecar.HarnessSaveStep) sidecar.SidecarPresenceCheck {
	if asked, _ := ctx.Value(sidecarSaveAskedKey{}).(*bool); asked != nil {
		*asked = true
	}
	framed, _ := ctx.Value(sidecarFramePresenceKey{}).(*sidecarFramePresence)
	if step.Save == sidecar.HarnessSaveApprovals && framed == nil {
		return nil
	}
	presence := self.pagePresence()
	if framed != nil {
		presence = framed.presence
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

// Asks for the person's press alone, on the screen whose act it is: closing it ends the question.
func (self *Sidecar) pageSavePress(ctx context.Context, step *sidecar.HarnessSaveStep) error {
	presence := self.pagePresence()
	if framed, _ := ctx.Value(sidecarFramePresenceKey{}).(*sidecarFramePresence); framed != nil {
		presence = framed.presence
	}
	if presence == nil {
		return errSidecarPresenceNoSigner
	}
	openCtx, cancel := sidecarViewOpenCtx(ctx)
	defer cancel()
	if err := openCtx.Err(); err != nil {
		return err
	}
	return presence.Press(openCtx, string(step.Save), step.Facts)
}
