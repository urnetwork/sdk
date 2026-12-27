//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_mail_indexer_page_js.go -- the mail indexer in ur.io's page Worker, over
// the core beside it. It makes no computer the network's storage itself: that
// computer is asked over the devices' own pairing, and a browser has none. The
// page says where it is done, once it can be.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The mail's source, with the enclaves of this one screen.
type sidecarMailIndexerPageSource struct {
	*sidecarMailOwnerSource
	shown *SidecarEnclaves
}

// The mail indexer (sidecar_mail_indexer_view_controller.go) for the member signed
// in to api. check is the browser's own passkey, for what stops or deletes an
// enclave. Close it with the screen.
func (self *Sidecar) OpenMailIndexerViewController(api *Api, check sidecar.SidecarPresenceCheck) *SidecarMailIndexerViewController {
	desk, source := self.mailDeskOf(api)
	args := self.computeArgs()
	args.presence = check
	return newSidecarMailIndexerViewController(self.ctx, &sidecarMailIndexerPageSource{
		sidecarMailOwnerSource: source, shown: newSidecarEnclaves(args),
	}, desk, defaultSidecarMailIndexerSettings())
}

func (self *sidecarMailOwnerSource) enclaves() *SidecarEnclaves {
	return newSidecarEnclaves(self.owner.computeArgs())
}

func (self *sidecarMailOwnerSource) indexerNoticeTold(ctx context.Context) (string, error) {
	store, own, err := self.sendWhenApprovedStore()
	if err != nil {
		return "", err
	}
	return sidecarPageIndexerTold{NetworkId: own.NetworkId, SidecarId: own.SidecarId}.read(store)
}

// See sidecarIndexerNoticeSource.
func (self *sidecarMailOwnerSource) keepIndexerNoticeTold(ctx context.Context, key string) error {
	store, own, err := self.sendWhenApprovedStore()
	if err != nil {
		return err
	}
	return sidecarPageIndexerTold{NetworkId: own.NetworkId, SidecarId: own.SidecarId, Key: key}.keep(store)
}

// A browser opens no terminal, whose control the enclaves hold (sidecar_ssh.go).
type sidecarSshControl struct{}

// See sidecarMailIndexerSource.
func (self *sidecarMailIndexerPageSource) canSetUpStore(ctx context.Context) (sidecarDeskStoreSetup, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return sidecarDeskStoreSetup{}, sidecarMailReadErrorOf(errSidecarMailUnavailable)
	}
	setup, err := sidecarMailIndexerPageStoreSetup(core)
	if err == nil && !setup.own && !setup.allowed {
		setup.seller = self.shown.offersIndexer(ctx)
	}
	return setup, err
}

// What the page asks the core of the network's storage.
type sidecarMailIndexerPageStore interface {
	StorageStatus() *sidecar.SidecarStorageState
	CanSetUpMailStore() bool
}

var _ sidecarMailIndexerPageStore = (*sidecar.Sidecar)(nil)

func sidecarMailIndexerPageStoreSetup(core sidecarMailIndexerPageStore) (sidecarDeskStoreSetup, error) {
	return sidecarDeskStoreSetupOf(sidecarStorageStatusOf(core.StorageStatus()), core.CanSetUpMailStore())
}

// See sidecarMailIndexerSource.
func (self *sidecarMailIndexerPageSource) readStore(ctx context.Context) (*sidecarDeskStore, error) {
	return nil, sidecarMailReadErrorOf(errSidecarMailUnavailable)
}

// See sidecarMailIndexerSource.
func (self *sidecarMailIndexerPageSource) setStore(ctx context.Context, sidecarId string) error {
	return sidecarMailRefusalOf(errSidecarMailUnavailable)
}

// See sidecarMailIndexerSource.
func (self *sidecarMailIndexerPageSource) readMachines(ctx context.Context) ([]*sidecarDeskMachine, error) {
	return sidecarDeskMachinesRead(self.shown)
}

func (self *sidecarMailIndexerPageSource) compute() (*sidecar.ComputeClient, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, errSidecarMailUnavailable
	}
	return core.ComputeClient()
}

// See sidecarMailIndexerSource.
func (self *sidecarMailIndexerPageSource) readReserves(ctx context.Context) ([]*sidecarDeskReserve, error) {
	client, err := self.compute()
	if err != nil {
		return nil, sidecarMailReadErrorOf(err)
	}
	balance, err := client.BalanceView(ctx)
	if err != nil {
		return nil, sidecarMailReadErrorOf(err)
	}
	if balance == nil || balance.Reserves == nil {
		// a balance this person may not see says nothing of a reserve
		return nil, sidecarMailReadErrorOf(errSidecarMailReadEmpty)
	}
	return sidecarDeskReservesIn(balance.Reserves), nil
}

// See sidecarMailIndexerSource.
func (self *sidecarMailIndexerPageSource) setReserve(ctx context.Context, enclaveId string, on bool) (bool, error) {
	id, err := sidecar.ParseId(enclaveId)
	if err != nil {
		return false, sidecarMailRefusalOf(sidecar.ErrMailClientInvalid)
	}
	client, err := self.compute()
	if err != nil {
		return false, sidecarMailRefusalOf(err)
	}
	reserve, err := client.Reserve(ctx, id, on)
	var refusal *sidecar.SidecarApiError
	if errors.As(err, &refusal) && refusal.Code != "" {
		return false, &sidecarMailRefusal{code: refusal.Code}
	}
	if err != nil {
		return false, sidecarMailRefusalOf(err)
	}
	return !reserve.Unfunded, nil
}

// See sidecarMailIndexerSource.
func (self *sidecarMailIndexerPageSource) reviewIndexer(ctx context.Context, act sidecarDeskIndexerAct) (*sidecarDeskIndexerReview, error) {
	return sidecarDeskIndexerReviewAsk(self.shown, act)
}

// See sidecarMailIndexerSource.
func (self *sidecarMailIndexerPageSource) confirmIndexer(ctx context.Context, review *sidecarDeskIndexerReview) error {
	return sidecarDeskIndexerConfirm(self.shown, review)
}
