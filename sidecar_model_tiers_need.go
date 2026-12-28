//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_tiers_need.go -- a screen whose act needs the page of the privacy
// tiers first: an attached send, a remote harness, an enclave in the person's own
// cloud. The core refuses such an act until the page is accepted. The screen then
// says NeedsTiers, the app shows the page over it, and the act goes on by itself
// once the page is accepted, here or on another of the person's devices.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

// How often a screen that waits for the page asks whether it was accepted, beside
// the news of it: an acceptance on another device may come with none.
const sidecarModelTiersWaitInterval = 5 * time.Second

// Whether an act was refused because the page was not accepted yet, by the core in
// this process or by its daemon.
func sidecarNeedsModelTiers(err error) bool {
	var required *sidecar.DisclosureRequiredError
	var refusal *sidecarControlError
	return errors.Is(err, errSidecarModelTiersNeeded) ||
		errors.As(err, &required) && required.Id == sidecar.ComputeDisclosureIdModelTiers ||
		errors.As(err, &refusal) && refusal.Reason == sidecar.ComputeDisclosureCodeRequired && refusal.DisclosureId == sidecar.ComputeDisclosureIdModelTiers
}

// Whether an act was refused because its privacy tier is off, by the person or their
// network.
func sidecarModelTierOffRefused(err error) bool {
	var refused *sidecar.ComputeModelRefusedError
	var refusal *sidecarControlError
	return errors.As(err, &refused) && refused.Rule == sidecar.ComputeModelRuleTier || errors.As(err, &refusal) && refusal.Reason == sidecarControlReasonTierOff
}

// The daemon's reason for a use whose privacy tier is off, as the core names it.
const sidecarControlReasonTierOff = "tier_off"

// Whether the page is accepted for what this device's person does. A core that
// can't say it has an error, and nothing goes on.
func sidecarModelTiersAccepted(ctx context.Context, core *sidecar.Sidecar, remote sidecarBackend) (bool, error) {
	page, err := readSidecarModelTiers(ctx, core, remote, "")
	if err != nil {
		return false, err
	}
	if err := sidecarCheckModelTiers(page); err != nil {
		return false, err
	}
	return page.Accepted, nil
}

// The refusal of an act that needs the page first: the core has one, and it is not
// accepted. Nil where it is, and where nothing can say: the act then goes to the
// core, which decides.
func askSidecarModelTiers(ctx context.Context, core *sidecar.Sidecar, remote sidecarBackend) error {
	if accepted, err := sidecarModelTiersAccepted(ctx, core, remote); err != nil || accepted {
		return nil
	}
	return errSidecarModelTiersNeeded
}

// Waits until the page is accepted, for a screen that says NeedsTiers. The only
// error is ctx's, which ends when the screen is left or its act taken back: a read
// that fails is one to make again.
func waitSidecarModelTiers(ctx context.Context, owner *Sidecar, core *sidecar.Sidecar, remote sidecarBackend) error {
	news := make(chan struct{}, 1)
	sub := owner.AddDisclosuresListener(sidecarModelTiersHears(func() {
		select {
		case news <- struct{}{}:
		default:
		}
	}))
	defer sub.Close()
	return sidecarModelTiersWaitWith(ctx, news, sidecarModelTiersWaitInterval, func(ctx context.Context) (bool, error) {
		return sidecarModelTiersAccepted(ctx, core, remote)
	})
}

func sidecarModelTiersWaitWith(ctx context.Context, news <-chan struct{}, interval time.Duration, accepted func(ctx context.Context) (bool, error)) error {
	for {
		if is, err := accepted(ctx); err == nil && is {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-news:
		case <-time.After(interval):
		}
	}
}

// Reads where the page has each company, from the core in this process or its
// daemon. A core whose policy has no page yet, an older daemon and a read that
// fails have none: a screen shows its rows all the same.
func readSidecarModelTierIds(ctx context.Context, core *sidecar.Sidecar, remote sidecarBackend) sidecarModelTierIds {
	page, err := readSidecarModelTiers(ctx, core, remote, "")
	if err != nil || sidecarCheckModelTiers(page) != nil {
		return nil
	}
	return sidecarModelTierIdsOf(page)
}

func sidecarModelTierIdsOf(page *sidecar.ModelTiersPage) sidecarModelTierIds {
	ids := sidecarModelTierIds{}
	for _, tier := range page.Tiers {
		for _, company := range tier.Companies {
			held, isHeld := ids[company.DisclosureId]
			if isHeld && sidecarModelTierLower(held.tierId, string(tier.Tier)) == held.tierId {
				continue
			}
			ids[company.DisclosureId] = sidecarModelTierOfCompany{tierId: string(tier.Tier), off: tier.NetworkOff || !tier.On}
		}
	}
	return ids
}

// See sidecarModelTiersNeed: of a Sidecar as it is now, for a source with no member
// of its own.
type sidecarModelTiersOwner struct {
	owner *Sidecar
}

func (self *sidecarModelTiersOwner) askModelTiers(ctx context.Context) error {
	core, remote := self.owner.viewBackends()
	return askSidecarModelTiers(ctx, core, remote)
}

func (self *sidecarModelTiersOwner) waitModelTiers(ctx context.Context) (bool, error) {
	core, remote := self.owner.viewBackends()
	err := waitSidecarModelTiers(ctx, self.owner, core, remote)
	return err == nil, err
}

// The tiers of the companies, for the rows that show one.
func (self *sidecarModelTiersOwner) modelTierIds(ctx context.Context) sidecarModelTierIds {
	core, remote := self.owner.viewBackends()
	return readSidecarModelTierIds(ctx, core, remote)
}

// See sidecarModelTiersNeed.
func (self *sidecarNetworkMember) askModelTiers(ctx context.Context) error {
	return askSidecarModelTiers(ctx, self.core, self.remote)
}

// See sidecarModelTiersNeed.
func (self *sidecarNetworkMember) waitModelTiers(ctx context.Context) (bool, error) {
	err := waitSidecarModelTiers(ctx, self.owner, self.core, self.remote)
	return err == nil, err
}

// The tiers of the companies, for the rows that show one.
func (self *sidecarNetworkMember) modelTierIds(ctx context.Context) sidecarModelTierIds {
	return readSidecarModelTierIds(ctx, self.core, self.remote)
}
