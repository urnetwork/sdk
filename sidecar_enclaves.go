//go:build !ios_extension && (!js || sidecar_page)

// The app's enclave cards and reviews (§11 and §15.3). Plans make no
// changes. The app presents the plan and calls its matching action from
// the person's confirmation. The device verifies the terms again before
// acting. These methods neither acknowledge disclosures nor sign approvals.
package sdk

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/urnetwork/sidecar"
)

// The network's enclaves for the apps. Made once per Sidecar and safe for
// concurrent use. Mailbox confirmation consumes the one displayed review.
type SidecarEnclaves struct {
	terminal        *sidecarSshControl
	args            *sidecarComputeArgs
	stateLock       sync.Mutex
	mailbox         *sidecar.EnclaveMailboxPlan
	mailboxPlanning bool
	mailboxConflict bool
	keeper          sidecarEnclavePending[sidecar.EnclaveKeeperReview]
	egress          sidecarEnclavePending[sidecar.EnclaveEgressReview]
	held            sidecarEnclavePending[sidecar.HarnessReleaseList]
	// has the person answer the request of their act on the screen itself, nil where the
	// approvals' own cards ask them
	askPerson sidecar.EnclaveAsk
}

// The wrapper over args. It runs under the Sidecar's stateLock, so it only builds.
func newSidecarEnclaves(args *sidecarComputeArgs) *SidecarEnclaves {
	return &SidecarEnclaves{args: args}
}

// One confirmed act of the daemon's, a launch, a start, a stop or a removal, or a launch's key. It waits for the person's
// approval, which they may give on another device for as long as the approval stands, and the daemon goes on with it after
// the app is gone. So it runs on a control session of its own with no bound, as ur's does: given up, it would read as
// nothing changed while a later approval still changed the enclave, and asked again it could launch a second one. The
// app's other calls neither wait for it nor bound it (DESIGN.md §5.8).
func (self *SidecarEnclaves) act(ctx context.Context, method string, params any, result any) error {
	return sidecarCallApart(ctx, self.args.remote, method, params, true, result)
}

// The daemon uses the network selected by this backend. All actions
// carry the exact plan. They cannot select a second network on the wire.
type sidecarEnclaveLaunch struct {
	Network string                       `json:"network,omitempty"`
	Spec    sidecar.EnclaveLaunchSpec    `json:"spec"`
	Review  *sidecar.EnclaveLaunchReview `json:"review,omitempty"`
}

// Successful submission identifies the same stable enclave on both paths.
type sidecarEnclaveLaunchResult struct {
	EnclaveId string `json:"enclave_id"`
}

// A stop or removal. Only the latter asks the device for a kind 22 decision.
type sidecarEnclaveChange struct {
	Network   string                          `json:"network,omitempty"`
	EnclaveId sidecar.Id                      `json:"enclave_id"`
	Remove    bool                            `json:"remove"`
	Review    *sidecar.EnclaveLifecycleReview `json:"review,omitempty"`
}

// A personal grant or withdrawal on the member's own device.
type sidecarEnclaveMailbox struct {
	Network string                      `json:"network,omitempty"`
	Revoke  bool                        `json:"revoke"`
	Review  *sidecar.EnclaveMailboxPlan `json:"review,omitempty"`
}

// Only public card fields cross the daemon boundary.
type sidecarEnclaveList struct {
	Cards []*sidecar.EnclaveSummary `json:"cards"`
}

// The owner's cancellation ends calls, including outstanding approvals.
func (self *SidecarEnclaves) context() (context.Context, error) {
	if self == nil || self.args == nil || self.args.local == nil && self.args.remote == nil {
		return nil, ErrSidecarComputeNotBuilt
	}
	ctx := self.args.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return ctx, ctx.Err()
}

// Only a single JSON value in the public schema may be reviewed.
func sidecarEnclaveDecode(text string, value any) error {
	if !strings.HasPrefix(strings.TrimSpace(text), "{") || !json.Valid([]byte(text)) {
		return sidecar.ErrEnclaveSettingsInvalid
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return sidecar.ErrEnclaveSettingsInvalid
	}
	return nil
}

// Marshal the same typed result from the device or the daemon.
func sidecarEnclaveJson(value any) (string, error) {
	encoded, err := json.Marshal(value)
	return string(encoded), err
}

// Public cards for the member, including saved names and running costs.
func (self *SidecarEnclaves) List() (string, error) {
	return traceWithReturnError(func() (string, error) {
		ctx, err := self.context()
		if err != nil {
			return "", err
		}
		cards, err := self.summaries(ctx)
		if err != nil {
			return "", err
		}
		if cards == nil {
			cards = []*sidecar.EnclaveSummary{}
		}
		return sidecarEnclaveJson(cards)
	})
}

