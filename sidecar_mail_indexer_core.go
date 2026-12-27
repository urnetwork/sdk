//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_indexer_core.go -- what the mail indexer's screen
// (sidecar_mail_indexer_view_controller.go) reads and changes of the enclaves
// (sidecar_enclaves.go), on a device and in ur.io's page Worker. The rest is
// sidecar_mail_indexer_app.go's and sidecar_mail_indexer_page_js.go's.

import (
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

const sidecarEnclaveRoleIndexer = "indexer"

// See sidecarMailIndexerSource.
func sidecarDeskMachinesRead(enclaves *SidecarEnclaves) ([]*sidecarDeskMachine, error) {
	text, err := enclaves.List()
	if errors.Is(err, ErrSidecarComputeNotBuilt) {
		// a device that has no enclaves has none that is the indexer
		return nil, nil
	}
	if err != nil {
		return nil, sidecarMailReadErrorOf(err)
	}
	return sidecarDeskMachinesOf(text)
}

func sidecarDeskMachinesOf(text string) ([]*sidecarDeskMachine, error) {
	cards := []*sidecar.EnclaveSummary{}
	if err := json.Unmarshal([]byte(text), &cards); err != nil {
		return nil, sidecarMailReadErrorOf(errSidecarMailReadEmpty)
	}
	machines := []*sidecarDeskMachine{}
	for _, card := range cards {
		if card == nil || card.Role != sidecarEnclaveRoleIndexer {
			continue
		}
		machine := &sidecarDeskMachine{
			enclaveId: card.EnclaveId.String(), name: card.Name, state: card.State, unreachable: card.Unreachable, stopCause: card.StopCause,
			shape: card.Shape, provider: card.Provider, label: card.Label, badge: card.Badge, disclosure: card.Disclosure, hourNanoUsd: card.HourNanoUsd,
			tierId: sidecarModelTierIdOf(card.Tier), tierOff: card.TierOff,
		}
		if card.Keeper != nil {
			machine.keeperId = card.Keeper.String()
		}
		machines = append(machines, machine)
	}
	return machines, nil
}

func sidecarDeskReservesIn(answers []*sidecar.ComputeReserve) []*sidecarDeskReserve {
	reserves := []*sidecarDeskReserve{}
	for _, reserve := range answers {
		if reserve != nil {
			reserves = append(reserves, &sidecarDeskReserve{
				enclaveId: reserve.EnclaveId.String(), periodEndMillis: reserve.PeriodEndMs, renews: reserve.Renew, open: reserve.Open,
			})
		}
	}
	return reserves
}

// See sidecarMailIndexerSource. The answer is kept whole, and is what confirms it.
func sidecarDeskIndexerReviewAsk(enclaves *SidecarEnclaves, act sidecarDeskIndexerAct) (*sidecarDeskIndexerReview, error) {
	var text string
	var err error
	switch act.kind {
	case SidecarMailIndexerStop, SidecarMailIndexerDelete:
		text, err = enclaves.ChangePlan(act.enclaveId, act.kind == SidecarMailIndexerDelete)
	case SidecarMailIndexerKeeper:
		text, err = enclaves.KeeperPlan(act.name, act.keeper())
	case SidecarMailIndexerMailbox:
		text, err = enclaves.MailboxPlan(act.on)
	default:
		err = sidecar.ErrEnclaveSettingsInvalid
	}
	if err != nil {
		return nil, sidecarEnclaveRefusalOf(err)
	}
	return sidecarDeskIndexerReviewOf(act, text)
}

// The device as the core's keeper names it, off for none.
func (self *sidecarDeskIndexerAct) keeper() string {
	if self.keeperId == "" {
		return "off"
	}
	return self.keeperId
}

// The review of act in the core's answer. One of another enclave or another act
// is none.
func sidecarDeskIndexerReviewOf(act sidecarDeskIndexerAct, text string) (*sidecarDeskIndexerReview, error) {
	changed := &sidecarMailRefusal{code: SidecarMailErrorIndexerChanged}
	review := &sidecarDeskIndexerReview{act: act, name: act.name, origin: text}
	switch act.kind {
	case SidecarMailIndexerStop, SidecarMailIndexerDelete:
		answer := &sidecar.EnclaveLifecycleReview{}
		if json.Unmarshal([]byte(text), answer) != nil || answer.Target.EnclaveId.String() != act.enclaveId ||
			answer.Remove != (act.kind == SidecarMailIndexerDelete) || answer.Role != sidecarEnclaveRoleIndexer {
			return nil, changed
		}
		review.name, review.provider, review.label, review.shape = answer.Name, answer.Provider, answer.Label, answer.Shape
	case SidecarMailIndexerKeeper:
		answer := &sidecar.EnclaveKeeperReview{}
		if json.Unmarshal([]byte(text), answer) != nil || answer.EnclaveId.String() != act.enclaveId || answer.Choice != act.keeper() {
			return nil, changed
		}
		review.name, review.eligible, review.terms = answer.Name, answer.Eligible, answer.Terms
		review.commitmentKnown, review.commitmentNanoUsd = answer.CommitmentKnown, answer.CommitmentNanoUsd
	case SidecarMailIndexerMailbox:
		answer := &sidecar.EnclaveMailboxPlan{}
		if json.Unmarshal([]byte(text), answer) != nil || answer.Revoke == act.on {
			return nil, changed
		}
		review.provider = answer.Consent.Provider
		review.disclosureVersion, review.needsDisclosure = int64(answer.DisclosureVersion), answer.NeedsDisclosure
	}
	return review, nil
}

// See sidecarMailIndexerSource. A keeper's and a mailbox's review are held by
// the enclaves themselves, which spend the one that was made last: any other
// that was made since, or none, is refused.
func sidecarDeskIndexerConfirm(enclaves *SidecarEnclaves, review *sidecarDeskIndexerReview) error {
	text, _ := review.origin.(string)
	var err error
	switch review.act.kind {
	case SidecarMailIndexerStop:
		err = enclaves.Stop(text)
	case SidecarMailIndexerDelete:
		err = enclaves.Delete(text)
	case SidecarMailIndexerKeeper:
		err = enclaves.Keeper(review.act.name, review.act.keeper())
	case SidecarMailIndexerMailbox:
		err = enclaves.GrantMailbox(review.act.on)
	default:
		err = sidecar.ErrEnclaveSettingsInvalid
	}
	if err != nil {
		return sidecarEnclaveRefusalOf(err)
	}
	return nil
}

// Why an enclave was not changed, by the screen's ids and the mail's codes.
func sidecarEnclaveRefusalOf(err error) error {
	switch {
	case errors.Is(err, sidecar.ErrEnclaveSharePending), errors.Is(err, sidecar.ErrEnclaveWithdrawalPending),
		errors.Is(err, sidecar.ErrEnclaveRemovalPending):
		return &sidecarMailRefusal{code: SidecarMailErrorIndexerPending, unknown: true}
	case errors.Is(err, sidecar.ErrEnclaveSettingsConflict), errors.Is(err, sidecar.ErrEnclaveSettingsInvalid),
		errors.Is(err, sidecar.ErrEnclaveNameMissing), errors.Is(err, sidecar.ErrEnclaveNameAmbiguous),
		errors.Is(err, sidecar.ErrEnclaveIndexerGrant):
		return &sidecarMailRefusal{code: SidecarMailErrorIndexerChanged}
	case errors.Is(err, sidecar.ErrEnclaveKeeperUnavailable):
		return &sidecarMailRefusal{code: SidecarMailErrorIndexerKeeper}
	}
	return sidecarMailRefusalOf(err)
}

// What the screen may offer, by whose the network's storage is. allowed is
// whether this device can make a computer the store. A status that can't be read,
// or that doesn't know the plan yet, is an error: guessed at, a network that keeps
// its own storage would be offered a computer that receives none of its mail.
func sidecarDeskStoreSetupOf(status *SidecarStorageStatus, allowed bool) (sidecarDeskStoreSetup, error) {
	if status == nil || status.Mode == "" {
		return sidecarDeskStoreSetup{}, sidecarMailReadErrorOf(errSidecarMailReadEmpty)
	}
	return sidecarDeskStoreSetup{allowed: allowed, own: status.Mode != SidecarStorageStoreHosted}, nil
}
