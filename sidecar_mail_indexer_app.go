//go:build !ios_extension && !js

package sdk

// sidecar_mail_indexer_app.go -- what the mail indexer's screen reads and changes
// of this device beside its enclaves (sidecar_mail_indexer_core.go): the store
// setup (sidecar_storage_mail.go), and the enclaves' months.

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The mail indexer (sidecar_mail_indexer_view_controller.go) for the member
// signed in to api. Close it with the screen.
func (self *Sidecar) OpenMailIndexerViewController(api *Api) *SidecarMailIndexerViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarMailIndexerViewController(self.ctx, source, desk, defaultSidecarMailIndexerSettings())
}

// See sidecarMailIndexerSource. A build or a device with no storage of its own
// cannot, which is an answer.
func (self *sidecarMailOwnerSource) canSetUpStore(ctx context.Context) (sidecarDeskStoreSetup, error) {
	storage := self.owner.Storage()
	if storage == nil {
		return sidecarDeskStoreSetup{}, nil
	}
	result, err := sidecarResultAsk(ctx, storage.CanSetUpMailStore)
	if err != nil {
		return sidecarDeskStoreSetup{}, sidecarMailReadErrorOf(err)
	}
	view := storage.view()
	if view.Status == nil {
		// one that can't be read says nothing of whose the storage is
		if err := storage.refresh(ctx); err != nil && ctx.Err() != nil {
			return sidecarDeskStoreSetup{}, ctx.Err()
		}
		view = storage.view()
	}
	return sidecarDeskStoreSetup{allowed: result.Ok, own: view.Status != nil && view.Status.Mode == sidecarStorageModeIsland}, nil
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
	return sidecarDeskMachinesRead(self.owner.Enclaves())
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
	return sidecarDeskReservesIn(balance.Reserves), nil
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
func (self *sidecarMailOwnerSource) reviewIndexer(ctx context.Context, act sidecarDeskIndexerAct) (*sidecarDeskIndexerReview, error) {
	return sidecarDeskIndexerReviewAsk(self.owner.Enclaves(), act)
}

// See sidecarMailIndexerSource.
func (self *sidecarMailOwnerSource) confirmIndexer(ctx context.Context, review *sidecarDeskIndexerReview) error {
	return sidecarDeskIndexerConfirm(self.owner.Enclaves(), review)
}
