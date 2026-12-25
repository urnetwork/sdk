//go:build !ios_extension && !js

package sdk

import (
	"bytes"
	"context"
	"errors"
	"math"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

const (
	SidecarRecoveryPhasePending  = "pending"
	SidecarRecoveryPhaseAdmitted = "admitted"
	SidecarRecoveryPhaseAnchored = "anchored"
	SidecarRecoveryPhaseStopped  = "stopped"
)

const (
	// Not answered any more: ur daemon does each of these for its app.
	SidecarCodeRecoveryLocalOnly = "RECOVERY_LOCAL_ONLY"
	SidecarCodeRecoveryWords     = "RECOVERY_CODE_WORDS"
	SidecarCodeRecoveryChecksum  = "RECOVERY_CODE_CHECKSUM"
	// Five wrong codes or passes in ten minutes: none is tried until the oldest is ten minutes old, not the right one either.
	SidecarCodeRecoveryTooMany         = "RECOVERY_TOO_MANY"
	SidecarCodeRecoveryCodeNotCurrent  = "RECOVERY_CODE_NOT_CURRENT"
	SidecarCodeRecoveryOtherAttempt    = "RECOVERY_OTHER_ATTEMPT"
	SidecarCodeRecoveryAlreadyAdmitted = "RECOVERY_ALREADY_ADMITTED"
	SidecarCodeRecoveryNotReady        = "RECOVERY_NOT_READY"
	SidecarCodeRecoveryRefused         = "RECOVERY_REFUSED"
	SidecarCodeRecoveryStopped         = "RECOVERY_STOPPED"
	// This device was let in and removed since. No code lets it in again before the
	// person signs in on it as a new device.
	SidecarCodeRecoveryRemoved = "RECOVERY_REMOVED"
	SidecarCodeRecoveryRetry   = "RECOVERY_RETRY"
)

const sidecarRecoveryCallTimeout = 30 * time.Second

// SidecarRecoveryResult describes one recovery call, never the code or
// the key it derives. Admitted means the admission landed but its recovery
// anchor has not passed. Only Anchored reports an established anchor.
type SidecarRecoveryResult struct {
	// Ok reports an anchored call whose recovery pass returned without error.
	// Pending and Admitted are valid progress, not success or standing.
	Ok bool `json:"ok"`
	// Phase is one of SidecarRecoveryPhase* or empty for a preflight refusal.
	Phase string `json:"phase,omitempty"`
	// Code is a fixed SidecarCodeRecovery* outcome, SidecarErrorOtherMember or
	// SidecarErrorUnsupported, not server or parser text, or a SidecarVault* or
	// SidecarStorage* value while nothing could be begun for that.
	Code string `json:"code,omitempty"`

	MemberId             *Id    `json:"member_id,omitempty"`
	StatementId          []byte `json:"statement_id,omitempty"`
	Proposal             bool   `json:"proposal,omitempty"`
	PostedVersion        int64  `json:"posted_version,omitempty"`
	ActivatesAfterMillis int64  `json:"activates_after_millis,omitempty"`
	OfferRotate          bool   `json:"offer_rotate,omitempty"`
}

// SidecarRecoveryResultCallback gets a single result. The error argument is
// nil, including on refusal. No raw error text crosses this binding.
type SidecarRecoveryResultCallback connect.ApiCallback[*SidecarRecoveryResult]

// RecoverWithCode is this native app's attended Recover submission. The
// profile must already have signed in and enrolled its own child. Call only
// when the person submits this profile's recovery form. Never bridge the input
// to a Worker, log or saved form. The caller owns the input slice and may clear
// it as soon as this returns. The SDK parses before starting any recovery work
// and does not retain the words across the asynchronous call. An app of ur
// daemon sends them to it once, on a session of this call's own, after the
// daemon has named the signed-in person as its sidecar's
// (sidecar_recovery_daemon.go).
// The person enters them again after admission because the SDK stores neither
// the code nor its keys. A nil callback starts nothing.
func (self *Sidecar) RecoverWithCode(words []byte, callback SidecarRecoveryResultCallback) {
	if callback == nil {
		return
	}
	if self == nil {
		go deliverSidecarRecoveryResult(callback, &SidecarRecoveryResult{Code: SidecarCodeRecoveryNotReady})
		return
	}
	local, remote, closed := self.recoveryBackends()
	if closed || self.ctx == nil || self.ctx.Err() != nil || local == nil && remote == nil {
		go deliverSidecarRecoveryResult(callback, &SidecarRecoveryResult{Code: SidecarCodeRecoveryNotReady})
		return
	}

	// Do not close over words in a goroutine, a deferred prompt, or a result.
	code, err := sidecar.ParseRecoveryCode(string(words))
	if err != nil {
		go deliverSidecarRecoveryResult(callback, sidecarAppRecoveryResult(nil, err))
		return
	}
	if remote != nil {
		go func() {
			ctx, cancel := context.WithTimeout(self.ctx, sidecarRecoveryCallTimeout)
			defer cancel()
			deliverSidecarRecoveryResult(callback, runSidecarAppRecovery(ctx, code, func(ctx context.Context, code *sidecar.RecoveryCode) (*sidecar.SidecarRecovery, error) {
				return sidecarRecoverOverDaemon(ctx, remote, self.signedInMember, code)
			}))
		}()
		return
	}
	expected := local.Identity()
	if expected == nil {
		code.Erase()
		go deliverSidecarRecoveryResult(callback, &SidecarRecoveryResult{Code: SidecarCodeRecoveryNotReady})
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(self.ctx, sidecarRecoveryCallTimeout)
		defer cancel()
		result := runSidecarAppRecovery(ctx, code, func(ctx context.Context, code *sidecar.RecoveryCode) (*sidecar.SidecarRecovery, error) {
			current, remote, closed := self.recoveryBackends()
			if closed || current != local || remote != nil || !sameSidecarRecoveryProfile(expected, local.Identity()) {
				return nil, sidecar.ErrSidecarNoIdentity
			}
			// The core, not this adapter, binds the signed-in member, judges
			// signatures and timing, and verifies the genesis before writes.
			return local.RecoverWithCode(ctx, code, sidecar.SidecarActConfirmed)
		})
		deliverSidecarRecoveryResult(callback, result)
	}()
}

// Close marks the handle closed before it drains listeners and cancels its
// context. Both snapshots must see that earlier transition.
func (self *Sidecar) recoveryBackends() (local *sidecar.Sidecar, remote sidecarBackend, closed bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.local, self.remote, self.closed
}

func sameSidecarRecoveryProfile(expected, current *sidecar.SidecarIdentity) bool {
	return expected != nil && current != nil && expected.NetworkId == current.NetworkId && expected.SidecarId == current.SidecarId &&
		expected.ClientId == current.ClientId && expected.Generation == current.Generation
}

// The core also erases the code. This catches the SDK exits before delegation
// and a panic without evaluating any of its contents for diagnostics.
func runSidecarAppRecovery(ctx context.Context, code *sidecar.RecoveryCode, run func(context.Context, *sidecar.RecoveryCode) (*sidecar.SidecarRecovery, error)) (result *SidecarRecoveryResult) {
	defer func() {
		if recover() != nil {
			result = &SidecarRecoveryResult{Code: SidecarCodeRecoveryRetry}
		}
	}()
	defer code.Erase()
	if err := ctx.Err(); err != nil {
		return sidecarAppRecoveryResult(nil, err)
	}
	recovery, err := run(ctx, code)
	result = sidecarAppRecoveryResult(recovery, err)
	if recovery == nil && (result.Code == SidecarCodeRecoveryNotReady || result.Code == SidecarCodeRecoveryRetry) {
		// nothing was begun, and it was refused for nothing of the code's
		if reason := sidecarVaultWaitingIn(ctx, err); reason != "" {
			result.Code = reason
		}
	}
	return result
}

func deliverSidecarRecoveryResult(callback SidecarRecoveryResultCallback, result *SidecarRecoveryResult) {
	// A host callback may throw with its own input in the exception. Do not
	// format that exception or return it through a second invocation.
	defer func() { _ = recover() }()
	callback.Result(result, nil)
}

func sidecarAppRecoveryResult(recovery *sidecar.SidecarRecovery, err error) *SidecarRecoveryResult {
	result := &SidecarRecoveryResult{Code: sidecarAppRecoveryCode(err)}
	if recovery == nil {
		if result.Code == "" {
			result.Code = SidecarCodeRecoveryRetry
		}
		return result
	}
	switch recovery.Phase {
	case sidecar.SidecarRecoveryPending:
		result.Phase = SidecarRecoveryPhasePending
	case sidecar.SidecarRecoveryAdmitted:
		result.Phase = SidecarRecoveryPhaseAdmitted
	case sidecar.SidecarRecoveryAnchored:
		result.Phase = SidecarRecoveryPhaseAnchored
		result.Ok = err == nil
		result.OfferRotate = result.Ok && recovery.OfferRotate
	case sidecar.SidecarRecoveryStopped:
		result.Phase = SidecarRecoveryPhaseStopped
		result.Code = SidecarCodeRecoveryStopped
	default:
		return &SidecarRecoveryResult{Code: SidecarCodeRecoveryRetry}
	}
	if recovery.MemberId != (sidecar.Id{}) {
		result.MemberId = newId([16]byte(recovery.MemberId))
	}
	if len(recovery.StatementId) == 32 {
		result.StatementId = bytes.Clone(recovery.StatementId)
	}
	result.Proposal = recovery.Proposal
	if recovery.Entry != nil {
		result.PostedVersion = int64(min(recovery.Entry.GetVersion(), math.MaxInt64))
	}
	if result.Phase == SidecarRecoveryPhasePending && !recovery.ActivatesAfter.IsZero() {
		result.ActivatesAfterMillis = recovery.ActivatesAfter.UnixMilli()
	}
	return result
}

func sidecarAppRecoveryCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, sidecar.ErrSidecarOtherMember):
		return SidecarErrorOtherMember
	case errors.Is(err, errSidecarRemoteNoMethod):
		return SidecarErrorUnsupported
	case errors.Is(err, sidecar.ErrRecoveryCodeWords):
		return SidecarCodeRecoveryWords
	case errors.Is(err, sidecar.ErrRecoveryCodeChecksum):
		return SidecarCodeRecoveryChecksum
	case errors.Is(err, sidecar.ErrSidecarPassLimited):
		return SidecarCodeRecoveryTooMany
	case errors.Is(err, sidecar.ErrSidecarRecoveryUnbound):
		// No binding and another binding intentionally look alike.
		return SidecarCodeRecoveryCodeNotCurrent
	case errors.Is(err, sidecar.ErrSidecarRecoveryOtherCode):
		return SidecarCodeRecoveryOtherAttempt
	case errors.Is(err, sidecar.ErrSidecarRecoveryAdmitted):
		return SidecarCodeRecoveryAlreadyAdmitted
	case errors.Is(err, sidecar.ErrSidecarNoIdentity), errors.Is(err, sidecar.ErrSidecarActNoAuthority),
		errors.Is(err, sidecar.ErrSidecarRecoveryUnavailable):
		return SidecarCodeRecoveryNotReady
	case errors.Is(err, sidecar.ErrSidecarRecoveryRefused), errors.Is(err, sidecar.ErrSidecarActRefused),
		errors.Is(err, sidecar.ErrSidecarActMode), errors.Is(err, sidecar.ErrDaemonMethodPersonOnly):
		return SidecarCodeRecoveryRefused
	case errors.Is(err, sidecar.ErrSidecarRecoveryStopped):
		return SidecarCodeRecoveryStopped
	case errors.Is(err, sidecar.ErrSidecarRevoked):
		return SidecarCodeRecoveryRemoved
	default:
		return SidecarCodeRecoveryRetry
	}
}