func (self *SidecarEnclaves) summaries(ctx context.Context) ([]*sidecar.EnclaveSummary, error) {
	if self.args.local != nil {
		cards, err := self.args.local.EnclaveSummaries(ctx, "", "")
		if err == nil {
			// The daemon's pass does this on a computer. The list is right without it, and the next one tries again.
			_ = self.args.local.FinishEnclaveStarts(ctx, cards)
		}
		return cards, err
	}
	result := &sidecarEnclaveList{}
	err := self.args.remote.call(ctx, "enclave.list", &sidecarControlNetworkParams{Network: sidecarSupportNetwork(self.args.remote)}, false, result)
	return result.Cards, err
}

// The verified catalog on this network. A machine read starts neither
// a quote nor a purchase. Missing rates are ineligible for comparison.
func (self *SidecarEnclaves) Machines() (string, error) {
	return traceWithReturnError(func() (string, error) {
		ctx, err := self.context()
		if err != nil {
			return "", err
		}
		var offers []*sidecar.EnclaveShape
		if self.args.local != nil {
			launcher, err := self.args.local.EnclaveLauncher()
			if err != nil {
				return "", err
			}
			offers, err = launcher.Machines(ctx)
			if err != nil {
				return "", err
			}
		} else {
			params := &sidecarControlNetworkParams{Network: sidecarSupportNetwork(self.args.remote)}
			if err := self.args.remote.call(ctx, "enclave.machines", params, false, &offers); err != nil {
				return "", err
			}
		}
		ordered, err := sidecar.EnclaveMachinesInOrder(offers)
		if err != nil {
			return "", err
		}
		return sidecarEnclaveJson(ordered)
	})
}

// The current brokered room for network mail. Empty, unverified and
// personal cloud offers do not authorize the app to select a default.
func (self *SidecarEnclaves) IndexerShape() (string, error) {
	return traceWithReturnError(func() (string, error) {
		ctx, err := self.context()
		if err != nil {
			return "", err
		}
		return self.indexerShape(ctx)
	})
}

func (self *SidecarEnclaves) indexerShape(ctx context.Context) (string, error) {
	if _, err := self.context(); err != nil {
		return "", err
	}
	if self.args.local != nil {
		launcher, err := self.args.local.EnclaveLauncher()
		if err != nil {
			return "", err
		}
		return launcher.IndexerShape(ctx)
	}
	answer := &struct {
		Shape string `json:"indexer_shape"`
	}{}
	params := &sidecarControlNetworkParams{Network: sidecarSupportNetwork(self.args.remote)}
	if err := self.args.remote.call(ctx, "enclave.indexer_shape", params, false, answer); err != nil {
		return "", err
	}
	rooms := sidecar.DefaultEnclaveIndexerShapeSettings()
	if answer.Shape == "" || answer.Shape != rooms.DefaultShapeId && answer.Shape != rooms.StepUpShapeId {
		return "", sidecar.ErrEnclaveIndexerUnavailable
	}
	return answer.Shape, nil
}

// Preview a new machine or a start. Show the role, provider disclosure,
// hourly rate and exact reserve. Keep this JSON for Create or Start.
func (self *SidecarEnclaves) LaunchPlan(specJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		ctx, err := self.context()
		if err != nil {
			return "", err
		}
		request := &sidecarEnclaveLaunch{Network: sidecarSupportNetwork(self.args.remote)}
		if err := sidecarEnclaveDecode(specJson, &request.Spec); err != nil {
			return "", err
		}
		if (request.Spec.StartId == (sidecar.Id{})) != (request.Spec.Provider != "") {
			return "", sidecar.ErrEnclaveLaunchChanged
		}
		if self.args.local != nil {
			launcher, err := self.args.local.EnclaveLauncher()
			if err != nil {
				return "", err
			}
			request.Review, err = launcher.Plan(ctx, request.Spec)
			if err != nil {
				return "", err
			}
		} else {
			review := &sidecar.EnclaveLaunchReview{}
			if err := self.args.remote.call(ctx, "enclave.launch_plan", request, false, review); err != nil {
				return "", err
			}
			request.Review = review
		}
		if request.Review == nil || request.Review.EnclaveId == (sidecar.Id{}) || request.Review.Name != request.Spec.Name ||
			request.Spec.Provider != "" && request.Spec.Provider != request.Review.Provider ||
			request.Spec.StartId != (sidecar.Id{}) && request.Spec.StartId != request.Review.EnclaveId {
			return "", sidecar.ErrEnclaveLaunchChanged
		}
		return sidecarEnclaveJson(request)
	})
}

