//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// CreateRecoveryCode binds a fresh code after the person confirms in a local
// app. It signs a first binding or a routine rebind under the core's consent
// and presence checks. The result's Value is the 12 words for the app to show
// once. Treat Value as a secret and do not log or keep it. A signed binding
// awaiting a post or cosigns still answers the words with its status in
// Message. An app of ur daemon draws the words itself and sends their public
// keys alone (sidecar_recovery_daemon.go). SidecarCodeRecoveryUnconfirmed
// answers no words: the daemon's answer was lost, and the person makes another
// code. ur daemon asks the person to unlock the computer for a new code; a
// SidecarUnlock* code says why it was not unlocked (SidecarUnlockKindOf), and no
// code was made. A sign-in goes on without one. A nil callback creates nothing.
func (self *SidecarApprovals) CreateRecoveryCode(callback SidecarResultCallback) {
	if callback == nil {
		return
	}
	trace(func() {
		// A UI callback can panic with its own result text. Keep that text
		// out of the application's panic diagnostics on this secret path.
		delivery := connect.NewApiCallback[*SidecarResult](func(result *SidecarResult, err error) {
			trace(func() { callback.Result(result, err) })
		})
		sidecarApprovalsAnswerWithin(self, self.settings.CallTimeout+self.settings.UnlockTimeout, func(ctx context.Context) *SidecarResult {
			if err := self.callErr(); err != nil {
				return sidecarApprovalsResultOf("", err)
			}
			return sidecarRecoveryCodeResultOf(self.newRecoveryCode(ctx))
		}, delivery)
	})
}

func sidecarRecoveryCodeResultOf(rotation *sidecar.RecoveryRotation, err error) *SidecarResult {
	if rotation != nil {
		defer clear(rotation.Words)
	}
	var refusal *sidecarDeviceRefusalError
	switch {
	case errors.As(err, &refusal) && strings.HasPrefix(refusal.code, sidecar.HarnessLinkUnlockPrefix):
		return &SidecarResult{Code: sidecarHarnessLinkId(refusal.code), Message: "no recovery code was made: the computer was not unlocked for it"}
	case errors.Is(err, errSidecarRecoveryUnconfirmed):
		return &SidecarResult{Code: SidecarCodeRecoveryUnconfirmed, Message: err.Error()}
	case errors.Is(err, sidecar.ErrSidecarOtherMember), errors.Is(err, errSidecarRemoteNoMethod):
		return sidecarResultOf("", err)
	case errors.Is(err, sidecar.ErrSidecarNoIdentity), errors.Is(err, errSidecarRecoveryAnchorReply):
		return &SidecarResult{Code: SidecarCodeUnavailable, Message: err.Error()}
	case errors.Is(err, sidecar.ErrRecoveryBindingNotReady), errors.Is(err, sidecar.ErrRecoveryBindingGated),
		errors.Is(err, sidecar.ErrRecoveryBindingRolesOff):
		return &SidecarResult{Code: SidecarCodeFailedPrecondition, Message: err.Error()}
	case errors.Is(err, sidecar.ErrRecoveryBindingNotEligible):
		return &SidecarResult{Code: SidecarCodeApprovalNotEligible, Message: err.Error()}
	case err != nil && !errors.Is(err, sidecar.ErrSidecarActPending):
		return sidecarApprovalsResultOf("", err)
	}
	if rotation == nil || len(rotation.Words) != 12 {
		return &SidecarResult{Code: SidecarCodeUnavailable, Message: "the recovery code was not returned"}
	}
	result := sidecarApprovalsResultOf(strings.Join(rotation.Words, " "), err)
	var notes []string
	if result.Message != "" {
		notes = append(notes, result.Message)
	}
	if len(rotation.ProposalId) != 0 {
		note := "This code doesn't count yet: an Owner or Admin must approve it first (change " + hex.EncodeToString(rotation.ProposalId) + ")."
		if len(rotation.PreviousKeySha256) != 0 {
			note += " Your old code works until then."
		}
		notes = append(notes, note)
	} else if !rotation.Pending && rotation.RewrapPending {
		notes = append(notes, "Recovery wraps are not ready yet.")
	}
	if len(rotation.PreviousKeySha256) != 0 {
		notes = append(notes, sidecar.RecoveryBackupRule)
	}
	result.Message = strings.Join(notes, " ")
	return result
}
