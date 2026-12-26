//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_enclave_launch_page_js.go -- the start of an enclave (sidecar_enclave_launch_page.go)
// over the core of ur.io's page Worker.

import "context"

// Opens the start of an enclave of the person whose browser this is. Open says of which.
func (self *Sidecar) OpenEnclaveLaunchViewController() *SidecarEnclaveLaunchViewController {
	return newSidecarEnclaveLaunchViewController(self.ctx, newSidecarEnclaveLaunchPageSource(self), defaultSidecarViewSettings())
}

type sidecarEnclaveLaunchPageSource struct {
	sidecarViewMember
	*sidecarModelTiersOwner
	*sidecarEnclaveLaunchCore
}

func newSidecarEnclaveLaunchPageSource(owner *Sidecar) *sidecarEnclaveLaunchPageSource {
	return &sidecarEnclaveLaunchPageSource{
		sidecarViewMember:        newSidecarViewMember(owner, nil),
		sidecarModelTiersOwner:   &sidecarModelTiersOwner{owner: owner},
		sidecarEnclaveLaunchCore: &sidecarEnclaveLaunchCore{enclaveCalls: owner.pageEnclaves, here: true},
	}
}

func (self *sidecarEnclaveLaunchPageSource) tiers(ctx context.Context) (*sidecarComputeCatalog, error) {
	client, err := self.owner.pageComputeClient()
	if err != nil {
		return nil, sidecarComputePlansReadError(err)
	}
	plans, err := client.Tiers(ctx)
	if err != nil {
		return nil, sidecarComputePlansReadError(err)
	}
	catalog, err := sidecarComputeCatalogOf(plans)
	if err != nil {
		return nil, err
	}
	catalog.tierIds = self.modelTierIds(ctx)
	return catalog, nil
}

func (self *sidecarEnclaveLaunchPageSource) balance(ctx context.Context) (*sidecarComputeAmounts, error) {
	client, err := self.owner.pageComputeClient()
	if err != nil {
		return nil, sidecarComputePlansReadError(err)
	}
	balance, err := client.BalanceView(ctx)
	if err != nil {
		return nil, sidecarComputePlansReadError(err)
	}
	return sidecarComputeAmountsOf(balance), nil
}

// This page has no cloud setup, so there is no connected cloud's price to compare.
func (self *sidecarEnclaveLaunchPageSource) clouds(ctx context.Context, role string, shape string) []sidecarComputeCloudOffer {
	return nil
}

func (self *sidecarEnclaveLaunchPageSource) cloudsWait() bool {
	return false
}