// The application confirmed the exact new enclave shown by LaunchPlan. One whose review says needs_key, the network's
// indexer, takes the sign-in of the Owner or Admin the device belongs to, on the Api given to Team().SetApi.
func (self *SidecarEnclaves) Create(planJson string) (string, error) {
	return traceWithReturnError(func() (string, error) { return self.launch(planJson, false) })
}

// The application confirmed a new incarnation of the reviewed stopped enclave.
func (self *SidecarEnclaves) Start(planJson string) (string, error) {
	return traceWithReturnError(func() (string, error) { return self.launch(planJson, true) })
}

// The two launch operations cannot confirm each other's plans. The device
// handles disclosure and approval checks before a provider effect is run.
func (self *SidecarEnclaves) launch(planJson string, start bool) (string, error) {
	ctx, err := self.context()
	if err != nil {
		return "", err
	}
	request := &sidecarEnclaveLaunch{}
	if err := sidecarEnclaveDecode(planJson, request); err != nil {
		return "", err
	}
	review := request.Review
	if request.Network != sidecarSupportNetwork(self.args.remote) || review == nil || review.EnclaveId == (sidecar.Id{}) || review.Name != request.Spec.Name ||
		request.Spec.Provider != "" && request.Spec.Provider != review.Provider ||
		start == (request.Spec.Provider != "") || start != (request.Spec.StartId != (sidecar.Id{})) || start && request.Spec.StartId != review.EnclaveId {
		return "", sidecar.ErrEnclaveLaunchChanged
	}
	result := &sidecarEnclaveLaunchResult{}
	if self.args.local != nil {
		launcher, err := self.args.local.EnclaveLauncher()
		if err != nil {
			return "", err
		}
		launchCtx := sidecar.WithEnclavePresence(ctx, self.args.presence)
		if err := self.launchWithKey(launchCtx, request.Network, review, func(ctx context.Context) error {
			return launcher.Launch(ctx, request.Spec, *review, sidecar.SidecarActConfirmed)
		}); err != nil {
			return "", err
		}
		result.EnclaveId = review.EnclaveId.String()
	} else {
		if err := self.launchWithKey(ctx, request.Network, review, func(ctx context.Context) error {
			return self.act(ctx, "enclave.launch", request, result)
		}); err != nil {
			return "", err
		}
		if result.EnclaveId != review.EnclaveId.String() {
			return "", sidecar.ErrEnclaveLaunchChanged
		}
	}
	return sidecarEnclaveJson(result)
}

// Preview an exact running subject before stopping or deleting it.
func (self *SidecarEnclaves) ChangePlan(enclaveId string, remove bool) (string, error) {
	return traceWithReturnError(func() (string, error) {
		ctx, err := self.context()
		if err != nil {
			return "", err
		}
		id, err := sidecar.ParseId(enclaveId)
		if err != nil || id == (sidecar.Id{}) {
			return "", sidecar.ErrEnclaveSettingsInvalid
		}
		review := &sidecar.EnclaveLifecycleReview{}
		if self.args.local != nil {
			lifecycle, err := self.args.local.EnclaveLifecycle()
			if err != nil {
				return "", err
			}
			review, err = lifecycle.ReviewChange(ctx, id, remove)
			if err != nil {
				return "", err
			}
		} else {
			request := &sidecarEnclaveChange{Network: sidecarSupportNetwork(self.args.remote), EnclaveId: id, Remove: remove}
			if err := self.args.remote.call(ctx, "enclave.change_plan", request, false, review); err != nil {
				return "", err
			}
		}
		if review == nil || review.Target.EnclaveId != id || review.Remove != remove {
			return "", sidecar.ErrEnclaveSettingsConflict
		}
		return sidecarEnclaveJson(review)
	})
}

// Stop the reviewed incarnation, retaining its settings.
func (self *SidecarEnclaves) Stop(reviewJson string) error {
	return traceWithError(func() error { return self.change(reviewJson, false) })
}

// Ask for approval to remove the reviewed enclave and its settings.
func (self *SidecarEnclaves) Delete(reviewJson string) error {
	return traceWithError(func() error { return self.change(reviewJson, true) })
}

