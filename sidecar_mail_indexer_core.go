//go:build !ios_extension && !js

package sdk

// sidecar_mail_indexer_core.go -- what the mail indexer's screen
// (sidecar_mail_indexer_view_controller.go) reads and changes of this Sidecar:
// its mail's status, the store setup (sidecar_storage_mail.go), its enclaves
// (sidecar_enclaves.go), their months and who answers its searches.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

const sidecarEnclaveRoleIndexer = "indexer"

// The mail indexer (sidecar_mail_indexer_view_controller.go) for the member
// signed in to api. Close it with the screen.
func (self *Sidecar) OpenMailIndexerViewController(api *Api) *SidecarMailIndexerViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarMailIndexerViewController(self.ctx, source, desk, defaultSidecarMailIndexerSettings())
}

// Asks once, and waits for the answer.
func sidecarResultAsk(ctx context.Context, ask func(callback SidecarResultCallback)) (*SidecarResult, error) {
	type answer struct {
		result *SidecarResult
		err    error
	}
	answers := make(chan answer, 1)
	ask(sidecarResultAnswer(func(result *SidecarResult, err error) {
		select {
		case answers <- answer{result: result, err: err}:
		default:
		}
	}))
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case answer := <-answers:
		if answer.err == nil && answer.result == nil {
			return nil, errSidecarMailReadEmpty
		}
		return answer.result, answer.err
	}
}

type sidecarResultAnswer func(result *SidecarResult, err error)

func (self sidecarResultAnswer) Result(result *SidecarResult, err error) {
	self(result, err)
}

// Asks for one change, and says why it was not made.
func sidecarResultWrite(ctx context.Context, ask func(callback SidecarResultCallback)) error {
	result, err := sidecarResultAsk(ctx, ask)
	if err != nil {
		return sidecarMailRefusalOf(err)
	}
	if !result.Ok {
		return &sidecarMailRefusal{code: result.Code}
	}
	return nil
}

// See sidecarMailIndexerSource. A build or a device with no storage of its own
// cannot, which is an answer.
func (self *sidecarMailOwnerSource) canSetUpStore(ctx context.Context) (bool, error) {
	storage := self.owner.Storage()
	if storage == nil {
		return false, nil
	}
	result, err := sidecarResultAsk(ctx, storage.CanSetUpMailStore)
	if err != nil {
		return false, sidecarMailReadErrorOf(err)
	}
	return result.Ok, nil
}

// See sidecarMailIndexerSource.
func (self *sidecarMailOwnerSource) readStore(ctx context.Context) (*sidecarDeskStore, error) {
	storage := self.owner.Storage()
	if storage == nil {
		return nil, sidecarMailReadErrorOf(errSidecarMailUnavailable)
	}
	result, err := sidecarResultAsk(ctx, storage.GetMailStoreReceiver)
	if err != nil {
		return nil, sidecarMailReadErrorOf(err)
	}
	if !result.Ok {
		return nil, &sidecarReadError{id: result.Code}
	}
	return sidecarDeskStoreOf(result.Value)
}

func sidecarDeskStoreOf(value string) (*sidecarDeskStore, error) {
	candidate := &sidecar.MailStoreCandidate{}
	if err := json.Unmarshal([]byte(value), candidate); err != nil || candidate.SidecarId == (sidecar.Id{}) || candidate.FreeBytes <= 0 {
		return nil, sidecarMailReadErrorOf(errSidecarMailReadEmpty)
	}
	return &sidecarDeskStore{sidecarId: candidate.SidecarId.String(), name: candidate.Name, freeBytes: candidate.FreeBytes}, nil
}

// See sidecarMailIndexerSource. The device checks the owner and the computer
// again, and asks for the person's presence.
func (self *sidecarMailOwnerSource) setStore(ctx context.Context, sidecarId string) error {
	id, err := ParseId(sidecarId)
	storage := self.owner.Storage()
	if err != nil || storage == nil {
		return sidecarMailRefusalOf(sidecar.ErrMailClientInvalid)
	}
	return sidecarResultWrite(ctx, func(callback SidecarResultCallback) {
		storage.SetMailStoreReceiver(id, callback)
	})
}

