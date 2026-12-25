//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_tiers_source.go -- the privacy tiers' source: the core in this
// process, or the daemon that owns it, on every leg that has one.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The daemon's method that answers the page, as the core names it.
const sidecarControlMethodModelTiersPage = "models.tiers.page"

type sidecarControlModelTiersParams struct {
	Network string `json:"network,omitempty"`
	Locale  string `json:"locale,omitempty"`
}

type sidecarModelTiersCoreSource struct {
	*sidecarNetworkMember
	host   sidecarModelsHost
	locale string
}

func newSidecarModelTiersSource(owner *Sidecar, api *Api, locale string) *sidecarModelTiersCoreSource {
	return &sidecarModelTiersCoreSource{sidecarNetworkMember: newSidecarNetworkMember(owner, api), host: newSidecarModelsHost(owner), locale: locale}
}

// See sidecarModelTiersSource.
func (self *sidecarModelTiersCoreSource) page(ctx context.Context) (*sidecar.ModelTiersPage, error) {
	return readSidecarModelTiers(ctx, self.core, self.remote, self.locale)
}

// The page of the tiers from the core in this process or through its daemon.
func readSidecarModelTiers(ctx context.Context, core *sidecar.Sidecar, remote sidecarBackend, locale string) (*sidecar.ModelTiersPage, error) {
	switch {
	case remote != nil:
		return sidecarDaemonCall[sidecar.ModelTiersPage](ctx, remote, sidecarControlMethodModelTiersPage, false, func(network string) any {
			return &sidecarControlModelTiersParams{Network: network, Locale: locale}
		})
	case core != nil:
		return core.ModelTiersPage(ctx, locale)
	}
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

// See sidecarModelTiersSource.
func (self *sidecarModelTiersCoreSource) set(ctx context.Context, change *sidecar.InferModelsChange) error {
	if err := sidecarCheckModelsChange(change); err != nil {
		return err
	}
	if self.core == nil && self.remote == nil {
		return &sidecarReadError{state: SidecarReadUnavailable}
	}
	if err := sidecarSetModels(ctx, self.core, self.remote, change); err != nil {
		return err
	}
	self.host.changed()
	return nil
}

// See sidecarModelTiersSource.
func (self *sidecarModelTiersCoreSource) accept(ctx context.Context, shown *sidecar.ComputeDisclosureView) error {
	return self.owner.AckDisclosureShown(shown.Id, int64(shown.Version), int64(shown.Revision), shown.Locale)
}

// See sidecarModelTiersSource.
func (self *sidecarModelTiersCoreSource) opened(ctx context.Context, shown *sidecar.ComputeDisclosureView) error {
	return self.owner.OpenDisclosureShown(shown.Id, int64(shown.Version), int64(shown.Revision), shown.Locale)
}

// See sidecarModelTiersSource.
func (self *sidecarModelTiersCoreSource) disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error) {
	return readSidecarDisclosureText(ctx, self.owner, id)
}

// See sidecarModelTiersSource.
func (self *sidecarModelTiersCoreSource) listen(changed func()) Sub {
	settings := self.host.listen(changed, func(status *sidecar.InferPullStatus) {})
	disclosures := self.owner.AddDisclosuresListener(sidecarModelTiersHears(changed))
	return newSub(func() {
		settings.Close()
		disclosures.Close()
	})
}

// The Sidecar's word that the policy or an acknowledgment changed.
type sidecarModelTiersHears func()

func (self sidecarModelTiersHears) DisclosuresChanged() {
	self()
}