// Check the effect and guest before dispatch to the device's own gate.
func (self *SidecarEnclaves) change(reviewJson string, remove bool) error {
	ctx, err := self.context()
	if err != nil {
		return err
	}
	review := &sidecar.EnclaveLifecycleReview{}
	if err := sidecarEnclaveDecode(reviewJson, review); err != nil {
		return err
	}
	// only a removal may name no device: no machine of that enclave was ever let in
	if review.Target.EnclaveId == (sidecar.Id{}) || review.Target.SidecarId == (sidecar.Id{}) && !remove ||
		review.Target.Incarnation == 0 || review.Remove != remove {
		return sidecar.ErrEnclaveSettingsConflict
	}
	if self.args.local != nil {
		lifecycle, err := self.args.local.EnclaveLifecycle()
		if err != nil {
			return err
		}
		return lifecycle.ConfirmChange(sidecar.WithEnclavePresence(ctx, self.args.presence), *review, sidecar.SidecarActConfirmed)
	}
	request := &sidecarEnclaveChange{Network: sidecarSupportNetwork(self.args.remote), EnclaveId: review.Target.EnclaveId, Remove: remove, Review: review}
	return self.act(ctx, "enclave.change", request, &struct{}{})
}

// Preview the exact personal mailbox and reader. A conflicting concurrent
// preview invalidates both sheets. Neither may confirm the other's terms.
func (self *SidecarEnclaves) MailboxPlan(on bool) (string, error) {
	return traceWithReturnError(func() (string, error) {
		self.stateLock.Lock()
		if self.mailboxPlanning {
			self.mailboxConflict = true
			self.stateLock.Unlock()
			return "", sidecar.ErrEnclaveSettingsConflict
		}
		previous := self.mailbox
		self.mailbox = nil
		self.mailboxPlanning = true
		self.stateLock.Unlock()

		review, err := self.mailboxReview(on)
		var result string
		if err == nil {
			result, err = sidecarEnclaveJson(review)
		}

		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.mailboxPlanning = false
		conflict := self.mailboxConflict
		self.mailboxConflict = false
		if err != nil {
			return "", err
		}
		if conflict || previous != nil && *previous != *review {
			return "", sidecar.ErrEnclaveSettingsConflict
		}
		self.mailbox = review
		return result, nil
	})
}

// A fresh review must identify the network, member and reader. A retry
// after clearing a grant identifies the mailbox instead of the provider.
func (self *SidecarEnclaves) mailboxReview(on bool) (*sidecar.EnclaveMailboxPlan, error) {
	ctx, err := self.context()
	if err != nil {
		return nil, err
	}
	review := &sidecar.EnclaveMailboxPlan{}
	if self.args.local != nil {
		grant, err := self.args.local.EnclaveIndexerGrant()
		if err != nil {
			return nil, err
		}
		review, err = grant.Plan(ctx, !on, false)
		if err != nil {
			return nil, err
		}
	} else {
		if err := self.args.remote.call(ctx, "mail.indexer_plan", &sidecarEnclaveMailbox{Network: sidecarSupportNetwork(self.args.remote), Revoke: !on}, false, review); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if review == nil || review.Revoke == on || review.MemberId == (sidecar.Id{}) || review.NetworkId == (sidecar.Id{}) || review.Consent.EnclaveId == (sidecar.Id{}) {
		return nil, sidecar.ErrEnclaveSettingsConflict
	}
	if on {
		if review.Consent.Provider == "" || review.MailboxId == (sidecar.Id{}) || review.SidecarId == (sidecar.Id{}) || review.DisclosureVersion == 0 {
			return nil, sidecar.ErrEnclaveSettingsConflict
		}
	} else if review.Consent.Provider == "" && review.MailboxId == (sidecar.Id{}) {
		return nil, sidecar.ErrEnclaveSettingsConflict
	}
	return review, nil
}

// The member's own confirmation of the displayed grant or withdrawal.
// A failed or canceled confirmation also requires another review.
func (self *SidecarEnclaves) GrantMailbox(on bool) error {
	return traceWithError(func() error {
		ctx, err := self.context()
		if err != nil {
			return err
		}
		self.stateLock.Lock()
		if self.mailboxPlanning {
			self.mailboxConflict = true
		}
		review := self.mailbox
		self.mailbox = nil
		self.stateLock.Unlock()
		if review == nil || review.Revoke == on {
			return sidecar.ErrEnclaveSettingsConflict
		}
		if self.args.local != nil {
			grant, err := self.args.local.EnclaveIndexerGrant()
			if err != nil {
				return err
			}
			return grant.Confirm(ctx, *review, &sidecar.MemberHarnessConfigUpdateArgs{Origin: sidecar.SidecarActConfirmed})
		}
		request := &sidecarEnclaveMailbox{Network: sidecarSupportNetwork(self.args.remote), Revoke: !on, Review: review}
		return self.args.remote.call(ctx, "mail.indexer_confirm", request, true, &struct{}{})
	})
}