// See sidecarMailIndexerSource.
func (self *sidecarMailOwnerSource) readMachines(ctx context.Context) ([]*sidecarDeskMachine, error) {
	text, err := self.owner.Enclaves().List()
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
		}
		if card.Keeper != nil {
			machine.keeperId = card.Keeper.String()
		}
		machines = append(machines, machine)
	}
	return machines, nil
}

// See sidecarMailIndexerSource.
func (self *sidecarMailOwnerSource) readReserves(ctx context.Context) ([]*sidecarDeskReserve, error) {
	text, err := self.owner.Compute().Balance()
	if err != nil {
		return nil, sidecarMailReadErrorOf(err)
	}
	return sidecarDeskReservesOf(text)
}

func sidecarDeskReservesOf(text string) ([]*sidecarDeskReserve, error) {
	balance := &struct {
		Reserves []*sidecar.ComputeReserve `json:"reserves"`
	}{}
	if err := json.Unmarshal([]byte(text), balance); err != nil || balance.Reserves == nil {
		// a refusal, or a balance this person may not see, says nothing of a reserve
		return nil, sidecarMailReadErrorOf(errSidecarMailReadEmpty)
	}
	reserves := []*sidecarDeskReserve{}
	for _, reserve := range balance.Reserves {
		if reserve != nil {
			reserves = append(reserves, &sidecarDeskReserve{
				enclaveId: reserve.EnclaveId.String(), periodEndMillis: reserve.PeriodEndMs, renews: reserve.Renew, open: reserve.Open,
			})
		}
	}
	return reserves, nil
}

// See sidecarMailIndexerSource.
func (self *sidecarMailOwnerSource) setReserve(ctx context.Context, enclaveId string, on bool) (bool, error) {
	text, err := self.owner.Compute().Reserve(enclaveId, on)
	if err != nil {
		return false, sidecarEnclaveRefusalOf(err)
	}
	return sidecarDeskReserveFunded(text)
}

func sidecarDeskReserveFunded(text string) (bool, error) {
	if refusal := sidecarComputeRemoteRefusal(text); refusal != nil {
		return false, &sidecarMailRefusal{code: refusal.Code}
	}
	answer := &sidecar.ComputeReserveResult{}
	if err := json.Unmarshal([]byte(text), answer); err != nil {
		return false, sidecarMailRefusalOf(errSidecarMailReadEmpty)
	}
	return !answer.Unfunded, nil
}

// See sidecarMailIndexerSource.
func (self *sidecarMailOwnerSource) readSearchIndexers(ctx context.Context) ([]*sidecarDeskSearchIndexer, error) {
	search := self.owner.GetSearch()
	if search == nil {
		return nil, nil
	}
	list := search.GetIndexers()
	indexers := []*sidecarDeskSearchIndexer{}
	for i := 0; i < list.Len(); i += 1 {
		if indexer := list.Get(i); indexer != nil {
			indexers = append(indexers, sidecarDeskSearchIndexerOf(indexer))
		}
	}
	return indexers, nil
}

func sidecarDeskSearchIndexerOf(indexer *SidecarIndexer) *sidecarDeskSearchIndexer {
	own := &sidecarDeskSearchIndexer{
		name: indexer.Name, state: indexer.State, own: indexer.Own, member: indexer.Member, allowed: indexer.Acknowledged,
	}
	if indexer.SidecarId != nil {
		own.sidecarId = indexer.SidecarId.String()
	}
	if indexer.MemberId != nil {
		own.memberId = indexer.MemberId.String()
	}
	return own
}

// See sidecarMailIndexerSource.
func (self *sidecarMailOwnerSource) allowSearch(ctx context.Context, memberId string, allow bool) error {
	id, err := ParseId(memberId)
	search := self.owner.GetSearch()
	if err != nil || search == nil {
		return sidecarMailRefusalOf(sidecar.ErrMailClientInvalid)
	}
	return sidecarResultWrite(ctx, func(callback SidecarResultCallback) {
		search.AcknowledgeIndexer(id, allow, callback)
	})
}

// See sidecarMailIndexerSource. The answer is kept whole, and is what confirms it.
func (self *sidecarMailOwnerSource) reviewIndexer(ctx context.Context, act sidecarDeskIndexerAct) (*sidecarDeskIndexerReview, error) {
	enclaves := self.owner.Enclaves()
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
func (self *sidecarMailOwnerSource) confirmIndexer(ctx context.Context, review *sidecarDeskIndexerReview) error {
	enclaves := self.owner.Enclaves()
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
