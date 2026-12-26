//go:build !ios_extension && !js

package sdk

// sidecar_bridge_enclave_source.go -- New enclave, Stop and Delete on Account › Bridge,
// over the core of this process or ur daemon's. The core checks every condition: what a tap
// sends is what stood beside the button, whole, and what comes back is what was made of
// it. The person's approval is the one that every request on this device has
// (sidecar_approvals.go).

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods for it (the root's cli/cmd_enclave_again.go).
const (
	sidecarControlMethodEnclaveAgainOffer  = "enclave.again_offer"
	sidecarControlMethodEnclaveAgain       = "enclave.again"
	sidecarControlMethodEnclaveAgainWait   = "enclave.again_wait"
	sidecarControlMethodEnclaveAgainCancel = "enclave.again_cancel"
)

// How long a wait on a daemon that doesn't answer rests before it asks again.
const sidecarBridgeWaitInterval = 2 * time.Second

type sidecarControlEnclaveAgainParams struct {
	Network   string                     `json:"network,omitempty"`
	Offer     *sidecar.EnclaveAgainOffer `json:"offer,omitempty"`
	EnclaveId *sidecar.Id                `json:"enclave_id,omitempty"`
}

// The core's acts for one more enclave: sidecar.EnclaveLauncher in this process, or the
// daemon's.
type sidecarBridgeLauncher interface {
	AgainOffer(ctx context.Context) (*sidecar.EnclaveAgainOffer, error)
	AgainAnswer(ctx context.Context, shown sidecar.EnclaveAgainOffer, origin sidecar.SidecarActOrigin) (*sidecar.EnclaveAgainAnswer, error)
	AgainWait(ctx context.Context, id sidecar.Id) (*sidecar.EnclaveAgainState, error)
	AgainCancel(id sidecar.Id, origin sidecar.SidecarActOrigin) error
}

type sidecarBridgeRemoteLauncher struct {
	ctx    context.Context
	remote sidecarBackend
}

func (self *sidecarBridgeRemoteLauncher) AgainOffer(ctx context.Context) (*sidecar.EnclaveAgainOffer, error) {
	return sidecarDaemonCall[sidecar.EnclaveAgainOffer](ctx, self.remote, sidecarControlMethodEnclaveAgainOffer, false, func(network string) any {
		return &sidecarControlEnclaveAgainParams{Network: network}
	})
}

func (self *sidecarBridgeRemoteLauncher) AgainAnswer(ctx context.Context, shown sidecar.EnclaveAgainOffer, origin sidecar.SidecarActOrigin) (*sidecar.EnclaveAgainAnswer, error) {
	return sidecarDaemonCall[sidecar.EnclaveAgainAnswer](ctx, self.remote, sidecarControlMethodEnclaveAgain, origin == sidecar.SidecarActConfirmed, func(network string) any {
		return &sidecarControlEnclaveAgainParams{Network: network, Offer: &shown}
	})
}

// It lasts as long as the person takes, so it has a session of its own: the app's other
// calls go on meanwhile. One that was cut off asks again.
func (self *sidecarBridgeRemoteLauncher) AgainWait(ctx context.Context, id sidecar.Id) (*sidecar.EnclaveAgainState, error) {
	for {
		params := &sidecarControlEnclaveAgainParams{Network: sidecarSupportNetwork(self.remote), EnclaveId: &id}
		state := &sidecar.EnclaveAgainState{}
		var err error
		if remote, ok := self.remote.(*sidecarRemoteBackend); ok {
			err = remote.callOnOwnSession(ctx, sidecarControlMethodEnclaveAgainWait, params, state)
		} else {
			err = self.remote.call(ctx, sidecarControlMethodEnclaveAgainWait, params, false, state)
		}
		var refusal *sidecarControlError
		if err == nil || errors.As(err, &refusal) || errors.Is(err, errSidecarRemoteClosed) {
			return state, err
		}
		if err := sidecarViewWait(ctx, sidecarBridgeWaitInterval); err != nil {
			return nil, err
		}
	}
}

func (self *sidecarBridgeRemoteLauncher) AgainCancel(id sidecar.Id, origin sidecar.SidecarActOrigin) error {
	params := &sidecarControlEnclaveAgainParams{Network: sidecarSupportNetwork(self.remote), EnclaveId: &id}
	return self.remote.call(self.ctx, sidecarControlMethodEnclaveAgainCancel, params, origin == sidecar.SidecarActConfirmed, &sidecarEnclaveLaunchResult{})
}

// See sidecarBridgeHoldsSource.
type sidecarBridgeEnclaveActs struct {
	// the launcher now, for calls that end with ctx
	launcher func(ctx context.Context) (sidecarBridgeLauncher, error)
	// has the person confirm the request on this device, as an approval's card does
	approve func(ctx context.Context, approvalId sidecar.Id, requestSha256 string) error
	// how long that may take
	approveTimeout func() time.Duration
	enclaves       func() *SidecarEnclaves
}

func newSidecarBridgeEnclaveActs(owner *Sidecar) *sidecarBridgeEnclaveActs {
	return &sidecarBridgeEnclaveActs{
		launcher: func(ctx context.Context) (sidecarBridgeLauncher, error) {
			core, remote := owner.viewBackends()
			switch {
			case core != nil:
				return core.EnclaveLauncher()
			case remote != nil:
				return &sidecarBridgeRemoteLauncher{ctx: ctx, remote: remote}, nil
			}
			return nil, errSidecarViewUnavailable
		},
		approve: func(ctx context.Context, approvalId sidecar.Id, requestSha256 string) error {
			approvals := owner.GetApprovals()
			if approvals == nil {
				return errSidecarViewUnavailable
			}
			_, err := approvals.decideRequestWithCtx(ctx, newId(approvalId), requestSha256, SidecarDecisionApprove, nil)
			return err
		},
		approveTimeout: func() time.Duration {
			if approvals := owner.GetApprovals(); approvals != nil {
				return approvals.approveTimeout()
			}
			return 0
		},
		enclaves: owner.Enclaves,
	}
}

// See sidecarBridgeHoldsSource.
func (self *sidecarBridgeEnclaveActs) makesEnclaves(ctx context.Context) (bool, error) {
	_, err := self.launcher(ctx)
	return err == nil, nil
}

// See sidecarBridgeHoldsSource.
func (self *sidecarBridgeEnclaveActs) enclaveOffer(ctx context.Context) (*sidecarBridgeOffer, error) {
	launcher, err := self.launcher(ctx)
	if err != nil {
		return nil, err
	}
	offer, err := launcher.AgainOffer(ctx)
	if err != nil {
		return nil, err
	}
	return sidecarBridgeOfferOf(offer)
}

// The reasons for the form that an app has words for.
var sidecarBridgeForms = map[string]string{
	sidecar.EnclaveFormFirst:      SidecarBridgeFormFirst,
	sidecar.EnclaveFormPrice:      SidecarBridgeFormPrice,
	sidecar.EnclaveFormDisclosure: SidecarBridgeFormDisclosure,
	sidecar.EnclaveFormNoMachine:  SidecarBridgeFormNoMachine,
	sidecar.EnclaveFormBalance:    SidecarBridgeFormBalance,
	sidecar.EnclaveFormTier:       SidecarBridgeFormTier,
}

func sidecarBridgeFormOf(form string) string {
	if formId := sidecarBridgeForms[form]; formId != "" {
		return formId
	}
	return SidecarBridgeFormUnread
}

// What stands beside the button. A tap spends the person's money, so terms that can't
// be shown whole, with the price and who can read their work, are the form's.
func sidecarBridgeOfferOf(offer *sidecar.EnclaveAgainOffer) (*sidecarBridgeOffer, error) {
	if offer.Form != "" {
		return &sidecarBridgeOffer{formId: sidecarBridgeFormOf(offer.Form)}, nil
	}
	origin, err := json.Marshal(offer)
	if err != nil {
		return nil, err
	}
	shown := &sidecarBridgeOffer{
		needsTiers: offer.NeedsTiers, name: offer.Name, machine: offer.Shape, providerId: offer.Provider,
		tierId: sidecarModelTierIdOf(offer.Tier), hourNanoUsd: offer.HourNanoUsd, origin: string(origin),
	}
	if shown.name == "" || shown.machine == "" || shown.providerId == "" || shown.tierId == "" || shown.hourNanoUsd <= 0 || math.MaxInt64 < offer.ReserveNanoUsd {
		return &sidecarBridgeOffer{formId: SidecarBridgeFormUnread}, nil
	}
	shown.monthNanoUsd = int64(offer.ReserveNanoUsd)
	return shown, nil
}

// See sidecarBridgeHoldsSource. A confirmation that the person closes takes the request
// back, and so does closing the page while it is up: this runs to its end either way.
func (self *sidecarBridgeEnclaveActs) makeEnclave(ctx context.Context, offer *sidecarBridgeOffer, filed func(enclaveId string)) (*sidecarBridgeMade, error) {
	launcher, err := self.launcher(ctx)
	if err != nil {
		return nil, err
	}
	shown := sidecar.EnclaveAgainOffer{}
	if err := sidecarEnclaveDecode(offer.origin, &shown); err != nil {
		return nil, err
	}
	answer, err := launcher.AgainAnswer(ctx, shown, sidecar.SidecarActConfirmed)
	if err != nil {
		return nil, err
	}
	switch start := answer.Start; {
	case answer.NeedsTiers:
		return &sidecarBridgeMade{step: sidecarBridgeMadeTiers}, nil
	case answer.Changed:
		return &sidecarBridgeMade{step: sidecarBridgeMadeChanged}, nil
	case answer.Form != "":
		return &sidecarBridgeMade{step: sidecarBridgeMadeForm, formId: sidecarBridgeFormOf(answer.Form)}, nil
	case start == nil || start.EnclaveId == (sidecar.Id{}) || start.ApprovalId == (sidecar.Id{}):
		return nil, sidecar.ErrEnclaveLaunchChanged
	}
	start := answer.Start
	enclaveId := start.EnclaveId.String()
	filed(enclaveId)
	step := func() string {
		openCtx, cancel := sidecarViewOpenCtx(ctx)
		defer cancel()
		askCtx, cancelAsk := context.WithTimeout(openCtx, self.approveTimeout())
		defer cancelAsk()
		err := self.approve(askCtx, start.ApprovalId, start.RequestSha256)
		if err != nil && askCtx.Err() != nil {
			// nobody answered in time, or the page is closed
			return sidecarBridgeMadeRefused
		}
		return sidecarBridgeConfirmedOf(err)
	}()
	switch step {
	case sidecarBridgeMadeElsewhere:
		return &sidecarBridgeMade{enclaveId: enclaveId, step: step}, nil
	case sidecarBridgeMadeRefused:
		if err := launcher.AgainCancel(start.EnclaveId, sidecar.SidecarActConfirmed); err != nil {
			// it may still be approved, so what becomes of it is what counts
			return &sidecarBridgeMade{enclaveId: enclaveId, step: sidecarBridgeMadeElsewhere}, nil
		}
		return &sidecarBridgeMade{enclaveId: enclaveId, step: step}, nil
	}
	return waitSidecarBridgeEnclave(ctx, launcher, start.EnclaveId)
}

// Where the person's confirmation on this device left the request: approved, refused by
// them, or elsewhere where this device could not ask or may not answer.
func sidecarBridgeConfirmedOf(err error) string {
	var unlock *sidecarApprovalUnlockError
	switch {
	case err == nil, errors.Is(err, sidecar.ErrSidecarActPending):
		return sidecarBridgeMadeApproved
	case errors.Is(err, errSidecarPresenceNoSigner):
		return sidecarBridgeMadeElsewhere
	case errors.As(err, &unlock):
		switch unlock.id {
		case SidecarUnlockDeclined, SidecarUnlockEnded, SidecarUnlockTimedOut:
			return sidecarBridgeMadeRefused
		}
		return sidecarBridgeMadeElsewhere
	}
	switch sidecarApprovalsCodeOf(err) {
	case SidecarCodeRevokeCancelled:
		return sidecarBridgeMadeRefused
	case SidecarCodeApprovalDecided, SidecarCodeApprovalUnknown:
		// another device was faster: the start says with what
		return sidecarBridgeMadeApproved
	}
	return sidecarBridgeMadeElsewhere
}

// See sidecarBridgeHoldsSource.
func (self *sidecarBridgeEnclaveActs) waitEnclave(ctx context.Context, enclaveId string) (*sidecarBridgeMade, error) {
	id, err := sidecar.ParseId(enclaveId)
	if err != nil {
		return nil, err
	}
	launcher, err := self.launcher(ctx)
	if err != nil {
		return nil, err
	}
	return waitSidecarBridgeEnclave(ctx, launcher, id)
}

func waitSidecarBridgeEnclave(ctx context.Context, launcher sidecarBridgeLauncher, id sidecar.Id) (*sidecarBridgeMade, error) {
	state, err := launcher.AgainWait(ctx, id)
	if err != nil {
		return nil, err
	}
	made := &sidecarBridgeMade{enclaveId: id.String()}
	switch {
	case state.State == sidecar.EnclaveStartCreating || state.State == sidecar.EnclaveStartMade:
		made.step = sidecarBridgeMadeApproved
	case state.State == sidecar.EnclaveStartRefused && state.Form != "":
		made.step, made.formId = sidecarBridgeMadeForm, sidecarBridgeFormOf(state.Form)
	case state.State == sidecar.EnclaveStartRefused:
		made.step = sidecarBridgeMadeRefused
	default:
		made.step = sidecarBridgeMadeFailed
	}
	return made, nil
}

// See sidecarBridgeHoldsSource.
func (self *sidecarBridgeEnclaveActs) takeBackEnclave(ctx context.Context, enclaveId string) error {
	id, err := sidecar.ParseId(enclaveId)
	if err != nil {
		return err
	}
	launcher, err := self.launcher(ctx)
	if err != nil {
		return err
	}
	return launcher.AgainCancel(id, sidecar.SidecarActConfirmed)
}

// See sidecarBridgeHoldsSource. An enclave that was started again since it was shown is
// another machine, with other work on it.
func (self *sidecarBridgeEnclaveActs) stopEnclave(ctx context.Context, enclaveId string, incarnation int64) error {
	enclaves := self.enclaves()
	reviewJson, err := enclaves.ChangePlan(enclaveId, false)
	if err != nil {
		return err
	}
	if err := sidecarBridgeReviewed(reviewJson, incarnation); err != nil {
		return err
	}
	return enclaves.Stop(reviewJson)
}

// See sidecarBridgeHoldsSource. The core's review has passed by then, so what it denies
// is what the person denied, or left without an answer.
func (self *sidecarBridgeEnclaveActs) deleteEnclave(ctx context.Context, enclaveId string, incarnation int64) (bool, error) {
	enclaves := self.enclaves()
	reviewJson, err := enclaves.ChangePlan(enclaveId, true)
	if err != nil {
		return false, err
	}
	if err := sidecarBridgeReviewed(reviewJson, incarnation); err != nil {
		return false, err
	}
	err = enclaves.Delete(reviewJson)
	if sidecarControlErrorIs(err, sidecar.ErrSidecarGateDenied) {
		return false, nil
	}
	return err == nil, err
}

// Whether the core's review is of the incarnation that was shown. A deletion names the
// last one that was let in, which is an earlier one where a start since then failed.
func sidecarBridgeReviewed(reviewJson string, incarnation int64) error {
	review := &sidecar.EnclaveLifecycleReview{}
	if err := sidecarEnclaveDecode(reviewJson, review); err != nil {
		return err
	}
	if incarnation < 0 || uint64(incarnation) < review.Target.Incarnation || !review.Remove && review.Target.Incarnation != uint64(incarnation) {
		return sidecar.ErrEnclaveSettingsConflict
	}
	return nil
}
